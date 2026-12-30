package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/quota"
	"embermesh/internal/ui/assets"
)

func makeTestTrayPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 122, B: 24, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func openHeadlessController(t *testing.T, width, height int) (*Controller, *emapp.AppService, *vapp.Driver) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	hooks := &emapp.RuntimeHooks{}
	iconBytes := makeTestTrayPNG(t)
	svc := emapp.NewAppService(cfg, dir, nil, nil, iconBytes, hooks)
	t.Cleanup(func() { _ = svc.Shutdown() })

	ctrl := NewController(svc, iconBytes, false)
	ctrl.BindHooks(hooks)
	ctrl.openURL = func(string) error { return nil }
	t.Cleanup(func() {
		ctrl.stopPolicyTunerTimer()
		ctrl.stopAccountsOAuthPoll()
	})

	page := ui.NewPage(ctrl.PageConfig())
	driver, err := vapp.NewDriver(desktop.Configure(page, ctrl.AttachWindowSync(vapp.Config{
		Title:  WindowTitle,
		Width:  width,
		Height: height,
	})), nil)
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}
	t.Cleanup(driver.Close)
	return ctrl, svc, driver
}

func screenContainsText(driver *vapp.Driver, sub string) bool {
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

func clickHitByLabel(t *testing.T, driver *vapp.Driver, prefix string) {
	t.Helper()
	_ = driver.Pump()
	for _, hit := range driver.Snapshot().Hits {
		if strings.Contains(hit.Label, prefix) {
			b := hit.Bounds
			if err := driver.Click(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
				t.Fatalf("click %q failed: %v", hit.Label, err)
			}
			_ = driver.Pump()
			return
		}
	}
	var available []string
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label != "" {
			available = append(available, hit.Label)
		}
	}
	t.Fatalf("no hit matching %q on screen; available hits: %v", prefix, available)
}

