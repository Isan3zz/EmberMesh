package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"embermesh/internal/config"
	"embermesh/internal/quota"
	"embermesh/internal/ui/assets"
)

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 30, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRenderTrayIconWithBadge(t *testing.T) {
	base := makeTinyPNG(t)
	for _, st := range []TrayBadgeState{TrayStateHealthy, TrayStateRemoteQuota, TrayStateWarning, TrayStateCritical, TrayStateBorrowing} {
		out := RenderTrayIconWithBadge(base, st)
		if len(out) == 0 {
			t.Fatalf("empty output for state %d", st)
		}
		if _, err := png.Decode(bytes.NewReader(out)); err != nil {
			t.Fatalf("invalid png output for state %d: %v", st, err)
		}
	}
}

func TestAppServiceRoutingComplianceAndHostPolicy(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	var emittedEvents []string
	var latestSnap *MeshSnapshot
	var observedTheme config.ThemeMode

	svc := NewAppService(cfg, dir, nil, nil, makeTinyPNG(t), &RuntimeHooks{
		Emit: func(name string, _ any) {
			emittedEvents = append(emittedEvents, name)
		},
		OnSnapshot: func(snap *MeshSnapshot) {
			latestSnap = snap
		},
		OnThemeChanged: func(mode config.ThemeMode) {
			observedTheme = mode
		},
	})
	defer func() { _ = svc.Shutdown() }()

	// Switching to an unapproved external peer must demand compliance confirmation first (PRD U-03).
	err := svc.SetRoutingPolicy("manual", "node-partner-1", false)
	if err == nil || err.Error() != ErrComplianceConfirmRequired {
		t.Fatalf("expected %s, got %v", ErrComplianceConfirmRequired, err)
	}

	// Confirming external node succeeds and persists approval.
	if err := svc.SetRoutingPolicy("manual", "node-partner-1", true); err != nil {
		t.Fatalf("confirmed SetRoutingPolicy failed: %v", err)
	}
	loaded, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.TargetNodeID != "node-partner-1" || !loaded.IsExternalNodeApproved("node-partner-1") {
		t.Fatalf("expected persisted approval and target, got %+v", loaded)
	}

	// Update host policy & pairing secret generation.
	if err := svc.UpdateHostPolicy(HostPolicyInput{
		LendingMode:          string(config.LendingModeExpiringOnly),
		ReservePrimaryPct:    20,
		ReserveSecondaryPct:  10,
		ExpiringOnlyMinutes:  45,
		MaxConcurrentStreams: 2,
		KeepAwake:            false,
		OwnerLabel:           "家里主机",
	}); err != nil {
		t.Fatalf("UpdateHostPolicy failed: %v", err)
	}
	secret, err := svc.GeneratePairingSecret()
	if err != nil || len(secret) < 16 {
		t.Fatalf("GeneratePairingSecret failed: secret=%q err=%v", secret, err)
	}
	if len(emittedEvents) == 0 || latestSnap == nil {
		t.Fatal("expected mesh:peers_updated events and typed OnSnapshot callback to be emitted")
	}

	// Verify SetThemeMode and CycleThemeMode persistence + hook notifications.
	if err := svc.SetThemeMode("invalid"); err == nil {
		t.Fatal("expected invalid theme mode to fail")
	}
	nextTheme, err := svc.CycleThemeMode()
	if err != nil || nextTheme != config.ThemeModeLight || observedTheme != config.ThemeModeLight {
		t.Fatalf("expected cycle system -> light, got next=%q observed=%q err=%v", nextTheme, observedTheme, err)
	}
	if latestSnap.ThemeMode != string(config.ThemeModeLight) {
		t.Fatalf("expected snapshot ThemeMode=light, got %q", latestSnap.ThemeMode)
	}
	nextTheme, err = svc.CycleThemeMode()
	if err != nil || nextTheme != config.ThemeModeDark {
		t.Fatalf("expected cycle light -> dark, got %q err=%v", nextTheme, err)
	}
	nextTheme, err = svc.CycleThemeMode()
	if err != nil || nextTheme != config.ThemeModeSystem {
		t.Fatalf("expected cycle dark -> system, got %q err=%v", nextTheme, err)
	}
}

