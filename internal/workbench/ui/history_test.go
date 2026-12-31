package ui

import (
	"encoding/json"
	"testing"

	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

func TestReplayStoredEventsMultiTurnToolsAndCheckpoint(t *testing.T) {
	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	events := []store.StoredEvent{
		{Type: "user_message", TurnID: "t1", Payload: mustJSON(StoredUserMessage{Text: "帮我检查路由"})},
		{Type: string(harness.EventTurnStart), TurnID: "t1"},
		{Type: string(harness.EventToolUseStart), TurnID: "t1", Payload: mustJSON(harness.AgentEvent{
			TurnID: "t1", CallID: "c1", ToolName: "Read", InputSummary: "router.go",
		})},
		{Type: string(harness.EventToolResult), TurnID: "t1", Payload: mustJSON(harness.AgentEvent{
			TurnID: "t1", CallID: "c1", OutputPreview: "ok", DurationMs: 42,
		})},
		{Type: "assistant_message", TurnID: "t1", Payload: mustJSON(StoredAssistantMessage{
			Text:               "已检查完毕，路由正常。",
			Thinking:           "先读取 router.go 核对策略",
			ThinkingKind:       "text",
			ThinkingDurationMs: 1400,
			ModelApplied:       "gpt-5.6-luna",
			Attribution:        &harness.TurnAttribution{PrimaryModel: "gpt-5.6-luna", NodesUsed: []string{"本机"}, RequestCount: 1, TotalDurationMs: 2100},
		})},
		{Type: "user_message", TurnID: "t2", Payload: mustJSON(StoredUserMessage{Text: "继续优化"})},
		{Type: "turn_checkpoint", TurnID: "t2", Payload: mustJSON(map[string]string{"text": "正在输出半截内容", "thinking": "构思中"})},
	}

	msgs := ReplayStoredEvents(events)
	if len(msgs) != 4 {
		t.Fatalf("expected 4 replayed messages, got %d", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[0].Text != "帮我检查路由" {
		t.Fatalf("unexpected msg[0]: %+v", msgs[0])
	}
	if msgs[1].Role != "assistant" || msgs[1].Text != "已检查完毕，路由正常。" || msgs[1].ThinkingDurationMs != 1400 || len(msgs[1].Tools) != 1 || !msgs[1].Tools[0].Done {
		t.Fatalf("unexpected msg[1]: %+v", msgs[1])
	}
	if msgs[3].Role != "assistant" || msgs[3].Text != "正在输出半截内容" || msgs[3].Thinking != "构思中" {
		t.Fatalf("unexpected checkpoint msg[3]: %+v", msgs[3])
	}
}

func TestStudioHeadlessRestartRestoresThreadHistory(t *testing.T) {
	dir := t.TempDir()
	st1, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	th1, err := st1.UpsertThread(store.ThreadMeta{
		ID: "thr_codex_hist", AgentKind: "codex", Title: "你好",
		WorkspaceMode: store.WorkspaceModeDirect, Model: "gpt-5.6-luna",
	})
	if err != nil {
		t.Fatal(err)
	}
	th2, err := st1.UpsertThread(store.ThreadMeta{
		ID: "thr_agy_hist", AgentKind: "antigravity", Title: "第二段对话",
		WorkspaceMode: store.WorkspaceModeDirect, Model: "gemini-4-neon",
	})
	if err != nil {
		t.Fatal(err)
	}
	mustJSON := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	_ = st1.AppendEvent(th1.ID, store.StoredEvent{Type: "user_message", TurnID: "t1", Payload: mustJSON(StoredUserMessage{Text: "重启前的提问"})})
	_ = st1.AppendEvent(th1.ID, store.StoredEvent{Type: "assistant_message", TurnID: "t1", Payload: mustJSON(StoredAssistantMessage{Text: "重启前的完整回复", Thinking: "分析一下", ThinkingKind: "text", ThinkingDurationMs: 1200})})
	_ = st1.AppendEvent(th2.ID, store.StoredEvent{Type: "user_message", TurnID: "t2", Payload: mustJSON(StoredUserMessage{Text: "另一段提问"})})
	_ = st1.AppendEvent(th2.ID, store.StoredEvent{Type: "assistant_message", TurnID: "t2", Payload: mustJSON(StoredAssistantMessage{Text: "另一段回复内容"})})
	_ = st1.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveAgentKind = "codex"
		p.ActiveThreadID = th1.ID
	})

	// Simulate full process restart with a fresh Store and fresh StudioController.
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st2, StudioHooks{})

	if !studioHasText(driver, "重启前的提问") || !studioHasText(driver, "重启前的完整回复") {
		t.Fatal("expected restored active thread messages visible immediately after restart")
	}

	// Clicking another persisted thread loads its history from disk and syncs AgentKind.
	studioClickHit(t, driver, "会话 第二段对话")
	if ctrl.State().ActiveAgentKind != "antigravity" {
		t.Fatalf("expected ActiveAgentKind=antigravity, got %q", ctrl.State().ActiveAgentKind)
	}
	if !studioHasText(driver, "另一段提问") || !studioHasText(driver, "另一段回复内容") {
		t.Fatal("expected second thread messages loaded from disk after restart")
	}
}