func waitCondition(t *testing.T, driver *vapp.Driver, cond func() bool, desc string) {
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

func TestDualThemePaletteIntegrity(t *testing.T) {
	if ResolveIsDark(config.ThemeModeLight, vapp.AppearanceDark) {
		t.Fatal("ThemeModeLight must resolve to light even on dark system")
	}
	if !ResolveIsDark(config.ThemeModeDark, vapp.AppearanceLight) {
		t.Fatal("ThemeModeDark must resolve to dark even on light system")
	}
	if ResolveIsDark(config.ThemeModeSystem, vapp.AppearanceLight) {
		t.Fatal("ThemeModeSystem on light OS must resolve to light")
	}
	if !ResolveIsDark(config.ThemeModeSystem, vapp.AppearanceDark) {
		t.Fatal("ThemeModeSystem on dark OS must resolve to dark")
	}

	darkTheme, darkPal := BuildTheme(true)
	lightTheme, lightPal := BuildTheme(false)

	if darkTheme.Background == lightTheme.Background {
		t.Fatal("dark and light theme backgrounds must differ")
	}
	if !darkPal.IsDark || lightPal.IsDark {
		t.Fatal("palette IsDark flag mismatch")
	}
	if darkPal.TextPrimary == lightPal.TextPrimary {
		t.Fatal("dark and light primary text colors must differ")
	}
}

func TestHeadlessDashboardDrawersMiniModeAndThemeSwitch(t *testing.T) {
	ctrl, svc, driver := openHeadlessController(t, FullWindowWidth, FullWindowHeight)

	// Inject rich multi-node snapshot (self + partner node with pools & windows)
	now := time.Now().Unix()
	snap := &emapp.MeshSnapshot{
		GatewayAddr:    "127.0.0.1:17890",
		GatewayRunning: true,
		MeshState:      "Running",
		ThemeMode:      "system",
		RoutingMode:    "manual",
		TargetNodeID:   "self",
		WindowPinned:   true,
		MiniMode:       false,
		Self: quota.PeerNode{
			NodeID:         "em-work-pc",
			Hostname:       "Work-PC",
			IsSelf:         true,
			Online:         true,
			ConnectionMode: "local",
			Status:         &quota.NodeStatus{NodeID: "em-work-pc", Hostname: "Work-PC"},
		},
		Peers: []quota.PeerNode{
			{
				NodeID:         "em-partner-mac",
				Hostname:       "Alex-Studio",
				IsPartner:      true,
				Online:         true,
				ConnectionMode: "p2p",
				LatencyMs:      12,
				Status: &quota.NodeStatus{
					NodeID:     "em-partner-mac",
					Hostname:   "Alex-Studio",
					OwnerLabel: "搭子主机",
					HostPolicy: quota.HostPolicyStatus{
						LendingMode:       "shared_with_reserve",
						ReservePrimaryPct: 20,
					},
					Providers: []quota.ProviderStatus{
						{
							Provider:           "codex",
							PlanType:           "pro",
							AvailableForCaller: true,
							Windows: []quota.QuotaWindow{
								{ID: "window_5h", Label: "5h", State: quota.WindowStateActive, RemainingPct: 82, ResetAtUnix: now + 2400},
								{ID: "window_7d", Label: "周", State: quota.WindowStateActive, RemainingPct: 90, ResetAtUnix: now + 172800},
							},
						},
					},
				},
			},
		},
	}
	ctrl.applySnapshotOnUI(snap)
	// Trigger a clean repaint via harmless theme check
	_ = driver.Snapshot()

	if !screenContainsText(driver, "127.0.0.1:17890") {
		s := driver.Snapshot()
		t.Fatalf("expected gateway address in top bar; labels=%+v texts=%+v", s.Labels, s.Texts)
	}
	if !screenContainsText(driver, "Alex-Studio") || !screenContainsText(driver, "Codex Pro") {
		t.Fatal("expected partner node card and Codex Pro provider on dashboard")
	}

	// 1. Collapse provider box and verify compact summary renders
	clickHitByLabel(t, driver, "折叠或展开 Codex Pro")
	if !screenContainsText(driver, "5h 82%") {
		t.Fatal("expected collapsed summary '5h 82%' after clicking provider header")
	}

	// 2. Switch to unapproved partner node -> triggers corporate compliance modal (PRD U-03)
	clickHitByLabel(t, driver, "借用")
	waitCondition(t, driver, func() bool {
		return ctrl.state.PendingConfirm != nil
	}, "PendingConfirm compliance state")
	if !screenContainsText(driver, "切换至远端节点确认") {
		t.Fatal("expected corporate compliance modal headline on screen")
	}

	clickHitByLabel(t, driver, "确认切换")
	waitCondition(t, driver, func() bool {
		curCfg := svc.GetConfig()
		return curCfg.IsExternalNodeApproved("em-partner-mac") &&
			curCfg.TargetNodeID == "em-partner-mac"
	}, "partner node approval and route switch")

	// 3. Cycle theme mode from Top Bar (system -> light)
	clickHitByLabel(t, driver, "外观：跟随系统")
	waitCondition(t, driver, func() bool {
		return svc.GetConfig().ThemeMode == config.ThemeModeLight && !ctrl.palette.IsDark
	}, "ThemeModeLight persistence and palette switch")

	// 4. Navigate through all three secondary drawers and back
	clickHitByLabel(t, driver, "订阅凭证管理")
	if !screenContainsText(driver, "订阅凭证") || !screenContainsText(driver, "OpenAI Codex") {
		t.Fatal("expected AccountsView to render provider OAuth cards")
	}
	clickHitByLabel(t, driver, "返回主面板")

	clickHitByLabel(t, driver, "一键接入 Agent")
	waitCondition(t, driver, func() bool {
		return len(ctrl.state.AgentSnippets) > 0
	}, "AgentSnippets loaded")
	ctrl.wake.Invalidate()
	if !screenContainsText(driver, "Agent 接入配置") {
		t.Fatal("expected AgentConfigView header")
	}
	clickHitByLabel(t, driver, "返回主面板")

	clickHitByLabel(t, driver, "远程设备连接")
	if !screenContainsText(driver, "远程设备连接") || !screenContainsText(driver, "界面外观") {
		t.Fatal("expected Remote Connection view with appearance selector")
	}
	// Switch to Dark Mode inside NetworkView
	clickHitByLabel(t, driver, "深色模式")
	waitCondition(t, driver, func() bool {
		return svc.GetConfig().ThemeMode == config.ThemeModeDark && ctrl.palette.IsDark
	}, "ThemeModeDark from NetworkView")
	clickHitByLabel(t, driver, "返回主面板")

	// 5. Switch to 292x72 Mini Floating HUD mode and expand back
	clickHitByLabel(t, driver, "迷你悬浮条模式")
	waitCondition(t, driver, func() bool {
		return ctrl.state.Snapshot != nil && ctrl.state.Snapshot.MiniMode
	}, "MiniMode=true in snapshot")
	clickHitByLabel(t, driver, "展开完整面板")
	waitCondition(t, driver, func() bool {
		return ctrl.state.Snapshot != nil && !ctrl.state.Snapshot.MiniMode
	}, "MiniMode=false after clicking expand")
}

func TestHeadlessPolicyTunerRecentLogAndBorrowBanner(t *testing.T) {
	ctrl, svc, driver := openHeadlessController(t, FullWindowWidth, FullWindowHeight)

	// Start in shared_with_reserve mode so KillBorrowedStreams performs a real state transition to locked.
	initialMode := string(config.LendingModeSharedWithReserve)
	if err := svc.PatchHostPolicy(emapp.HostPolicyPatch{LendingMode: &initialMode}); err != nil {
		t.Fatal(err)
	}
	waitCondition(t, driver, func() bool {
		return ctrl.state.Config.LendingMode == config.LendingModeSharedWithReserve
	}, "initial shared_with_reserve state reflected on UI")

	now := time.Now().Unix()
	ctrl.applySnapshotOnUI(&emapp.MeshSnapshot{
		GatewayAddr:    "127.0.0.1:17890",
		GatewayRunning: true,
		MeshState:      "Running",
		RoutingMode:    "smart_burn",
		WindowPinned:   true,
		Self: quota.PeerNode{
			NodeID:   "em-home-pc",
			Hostname: "Home-PC",
			IsSelf:   true,
			Online:   true,
		},
		ActiveStreams: []quota.ActiveStreamInfo{
			{StreamID: "s1", CallerName: "Work-Laptop", Provider: "codex"},
		},
		Outbound: quota.OutboundActivity{
			InFlightCount:      1,
			ActiveNodeName:     "Home-PC",
			ActiveIsSelf:       true,
			ActiveProvider:     "codex",
			SessionSelfCount:   3,
			SessionRemoteCount: 2,
			RecentRecords: []quota.OutboundRecord{
				{
					ID:            "req-1",
					TimestampUnix: now,
					NodeName:      "Alex-Studio",
					IsSelf:        false,
					Provider:      "codex",
					Model:         "gpt-5.4",
					StatusCode:    200,
					DurationMs:    420,
					WasFailover:   true,
				},
			},
		},
	})

	if !screenContainsText(driver, "推理中 · codex") {
		t.Fatal("expected active inference badge in hero section")
	}
	if !screenContainsText(driver, "Work-Laptop 借用中 ×1") {
		t.Fatal("expected active borrowing indicator in footer")
	}

	// Expand recent request attribution log
	clickHitByLabel(t, driver, "展开请求流水")
	if !screenContainsText(driver, "gpt-5.4") || !screenContainsText(driver, "420ms") {
		t.Fatal("expected recent outbound attribution row after expanding log")
	}

	// Click emergency disconnect on borrowed stream while synthetic ActiveStreams is active -> locks lending mode
	clickHitByLabel(t, driver, "断开")
	waitCondition(t, driver, func() bool {
		return svc.GetConfig().LendingMode == config.LendingModeLocked &&
			ctrl.state.Config.LendingMode == config.LendingModeLocked &&
			ctrl.state.Snapshot != nil && len(ctrl.state.Snapshot.ActiveStreams) == 0
	}, "KillBorrowedStreams locking lending mode")

	// Expand inline lending policy tuner
	clickHitByLabel(t, driver, "展开出借参数微调")
	if !screenContainsText(driver, "5h 保留%") || !screenContainsText(driver, "并发上限") {
		t.Fatal("expected inline lending policy numeric fields")
	}

	// Entering an out-of-range concurrency value ("5", valid 1..3) must show an inline hint
	// and must not silently overwrite config.
	clickHitByLabel(t, driver, "并发上限")
	if err := driver.Key(gfx.KeyBackspace, 0); err != nil {
		t.Fatalf("backspace failed: %v", err)
	}
	if err := driver.Type("5"); err != nil {
		t.Fatalf("type '5' failed: %v", err)
	}
	_ = driver.Pump()
	if !screenContainsText(driver, "并发上限需为 1–3") {
		t.Fatalf("expected inline validation hint for out-of-range concurrency; error=%q", ctrl.state.PolicyTunerError)
	}
	if svc.GetConfig().MaxConcurrentStreams != 2 {
		t.Fatalf("out-of-range input should not mutate config, got %d", svc.GetConfig().MaxConcurrentStreams)
	}

	// Correct concurrency to "3" while concurrently toggling KeepAwake via AppService;
	// after debounce completes, both fields and Locked lending mode must be preserved without rollback.
	awake := true
	if err := svc.PatchHostPolicy(emapp.HostPolicyPatch{KeepAwake: &awake}); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyBackspace, 0); err != nil {
		t.Fatalf("backspace failed: %v", err)
	}
	if err := driver.Type("3"); err != nil {
		t.Fatalf("type '3' failed: %v", err)
	}
	_ = driver.Pump()
	if ctrl.state.PolicyTunerError != "" {
		t.Fatalf("expected validation error to clear, got %q", ctrl.state.PolicyTunerError)
	}
	waitCondition(t, driver, func() bool {
		cfg := svc.GetConfig()
		return cfg.MaxConcurrentStreams == 3 && cfg.KeepAwake && cfg.LendingMode == config.LendingModeLocked
	}, "debounced policy tuner commit preserving concurrent KeepAwake and Locked mode")
}

