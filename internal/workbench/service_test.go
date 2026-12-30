package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/domain"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

type stubSessionHandle struct {
	events        chan harness.AgentEvent
	closed        atomic.Bool
	onSendPrompt  func(context.Context, harness.PromptInput) error
	onSetModel    func(context.Context, string) error
	onRespondPerm func(context.Context, harness.PermissionDecision) error
	onInterrupt   func(context.Context) error
}

func newStubSessionHandle() *stubSessionHandle {
	return &stubSessionHandle{events: make(chan harness.AgentEvent, 32)}
}

func (h *stubSessionHandle) Events() <-chan harness.AgentEvent { return h.events }
func (h *stubSessionHandle) SendPrompt(ctx context.Context, in harness.PromptInput) error {
	if h.onSendPrompt != nil {
		return h.onSendPrompt(ctx, in)
	}
	return nil
}
func (h *stubSessionHandle) SetModel(ctx context.Context, model string) error {
	if h.onSetModel != nil {
		return h.onSetModel(ctx, model)
	}
	return nil
}
func (h *stubSessionHandle) RespondPermission(ctx context.Context, dec harness.PermissionDecision) error {
	if h.onRespondPerm != nil {
		return h.onRespondPerm(ctx, dec)
	}
	return nil
}
func (h *stubSessionHandle) Interrupt(ctx context.Context) error {
	if h.onInterrupt != nil {
		return h.onInterrupt(ctx)
	}
	return nil
}
func (h *stubSessionHandle) NativeSessionID() string { return "stub-native" }
func (h *stubSessionHandle) Close() error {
	if h.closed.CompareAndSwap(false, true) {
		close(h.events)
	}
	return nil
}

type stubDriver struct {
	kind  harness.HarnessKind
	start func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error)
}

func (d *stubDriver) Kind() harness.HarnessKind { return d.kind }
func (d *stubDriver) Detect(context.Context) harness.BinaryStatus {
	return harness.BinaryStatus{Kind: d.kind, Available: true}
}
func (d *stubDriver) StartSession(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
	return d.start(ctx, opts)
}

type materializedRecord struct {
	th          store.ThreadMeta
	userTurnID  string
	userText    string
	attachments []harness.Attachment
}

type streamSegRecord struct {
	threadID string
	turnID   string
	segIdx   int
	seg      domain.TurnSegment
	prevIdx  int
	prevSeg  *domain.TurnSegment
	created  bool
}

type toolStartRecord struct {
	threadID string
	turnID   string
	item     domain.ToolStep
}

type toolResultRecord struct {
	threadID   string
	turnID     string
	key        string
	isError    bool
	output     string
	durationMs int64
}

type permReqRecord struct {
	threadID string
	turnID   string
	perm     domain.PermissionPrompt
}

type permCancelRecord struct {
	threadID  string
	turnID    string
	requestID string
	reason    string
}

type titleUpdateRecord struct {
	threadID string
	title    string
	source   string
}

type exitRecord struct {
	threadID string
	turnID   string
	banner   string
}

type attrRecord struct {
	threadID string
	turnID   string
	attr     domain.QuotaAttribution
}

type recordingUISink struct {
	mu                sync.Mutex
	storeChanges      int
	materialized      []materializedRecord
	metaUpdates       []store.ThreadMeta
	titleUpdates      []titleUpdateRecord
	turnStarts        []string
	streamSegs        []streamSegRecord
	toolStarts        []toolStartRecord
	toolResults       []toolResultRecord
	permRequests      []permReqRecord
	permCancels       []permCancelRecord
	turnCompletes     []domain.TurnCompleteUpdate
	interrupted       []string
	exits             []exitRecord
	liveAttrs         []attrRecord
	diffRefreshes     []string
	closedTermThreads []string
	closedAllTerms    int
	notifyCh          chan struct{}
}

var _ domain.StudioUISink = (*recordingUISink)(nil)

func newRecordingUISink() *recordingUISink {
	return &recordingUISink{notifyCh: make(chan struct{}, 64)}
}

func (r *recordingUISink) signal() {
	select {
	case r.notifyCh <- struct{}{}:
	default:
	}
}

