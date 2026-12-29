package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"embermesh/internal/workbench/procutil"
)

// CodexDriver spawns and controls OpenAI Codex CLI via JSON-RPC 2.0 `codex app-server`.
// Per TECH_SPEC_WORKBENCH §4.3: --config flags precede `app-server` and the session token is
// passed strictly via EMBERMESH_LOCAL_TOKEN env var (never plaintext in CLI arguments).
type CodexDriver struct {
	BinaryPath string
	ExtraArgs  []string
}

func NewCodexDriver() *CodexDriver {
	return &CodexDriver{BinaryPath: "codex"}
}

func (d *CodexDriver) Kind() HarnessKind { return KindCodex }

func (d *CodexDriver) binary() string {
	if strings.TrimSpace(d.BinaryPath) != "" {
		return d.BinaryPath
	}
	return "codex"
}

func (d *CodexDriver) Detect(ctx context.Context) BinaryStatus {
	resolved, err := ResolveBinary(KindCodex, d.binary())
	if err != nil {
		return BinaryStatus{Kind: KindCodex, Available: false, Error: err.Error()}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, resolved, "--version")
	procutil.HideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return BinaryStatus{Kind: KindCodex, Available: true, Path: resolved, Error: err.Error()}
	}
	return BinaryStatus{
		Kind:      KindCodex,
		Available: true,
		Path:      resolved,
		Version:   strings.TrimSpace(string(out)),
	}
}

