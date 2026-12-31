package ui

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"embermesh/internal/cpa"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/domain"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

func TestPerThreadCoalescedStreamNeverDropsDeltasOrAttribution(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	thA, err := st.UpsertThread(store.ThreadMeta{ID: "thr_stream_A", AgentKind: "claude", Title: "Thread A", WorkspaceMode: store.WorkspaceModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	thB, err := st.UpsertThread(store.ThreadMeta{ID: "thr_stream_B", AgentKind: "codex", Title: "Thread B", WorkspaceMode: store.WorkspaceModeDirect})
	if err != nil {
		t.Fatal(err)
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})
	now := time.Now()
	ctrl.OnTurnStart(thA.ID, "turn_A", now)
	ctrl.OnTurnStart(thB.ID, "turn_B", now)
	_ = driver.Pump()

	// Fire rapid interleaved updates across Thread A, Thread B, live attribution, pure repaint InvalidateUI,
	// and legacy PostLatestStream BEFORE a single UI pump drains the coalesced map.
	ctrl.OnStreamSegment(thA.ID, "turn_A", 0, domain.TurnSegment{Kind: domain.SegmentText, Text: "A-1"}, -1, nil, false, now)
	ctrl.OnStreamSegment(thA.ID, "turn_A", 0, domain.TurnSegment{Kind: domain.SegmentText, Text: "A-final"}, -1, nil, false, now)
	ctrl.OnStreamSegment(thB.ID, "turn_B", 0, domain.TurnSegment{Kind: domain.SegmentThinking, ThinkingKind: "text", Text: "B-thinking"}, -1, nil, false, now)
	ctrl.OnLiveAttribution(thA.ID, "turn_A", domain.QuotaAttribution{
		PrimaryModel:       "claude-sonnet-4-6",
		NodesUsed:          []string{"Home-PC"},
		RequestCount:       2,
		TotalDurationMs:    900,
		LatestRemainingPct: 72,
	})
	ctrl.InvalidateUI()
	var defaultSlotRan bool
	ctrl.PostLatestStream(func() { defaultSlotRan = true })
	ctrl.InvalidateUI()

	waitStudio(t, driver, func() bool {
		msgsA := ctrl.State().MessagesByThread[thA.ID]
		msgsB := ctrl.State().MessagesByThread[thB.ID]
		return len(msgsA) > 0 && len(msgsA[0].Segments) > 0 &&
			len(msgsB) > 0 && len(msgsB[0].Segments) > 0 &&
			msgsA[0].Attribution != nil && defaultSlotRan
	}, "all per-thread stream deltas and live attribution drained together")

	msgA := ctrl.State().MessagesByThread[thA.ID][0]
	msgB := ctrl.State().MessagesByThread[thB.ID][0]
	if msgA.Segments[0].Text != "A-final" {
		t.Fatalf("Thread A coalesced text lost or stale: got %q, want %q", msgA.Segments[0].Text, "A-final")
	}
	if msgB.Segments[0].Text != "B-thinking" || msgB.Segments[0].Kind != SegmentThinking {
		t.Fatalf("Thread B thinking delta dropped: got %+v", msgB.Segments[0])
	}
	if msgA.Attribution == nil || msgA.Attribution.PrimaryModel != "claude-sonnet-4-6" || msgA.Attribution.RequestCount != 2 {
		t.Fatalf("Thread A live attribution dropped: got %+v", msgA.Attribution)
	}

	// Verify OnTurnComplete clears any pending stale coalesced deltas for that thread.
	ctrl.OnStreamSegment(thA.ID, "turn_A", 0, domain.TurnSegment{Kind: domain.SegmentText, Text: "stale-chunk"}, -1, nil, false, now)
	ctrl.OnTurnComplete(domain.TurnCompleteUpdate{
		ThreadID:    thA.ID,
		TurnID:      "turn_A",
		Segments:    []domain.TurnSegment{{Kind: domain.SegmentText, Text: "A-complete"}},
		FinalText:   "A-complete",
		CompletedAt: now.Add(time.Second),
	})
	waitStudio(t, driver, func() bool {
		return !ctrl.State().RunningThreads[thA.ID] && !ctrl.State().MessagesByThread[thA.ID][0].Streaming
	}, "turn A completed")
	if got := ctrl.State().MessagesByThread[thA.ID][0].Segments[0].Text; got != "A-complete" {
		t.Fatalf("expected finalized text %q, got %q", "A-complete", got)
	}
}

func cleanGitTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil {
				if d.IsDir() {
					_ = os.Chmod(path, 0o700)
				} else {
					_ = os.Chmod(path, 0o600)
				}
			}
			return nil
		})
	})
	return dir
}