func (r *recordingUISink) waitFor(t *testing.T, timeout time.Duration, pred func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		ok := pred()
		r.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-r.notifyCh:
		case <-deadline.C:
			t.Fatal("timed out waiting for StudioUISink condition")
		}
	}
}

func (r *recordingUISink) OnStoreChanged() {
	r.mu.Lock()
	r.storeChanges++
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnThreadMaterialized(th store.ThreadMeta, userTurnID, userText string, attachments []harness.Attachment) {
	r.mu.Lock()
	r.materialized = append(r.materialized, materializedRecord{
		th:          th,
		userTurnID:  userTurnID,
		userText:    userText,
		attachments: append([]harness.Attachment(nil), attachments...),
	})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnThreadMetaUpdated(th store.ThreadMeta) {
	r.mu.Lock()
	r.metaUpdates = append(r.metaUpdates, th)
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnThreadTitleUpdated(threadID, title, source string) {
	r.mu.Lock()
	r.titleUpdates = append(r.titleUpdates, titleUpdateRecord{threadID: threadID, title: title, source: source})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnTurnStart(threadID, turnID string, _ time.Time) {
	r.mu.Lock()
	r.turnStarts = append(r.turnStarts, threadID+":"+turnID)
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnStreamSegment(threadID, turnID string, segIdx int, seg domain.TurnSegment, prevIdx int, prevSeg *domain.TurnSegment, created bool, _ time.Time) {
	r.mu.Lock()
	r.streamSegs = append(r.streamSegs, streamSegRecord{
		threadID: threadID,
		turnID:   turnID,
		segIdx:   segIdx,
		seg:      seg,
		prevIdx:  prevIdx,
		prevSeg:  prevSeg,
		created:  created,
	})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnToolStart(threadID, turnID string, _ int, _ *domain.TurnSegment, item domain.ToolStep, _ time.Time) {
	r.mu.Lock()
	r.toolStarts = append(r.toolStarts, toolStartRecord{threadID: threadID, turnID: turnID, item: item})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnToolResult(threadID, turnID, key string, isError bool, output string, durationMs int64, _ time.Time) {
	r.mu.Lock()
	r.toolResults = append(r.toolResults, toolResultRecord{
		threadID:   threadID,
		turnID:     turnID,
		key:        key,
		isError:    isError,
		output:     output,
		durationMs: durationMs,
	})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnPermissionRequest(threadID, turnID string, perm domain.PermissionPrompt, _ time.Time) {
	r.mu.Lock()
	r.permRequests = append(r.permRequests, permReqRecord{threadID: threadID, turnID: turnID, perm: perm})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnPermissionCancelled(threadID, turnID, requestID, reason string) {
	r.mu.Lock()
	r.permCancels = append(r.permCancels, permCancelRecord{
		threadID:  threadID,
		turnID:    turnID,
		requestID: requestID,
		reason:    reason,
	})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnTurnComplete(upd domain.TurnCompleteUpdate) {
	r.mu.Lock()
	r.turnCompletes = append(r.turnCompletes, upd)
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnThreadInterrupted(threadID, reason string, _ time.Time) {
	r.mu.Lock()
	r.interrupted = append(r.interrupted, threadID+":"+reason)
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnThreadExited(threadID, turnID, banner string, _ time.Time) {
	r.mu.Lock()
	r.exits = append(r.exits, exitRecord{threadID: threadID, turnID: turnID, banner: banner})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnLiveAttribution(threadID, turnID string, attr domain.QuotaAttribution) {
	r.mu.Lock()
	r.liveAttrs = append(r.liveAttrs, attrRecord{threadID: threadID, turnID: turnID, attr: attr})
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnDiffRefresh(threadID, workDir, baseBranch string) {
	r.mu.Lock()
	r.diffRefreshes = append(r.diffRefreshes, threadID+"|"+workDir+"|"+baseBranch)
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnTerminalCloseThread(threadID string) {
	r.mu.Lock()
	r.closedTermThreads = append(r.closedTermThreads, threadID)
	r.mu.Unlock()
	r.signal()
}

func (r *recordingUISink) OnTerminalCloseAll() {
	r.mu.Lock()
	r.closedAllTerms++
	r.mu.Unlock()
	r.signal()
}

func cleanTempDir(t *testing.T) string {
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

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return string(out)
}

func initTempGitRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := filepath.Join(cleanTempDir(t), "repo")
	if err := os.MkdirAll(repo, 0o750); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "config", "user.email", "test@embermesh.local")
	runTestGit(t, repo, "config", "user.name", "EmberMesh Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "initial")
	return repo, "main"
}

func TestStudioServiceHydratesRoutesSingleflightAndRollback(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ID: "thr_persisted", AgentKind: "claude", Title: "restored",
		RouteScope: "failover", TargetNodeID: "self",
	})
	if err != nil {
		t.Fatal(err)
	}

	appSvc := emapp.NewAppService(config.Default(), dataDir, nil, nil, nil, nil)
	t.Cleanup(func() { _ = appSvc.Shutdown() })
	br := bridge.NewInProcess(appSvc)
	t.Cleanup(func() { _ = br.Close() })

	svc := NewStudioService(br, st)
	t.Cleanup(svc.Close)

	// 1. Hydrated session route exists before any prompt is sent.
	routes, err := br.ListSessionRoutes()
	if err != nil || len(routes) != 1 || routes[0].SessionID != th.SessionID {
		t.Fatalf("expected persisted session route hydrated, got routes=%+v err=%v", routes, err)
	}

	// 2. Concurrent ensureSession calls for the same threadID singleflight to 1 StartSession.
	var startCount atomic.Int32
	gate := make(chan struct{})
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindClaudeCode,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			startCount.Add(1)
			<-gate
			return newStubSessionHandle(), nil
		},
	})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.ensureSession(context.Background(), th); err != nil {
				t.Errorf("ensureSession error: %v", err)
			}
		}()
	}
	time.Sleep(40 * time.Millisecond)
	close(gate)
	wg.Wait()
	if got := startCount.Load(); got != 1 {
		t.Fatalf("expected StartSession called once under concurrency, got %d", got)
	}

	// 3. Starting a thread deleted mid-start closes the orphan handle immediately.
	delTh, err := st.UpsertThread(store.ThreadMeta{ID: "thr_del", AgentKind: "codex", Title: "ephemeral"})
	if err != nil {
		t.Fatal(err)
	}
	orphan := newStubSessionHandle()
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindCodex,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			_ = st.DeleteThread(delTh.ID)
			return orphan, nil
		},
	})
	if _, err := svc.ensureSession(context.Background(), delTh); err == nil {
		t.Fatal("expected error when thread is deleted during StartSession")
	}
	if !orphan.closed.Load() {
		t.Fatal("expected orphan handle to be closed immediately")
	}

	// 4. MaterializeAndSend rolls back thread store and session route on exec.ErrNotFound.
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindAntigravity,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			return nil, exec.ErrNotFound
		},
	})
	if _, err := svc.MaterializeAndSend("antigravity", domain.DraftChatSpec{RouteScope: "failover"}, "hello", nil); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("expected exec.ErrNotFound, got %v", err)
	}
	if len(st.ListThreads("")) != 1 {
		t.Fatalf("expected failed materialized thread rolled back, got %d threads", len(st.ListThreads("")))
	}
	routesAfter, _ := br.ListSessionRoutes()
	if len(routesAfter) != 1 || routesAfter[0].SessionID != th.SessionID {
		t.Fatalf("expected failed thread session route cleaned up, got %+v", routesAfter)
	}

	// 5. ForkThread registers the forked session route immediately before any prompt is sent.
	forked, err := svc.ForkThread(th)
	if err != nil {
		t.Fatalf("ForkThread failed: %v", err)
	}
	routesAfterFork, err := br.ListSessionRoutes()
	if err != nil {
		t.Fatalf("ListSessionRoutes after fork: %v", err)
	}
	foundForkRoute := false
	for _, r := range routesAfterFork {
		if r.SessionID == forked.SessionID && r.Label == forked.Title && r.TargetNodeID == forked.TargetNodeID {
			foundForkRoute = true
			break
		}
	}
	if !foundForkRoute || forked.SessionToken == "" {
		t.Fatalf("expected forked thread session route %q registered immediately, got %+v", forked.SessionID, routesAfterFork)
	}
}