func (d *CodexDriver) StartSession(ctx context.Context, opts StartOptions) (SessionHandle, error) {
	if strings.TrimSpace(opts.SessionID) == "" {
		return nil, errors.New("codex: session_id is required")
	}
	resolvedBin, err := ResolveBinary(KindCodex, d.binary())
	if err != nil {
		return nil, err
	}

	baseURL := strings.TrimRight(opts.GatewayBaseURL, "/") + "/_s/" + opts.SessionID + "/v1"

	args := append([]string(nil), d.ExtraArgs...)
	args = append(args,
		"--config", `model_provider="embermesh"`,
		"--config", `model_providers.embermesh.name="EmberMesh"`,
		"--config", fmt.Sprintf(`model_providers.embermesh.base_url=%q`, baseURL),
		"--config", `model_providers.embermesh.wire_api="responses"`,
		"--config", `model_providers.embermesh.supports_websockets=false`,
		"--config", `model_providers.embermesh.env_key="EMBERMESH_LOCAL_TOKEN"`,
		"--config", `model_reasoning_summary="auto"`,
		"app-server",
	)

	cmd := exec.CommandContext(context.Background(), resolvedBin, args...)
	if opts.WorkDir != "" {
		cmd.Dir = opts.WorkDir
	}

	overrides := map[string]string{
		"EMBERMESH_LOCAL_TOKEN": opts.GatewayToken,
	}
	for k, v := range opts.ExtraEnv {
		overrides[k] = v
	}
	// Scrub host OPENAI_BASE_URL / OPENAI_API_KEY so Codex cannot bypass EmberMesh gateway.
	cmd.Env = ScrubEnv(os.Environ(), []string{"OPENAI_BASE_URL", "OPENAI_API_KEY"}, overrides)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrBuf := newStderrTailBuffer(defaultStderrTailBytes)
	cmd.Stderr = stderrBuf

	pg, err := procutil.StartInTree(cmd)
	if err != nil {
		return nil, fmt.Errorf("codex: start process: %w", err)
	}

	s := &codexSession{
		pg:           pg,
		stdin:        stdin,
		workDir:      opts.WorkDir,
		stderrBuf:    stderrBuf,
		gatewayToken: opts.GatewayToken,
		waitDone:     make(chan struct{}),
		stream:       newEventStream(128),
		pendingRPC:   make(map[string]chan rpcMessage),
		permRequests: make(map[string]json.RawMessage),
		permMode:     opts.PermissionMode,
		model:        opts.Model,
		effort:       strings.TrimSpace(opts.Effort),
		nativeID:     opts.ResumeNativeID,
	}

	go s.readLoop(stdout)

	// Handshake: initialize -> thread/start (or thread/resume).
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if _, err := s.callRPC(initCtx, "initialize", map[string]any{
		"clientInfo": map[string]string{
			"name":    "embermesh-studio",
			"version": "0.2.0",
		},
	}); err != nil {
		_ = s.Close()
		if diag := s.waitStderrDiag(); diag != "" {
			return nil, fmt.Errorf("codex: initialize failed: %w (stderr: %s)", err, diag)
		}
		return nil, fmt.Errorf("codex: initialize failed: %w", err)
	}

	method := "thread/start"
	params := map[string]any{
		"cwd":            opts.WorkDir,
		"sandbox":        codexThreadSandbox(opts.PermissionMode),
		"approvalPolicy": codexApprovalPolicy(opts.PermissionMode),
	}
	if strings.TrimSpace(opts.ResumeNativeID) != "" {
		method = "thread/resume"
		params["threadId"] = strings.TrimSpace(opts.ResumeNativeID)
	}
	res, err := s.callRPC(initCtx, method, params)
	if err != nil {
		_ = s.Close()
		if diag := s.waitStderrDiag(); diag != "" {
			return nil, fmt.Errorf("codex: %s failed: %w (stderr: %s)", method, err, diag)
		}
		return nil, fmt.Errorf("codex: %s failed: %w", method, err)
	}

	var startResp struct {
		ThreadID string `json:"threadId"`
		Thread   struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	_ = json.Unmarshal(res, &startResp)
	tid := startResp.ThreadID
	if tid == "" {
		tid = startResp.Thread.ID
	}
	s.stateMu.Lock()
	if tid != "" {
		s.nativeID = tid
	}
	if startResp.Model != "" && s.model == "" {
		s.model = startResp.Model
	}
	modApplied := startResp.Model
	if modApplied == "" {
		modApplied = s.model
	}
	s.stateMu.Unlock()

	s.emit(AgentEvent{
		Type:            EventSessionReady,
		Harness:         KindCodex,
		NativeSessionID: tid,
		ModelApplied:    modApplied,
	})

	return s, nil
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type codexSession struct {
	pg           *procutil.ProcessGroup
	stdin        io.WriteCloser
	workDir      string
	stderrBuf    *stderrTailBuffer
	gatewayToken string
	waitDone     chan struct{}
	stream       *eventStream

	writeMu sync.Mutex
	rpcMu   sync.Mutex
	stateMu sync.Mutex

	rpcSeq       atomic.Uint64
	pendingRPC   map[string]chan rpcMessage
	permRequests map[string]json.RawMessage // requestID -> raw JSON-RPC id
	permMode     PermissionMode
	nativeID     string
	nativeTurnID string
	model        string
	effort       string
	turnID       string
	closed       bool
}

func (s *codexSession) Events() <-chan AgentEvent { return s.stream.Events() }

func (s *codexSession) NativeSessionID() string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.nativeID
}

func (s *codexSession) emit(ev AgentEvent) {
	s.stream.Emit(ev)
}

func (s *codexSession) writeJSON(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.stdin.Write(raw)
	return err
}

func (s *codexSession) callRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	idNum := s.rpcSeq.Add(1)
	idKey := fmt.Sprintf("%d", idNum)
	ch := make(chan rpcMessage, 1)

	s.rpcMu.Lock()
	s.pendingRPC[idKey] = ch
	s.rpcMu.Unlock()

	defer func() {
		s.rpcMu.Lock()
		delete(s.pendingRPC, idKey)
		s.rpcMu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      idNum,
		"method":  method,
		"params":  params,
	}
	if err := s.writeJSON(req); err != nil {
		return nil, err
	}

	select {
	case msg := <-ch:
		if msg.Error != nil {
			return nil, fmt.Errorf("rpc %s (%d): %s", method, msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.stream.Done():
		return nil, errors.New("codex session closed")
	}
}

func codexApprovalPolicy(mode PermissionMode) string {
	switch mode {
	case PermAsk:
		return "untrusted"
	case PermAuto:
		return "never"
	default:
		return "on-request"
	}
}

func codexThreadSandbox(mode PermissionMode) string {
	if mode == PermAuto {
		return "danger-full-access"
	}
	return "workspace-write"
}

func codexTurnSandboxPolicy(mode PermissionMode) map[string]any {
	if mode == PermAuto {
		return map[string]any{"type": "dangerFullAccess"}
	}
	return map[string]any{"type": "workspaceWrite", "networkAccess": true}
}

func (s *codexSession) SendPrompt(ctx context.Context, input PromptInput) error {
	prepared, err := prepareAttachments(input.Attachments, false)
	if err != nil {
		return err
	}

	s.stateMu.Lock()
	if strings.TrimSpace(input.Model) != "" {
		s.model = strings.TrimSpace(input.Model)
	}
	if strings.TrimSpace(input.Effort) != "" {
		s.effort = strings.TrimSpace(input.Effort)
	}
	if input.PermissionMode != "" {
		s.permMode = input.PermissionMode
	}
	model := s.model
	effort := s.effort
	threadID := s.nativeID
	permMode := s.permMode
	s.turnID = input.TurnID
	s.nativeTurnID = ""
	s.stateMu.Unlock()

	s.emit(AgentEvent{
		Type:     EventTurnStart,
		TurnID:   input.TurnID,
		UserText: input.Text,
	})

	combinedText := formatNonImageAttachmentsText(input.Text, prepared)
	turnInput := make([]map[string]any, 0, 1+len(prepared))
	hasImages := false
	for _, item := range prepared {
		if item.IsImage {
			hasImages = true
			break
		}
	}
	if strings.TrimSpace(combinedText) != "" || !hasImages {
		turnInput = append(turnInput, map[string]any{"type": "text", "text": combinedText})
	}
	for _, item := range prepared {
		if item.IsImage {
			turnInput = append(turnInput, map[string]any{"type": "localImage", "path": item.Path})
		}
	}

	params := map[string]any{
		"threadId":       threadID,
		"input":          turnInput,
		"approvalPolicy": codexApprovalPolicy(permMode),
		"sandboxPolicy":  codexTurnSandboxPolicy(permMode),
		"summary":        "auto",
	}
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}

	res, err := s.callRPC(ctx, "turn/start", params)
	if err == nil {
		if ntid := extractCodexTurnID(res); ntid != "" {
			s.stateMu.Lock()
			s.nativeTurnID = ntid
			s.stateMu.Unlock()
		}
	}
	return err
}

// SetModel updates the active model in memory so the very next turn/start applies it with zero restart.
func (s *codexSession) SetModel(ctx context.Context, model string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if m := strings.TrimSpace(model); m != "" {
		s.stateMu.Lock()
		s.model = m
		s.stateMu.Unlock()
	}
	return nil
}

func (s *codexSession) RespondPermission(ctx context.Context, dec PermissionDecision) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.rpcMu.Lock()
	rawID, ok := s.permRequests[dec.RequestID]
	delete(s.permRequests, dec.RequestID)
	s.rpcMu.Unlock()
	if !ok {
		rawID = json.RawMessage(fmt.Sprintf("%q", dec.RequestID))
	}

	decision := "decline"
	if dec.Allow {
		if dec.Remember {
			decision = "acceptForSession"
		} else {
			decision = "accept"
		}
	}
	return s.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID,
		"result": map[string]any{
			"decision": decision,
		},
	})
}

