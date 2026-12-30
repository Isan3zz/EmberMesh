package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncMemPipe struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (p *syncMemPipe) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buf.Write(b)
}

func (p *syncMemPipe) Close() error { return nil }

func (p *syncMemPipe) String() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buf.String()
}

func (p *syncMemPipe) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf.Reset()
}

func waitForSubstring(t *testing.T, p *syncMemPipe, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s := p.String()
		if strings.Contains(s, want) {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in wire output; got %q", want, p.String())
	return ""
}

func TestACPFSWriteTextFileEnforcesPermAsk(t *testing.T) {
	newPermAskSession := func(t *testing.T) (*acpSession, *syncMemPipe, string) {
		t.Helper()
		root := t.TempDir()
		wire := &syncMemPipe{}
		sessCtx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		stream := newEventStream(32)
		s := &acpSession{
			workDir:       root,
			stdin:         wire,
			rpc:           newJSONRPCConn(wire, stream.Done(), "acp", "acp session closed"),
			sessCtx:       sessCtx,
			sessCancel:    cancel,
			stream:        stream,
			permRequests:  make(map[string]acpPermRequest),
			fsPermWaiters: make(map[string]acpFSPermWaiter),
			permMode:      PermAsk,
			turnID:        "turn_perm",
			inTurn:        true,
		}
		return s, wire, root
	}

	t.Run("blocks_until_approved_then_writes", func(t *testing.T) {
		s, wire, root := newPermAskSession(t)
		defer func() { _ = s.Close() }()

		// handleACPInbound must return immediately (running write off readLoop).
		s.handleACPInbound(rpcMessage{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`"w_allow"`),
			Method:  "fs/write_text_file",
			Params:  json.RawMessage(`{"path":"approved.txt","content":"hello-approved"}`),
		})

		var permEv AgentEvent
		select {
		case ev := <-s.Events():
			if ev.Type != EventPermissionRequest || ev.ToolName != "fs/write_text_file" {
				t.Fatalf("expected fs/write_text_file permission request, got %+v", ev)
			}
			permEv = ev
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for EventPermissionRequest")
		}

		// File MUST NOT exist on disk before approval!
		target := filepath.Join(root, "approved.txt")
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("file must not be written before approval under PermAsk, stat err=%v", err)
		}

		if err := s.RespondPermission(context.Background(), PermissionDecision{
			RequestID: permEv.RequestID,
			Allow:     true,
		}); err != nil {
			t.Fatalf("RespondPermission(allow): %v", err)
		}

		gotWire := waitForSubstring(t, wire, `"id":"w_allow"`, 2*time.Second)
		if strings.Contains(gotWire, `"error"`) {
			t.Fatalf("expected success RPC reply after allow, got %q", gotWire)
		}
		raw, err := os.ReadFile(target)
		if err != nil || string(raw) != "hello-approved" {
			t.Fatalf("expected approved file content, err=%v raw=%q", err, string(raw))
		}
	})

	t.Run("rejects_on_deny_with_32003", func(t *testing.T) {
		s, wire, root := newPermAskSession(t)
		defer func() { _ = s.Close() }()

		s.handleACPInbound(rpcMessage{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`"w_deny"`),
			Method:  "fs/write_text_file",
			Params:  json.RawMessage(`{"path":"denied.txt","content":"should-not-exist"}`),
		})

		var permEv AgentEvent
		select {
		case ev := <-s.Events():
			permEv = ev
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for EventPermissionRequest")
		}

		if err := s.RespondPermission(context.Background(), PermissionDecision{
			RequestID: permEv.RequestID,
			Allow:     false,
		}); err != nil {
			t.Fatalf("RespondPermission(deny): %v", err)
		}

		gotWire := waitForSubstring(t, wire, "-32003", 2*time.Second)
		if !strings.Contains(gotWire, "permission denied") {
			t.Fatalf("expected permission denied error, got %q", gotWire)
		}
		if _, err := os.Stat(filepath.Join(root, "denied.txt")); !os.IsNotExist(err) {
			t.Fatalf("denied file must not be written, stat err=%v", err)
		}
	})

	t.Run("interrupt_auto_denies_pending_fs_write", func(t *testing.T) {
		s, wire, root := newPermAskSession(t)
		defer func() { _ = s.Close() }()

		s.handleACPInbound(rpcMessage{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`"w_int"`),
			Method:  "fs/write_text_file",
			Params:  json.RawMessage(`{"path":"interrupted.txt","content":"nope"}`),
		})

		var permEv AgentEvent
		select {
		case ev := <-s.Events():
			permEv = ev
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for EventPermissionRequest")
		}

		if err := s.Interrupt(context.Background()); err != nil {
			t.Fatalf("Interrupt: %v", err)
		}

		gotWire := waitForSubstring(t, wire, "-32003", 2*time.Second)
		if !strings.Contains(gotWire, `"id":"w_int"`) {
			t.Fatalf("expected -32003 for w_int on Interrupt, got %q", gotWire)
		}

		select {
		case ev := <-s.Events():
			if ev.Type != EventPermissionCancelled || ev.RequestID != permEv.RequestID {
				t.Fatalf("expected EventPermissionCancelled for %q, got %+v", permEv.RequestID, ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for EventPermissionCancelled")
		}
		if _, err := os.Stat(filepath.Join(root, "interrupted.txt")); !os.IsNotExist(err) {
			t.Fatalf("interrupted write must not create file, stat err=%v", err)
		}
	})
}

