package ui

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/agentcfg"
	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/gateway"
	"embermesh/internal/quota"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

type fakeBridge struct {
	mu            sync.Mutex
	cfg           config.Config
	snap          *emapp.MeshSnapshot
	approvedIDs   []string
	aliases       map[string]string
	sessions      map[string]gateway.SessionRoutePolicy
	subs          []bridge.EventCallbacks
	localCreds    []cpa.CredentialSummary
	detectedAuths []cpa.DetectedLocalAuth
	syncLocalFn   func(provider string) ([]string, error)
	startOAuthFn  func(provider string, openBrowser bool) (*cpa.OAuthStartResult, error)
	pollOAuthFn   func(state string) (*cpa.OAuthStatusResult, error)
	submitOAuthFn func(provider, state, callbackURL string) error
	logoutFn      func() error
}

func newFakeBridge() *fakeBridge {
	cfg := config.Default()
	cfg.ThemeMode = config.ThemeModeDark
	cfg.ApproveExternalNode("peer-home")
	now := time.Now().Unix()

	snap := &emapp.MeshSnapshot{
		GatewayAddr:              "127.0.0.1:17890",
		GatewayRunning:           true,
		MeshState:                "Running",
		ThemeMode:                string(cfg.ThemeMode),
		RoutingMode:              string(cfg.RoutingMode),
		TargetNodeID:             "self",
		NodeAliases:              map[string]string{"peer-home": "Home-PC"},
		PendingComplianceNodeIDs: []string{"peer-partner"},
		Self: quota.PeerNode{
			NodeID:     "self-id",
			Hostname:   "em-work",
			IsSelf:     true,
			IsApproved: true,
			Online:     true,
			Status: &quota.NodeStatus{
				NodeID:   "self-id",
				Hostname: "em-work",
				Providers: []quota.ProviderStatus{
					{
						Provider:        "claude",
						AvailableModels: []string{"claude-opus-4-7", "claude-sonnet-4-6"},
						Windows:         []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 82, ResetAtUnix: now + 7200}},
					},
					{
						Provider:        "codex",
						AvailableModels: []string{"gpt-5.4", "gpt-5.3-codex"},
						Windows:         []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 68, ResetAtUnix: now + 5400}},
					},
					{
						Provider:        "gemini",
						AvailableModels: []string{"gemini-4-neon-high", "gemini-4-carbon"},
						Windows:         []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 91, ResetAtUnix: now + 9000}},
					},
				},
			},
		},
		Peers: []quota.PeerNode{
			{
				NodeID:     "peer-home",
				Hostname:   "em-home",
				Alias:      "Home-PC",
				IsApproved: true,
				Online:     true,
				LatencyMs:  12,
				Status: &quota.NodeStatus{
					NodeID:   "peer-home",
					Hostname: "em-home",
					Providers: []quota.ProviderStatus{
						{
							Provider:           "claude",
							AvailableForCaller: true,
							AvailableModels:    []string{"claude-sonnet-4-6"},
							Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 74, ResetAtUnix: now + 3600}},
						},
					},
				},
			},
			{
				NodeID:     "peer-partner",
				Hostname:   "em-alex",
				IsPartner:  true,
				IsApproved: false,
				Online:     true,
				LatencyMs:  28,
				Status: &quota.NodeStatus{
					NodeID:   "peer-partner",
					Hostname: "em-alex",
					Providers: []quota.ProviderStatus{
						{
							Provider:           "claude",
							AvailableForCaller: true,
							AvailableModels:    []string{"claude-opus-4-7"},
							Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 55, ResetAtUnix: now + 1800}},
						},
					},
				},
			},
		},
	}

	return &fakeBridge{
		cfg:      cfg,
		snap:     snap,
		aliases:  map[string]string{"peer-home": "Home-PC"},
		sessions: map[string]gateway.SessionRoutePolicy{},
	}
}

func (f *fakeBridge) GatewayBaseURL() string         { return "http://127.0.0.1:17890" }
func (f *fakeBridge) HasActiveBorrowedStreams() bool { return false }
func (f *fakeBridge) Close() error                   { return nil }
func (f *fakeBridge) GetConfig() config.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg.Clone()
}
func (f *fakeBridge) GetMeshSnapshot() (*emapp.MeshSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *f.snap
	return &cp, nil
}
func (f *fakeBridge) RefreshMesh() (*emapp.MeshSnapshot, error)                   { return f.GetMeshSnapshot() }
func (f *fakeBridge) SetRoutingPolicy(string, string, bool) error                 { return nil }
func (f *fakeBridge) SetUnifiedRoutingPolicy(string, string, bool) error          { return nil }
func (f *fakeBridge) SetProviderRoutingPolicy(string, string, string, bool) error { return nil }
func (f *fakeBridge) ClearProviderRoutingPolicy(string) error                     { return nil }
func (f *fakeBridge) PatchHostPolicy(patch emapp.HostPolicyPatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if patch.LendingMode != nil {
		f.cfg.LendingMode = config.LendingMode(*patch.LendingMode)
	}
	if patch.ReservePrimaryPct != nil {
		f.cfg.ReservePrimaryPct = *patch.ReservePrimaryPct
	}
	f.cfg.Normalize()
	return nil
}
func (f *fakeBridge) KillBorrowedStreams() (int, error)                  { return 0, nil }
func (f *fakeBridge) SetPeerBlocked(string, bool) error                  { return nil }
func (f *fakeBridge) UpdateNetworkConfig(emapp.NetworkConfigInput) error { return nil }
func (f *fakeBridge) StartTailscaleLogin(bool) (string, error)           { return "", nil }
func (f *fakeBridge) LogoutTailscale() error {
	f.mu.Lock()
	fn := f.logoutFn
	f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}
func (f *fakeBridge) ListLocalCredentials() ([]cpa.CredentialSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cpa.CredentialSummary(nil), f.localCreds...), nil
}
func (f *fakeBridge) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cpa.DetectedLocalAuth(nil), f.detectedAuths...), nil
}
func (f *fakeBridge) SyncLocalCredentials(provider string) ([]string, error) {
	f.mu.Lock()
	fn := f.syncLocalFn
	f.mu.Unlock()
	if fn != nil {
		return fn(provider)
	}
	return nil, nil
}
func (f *fakeBridge) RemoveLocalCredential(string) error { return nil }
func (f *fakeBridge) StartProviderOAuth(provider string, openBrowser bool) (*cpa.OAuthStartResult, error) {
	f.mu.Lock()
	fn := f.startOAuthFn
	f.mu.Unlock()
	if fn != nil {
		return fn(provider, openBrowser)
	}
	return nil, nil
}
func (f *fakeBridge) PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error) {
	f.mu.Lock()
	fn := f.pollOAuthFn
	f.mu.Unlock()
	if fn != nil {
		return fn(state)
	}
	return nil, nil
}
func (f *fakeBridge) SubmitProviderOAuthCallback(provider, state, callbackURL string) error {
	f.mu.Lock()
	fn := f.submitOAuthFn
	f.mu.Unlock()
	if fn != nil {
		return fn(provider, state, callbackURL)
	}
	return nil
}
func (f *fakeBridge) GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error) { return nil, nil }
func (f *fakeBridge) ApplyAgentConfig(string) (*agentcfg.ApplyResult, error)   { return nil, nil }
func (f *fakeBridge) DeleteSessionRoute(id string) error {
	f.mu.Lock()
	delete(f.sessions, id)
	f.mu.Unlock()
	return nil
}
func (f *fakeBridge) ListSessionRoutes() ([]gateway.SessionRoutePolicy, error) { return nil, nil }
func (f *fakeBridge) CancelSessionStreams(string) int                          { return 0 }

func (f *fakeBridge) SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error) {
	f.mu.Lock()
	f.sessions[pol.SessionID] = pol
	f.mu.Unlock()
	return pol, nil
}

func (f *fakeBridge) SetThemeMode(mode string) error {
	f.mu.Lock()
	f.cfg.ThemeMode = config.ThemeMode(mode)
	f.snap.ThemeMode = mode
	f.mu.Unlock()
	return nil
}

func (f *fakeBridge) ApproveExternalNodes(nodeIDs []string) error {
	f.mu.Lock()
	f.approvedIDs = append(f.approvedIDs, nodeIDs...)
	for i := range f.snap.Peers {
		for _, id := range nodeIDs {
			if f.snap.Peers[i].NodeID == id {
				f.snap.Peers[i].IsApproved = true
			}
		}
	}
	f.snap.PendingComplianceNodeIDs = nil
	f.mu.Unlock()
	return nil
}

func (f *fakeBridge) SetNodeAlias(nodeID, alias string) error {
	f.mu.Lock()
	f.aliases[nodeID] = alias
	if f.snap.NodeAliases == nil {
		f.snap.NodeAliases = map[string]string{}
	}
	f.snap.NodeAliases[nodeID] = alias
	for i := range f.snap.Peers {
		if f.snap.Peers[i].NodeID == nodeID {
			f.snap.Peers[i].Alias = alias
		}
	}
	f.mu.Unlock()
	return nil
}

func (f *fakeBridge) Subscribe(cb bridge.EventCallbacks) func() {
	f.mu.Lock()
	f.subs = append(f.subs, cb)
	f.mu.Unlock()
	return func() {}
}

func openHeadlessStudioRaw(t *testing.T, br *fakeBridge, st *store.Store, hooks StudioHooks) (*StudioController, *vapp.Driver) {
	t.Helper()
	ctrl := NewStudioController(br, st, hooks)
	if ctrl.settingsHost != nil {
		ctrl.settingsHost.SetOpenURL(func(string) error { return nil })
	}
	t.Cleanup(ctrl.Close)

	page := ui.NewPage(ctrl.PageConfig())
	driver, err := vapp.NewDriver(ctrl.ConfigurePage(page, ctrl.AttachWindowSync(vapp.Config{
		Title:  StudioWindowTitle,
		Width:  1280,
		Height: 800,
	})), nil)
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}
	t.Cleanup(driver.Close)
	_ = driver.Pump()
	return ctrl, driver
}

