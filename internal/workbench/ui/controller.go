package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	"embermesh/internal/workbench/highlight"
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

	defaultDiffSplitPos      = 634
	defaultTermSplitPos      = 575
	diffSplitRefTotalW       = defaultDiffSplitPos + DefaultDiffWidth
	termSplitRefTotalH       = defaultTermSplitPos + DefaultTermHeight
	minCenterPaneWidth       = 360
	minDiffPaneWidth         = 280
	minChatPaneHeight        = 240
	minTerminalPaneHeight    = 140
	studioSplitterHandleSize = 8
)

// StudioController drives the native Viva GPU EmberMesh Studio workbench window.
type StudioController struct {
	br    bridge.Bridge
	st    *store.Store
	hooks StudioHooks

	diffPanel  *DiffPanelState
	rightPanel *RightInspectorState
	termPanel  *TerminalPanelState

	vivaApp        *vapp.Application
	window         *vapp.Window
	wake           vapp.Invalidator
	delivery       vapp.Delivery
	deliveryMu     sync.Mutex
	activeDelivery *vapp.Delivery

	snapSlot       *vapp.Latest
	streamSlot     *vapp.Latest
	streamMu       sync.Mutex
	pendingStreams map[string]func()

	theme        gfx.Theme
	palette      emui.EmberPalette
	studio       StudioPalette
	settingsHost *emui.SettingsHost

	sidebarSplit        ui.SplitterState
	diffSplit           ui.SplitterState
	termSplit           ui.SplitterState
	workspaceTotalW     float32
	workspaceTotalH     float32
	desiredDiffW        float32
	desiredTermH        float32
	lastSyncedDiffPos   float32
	lastSyncedTermPos   float32
	composerID          gfx.ID
	attachmentPathCache workspaceAttachmentPathCache

	state StudioState

	unsubBridge    func()
	stopThemeWatch func()
	pendingAllow   func()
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

	if hooks.HighlightCode == nil {
		hooks.HighlightCode = highlight.MarkdownHighlighter()
	}

	initDiffW := prefs.DiffWidth
	if initDiffW <= 0 {
		initDiffW = DefaultDiffWidth
	}
	initTermH := prefs.TerminalHeight
	if initTermH <= 0 {
		initTermH = DefaultTermHeight
	}
	initDiffPos := diffSplitPosFromWidth(initDiffW)
	initTermPos := termSplitPosFromHeight(initTermH)

	c := &StudioController{
		br:             br,
		st:             st,
		hooks:          hooks,
		pendingStreams: make(map[string]func()),
		sidebarSplit: ui.SplitterState{
			Pos: maxFloat32(prefs.SidebarWidth, 210),
		},
		diffSplit: ui.SplitterState{
			Pos: initDiffPos,
		},
		termSplit: ui.SplitterState{
			Pos: initTermPos,
		},
		desiredDiffW:      initDiffW,
		desiredTermH:      initTermH,
		lastSyncedDiffPos: initDiffPos,
		lastSyncedTermPos: initTermPos,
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
			AgentMgr: AgentManagerState{
				CustomForm: CustomACPFormState{
					ProviderHint: "gemini",
				},
			},
			Panels: PanelLayoutState{
				SidebarOpen:  true,
				DiffOpen:     prefs.DiffOpen,
				TerminalOpen: prefs.TerminalOpen,
			},
			NewProj: NewProjectFormState{
				Branch: "main",
			},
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

	// Own DiffPanelState / RightInspectorState (unless RenderDiffPane is overridden) and
	// TerminalPanelState (when wired via domain.StudioBackend).
	c.initRightInspector(prefs)
	if backend := hooks.Backend; backend != nil && hooks.RenderTerminalPane == nil {
		c.termPanel = NewTerminalPanelState(
			func() string {
				if c.br != nil && c.br.GatewayBaseURL() != "" {
					return c.br.GatewayBaseURL()
				}
				return "http://127.0.0.1:17890"
			},
			c.InvalidateUI,
		)
	}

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
	c.syncRightInspectorWorkspace()
	c.recomputeTheme()

	oauthCtrl := emui.NewOAuthFlowController(br, c.postUI)
	oauthCtrl.PollInterval = agentMgrOAuthPollInterval
	oauthCtrl.OnChange = func() {
		c.wake.Invalidate()
	}
	oauthCtrl.OnSuccess = func(_ string, msg string) {
		m := &c.state.AgentMgr
		if !c.state.Overlays.ShowAddAgentDlg || (m.oauthScanSeq != 0 && m.ScanSeq != m.oauthScanSeq) {
			return
		}
		m.ErrorText = ""
		c.refreshAgentManagerAccountsAsync(msg, true)
	}
	oauthCtrl.OnError = func(msg string) {
		m := &c.state.AgentMgr
		if !c.state.Overlays.ShowAddAgentDlg || (m.oauthScanSeq != 0 && m.ScanSeq != m.oauthScanSeq) {
			return
		}
		m.ErrorText = msg
	}
	c.state.AgentMgr.OAuth = oauthCtrl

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

func (c *StudioController) initRightInspector(prefs store.StudioPreferences) {
	if c.hooks.RenderDiffPane != nil {
		return
	}
	c.diffPanel = NewDiffPanelState()
	if backend := c.hooks.Backend; backend != nil {
		c.diffPanel.OnRevertHunk = backend.RevertWorkingHunk
		c.diffPanel.OnRevertHunkByLines = backend.RevertWorkingHunkByLines
		c.diffPanel.OnQuickGit = func(action, workDir, baseBranch, commitMsg string) error {
			switch action {
			case "commit":
				return backend.QuickGitCommit(workDir, commitMsg)
			case "merge":
				return backend.QuickGitMergeBack(workDir, baseBranch)
			default:
				return fmt.Errorf("unsupported git action: %s", action)
			}
		}
	}
	c.rightPanel = NewRightInspectorState(c.diffPanel, RightPanelTab(prefs.RightPanelTab), RightInspectorCallbacks{
		OnTabChanged: func(_ RightPanelTab) {
			c.persistLayoutPrefs()
		},
		OnAttachFile:     c.attachWorkspaceRelPath,
		OnInsertPath:     c.insertWorkspaceRelPath,
		OnCopyPath:       c.copyWorkspaceRelPath,
		OnOpenExternal:   c.openWorkspaceRelPathExternal,
		OnRevealInFolder: c.revealWorkspaceRelPath,
		OnReviewComment:  c.handleReviewComment,
		OnToast: func(ok bool, msg string) {
			c.state.ToastOK = ok
			c.state.ToastText = msg
		},
	})
}

func (c *StudioController) handleReviewComment(formatted string, sendNow bool) {
	comment := strings.TrimSpace(formatted)
	if comment == "" {
		return
	}
	if strings.TrimSpace(c.state.Composer.Text) == "" {
		c.state.Composer.Text = comment
	} else {
		c.state.Composer.Text = strings.TrimRight(c.state.Composer.Text, " \t\r\n") + "\n\n" + comment
	}

	th := c.state.activeThread()
	running := th != nil && c.state.RunningThreads[th.ID]
	switch {
	case sendNow && !running:
		c.sendComposerMessage()
	case sendNow && running:
		c.state.ToastOK = true
		c.state.ToastText = "当前会话推理中，评审意见已填入输入框"
	default:
		c.state.ToastOK = true
		c.state.ToastText = "已回填评审意见到输入框"
	}
	c.wake.Invalidate()
}

func extractLastTurnModifiedFiles(workDir string, msgs []*ChatMessage) []string {
	wd := strings.TrimSpace(workDir)
	if wd == "" || len(msgs) == 0 {
		return nil
	}
	var latest *ChatMessage
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && msgs[i].Role == "assistant" {
			latest = msgs[i]
			break
		}
	}
	if latest == nil {
		return nil
	}

	seen := make(map[string]struct{})
	var paths []string
	collectTool := func(tool *ToolCardItem) {
		if tool == nil || tool.IsError {
			return
		}
		kind := resolvedToolKind(tool, tool.InputSummary, tool.RawInput)
		if kind != "edit" && kind != "write" {
			return
		}
		rel, _, ok := worktree.ResolveToolFilePath(wd, tool.InputSummary, tool.RawInput)
		if !ok {
			return
		}
		norm := normalizeDiffRelPath(rel)
		if norm == "" {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		paths = append(paths, norm)
	}

	for i := range latest.Segments {
		if latest.Segments[i].Kind != SegmentTools {
			continue
		}
		for j := range latest.Segments[i].Tools {
			collectTool(&latest.Segments[i].Tools[j])
		}
	}
	for i := range latest.Tools {
		collectTool(&latest.Tools[i])
	}
	return paths
}

func (c *StudioController) syncRightInspectorLastTurnFiles() {
	if c.rightPanel == nil {
		return
	}
	th := c.state.activeThread()
	if th == nil || strings.TrimSpace(th.WorkDir) == "" {
		c.rightPanel.SetLastTurnFiles(nil, c.InvalidateUI)
		return
	}
	paths := extractLastTurnModifiedFiles(th.WorkDir, c.state.MessagesByThread[th.ID])
	c.rightPanel.SetLastTurnFiles(paths, c.InvalidateUI)
}

func (c *StudioController) activeRightWorkspaceContext() RightWorkspaceContext {
	if th := c.state.activeThread(); th != nil {
		return RightWorkspaceContext{
			ThreadID:      th.ID,
			WorkDir:       th.WorkDir,
			BaseBranch:    th.BaseBranch,
			WorkspaceMode: th.WorkspaceMode,
			IsDraft:       false,
		}
	}
	if proj, ok := c.state.projectByID(c.state.Draft.ProjectID); ok {
		return RightWorkspaceContext{
			WorkDir:       proj.Path,
			BaseBranch:    c.state.Draft.BaseBranch,
			WorkspaceMode: store.WorkspaceModeDirect,
			IsDraft:       true,
		}
	}
	return RightWorkspaceContext{}
}

func (c *StudioController) syncRightInspectorWorkspace() {
	if c.rightPanel == nil {
		return
	}
	c.rightPanel.SetWorkspace(c.activeRightWorkspaceContext(), c.InvalidateUI)
	c.syncRightInspectorLastTurnFiles()
}

func (c *StudioController) openWorkspaceFileInInspector(relPath string, line int, preferDiff bool) {
	if c.rightPanel == nil {
		return
	}
	wantCtx := c.activeRightWorkspaceContext()
	if c.rightPanel.ctx.WorkDir != wantCtx.WorkDir || c.rightPanel.ctx.ThreadID != wantCtx.ThreadID {
		c.rightPanel.SetWorkspace(wantCtx, c.InvalidateUI)
		c.syncRightInspectorLastTurnFiles()
	}
	if !c.state.Panels.DiffOpen {
		c.state.Panels.DiffOpen = true
		c.persistLayoutPrefs()
	}
	if preferDiff {
		c.rightPanel.OpenDiffOrFile(relPath, line, c.InvalidateUI)
	} else {
		c.rightPanel.OpenFile(relPath, line, false, c.InvalidateUI)
	}
	c.wake.Invalidate()
}

func (c *StudioController) attachWorkspaceRelPath(relPath string) {
	wd := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir)
	if wd == "" {
		return
	}
	absPath, _, err := worktree.ResolveWorkspacePath(wd, relPath)
	if err != nil {
		c.state.ToastOK = false
		c.state.ToastText = err.Error()
		return
	}
	c.addComposerAttachmentsAsync([]string{absPath}, false, false)
}

func (c *StudioController) insertWorkspaceRelPath(relPath string) {
	clean := normalizeDiffRelPath(relPath)
	if clean == "" {
		return
	}
	token := "@" + clean
	cur := c.state.Composer.Text
	switch {
	case cur == "":
		c.state.Composer.Text = token
	case strings.HasSuffix(cur, " ") || strings.HasSuffix(cur, "\n") || strings.HasSuffix(cur, "\t"):
		c.state.Composer.Text = cur + token
	default:
		c.state.Composer.Text = cur + " " + token
	}
	c.state.ToastOK = true
	c.state.ToastText = "已插入路径: " + token
}

func (c *StudioController) copyWorkspaceRelPath(relPath string) {
	clean := normalizeDiffRelPath(relPath)
	if clean == "" {
		return
	}
	if err := vapp.SetClipboardText(clean); err != nil {
		c.state.ToastOK = false
		c.state.ToastText = "复制路径失败: " + err.Error()
		return
	}
	c.state.ToastOK = true
	c.state.ToastText = "已复制路径: " + clean
}

func (c *StudioController) openWorkspaceRelPathExternal(relPath string, line int) {
	wd := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir)
	if wd == "" {
		return
	}
	absPath, _, err := worktree.ResolveWorkspacePath(wd, relPath)
	if err != nil {
		c.state.ToastOK = false
		c.state.ToastText = err.Error()
		return
	}
	go func() {
		if openErr := worktree.OpenInEditor("", wd, absPath, line); openErr != nil {
			c.postUI(func() {
				c.state.ToastOK = false
				c.state.ToastText = "打开外部编辑器失败: " + openErr.Error()
			})
		}
	}()
}

