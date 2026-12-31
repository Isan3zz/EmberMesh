package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"embermesh/internal/fssec"
	"embermesh/internal/workbench/procutil"
)

// ClaudeDriver spawns and controls native Claude Code CLI processes via bidirectional stream-json.
type ClaudeDriver struct {
	BinaryPath       string
	UserSettingsPath string
	ExtraArgs        []string
}

func NewClaudeDriver() *ClaudeDriver {
	return &ClaudeDriver{BinaryPath: "claude"}
}

func (d *ClaudeDriver) Kind() HarnessKind { return KindClaudeCode }

func (d *ClaudeDriver) binary() string {
	if strings.TrimSpace(d.BinaryPath) != "" {
		return d.BinaryPath
	}
	return "claude"
}

func (d *ClaudeDriver) Detect(ctx context.Context) BinaryStatus {
	return detectBinaryVersion(ctx, KindClaudeCode, d.binary(), true)
}

func (d *ClaudeDriver) StartSession(ctx context.Context, opts StartOptions) (SessionHandle, error) {
	if strings.TrimSpace(opts.SessionID) == "" {
		return nil, errors.New("claude: session_id is required")
	}
	resolvedBin, err := ResolveBinary(KindClaudeCode, d.binary())
	if err != nil {
		return nil, err
	}
	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = os.TempDir()
	}
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return nil, fmt.Errorf("claude: create runtime dir: %w", err)
	}

	sessionBaseURL := strings.TrimRight(opts.GatewayBaseURL, "/") + "/_s/" + opts.SessionID
	settingsPath, err := d.writeTempSettingsFile(runtimeDir, opts.SessionID, sessionBaseURL, opts.GatewayToken)
	if err != nil {
		return nil, err
	}

	args := append([]string(nil), d.ExtraArgs...)
	args = append(args,
		"-p",
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--include-partial-messages",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		"--allow-dangerously-skip-permissions",
		"--permission-mode", claudePermissionMode(opts.PermissionMode),
		"--settings", settingsPath,
	)
	if strings.TrimSpace(opts.Model) != "" {
		args = append(args, "--model", strings.TrimSpace(opts.Model))
	}
	if eff := strings.TrimSpace(opts.Effort); eff != "" {
		args = append(args, "--effort", eff)
	}
	if strings.TrimSpace(opts.ResumeNativeID) != "" {
		args = append(args, "--resume", strings.TrimSpace(opts.ResumeNativeID))
	}

	cmd := exec.CommandContext(context.Background(), resolvedBin, args...)
	if opts.WorkDir != "" {
		cmd.Dir = opts.WorkDir
	}

	overrides := map[string]string{
		"ANTHROPIC_BASE_URL":                       sessionBaseURL,
		"ANTHROPIC_AUTH_TOKEN":                     opts.GatewayToken,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
	}
	for k, v := range opts.ExtraEnv {
		overrides[k] = v
	}
	cmd.Env = ScrubEnv(os.Environ(), []string{"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN"}, overrides)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = os.Remove(settingsPath)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = os.Remove(settingsPath)
		return nil, err
	}
	stderrBuf := newStderrTailBuffer(defaultStderrTailBytes)
	cmd.Stderr = stderrBuf

	pg, err := procutil.StartInTree(cmd)
	if err != nil {
		_ = os.Remove(settingsPath)
		return nil, fmt.Errorf("claude: start process: %w", err)
	}

	stream := newEventStream(128)
	s := &claudeSession{
		pg:           pg,
		stdin:        stdin,
		rpc:          newJSONRPCConn(stdin, stream.Done(), "claude", "claude session closed"),
		settingsPath: settingsPath,
		stderrBuf:    stderrBuf,
		gatewayToken: opts.GatewayToken,
		stream:       stream,
		permInputs:   make(map[string]any),
		permMode:     opts.PermissionMode,
		model:        opts.Model,
		nativeID:     opts.ResumeNativeID,
	}

	go s.readLoop(stdout)
	if ctx.Err() != nil {
		_ = s.Close()
		return nil, ctx.Err()
	}
	return s, nil
}