func TestStudioServiceInterruptHandshakeAndWatchdogFallback(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	appSvc := emapp.NewAppService(config.Default(), dataDir, nil, nil, nil, nil)
	t.Cleanup(func() { _ = appSvc.Shutdown() })
	br := bridge.NewInProcess(appSvc)
	t.Cleanup(func() { _ = br.Close() })
	svc := NewStudioService(br, st)
	t.Cleanup(svc.Close)

	// 1. Interrupt during StartSession handshake cancels promptly without waiting for 20s timeout.
	th1, err := st.UpsertThread(store.ThreadMeta{ID: "thr_handshake", AgentKind: "claude", Title: "handshake"})
	if err != nil {
		t.Fatal(err)
	}
	startEntered := make(chan struct{}, 1)
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindClaudeCode,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			startEntered <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	sendErrCh := make(chan error, 1)
	go func() { sendErrCh <- svc.SendPrompt(th1, "hello", nil) }()
	<-startEntered
	if err := svc.InterruptThread(th1.ID); err != nil {
		t.Fatalf("InterruptThread during handshake: %v", err)
	}
	select {
	case err := <-sendErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from SendPrompt, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SendPrompt did not cancel promptly when interrupted during StartSession")
	}

	// 2. Stubborn subprocess ignoring Interrupt is forcefully closed within the 1.5s watchdog.
	th2, err := st.UpsertThread(store.ThreadMeta{ID: "thr_stuck", AgentKind: "codex", Title: "stuck"})
	if err != nil {
		t.Fatal(err)
	}
	stuckHandle := newStubSessionHandle()
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindCodex,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			return stuckHandle, nil
		},
	})
	if err := svc.SendPrompt(th2, "hang forever", nil); err != nil {
		t.Fatalf("SendPrompt stuck thread: %v", err)
	}
	if err := svc.InterruptThread(th2.ID); err != nil {
		t.Fatalf("InterruptThread stuck thread: %v", err)
	}
	deadline := time.Now().Add(2500 * time.Millisecond)
	for !stuckHandle.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	if !stuckHandle.closed.Load() {
		t.Fatal("expected stuck handle Close() to be invoked by 1.5s watchdog fallback")
	}
}