func (c *StudioController) revealWorkspaceRelPath(relPath string) {
	wd := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir)
	if wd == "" {
		return
	}
	absPath, _, err := worktree.ResolveWorkspacePath(wd, relPath)
	if err != nil {
		c.state.ToastOK = false
		c.state.ToastText = err.Error()
		return
	}
	go func() {
		if revErr := worktree.RevealInFileManager(absPath); revErr != nil {
			c.postUI(func() {
				c.state.ToastOK = false
				c.state.ToastText = "在文件夹中显示失败: " + revErr.Error()
			})
		}
	}()
}

func (c *StudioController) selectDraftProject(projectID string) {
	c.state.Draft.ProjectID = projectID
	proj, ok := c.state.projectByID(projectID)
	if !ok {
		c.state.Draft.AvailableBranches = nil
		c.state.Draft.BaseBranch = ""
		c.syncRightInspectorWorkspace()
		return
	}
	c.applyDraftProjectWithBranches(proj, c.listProjectBranches(proj))
}

func (c *StudioController) applyDraftProjectWithBranches(proj store.Project, branches []string) {
	c.state.Draft.ProjectID = proj.ID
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
	c.syncRightInspectorWorkspace()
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
					c.addComposerAttachmentsAsync(paths, false, false)
					st := vapp.TextStateOf(ed)
					st.Redraw = true
					return st, nil
				}
			}
			if ev.Kind == vapp.TextCommandEvent && ev.Command == vapp.TextInsertNewline && ev.CompositionPhase == 0 {
				if _, composing := ed.Composition(); !composing && !ed.TentativeCompositionActive() {
					th := c.state.activeThread()
					if (th != nil && c.state.RunningThreads[th.ID]) || (strings.TrimSpace(ed.String()) == "" && len(c.state.Composer.Attachments) == 0) {
						return vapp.TextStateOf(ed), nil
					}
					c.state.Composer.Text = ed.String()
					ed.SetSelection(text.Range{Start: 0, End: ed.RuneCount()})
					ed.Insert("")
					c.sendComposerMessage()
					st := vapp.TextStateOf(ed)
					st.Redraw = true
					return st, nil
				}
			}
			ev.Apply(ed)
			c.state.Composer.Text = ed.String()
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

