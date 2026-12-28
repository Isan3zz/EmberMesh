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