func TestDiffPanelDeferredRevealAppliedOnUIThread(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := cleanGitTempDir(t)
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@embermesh.local")
	runGit("config", "user.name", "EmberMesh Test")

	target := filepath.Join(repo, "sample.go")
	if err := os.WriteFile(target, []byte("package sample\n\nfunc Hello() string {\n\treturn \"old\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")

	if err := os.WriteFile(target, []byte("package sample\n\nfunc Hello() string {\n\treturn \"new\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	diff := NewDiffPanelState()
	doneCh := make(chan struct{}, 4)
	th := &store.ThreadMeta{
		ID:            "thr_diff_test",
		WorkDir:       repo,
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}
	diff.SetThread(th, func() {
		select {
		case doneCh <- struct{}{}:
		default:
		}
	})

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DiffPanelState.RefreshAsync")
	}

	diff.mu.Lock()
	hasPending := diff.hasPendingReveal
	pendingRow := diff.pendingRevealRow
	hunkCount := len(diff.hunks)
	var firstHunkStart int
	if hunkCount > 0 {
		firstHunkStart = diff.hunks[0].Start
	}
	diff.mu.Unlock()

	if hunkCount == 0 {
		t.Fatal("expected at least 1 diff hunk for modified file")
	}
	if !hasPending || pendingRow != firstHunkStart {
		t.Fatalf("expected deferred reveal queued under lock (pending=%v row=%d wantRow=%d)", hasPending, pendingRow, firstHunkStart)
	}

	// Render DiffPanelState on a headless Viva UI frame; verify deferred reveal is consumed cleanly on UI thread.
	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), nil, StudioHooks{
		RenderDiffPane: func(pal emui.EmberPalette, _ *store.ThreadMeta) {
			diff.Render(pal, th, nil)
		},
	})
	ctrl.PostUI(func() {
		ctrl.State().Panels.DiffOpen = true
		ctrl.State().AgentRailInitialized = true
		ctrl.State().EnabledAgentKinds = []string{"claude"}
		ctrl.State().ActiveAgentKind = "claude"
	})
	waitStudio(t, driver, func() bool {
		diff.mu.Lock()
		defer diff.mu.Unlock()
		return !diff.hasPendingReveal
	}, "deferred reveal consumed during UI Render")
}

func TestTerminalPanelTabCloneCloseAndContextLifecycle(t *testing.T) {
	tp := NewTerminalPanelState(func() string { return "http://127.0.0.1:17890" }, nil)
	defer tp.CloseAll()

	// Seed 3 synthetic tabs without spawning real OS shells.
	t1 := &termTabEntry{id: "term_1", title: "终端 1"}
	t2 := &termTabEntry{id: "term_2", title: "终端 2"}
	t3 := &termTabEntry{id: "term_3", title: "终端 3"}
	tp.mu.Lock()
	tp.tabsByThread["thr_a"] = []*termTabEntry{t1, t2, t3}
	tp.activeByThread["thr_a"] = 2
	ctxA := tp.ensureThreadContextLocked("thr_a")
	ctxB := tp.ensureThreadContextLocked("thr_b")
	rootCtx := tp.ctx
	// Clone as Render does before unlocking.
	renderSnap := append([]*termTabEntry(nil), tp.tabsByThread["thr_a"]...)
	tp.mu.Unlock()

	// Closing index 0 must NOT mutate renderSnap's backing array and must shift active 2 -> 1.
	remaining, nextActive, closing := tp.closeTabAt("thr_a", 0, 2)
	if closing != t1 {
		t.Fatalf("expected closed tab t1, got %+v", closing)
	}
	if len(remaining) != 2 || remaining[0] != t2 || remaining[1] != t3 {
		t.Fatalf("unexpected remaining tabs: %+v", remaining)
	}
	if nextActive != 1 {
		t.Fatalf("expected active index shifted 2 -> 1 after closing tab 0, got %d", nextActive)
	}
	// Original snapshot must be completely untouched (no slice backing array aliasing).
	if len(renderSnap) != 3 || renderSnap[0] != t1 || renderSnap[1] != t2 || renderSnap[2] != t3 {
		t.Fatalf("cloned render snapshot was mutated in-place: %+v", renderSnap)
	}

	// Closing thread A cancels ctxA only; ctxB and rootCtx stay live.
	tp.CloseThread("thr_a")
	if ctxA.Err() == nil {
		t.Fatal("expected thr_a context cancelled on CloseThread")
	}
	if ctxB.Err() != nil || rootCtx.Err() != nil {
		t.Fatalf("CloseThread(thr_a) unexpectedly cancelled other contexts: ctxB=%v root=%v", ctxB.Err(), rootCtx.Err())
	}

	// CloseAll cancels rootCtx and ctxB and marks panel closed.
	tp.CloseAll()
	if ctxB.Err() == nil || rootCtx.Err() == nil {
		t.Fatalf("expected CloseAll to cancel all contexts: ctxB=%v root=%v", ctxB.Err(), rootCtx.Err())
	}
	tp.mu.Lock()
	closed := tp.closed
	tp.mu.Unlock()
	if !closed {
		t.Fatal("expected panel marked closed after CloseAll")
	}
}

