package harness

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"embermesh/internal/quota"
)

// TestMockHarnessHelper acts as a portable fake CLI binary (claude or codex) driven by
// EMBERMESH_MOCK_HARNESS when invoked by the cross-Driver contract test suite.
func TestMockHarnessHelper(t *testing.T) {
	mode := os.Getenv("EMBERMESH_MOCK_HARNESS")
	if mode == "" {
		return
	}
	switch mode {
	case "claude":
		runMockClaudeCLI()
	case "codex":
		runMockCodexCLI()
	case "antigravity":
		runMockACPCLI(true)
	case "acp":
		runMockACPCLI(false)
	case "stderr_crash":
		runMockStderrCrashCLI()
	}
	os.Exit(0)
}

func captureMockPayload(raw []byte) {
	p := os.Getenv("EMBERMESH_MOCK_CAPTURE_PATH")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.Write(append(append([]byte(nil), raw...), '\n'))
}

func runMockStderrCrashCLI() {
	tok := os.Getenv("EMBERMESH_LOCAL_TOKEN")
	if tok == "" {
		tok = os.Getenv("ANTHROPIC_AUTH_TOKEN")
	}
	if tok == "" {
		tok = os.Getenv("OPENAI_API_KEY")
	}
	// Write >4 KiB noise first, then the final diagnostic line containing sensitive tokens.
	_, _ = os.Stderr.WriteString(strings.Repeat("noise-line-0123456789\n", 300))
	_, _ = fmt.Fprintf(os.Stderr, "fatal: auth failed for token=%s header=Bearer abcdef123456 key=sk-testSecret9999\n", tok)
	os.Exit(7)
}

func runMockClaudeCLI() {
	// Verify --settings file exists and contains merged user hooks + session env override,
	// and --allow-dangerously-skip-permissions is passed for bypassPermissions support.
	var settingsPath string
	var sawAllowDanger bool
	for i, a := range os.Args {
		if a == "--settings" && i+1 < len(os.Args) {
			settingsPath = os.Args[i+1]
		}
		if a == "--allow-dangerously-skip-permissions" {
			sawAllowDanger = true
		}
	}
	if !sawAllowDanger {
		os.Exit(5)
	}
	if settingsPath != "" {
		raw, err := os.ReadFile(settingsPath)
		if err != nil {
			os.Exit(2)
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			os.Exit(3)
		}
		envMap, _ := doc["env"].(map[string]any)
		if envMap == nil || !strings.Contains(fmt.Sprint(envMap["ANTHROPIC_BASE_URL"]), "/_s/") {
			os.Exit(4)
		}
	}

	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}

	writeLine(map[string]any{
		"type":       "system",
		"subtype":    "init",
		"session_id": "claude-native-001",
		"model":      "claude-sonnet-4-6",
	})

	activeModel := "claude-sonnet-4-6"
	activePermMode := ""
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var in map[string]any
		if json.Unmarshal(scanner.Bytes(), &in) != nil {
			continue
		}
		switch in["type"] {
		case "control_request":
			req, _ := in["request"].(map[string]any)
			if req != nil {
				switch req["subtype"] {
				case "set_model":
					if m, _ := req["model"].(string); m != "" {
						activeModel = m
					}
				case "set_permission_mode":
					if pm, _ := req["mode"].(string); pm != "" {
						activePermMode = pm
					}
				}
			}
		case "user":
			captureMockPayload(scanner.Bytes())
			// Emit redacted thinking, MCP tool call with subagent path, permission request + cancel, text delta, and result.
			writeLine(map[string]any{
				"type": "stream_event",
				"event": map[string]any{
					"type":    "message_start",
					"message": map[string]any{"id": "msg_1", "model": activeModel},
				},
			})
			writeLine(map[string]any{
				"type":  "stream_event",
				"event": map[string]any{"type": "content_block_start", "content_block": map[string]any{"type": "redacted_thinking"}},
			})
			writeLine(map[string]any{
				"type":               "assistant",
				"parent_tool_use_id": "sub_1",
				"message": map[string]any{
					"id": "msg_1",
					"content": []any{
						map[string]any{"type": "tool_use", "id": "call_1", "name": "mcp__github__list_prs", "input": map[string]any{"repo": "embermesh"}},
					},
				},
			})
			writeLine(map[string]any{
				"type":               "user",
				"parent_tool_use_id": "sub_1",
				"message": map[string]any{
					"content": []any{
						map[string]any{"type": "tool_result", "tool_use_id": "call_1", "content": "ok: 2 PRs"},
					},
				},
			})
			writeLine(map[string]any{
				"type":       "control_request",
				"request_id": "perm_1",
				"request":    map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "go test ./..."}},
			})
			writeLine(map[string]any{
				"type":       "control_cancel_request",
				"request_id": "perm_stale",
				"reason":     "superseded",
			})
		case "control_response":
			replyText := "done with " + activeModel
			if activePermMode != "" {
				replyText += " perm=" + activePermMode
			}
			writeLine(map[string]any{
				"type": "stream_event",
				"event": map[string]any{
					"type":  "content_block_delta",
					"delta": map[string]any{"type": "text_delta", "text": replyText},
				},
			})
			writeLine(map[string]any{
				"type":        "result",
				"model":       activeModel,
				"stop_reason": "end_turn",
				"usage": map[string]any{
					"input_tokens":            120,
					"output_tokens":           45,
					"cache_read_input_tokens": 0,
				},
			})
		}
	}
}

