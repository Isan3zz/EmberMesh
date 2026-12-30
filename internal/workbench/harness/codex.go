package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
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
	return detectBinaryVersion(ctx, KindCodex, d.binary(), true)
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

	stream := newEventStream(128)
	s := &codexSession{
		pg:           pg,
		stdin:        stdin,
		rpc:          newJSONRPCConn(stdin, stream.Done(), "rpc", "codex session closed"),
		workDir:      opts.WorkDir,
		stderrBuf:    stderrBuf,
		gatewayToken: opts.GatewayToken,
		waitDone:     make(chan struct{}),
		stream:       stream,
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

type codexSession struct {
	pg           *procutil.ProcessGroup
	stdin        io.WriteCloser
	rpc          *jsonRPCConn
	workDir      string
	stderrBuf    *stderrTailBuffer
	gatewayToken string
	waitDone     chan struct{}
	stream       *eventStream

	permMu  sync.Mutex
	stateMu sync.Mutex

	permRequests map[string]json.RawMessage // requestID -> raw JSON-RPC id
	permMode     PermissionMode
	nativeID     string
	nativeTurnID string
	turnIDReady  chan struct{}
	model        string
	effort       string
	turnID       string
	inTurn       bool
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
	return s.rpc.writeJSON(payload)
}

func (s *codexSession) callRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return s.rpc.callRPC(ctx, method, params)
}

func (s *codexSession) signalTurnIDReadyLocked() {
	if s.turnIDReady != nil {
		close(s.turnIDReady)
		s.turnIDReady = nil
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
	s.inTurn = true
	s.signalTurnIDReadyLocked()
	s.turnIDReady = make(chan struct{})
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
	if err != nil {
		s.stateMu.Lock()
		s.inTurn = false
		s.signalTurnIDReadyLocked()
		s.stateMu.Unlock()
		// Close out the already-emitted EventTurnStart with an error completion so the UI never sticks streaming.
		s.emit(AgentEvent{
			Type:       EventTurnComplete,
			TurnID:     input.TurnID,
			IsError:    true,
			ErrorMsg:   err.Error(),
			StopReason: "error: " + err.Error(),
		})
		return err
	}
	if ntid := extractCodexTurnID(res); ntid != "" {
		s.stateMu.Lock()
		s.nativeTurnID = ntid
		s.signalTurnIDReadyLocked()
		s.stateMu.Unlock()
	}
	return nil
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
	s.permMu.Lock()
	rawID, ok := s.permRequests[dec.RequestID]
	delete(s.permRequests, dec.RequestID)
	s.permMu.Unlock()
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
	s.permMu.Lock()
	pendingPerms := make(map[string]json.RawMessage, len(s.permRequests))
	for reqID, rawID := range s.permRequests {
		pendingPerms[reqID] = rawID
		delete(s.permRequests, reqID)
	}
	s.permMu.Unlock()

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
	readyCh := s.turnIDReady
	s.stateMu.Unlock()

	if nativeTurn == "" && readyCh != nil {
		waitTimer := time.NewTimer(400 * time.Millisecond)
		defer waitTimer.Stop()
		select {
		case <-readyCh:
			s.stateMu.Lock()
			nativeTurn = s.nativeTurnID
			s.stateMu.Unlock()
		case <-ctx.Done():
			return ctx.Err()
		case <-s.stream.Done():
			return errors.New("codex session closed")
		case <-waitTimer.C:
			s.stateMu.Lock()
			nativeTurn = s.nativeTurnID
			s.stateMu.Unlock()
		}
	}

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
	s.inTurn = false
	s.signalTurnIDReadyLocked()
	s.stateMu.Unlock()

	s.rpc.failAllPendingRPC("codex session closed")
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.pg != nil {
		return s.pg.Kill()
	}
	return nil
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

type codexReadState struct {
	textBuf               strings.Builder
	thinkBuf              strings.Builder
	sawTextDelta          map[string]bool
	sawThinkDelta         map[string]bool
	currentReasoningID    string
	currentAgentMessageID string
}

func newCodexReadState() *codexReadState {
	return &codexReadState{
		sawTextDelta:  make(map[string]bool),
		sawThinkDelta: make(map[string]bool),
	}
}

func (st *codexReadState) resetTurn() {
	st.textBuf.Reset()
	st.thinkBuf.Reset()
	clear(st.sawTextDelta)
	clear(st.sawThinkDelta)
	st.currentReasoningID = ""
	st.currentAgentMessageID = ""
}

func (s *codexSession) readLoop(stdout io.Reader) {
	defer func() {
		s.stateMu.Lock()
		s.inTurn = false
		s.signalTurnIDReadyLocked()
		s.stateMu.Unlock()
		s.rpc.failAllPendingRPC("codex process exited")

		waitErr := s.pg.Wait()
		close(s.waitDone)
		code, reason := exitStatusFromWaitErr(waitErr, s.stderrBuf, s.gatewayToken)
		s.emit(AgentEvent{
			Type:     EventExited,
			ExitCode: &code,
			Reason:   reason,
		})
		s.stream.Close()
	}()

	scanner := newNDJSONScanner(stdout)
	st := newCodexReadState()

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
			s.rpc.resolvePendingRPC(msg)
			continue
		}

		s.handleNotificationOrRequest(msg, st)
	}
}

