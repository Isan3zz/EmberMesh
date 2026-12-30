package ui

import (
	"os"
	"path/filepath"
	"testing"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/config"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
	"embermesh/internal/workbench/worktree"
)

func TestStudioVisualLayoutAndOptionalScreenshots(t *testing.T) {
	emui.InstallEmbeddedFonts()

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p1, _ := st.UpsertProject(store.Project{
		ID: "proj_em", Name: "embermesh", Path: `D:\go_project\embermesh`,
		IsGitRepo: true, HasCommits: true, DefaultBranch: "main",
	})
	p2, _ := st.UpsertProject(store.Project{
		ID: "proj_viva", Name: "viva-ui-kit", Path: `D:\go_project\viva-ui-kit`,
		IsGitRepo: true, HasCommits: true, DefaultBranch: "dev",
	})
	th1, _ := st.UpsertThread(store.ThreadMeta{
		ID: "thr_auth", ProjectID: p1.ID, AgentKind: "claude", Title: "重构 OAuth 刷新锁",
		BaseBranch: "main", WorkBranch: "ember/auth-9f2a", WorkspaceMode: store.WorkspaceModeWorktree,
		SessionID: "sess_9f2a", Model: "claude-sonnet-4-6", RouteScope: "failover", TargetNodeID: "peer-home",
	})
	_, _ = st.UpsertThread(store.ThreadMeta{
		ID: "thr_dacl", ProjectID: p1.ID, AgentKind: "claude", Title: "runtime.json NTFS DACL",
		BaseBranch: "main", WorkBranch: "ember/dacl-3c8d", WorkspaceMode: store.WorkspaceModeWorktree,
		SessionID: "sess_3c8d", Model: "claude-sonnet-4-6", RouteScope: "failover", TargetNodeID: "self",
	})
	_, _ = st.UpsertThread(store.ThreadMeta{
		ID: "thr_ime", ProjectID: p2.ID, AgentKind: "claude", Title: "终端光标处 CJK IME 定位",
		BaseBranch: "dev", WorkBranch: "ember/ime-6d42", WorkspaceMode: store.WorkspaceModeWorktree,
		SessionID: "sess_6d42", Model: "claude-opus-4-7", RouteScope: "failover", TargetNodeID: "peer-home",
	})

	diffState := NewDiffPanelState()
	diffState.workDir = p1.Path
	diffState.baseBranch = "main"
	diffState.files = []worktree.DiffFileSummary{
		{Path: "internal/cpa/oauth.go", Status: "M", Added: 42, Deleted: 18},
		{Path: "internal/cpa/oauth_test.go", Status: "A", Added: 96, Deleted: 0},
		{Path: "internal/gateway/local.go", Status: "M", Added: 18, Deleted: 5},
	}
	diffState.selectedPath = "internal/cpa/oauth.go"
	leftSrc := "func (m *OAuthManager) RefreshToken(ctx context.Context, acctID string) error {\n\tm.mu.Lock()\n\tdefer m.mu.Unlock()\n\t_, err := m.fetchNewToken(ctx, acctID)\n\treturn err\n}\n"
	rightSrc := "func (m *OAuthManager) RefreshToken(ctx context.Context, acctID string) error {\n\t// singleflight 合并多 Worktree 并发刷新\n\tch := m.sfGroup.DoChan(acctID, func() (any, error) {\n\t\trCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)\n\t\tdefer cancel()\n\t\treturn m.fetchAndPersistToken(rCtx, acctID)\n\t})\n\tselect {\n\tcase <-ctx.Done():\n\t\treturn ctx.Err()\n\tcase res := <-ch:\n\t\treturn res.Err\n\t}\n}\n"
	diffState.content = worktree.FileDiffContent{Path: "internal/cpa/oauth.go", Language: "go", LeftText: leftSrc, RightText: rightSrc}
	diffState.result = components.DiffCodeLines(leftSrc, rightSrc)
	diffState.hunks = diffState.result.Hunks(nil)
	diffState.OnQuickGit = func(string, string, string, string) error { return nil }

	br := newFakeBridge()
	ctrl := NewStudioController(br, st, StudioHooks{
		ListBranches: func(string) []string {
			return []string{"main", "feat/auth-refactor", "feat/workbench", "release/v0.2"}
		},
		RenderDiffPane: func(pal emui.EmberPalette, th *store.ThreadMeta) {
			diffState.Render(pal, th, nil)
		},
	})
	ctrl.State().Panels.DiffOpen = true
	ctrl.State().Panels.TerminalOpen = false
	ctrl.State().MessagesByThread[th1.ID] = buildDemoAuditMessages()

	outDir := os.Getenv("EMBERMESH_VISUAL_AUDIT_DIR")
	runVisualScenes(t, ctrl, th1.ID, outDir)
}

