package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/iconpng"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/gateway"
	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/ui/assets"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

const (
	StudioWindowTitle = "EmberMesh Studio"
	StudioDefaultW    = 1280
	StudioDefaultH    = 800
	StudioMinW        = 960
	StudioMinH        = 640
	StudioTitlebarH   = 42
	StudioAgentRailW  = 52
	DefaultSidebarPos = 244
	DefaultDiffWidth  = 396
	DefaultTermHeight = 172

	defaultDiffSplitPos   = 634
	defaultTermSplitPos   = 575
	diffSplitRefTotalW    = defaultDiffSplitPos + DefaultDiffWidth
	termSplitRefTotalH    = defaultTermSplitPos + DefaultTermHeight
	minCenterPaneWidth    = 360
	minDiffPaneWidth      = 280
	minChatPaneHeight     = 240
	minTerminalPaneHeight = 140
)

// StudioController drives the native Viva GPU EmberMesh Studio workbench window.
type StudioController struct {
	br    bridge.Bridge
	st    *store.Store
	hooks StudioHooks

	vivaApp        *vapp.Application
	window         *vapp.Window
	wake           vapp.Invalidator
	delivery       vapp.Delivery
	deliveryMu     sync.Mutex
	activeDelivery *vapp.Delivery

	snapSlot   *vapp.Latest
	streamSlot *vapp.Latest

	theme        gfx.Theme
	palette      emui.EmberPalette
	studio       StudioPalette
	settingsHost *emui.SettingsHost

	sidebarSplit ui.SplitterState
	diffSplit    ui.SplitterState
	termSplit    ui.SplitterState
	composerID   gfx.ID

	state StudioState

	unsubBridge    func()
	stopThemeWatch func()
	pendingAllow   func()
	oauthMu        sync.Mutex
	oauthStop      context.CancelFunc
	closeMu        sync.Mutex
	closed         bool
}

// NewStudioController constructs a StudioController wired to the given bridge and local store.
func NewStudioController(br bridge.Bridge, st *store.Store, hooks StudioHooks) *StudioController {
	cfg := config.Default()
	var snap *emapp.MeshSnapshot
	if br != nil {
		cfg = br.GetConfig()
		snap, _ = br.GetMeshSnapshot()
	}

	prefs := store.StudioPreferences{
		ActiveAgentKind: "claude",
		SidebarWidth:    DefaultSidebarPos,
		DiffWidth:       DefaultDiffWidth,
		TerminalHeight:  DefaultTermHeight,
		DiffOpen:        true,
	}
	var projects []store.Project
	var threads []store.ThreadMeta
	var customAgents []store.CustomAgentConfig
	if st != nil {
		prefs = st.Preferences()
		projects = st.ListProjects()
		threads = st.ListThreads("")
		customAgents = st.ListCustomAgents()
	}
	var enabledKinds []string
	railInit := prefs.AgentRailInitialized
	if railInit {
		enabledKinds = normalizeEnabledAgentKinds(prefs.EnabledAgentKinds, customAgents)
	} else if len(threads) > 0 || len(customAgents) > 0 {
		// Smooth auto-migration for existing users upgrading with historical threads or custom ACP agents.
		seen := make(map[string]bool)
		for _, th := range threads {
			if k := strings.TrimSpace(th.AgentKind); k != "" {
				seen[k] = true
			}
		}
		for _, ag := range customAgents {
			if id := strings.TrimSpace(ag.ID); id != "" {
				seen["acp:"+id] = true
			}
		}
		migrated := make([]string, 0, len(seen))
		for k := range seen {
			migrated = append(migrated, k)
		}
		enabledKinds = normalizeEnabledAgentKinds(migrated, customAgents)
		railInit = true
		if st != nil {
			migratedKinds := append([]string(nil), enabledKinds...)
			_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
				p.AgentRailInitialized = true
				p.EnabledAgentKinds = migratedKinds
			})
		}
	}

	accentColors := make(map[string]string)
	for k, raw := range prefs.AgentAccentColors {
		if parsed, ok := ParseHexColor(raw); ok {
			accentColors[k] = FormatHexColor(parsed)
		}
	}

	activeAgentKind := prefs.ActiveAgentKind
	if len(enabledKinds) == 0 {
		activeAgentKind = ""
	} else {
		found := false
		for _, k := range enabledKinds {
			if k == activeAgentKind {
				found = true
				break
			}
		}
		if !found {
			activeAgentKind = enabledKinds[0]
		}
	}

	c := &StudioController{
		br:    br,
		st:    st,
		hooks: hooks,
		sidebarSplit: ui.SplitterState{
			Pos: maxFloat32(prefs.SidebarWidth, 210),
		},
		diffSplit: ui.SplitterState{
			Pos: diffSplitPosFromWidth(prefs.DiffWidth),
		},
		termSplit: ui.SplitterState{
			Pos: termSplitPosFromHeight(prefs.TerminalHeight),
		},
		state: StudioState{
			Snapshot:              snap,
			Config:                cfg,
			ActiveAgentKind:       activeAgentKind,
			ActiveThreadID:        prefs.ActiveThreadID,
			AgentRailInitialized:  railInit,
			EnabledAgentKinds:     enabledKinds,
			AgentAccentColors:     accentColors,
			Projects:              projects,
			Threads:               threads,
			CustomAgents:          customAgents,
			CollapsedProjects:     make(map[string]bool),
			CollapsedComputeNodes: make(map[string]bool),
			RunningThreads:        make(map[string]bool),
			InterruptingThreads:   make(map[string]bool),
			UnreadThreads:         make(map[string]bool),
			LoadedThreads:         make(map[string]bool),
			MessagesByThread:      make(map[string][]*ChatMessage),
			SidebarOpen:           true,
			DiffOpen:              prefs.DiffOpen,
			TerminalOpen:          prefs.TerminalOpen,
			NewProjBranch:         "main",
			NewAgentProviderHint:  "gemini",
			Draft: DraftChatState{
				WorkspaceMode:   store.WorkspaceModeWorktree,
				RouteScope:      "failover",
				TargetNodeID:    "self",
				FailoverEnabled: true,
				PermissionMode:  "accept_edits",
			},
		},
	}

	c.activeDelivery = &c.delivery
	c.snapSlot = c.delivery.NewLatest()
	c.streamSlot = c.delivery.NewLatest()

	// Ensure ActiveThreadID exists and belongs to an enabled Agent; otherwise open Direct New Chat Draft.
	if len(enabledKinds) == 0 {
		c.state.ActiveThreadID = ""
	} else if c.state.ActiveThreadID != "" {
		th := c.state.activeThread()
		if th == nil || (th.AgentKind != "" && !c.state.isAgentEnabled(th.AgentKind)) {
			c.state.ActiveThreadID = ""
		} else {
			if th.AgentKind != "" {
				c.state.ActiveAgentKind = th.AgentKind
			}
			c.ensureThreadMessagesLoaded(th.ID)
		}
	}

	// Default draft project & model.
	c.initDraftDefaults()
	c.recomputeTheme()

	if br != nil {
		c.settingsHost = emui.NewSettingsHost(br, c.postUI, func(tm config.ThemeMode) {
			c.state.Config.ThemeMode = tm
			c.recomputeTheme()
			c.wake.Invalidate()
		})
		if snap != nil {
			c.settingsHost.ApplySnapshot(snap)
		}
		c.unsubBridge = br.Subscribe(bridge.EventCallbacks{
			OnSnapshot: func(s *emapp.MeshSnapshot) {
				if s == nil {
					return
				}
				c.postLatestSnapshot(func() {
					c.ApplySnapshotOnUI(s)
				})
			},
			OnFailover: func(ev quota.FailoverEvent) {
				cp := ev
				c.postUI(func() {
					c.state.FailoverToast = &cp
				})
			},
			OnLoginURL: func(url string) {
				if url == "" {
					return
				}
				c.postUI(func() {
					if c.settingsHost != nil {
						c.settingsHost.ApplyLoginURL(url)
					}
				})
			},
		})
	}

	return c
}

