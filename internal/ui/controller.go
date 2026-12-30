package ui

import (
	"log"
	"math"
	"runtime"
	"slices"
	"sync"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/iconpng"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/quota"
)

const (
	WindowTitle      = "EmberMesh"
	FullWindowWidth  = 380
	FullWindowHeight = 560
	MiniWindowWidth  = 292
	MiniWindowHeight = 72
)

// ShellHooks connects the minimalist tray dashboard with the sibling Studio shell
// running inside the exact same single EmberMesh process.
type ShellHooks struct {
	OpenStudio        func()
	OnShowDash        func()
	ActiveShell       func() string // "studio" | "dashboard"
	OnQuit            func()
	CloseStudioWindow func()
}

// Controller bridges TrayBackend and the Viva native GPU window + status item loop.
type Controller struct {
	svc           TrayBackend
	baseTrayIcon  []byte
	lightTrayIcon []byte
	startSilent   bool

	vivaApp        *vapp.Application
	window         *vapp.Window
	tray           *vapp.StatusItem
	wake           vapp.Invalidator
	delivery       vapp.Delivery
	deliveryMu     sync.Mutex
	activeDelivery *vapp.Delivery

	snapSlot *vapp.Latest
	traySlot *vapp.Latest

	customPostUI          func(func())
	onExternalThemeChange func(config.ThemeMode)
	embedded              bool
	embeddedClose         func()
	openURL               func(string) error
	shellHooks            ShellHooks

	theme   gfx.Theme
	palette EmberPalette
	state   UIState

	posMu             sync.Mutex
	initialPositioned bool
	lastAutoHideAt    time.Time
	stopThemeWatch    func()
	failoverTimerStop func()
	policyTimerStop   func()

	timersMu    sync.Mutex
	timerNextID uint64
	timerGen    uint64
	timers      map[uint64]func()

	// Cross-platform pointer drag state
	dragPending     bool
	dragActive      bool
	dragStartLocal  gfx.Point
	dragStartScreen gfx.Point
	dragStartWin    gfx.Point
}

// NewController creates a Viva UI controller bound to svc.
func NewController(svc TrayBackend, baseTrayIcon []byte, startSilent bool) *Controller {
	cfg := svc.GetConfig()
	snap, _ := svc.GetMeshSnapshot()
	c := &Controller{
		svc:           svc,
		baseTrayIcon:  baseTrayIcon,
		lightTrayIcon: emapp.AdaptTrayIconForLightSurface(baseTrayIcon),
		startSilent:   startSilent,
		openURL:       vapp.OpenURL,
		state:         newUIState(cfg, snap),
	}
	c.activeDelivery = &c.delivery
	c.snapSlot = c.delivery.NewLatest()
	c.traySlot = c.delivery.NewLatest()
	c.recomputeTheme()
	return c
}

func (c *Controller) bindAppDelivery(d *vapp.Delivery) {
	if d == nil {
		return
	}
	c.deliveryMu.Lock()
	defer c.deliveryMu.Unlock()
	if c.snapSlot != nil {
		c.snapSlot.Release()
	}
	if c.traySlot != nil {
		c.traySlot.Release()
	}
	c.activeDelivery = d
	c.snapSlot = d.NewLatest()
	c.traySlot = d.NewLatest()
}

func (c *Controller) isEmbedded() bool {
	return c.embedded || c.embeddedClose != nil
}

// SetShellHooks wires unified single-process dual-shell callbacks onto this controller.
func (c *Controller) SetShellHooks(h ShellHooks) {
	c.shellHooks = h
}

// FocusPlatformWindow brings an existing EmberMesh window with the given title to the foreground.
func FocusPlatformWindow(windowTitle string) {
	focusPlatformWindow(windowTitle)
}

// HidePanel hides the minimalist dashboard window back to the system tray.
func (c *Controller) HidePanel() {
	c.postUI(func() {
		c.hidePanel(false)
	})
}

// ShowPanelAsync safely posts ShowPanel onto the Viva UI thread.
func (c *Controller) ShowPanelAsync(resetPos bool) {
	c.postUI(func() {
		c.ShowPanel(resetPos)
	})
}

