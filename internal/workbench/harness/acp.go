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
	"time"

	"embermesh/internal/workbench/procutil"
)

// ACPDriver implements the standard Agent Client Protocol (ACP v1, JSON-RPC 2.0 over stdio),
// serving both Google Antigravity CLI (`agy acp`) and any custom ACP-compatible Agent CLI.
type ACPDriver struct {
	DriverKind          HarnessKind
	Command             string
	Args                []string
	ExtraEnv            map[string]string
	ThoughtLevel        string
	CleanupPaths        []string
	OnSetModel          func(model string) error
	OnSetPermissionMode func(mode PermissionMode) error
}

func NewCustomACPDriver(command string, args []string, extraEnv map[string]string) *ACPDriver {
	return &ACPDriver{
		DriverKind: KindCustomACP,
		Command:    command,
		Args:       append([]string(nil), args...),
		ExtraEnv:   extraEnv,
	}
}

func (d *ACPDriver) Kind() HarnessKind {
	if d.DriverKind != "" {
		return d.DriverKind
	}
	return KindCustomACP
}

func (d *ACPDriver) Detect(ctx context.Context) BinaryStatus {
	cmdName := strings.TrimSpace(d.Command)
	if cmdName == "" {
		return BinaryStatus{Kind: d.Kind(), Available: false, Error: "command is empty"}
	}
	return detectBinaryVersion(ctx, d.Kind(), cmdName, false)
}

func (d *ACPDriver) StartSession(ctx context.Context, opts StartOptions) (SessionHandle, error) {
	return d.startWithCommand(ctx, opts, d.Command, d.Args, nil, nil)
}