func TestPatchHostPolicyFieldAtomicityAndValidation(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	svc := NewAppService(cfg, dir, nil, nil, makeTinyPNG(t), &RuntimeHooks{})
	defer func() { _ = svc.Shutdown() }()

	// Out-of-range values must return errors rather than silently failing or mutating config.
	badRes := 99.0
	if err := svc.PatchHostPolicy(HostPolicyPatch{ReservePrimaryPct: &badRes}); err == nil {
		t.Fatal("expected reserve_primary_pct=99 to fail")
	}
	badExp := 2
	if err := svc.PatchHostPolicy(HostPolicyPatch{ExpiringOnlyMinutes: &badExp}); err == nil {
		t.Fatal("expected expiring_only_minutes=2 to fail")
	}
	badMax := 5
	if err := svc.PatchHostPolicy(HostPolicyPatch{MaxConcurrentStreams: &badMax}); err == nil {
		t.Fatal("expected max_concurrent_streams=5 to fail")
	}

	// Disjoint concurrent patches must all be preserved on disk without losing fields.
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		v := 25.0
		if err := svc.PatchHostPolicy(HostPolicyPatch{ReservePrimaryPct: &v}); err != nil {
			t.Errorf("patch reserve failed: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		v := 120
		if err := svc.PatchHostPolicy(HostPolicyPatch{ExpiringOnlyMinutes: &v}); err != nil {
			t.Errorf("patch expiring failed: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		v := 3
		if err := svc.PatchHostPolicy(HostPolicyPatch{MaxConcurrentStreams: &v}); err != nil {
			t.Errorf("patch max streams failed: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		awake := true
		mode := string(config.LendingModeSharedWithReserve)
		if err := svc.PatchHostPolicy(HostPolicyPatch{KeepAwake: &awake, LendingMode: &mode}); err != nil {
			t.Errorf("patch awake/mode failed: %v", err)
		}
	}()
	wg.Wait()

	loaded, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ReservePrimaryPct != 25 || loaded.ExpiringOnlyMinutes != 120 ||
		loaded.MaxConcurrentStreams != 3 || !loaded.KeepAwake ||
		loaded.LendingMode != config.LendingModeSharedWithReserve {
		t.Fatalf("disjoint concurrent patches lost fields: %+v", loaded)
	}
}

func TestUpdateNetworkConfigAtomicOwnerLabelPreservesHostPolicy(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	svc := NewAppService(cfg, dir, nil, nil, makeTinyPNG(t), &RuntimeHooks{})
	defer func() { _ = svc.Shutdown() }()

	awake := true
	mode := string(config.LendingModeSharedWithReserve)
	res := 25.0
	if err := svc.PatchHostPolicy(HostPolicyPatch{
		LendingMode:       &mode,
		KeepAwake:         &awake,
		ReservePrimaryPct: &res,
	}); err != nil {
		t.Fatal(err)
	}

	label := "工作室主力机"
	if err := svc.UpdateNetworkConfig(NetworkConfigInput{
		OwnerLabel:                 &label,
		LocalGatewayAPIKey:         "em_local_secret_42",
		AllowCrossProtocolFallback: true,
	}); err != nil {
		t.Fatalf("UpdateNetworkConfig failed: %v", err)
	}

	loaded, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OwnerLabel != "工作室主力机" || loaded.LocalGatewayAPIKey != "em_local_secret_42" || !loaded.AllowCrossProtocolFallback {
		t.Fatalf("expected network fields + owner label saved, got %+v", loaded)
	}
	if loaded.LendingMode != config.LendingModeSharedWithReserve || !loaded.KeepAwake || loaded.ReservePrimaryPct != 25 {
		t.Fatalf("UpdateNetworkConfig unexpectedly altered host policy: %+v", loaded)
	}

	// Nil OwnerLabel preserves existing OwnerLabel for callers that omit it.
	if err := svc.UpdateNetworkConfig(NetworkConfigInput{
		LocalGatewayAPIKey: "em_local_secret_99",
	}); err != nil {
		t.Fatal(err)
	}
	if got := svc.GetConfig().OwnerLabel; got != "工作室主力机" {
		t.Fatalf("expected nil OwnerLabel to preserve %q, got %q", "工作室主力机", got)
	}
}

func TestAdaptTrayIconForLightSurface(t *testing.T) {
	// Empty or invalid inputs pass through untouched.
	if got := AdaptTrayIconForLightSurface(nil); len(got) != 0 {
		t.Fatalf("expected empty output for nil input, got %d bytes", len(got))
	}
	bad := []byte("not-a-png")
	if got := AdaptTrayIconForLightSurface(bad); !bytes.Equal(got, bad) {
		t.Fatalf("expected invalid PNG to pass through untouched")
	}

	// Synthetic icon: silver left half, orange right half, transparent border.
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 2; y <= 13; y++ {
		for x := 2; x <= 6; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 210, G: 213, B: 220, A: 255})
		}
		for x := 9; x <= 13; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 250, G: 120, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	adaptedBytes := AdaptTrayIconForLightSurface(buf.Bytes())
	adapted, err := png.Decode(bytes.NewReader(adaptedBytes))
	if err != nil {
		t.Fatalf("decode adapted png: %v", err)
	}

	topLeft := color.NRGBAModel.Convert(adapted.At(4, 2)).(color.NRGBA)
	botLeft := color.NRGBAModel.Convert(adapted.At(4, 13)).(color.NRGBA)
	if topLeft != (color.NRGBA{R: 82, G: 82, B: 91, A: 255}) {
		t.Fatalf("expected top silver pixel to become #52525B, got %+v", topLeft)
	}
	if botLeft != (color.NRGBA{R: 63, G: 63, B: 70, A: 255}) {
		t.Fatalf("expected bottom silver pixel to become #3F3F46, got %+v", botLeft)
	}
	orangePx := color.NRGBAModel.Convert(adapted.At(11, 8)).(color.NRGBA)
	if orangePx != (color.NRGBA{R: 250, G: 120, B: 30, A: 255}) {
		t.Fatalf("expected orange flame pixel untouched, got %+v", orangePx)
	}
	transparentPx := color.NRGBAModel.Convert(adapted.At(0, 0)).(color.NRGBA)
	if transparentPx.A != 0 {
		t.Fatalf("expected transparent pixel untouched, got %+v", transparentPx)
	}

	// Verify real embedded trayicon.png asset adapts cleanly without touching the orange flame.
	realAsset := assets.TrayIconPNG
	if len(realAsset) == 0 {
		t.Fatal("embedded assets.TrayIconPNG is empty")
	}
	realAdaptedBytes := AdaptTrayIconForLightSurface(realAsset)
	realAdapted, err := png.Decode(bytes.NewReader(realAdaptedBytes))
	if err != nil {
		t.Fatalf("decode adapted real trayicon: %v", err)
	}
	leftFlame := color.NRGBAModel.Convert(realAdapted.At(76, 138)).(color.NRGBA)
	if leftFlame.A != 255 || leftFlame.R > 85 || leftFlame.G > 85 || leftFlame.B > 95 {
		t.Fatalf("expected real trayicon left flame to be dark charcoal, got %+v", leftFlame)
	}
	rightFlame := color.NRGBAModel.Convert(realAdapted.At(102, 166)).(color.NRGBA)
	if rightFlame.A != 255 || rightFlame.R < 240 || rightFlame.B > 50 {
		t.Fatalf("expected real trayicon right flame to remain orange, got %+v", rightFlame)
	}
}

func TestRefreshTrayUISelectsLightOrDarkSurface(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()

	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 4; y < 28; y++ {
		for x := 4; x < 14; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 210, G: 213, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	lightSurface := false
	var lastIcon []byte
	svc := NewAppService(cfg, dir, nil, nil, buf.Bytes(), &RuntimeHooks{
		IsLightTraySurface: func() bool { return lightSurface },
		UpdateTray: func(_, _ string, icon []byte) {
			lastIcon = icon
		},
	})
	defer func() { _ = svc.Shutdown() }()

	svc.RefreshTrayUI()
	darkImg, err := png.Decode(bytes.NewReader(lastIcon))
	if err != nil {
		t.Fatalf("decode dark-surface tray icon: %v", err)
	}
	darkPx := color.NRGBAModel.Convert(darkImg.At(8, 12)).(color.NRGBA)
	if darkPx.R < 180 {
		t.Fatalf("expected silver flame on dark taskbar, got %+v", darkPx)
	}

	lightSurface = true
	svc.RefreshTrayUI()
	lightImg, err := png.Decode(bytes.NewReader(lastIcon))
	if err != nil {
		t.Fatalf("decode light-surface tray icon: %v", err)
	}
	lightPx := color.NRGBAModel.Convert(lightImg.At(8, 12)).(color.NRGBA)
	if lightPx.R > 90 || lightPx.G > 90 || lightPx.B > 100 {
		t.Fatalf("expected dark charcoal flame on light taskbar, got %+v", lightPx)
	}
}

func TestAppServicePerProviderRoutingComplianceAndUnify(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	var lastTooltip string
	svc := NewAppService(cfg, dir, nil, nil, makeTinyPNG(t), &RuntimeHooks{
		UpdateTray: func(_, tooltip string, _ []byte) {
			lastTooltip = tooltip
		},
	})
	defer func() { _ = svc.Shutdown() }()

	// Unapproved external peer for a single provider must demand compliance confirmation first (PRD U-03).
	if err := svc.SetProviderRoutingPolicy("codex", "manual", "node-codex-b", false); err == nil || err.Error() != ErrComplianceConfirmRequired {
		t.Fatalf("expected %s, got %v", ErrComplianceConfirmRequired, err)
	}
	if _, _, has := svc.GetConfig().EffectiveRoutingForProvider("codex"); has {
		t.Fatal("unconfirmed per-provider switch must not mutate config")
	}

	// Confirm codex -> node-codex-b, claude -> failover node-claude-c, antigravity -> self.
	if err := svc.SetProviderRoutingPolicy("codex", "manual", "node-codex-b", true); err != nil {
		t.Fatalf("SetProviderRoutingPolicy codex failed: %v", err)
	}
	if err := svc.SetProviderRoutingPolicy("claude", "failover", "node-claude-c", true); err != nil {
		t.Fatalf("SetProviderRoutingPolicy claude failed: %v", err)
	}
	if err := svc.SetProviderRoutingPolicy("antigravity", "manual", "self", false); err != nil {
		t.Fatalf("SetProviderRoutingPolicy antigravity failed: %v", err)
	}

	loaded, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.IsExternalNodeApproved("node-codex-b") || !loaded.IsExternalNodeApproved("node-claude-c") {
		t.Fatalf("expected both external nodes approved, got %+v", loaded.ApprovedExternalNodeIDs)
	}
	if loaded.TargetNodeID != "" {
		t.Fatalf("expected global TargetNodeID untouched, got %q", loaded.TargetNodeID)
	}
	if m, tgt, ok := loaded.EffectiveRoutingForProvider("codex"); !ok || m != config.RoutingModeManual || tgt != "node-codex-b" {
		t.Fatalf("unexpected codex route: %q %q %v", m, tgt, ok)
	}
	if m, tgt, ok := loaded.EffectiveRoutingForProvider("claude"); !ok || m != config.RoutingModeFailover || tgt != "node-claude-c" {
		t.Fatalf("unexpected claude route: %q %q %v", m, tgt, ok)
	}
	if m, tgt, ok := loaded.EffectiveRoutingForProvider("gemini"); !ok || m != config.RoutingModeManual || tgt != "self" {
		t.Fatalf("unexpected gemini(antigravity) route: %q %q %v", m, tgt, ok)
	}

	snap, err := svc.GetMeshSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.ProviderRoutes) != 3 {
		t.Fatalf("expected 3 provider routes in snapshot, got %+v", snap.ProviderRoutes)
	}
	if !bytes.Contains([]byte(lastTooltip), []byte("分流")) || !bytes.Contains([]byte(lastTooltip), []byte("Antigravity:本机")) {
		t.Fatalf("expected tray tooltip to show split summary, got %q", lastTooltip)
	}

	// Verify GetConfig() returns an isolated deep copy.
	cfgCopy := svc.GetConfig()
	cfgCopy.SetProviderRoute("codex", config.RoutingModeSmartBurn, "tampered")
	if _, tgt, _ := svc.GetConfig().EffectiveRoutingForProvider("codex"); tgt != "node-codex-b" {
		t.Fatalf("GetConfig() shared ProviderRoutes map with service state: got %q", tgt)
	}

	// Clear single provider override keeps others intact.
	if err := svc.ClearProviderRoutingPolicy("claude"); err != nil {
		t.Fatalf("ClearProviderRoutingPolicy failed: %v", err)
	}
	if _, _, has := svc.GetConfig().EffectiveRoutingForProvider("claude"); has {
		t.Fatal("expected claude override cleared")
	}
	if _, _, has := svc.GetConfig().EffectiveRoutingForProvider("codex"); !has {
		t.Fatal("expected codex override preserved")
	}

	// SetUnifiedRoutingPolicy atomically unifies and clears all overrides.
	if err := svc.SetUnifiedRoutingPolicy("smart_burn", "self", true); err != nil {
		t.Fatalf("SetUnifiedRoutingPolicy failed: %v", err)
	}
	afterUnify := svc.GetConfig()
	if afterUnify.RoutingMode != config.RoutingModeSmartBurn || len(afterUnify.ProviderRoutes) != 0 {
		t.Fatalf("expected unified smart_burn with cleared provider routes, got %+v", afterUnify)
	}
}

func TestAppServiceCPAExitHealthState(t *testing.T) {
	dir := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfg := config.Default()
	cfg.LocalGatewayPort = freePort

	var exitedPayload map[string]any
	var lastSnap *MeshSnapshot
	svc := NewAppService(cfg, dir, nil, nil, nil, &RuntimeHooks{
		Emit: func(name string, data any) {
			if name == "cpa:exited" {
				exitedPayload, _ = data.(map[string]any)
			}
		},
		OnSnapshot: func(snap *MeshSnapshot) {
			lastSnap = snap
		},
	})
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = svc.Shutdown() }()

	// With eng == nil, GatewayRunning stays true and RuntimeError is empty.
	snap, _ := svc.GetMeshSnapshot()
	if !snap.GatewayRunning || snap.RuntimeError != "" {
		t.Fatalf("expected healthy gateway before CPA exit, got running=%v err=%q", snap.GatewayRunning, snap.RuntimeError)
	}

	svc.handleCPAExit(errors.New("embedded cpa crashed"))
	if exitedPayload == nil || exitedPayload["error"] != "embedded cpa crashed" {
		t.Fatalf("expected cpa:exited event payload, got %+v", exitedPayload)
	}
	if lastSnap == nil || lastSnap.GatewayRunning || lastSnap.RuntimeError != "embedded cpa crashed" {
		t.Fatalf("expected snapshot unhealthy with RuntimeError, got %+v", lastSnap)
	}
}

func TestAppServiceStatsFlushDebounceAndShutdownPersistence(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	svc := NewAppService(cfg, dir, nil, nil, nil, nil)

	svc.recordServed(250)
	svc.recordFailover(quota.FailoverEvent{FromNode: "em-a", ToNode: "em-b", Reason: "http_502"})

	// In-memory stats reflect updates immediately.
	mem := svc.GetConfig().LocalStats
	if mem.TotalServedCount != 1 || mem.TodayServedCount != 1 || mem.TotalFailoverSavedCount != 1 {
		t.Fatalf("expected immediate in-memory stats update, got %+v", mem)
	}

	// Debounced flush has not yet written config.json synchronously.
	cfgPath := filepath.Join(dir, "config.json")
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected debounced stats not yet flushed to disk, stat err=%v", err)
	}

	// Shutdown must flush pending dirty stats synchronously before returning.
	if err := svc.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config.json after shutdown: %v", err)
	}
	if loaded.LocalStats.TotalServedCount != 1 || loaded.LocalStats.TodayServedCount != 1 || loaded.LocalStats.TotalFailoverSavedCount != 1 {
		t.Fatalf("expected stats persisted on Shutdown, got %+v", loaded.LocalStats)
	}

	// Late flush after Shutdown must not touch disk again.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatalf("remove config.json: %v", err)
	}
	svc.mu.Lock()
	svc.statsDirty = true
	svc.mu.Unlock()
	svc.flushDirtyStats()
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no config write after Shutdown, stat err=%v", err)
	}
}