// InvalidateUI requests a pure visual repaint without touching streaming mutation slots.
// Safe to call from any background goroutine (e.g. PTY output or Diff refresh completion).
func (c *StudioController) InvalidateUI() {
	c.wake.Invalidate()
}

func (c *StudioController) bindAppDelivery(d *vapp.Delivery) {
	if d == nil {
		return
	}
	c.deliveryMu.Lock()
	if c.snapSlot != nil {
		c.snapSlot.Release()
	}
	if c.streamSlot != nil {
		c.streamSlot.Release()
	}
	c.activeDelivery = d
	c.snapSlot = d.NewLatest()
	c.streamSlot = d.NewLatest()
	slot := c.streamSlot
	c.deliveryMu.Unlock()

	c.streamMu.Lock()
	hasPending := len(c.pendingStreams) > 0
	c.streamMu.Unlock()
	if hasPending && slot != nil {
		d.PostLatest(slot, c.drainCoalescedStreams)
	}
}

func (c *StudioController) postCoalescedStream(key string, fn func()) {
	if fn == nil {
		return
	}
	c.streamMu.Lock()
	if c.pendingStreams == nil {
		c.pendingStreams = make(map[string]func())
	}
	c.pendingStreams[key] = fn
	c.streamMu.Unlock()
	c.scheduleStreamDrain()
}