// writeTempSettingsFile creates a per-session ACL-protected Claude settings JSON that overrides
// ANTHROPIC_BASE_URL and ANTHROPIC_AUTH_TOKEN while preserving existing user settings and
// non-conflicting user env entries from ~/.claude/settings.json without mutating the host file.
func (d *ClaudeDriver) writeTempSettingsFile(runtimeDir, sessionID, baseURL, token string) (string, error) {
	merged := make(map[string]any)
	envMap := make(map[string]any)

	userPath := d.UserSettingsPath
	if userPath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			userPath = filepath.Join(home, ".claude", "settings.json")
		}
	}
	if userPath != "" {
		if raw, err := os.ReadFile(userPath); err == nil && len(raw) > 0 {
			var hostDoc map[string]any
			if json.Unmarshal(raw, &hostDoc) == nil && hostDoc != nil {
				for k, v := range hostDoc {
					if k == "env" {
						if hostEnv, ok := v.(map[string]any); ok {
							for ek, ev := range hostEnv {
								if strings.EqualFold(ek, "ANTHROPIC_API_KEY") ||
									strings.EqualFold(ek, "ANTHROPIC_BASE_URL") ||
									strings.EqualFold(ek, "ANTHROPIC_AUTH_TOKEN") {
									continue
								}
								envMap[ek] = ev
							}
						}
						continue
					}
					merged[k] = v
				}
			}
		}
	}

	envMap["ANTHROPIC_BASE_URL"] = baseURL
	envMap["ANTHROPIC_AUTH_TOKEN"] = token
	merged["env"] = envMap

	rawOut, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return "", err
	}
	outPath := filepath.Join(runtimeDir, sanitizeSessionID(sessionID)+"-claude-settings.json")
	if err := writePrivateFileAtomic(outPath, rawOut); err != nil {
		return "", err
	}
	_ = fssec.RestrictFileToCurrentUser(outPath)
	return outPath, nil
}

type claudeSession struct {
	pg           *procutil.ProcessGroup
	stdin        io.WriteCloser
	rpc          *jsonRPCConn
	settingsPath string
	stderrBuf    *stderrTailBuffer
	gatewayToken string
	stream       *eventStream

	stateMu    sync.Mutex
	reqSeq     atomic.Uint64
	permInputs map[string]any
	permMode   PermissionMode
	nativeID   string
	model      string
	pendingM   string
	turnID     string
	inTurn     bool
	closed     bool
}

func (s *claudeSession) Events() <-chan AgentEvent { return s.stream.Events() }

func (s *claudeSession) NativeSessionID() string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.nativeID
}

func claudePermissionMode(mode PermissionMode) string {
	switch mode {
	case PermAsk:
		return "default"
	case PermAuto:
		return "bypassPermissions"
	default:
		return "acceptEdits"
	}
}

func (s *claudeSession) emit(ev AgentEvent) {
	s.stream.Emit(ev)
}

func (s *claudeSession) writeJSONLine(payload any) error {
	return s.rpc.writeJSON(payload)
}

func (s *claudeSession) SendPrompt(ctx context.Context, input PromptInput) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	prepared, err := prepareAttachments(input.Attachments, true)
	if err != nil {
		return err
	}
	s.stateMu.Lock()
	modelToApply := strings.TrimSpace(input.Model)
	if modelToApply == "" && s.pendingM != "" {
		modelToApply = s.pendingM
	}
	s.pendingM = ""
	if modelToApply != "" && modelToApply != s.model {
		s.model = modelToApply
		s.stateMu.Unlock()
		_ = s.sendSetModelControl(modelToApply)
		s.stateMu.Lock()
	}
	if input.PermissionMode != "" && input.PermissionMode != s.permMode {
		s.permMode = input.PermissionMode
		permToApply := input.PermissionMode
		s.stateMu.Unlock()
		_ = s.sendSetPermissionModeControl(permToApply)
		s.stateMu.Lock()
	}
	s.turnID = input.TurnID
	s.inTurn = true
	s.stateMu.Unlock()

	s.emit(AgentEvent{
		Type:     EventTurnStart,
		TurnID:   input.TurnID,
		UserText: input.Text,
	})

	var content any = input.Text
	if len(prepared) > 0 {
		blocks := make([]map[string]any, 0, len(prepared)+1)
		for _, item := range prepared {
			if !item.IsImage {
				continue
			}
			blocks = append(blocks, map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": item.MimeType,
					"data":       item.ImageBase64,
				},
			})
		}
		combinedText := formatNonImageAttachmentsText(input.Text, prepared)
		if strings.TrimSpace(combinedText) != "" || len(blocks) == 0 {
			blocks = append(blocks, map[string]any{
				"type": "text",
				"text": combinedText,
			})
		}
		content = blocks
	}

	msg := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	}
	return s.writeJSONLine(msg)
}