func openHeadlessStudio(t *testing.T, br *fakeBridge, st *store.Store, hooks StudioHooks) (*StudioController, *vapp.Driver) {
	t.Helper()
	if st != nil && !st.Preferences().AgentRailInitialized && len(st.ListThreads("")) == 0 && len(st.ListCustomAgents()) == 0 {
		_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
			p.AgentRailInitialized = true
			p.EnabledAgentKinds = []string{"claude", "codex", "antigravity"}
		})
	}
	return openHeadlessStudioRaw(t, br, st, hooks)
}

func studioHasText(driver *vapp.Driver, sub string) bool {
	_ = driver.Pump()
	snap := driver.Snapshot()
	for _, lbl := range snap.Labels {
		if strings.Contains(lbl.Value, sub) {
			return true
		}
	}
	for _, txt := range snap.Texts {
		if strings.Contains(txt.Value, sub) {
			return true
		}
	}
	return false
}

func studioClickHit(t *testing.T, driver *vapp.Driver, substr string) {
	t.Helper()
	_ = driver.Pump()
	for _, hit := range driver.Snapshot().Hits {
		if strings.Contains(hit.Label, substr) {
			b := hit.Bounds
			if err := driver.Click(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
				t.Fatalf("click %q failed: %v", hit.Label, err)
			}
			_ = driver.Pump()
			return
		}
	}
	var avail []string
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label != "" {
			avail = append(avail, hit.Label)
		}
	}
	t.Fatalf("no hit matching %q; available: %v", substr, avail)
}