func TestReplayStoredEventsUserMessageAttachments(t *testing.T) {
	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	attImg := harness.Attachment{Kind: "image", Path: "/tmp/shot.png", Name: "shot.png", MimeType: "image/png", SizeBytes: 2048}
	attDoc := harness.Attachment{Kind: "file", Path: "/tmp/notes.md", Name: "notes.md", MimeType: "text/markdown", SizeBytes: 512}

	events := []store.StoredEvent{
		{Type: "user_message", TurnID: "t1", Payload: mustJSON(StoredUserMessage{Text: "请分析这两份材料", Attachments: []harness.Attachment{attImg, attDoc}})},
		{Type: "user_message", TurnID: "t2", Payload: mustJSON(StoredUserMessage{Text: "", Attachments: []harness.Attachment{attImg}})},
		{Type: "user_message", TurnID: "t3", Payload: mustJSON(StoredUserMessage{Text: "   "})},
	}

	msgs := ReplayStoredEvents(events)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 replayed user messages (text+attachments and image-only), got %d", len(msgs))
	}
	if msgs[0].Text != "请分析这两份材料" || len(msgs[0].Attachments) != 2 || msgs[0].Attachments[1].Name != "notes.md" {
		t.Fatalf("unexpected first replayed message: %+v", msgs[0])
	}
	if msgs[1].Text != "" || len(msgs[1].Attachments) != 1 || msgs[1].Attachments[0].MimeType != "image/png" {
		t.Fatalf("unexpected image-only replayed message: %+v", msgs[1])
	}

	// Verify round-trip persistence through Store and rendering of attachment badges on reload.
	dir := t.TempDir()
	st1, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st1.UpsertThread(store.ThreadMeta{
		ID: "thr_att_hist", AgentKind: "claude", Title: "附件: shot.png",
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st1.AppendEvent(th.ID, store.StoredEvent{
		Type:    "user_message",
		TurnID:  "t_img_only",
		Payload: mustJSON(StoredUserMessage{Attachments: []harness.Attachment{attImg}}),
	}); err != nil {
		t.Fatal(err)
	}
	_ = st1.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveAgentKind = "claude"
		p.ActiveThreadID = th.ID
	})

	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, driver := openHeadlessStudio(t, newFakeBridge(), st2, StudioHooks{})
	if !studioHasText(driver, "shot.png") || !studioHasText(driver, "2.0 KB") {
		t.Fatal("expected restored image-only user bubble to render attachment badge")
	}
}

