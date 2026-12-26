package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	}
	os.Exit(0)
}

func runMockClaudeCLI() {
	// Verify --settings file exists and contains merged user hooks + session env override.
	var settingsPath string
	for i, a := range os.Args {
		if a == "--settings" && i+1 < len(os.Args) {
			settingsPath = os.Args[i+1]
		}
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
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var in map[string]any
		if json.Unmarshal(scanner.Bytes(), &in) != nil {
			continue
		}
		switch in["type"] {
		case "control_request":
			req, _ := in["request"].(map[string]any)
			if req != nil && req["subtype"] == "set_model" {
				if m, _ := req["model"].(string); m != "" {
					activeModel = m
				}
			}
		case "user":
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
			writeLine(map[string]any{
				"type": "stream_event",
				"event": map[string]any{
					"type":  "content_block_delta",
					"delta": map[string]any{"type": "text_delta", "text": "done with " + activeModel},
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
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var msg rpcMessage
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}
		if len(msg.ID) > 0 && msg.Method == "" {
			// Permission response received from Studio -> finish turn!
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"itemId": "msg_c1", "delta": "done with " + activeModel},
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
			continue
		}

		var params map[string]any
		_ = json.Unmarshal(msg.Params, &params)

		switch msg.Method {
		case "initialize":
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"ok": true}})
		case "thread/start", "thread/resume":
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"threadId": "codex-thread-001", "model": activeModel}})
		case "turn/start":
			if m, _ := params["model"].(string); m != "" {
				activeModel = m
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"turnId": "t1"}})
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
		}
	}
}

func runDriverContractSuite(t *testing.T, name string, drv Driver, extraEnv map[string]string, expectModelAfterSwitch string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runtimeDir := t.TempDir()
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
}