func (d *ACPDriver) startWithCommand(
	ctx context.Context,
	opts StartOptions,
	binary string,
	args []string,
	envOverrides map[string]string,
	cleanupDirs []string,
) (SessionHandle, error) {
	if strings.TrimSpace(opts.SessionID) == "" {
		return nil, errors.New("acp: session_id is required")
	}
	if strings.TrimSpace(binary) == "" {
		cleanupAllPaths(cleanupDirs)
		return nil, errors.New("acp: command is required")
	}
	resolvedBin, err := ResolveBinary(d.Kind(), binary)
	if err != nil {
		cleanupAllPaths(cleanupDirs)
		return nil, err
	}

	sessionBase := strings.TrimRight(opts.GatewayBaseURL, "/") + "/_s/" + opts.SessionID
	cmd := exec.CommandContext(context.Background(), resolvedBin, args...)
	if opts.WorkDir != "" {
		cmd.Dir = opts.WorkDir
	}

	// Universal multi-provider gateway fallback env injection for third-party ACP agents.
	overrides := map[string]string{
		"ANTHROPIC_BASE_URL":     sessionBase,
		"ANTHROPIC_AUTH_TOKEN":   opts.GatewayToken,
		"OPENAI_BASE_URL":        sessionBase + "/v1",
		"OPENAI_API_KEY":         opts.GatewayToken,
		"GOOGLE_GEMINI_BASE_URL": sessionBase,
		"GEMINI_API_KEY":         opts.GatewayToken,
	}
	for k, v := range d.ExtraEnv {
		overrides[k] = v
	}
	for k, v := range envOverrides {
		overrides[k] = v
	}
	for k, v := range opts.ExtraEnv {
		overrides[k] = v
	}
	cmd.Env = ScrubEnv(os.Environ(), []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN",
		"OPENAI_API_KEY", "OPENAI_BASE_URL",
		"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL",
	}, overrides)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cleanupAllPaths(cleanupDirs)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cleanupAllPaths(cleanupDirs)
		return nil, err
	}
	stderrBuf := newStderrTailBuffer(defaultStderrTailBytes)
	cmd.Stderr = stderrBuf

	pg, err := procutil.StartInTree(cmd)
	if err != nil {
		cleanupAllPaths(cleanupDirs)
		return nil, fmt.Errorf("acp: start %s: %w", binary, err)
	}

	thoughtLevel := strings.TrimSpace(opts.Effort)
	if thoughtLevel == "" {
		thoughtLevel = strings.TrimSpace(d.ThoughtLevel)
	}
	sessCtx, sessCancel := context.WithCancel(context.Background())
	stream := newEventStream(128)
	s := &acpSession{
		kind:          d.Kind(),
		pg:            pg,
		stdin:         stdin,
		rpc:           newJSONRPCConn(stdin, stream.Done(), "acp", "acp session closed"),
		workDir:       opts.WorkDir,
		stderrBuf:     stderrBuf,
		gatewayToken:  opts.GatewayToken,
		waitDone:      make(chan struct{}),
		sessCtx:       sessCtx,
		sessCancel:    sessCancel,
		stream:        stream,
		permRequests:  make(map[string]acpPermRequest),
		fsPermWaiters: make(map[string]acpFSPermWaiter),
		permMode:      opts.PermissionMode,
		model:         strings.TrimSpace(opts.Model),
		thoughtLevel:  thoughtLevel,
		cleanupDirs:   cleanupDirs,
		onSetModel:    d.OnSetModel,
		onSetPermMode: d.OnSetPermissionMode,
	}

	go s.readLoop(stdout)

	initCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	// 1. ACP v1 initialize handshake
	initRes, err := s.callRPC(initCtx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]bool{
				"readTextFile":  true,
				"writeTextFile": true,
			},
		},
		"clientInfo": map[string]string{
			"name":    "embermesh-studio",
			"version": "0.2.0",
		},
	})
	if err != nil {
		_ = s.Close()
		if diag := s.waitStderrDiag(); diag != "" {
			return nil, fmt.Errorf("acp initialize: %w (stderr: %s)", err, diag)
		}
		return nil, fmt.Errorf("acp initialize: %w", err)
	}

	// 2. session/resume (fallback to session/new on -32002 session not found) or session/new
	var sessRes json.RawMessage
	if strings.TrimSpace(opts.ResumeNativeID) != "" {
		res, rErr := s.callRPC(initCtx, "session/resume", map[string]any{
			"sessionId": strings.TrimSpace(opts.ResumeNativeID),
			"cwd":       opts.WorkDir,
		})
		if rErr == nil {
			sessRes = res
		}
	}
	if len(sessRes) == 0 {
		res, nErr := s.callRPC(initCtx, "session/new", map[string]any{
			"cwd":        opts.WorkDir,
			"mcpServers": []any{},
		})
		if nErr != nil {
			_ = s.Close()
			if diag := s.waitStderrDiag(); diag != "" {
				return nil, fmt.Errorf("acp session/new: %w (stderr: %s)", nErr, diag)
			}
			return nil, fmt.Errorf("acp session/new: %w", nErr)
		}
		sessRes = res
	}

	var sessInfo struct {
		SessionID string `json:"sessionId"`
		Model     string `json:"model"`
	}
	_ = json.Unmarshal(sessRes, &sessInfo)
	s.stateMu.Lock()
	s.nativeID = sessInfo.SessionID
	if s.nativeID == "" {
		s.nativeID = opts.ResumeNativeID
	}
	s.stateMu.Unlock()

	// 3. Re-apply model, mode, and thought_level right after session/new or session/resume
	//    (OAR real-env finding: agy acp session/resume does NOT retain prior model/mode/thought_level).
	if modeStr := acpModeForPermission(opts.PermissionMode); modeStr != "" {
		_, _ = s.callRPC(initCtx, "session/set_mode", map[string]any{
			"sessionId": s.NativeSessionID(),
			"modeId":    modeStr,
		})
	}
	if strings.TrimSpace(opts.Model) != "" {
		_, _ = s.callRPC(initCtx, "session/set_model", map[string]any{
			"sessionId": s.NativeSessionID(),
			"modelId":   strings.TrimSpace(opts.Model),
		})
	}
	if thoughtLevel != "" {
		_, _ = s.callRPC(initCtx, "session/set_config_option", map[string]any{
			"sessionId": s.NativeSessionID(),
			"configId":  "thought_level",
			"value":     thoughtLevel,
		})
	}

	var caps []string
	if len(initRes) > 0 {
		caps = append(caps, "acp_v1")
	}
	appliedModel := strings.TrimSpace(opts.Model)
	if appliedModel == "" {
		appliedModel = sessInfo.Model
	}
	s.emit(AgentEvent{
		Type:            EventSessionReady,
		Harness:         s.kind,
		NativeSessionID: s.NativeSessionID(),
		ModelApplied:    appliedModel,
		Effort:          thoughtLevel,
		Capabilities:    caps,
	})
	return s, nil
}

func acpModeForPermission(mode PermissionMode) string {
	switch mode {
	case PermAsk:
		return "default"
	case PermAuto:
		return "auto"
	default:
		return "accept-edits"
	}
}

type acpPermissionOption struct {
	OptionID string
	Kind     string
	Name     string
}

type acpPermRequest struct {
	RawID   json.RawMessage
	Options []acpPermissionOption
}

type acpFSPermWaiter struct {
	RPCID string
	Ch    chan PermissionDecision
}

type acpActiveTurn struct {
	turnID   string
	curModel string
	rpcKey   string
	once     sync.Once
}

type acpSession struct {
	kind          HarnessKind
	pg            *procutil.ProcessGroup
	stdin         io.WriteCloser
	rpc           *jsonRPCConn
	workDir       string
	stderrBuf     *stderrTailBuffer
	gatewayToken  string
	waitDone      chan struct{}
	sessCtx       context.Context
	sessCancel    context.CancelFunc
	stream        *eventStream
	cleanupDirs   []string
	thoughtLevel  string
	onSetModel    func(model string) error
	onSetPermMode func(mode PermissionMode) error

	permMu  sync.Mutex
	stateMu sync.Mutex
	wgMu    sync.Mutex

	fsPermSeq     atomic.Uint64
	permRequests  map[string]acpPermRequest
	fsPermWaiters map[string]acpFSPermWaiter
	permMode      PermissionMode
	nativeID      string
	model         string
	turnID        string
	activeTurn    *acpActiveTurn
	inTurn        bool
	textBuf       strings.Builder
	thinkBuf      strings.Builder
	closed        bool
	stopping      bool
	promptWG      sync.WaitGroup
	bgWG          sync.WaitGroup
}

