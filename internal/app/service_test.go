package app

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

func TestAppServiceRoutingComplianceAndHostPolicy(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	var emittedEvents []string
	var latestSnap *MeshSnapshot
	var observedTheme config.ThemeMode

	svc := NewAppService(cfg, dir, nil, nil, &RuntimeHooks{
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

	// Update host policy.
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
	svc := NewAppService(cfg, dir, nil, nil, &RuntimeHooks{})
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
	svc := NewAppService(cfg, dir, nil, nil, &RuntimeHooks{})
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

func TestAppServicePerProviderRoutingComplianceAndUnify(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	svc := NewAppService(cfg, dir, nil, nil, &RuntimeHooks{})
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
	svc := NewAppService(cfg, dir, nil, nil, &RuntimeHooks{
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
	svc := NewAppService(cfg, dir, nil, nil, nil)

	svc.recordServed(250)
	svc.recordFailover(quota.FailoverEvent{FromNode: "em-a", ToNode: "em-b", Reason: "http_502"})

	// In-memory stats reflect updates immediately in MeshSnapshot while s.cfg.LocalStats stays clean.
	snap, err := svc.GetMeshSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Stats.TotalServedCount != 1 || snap.Stats.TodayServedCount != 1 || snap.Stats.TotalFailoverSavedCount != 1 {
		t.Fatalf("expected immediate in-memory stats update, got %+v", snap.Stats)
	}
	if !svc.GetConfig().LocalStats.IsZero() {
		t.Fatalf("expected s.cfg.LocalStats to remain zero, got %+v", svc.GetConfig().LocalStats)
	}

	// Debounced flush has not yet written stats.json or config.json synchronously.
	cfgPath := filepath.Join(dir, "config.json")
	statsPath := filepath.Join(dir, config.StatsFilename)
	if _, err := os.Stat(statsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected debounced stats.json not yet flushed to disk, stat err=%v", err)
	}
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected config.json untouched by stats recording, stat err=%v", err)
	}

	// Shutdown must flush pending dirty stats synchronously to stats.json without touching config.json.
	if err := svc.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	loaded, exists, err := config.LoadStats(statsPath)
	if err != nil || !exists {
		t.Fatalf("load stats.json after shutdown: exists=%v err=%v", exists, err)
	}
	if loaded.TotalServedCount != 1 || loaded.TodayServedCount != 1 || loaded.TotalFailoverSavedCount != 1 || loaded.TotalServedDurationMs != 250 {
		t.Fatalf("expected stats persisted to stats.json on Shutdown, got %+v", loaded)
	}
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected config.json untouched on stats Shutdown flush, stat err=%v", err)
	}

	// Late flush after Shutdown must not touch disk again.
	if err := os.Remove(statsPath); err != nil {
		t.Fatalf("remove stats.json: %v", err)
	}
	svc.mu.Lock()
	svc.statsDirty = true
	svc.mu.Unlock()
	svc.flushDirtyStats()
	if _, err := os.Stat(statsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no stats.json write after Shutdown, stat err=%v", err)
	}
}

func TestAppServiceRecordServedFlushesStatsWithoutTouchingConfigJSON(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	statsPath := filepath.Join(dir, config.StatsFilename)

	svc := NewAppService(config.Default(), dir, nil, nil, nil)
	if err := svc.SetThemeMode(string(config.ThemeModeDark)); err != nil {
		t.Fatalf("SetThemeMode failed: %v", err)
	}

	// Backdate config.json mtime so any accidental rewrite is strictly detectable.
	past := time.Now().Add(-15 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(cfgPath, past, past); err != nil {
		t.Fatalf("Chtimes config.json failed: %v", err)
	}
	beforeInfo, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("Stat config.json before: %v", err)
	}
	beforeBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile config.json before: %v", err)
	}

	svc.recordServed(185)
	svc.recordFailover(quota.FailoverEvent{FromNode: "a", ToNode: "b", Reason: "http_429"})
	svc.flushDirtyStats()

	loaded, exists, err := config.LoadStats(statsPath)
	if err != nil || !exists {
		t.Fatalf("expected stats.json persisted, exists=%v err=%v", exists, err)
	}
	if loaded.TodayServedCount != 1 || loaded.TotalServedCount != 1 ||
		loaded.TotalServedDurationMs != 185 || loaded.TotalFailoverSavedCount != 1 {
		t.Fatalf("unexpected stats.json contents: %+v", loaded)
	}

	afterInfo, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("Stat config.json after: %v", err)
	}
	afterBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile config.json after: %v", err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("config.json mtime changed during stats flush: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatalf("config.json bytes changed during stats flush")
	}

	// Verify saving config.json while stats are dirty does NOT drop the pending stats.json flush.
	svc.recordServed(90)
	if err := svc.SetThemeMode(string(config.ThemeModeLight)); err != nil {
		t.Fatalf("SetThemeMode light failed: %v", err)
	}
	if err := svc.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	finalStats, exists, err := config.LoadStats(statsPath)
	if err != nil || !exists || finalStats.TotalServedCount != 2 || finalStats.TotalServedDurationMs != 275 {
		t.Fatalf("expected pending dirty stats preserved across saveCurrentConfig and flushed on Shutdown, got (%+v, %v, %v)", finalStats, exists, err)
	}
}

