package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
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

func TestStoreRejectsFutureIndexVersion(t *testing.T) {
	dir := t.TempDir()
	studioDir := filepath.Join(dir, "studio")
	if err := os.MkdirAll(studioDir, 0o700); err != nil {
		t.Fatal(err)
	}
	futureJSON := `{"version":99,"projects":[],"threads":[],"preferences":{}}`
	indexPath := filepath.Join(studioDir, "index.json")
	if err := os.WriteFile(indexPath, []byte(futureJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "version 99") {
		t.Fatalf("expected error rejecting future index version 99, got %v", err)
	}
	after, err := os.ReadFile(indexPath)
	if err != nil || string(after) != futureJSON {
		t.Fatalf("future index.json must not be clobbered on rejected Open: err=%v raw=%q", err, string(after))
	}
}

func TestStoreSaveCheckpointAtomicAndConcurrent(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(ThreadMeta{AgentKind: "claude", Title: "cp test"})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				payload := json.RawMessage(fmt.Sprintf(`{"worker":%d,"iter":%d}`, worker, i))
				if err := st.SaveCheckpoint(th.ID, StoredEvent{
					Seq:     uint64(i + 1),
					Type:    "turn_checkpoint",
					TurnID:  "turn_cp",
					Payload: payload,
				}); err != nil {
					t.Errorf("SaveCheckpoint failed: %v", err)
				}
				if _, err := st.ReadEvents(th.ID); err != nil {
					t.Errorf("ReadEvents during SaveCheckpoint failed: %v", err)
				}
			}
		}(g)
	}
	wg.Wait()

	// Final checkpoint on disk must be valid complete JSON with zero stray .tmp files.
	evs, err := st.ReadEvents(th.ID)
	if err != nil || len(evs) != 1 || evs[0].Type != "turn_checkpoint" {
		t.Fatalf("expected 1 valid checkpoint event, got %+v err=%v", evs, err)
	}
	entries, err := os.ReadDir(filepath.Join(st.RootDir(), "threads"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp checkpoint file found: %s", e.Name())
		}
	}

	st.ClearCheckpoint(th.ID)
	evsAfter, err := st.ReadEvents(th.ID)
	if err != nil || len(evsAfter) != 0 {
		t.Fatalf("expected 0 events after ClearCheckpoint, got %+v err=%v", evsAfter, err)
	}
}