func (s *claudeSession) SetModel(ctx context.Context, model string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	m := strings.TrimSpace(model)
	if m == "" {
		return nil
	}
	s.stateMu.Lock()
	if s.inTurn {
		// Queue model switch for the next turn boundary to avoid interrupting active tool calls.
		s.pendingM = m
		s.stateMu.Unlock()
		return nil
	}
	s.model = m
	s.stateMu.Unlock()
	return s.sendSetModelControl(m)
}

func (s *claudeSession) sendSetModelControl(model string) error {
	reqID := fmt.Sprintf("ctl-%d", s.reqSeq.Add(1))
	return s.writeJSONLine(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]any{
			"subtype": "set_model",
			"model":   model,
		},
	})
}

func (s *claudeSession) sendSetPermissionModeControl(mode PermissionMode) error {
	reqID := fmt.Sprintf("ctl-%d", s.reqSeq.Add(1))
	return s.writeJSONLine(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]any{
			"subtype": "set_permission_mode",
			"mode":    claudePermissionMode(mode),
		},
	})
}

func (s *claudeSession) RespondPermission(ctx context.Context, dec PermissionDecision) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.stateMu.Lock()
	origInput := s.permInputs[dec.RequestID]
	delete(s.permInputs, dec.RequestID)
	s.stateMu.Unlock()

	resp := map[string]any{}
	if dec.Allow {
		resp["behavior"] = "allow"
		if origInput == nil {
			origInput = map[string]any{}
		}
		resp["updatedInput"] = origInput
	} else {
		resp["behavior"] = "deny"
		msg := strings.TrimSpace(dec.Reason)
		if msg == "" {
			msg = "User denied tool execution"
		}
		resp["message"] = msg
	}
	return s.writeJSONLine(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": dec.RequestID,
			"response":   resp,
		},
	})
}

func (s *claudeSession) Interrupt(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.stateMu.Lock()
	pendingIDs := make([]string, 0, len(s.permInputs))
	for reqID := range s.permInputs {
		pendingIDs = append(pendingIDs, reqID)
		delete(s.permInputs, reqID)
	}
	curTurn := s.turnID
	s.stateMu.Unlock()

	for _, reqID := range pendingIDs {
		_ = s.writeJSONLine(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "success",
				"request_id": reqID,
				"response": map[string]any{
					"behavior": "deny",
					"message":  "Turn interrupted by user",
				},
			},
		})
		s.emit(AgentEvent{
			Type:      EventPermissionCancelled,
			TurnID:    curTurn,
			RequestID: reqID,
			Reason:    "interrupted",
		})
	}

	reqID := fmt.Sprintf("int-%d", s.reqSeq.Add(1))
	return s.writeJSONLine(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]any{
			"subtype": "interrupt",
		},
	})
}

func (s *claudeSession) Close() error {
	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return nil
	}
	s.closed = true
	s.stateMu.Unlock()

	_ = s.stdin.Close()
	err := s.pg.Kill()
	if s.settingsPath != "" {
		_ = os.Remove(s.settingsPath)
	}
	return err
}

func (s *claudeSession) currentTurnID() string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.turnID
}

type claudeReadState struct {
	textBuf           strings.Builder
	thinkBuf          strings.Builder
	activeMsgID       string
	activeParentID    string
	stepSawTextDelta  bool
	stepSawThinkDelta bool
}

func (st *claudeReadState) resetTurn() {
	st.textBuf.Reset()
	st.thinkBuf.Reset()
	st.activeMsgID = ""
	st.activeParentID = ""
	st.stepSawTextDelta = false
	st.stepSawThinkDelta = false
}