func (c *StudioController) initDraftDefaults() {
	ag := c.state.activeAgent()
	fams := GroupModelsByEffort(c.state.activeNodeModelsForProvider(ag.ProviderKey), ag.ProviderKey)
	if c.state.Draft.Model == "" {
		if len(fams) > 0 {
			c.state.Draft.Model = fams[0].DefaultModel
			c.state.Draft.Effort = fams[0].DefaultEffort
		} else if defModels := DefaultModelsForProvider(ag.ProviderKey); len(defModels) > 0 {
			c.state.Draft.Model = defModels[0]
		}
	} else if c.state.Draft.Effort == "" && len(fams) > 0 {
		_, eff, _, _ := ResolveModelAndEffort(fams, c.state.Draft.Model, "")
		c.state.Draft.Effort = eff
	}
	if c.state.Draft.ProjectID == "" && len(c.state.Projects) > 0 {
		c.selectDraftProject(c.state.Projects[0].ID)
	}
}

func (c *StudioController) selectDraftProject(projectID string) {
	c.state.Draft.ProjectID = projectID
	proj, ok := c.state.projectByID(projectID)
	if !ok {
		c.state.Draft.AvailableBranches = nil
		c.state.Draft.BaseBranch = ""
		return
	}
	branches := c.listProjectBranches(proj)
	c.state.Draft.AvailableBranches = branches
	if len(branches) > 0 {
		c.state.Draft.BaseBranch = branches[0]
	} else if proj.DefaultBranch != "" {
		c.state.Draft.BaseBranch = proj.DefaultBranch
	} else {
		c.state.Draft.BaseBranch = "main"
	}
	if !proj.IsGitRepo || !proj.HasCommits {
		c.state.Draft.WorkspaceMode = store.WorkspaceModeDirect
	} else if c.state.Draft.WorkspaceMode == "" {
		c.state.Draft.WorkspaceMode = store.WorkspaceModeWorktree
	}
}

func (c *StudioController) listProjectBranches(proj store.Project) []string {
	if c.hooks.ListBranches != nil {
		if b := c.hooks.ListBranches(proj.Path); len(b) > 0 {
			return b
		}
	}
	if proj.DefaultBranch != "" {
		return []string{proj.DefaultBranch}
	}
	if proj.IsGitRepo {
		return []string{"main"}
	}
	return nil
}

// PageConfig returns the Viva ui.PageConfig used by both desktop runtime and headless tests.
func (c *StudioController) PageConfig() ui.PageConfig {
	return ui.PageConfig{
		View:        c.renderRoot,
		Theme:       &c.theme,
		Invalidator: &c.wake,
	}
}

// AttachWindowSync wires the controller's Invalidator, Delivery, file drop, and global keyboard shortcuts onto cfg.
func (c *StudioController) AttachWindowSync(cfg vapp.Config) vapp.Config {
	cfg.Invalidator = &c.wake
	cfg.Delivery = &c.delivery
	cfg.OnKey = c.handleGlobalKey
	cfg.OnShortcut = c.handleGlobalShortcut
	cfg.OnScroll = c.handleGlobalScroll
	cfg.OnFileDrop = c.handleFileDrop
	return cfg
}

// ConfigurePage binds page onto cfg via desktop.Configure and wraps TextInput so the
// Studio composer submits on plain Enter while preserving Shift+Enter line breaks and IME composition.
func (c *StudioController) ConfigurePage(page *ui.Page, cfg vapp.Config) vapp.Config {
	configured := desktop.Configure(page, cfg)
	baseTI := configured.TextInput
	configured.TextInput = func(ctx vapp.TextInputContext) *vapp.TextInput {
		if baseTI == nil {
			return nil
		}
		ti := baseTI(ctx)
		if ti == nil || ti.Editor == nil || c.composerID.IsZero() || ctx.ID != c.composerID {
			return ti
		}
		ed := ti.Editor
		wrapped := *ti
		wrapped.Editor = nil
		wrapped.State = vapp.TextStateOf(ed)
		wrapped.OnEvent = func(ev vapp.TextEvent) (vapp.TextState, error) {
			if ev.Kind == vapp.TextPasteNoText && !c.hasBlockingModal() {
				if c.tryPasteClipboardAttachments() {
					st := vapp.TextStateOf(ed)
					st.Redraw = true
					return st, nil
				}
				return vapp.TextStateOf(ed), nil
			}
			if ev.Kind == vapp.TextPaste && !c.hasBlockingModal() {
				if paths, err := vapp.ClipboardFiles(); err == nil && len(paths) > 0 {
					c.addComposerAttachments(paths)
					st := vapp.TextStateOf(ed)
					st.Redraw = true
					return st, nil
				}
			}
			if ev.Kind == vapp.TextCommandEvent && ev.Command == vapp.TextInsertNewline && ev.CompositionPhase == 0 {
				if _, composing := ed.Composition(); !composing && !ed.TentativeCompositionActive() {
					th := c.state.activeThread()
					if (th != nil && c.state.RunningThreads[th.ID]) || (strings.TrimSpace(ed.String()) == "" && len(c.state.ComposerAttachments) == 0) {
						return vapp.TextStateOf(ed), nil
					}
					c.state.ComposerText = ed.String()
					ed.SetSelection(text.Range{Start: 0, End: ed.RuneCount()})
					ed.Insert("")
					c.sendComposerMessage()
					st := vapp.TextStateOf(ed)
					st.Redraw = true
					return st, nil
				}
			}
			ev.Apply(ed)
			c.state.ComposerText = ed.String()
			return vapp.TextStateOf(ed), nil
		}
		return &wrapped
	}
	return configured
}