func waitStudio(t *testing.T, driver *vapp.Driver, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = driver.Pump()
		if cond() {
			_ = driver.Pump()
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestStudioHeadlessAgentRailProjectGroupingAndDraftBranchFlow(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	projDir := t.TempDir()
	proj, err := st.UpsertProject(store.Project{
		Name:          "demo-app",
		Path:          projDir,
		IsGitRepo:     true,
		DefaultBranch: "main",
		HasCommits:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "claude",
		Title:         "Claude重构任务",
		BaseBranch:    "main",
		WorkBranch:    "ember/claude-a1b2",
		WorkspaceMode: store.WorkspaceModeWorktree,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertThread(store.ThreadMeta{
		ProjectID:     proj.ID,
		AgentKind:     "codex",
		Title:         "Codex性能优化",
		BaseBranch:    "main",
		WorkspaceMode: store.WorkspaceModeDirect,
	}); err != nil {
		t.Fatal(err)
	}

	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{
		ListBranches: func(string) []string {
			return []string{"main", "feat/workbench", "release/v0.2"}
		},
	})

	// Projects & threads are shared across all Agents: both Claude and Codex threads are visible together.
	if !studioHasText(driver, "Claude重构任务") || !studioHasText(driver, "Codex性能优化") {
		t.Fatal("expected both Claude and Codex threads visible together in shared project sidebar")
	}

	// Clicking a Codex thread while Claude is active automatically switches ActiveAgentKind to codex.
	studioClickHit(t, driver, "会话 Codex性能优化")
	if ctrl.State().ActiveAgentKind != "codex" {
		t.Fatalf("expected ActiveAgentKind=codex after selecting Codex thread, got %q", ctrl.State().ActiveAgentKind)
	}

	// Switching Agent rail back to Claude keeps all shared threads visible and preserves project context.
	studioClickHit(t, driver, "Agent Claude Code")
	if !studioHasText(driver, "Claude重构任务") || !studioHasText(driver, "Codex性能优化") {
		t.Fatal("expected all shared threads to remain visible after switching Agent rail")
	}
	if ctrl.State().Draft.ProjectID != proj.ID {
		t.Fatalf("expected project context %q preserved when switching Agent, got %q", proj.ID, ctrl.State().Draft.ProjectID)
	}

	// Switch Agent rail to Codex and click "新建对话" to verify direct Draft New Chat page + branch switch.
	studioClickHit(t, driver, "Agent Codex")
	studioClickHit(t, driver, "新建对话")
	if !studioHasText(driver, "Codex 已就绪") {
		t.Fatal("expected direct Draft New Chat welcome view")
	}
	studioClickHit(t, driver, "选择基线分支")
	studioClickHit(t, driver, "选用分支 feat/workbench")
	if ctrl.State().Draft.BaseBranch != "feat/workbench" {
		t.Fatalf("expected Draft BaseBranch=feat/workbench, got %q", ctrl.State().Draft.BaseBranch)
	}

	// Add a new local project via "+ 项目" dialog and verify async sync to sidebar & draft selector.
	newProjDir := t.TempDir()
	studioClickHit(t, driver, "新建项目")
	ctrl.State().NewProj.Name = "second-repo"
	ctrl.State().NewProj.Path = newProjDir
	studioClickHit(t, driver, "确认添加")
	waitStudio(t, driver, func() bool {
		return !ctrl.State().NewProj.Busy && !ctrl.State().Overlays.ShowNewProjectDlg
	}, "async project creation completed")
	if !studioHasText(driver, "second-repo") {
		t.Fatal("expected newly added project second-repo visible in sidebar")
	}

	// Theme toggle persists to bridge.
	studioClickHit(t, driver, "切换深浅外观")
	waitStudio(t, driver, func() bool {
		return br.GetConfig().ThemeMode != config.ThemeModeDark
	}, "theme switch persisted to bridge")
}

func TestStudioHeadlessUnifiedComputeSelectorRenameAndCompliance(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	// 1. Open Unified Compute Selector popover.
	studioClickHit(t, driver, "选择算力节点与模型")
	if !studioHasText(driver, "Home-PC") || !studioHasText(driver, "临期优先") {
		t.Fatal("expected Home-PC and Smart Burn in compute selector popover")
	}

	// 2. Inline rename Home-PC -> Lab-Mac.
	studioClickHit(t, driver, "重命名节点 peer-home")
	ctrl.State().Overlays.EditingAliasInput = "Lab-Mac"
	studioClickHit(t, driver, "保存")
	waitStudio(t, driver, func() bool {
		s, _ := br.GetMeshSnapshot()
		return s.NodeAliases["peer-home"] == "Lab-Mac"
	}, "node alias updated via bridge")

	// 3. Toggle strict manual vs failover, Smart Burn (stays open), and clicking failover from Smart Burn.
	studioClickHit(t, driver, "切换自动转移")
	if ctrl.State().Draft.RouteScope != "manual" {
		t.Fatalf("expected Draft.RouteScope=manual after toggling failover off, got %q", ctrl.State().Draft.RouteScope)
	}
	studioClickHit(t, driver, "临期优先策略")
	if ctrl.State().Draft.RouteScope != "smart_burn" {
		t.Fatalf("expected Draft.RouteScope=smart_burn, got %q", ctrl.State().Draft.RouteScope)
	}
	if !ctrl.State().Overlays.ShowComputePopover {
		t.Fatal("clicking Smart Burn must keep the compute popover open")
	}
	// Clicking failover while in Smart Burn switches cleanly to pinned-node failover (never dead/unclickable).
	studioClickHit(t, driver, "切换自动转移")
	if ctrl.State().Draft.RouteScope != "failover" {
		t.Fatalf("expected Draft.RouteScope=failover after clicking failover from smart_burn, got %q", ctrl.State().Draft.RouteScope)
	}

	// 4. Selecting unapproved partner node (popover is still open) opens Compliance Confirmation modal.
	studioClickHit(t, driver, "选择模型 peer-partner claude-opus-4-7")
	if ctrl.State().Overlays.PendingCompliance == nil || ctrl.State().Overlays.PendingCompliance.SingleNode.NodeID != "peer-partner" {
		t.Fatalf("expected compliance modal for peer-partner, got %+v", ctrl.State().Overlays.PendingCompliance)
	}
	studioClickHit(t, driver, "确认并切换")
	waitStudio(t, driver, func() bool {
		return ctrl.State().Draft.TargetNodeID == "peer-partner" && ctrl.State().Draft.Model == "claude-opus-4-7"
	}, "compliance approval and route binding")
}

func studioHitBounds(t *testing.T, driver *vapp.Driver, substr string) gfx.Rect {
	t.Helper()
	_ = driver.Pump()
	for _, hit := range driver.Snapshot().Hits {
		if strings.Contains(hit.Label, substr) {
			return hit.Bounds
		}
	}
	t.Fatalf("hit %q not found", substr)
	return gfx.Rect{}
}

func TestStudioHeadlessComputeEffortSubPaneDoubleClickNoPanic(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	studioClickHit(t, driver, "选择算力节点与模型")
	before := studioHitBounds(t, driver, "选择模型 self claude-opus-4-7")

	// 1st click expands right-side Thinking Effort sub-list without shifting or widening the left pane.
	studioClickHit(t, driver, "选择模型 self claude-opus-4-7")
	if !ctrl.State().Overlays.ShowComputePopover || !ctrl.State().Overlays.ComputeEffortSubOpen {
		t.Fatal("expected right-side effort sub-list expanded after 1st click")
	}
	if !studioHasText(driver, "思考强度") {
		t.Fatal("expected 思考强度 sub-list visible in popover")
	}
	expanded := studioHitBounds(t, driver, "选择模型 self claude-opus-4-7")
	if expanded.X != before.X || expanded.Width != before.Width {
		t.Fatalf("left model pane shifted/resized on expand: before=(x=%.1f w=%.1f) after=(x=%.1f w=%.1f)",
			before.X, before.Width, expanded.X, expanded.Width)
	}
	effRect := studioHitBounds(t, driver, "思考强度 max")
	if effRect.X <= expanded.X+expanded.Width || effRect.Width < 120 {
		t.Fatalf("right effort sub-pane misaligned or clipped: model=%+v effort=%+v", expanded, effRect)
	}

	// 2nd click collapses right-side sub-list mid-frame without nil-pointer panic.
	studioClickHit(t, driver, "选择模型 self claude-opus-4-7")
	if !ctrl.State().Overlays.ShowComputePopover || ctrl.State().Overlays.ComputeEffortSubOpen {
		t.Fatal("expected right-side effort sub-list collapsed after 2nd click while popover remains open")
	}
	collapsed := studioHitBounds(t, driver, "选择模型 self claude-opus-4-7")
	if collapsed.X != before.X || collapsed.Width != before.Width {
		t.Fatalf("left model pane shifted/resized on collapse: before=(x=%.1f w=%.1f) after=(x=%.1f w=%.1f)",
			before.X, before.Width, collapsed.X, collapsed.Width)
	}

	// 3rd click re-expands sub-list, collapsing the node card collapses both node and sub-list cleanly.
	studioClickHit(t, driver, "选择模型 self claude-opus-4-7")
	studioClickHit(t, driver, "折叠节点 self")
	if !ctrl.State().CollapsedComputeNodes["self"] || ctrl.State().Overlays.ComputeEffortSubOpen {
		t.Fatalf("expected self node collapsed and effort sub-list closed, got collapsed=%v subOpen=%v",
			ctrl.State().CollapsedComputeNodes["self"], ctrl.State().Overlays.ComputeEffortSubOpen)
	}
	// Expand self node back, expand effort sub-list, then selecting an effort closes the popover cleanly.
	studioClickHit(t, driver, "折叠节点 self")
	if ctrl.State().CollapsedComputeNodes["self"] {
		t.Fatal("expected self node expanded after 2nd toggle click")
	}
	studioClickHit(t, driver, "选择模型 self claude-opus-4-7")
	studioClickHit(t, driver, "思考强度 max")
	if ctrl.State().Overlays.ShowComputePopover || ctrl.State().Draft.Effort != "max" {
		t.Fatalf("expected popover closed with Effort=max, got open=%v effort=%q", ctrl.State().Overlays.ShowComputePopover, ctrl.State().Draft.Effort)
	}
}

func TestStudioHeadlessSendWithoutProjectCreatesGeneralChat(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	if len(ctrl.State().Projects) != 0 || ctrl.State().Draft.ProjectID != "" {
		t.Fatalf("expected clean state without projects, got projects=%d draftProj=%q", len(ctrl.State().Projects), ctrl.State().Draft.ProjectID)
	}
	ctrl.State().Composer.Text = "你好"
	studioClickHit(t, driver, "发送消息")

	if ctrl.State().ActiveThreadID == "" {
		t.Fatalf("expected general thread created without selecting a project, toast=%q", ctrl.State().ToastText)
	}
	th := ctrl.State().activeThread()
	if th == nil || th.ProjectID != "" || th.WorkspaceMode != store.WorkspaceModeDirect {
		t.Fatalf("unexpected general chat thread: %+v", th)
	}
	if !studioHasText(driver, "自由对话") {
		t.Fatal("expected 自由对话 visible in workspace/sidebar")
	}
}

func TestStudioHeadlessStreamingAndThinkingIndicators(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	ctrl.State().Composer.Text = "你好呀"
	studioClickHit(t, driver, "发送消息")
	tid := ctrl.State().ActiveThreadID
	if tid == "" {
		t.Fatal("expected thread created")
	}

	// 1. Connecting/starting phase before EventTurnStart.
	ctrl.PostUI(func() {
		ctrl.State().RunningThreads[tid] = true
	})
	if !studioHasText(driver, "正在连接并思考…") {
		t.Fatal("expected connecting indicator before EventTurnStart")
	}

	// 2. Live thinking phase with auto-expanded thinking content.
	msg := &ChatMessage{
		TurnID:           "turn_1",
		Role:             "assistant",
		Streaming:        true,
		Thinking:         "先分析用户的意图",
		ThinkingKind:     "text",
		ThinkingExpanded: true,
	}
	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[tid] = append(ctrl.State().MessagesByThread[tid], msg)
	})
	if !studioHasText(driver, "思考中…") || !studioHasText(driver, "先分析用户的意图") {
		t.Fatal("expected live thinking indicator and expanded thinking text")
	}

	// 3. Reply streaming phase collapses thinking to 已思考 and shows 正在生成….
	ctrl.PostUI(func() {
		msg.ThinkingExpanded = false
		msg.ThinkingDurationMs = 1800
		msg.Text = "你好！我可以帮你写代码。"
	})
	if !studioHasText(driver, "已思考 · 1.8s") || !studioHasText(driver, "正在生成…") {
		t.Fatal("expected collapsed thought duration and streaming reply indicator")
	}
}

func TestStudioHeadlessTopBarMeshPillFixedAcrossAgents(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	measure := func(kind, wantName string) gfx.Rect {
		ctrl.PostUI(func() {
			ctrl.State().ActiveAgentKind = kind
		})
		if !studioHasText(driver, wantName) {
			t.Fatalf("expected active agent name %q visible in top bar", wantName)
		}
		return studioHitBounds(t, driver, "打开网络与节点配对设置")
	}

	bClaude := measure("claude", "Claude Code")
	bCodex := measure("codex", "Codex")
	bAgy := measure("antigravity", "Antigravity")

	if bClaude.X != bCodex.X || bClaude.X != bAgy.X || bClaude.Width != bCodex.Width || bClaude.Width != bAgy.Width {
		t.Fatalf("top bar Mesh pill shifted across agents: claude=%+v codex=%+v antigravity=%+v", bClaude, bCodex, bAgy)
	}

	// Also verify right-side lending caption length changes do not shift the center Mesh pill.
	ctrl.PostUI(func() {
		ctrl.State().Config.LendingMode = config.LendingModeSharedWithReserve
		ctrl.State().Config.ReservePrimaryPct = 20
	})
	bLending := studioHitBounds(t, driver, "打开网络与节点配对设置")
	if bLending.X != bClaude.X || bLending.Width != bClaude.Width {
		t.Fatalf("top bar Mesh pill shifted when lending caption changed: before=%+v after=%+v", bClaude, bLending)
	}

	// Clicking the center Mesh pill opens the Network & Peer Pairing settings modal directly.
	studioClickHit(t, driver, "打开网络与节点配对设置")
	if !ctrl.State().Overlays.ShowSettingsModal || ctrl.State().Overlays.SettingsTab != SettingsTabNetwork {
		t.Fatalf("expected Mesh pill click to open Network settings, got show=%v tab=%v", ctrl.State().Overlays.ShowSettingsModal, ctrl.State().Overlays.SettingsTab)
	}
}

func TestStudioHeadlessSidebarThreadRowNoQuotaAndStatus(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	th, err := st.UpsertThread(store.ThreadMeta{
		ID:            "th_peer_1",
		AgentKind:     "claude",
		Title:         "重构路由模块",
		WorkspaceMode: store.WorkspaceModeDirect,
		RouteScope:    "manual",
		TargetNodeID:  "peer-home",
		Model:         "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TouchThread(th.ID, now-5*60); err != nil {
		t.Fatal(err)
	}

	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	if !studioHasText(driver, "重构路由模块") || !studioHasText(driver, "5m") || !studioHasText(driver, "Home-PC") {
		t.Fatal("expected thread title, relative time (5m), and node label (Home-PC) in sidebar")
	}
	// Peer-home Claude quota is 74%, which must NOT appear on sidebar thread rows.
	if studioHasText(driver, "74%") {
		t.Fatal("sidebar thread row must not display quota percentage")
	}

	// Verify live sidebar activity labels: thinking -> running tool -> pending approval -> streaming -> unread done -> idle model.
	if !studioHasText(driver, "Claude Sonnet 4.6") {
		t.Fatal("expected idle sidebar row to display formatted model label beside node name")
	}
	t0 := time.Now()
	liveMsg := &ChatMessage{TurnID: "turn_act", Role: "assistant", Streaming: true, StartedAt: t0}
	ctrl.PostUI(func() {
		ctrl.State().RunningThreads[th.ID] = true
		ctrl.State().MessagesByThread[th.ID] = []*ChatMessage{liveMsg}
	})
	if !studioHasText(driver, "思考中") {
		t.Fatal("expected 思考中 activity label while running")
	}
	ctrl.PostUI(func() {
		liveMsg.UpsertToolStart(ToolCardItem{Key: "sh1", ToolKind: "shell", ToolName: "run_command", InputSummary: "ls"}, t0)
	})
	if !studioHasText(driver, "运行命令中") {
		t.Fatal("expected 运行命令中 activity label while shell tool runs")
	}
	ctrl.PostUI(func() {
		liveMsg.Permissions = []PermissionCardItem{{RequestID: "perm1", ToolName: "run_command"}}
	})
	if !studioHasText(driver, "待审批") {
		t.Fatal("expected 待审批 activity label while permission is pending")
	}
	ctrl.PostUI(func() {
		liveMsg.Permissions[0].Resolved = true
		liveMsg.Permissions[0].Allowed = true
		liveMsg.CompleteToolResult("sh1", false, "ok", 50, t0.Add(time.Second))
		liveMsg.AppendTextDelta("重构完成", t0.Add(2*time.Second))
	})
	if !studioHasText(driver, "生成回复中") {
		t.Fatal("expected 生成回复中 activity label while streaming text")
	}
	ctrl.PostUI(func() {
		liveMsg.FinalizeSegments(t0.Add(3 * time.Second))
		ctrl.State().RunningThreads[th.ID] = false
		ctrl.State().UnreadThreads[th.ID] = true
	})
	if !studioHasText(driver, "已完成") {
		t.Fatal("expected 已完成 activity label for unread completed thread")
	}
	if !ctrl.State().agentHasUnreadThread("claude") {
		t.Fatal("expected claude agent to report unread completed thread")
	}

	// Opening the thread marks it read and clears the unread dot.
	rowBounds := studioHitBounds(t, driver, "会话 重构路由模块")
	if rowBounds.Height < 40 || rowBounds.Width < 120 {
		t.Fatalf("unexpected stacked thread row bounds: %+v", rowBounds)
	}
	studioClickHit(t, driver, "会话 重构路由模块")
	if ctrl.State().UnreadThreads[th.ID] || ctrl.State().agentHasUnreadThread("claude") {
		t.Fatal("expected opening thread to clear unread completion highlight dot")
	}
}

func TestStudioHeadlessToolTimelineCleanSummaryAndExpand(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	ctrl.State().Composer.Text = "写个密码生成器并运行"
	studioClickHit(t, driver, "发送消息")
	tid := ctrl.State().ActiveThreadID

	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[tid] = append(ctrl.State().MessagesByThread[tid], &ChatMessage{
			TurnID: "turn_tools",
			Role:   "assistant",
			Tools: []ToolCardItem{
				{
					Key:          "c_write",
					ToolKind:     "write",
					ToolName:     "File password_gen.py",
					InputSummary: "password_gen.py",
					RawInput:     "password_gen.py\n\nimport secrets",
					Done:         true,
					DurationMs:   120,
				},
				{
					Key:           "c_shell",
					ToolKind:      "shell",
					ToolName:      "run_command",
					InputSummary:  "python password_gen.py -n 3 -l 12",
					RawInput:      "$ python password_gen.py -n 3 -l 12",
					OutputPreview: "ModuleNotFoundError: no module",
					Done:          true,
					IsError:       true,
					DurationMs:    340,
				},
			},
		})
	})

	if !studioHasText(driver, "写入") || !studioHasText(driver, "password_gen.py") || !studioHasText(driver, "运行") {
		t.Fatal("expected clean tool verbs and targets in timeline")
	}
	// Click to expand the failed shell tool and verify structured input + error output appear.
	studioClickHit(t, driver, "工具调用 c_shell")
	if !studioHasText(driver, "错误输出") || !studioHasText(driver, "ModuleNotFoundError") {
		t.Fatal("expected expanded tool detail drawer with error output")
	}
}