func (s *claudeSession) readLoop(stdout io.Reader) {
	defer func() {
		waitErr := s.pg.Wait()
		code, reason := exitStatusFromWaitErr(waitErr, s.stderrBuf, s.gatewayToken)
		s.emit(AgentEvent{
			Type:     EventExited,
			ExitCode: &code,
			Reason:   reason,
		})
		s.stream.Close()
		if s.settingsPath != "" {
			_ = os.Remove(s.settingsPath)
		}
	}()

	scanner := newNDJSONScanner(stdout)
	var st claudeReadState

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var doc map[string]any
		if json.Unmarshal([]byte(line), &doc) != nil || doc == nil {
			continue
		}
		typ, _ := doc["type"].(string)
		switch typ {
		case "system":
			sub, _ := doc["subtype"].(string)
			if sub == "init" {
				sid, _ := doc["session_id"].(string)
				mod, _ := doc["model"].(string)
				s.stateMu.Lock()
				if sid != "" {
					s.nativeID = sid
				}
				if mod != "" {
					s.model = mod
				}
				s.stateMu.Unlock()
				s.emit(AgentEvent{
					Type:            EventSessionReady,
					Harness:         KindClaudeCode,
					NativeSessionID: sid,
					ModelApplied:    mod,
				})
			}

		case "stream_event":
			evObj, _ := doc["event"].(map[string]any)
			if evObj == nil {
				continue
			}
			s.handleClaudeStreamEvent(doc, evObj, &st)

		case "summary", "custom-title":
			if title := strings.TrimSpace(firstStringVal(doc, "customTitle", "summary", "title")); title != "" {
				s.emit(AgentEvent{
					Type:   EventTitleUpdated,
					TurnID: s.currentTurnID(),
					Title:  title,
				})
			}

		case "assistant":
			s.handleClaudeAssistantDoc(doc, &st)

		case "user":
			s.handleClaudeUserDoc(doc)

		case "control_request":
			reqID, _ := doc["request_id"].(string)
			reqObj, _ := doc["request"].(map[string]any)
			if reqObj == nil {
				continue
			}
			if sub, _ := reqObj["subtype"].(string); sub == "can_use_tool" {
				toolName, _ := reqObj["tool_name"].(string)
				s.stateMu.Lock()
				autoApprove := s.permMode == PermAuto
				if !autoApprove {
					s.permInputs[reqID] = reqObj["input"]
				}
				s.stateMu.Unlock()
				if autoApprove {
					origInput := reqObj["input"]
					if origInput == nil {
						origInput = map[string]any{}
					}
					_ = s.writeJSONLine(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response": map[string]any{
								"behavior":     "allow",
								"updatedInput": origInput,
							},
						},
					})
					continue
				}
				srv, cleanTool := ParseMCPToolName(toolName)
				sum := SummarizeToolCall(cleanTool, "", srv, reqObj["input"])
				cmdOrPath := sum.RawInput
				if cmdOrPath == "" {
					cmdOrPath = sum.InputSummary
				}
				var agentPath []string
				if parentID, _ := doc["parent_tool_use_id"].(string); parentID != "" {
					agentPath = []string{parentID}
				}
				s.emit(AgentEvent{
					Type:          EventPermissionRequest,
					TurnID:        s.currentTurnID(),
					AgentPath:     agentPath,
					RequestID:     reqID,
					ToolName:      toolName,
					CommandOrPath: TruncatePreview(cmdOrPath, 512),
				})
			}

		case "control_cancel_request":
			reqID, _ := doc["request_id"].(string)
			reason, _ := doc["reason"].(string)
			s.stateMu.Lock()
			delete(s.permInputs, reqID)
			s.stateMu.Unlock()
			s.emit(AgentEvent{
				Type:      EventPermissionCancelled,
				TurnID:    s.currentTurnID(),
				RequestID: reqID,
				Reason:    reason,
			})

		case "result":
			stopReason, _ := doc["stop_reason"].(string)
			usage := parseClaudeUsage(doc["usage"])
			mod, _ := doc["model"].(string)
			isErr, _ := doc["is_error"].(bool)
			var errMsg string
			if isErr {
				errMsg = extractClaudeResultError(doc)
				if !strings.HasPrefix(stopReason, "error:") {
					stopReason = "error: " + errMsg
				}
			}
			s.stateMu.Lock()
			tid := s.turnID
			s.inTurn = false
			s.stateMu.Unlock()
			s.emit(AgentEvent{
				Type:           EventTurnComplete,
				TurnID:         tid,
				ModelApplied:   mod,
				MergedThinking: st.thinkBuf.String(),
				MergedText:     st.textBuf.String(),
				StopReason:     stopReason,
				IsError:        isErr,
				ErrorMsg:       errMsg,
				Usage:          usage,
			})
			st.resetTurn()
		}
	}
}