func TestACPSendPromptOverlapGuardAndTurnCompleteOrdering(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		pr, pw := io.Pipe()
		wire := &syncMemPipe{}
		sessCtx, cancel := context.WithCancel(context.Background())
		stream := newEventStream(64)
		s := &acpSession{
			stdin:         wire,
			rpc:           newJSONRPCConn(wire, stream.Done(), "acp", "acp session closed"),
			waitDone:      make(chan struct{}),
			sessCtx:       sessCtx,
			sessCancel:    cancel,
			stream:        stream,
			permRequests:  make(map[string]acpPermRequest),
			fsPermWaiters: make(map[string]acpFSPermWaiter),
			nativeID:      "acp-order-1",
		}
		go s.readLoop(pr)

		if err := s.SendPrompt(context.Background(), PromptInput{TurnID: "t1", Text: "hello"}); err != nil {
			t.Fatalf("iter %d: first SendPrompt failed: %v", iter, err)
		}

		// Overlapping concurrent SendPrompt MUST be rejected while t1 is active.
		if err := s.SendPrompt(context.Background(), PromptInput{TurnID: "t2", Text: "overlap"}); err == nil {
			t.Fatalf("iter %d: expected overlapping SendPrompt to be rejected", iter)
		}

		// Wait until session/prompt request is written to stdin and extract its JSON-RPC id.
		wireText := waitForSubstring(t, wire, `"method":"session/prompt"`, 2*time.Second)
		var req rpcMessage
		if err := json.Unmarshal([]byte(strings.TrimSpace(wireText)), &req); err != nil {
			t.Fatalf("parse prompt rpc: %v", err)
		}

		// Write prompt completion response and post-turn OutsideTurn notification back-to-back.
		respLine, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"stopReason": "end_turn"},
		})
		postTurnLine, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "after-turn-note"},
				},
			},
		})
		_, _ = pw.Write(append(append(respLine, '\n'), append(postTurnLine, '\n')...))

		var sawComplete, sawOutside bool
		deadline := time.After(2 * time.Second)
		for !sawOutside {
			select {
			case ev := <-s.Events():
				switch ev.Type {
				case EventTurnComplete:
					if sawOutside {
						t.Fatalf("iter %d: OutsideTurn event arrived BEFORE EventTurnComplete!", iter)
					}
					sawComplete = true
				case EventTextDelta:
					if ev.Delta == "after-turn-note" {
						if !sawComplete {
							t.Fatalf("iter %d: post-turn OutsideTurn delta arrived BEFORE EventTurnComplete!", iter)
						}
						if !ev.OutsideTurn {
							t.Fatalf("iter %d: post-turn delta missing OutsideTurn=true: %+v", iter, ev)
						}
						sawOutside = true
					}
				}
			case <-deadline:
				t.Fatalf("iter %d: timed out waiting for ordered completion + outside-turn event (complete=%v outside=%v)", iter, sawComplete, sawOutside)
			}
		}

		_ = pw.Close()
		_ = s.Close()
		<-s.waitDone
	}
}