func (s *acpSession) Events() <-chan AgentEvent { return s.stream.Events() }

func (s *acpSession) NativeSessionID() string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.nativeID
}

func (s *acpSession) emit(ev AgentEvent) {
	s.stream.Emit(ev)
}

func (s *acpSession) ensureRPC() *jsonRPCConn {
	if s.rpc != nil {
		return s.rpc
	}
	var done <-chan struct{}
	if s.stream != nil {
		done = s.stream.Done()
	}
	s.rpc = newJSONRPCConn(s.stdin, done, "acp", "acp session closed")
	return s.rpc
}

func (s *acpSession) writeJSON(payload any) error {
	return s.ensureRPC().writeJSON(payload)
}

func (s *acpSession) callRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return s.ensureRPC().callRPC(ctx, method, params)
}

func (s *acpSession) startTrackedGoroutine(wg *sync.WaitGroup, fn func()) bool {
	s.wgMu.Lock()
	if s.stopping {
		s.wgMu.Unlock()
		return false
	}
	wg.Add(1)
	s.wgMu.Unlock()
	go func() {
		defer wg.Done()
		fn()
	}()
	return true
}

func (s *acpSession) finishPromptTurn(turn *acpActiveTurn, res json.RawMessage, err error) {
	if turn == nil {
		return
	}
	turn.once.Do(func() {
		s.stateMu.Lock()
		if s.activeTurn == turn {
			s.activeTurn = nil
			s.inTurn = false
		}
		mergedText := s.textBuf.String()
		mergedThink := s.thinkBuf.String()
		applied := s.model
		if applied == "" {
			applied = turn.curModel
		}
		s.stateMu.Unlock()

		stopReason := "end_turn"
		var isErr bool
		var errMsg string
		var usage *TokenUsage
		if err != nil {
			isErr = true
			errMsg = err.Error()
			stopReason = "error: " + errMsg
		} else if len(res) > 0 {
			var pr struct {
				StopReason string         `json:"stopReason"`
				Model      string         `json:"model"`
				Usage      map[string]any `json:"usage"`
			}
			if json.Unmarshal(res, &pr) == nil {
				if pr.StopReason != "" {
					stopReason = pr.StopReason
				}
				if pr.Model != "" {
					applied = pr.Model
				}
				if pr.Usage != nil {
					usage = parseACPUsage(pr.Usage)
				}
			}
		}

		s.emit(AgentEvent{
			Type:           EventTurnComplete,
			TurnID:         turn.turnID,
			ModelApplied:   applied,
			MergedThinking: mergedThink,
			MergedText:     mergedText,
			StopReason:     stopReason,
			IsError:        isErr,
			ErrorMsg:       errMsg,
			Usage:          usage,
		})
	})
}