func TestHeadlessNetworkFormChineseIMEAndSave(t *testing.T) {
	ctrl, svc, driver := openHeadlessController(t, FullWindowWidth, FullWindowHeight)

	var openedURL string
	ctrl.openURL = func(u string) error {
		openedURL = u
		return nil
	}

	// 1. Dashboard home entry card opens DrawerNetwork ("远程设备连接") directly.
	if !screenContainsText(driver, "+ 连接其他电脑 / 共享给好友") {
		t.Fatal("expected home entry card for remote device connection on dashboard")
	}
	clickHitByLabel(t, driver, "首页连接远程设备")
	if ctrl.state.Drawer != DrawerNetwork {
		t.Fatalf("expected DrawerNetwork after clicking home entry card, got %v", ctrl.state.Drawer)
	}

	// 2. Unlogged state shows one-click login CTA and collapsed Advanced Network drawer.
	if !screenContainsText(driver, "一键登录免费 Tailscale 组网") || !screenContainsText(driver, "一键浏览器登录") {
		t.Fatal("expected unlogged Tailscale login CTA in Remote Connection view")
	}
	if ctrl.state.NetShowAdvanced || screenContainsText(driver, "AI 出站代理（仅用于海外模型 API）") {
		t.Fatal("expected Advanced Network section collapsed by default")
	}

	// 3. Inject online mesh snapshot with local em- hostname and peers; verify badge, guide interpolation & inline owner name save.
	ctrl.applySnapshotOnUI(&emapp.MeshSnapshot{
		GatewayAddr:    "127.0.0.1:17890",
		GatewayRunning: true,
		MeshState:      "Running",
		Self: quota.PeerNode{
			NodeID:      "self-1",
			Hostname:    "em-hyc-pc",
			TailscaleIP: "100.64.0.1",
			IsSelf:      true,
			Online:      true,
		},
		Peers: []quota.PeerNode{
			{
				NodeID:    "peer-own",
				Hostname:  "em-mbp",
				Online:    true,
				LatencyMs: 11,
				Status:    &quota.NodeStatus{OwnerLabel: "客厅 MacBook"},
			},
			{
				NodeID:    "peer-friend",
				Hostname:  "em-alex",
				IsPartner: true,
				Online:    true,
				LatencyMs: 26,
			},
		},
	})
	_ = driver.Pump()
	if !screenContainsText(driver, "组网在线") || !screenContainsText(driver, "em-hyc-pc") {
		t.Fatal("expected online status badge with em-hyc-pc")
	}
	if !screenContainsText(driver, "客厅 MacBook") || !screenContainsText(driver, "我的设备") || !screenContainsText(driver, "好友共享") {
		t.Fatal("expected connected peers with role labels inside Card 1")
	}
	if !screenContainsText(driver, "在后台认准 em-hyc-pc") {
		t.Fatal("expected guide card to interpolate local em- hostname")
	}

	// Clicking Tailscale Admin button invokes injectable openURL without spawning a real browser.
	clickHitByLabel(t, driver, "打开 Tailscale 机器后台")
	if openedURL != tailscaleMachinesAdminURL {
		t.Fatalf("expected openURL %q, got %q", tailscaleMachinesAdminURL, openedURL)
	}

	// Focus inline "节点备注名" TextField, input Chinese text, and save via inline button.
	clickHitByLabel(t, driver, "节点备注名")
	if err := driver.Type("家里主力机"); err != nil {
		t.Fatalf("Type Chinese label failed: %v", err)
	}
	_ = driver.Pump()
	clickHitByLabel(t, driver, "保存本机名称")
	waitCondition(t, driver, func() bool {
		return !ctrl.state.NetSaving && svc.GetConfig().OwnerLabel == "家里主力机"
	}, "inline owner label saved")

	// 4. Scroll down, toggle cross-channel fallback (auto-saves), expand Advanced Network, enter proxy + masked local API key, and save.
	if err := driver.Scroll(gfx.ScrollEvent{X: 190, Y: 320, DeltaY: 420, Precise: true}); err != nil {
		t.Fatalf("Scroll NetworkView failed: %v", err)
	}
	clickHitByLabel(t, driver, "允许跨渠道兜底")
	waitCondition(t, driver, func() bool {
		return !ctrl.state.NetSaving && svc.GetConfig().AllowCrossProtocolFallback
	}, "auto-save cross-channel fallback switch")

	clickHitByLabel(t, driver, "展开高级网络设置")
	if !ctrl.state.NetShowAdvanced {
		t.Fatal("expected Advanced Network section to expand on click")
	}
	if err := driver.Scroll(gfx.ScrollEvent{X: 190, Y: 360, DeltaY: 420, Precise: true}); err != nil {
		t.Fatalf("Scroll expanded Advanced Network failed: %v", err)
	}

	const proxyURL = "socks5://127.0.0.1:7890"
	clickHitByLabel(t, driver, "AI 出站代理")
	if err := driver.Type(proxyURL); err != nil {
		t.Fatalf("Type UpstreamAIProxyURL failed: %v", err)
	}
	const localSecret = "em_local_secret_masked_9876"
	clickHitByLabel(t, driver, "本地网关鉴权密钥")
	if err := driver.Type(localSecret); err != nil {
		t.Fatalf("Type LocalGatewayAPIKey failed: %v", err)
	}
	_ = driver.Pump()
	if screenContainsText(driver, localSecret) {
		t.Fatal("LocalGatewayAPIKey must be masked with .Secure() and never rendered in plaintext")
	}

	// Simulate a concurrent tray host policy change right before saving network settings;
	// atomic UpdateNetworkConfig must NOT clobber LendingMode or KeepAwake.
	awake := true
	mode := string(config.LendingModeSharedWithReserve)
	if err := svc.PatchHostPolicy(emapp.HostPolicyPatch{
		LendingMode: &mode,
		KeepAwake:   &awake,
	}); err != nil {
		t.Fatal(err)
	}

	clickHitByLabel(t, driver, "保存高级网络设置")
	waitCondition(t, driver, func() bool {
		return !ctrl.state.NetSaving && svc.GetConfig().LocalGatewayAPIKey == localSecret
	}, "saveNetworkConfigAsync completed")
	saved := svc.GetConfig()
	if saved.OwnerLabel != "家里主力机" || saved.UpstreamAIProxyURL != proxyURL ||
		saved.LocalGatewayAPIKey != localSecret || !saved.AllowCrossProtocolFallback {
		t.Fatalf("unexpected saved config: OwnerLabel=%q Proxy=%q LocalKey=%q CrossProto=%v NetMsg=%q",
			saved.OwnerLabel, saved.UpstreamAIProxyURL, saved.LocalGatewayAPIKey, saved.AllowCrossProtocolFallback, ctrl.state.NetMsg)
	}
	if saved.LendingMode != config.LendingModeSharedWithReserve || !saved.KeepAwake {
		t.Fatalf("saving network settings clobbered concurrent host policy: mode=%q keepAwake=%v",
			saved.LendingMode, saved.KeepAwake)
	}
}