// ApplyErrorToast surfaces a startup or runtime error banner on the dashboard UI thread.
func (c *Controller) ApplyErrorToast(msg string) {
	c.postUI(func() {
		c.state.ErrorToast = msg
		c.wake.Invalidate()
	})
}

// ApplySnapshotAsync delivers an updated MeshSnapshot onto the dashboard UI thread.
func (c *Controller) ApplySnapshotAsync(snap *emapp.MeshSnapshot) {
	if snap == nil {
		return
	}
	c.postLatestSnapshot(func() {
		c.applySnapshotOnUI(snap)
	})
}

// BindHooks wires AppService's RuntimeHooks onto this controller.
func (c *Controller) BindHooks(hooks *emapp.RuntimeHooks) {
	hooks.OpenURL = vapp.OpenURL
	hooks.HideWindow = func() {
		c.postUI(func() {
			c.hidePanel(false)
		})
	}
	hooks.SetPinned = func(pinned bool) {
		c.postUI(func() {
			if c.window != nil {
				_ = c.window.SetAlwaysOnTop(pinned)
			}
			c.wake.Invalidate()
		})
	}
	hooks.SetMiniMode = func(mini bool) {
		c.postUI(func() {
			c.applyWindowMiniMode(mini)
		})
	}
	hooks.OnThemeChanged = func(mode config.ThemeMode) {
		c.postUI(func() {
			c.state.Config.ThemeMode = mode
			c.recomputeTheme()
			c.wake.Invalidate()
		})
	}
	hooks.OnSnapshot = func(snap *emapp.MeshSnapshot) {
		if snap == nil {
			return
		}
		c.postLatestSnapshot(func() {
			c.applySnapshotOnUI(snap)
		})
	}
	hooks.OnFailover = func(ev quota.FailoverEvent) {
		cp := ev
		c.postUI(func() {
			c.state.FailoverToast = &cp
			if c.failoverTimerStop != nil {
				c.failoverTimerStop()
			}
			c.failoverTimerStop = c.postAfter(6*time.Second, func() {
				c.failoverTimerStop = nil
				c.state.FailoverToast = nil
				c.wake.Invalidate()
			})
			c.wake.Invalidate()
		})
	}
	hooks.OnLoginURL = func(url string) {
		if url == "" {
			return
		}
		c.postUI(func() {
			c.state.LoginURL = url
			c.wake.Invalidate()
		})
	}
	hooks.UpdateTray = func(label, tooltip string, iconBytes []byte) {
		c.postLatestTray(func() {
			c.applyTrayUpdateOnUI(label, tooltip, iconBytes)
		})
	}
	hooks.IsLightTraySurface = isLightTraySurface
}

func (c *Controller) recomputeTheme() {
	mode := c.state.Config.ThemeMode
	vapp.SetNativeAppearance(NativeAppearanceFor(mode))
	isDark := ResolveIsDark(mode, vapp.SystemAppearance())
	c.theme, c.palette = BuildTheme(isDark)
}

func (c *Controller) applySnapshotOnUI(snap *emapp.MeshSnapshot) {
	if snap == nil {
		return
	}
	prevErr := ""
	if c.state.Snapshot != nil {
		prevErr = c.state.Snapshot.RuntimeError
	}
	c.state.Snapshot = snap
	c.state.MiniMode = snap.MiniMode
	if snap.RuntimeError != "" && snap.RuntimeError != prevErr {
		c.state.ErrorToast = "内嵌代理引擎异常退出：" + snap.RuntimeError
	}
	if snap.MeshAuthURL != "" {
		c.state.LoginURL = snap.MeshAuthURL
	}
	cfg := c.svc.GetConfig()
	prevTheme := c.state.Config.ThemeMode
	c.state.Config = cfg
	if c.state.SelectedProvider != "" {
		effCfg := effectiveRoutingConfig(snap, cfg)
		if !slices.Contains(collectMeshProviders(snap, effCfg), c.state.SelectedProvider) {
			c.state.SelectedProvider = ""
		}
	}
	if !c.state.ShowPolicyTuner {
		c.state.syncPolicyInputsFromConfig(cfg)
	}
	if cfg.ThemeMode != prevTheme {
		c.recomputeTheme()
	}
	c.wake.Invalidate()
}