func TestConsumeSessionEventsNativeSessionIDAndSinkForwarding(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ID:          "thr_events",
		AgentKind:   "claude",
		Title:       "占位",
		TitleSource: "placeholder",
	})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewStudioService(nil, st)
	t.Cleanup(svc.Close)

	sink := newRecordingUISink()
	svc.AttachUI(sink)

	handle := newStubSessionHandle()
	var capturedTurnID string
	handle.onSendPrompt = func(_ context.Context, in harness.PromptInput) error {
		capturedTurnID = in.TurnID
		return nil
	}
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindClaudeCode,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			return handle, nil
		},
	})

	if err := svc.SendPrompt(th, "run diagnostics", nil); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}
	if capturedTurnID == "" {
		t.Fatal("expected non-empty turnID passed to handle.SendPrompt")
	}

	exitCode := 137
	handle.events <- harness.AgentEvent{Seq: 1, Type: harness.EventSessionReady, NativeSessionID: "native_xyz_42"}
	handle.events <- harness.AgentEvent{Seq: 2, Type: harness.EventTurnStart, TurnID: capturedTurnID, UserText: "run diagnostics"}
	handle.events <- harness.AgentEvent{Seq: 3, Type: harness.EventThinkingDelta, TurnID: capturedTurnID, ThinkingKind: "text", Delta: "checking..."}
	handle.events <- harness.AgentEvent{Seq: 4, Type: harness.EventTextDelta, TurnID: capturedTurnID, Delta: "Hello "}
	handle.events <- harness.AgentEvent{Seq: 5, Type: harness.EventTextDelta, TurnID: capturedTurnID, Delta: "world!"}
	handle.events <- harness.AgentEvent{
		Seq: 6, Type: harness.EventToolUseStart, TurnID: capturedTurnID,
		CallID: "call_1", ToolKind: "shell", ToolName: "bash", InputSummary: "go test ./...",
	}
	handle.events <- harness.AgentEvent{
		Seq: 7, Type: harness.EventToolResult, TurnID: capturedTurnID,
		CallID: "call_1", OutputPreview: "PASS", DurationMs: 120,
	}
	handle.events <- harness.AgentEvent{
		Seq: 8, Type: harness.EventPermissionRequest, TurnID: capturedTurnID,
		RequestID: "perm_1", ToolName: "write", CommandOrPath: "a.go",
	}
	handle.events <- harness.AgentEvent{
		Seq: 9, Type: harness.EventPermissionCancelled, TurnID: capturedTurnID,
		RequestID: "perm_1", Reason: "timeout",
	}
	handle.events <- harness.AgentEvent{Seq: 10, Type: harness.EventTitleUpdated, Title: "修复会话标题"}
	handle.events <- harness.AgentEvent{
		Seq: 11, Type: harness.EventTurnComplete, TurnID: capturedTurnID,
		ModelApplied: "claude-sonnet-4-6", StopReason: "end_turn",
		MergedText:     "DUPLICATE_MERGED_TEXT_MUST_BE_STRIPPED",
		MergedThinking: "DUPLICATE_MERGED_THINK_MUST_BE_STRIPPED",
	}
	handle.events <- harness.AgentEvent{
		Seq: 12, Type: harness.EventExited, TurnID: capturedTurnID,
		ExitCode: &exitCode, Reason: "oom",
	}

	sink.waitFor(t, 3*time.Second, func() bool {
		return len(sink.exits) == 1
	})

	// 1. Verify EventSessionReady persisted NativeSessionID AND pushed OnThreadMetaUpdated.
	persisted, ok := st.GetThread(th.ID)
	if !ok || persisted.NativeSessionID != "native_xyz_42" {
		t.Fatalf("expected persisted NativeSessionID=native_xyz_42, got %+v", persisted)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.metaUpdates) != 1 || sink.metaUpdates[0].NativeSessionID != "native_xyz_42" {
		t.Fatalf("expected OnThreadMetaUpdated with NativeSessionID, got %+v", sink.metaUpdates)
	}

	// 2. Verify all sink callbacks received expected payloads.
	if len(sink.turnStarts) != 1 || sink.turnStarts[0] != th.ID+":"+capturedTurnID {
		t.Fatalf("unexpected turnStarts: %+v", sink.turnStarts)
	}
	if len(sink.streamSegs) < 3 {
		t.Fatalf("expected thinking + text stream segments, got %+v", sink.streamSegs)
	}
	if len(sink.toolStarts) != 1 || sink.toolStarts[0].item.ToolName != "bash" {
		t.Fatalf("unexpected toolStarts: %+v", sink.toolStarts)
	}
	if len(sink.toolResults) != 1 || sink.toolResults[0].output != "PASS" || sink.toolResults[0].durationMs != 120 {
		t.Fatalf("unexpected toolResults: %+v", sink.toolResults)
	}
	if len(sink.permRequests) != 1 || sink.permRequests[0].perm.RequestID != "perm_1" {
		t.Fatalf("unexpected permRequests: %+v", sink.permRequests)
	}
	if len(sink.permCancels) != 1 || sink.permCancels[0].reason != "timeout" {
		t.Fatalf("unexpected permCancels: %+v", sink.permCancels)
	}
	if len(sink.titleUpdates) != 1 || sink.titleUpdates[0].title != "修复会话标题" || sink.titleUpdates[0].source != "native" {
		t.Fatalf("unexpected titleUpdates: %+v", sink.titleUpdates)
	}
	if len(sink.turnCompletes) != 1 || sink.turnCompletes[0].ModelApplied != "claude-sonnet-4-6" || sink.turnCompletes[0].FinalText != "Hello world!" {
		t.Fatalf("unexpected turnCompletes: %+v", sink.turnCompletes)
	}
	wantBanner := domain.FormatAgentExitBanner(137, "oom")
	if sink.exits[0].banner != wantBanner {
		t.Fatalf("unexpected exit banner: got=%q want=%q", sink.exits[0].banner, wantBanner)
	}

	// 3. Verify JSONL write amplification eliminated (1x text storage in Segments only).
	events, err := st.ReadEvents(th.ID)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	var sawAssistant, sawComplete bool
	for _, ev := range events {
		switch ev.Type {
		case "assistant_message":
			sawAssistant = true
			var msg domain.StoredAssistantMessage
			if err := json.Unmarshal(ev.Payload, &msg); err != nil {
				t.Fatalf("unmarshal assistant_message: %v", err)
			}
			if msg.SchemaVersion != 1 {
				t.Fatalf("expected SchemaVersion=1, got %d", msg.SchemaVersion)
			}
			if len(msg.Segments) != 3 {
				t.Fatalf("expected 3 chronological segments (thinking, text, tools), got %+v", msg.Segments)
			}
			if msg.Text != "" || msg.Thinking != "" {
				t.Fatalf("expected duplicate Text/Thinking omitted when Segments present, got text=%q thinking=%q", msg.Text, msg.Thinking)
			}
		case string(harness.EventTurnComplete):
			sawComplete = true
			var aev harness.AgentEvent
			if err := json.Unmarshal(ev.Payload, &aev); err != nil {
				t.Fatalf("unmarshal turn_complete: %v", err)
			}
			if aev.MergedText != "" || aev.MergedThinking != "" {
				t.Fatalf("expected MergedText/MergedThinking stripped on disk, got %q / %q", aev.MergedText, aev.MergedThinking)
			}
		}
	}
	if !sawAssistant || !sawComplete {
		t.Fatalf("missing persisted assistant_message (%v) or turn_complete (%v)", sawAssistant, sawComplete)
	}

	// 4. Verify domain.ReplayStoredEvents reconstructs full turn cleanly from compact JSONL.
	replayed := domain.ReplayStoredEvents(events)
	if len(replayed) != 2 || replayed[0].Role != "user" || replayed[1].Role != "assistant" {
		t.Fatalf("unexpected replayed messages: %+v", replayed)
	}
	if len(replayed[1].Segments) != 3 || replayed[1].Segments[1].Text != "Hello world!" || replayed[1].ExitBanner != wantBanner {
		t.Fatalf("unexpected replayed assistant segments/banner: %+v", replayed[1])
	}
}