func TestAppServiceMigratesLegacyConfigStatsToStatsJSON(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	statsPath := filepath.Join(dir, config.StatsFilename)

	today := time.Now().Format("2006-01-02")
	legacyCfg := config.Default()
	legacyCfg.OwnerLabel = "Legacy-Box"
	legacyCfg.LocalStats = config.LocalContributionStats{
		StatsDate:               today,
		TodayServedCount:        4,
		TotalServedCount:        25,
		TotalFailoverSavedCount: 3,
		TotalServedDurationMs:   5100,
	}
	if err := config.Save(cfgPath, legacyCfg); err != nil {
		t.Fatalf("Save legacy config.json failed: %v", err)
	}

	loadedCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load legacy config.json failed: %v", err)
	}
	svc := NewAppService(loadedCfg, dir, nil, nil, nil)

	// 1. Legacy stats must be migrated immediately to stats.json and surfaced in snapshots.
	migrated, exists, err := config.LoadStats(statsPath)
	if err != nil || !exists {
		t.Fatalf("expected migrated stats.json, exists=%v err=%v", exists, err)
	}
	if migrated != legacyCfg.LocalStats {
		t.Fatalf("migrated stats mismatch: got=%+v want=%+v", migrated, legacyCfg.LocalStats)
	}
	snap, err := svc.GetMeshSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Stats != legacyCfg.LocalStats {
		t.Fatalf("snapshot stats mismatch after migration: got=%+v want=%+v", snap.Stats, legacyCfg.LocalStats)
	}

	// 2. Legacy local_stats must be cleared in memory and cleaned from config.json on disk.
	if !svc.GetConfig().LocalStats.IsZero() {
		t.Fatalf("expected in-memory cfg.LocalStats cleared after migration, got %+v", svc.GetConfig().LocalStats)
	}
	reloadedCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload cleaned config.json failed: %v", err)
	}
	if !reloadedCfg.LocalStats.IsZero() || reloadedCfg.OwnerLabel != "Legacy-Box" {
		t.Fatalf("expected cleaned config.json with preserved OwnerLabel and zero LocalStats, got %+v", reloadedCfg)
	}

	// 3. Subsequent stats updates accumulate on top of migrated counters and never touch config.json again.
	past := time.Now().Add(-15 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(cfgPath, past, past); err != nil {
		t.Fatalf("Chtimes config.json failed: %v", err)
	}
	beforeInfo, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	svc.recordServed(400)
	if err := svc.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	afterStats, exists, err := config.LoadStats(statsPath)
	if err != nil || !exists {
		t.Fatalf("reload stats.json failed: exists=%v err=%v", exists, err)
	}
	if afterStats.TodayServedCount != 5 || afterStats.TotalServedCount != 26 || afterStats.TotalServedDurationMs != 5500 {
		t.Fatalf("expected post-migration stats accumulated, got %+v", afterStats)
	}
	afterInfo, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("config.json mtime changed on post-migration stats flush: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
}

func TestMeshControllerSegregatedSubInterfaces(t *testing.T) {
	dir := t.TempDir()
	svc := NewAppService(config.Default(), dir, nil, nil, nil)
	defer func() { _ = svc.Shutdown() }()

	var (
		reader  SnapshotReader = svc
		routing RoutingControl = svc
		lending LendingControl = svc
		network NetworkControl = svc
		account AccountControl = svc
		full    MeshController = svc
	)

	if err := routing.SetNodeAlias("self", "Segregated-Host"); err != nil {
		t.Fatalf("RoutingControl.SetNodeAlias failed: %v", err)
	}
	mode := string(config.LendingModeSharedWithReserve)
	if err := lending.PatchHostPolicy(HostPolicyPatch{LendingMode: &mode}); err != nil {
		t.Fatalf("LendingControl.PatchHostPolicy failed: %v", err)
	}
	if err := network.SetThemeMode(string(config.ThemeModeDark)); err != nil {
		t.Fatalf("NetworkControl.SetThemeMode failed: %v", err)
	}
	if err := network.LogoutTailscale(); err == nil {
		t.Fatal("expected NetworkControl.LogoutTailscale to return error when mesh node is nil")
	}
	if creds, err := account.ListLocalCredentials(); err != nil || len(creds) != 0 {
		t.Fatalf("AccountControl.ListLocalCredentials unexpected: creds=%+v err=%v", creds, err)
	}
	snap, err := reader.GetMeshSnapshot()
	if err != nil || snap.NodeAliases["self"] != "Segregated-Host" || snap.ThemeMode != string(config.ThemeModeDark) {
		t.Fatalf("SnapshotReader.GetMeshSnapshot mismatch: snap=%+v err=%v", snap, err)
	}
	if cfg := full.GetConfig(); cfg.LendingMode != config.LendingModeSharedWithReserve {
		t.Fatalf("MeshController.GetConfig mismatch: %+v", cfg)
	}
}

func TestAppServiceRefreshMeshPublishesSnapshotToHooksAndEventBus(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()

	var hookSnap *MeshSnapshot
	var emittedSnap *MeshSnapshot
	svc := NewAppService(cfg, dir, nil, nil, &RuntimeHooks{
		Emit: func(name string, data any) {
			if name == "mesh:peers_updated" {
				emittedSnap, _ = data.(*MeshSnapshot)
			}
		},
		OnSnapshot: func(snap *MeshSnapshot) {
			hookSnap = snap
		},
	})
	defer func() { _ = svc.Shutdown() }()

	ch, unsub := svc.eventBus.Subscribe()
	defer unsub()

	snap, err := svc.RefreshMesh()
	if err != nil {
		t.Fatalf("RefreshMesh failed: %v", err)
	}
	// Each fan-out consumer receives an independent deep clone with identical content
	// so concurrent UI/eventBus consumers can never race on shared maps/slices.
	if snap == nil || hookSnap == nil || emittedSnap == nil {
		t.Fatalf("expected RefreshMesh to publish snapshot to hooks/emit: snap=%v hook=%v emit=%v",
			snap != nil, hookSnap != nil, emittedSnap != nil)
	}
	if hookSnap == snap || emittedSnap == snap || hookSnap == emittedSnap {
		t.Fatalf("expected fan-out consumers to receive isolated clones, got shared pointers")
	}
	if !reflect.DeepEqual(hookSnap, snap) || !reflect.DeepEqual(emittedSnap, snap) {
		t.Fatalf("expected fan-out snapshot clones to match returned snapshot")
	}
	select {
	case ev := <-ch:
		if ev.Event != "snapshot" {
			t.Fatalf("expected eventBus event 'snapshot', got %q", ev.Event)
		}
		busSnap, ok := ev.Payload.(*MeshSnapshot)
		if !ok || busSnap == nil {
			t.Fatalf("expected *MeshSnapshot payload on eventBus, got %T", ev.Payload)
		}
		if busSnap == snap || busSnap == hookSnap || !reflect.DeepEqual(busSnap, snap) {
			t.Fatalf("expected isolated deep-equal snapshot on eventBus")
		}
	default:
		t.Fatal("expected RefreshMesh to publish 'snapshot' event onto eventBus")
	}
}

func TestMeshSnapshotCloneDeepIsolation(t *testing.T) {
	orig := &MeshSnapshot{
		GatewayAddr:              "127.0.0.1:17890",
		GatewayRunning:           true,
		MeshState:                "Running",
		RoutingMode:              string(config.RoutingModeManual),
		TargetNodeID:             "peer-1",
		ProviderRoutes:           map[string]config.ProviderRoutePolicy{"claude": {RoutingMode: config.RoutingModeManual, TargetNodeID: "peer-1"}},
		NodeAliases:              map[string]string{"self": "MyMac", "peer-1": "HomePC"},
		PendingComplianceNodeIDs: []string{"peer-2"},
		Self: quota.PeerNode{
			NodeID:   "self-1",
			Hostname: "em-local",
			Status: &quota.NodeStatus{
				NodeID: "self-1",
				Providers: []quota.ProviderStatus{{
					Provider:           "claude",
					SupportedProtocols: []string{quota.ProtocolClaudeMessages},
					AvailableModels:    []string{"claude-sonnet-4-5"},
					Windows:            []quota.QuotaWindow{{ID: quota.WindowID5h, RemainingPct: 80}},
					Pools:              []quota.QuotaPool{{ID: "pool-a", AvailableModels: []string{"m1"}, Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, RemainingPct: 80}}}},
				}},
			},
		},
		Peers: []quota.PeerNode{{
			NodeID:   "peer-1",
			Hostname: "em-home",
			Status: &quota.NodeStatus{
				NodeID:    "peer-1",
				Providers: []quota.ProviderStatus{{Provider: "codex", Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, RemainingPct: 50}}}},
			},
		}},
		ActiveStreams: []quota.ActiveStreamInfo{{StreamID: "st-1", CallerNodeID: "peer-1", Provider: "claude"}},
		Outbound: quota.OutboundActivity{
			RecentRecords: []quota.OutboundRecord{{ID: "req-1", SessionID: "sess-1", NodeID: "peer-1"}},
		},
		LastFailover: &quota.FailoverEvent{FromNode: "self-1", ToNode: "peer-1", Reason: "http_429"},
	}

	cp := orig.Clone()
	if cp == orig || !reflect.DeepEqual(cp, orig) {
		t.Fatalf("expected distinct deep-equal clone")
	}

	// Mutate every mutable field in the clone and verify orig is completely untouched.
	cp.ProviderRoutes["claude"] = config.ProviderRoutePolicy{RoutingMode: config.RoutingModeSmartBurn, TargetNodeID: "mutated"}
	cp.ProviderRoutes["codex"] = config.ProviderRoutePolicy{RoutingMode: config.RoutingModeFailover}
	cp.NodeAliases["self"] = "Tampered"
	cp.PendingComplianceNodeIDs[0] = "tampered"
	cp.Self.Status.Providers[0].Windows[0].RemainingPct = 1
	cp.Self.Status.Providers[0].AvailableModels[0] = "tampered"
	cp.Self.Status.Providers[0].Pools[0].Windows[0].RemainingPct = 2
	cp.Peers[0].Status.Providers[0].Windows[0].RemainingPct = 3
	cp.ActiveStreams[0].CallerNodeID = "tampered"
	cp.Outbound.RecentRecords[0].SessionID = "tampered"
	cp.LastFailover.Reason = "tampered"

	if orig.ProviderRoutes["claude"].TargetNodeID != "peer-1" || len(orig.ProviderRoutes) != 1 {
		t.Fatalf("ProviderRoutes mutated in original: %+v", orig.ProviderRoutes)
	}
	if orig.NodeAliases["self"] != "MyMac" {
		t.Fatalf("NodeAliases mutated in original: %+v", orig.NodeAliases)
	}
	if orig.PendingComplianceNodeIDs[0] != "peer-2" {
		t.Fatalf("PendingComplianceNodeIDs mutated in original: %+v", orig.PendingComplianceNodeIDs)
	}
	if orig.Self.Status.Providers[0].Windows[0].RemainingPct != 80 ||
		orig.Self.Status.Providers[0].AvailableModels[0] != "claude-sonnet-4-5" ||
		orig.Self.Status.Providers[0].Pools[0].Windows[0].RemainingPct != 80 {
		t.Fatalf("Self.Status mutated in original: %+v", orig.Self.Status)
	}
	if orig.Peers[0].Status.Providers[0].Windows[0].RemainingPct != 50 {
		t.Fatalf("Peers.Status mutated in original: %+v", orig.Peers[0].Status)
	}
	if orig.ActiveStreams[0].CallerNodeID != "peer-1" {
		t.Fatalf("ActiveStreams mutated in original: %+v", orig.ActiveStreams)
	}
	if orig.Outbound.RecentRecords[0].SessionID != "sess-1" {
		t.Fatalf("Outbound.RecentRecords mutated in original: %+v", orig.Outbound.RecentRecords)
	}
	if orig.LastFailover.Reason != "http_429" {
		t.Fatalf("LastFailover mutated in original: %+v", orig.LastFailover)
	}
	if (*MeshSnapshot)(nil).Clone() != nil {
		t.Fatal("nil MeshSnapshot Clone must return nil")
	}
}