func TestAppServiceRefreshMeshPublishesSnapshotToHooksAndEventBus(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()

	var hookSnap *MeshSnapshot
	var emittedSnap *MeshSnapshot
	var trayUpdated bool
	svc := NewAppService(cfg, dir, nil, nil, makeTinyPNG(t), &RuntimeHooks{
		Emit: func(name string, data any) {
			if name == "mesh:peers_updated" {
				emittedSnap, _ = data.(*MeshSnapshot)
			}
		},
		OnSnapshot: func(snap *MeshSnapshot) {
			hookSnap = snap
		},
		UpdateTray: func(_, _ string, _ []byte) {
			trayUpdated = true
		},
	})
	defer func() { _ = svc.Shutdown() }()

	ch, unsub := svc.eventBus.Subscribe()
	defer unsub()

	snap, err := svc.RefreshMesh()
	if err != nil {
		t.Fatalf("RefreshMesh failed: %v", err)
	}
	if snap == nil || hookSnap != snap || emittedSnap != snap || !trayUpdated {
		t.Fatalf("expected RefreshMesh to publish identical snapshot to hooks/emit/tray: snap=%v hook=%v emit=%v tray=%v",
			snap != nil, hookSnap == snap, emittedSnap == snap, trayUpdated)
	}
	select {
	case ev := <-ch:
		if ev.Event != "snapshot" {
			t.Fatalf("expected eventBus event 'snapshot', got %q", ev.Event)
		}
		busSnap, ok := ev.Payload.(*MeshSnapshot)
		if !ok || busSnap != snap {
			t.Fatalf("expected eventBus payload to match returned snapshot, got %T", ev.Payload)
		}
	default:
		t.Fatal("expected RefreshMesh to publish 'snapshot' event onto eventBus")
	}
}