func TestHeadlessAccountsOAuthFlowsAndMultiPoolMiniHUD(t *testing.T) {
	ctrl, svc, driver := openHeadlessController(t, FullWindowWidth, FullWindowHeight)

	// 1. Verify Antigravity multi-pool NodeCard collapse/expand in Light Mode
	if err := svc.SetThemeMode(string(config.ThemeModeLight)); err != nil {
		t.Fatal(err)
	}
	waitCondition(t, driver, func() bool {
		return !ctrl.palette.IsDark
	}, "Light theme applied before injecting synthetic multi-pool snapshot")
	now := time.Now().Unix()
	ctrl.applySnapshotOnUI(&emapp.MeshSnapshot{
		GatewayAddr:    "127.0.0.1:17890",
		GatewayRunning: true,
		MeshState:      "Running",
		ThemeMode:      "light",
		RoutingMode:    "failover",
		TargetNodeID:   "em-partner-agy",
		Self: quota.PeerNode{
			NodeID:   "em-local",
			Hostname: "Office-Win11",
			IsSelf:   true,
			Online:   true,
		},
		Peers: []quota.PeerNode{
			{
				NodeID:         "em-partner-agy",
				Hostname:       "Alex-Studio",
				IsPartner:      true,
				Online:         true,
				ConnectionMode: "derp",
				DERPRegion:     "tok",
				LatencyMs:      42,
				Status: &quota.NodeStatus{
					NodeID:   "em-partner-agy",
					Hostname: "Alex-Studio",
					Providers: []quota.ProviderStatus{
						{
							Provider:           "gemini",
							DisplayName:        "Google Antigravity",
							PlanType:           "ultra",
							AvailableForCaller: true,
							Pools: []quota.QuotaPool{
								{
									ID:                 "agy_claude_gpt",
									Label:              "Claude 与 GPT",
									AvailableForCaller: true,
									Windows: []quota.QuotaWindow{
										{ID: "window_5h", Label: "5h", State: quota.WindowStateActive, RemainingPct: 75, ResetAtUnix: now + 1800},
									},
								},
								{
									ID:                 "gemini_argon",
									Label:              "Gemini Argon",
									AvailableForCaller: true,
									Windows: []quota.QuotaWindow{
										{ID: "window_5h", Label: "5h", State: quota.WindowStateActive, RemainingPct: 92, ResetAtUnix: now + 7200},
									},
								},
							},
						},
					},
				},
			},
		},
		Outbound: quota.OutboundActivity{
			SessionSelfCount:   4,
			SessionRemoteCount: 9,
			NextRoute: quota.NextRoutePreview{
				NodeID:         "em-partner-agy",
				Hostname:       "Alex-Studio",
				IsSelf:         false,
				IsPartner:      true,
				HasCredentials: true,
			},
		},
	})

	if !screenContainsText(driver, "中继 tok · 42ms") || !screenContainsText(driver, "Claude 与 GPT") {
		t.Fatal("expected DERP relay telemetry and multi-pool labels on NodeCard")
	}
	clickHitByLabel(t, driver, "折叠或展开 Google Antigravity · Ultra")
	if !screenContainsText(driver, "Claude 与 GPT 75%") || !screenContainsText(driver, "可借用") {
		t.Fatal("expected multi-pool collapsed summary with ellipsis keeping availability badge visible")
	}

	// 2. Verify AccountsView OAuth Device Flow (GitHub Copilot user_code), Detected Accounts, and Managed Credentials
	ctrl.state.Drawer = DrawerAccounts
	ctrl.state.AccountsDetected = []cpa.DetectedLocalAuth{
		{Provider: "gemini", ClientName: "Google Antigravity", AccountHint: "hy***@gmail.com", Source: "系统凭据库", AlreadyImported: true},
	}
	ctrl.state.AccountsOAuth = &cpa.OAuthStartResult{
		Provider: "copilot",
		Flow:     "device",
		URL:      "https://github.com/login/device",
		UserCode: "WDJB-4291",
		State:    "st-device-1",
	}
	ctrl.state.AccountsOAuthStatus = "请在浏览器中输入设备验证码完成授权"
	ctrl.state.AccountsCreds = []cpa.CredentialSummary{
		{ID: "cred-1", Provider: "codex", PlanType: "pro", Email: "dev@embermesh.io"},
	}
	ctrl.wake.Invalidate()

	if !screenContainsText(driver, "WDJB-4291") || !screenContainsText(driver, "已同步") || !screenContainsText(driver, "dev@embermesh.io") {
		t.Fatal("expected GitHub device code, detected account badge, and managed credential email in AccountsView")
	}

	// 3. Verify dedicated 292x72 Mini HUD viewport rendering cleanly
	miniCtrl, _, miniDriver := openHeadlessController(t, MiniWindowWidth, MiniWindowHeight)
	miniSnap := *ctrl.state.Snapshot
	miniSnap.MiniMode = true
	miniCtrl.applySnapshotOnUI(&miniSnap)
	if !screenContainsText(miniDriver, "搭子 · Alex-Studio") || !screenContainsText(miniDriver, "75%") || !screenContainsText(miniDriver, "4/9") {
		t.Fatal("expected 292x72 Mini HUD to display attribution title, 75% remaining, and 4/9 session ratio")
	}
}