func TestSelfAliasAndCaseRoutingNeverRequiresExternalCompliance(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	svc := NewAppService(cfg, dir, nil, nil, nil)
	defer func() { _ = svc.Shutdown() }()

	svc.peersOverride = func() []quota.PeerNode {
		return []quota.PeerNode{
			{NodeID: "peer-remote-1", Hostname: "em-partner-box", TailscaleIP: "100.64.0.20", Online: true},
		}
	}

	if err := svc.SetNodeAlias("self", "MyStudioMac"); err != nil {
		t.Fatalf("SetNodeAlias self: %v", err)
	}
	if err := svc.SetNodeAlias("peer-remote-1", "PartnerBox"); err != nil {
		t.Fatalf("SetNodeAlias peer: %v", err)
	}

	// Self identifiers ("SELF", case-insensitive selfHost "LOCAL", configured self alias in any case)
	// must NEVER trigger ErrComplianceRequired and must canonicalize to "self".
	for _, target := range []string{"SELF", "Self", "LOCAL", "local", "MyStudioMac", "mystudiomac"} {
		if err := svc.SetRoutingPolicy("manual", target, false); err != nil {
			t.Fatalf("SetRoutingPolicy(%q) unexpectedly failed: %v", target, err)
		}
		if got := svc.GetConfig().TargetNodeID; got != "self" {
			t.Fatalf("SetRoutingPolicy(%q) expected canonical target 'self', got %q", target, got)
		}
		if err := svc.SetProviderRoutingPolicy("claude", "manual", target, false); err != nil {
			t.Fatalf("SetProviderRoutingPolicy(%q) unexpectedly failed: %v", target, err)
		}
		if _, got, ok := svc.GetConfig().EffectiveRoutingForProvider("claude"); !ok || got != "self" {
			t.Fatalf("SetProviderRoutingPolicy(%q) expected canonical target 'self', got %q (ok=%v)", target, got, ok)
		}
	}

	// Direct helper verification with custom selfID/selfHost/aliases.
	customCfg := svc.GetConfig()
	customCfg.SetNodeAlias("node-self-99", "WorkRig")
	for _, id := range []string{"", "self", "SELF", "node-self-99", "em-workhost", "EM-WORKHOST", "mystudiomac", "workrig"} {
		if !svc.isSelfIdentifier(id, "node-self-99", "em-workhost", customCfg) {
			t.Fatalf("expected isSelfIdentifier(%q) = true", id)
		}
	}
	if svc.isSelfIdentifier("peer-remote-1", "node-self-99", "em-workhost", customCfg) {
		t.Fatal("expected remote peer not to match isSelfIdentifier")
	}

	// Unapproved remote peer specified by alias still requires compliance confirmation with sentinel ErrComplianceRequired.
	err := svc.SetRoutingPolicy("manual", "partnerbox", false)
	if !errors.Is(err, ErrComplianceRequired) {
		t.Fatalf("expected ErrComplianceRequired for unapproved remote alias, got %v", err)
	}
	err = svc.SetProviderRoutingPolicy("codex", "manual", "EM-PARTNER-BOX", false)
	if !errors.Is(err, ErrComplianceRequired) {
		t.Fatalf("expected ErrComplianceRequired for unapproved remote hostname, got %v", err)
	}
}