func TestStudioHeadlessProjectDialogBrowseFolderPicker(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	pickedDir := t.TempDir()
	var pickCalls int
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{
		PickDirectory: func(title, initialDir string) (string, error) {
			pickCalls++
			if pickCalls == 1 {
				return "", vapp.ErrCanceled
			}
			return pickedDir, nil
		},
	})

	studioClickHit(t, driver, "新建项目")
	// 1st browse: user cancels OS dialog -> no error shown, path stays empty.
	studioClickHit(t, driver, "选择项目目录")
	waitStudio(t, driver, func() bool { return !ctrl.State().NewProj.Picking && pickCalls == 1 }, "first picker cancel")
	if ctrl.State().NewProj.Error != "" || ctrl.State().NewProj.Path != "" {
		t.Fatalf("expected clean state after cancel, got err=%q path=%q", ctrl.State().NewProj.Error, ctrl.State().NewProj.Path)
	}

	// 2nd browse: user picks folder -> fills path and auto-fills project name.
	studioClickHit(t, driver, "选择项目目录")
	waitStudio(t, driver, func() bool { return ctrl.State().NewProj.Path == pickedDir }, "picked folder populated")
	if ctrl.State().NewProj.Name == "" {
		t.Fatal("expected project name auto-filled from picked directory basename")
	}
}