func (s *acpSession) SendPrompt(ctx context.Context, input PromptInput) error {
	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return errors.New("acp session closed")
	}
	if s.inTurn {
		s.stateMu.Unlock()
		return errors.New("acp: another prompt turn is already in progress")
	}
	s.inTurn = true
	s.stateMu.Unlock()

	started := false
	defer func() {
		if !started {
			s.stateMu.Lock()
			s.inTurn = false
			s.stateMu.Unlock()
		}
	}()

	prepared, err := prepareAttachments(input.Attachments, true)
	if err != nil {
		return err
	}
	if m := strings.TrimSpace(input.Model); m != "" {
		s.stateMu.Lock()
		curModel := s.model
		s.stateMu.Unlock()
		if m != curModel {
			_ = s.SetModel(ctx, m)
		}
	}
	if eff := strings.TrimSpace(input.Effort); eff != "" {
		s.stateMu.Lock()
		prev := s.thoughtLevel
		s.thoughtLevel = eff
		sid := s.nativeID
		s.stateMu.Unlock()
		if eff != prev && sid != "" {
			_, _ = s.callRPC(ctx, "session/set_config_option", map[string]any{
				"sessionId": sid,
				"configId":  "thought_level",
				"value":     eff,
			})
		}
	}
	if input.PermissionMode != "" {
		s.stateMu.Lock()
		prevPerm := s.permMode
		changed := input.PermissionMode != prevPerm
		if changed {
			s.permMode = input.PermissionMode
		}
		sid := s.nativeID
		s.stateMu.Unlock()
		if changed {
			if s.onSetPermMode != nil {
				_ = s.onSetPermMode(input.PermissionMode)
			}
			if sid != "" {
				if modeStr := acpModeForPermission(input.PermissionMode); modeStr != "" {
					_, _ = s.callRPC(ctx, "session/set_mode", map[string]any{
						"sessionId": sid,
						"modeId":    modeStr,
					})
				}
			}
		}
	}

	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return errors.New("acp session closed")
	}
	s.turnID = input.TurnID
	s.textBuf.Reset()
	s.thinkBuf.Reset()
	sid := s.nativeID
	turn := &acpActiveTurn{
		turnID:   input.TurnID,
		curModel: s.model,
	}
	s.activeTurn = turn
	s.stateMu.Unlock()

	promptBlocks := make([]map[string]any, 0, len(prepared)+1)
	for _, item := range prepared {
		switch {
		case item.IsImage:
			promptBlocks = append(promptBlocks, map[string]any{
				"type":     "image",
				"mimeType": item.MimeType,
				"data":     item.ImageBase64,
			})
		case item.HasInlineText:
			promptBlocks = append(promptBlocks, map[string]any{
				"type": "resource",
				"resource": map[string]any{
					"uri":      filePathToURI(item.Path),
					"mimeType": item.MimeType,
					"text":     item.InlineText,
				},
			})
		default:
			promptBlocks = append(promptBlocks, map[string]any{
				"type":     "resource_link",
				"uri":      filePathToURI(item.Path),
				"name":     item.Name,
				"mimeType": item.MimeType,
			})
		}
	}
	if strings.TrimSpace(input.Text) != "" || len(promptBlocks) == 0 {
		promptBlocks = append(promptBlocks, map[string]any{
			"type": "text",
			"text": input.Text,
		})
	}

	// Register tracked prompt goroutine before emitting EventTurnStart so Close() never races.
	s.wgMu.Lock()
	if s.stopping {
		s.wgMu.Unlock()
		s.stateMu.Lock()
		if s.activeTurn == turn {
			s.activeTurn = nil
		}
		s.stateMu.Unlock()
		return errors.New("acp session closed")
	}
	s.promptWG.Add(1)
	started = true
	s.wgMu.Unlock()

	s.emit(AgentEvent{
		Type:     EventTurnStart,
		TurnID:   input.TurnID,
		UserText: input.Text,
	})

	// Run session/prompt asynchronously so callers are not blocked while permission callbacks arrive.
	// Use session-scoped s.sessCtx (cancelled on Close/readLoop exit); callRPCWithHook handles nil safely.
	promptCtx := s.sessCtx
	go func() {
		defer s.promptWG.Done()
		res, callErr := s.ensureRPC().callRPCWithHook(
			promptCtx,
			"session/prompt",
			map[string]any{
				"sessionId": sid,
				"prompt":    promptBlocks,
			},
			func(idKey string) {
				s.stateMu.Lock()
				if s.activeTurn == turn {
					turn.rpcKey = idKey
				}
				s.stateMu.Unlock()
			},
		)
		s.finishPromptTurn(turn, res, callErr)
	}()

	return nil
}

func (s *acpSession) SetModel(ctx context.Context, model string) error {
	m := strings.TrimSpace(model)
	if m == "" {
		return nil
	}
	if s.onSetModel != nil {
		if err := s.onSetModel(m); err != nil {
			return err
		}
	}
	s.stateMu.Lock()
	s.model = m
	sid := s.nativeID
	s.stateMu.Unlock()

	_, err := s.callRPC(ctx, "session/set_model", map[string]any{
		"sessionId": sid,
		"modelId":   m,
	})
	return err
}

func (s *acpSession) RespondPermission(ctx context.Context, dec PermissionDecision) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.permMu.Lock()
	if waiter, ok := s.fsPermWaiters[dec.RequestID]; ok {
		delete(s.fsPermWaiters, dec.RequestID)
		s.permMu.Unlock()
		select {
		case waiter.Ch <- dec:
		default:
		}
		return nil
	}
	req, ok := s.permRequests[dec.RequestID]
	delete(s.permRequests, dec.RequestID)
	s.permMu.Unlock()

	rawID := req.RawID
	if !ok || len(rawID) == 0 {
		rawID = json.RawMessage(fmt.Sprintf("%q", dec.RequestID))
	}

	outcomeObj := buildACPPermissionOutcome(req.Options, dec.Allow, dec.Remember)
	return s.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID,
		"result": map[string]any{
			"outcome": outcomeObj,
		},
	})
}

func (s *acpSession) cancelAllFSPermWaiters(reason string, emitCancelled bool) {
	s.permMu.Lock()
	pendingFS := make(map[string]acpFSPermWaiter, len(s.fsPermWaiters))
	for reqID, w := range s.fsPermWaiters {
		pendingFS[reqID] = w
		delete(s.fsPermWaiters, reqID)
	}
	s.permMu.Unlock()

	var curTurn string
	if emitCancelled {
		s.stateMu.Lock()
		curTurn = s.turnID
		s.stateMu.Unlock()
	}
	for reqID, w := range pendingFS {
		select {
		case w.Ch <- PermissionDecision{RequestID: reqID, Allow: false, Reason: reason}:
		default:
		}
		if emitCancelled {
			s.emit(AgentEvent{
				Type:      EventPermissionCancelled,
				TurnID:    curTurn,
				RequestID: reqID,
				Reason:    reason,
			})
		}
	}
}