// PageConfig returns the Viva ui.PageConfig used by both desktop runtime and headless tests.
func (c *Controller) PageConfig() ui.PageConfig {
	return ui.PageConfig{
		View:        c.renderRoot,
		Theme:       &c.theme,
		Invalidator: &c.wake,
	}
}

// AttachWindowSync wires the controller's Invalidator and Delivery onto a Viva window Config.
func (c *Controller) AttachWindowSync(cfg vapp.Config) vapp.Config {
	cfg.Invalidator = &c.wake
	cfg.Delivery = &c.delivery
	return cfg
}

// AttachApplication creates the minimalist frameless dashboard window and unified system tray
// inside the caller's single Viva Application loop.
func (c *Controller) AttachApplication(application *vapp.Application, showOnStart bool) error {
	c.vivaApp = application
	// Multi-window Viva apps must dispatch cross-goroutine updates through Application.Delivery()
	// (backed by a message-only wake window) rather than per-window Config.Delivery, which stalls
	// whenever a window is hidden before WM_PAINT drains its pending redraw.
	c.bindAppDelivery(application.Delivery())

	installEmbeddedFonts()
	c.recomputeTheme()

	winCfg := vapp.Config{
		Title:                 WindowTitle,
		Class:                 "embermesh",
		Width:                 FullWindowWidth,
		Height:                FullWindowHeight,
		WindowMode:            vapp.WindowFrameless,
		D3D11LowMemoryUploads: true,
		// ClearColor is read once at window creation by Viva v0.7.1 (no dynamic SetClearColor API);
		// renderRoot and renderMiniHUD always fill 100% of the canvas with pal.BgCanvas on every paint.
		ClearColor: vapp.Color{
			Red:   float64(c.palette.BgCanvas.Red),
			Green: float64(c.palette.BgCanvas.Green),
			Blue:  float64(c.palette.BgCanvas.Blue),
			Alpha: 1,
		},
		WindowBorderColor: func() vapp.Color {
			b := c.palette.BorderCard
			return vapp.Color{Red: float64(b.Red), Green: float64(b.Green), Blue: float64(b.Blue), Alpha: float64(b.Alpha)}
		},
		Invalidator: &c.wake,
		OnPointer:   c.handleWindowPointer,
		OnDeactivate: func() gfx.EventResult {
			pinned := true
			if c.state.Snapshot != nil {
				pinned = c.state.Snapshot.WindowPinned
			}
			if !pinned && !c.state.MiniMode {
				c.hidePanel(true)
			}
			return gfx.EventResult{}
		},
		OnCloseRequest: func(_ func()) {
			// Keep daemon alive in system tray instead of closing the owner window.
			c.hidePanel(false)
		},
		OnClosed: func() {
			c.stopAccountsOAuthPoll()
			c.stopPolicyTunerTimer()
			c.stopAllTimers()
			c.failoverTimerStop = nil
			if c.stopThemeWatch != nil {
				c.stopThemeWatch()
				c.stopThemeWatch = nil
			}
		},
	}

	if x, y, ok := computeTrayPopoverPosition(FullWindowWidth, FullWindowHeight, WindowTitle); ok {
		winCfg.Origin = &gfx.Point{X: float32(x), Y: float32(y)}
		c.posMu.Lock()
		c.initialPositioned = true
		c.posMu.Unlock()
	}

	win, err := desktop.OpenWindow(application, winCfg, c.PageConfig())
	if err != nil {
		return err
	}
	c.window = win

	applyPlatformAccessoryPolicy(WindowTitle)
	_ = win.SetAlwaysOnTop(true)

	c.stopThemeWatch = vapp.WatchSystemAppearance(func() {
		c.recomputeTheme()
		go c.svc.RefreshTrayUI()
		c.wake.Invalidate()
	})

	c.setupSystemTray(application)

	if !showOnStart || c.startSilent {
		win.Hide()
	} else {
		focusPlatformWindow(WindowTitle)
	}
	return nil
}