func TestStudioHeadlessSidebarThreadHoverMenuRenamePinFork(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	older, err := st.UpsertThread(store.ThreadMeta{ID: "th_old", AgentKind: "codex", Title: "老会话", Model: "gpt-5.4"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.TouchThread(older.ID, now-3600)
	newer, err := st.UpsertThread(store.ThreadMeta{ID: "th_new", AgentKind: "codex", Title: "新会话", Model: "gpt-5.4"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.TouchThread(newer.ID, now-60)

	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	// Before hovering, action buttons must stay hidden.
	for _, h := range driver.Snapshot().Hits {
		if strings.Contains(h.Label, "更多操作 老会话") || strings.Contains(h.Label, "删除会话 老会话") {
			t.Fatalf("expected hover actions hidden initially, found %q", h.Label)
		}
	}

	// Hover over 老会话 -> reveals ··· and × buttons.
	b := studioHitBounds(t, driver, "会话 老会话")
	if err := driver.Move(b.X+24, b.Y+b.Height/2); err != nil {
		t.Fatalf("driver.Move failed: %v", err)
	}
	_ = driver.Pump()
	studioClickHit(t, driver, "更多操作 老会话")
	if !studioHasText(driver, "重命名") || !studioHasText(driver, "置顶会话") || !studioHasText(driver, "Fork 会话") {
		t.Fatal("expected thread action menu items visible")
	}

	// Pin via menu -> older thread jumps to top.
	studioClickHit(t, driver, "置顶会话")
	if len(ctrl.State().Threads) != 2 || ctrl.State().Threads[0].ID != older.ID || !ctrl.State().Threads[0].Pinned {
		t.Fatalf("expected older thread pinned to top, got %+v", ctrl.State().Threads)
	}

	// Rename inline via menu + save check button.
	ctrl.PostUI(func() {
		ctrl.startRenameThread(ctrl.State().Threads[0])
		ctrl.State().Overlays.RenameThreadInput = "已改名会话"
	})
	studioClickHit(t, driver, "保存会话重命名 "+older.ID)
	if ctrl.State().Threads[0].Title != "已改名会话" {
		t.Fatalf("expected renamed title, got %q", ctrl.State().Threads[0].Title)
	}

	// Fork thread -> creates copy and selects it.
	ctrl.PostUI(func() { ctrl.forkThread(ctrl.State().Threads[0]) })
	_ = driver.Pump()
	if len(ctrl.State().Threads) != 3 || ctrl.State().ActiveThreadID == older.ID {
		t.Fatalf("expected 3 threads and forked thread selected, got len=%d active=%s", len(ctrl.State().Threads), ctrl.State().ActiveThreadID)
	}
}

func TestStudioHeadlessPermissionAllowDisappearsAndShowsProgress(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	ctrl.State().Composer.Text = "检查 C 盘容量"
	studioClickHit(t, driver, "发送消息")
	tid := ctrl.State().ActiveThreadID

	msg := &ChatMessage{
		TurnID:    "turn_perm",
		Role:      "assistant",
		Streaming: true,
		Tools: []ToolCardItem{{
			Key:          "c_vol",
			ToolKind:     "shell",
			ToolName:     "run_command",
			InputSummary: "Get-Volume -DriveLetter C",
		}},
		Permissions: []PermissionCardItem{{
			RequestID:     "req_vol_1",
			ToolName:      "Get-Volume -DriveLetter C",
			CommandOrPath: "$ Get-Volume -DriveLetter C",
		}},
	}
	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[tid] = append(ctrl.State().MessagesByThread[tid], msg)
	})
	if !studioHasText(driver, "请求执行命令") || !studioHasText(driver, "允许一次") {
		t.Fatal("expected pending permission card visible before approval")
	}

	// Approving removes the card immediately without duplicating the running tool row.
	studioClickHit(t, driver, "允许一次 req_vol_1")
	if studioHasText(driver, "请求执行命令") || studioHasText(driver, "已允许执行") {
		t.Fatal("expected approved permission card to disappear cleanly")
	}
	if studioHasText(driver, "运行中 ·") {
		t.Fatal("must not duplicate running status line when tool timeline already shows running tool")
	}

	// Once tool finishes while still streaming, show reply-synthesis progress and hide attribution footer until done.
	ctrl.PostUI(func() {
		msg.Tools[0].Done = true
		msg.Tools[0].DurationMs = 6000
		msg.Attribution = &QuotaAttributionBadge{PrimaryModel: "gemini-3.1-flash-lite", RequestCount: 1, TotalDurationMs: 1700, LatestRemainingPct: -1}
	})
	if !studioHasText(driver, "正在思考并整理回复…") {
		t.Fatal("expected post-tool thinking/synthesis progress indicator before reply text arrives")
	}
	if studioHasText(driver, "1次请求") {
		t.Fatal("attribution footer must stay hidden while turn is still streaming")
	}
	ctrl.PostUI(func() {
		msg.Streaming = false
		msg.Attribution.PrimaryModel = "gemini-4-neon"
	})
	if !studioHasText(driver, "Gemini 4 Neon") || !studioHasText(driver, "1次请求") {
		t.Fatal("expected attribution footer visible once turn completes")
	}
}

func TestStudioHeadlessInterleavedTurnSegmentsOrderAndReplay(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	ctrl.State().Composer.Text = "排查并修复配置"
	studioClickHit(t, driver, "发送消息")
	tid := ctrl.State().ActiveThreadID

	t0 := time.Now()
	msg := &ChatMessage{TurnID: "turn_interleaved", Role: "assistant", Streaming: true, StartedAt: t0}
	msg.AppendThinkingDelta("text", "先检查配置文件", t0)
	msg.UpsertToolStart(ToolCardItem{Key: "t1", ToolKind: "read", ToolName: "read_file", InputSummary: "config.yaml"}, t0.Add(time.Second))
	msg.CompleteToolResult("t1", false, "ok", 120, t0.Add(2*time.Second))
	msg.AppendTextDelta("我看到配置里有旧字段，接下来我运行测试确认。", t0.Add(3*time.Second))
	msg.AppendThinkingDelta("text", "准备执行单元测试", t0.Add(4*time.Second))
	msg.UpsertToolStart(ToolCardItem{Key: "t2", ToolKind: "shell", ToolName: "run_command", InputSummary: "go test ./..."}, t0.Add(5*time.Second))
	msg.CompleteToolResult("t2", false, "PASS", 340, t0.Add(6*time.Second))
	msg.AppendTextDelta("全部修复并验证通过。", t0.Add(7*time.Second))
	msg.FinalizeSegments(t0.Add(8 * time.Second))

	if len(msg.Segments) != 6 {
		t.Fatalf("expected 6 interleaved segments, got %d: %+v", len(msg.Segments), msg.Segments)
	}

	ctrl.PostUI(func() {
		ctrl.State().MessagesByThread[tid] = append(ctrl.State().MessagesByThread[tid], msg)
	})
	// Finished interleaved work groups auto-collapse while keeping intermediate & final prose visible.
	bGrp1 := studioHitBounds(t, driver, "展开执行过程 turn_interleaved_0")
	bGrp2 := studioHitBounds(t, driver, "展开执行过程 turn_interleaved_3")
	if !(bGrp1.Y < bGrp2.Y) {
		t.Fatalf("expected folded group 1 above group 2, got grp1=%.1f grp2=%.1f", bGrp1.Y, bGrp2.Y)
	}
	if !studioHasText(driver, "我看到配置里有旧字段") || !studioHasText(driver, "全部修复并验证通过") {
		t.Fatal("expected both intermediate prose and final reply rendered")
	}

	// Expanding both groups reveals inner thinking & tool rows in strict chronological order.
	studioClickHit(t, driver, "展开执行过程 turn_interleaved_0")
	studioClickHit(t, driver, "展开执行过程 turn_interleaved_3")
	bThink1 := studioHitBounds(t, driver, "展开思考过程 turn_interleaved_0")
	bTool1 := studioHitBounds(t, driver, "工具调用 t1")
	bThink2 := studioHitBounds(t, driver, "展开思考过程 turn_interleaved_3")
	bTool2 := studioHitBounds(t, driver, "工具调用 t2")
	if !(bThink1.Y < bTool1.Y && bTool1.Y < bThink2.Y && bThink2.Y < bTool2.Y) {
		t.Fatalf("expected strictly increasing Y order, got think1=%.1f tool1=%.1f think2=%.1f tool2=%.1f", bThink1.Y, bTool1.Y, bThink2.Y, bTool2.Y)
	}
	// Clicking collapse header folds the group back.
	studioClickHit(t, driver, "收起执行过程 turn_interleaved_0")
	_ = studioHitBounds(t, driver, "展开执行过程 turn_interleaved_0")

	// Verify persistence round-trip preserves exact 6-segment order.
	raw, _ := json.Marshal(StoredAssistantMessage{Segments: msg.SnapshotSegments()})
	replayed := ReplayStoredEvents([]store.StoredEvent{{Type: "assistant_message", TurnID: "turn_interleaved", Payload: raw}})
	if len(replayed) != 1 || len(replayed[0].Segments) != 6 || replayed[0].Segments[2].Text != "我看到配置里有旧字段，接下来我运行测试确认。" || replayed[0].Segments[5].Text != "全部修复并验证通过。" {
		t.Fatalf("unexpected replayed interleaved segments: %+v", replayed)
	}

	// Regression: late coalesced update to an earlier thinking segment must NOT re-expand it,
	// and CloneForFork must strip active streaming/pending permissions.
	live := &ChatMessage{TurnID: "turn_live", Role: "assistant", Streaming: true, StartedAt: t0}
	live.AppendThinkingDelta("text", "第一段思考", t0)
	live.UpsertToolStart(ToolCardItem{Key: "k1", ToolKind: "shell", ToolName: "run_command", InputSummary: "echo hi"}, t0.Add(time.Second))
	live.Permissions = []PermissionCardItem{{RequestID: "p1", ToolName: "run_command"}}
	if live.Segments[0].ThinkingExpanded {
		t.Fatal("expected earlier thinking segment collapsed once tool starts")
	}
	live.SetSegmentContent(0, SegmentThinking, "text", "第一段思考补全", t0.Add(2*time.Second))
	if live.Segments[0].ThinkingExpanded {
		t.Fatal("late update to non-last thinking segment must not re-expand it")
	}
	cloned := live.CloneForFork()
	if cloned.Streaming || len(cloned.Permissions) != 0 || !cloned.Segments[1].Tools[0].Done {
		t.Fatalf("CloneForFork leaked active runtime state: streaming=%v perms=%d toolDone=%v", cloned.Streaming, len(cloned.Permissions), cloned.Segments[1].Tools[0].Done)
	}

	// Regression: replaying an interrupted tool call after app restart must NOT spin forever.
	startPayload, _ := json.Marshal(map[string]any{
		"turn_id":       "turn_interrupted",
		"call_id":       "call_stuck",
		"tool_kind":     "shell",
		"tool_name":     "run_command",
		"input_summary": "Get-CimInstance Win32_LogicalDisk",
	})
	interrupted := ReplayStoredEvents([]store.StoredEvent{
		{Type: "turn_start", TurnID: "turn_interrupted"},
		{Type: "tool_use_start", TurnID: "turn_interrupted", Payload: startPayload},
	})
	if len(interrupted) != 1 || len(interrupted[0].Tools) != 1 || !interrupted[0].Tools[0].Done || !interrupted[0].Tools[0].IsError || interrupted[0].ExitBanner == "" {
		t.Fatalf("expected interrupted historical tool marked done/error on replay, got %+v", interrupted)
	}
}

func TestStudioHeadlessSplitterPersistenceAndTerminalEnvPill(t *testing.T) {
	// Default zero/unset preferences must resolve to exact baseline split positions (634 / 575).
	if got := diffSplitPosFromWidth(0); got != defaultDiffSplitPos {
		t.Fatalf("expected default diffSplitPos=%v, got %v", defaultDiffSplitPos, got)
	}
	if got := termSplitPosFromHeight(0); got != defaultTermSplitPos {
		t.Fatalf("expected default termSplitPos=%v, got %v", defaultTermSplitPos, got)
	}

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl := NewStudioController(br, st, StudioHooks{})
	ctrl.diffSplit.Pos = 512
	ctrl.termSplit.Pos = 438
	ctrl.persistLayoutPrefs()
	ctrl.Close()

	reloaded, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl2 := NewStudioController(newFakeBridge(), reloaded, StudioHooks{})
	defer ctrl2.Close()
	if ctrl2.diffSplit.Pos != 512 {
		t.Fatalf("expected restored diffSplit.Pos=512, got %v", ctrl2.diffSplit.Pos)
	}
	if ctrl2.termSplit.Pos != 438 {
		t.Fatalf("expected restored termSplit.Pos=438, got %v", ctrl2.termSplit.Pos)
	}

	// Verify per-tab terminal compute-sharing pill reflects mismatch vs active tab creation state.
	if lbl, _, dot := terminalEnvPillState(&termTabEntry{injected: true}, true); lbl != "共享本会话算力" || !dot {
		t.Fatalf("unexpected matching-true pill: %q dot=%v", lbl, dot)
	}
	if lbl, tip, dot := terminalEnvPillState(&termTabEntry{injected: true}, false); lbl != "新标签不共享" || dot || !strings.Contains(tip, "保持创建时") {
		t.Fatalf("unexpected mismatch-false pill: %q tip=%q dot=%v", lbl, tip, dot)
	}
	if lbl, tip, dot := terminalEnvPillState(&termTabEntry{injected: false}, true); lbl != "新标签共享算力" || !dot || !strings.Contains(tip, "保持创建时") {
		t.Fatalf("unexpected mismatch-true pill: %q tip=%q dot=%v", lbl, tip, dot)
	}
}

func TestStudioHeadlessComposerEnterSendsAndShiftEnterNewline(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.UpsertProject(store.Project{
		Name: "composer-repo", Path: t.TempDir(), IsGitRepo: true, DefaultBranch: "main", HasCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ProjectID: proj.ID, AgentKind: "claude", Title: "回车发送测试", WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var sent []string
	sentCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(sent)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{
		SendPrompt: func(_ store.ThreadMeta, prompt string, _ []harness.Attachment) error {
			mu.Lock()
			sent = append(sent, prompt)
			mu.Unlock()
			return nil
		},
	})
	studioClickHit(t, driver, "会话 回车发送测试")
	studioClickHit(t, driver, "对话输入框")

	// 1. Shift+Enter inserts a newline without sending.
	if err := driver.Type("第一行"); err != nil {
		t.Fatalf("Type first line: %v", err)
	}
	if err := driver.Key(gfx.KeyEnter, gfx.ModifierShift); err != nil {
		t.Fatalf("Shift+Enter: %v", err)
	}
	if err := driver.Type("第二行"); err != nil {
		t.Fatalf("Type second line: %v", err)
	}
	_ = driver.Pump()
	if got := sentCount(); got != 0 {
		t.Fatalf("expected 0 sends after Shift+Enter, got %d", got)
	}
	if got := ctrl.State().Composer.Text; got != "第一行\n第二行" {
		t.Fatalf("expected multiline draft %q, got %q", "第一行\n第二行", got)
	}

	// 2. IME composition Enter only commits preedit and does not trigger send.
	if err := driver.Compose("nihao"); err != nil {
		t.Fatalf("Compose: %v", err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatalf("IME Enter: %v", err)
	}
	_ = driver.Pump()
	if got := sentCount(); got != 0 {
		t.Fatalf("expected 0 sends while committing IME composition, got %d", got)
	}

	// 3. Plain Enter sends immediately and clears the composer.
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatalf("Plain Enter: %v", err)
	}
	waitStudio(t, driver, func() bool { return sentCount() == 1 }, "plain Enter send")
	mu.Lock()
	firstSent := sent[0]
	mu.Unlock()
	if !strings.Contains(firstSent, "第一行\n第二行") {
		t.Fatalf("expected sent prompt to contain multiline text, got %q", firstSent)
	}
	if got := ctrl.State().Composer.Text; got != "" {
		t.Fatalf("expected empty composer after send, got %q", got)
	}
	if !ctrl.State().RunningThreads[th.ID] {
		t.Fatal("expected thread marked running after send")
	}

	// 4. Plain Enter while running does not send concurrently, clear draft, or insert newline.
	if err := driver.Type("运行中草稿"); err != nil {
		t.Fatalf("Type while running: %v", err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatalf("Enter while running: %v", err)
	}
	_ = driver.Pump()
	time.Sleep(30 * time.Millisecond)
	_ = driver.Pump()
	if got := sentCount(); got != 1 {
		t.Fatalf("expected no concurrent send while running, got %d", got)
	}
	if got := ctrl.State().Composer.Text; got != "运行中草稿" {
		t.Fatalf("expected running draft preserved without newline, got %q", got)
	}
}

func TestStudioHeadlessComposerAttachmentsUploadRemoveDropAndSend(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		AgentKind: "claude", Title: "附件上传测试", WorkspaceMode: store.WorkspaceModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}

	filesDir := t.TempDir()
	pngRaw, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	imgPath := filepath.Join(filesDir, "ui_bug.png")
	txtPath := filepath.Join(filesDir, "notes.txt")
	_ = os.WriteFile(imgPath, pngRaw, 0o600)
	_ = os.WriteFile(txtPath, []byte("hello"), 0o600)

	var mu sync.Mutex
	var gotText string
	var gotAtts []harness.Attachment
	sentDone := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(gotAtts) > 0
	}

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{
		PickFiles: func(string) ([]string, error) {
			return []string{imgPath, txtPath}, nil
		},
		SendPrompt: func(_ store.ThreadMeta, prompt string, atts []harness.Attachment) error {
			mu.Lock()
			gotText = prompt
			gotAtts = append([]harness.Attachment(nil), atts...)
			mu.Unlock()
			return nil
		},
	})
	studioClickHit(t, driver, "会话 附件上传测试")

	// 1. Verify legacy @ button is completely removed.
	for _, h := range driver.Snapshot().Hits {
		if strings.Contains(h.Label, "插入文件引用") {
			t.Fatalf("expected legacy @ button removed, found hit %q", h.Label)
		}
	}

	// 2. Click '+' button -> attaches both image and text file.
	studioClickHit(t, driver, "添加文件或图片")
	waitStudio(t, driver, func() bool { return len(ctrl.State().Composer.Attachments) == 2 }, "pick 2 files")
	if !studioHasText(driver, "ui_bug.png") || !studioHasText(driver, "notes.txt") {
		t.Fatal("expected attachment pills rendered in composer")
	}

	// 3. Remove notes.txt via chip X button.
	studioClickHit(t, driver, "移除附件 notes.txt")
	waitStudio(t, driver, func() bool { return len(ctrl.State().Composer.Attachments) == 1 }, "remove notes.txt")

	// 4. Send image-only message (empty text) via Send button.
	studioClickHit(t, driver, "发送消息")
	waitStudio(t, driver, sentDone, "send image-only message")
	mu.Lock()
	if gotText != "" || len(gotAtts) != 1 || gotAtts[0].Kind != "image" || gotAtts[0].Name != "ui_bug.png" {
		t.Fatalf("unexpected image-only send payload: text=%q atts=%+v", gotText, gotAtts)
	}
	mu.Unlock()
	if len(ctrl.State().Composer.Attachments) != 0 {
		t.Fatalf("expected composer attachments cleared after send, got %d", len(ctrl.State().Composer.Attachments))
	}
	if !ctrl.State().RunningThreads[th.ID] {
		t.Fatal("expected thread marked running after image-only send")
	}
}

func TestStudioHeadlessComposerFileDropAndClipboardPaste(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})

	dropDir := t.TempDir()
	droppedFile := filepath.Join(dropDir, "design.txt")
	nestedDir := filepath.Join(dropDir, "subdir")
	_ = os.WriteFile(droppedFile, []byte("spec"), 0o600)
	_ = os.MkdirAll(nestedDir, 0o700)

	// 1. FileDropOver accepted; FileDropDrop attaches file and skips directory.
	if ok, err := driver.Drop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: 400, Y: 400}); err != nil || !ok {
		t.Fatalf("expected FileDropOver accepted, ok=%v err=%v", ok, err)
	}
	if ok, err := driver.Drop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: 400, Y: 400, Paths: []string{droppedFile, nestedDir}}); err != nil || !ok {
		t.Fatalf("expected FileDropDrop accepted, ok=%v err=%v", ok, err)
	}
	waitStudio(t, driver, func() bool { return len(ctrl.State().Composer.Attachments) == 1 }, "dropped file attached")
	if len(ctrl.State().Composer.Attachments) != 1 || ctrl.State().Composer.Attachments[0].Name != "design.txt" {
		t.Fatalf("expected only design.txt attached (subdir skipped), got %+v", ctrl.State().Composer.Attachments)
	}

	// 2. Focus composer and paste screenshot via Ctrl+V / Cmd+V.
	studioClickHit(t, driver, "对话输入框")
	pngRaw, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err := driver.SetClipboardImage(pngRaw); err != nil {
		t.Fatalf("SetClipboardImage: %v", err)
	}
	if handled, err := driver.Shortcut('v'); err != nil || !handled {
		t.Fatalf("paste screenshot shortcut: handled=%v err=%v", handled, err)
	}
	waitStudio(t, driver, func() bool { return len(ctrl.State().Composer.Attachments) == 2 }, "pasted screenshot attached")
	if len(ctrl.State().Composer.Attachments) != 2 || ctrl.State().Composer.Attachments[1].Kind != "image" {
		t.Fatalf("expected pasted screenshot attached, got %+v", ctrl.State().Composer.Attachments)
	}
	if !strings.HasPrefix(ctrl.State().Composer.Attachments[1].Path, st.AttachmentsDir()) {
		t.Fatalf("expected pasted screenshot saved under %s, got %s", st.AttachmentsDir(), ctrl.State().Composer.Attachments[1].Path)
	}

	// 3. Normal text paste continues to work when clipboard holds text.
	driver.SetClipboard("pasted text")
	if handled, err := driver.Shortcut('v'); err != nil || !handled {
		t.Fatalf("paste text shortcut: handled=%v err=%v", handled, err)
	}
	_ = driver.Pump()
	if ctrl.State().Composer.Text != "pasted text" {
		t.Fatalf("expected normal text paste intact, got %q", ctrl.State().Composer.Text)
	}
}