func TestHeadlessPerProviderSplitRoutingPlanAAndB(t *testing.T) {
	ctrl, svc, driver := openHeadlessController(t, FullWindowWidth, FullWindowHeight)
	now := time.Now().Unix()

	makeSplitSnap := func(cfg config.Config) *emapp.MeshSnapshot {
		return &emapp.MeshSnapshot{
			GatewayAddr:    "127.0.0.1:17890",
			GatewayRunning: true,
			MeshState:      "Running",
			ThemeMode:      string(cfg.ThemeMode),
			RoutingMode:    string(cfg.RoutingMode),
			TargetNodeID:   cfg.TargetNodeID,
			ProviderRoutes: cfg.ProviderRoutes,
			WindowPinned:   true,
			Self: quota.PeerNode{
				NodeID:         "em-local",
				Hostname:       "Office-PC",
				IsSelf:         true,
				Online:         true,
				ConnectionMode: "local",
				Status: &quota.NodeStatus{
					NodeID:   "em-local",
					Hostname: "Office-PC",
					Providers: []quota.ProviderStatus{
						{
							Provider:           "gemini",
							DisplayName:        "Google Antigravity",
							PlanType:           "pro",
							AvailableForCaller: true,
							Windows:            []quota.QuotaWindow{{ID: "window_5h", Label: "5h", State: quota.WindowStateActive, RemainingPct: 92, ResetAtUnix: now + 3600}},
						},
					},
				},
			},
			Peers: []quota.PeerNode{
				{
					NodeID:         "em-peer-codex",
					Hostname:       "Codex-Box",
					Online:         true,
					ConnectionMode: "p2p",
					LatencyMs:      11,
					Status: &quota.NodeStatus{
						NodeID:   "em-peer-codex",
						Hostname: "Codex-Box",
						Providers: []quota.ProviderStatus{
							{
								Provider:           "codex",
								PlanType:           "pro",
								AvailableForCaller: true,
								Windows:            []quota.QuotaWindow{{ID: "window_5h", Label: "5h", State: quota.WindowStateActive, RemainingPct: 88, ResetAtUnix: now + 2400}},
							},
						},
					},
				},
				{
					NodeID:         "em-peer-claude",
					Hostname:       "Claude-Box",
					IsPartner:      true,
					Online:         true,
					ConnectionMode: "p2p",
					LatencyMs:      19,
					Status: &quota.NodeStatus{
						NodeID:   "em-peer-claude",
						Hostname: "Claude-Box",
						Providers: []quota.ProviderStatus{
							{
								Provider:           "claude",
								PlanType:           "max",
								AvailableForCaller: true,
								Windows:            []quota.QuotaWindow{{ID: "window_5h", Label: "5h", State: quota.WindowStateActive, RemainingPct: 91, ResetAtUnix: now + 5400}},
							},
						},
					},
				},
			},
		}
	}

	ctrl.applySnapshotOnUI(makeSplitSnap(svc.GetConfig()))
	_ = driver.Pump()

	// Verify Plan A scope pills render cleanly within window bounds.
	for _, pillLabel := range []string{"筛选渠道 全部", "筛选渠道 Claude", "筛选渠道 Codex", "筛选渠道 Antigravity"} {
		found := false
		for _, hit := range driver.Snapshot().Hits {
			if hit.Label == pillLabel {
				found = true
				if hit.Bounds.X < 0 || hit.Bounds.X+hit.Bounds.Width > FullWindowWidth {
					t.Fatalf("scope pill %q overflows window width: bounds=%+v", pillLabel, hit.Bounds)
				}
				break
			}
		}
		if !found {
			t.Fatalf("expected scope pill %q on screen", pillLabel)
		}
	}

	// Plan B: inline pick Codex on Codex-Box directly from "All" view -> triggers compliance confirm mentioning Codex.
	clickHitByLabel(t, driver, "选用 Codex-Box 的 Codex")
	waitCondition(t, driver, func() bool {
		return ctrl.state.PendingConfirm != nil && ctrl.state.PendingConfirm.Provider == "codex"
	}, "compliance modal for Codex provider switch")
	if !screenContainsText(driver, "本机 Codex 推理请求") {
		t.Fatal("expected compliance modal to mention Codex provider")
	}
	clickHitByLabel(t, driver, "确认切换")
	waitCondition(t, driver, func() bool {
		m, tgt, ok := ctrl.state.Config.EffectiveRoutingForProvider("codex")
		return ok && m == config.RoutingModeManual && tgt == "em-peer-codex"
	}, "Codex bound to em-peer-codex on UI")

	// Re-apply full synthetic multi-peer snapshot synced with persisted config (AppService has nil tsnet node in test).
	ctrl.applySnapshotOnUI(makeSplitSnap(svc.GetConfig()))
	_ = driver.Pump()

	// Scroll node list down so the second peer card (Claude-Box) is squarely within the visible scroll viewport.
	if err := driver.Scroll(gfx.ScrollEvent{X: 190, Y: 340, DeltaY: 160, Precise: true}); err != nil {
		t.Fatalf("scroll node list failed: %v", err)
	}
	_ = driver.Pump()

	// Plan B: inline pick Claude on Claude-Box -> triggers compliance confirm mentioning Claude.
	clickHitByLabel(t, driver, "选用 Claude-Box 的 Claude")
	waitCondition(t, driver, func() bool {
		return ctrl.state.PendingConfirm != nil && ctrl.state.PendingConfirm.Provider == "claude"
	}, "compliance modal for Claude provider switch")
	if !screenContainsText(driver, "本机 Claude 推理请求") {
		t.Fatal("expected compliance modal to mention Claude provider")
	}
	clickHitByLabel(t, driver, "确认切换")
	waitCondition(t, driver, func() bool {
		m, tgt, ok := ctrl.state.Config.EffectiveRoutingForProvider("claude")
		return ok && m == config.RoutingModeManual && tgt == "em-peer-claude"
	}, "Claude bound to em-peer-claude on UI")

	// Sync synthetic snapshot with updated config and verify Hero split summary & Mini HUD split title.
	ctrl.applySnapshotOnUI(makeSplitSnap(svc.GetConfig()))
	if !screenContainsText(driver, "多渠道独立路由") ||
		!screenContainsText(driver, "Codex · Codex-Box") ||
		!screenContainsText(driver, "Claude · Claude-Box") ||
		!screenContainsText(driver, "Antigravity · 本机") {
		t.Fatal("expected Hero section to display multi-provider split summary chips")
	}

	// Verify Mini HUD reflects split mode cleanly.
	miniCtrl, _, miniDriver := openHeadlessController(t, MiniWindowWidth, MiniWindowHeight)
	miniSnap := makeSplitSnap(svc.GetConfig())
	miniSnap.MiniMode = true
	miniCtrl.applySnapshotOnUI(miniSnap)
	if !screenContainsText(miniDriver, "分流 ·") {
		t.Fatal("expected Mini HUD to display split routing summary when per-provider overrides are active")
	}

	// Plan A: switch scope strip to Codex and change only Codex strategy to Smart Burn.
	clickHitByLabel(t, driver, "筛选渠道 Codex")
	if ctrl.state.SelectedProvider != "codex" {
		t.Fatalf("expected SelectedProvider=codex, got %q", ctrl.state.SelectedProvider)
	}
	if !screenContainsText(driver, "Codex 算力节点") {
		t.Fatal("expected provider-scoped node header 'Codex 算力节点'")
	}
	clickHitByLabel(t, driver, "临期优先")
	waitCondition(t, driver, func() bool {
		mCodex, _, okCodex := ctrl.state.Config.EffectiveRoutingForProvider("codex")
		mClaude, tgtClaude, okClaude := ctrl.state.Config.EffectiveRoutingForProvider("claude")
		return okCodex && mCodex == config.RoutingModeSmartBurn &&
			okClaude && mClaude == config.RoutingModeManual && tgtClaude == "em-peer-claude"
	}, "Codex switched to smart_burn without disturbing Claude")

	ctrl.applySnapshotOnUI(makeSplitSnap(svc.GetConfig()))
	_ = driver.Pump()

	// Clear only Codex via "跟随全局" button while in Codex scope.
	clickHitByLabel(t, driver, "跟随全局")
	waitCondition(t, driver, func() bool {
		_, _, hasCodex := ctrl.state.Config.EffectiveRoutingForProvider("codex")
		_, _, hasClaude := ctrl.state.Config.EffectiveRoutingForProvider("claude")
		return !hasCodex && hasClaude
	}, "Codex cleared back to global while Claude remains overridden")

	// Return to "全部" and clear all overrides via "恢复统一".
	ctrl.applySnapshotOnUI(makeSplitSnap(svc.GetConfig()))
	clickHitByLabel(t, driver, "筛选渠道 全部")
	clickHitByLabel(t, driver, "恢复统一")
	waitCondition(t, driver, func() bool {
		return len(ctrl.state.Config.ProviderRoutes) == 0 && len(svc.GetConfig().ProviderRoutes) == 0
	}, "all provider overrides cleared via 恢复统一")
}