func (c *Controller) currentBaseTrayIcon() []byte {
	if runtime.GOOS != "darwin" && isLightTraySurface() && len(c.lightTrayIcon) > 0 {
		return c.lightTrayIcon
	}
	return c.baseTrayIcon
}

func (c *Controller) setupSystemTray(application *vapp.Application) {
	statusIcon := decodeTrayStatusIcon(c.currentBaseTrayIcon(), runtime.GOOS == "darwin")
	item, err := application.AddStatusItem(vapp.StatusItemConfig{
		Tooltip: "EmberMesh - P2P AI Quota Mesh",
		Icon:    statusIcon,
		OnClick: func(click vapp.StatusClick) {
			if click.PanelDismissed {
				return
			}
			if c.shellHooks.ActiveShell != nil && c.shellHooks.ActiveShell() == "studio" && c.shellHooks.OpenStudio != nil {
				c.hidePanel(false)
				c.shellHooks.OpenStudio()
				return
			}
			if c.window == nil {
				return
			}
			if time.Since(c.lastAutoHideAt) < 220*time.Millisecond {
				return
			}
			if c.window.Hidden() {
				if c.shellHooks.OnShowDash != nil {
					c.shellHooks.OnShowDash()
				}
				c.ShowPanel(false)
			} else {
				c.hidePanel(false)
			}
		},
		Menu: func() []vapp.MenuItem {
			mode := c.state.Config.ThemeMode
			activeShell := "dashboard"
			if c.shellHooks.ActiveShell != nil && c.shellHooks.ActiveShell() != "" {
				activeShell = c.shellHooks.ActiveShell()
			}
			items := []vapp.MenuItem{}
			if c.shellHooks.OpenStudio != nil {
				items = append(items, vapp.MenuItem{
					ID:      "open_studio",
					Title:   "Studio 工作台",
					Checked: activeShell == "studio",
					OnSelect: func() {
						c.hidePanel(false)
						c.shellHooks.OpenStudio()
					},
				})
			}
			items = append(items,
				vapp.MenuItem{
					ID:      "open_dash",
					Title:   "极简仪表盘",
					Checked: activeShell != "studio",
					OnSelect: func() {
						if c.shellHooks.OnShowDash != nil {
							c.shellHooks.OnShowDash()
						}
						c.ShowPanel(false)
					},
				},
				vapp.MenuItem{Separator: true},
				vapp.MenuItem{
					ID:    "theme",
					Title: "外观主题",
					Submenu: []vapp.MenuItem{
						{
							ID:       "theme_sys",
							Title:    "跟随系统",
							Checked:  mode == config.ThemeModeSystem,
							OnSelect: func() { c.setThemeAsync(config.ThemeModeSystem) },
						},
						{
							ID:       "theme_light",
							Title:    "浅色模式",
							Checked:  mode == config.ThemeModeLight,
							OnSelect: func() { c.setThemeAsync(config.ThemeModeLight) },
						},
						{
							ID:       "theme_dark",
							Title:    "深色模式",
							Checked:  mode == config.ThemeModeDark,
							OnSelect: func() { c.setThemeAsync(config.ThemeModeDark) },
						},
					},
				},
				vapp.MenuItem{
					ID:       "reset_pos",
					Title:    "重置仪表盘位置",
					OnSelect: func() { c.ShowPanel(true) },
				},
				vapp.MenuItem{Separator: true},
				vapp.MenuItem{
					ID:    "quit",
					Title: "退出 EmberMesh",
					OnSelect: func() {
						if c.shellHooks.OnQuit != nil {
							c.shellHooks.OnQuit()
							return
						}
						c.Quit()
					},
				},
			)
			return items
		},
	})
	if err != nil {
		log.Printf("embermesh: system tray unavailable: %v", err)
		return
	}
	c.tray = item
	if runtime.GOOS == "darwin" {
		item.SetTitle(" EmberMesh")
	}
}