func TestReplayStoredEventsPostCheckpointToolsAndLegacyPascalCase(t *testing.T) {
	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// 1. Crash replay: turn_checkpoint with Segments followed by a post-checkpoint tool_use_start
	// MUST preserve and render the post-checkpoint tool (marked done/error) instead of shadowing it.
	checkpointPayload := json.RawMessage(`{
		"segments": [
			{"kind": "thinking", "text": "正在排查竞态", "thinking_kind": "text"},
			{"kind": "text", "text": "先检查 diff panel"}
		],
		"text": "先检查 diff panel",
		"thinking": "正在排查竞态"
	}`)
	postToolPayload := mustJSON(harness.AgentEvent{
		TurnID:       "t_crash",
		CallID:       "call_post_cp",
		ToolKind:     "shell",
		ToolName:     "run_command",
		InputSummary: "go test ./...",
	})
	exitCode := 1
	exitPayload := mustJSON(harness.AgentEvent{
		TurnID:   "t_crash",
		ExitCode: &exitCode,
		Reason:   "signal: killed",
	})

	replayed := ReplayStoredEvents([]store.StoredEvent{
		{Type: string(harness.EventTurnStart), TurnID: "t_crash"},
		{Type: "turn_checkpoint", TurnID: "t_crash", Payload: checkpointPayload},
		{Type: string(harness.EventToolUseStart), TurnID: "t_crash", Payload: postToolPayload},
		{Type: string(harness.EventExited), TurnID: "t_crash", Payload: exitPayload},
	})
	if len(replayed) != 1 {
		t.Fatalf("expected 1 replayed crash turn, got %d", len(replayed))
	}
	msg := replayed[0]
	if len(msg.Segments) != 3 {
		t.Fatalf("expected 3 segments (thinking + text + post-checkpoint tool), got %d: %+v", len(msg.Segments), msg.Segments)
	}
	if msg.Segments[2].Kind != SegmentTools || len(msg.Segments[2].Tools) != 1 {
		t.Fatalf("expected post-checkpoint tool segment at index 2, got %+v", msg.Segments[2])
	}
	step := msg.Segments[2].Tools[0]
	if step.CallID != "call_post_cp" || !step.Done || !step.IsError {
		t.Fatalf("expected post-checkpoint tool marked interrupted (done+error), got %+v", step)
	}
	wantExit := "Agent 进程异常退出 (exit=1): signal: killed"
	if msg.ExitBanner != wantExit {
		t.Fatalf("expected unified exit banner %q, got %q", wantExit, msg.ExitBanner)
	}

	// 2. Legacy PascalCase ToolCardItem JSON inside assistant_message.segments decodes cleanly.
	legacyAssistant := json.RawMessage(`{
		"segments": [
			{"kind": "thinking", "text": "old build thinking", "thinking_kind": "text"},
			{"kind": "tools", "tools": [{
				"Key": "legacy_k1",
				"CallID": "legacy_c1",
				"ToolKind": "read",
				"ToolName": "Read",
				"InputSummary": "main.go",
				"RawInput": "{\"path\":\"main.go\"}",
				"OutputPreview": "package main",
				"Done": true,
				"DurationMs": 88,
				"Expanded": true
			}]},
			{"kind": "text", "text": "legacy reply"}
		],
		"text": "legacy reply"
	}`)
	legacyMsgs := ReplayStoredEvents([]store.StoredEvent{
		{Type: "assistant_message", TurnID: "t_legacy", Payload: legacyAssistant},
	})
	if len(legacyMsgs) != 1 || len(legacyMsgs[0].Segments) != 3 {
		t.Fatalf("expected 1 legacy message with 3 segments, got %+v", legacyMsgs)
	}
	tools := legacyMsgs[0].Segments[1].Tools
	if len(tools) != 1 {
		t.Fatalf("expected 1 decoded legacy tool, got %+v", tools)
	}
	if tools[0].Key != "legacy_k1" || tools[0].CallID != "legacy_c1" || tools[0].ToolKind != "read" ||
		tools[0].InputSummary != "main.go" || tools[0].OutputPreview != "package main" ||
		!tools[0].Done || tools[0].DurationMs != 88 || tools[0].Expanded {
		t.Fatalf("unexpected decoded legacy PascalCase tool: %+v", tools[0])
	}
}