type stubStudioBackend struct {
	mu           sync.Mutex
	revertCalls  int
	revertByLine int
	commitCalls  int
	mergeCalls   int
	lastCommit   string
	lastMerge    string
}

func (s *stubStudioBackend) ListBranches(string) []string { return []string{"main"} }
func (s *stubStudioBackend) CreateOrImportProject(bool, string, string, bool, string) (store.Project, error) {
	return store.Project{}, nil
}
func (s *stubStudioBackend) DetectAgents() map[string]harness.BinaryStatus { return nil }
func (s *stubStudioBackend) MaterializeAndSend(string, domain.DraftChatSpec, string, []harness.Attachment) (*store.ThreadMeta, error) {
	return nil, nil
}
func (s *stubStudioBackend) SendPrompt(store.ThreadMeta, string, []harness.Attachment) error {
	return nil
}
func (s *stubStudioBackend) SwitchModel(store.ThreadMeta, string) error             { return nil }
func (s *stubStudioBackend) RespondPermission(string, string, bool, bool) error     { return nil }
func (s *stubStudioBackend) InterruptThread(string) error                           { return nil }
func (s *stubStudioBackend) DeleteThreadWorkspace(store.ThreadMeta) error           { return nil }
func (s *stubStudioBackend) ForkThread(store.ThreadMeta) (*store.ThreadMeta, error) { return nil, nil }
func (s *stubStudioBackend) OpenInIDE(string) error                                 { return nil }
func (s *stubStudioBackend) OnThreadSelected(*store.ThreadMeta)                     {}
func (s *stubStudioBackend) RevertWorkingHunk(string, string, int) error {
	s.mu.Lock()
	s.revertCalls++
	s.mu.Unlock()
	return nil
}
func (s *stubStudioBackend) RevertWorkingHunkByLines(string, string, int, int) error {
	s.mu.Lock()
	s.revertByLine++
	s.mu.Unlock()
	return nil
}
func (s *stubStudioBackend) QuickGitCommit(_ string, commitMsg string) error {
	s.mu.Lock()
	s.commitCalls++
	s.lastCommit = commitMsg
	s.mu.Unlock()
	return nil
}
func (s *stubStudioBackend) QuickGitMergeBack(_ string, baseBranch string) error {
	s.mu.Lock()
	s.mergeCalls++
	s.lastMerge = baseBranch
	s.mu.Unlock()
	return nil
}