func resolveClaudeStreamAgentPath(doc, evObj map[string]any, st *claudeReadState, evType string) []string {
	if rawParent, hasKey := doc["parent_tool_use_id"]; hasKey {
		parentID, _ := rawParent.(string)
		if evType == "message_start" {
			st.activeParentID = parentID
		}
		if parentID != "" {
			return []string{parentID}
		}
		return nil
	}
	if rawParent, hasKey := evObj["parent_tool_use_id"]; hasKey {
		parentID, _ := rawParent.(string)
		if evType == "message_start" {
			st.activeParentID = parentID
		}
		if parentID != "" {
			return []string{parentID}
		}
		return nil
	}
	if evType == "message_start" {
		st.activeParentID = ""
		return nil
	}
	if st.activeParentID != "" {
		return []string{st.activeParentID}
	}
	return nil
}

func (s *claudeSession) handleClaudeStreamEvent(doc, evObj map[string]any, st *claudeReadState) {
	evType, _ := evObj["type"].(string)
	tid := s.currentTurnID()
	agentPath := resolveClaudeStreamAgentPath(doc, evObj, st, evType)
	switch evType {
	case "message_start":
		st.stepSawTextDelta = false
		st.stepSawThinkDelta = false
		if msg, ok := evObj["message"].(map[string]any); ok {
			if id, _ := msg["id"].(string); id != "" {
				st.activeMsgID = id
			}
			if mod, _ := msg["model"].(string); mod != "" {
				s.emit(AgentEvent{
					Type:         EventRuntimeState,
					TurnID:       tid,
					AgentPath:    agentPath,
					MessageID:    st.activeMsgID,
					ModelApplied: mod,
				})
			}
		}
	case "content_block_start":
		cb, _ := evObj["content_block"].(map[string]any)
		if cb == nil {
			return
		}
		switch cb["type"] {
		case "thinking":
			s.emit(AgentEvent{
				Type:         EventThinkingDelta,
				TurnID:       tid,
				AgentPath:    agentPath,
				MessageID:    st.activeMsgID,
				ThinkingKind: "empty",
			})
		case "redacted_thinking":
			s.emit(AgentEvent{
				Type:         EventThinkingDelta,
				TurnID:       tid,
				AgentPath:    agentPath,
				MessageID:    st.activeMsgID,
				ThinkingKind: "redacted",
			})
		case "tool_use":
			callID, _ := cb["id"].(string)
			rawName, _ := cb["name"].(string)
			srv, tool := ParseMCPToolName(rawName)
			sum := SummarizeToolCall(tool, "", srv, nil)
			s.emit(AgentEvent{
				Type:      EventToolUseStart,
				TurnID:    tid,
				AgentPath: agentPath,
				MessageID: st.activeMsgID,
				CallID:    callID,
				MCPServer: srv,
				ToolKind:  sum.Kind,
				ToolName:  sum.ToolName,
			})
		}
	case "content_block_delta":
		deltaObj, _ := evObj["delta"].(map[string]any)
		if deltaObj == nil {
			return
		}
		switch deltaObj["type"] {
		case "text_delta":
			if txt, _ := deltaObj["text"].(string); txt != "" {
				st.stepSawTextDelta = true
				st.textBuf.WriteString(txt)
				s.emit(AgentEvent{
					Type:      EventTextDelta,
					TurnID:    tid,
					AgentPath: agentPath,
					MessageID: st.activeMsgID,
					Delta:     txt,
				})
			}
		case "thinking_delta":
			if th, _ := deltaObj["thinking"].(string); th != "" {
				st.stepSawThinkDelta = true
				st.thinkBuf.WriteString(th)
				s.emit(AgentEvent{
					Type:         EventThinkingDelta,
					TurnID:       tid,
					AgentPath:    agentPath,
					MessageID:    st.activeMsgID,
					ThinkingKind: "text",
					Delta:        th,
				})
			}
		}
	}
}