func TestMaterializeAndSendUnifiedTurnIDAndWorktreeRollback(t *testing.T) {
	// Part A: Unified turnID across OnThreadMaterialized, SendPrompt, and JSONL user_message.
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewStudioService(nil, st)
	t.Cleanup(svc.Close)

	sink := newRecordingUISink()
	svc.AttachUI(sink)

	handle := newStubSessionHandle()
	var promptTurnID string
	handle.onSendPrompt = func(_ context.Context, in harness.PromptInput) error {
		promptTurnID = in.TurnID
		return nil
	}
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindClaudeCode,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			return handle, nil
		},
	})

	th, err := svc.MaterializeAndSend("claude", domain.DraftChatSpec{RouteScope: "failover"}, "unify my turn id", nil)
	if err != nil {
		t.Fatalf("MaterializeAndSend: %v", err)
	}

	sink.mu.Lock()
	if len(sink.materialized) != 1 {
		sink.mu.Unlock()
		t.Fatalf("expected 1 OnThreadMaterialized call, got %d", len(sink.materialized))
	}
	uiTurnID := sink.materialized[0].userTurnID
	sink.mu.Unlock()

	if uiTurnID == "" || promptTurnID == "" || uiTurnID != promptTurnID {
		t.Fatalf("expected unified turnID between UI (%q) and SendPrompt (%q)", uiTurnID, promptTurnID)
	}
	events, err := st.ReadEvents(th.ID)
	if err != nil || len(events) == 0 || events[0].Type != "user_message" || events[0].TurnID != uiTurnID {
		t.Fatalf("expected stored user_message turnID %q, got events=%+v err=%v", uiTurnID, events, err)
	}

	// Part B: Worktree is immediately rolled back if st.UpsertThread fails after worktree creation.
	repoPath, baseBranch := initTempGitRepo(t)
	wtRoot := filepath.Join(cleanTempDir(t), "managed-wt")

	rollbackDataDir := t.TempDir()
	st2, err := store.Open(rollbackDataDir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st2.UpsertProject(store.Project{
		Name:          "demo-repo",
		Path:          repoPath,
		IsGitRepo:     true,
		DefaultBranch: baseBranch,
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st2.UpdatePreferences(func(p *store.StudioPreferences) {
		p.DefaultWorktreeRoot = wtRoot
	}); err != nil {
		t.Fatal(err)
	}

	// Replace index.json with a directory so os.Rename inside UpsertThread fails on all OSes.
	indexPath := filepath.Join(st2.RootDir(), "index.json")
	if err := os.Remove(indexPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(indexPath, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(indexPath) })

	svc2 := NewStudioService(nil, st2)
	t.Cleanup(svc2.Close)

	_, err = svc2.MaterializeAndSend("claude", domain.DraftChatSpec{
		ProjectID:     proj.ID,
		BaseBranch:    baseBranch,
		WorkspaceMode: store.WorkspaceModeWorktree,
	}, "worktree rollback test", nil)
	if err == nil {
		t.Fatal("expected MaterializeAndSend to fail when UpsertThread fails")
	}

	wtList := runTestGit(t, repoPath, "worktree", "list", "--porcelain")
	if count := strings.Count(wtList, "worktree "); count != 1 {
		t.Fatalf("expected failed MaterializeAndSend to roll back worktree (only main repo remaining), got:\n%s", wtList)
	}
}

func TestTurnSeqValidationPreventsStaleCompletionClobber(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{ID: "thr_seq", AgentKind: "claude", Title: "seq"})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewStudioService(nil, st)
	t.Cleanup(svc.Close)
	sink := newRecordingUISink()
	svc.AttachUI(sink)

	handle := newStubSessionHandle()
	var turnIDs []string
	var idMu sync.Mutex
	handle.onSendPrompt = func(_ context.Context, in harness.PromptInput) error {
		idMu.Lock()
		turnIDs = append(turnIDs, in.TurnID)
		idMu.Unlock()
		return nil
	}
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindClaudeCode,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			return handle, nil
		},
	})

	if err := svc.SendPrompt(th, "turn 1", nil); err != nil {
		t.Fatalf("SendPrompt turn 1: %v", err)
	}
	idMu.Lock()
	turn1 := turnIDs[0]
	idMu.Unlock()

	handle.events <- harness.AgentEvent{Seq: 1, Type: harness.EventTurnStart, TurnID: turn1}
	sink.waitFor(t, 2*time.Second, func() bool { return len(sink.turnStarts) == 1 })

	// Start turn 2 BEFORE turn 1 completes.
	if err := svc.SendPrompt(th, "turn 2", nil); err != nil {
		t.Fatalf("SendPrompt turn 2: %v", err)
	}
	idMu.Lock()
	turn2 := turnIDs[1]
	idMu.Unlock()

	// Stale completion for turn 1 must NOT clear turnRunning for turn 2.
	handle.events <- harness.AgentEvent{Seq: 2, Type: harness.EventTurnComplete, TurnID: turn1}
	sink.waitFor(t, 2*time.Second, func() bool { return len(sink.turnCompletes) == 1 })

	svc.mu.Lock()
	stillRunning := svc.turnRunning[th.ID]
	svc.mu.Unlock()
	if !stillRunning {
		t.Fatal("stale EventTurnComplete for turn 1 erroneously cleared turnRunning for turn 2")
	}

	// Completion for turn 2 DOES clear turnRunning.
	handle.events <- harness.AgentEvent{Seq: 3, Type: harness.EventTurnStart, TurnID: turn2}
	handle.events <- harness.AgentEvent{Seq: 4, Type: harness.EventTurnComplete, TurnID: turn2}
	sink.waitFor(t, 2*time.Second, func() bool { return len(sink.turnCompletes) == 2 })

	svc.mu.Lock()
	runningAfterTurn2 := svc.turnRunning[th.ID]
	svc.mu.Unlock()
	if runningAfterTurn2 {
		t.Fatal("expected EventTurnComplete for turn 2 to clear turnRunning")
	}
}