func (s *codexSession) Interrupt(ctx context.Context) error {
	// Auto-decline any pending approval prompts so the CLI is unblocked before turn/interrupt.
	s.rpcMu.Lock()
	pendingPerms := make(map[string]json.RawMessage, len(s.permRequests))
	for reqID, rawID := range s.permRequests {
		pendingPerms[reqID] = rawID
		delete(s.permRequests, reqID)
	}
	s.rpcMu.Unlock()

	curTurn := s.currentTurnID()
	for reqID, rawID := range pendingPerms {
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      rawID,
			"result":  map[string]any{"decision": "decline"},
		})
		s.emit(AgentEvent{
			Type:      EventPermissionCancelled,
			TurnID:    curTurn,
			RequestID: reqID,
			Reason:    "interrupted",
		})
	}

	s.stateMu.Lock()
	tid := s.nativeID
	nativeTurn := s.nativeTurnID
	s.stateMu.Unlock()

	if nativeTurn == "" {
		deadline := time.NewTimer(400 * time.Millisecond)
		defer deadline.Stop()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for nativeTurn == "" {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-s.stream.Done():
				return errors.New("codex session closed")
			case <-deadline.C:
				goto sendInterrupt
			case <-ticker.C:
				s.stateMu.Lock()
				nativeTurn = s.nativeTurnID
				s.stateMu.Unlock()
			}
		}
	}