func (s *acpSession) Interrupt(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.permMu.Lock()
	pendingPerms := make(map[string]acpPermRequest, len(s.permRequests))
	for reqID, req := range s.permRequests {
		pendingPerms[reqID] = req
		delete(s.permRequests, reqID)
	}
	s.permMu.Unlock()

	s.stateMu.Lock()
	sid := s.nativeID
	curTurn := s.turnID
	s.stateMu.Unlock()

	for reqID, req := range pendingPerms {
		rawID := req.RawID
		if len(rawID) == 0 {
			rawID = json.RawMessage(fmt.Sprintf("%q", reqID))
		}
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      rawID,
			"result": map[string]any{
				"outcome": map[string]any{"outcome": "cancelled"},
			},
		})
		s.emit(AgentEvent{
			Type:      EventPermissionCancelled,
			TurnID:    curTurn,
			RequestID: reqID,
			Reason:    "interrupted",
		})
	}

	s.cancelAllFSPermWaiters("interrupted", true)

	return s.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params":  map[string]any{"sessionId": sid},
	})
}

func (s *acpSession) Close() error {
	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return nil
	}
	s.closed = true
	s.stateMu.Unlock()

	s.wgMu.Lock()
	s.stopping = true
	s.wgMu.Unlock()

	if s.sessCancel != nil {
		s.sessCancel()
	}
	s.cancelAllFSPermWaiters("closed", false)
	s.ensureRPC().failAllPendingRPC("acp session closed")
	if s.stream != nil {
		s.stream.SignalDone()
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	var err error
	if s.pg != nil {
		err = s.pg.Kill()
	}
	s.promptWG.Wait()
	s.bgWG.Wait()
	cleanupAllPaths(s.cleanupDirs)
	return err
}

func (s *acpSession) waitStderrDiag() string {
	select {
	case <-s.waitDone:
	case <-time.After(300 * time.Millisecond):
	}
	return s.stderrBuf.Summary(s.gatewayToken)
}

func (s *acpSession) readLoop(stdout io.Reader) {
	defer func() {
		s.wgMu.Lock()
		s.stopping = true
		s.wgMu.Unlock()

		if s.sessCancel != nil {
			s.sessCancel()
		}
		s.cancelAllFSPermWaiters("exited", false)
		s.ensureRPC().failAllPendingRPC("acp process exited")
		s.promptWG.Wait()
		s.bgWG.Wait()

		waitErr := s.pg.Wait()
		close(s.waitDone)
		code, reason := exitStatusFromWaitErr(waitErr, s.stderrBuf, s.gatewayToken)
		s.emit(AgentEvent{
			Type:     EventExited,
			ExitCode: &code,
			Reason:   reason,
		})
		s.stream.Close()
		cleanupAllPaths(s.cleanupDirs)
	}()

	scanner := newNDJSONScanner(stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg rpcMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}

		// Response to client -> agent RPC
		if len(msg.ID) > 0 && msg.Method == "" {
			key := rpcIDKey(msg.ID)
			s.stateMu.Lock()
			var finishedTurn *acpActiveTurn
			if s.activeTurn != nil && s.activeTurn.rpcKey == key {
				finishedTurn = s.activeTurn
			}
			s.stateMu.Unlock()

			if finishedTurn != nil {
				var rpcErr error
				if msg.Error != nil {
					rpcErr = fmt.Errorf("acp session/prompt (%d): %s", msg.Error.Code, msg.Error.Message)
				}
				// Emit EventTurnComplete synchronously on readLoop BEFORE reading subsequent
				// stdout lines so post-end_turn OutsideTurn events ALWAYS follow EventTurnComplete.
				s.finishPromptTurn(finishedTurn, msg.Result, rpcErr)
			}
			s.ensureRPC().resolvePendingRPC(msg)
			continue
		}

		s.handleACPInbound(msg)
	}
}

