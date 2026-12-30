package config

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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

func TestProviderRoutesRoundTripNormalizeAndClone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	want := Default()
	want.RoutingMode = RoutingModeManual
	want.TargetNodeID = "self"
	want.SetProviderRoute("antigravity", RoutingModeManual, "self")
	want.SetProviderRoute("openai", RoutingModeFailover, "node-codex-b")
	want.SetProviderRoute("anthropic", RoutingModeSmartBurn, "node-claude-c")

	if err := Save(path, want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Verify canonicalized keys and effective routing resolution.
	mGem, tGem, okGem := got.EffectiveRoutingForProvider("gemini")
	if !okGem || mGem != RoutingModeManual || tGem != "self" {
		t.Fatalf("unexpected gemini route: mode=%q target=%q ok=%v", mGem, tGem, okGem)
	}
	mCodex, tCodex, okCodex := got.EffectiveRoutingForProvider("codex")
	if !okCodex || mCodex != RoutingModeFailover || tCodex != "node-codex-b" {
		t.Fatalf("unexpected codex route: mode=%q target=%q ok=%v", mCodex, tCodex, okCodex)
	}
	mClaude, tClaude, okClaude := got.EffectiveRoutingForProvider("claude")
	if !okClaude || mClaude != RoutingModeSmartBurn || tClaude != "node-claude-c" {
		t.Fatalf("unexpected claude route: mode=%q target=%q ok=%v", mClaude, tClaude, okClaude)
	}
	// Unconfigured provider falls back to global default.
	mCopilot, tCopilot, okCopilot := got.EffectiveRoutingForProvider("copilot")
	if okCopilot || mCopilot != RoutingModeManual || tCopilot != "self" {
		t.Fatalf("expected fallback to global default for copilot, got mode=%q target=%q ok=%v", mCopilot, tCopilot, okCopilot)
	}

	// Verify Clone deep-copies map & slices independently.
	cloned := got.Clone()
	cloned.SetProviderRoute("codex", RoutingModeManual, "mutated-node")
	if _, origTarget, _ := got.EffectiveRoutingForProvider("codex"); origTarget != "node-codex-b" {
		t.Fatalf("mutating Clone affected original ProviderRoutes: got %q", origTarget)
	}

	// Verify invalid provider mode normalizes to global RoutingMode, and Clear helpers work.
	got.ProviderRoutes["copilot"] = ProviderRoutePolicy{RoutingMode: RoutingMode("bogus"), TargetNodeID: " peer-x "}
	got.Normalize()
	if pol := got.ProviderRoutes["copilot"]; pol.RoutingMode != got.RoutingMode || pol.TargetNodeID != "peer-x" {
		t.Fatalf("unexpected normalized copilot route: %+v", pol)
	}

	got.ClearProviderRoute("codex")
	if _, _, has := got.EffectiveRoutingForProvider("codex"); has {
		t.Fatal("expected codex override to be cleared")
	}
	got.ClearAllProviderRoutes()
	if len(got.ProviderRoutes) != 0 {
		t.Fatalf("expected all provider routes cleared, got %+v", got.ProviderRoutes)
	}
}

func TestNodeAliasesAndApprovalMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	want := Default()
	want.SetNodeAlias("self", "公司 Mac")
	want.SetNodeAlias("node-home-1", "Home-PC")
	want.SetNodeAlias("node-empty", "   ")
	want.ApproveExternalNodes("em-legacy-host", "node-peer-2")

	if err := Save(path, want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if got.GetNodeAlias("self") != "公司 Mac" || got.GetNodeAlias("node-home-1") != "Home-PC" {
		t.Fatalf("unexpected node aliases: %+v", got.NodeAliases)
	}
	if _, exists := got.NodeAliases["node-empty"]; exists {
		t.Fatalf("expected whitespace-only alias stripped, got %+v", got.NodeAliases)
	}
	if id, ok := got.ResolveNodeAlias("home-pc"); !ok || id != "node-home-1" {
		t.Fatalf("case-insensitive ResolveNodeAlias failed: id=%q ok=%v", id, ok)
	}

	cloned := got.Clone()
	cloned.SetNodeAlias("node-home-1", "Mutated")
	if got.GetNodeAlias("node-home-1") != "Home-PC" {
		t.Fatalf("Clone mutated original NodeAliases: got %q", got.GetNodeAlias("node-home-1"))
	}

	// Clearing alias removes entry and nil-outs empty map.
	cloned.SetNodeAlias("self", "")
	cloned.SetNodeAlias("node-home-1", "")
	if len(cloned.NodeAliases) != 0 {
		t.Fatalf("expected cleared NodeAliases, got %+v", cloned.NodeAliases)
	}

	// Legacy hostname migration replaces hostname with canonical node ID.
	if !got.MigrateApprovedExternalNode("em-legacy-host", "node-legacy-id") {
		t.Fatal("expected MigrateApprovedExternalNode to return true")
	}
	if got.IsExternalNodeApproved("em-legacy-host") || !got.IsExternalNodeApproved("node-legacy-id") {
		t.Fatalf("unexpected approved list after migration: %+v", got.ApprovedExternalNodeIDs)
	}
}

func TestSaveAtomicLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	first := Default()
	first.OwnerLabel = "desk-v1"
	if err := Save(path, first); err != nil {
		t.Fatalf("first Save failed: %v", err)
	}

	second := first
	second.OwnerLabel = "desk-v2"
	if err := Save(path, second); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load after overwrite failed: %v", err)
	}
	if got.OwnerLabel != "desk-v2" {
		t.Fatalf("expected updated OwnerLabel desk-v2, got %q", got.OwnerLabel)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "config-") && strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover temp file found after atomic Save: %s", entry.Name())
		}
	}
}

func TestLoadIgnoresLegacyPairingSecretField(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	legacyJSON := `{
  "local_gateway_port": 17890,
  "owner_label": "旧版节点",
  "pairing_secret": "em_pair_legacy_ignored_1234",
  "routing_mode": "failover"
}`
	if err := os.WriteFile(path, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load legacy config with pairing_secret failed: %v", err)
	}
	if got.OwnerLabel != "旧版节点" || got.RoutingMode != RoutingModeFailover {
		t.Fatalf("unexpected loaded legacy config: %+v", got)
	}
}

func TestLoadCorruptJSONCreatesBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	corruptRaw := `{"owner_label":"keep-me","broken":`
	if err := os.WriteFile(path, []byte(corruptRaw), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	cfg, err := Load(path)
	if err == nil {
		t.Fatal("expected error loading corrupt config JSON")
	}
	if cfg.LocalGatewayPort != DefaultLocalGatewayPort {
		t.Fatalf("expected default config fallback, got port %d", cfg.LocalGatewayPort)
	}
	bakBytes, err := os.ReadFile(path + ".corrupt.bak")
	if err != nil {
		t.Fatalf("expected .corrupt.bak backup to be created: %v", err)
	}
	if string(bakBytes) != corruptRaw {
		t.Fatalf("backup content mismatch: got %q want %q", string(bakBytes), corruptRaw)
	}

	// Empty file should not create a .corrupt.bak backup.
	emptyPath := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatalf("WriteFile empty failed: %v", err)
	}
	if _, err := Load(emptyPath); err == nil {
		t.Fatal("expected error loading empty JSON")
	}
	if _, err := os.Stat(emptyPath + ".corrupt.bak"); !os.IsNotExist(err) {
		t.Fatalf("expected no backup for empty file, stat err=%v", err)
	}
}

