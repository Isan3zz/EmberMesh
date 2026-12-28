package ui

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	emui "embermesh/internal/ui"
)

type stubWinCtrl struct {
	title    string
	cfg      vapp.Config
	closedFn func()
	hidden   atomic.Bool
	closed   atomic.Bool
	shows    atomic.Int32
	hides    atomic.Int32
}

func (w *stubWinCtrl) Close() {
	if w.closed.Swap(true) {
		return
	}
	if w.closedFn != nil {
		w.closedFn()
	}
}
func (w *stubWinCtrl) Hide()                   { w.hidden.Store(true); w.hides.Add(1) }
func (w *stubWinCtrl) Show()                   { w.hidden.Store(false); w.shows.Add(1) }
func (w *stubWinCtrl) Frame() (gfx.Rect, bool) { return gfx.Rect{Width: 400, Height: 400}, true }

type stubStatusCtrl struct{ removed atomic.Bool }

func (s *stubStatusCtrl) SetIcon(vapp.StatusIcon) error { return nil }
func (s *stubStatusCtrl) SetTooltip(string)             {}
func (s *stubStatusCtrl) Remove()                       { s.removed.Store(true) }

type stubMultiWindowHost struct {
	mu      sync.Mutex
	windows map[string]*stubWinCtrl
	posts   chan func()
	quitCh  chan struct{}
	quit    atomic.Bool
}

func newStubMultiWindowHost() *stubMultiWindowHost {
	return &stubMultiWindowHost{
		windows: make(map[string]*stubWinCtrl),
		posts:   make(chan func(), 256),
		quitCh:  make(chan struct{}),
	}
}

func (h *stubMultiWindowHost) OpenWindow(cfg vapp.Config, _ *gfx.Canvas, closed func()) (vapp.WindowControl, error) {
	w := &stubWinCtrl{title: cfg.Title, cfg: cfg, closedFn: closed}
	h.mu.Lock()
	h.windows[cfg.Title] = w
	h.mu.Unlock()
	return w, nil
}

func (h *stubMultiWindowHost) AddStatusItem(vapp.StatusItemConfig) (vapp.StatusItemControl, error) {
	return &stubStatusCtrl{}, nil
}

func (h *stubMultiWindowHost) SetDockBadge(string) {}
func (h *stubMultiWindowHost) SetProgress(float32) {}

func (h *stubMultiWindowHost) Quit() {
	if h.quit.Swap(true) {
		return
	}
	close(h.quitCh)
}

func (h *stubMultiWindowHost) Post(fn func()) {
	if fn == nil || h.quit.Load() {
		return
	}
	select {
	case h.posts <- fn:
	default:
	}
}

func (h *stubMultiWindowHost) drainPending(t *testing.T) {
	t.Helper()
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case fn := <-h.posts:
			fn()
		case <-time.After(15 * time.Millisecond):
			return
		case <-deadline:
			t.Fatal("timed out draining host posts")
		}
	}
}

func TestDualShellHideReopenAndQuitViaApplicationDelivery(t *testing.T) {
	host := newStubMultiWindowHost()
	vapp.UseApplicationRunner(func(start func(vapp.Host) error) error {
		return start(host)
	})
	defer vapp.UseApplicationRunner(nil)

	hooks := &emapp.RuntimeHooks{}
	svc := emapp.NewAppService(config.Default(), t.TempDir(), nil, nil, nil, hooks)
	dashCtrl := emui.NewController(svc, nil, false)
	dashCtrl.BindHooks(hooks)

	br := newFakeBridge()
	studioCtrl := NewStudioController(br, nil, StudioHooks{})
	defer studioCtrl.Close()

	dashCtrl.SetShellHooks(emui.ShellHooks{
		OpenStudio:        studioCtrl.ShowWindow,
		CloseStudioWindow: studioCtrl.CloseWindow,
	})

	err := vapp.RunApplication(func(application *vapp.Application) error {
		if err := dashCtrl.AttachApplication(application, false); err != nil {
			return err
		}
		if err := studioCtrl.AttachApplication(application, true); err != nil {
			return err
		}

		dashWin := host.windows[emui.WindowTitle]
		studioWin := host.windows[StudioWindowTitle]
		if dashWin == nil || studioWin == nil {
			t.Fatalf("expected both windows opened, got %v", host.windows)
		}
		if dashWin.cfg.Delivery != nil || studioWin.cfg.Delivery != nil {
			t.Fatalf("multi-window shells must use Application.Delivery, not per-window Config.Delivery")
		}
		if !dashWin.hidden.Load() || studioWin.hidden.Load() {
			t.Fatalf("unexpected initial visibility: dashHidden=%v studioHidden=%v", dashWin.hidden.Load(), studioWin.hidden.Load())
		}

		// 1. User clicks X on Studio -> closes to tray (hidden, not destroyed).
		studioWin.cfg.OnCloseRequest(func() { t.Fatal("Studio X should hide to tray, not allow close") })
		if !studioWin.hidden.Load() || studioWin.closed.Load() {
			t.Fatalf("expected Studio hidden after X, hidden=%v closed=%v", studioWin.hidden.Load(), studioWin.closed.Load())
		}

		// 2. Reopen Studio while hidden (zero window WM_PAINT/OnRedraw).
		studioCtrl.ShowWindow()
		host.drainPending(t)
		if studioWin.hidden.Load() {
			t.Fatal("Studio failed to reopen via Application.Delivery while hidden")
		}

		// 3. Switch to Minimal Dashboard, then hide it via HideToTray (minus button).
		studioCtrl.HideWindow()
		dashCtrl.ShowPanelAsync(false)
		host.drainPending(t)
		if dashWin.hidden.Load() || !studioWin.hidden.Load() {
			t.Fatalf("expected dash visible and studio hidden, got dashHidden=%v studioHidden=%v", dashWin.hidden.Load(), studioWin.hidden.Load())
		}
		svc.HideToTray()
		host.drainPending(t)
		if !dashWin.hidden.Load() {
			t.Fatal("Minimal Dashboard failed to hide via HideToTray")
		}

		// 4. Quit from tray while Studio is hidden -> must drain and close both windows.
		studioCtrl.RequestQuit(func() { dashCtrl.QuitWithCleanup(nil) })
		host.drainPending(t)
		select {
		case <-host.quitCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for Application.Quit while Studio was hidden")
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) && (!dashWin.closed.Load() || !studioWin.closed.Load()) {
			time.Sleep(5 * time.Millisecond)
		}
		if !dashWin.closed.Load() || !studioWin.closed.Load() {
			t.Fatalf("expected both windows closed on quit, dashClosed=%v studioClosed=%v", dashWin.closed.Load(), studioWin.closed.Load())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RunApplication returned error: %v", err)
	}
}