func TestShutdownContextPropagatedToSwitchModelAndRespondPermission(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{ID: "thr_ctx", AgentKind: "claude", Title: "ctx"})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewStudioService(nil, st)
	modelEntered := make(chan struct{}, 1)
	permEntered := make(chan struct{}, 1)
	handle := newStubSessionHandle()
	handle.onSetModel = func(ctx context.Context, _ string) error {
		modelEntered <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	handle.onRespondPerm = func(ctx context.Context, _ harness.PermissionDecision) error {
		permEntered <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	svc.mu.Lock()
	svc.sessions[th.ID] = handle
	svc.mu.Unlock()

	modelErrCh := make(chan error, 1)
	permErrCh := make(chan error, 1)
	go func() { modelErrCh <- svc.SwitchModel(th, "claude-opus-4-7") }()
	go func() { permErrCh <- svc.RespondPermission(th.ID, "req_1", true, false) }()

	<-modelEntered
	<-permEntered
	svc.Close()

	select {
	case err := <-modelErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected SwitchModel context.Canceled on shutdown, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SwitchModel ignored shutdown context")
	}
	select {
	case err := <-permErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected RespondPermission context.Canceled on shutdown, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RespondPermission ignored shutdown context")
	}
}

func TestIndexedLookupForLiveAttributionAndQuickGitMergeBack(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	repoPath, baseBranch := initTempGitRepo(t)
	wtRoot := filepath.Join(cleanTempDir(t), "wt")
	proj, err := st.UpsertProject(store.Project{
		Name:          "merge-repo",
		Path:          repoPath,
		IsGitRepo:     true,
		DefaultBranch: baseBranch,
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.DefaultWorktreeRoot = wtRoot
	}); err != nil {
		t.Fatal(err)
	}

	svc := NewStudioService(nil, st)
	t.Cleanup(svc.Close)
	sink := newRecordingUISink()
	svc.AttachUI(sink)

	handle := newStubSessionHandle()
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindClaudeCode,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			return handle, nil
		},
	})

	th, err := svc.MaterializeAndSend("claude", domain.DraftChatSpec{
		ProjectID:     proj.ID,
		BaseBranch:    baseBranch,
		WorkspaceMode: store.WorkspaceModeWorktree,
	}, "add feature file", nil)
	if err != nil {
		t.Fatalf("MaterializeAndSend: %v", err)
	}

	// 1. pushLiveAttribution resolves via GetThreadBySessionID.
	svc.pushLiveAttribution(th.SessionID, harness.TurnAttribution{
		TurnID:       "turn_attr",
		PrimaryModel: "claude-sonnet-4-6",
		NodesUsed:    []string{"self"},
		RequestCount: 2,
	})
	sink.waitFor(t, 2*time.Second, func() bool { return len(sink.liveAttrs) == 1 })
	sink.mu.Lock()
	gotAttr := sink.liveAttrs[0]
	sink.mu.Unlock()
	if gotAttr.threadID != th.ID || gotAttr.turnID != "turn_attr" || gotAttr.attr.RequestCount != 2 {
		t.Fatalf("unexpected live attribution: %+v", gotAttr)
	}

	// 2. QuickGitCommit + QuickGitMergeBack resolve via GetThreadByWorkDir.
	if err := os.WriteFile(filepath.Join(th.WorkDir, "feature.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.QuickGitCommit(th.WorkDir, "add feature"); err != nil {
		t.Fatalf("QuickGitCommit: %v", err)
	}
	if err := svc.QuickGitMergeBack(th.WorkDir, baseBranch); err != nil {
		t.Fatalf("QuickGitMergeBack: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoPath, "feature.txt")); err != nil {
		t.Fatalf("expected merged feature.txt in main repo: %v", err)
	}
	if err := svc.QuickGitMergeBack(filepath.Join(t.TempDir(), "missing"), baseBranch); err == nil {
		t.Fatal("expected error for unknown workDir in QuickGitMergeBack")
	}
}
