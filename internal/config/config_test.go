package config

import (
	"path/filepath"
	"testing"
	"time"
)

func TestLoadSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	want := Default()
	want.ThemeMode = ThemeModeLight
	want.OwnerLabel = "我的主力机"
	want.RoutingMode = RoutingModeSmartBurn
	want.LendingMode = LendingModeExpiringOnly
	want.UpstreamAIProxyURL = "socks5://127.0.0.1:7890"
	want.TailscaleAuthKey = "tskey-auth-test"
	want.AllowCrossProtocolFallback = true
	want.ApproveExternalNode("node-partner-1")
	want.SetNodeBlocked("node-bad-1", true)

	if err := Save(path, want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if got.ThemeMode != want.ThemeMode ||
		got.RoutingMode != want.RoutingMode ||
		got.LendingMode != want.LendingMode ||
		got.UpstreamAIProxyURL != want.UpstreamAIProxyURL ||
		got.OwnerLabel != want.OwnerLabel ||
		got.TailscaleAuthKey != want.TailscaleAuthKey ||
		!got.AllowCrossProtocolFallback ||
		!got.IsExternalNodeApproved("node-partner-1") ||
		!got.IsNodeBlocked("node-bad-1") {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", got, want)
	}
}

func TestNormalizeClampsAndDefaults(t *testing.T) {
	cfg := Config{
		LocalGatewayPort:     99999,
		ThemeMode:            ThemeMode("neon"),
		RoutingMode:          RoutingMode("invalid"),
		LendingMode:          LendingMode("unknown"),
		ReservePrimaryPct:    120,
		ReserveSecondaryPct:  -5,
		ExpiringOnlyMinutes:  0,
		MaxConcurrentStreams: 10,
		BlockedNodeIDs:       []string{" a ", "a", "", "b"},
	}
	cfg.Normalize()

	if cfg.LocalGatewayPort != DefaultLocalGatewayPort {
		t.Fatalf("expected default port %d, got %d", DefaultLocalGatewayPort, cfg.LocalGatewayPort)
	}
	if cfg.ThemeMode != ThemeModeSystem {
		t.Fatalf("expected default system theme mode, got %q", cfg.ThemeMode)
	}
	if cfg.RoutingMode != RoutingModeManual {
		t.Fatalf("expected manual routing mode, got %q", cfg.RoutingMode)
	}
	if cfg.LendingMode != LendingModeLocked {
		t.Fatalf("expected locked lending mode, got %q", cfg.LendingMode)
	}
	if cfg.ReservePrimaryPct != 95 {
		t.Fatalf("expected primary reserve clamped to 95, got %v", cfg.ReservePrimaryPct)
	}
	if cfg.ReserveSecondaryPct != DefaultReserveSecondaryPct {
		t.Fatalf("expected secondary reserve default %v, got %v", DefaultReserveSecondaryPct, cfg.ReserveSecondaryPct)
	}
	if cfg.ExpiringOnlyMinutes != DefaultExpiringOnlyMinutes {
		t.Fatalf("expected expiring minutes %d, got %d", DefaultExpiringOnlyMinutes, cfg.ExpiringOnlyMinutes)
	}
	if cfg.MaxConcurrentStreams != MaxConcurrentStreamsLimit {
		t.Fatalf("expected max streams clamped to %d, got %d", MaxConcurrentStreamsLimit, cfg.MaxConcurrentStreams)
	}
	if len(cfg.BlockedNodeIDs) != 2 || cfg.BlockedNodeIDs[0] != "a" || cfg.BlockedNodeIDs[1] != "b" {
		t.Fatalf("unexpected deduped blocked IDs: %+v", cfg.BlockedNodeIDs)
	}
}

func TestStatsRollover(t *testing.T) {
	cfg := Default()
	day1 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

	cfg.RecordServedRequest(150, day1)
	cfg.RecordServedRequest(250, day1)
	cfg.RecordFailoverSaved(day1)

	if cfg.LocalStats.TodayServedCount != 2 || cfg.LocalStats.TotalServedCount != 2 || cfg.LocalStats.TotalFailoverSavedCount != 1 || cfg.LocalStats.TotalServedDurationMs != 400 {
		t.Fatalf("unexpected day1 stats: %+v", cfg.LocalStats)
	}

	cfg.RecordServedRequest(100, day2)
	if cfg.LocalStats.TodayServedCount != 1 || cfg.LocalStats.TotalServedCount != 3 || cfg.LocalStats.StatsDate != "2026-12-25" {
		t.Fatalf("unexpected day2 rollover stats: %+v", cfg.LocalStats)
	}
}