func decodeTrayStatusIcon(pngBytes []byte, template bool) vapp.StatusIcon {
	if len(pngBytes) > 0 {
		if winIcon, err := iconpng.DecodeFit(pngBytes, 64); err == nil && winIcon.Size > 0 {
			return vapp.StatusIcon{
				Size:     winIcon.Size,
				RGBA:     winIcon.RGBA,
				Template: template,
			}
		}
	}
	// Fallback 16x16 solid ember dot icon if PNG decode ever fails.
	const sz = 16
	rgba := make([]byte, sz*sz*4)
	for i := 0; i+3 < len(rgba); i += 4 {
		rgba[i], rgba[i+1], rgba[i+2], rgba[i+3] = 255, 122, 24, 255
	}
	return vapp.StatusIcon{Size: sz, RGBA: rgba, Template: template}
}

func (c *Controller) applyTrayUpdateOnUI(label, tooltip string, iconBytes []byte) {
	if c.tray == nil {
		return
	}
	if runtime.GOOS == "darwin" {
		c.tray.SetTitle(label)
	} else if len(iconBytes) > 0 {
		_ = c.tray.SetIcon(decodeTrayStatusIcon(iconBytes, false))
	}
	if tooltip != "" {
		c.tray.SetTooltip(tooltip)
	}
}

// ShowPanel reveals and focuses the window, positioning near the tray on first open or explicit reset.
func (c *Controller) ShowPanel(resetPos bool) {
	if c.window == nil {
		return
	}
	c.posMu.Lock()
	needPos := resetPos || !c.initialPositioned
	if needPos {
		c.initialPositioned = true
	}
	c.posMu.Unlock()

	w, h := FullWindowWidth, FullWindowHeight
	if c.state.MiniMode {
		w, h = MiniWindowWidth, MiniWindowHeight
	}
	if needPos {
		if x, y, ok := computeTrayPopoverPosition(w, h, WindowTitle); ok {
			_ = c.window.SetPosition(x, y)
		}
	}
	c.window.Show()
	applyPlatformAccessoryPolicy(WindowTitle)
	focusPlatformWindow(WindowTitle)
	c.wake.Invalidate()
}

func (c *Controller) hidePanel(fromAutoDeactivate bool) {
	if c.window == nil {
		return
	}
	if fromAutoDeactivate {
		c.lastAutoHideAt = time.Now()
	}
	c.window.Hide()
}

func (c *Controller) applyWindowMiniMode(mini bool) {
	// Sync local MiniMode before resizing so the synchronous WM_SIZE/OnResize repaint draws
	// the full-bleed pal.BgCanvas target layout in the first resized swap-chain frame,
	// without mutating the shared read-only *emapp.MeshSnapshot.
	c.state.MiniMode = mini
	if c.window == nil {
		c.wake.Invalidate()
		return
	}
	if mini {
		_ = c.window.SetSize(MiniWindowWidth, MiniWindowHeight)
		c.wake.Invalidate()
		return
	}
	_ = c.window.SetSize(FullWindowWidth, FullWindowHeight)
	if frame, ok := c.window.Frame(); ok {
		clampedX, clampedY := clampWindowToWorkArea(
			int(math.Round(float64(frame.X))),
			int(math.Round(float64(frame.Y))),
			FullWindowWidth,
			FullWindowHeight,
			WindowTitle,
		)
		if clampedX != int(math.Round(float64(frame.X))) || clampedY != int(math.Round(float64(frame.Y))) {
			_ = c.window.SetPosition(clampedX, clampedY)
		}
	}
	c.wake.Invalidate()
}