sendInterrupt:
	if nativeTurn == "" {
		return errors.New("codex: no active turnId to interrupt")
	}
	_, err := s.callRPC(ctx, "turn/interrupt", map[string]any{
		"threadId": tid,
		"turnId":   nativeTurn,
	})
	return err
}

func (s *codexSession) Close() error {
	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return nil
	}
	s.closed = true
	s.stateMu.Unlock()

	_ = s.stdin.Close()
	return s.pg.Kill()
}

func (s *codexSession) currentTurnID() string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.turnID
}

func (s *codexSession) waitStderrDiag() string {
	select {
	case <-s.waitDone:
	case <-time.After(300 * time.Millisecond):
	}
	return s.stderrBuf.Summary(s.gatewayToken)
}

func (s *codexSession) readLoop(stdout io.Reader) {
	defer func() {
		waitErr := s.pg.Wait()
		close(s.waitDone)
		code := 0
		reason := ""
		if waitErr != nil {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = 1
			}
			reason = appendStderrDiag(waitErr.Error(), s.stderrBuf.Summary(s.gatewayToken))
		}
		s.emit(AgentEvent{
			Type:     EventExited,
			ExitCode: &code,
			Reason:   reason,
		})
		s.stream.Close()
	}()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 8<<20)

	var textBuf, thinkBuf strings.Builder

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg rpcMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}

		// Response to a client->server RPC call (has ID and no Method).
		if len(msg.ID) > 0 && msg.Method == "" {
			key := strings.Trim(string(msg.ID), `" `)
			s.rpcMu.Lock()
			ch := s.pendingRPC[key]
			s.rpcMu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}

		s.handleNotificationOrRequest(msg, &textBuf, &thinkBuf)
	}
}

