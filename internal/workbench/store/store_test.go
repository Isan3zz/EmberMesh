package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreIndexProjectsThreadsEventsAndRuntimeSweep(t *testing.T) {
	dir := t.TempDir()

	// Seed a stale crash-leftover token file under studio/runtime before Open().
	staleDir := filepath.Join(dir, "studio", "runtime")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleFile := filepath.Join(staleDir, "sess_old-claude-settings.json")
	if err := os.WriteFile(staleFile, []byte(`{"env":{"ANTHROPIC_AUTH_TOKEN":"leaked"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale runtime token file swept on Open, stat err=%v", err)
	}

	proj, err := st.UpsertProject(Project{
		Name:          "embermesh",
		Path:          filepath.Join(dir, "repo"),
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil || proj.ID == "" {
		t.Fatalf("UpsertProject failed: proj=%+v err=%v", proj, err)
	}

	thClaude, err := st.UpsertThread(ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "重构认证中间件",
		BaseBranch:    "main",
		WorkBranch:    "ember/auth-9f2a",
		WorkspaceMode: WorkspaceModeWorktree,
		Model:         "claude-sonnet-4-6",
	})
	if err != nil || len(thClaude.SessionToken) != 64 {
		t.Fatalf("UpsertThread claude failed: th=%+v err=%v", thClaude, err)
	}
	if _, err := st.UpsertThread(ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "codex",
		Title:         "修复路由竞态",
		BaseBranch:    "main",
		WorkspaceMode: WorkspaceModeDirect,
		Model:         "gpt-5.3-codex",
	}); err != nil {
		t.Fatalf("UpsertThread codex failed: %v", err)
	}

	// Compact JSONL event log + checkpoint round-trip.
	if err := st.AppendEvent(thClaude.ID, StoredEvent{
		Seq:     1,
		Type:    "turn_start",
		TurnID:  "turn_1",
		Payload: json.RawMessage(`{"user_text":"hello"}`),
	}); err != nil {
		t.Fatalf("AppendEvent failed: %v", err)
	}
	if err := st.SaveCheckpoint(thClaude.ID, StoredEvent{
		Seq:     2,
		Type:    "turn_checkpoint",
		TurnID:  "turn_1",
		Payload: json.RawMessage(`{"partial":"world"}`),
	}); err != nil {
		t.Fatalf("SaveCheckpoint failed: %v", err)
	}

	evs, err := st.ReadEvents(thClaude.ID)
	if err != nil || len(evs) != 2 || evs[1].Type != "turn_checkpoint" {
		t.Fatalf("expected 2 events including checkpoint, got %+v err=%v", evs, err)
	}
	st.ClearCheckpoint(thClaude.ID)

	// Re-open store from disk and verify full persistence.
	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("re-Open failed: %v", err)
	}
	if len(st2.ListProjects()) != 1 {
		t.Fatalf("expected 1 project after reload, got %+v", st2.ListProjects())
	}
	if claudeThreads := st2.ListThreads("claude"); len(claudeThreads) != 1 || claudeThreads[0].ID != thClaude.ID {
		t.Fatalf("expected 1 claude thread after reload, got %+v", claudeThreads)
	}
	if codexThreads := st2.ListThreads("codex"); len(codexThreads) != 1 {
		t.Fatalf("expected 1 codex thread after reload, got %+v", codexThreads)
	}
	evs2, err := st2.ReadEvents(thClaude.ID)
	if err != nil || len(evs2) != 1 || evs2[0].Type != "turn_start" {
		t.Fatalf("expected 1 committed event after checkpoint cleared, got %+v err=%v", evs2, err)
	}
}

func TestStorePinRenameAndForkThread(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	older, err := st.UpsertThread(ThreadMeta{
		AgentKind:       "codex",
		Title:           "老会话",
		Model:           "gpt-6-luna",
		NativeSessionID: "native-old-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MutateThread(older.ID, func(th *ThreadMeta) {
		th.UpdatedAtUnix = 1000
	}); err != nil {
		t.Fatal(err)
	}
	newer, err := st.UpsertThread(ThreadMeta{
		AgentKind: "codex",
		Title:     "新会话",
		Model:     "gpt-6-luna",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MutateThread(newer.ID, func(th *ThreadMeta) {
		th.UpdatedAtUnix = 2000
	}); err != nil {
		t.Fatal(err)
	}

	// Pin + rename older without bumping UpdatedAtUnix; older must sort ahead of newer.
	if err := st.MutateThread(older.ID, func(th *ThreadMeta) {
		th.Pinned = true
		th.Title = "已置顶重命名"
	}); err != nil {
		t.Fatal(err)
	}
	listed := st.ListThreads("")
	if len(listed) != 2 || listed[0].ID != older.ID || !listed[0].Pinned || listed[0].Title != "已置顶重命名" || listed[0].UpdatedAtUnix != 1000 {
		t.Fatalf("unexpected pinned/renamed ordering: %+v", listed)
	}

	if err := st.AppendEvent(older.ID, StoredEvent{Seq: 1, Type: "user_message", TurnID: "t1", Payload: json.RawMessage(`{"text":"hi"}`)}); err != nil {
		t.Fatal(err)
	}
	forked, err := st.ForkThread(older.ID, "", older.WorkDir, "ember/fork-1", WorkspaceModeWorktree)
	if err != nil {
		t.Fatalf("ForkThread failed: %v", err)
	}
	if forked.ID == older.ID || forked.SessionID == older.SessionID || forked.SessionToken == older.SessionToken {
		t.Fatalf("forked thread must have fresh identifiers: src=%+v forked=%+v", older, forked)
	}
	if forked.Pinned || forked.NativeSessionID != "" || forked.Title != "已置顶重命名 (Fork)" {
		t.Fatalf("unexpected forked metadata: %+v", forked)
	}
	forkEvs, err := st.ReadEvents(forked.ID)
	if err != nil || len(forkEvs) != 1 || forkEvs[0].Type != "user_message" {
		t.Fatalf("expected forked JSONL history copied, got %+v err=%v", forkEvs, err)
	}

	// Empty title fallback must produce "新对话 (Fork)" without leading whitespace.
	untitled, err := st.UpsertThread(ThreadMeta{AgentKind: "codex", Title: ""})
	if err != nil {
		t.Fatal(err)
	}
	untitledFork, err := st.ForkThread(untitled.ID, "", "", "", WorkspaceModeDirect)
	if err != nil {
		t.Fatal(err)
	}
	if untitledFork.Title != "新对话 (Fork)" {
		t.Fatalf("expected fallback fork title %q, got %q", "新对话 (Fork)", untitledFork.Title)
	}
}