func TestHooksFromBackendWiresOwnedPanelsAndClose(t *testing.T) {
	backend := &stubStudioBackend{}
	var switched bool
	hooks := HooksFromBackend(backend, func() { switched = true })
	if hooks.Backend != backend || hooks.HighlightCode == nil || hooks.OnSwitchToDashboard == nil {
		t.Fatalf("HooksFromBackend missing expected fields: backend=%v hl=%v switch=%v", hooks.Backend != nil, hooks.HighlightCode != nil, hooks.OnSwitchToDashboard != nil)
	}
	hooks.OnSwitchToDashboard()
	if !switched {
		t.Fatal("expected OnSwitchToDashboard callback invoked")
	}

	ctrl := NewStudioController(newFakeBridge(), nil, hooks)
	if ctrl.diffPanel == nil || ctrl.termPanel == nil {
		t.Fatalf("expected controller to own diffPanel and termPanel, got diff=%v term=%v", ctrl.diffPanel != nil, ctrl.termPanel != nil)
	}
	if err := ctrl.diffPanel.OnRevertHunk("/tmp", "a.go", 0); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.diffPanel.OnRevertHunkByLines("/tmp", "a.go", 1, 5); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.diffPanel.OnQuickGit("commit", "/tmp", "main", "fix race"); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.diffPanel.OnQuickGit("merge", "/tmp", "main", ""); err != nil {
		t.Fatal(err)
	}
	if backend.revertCalls != 1 || backend.revertByLine != 1 || backend.commitCalls != 1 || backend.lastCommit != "fix race" || backend.mergeCalls != 1 || backend.lastMerge != "main" {
		t.Fatalf("unexpected backend git callbacks: %+v", backend)
	}

	// Verify Close() terminates owned termPanel lifecycle context.
	ctrl.termPanel.mu.Lock()
	termCtx := ctrl.termPanel.ctx
	ctrl.termPanel.mu.Unlock()
	ctrl.Close()
	if termCtx.Err() == nil {
		t.Fatal("expected StudioController.Close() to close owned TerminalPanelState")
	}
}

func TestDynamicWorkspaceSplitterBoundsAndPersist(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl := NewStudioController(newFakeBridge(), st, StudioHooks{})
	defer ctrl.Close()

	ctrl.State().Panels.SidebarOpen = true
	ctrl.State().Panels.DiffOpen = true
	ctrl.State().Panels.TerminalOpen = true

	// Simulate layout pass on a 1920x1080 display.
	ctrl.syncWorkspaceLayoutBounds(1920, 1080)
	if ctrl.workspaceTotalW <= diffSplitRefTotalW || ctrl.workspaceTotalH <= termSplitRefTotalH {
		t.Fatalf("expected tracked workspace bounds larger than 1030x747 on 1920x1080, got %.0fx%.0f", ctrl.workspaceTotalW, ctrl.workspaceTotalH)
	}
	// Simulate user dragging Diff pane to 500px wide and Terminal pane to 260px tall.
	ctrl.diffSplit.Pos = ctrl.workspaceTotalW - 500
	ctrl.termSplit.Pos = ctrl.workspaceTotalH - 260
	ctrl.persistLayoutPrefs()

	prefs := st.Preferences()
	if prefs.DiffWidth != 500 {
		t.Fatalf("expected persisted DiffWidth=500 on 1920x1080, got %v", prefs.DiffWidth)
	}
	if prefs.TerminalHeight != 260 {
		t.Fatalf("expected persisted TerminalHeight=260 on 1920x1080, got %v", prefs.TerminalHeight)
	}

	// Reload on the same 1920x1080 window and verify restored width/height match 500 / 260.
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl2 := NewStudioController(newFakeBridge(), st2, StudioHooks{})
	defer ctrl2.Close()
	ctrl2.syncWorkspaceLayoutBounds(1920, 1080)
	if gotW := ctrl2.workspaceTotalW - ctrl2.diffSplit.Pos; gotW != 500 {
		t.Fatalf("expected restored Diff width 500 on 1920x1080, got %v", gotW)
	}
	if gotH := ctrl2.workspaceTotalH - ctrl2.termSplit.Pos; gotH != 260 {
		t.Fatalf("expected restored Terminal height 260 on 1920x1080, got %v", gotH)
	}
}