func (s *claudeSession) handleClaudeAssistantDoc(doc map[string]any, st *claudeReadState) {
	msg, _ := doc["message"].(map[string]any)
	if msg == nil {
		return
	}
	if id, _ := msg["id"].(string); id != "" {
		if id != st.activeMsgID {
			st.activeMsgID = id
			st.stepSawTextDelta = false
			st.stepSawThinkDelta = false
		}
	}
	var agentPath []string
	if parentID, _ := doc["parent_tool_use_id"].(string); parentID != "" {
		agentPath = []string{parentID}
	}
	tid := s.currentTurnID()
	hadTextDelta := st.stepSawTextDelta
	hadThinkDelta := st.stepSawThinkDelta
	emittedText := false
	emittedThink := false
	content, _ := msg["content"].([]any)
	for _, rawBlock := range content {
		blk, _ := rawBlock.(map[string]any)
		if blk == nil {
			continue
		}
		switch blk["type"] {
		case "text":
			if txt, _ := blk["text"].(string); txt != "" && !hadTextDelta {
				emittedText = true
				st.textBuf.WriteString(txt)
				s.emit(AgentEvent{
					Type:      EventTextDelta,
					TurnID:    tid,
					AgentPath: agentPath,
					MessageID: st.activeMsgID,
					Delta:     txt,
				})
			}
		case "thinking":
			if th, _ := blk["thinking"].(string); th != "" && !hadThinkDelta {
				emittedThink = true
				st.thinkBuf.WriteString(th)
				s.emit(AgentEvent{
					Type:         EventThinkingDelta,
					TurnID:       tid,
					AgentPath:    agentPath,
					MessageID:    st.activeMsgID,
					ThinkingKind: "text",
					Delta:        th,
				})
			}
		case "redacted_thinking":
			s.emit(AgentEvent{
				Type:         EventThinkingDelta,
				TurnID:       tid,
				AgentPath:    agentPath,
				MessageID:    st.activeMsgID,
				ThinkingKind: "redacted",
			})
		case "tool_use":
			callID, _ := blk["id"].(string)
			rawName, _ := blk["name"].(string)
			srv, tool := ParseMCPToolName(rawName)
			sum := SummarizeToolCall(tool, "", srv, blk["input"])
			s.emit(AgentEvent{
				Type:         EventToolUseStart,
				TurnID:       tid,
				AgentPath:    agentPath,
				MessageID:    st.activeMsgID,
				CallID:       callID,
				MCPServer:    srv,
				ToolKind:     sum.Kind,
				ToolName:     sum.ToolName,
				InputSummary: sum.InputSummary,
				RawInput:     sum.RawInput,
			})
		}
	}
	if emittedText {
		st.stepSawTextDelta = true
	}
	if emittedThink {
		st.stepSawThinkDelta = true
	}
}

func extractClaudeResultError(doc map[string]any) string {
	if msg := firstStringVal(doc, "result", "error", "message"); msg != "" {
		return msg
	}
	if errs, ok := doc["errors"].([]any); ok && len(errs) > 0 {
		var parts []string
		for _, e := range errs {
			switch v := e.(type) {
			case string:
				if trimmed := strings.TrimSpace(v); trimmed != "" {
					parts = append(parts, trimmed)
				}
			case map[string]any:
				if m := firstStringVal(v, "message", "error", "detail"); m != "" {
					parts = append(parts, m)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	if sub := firstStringVal(doc, "subtype", "stop_reason"); sub != "" {
		return sub
	}
	return "claude CLI reported an error"
}

func (s *claudeSession) handleClaudeUserDoc(doc map[string]any) {
	msg, _ := doc["message"].(map[string]any)
	if msg == nil {
		return
	}
	var agentPath []string
	if parentID, _ := doc["parent_tool_use_id"].(string); parentID != "" {
		agentPath = []string{parentID}
	}
	tid := s.currentTurnID()
	content, _ := msg["content"].([]any)
	for _, rawBlock := range content {
		blk, _ := rawBlock.(map[string]any)
		if blk == nil || blk["type"] != "tool_result" {
			continue
		}
		callID, _ := blk["tool_use_id"].(string)
		isErr, _ := blk["is_error"].(bool)
		var outStr string
		switch c := blk["content"].(type) {
		case string:
			outStr = c
		default:
			if b, err := json.Marshal(c); err == nil {
				outStr = string(b)
			}
		}
		s.emit(AgentEvent{
			Type:          EventToolResult,
			TurnID:        tid,
			AgentPath:     agentPath,
			CallID:        callID,
			IsError:       isErr,
			OutputPreview: TruncatePreview(outStr, MaxToolPreviewBytes),
		})
	}
}

func parseClaudeUsage(raw any) *TokenUsage {
	return parseTokenUsageMap(raw, tokenUsageKeys{
		Input:      []string{"input_tokens"},
		Output:     []string{"output_tokens"},
		CacheRead:  []string{"cache_read_input_tokens"},
		CacheWrite: []string{"cache_creation_input_tokens"},
	})
}