func TestSchemaVersionDefaultNormalizeAndRoundTrip(t *testing.T) {
	def := Default()
	if def.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("expected Default().SchemaVersion=%d, got %d", CurrentSchemaVersion, def.SchemaVersion)
	}

	// Zero and negative schema versions normalize to CurrentSchemaVersion.
	for _, raw := range []int{0, -1, -99} {
		cfg := Config{SchemaVersion: raw}
		cfg.Normalize()
		if cfg.SchemaVersion != CurrentSchemaVersion {
			t.Fatalf("SchemaVersion=%d normalized to %d, want %d", raw, cfg.SchemaVersion, CurrentSchemaVersion)
		}
	}

	// Future schema versions (> CurrentSchemaVersion) are preserved.
	future := Config{SchemaVersion: CurrentSchemaVersion + 1}
	future.Normalize()
	if future.SchemaVersion != CurrentSchemaVersion+1 {
		t.Fatalf("expected future SchemaVersion preserved, got %d", future.SchemaVersion)
	}

	// Legacy JSON without schema_version loads with CurrentSchemaVersion.
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(path, []byte(`{"local_gateway_port":17890}`), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load legacy failed: %v", err)
	}
	if loaded.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("expected loaded legacy SchemaVersion=%d, got %d", CurrentSchemaVersion, loaded.SchemaVersion)
	}

	// Save writes schema_version and round-trips cleanly.
	outPath := filepath.Join(dir, "saved.json")
	if err := Save(outPath, loaded); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	rawBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if !strings.Contains(string(rawBytes), `"schema_version": 1`) {
		t.Fatalf("expected saved JSON to contain schema_version, got:\n%s", string(rawBytes))
	}
}

func TestNormalizeReserveNaNAndInfAndSaveSucceeds(t *testing.T) {
	cases := []struct {
		name      string
		primary   float64
		secondary float64
		wantPri   float64
		wantSec   float64
	}{
		{"nan_both", math.NaN(), math.NaN(), DefaultReservePrimaryPct, DefaultReserveSecondaryPct},
		{"pos_inf_both", math.Inf(1), math.Inf(1), DefaultReservePrimaryPct, DefaultReserveSecondaryPct},
		{"neg_inf_both", math.Inf(-1), math.Inf(-1), DefaultReservePrimaryPct, DefaultReserveSecondaryPct},
		{"bounds_exact", MinReservePct, MaxReservePct, MinReservePct, MaxReservePct},
		{"above_max", 95.1, 200.0, MaxReservePct, MaxReservePct},
		{"below_min", -0.1, -10.0, DefaultReservePrimaryPct, DefaultReserveSecondaryPct},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.ReservePrimaryPct = tc.primary
			cfg.ReserveSecondaryPct = tc.secondary
			cfg.Normalize()
			if cfg.ReservePrimaryPct != tc.wantPri {
				t.Fatalf("ReservePrimaryPct=%v, want %v", cfg.ReservePrimaryPct, tc.wantPri)
			}
			if cfg.ReserveSecondaryPct != tc.wantSec {
				t.Fatalf("ReserveSecondaryPct=%v, want %v", cfg.ReserveSecondaryPct, tc.wantSec)
			}

			// Passing unnormalized NaN/Inf directly to Save must normalize and marshal cleanly.
			rawCfg := Default()
			rawCfg.ReservePrimaryPct = tc.primary
			rawCfg.ReserveSecondaryPct = tc.secondary
			path := filepath.Join(dir, tc.name+".json")
			if err := Save(path, rawCfg); err != nil {
				t.Fatalf("Save failed with %s: %v", tc.name, err)
			}
			loaded, err := Load(path)
			if err != nil {
				t.Fatalf("Load failed: %v", err)
			}
			if loaded.ReservePrimaryPct != tc.wantPri || loaded.ReserveSecondaryPct != tc.wantSec {
				t.Fatalf("loaded reserves=(%v, %v), want (%v, %v)", loaded.ReservePrimaryPct, loaded.ReserveSecondaryPct, tc.wantPri, tc.wantSec)
			}
		})
	}
}