// handleWindowPointer enables smooth native window dragging from empty areas of the top header or Mini HUD.
func (c *Controller) handleWindowPointer(ev gfx.PointerEvent) gfx.EventResult {
	mini := c.state.MiniMode
	inDragZone := mini || ev.Y <= 42

	switch ev.Kind {
	case gfx.PointerDown:
		if ev.Button == gfx.PointerButtonPrimary && ev.Target.IsZero() && inDragZone {
			c.dragPending = true
			c.dragActive = false
			c.dragStartLocal = gfx.Point{X: ev.X, Y: ev.Y}
			c.dragStartScreen = gfx.Point{X: ev.ScreenX, Y: ev.ScreenY}
			if c.window != nil {
				if frame, ok := c.window.Frame(); ok {
					c.dragStartWin = gfx.Point{X: frame.X, Y: frame.Y}
				}
			}
		} else {
			c.dragPending = false
			c.dragActive = false
		}
	case gfx.PointerMove:
		if c.dragPending {
			dx := ev.X - c.dragStartLocal.X
			dy := ev.Y - c.dragStartLocal.Y
			if dx*dx+dy*dy >= 9 {
				c.dragPending = false
				if startPlatformWindowDrag(WindowTitle) {
					return gfx.EventResult{Handled: true}
				}
				c.dragActive = true
			}
		}
		if c.dragActive && c.window != nil {
			nx := int(math.Round(float64(c.dragStartWin.X + (ev.ScreenX - c.dragStartScreen.X))))
			ny := int(math.Round(float64(c.dragStartWin.Y + (ev.ScreenY - c.dragStartScreen.Y))))
			_ = c.window.SetPosition(nx, ny)
			return gfx.EventResult{Handled: true}
		}
	case gfx.PointerUp, gfx.PointerExit:
		c.dragPending = false
		c.dragActive = false
	}
	return gfx.EventResult{}
}

// Quit gracefully shuts down the embedded gateway/CPA/tsnet services and exits the Viva loop.
func (c *Controller) Quit() {
	c.QuitWithCleanup(nil)
}

// QuitWithCleanup stops dashboard UI timers, removes the tray icon on the UI thread,
// then runs beforeShutdown and AppService.Shutdown off the UI thread before quitting Viva.
func (c *Controller) QuitWithCleanup(beforeShutdown func()) {
	c.stopAccountsOAuthPoll()
	c.stopPolicyTunerTimer()
	c.stopAllTimers()
	c.failoverTimerStop = nil
	if c.tray != nil {
		c.tray.Remove()
	}
	c.hidePanel(false)
	appRef := c.vivaApp
	winRef := c.window
	closeStudio := c.shellHooks.CloseStudioWindow
	go func() {
		if beforeShutdown != nil {
			beforeShutdown()
		}
		_ = c.svc.Shutdown()
		finishUI := func() {
			if winRef != nil {
				winRef.Close()
			}
			if closeStudio != nil {
				closeStudio()
			}
			if appRef != nil {
				appRef.Quit()
			}
		}
		c.deliveryMu.Lock()
		hasDelivery := c.activeDelivery != nil || c.customPostUI != nil
		c.deliveryMu.Unlock()
		if hasDelivery {
			c.postUI(finishUI)
		} else {
			finishUI()
		}
	}()
}

func (c *Controller) postUI(fn func()) {
	if c.customPostUI != nil {
		c.customPostUI(fn)
		return
	}
	c.deliveryMu.Lock()
	d := c.activeDelivery
	c.deliveryMu.Unlock()
	if d == nil {
		return
	}
	d.Post(func() {
		fn()
		c.wake.Invalidate()
	})
}

func (c *Controller) postLatestSnapshot(fn func()) {
	if c.customPostUI != nil {
		c.customPostUI(fn)
		return
	}
	c.deliveryMu.Lock()
	d, slot := c.activeDelivery, c.snapSlot
	c.deliveryMu.Unlock()
	if d != nil && slot != nil {
		d.PostLatest(slot, func() {
			fn()
			c.wake.Invalidate()
		})
		return
	}
	c.postUI(fn)
}

func (c *Controller) postLatestTray(fn func()) {
	c.deliveryMu.Lock()
	d, slot := c.activeDelivery, c.traySlot
	c.deliveryMu.Unlock()
	if d != nil && slot != nil {
		d.PostLatest(slot, fn)
	}
}