func (c *StudioController) clearCoalescedStreams(keys ...string) {
	c.streamMu.Lock()
	for _, k := range keys {
		delete(c.pendingStreams, k)
	}
	c.streamMu.Unlock()
}

func (c *StudioController) scheduleStreamDrain() {
	c.deliveryMu.Lock()
	d, slot := c.activeDelivery, c.streamSlot
	c.deliveryMu.Unlock()
	if d != nil && slot != nil {
		d.PostLatest(slot, c.drainCoalescedStreams)
		return
	}
	c.postUI(c.drainCoalescedStreams)
}

func (c *StudioController) drainCoalescedStreams() {
	c.streamMu.Lock()
	if len(c.pendingStreams) == 0 {
		c.streamMu.Unlock()
		return
	}
	batch := c.pendingStreams
	c.pendingStreams = make(map[string]func(), len(batch))
	c.streamMu.Unlock()

	if len(batch) == 1 {
		for _, fn := range batch {
			if fn != nil {
				fn()
			}
		}
	} else {
		keys := make([]string, 0, len(batch))
		for k := range batch {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if fn := batch[k]; fn != nil {
				fn()
			}
		}
	}
	c.wake.Invalidate()
}

// PostLatestStream coalesces high-frequency streaming updates under the default stream key.
// Prefer StudioUISink per-thread streaming methods and InvalidateUI() for pure repaints.
func (c *StudioController) PostLatestStream(fn func()) {
	if fn == nil {
		c.InvalidateUI()
		return
	}
	c.postCoalescedStream("__default__", fn)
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
	c.studio = StudioPaletteFor(c.palette)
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
			c.state.Overlays.ShowCloseConfirm = true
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
	diffW := c.currentDiffWidth()
	termH := c.currentTermHeight()
	_ = c.st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveAgentKind = c.state.ActiveAgentKind
		p.ActiveThreadID = c.state.ActiveThreadID
		p.SidebarWidth = c.sidebarSplit.Pos
		p.DiffWidth = diffW
		p.TerminalHeight = termH
		p.DiffOpen = c.state.Panels.DiffOpen
		p.TerminalOpen = c.state.Panels.TerminalOpen
		if c.rightPanel != nil {
			p.RightPanelTab = string(c.rightPanel.ActiveTab())
		}
		p.AgentRailInitialized = c.state.AgentRailInitialized
		p.EnabledAgentKinds = enabledCopy
		p.AgentAccentColors = colorsCopy
	})
}