func TestStoreReadEventsReportsScannerError(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(ThreadMeta{AgentKind: "claude", Title: "oversize"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendEvent(th.ID, StoredEvent{Seq: 1, Type: "turn_start", TurnID: "t1"}); err != nil {
		t.Fatal(err)
	}

	// Append a single line exceeding maxEventLineBytes (16 MiB) to trigger bufio.ErrTooLong.
	f, err := os.OpenFile(st.threadLogPath(th.ID), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	oversize := make([]byte, maxEventLineBytes+4096)
	for i := range oversize {
		oversize[i] = 'a'
	}
	oversize[len(oversize)-1] = '\n'
	if _, err := f.Write(oversize); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	evs, err := st.ReadEvents(th.ID)
	if err == nil {
		t.Fatal("expected ReadEvents to return scanner error on >16MiB line")
	}
	if !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("expected error wrapping bufio.ErrTooLong, got %v", err)
	}
	if len(evs) != 1 || evs[0].Type != "turn_start" {
		t.Fatalf("expected prior valid event returned alongside error, got %+v", evs)
	}
}

func TestStoreGetThreadBySessionIDWorkDirAndStaleAgyCleanup(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	wd := filepath.Join(dir, "wt-1")
	th, err := st.UpsertThread(ThreadMeta{
		AgentKind: "antigravity",
		Title:     "lookup test",
		WorkDir:   wd,
	})
	if err != nil {
		t.Fatal(err)
	}

	gotBySess, ok := st.GetThreadBySessionID(th.SessionID)
	if !ok || gotBySess.ID != th.ID {
		t.Fatalf("GetThreadBySessionID(%q) failed: ok=%v got=%+v", th.SessionID, ok, gotBySess)
	}
	gotByWD, ok := st.GetThreadByWorkDir(wd + string(filepath.Separator))
	if !ok || gotByWD.ID != th.ID {
		t.Fatalf("GetThreadByWorkDir(%q) failed: ok=%v got=%+v", wd, ok, gotByWD)
	}

	// Seed one active and one stale agy-sessions directory, then re-Open store.
	activeAgyDir := filepath.Join(st.RootDir(), "agy-sessions", th.SessionID)
	staleAgyDir := filepath.Join(st.RootDir(), "agy-sessions", "sess_orphaned_dead")
	if err := os.MkdirAll(activeAgyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(staleAgyDir, 0o700); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("re-Open failed: %v", err)
	}
	if _, err := os.Stat(activeAgyDir); err != nil {
		t.Fatalf("expected active agy-sessions dir preserved on Open, stat err=%v", err)
	}
	if _, err := os.Stat(staleAgyDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale agy-sessions dir swept on Open, stat err=%v", err)
	}

	// Index lookups work after reload and clear after DeleteThread.
	if got2, ok := st2.GetThreadBySessionID(th.SessionID); !ok || got2.ID != th.ID {
		t.Fatalf("GetThreadBySessionID after reload failed: ok=%v got=%+v", ok, got2)
	}
	if err := st2.DeleteThread(th.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := st2.GetThreadBySessionID(th.SessionID); ok {
		t.Fatal("expected deleted thread removed from session index")
	}
	if _, ok := st2.GetThreadByWorkDir(wd); ok {
		t.Fatal("expected deleted thread removed from workDir index")
	}
}

func TestStorePreferencesPersistedSeparatelyWithoutRewritingIndex(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	proj, err := st.UpsertProject(Project{
		Name: "repo",
		Path: filepath.Join(dir, "repo"),
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(ThreadMeta{
		ProjectID: proj.ID,
		AgentKind: "claude",
		Title:     "keep index untouched",
	})
	if err != nil {
		t.Fatal(err)
	}

	indexPath := filepath.Join(st.RootDir(), "index.json")
	prefsPath := filepath.Join(st.RootDir(), "prefs.json")

	// New index.json saves must omit "preferences" (single source of truth in prefs.json).
	indexBefore, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	if strings.Contains(string(indexBefore), `"preferences"`) {
		t.Fatalf("new index.json must omit preferences field, got:\n%s", string(indexBefore))
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("expected prefs.json not created before UpdatePreferences, stat err=%v", err)
	}

	// Pin index.json mtime in the past so any accidental rewrite is detectable deterministically.
	pastTime := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(indexPath, pastTime, pastTime); err != nil {
		t.Fatal(err)
	}
	indexStatBefore, err := os.Stat(indexPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.UpdatePreferences(func(p *StudioPreferences) {
		p.PreferredShell = "studio"
		p.ActiveAgentKind = "codex"
		p.ActiveThreadID = th.ID
		p.SidebarWidth = 312
		p.DiffWidth = 440
		p.TerminalHeight = 260
		p.DiffOpen = false
		p.TerminalOpen = true
		p.DefaultWorktreeRoot = filepath.Join(dir, "wt-root")
		p.AgentRailInitialized = true
		p.EnabledAgentKinds = []string{"claude", "codex"}
		p.AgentAccentColors = map[string]string{"claude": "#EC4899", "codex": "#10A37F"}
	}); err != nil {
		t.Fatalf("UpdatePreferences failed: %v", err)
	}

	// index.json must be completely untouched (same mtime and exact bytes).
	indexStatAfter, err := os.Stat(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if !indexStatAfter.ModTime().Equal(indexStatBefore.ModTime()) {
		t.Fatalf("UpdatePreferences rewrote index.json! mtime before=%v after=%v",
			indexStatBefore.ModTime(), indexStatAfter.ModTime())
	}
	indexAfter, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(indexAfter) != string(indexBefore) {
		t.Fatalf("UpdatePreferences modified index.json content")
	}

	// prefs.json must exist and survive full store reload.
	prefsBefore, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatalf("expected prefs.json written by UpdatePreferences: %v", err)
	}
	var pf prefsFile
	if err := json.Unmarshal(prefsBefore, &pf); err != nil {
		t.Fatalf("parse prefs.json: %v", err)
	}
	if pf.Version != currentPrefsVersion || pf.Preferences.SidebarWidth != 312 {
		t.Fatalf("unexpected prefs.json payload: %+v", pf)
	}

	// Conversely, index mutations must NOT rewrite prefs.json and must keep omitting "preferences".
	if err := os.Chtimes(prefsPath, pastTime, pastTime); err != nil {
		t.Fatal(err)
	}
	prefsStatBefore, err := os.Stat(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TouchThread(th.ID, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := st.AddPendingCleanup(PendingCleanupEntry{
		RepoRoot:    filepath.Join(dir, "repo"),
		WorktreeDir: filepath.Join(dir, "wt-stale"),
	}); err != nil {
		t.Fatal(err)
	}
	prefsStatAfter, err := os.Stat(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !prefsStatAfter.ModTime().Equal(prefsStatBefore.ModTime()) {
		t.Fatalf("index mutation rewrote prefs.json! mtime before=%v after=%v",
			prefsStatBefore.ModTime(), prefsStatAfter.ModTime())
	}
	indexAfterTouch, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(indexAfterTouch), `"preferences"`) {
		t.Fatalf("re-saved index.json must still omit preferences, got:\n%s", string(indexAfterTouch))
	}

	// Re-open store from disk and verify every preference field survived intact.
	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("re-Open failed: %v", err)
	}
	got := st2.Preferences()
	if got.PreferredShell != "studio" ||
		got.ActiveAgentKind != "codex" ||
		got.ActiveThreadID != th.ID ||
		got.SidebarWidth != 312 ||
		got.DiffWidth != 440 ||
		got.TerminalHeight != 260 ||
		got.DiffOpen ||
		!got.TerminalOpen ||
		got.DefaultWorktreeRoot != filepath.Join(dir, "wt-root") ||
		!got.AgentRailInitialized ||
		!reflect.DeepEqual(got.EnabledAgentKinds, []string{"claude", "codex"}) ||
		!reflect.DeepEqual(got.AgentAccentColors, map[string]string{"claude": "#EC4899", "codex": "#10A37F"}) {
		t.Fatalf("reloaded preferences mismatch: %+v", got)
	}

	// Future prefs.json version must be rejected without clobbering disk contents.
	futurePrefs := `{"version":99,"preferences":{"sidebar_width":999}}`
	if err := os.WriteFile(prefsPath, []byte(futurePrefs), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "version 99") {
		t.Fatalf("expected error rejecting future prefs version 99, got %v", err)
	}
	rawAfterReject, err := os.ReadFile(prefsPath)
	if err != nil || string(rawAfterReject) != futurePrefs {
		t.Fatalf("future prefs.json clobbered on rejected Open: err=%v raw=%q", err, string(rawAfterReject))
	}
}

func TestStoreMigratesLegacyIndexPreferencesToPrefsJSON(t *testing.T) {
	dir := t.TempDir()
	studioDir := filepath.Join(dir, "studio")
	if err := os.MkdirAll(studioDir, 0o700); err != nil {
		t.Fatal(err)
	}

	legacyIndex := `{
  "version": 1,
  "projects": [
    {"id": "proj_legacy", "name": "legacy-repo", "path": "/tmp/legacy", "created_at_unix": 1700000000}
  ],
  "threads": [
    {"id": "thr_legacy", "session_id": "sess_legacy", "session_token": "tok_legacy", "project_id": "proj_legacy", "agent_kind": "codex", "title": "legacy thread", "workspace_mode": "direct", "created_at_unix": 1700000000, "updated_at_unix": 1700000001}
  ],
  "preferences": {
    "preferred_shell": "dashboard",
    "active_agent_kind": "codex",
    "active_thread_id": "thr_legacy",
    "sidebar_width": 295,
    "diff_width": 415,
    "terminal_height": 235,
    "diff_open": false,
    "terminal_open": true,
    "default_worktree_root": "/tmp/wt-legacy",
    "agent_rail_initialized": true,
    "enabled_agent_kinds": ["claude", "codex", "antigravity"],
    "agent_accent_colors": {"claude": "#D97757", "codex": "#0EA5E9"}
  }
}`
	indexPath := filepath.Join(studioDir, "index.json")
	prefsPath := filepath.Join(studioDir, "prefs.json")
	if err := os.WriteFile(indexPath, []byte(legacyIndex), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Open migrates legacy preferences from index.json and creates prefs.json.
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open legacy store failed: %v", err)
	}
	got := st.Preferences()
	if got.PreferredShell != "dashboard" ||
		got.ActiveAgentKind != "codex" ||
		got.ActiveThreadID != "thr_legacy" ||
		got.SidebarWidth != 295 ||
		got.DiffWidth != 415 ||
		got.TerminalHeight != 235 ||
		got.DiffOpen ||
		!got.TerminalOpen ||
		got.DefaultWorktreeRoot != "/tmp/wt-legacy" ||
		!got.AgentRailInitialized ||
		!reflect.DeepEqual(got.EnabledAgentKinds, []string{"claude", "codex", "antigravity"}) ||
		!reflect.DeepEqual(got.AgentAccentColors, map[string]string{"claude": "#D97757", "codex": "#0EA5E9"}) {
		t.Fatalf("migrated preferences mismatch: %+v", got)
	}
	if _, err := os.Stat(prefsPath); err != nil {
		t.Fatalf("expected prefs.json persisted on legacy migration, stat err=%v", err)
	}

	// 2. Saving index.json afterwards strips legacy preferences while reload still preserves them via prefs.json.
	if err := st.TouchThread("thr_legacy", 1700000010); err != nil {
		t.Fatal(err)
	}
	newIndexRaw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(newIndexRaw), `"preferences"`) {
		t.Fatalf("expected rewritten index.json to drop legacy preferences, got:\n%s", string(newIndexRaw))
	}

	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("re-Open after migration failed: %v", err)
	}
	got2 := st2.Preferences()
	if !reflect.DeepEqual(got2, got) {
		t.Fatalf("preferences changed after index rewrite + reload: before=%+v after=%+v", got, got2)
	}

	// 3. When both legacy index.json and prefs.json exist, prefs.json is strictly authoritative.
	if err := os.WriteFile(indexPath, []byte(legacyIndex), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st2.UpdatePreferences(func(p *StudioPreferences) {
		p.SidebarWidth = 360
		p.PreferredShell = "studio"
	}); err != nil {
		t.Fatal(err)
	}
	st3, err := Open(dir)
	if err != nil {
		t.Fatalf("Open with both legacy index.json and prefs.json failed: %v", err)
	}
	got3 := st3.Preferences()
	if got3.SidebarWidth != 360 || got3.PreferredShell != "studio" {
		t.Fatalf("expected prefs.json to override legacy index.json, got %+v", got3)
	}
}

func TestStoreDeleteProjectDetachesDanglingThreadProjectID(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.UpsertProject(Project{Name: "p1", Path: filepath.Join(dir, "p1")})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.UpsertProject(Project{Name: "p2", Path: filepath.Join(dir, "p2")})
	if err != nil {
		t.Fatal(err)
	}
	th1, err := st.UpsertThread(ThreadMeta{ProjectID: p1.ID, AgentKind: "claude", Title: "in p1"})
	if err != nil {
		t.Fatal(err)
	}
	th2, err := st.UpsertThread(ThreadMeta{ProjectID: p2.ID, AgentKind: "claude", Title: "in p2"})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.DeleteProject(p1.ID); err != nil {
		t.Fatalf("DeleteProject failed: %v", err)
	}

	if _, ok := st.GetProject(p1.ID); ok {
		t.Fatal("expected p1 removed")
	}
	if got1, ok := st.GetThread(th1.ID); !ok || got1.ProjectID != "" {
		t.Fatalf("expected th1 preserved with empty ProjectID, ok=%v got=%+v", ok, got1)
	}
	if got2, ok := st.GetThread(th2.ID); !ok || got2.ProjectID != p2.ID {
		t.Fatalf("expected th2 ProjectID preserved, ok=%v got=%+v", ok, got2)
	}

	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got1, ok := st2.GetThread(th1.ID); !ok || got1.ProjectID != "" {
		t.Fatalf("expected detached ProjectID persisted on reload, ok=%v got=%+v", ok, got1)
	}
}

func TestStoreRightPanelTabPersistsToPrefsJSON(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if got := st.Preferences().RightPanelTab; got != "" {
		t.Fatalf("expected empty initial RightPanelTab, got %q", got)
	}

	if err := st.UpdatePreferences(func(p *StudioPreferences) {
		p.RightPanelTab = "files"
	}); err != nil {
		t.Fatalf("UpdatePreferences failed: %v", err)
	}

	prefsRaw, err := os.ReadFile(filepath.Join(st.RootDir(), "prefs.json"))
	if err != nil {
		t.Fatalf("read prefs.json: %v", err)
	}
	if !strings.Contains(string(prefsRaw), `"right_panel_tab": "files"`) {
		t.Fatalf("expected right_panel_tab in prefs.json, got:\n%s", string(prefsRaw))
	}

	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("re-Open failed: %v", err)
	}
	if got := st2.Preferences().RightPanelTab; got != "files" {
		t.Fatalf("expected RightPanelTab %q after reload, got %q", "files", got)
	}

	if err := st2.UpdatePreferences(func(p *StudioPreferences) {
		p.RightPanelTab = "changes"
	}); err != nil {
		t.Fatalf("second UpdatePreferences failed: %v", err)
	}
	st3, err := Open(dir)
	if err != nil {
		t.Fatalf("third Open failed: %v", err)
	}
	if got := st3.Preferences().RightPanelTab; got != "changes" {
		t.Fatalf("expected updated RightPanelTab %q after reload, got %q", "changes", got)
	}
}