func (s *acpSession) handleACPInbound(msg rpcMessage) {
	var params map[string]any
	_ = json.Unmarshal(msg.Params, &params)

	s.stateMu.Lock()
	tid := s.turnID
	outsideTurn := !s.inTurn
	s.stateMu.Unlock()

	switch msg.Method {
	case "session/update":
		upd, _ := params["update"].(map[string]any)
		if upd == nil {
			return
		}
		kind, _ := upd["sessionUpdate"].(string)
		switch kind {
		case "agent_message_chunk":
			txt := extractACPContentText(upd["content"])
			if txt != "" {
				if !outsideTurn {
					s.stateMu.Lock()
					s.textBuf.WriteString(txt)
					s.stateMu.Unlock()
				}
				msgID, _ := upd["messageId"].(string)
				s.emit(AgentEvent{
					Type:        EventTextDelta,
					TurnID:      tid,
					MessageID:   msgID,
					Delta:       txt,
					OutsideTurn: outsideTurn,
				})
			}
		case "agent_thought_chunk":
			txt := extractACPContentText(upd["content"])
			tKind := "text"
			if isACPRedactedThinking(upd["content"]) {
				tKind = "redacted"
			} else if txt == "" {
				tKind = "empty"
			} else if !outsideTurn {
				s.stateMu.Lock()
				s.thinkBuf.WriteString(txt)
				s.stateMu.Unlock()
			}
			s.emit(AgentEvent{
				Type:         EventThinkingDelta,
				TurnID:       tid,
				ThinkingKind: tKind,
				Delta:        txt,
				OutsideTurn:  outsideTurn,
			})
		case "session_info_update":
			if title := strings.TrimSpace(firstStringVal(upd, "title", "name")); title != "" {
				s.emit(AgentEvent{
					Type:        EventTitleUpdated,
					TurnID:      tid,
					Title:       title,
					OutsideTurn: outsideTurn,
				})
			}
		case "tool_call":
			callID, _ := upd["toolCallId"].(string)
			title, _ := upd["title"].(string)
			acpKind, _ := upd["kind"].(string)
			srv, tool := ParseMCPToolName(title)
			sum := SummarizeToolCall(tool, acpKind, srv, upd["rawInput"])
			s.emit(AgentEvent{
				Type:         EventToolUseStart,
				TurnID:       tid,
				CallID:       callID,
				MCPServer:    srv,
				ToolKind:     sum.Kind,
				ToolName:     sum.ToolName,
				InputSummary: sum.InputSummary,
				RawInput:     sum.RawInput,
				OutsideTurn:  outsideTurn,
			})
		case "tool_call_update":
			callID, _ := upd["toolCallId"].(string)
			status := strings.ToLower(strings.TrimSpace(firstStringVal(upd, "status")))
			switch status {
			case "completed", "failed", "cancelled", "canceled", "error":
				outText := extractACPContentText(upd["content"])
				if outText == "" && upd["rawOutput"] != nil {
					if b, err := json.Marshal(upd["rawOutput"]); err == nil {
						outText = string(b)
					}
				}
				if outText == "" && (status == "cancelled" || status == "canceled") {
					outText = "工具调用已取消"
				}
				outText = FormatToolOutput(outText)
				s.emit(AgentEvent{
					Type:          EventToolResult,
					TurnID:        tid,
					CallID:        callID,
					IsError:       status != "completed",
					OutputPreview: TruncatePreview(outText, MaxToolPreviewBytes),
					OutsideTurn:   outsideTurn,
				})
			}
		}

	case "session/request_permission":
		reqID := rpcIDKey(msg.ID)
		opts := parseACPPermissionOptions(params["options"])
		s.stateMu.Lock()
		autoApprove := s.permMode == PermAuto
		s.stateMu.Unlock()
		if autoApprove {
			_ = s.writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"outcome": buildACPPermissionOutcome(opts, true, true),
				},
			})
			return
		}
		s.permMu.Lock()
		if s.permRequests == nil {
			s.permRequests = make(map[string]acpPermRequest)
		}
		s.permRequests[reqID] = acpPermRequest{
			RawID:   append(json.RawMessage(nil), msg.ID...),
			Options: opts,
		}
		s.permMu.Unlock()
		toolCall, _ := params["toolCall"].(map[string]any)
		toolName := "tool"
		cmdOrPath := ""
		if toolCall != nil {
			if t, _ := toolCall["title"].(string); t != "" {
				toolName = t
			}
			acpKind, _ := toolCall["kind"].(string)
			srv, cleanTool := ParseMCPToolName(toolName)
			sum := SummarizeToolCall(cleanTool, acpKind, srv, toolCall["rawInput"])
			if sum.RawInput != "" {
				cmdOrPath = TruncatePreview(sum.RawInput, 512)
			} else if sum.InputSummary != "" {
				cmdOrPath = TruncatePreview(sum.InputSummary, 512)
			}
		}
		s.emit(AgentEvent{
			Type:          EventPermissionRequest,
			TurnID:        tid,
			RequestID:     reqID,
			ToolName:      toolName,
			CommandOrPath: cmdOrPath,
			OutsideTurn:   outsideTurn,
		})

	case "$/cancel_request", "$/cancelRequest":
		reqID := strings.Trim(fmt.Sprintf("%v", params["id"]), `" `)
		s.permMu.Lock()
		delete(s.permRequests, reqID)
		var cancelledFS []string
		for fsReqID, w := range s.fsPermWaiters {
			if fsReqID == reqID || w.RPCID == reqID {
				delete(s.fsPermWaiters, fsReqID)
				cancelledFS = append(cancelledFS, fsReqID)
				select {
				case w.Ch <- PermissionDecision{RequestID: fsReqID, Allow: false, Reason: "cancelled_by_agent"}:
				default:
				}
			}
		}
		s.permMu.Unlock()
		if len(cancelledFS) > 0 {
			for _, fsReqID := range cancelledFS {
				s.emit(AgentEvent{
					Type:      EventPermissionCancelled,
					TurnID:    tid,
					RequestID: fsReqID,
					Reason:    "cancelled_by_agent",
				})
			}
		} else {
			s.emit(AgentEvent{
				Type:      EventPermissionCancelled,
				TurnID:    tid,
				RequestID: reqID,
				Reason:    "cancelled_by_agent",
			})
		}

	case "fs/read_text_file":
		idCopy := append(json.RawMessage(nil), msg.ID...)
		s.startTrackedGoroutine(&s.bgWG, func() {
			s.handleFSReadTextFile(idCopy, params)
		})

	case "fs/write_text_file":
		idCopy := append(json.RawMessage(nil), msg.ID...)
		s.startTrackedGoroutine(&s.bgWG, func() {
			s.handleFSWriteTextFile(idCopy, params)
		})

	default:
		if hasRPCRequestID(msg.ID) && msg.Method != "" {
			_ = s.writeRPCError(msg.ID, -32601, fmt.Sprintf("method not found: %s", msg.Method))
		}
	}
}

