package workbench

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
	wbui "embermesh/internal/workbench/ui"
)

type stubSessionHandle struct {
	events chan harness.AgentEvent
	closed atomic.Bool
}

func newStubSessionHandle() *stubSessionHandle {
	return &stubSessionHandle{events: make(chan harness.AgentEvent)}
}

func (h *stubSessionHandle) Events() <-chan harness.AgentEvent                     { return h.events }
func (h *stubSessionHandle) SendPrompt(context.Context, harness.PromptInput) error { return nil }
func (h *stubSessionHandle) SetModel(context.Context, string) error                { return nil }
func (h *stubSessionHandle) RespondPermission(context.Context, harness.PermissionDecision) error {
	return nil
}
func (h *stubSessionHandle) Interrupt(context.Context) error { return nil }
func (h *stubSessionHandle) NativeSessionID() string         { return "stub-native" }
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

	// 4. materializeAndSend rolls back thread store and session route on exec.ErrNotFound.
	svc.RegisterDriver(&stubDriver{
		kind: harness.KindAntigravity,
		start: func(ctx context.Context, opts harness.StartOptions) (harness.SessionHandle, error) {
			return nil, exec.ErrNotFound
		},
	})
	if _, err := svc.materializeAndSend("antigravity", wbui.DraftChatState{RouteScope: "failover"}, "hello", nil); !errors.Is(err, exec.ErrNotFound) {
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
	forked, err := svc.Hooks().ForkThread(th)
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
	go func() { sendErrCh <- svc.sendPrompt(th1, "hello", nil) }()
	<-startEntered
	if err := svc.interruptThread(th1.ID); err != nil {
		t.Fatalf("interruptThread during handshake: %v", err)
	}
	select {
	case err := <-sendErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from sendPrompt, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sendPrompt did not cancel promptly when interrupted during StartSession")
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
	if err := svc.sendPrompt(th2, "hang forever", nil); err != nil {
		t.Fatalf("sendPrompt stuck thread: %v", err)
	}
	if err := svc.interruptThread(th2.ID); err != nil {
		t.Fatalf("interruptThread stuck thread: %v", err)
	}
	deadline := time.Now().Add(2500 * time.Millisecond)
	for !stuckHandle.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	if !stuckHandle.closed.Load() {
		t.Fatal("expected stuck handle Close() to be invoked by 1.5s watchdog fallback")
	}
}