func TestSetPeerBlockedCanonicalizesAndRejectsSelf(t *testing.T) {
	dir := t.TempDir()
	svc := NewAppService(config.Default(), dir, nil, nil, nil)
	defer func() { _ = svc.Shutdown() }()

	svc.peersOverride = func() []quota.PeerNode {
		return []quota.PeerNode{
			{NodeID: "peer-canon-42", Hostname: "em-guest-pc", TailscaleIP: "100.64.0.42", Online: true},
		}
	}
	if err := svc.SetNodeAlias("self", "LocalHostAlias"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetNodeAlias("peer-canon-42", "GuestAlias"); err != nil {
		t.Fatal(err)
	}

	// Blocking self by keyword, case variant, hostname, or alias must be rejected.
	for _, selfTarget := range []string{"self", "SELF", "local", "LOCAL", "localhostalias"} {
		if err := svc.SetPeerBlocked(selfTarget, true); err == nil {
			t.Fatalf("expected SetPeerBlocked(%q, true) to be rejected", selfTarget)
		}
	}

	// Blocking by hostname resolves to canonical NodeID.
	if err := svc.SetPeerBlocked("EM-GUEST-PC", true); err != nil {
		t.Fatalf("SetPeerBlocked by hostname failed: %v", err)
	}
	if cfg := svc.GetConfig(); !cfg.IsNodeBlocked("peer-canon-42") || cfg.IsNodeBlocked("EM-GUEST-PC") {
		t.Fatalf("expected canonical NodeID peer-canon-42 blocked, got %+v", cfg.BlockedNodeIDs)
	}

	// Unblocking by alias resolves to canonical NodeID and clears it.
	if err := svc.SetPeerBlocked("guestalias", false); err != nil {
		t.Fatalf("SetPeerBlocked unblock by alias failed: %v", err)
	}
	if cfg := svc.GetConfig(); cfg.IsNodeBlocked("peer-canon-42") {
		t.Fatalf("expected peer-canon-42 unblocked via alias, got %+v", cfg.BlockedNodeIDs)
	}

	// Blocking by alias also resolves to canonical NodeID.
	if err := svc.SetPeerBlocked("GuestAlias", true); err != nil {
		t.Fatalf("SetPeerBlocked by alias failed: %v", err)
	}
	if cfg := svc.GetConfig(); !cfg.IsNodeBlocked("peer-canon-42") {
		t.Fatalf("expected canonical NodeID peer-canon-42 blocked via alias, got %+v", cfg.BlockedNodeIDs)
	}
}

func TestUpdateHostPolicyStrictValidationBounds(t *testing.T) {
	dir := t.TempDir()
	svc := NewAppService(config.Default(), dir, nil, nil, nil)
	defer func() { _ = svc.Shutdown() }()

	validBase := HostPolicyInput{
		LendingMode:          string(config.LendingModeSharedWithReserve),
		ReservePrimaryPct:    20,
		ReserveSecondaryPct:  10,
		ExpiringOnlyMinutes:  60,
		MaxConcurrentStreams: 2,
		KeepAwake:            false,
		OwnerLabel:           "host",
	}

	cases := []struct {
		name string
		mod  func(*HostPolicyInput)
	}{
		{"nan_primary", func(in *HostPolicyInput) { in.ReservePrimaryPct = math.NaN() }},
		{"inf_primary", func(in *HostPolicyInput) { in.ReservePrimaryPct = math.Inf(1) }},
		{"neg_primary", func(in *HostPolicyInput) { in.ReservePrimaryPct = -1 }},
		{"high_primary", func(in *HostPolicyInput) { in.ReservePrimaryPct = 96 }},
		{"nan_secondary", func(in *HostPolicyInput) { in.ReserveSecondaryPct = math.NaN() }},
		{"inf_secondary", func(in *HostPolicyInput) { in.ReserveSecondaryPct = math.Inf(-1) }},
		{"high_secondary", func(in *HostPolicyInput) { in.ReserveSecondaryPct = 99 }},
		{"low_expiring", func(in *HostPolicyInput) { in.ExpiringOnlyMinutes = 4 }},
		{"high_expiring", func(in *HostPolicyInput) { in.ExpiringOnlyMinutes = 241 }},
		{"low_streams", func(in *HostPolicyInput) { in.MaxConcurrentStreams = 0 }},
		{"high_streams", func(in *HostPolicyInput) { in.MaxConcurrentStreams = 4 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := validBase
			tc.mod(&in)
			if err := svc.UpdateHostPolicy(in); err == nil {
				t.Fatalf("expected UpdateHostPolicy(%s) to fail", tc.name)
			}
		})
	}
}

func TestAppServiceStartFailsOnGatewayBindErrorAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	// Hold a loopback port open to force a deterministic gateway bind conflict.
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve blocker port: %v", err)
	}
	defer func() { _ = blocker.Close() }()

	cfg := config.Default()
	cfg.LocalGatewayPort = blocker.Addr().(*net.TCPAddr).Port
	svc := NewAppService(cfg, dir, nil, nil, nil)

	if err := svc.Start(context.Background()); err == nil {
		_ = svc.Shutdown()
		t.Fatal("expected Start to return error when local gateway port is occupied")
	}

	snap, _ := svc.GetMeshSnapshot()
	if snap.GatewayRunning {
		t.Fatal("expected GatewayRunning=false after gateway bind failure")
	}
	if _, err := os.Stat(filepath.Join(dir, RuntimeInfoFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected runtime.json absent after Start failure, stat err=%v", err)
	}

	// kernel.lock must have been released so a subsequent instance can acquire it cleanly.
	lockCheck := NewKernelLock(dir)
	acquired, err := lockCheck.TryAcquire()
	if err != nil || !acquired {
		t.Fatalf("expected kernel.lock released after Start failure, acquired=%v err=%v", acquired, err)
	}
	_ = lockCheck.Release()
}