const maxACPReadFileBytes = 4 << 20 // 4 MiB cap to prevent OOM on large workspace files

func (s *acpSession) handleFSReadTextFile(id json.RawMessage, params map[string]any) {
	targetPath, _ := params["path"].(string)
	resolved, err := s.resolveWorktreeSafePath(targetPath)
	if err != nil {
		_ = s.writeRPCError(id, -32001, err.Error())
		return
	}
	info, err := os.Stat(resolved)
	if err != nil {
		_ = s.writeRPCError(id, -32002, err.Error())
		return
	}
	if info.IsDir() {
		_ = s.writeRPCError(id, -32002, "cannot read directory as text file")
		return
	}
	if info.Size() > maxACPReadFileBytes {
		_ = s.writeRPCError(id, -32002, fmt.Sprintf("file size %d exceeds %d byte limit", info.Size(), maxACPReadFileBytes))
		return
	}
	raw, err := os.ReadFile(resolved)
	if err != nil {
		_ = s.writeRPCError(id, -32002, err.Error())
		return
	}
	_ = s.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  map[string]string{"content": string(raw)},
	})
}

func (s *acpSession) handleFSWriteTextFile(id json.RawMessage, params map[string]any) {
	targetPath, _ := params["path"].(string)
	content, _ := params["content"].(string)
	resolved, err := s.resolveWorktreeSafePath(targetPath)
	if err != nil {
		_ = s.writeRPCError(id, -32001, err.Error())
		return
	}

	s.stateMu.Lock()
	mode := s.permMode
	tid := s.turnID
	outsideTurn := !s.inTurn
	s.stateMu.Unlock()

	// Enforce permission mode fail-closed: only PermAuto and PermAcceptEdits permit immediate writes.
	if mode != PermAuto && mode != PermAcceptEdits {
		waitCtx := s.sessCtx
		if waitCtx == nil {
			waitCtx = context.Background()
		}
		if waitCtx.Err() != nil {
			_ = s.writeRPCError(id, -32003, "permission denied")
			return
		}
		reqID := fmt.Sprintf("fs-write-%d", s.fsPermSeq.Add(1))
		decCh := make(chan PermissionDecision, 1)
		s.permMu.Lock()
		if s.fsPermWaiters == nil {
			s.fsPermWaiters = make(map[string]acpFSPermWaiter)
		}
		s.fsPermWaiters[reqID] = acpFSPermWaiter{
			RPCID: rpcIDKey(id),
			Ch:    decCh,
		}
		s.permMu.Unlock()
		defer func() {
			s.permMu.Lock()
			delete(s.fsPermWaiters, reqID)
			s.permMu.Unlock()
		}()

		s.emit(AgentEvent{
			Type:          EventPermissionRequest,
			TurnID:        tid,
			RequestID:     reqID,
			ToolName:      "fs/write_text_file",
			CommandOrPath: TruncatePreview(targetPath, 512),
			OutsideTurn:   outsideTurn,
		})

		var allowed bool
		var streamDone <-chan struct{}
		if s.stream != nil {
			streamDone = s.stream.Done()
		}
		select {
		case dec := <-decCh:
			allowed = dec.Allow
		case <-waitCtx.Done():
			allowed = false
		case <-streamDone:
			allowed = false
		}
		if !allowed {
			_ = s.writeRPCError(id, -32003, "permission denied")
			return
		}
	}

	if err := os.MkdirAll(filepath.Dir(resolved), 0o750); err != nil {
		_ = s.writeRPCError(id, -32002, err.Error())
		return
	}
	perm := os.FileMode(0o644)
	if info, statErr := os.Stat(resolved); statErr == nil && !info.IsDir() {
		perm = info.Mode().Perm()
	}
	if err := os.WriteFile(resolved, []byte(content), perm); err != nil {
		_ = s.writeRPCError(id, -32002, err.Error())
		return
	}
	_ = s.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  map[string]any{},
	})
}