func runMockCodexCLI() {
	// Verify zero plaintext token leaked in CLI arguments and token arrived via EMBERMESH_LOCAL_TOKEN.
	token := os.Getenv("EMBERMESH_LOCAL_TOKEN")
	if token == "" {
		os.Exit(10)
	}
	for _, a := range os.Args {
		if strings.Contains(a, token) {
			os.Exit(11)
		}
	}
	if os.Getenv("OPENAI_API_KEY") != "" {
		os.Exit(12)
	}

	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}

	activeModel := "gpt-5.3-codex"
	activeTurnID := ""
	threadSandbox := ""
	threadApproval := ""
	turnSandboxType := ""
	turnApproval := ""
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var msg rpcMessage
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}
		if len(msg.ID) > 0 && msg.Method == "" {
			var resObj map[string]any
			_ = json.Unmarshal(msg.Result, &resObj)
			dec, _ := resObj["decision"].(string)
			if dec == "decline" {
				continue
			}
			// Permission accepted from Studio -> finish turn!
			reply := fmt.Sprintf("done with %s threadSandbox=%s threadApproval=%s turnSandbox=%s turnApproval=%s decision=%s",
				activeModel, threadSandbox, threadApproval, turnSandboxType, turnApproval, dec)
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"itemId": "msg_c1", "delta": reply},
			})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params": map[string]any{
					"model":  activeModel,
					"status": "completed",
					"usage": map[string]any{
						"inputTokens":  90,
						"outputTokens": 30,
					},
				},
			})
			activeTurnID = ""
			continue
		}

		var params map[string]any
		_ = json.Unmarshal(msg.Params, &params)

		switch msg.Method {
		case "initialize":
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "thread/start", "thread/resume":
			sb, _ := params["sandbox"].(string)
			ap, _ := params["approvalPolicy"].(string)
			if sb != "workspace-write" && sb != "danger-full-access" && sb != "read-only" {
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "Invalid thread sandbox: " + sb},
				})
				continue
			}
			if ap == "" {
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "Missing thread approvalPolicy"},
				})
				continue
			}
			threadSandbox = sb
			threadApproval = ap
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"threadId": "codex-thread-001", "model": activeModel}})
		case "turn/start":
			captureMockPayload(scanner.Bytes())
			if _, invalidSandbox := params["sandbox"]; invalidSandbox {
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "Invalid turn/start param: sandbox must not be set; use sandboxPolicy"},
				})
				continue
			}
			sp, _ := params["sandboxPolicy"].(map[string]any)
			spType, _ := sp["type"].(string)
			if spType != "workspaceWrite" && spType != "dangerFullAccess" {
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "Invalid turn/start sandboxPolicy.type: " + spType},
				})
				continue
			}
			turnSandboxType = spType
			turnApproval, _ = params["approvalPolicy"].(string)
			if m, _ := params["model"].(string); m != "" {
				activeModel = m
			}
			activeTurnID = "codex-turn-1"
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"turn": map[string]any{"id": activeTurnID}}})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/started",
				"params":  map[string]any{"item": map[string]any{"type": "mcpToolCall", "id": "call_1", "server": "github", "tool": "list_prs"}},
			})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/completed",
				"params":  map[string]any{"item": map[string]any{"type": "mcpToolCall", "id": "call_1", "status": "completed", "output": "ok: 2 PRs"}},
			})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "$/cancelRequest",
				"params":  map[string]any{"id": "perm_stale"},
			})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      "perm_1",
				"method":  "item/commandExecution/requestApproval",
				"params":  map[string]any{"command": "go test ./..."},
			})
		case "turn/interrupt":
			tid, _ := params["threadId"].(string)
			ntid, _ := params["turnId"].(string)
			if strings.TrimSpace(tid) == "" || strings.TrimSpace(ntid) == "" || ntid != activeTurnID {
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "Invalid params: missing or mismatched threadId/turnId"},
				})
				continue
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params": map[string]any{
					"turn": map[string]any{"id": activeTurnID, "status": "interrupted"},
				},
			})
			activeTurnID = ""
		}
	}
}

func runDriverContractSuite(t *testing.T, name string, drv Driver, extraEnv map[string]string, expectModelAfterSwitch string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	opts := StartOptions{
		ThreadID:       "thr_contract",
		SessionID:      "sess_contract",
		WorkDir:        t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890",
		GatewayToken:   "secret-session-token-never-in-argv",
		Model:          expectModelAfterSwitch,
		PermissionMode: PermAsk,
		RuntimeDir:     runtimeDir,
		ExtraEnv:       extraEnv,
	}

	sess, err := drv.StartSession(ctx, opts)
	if err != nil {
		t.Fatalf("%s StartSession failed: %v", name, err)
	}
	defer func() { _ = sess.Close() }()

	// Wait for session_ready.
	var gotReady bool
	for !gotReady {
		select {
		case ev := <-sess.Events():
			if ev.Type == EventSessionReady && ev.NativeSessionID != "" {
				gotReady = true
			}
		case <-ctx.Done():
			t.Fatalf("%s timed out waiting for session_ready", name)
		}
	}

	// Switch model before sending prompt -> should take effect without restarting session.
	if err := sess.SetModel(ctx, expectModelAfterSwitch); err != nil {
		t.Fatalf("%s SetModel failed: %v", name, err)
	}

	if err := sess.SendPrompt(ctx, PromptInput{TurnID: "turn_1", Text: "run tests"}); err != nil {
		t.Fatalf("%s SendPrompt failed: %v", name, err)
	}

	var gotToolStart, gotToolResult, gotPermCancel, gotComplete bool
	var lastSeq uint64
	var finalText string
	var finalUsage *TokenUsage

	for !gotComplete {
		select {
		case ev, ok := <-sess.Events():
			if !ok {
				t.Fatalf("%s event channel closed before turn_complete", name)
			}
			if ev.Seq <= lastSeq {
				t.Fatalf("%s non-monotonic seq: prev=%d cur=%d", name, lastSeq, ev.Seq)
			}
			lastSeq = ev.Seq
			switch ev.Type {
			case EventToolUseStart:
				if ev.MCPServer == "github" && ev.ToolName == "list_prs" {
					gotToolStart = true
				}
			case EventToolResult:
				if ev.CallID == "call_1" && strings.Contains(ev.OutputPreview, "2 PRs") {
					gotToolResult = true
				}
			case EventPermissionRequest:
				if err := sess.RespondPermission(ctx, PermissionDecision{RequestID: ev.RequestID, Allow: true}); err != nil {
					t.Fatalf("%s RespondPermission failed: %v", name, err)
				}
			case EventPermissionCancelled:
				if ev.RequestID == "perm_stale" {
					gotPermCancel = true
				}
			case EventTurnComplete:
				gotComplete = true
				finalText = ev.MergedText
				finalUsage = ev.Usage
			}
		case <-ctx.Done():
			t.Fatalf("%s timed out waiting for turn_complete", name)
		}
	}

	if !gotToolStart || !gotToolResult || !gotPermCancel {
		t.Fatalf("%s missing contract events: toolStart=%v toolResult=%v permCancel=%v", name, gotToolStart, gotToolResult, gotPermCancel)
	}
	if !strings.Contains(finalText, expectModelAfterSwitch) {
		t.Fatalf("%s expected applied model %q in reply, got %q", name, expectModelAfterSwitch, finalText)
	}
	if finalUsage == nil || finalUsage.Input == nil || *finalUsage.Input <= 0 || finalUsage.Output == nil || *finalUsage.Output <= 0 {
		t.Fatalf("%s missing TokenUsage: %+v", name, finalUsage)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("%s Close failed: %v", name, err)
	}
}

func TestClaudeAndCodexDriverContracts(t *testing.T) {
	// Verify Claude shallow-merges host ~/.claude/settings.json non-env hooks without mutating host file.
	hostDir := t.TempDir()
	hostSettings := filepath.Join(hostDir, "settings.json")
	hostRaw := `{"hooks":{"PreToolUse":[{"matcher":"Bash"}]},"env":{"ANTHROPIC_BASE_URL":"http://old-global"}}`
	if err := os.WriteFile(hostSettings, []byte(hostRaw), 0o600); err != nil {
		t.Fatal(err)
	}

	claudeDrv := &ClaudeDriver{
		BinaryPath:       os.Args[0],
		UserSettingsPath: hostSettings,
		ExtraArgs:        []string{"-test.run=^TestMockHarnessHelper$", "--"},
	}
	// Verify writeTempSettingsFile preserves hooks and overrides env.
	tmpDir := t.TempDir()
	mergedPath, err := claudeDrv.writeTempSettingsFile(tmpDir, "s_merge", "http://127.0.0.1:17890/_s/s_merge", "tok123")
	if err != nil {
		t.Fatalf("writeTempSettingsFile: %v", err)
	}
	mergedRaw, _ := os.ReadFile(mergedPath)
	if !strings.Contains(string(mergedRaw), "PreToolUse") || !strings.Contains(string(mergedRaw), "/_s/s_merge") {
		t.Fatalf("expected merged settings to keep hooks and override env, got %s", string(mergedRaw))
	}
	// Host file untouched!
	afterHost, _ := os.ReadFile(hostSettings)
	if string(afterHost) != hostRaw {
		t.Fatalf("host ~/.claude/settings.json was mutated!")
	}

	runDriverContractSuite(t, "claude", claudeDrv, map[string]string{
		"EMBERMESH_MOCK_HARNESS": "claude",
	}, "claude-opus-4-7")

	codexDrv := &CodexDriver{
		BinaryPath: os.Args[0],
		ExtraArgs:  []string{"-test.run=^TestMockHarnessHelper$", "--"},
	}
	// Set OPENAI_API_KEY in parent env to verify CodexDriver scrubs it from child.
	t.Setenv("OPENAI_API_KEY", "host-leaked-key")
	runDriverContractSuite(t, "codex", codexDrv, map[string]string{
		"EMBERMESH_MOCK_HARNESS": "codex",
	}, "gpt-5.4")
}