func (s *codexSession) handleNotificationOrRequest(msg rpcMessage, st *codexReadState) {
	var params map[string]any
	_ = json.Unmarshal(msg.Params, &params)
	tid := s.currentTurnID()

	switch msg.Method {
	case "turn/started":
		if ntid := extractCodexTurnIDFromMap(params); ntid != "" {
			s.stateMu.Lock()
			s.nativeTurnID = ntid
			s.signalTurnIDReadyLocked()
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
			itemKey := msgID
			if itemKey == "" {
				itemKey = st.currentAgentMessageID
			}
			st.sawTextDelta[itemKey] = true
			if msgID != "" {
				st.sawTextDelta[msgID] = true
			}
			st.textBuf.WriteString(delta)
			s.emit(AgentEvent{
				Type:      EventTextDelta,
				TurnID:    tid,
				MessageID: msgID,
				Delta:     delta,
			})
		}

	case "item/reasoning/summaryPartAdded":
		if st.thinkBuf.Len() > 0 && !strings.HasSuffix(st.thinkBuf.String(), "\n\n") {
			st.thinkBuf.WriteString("\n\n")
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
			itemKey := msgID
			if itemKey == "" {
				itemKey = st.currentReasoningID
			}
			st.sawThinkDelta[itemKey] = true
			if msgID != "" {
				st.sawThinkDelta[msgID] = true
			}
			st.thinkBuf.WriteString(delta)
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
			st.currentReasoningID = msgID
			s.emit(AgentEvent{
				Type:         EventThinkingDelta,
				TurnID:       tid,
				MessageID:    msgID,
				ThinkingKind: "empty",
			})
			return
		}
		if itemType == "agentMessage" {
			msgID, _ := item["id"].(string)
			st.currentAgentMessageID = msgID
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
			if !st.sawThinkDelta[msgID] {
				parts := extractCodexReasoningParts(item)
				if len(parts) > 0 {
					joined := strings.Join(parts, "\n")
					if st.thinkBuf.Len() > 0 && !strings.HasSuffix(st.thinkBuf.String(), "\n\n") {
						joined = "\n\n" + joined
					}
					st.sawThinkDelta[msgID] = true
					st.thinkBuf.WriteString(joined)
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
		if itemType == "agentMessage" {
			msgID, _ := item["id"].(string)
			if !st.sawTextDelta[msgID] {
				if txt := extractCodexAgentMessageText(item); txt != "" {
					st.sawTextDelta[msgID] = true
					st.textBuf.WriteString(txt)
					s.emit(AgentEvent{
						Type:      EventTextDelta,
						TurnID:    tid,
						MessageID: msgID,
						Delta:     txt,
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
		reqID := rpcIDKey(msg.ID)
		s.permMu.Lock()
		s.permRequests[reqID] = append(json.RawMessage(nil), msg.ID...)
		s.permMu.Unlock()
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
		s.permMu.Lock()
		delete(s.permRequests, reqID)
		s.permMu.Unlock()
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
		errObj := params["error"]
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
			if errObj == nil {
				errObj = turnObj["error"]
			}
		}
		var isErr bool
		var errMsg string
		if strings.EqualFold(stopReason, "failed") || errObj != nil {
			isErr = true
			errMsg = extractCodexTurnError(errObj, stopReason)
			if !strings.HasPrefix(stopReason, "error:") {
				stopReason = "error: " + errMsg
			}
		}
		usage := parseCodexUsage(usageRaw)
		s.stateMu.Lock()
		s.nativeTurnID = ""
		s.inTurn = false
		s.signalTurnIDReadyLocked()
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

func extractCodexReasoningParts(item map[string]any) []string {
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
	}
	return parts
}

func extractCodexAgentMessageText(item map[string]any) string {
	if txt, _ := item["text"].(string); txt != "" {
		return txt
	}
	if rawContent, ok := item["content"].([]any); ok {
		var b strings.Builder
		for _, entry := range rawContent {
			switch v := entry.(type) {
			case string:
				b.WriteString(v)
			case map[string]any:
				if t, _ := v["text"].(string); t != "" {
					b.WriteString(t)
				}
			}
		}
		return b.String()
	}
	if txt, _ := item["content"].(string); txt != "" {
		return txt
	}
	return ""
}

func extractCodexTurnError(raw any, fallbackStatus string) string {
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	case map[string]any:
		if msg := firstStringVal(v, "message", "error", "detail"); msg != "" {
			return msg
		}
	}
	if strings.TrimSpace(fallbackStatus) != "" {
		return strings.TrimSpace(fallbackStatus)
	}
	return "codex turn failed"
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
	return parseTokenUsageMap(raw, tokenUsageKeys{
		Input:         []string{"inputTokens", "input_tokens"},
		Output:        []string{"outputTokens", "output_tokens"},
		Reasoning:     []string{"reasoningOutputTokens", "reasoning_tokens"},
		CacheRead:     []string{"cachedInputTokens", "cache_read_tokens"},
		ContextUsed:   []string{"contextUsed", "totalTokens"},
		ContextWindow: []string{"modelContextWindow", "context_window"},
	})
}