func TestAppServiceStartHonorsCancelledContextAndClosedDuringInitRuntime(t *testing.T) {
	t.Run("ctx_cancelled_during_init_runtime", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())

		svc := NewAppService(config.Default(), dir, nil, nil, &RuntimeHooks{
			InitRuntime: func() (*mesh.Node, *cpa.EmbeddedEngine, error) {
				cancel()
				return nil, nil, nil
			},
		})
		err := svc.Start(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		// kernel.lock must be released on early abort.
		lockCheck := NewKernelLock(dir)
		acquired, lockErr := lockCheck.TryAcquire()
		if lockErr != nil || !acquired {
			t.Fatalf("expected kernel.lock released on cancelled Start, acquired=%v err=%v", acquired, lockErr)
		}
		_ = lockCheck.Release()
	})

	t.Run("shutdown_during_init_runtime_never_resurrects", func(t *testing.T) {
		dir := t.TempDir()
		var svc *AppService
		svc = NewAppService(config.Default(), dir, nil, nil, &RuntimeHooks{
			InitRuntime: func() (*mesh.Node, *cpa.EmbeddedEngine, error) {
				_ = svc.Shutdown()
				return nil, nil, nil
			},
		})
		err := svc.Start(context.Background())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled when Shutdown raced InitRuntime, got %v", err)
		}
		svc.mu.RLock()
		stillClosed := svc.closed
		gwReady := svc.gatewayReady
		svc.mu.RUnlock()
		if !stillClosed || gwReady {
			t.Fatalf("expected service to remain closed with gateway not ready, closed=%v gwReady=%v", stillClosed, gwReady)
		}
	})
}

