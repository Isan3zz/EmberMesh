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
	mu          sync.Mutex
	cfg         config.Config
	snap        *emapp.MeshSnapshot
	approvedIDs []string
	aliases     map[string]string
	sessions    map[string]gateway.SessionRoutePolicy
	subs        []bridge.EventCallbacks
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
func (f *fakeBridge) RefreshMesh() (*emapp.MeshSnapshot, error)                      { return f.GetMeshSnapshot() }
func (f *fakeBridge) SetRoutingPolicy(string, string, bool) error                    { return nil }
func (f *fakeBridge) SetUnifiedRoutingPolicy(string, string, bool) error             { return nil }
func (f *fakeBridge) SetProviderRoutingPolicy(string, string, string, bool) error    { return nil }
func (f *fakeBridge) ClearProviderRoutingPolicy(string) error                        { return nil }
func (f *fakeBridge) PatchHostPolicy(emapp.HostPolicyPatch) error                    { return nil }
func (f *fakeBridge) KillBorrowedStreams() (int, error)                              { return 0, nil }
func (f *fakeBridge) SetPeerBlocked(string, bool) error                              { return nil }
func (f *fakeBridge) UpdateNetworkConfig(emapp.NetworkConfigInput) error             { return nil }
func (f *fakeBridge) StartTailscaleLogin(bool) (string, error)                       { return "", nil }
func (f *fakeBridge) ListLocalCredentials() ([]cpa.CredentialSummary, error)         { return nil, nil }
func (f *fakeBridge) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error)       { return nil, nil }
func (f *fakeBridge) SyncLocalCredentials(string) ([]string, error)                  { return nil, nil }
func (f *fakeBridge) RemoveLocalCredential(string) error                             { return nil }
func (f *fakeBridge) StartProviderOAuth(string, bool) (*cpa.OAuthStartResult, error) { return nil, nil }
func (f *fakeBridge) PollProviderOAuth(string) (*cpa.OAuthStatusResult, error)       { return nil, nil }
func (f *fakeBridge) SubmitProviderOAuthCallback(string, string, string) error       { return nil }
func (f *fakeBridge) GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error)       { return nil, nil }
func (f *fakeBridge) ApplyAgentConfig(string) (*agentcfg.ApplyResult, error)         { return nil, nil }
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