func TestClaudeSettingsPreserveUserEnv(t *testing.T) {
	hostDir := t.TempDir()
	hostSettings := filepath.Join(hostDir, "settings.json")
	hostRaw := `{
  "hooks": {"PreToolUse": [{"matcher": "Bash"}]},
  "env": {
    "MY_CUSTOM_FLAG": "keep-value",
    "HTTP_PROXY": "http://127.0.0.1:7890",
    "ANTHROPIC_API_KEY": "sk-host-secret",
    "ANTHROPIC_BASE_URL": "https://old.example.com",
    "ANTHROPIC_AUTH_TOKEN": "old-tok"
  }
}`
	if err := os.WriteFile(hostSettings, []byte(hostRaw), 0o600); err != nil {
		t.Fatal(err)
	}

	drv := &ClaudeDriver{UserSettingsPath: hostSettings}
	outPath, err := drv.writeTempSettingsFile(t.TempDir(), "sess_env_1", "http://127.0.0.1:17890/_s/sess_env_1", "new-tok")
	if err != nil {
		t.Fatalf("writeTempSettingsFile: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal temp settings: %v", err)
	}
	envMap, _ := doc["env"].(map[string]any)
	if envMap["MY_CUSTOM_FLAG"] != "keep-value" || envMap["HTTP_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("expected existing user env entries preserved, got %+v", envMap)
	}
	if _, leaked := envMap["ANTHROPIC_API_KEY"]; leaked {
		t.Fatalf("expected ANTHROPIC_API_KEY scrubbed from temp settings env, got %+v", envMap)
	}
	if envMap["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:17890/_s/sess_env_1" || envMap["ANTHROPIC_AUTH_TOKEN"] != "new-tok" {
		t.Fatalf("expected ANTHROPIC_BASE_URL and ANTHROPIC_AUTH_TOKEN overridden, got %+v", envMap)
	}
}

func TestClaudeSubagentPathMultiStepFallbackCancelAndResultError(t *testing.T) {
	pr, pw := io.Pipe()
	wire := &syncMemPipe{}
	stream := newEventStream(64)
	s := &claudeSession{
		stdin:      wire,
		rpc:        newJSONRPCConn(wire, stream.Done(), "claude", "claude session closed"),
		stream:     stream,
		permInputs: make(map[string]any),
		permMode:   PermAsk,
		turnID:     "turn_cl_reg",
		inTurn:     true,
	}
	go s.readLoop(pr)

	writeDoc := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = pw.Write(append(b, '\n'))
	}

	// 1. Subagent stream_event with parent_tool_use_id -> must carry AgentPath:["sub_1"] matching assistant doc.
	writeDoc(map[string]any{
		"type":               "stream_event",
		"parent_tool_use_id": "sub_1",
		"event": map[string]any{
			"type":    "message_start",
			"message": map[string]any{"id": "msg_step1", "model": "claude-sonnet-4-6"},
		},
	})
	writeDoc(map[string]any{
		"type":               "stream_event",
		"parent_tool_use_id": "sub_1",
		"event": map[string]any{
			"type":          "content_block_start",
			"content_block": map[string]any{"type": "tool_use", "id": "call_sub_1", "name": "Read"},
		},
	})
	// Step 1 streams text delta so textBuf.Len() > 0.
	writeDoc(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":  "content_block_delta",
			"delta": map[string]any{"type": "text_delta", "text": "step1-streamed "},
		},
	})
	// Step 1 assistant doc repeats text (must NOT duplicate) and supplies full tool_use input under sub_1.
	writeDoc(map[string]any{
		"type":               "assistant",
		"parent_tool_use_id": "sub_1",
		"message": map[string]any{
			"id": "msg_step1",
			"content": []any{
				map[string]any{"type": "text", "text": "step1-streamed "},
				map[string]any{"type": "tool_use", "id": "call_sub_1", "name": "Read", "input": map[string]any{"file_path": "a.go"}},
			},
		},
	})

	// 2. Step 2 message_start resets per-message delta flags; assistant doc delivers non-streamed text & thinking.
	writeDoc(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type":    "message_start",
			"message": map[string]any{"id": "msg_step2", "model": "claude-sonnet-4-6"},
		},
	})
	writeDoc(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"id": "msg_step2",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "step2-think"},
				map[string]any{"type": "text", "text": "step2-fallback"},
			},
		},
	})

	// 3. control_request followed by control_cancel_request -> must delete from s.permInputs!
	writeDoc(map[string]any{
		"type":       "control_request",
		"request_id": "perm_cancel_me",
		"request":    map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "rm -rf"}},
	})
	writeDoc(map[string]any{
		"type":       "control_cancel_request",
		"request_id": "perm_cancel_me",
		"reason":     "timeout",
	})

	// 4. result with is_error: true -> must propagate ErrorMsg and IsError!
	writeDoc(map[string]any{
		"type":        "result",
		"is_error":    true,
		"result":      "API Error 429: rate limit exceeded",
		"stop_reason": "end_turn",
	})

	var toolKeys []string
	var textDeltas []string
	var thinkDeltas []string
	var completeEv AgentEvent
	gotComplete := false
	deadline := time.After(3 * time.Second)
	for !gotComplete {
		select {
		case ev := <-s.Events():
			switch ev.Type {
			case EventToolUseStart:
				toolKeys = append(toolKeys, ToolCompositeKey(ev.AgentPath, ev.CallID))
			case EventTextDelta:
				textDeltas = append(textDeltas, ev.Delta)
			case EventThinkingDelta:
				if ev.Delta != "" {
					thinkDeltas = append(thinkDeltas, ev.Delta)
				}
			case EventTurnComplete:
				completeEv = ev
				gotComplete = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for claude regression events")
		}
	}

	// Both stream_event and assistant tool_use MUST share the exact same composite key ("sub_1::call_sub_1").
	if len(toolKeys) != 2 || toolKeys[0] != "sub_1::call_sub_1" || toolKeys[1] != "sub_1::call_sub_1" {
		t.Fatalf("expected identical subagent composite keys (no ghost card), got %v", toolKeys)
	}
	// Step 1 streamed once (no dup), Step 2 fallback text & thinking NOT dropped!
	if strings.Join(textDeltas, "") != "step1-streamed step2-fallback" {
		t.Fatalf("expected step1+step2 text without drop or duplication, got %q", strings.Join(textDeltas, ""))
	}
	if strings.Join(thinkDeltas, "") != "step2-think" {
		t.Fatalf("expected step2 fallback thinking emitted, got %q", strings.Join(thinkDeltas, ""))
	}
	// control_cancel_request cleaned permInputs so Interrupt must NOT send a denial for perm_cancel_me.
	if err := s.Interrupt(context.Background()); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	if strings.Contains(wire.String(), "perm_cancel_me") {
		t.Fatalf("cancelled permission perm_cancel_me leaked into Interrupt denial: %s", wire.String())
	}
	// result is_error propagated cleanly.
	if !completeEv.IsError || completeEv.ErrorMsg != "API Error 429: rate limit exceeded" || !strings.HasPrefix(completeEv.StopReason, "error:") {
		t.Fatalf("expected error result propagated on EventTurnComplete, got %+v", completeEv)
	}

	_ = pw.Close()
}