func TestEmbeddedFontsAndTypographyStacks(t *testing.T) {
	if len(assets.InterRegularTTF) == 0 {
		t.Fatal("expected InterRegularTTF to be embedded and non-empty")
	}
	if len(assets.InterMediumTTF) == 0 {
		t.Fatal("expected InterMediumTTF to be embedded and non-empty")
	}
	if len(assets.InterSemiBoldTTF) == 0 {
		t.Fatal("expected InterSemiBoldTTF to be embedded and non-empty")
	}
	if len(assets.JetBrainsMonoRegularTTF) == 0 {
		t.Fatal("expected JetBrainsMonoRegularTTF to be embedded and non-empty")
	}
	if len(assets.JetBrainsMonoMediumTTF) == 0 {
		t.Fatal("expected JetBrainsMonoMediumTTF to be embedded and non-empty")
	}

	prose := ProseFontFace()
	if prose == 0 {
		t.Fatal("expected ProseFontFace() to return a non-zero font face")
	}
	if got := ProseFontFace(); got != prose {
		t.Fatalf("expected ProseFontFace() to be cached, got %v vs %v", got, prose)
	}

	mono := CodeMonoFace()
	if mono == 0 {
		t.Fatal("expected CodeMonoFace() to return a non-zero mono face")
	}
	if got := CodeMonoFace(); got != mono {
		t.Fatalf("expected CodeMonoFace() to be cached, got %v vs %v", got, mono)
	}

	// Verify InstallEmbeddedFonts is safe and idempotent when invoked multiple times.
	InstallEmbeddedFonts()
	InstallEmbeddedFonts()
}