// Close releases subscriptions, settings OAuth pollers, timers, PTYs, and closes the underlying bridge.
func (c *StudioController) Close() {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return
	}
	c.closed = true
	c.closeMu.Unlock()

	if c.state.AgentMgr.OAuth != nil {
		c.state.AgentMgr.OAuth.Stop()
	}
	if c.rightPanel != nil {
		c.rightPanel.Close()
	}
	if c.termPanel != nil {
		c.termPanel.CloseAll()
	}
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
		c.state.Panels.SidebarOpen = !c.state.Panels.SidebarOpen
		c.wake.Invalidate()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if cmdOrCtrl && ev.Key == gfx.Key('`') {
		c.state.Panels.TerminalOpen = !c.state.Panels.TerminalOpen
		c.persistLayoutPrefs()
		c.wake.Invalidate()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if isPrimaryShiftLetter(ev, 'f') && !c.hasBlockingModal() && c.rightPanel != nil {
		c.state.Overlays.CloseAllPopovers()
		if !c.state.Panels.DiffOpen {
			c.state.Panels.DiffOpen = true
			c.persistLayoutPrefs()
		}
		c.rightPanel.OpenSearch(c.InvalidateUI)
		c.wake.Invalidate()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if ev.Key == gfx.KeyEnter && c.state.Overlays.RenamingThreadID != "" && !c.hasBlockingModal() {
		c.commitRenameThread(c.state.Overlays.RenamingThreadID)
		c.wake.Invalidate()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if res := c.handleRightInspectorKey(ev); res.Handled {
		return res
	}
	if ev.Key == gfx.KeyEscape {
		if c.state.AgentMgr.ColorDlgOpen {
			if !c.state.AgentMgr.ColorDlgPicker.Open() {
				c.closeAgentColorDialog()
				c.wake.Invalidate()
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			return gfx.EventResult{}
		}
		if c.state.Overlays.ShowAddAgentDlg {
			c.closeAgentManagerModal()
			c.wake.Invalidate()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if c.state.Overlays.ShowSettingsModal {
			c.closeSettingsModal()
			c.wake.Invalidate()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if c.state.Overlays.HasOpenPopover() {
			c.state.Overlays.CloseAllPopovers()
			c.wake.Invalidate()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	return gfx.EventResult{}
}

func (c *StudioController) handleRightInspectorKey(ev gfx.KeyEvent) gfx.EventResult {
	if c.hasBlockingModal() || !c.state.Panels.DiffOpen || c.rightPanel == nil {
		return gfx.EventResult{}
	}
	if ev.Key == gfx.KeyEscape && c.state.Overlays.HasOpenPopover() {
		return gfx.EventResult{}
	}
	if !isPrimaryLetter(ev, 's') && !isPrimaryLetter(ev, 'f') && ev.Key != gfx.KeyEscape {
		return gfx.EventResult{}
	}
	res := c.rightPanel.HandleKey(ev, c.InvalidateUI)
	if res.Handled {
		c.wake.Invalidate()
	}
	return res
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
	c.state.Overlays.CloseAllPopovers()
	ag := c.state.activeAgent()
	if fams := GroupModelsByEffort(c.state.activeNodeModelsForProvider(ag.ProviderKey), ag.ProviderKey); len(fams) > 0 {
		c.state.Draft.Model = fams[0].DefaultModel
		c.state.Draft.Effort = fams[0].DefaultEffort
	} else if defModels := DefaultModelsForProvider(ag.ProviderKey); len(defModels) > 0 {
		c.state.Draft.Model = defModels[0]
		c.state.Draft.Effort = ""
	}
	c.persistLayoutPrefs()
	c.syncRightInspectorWorkspace()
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
	c.state.Overlays.CloseAllPopovers()
	c.syncRightInspectorWorkspace()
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
	c.state.Overlays.CloseAllPopovers()
	c.persistLayoutPrefs()
	c.syncRightInspectorWorkspace()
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

func (c *StudioController) selectNodeAndFamily(node quota.PeerNode, fam ModelFamilyOption) {
	nodeKey := node.NodeID
	if node.IsSelf {
		nodeKey = "self"
	}
	if len(fam.Efforts) > 0 && c.state.Overlays.ComputeEffortSubOpen && c.state.Overlays.ComputeEffortFamily != nil &&
		c.state.Overlays.ComputeEffortNodeKey == nodeKey && strings.EqualFold(c.state.Overlays.ComputeEffortFamily.BaseID, fam.BaseID) {
		c.state.Overlays.ComputeEffortSubOpen = false
		c.state.Overlays.ComputeEffortNodeKey = ""
		c.state.Overlays.ComputeEffortFamily = nil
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
		c.state.Overlays.ComputeEffortNodeKey = nodeKey
		c.state.Overlays.ComputeEffortFamily = &famCopy
		c.state.Overlays.ComputeEffortSubOpen = true
	} else {
		c.state.Overlays.CloseComputePopover()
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
	c.state.Overlays.CloseComputePopover()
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
		c.state.Overlays.CloseComputePopover()
		c.state.Overlays.PendingCompliance = &ComplianceRequest{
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
		c.state.Overlays.CloseComputePopover()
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
	c.state.Overlays.EditingAliasNodeID = ""
	c.state.Overlays.EditingAliasInput = ""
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
	c.state.Overlays.PendingCompliance = nil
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
	if c.state.NewProj.Picking {
		return
	}
	c.state.NewProj.Picking = true
	c.state.NewProj.Error = ""
	title := "选择本地项目目录"
	if c.state.NewProj.ModeCreate {
		title = "选择新项目所在父目录"
	}
	initialDir := strings.TrimSpace(c.state.NewProj.Path)
	if initialDir != "" {
		if info, err := os.Stat(initialDir); err != nil || !info.IsDir() {
			initialDir = ""
		}
	}
	isCreate := c.state.NewProj.ModeCreate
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
			c.state.NewProj.Picking = false
			if err != nil {
				if errors.Is(err, vapp.ErrCanceled) {
					return
				}
				c.state.NewProj.Error = "打开目录选择框失败：" + err.Error()
				return
			}
			clean := strings.TrimSpace(selected)
			if clean == "" {
				return
			}
			c.state.NewProj.Path = clean
			c.state.NewProj.Error = ""
			if !isCreate && strings.TrimSpace(c.state.NewProj.Name) == "" {
				base := filepath.Base(clean)
				if base != "" && base != "." && base != string(filepath.Separator) {
					c.state.NewProj.Name = base
				}
			}
		})
	}()
}

func (c *StudioController) setThreadPermissionModeAsync(th store.ThreadMeta, mode string) {
	if c.st == nil || th.ID == "" {
		return
	}
	st := c.st
	threadID := th.ID
	go func() {
		if err := st.MutateThread(threadID, func(cur *store.ThreadMeta) {
			cur.PermissionMode = mode
		}); err != nil {
			c.postUI(func() {
				c.state.ToastText = "保存审批策略失败：" + err.Error()
				c.state.ToastOK = false
			})
		}
	}()
}

func (c *StudioController) submitNewProject() {
	if c.state.NewProj.Busy {
		return
	}
	rawPath := strings.TrimSpace(c.state.NewProj.Path)
	rawName := strings.TrimSpace(c.state.NewProj.Name)
	if rawPath == "" {
		c.state.NewProj.Error = "请输入项目路径"
		return
	}
	isCreate := c.state.NewProj.ModeCreate
	fullPath := rawPath
	if isCreate && rawName != "" && filepath.Base(rawPath) != rawName {
		fullPath = filepath.Join(rawPath, rawName)
	}
	if rawName == "" {
		rawName = filepath.Base(fullPath)
	}
	initGit := c.state.NewProj.InitGit
	initBranch := strings.TrimSpace(c.state.NewProj.Branch)
	createFn := c.hooks.CreateOrImportProject
	if createFn == nil {
		createFn = worktree.CreateOrImportProject
	}
	st := c.st

	c.state.NewProj.Busy = true
	c.state.NewProj.Error = ""

	go func() {
		proj, err := createFn(isCreate, rawName, fullPath, initGit, initBranch)
		if err != nil {
			c.postUI(func() {
				c.state.NewProj.Busy = false
				c.state.NewProj.Error = err.Error()
			})
			return
		}
		var allProjects []store.Project
		if st != nil {
			saved, saveErr := st.UpsertProject(proj)
			if saveErr != nil {
				c.postUI(func() {
					c.state.NewProj.Busy = false
					c.state.NewProj.Error = saveErr.Error()
				})
				return
			}
			proj = saved
			allProjects = st.ListProjects()
		}
		branches := c.listProjectBranches(proj)
		c.postUI(func() {
			c.state.NewProj.Busy = false
			if st != nil {
				c.state.Projects = allProjects
			} else {
				c.state.Projects = append(c.state.Projects, proj)
			}
			c.state.Overlays.ShowNewProjectDlg = false
			c.state.NewProj.Error = ""
			c.state.NewProj.Name = ""
			c.state.NewProj.Path = ""
			c.applyDraftProjectWithBranches(proj, branches)
			c.state.ToastText = fmt.Sprintf("已添加项目「%s」", proj.Name)
			c.state.ToastOK = true
		})
	}()
}

func (c *StudioController) sendComposerMessage() {
	if th := c.state.activeThread(); th != nil && c.state.RunningThreads[th.ID] {
		return
	}
	text := strings.TrimSpace(c.state.Composer.Text)
	attachments := append([]harness.Attachment(nil), c.state.Composer.Attachments...)
	if text == "" && len(attachments) == 0 {
		return
	}
	c.state.Composer.Text = ""
	c.state.Composer.Attachments = nil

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
					c.state.Composer.Text = text
					c.state.Composer.Attachments = attachments
					return
				}
				if th != nil {
					c.RefreshStoreData()
					c.state.ActiveThreadID = th.ID
					c.persistLayoutPrefs()
					c.syncRightInspectorWorkspace()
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
	c.syncRightInspectorWorkspace()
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
	wasActive := c.state.ActiveThreadID == threadID
	if wasActive {
		c.state.ActiveThreadID = ""
	}
	if c.state.Overlays.ThreadMenuID == threadID {
		c.state.Overlays.CloseThreadMenu()
	}
	if c.state.Overlays.RenamingThreadID == threadID {
		c.state.Overlays.RenamingThreadID = ""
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
	if wasActive {
		c.syncRightInspectorWorkspace()
	}
	if c.termPanel != nil {
		c.termPanel.CloseThread(threadID)
	}
	if c.br != nil && target.SessionID != "" {
		go func() { _ = c.br.DeleteSessionRoute(target.SessionID) }()
	}
	if c.hooks.DeleteThreadWorkspace != nil {
		go func() { _ = c.hooks.DeleteThreadWorkspace(*target) }()
	}
}

func (c *StudioController) togglePinThread(threadID string) {
	c.state.Overlays.CloseThreadMenu()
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
	c.state.Overlays.CloseThreadMenu()
	c.state.Overlays.RenamingThreadID = th.ID
	c.state.Overlays.RenameThreadInput = th.Title
}

func (c *StudioController) commitRenameThread(threadID string) {
	title := strings.TrimSpace(c.state.Overlays.RenameThreadInput)
	c.state.Overlays.RenamingThreadID = ""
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
	c.state.Overlays.CloseThreadMenu()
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
	c.state.Overlays.ShowSettingsModal = false
	if c.settingsHost != nil {
		c.settingsHost.Stop()
	}
}

func (c *StudioController) openSettingsModal(tab SettingsTab) {
	c.state.Overlays.CloseAllPopovers()
	c.state.Overlays.SettingsTab = tab
	c.state.Overlays.ShowSettingsModal = true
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
	if pb := ui.PageBounds(); pb.Width > 0 && pb.Height > 0 {
		c.syncWorkspaceLayoutBounds(pb.Width, pb.Height)
	}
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
					if c.state.Panels.SidebarOpen {
						ui.Column().Width(c.sidebarSplit.Pos).FillHeight().Background(sp.BgSidebar).Children(func() {
							c.renderThreadSidebar(pal)
						})
						ui.Splitter(&c.sidebarSplit).Mins(200, 420)
					}

					// Center (+ optional bottom terminal) + optional right Diff pane
					ui.Row().Grow(1).FillHeight().Children(func() {
						if c.state.Panels.DiffOpen {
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

func (c *StudioController) syncWorkspaceLayoutBounds(pageW, pageH float32) {
	if c.workspaceTotalW > 0 && c.state.Panels.DiffOpen && c.diffSplit.Pos > 0 && c.diffSplit.Pos != c.lastSyncedDiffPos {
		c.desiredDiffW = diffWidthFromSplitPosIn(c.diffSplit.Pos, c.workspaceTotalW)
		c.lastSyncedDiffPos = c.diffSplit.Pos
	} else if c.workspaceTotalW == 0 && c.diffSplit.Pos > 0 && c.diffSplit.Pos != c.lastSyncedDiffPos {
		c.desiredDiffW = diffWidthFromSplitPosIn(c.diffSplit.Pos, diffSplitRefTotalW)
	}

	if c.workspaceTotalH > 0 && c.state.Panels.TerminalOpen && c.termSplit.Pos > 0 && c.termSplit.Pos != c.lastSyncedTermPos {
		c.desiredTermH = termHeightFromSplitPosIn(c.termSplit.Pos, c.workspaceTotalH)
		c.lastSyncedTermPos = c.termSplit.Pos
	} else if c.workspaceTotalH == 0 && c.termSplit.Pos > 0 && c.termSplit.Pos != c.lastSyncedTermPos {
		c.desiredTermH = termHeightFromSplitPosIn(c.termSplit.Pos, termSplitRefTotalH)
	}

	availW := pageW - StudioAgentRailW - 1
	if c.state.Panels.SidebarOpen {
		availW -= c.sidebarSplit.Pos + studioSplitterHandleSize
	}
	if c.state.Panels.DiffOpen {
		availW -= studioSplitterHandleSize
	}
	availH := pageH - StudioTitlebarH - 1
	if c.state.Panels.TerminalOpen {
		availH -= studioSplitterHandleSize
	}
	if availW < minCenterPaneWidth+minDiffPaneWidth {
		availW = minCenterPaneWidth + minDiffPaneWidth
	}
	if availH < minChatPaneHeight+minTerminalPaneHeight {
		availH = minChatPaneHeight + minTerminalPaneHeight
	}

	if availW != c.workspaceTotalW {
		c.workspaceTotalW = availW
		c.diffSplit.Pos = diffSplitPosFromWidthIn(c.desiredDiffW, availW)
		c.lastSyncedDiffPos = c.diffSplit.Pos
	}
	if availH != c.workspaceTotalH {
		c.workspaceTotalH = availH
		c.termSplit.Pos = termSplitPosFromHeightIn(c.desiredTermH, availH)
		c.lastSyncedTermPos = c.termSplit.Pos
	}
}

func (c *StudioController) currentDiffWidth() float32 {
	if c.workspaceTotalW > 0 {
		if c.state.Panels.DiffOpen && c.diffSplit.Pos > 0 && c.diffSplit.Pos != c.lastSyncedDiffPos {
			c.desiredDiffW = diffWidthFromSplitPosIn(c.diffSplit.Pos, c.workspaceTotalW)
			c.lastSyncedDiffPos = c.diffSplit.Pos
		}
		return c.desiredDiffW
	}
	return diffWidthFromSplitPosIn(c.diffSplit.Pos, diffSplitRefTotalW)
}

func (c *StudioController) currentTermHeight() float32 {
	if c.workspaceTotalH > 0 {
		if c.state.Panels.TerminalOpen && c.termSplit.Pos > 0 && c.termSplit.Pos != c.lastSyncedTermPos {
			c.desiredTermH = termHeightFromSplitPosIn(c.termSplit.Pos, c.workspaceTotalH)
			c.lastSyncedTermPos = c.termSplit.Pos
		}
		return c.desiredTermH
	}
	return termHeightFromSplitPosIn(c.termSplit.Pos, termSplitRefTotalH)
}

func diffSplitPosFromWidth(diffW float32) float32 {
	return diffSplitPosFromWidthIn(diffW, diffSplitRefTotalW)
}

func diffSplitPosFromWidthIn(diffW, totalW float32) float32 {
	if diffW <= 0 {
		diffW = DefaultDiffWidth
	}
	if totalW <= 0 {
		totalW = diffSplitRefTotalW
	}
	hi := maxFloat32(minCenterPaneWidth, totalW-minDiffPaneWidth)
	return clampFloat32(totalW-diffW, minCenterPaneWidth, hi)
}

func diffWidthFromSplitPosIn(pos, totalW float32) float32 {
	if pos <= 0 {
		return DefaultDiffWidth
	}
	if totalW <= 0 {
		totalW = diffSplitRefTotalW
	}
	hi := maxFloat32(minDiffPaneWidth, totalW-minCenterPaneWidth)
	return clampFloat32(totalW-pos, minDiffPaneWidth, hi)
}

func termSplitPosFromHeight(termH float32) float32 {
	return termSplitPosFromHeightIn(termH, termSplitRefTotalH)
}

func termSplitPosFromHeightIn(termH, totalH float32) float32 {
	if termH <= 0 {
		termH = DefaultTermHeight
	}
	if totalH <= 0 {
		totalH = termSplitRefTotalH
	}
	hi := maxFloat32(minChatPaneHeight, totalH-minTerminalPaneHeight)
	return clampFloat32(totalH-termH, minChatPaneHeight, hi)
}

func termHeightFromSplitPosIn(pos, totalH float32) float32 {
	if pos <= 0 {
		return DefaultTermHeight
	}
	if totalH <= 0 {
		totalH = termSplitRefTotalH
	}
	hi := maxFloat32(minTerminalPaneHeight, totalH-minChatPaneHeight)
	return clampFloat32(totalH-pos, minTerminalPaneHeight, hi)
}