// resolveWorktreeSafePath blocks `..` traversal and symlink escapes outside the thread Worktree root.
func (s *acpSession) resolveWorktreeSafePath(rawPath string) (string, error) {
	if strings.TrimSpace(rawPath) == "" {
		return "", errors.New("path is required")
	}
	if strings.TrimSpace(s.workDir) == "" {
		return "", errors.New("worktree root is not configured")
	}
	absRoot, err := filepath.Abs(s.workDir)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", err
	}
	target := rawPath
	if !filepath.IsAbs(target) {
		target = filepath.Join(absRoot, target)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}

	// Walk up to the longest existing ancestor, resolve its symlinks, then re-append missing segments.
	cur := absTarget
	var tail []string
	for {
		if _, statErr := os.Lstat(cur); statErr == nil {
			break
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return "", statErr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
	realTarget, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", fmt.Errorf("worktree escape denied: %w", err)
	}
	for i := len(tail) - 1; i >= 0; i-- {
		realTarget = filepath.Join(realTarget, tail[i])
	}

	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("worktree escape denied: %s is outside %s", rawPath, realRoot)
	}
	return realTarget, nil
}

func (s *acpSession) writeRPCError(id json.RawMessage, code int, message string) error {
	return s.ensureRPC().writeRPCError(id, code, message)
}

func isACPRedactedThinking(raw any) bool {
	if m, ok := raw.(map[string]any); ok {
		typ, _ := m["type"].(string)
		return typ == "redacted_thinking" || typ == "redacted"
	}
	return false
}

func extractACPContentText(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case map[string]any:
		if t, _ := v["text"].(string); t != "" {
			return t
		}
		if t, _ := v["thinking"].(string); t != "" {
			return t
		}
		if inner, ok := v["content"]; ok {
			return extractACPContentText(inner)
		}
	case []any:
		var b strings.Builder
		for _, item := range v {
			b.WriteString(extractACPContentText(item))
		}
		return b.String()
	}
	return ""
}

func parseACPUsage(m map[string]any) *TokenUsage {
	return parseTokenUsageMap(m, tokenUsageKeys{
		Input:         []string{"inputTokens", "input_tokens", "promptTokenCount"},
		Output:        []string{"outputTokens", "output_tokens", "candidatesTokenCount"},
		Reasoning:     []string{"reasoningTokens", "thoughtsTokenCount"},
		CacheRead:     []string{"cachedTokens", "cachedContentTokenCount"},
		ContextUsed:   []string{"contextUsed", "totalTokenCount"},
		ContextWindow: []string{"contextWindow"},
	})
}

func cleanupAllPaths(paths []string) {
	for _, p := range paths {
		if strings.TrimSpace(p) != "" {
			_ = os.RemoveAll(p)
		}
	}
}

func parseACPPermissionOptions(raw any) []acpPermissionOption {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]acpPermissionOption, 0, len(arr))
	for _, entry := range arr {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		id := firstStringVal(m, "optionId", "option_id", "id")
		if id == "" {
			continue
		}
		out = append(out, acpPermissionOption{
			OptionID: id,
			Kind:     strings.ToLower(firstStringVal(m, "kind", "type")),
			Name:     firstStringVal(m, "name", "label"),
		})
	}
	return out
}

func buildACPPermissionOutcome(options []acpPermissionOption, allow, remember bool) map[string]any {
	findByKind := func(kinds ...string) string {
		for _, want := range kinds {
			for _, o := range options {
				if o.Kind == want {
					return o.OptionID
				}
			}
		}
		return ""
	}
	findByToken := func(tokens ...string) string {
		for _, o := range options {
			low := strings.ToLower(o.OptionID + " " + o.Name)
			for _, tok := range tokens {
				if strings.Contains(low, tok) {
					return o.OptionID
				}
			}
		}
		return ""
	}

	if allow {
		var id string
		if remember {
			id = findByKind("allow_always", "allow_once")
		} else {
			id = findByKind("allow_once", "allow_always")
		}
		if id == "" {
			id = findByToken("allow", "proceed", "approve", "yes")
		}
		if id == "" {
			if remember {
				id = "allow_always"
			} else {
				id = "allow_once"
			}
		}
		return map[string]any{"outcome": "selected", "optionId": id}
	}

	if id := findByKind("reject_once", "reject_always"); id != "" {
		return map[string]any{"outcome": "selected", "optionId": id}
	}
	if id := findByToken("reject", "deny", "decline", "cancel", "no"); id != "" {
		return map[string]any{"outcome": "selected", "optionId": id}
	}
	return map[string]any{"outcome": "cancelled"}
}