// PostUI schedules fn on the Viva UI thread and triggers a repaint.
func (c *StudioController) PostUI(fn func()) {
	c.postUI(fn)
}

func (c *StudioController) bindAppDelivery(d *vapp.Delivery) {
	if d == nil {
		return
	}
	c.deliveryMu.Lock()
	defer c.deliveryMu.Unlock()
	if c.snapSlot != nil {
		c.snapSlot.Release()
	}
	if c.streamSlot != nil {
		c.streamSlot.Release()
	}
	c.activeDelivery = d
	c.snapSlot = d.NewLatest()
	c.streamSlot = d.NewLatest()
}

// PostLatestStream coalesces high-frequency streaming updates (text_delta / Diff / PTY) to at most once per frame.
func (c *StudioController) PostLatestStream(fn func()) {
	c.deliveryMu.Lock()
	d, slot := c.activeDelivery, c.streamSlot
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

func (c *StudioController) postUI(fn func()) {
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

func (c *StudioController) postLatestSnapshot(fn func()) {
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

func (c *StudioController) recomputeTheme() {
	mode := c.state.Config.ThemeMode
	vapp.SetNativeAppearance(emui.NativeAppearanceFor(mode))
	isDark := emui.ResolveIsDark(mode, vapp.SystemAppearance())
	c.theme, c.palette = emui.BuildTheme(isDark)
	c.studio = BuildStudioPalette(c.palette)
	tuneVivaThemeForStudio(&c.theme, c.studio)
}

// ApplySnapshotOnUI applies a new MeshSnapshot on the Viva UI thread.
func (c *StudioController) ApplySnapshotOnUI(snap *emapp.MeshSnapshot) {
	if snap == nil {
		return
	}
	prevErr := ""
	if c.state.Snapshot != nil {
		prevErr = c.state.Snapshot.RuntimeError
	}
	c.state.Snapshot = snap
	if snap.RuntimeError != "" && snap.RuntimeError != prevErr {
		c.state.ToastText = "内嵌代理引擎异常退出：" + snap.RuntimeError
		c.state.ToastOK = false
	}
	prevTheme := c.state.Config.ThemeMode
	if c.br != nil {
		c.state.Config = c.br.GetConfig()
	}
	if snap.ThemeMode != "" {
		c.state.Config.ThemeMode = config.ThemeMode(snap.ThemeMode)
	}
	if c.state.Config.ThemeMode != prevTheme {
		c.recomputeTheme()
	}
	if c.settingsHost != nil {
		c.settingsHost.ApplySnapshot(snap)
	}
	c.wake.Invalidate()
}

// ApplyErrorToast posts a non-OK error toast onto the Studio UI thread.
func (c *StudioController) ApplyErrorToast(msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	c.postUI(func() {
		c.state.ToastText = msg
		c.state.ToastOK = false
	})
}

// ActiveThreadMeta returns a copy of the currently active thread metadata, if any.
func (c *StudioController) ActiveThreadMeta() *store.ThreadMeta {
	th := c.state.activeThread()
	if th == nil {
		return nil
	}
	cp := *th
	return &cp
}

// State returns a pointer to the current UI state (for StudioService / headless tests on the UI thread).
func (c *StudioController) State() *StudioState {
	return &c.state
}

// RefreshStoreData reloads projects, threads, and custom agents from store on the UI thread.
func (c *StudioController) RefreshStoreData() {
	if c.st == nil {
		return
	}
	c.state.Projects = c.st.ListProjects()
	c.state.Threads = c.st.ListThreads("")
	c.state.CustomAgents = c.st.ListCustomAgents()
	c.wake.Invalidate()
}

// AttachApplication opens the native Studio window (WindowCustomTitlebar) inside the
// shared single-process Viva Application. Closing the Studio window hides it to the system
// tray without shutting down the shared gateway or interrupting active peer streams.
func (c *StudioController) AttachApplication(application *vapp.Application, showOnStart bool) error {
	winIcon, _ := iconpng.Decode(assets.AppIconPNG)
	c.vivaApp = application
	// Multi-window Viva apps must dispatch updates via Application.Delivery() rather than
	// per-window Config.Delivery, which stalls if the window is hidden before WM_PAINT drains.
	c.bindAppDelivery(application.Delivery())
	emui.InstallEmbeddedFonts()
	c.recomputeTheme()

	winCfg := c.AttachWindowSync(vapp.Config{
		Title:                 StudioWindowTitle,
		Class:                 "embermesh-studio",
		Icon:                  winIcon,
		Width:                 StudioDefaultW,
		Height:                StudioDefaultH,
		MinWidth:              StudioMinW,
		MinHeight:             StudioMinH,
		WindowMode:            vapp.WindowCustomTitlebar,
		TitlebarHeight:        StudioTitlebarH,
		D3D11LowMemoryUploads: true,
		ClearColor: vapp.Color{
			Red:   float64(c.palette.BgCanvas.Red),
			Green: float64(c.palette.BgCanvas.Green),
			Blue:  float64(c.palette.BgCanvas.Blue),
			Alpha: 1,
		},
		WindowControls: func() vapp.WindowControlsStyle {
			return vapp.WindowControlsStyle{
				Foreground:      c.palette.TextMuted,
				Hover:           c.palette.SurfaceHover,
				Pressed:         c.palette.SurfaceActive,
				Close:           c.palette.RoseBar,
				CloseForeground: c.palette.PrimaryBtnFg,
			}
		},
		WindowBorderColor: func() vapp.Color {
			b := c.palette.BorderCard
			return vapp.Color{Red: float64(b.Red), Green: float64(b.Green), Blue: float64(b.Blue), Alpha: float64(b.Alpha)}
		},
		OnCloseRequest: func(_ func()) {
			c.persistLayoutPrefs()
			if c.window != nil {
				c.window.Hide()
			}
		},
		OnClosed: func() {
			c.Close()
		},
	})
	winCfg.Delivery = nil

	pageCfg := c.PageConfig()
	if pageCfg.Appearance == nil {
		pageCfg.Appearance = vapp.SystemAppearance
	}
	page := ui.NewPage(pageCfg)
	win, err := application.OpenWindow(c.ConfigurePage(page, winCfg), new(gfx.Canvas))
	if err != nil {
		page.Close()
		return err
	}
	c.window = win
	if !showOnStart {
		win.Hide()
	}
	c.stopThemeWatch = vapp.WatchSystemAppearance(func() {
		c.recomputeTheme()
		c.wake.Invalidate()
	})
	return nil
}

// ShowWindow reveals and focuses the Studio window from the tray or dashboard shell.
func (c *StudioController) ShowWindow() {
	c.postUI(func() {
		if c.window != nil {
			c.window.Show()
			emui.FocusPlatformWindow(StudioWindowTitle)
		}
	})
}

// HideWindow hides the Studio window cleanly back to the system tray.
func (c *StudioController) HideWindow() {
	c.postUI(func() {
		c.persistLayoutPrefs()
		if c.window != nil {
			c.window.Hide()
		}
	})
}

// CloseWindow force-closes the native Studio window (bypassing OnCloseRequest) during full app exit.
func (c *StudioController) CloseWindow() {
	if c.window != nil {
		c.window.Close()
	}
}

// RequestQuit prompts for confirmation if external peers currently hold active borrowed
// streams; otherwise invokes doQuit immediately to shut down the unified process.
func (c *StudioController) RequestQuit(doQuit func()) {
	c.postUI(func() {
		if c.br != nil && c.br.HasActiveBorrowedStreams() {
			c.pendingAllow = doQuit
			c.state.ShowCloseConfirm = true
			if c.window != nil {
				c.window.Show()
				emui.FocusPlatformWindow(StudioWindowTitle)
			}
			return
		}
		c.persistLayoutPrefs()
		if c.window != nil {
			c.window.Hide()
		}
		if doQuit != nil {
			doQuit()
		}
	})
}

func (c *StudioController) persistLayoutPrefs() {
	if c.st == nil {
		return
	}
	enabledCopy := append([]string(nil), c.state.EnabledAgentKinds...)
	var colorsCopy map[string]string
	if len(c.state.AgentAccentColors) > 0 {
		colorsCopy = make(map[string]string, len(c.state.AgentAccentColors))
		for k, v := range c.state.AgentAccentColors {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				colorsCopy[k] = v
			}
		}
	}
	_ = c.st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveAgentKind = c.state.ActiveAgentKind
		p.ActiveThreadID = c.state.ActiveThreadID
		p.SidebarWidth = c.sidebarSplit.Pos
		p.DiffWidth = diffWidthFromSplitPos(c.diffSplit.Pos)
		p.TerminalHeight = termHeightFromSplitPos(c.termSplit.Pos)
		p.DiffOpen = c.state.DiffOpen
		p.TerminalOpen = c.state.TerminalOpen
		p.AgentRailInitialized = c.state.AgentRailInitialized
		p.EnabledAgentKinds = enabledCopy
		p.AgentAccentColors = colorsCopy
	})
}