func TestCodexTurnStartErrorInterruptSignalAndMultiStepFallback(t *testing.T) {
	t.Run("turn_start_error_emits_error_complete_and_unblocks_interrupt", func(t *testing.T) {
		pr, pw := io.Pipe()
		wire := &syncMemPipe{}
		stream := newEventStream(32)
		s := &codexSession{
			stdin:        wire,
			rpc:          newJSONRPCConn(wire, stream.Done(), "rpc", "codex session closed"),
			waitDone:     make(chan struct{}),
			stream:       stream,
			permRequests: make(map[string]json.RawMessage),
			nativeID:     "codex-thr-1",
		}
		go s.readLoop(pr)

		// Launch SendPrompt asynchronously; reply with JSON-RPC error to turn/start.
		sendErrCh := make(chan error, 1)
		go func() {
			sendErrCh <- s.SendPrompt(context.Background(), PromptInput{TurnID: "turn_fail", Text: "boom"})
		}()

		reqRaw := waitForSubstring(t, wire, `"method":"turn/start"`, 2*time.Second)
		var req rpcMessage
		if err := json.Unmarshal([]byte(strings.TrimSpace(reqRaw)), &req); err != nil {
			t.Fatal(err)
		}
		errResp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   map[string]any{"code": -32000, "message": "model unavailable"},
		})
		_, _ = pw.Write(append(errResp, '\n'))

		if err := <-sendErrCh; err == nil {
			t.Fatal("expected SendPrompt error when turn/start fails")
		}

		// Expect EventTurnStart followed by EventTurnComplete with IsError + ErrorMsg and inTurn == false.
		var gotStart, gotErrComplete bool
		deadline := time.After(2 * time.Second)
		for !gotErrComplete {
			select {
			case ev := <-s.Events():
				if ev.Type == EventTurnStart {
					gotStart = true
				}
				if ev.Type == EventTurnComplete {
					if !ev.IsError || !strings.Contains(ev.ErrorMsg, "model unavailable") || !strings.HasPrefix(ev.StopReason, "error:") {
						t.Fatalf("expected error EventTurnComplete, got %+v", ev)
					}
					gotErrComplete = true
				}
			case <-deadline:
				t.Fatalf("timed out waiting for error EventTurnComplete (gotStart=%v)", gotStart)
			}
		}
		s.stateMu.Lock()
		inTurn := s.inTurn
		s.stateMu.Unlock()
		if inTurn {
			t.Fatal("expected inTurn=false after turn/start failure")
		}
		_ = pw.Close()
		<-s.waitDone
	})

	t.Run("interrupt_wakes_immediately_on_turnIDReady_channel", func(t *testing.T) {
		pr, pw := io.Pipe()
		wire := &syncMemPipe{}
		stream := newEventStream(32)
		s := &codexSession{
			stdin:        wire,
			rpc:          newJSONRPCConn(wire, stream.Done(), "rpc", "codex session closed"),
			waitDone:     make(chan struct{}),
			stream:       stream,
			permRequests: make(map[string]json.RawMessage),
			nativeID:     "codex-thr-sig",
			turnID:       "turn_sig",
			inTurn:       true,
			turnIDReady:  make(chan struct{}),
		}
		go s.readLoop(pr)

		intErrCh := make(chan error, 1)
		start := time.Now()
		go func() {
			intErrCh <- s.Interrupt(context.Background())
		}()

		// Deliver turn/started after 25ms -> Interrupt must wake up right away via turnIDReady (not wait 400ms).
		time.Sleep(25 * time.Millisecond)
		startedLine, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "turn/started",
			"params":  map[string]any{"turn": map[string]any{"id": "native-turn-77"}},
		})
		_, _ = pw.Write(append(startedLine, '\n'))

		intReqRaw := waitForSubstring(t, wire, `"method":"turn/interrupt"`, 2*time.Second)
		var intReq rpcMessage
		if err := json.Unmarshal([]byte(strings.TrimSpace(intReqRaw)), &intReq); err != nil {
			t.Fatal(err)
		}
		okResp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      intReq.ID,
			"result":  map[string]any{},
		})
		_, _ = pw.Write(append(okResp, '\n'))

		if err := <-intErrCh; err != nil {
			t.Fatalf("Interrupt failed: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
			t.Fatalf("expected Interrupt to wake promptly on turnIDReady signal, took %v", elapsed)
		}
		_ = pw.Close()
		<-s.waitDone
	})

	t.Run("multistep_item_completed_reasoning_and_agentMessage_fallback", func(t *testing.T) {
		pr, pw := io.Pipe()
		wire := &syncMemPipe{}
		stream := newEventStream(64)
		s := &codexSession{
			stdin:        wire,
			rpc:          newJSONRPCConn(wire, stream.Done(), "rpc", "codex session closed"),
			waitDone:     make(chan struct{}),
			stream:       stream,
			permRequests: make(map[string]json.RawMessage),
			nativeID:     "codex-thr-ms",
			turnID:       "turn_ms",
			inTurn:       true,
		}
		go s.readLoop(pr)

		writeMsg := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = pw.Write(append(b, '\n'))
		}

		// Step 1: streamed reasoning + agentMessage deltas, followed by item/completed (must NOT duplicate).
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"item": map[string]any{"type": "reasoning", "id": "r1"}}})
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/reasoning/summaryTextDelta", "params": map[string]any{"itemId": "r1", "delta": "think-1"}})
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "reasoning", "id": "r1", "summary": []any{"think-1"}}}})
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/started", "params": map[string]any{"item": map[string]any{"type": "agentMessage", "id": "m1"}}})
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"itemId": "m1", "delta": "msg-1 "}})
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "agentMessage", "id": "m1", "text": "msg-1 "}}})

		// Step 2: non-streamed reasoning + agentMessage completed items (no deltas!) -> MUST emit!
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "reasoning", "id": "r2", "summary": []any{map[string]any{"text": "think-2"}}}}})
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"item": map[string]any{"type": "agentMessage", "id": "m2", "content": []any{map[string]any{"type": "output_text", "text": "msg-2"}}}}})
		writeMsg(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"status": "completed"}})

		var completeEv AgentEvent
		deadline := time.After(2 * time.Second)
		for completeEv.Type != EventTurnComplete {
			select {
			case ev := <-s.Events():
				if ev.Type == EventTurnComplete {
					completeEv = ev
				}
			case <-deadline:
				t.Fatal("timed out waiting for codex multi-step turn_complete")
			}
		}

		if completeEv.MergedThinking != "think-1\n\nthink-2" {
			t.Fatalf("expected step1+step2 thinking without dup or drop, got %q", completeEv.MergedThinking)
		}
		if completeEv.MergedText != "msg-1 msg-2" {
			t.Fatalf("expected step1+step2 text without dup or drop, got %q", completeEv.MergedText)
		}
		_ = pw.Close()
		<-s.waitDone
	})
}

func TestAntigravitySessionDirSanitization(t *testing.T) {
	runtimeDir := filepath.Join(t.TempDir(), "studio", "runtime")
	agyRoot := filepath.Join(filepath.Dir(runtimeDir), "agy-sessions")

	cases := []string{
		"../../outside",
		`..\..\windows\system32`,
		"a/b\\c..d",
		"..",
		"",
		"   ",
	}
	for _, rawID := range cases {
		got := AntigravitySessionDir(runtimeDir, rawID)
		rel, err := filepath.Rel(agyRoot, got)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
			t.Fatalf("AntigravitySessionDir(%q) escaped agy-sessions: got=%q rel=%q err=%v", rawID, got, rel, err)
		}
	}

	// Normal session IDs remain unchanged.
	if got := AntigravitySessionDir(runtimeDir, "sess_abc-123"); filepath.Base(got) != "sess_abc-123" {
		t.Fatalf("expected normal session ID unchanged, got %q", got)
	}
}