func TestAppServiceShutdownIdempotentAndNoTimerLeak(t *testing.T) {
	dir := t.TempDir()
	svc := NewAppService(config.Default(), dir, nil, nil, nil)

	svc.recordServed(120)
	svc.recordFailover(quota.FailoverEvent{FromNode: "a", ToNode: "b", Reason: "http_502"})

	// Concurrent + repeated Shutdown calls must all succeed cleanly without panic.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := svc.Shutdown(); err != nil {
				t.Errorf("concurrent Shutdown failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if err := svc.Shutdown(); err != nil {
		t.Fatalf("repeat Shutdown failed: %v", err)
	}

	statsPath := filepath.Join(dir, config.StatsFilename)
	loaded, exists, err := config.LoadStats(statsPath)
	if err != nil || !exists {
		t.Fatalf("load stats.json after shutdown: exists=%v err=%v", exists, err)
	}
	if loaded.TotalServedCount != 1 || loaded.TotalFailoverSavedCount != 1 {
		t.Fatalf("expected stats flushed to stats.json during shutdown, got %+v", loaded)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected config.json untouched on stats shutdown flush, stat err=%v", err)
	}

	// Late recordServed/recordFailover after Shutdown must NEVER spawn a dangling timer or write disk.
	if err := os.Remove(statsPath); err != nil {
		t.Fatalf("remove stats.json: %v", err)
	}
	svc.recordServed(300)
	svc.recordFailover(quota.FailoverEvent{FromNode: "a", ToNode: "c", Reason: "timeout"})

	svc.mu.RLock()
	timerAfterShutdown := svc.statsFlushTimer
	closedAfterShutdown := svc.closed
	svc.mu.RUnlock()
	if timerAfterShutdown != nil || !closedAfterShutdown {
		t.Fatalf("expected no statsFlushTimer after Shutdown, timer=%v closed=%v", timerAfterShutdown != nil, closedAfterShutdown)
	}
	svc.flushDirtyStats()
	if _, err := os.Stat(statsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no stats.json written after Shutdown, stat err=%v", err)
	}
}