func buildDemoAuditMessages() []*ChatMessage {
	return []*ChatMessage{
		{
			TurnID: "u1",
			Role:   "user",
			Text:   "重构 internal/cpa/oauth.go 的刷新锁逻辑，避免多 Worktree 并发请求时重复触发 OAuth Refresh，并补齐并发单测。",
		},
		{
			TurnID:       "a1",
			Role:         "assistant",
			Thinking:     "原实现使用 sync.Mutex 包裹整个 HTTP token 交换，改用 singleflight.DoChan 搭配独立 15s timeout context，再以 select 响应调用方 ctx.Done()。",
			ThinkingKind: "text",
			Tools: []ToolCardItem{
				{Key: "c1", ToolName: "Read", InputSummary: "internal/cpa/oauth.go", Done: true, DurationMs: 84},
				{Key: "c2", ToolName: "Edit", InputSummary: "internal/cpa/oauth.go (+42 -18)", Done: true, DurationMs: 112},
				{Key: "c3", ToolName: "Write", InputSummary: "internal/cpa/oauth_test.go (+96 lines)", Done: true, DurationMs: 65},
			},
			Text: "已完成 `OAuthManager.RefreshToken` 的并发合并重构：\n\n1. 使用 `singleflight.DoChan` 按 `acctID` 合并同账号并发刷新。\n2. 新增 `internal/cpa/oauth_test.go`，覆盖 16 并发协程防重复刷新与取消边界。\n\n右侧变更面板已同步最新 Diff，请确认执行带竞态检测的单测。",
			Permissions: []PermissionCardItem{
				{RequestID: "perm_1", ToolName: "Bash", CommandOrPath: `go test -v -race -tags "ts_omit_logtail,..." ./internal/cpa/...`},
			},
			Attribution: &QuotaAttributionBadge{
				PrimaryModel: "claude-sonnet-4-6", NodesUsed: []string{"Home-PC"},
				RequestCount: 6, TotalDurationMs: 14200, LatestRemainingPct: 74,
			},
		},
	}
}

func runVisualScenes(t *testing.T, ctrl *StudioController, threadID, outDir string) {
	t.Helper()
	page := ui.NewPage(ctrl.PageConfig())
	cfg := ctrl.ConfigurePage(page, ctrl.AttachWindowSync(vapp.Config{
		Title: StudioWindowTitle, Width: StudioDefaultW, Height: StudioDefaultH,
	}))
	sess, err := headless.Open(cfg, nil, headless.Options{})
	if err != nil {
		t.Fatalf("headless.Open: %v", err)
	}
	defer sess.Close()

	snap := func(name string) {
		sess.Frame()
		if outDir != "" {
			_ = os.MkdirAll(outDir, 0o750)
			if err := sess.Screenshot(filepath.Join(outDir, name+".png")); err != nil {
				t.Logf("screenshot %s skipped: %v", name, err)
			}
		}
	}

	// Scene 1: Dark Active Chat + Diff + Terminal
	ctrl.State().ActiveThreadID = threadID
	snap("01_dark_chat")

	// Scene 2: Dark Unified Compute Selector Popover
	ctrl.State().Overlays.ShowComputePopover = true
	snap("02_dark_popover")
	ctrl.State().Overlays.ShowComputePopover = false

	// Scene 3: Dark Direct New Chat Welcome Page
	ctrl.State().ActiveThreadID = ""
	snap("03_dark_draft_welcome")

	// Scene 4: Light Theme Active Chat + Live Diff
	ctrl.State().ActiveThreadID = threadID
	ctrl.State().Config.ThemeMode = config.ThemeModeLight
	ctrl.recomputeTheme()
	snap("04_light_chat")

	// Scene 5: Dark Theme Sovereign Lending Drawer
	ctrl.State().Config.ThemeMode = config.ThemeModeDark
	ctrl.recomputeTheme()
	ctrl.State().Overlays.ShowLendingDrawer = true
	snap("05_dark_lending_drawer")
	ctrl.State().Overlays.ShowLendingDrawer = false
}