func TestNormalizeExpiringOnlyMinutesBounds(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{-10, DefaultExpiringOnlyMinutes},
		{0, DefaultExpiringOnlyMinutes},
		{1, MinExpiringOnlyMinutes},
		{4, MinExpiringOnlyMinutes},
		{MinExpiringOnlyMinutes, MinExpiringOnlyMinutes},
		{60, 60},
		{MaxExpiringOnlyMinutes, MaxExpiringOnlyMinutes},
		{241, MaxExpiringOnlyMinutes},
		{9999, MaxExpiringOnlyMinutes},
	}
	for _, tc := range cases {
		cfg := Default()
		cfg.ExpiringOnlyMinutes = tc.in
		cfg.Normalize()
		if cfg.ExpiringOnlyMinutes != tc.want {
			t.Fatalf("ExpiringOnlyMinutes=%d normalized to %d, want %d", tc.in, cfg.ExpiringOnlyMinutes, tc.want)
		}
	}
}

func TestSkippedAutoImportProvidersAliasNormalization(t *testing.T) {
	cfg := Default()
	cfg.SkippedAutoImportProviders = []string{
		" Antigravity ",
		"gemini",
		"GEMINI-CLI",
		"openai",
		"Codex",
		"ANTHROPIC",
		"github-copilot",
		"",
		"   ",
	}
	cfg.Normalize()

	want := []string{"gemini", "codex", "claude", "copilot"}
	if !slices.Equal(cfg.SkippedAutoImportProviders, want) {
		t.Fatalf("normalized SkippedAutoImportProviders=%v, want %v", cfg.SkippedAutoImportProviders, want)
	}

	// IsAutoImportSkipped resolves aliases.
	for _, alias := range []string{"antigravity", "gemini", "gemini-cli", "openai", "codex", "anthropic", "claude", "github-copilot", "copilot"} {
		if !cfg.IsAutoImportSkipped(alias) {
			t.Fatalf("expected IsAutoImportSkipped(%q) to be true", alias)
		}
	}

	// SetAutoImportSkipped(false) using an alias removes the canonical entry.
	cfg.SetAutoImportSkipped("antigravity", false)
	if cfg.IsAutoImportSkipped("gemini") || cfg.IsAutoImportSkipped("antigravity") {
		t.Fatalf("expected gemini/antigravity cleared, got %v", cfg.SkippedAutoImportProviders)
	}

	// SetAutoImportSkipped(true) using an alias stores the canonical key.
	cfg.SetAutoImportSkipped("Antigravity", true)
	if !slices.Contains(cfg.SkippedAutoImportProviders, "gemini") || slices.Contains(cfg.SkippedAutoImportProviders, "antigravity") {
		t.Fatalf("expected canonical 'gemini' stored, got %v", cfg.SkippedAutoImportProviders)
	}

	// Works even on an unnormalized slice containing legacy aliases.
	raw := Config{SkippedAutoImportProviders: []string{"antigravity"}}
	if !raw.IsAutoImportSkipped("gemini") {
		t.Fatal("expected unnormalized 'antigravity' to match IsAutoImportSkipped('gemini')")
	}
	raw.SetAutoImportSkipped("gemini-cli", true)
	if !slices.Equal(raw.SkippedAutoImportProviders, []string{"gemini"}) {
		t.Fatalf("expected in-place canonicalization without duplicates, got %v", raw.SkippedAutoImportProviders)
	}
	raw.SetAutoImportSkipped("antigravity", false)
	if len(raw.SkippedAutoImportProviders) != 0 {
		t.Fatalf("expected slice cleared via alias, got %v", raw.SkippedAutoImportProviders)
	}
}

func TestSaveWithFssecProtection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "protected-cfg")
	path := filepath.Join(dir, "config.json")

	cfg := Default()
	cfg.TailscaleAuthKey = "dummy-tailscale-auth-value"
	cfg.LocalGatewayAPIKey = "dummy-local-gateway-value"

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save with fssec failed: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load after fssec Save failed: %v", err)
	}
	if got.TailscaleAuthKey != cfg.TailscaleAuthKey || got.LocalGatewayAPIKey != cfg.LocalGatewayAPIKey {
		t.Fatalf("secret fields mismatch after Save/Load: got=%+v", got)
	}

	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("Stat dir failed: %v", err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("expected dir perm 0700, got %04o", perm)
		}
		fileInfo, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat file failed: %v", err)
		}
		if perm := fileInfo.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected file perm 0600, got %04o", perm)
		}
	}
}