func TestStudioHeadlessRemoteConnectPillAndComputePopoverEntry(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})

	// 1. Remote-connected snapshot (2 online peers, best latency 12ms).
	if !studioHasText(driver, "已连 2 台远程") || !studioHasText(driver, "12ms") {
		t.Fatal("expected topbar center pill to display '已连 2 台远程' and '12ms'")
	}

	// 2. Self-only Running snapshot (0 remote peers).
	ctrl.PostUI(func() {
		cp := *ctrl.State().Snapshot
		cp.MeshState = "Running"
		cp.Peers = nil
		ctrl.ApplySnapshotOnUI(&cp)
	})
	if !studioHasText(driver, "本机已组网 · + 连接远程") {
		t.Fatal("expected topbar center pill to display '本机已组网 · + 连接远程' when 0 peers online")
	}

	// 3. Unlogged / Not Running snapshot.
	ctrl.PostUI(func() {
		cp := *ctrl.State().Snapshot
		cp.MeshState = "NeedsLogin"
		ctrl.ApplySnapshotOnUI(&cp)
	})
	if !studioHasText(driver, "未连接远程 · 点击组网") {
		t.Fatal("expected topbar center pill to display '未连接远程 · 点击组网' when not running")
	}

	// 4. Open Compute Selector Popover and click footer "+ 连接其他电脑 / 共享给好友" entry.
	ctrl.PostUI(func() {
		ctrl.State().Overlays.ShowComputePopover = true
	})
	if !studioHasText(driver, "+ 连接其他电脑 / 共享给好友") || !studioHasText(driver, "去配置 →") {
		t.Fatal("expected remote device connect footer inside compute selector popover")
	}
	studioClickHit(t, driver, "弹窗底部连接远程设备")
	if ctrl.State().Overlays.ShowComputePopover {
		t.Fatal("expected compute popover closed after clicking remote connect footer")
	}
	if !ctrl.State().Overlays.ShowSettingsModal || ctrl.State().Overlays.SettingsTab != SettingsTabNetwork {
		t.Fatalf("expected Remote Connect settings modal open, got show=%v tab=%v", ctrl.State().Overlays.ShowSettingsModal, ctrl.State().Overlays.SettingsTab)
	}
	if !studioHasText(driver, "远程设备连接") || !studioHasText(driver, "一键浏览器登录") {
		t.Fatal("expected Remote Connection view rendered inside Studio settings modal")
	}
}

func studioHasHit(driver *vapp.Driver, substr string) bool {
	_ = driver.Pump()
	for _, hit := range driver.Snapshot().Hits {
		if strings.Contains(hit.Label, substr) {
			return true
		}
	}
	return false
}