func TestAgentManagerCopyTimersCancelledOnClose(t *testing.T) {
	ctrl, driver := openHeadlessStudioRaw(t, newFakeBridge(), nil, StudioHooks{})
	oauth := ctrl.State().AgentMgr.OAuth
	if oauth == nil {
		t.Fatal("expected AgentMgr.OAuth controller initialized")
	}

	var lateChanges atomic.Int32
	origOnChange := oauth.OnChange
	oauth.OnChange = func() {
		lateChanges.Add(1)
		if origOnChange != nil {
			origOnChange()
		}
	}
	oauth.SetClipboard = func(string) error { return nil }
	oauth.SetCopyResetDelay(30 * time.Millisecond)

	oauth.Active = &cpa.OAuthStartResult{
		Provider: "codex",
		URL:      "https://auth.example.com/copy-test",
		UserCode: "ABCD-1234",
		State:    "state_copy_1",
	}
	oauth.CopyURL()
	oauth.CopyCode()
	if !oauth.CopiedURL || !oauth.CopiedCode {
		t.Fatalf("expected both CopiedURL and CopiedCode true after copy, got url=%v code=%v", oauth.CopiedURL, oauth.CopiedCode)
	}

	ctrl.closeAgentManagerModal()
	if oauth.CopiedURL || oauth.CopiedCode || oauth.Active != nil {
		t.Fatalf("expected OAuth copy flags and active flow reset on closeAgentManagerModal, got url=%v code=%v active=%v",
			oauth.CopiedURL, oauth.CopiedCode, oauth.Active != nil)
	}
	lateChanges.Store(0)
	time.Sleep(60 * time.Millisecond)
	_ = driver.Pump()
	if n := lateChanges.Load(); n != 0 {
		t.Fatalf("expected 0 late copy timer callbacks after closeAgentManagerModal, got %d", n)
	}

	// Re-arm copy timers and verify StudioController.Close() also cancels them cleanly.
	oauth.Active = &cpa.OAuthStartResult{
		Provider: "codex",
		URL:      "https://auth.example.com/copy-test-2",
		UserCode: "EFGH-5678",
		State:    "state_copy_2",
	}
	oauth.CopyURL()
	oauth.CopyCode()
	if !oauth.CopiedURL || !oauth.CopiedCode {
		t.Fatal("expected both copy flags re-armed")
	}
	lateChanges.Store(0)
	ctrl.Close()
	time.Sleep(60 * time.Millisecond)
	_ = driver.Pump()
	if n := lateChanges.Load(); n != 0 {
		t.Fatalf("expected 0 late copy timer callbacks after StudioController.Close(), got %d", n)
	}
	if !oauth.CopiedURL || !oauth.CopiedCode {
		t.Fatal("expected cancelled copy timers not to flip copy flags after StudioController.Close()")
	}
}

func TestOverlayStateHelpersAndStudioPaletteCache(t *testing.T) {
	var ov OverlayState
	if ov.HasOpenPopover() || ov.HasBlockingModal() {
		t.Fatal("zero OverlayState must report no open popovers or blocking modals")
	}

	fam := ModelFamilyOption{BaseID: "claude-opus-4-7"}
	ov.ShowComputePopover = true
	ov.ComputeEffortSubOpen = true
	ov.ComputeEffortNodeKey = "self"
	ov.ComputeEffortFamily = &fam
	ov.EditingAliasNodeID = "self"
	ov.EditingAliasInput = "My-Mac"
	ov.ShowPermissionPopover = true
	ov.ShowProjectMenu = true
	ov.ShowBranchMenu = true
	ov.ThreadMenuID = "thr_1"
	ov.ThreadMenuOpen = true
	ov.RenamingThreadID = "thr_1"
	if !ov.HasOpenPopover() {
		t.Fatal("expected HasOpenPopover true")
	}
	ov.CloseAllPopovers()
	if ov.HasOpenPopover() || ov.ComputeEffortSubOpen || ov.ComputeEffortFamily != nil || ov.EditingAliasNodeID != "" {
		t.Fatalf("expected CloseAllPopovers to clear all transient popover state, got %+v", ov)
	}

	ov.ShowSettingsModal = true
	if !ov.HasBlockingModal() {
		t.Fatal("expected HasBlockingModal true when ShowSettingsModal is set")
	}
	ov.ShowSettingsModal = false
	ov.PendingCompliance = &ComplianceRequest{}
	if !ov.HasBlockingModal() {
		t.Fatal("expected HasBlockingModal true when PendingCompliance is set")
	}

	for _, isDark := range []bool{true, false} {
		_, pal := emui.BuildTheme(isDark)
		cached := StudioPaletteFor(pal)
		rebuilt := BuildStudioPalette(pal)
		if cached != rebuilt {
			t.Fatalf("StudioPaletteFor(isDark=%v) diverged from BuildStudioPalette", isDark)
		}
		if cached.BgApp != pal.BgCanvas || cached.BgCode != pal.CodeBlockBg ||
			cached.Ink1 != pal.TextPrimary || cached.BtnPrimaryBg != pal.PrimaryBtnBg ||
			cached.BtnPrimaryFg != pal.PrimaryBtnFg || cached.AccEmerald != pal.EmeraldText ||
			cached.AccSky != pal.SkyDot || cached.AccViolet != pal.VioletDot {
			t.Fatalf("StudioPalette(isDark=%v) did not derive shared tokens from EmberPalette", isDark)
		}
	}
}