func openHeadlessStudio(t *testing.T, br *fakeBridge, st *store.Store, hooks StudioHooks) (*StudioController, *vapp.Driver) {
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

	// Add a new local project via "+ 项目" dialog and verify immediate sync to sidebar & draft selector.
	newProjDir := t.TempDir()
	studioClickHit(t, driver, "新建项目")
	ctrl.State().NewProjName = "second-repo"
	ctrl.State().NewProjPath = newProjDir
	studioClickHit(t, driver, "确认添加")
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
	ctrl.State().EditingAliasInput = "Lab-Mac"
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
	if !ctrl.State().ShowComputePopover {
		t.Fatal("clicking Smart Burn must keep the compute popover open")
	}
	// Clicking failover while in Smart Burn switches cleanly to pinned-node failover (never dead/unclickable).
	studioClickHit(t, driver, "切换自动转移")
	if ctrl.State().Draft.RouteScope != "failover" {
		t.Fatalf("expected Draft.RouteScope=failover after clicking failover from smart_burn, got %q", ctrl.State().Draft.RouteScope)
	}

	// 4. Selecting unapproved partner node (popover is still open) opens Compliance Confirmation modal.
	studioClickHit(t, driver, "选择模型 peer-partner claude-opus-4-7")
	if ctrl.State().PendingCompliance == nil || ctrl.State().PendingCompliance.SingleNode.NodeID != "peer-partner" {
		t.Fatalf("expected compliance modal for peer-partner, got %+v", ctrl.State().PendingCompliance)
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
	if !ctrl.State().ShowComputePopover || !ctrl.State().ComputeEffortSubOpen {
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
	if !ctrl.State().ShowComputePopover || ctrl.State().ComputeEffortSubOpen {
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
	if !ctrl.State().CollapsedComputeNodes["self"] || ctrl.State().ComputeEffortSubOpen {
		t.Fatalf("expected self node collapsed and effort sub-list closed, got collapsed=%v subOpen=%v",
			ctrl.State().CollapsedComputeNodes["self"], ctrl.State().ComputeEffortSubOpen)
	}
	// Expand self node back, expand effort sub-list, then selecting an effort closes the popover cleanly.
	studioClickHit(t, driver, "折叠节点 self")
	if ctrl.State().CollapsedComputeNodes["self"] {
		t.Fatal("expected self node expanded after 2nd toggle click")
	}
	studioClickHit(t, driver, "选择模型 self claude-opus-4-7")
	studioClickHit(t, driver, "思考强度 max")
	if ctrl.State().ShowComputePopover || ctrl.State().Draft.Effort != "max" {
		t.Fatalf("expected popover closed with Effort=max, got open=%v effort=%q", ctrl.State().ShowComputePopover, ctrl.State().Draft.Effort)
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
	ctrl.State().ComposerText = "你好"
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

	ctrl.State().ComposerText = "你好呀"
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
	if !ctrl.State().ShowSettingsModal || ctrl.State().SettingsTab != SettingsTabNetwork {
		t.Fatalf("expected Mesh pill click to open Network settings, got show=%v tab=%v", ctrl.State().ShowSettingsModal, ctrl.State().SettingsTab)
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

	ctrl.State().ComposerText = "写个密码生成器并运行"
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
	waitStudio(t, driver, func() bool { return !ctrl.State().NewProjPicking && pickCalls == 1 }, "first picker cancel")
	if ctrl.State().NewProjError != "" || ctrl.State().NewProjPath != "" {
		t.Fatalf("expected clean state after cancel, got err=%q path=%q", ctrl.State().NewProjError, ctrl.State().NewProjPath)
	}

	// 2nd browse: user picks folder -> fills path and auto-fills project name.
	studioClickHit(t, driver, "选择项目目录")
	waitStudio(t, driver, func() bool { return ctrl.State().NewProjPath == pickedDir }, "picked folder populated")
	if ctrl.State().NewProjName == "" {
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
		ctrl.State().RenameThreadInput = "已改名会话"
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

	ctrl.State().ComposerText = "检查 C 盘容量"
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

	ctrl.State().ComposerText = "排查并修复配置"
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
	if got := ctrl.State().ComposerText; got != "第一行\n第二行" {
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
	if got := ctrl.State().ComposerText; got != "" {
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
	if got := ctrl.State().ComposerText; got != "运行中草稿" {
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
	waitStudio(t, driver, func() bool { return len(ctrl.State().ComposerAttachments) == 2 }, "pick 2 files")
	if !studioHasText(driver, "ui_bug.png") || !studioHasText(driver, "notes.txt") {
		t.Fatal("expected attachment pills rendered in composer")
	}

	// 3. Remove notes.txt via chip X button.
	studioClickHit(t, driver, "移除附件 notes.txt")
	waitStudio(t, driver, func() bool { return len(ctrl.State().ComposerAttachments) == 1 }, "remove notes.txt")

	// 4. Send image-only message (empty text) via Send button.
	studioClickHit(t, driver, "发送消息")
	waitStudio(t, driver, sentDone, "send image-only message")
	mu.Lock()
	if gotText != "" || len(gotAtts) != 1 || gotAtts[0].Kind != "image" || gotAtts[0].Name != "ui_bug.png" {
		t.Fatalf("unexpected image-only send payload: text=%q atts=%+v", gotText, gotAtts)
	}
	mu.Unlock()
	if len(ctrl.State().ComposerAttachments) != 0 {
		t.Fatalf("expected composer attachments cleared after send, got %d", len(ctrl.State().ComposerAttachments))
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
	_ = driver.Pump()
	if len(ctrl.State().ComposerAttachments) != 1 || ctrl.State().ComposerAttachments[0].Name != "design.txt" {
		t.Fatalf("expected only design.txt attached (subdir skipped), got %+v", ctrl.State().ComposerAttachments)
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
	_ = driver.Pump()
	if len(ctrl.State().ComposerAttachments) != 2 || ctrl.State().ComposerAttachments[1].Kind != "image" {
		t.Fatalf("expected pasted screenshot attached, got %+v", ctrl.State().ComposerAttachments)
	}
	if !strings.HasPrefix(ctrl.State().ComposerAttachments[1].Path, st.AttachmentsDir()) {
		t.Fatalf("expected pasted screenshot saved under %s, got %s", st.AttachmentsDir(), ctrl.State().ComposerAttachments[1].Path)
	}

	// 3. Normal text paste continues to work when clipboard holds text.
	driver.SetClipboard("pasted text")
	if handled, err := driver.Shortcut('v'); err != nil || !handled {
		t.Fatalf("paste text shortcut: handled=%v err=%v", handled, err)
	}
	_ = driver.Pump()
	if ctrl.State().ComposerText != "pasted text" {
		t.Fatalf("expected normal text paste intact, got %q", ctrl.State().ComposerText)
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
		ctrl.State().ShowComputePopover = true
	})
	if !studioHasText(driver, "+ 连接其他电脑 / 共享给好友") || !studioHasText(driver, "去配置 →") {
		t.Fatal("expected remote device connect footer inside compute selector popover")
	}
	studioClickHit(t, driver, "弹窗底部连接远程设备")
	if ctrl.State().ShowComputePopover {
		t.Fatal("expected compute popover closed after clicking remote connect footer")
	}
	if !ctrl.State().ShowSettingsModal || ctrl.State().SettingsTab != SettingsTabNetwork {
		t.Fatalf("expected Remote Connect settings modal open, got show=%v tab=%v", ctrl.State().ShowSettingsModal, ctrl.State().SettingsTab)
	}
	if !studioHasText(driver, "远程设备连接") || !studioHasText(driver, "一键浏览器登录") {
		t.Fatal("expected Remote Connection view rendered inside Studio settings modal")
	}
}