func (c *Controller) postAfter(d time.Duration, fn func()) func() {
	if fn == nil {
		return func() {}
	}

	var (
		id      uint64
		gen     uint64
		rawStop func()
		stopped bool
	)

	c.timersMu.Lock()
	c.timerNextID++
	id = c.timerNextID
	gen = c.timerGen
	if c.timers == nil {
		c.timers = make(map[uint64]func())
	}
	c.timers[id] = func() {}
	c.timersMu.Unlock()

	cancel := func() {
		c.timersMu.Lock()
		if stopped {
			c.timersMu.Unlock()
			return
		}
		stopped = true
		stopFn := rawStop
		delete(c.timers, id)
		c.timersMu.Unlock()
		if stopFn != nil {
			stopFn()
		}
	}

	shouldRun := func() bool {
		c.timersMu.Lock()
		defer c.timersMu.Unlock()
		if stopped || c.timerGen != gen {
			delete(c.timers, id)
			return false
		}
		stopped = true
		delete(c.timers, id)
		return true
	}

	var createdStop func()
	if c.vivaApp != nil {
		createdStop = c.vivaApp.PostAfter(d, func() {
			if !shouldRun() {
				return
			}
			fn()
		})
	} else {
		t := time.AfterFunc(d, func() {
			c.timersMu.Lock()
			cancelled := stopped || c.timerGen != gen
			if cancelled {
				delete(c.timers, id)
			}
			c.timersMu.Unlock()
			if cancelled {
				return
			}
			c.postUI(func() {
				if !shouldRun() {
					return
				}
				fn()
			})
		})
		createdStop = func() { t.Stop() }
	}

	c.timersMu.Lock()
	if stopped || c.timerGen != gen {
		delete(c.timers, id)
		c.timersMu.Unlock()
		if createdStop != nil {
			createdStop()
		}
		return func() {}
	}
	rawStop = createdStop
	c.timers[id] = cancel
	c.timersMu.Unlock()

	return cancel
}

func (c *Controller) stopAllTimers() {
	c.timersMu.Lock()
	c.timerGen++
	stops := make([]func(), 0, len(c.timers))
	for id, stop := range c.timers {
		if stop != nil {
			stops = append(stops, stop)
		}
		delete(c.timers, id)
	}
	c.timersMu.Unlock()

	for _, stop := range stops {
		stop()
	}
}

func (c *Controller) activeTimerCount() int {
	c.timersMu.Lock()
	defer c.timersMu.Unlock()
	return len(c.timers)
}

func (c *Controller) setThemeAsync(mode config.ThemeMode) {
	c.state.Config.ThemeMode = mode
	if c.onExternalThemeChange != nil {
		c.onExternalThemeChange(mode)
	} else {
		c.recomputeTheme()
		c.wake.Invalidate()
	}
	go func() {
		if err := c.svc.SetThemeMode(string(mode)); err != nil {
			c.postUI(func() {
				c.state.ErrorToast = err.Error()
				c.wake.Invalidate()
			})
		}
	}()
}

func (c *Controller) cycleThemeAsync() {
	cur := c.state.Config.ThemeMode
	var next config.ThemeMode
	switch cur {
	case config.ThemeModeSystem:
		next = config.ThemeModeLight
	case config.ThemeModeLight:
		next = config.ThemeModeDark
	default:
		next = config.ThemeModeSystem
	}
	c.setThemeAsync(next)
}

// renderRoot dispatches to Mini HUD, secondary drawers, or main dashboard + compliance modal.
func (c *Controller) renderRoot() {
	pal := c.palette
	if c.state.MiniMode {
		c.renderMiniHUD(pal)
		return
	}

	ui.Stack().Fill().Background(pal.BgCanvas).Border(1, pal.BorderCard).Children(func() {
		switch c.state.Drawer {
		case DrawerAccounts:
			c.renderAccountsView(pal)
		case DrawerAgents:
			c.renderAgentsView(pal)
		case DrawerNetwork:
			c.renderNetworkView(pal)
		default:
			c.renderDashboardView(pal)
		}

		if c.state.PendingConfirm != nil {
			c.renderComplianceModal(pal)
		}
	})
}