func TestStudioHeadlessFreshEmptyRailOnboardingScanSyncLoginAndPersist(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	br.snap.Peers = nil // Ensure codex isn't marked ready by a remote peer.
	br.localCreds = []cpa.CredentialSummary{
		{ID: "cred_claude", Provider: "claude", Email: "alice@anthropic.com"},
	}
	br.detectedAuths = []cpa.DetectedLocalAuth{
		{Provider: "codex", ClientName: "Codex CLI", AccountHint: "bob@openai.com"},
	}
	br.syncLocalFn = func(provider string) ([]string, error) {
		if config.NormalizeProviderKey(provider) != "codex" {
			return nil, nil
		}
		br.mu.Lock()
		br.localCreds = append(br.localCreds, cpa.CredentialSummary{
			ID: "cred_codex", Provider: "codex", Email: "bob@openai.com",
		})
		br.detectedAuths = nil
		br.mu.Unlock()
		return []string{"Codex"}, nil
	}

	detectHook := func() map[string]harness.BinaryStatus {
		return map[string]harness.BinaryStatus{
			"claude":      {Kind: harness.KindClaudeCode, Available: true, Version: "1.0.24"},
			"codex":       {Kind: harness.KindCodex, Available: true, Version: "0.9.1"},
			"antigravity": {Kind: harness.KindAntigravity, Available: false},
		}
	}

	ctrl, driver := openHeadlessStudioRaw(t, br, st, StudioHooks{DetectAgents: detectHook})

	// 1. Fresh install starts with 0 enabled agents, empty rail (+ only), and centered empty stage.
	if len(ctrl.State().EnabledAgentKinds) != 0 {
		t.Fatalf("expected 0 enabled agents on fresh install, got %v", ctrl.State().EnabledAgentKinds)
	}
	if studioHasHit(driver, "Agent Claude Code") || studioHasHit(driver, "Agent Codex") || studioHasHit(driver, "Agent Antigravity") {
		t.Fatal("fresh install rail must render 0 agent icons")
	}
	if !studioHasText(driver, "未启用 Agent") || !studioHasText(driver, "尚未启用任何编程 Agent") {
		t.Fatal("expected empty-stage card and '未启用 Agent' breadcrumb")
	}
	if studioHasHit(driver, "对话输入框") {
		t.Fatal("composer must stay hidden when 0 agents are enabled")
	}

	// 2. Click left rail '+' -> opens modal and runs async scan.
	studioClickHit(t, driver, "添加自定义 ACP Agent")
	waitStudio(t, driver, func() bool {
		return !ctrl.State().AgentMgr.Scanning && ctrl.State().AgentMgr.SelectionInited
	}, "agent scan completion")

	// Auto-checks installed built-ins (claude & codex) and leaves uninstalled antigravity unchecked.
	if !*ctrl.agentMgrSelectedPtr("claude") || !*ctrl.agentMgrSelectedPtr("codex") || *ctrl.agentMgrSelectedPtr("antigravity") {
		t.Fatalf("unexpected auto-selection: claude=%v codex=%v agy=%v",
			*ctrl.agentMgrSelectedPtr("claude"), *ctrl.agentMgrSelectedPtr("codex"), *ctrl.agentMgrSelectedPtr("antigravity"))
	}

	// Verify strict right-column alignment across all 3 agent rows (78x32 color button + 92x32 action slot).
	bColClaude := studioHitBounds(t, driver, "设置标识色 claude")
	bColCodex := studioHitBounds(t, driver, "设置标识色 codex")
	bColAgy := studioHitBounds(t, driver, "设置标识色 antigravity")
	bActCodex := studioHitBounds(t, driver, "同步账号 codex")
	bActAgy := studioHitBounds(t, driver, "重新扫描本机 Agent")
	if bColClaude.Width != 78 || bColCodex.Width != 78 || bColAgy.Width != 78 ||
		bColClaude.X != bColCodex.X || bColClaude.X != bColAgy.X {
		t.Fatalf("color buttons misaligned: claude=%+v codex=%+v agy=%+v", bColClaude, bColCodex, bColAgy)
	}
	if bActCodex.Width != 92 || bActAgy.Width != 92 || bActCodex.X != bActAgy.X {
		t.Fatalf("action slots misaligned: codex=%+v agy=%+v", bActCodex, bActAgy)
	}

	// 3. Attempting to enable before syncing Codex is blocked with clear inline error.
	studioClickHit(t, driver, "确认启用选中 Agent")
	if !ctrl.State().Overlays.ShowAddAgentDlg {
		t.Fatal("expected modal to stay open when Codex is not account-ready")
	}
	if !studioHasText(driver, "请先完成「Codex」的账号同步或登录再启用") {
		t.Fatalf("expected inline auth-required error, got %q", ctrl.State().AgentMgr.ErrorText)
	}

	// 4. Click '同步账号' for Codex -> flips to 已就绪 -> confirm enables ONLY claude & codex.
	studioClickHit(t, driver, "同步账号 codex")
	waitStudio(t, driver, func() bool {
		st, _ := ctrl.agentAccountStatusInManager(BuiltinAgents()[1])
		return st == agentAcctReady
	}, "codex account sync ready")

	studioClickHit(t, driver, "确认启用选中 Agent")
	if ctrl.State().Overlays.ShowAddAgentDlg {
		t.Fatalf("expected modal closed after enabling, err=%q", ctrl.State().AgentMgr.ErrorText)
	}
	if !studioHasHit(driver, "Agent Claude Code") || !studioHasHit(driver, "Agent Codex") {
		t.Fatal("expected Claude Code and Codex enabled on rail")
	}
	if studioHasHit(driver, "Agent Antigravity") {
		t.Fatal("unselected Antigravity must NOT appear on rail")
	}

	// 5. Reload store from disk and verify EnabledAgentKinds persisted cleanly.
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl2, driver2 := openHeadlessStudioRaw(t, br, st2, StudioHooks{DetectAgents: detectHook})
	if len(ctrl2.State().EnabledAgentKinds) != 2 || ctrl2.State().EnabledAgentKinds[0] != "claude" || ctrl2.State().EnabledAgentKinds[1] != "codex" {
		t.Fatalf("expected persisted [claude codex], got %v", ctrl2.State().EnabledAgentKinds)
	}
	if !studioHasHit(driver2, "Agent Claude Code") || !studioHasHit(driver2, "Agent Codex") || studioHasHit(driver2, "Agent Antigravity") {
		t.Fatal("rail after reload did not match persisted enabled agents")
	}
}

func TestStudioHeadlessAgentManagerOAuthLoginAndCustomACP(t *testing.T) {
	prevInterval := agentMgrOAuthPollInterval
	agentMgrOAuthPollInterval = 15 * time.Millisecond
	t.Cleanup(func() { agentMgrOAuthPollInterval = prevInterval })

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	br.snap.Peers = nil

	var pollCalls int
	br.startOAuthFn = func(provider string, _ bool) (*cpa.OAuthStartResult, error) {
		return &cpa.OAuthStartResult{
			Provider: provider,
			Status:   "pending",
			URL:      "https://auth.example.com/codex",
			State:    "state_codex_1",
		}, nil
	}
	br.pollOAuthFn = func(state string) (*cpa.OAuthStatusResult, error) {
		br.mu.Lock()
		pollCalls++
		done := pollCalls >= 2
		if done {
			br.localCreds = append(br.localCreds, cpa.CredentialSummary{
				ID: "cred_codex_oauth", Provider: "codex", Email: "oauth@openai.com",
			})
		}
		br.mu.Unlock()
		if done {
			return &cpa.OAuthStatusResult{Status: "ok"}, nil
		}
		return &cpa.OAuthStatusResult{Status: "pending"}, nil
	}

	ctrl, driver := openHeadlessStudioRaw(t, br, st, StudioHooks{
		DetectAgents: func() map[string]harness.BinaryStatus {
			return map[string]harness.BinaryStatus{
				"claude":      {Kind: harness.KindClaudeCode, Available: false},
				"codex":       {Kind: harness.KindCodex, Available: true, Version: "0.10.0"},
				"antigravity": {Kind: harness.KindAntigravity, Available: false},
			}
		},
	})

	// Open modal via empty-stage CTA button.
	studioClickHit(t, driver, "空态扫描启用 Agent")
	waitStudio(t, driver, func() bool {
		return !ctrl.State().AgentMgr.Scanning && ctrl.State().AgentMgr.SelectionInited
	}, "scan done")

	// Start OAuth login for Codex -> polls -> flips to ready automatically.
	studioClickHit(t, driver, "登录账号 codex")
	waitStudio(t, driver, func() bool {
		st, _ := ctrl.agentAccountStatusInManager(BuiltinAgents()[1])
		return st == agentAcctReady && ctrl.State().AgentMgr.OAuth.Active == nil
	}, "codex oauth completion")

	// Expand custom ACP section and add OpenCode.
	studioClickHit(t, driver, "展开自定义 ACP 命令")
	ctrl.State().AgentMgr.CustomForm.Name = "OpenCode"
	ctrl.State().AgentMgr.CustomForm.Command = "opencode"
	ctrl.State().AgentMgr.CustomForm.Args = "acp"
	studioClickHit(t, driver, "添加至左侧栏")
	if !studioHasText(driver, "OpenCode") {
		t.Fatal("expected newly added OpenCode custom ACP agent visible in modal")
	}

	studioClickHit(t, driver, "确认启用选中 Agent")
	if !studioHasHit(driver, "Agent Codex") || !studioHasHit(driver, "Agent OpenCode") {
		t.Fatal("expected both Codex and OpenCode enabled on rail")
	}
}

func TestStudioHeadlessLegacyUpgradeAutoMigration(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an existing user before AgentRailInitialized existed: has an Antigravity thread.
	if _, err := st.UpsertThread(store.ThreadMeta{
		ID:            "thr_legacy_agy",
		AgentKind:     "antigravity",
		Title:         "历史 Antigravity 会话",
		WorkspaceMode: store.WorkspaceModeDirect,
		Model:         "gemini-4-neon-high",
	}); err != nil {
		t.Fatal(err)
	}

	stReload, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if stReload.Preferences().AgentRailInitialized {
		t.Fatal("expected legacy store to start with AgentRailInitialized=false")
	}

	ctrl, driver := openHeadlessStudioRaw(t, newFakeBridge(), stReload, StudioHooks{})
	if !ctrl.State().AgentRailInitialized || !ctrl.State().isAgentEnabled("antigravity") {
		t.Fatalf("expected auto-migrated Antigravity enabled, init=%v kinds=%v",
			ctrl.State().AgentRailInitialized, ctrl.State().EnabledAgentKinds)
	}
	if !studioHasHit(driver, "Agent Antigravity") {
		t.Fatal("expected Antigravity icon on rail after legacy auto-migration")
	}
	if !studioHasText(driver, "历史 Antigravity 会话") {
		t.Fatal("expected historical Antigravity thread preserved and visible in sidebar")
	}
	if !stReload.Preferences().AgentRailInitialized {
		t.Fatal("expected legacy upgrade auto-migration persisted AgentRailInitialized=true to disk immediately")
	}

	// Simulate Codex also enabled earlier, then Codex CLI gets uninstalled later:
	// user must still be able to uncheck Codex and hide its threads cleanly without losing disk records.
	if _, err := stReload.UpsertThread(store.ThreadMeta{
		ID: "thr_codex_old", AgentKind: "codex", Title: "旧版 Codex 会话", WorkspaceMode: store.WorkspaceModeDirect,
	}); err != nil {
		t.Fatal(err)
	}
	_ = stReload.UpdatePreferences(func(p *store.StudioPreferences) {
		p.EnabledAgentKinds = []string{"antigravity", "codex"}
		p.ActiveThreadID = "thr_codex_old"
	})

	br := newFakeBridge()
	br.localCreds = []cpa.CredentialSummary{{ID: "c_agy", Provider: "gemini", Email: "dev@google.com"}}
	st3, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl3, driver3 := openHeadlessStudioRaw(t, br, st3, StudioHooks{
		DetectAgents: func() map[string]harness.BinaryStatus {
			return map[string]harness.BinaryStatus{
				"codex":       {Kind: harness.KindCodex, Available: false},
				"antigravity": {Kind: harness.KindAntigravity, Available: true, Version: "1.4.0"},
			}
		},
	})
	if !studioHasText(driver3, "旧版 Codex 会话") {
		t.Fatal("expected enabled Codex thread visible before disabling Codex")
	}

	studioClickHit(t, driver3, "添加自定义 ACP Agent")
	waitStudio(t, driver3, func() bool { return !ctrl3.State().AgentMgr.Scanning }, "scan done")
	// Uncheck uninstalled Codex via its checkbox label and save.
	studioClickHit(t, driver3, "勾选 Agent codex")
	studioClickHit(t, driver3, "确认启用选中 Agent")

	if ctrl3.State().Overlays.ShowAddAgentDlg {
		t.Fatalf("expected modal closed cleanly after unchecking uninstalled codex, err=%q", ctrl3.State().AgentMgr.ErrorText)
	}
	if ctrl3.State().isAgentEnabled("codex") || ctrl3.State().ActiveThreadID != "" {
		t.Fatalf("expected codex disabled and active codex thread detached, kinds=%v activeThr=%q",
			ctrl3.State().EnabledAgentKinds, ctrl3.State().ActiveThreadID)
	}
	if studioHasText(driver3, "旧版 Codex 会话") {
		t.Fatal("disabled Agent's historical thread must be hidden from sidebar")
	}
}