// Close releases subscriptions, settings OAuth pollers, and closes the underlying bridge.
func (c *StudioController) Close() {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return
	}
	c.closed = true
	c.closeMu.Unlock()

	c.stopAgentManagerOAuthPoll()
	if c.stopThemeWatch != nil {
		c.stopThemeWatch()
		c.stopThemeWatch = nil
	}
	if c.unsubBridge != nil {
		c.unsubBridge()
		c.unsubBridge = nil
	}
	if c.settingsHost != nil {
		c.settingsHost.Stop()
	}
	if c.br != nil {
		_ = c.br.Close()
	}
}

func (c *StudioController) handleGlobalKey(ev gfx.KeyEvent) gfx.EventResult {
	if ev.Release {
		return gfx.EventResult{}
	}
	cmdOrCtrl := (ev.Modifiers & gfx.ModifierControl) != 0
	if runtime.GOOS == "darwin" {
		cmdOrCtrl = (ev.Modifiers & gfx.ModifierMeta) != 0
	}
	if cmdOrCtrl && (ev.Key == gfx.Key('b') || ev.Key == gfx.Key('B')) {
		c.state.SidebarOpen = !c.state.SidebarOpen
		c.wake.Invalidate()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if cmdOrCtrl && ev.Key == gfx.Key('`') {
		c.state.TerminalOpen = !c.state.TerminalOpen
		c.persistLayoutPrefs()
		c.wake.Invalidate()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if ev.Key == gfx.KeyEnter && c.state.RenamingThreadID != "" && !c.hasBlockingModal() {
		c.commitRenameThread(c.state.RenamingThreadID)
		c.wake.Invalidate()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if ev.Key == gfx.KeyEscape {
		if c.state.AgentMgr.ColorDlgOpen {
			if !c.state.AgentMgr.ColorDlgPicker.Open() {
				c.state.AgentMgr.ColorDlgOpen = false
				c.wake.Invalidate()
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			return gfx.EventResult{}
		}
		if c.state.ShowAddAgentDlg {
			c.closeAgentManagerModal()
			c.wake.Invalidate()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if c.state.ShowSettingsModal {
			c.closeSettingsModal()
			c.wake.Invalidate()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if c.state.ShowComputePopover || c.state.ShowPermissionPopover || c.state.ShowProjectMenu || c.state.ShowBranchMenu || c.state.ThreadMenuID != "" || c.state.ThreadMenuOpen || c.state.RenamingThreadID != "" {
			c.closeComputePopover()
			c.state.ShowPermissionPopover = false
			c.state.ShowProjectMenu = false
			c.state.ShowBranchMenu = false
			c.closeThreadMenu()
			c.state.RenamingThreadID = ""
			c.wake.Invalidate()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	return gfx.EventResult{}
}

func (c *StudioController) handleGlobalShortcut(ev gfx.KeyEvent) gfx.EventResult {
	if ev.Release || c.hasBlockingModal() {
		return gfx.EventResult{}
	}
	if (ev.Modifiers & (gfx.ModifierShift | gfx.ModifierAlt)) != 0 {
		return gfx.EventResult{}
	}
	if !ev.Target.IsZero() && (c.composerID.IsZero() || ev.Target != c.composerID) {
		return gfx.EventResult{}
	}
	cmdOrCtrl := (ev.Modifiers & gfx.ModifierControl) != 0
	if runtime.GOOS == "darwin" {
		cmdOrCtrl = (ev.Modifiers & gfx.ModifierMeta) != 0
	}
	if cmdOrCtrl && (ev.Key == gfx.Key('v') || ev.Key == gfx.Key('V')) {
		if c.tryPasteClipboardAttachments() {
			c.wake.Invalidate()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	return gfx.EventResult{}
}

func (c *StudioController) handleGlobalScroll(_ gfx.ScrollEvent) gfx.EventResult {
	return gfx.EventResult{}
}

// Actions shared across views:

func (c *StudioController) switchAgent(agentKind string) {
	if c.state.ActiveAgentKind == agentKind {
		return
	}
	// Preserve current thread's project context when switching Agent so users never need to re-select or re-create a project.
	if prev := c.state.activeThread(); prev != nil {
		c.selectDraftProject(prev.ProjectID)
	}
	c.state.ActiveAgentKind = agentKind
	c.state.ActiveThreadID = ""
	c.closeComputePopover()
	c.closeThreadMenu()
	c.state.RenamingThreadID = ""
	c.state.ShowPermissionPopover = false
	ag := c.state.activeAgent()
	if fams := GroupModelsByEffort(c.state.activeNodeModelsForProvider(ag.ProviderKey), ag.ProviderKey); len(fams) > 0 {
		c.state.Draft.Model = fams[0].DefaultModel
		c.state.Draft.Effort = fams[0].DefaultEffort
	} else if defModels := DefaultModelsForProvider(ag.ProviderKey); len(defModels) > 0 {
		c.state.Draft.Model = defModels[0]
		c.state.Draft.Effort = ""
	}
	c.persistLayoutPrefs()
	if c.hooks.OnThreadSelected != nil {
		c.hooks.OnThreadSelected(nil)
	}
}

func (c *StudioController) openNewDraftChat(projectID string) {
	if projectID != "" {
		c.selectDraftProject(projectID)
	} else if prev := c.state.activeThread(); prev != nil {
		c.selectDraftProject(prev.ProjectID)
	} else if c.state.Draft.ProjectID == "" && len(c.state.Projects) > 0 {
		c.selectDraftProject(c.state.Projects[0].ID)
	}
	c.state.ActiveThreadID = ""
	c.closeThreadMenu()
	c.state.RenamingThreadID = ""
	if c.hooks.OnThreadSelected != nil {
		c.hooks.OnThreadSelected(nil)
	}
}

func (c *StudioController) selectThread(threadID string) {
	c.state.ActiveThreadID = threadID
	delete(c.state.UnreadThreads, threadID)
	if th := c.state.activeThread(); th != nil && th.AgentKind != "" {
		c.state.ActiveAgentKind = th.AgentKind
	}
	c.ensureThreadMessagesLoaded(threadID)
	c.closeComputePopover()
	c.closeThreadMenu()
	c.state.RenamingThreadID = ""
	c.state.ShowPermissionPopover = false
	c.persistLayoutPrefs()
	if c.hooks.OnThreadSelected != nil {
		c.hooks.OnThreadSelected(c.state.activeThread())
	}
}

func (c *StudioController) ensureThreadMessagesLoaded(threadID string) {
	if threadID == "" || c.st == nil || c.state.LoadedThreads[threadID] {
		return
	}
	c.state.LoadedThreads[threadID] = true
	if len(c.state.MessagesByThread[threadID]) > 0 {
		return
	}
	evs, err := c.st.ReadEvents(threadID)
	if err != nil || len(evs) == 0 {
		return
	}
	if replayed := ReplayStoredEvents(evs); len(replayed) > 0 {
		c.state.MessagesByThread[threadID] = replayed
	}
}

func (c *StudioController) cycleThemeAsync() {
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
	c.state.Config.ThemeMode = next
	c.recomputeTheme()
	c.wake.Invalidate()
	if c.br != nil {
		go func() {
			if err := c.br.SetThemeMode(string(next)); err != nil {
				c.postUI(func() {
					c.state.ToastText = err.Error()
					c.state.ToastOK = false
				})
			}
		}()
	}
}

func (c *StudioController) closeComputePopover() {
	c.state.ShowComputePopover = false
	c.state.ComputeEffortSubOpen = false
	c.state.ComputeEffortNodeKey = ""
	c.state.ComputeEffortFamily = nil
}

func (c *StudioController) selectNodeAndFamily(node quota.PeerNode, fam ModelFamilyOption) {
	nodeKey := node.NodeID
	if node.IsSelf {
		nodeKey = "self"
	}
	if len(fam.Efforts) > 0 && c.state.ComputeEffortSubOpen && c.state.ComputeEffortFamily != nil &&
		c.state.ComputeEffortNodeKey == nodeKey && strings.EqualFold(c.state.ComputeEffortFamily.BaseID, fam.BaseID) {
		c.state.ComputeEffortSubOpen = false
		c.state.ComputeEffortNodeKey = ""
		c.state.ComputeEffortFamily = nil
		return
	}
	eff, concrete := fam.ResolveEffort(c.state.currentEffort())
	keepOpen := len(fam.Efforts) > 0
	if node.IsSelf || node.IsApproved {
		c.setPendingEffort(eff)
	}
	if !c.selectNodeAndModel(node, concrete, keepOpen) {
		return
	}
	if keepOpen {
		famCopy := fam
		c.state.ComputeEffortNodeKey = nodeKey
		c.state.ComputeEffortFamily = &famCopy
		c.state.ComputeEffortSubOpen = true
	} else {
		c.closeComputePopover()
	}
}

func (c *StudioController) setPendingEffort(effort string) {
	if th := c.state.activeThread(); th != nil {
		th.Effort = effort
	} else {
		c.state.Draft.Effort = effort
	}
}

func (c *StudioController) selectEffort(effort, concreteModel string) {
	c.closeComputePopover()
	eff := strings.TrimSpace(effort)
	if th := c.state.activeThread(); th != nil {
		prevModel := th.Model
		th.Effort = eff
		if concreteModel != "" {
			th.Model = concreteModel
		}
		thCopy := *th
		if c.st != nil {
			if saved, err := c.st.UpsertThread(thCopy); err == nil {
				*th = saved
				thCopy = saved
			}
		}
		if concreteModel != "" && concreteModel != prevModel && c.hooks.SwitchModel != nil {
			go func() { _ = c.hooks.SwitchModel(thCopy, concreteModel) }()
		}
		if thCopy.AgentKind == "claude" && thCopy.NativeSessionID != "" {
			c.state.ToastText = "已更新 Claude 思考强度（重连或新会话生效）"
			c.state.ToastOK = true
		}
		return
	}
	c.state.Draft.Effort = eff
	if concreteModel != "" {
		c.state.Draft.Model = concreteModel
	}
}

func (c *StudioController) selectNodeAndModel(node quota.PeerNode, model string, keepPopoverOpen bool) bool {
	scope := "failover"
	if th := c.state.activeThread(); th != nil {
		if th.RouteScope == "manual" {
			scope = "manual"
		}
	} else if !c.state.Draft.FailoverEnabled {
		scope = "manual"
	}

	// Enforce corporate confidentiality approval on first switch to an unapproved external node.
	if !node.IsSelf && !node.IsApproved {
		c.closeComputePopover()
		c.state.PendingCompliance = &ComplianceRequest{
			IsBatch:     false,
			SingleNode:  node,
			TargetModel: model,
			Scope:       scope,
		}
		return false
	}

	targetID := "self"
	if !node.IsSelf {
		targetID = node.NodeID
	}
	c.applyComputeSelection(scope, targetID, model)
	if !keepPopoverOpen {
		c.closeComputePopover()
	}
	return true
}

func (c *StudioController) selectSmartBurn() {
	scope, targetID, curModel := c.state.currentRoute()
	if targetID == "" {
		targetID = "self"
	}
	if scope == "smart_burn" {
		// Toggle back to pinned-node routing (failover or strict manual) without closing the popover.
		nextScope := "failover"
		if !c.state.Draft.FailoverEnabled {
			nextScope = "manual"
		}
		c.applyComputeSelection(nextScope, targetID, curModel)
		c.state.ToastText = fmt.Sprintf("已切回指定节点 (%s)", nextScope)
		c.state.ToastOK = true
		return
	}
	// Keep targetID memorized so toggling Smart Burn off restores the user's pinned node.
	c.applyComputeSelection("smart_burn", targetID, curModel)
	c.state.ToastText = "已切至临期优先调度（含跨机自动转移）"
	c.state.ToastOK = true
}

func (c *StudioController) toggleFailover(enabled bool) {
	scope, targetID, model := c.state.currentRoute()
	if targetID == "" {
		targetID = "self"
	}
	if scope == "smart_burn" {
		// Clicking "自动转移" while in Smart Burn switches directly to pinned-node failover mode.
		c.state.Draft.FailoverEnabled = true
		c.applyComputeSelection("failover", targetID, model)
		c.state.ToastText = "已切至指定节点 + 自动转移 (failover)"
		c.state.ToastOK = true
		return
	}
	nextScope := "manual"
	if enabled {
		nextScope = "failover"
	}
	c.state.Draft.FailoverEnabled = enabled
	c.applyComputeSelection(nextScope, targetID, model)
	if enabled {
		c.state.ToastText = "已开启自动跨机转移 (failover)"
	} else {
		c.state.ToastText = "已严格锁定当前节点 (manual · 离线报 503)"
	}
	c.state.ToastOK = true
}

func (c *StudioController) applyComputeSelection(scope, targetNodeID, model string) {
	if th := c.state.activeThread(); th != nil {
		prevModel := th.Model
		th.RouteScope = scope
		th.TargetNodeID = targetNodeID
		if model != "" {
			th.Model = model
		}
		thCopy := *th
		if c.st != nil {
			if saved, err := c.st.UpsertThread(thCopy); err == nil {
				*th = saved
				thCopy = saved
			}
		}
		if c.br != nil {
			go func() {
				_, _ = c.br.SetSessionRoute(gateway.SessionRoutePolicy{
					SessionID:    thCopy.SessionID,
					Scope:        gateway.SessionRouteScope(thCopy.RouteScope),
					TargetNodeID: thCopy.TargetNodeID,
					Label:        thCopy.Title,
					SessionToken: thCopy.SessionToken,
				})
			}()
		}
		if model != "" && model != prevModel && c.hooks.SwitchModel != nil {
			go func() {
				_ = c.hooks.SwitchModel(thCopy, model)
			}()
		}
		return
	}

	c.state.Draft.RouteScope = scope
	c.state.Draft.TargetNodeID = targetNodeID
	c.state.Draft.FailoverEnabled = scope != "manual"
	if model != "" {
		c.state.Draft.Model = model
	}
}

func (c *StudioController) saveNodeAliasAsync(nodeID, alias string) {
	c.state.EditingAliasNodeID = ""
	c.state.EditingAliasInput = ""
	if c.br == nil {
		return
	}
	go func() {
		err := c.br.SetNodeAlias(nodeID, alias)
		snap, _ := c.br.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ToastText = err.Error()
				c.state.ToastOK = false
			} else if snap != nil {
				c.ApplySnapshotOnUI(snap)
			}
		})
	}()
}

func (c *StudioController) approveComplianceAsync(req ComplianceRequest) {
	c.state.PendingCompliance = nil
	if c.br == nil {
		return
	}
	var ids []string
	if req.IsBatch {
		ids = append(ids, req.NodeIDs...)
	} else {
		ids = []string{req.SingleNode.NodeID}
	}
	go func() {
		err := c.br.ApproveExternalNodes(ids)
		snap, _ := c.br.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ToastText = err.Error()
				c.state.ToastOK = false
				return
			}
			if snap != nil {
				c.ApplySnapshotOnUI(snap)
			}
			if !req.IsBatch {
				scope := req.Scope
				if scope == "" {
					scope = "failover"
				}
				c.applyComputeSelection(scope, req.SingleNode.NodeID, req.TargetModel)
			}
		})
	}()
}

func (c *StudioController) browseProjectDirectory() {
	if c.state.NewProjPicking {
		return
	}
	c.state.NewProjPicking = true
	c.state.NewProjError = ""
	title := "选择本地项目目录"
	if c.state.NewProjModeCreate {
		title = "选择新项目所在父目录"
	}
	initialDir := strings.TrimSpace(c.state.NewProjPath)
	if initialDir != "" {
		if info, err := os.Stat(initialDir); err != nil || !info.IsDir() {
			initialDir = ""
		}
	}
	isCreate := c.state.NewProjModeCreate
	picker := c.hooks.PickDirectory
	if picker == nil {
		picker = func(dlgTitle, startDir string) (string, error) {
			return vapp.OpenDirectory(vapp.OpenDirectoryOptions{
				Title:            dlgTitle,
				InitialDirectory: startDir,
			})
		}
	}

	go func() {
		selected, err := picker(title, initialDir)
		c.postUI(func() {
			c.state.NewProjPicking = false
			if err != nil {
				if errors.Is(err, vapp.ErrCanceled) {
					return
				}
				c.state.NewProjError = "打开目录选择框失败：" + err.Error()
				return
			}
			clean := strings.TrimSpace(selected)
			if clean == "" {
				return
			}
			c.state.NewProjPath = clean
			c.state.NewProjError = ""
			if !isCreate && strings.TrimSpace(c.state.NewProjName) == "" {
				base := filepath.Base(clean)
				if base != "" && base != "." && base != string(filepath.Separator) {
					c.state.NewProjName = base
				}
			}
		})
	}()
}

func (c *StudioController) submitNewProject() {
	rawPath := strings.TrimSpace(c.state.NewProjPath)
	rawName := strings.TrimSpace(c.state.NewProjName)
	if rawPath == "" {
		c.state.NewProjError = "请输入项目路径"
		return
	}
	fullPath := rawPath
	if c.state.NewProjModeCreate && rawName != "" && filepath.Base(rawPath) != rawName {
		fullPath = filepath.Join(rawPath, rawName)
	}
	if rawName == "" {
		rawName = filepath.Base(fullPath)
	}

	var proj store.Project
	var err error
	if c.hooks.CreateOrImportProject != nil {
		proj, err = c.hooks.CreateOrImportProject(c.state.NewProjModeCreate, rawName, fullPath, c.state.NewProjInitGit, strings.TrimSpace(c.state.NewProjBranch))
	} else {
		proj, err = worktree.CreateOrImportProject(c.state.NewProjModeCreate, rawName, fullPath, c.state.NewProjInitGit, strings.TrimSpace(c.state.NewProjBranch))
	}
	if err != nil {
		c.state.NewProjError = err.Error()
		return
	}
	if c.st != nil {
		saved, saveErr := c.st.UpsertProject(proj)
		if saveErr != nil {
			c.state.NewProjError = saveErr.Error()
			return
		}
		proj = saved
		c.state.Projects = c.st.ListProjects()
	} else {
		c.state.Projects = append(c.state.Projects, proj)
	}
	c.state.ShowNewProjectDlg = false
	c.state.NewProjError = ""
	c.state.NewProjName = ""
	c.state.NewProjPath = ""
	c.selectDraftProject(proj.ID)
	c.state.ToastText = fmt.Sprintf("已添加项目「%s」", proj.Name)
	c.state.ToastOK = true
}

func (c *StudioController) sendComposerMessage() {
	if th := c.state.activeThread(); th != nil && c.state.RunningThreads[th.ID] {
		return
	}
	text := strings.TrimSpace(c.state.ComposerText)
	attachments := append([]harness.Attachment(nil), c.state.ComposerAttachments...)
	if text == "" && len(attachments) == 0 {
		return
	}
	c.state.ComposerText = ""
	c.state.ComposerAttachments = nil

	if th := c.state.activeThread(); th != nil {
		c.ensureThreadMessagesLoaded(th.ID)
		turnID := store.NewID("turn")
		nowUnix := time.Now().Unix()
		th.UpdatedAtUnix = nowUnix
		if c.st != nil {
			_ = c.st.TouchThread(th.ID, nowUnix)
		}
		c.state.RunningThreads[th.ID] = true
		delete(c.state.InterruptingThreads, th.ID)
		delete(c.state.UnreadThreads, th.ID)
		c.state.MessagesByThread[th.ID] = append(c.state.MessagesByThread[th.ID], &ChatMessage{
			TurnID:      turnID,
			Role:        "user",
			Text:        text,
			Attachments: attachments,
		})
		if c.hooks.SendPrompt != nil {
			thCopy := *th
			go func() {
				if err := c.hooks.SendPrompt(thCopy, text, attachments); err != nil {
					c.postUI(func() {
						c.state.RunningThreads[thCopy.ID] = false
						delete(c.state.InterruptingThreads, thCopy.ID)
						if !errors.Is(err, context.Canceled) {
							c.state.ToastText = err.Error()
							c.state.ToastOK = false
						}
					})
				}
			}()
		}
		return
	}

	// Direct New Chat Draft -> lazy materialization on first message!
	// Sending without selecting a project starts a General / Scratch chat seamlessly.
	draftCopy := c.state.Draft
	if strings.TrimSpace(draftCopy.ProjectID) == "" {
		draftCopy.WorkspaceMode = store.WorkspaceModeDirect
		draftCopy.BaseBranch = ""
	}
	agentKind := c.state.ActiveAgentKind

	if c.hooks.MaterializeAndSend != nil {
		go func() {
			th, err := c.hooks.MaterializeAndSend(agentKind, draftCopy, text, attachments)
			c.postUI(func() {
				if err != nil {
					c.state.ToastText = err.Error()
					c.state.ToastOK = false
					c.state.ComposerText = text
					c.state.ComposerAttachments = attachments
					return
				}
				if th != nil {
					c.RefreshStoreData()
					c.state.ActiveThreadID = th.ID
					c.persistLayoutPrefs()
					if len(c.state.MessagesByThread[th.ID]) == 0 {
						c.state.MessagesByThread[th.ID] = append(c.state.MessagesByThread[th.ID], &ChatMessage{
							TurnID:      store.NewID("turn"),
							Role:        "user",
							Text:        text,
							Attachments: attachments,
						})
					}
				}
			})
		}()
		return
	}

	// Phase 1 built-in local thread materialization fallback (replaced by StudioService in Phase 2/3).
	proj, _ := c.state.projectByID(draftCopy.ProjectID)
	title := text
	if title == "" && len(attachments) > 0 {
		title = "附件: " + attachments[0].Name
	}
	if r := []rune(title); len(r) > 28 {
		title = string(r[:28]) + "…"
	}
	workBranch := draftCopy.BaseBranch
	if draftCopy.WorkspaceMode == store.WorkspaceModeWorktree {
		workBranch = "ember/" + store.NewID("wt")[3:7]
	}
	th := store.ThreadMeta{
		ProjectID:      draftCopy.ProjectID,
		AgentKind:      agentKind,
		Title:          title,
		BaseBranch:     draftCopy.BaseBranch,
		WorkBranch:     workBranch,
		WorkDir:        proj.Path,
		WorkspaceMode:  draftCopy.WorkspaceMode,
		Model:          draftCopy.Model,
		PermissionMode: draftCopy.PermissionMode,
		RouteScope:     draftCopy.RouteScope,
		TargetNodeID:   draftCopy.TargetNodeID,
	}
	if c.st != nil {
		if saved, err := c.st.UpsertThread(th); err == nil {
			th = saved
			c.state.Threads = c.st.ListThreads("")
		}
	} else {
		th.ID = store.NewID("thr")
		th.SessionID = store.NewID("sess")
		th.SessionToken = store.NewSessionToken()
		c.state.Threads = append([]store.ThreadMeta{th}, c.state.Threads...)
	}
	c.state.ActiveThreadID = th.ID
	c.state.MessagesByThread[th.ID] = append(c.state.MessagesByThread[th.ID], &ChatMessage{
		TurnID:      store.NewID("turn"),
		Role:        "user",
		Text:        text,
		Attachments: attachments,
	})
	if c.br != nil {
		go func() {
			_, _ = c.br.SetSessionRoute(gateway.SessionRoutePolicy{
				SessionID:    th.SessionID,
				Scope:        gateway.SessionRouteScope(th.RouteScope),
				TargetNodeID: th.TargetNodeID,
				Label:        th.Title,
				SessionToken: th.SessionToken,
			})
		}()
	}
}

func (c *StudioController) deleteThread(threadID string) {
	var target *store.ThreadMeta
	for i := range c.state.Threads {
		if c.state.Threads[i].ID == threadID {
			cp := c.state.Threads[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return
	}
	if c.state.ActiveThreadID == threadID {
		c.state.ActiveThreadID = ""
	}
	if c.state.ThreadMenuID == threadID {
		c.closeThreadMenu()
	}
	if c.state.RenamingThreadID == threadID {
		c.state.RenamingThreadID = ""
	}
	delete(c.state.MessagesByThread, threadID)
	delete(c.state.RunningThreads, threadID)
	delete(c.state.InterruptingThreads, threadID)
	delete(c.state.UnreadThreads, threadID)
	delete(c.state.LoadedThreads, threadID)
	if c.st != nil {
		_ = c.st.DeleteThread(threadID)
		c.state.Threads = c.st.ListThreads("")
	}
	if c.br != nil && target.SessionID != "" {
		go func() { _ = c.br.DeleteSessionRoute(target.SessionID) }()
	}
	if c.hooks.DeleteThreadWorkspace != nil {
		go func() { _ = c.hooks.DeleteThreadWorkspace(*target) }()
	}
}

func (c *StudioController) closeThreadMenu() {
	c.state.ThreadMenuID = ""
	c.state.ThreadMenuOpen = false
}

func (c *StudioController) togglePinThread(threadID string) {
	c.closeThreadMenu()
	for i := range c.state.Threads {
		if c.state.Threads[i].ID == threadID {
			nextPinned := !c.state.Threads[i].Pinned
			c.state.Threads[i].Pinned = nextPinned
			if c.st != nil {
				_ = c.st.MutateThread(threadID, func(th *store.ThreadMeta) {
					th.Pinned = nextPinned
				})
				c.state.Threads = c.st.ListThreads("")
			}
			return
		}
	}
}

func (c *StudioController) startRenameThread(th store.ThreadMeta) {
	c.closeThreadMenu()
	c.state.RenamingThreadID = th.ID
	c.state.RenameThreadInput = th.Title
}

func (c *StudioController) commitRenameThread(threadID string) {
	title := strings.TrimSpace(c.state.RenameThreadInput)
	c.state.RenamingThreadID = ""
	if title == "" {
		return
	}
	for i := range c.state.Threads {
		if c.state.Threads[i].ID == threadID {
			if c.state.Threads[i].Title == title {
				return
			}
			c.state.Threads[i].Title = title
			c.state.Threads[i].TitleSource = "manual"
			if c.st != nil {
				_ = c.st.MutateThread(threadID, func(th *store.ThreadMeta) {
					th.Title = title
					th.TitleSource = "manual"
				})
				c.state.Threads = c.st.ListThreads("")
			}
			return
		}
	}
}

func (c *StudioController) forkThread(src store.ThreadMeta) {
	c.closeThreadMenu()
	if c.hooks.ForkThread != nil {
		go func() {
			forked, err := c.hooks.ForkThread(src)
			c.postUI(func() {
				if err != nil {
					c.state.ToastText = "Fork 失败：" + err.Error()
					c.state.ToastOK = false
					return
				}
				c.finishForkThread(src.ID, forked)
			})
		}()
		return
	}
	if c.st == nil {
		return
	}
	forked, err := c.st.ForkThread(src.ID, "", src.WorkDir, src.WorkBranch, src.WorkspaceMode)
	if err != nil {
		c.state.ToastText = "Fork 失败：" + err.Error()
		c.state.ToastOK = false
		return
	}
	c.finishForkThread(src.ID, &forked)
}

func (c *StudioController) finishForkThread(srcID string, forked *store.ThreadMeta) {
	if forked == nil {
		return
	}
	c.RefreshStoreData()
	if len(c.state.MessagesByThread[forked.ID]) == 0 && len(c.state.MessagesByThread[srcID]) > 0 {
		clones := make([]*ChatMessage, 0, len(c.state.MessagesByThread[srcID]))
		for _, m := range c.state.MessagesByThread[srcID] {
			if m == nil {
				continue
			}
			clones = append(clones, m.CloneForFork())
		}
		c.state.MessagesByThread[forked.ID] = clones
		c.state.LoadedThreads[forked.ID] = true
	}
	c.selectThread(forked.ID)
	c.state.ToastText = "已分叉新会话：" + forked.Title
	c.state.ToastOK = true
}

func (c *StudioController) closeSettingsModal() {
	c.state.ShowSettingsModal = false
	if c.settingsHost != nil {
		c.settingsHost.Stop()
	}
}

func (c *StudioController) openSettingsModal(tab SettingsTab) {
	c.closeThreadMenu()
	c.state.RenamingThreadID = ""
	c.state.SettingsTab = tab
	c.state.ShowSettingsModal = true
	if c.settingsHost != nil {
		if tab == SettingsTabAccounts {
			c.settingsHost.RefreshAccounts()
		} else {
			c.settingsHost.SyncNetworkForm()
			if c.state.Snapshot != nil {
				c.settingsHost.ApplySnapshot(c.state.Snapshot)
			}
		}
	}
}

// renderRoot paints the full Studio layout: 42px custom titlebar + (52px Agent rail | Sidebar | Workspace | Diff) + drawers/modals.
func (c *StudioController) renderRoot() {
	pal := c.palette
	sp := c.studioPalette()
	ui.Stack().Fill().Background(sp.BgApp).Children(func() {
		ui.Column().Fill().Children(func() {
			c.renderTopBar(pal)
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

			// Main body: 52px Agent Rail + Optional Resizable Sidebar + Center/Right Workspace
			ui.Row().Grow(1).FillWidth().Children(func() {
				c.renderAgentRail()
				ui.Column().Width(1).FillHeight().Background(sp.LineSubtle)

				if !c.state.hasEnabledAgents() {
					c.renderNoAgentsEmptyStage(pal, sp)
					return
				}

				ui.Row().Grow(1).FillHeight().Children(func() {
					if c.state.SidebarOpen {
						ui.Column().Width(c.sidebarSplit.Pos).FillHeight().Background(sp.BgSidebar).Children(func() {
							c.renderThreadSidebar(pal)
						})
						ui.Splitter(&c.sidebarSplit).Mins(200, 420)
					}

					// Center (+ optional bottom terminal) + optional right Diff pane
					ui.Row().Grow(1).FillHeight().Children(func() {
						if c.state.DiffOpen {
							ui.Column().Width(c.diffSplit.Pos).FillHeight().Background(sp.BgCanvas).Children(func() {
								c.renderCenterColumn(pal)
							})
							ui.Splitter(&c.diffSplit).Mins(360, 280)
							ui.Column().Grow(1).FillHeight().Background(sp.BgSidebar).Children(func() {
								c.renderDiffPane(pal)
							})
						} else {
							ui.Column().Grow(1).FillHeight().Background(sp.BgCanvas).Children(func() {
								c.renderCenterColumn(pal)
							})
						}
					})
				})
			})
		})

		// Overlays: Sovereign Lending Drawer, Settings Dialog, Project/ACP Dialogs, Command Palette, Compliance Modal.
		c.renderOverlays(pal)
	})
}

func maxFloat32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func diffSplitPosFromWidth(diffW float32) float32 {
	if diffW <= 0 {
		diffW = DefaultDiffWidth
	}
	return clampFloat32(diffSplitRefTotalW-diffW, minCenterPaneWidth, diffSplitRefTotalW-minDiffPaneWidth)
}

func diffWidthFromSplitPos(pos float32) float32 {
	if pos <= 0 {
		return DefaultDiffWidth
	}
	return clampFloat32(diffSplitRefTotalW-pos, minDiffPaneWidth, diffSplitRefTotalW-minCenterPaneWidth)
}

func termSplitPosFromHeight(termH float32) float32 {
	if termH <= 0 {
		termH = DefaultTermHeight
	}
	return clampFloat32(termSplitRefTotalH-termH, minChatPaneHeight, termSplitRefTotalH-minTerminalPaneHeight)
}

func termHeightFromSplitPos(pos float32) float32 {
	if pos <= 0 {
		return DefaultTermHeight
	}
	return clampFloat32(termSplitRefTotalH-pos, minTerminalPaneHeight, termSplitRefTotalH-minChatPaneHeight)
}