func TestStudioUISinkLifecycleEventsEndToEnd(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})

	var sink domain.StudioUISink = ctrl
	now := time.Now()
	th, err := st.UpsertThread(store.ThreadMeta{
		ID:            "thr_sink_e2e",
		AgentKind:     "claude",
		Title:         "占位标题",
		TitleSource:   "placeholder",
		WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}

	sink.OnThreadMaterialized(th, "turn_u1", "检查一下并发锁", nil)
	sink.OnThreadTitleUpdated(th.ID, "并发锁排查", "auto")
	sink.OnTurnStart(th.ID, "turn_a1", now)
	sink.OnStreamSegment(th.ID, "turn_a1", 0, domain.TurnSegment{
		Kind:         domain.SegmentThinking,
		ThinkingKind: "text",
		Text:         "先读文件",
	}, -1, nil, true, now)
	prevThink := domain.TurnSegment{
		Kind:               domain.SegmentThinking,
		ThinkingKind:       "text",
		Text:               "先读文件确认锁顺序",
		ThinkingDurationMs: 650,
	}
	sink.OnToolStart(th.ID, "turn_a1", 0, &prevThink, domain.ToolStep{
		Key:          "call_1",
		CallID:       "call_1",
		ToolKind:     "read",
		ToolName:     "Read",
		InputSummary: "controller.go",
	}, now.Add(time.Second))
	sink.OnPermissionRequest(th.ID, "turn_a1", domain.PermissionPrompt{
		RequestID:     "perm_1",
		ToolName:      "Bash",
		CommandOrPath: "go test ./...",
	}, now.Add(2*time.Second))
	sink.OnPermissionCancelled(th.ID, "turn_a1", "perm_1", "user cancelled")
	sink.OnToolResult(th.ID, "turn_a1", "call_1", false, "ok", 120, now.Add(3*time.Second))
	sink.OnThreadInterrupted(th.ID, "已中断", now.Add(4*time.Second))

	waitStudio(t, driver, func() bool {
		msgs := ctrl.State().MessagesByThread[th.ID]
		return len(msgs) == 2 && !ctrl.State().RunningThreads[th.ID] && msgs[1].ExitBanner == "已中断"
	}, "sink lifecycle sequence applied")

	cur := ctrl.ActiveThreadMeta()
	if cur == nil || cur.Title != "并发锁排查" || cur.TitleSource != "auto" {
		t.Fatalf("unexpected thread title after OnThreadTitleUpdated: %+v", cur)
	}
	amsg := ctrl.State().MessagesByThread[th.ID][1]
	if len(amsg.Segments) < 2 || amsg.Segments[0].Text != "先读文件确认锁顺序" || amsg.Segments[0].ThinkingDurationMs != 650 {
		t.Fatalf("unexpected thinking segment after OnToolStart: %+v", amsg.Segments)
	}
	if len(amsg.Segments[1].Tools) != 1 || !amsg.Segments[1].Tools[0].Done || amsg.Segments[1].Tools[0].DurationMs != 120 {
		t.Fatalf("unexpected tool segment after OnToolResult: %+v", amsg.Segments[1])
	}
	if len(amsg.Permissions) != 1 || !amsg.Permissions[0].Cancelled || amsg.Permissions[0].CancelReason != "user cancelled" {
		t.Fatalf("unexpected permission state: %+v", amsg.Permissions)
	}

	// Verify OnThreadExited sets banner cleanly and OnStoreChanged reconciles deleted threads.
	sink.OnTurnStart(th.ID, "turn_a2", now.Add(5*time.Second))
	sink.OnThreadExited(th.ID, "turn_a2", domain.FormatAgentExitBanner(2, "boom"), now.Add(6*time.Second))
	waitStudio(t, driver, func() bool {
		msgs := ctrl.State().MessagesByThread[th.ID]
		return len(msgs) == 3 && msgs[2].ExitBanner == "Agent 进程异常退出 (exit=2): boom"
	}, "OnThreadExited applied")

	_ = st.DeleteThread(th.ID)
	sink.OnStoreChanged()
	waitStudio(t, driver, func() bool {
		return ctrl.State().ActiveThreadID == "" && len(ctrl.State().MessagesByThread[th.ID]) == 0
	}, "OnStoreChanged reconciled deleted thread")
}