func TestCodexInterruptSendsTurnIDAndCancelsPendingPermission(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	codexDrv := &CodexDriver{
		BinaryPath: os.Args[0],
		ExtraArgs:  []string{"-test.run=^TestMockHarnessHelper$", "--"},
	}
	sess, err := codexDrv.StartSession(ctx, StartOptions{
		ThreadID:       "thr_codex_int",
		SessionID:      "sess_codex_int",
		WorkDir:        t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890",
		GatewayToken:   "tok-codex-int",
		PermissionMode: PermAsk,
		ExtraEnv:       map[string]string{"EMBERMESH_MOCK_HARNESS": "codex"},
	})
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if err := sess.SendPrompt(ctx, PromptInput{TurnID: "turn_int", Text: "long task"}); err != nil {
		t.Fatalf("SendPrompt failed: %v", err)
	}

	// Wait until mock codex pauses on permission approval.
	for {
		select {
		case ev := <-sess.Events():
			if ev.Type == EventPermissionRequest && ev.RequestID == "perm_1" {
				goto doInterrupt
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for EventPermissionRequest")
		}
	}

doInterrupt:
	if err := sess.Interrupt(ctx); err != nil {
		t.Fatalf("Codex Interrupt failed (expected valid threadId+turnId): %v", err)
	}
	var gotPermCancelled, gotInterruptedComplete bool
	for !gotInterruptedComplete {
		select {
		case ev := <-sess.Events():
			if ev.Type == EventPermissionCancelled && ev.RequestID == "perm_1" {
				gotPermCancelled = true
			}
			if ev.Type == EventTurnComplete && ev.StopReason == "interrupted" {
				gotInterruptedComplete = true
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for interrupted turn_complete (permCancelled=%v)", gotPermCancelled)
		}
	}
	if !gotPermCancelled {
		t.Fatal("expected pending permission request to emit EventPermissionCancelled on Interrupt")
	}
}

func runMockACPCLI(expectAntigravityFlags bool) {
	if expectAntigravityFlags {
		var geminiDir string
		var sawACP, sawProcPerSess, sawDisableTel bool
		for i, a := range os.Args {
			switch a {
			case "--gemini-dir":
				if i+1 < len(os.Args) {
					geminiDir = os.Args[i+1]
				}
			case "acp":
				sawACP = true
			case "--process-per-session":
				sawProcPerSess = true
			case "--disable-telemetry":
				sawDisableTel = true
			}
		}
		if geminiDir == "" || !sawACP || !sawProcPerSess || !sawDisableTel {
			os.Exit(20)
		}
		settingsRaw, err := os.ReadFile(filepath.Join(geminiDir, "antigravity-cli", "settings.json"))
		if err != nil {
			os.Exit(21)
		}
		var doc map[string]any
		if json.Unmarshal(settingsRaw, &doc) != nil {
			os.Exit(22)
		}
		if doc["modelProvider"] != "gemini" || doc["toolPermission"] == "" {
			os.Exit(23)
		}
		if !strings.Contains(string(settingsRaw), "/_s/") {
			os.Exit(24)
		}
	}

	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}

	activeModel := "gemini-4-neon-high"
	activeMode := ""
	activeThought := ""
	var pendingPromptID json.RawMessage
	var escapedBlocked, inTreeReadOK bool

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var msg rpcMessage
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}

		// Handle responses from Studio back to Agent (fs/read_text_file & session/request_permission).
		if len(msg.ID) > 0 && msg.Method == "" {
			idStr := strings.Trim(string(msg.ID), `" `)
			switch idStr {
			case "fs_escape":
				if msg.Error != nil && msg.Error.Code == -32001 {
					escapedBlocked = true
				}
				// Next probe an allowed in-worktree file read.
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      "fs_ok",
					"method":  "fs/read_text_file",
					"params":  map[string]any{"path": "inside.txt"},
				})
			case "fs_ok":
				if msg.Error == nil && strings.Contains(string(msg.Result), "hello-worktree") {
					inTreeReadOK = true
				}
				// Now trigger permission cancel + real permission request.
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "$/cancel_request",
					"params":  map[string]any{"id": "perm_stale"},
				})
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      "perm_1",
					"method":  "session/request_permission",
					"params": map[string]any{
						"toolCall": map[string]any{
							"title":    "Bash",
							"rawInput": map[string]any{"command": "go test ./..."},
						},
					},
				})
			case "perm_1":
				replyText := fmt.Sprintf("done with %s mode=%s thought=%s fsGuard=%v/%v",
					activeModel, activeMode, activeThought, escapedBlocked, inTreeReadOK)
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"messageId":     "msg_a1",
							"content":       map[string]any{"type": "text", "text": replyText},
						},
					},
				})
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      pendingPromptID,
					"result": map[string]any{
						"stopReason": "end_turn",
						"model":      activeModel,
						"usage": map[string]any{
							"inputTokens":  110,
							"outputTokens": 42,
						},
					},
				})
				// Emit an outside-turn async update AFTER end_turn to verify OutsideTurn preservation.
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "bg-watcher-note"},
						},
					},
				})
			}
			continue
		}

		var params map[string]any
		_ = json.Unmarshal(msg.Params, &params)

		switch msg.Method {
		case "initialize":
			if caps, _ := params["clientCapabilities"].(map[string]any); caps != nil {
				if _, hasTerminal := caps["terminal"]; hasTerminal {
					os.Exit(25)
				}
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
		case "session/resume":
			// Simulate -32002 not found to test automatic fallback to session/new!
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"error":   map[string]any{"code": -32002, "message": "session not found"},
			})
		case "session/new":
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "acp-sess-001", "model": activeModel}})
		case "session/set_mode":
			if m, _ := params["modeId"].(string); m != "" {
				activeMode = m
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/set_model":
			if m, _ := params["modelId"].(string); m != "" {
				activeModel = m
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/set_config_option":
			if v, _ := params["value"].(string); v != "" {
				activeThought = v
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/prompt":
			captureMockPayload(scanner.Bytes())
			pendingPromptID = append(json.RawMessage(nil), msg.ID...)
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"update": map[string]any{
						"sessionUpdate": "agent_thought_chunk",
						"content":       map[string]any{"type": "text", "text": "planning checks"},
					},
				},
			})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"update": map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "call_1",
						"title":         "mcp__github__list_prs",
						"rawInput":      map[string]any{"repo": "embermesh"},
					},
				},
			})
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"update": map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "call_1",
						"status":        "completed",
						"content":       map[string]any{"type": "text", "text": "ok: 2 PRs"},
					},
				},
			})
			// Probe worktree escape guard first!
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      "fs_escape",
				"method":  "fs/read_text_file",
				"params":  map[string]any{"path": "../outside.txt"},
			})
		}
	}
}