func TestStudioHeadlessPerAgentAccentColorDialogAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{
		DetectAgents: func() map[string]harness.BinaryStatus {
			return map[string]harness.BinaryStatus{
				"claude":      {Kind: harness.KindClaudeCode, Available: true},
				"codex":       {Kind: harness.KindCodex, Available: true},
				"antigravity": {Kind: harness.KindAntigravity, Available: true},
			}
		},
	})

	// Defaults match preset colors.
	if ctrl.agentAccentHex("claude") != "#D97757" || ctrl.agentAccentHex("codex") != "#10A37F" || ctrl.agentAccentHex("antigravity") != "#3B82F6" {
		t.Fatalf("unexpected default accent colors: claude=%s codex=%s agy=%s",
			ctrl.agentAccentHex("claude"), ctrl.agentAccentHex("codex"), ctrl.agentAccentHex("antigravity"))
	}

	// Open '+' modal -> open Claude color dialog -> select custom swatch #EC4899 -> save.
	studioClickHit(t, driver, "添加自定义 ACP Agent")
	waitStudio(t, driver, func() bool { return !ctrl.State().AgentMgr.Scanning }, "scan done")
	studioClickHit(t, driver, "设置标识色 claude")
	if !studioHasText(driver, "示例会话 · 代码架构审查") {
		t.Fatal("expected live preview thread card inside color dialog")
	}
	studioClickHit(t, driver, "选择标识色 #EC4899")
	studioClickHit(t, driver, "保存会话标识色")

	if ctrl.State().AgentMgr.ColorDlgOpen {
		t.Fatal("expected color dialog closed after saving")
	}
	if ctrl.agentAccentHex("claude") != "#EC4899" {
		t.Fatalf("expected claude accent=#EC4899, got %s", ctrl.agentAccentHex("claude"))
	}
	if ctrl.agentAccentHex("codex") != "#10A37F" {
		t.Fatalf("changing claude color must not affect codex, got %s", ctrl.agentAccentHex("codex"))
	}

	// Reload store from disk and verify persistence.
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl2, driver2 := openHeadlessStudioRaw(t, br, st2, StudioHooks{
		DetectAgents: func() map[string]harness.BinaryStatus {
			return map[string]harness.BinaryStatus{
				"claude": {Kind: harness.KindClaudeCode, Available: true},
				"codex":  {Kind: harness.KindCodex, Available: true},
			}
		},
	})
	if ctrl2.agentAccentHex("claude") != "#EC4899" || ctrl2.agentAccentHex("codex") != "#10A37F" {
		t.Fatalf("persisted colors mismatch after reload: claude=%s codex=%s",
			ctrl2.agentAccentHex("claude"), ctrl2.agentAccentHex("codex"))
	}

	// Reset Claude color back to default #D97757 via '恢复默认标识色'.
	studioClickHit(t, driver2, "添加自定义 ACP Agent")
	waitStudio(t, driver2, func() bool { return !ctrl2.State().AgentMgr.Scanning }, "scan done after reload")
	studioClickHit(t, driver2, "设置标识色 claude")
	studioClickHit(t, driver2, "恢复默认标识色")
	studioClickHit(t, driver2, "保存会话标识色")

	if ctrl2.agentAccentHex("claude") != "#D97757" {
		t.Fatalf("expected claude restored to #D97757, got %s", ctrl2.agentAccentHex("claude"))
	}
	if _, exists := st2.Preferences().AgentAccentColors["claude"]; exists {
		t.Fatal("expected restored default color omitted from persisted AgentAccentColors")
	}

	// Verify ParseHexColor / FormatHexColor helpers and custom ACP default.
	if DefaultAgentAccentHex("acp:opencode") != "#8B5CF6" {
		t.Fatalf("expected custom ACP default #8B5CF6, got %s", DefaultAgentAccentHex("acp:opencode"))
	}
	if col, ok := ParseHexColor("#d97757"); !ok || FormatHexColor(col) != "#D97757" {
		t.Fatalf("round-trip ParseHexColor/FormatHexColor failed: ok=%v hex=%s", ok, FormatHexColor(col))
	}
	if col, ok := ParseHexColor("0af"); !ok || FormatHexColor(col) != "#00AAFF" {
		t.Fatalf("3-digit ParseHexColor failed: ok=%v hex=%s", ok, FormatHexColor(col))
	}
	if _, ok := ParseHexColor("not-a-color"); ok {
		t.Fatal("expected invalid hex rejected")
	}
}

func TestStudioHeadlessLendingReserveBoundsAlignedWithConfig(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	br.mu.Lock()
	br.cfg.ReservePrimaryPct = 5
	br.mu.Unlock()

	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})
	ctrl.PostUI(func() {
		ctrl.State().Overlays.ShowLendingDrawer = true
	})
	_ = driver.Pump()

	// Step down from 5% -> 0% (config.MinReservePct), then ensure another click stays at 0%.
	studioClickHit(t, driver, "降低保留余量")
	waitStudio(t, driver, func() bool {
		return ctrl.State().Config.ReservePrimaryPct == config.MinReservePct
	}, "reserve stepped down to 0%")
	studioClickHit(t, driver, "降低保留余量")
	_ = driver.Pump()
	if br.GetConfig().ReservePrimaryPct != config.MinReservePct {
		t.Fatalf("expected reserve clamped at %.0f%%, got %.0f%%", config.MinReservePct, br.GetConfig().ReservePrimaryPct)
	}

	// Jump to 90% and step up -> 95% (config.MaxReservePct), then ensure another click stays at 95%.
	br.mu.Lock()
	br.cfg.ReservePrimaryPct = 90
	br.mu.Unlock()
	ctrl.PostUI(func() {
		ctrl.State().Config.ReservePrimaryPct = 90
	})
	_ = driver.Pump()

	studioClickHit(t, driver, "提高保留余量")
	waitStudio(t, driver, func() bool {
		return ctrl.State().Config.ReservePrimaryPct == config.MaxReservePct
	}, "reserve stepped up to 95%")
	studioClickHit(t, driver, "提高保留余量")
	_ = driver.Pump()
	if br.GetConfig().ReservePrimaryPct != config.MaxReservePct {
		t.Fatalf("expected reserve clamped at %.0f%%, got %.0f%%", config.MaxReservePct, br.GetConfig().ReservePrimaryPct)
	}
}

func TestStudioHeadlessOnThreadMetaUpdatedAndAsyncPermissionModePreservesNativeSessionID(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.UpsertThread(store.ThreadMeta{
		ID:            "thr_meta_sync",
		AgentKind:     "claude",
		Title:         "原生会话同步测试",
		WorkspaceMode: store.WorkspaceModeDirect,
		Model:         "claude-sonnet-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdatePreferences(func(p *store.StudioPreferences) {
		p.ActiveAgentKind = "claude"
		p.ActiveThreadID = th.ID
	})

	ctrl, driver := openHeadlessStudio(t, newFakeBridge(), st, StudioHooks{})

	// Simulate EventSessionReady persisting NativeSessionID in store and notifying sink.
	updated := th
	updated.NativeSessionID = "native_sess_abc123"
	updated.Title = "已更新标题"
	updated.TitleSource = "native"
	updated.UpdatedAtUnix = time.Now().Unix()
	if _, err := st.UpsertThread(updated); err != nil {
		t.Fatal(err)
	}
	ctrl.OnThreadMetaUpdated(updated)
	waitStudio(t, driver, func() bool {
		cur := ctrl.ActiveThreadMeta()
		return cur != nil && cur.NativeSessionID == "native_sess_abc123" && cur.Title == "已更新标题"
	}, "OnThreadMetaUpdated applied to StudioState.Threads")

	// Switching permission mode via UI pill persists asynchronously without clobbering NativeSessionID.
	studioClickHit(t, driver, "切换工具审批模式")
	studioClickHit(t, driver, "审批策略 auto")
	waitStudio(t, driver, func() bool {
		saved, ok := st.GetThread(th.ID)
		return ok && saved.PermissionMode == "auto"
	}, "permission mode persisted asynchronously")
	saved, ok := st.GetThread(th.ID)
	if !ok || saved.NativeSessionID != "native_sess_abc123" || saved.PermissionMode != "auto" {
		t.Fatalf("expected NativeSessionID preserved alongside PermissionMode=auto, got %+v", saved)
	}
}

func TestStudioHeadlessSettingsModalTailscaleAccountAndSwitch(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	br := newFakeBridge()
	br.snap.MeshAccount = "studio-user@example.com"
	var logoutCalls int
	br.logoutFn = func() error {
		br.mu.Lock()
		logoutCalls++
		cp := br.snap.Clone()
		cp.MeshState = "NeedsLogin"
		cp.MeshAccount = ""
		cp.MeshAuthURL = ""
		cp.Peers = nil
		br.snap = cp
		subs := append([]bridge.EventCallbacks(nil), br.subs...)
		br.mu.Unlock()
		for _, cb := range subs {
			if cb.OnSnapshot != nil {
				cb.OnSnapshot(cp.Clone())
			}
		}
		return nil
	}

	ctrl, driver := openHeadlessStudio(t, br, st, StudioHooks{})
	ctrl.PostUI(func() {
		ctrl.openSettingsModal(SettingsTabNetwork)
	})
	_ = driver.Pump()

	if !studioHasText(driver, "组网账号") || !studioHasText(driver, "studio-user@example.com") || !studioHasText(driver, "切换账号") {
		t.Fatal("expected Studio Settings Network tab to display Tailscale MeshAccount and Switch Account button")
	}

	studioClickHit(t, driver, "切换组网账号")
	waitStudio(t, driver, func() bool {
		br.mu.Lock()
		n := logoutCalls
		br.mu.Unlock()
		return n == 1 && ctrl.State().Snapshot != nil && ctrl.State().Snapshot.MeshState == "NeedsLogin"
	}, "Studio LogoutTailscale completion and NeedsLogin snapshot")

	if !studioHasText(driver, "一键登录免费 Tailscale 组网") || !studioHasText(driver, "已退出原组网账号") {
		t.Fatal("expected Studio Settings Network tab to show unlogged CTA and confirmation banner after account switch")
	}
}