func (s *codexSession) handleNotificationOrRequest(msg rpcMessage, textBuf, thinkBuf *strings.Builder) {
	var params map[string]any
	_ = json.Unmarshal(msg.Params, &params)
	tid := s.currentTurnID()

	switch msg.Method {
	case "turn/started":
		if ntid := extractCodexTurnIDFromMap(params); ntid != "" {
			s.stateMu.Lock()
			s.nativeTurnID = ntid
			s.stateMu.Unlock()
		}

	case "thread/name/updated":
		if title := strings.TrimSpace(firstStringVal(params, "threadName", "name", "title")); title != "" {
			s.emit(AgentEvent{
				Type:   EventTitleUpdated,
				TurnID: tid,
				Title:  title,
			})
		}

	case "item/agentMessage/delta":
		delta, _ := params["delta"].(string)
		msgID, _ := params["itemId"].(string)
		if delta != "" {
			textBuf.WriteString(delta)
			s.emit(AgentEvent{
				Type:      EventTextDelta,
				TurnID:    tid,
				MessageID: msgID,
				Delta:     delta,
			})
		}

	case "item/reasoning/summaryPartAdded":
		if thinkBuf.Len() > 0 && !strings.HasSuffix(thinkBuf.String(), "\n\n") {
			thinkBuf.WriteString("\n\n")
			msgID, _ := params["itemId"].(string)
			s.emit(AgentEvent{
				Type:         EventThinkingDelta,
				TurnID:       tid,
				MessageID:    msgID,
				ThinkingKind: "text",
				Delta:        "\n\n",
			})
		}

	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		delta, _ := params["delta"].(string)
		msgID, _ := params["itemId"].(string)
		kind := "text"
		if delta == "" {
			kind = "empty"
		} else {
			thinkBuf.WriteString(delta)
		}
		s.emit(AgentEvent{
			Type:         EventThinkingDelta,
			TurnID:       tid,
			MessageID:    msgID,
			ThinkingKind: kind,
			Delta:        delta,
		})

	case "item/started":
		item, _ := params["item"].(map[string]any)
		if item == nil {
			return
		}
		itemType, _ := item["type"].(string)
		if itemType == "reasoning" {
			msgID, _ := item["id"].(string)
			s.emit(AgentEvent{
				Type:         EventThinkingDelta,
				TurnID:       tid,
				MessageID:    msgID,
				ThinkingKind: "empty",
			})
			return
		}
		if itemType == "commandExecution" || itemType == "fileChange" || itemType == "mcpToolCall" {
			callID, _ := item["id"].(string)
			toolName, _ := item["tool"].(string)
			if toolName == "" {
				toolName = itemType
			}
			mcpSrv, _ := item["server"].(string)
			rawArgs := any(item)
			if argsObj, ok := item["arguments"]; ok && argsObj != nil {
				rawArgs = argsObj
			}
			sum := SummarizeToolCall(toolName, "", mcpSrv, rawArgs)
			s.emit(AgentEvent{
				Type:         EventToolUseStart,
				TurnID:       tid,
				CallID:       callID,
				MCPServer:    mcpSrv,
				ToolKind:     sum.Kind,
				ToolName:     sum.ToolName,
				InputSummary: sum.InputSummary,
				RawInput:     sum.RawInput,
			})
		}

	case "item/completed":
		item, _ := params["item"].(map[string]any)
		if item == nil {
			return
		}
		itemType, _ := item["type"].(string)
		if itemType == "reasoning" {
			msgID, _ := item["id"].(string)
			if thinkBuf.Len() == 0 {
				var parts []string
				if rawSum, ok := item["summary"].([]any); ok {
					for _, entry := range rawSum {
						switch v := entry.(type) {
						case string:
							if strings.TrimSpace(v) != "" {
								parts = append(parts, v)
							}
						case map[string]any:
							if t, _ := v["text"].(string); strings.TrimSpace(t) != "" {
								parts = append(parts, t)
							}
						}
					}
				}
				if len(parts) == 0 {
					if rawContent, ok := item["content"].([]any); ok {
						for _, entry := range rawContent {
							if sVal, ok := entry.(string); ok && strings.TrimSpace(sVal) != "" {
								parts = append(parts, sVal)
							}
						}
					}
				}
				if len(parts) > 0 {
					joined := strings.Join(parts, "\n")
					thinkBuf.WriteString(joined)
					s.emit(AgentEvent{
						Type:         EventThinkingDelta,
						TurnID:       tid,
						MessageID:    msgID,
						ThinkingKind: "text",
						Delta:        joined,
					})
				} else if enc, _ := item["encrypted_content"].(string); enc != "" {
					s.emit(AgentEvent{
						Type:         EventThinkingDelta,
						TurnID:       tid,
						MessageID:    msgID,
						ThinkingKind: "redacted",
					})
				}
			}
			return
		}
		if itemType == "commandExecution" || itemType == "fileChange" || itemType == "mcpToolCall" {
			callID, _ := item["id"].(string)
			status, _ := item["status"].(string)
			output, _ := item["aggregatedOutput"].(string)
			if output == "" {
				output, _ = item["output"].(string)
			}
			output = FormatToolOutput(output)
			s.emit(AgentEvent{
				Type:          EventToolResult,
				TurnID:        tid,
				CallID:        callID,
				IsError:       strings.EqualFold(status, "failed") || strings.EqualFold(status, "declined"),
				OutputPreview: TruncatePreview(output, MaxToolPreviewBytes),
			})
		}

	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		s.stateMu.Lock()
		autoApprove := s.permMode == PermAuto
		s.stateMu.Unlock()
		if autoApprove {
			_ = s.writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"decision": "acceptForSession",
				},
			})
			return
		}
		reqID := strings.Trim(string(msg.ID), `" `)
		s.rpcMu.Lock()
		s.permRequests[reqID] = append(json.RawMessage(nil), msg.ID...)
		s.rpcMu.Unlock()
		toolName := "commandExecution"
		if strings.Contains(msg.Method, "fileChange") {
			toolName = "fileChange"
		}
		sum := SummarizeToolCall(toolName, "", "", params)
		cmdStr := sum.RawInput
		if cmdStr == "" {
			cmdStr = sum.InputSummary
		}
		s.emit(AgentEvent{
			Type:          EventPermissionRequest,
			TurnID:        tid,
			RequestID:     reqID,
			ToolName:      toolName,
			CommandOrPath: TruncatePreview(cmdStr, 512),
		})

	case "$/cancelRequest":
		reqID := strings.Trim(fmt.Sprintf("%v", params["id"]), `" `)
		s.rpcMu.Lock()
		delete(s.permRequests, reqID)
		s.rpcMu.Unlock()
		s.emit(AgentEvent{
			Type:      EventPermissionCancelled,
			TurnID:    tid,
			RequestID: reqID,
			Reason:    "cancelled_by_server",
		})

	case "thread/tokenUsage/updated":
		usage := parseCodexUsage(params)
		mod, _ := params["model"].(string)
		effort, _ := params["reasoningEffort"].(string)
		s.emit(AgentEvent{
			Type:         EventRuntimeState,
			TurnID:       tid,
			ModelApplied: mod,
			Effort:       effort,
			Usage:        usage,
		})

	case "turn/completed":
		usageRaw := params["usage"]
		mod, _ := params["model"].(string)
		stopReason, _ := params["status"].(string)
		if turnObj, ok := params["turn"].(map[string]any); ok && turnObj != nil {
			if usageRaw == nil {
				usageRaw = turnObj["usage"]
			}
			if mod == "" {
				mod, _ = turnObj["model"].(string)
			}
			if stopReason == "" {
				stopReason, _ = turnObj["status"].(string)
			}
		}
		usage := parseCodexUsage(usageRaw)
		s.stateMu.Lock()
		s.nativeTurnID = ""
		s.stateMu.Unlock()
		s.emit(AgentEvent{
			Type:           EventTurnComplete,
			TurnID:         tid,
			ModelApplied:   mod,
			MergedThinking: thinkBuf.String(),
			MergedText:     textBuf.String(),
			StopReason:     stopReason,
			Usage:          usage,
		})
		textBuf.Reset()
		thinkBuf.Reset()
	}
}

func extractCodexTurnID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return extractCodexTurnIDFromMap(m)
}

func extractCodexTurnIDFromMap(params map[string]any) string {
	if len(params) == 0 {
		return ""
	}
	if turnObj, ok := params["turn"].(map[string]any); ok && turnObj != nil {
		if id, _ := turnObj["id"].(string); strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id)
		}
	}
	if id, _ := params["turnId"].(string); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return ""
}

func parseCodexUsage(raw any) *TokenUsage {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return nil
	}
	u := &TokenUsage{}
	hasAny := false
	read := func(keys ...string) *int {
		for _, k := range keys {
			if v, exists := m[k]; exists {
				if f, ok := v.(float64); ok {
					hasAny = true
					n := int(f)
					return &n
				}
			}
		}
		return nil
	}
	u.Input = read("inputTokens", "input_tokens")
	u.Output = read("outputTokens", "output_tokens")
	u.Reasoning = read("reasoningOutputTokens", "reasoning_tokens")
	u.CacheRead = read("cachedInputTokens", "cache_read_tokens")
	u.ContextUsed = read("contextUsed", "totalTokens")
	u.ContextWindow = read("modelContextWindow", "context_window")
	if !hasAny {
		return nil
	}
	return u
}