func TestAntigravityAndCustomACPDriverContracts(t *testing.T) {
	// 1. Standard cross-Driver contract suite for AntigravityDriver (isolated --gemini-dir)
	//    and Custom ACPDriver.
	agyDrv := &AntigravityDriver{
		BinaryPath:   os.Args[0],
		ExtraArgs:    []string{"-test.run=^TestMockHarnessHelper$", "--"},
		ThoughtLevel: "high",
	}
	runDriverContractSuite(t, "antigravity", agyDrv, map[string]string{
		"EMBERMESH_MOCK_HARNESS": "antigravity",
	}, "gemini-4-neon-high")

	acpDrv := NewCustomACPDriver(
		os.Args[0],
		[]string{"-test.run=^TestMockHarnessHelper$", "--"},
		map[string]string{"EMBERMESH_MOCK_HARNESS": "acp"},
	)
	acpDrv.ThoughtLevel = "medium"
	runDriverContractSuite(t, "custom_acp", acpDrv, nil, "gemini-4-carbon")

	// 2. Deep ACP verification: resume -32002 fallback + mode/model/thought_level re-apply +
	//    worktree escape sandbox + outside-turn event preservation + isolated dir cleanup.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "inside.txt"), []byte("hello-worktree"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(t.TempDir(), "runtime")

	sess, err := agyDrv.StartSession(ctx, StartOptions{
		ThreadID:       "thr_agy_deep",
		SessionID:      "sess_agy_deep",
		WorkDir:        workDir,
		GatewayBaseURL: "http://127.0.0.1:17890",
		GatewayToken:   "tok-agy-deep",
		Model:          "gemini-4-neon-high",
		PermissionMode: PermAcceptEdits,
		ResumeNativeID: "stale-native-id",
		RuntimeDir:     runtimeDir,
		ExtraEnv:       map[string]string{"EMBERMESH_MOCK_HARNESS": "antigravity"},
	})
	if err != nil {
		t.Fatalf("Antigravity StartSession failed: %v", err)
	}
	defer func() { _ = sess.Close() }()

	isolatedDir := AntigravitySessionDir(runtimeDir, "sess_agy_deep")
	settingsPath := filepath.Join(isolatedDir, "antigravity-cli", "settings.json")
	if _, err := os.Stat(settingsPath); err != nil {
		t.Fatalf("expected isolated settings.json to exist while session active: %v", err)
	}

	// Dynamic SetModel mid-session must append the new model into settings.json atomically.
	if err := sess.SetModel(ctx, "gemini-4-custom-live"); err != nil {
		t.Fatalf("dynamic SetModel failed: %v", err)
	}
	rawSettings, err := os.ReadFile(settingsPath)
	if err != nil || !strings.Contains(string(rawSettings), "gemini-4-custom-live") || !strings.Contains(string(rawSettings), "/_s/sess_agy_deep/models/gemini-4-custom-live") {
		t.Fatalf("expected dynamic SetModel to persist custom model into settings.json, err=%v raw=%s", err, string(rawSettings))
	}

	// Drain session_ready
	ev := <-sess.Events()
	if ev.Type != EventSessionReady || ev.NativeSessionID != "acp-sess-001" {
		t.Fatalf("expected fallback session/new native ID acp-sess-001, got %+v", ev)
	}

	if err := sess.SendPrompt(ctx, PromptInput{TurnID: "turn_deep", Text: "check sandbox"}); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}

	var completeText string
	var gotOutsideTurn bool
	deadline := time.After(5 * time.Second)
	for completeText == "" || !gotOutsideTurn {
		select {
		case e, ok := <-sess.Events():
			if !ok {
				t.Fatalf("events closed early (completeText=%q outsideTurn=%v)", completeText, gotOutsideTurn)
			}
			switch e.Type {
			case EventPermissionRequest:
				_ = sess.RespondPermission(ctx, PermissionDecision{RequestID: e.RequestID, Allow: true})
			case EventTurnComplete:
				completeText = e.MergedText
			case EventTextDelta:
				if e.OutsideTurn && strings.Contains(e.Delta, "bg-watcher-note") {
					gotOutsideTurn = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for turn_complete and outside-turn update (completeText=%q outsideTurn=%v)", completeText, gotOutsideTurn)
		}
	}

	if !strings.Contains(completeText, "mode=accept-edits") ||
		!strings.Contains(completeText, "thought=high") ||
		!strings.Contains(completeText, "fsGuard=true/true") {
		t.Fatalf("ACP re-apply or worktree sandbox check failed: %q", completeText)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Persistent agy-sessions dir must survive Close() so session/resume works across restarts.
	if _, err := os.Stat(settingsPath); err != nil {
		t.Fatalf("expected persistent agy-sessions dir to survive Close, stat err=%v", err)
	}
}

func TestTurnAttributionAggregatorSettleBarrierAndTerminalExclusion(t *testing.T) {
	agg := NewTurnAttributionAggregator(nil)
	agg.SetSettleWindows(60*time.Millisecond, 220*time.Millisecond)

	agg.BeginTurn("sess_1", "turn_1")
	agg.OnOutboundStart("sess_1", "agent")
	// Terminal traffic MUST be ignored.
	agg.OnOutboundStart("sess_1", "terminal")
	agg.OnOutboundDone(quota.OutboundRecord{
		SessionID:    "sess_1",
		Source:       "terminal",
		NodeName:     "Terminal-Node",
		Model:        "gpt-5.4",
		DurationMs:   9999,
		RemainingPct: 10,
	})

	// Fast auxiliary title request (300ms Haiku) vs main coding request (4500ms Sonnet) arriving 40ms AFTER turn_complete!
	agg.OnOutboundDone(quota.OutboundRecord{
		SessionID:    "sess_1",
		Source:       "agent",
		NodeName:     "Partner-Alex",
		Model:        "claude-haiku-4-5",
		DurationMs:   300,
		RemainingPct: 78,
	})

	agg.OnOutboundStart("sess_1", "agent")
	go func() {
		time.Sleep(40 * time.Millisecond)
		agg.OnOutboundDone(quota.OutboundRecord{
			SessionID:    "sess_1",
			Source:       "agent",
			NodeName:     "Home-PC",
			Model:        "claude-sonnet-4-6",
			DurationMs:   4500,
			RemainingPct: 74,
			WasFailover:  true,
		})
	}()

	attr := agg.FinalizeTurn(context.Background(), "sess_1", "turn_1")
	if attr == nil {
		t.Fatal("expected non-nil TurnAttribution")
	}
	if attr.RequestCount != 2 {
		t.Fatalf("expected RequestCount=2 (excluding terminal), got %+v", attr)
	}
	if attr.PrimaryModel != "claude-sonnet-4-6" {
		t.Fatalf("expected duration-weighted PrimaryModel=claude-sonnet-4-6, got %q", attr.PrimaryModel)
	}
	if len(attr.NodesUsed) != 2 || attr.NodesUsed[0] != "Partner-Alex" || attr.NodesUsed[1] != "Home-PC" {
		t.Fatalf("unexpected NodesUsed trail: %+v", attr.NodesUsed)
	}
	if attr.LatestRemainingPct != 74 || attr.FailoverCount != 1 {
		t.Fatalf("unexpected remaining/failover: %+v", attr)
	}

	// Auxiliary CLI side-calls (e.g. gemini-3.1-flash-lite) must not override a faster primary model.
	agg.BeginTurn("sess_aux", "turn_aux")
	agg.OnOutboundDone(quota.OutboundRecord{SessionID: "sess_aux", Source: "agent", IsSelf: true, Model: "gemini-3.1-flash-lite", DurationMs: 2200})
	agg.OnOutboundDone(quota.OutboundRecord{SessionID: "sess_aux", Source: "agent", IsSelf: true, Model: "gemini-4-neon", DurationMs: 1100})
	auxAttr := agg.FinalizeTurn(context.Background(), "sess_aux", "turn_aux")
	if auxAttr == nil || auxAttr.PrimaryModel != "gemini-4-neon" {
		t.Fatalf("expected primary model gemini-4-neon over flash-lite side-call, got %+v", auxAttr)
	}
}

func TestTurnAttributionInFlightBarrierFailoverDedupAndZeroPct(t *testing.T) {
	agg := NewTurnAttributionAggregator(nil)
	agg.SetSettleWindows(40*time.Millisecond, 300*time.Millisecond)

	// 1. Single request longer than quietWindow: OnOutboundStart prevents 0ms short-circuit in FinalizeTurn.
	agg.BeginTurn("sess_long", "turn_long")
	agg.OnOutboundStart("sess_long", "agent")
	time.Sleep(55 * time.Millisecond) // > quietWindow before FinalizeTurn starts

	go func() {
		time.Sleep(35 * time.Millisecond)
		// 2. OnFailover + OnOutboundDone(WasFailover:true) must count once, not twice.
		agg.OnFailover(quota.FailoverEvent{SessionID: "sess_long", FromNode: "n1", ToNode: "n2"})
		// 3. Explicit HasRemainingPct:true with 0% must record 0 (not keep -1 or prior value).
		agg.OnOutboundDone(quota.OutboundRecord{
			SessionID:       "sess_long",
			Source:          "agent",
			NodeName:        "n2",
			Model:           "claude-sonnet-4-6",
			DurationMs:      200,
			RemainingPct:    0,
			HasRemainingPct: true,
			WasFailover:     true,
		})
	}()

	attr := agg.FinalizeTurn(context.Background(), "sess_long", "turn_long")
	if attr == nil {
		t.Fatal("expected FinalizeTurn to wait for in-flight request instead of short-circuiting")
	}
	if attr.RequestCount != 1 {
		t.Fatalf("expected RequestCount=1, got %+v", attr)
	}
	if attr.FailoverCount != 1 {
		t.Fatalf("expected deduplicated FailoverCount=1, got %d", attr.FailoverCount)
	}
	if attr.LatestRemainingPct != 0 {
		t.Fatalf("expected exact 0%% LatestRemainingPct, got %v", attr.LatestRemainingPct)
	}
}

type nopWriteCloser struct{ *strings.Builder }

func (nopWriteCloser) Close() error { return nil }

func TestACPUnknownInboundRPCRepliesMethodNotFound(t *testing.T) {
	var out strings.Builder
	sess := &acpSession{
		stdin:  nopWriteCloser{&out},
		stream: newEventStream(16),
	}

	// Notification without ID or with explicit JSON null ID must NOT elicit a response.
	sess.handleACPInbound(rpcMessage{
		JSONRPC: "2.0",
		Method:  "custom/unhandled_notification",
		Params:  json.RawMessage(`{}`),
	})
	sess.handleACPInbound(rpcMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`null`),
		Method:  "custom/null_id_notification",
		Params:  json.RawMessage(`{}`),
	})
	if out.Len() != 0 {
		t.Fatalf("expected no reply for notification, got %q", out.String())
	}

	// Request with ID MUST receive JSON-RPC -32601 Method not found immediately.
	sess.handleACPInbound(rpcMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`"term_1"`),
		Method:  "terminal/create",
		Params:  json.RawMessage(`{"command":"ls"}`),
	})

	var resp rpcMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &resp); err != nil {
		t.Fatalf("failed to decode JSON-RPC error response %q: %v", out.String(), err)
	}
	if string(resp.ID) != `"term_1"` {
		t.Fatalf("expected response id \"term_1\", got %s", string(resp.ID))
	}
	if resp.Error == nil || resp.Error.Code != -32601 || !strings.Contains(resp.Error.Message, "terminal/create") {
		t.Fatalf("expected -32601 method not found error, got %+v", resp.Error)
	}
}

func TestACPFSSandboxSizeLimitSymlinkAndPerm(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	sess := &acpSession{
		workDir:  root,
		stdin:    nopWriteCloser{&out},
		stream:   newEventStream(16),
		permMode: PermAcceptEdits,
	}

	// 1. Oversized file (>4 MiB) must fail with -32002.
	bigFile := filepath.Join(root, "big.bin")
	if err := os.WriteFile(bigFile, make([]byte, maxACPReadFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	sess.handleFSReadTextFile(json.RawMessage(`"big"`), map[string]any{"path": "big.bin"})
	if !strings.Contains(out.String(), "-32002") {
		t.Fatalf("expected -32002 for >4MiB file, got %q", out.String())
	}

	// 2. Directory read must fail with -32002.
	out.Reset()
	if err := os.MkdirAll(filepath.Join(root, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	sess.handleFSReadTextFile(json.RawMessage(`"dir"`), map[string]any{"path": "subdir"})
	if !strings.Contains(out.String(), "-32002") {
		t.Fatalf("expected -32002 for directory read, got %q", out.String())
	}

	// 3. Symlink pointing outside worktree must be rejected by resolveWorktreeSafePath.
	linkPath := filepath.Join(root, "escape-link.txt")
	if err := os.Symlink(outsideFile, linkPath); err == nil {
		if _, err := sess.resolveWorktreeSafePath("escape-link.txt"); err == nil {
			t.Fatal("expected symlink escaping worktree to be denied")
		}
	}

	// 4. Write new file uses readable workspace mode (not restricted failure) and succeeds.
	out.Reset()
	sess.handleFSWriteTextFile(json.RawMessage(`"w1"`), map[string]any{"path": "nested/hello.txt", "content": "hi"})
	if strings.Contains(out.String(), `"error"`) {
		t.Fatalf("unexpected write error: %q", out.String())
	}
	if raw, err := os.ReadFile(filepath.Join(root, "nested", "hello.txt")); err != nil || string(raw) != "hi" {
		t.Fatalf("written file mismatch: err=%v raw=%q", err, string(raw))
	}
}

func TestACPSetModelDedupAndConcurrentAntigravitySettings(t *testing.T) {
	// 1. SendPrompt with unchanged model must NOT invoke onSetModel or send redundant session/set_model RPC.
	out := &syncMemPipe{}
	var onSetCalls int
	sessCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess := &acpSession{
		stdin:        out,
		sessCtx:      sessCtx,
		sessCancel:   cancel,
		stream:       newEventStream(16),
		permRequests: make(map[string]acpPermRequest),
		nativeID:     "acp-dedup-1",
		model:        "gemini-4-neon-high",
		onSetModel: func(m string) error {
			onSetCalls++
			return nil
		},
	}
	if err := sess.SendPrompt(context.Background(), PromptInput{TurnID: "t1", Text: "hi", Model: "gemini-4-neon-high"}); err != nil {
		t.Fatalf("SendPrompt same model: %v", err)
	}
	if onSetCalls != 0 || strings.Contains(out.String(), "session/set_model") {
		t.Fatalf("expected no set_model for unchanged model, onSetCalls=%d wire=%s", onSetCalls, out.String())
	}

	// Finish t1 cleanly so t2 is not rejected as an overlapping concurrent prompt.
	waitForSubstring(t, out, `"method":"session/prompt"`, time.Second)
	sess.stateMu.Lock()
	turn := sess.activeTurn
	key := ""
	if turn != nil {
		key = turn.rpcKey
	}
	sess.stateMu.Unlock()
	if key != "" {
		sess.finishPromptTurn(turn, json.RawMessage(`{"stopReason":"end_turn"}`), nil)
		sess.ensureRPC().resolvePendingRPC(rpcMessage{ID: json.RawMessage(key), Result: json.RawMessage(`{"stopReason":"end_turn"}`)})
	}
	sess.promptWG.Wait()

	// Changing to a new model MUST invoke onSetModel and send session/set_model RPC.
	out.Reset()
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer shortCancel()
	_ = sess.SendPrompt(shortCtx, PromptInput{TurnID: "t2", Text: "hi", Model: "gemini-4-carbon"})
	if onSetCalls != 1 || !strings.Contains(out.String(), `"method":"session/set_model"`) || !strings.Contains(out.String(), `"gemini-4-carbon"`) {
		t.Fatalf("expected set_model RPC for changed model, onSetCalls=%d wire=%s", onSetCalls, out.String())
	}
	_ = sess.Close()

	// 2. Concurrent SetModel calls on AntigravityDriver serialize settings.json RMW without losing entries.
	ctx, tCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer tCancel()
	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	agyDrv := &AntigravityDriver{
		BinaryPath: os.Args[0],
		ExtraArgs:  []string{"-test.run=^TestMockHarnessHelper$", "--"},
	}
	live, err := agyDrv.StartSession(ctx, StartOptions{
		ThreadID:       "thr_conc",
		SessionID:      "sess_conc",
		WorkDir:        t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890",
		GatewayToken:   "tok-conc",
		Model:          "gemini-4-neon-high",
		RuntimeDir:     runtimeDir,
		ExtraEnv:       map[string]string{"EMBERMESH_MOCK_HARNESS": "antigravity"},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer func() { _ = live.Close() }()

	models := []string{"gemini-conc-a", "gemini-conc-b", "gemini-conc-c", "gemini-conc-d"}
	var wg sync.WaitGroup
	for _, m := range models {
		wg.Add(1)
		go func(model string) {
			defer wg.Done()
			if err := live.SetModel(ctx, model); err != nil {
				t.Errorf("concurrent SetModel(%s): %v", model, err)
			}
		}(m)
	}
	wg.Wait()

	settingsPath := filepath.Join(AntigravitySessionDir(runtimeDir, "sess_conc"), "antigravity-cli", "settings.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("settings.json corrupted after concurrent SetModel: %v", err)
	}
	for _, m := range models {
		if !strings.Contains(string(raw), m) {
			t.Fatalf("lost concurrent model %q in settings.json: %s", m, string(raw))
		}
	}
}

func TestStderrTailBufferBoundedAndRedacted(t *testing.T) {
	buf := newStderrTailBuffer(4096)
	// Write 16 KiB with multi-byte UTF-8 runes to confirm memory stays <= 4096 and UTF-8 stays valid.
	chunk := strings.Repeat("中文日志前缀-", 200) + "\n"
	for i := 0; i < 6; i++ {
		_, _ = buf.Write([]byte(chunk))
	}
	_, _ = buf.Write([]byte("final error: tok=my-gw-secret-42 Bearer xyz987654321 sk-liveKey123456789\n"))

	if buf.Len() > 4096 {
		t.Fatalf("stderr buffer exceeded 4096 bytes: got %d", buf.Len())
	}
	sum := buf.Summary("my-gw-secret-42")
	if len(sum) > maxStderrSummaryBytes {
		t.Fatalf("summary exceeded max bytes: got %d", len(sum))
	}
	if strings.Contains(sum, "my-gw-secret-42") || strings.Contains(sum, "xyz987654321") || strings.Contains(sum, "sk-liveKey123456789") {
		t.Fatalf("sensitive token leaked in summary: %q", sum)
	}
	if !strings.Contains(sum, "final error:") || !strings.Contains(sum, "[REDACTED]") {
		t.Fatalf("expected tail error and [REDACTED] placeholder in summary: %q", sum)
	}
}

func TestHarnessStderrDiagnosticsRedactedOnCrash(t *testing.T) {
	const gwTok = "em-gw-secret-token-998877"
	assertRedactedDiag := func(t *testing.T, label, msg string) {
		t.Helper()
		if !strings.Contains(msg, "fatal: auth failed") {
			t.Fatalf("%s missing stderr diagnostic reason: %q", label, msg)
		}
		if !strings.Contains(msg, "[REDACTED]") {
			t.Fatalf("%s missing [REDACTED] marker: %q", label, msg)
		}
		if strings.Contains(msg, gwTok) || strings.Contains(msg, "abcdef123456") || strings.Contains(msg, "sk-testSecret9999") {
			t.Fatalf("%s leaked secret in diagnostic: %q", label, msg)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	baseOpts := StartOptions{
		ThreadID:       "thr_crash",
		SessionID:      "sess_crash",
		WorkDir:        t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890",
		GatewayToken:   gwTok,
		RuntimeDir:     filepath.Join(t.TempDir(), "runtime"),
		ExtraEnv:       map[string]string{"EMBERMESH_MOCK_HARNESS": "stderr_crash"},
	}

	// 1. Codex handshake failure includes redacted stderr summary.
	codexDrv := &CodexDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	if _, err := codexDrv.StartSession(ctx, baseOpts); err == nil {
		t.Fatal("expected codex handshake failure")
	} else {
		assertRedactedDiag(t, "codex", err.Error())
	}

	// 2. ACP handshake failure includes redacted stderr summary.
	acpDrv := NewCustomACPDriver(os.Args[0], []string{"-test.run=^TestMockHarnessHelper$", "--"}, nil)
	if _, err := acpDrv.StartSession(ctx, baseOpts); err == nil {
		t.Fatal("expected acp handshake failure")
	} else {
		assertRedactedDiag(t, "acp", err.Error())
	}

	// 3. Claude non-zero exit attaches redacted stderr summary to EventExited.Reason.
	claudeDrv := &ClaudeDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	sess, err := claudeDrv.StartSession(ctx, baseOpts)
	if err != nil {
		t.Fatalf("claude StartSession unexpected err: %v", err)
	}
	defer func() { _ = sess.Close() }()
	for ev := range sess.Events() {
		if ev.Type == EventExited {
			if ev.ExitCode == nil || *ev.ExitCode == 0 {
				t.Fatalf("expected non-zero exit code, got %+v", ev)
			}
			assertRedactedDiag(t, "claude", ev.Reason)
			return
		}
	}
	t.Fatal("claude session closed without EventExited")
}

func waitTurnCompleteCheckingPerm(t *testing.T, ctx context.Context, sess SessionHandle, allowPermEvent bool) string {
	t.Helper()
	for {
		select {
		case ev, ok := <-sess.Events():
			if !ok {
				t.Fatal("session events closed before turn_complete")
			}
			if ev.Type == EventPermissionRequest {
				if !allowPermEvent {
					t.Fatalf("unexpected EventPermissionRequest in PermAuto mode: %+v", ev)
				}
				if err := sess.RespondPermission(ctx, PermissionDecision{RequestID: ev.RequestID, Allow: true}); err != nil {
					t.Fatalf("RespondPermission: %v", err)
				}
			}
			if ev.Type == EventTurnComplete {
				return ev.MergedText
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for EventTurnComplete")
		}
	}
}

func TestCodexPermAutoStartupAndHotSwitch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	codexDrv := &CodexDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	baseOpts := StartOptions{
		ThreadID: "thr_codex_auto", SessionID: "sess_codex_auto", WorkDir: t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890", GatewayToken: "tok-codex-auto",
		ExtraEnv: map[string]string{"EMBERMESH_MOCK_HARNESS": "codex"},
	}

	// 1. Start directly in PermAuto: thread/start gets danger-full-access, turn/start gets dangerFullAccess + never.
	autoOpts := baseOpts
	autoOpts.PermissionMode = PermAuto
	sess1, err := codexDrv.StartSession(ctx, autoOpts)
	if err != nil {
		t.Fatalf("StartSession(PermAuto): %v", err)
	}
	defer func() { _ = sess1.Close() }()
	if err := sess1.SendPrompt(ctx, PromptInput{TurnID: "t_auto", Text: "go clean -cache"}); err != nil {
		t.Fatalf("SendPrompt(PermAuto): %v", err)
	}
	reply1 := waitTurnCompleteCheckingPerm(t, ctx, sess1, false)
	for _, want := range []string{"threadSandbox=danger-full-access", "threadApproval=never", "turnSandbox=dangerFullAccess", "turnApproval=never", "decision=acceptForSession"} {
		if !strings.Contains(reply1, want) {
			t.Fatalf("expected %q in PermAuto reply, got %q", want, reply1)
		}
	}

	// 2. Start in PermAcceptEdits, then hot-switch to PermAuto on the next SendPrompt without restart.
	editOpts := baseOpts
	editOpts.PermissionMode = PermAcceptEdits
	sess2, err := codexDrv.StartSession(ctx, editOpts)
	if err != nil {
		t.Fatalf("StartSession(PermAcceptEdits): %v", err)
	}
	defer func() { _ = sess2.Close() }()
	if err := sess2.SendPrompt(ctx, PromptInput{TurnID: "t_edit", Text: "edit file"}); err != nil {
		t.Fatalf("SendPrompt(PermAcceptEdits): %v", err)
	}
	reply2 := waitTurnCompleteCheckingPerm(t, ctx, sess2, true)
	if !strings.Contains(reply2, "threadSandbox=workspace-write") || !strings.Contains(reply2, "turnSandbox=workspaceWrite") || !strings.Contains(reply2, "turnApproval=on-request") {
		t.Fatalf("unexpected PermAcceptEdits reply: %q", reply2)
	}
	if err := sess2.SendPrompt(ctx, PromptInput{TurnID: "t_hot", Text: "go clean -cache", PermissionMode: PermAuto}); err != nil {
		t.Fatalf("SendPrompt(hot PermAuto): %v", err)
	}
	reply3 := waitTurnCompleteCheckingPerm(t, ctx, sess2, false)
	if !strings.Contains(reply3, "turnSandbox=dangerFullAccess") || !strings.Contains(reply3, "turnApproval=never") || !strings.Contains(reply3, "decision=acceptForSession") {
		t.Fatalf("expected hot-switched dangerFullAccess+auto-approve reply, got %q", reply3)
	}
}

func TestClaudeAndACPPermAutoHotSwitch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Claude: start in PermAcceptEdits, hot-switch to PermAuto -> sends set_permission_mode bypassPermissions & auto-allows can_use_tool.
	claudeDrv := &ClaudeDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	cSess, err := claudeDrv.StartSession(ctx, StartOptions{
		ThreadID: "thr_cl_auto", SessionID: "sess_cl_auto", WorkDir: t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890", GatewayToken: "tok-cl-auto",
		PermissionMode: PermAcceptEdits, RuntimeDir: filepath.Join(t.TempDir(), "rt"),
		ExtraEnv: map[string]string{"EMBERMESH_MOCK_HARNESS": "claude"},
	})
	if err != nil {
		t.Fatalf("Claude StartSession: %v", err)
	}
	defer func() { _ = cSess.Close() }()
	if err := cSess.SendPrompt(ctx, PromptInput{TurnID: "t_cl", Text: "clean", PermissionMode: PermAuto}); err != nil {
		t.Fatalf("Claude SendPrompt(PermAuto): %v", err)
	}
	if reply := waitTurnCompleteCheckingPerm(t, ctx, cSess, false); !strings.Contains(reply, "perm=bypassPermissions") {
		t.Fatalf("expected Claude bypassPermissions hot-switch, got %q", reply)
	}

	// 2. Antigravity/ACP: start in PermAcceptEdits, hot-switch to PermAuto -> updates settings.json + session/set_mode auto & auto-allows request_permission.
	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "inside.txt"), []byte("hello-worktree"), 0o600)
	rtDir := filepath.Join(t.TempDir(), "rt")
	agyDrv := &AntigravityDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	aSess, err := agyDrv.StartSession(ctx, StartOptions{
		ThreadID: "thr_agy_auto", SessionID: "sess_agy_auto", WorkDir: workDir,
		GatewayBaseURL: "http://127.0.0.1:17890", GatewayToken: "tok-agy-auto",
		Model: "gemini-4-neon-high", PermissionMode: PermAcceptEdits, RuntimeDir: rtDir,
		ExtraEnv: map[string]string{"EMBERMESH_MOCK_HARNESS": "antigravity"},
	})
	if err != nil {
		t.Fatalf("Antigravity StartSession: %v", err)
	}
	defer func() { _ = aSess.Close() }()
	if err := aSess.SendPrompt(ctx, PromptInput{TurnID: "t_agy", Text: "clean", PermissionMode: PermAuto}); err != nil {
		t.Fatalf("Antigravity SendPrompt(PermAuto): %v", err)
	}
	if reply := waitTurnCompleteCheckingPerm(t, ctx, aSess, false); !strings.Contains(reply, "mode=auto") {
		t.Fatalf("expected ACP mode=auto hot-switch, got %q", reply)
	}
	settingsPath := filepath.Join(AntigravitySessionDir(rtDir, "sess_agy_auto"), "antigravity-cli", "settings.json")
	if raw, err := os.ReadFile(settingsPath); err != nil || !strings.Contains(string(raw), `"toolPermission": "always-proceed"`) {
		t.Fatalf("expected settings.json toolPermission updated to always-proceed, err=%v raw=%s", err, string(raw))
	}
}

func testMinimalPNG() []byte {
	// Valid 1x1 transparent PNG.
	raw, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	return raw
}

func readCapturedJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read capture file %s: %v", path, err)
	}
	line := strings.TrimSpace(strings.Split(strings.TrimSpace(string(raw)), "\n")[0])
	var doc map[string]any
	if err := json.Unmarshal([]byte(line), &doc); err != nil {
		t.Fatalf("unmarshal captured payload: %v (raw=%s)", err, line)
	}
	return doc
}

func TestHarnessSendPromptMultimodalAttachments(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	txtPath := filepath.Join(dir, "spec.txt")
	binPath := filepath.Join(dir, "archive.bin")
	pngBytes := testMinimalPNG()
	wantB64 := base64.StdEncoding.EncodeToString(pngBytes)
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txtPath, []byte("hello attachment text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte{0x00, 0x01, 0x02, 0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	atts := []Attachment{
		{Kind: "image", Path: imgPath, Name: "shot.png"},
		{Kind: "file", Path: txtPath, Name: "spec.txt"},
		{Kind: "file", Path: binPath, Name: "archive.bin"},
	}

	assertCodexAttachmentPayload(t, ctx, atts, imgPath)
	assertClaudeAttachmentPayload(t, ctx, atts, wantB64)
	assertACPAttachmentPayload(t, ctx, atts, wantB64)
}

func assertCodexAttachmentPayload(t *testing.T, ctx context.Context, atts []Attachment, imgPath string) {
	t.Helper()
	capPath := filepath.Join(t.TempDir(), "codex_cap.jsonl")
	drv := &CodexDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	sess, err := drv.StartSession(ctx, StartOptions{
		ThreadID: "thr_cx_att", SessionID: "sess_cx_att", WorkDir: t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890", GatewayToken: "tok-cx-att", PermissionMode: PermAuto,
		ExtraEnv: map[string]string{"EMBERMESH_MOCK_HARNESS": "codex", "EMBERMESH_MOCK_CAPTURE_PATH": capPath},
	})
	if err != nil {
		t.Fatalf("Codex StartSession: %v", err)
	}
	defer func() { _ = sess.Close() }()
	if err := sess.SendPrompt(ctx, PromptInput{TurnID: "t_cx", Text: "check attachments", Attachments: atts}); err != nil {
		t.Fatalf("Codex SendPrompt: %v", err)
	}
	waitTurnCompleteCheckingPerm(t, ctx, sess, false)

	doc := readCapturedJSON(t, capPath)
	params, _ := doc["params"].(map[string]any)
	items, _ := params["input"].([]any)
	if len(items) != 2 {
		t.Fatalf("Codex expected 2 input items (text + localImage), got %+v", items)
	}
	txtItem, _ := items[0].(map[string]any)
	imgItem, _ := items[1].(map[string]any)
	txtVal, _ := txtItem["text"].(string)
	if txtItem["type"] != "text" || !strings.Contains(txtVal, "check attachments") ||
		!strings.Contains(txtVal, "hello attachment text") || !strings.Contains(txtVal, `name="archive.bin"`) {
		t.Fatalf("unexpected Codex text item: %+v", txtItem)
	}
	if imgItem["type"] != "localImage" || imgItem["path"] != imgPath {
		t.Fatalf("unexpected Codex localImage item: %+v", imgItem)
	}
}

func assertClaudeAttachmentPayload(t *testing.T, ctx context.Context, atts []Attachment, wantB64 string) {
	t.Helper()
	capPath := filepath.Join(t.TempDir(), "claude_cap.jsonl")
	drv := &ClaudeDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	sess, err := drv.StartSession(ctx, StartOptions{
		ThreadID: "thr_cl_att", SessionID: "sess_cl_att", WorkDir: t.TempDir(),
		GatewayBaseURL: "http://127.0.0.1:17890", GatewayToken: "tok-cl-att", PermissionMode: PermAuto,
		RuntimeDir: filepath.Join(t.TempDir(), "rt"),
		ExtraEnv:   map[string]string{"EMBERMESH_MOCK_HARNESS": "claude", "EMBERMESH_MOCK_CAPTURE_PATH": capPath},
	})
	if err != nil {
		t.Fatalf("Claude StartSession: %v", err)
	}
	defer func() { _ = sess.Close() }()
	if err := sess.SendPrompt(ctx, PromptInput{TurnID: "t_cl", Text: "check attachments", Attachments: atts}); err != nil {
		t.Fatalf("Claude SendPrompt: %v", err)
	}
	waitTurnCompleteCheckingPerm(t, ctx, sess, false)

	doc := readCapturedJSON(t, capPath)
	msg, _ := doc["message"].(map[string]any)
	blocks, _ := msg["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("Claude expected 2 content blocks (image + text), got %+v", blocks)
	}
	imgBlk, _ := blocks[0].(map[string]any)
	src, _ := imgBlk["source"].(map[string]any)
	if imgBlk["type"] != "image" || src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] != wantB64 {
		t.Fatalf("unexpected Claude image block: %+v", imgBlk)
	}
	txtBlk, _ := blocks[1].(map[string]any)
	txtVal, _ := txtBlk["text"].(string)
	if txtBlk["type"] != "text" || !strings.Contains(txtVal, "hello attachment text") || !strings.Contains(txtVal, `name="archive.bin"`) {
		t.Fatalf("unexpected Claude text block: %+v", txtBlk)
	}
}

func assertACPAttachmentPayload(t *testing.T, ctx context.Context, atts []Attachment, wantB64 string) {
	t.Helper()
	capPath := filepath.Join(t.TempDir(), "acp_cap.jsonl")
	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "inside.txt"), []byte("hello-worktree"), 0o600)
	drv := &AntigravityDriver{BinaryPath: os.Args[0], ExtraArgs: []string{"-test.run=^TestMockHarnessHelper$", "--"}}
	sess, err := drv.StartSession(ctx, StartOptions{
		ThreadID: "thr_acp_att", SessionID: "sess_acp_att", WorkDir: workDir,
		GatewayBaseURL: "http://127.0.0.1:17890", GatewayToken: "tok-acp-att",
		Model: "gemini-4-neon-high", PermissionMode: PermAuto, RuntimeDir: filepath.Join(t.TempDir(), "rt"),
		ExtraEnv: map[string]string{"EMBERMESH_MOCK_HARNESS": "antigravity", "EMBERMESH_MOCK_CAPTURE_PATH": capPath},
	})
	if err != nil {
		t.Fatalf("ACP StartSession: %v", err)
	}
	defer func() { _ = sess.Close() }()
	if err := sess.SendPrompt(ctx, PromptInput{TurnID: "t_acp", Text: "check attachments", Attachments: atts}); err != nil {
		t.Fatalf("ACP SendPrompt: %v", err)
	}
	waitTurnCompleteCheckingPerm(t, ctx, sess, false)

	doc := readCapturedJSON(t, capPath)
	params, _ := doc["params"].(map[string]any)
	prompt, _ := params["prompt"].([]any)
	if len(prompt) != 4 {
		t.Fatalf("ACP expected 4 prompt blocks (image, resource, resource_link, text), got %+v", prompt)
	}
	imgBlk, _ := prompt[0].(map[string]any)
	if imgBlk["type"] != "image" || imgBlk["mimeType"] != "image/png" || imgBlk["data"] != wantB64 {
		t.Fatalf("unexpected ACP image block: %+v", imgBlk)
	}
	resBlk, _ := prompt[1].(map[string]any)
	resObj, _ := resBlk["resource"].(map[string]any)
	if resBlk["type"] != "resource" || resObj["text"] != "hello attachment text" || !strings.HasPrefix(fmt.Sprint(resObj["uri"]), "file://") {
		t.Fatalf("unexpected ACP resource block: %+v", resBlk)
	}
	linkBlk, _ := prompt[2].(map[string]any)
	if linkBlk["type"] != "resource_link" || linkBlk["name"] != "archive.bin" || !strings.HasPrefix(fmt.Sprint(linkBlk["uri"]), "file://") {
		t.Fatalf("unexpected ACP resource_link block: %+v", linkBlk)
	}
	txtBlk, _ := prompt[3].(map[string]any)
	if txtBlk["type"] != "text" || txtBlk["text"] != "check attachments" {
		t.Fatalf("unexpected ACP text block: %+v", txtBlk)
	}
}
