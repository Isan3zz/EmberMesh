package quota

import (
	"net/http"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"

	"embermesh/internal/config"
)

func TestCodexSwappedWindowMinutesClassification(t *testing.T) {
	now := time.Unix(1766564500, 0)
	// Red Line #7: Primary is 10080 minutes (7d), Secondary is 300 minutes (5h).
	auth := &coreauth.Auth{
		ID:       "codex-1",
		Provider: "codex",
		Quota: coreauth.QuotaState{
			ObservedAt: now,
			Signals: map[string]string{
				"X-Codex-Plan-Type":                "pro",
				"X-Codex-Primary-Used-Percent":     "16.5",
				"X-Codex-Primary-Window-Minutes":   "10080",
				"X-Codex-Primary-Reset-At":         "1766880000",
				"X-Codex-Secondary-Used-Percent":   "18.0",
				"X-Codex-Secondary-Window-Minutes": "300",
				"X-Codex-Secondary-Reset-At":       "1766566800",
			},
		},
	}

	st := NormalizeAuth(auth, nil, now)
	if st.Provider != "codex" || st.PlanType != "pro" {
		t.Fatalf("unexpected provider/plan: %+v", st)
	}
	w5, ok5 := FindShortWindow(&st)
	w7, ok7 := FindWeeklyWindow(&st)
	if !ok5 || !ok7 {
		t.Fatalf("expected both 5h and 7d windows, got %+v", st.Windows)
	}
	if w5.ID != WindowID5h || w5.RemainingPct != 82.0 || w5.ResetAtUnix != 1766566800 {
		t.Fatalf("5h window misclassified from secondary: %+v", w5)
	}
	if w7.ID != WindowID7d || w7.RemainingPct != 83.5 || w7.ResetAtUnix != 1766880000 {
		t.Fatalf("7d window misclassified from primary: %+v", w7)
	}
}

func TestCodexIdleUnstartedAndExpiredResetRecovery(t *testing.T) {
	now := time.Unix(1766564500, 0)

	// Idle unstarted: 0% used and no reset_at.
	idleAuth := &coreauth.Auth{
		ID:       "codex-idle",
		Provider: "codex",
		Quota: coreauth.QuotaState{
			ObservedAt: now,
			Signals: map[string]string{
				"X-Codex-Primary-Used-Percent":   "0",
				"X-Codex-Primary-Window-Minutes": "300",
			},
		},
	}
	stIdle := NormalizeAuth(idleAuth, nil, now)
	w5, _ := FindShortWindow(&stIdle)
	if w5.State != WindowStateIdleUnstarted || w5.RemainingPct != 100 {
		t.Fatalf("expected idle_unstarted 100%%, got %+v", w5)
	}

	// Expired reset timestamp automatically recovers to idle_unstarted 100%.
	expiredAuth := &coreauth.Auth{
		ID:       "codex-expired",
		Provider: "codex",
		Quota: coreauth.QuotaState{
			ObservedAt: now.Add(-10 * time.Minute),
			Signals: map[string]string{
				"X-Codex-Primary-Used-Percent":   "95",
				"X-Codex-Primary-Window-Minutes": "300",
				"X-Codex-Primary-Reset-At":       "1766564000", // before now
			},
		},
	}
	stRecovered := NormalizeAuth(expiredAuth, nil, now)
	wRec, _ := FindShortWindow(&stRecovered)
	if wRec.State != WindowStateIdleUnstarted || wRec.RemainingPct != 100 || wRec.ResetAtUnix != 0 {
		t.Fatalf("expected recovered idle_unstarted window, got %+v", wRec)
	}
}

func TestClaudeDualTrackNormalization(t *testing.T) {
	now := time.Unix(1766564500, 0)

	// Active poll JSON has 0..100 utilization.
	activeSnap, err := ParseClaudeActiveUsage([]byte(`{
		"five_hour": {"utilization": 30.0, "resets_at": "2026-12-24T12:00:00Z"},
		"seven_day": {"utilization": 20.0, "resets_at": "2026-12-30T00:00:00Z"}
	}`), now.Add(-5*time.Minute))
	if err != nil {
		t.Fatalf("ParseClaudeActiveUsage failed: %v", err)
	}

	// Passive header utilization is 0.0..1.0 ratio (0.42 = 42% used -> 58% remaining).
	auth := &coreauth.Auth{
		ID:       "claude-1",
		Provider: "claude",
		Quota: coreauth.QuotaState{
			ObservedAt: now,
			Signals: map[string]string{
				"Anthropic-Ratelimit-Unified-Status":         "allowed",
				"Anthropic-Ratelimit-Unified-5h-Status":      "allowed",
				"Anthropic-Ratelimit-Unified-5h-Utilization": "0.42",
				"Anthropic-Ratelimit-Unified-5h-Reset":       "1766568000",
			},
		},
	}
	st := NormalizeAuth(auth, activeSnap, now)
	w5, _ := FindShortWindow(&st)
	if w5.RemainingPct != 58.0 || w5.State != WindowStateActive {
		t.Fatalf("expected 58%% active from 0.42 header ratio, got %+v", w5)
	}

	// Passive rejected immediately overrides active poll.
	auth.Quota.Signals["Anthropic-Ratelimit-Unified-5h-Status"] = "rejected"
	stRej := NormalizeAuth(auth, activeSnap, now)
	w5Rej, _ := FindShortWindow(&stRej)
	if w5Rej.State != WindowStateExhausted || w5Rej.RemainingPct != 0 {
		t.Fatalf("expected exhausted 0%% on passive rejected, got %+v", w5Rej)
	}
}

func TestClaudeActiveSnapshotSupersedesStalePassiveSignals(t *testing.T) {
	now := time.Unix(1766564500, 0)
	staleObserved := now.Add(-10 * time.Minute)
	freshFetched := now.Add(-1 * time.Minute)

	freshActive, err := ParseClaudeActiveUsage([]byte(`{
		"five_hour": {"utilization": 0.0, "resets_at": "2026-12-24T12:00:00Z"},
		"seven_day": {"utilization": 10.0, "resets_at": "2026-12-30T00:00:00Z"}
	}`), freshFetched)
	if err != nil {
		t.Fatalf("ParseClaudeActiveUsage failed: %v", err)
	}

	// Stale passive rejected signal (older than active poll) must not clobber fresh 100% active poll.
	staleAuth := &coreauth.Auth{
		ID:       "claude-stale",
		Provider: "claude",
		Quota: coreauth.QuotaState{
			ObservedAt: staleObserved,
			Signals: map[string]string{
				"Anthropic-Ratelimit-Unified-Status":         "rejected",
				"Anthropic-Ratelimit-Unified-5h-Status":      "rejected",
				"Anthropic-Ratelimit-Unified-5h-Utilization": "0.95",
			},
		},
	}
	stRecovered := NormalizeAuth(staleAuth, freshActive, now)
	w5, ok := FindShortWindow(&stRecovered)
	if !ok || w5.RemainingPct != 100.0 || w5.State == WindowStateExhausted || stRecovered.TelemetrySource != "active_poll" {
		t.Fatalf("expected fresh active_poll 100%% to supersede stale passive rejected, got st=%+v w5=%+v", stRecovered, w5)
	}

	// When passive observedAt is newer than active poll, passive rejected must still fuse immediately.
	staleAuth.Quota.ObservedAt = now
	stFused := NormalizeAuth(staleAuth, freshActive, now)
	w5Fused, _ := FindShortWindow(&stFused)
	if w5Fused.State != WindowStateExhausted || w5Fused.RemainingPct != 0 || stFused.TelemetrySource != "passive_cpa_signal" {
		t.Fatalf("expected newer passive rejected to fuse immediately, got st=%+v w5=%+v", stFused, w5Fused)
	}
}

func TestEvaluateLendingGuardAllBranches(t *testing.T) {
	now := time.Unix(1766564500, 0)
	baseProv := &ProviderStatus{
		Provider: "codex",
		Windows: []QuotaWindow{
			{ID: WindowID5h, Label: "5h 窗口", State: WindowStateActive, RemainingPct: 60, ResetAtUnix: now.Unix() + 1800},
			{ID: WindowID7d, Label: "周限额", State: WindowStateActive, RemainingPct: 50, ResetAtUnix: now.Unix() + 86400},
		},
	}

	// 1. Locked
	cfg := config.Default()
	cfg.LendingMode = config.LendingModeLocked
	if ok, reason, code := EvaluateLendingGuard(cfg, 0, baseProv, now); ok || reason != RejectLendingLocked || code != http.StatusServiceUnavailable {
		t.Fatalf("locked check failed: ok=%v reason=%s code=%d", ok, reason, code)
	}

	// 2. Max concurrency exceeded
	cfg.LendingMode = config.LendingModeSharedWithReserve
	cfg.MaxConcurrentStreams = 2
	if ok, reason, _ := EvaluateLendingGuard(cfg, 2, baseProv, now); ok || reason != RejectMaxConcurrencyExceeded {
		t.Fatalf("concurrency check failed: ok=%v reason=%s", ok, reason)
	}

	// 3. Shared with reserve allowed
	if ok, reason, code := EvaluateLendingGuard(cfg, 1, baseProv, now); !ok || reason != "" || code != http.StatusOK {
		t.Fatalf("shared allowed failed: ok=%v reason=%s code=%d", ok, reason, code)
	}

	// 4. Primary reserve floor hit
	lowPrimary := &ProviderStatus{
		Provider: "codex",
		Windows: []QuotaWindow{
			{ID: WindowID5h, State: WindowStateActive, RemainingPct: 14.5, ResetAtUnix: now.Unix() + 1800},
			{ID: WindowID7d, State: WindowStateActive, RemainingPct: 80, ResetAtUnix: now.Unix() + 86400},
		},
	}
	if ok, reason, _ := EvaluateLendingGuard(cfg, 0, lowPrimary, now); ok || reason != RejectReserveThresholdReached {
		t.Fatalf("primary reserve check failed: ok=%v reason=%s", ok, reason)
	}

	// 5. Expiring-only: active with 30m left -> allowed; active with 90m left -> rejected; idle_unstarted -> rejected
	cfg.LendingMode = config.LendingModeExpiringOnly
	cfg.ExpiringOnlyMinutes = 60
	if ok, reason, _ := EvaluateLendingGuard(cfg, 0, baseProv, now); !ok || reason != "" {
		t.Fatalf("expiring-only 30m left should allow: ok=%v reason=%s", ok, reason)
	}
	farProv := &ProviderStatus{
		Provider: "codex",
		Windows: []QuotaWindow{
			{ID: WindowID5h, State: WindowStateActive, RemainingPct: 60, ResetAtUnix: now.Unix() + 5400},
		},
	}
	if ok, reason, _ := EvaluateLendingGuard(cfg, 0, farProv, now); ok || reason != RejectNotInExpiringWindow {
		t.Fatalf("expiring-only 90m left should reject: ok=%v reason=%s", ok, reason)
	}
	idleProv := &ProviderStatus{
		Provider: "codex",
		Windows: []QuotaWindow{
			{ID: WindowID5h, State: WindowStateIdleUnstarted, RemainingPct: 100, ResetAtUnix: 0},
		},
	}
	if ok, reason, _ := EvaluateLendingGuard(cfg, 0, idleProv, now); ok || reason != RejectNotInExpiringWindow {
		t.Fatalf("expiring-only idle_unstarted should reject: ok=%v reason=%s", ok, reason)
	}

	// 6. Nil provider (no matching local provider) -> 503 provider_unavailable.
	cfg.LendingMode = config.LendingModeSharedWithReserve
	if ok, reason, code := EvaluateLendingGuard(cfg, 0, nil, now); ok || reason != RejectProviderUnavailable || code != http.StatusServiceUnavailable {
		t.Fatalf("nil provider check failed: ok=%v reason=%s code=%d", ok, reason, code)
	}
}

func TestClassifyAntigravityModelPool(t *testing.T) {
	tests := []struct {
		model string
		want  string
	}{
		{"gemini-4-neon-high", "gemini"},
		{"gemini-2.5-pro", "gemini"},
		{"google/gemini-3-flash", "gemini"},
		{"gemini-4-argon", "gemini_argon"},
		{"ARGON-preview", "gemini_argon"},
		{"claude-sonnet-4-6", "claude_gpt"},
		{"anthropic/claude-opus-4-7", "claude_gpt"},
		{"gpt-5.3-codex", "claude_gpt"},
		{"openai/gpt-5", "claude_gpt"},
		{"o3-mini", "claude_gpt"},
		{"o4-mini", "claude_gpt"},
		{"3p-model", "claude_gpt"},
		{"third-party-chat", "claude_gpt"},
		{"perplexity-sonar", "claude_gpt"},
		{"unknown-custom-model", ""},
		{"", ""},
	}
	for _, tc := range tests {
		if got := ClassifyAntigravityModelPool(tc.model); got != tc.want {
			t.Errorf("ClassifyAntigravityModelPool(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
	// CanonicalProvider delegates to config.NormalizeProviderKey consistently.
	for _, raw := range []string{"antigravity", "gemini-cli", "openai", "anthropic", "github-copilot", "  Codex ", ""} {
		if got, want := CanonicalProvider(raw), config.NormalizeProviderKey(raw); got != want {
			t.Errorf("CanonicalProvider(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestAntigravityMultiGroupQuotaParsingAndNormalization(t *testing.T) {
	now := time.Date(2026, 12, 25, 6, 39, 0, 0, time.UTC)
	rawBody := `{
		"groups": [
			{
				"displayName": "Gemini 模型",
				"buckets": [
					{"bucketId": "gemini-weekly", "window": "weekly", "remainingFraction": 0.93, "resetTime": "2026-12-31T06:39:00Z"},
					{"bucketId": "gemini-5h", "window": "5h", "remainingFraction": 0.75, "resetTime": "2026-12-25T07:19:00Z"}
				]
			},
			{
				"displayName": "Claude 与 GPT 模型",
				"buckets": [
					{"bucketId": "3p-weekly", "window": "weekly", "remainingFraction": 0.93, "resetTime": "2027-01-01T05:39:00Z"},
					{"bucketId": "3p-5h", "window": "5h", "remainingFraction": 0.85, "resetTime": "2026-12-25T11:35:00Z"}
				]
			},
			{
				"displayName": "Gemini 4 Argon",
				"buckets": [
					{"bucketId": "gemini-argon-wtu-weekly", "window": "weekly", "remainingFraction": null, "resetTime": "2027-01-01T00:00:00Z"},
					{"bucketId": "gemini-argon-5h", "window": "5h", "remainingFraction": 0.5, "disabled": true}
				]
			}
		]
	}`

	snap, err := ParseAntigravityActiveUsage([]byte(rawBody), "g1-pro-tier", now)
	if err != nil {
		t.Fatalf("ParseAntigravityActiveUsage failed: %v", err)
	}
	if snap.PlanType != "pro" {
		t.Fatalf("expected normalized plan 'pro', got %q", snap.PlanType)
	}
	if len(snap.Groups) != 2 {
		t.Fatalf("expected 2 entitled groups (unentitled/disabled Argon skipped), got %d: %+v", len(snap.Groups), snap.Groups)
	}

	auth := &coreauth.Auth{
		ID:       "antigravity-user.json",
		Provider: "antigravity",
		Metadata: map[string]any{
			"type":         "antigravity",
			"paid_tier":    "g1-pro-tier",
			"current_tier": "standard-tier",
		},
	}

	providers := AggregateProviders([]*coreauth.Auth{auth}, map[string]*ActiveUsageSnapshot{auth.ID: snap}, now)
	if len(providers) != 1 {
		t.Fatalf("expected 1 top-level gemini subscription container, got %d: %+v", len(providers), providers)
	}

	gem := providers[0]
	if gem.Provider != "gemini" || gem.PlanType != "pro" || gem.TelemetrySource != "active_poll" {
		t.Fatalf("unexpected gemini provider: %+v", gem)
	}
	w5, ok5 := FindShortWindow(&gem)
	w7, ok7 := FindWeeklyWindow(&gem)
	if !ok5 || !ok7 || w5.RemainingPct != 75 || w7.RemainingPct != 93 || w5.ResetAtUnix == 0 || w7.ResetAtUnix == 0 {
		t.Fatalf("unexpected gemini primary windows: %+v", gem.Windows)
	}
	if len(gem.Pools) != 2 {
		t.Fatalf("expected 2 sub-pools under Gemini container, got %d: %+v", len(gem.Pools), gem.Pools)
	}
	if gem.Pools[0].ID != "gemini" || gem.Pools[0].Label != "Gemini" {
		t.Fatalf("unexpected first pool: %+v", gem.Pools[0])
	}
	if gem.Pools[1].ID != "claude_gpt" || gem.Pools[1].Label != "Claude 与 GPT" {
		t.Fatalf("unexpected second pool: %+v", gem.Pools[1])
	}

	tpView, okTp := PoolAsProviderStatus(&gem, "claude_gpt")
	if !okTp {
		t.Fatalf("PoolAsProviderStatus(claude_gpt) failed")
	}
	tp5, okTp5 := FindShortWindow(tpView)
	tp7, okTp7 := FindWeeklyWindow(tpView)
	if !okTp5 || !okTp7 || tp5.RemainingPct != 85 || tp7.RemainingPct != 93 {
		t.Fatalf("unexpected 3p pool windows: %+v", tpView.Windows)
	}

	// Explicit 0 remainingFraction must be treated as exhausted 0% (not skipped).
	exhaustedSnap, err := ParseAntigravityActiveUsage([]byte(`{
		"response": {
			"groups": [{
				"displayName": "Gemini Models",
				"buckets": [
					{"bucketId": "gemini-5h", "remaining": {"remainingFraction": 0}, "resetTime": "2026-12-25T08:00:00Z"}
				]
			}]
		}
	}`), "g1-ultra-tier", now)
	if err != nil {
		t.Fatalf("ParseAntigravityActiveUsage exhausted failed: %v", err)
	}
	if exhaustedSnap.PlanType != "ultra" || len(exhaustedSnap.Groups) != 1 {
		t.Fatalf("unexpected exhausted snap: %+v", exhaustedSnap)
	}
	ew := exhaustedSnap.Groups[0].Windows[0]
	if ew.ID != WindowID5h || ew.State != WindowStateExhausted || ew.RemainingPct != 0 {
		t.Fatalf("expected explicit 0 to be exhausted 0%%, got %+v", ew)
	}

	// Unpolled antigravity auth must not fall back to "standard" plan type.
	unpolled := NormalizeAuthEntries(&coreauth.Auth{
		ID:       "antigravity-fresh.json",
		Provider: "antigravity",
		Metadata: map[string]any{"current_tier": "standard-tier"},
	}, nil, now)
	if len(unpolled) != 1 || unpolled[0].PlanType != "" || unpolled[0].Provider != "gemini" {
		t.Fatalf("unexpected unpolled antigravity status: %+v", unpolled)
	}
}

func TestAggregateProvidersWithModelsPopulatesPools(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	agySnap, err := ParseAntigravityActiveUsage([]byte(`{
		"response": {
			"groups": [
				{
					"displayName": "Gemini Models",
					"buckets": [{"bucketId": "gemini-5h", "remaining": {"remainingFraction": 0.9}, "resetTime": "2026-12-26T16:00:00Z"}]
				},
				{
					"displayName": "Claude & GPT",
					"buckets": [{"bucketId": "claude-5h", "remaining": {"remainingFraction": 0.65}, "resetTime": "2026-12-26T15:00:00Z"}]
				}
			]
		}
	}`), "g1-ultra-tier", now)
	if err != nil {
		t.Fatalf("ParseAntigravityActiveUsage: %v", err)
	}

	auths := []*coreauth.Auth{
		{ID: "auth-claude-1", Provider: "claude"},
		{ID: "auth-codex-1", Provider: "codex"},
		{ID: "auth-agy-1", Provider: "antigravity"},
	}
	lookup := func(clientID string) []string {
		switch clientID {
		case "auth-claude-1":
			return []string{"claude-opus-4-7", "claude-sonnet-4-6"}
		case "auth-codex-1":
			return []string{"gpt-5.4", "gpt-5.3-codex"}
		case "auth-agy-1":
			return []string{"gemini-4-neon-high", "gemini-4-carbon", "claude-sonnet-4-6", "gpt-5.3-codex"}
		default:
			return nil
		}
	}

	provs := AggregateProvidersWithModels(auths, map[string]*ActiveUsageSnapshot{
		"auth-agy-1": agySnap,
	}, lookup, now)
	if len(provs) != 3 {
		t.Fatalf("expected 3 providers, got %d", len(provs))
	}

	byProv := map[string]ProviderStatus{}
	for _, p := range provs {
		byProv[p.Provider] = p
	}
	if len(byProv["claude"].AvailableModels) != 2 || byProv["claude"].AvailableModels[0] != "claude-opus-4-7" {
		t.Fatalf("unexpected claude models: %+v", byProv["claude"].AvailableModels)
	}
	// Version-descending: gpt-5.4 ranks before gpt-5.3-codex.
	if len(byProv["codex"].AvailableModels) != 2 || byProv["codex"].AvailableModels[0] != "gpt-5.4" {
		t.Fatalf("unexpected codex models: %+v", byProv["codex"].AvailableModels)
	}
	agy := byProv["gemini"]
	if len(agy.AvailableModels) != 4 || len(agy.Pools) != 2 {
		t.Fatalf("unexpected antigravity models/pools: models=%+v pools=%+v", agy.AvailableModels, agy.Pools)
	}
	gemPool, okGem := PoolAsProviderStatus(&agy, "gemini")
	cgPool, okCG := PoolAsProviderStatus(&agy, "claude_gpt")
	if !okGem || !okCG {
		t.Fatalf("expected both gemini and claude_gpt pools")
	}
	// Flagship tier descending: neon-high ranks before carbon.
	if len(gemPool.AvailableModels) != 2 || gemPool.AvailableModels[0] != "gemini-4-neon-high" || gemPool.AvailableModels[1] != "gemini-4-carbon" {
		t.Fatalf("unexpected gemini sub-pool models: %+v", gemPool.AvailableModels)
	}
	if len(cgPool.AvailableModels) != 2 || cgPool.AvailableModels[0] != "gpt-5.3-codex" || cgPool.AvailableModels[1] != "claude-sonnet-4-6" {
		t.Fatalf("unexpected claude_gpt sub-pool models: %+v", cgPool.AvailableModels)
	}
}

func TestFilterRegistryModelsForCodingRemovesDeprecatedAliasesAndMedia(t *testing.T) {
	infos := []*cliproxy.ModelInfo{
		{ID: "gemini-2.5-flash", SourceModelID: "gemini-3.5-flash"},
		{ID: "gemini-2.5-flash-thinking", SourceModelID: "gemini-3.5-flash"},
		{ID: "gemini-3.1-flash-image", SupportedOutputModalities: []string{"IMAGE"}},
		{ID: "internal-compat-alias", IsCompat: true},
		{ID: "gemini-3.5-flash"},
		{ID: "gemini-3.5-pro"},
		{ID: "gemini-4-neon-high"},
		{ID: "gemini-2.5-flash-lite"},
	}
	got := filterRegistryModelsForCoding(infos)
	set := make(map[string]struct{}, len(got))
	for _, m := range got {
		set[m] = struct{}{}
	}
	ranked := sortCodingModels(set)
	want := []string{"gemini-4-neon-high", "gemini-3.5-pro", "gemini-3.5-flash", "gemini-2.5-flash-lite"}
	if len(ranked) != len(want) {
		t.Fatalf("expected %v, got %v", want, ranked)
	}
	for i := range want {
		if ranked[i] != want[i] {
			t.Fatalf("rank[%d] = %q, want %q (all=%v)", i, ranked[i], want[i], ranked)
		}
	}
}

func TestPeerNodeCloneDeepIsolation(t *testing.T) {
	orig := PeerNode{
		NodeID: "peer-1",
		Status: &NodeStatus{
			NodeID: "peer-1",
			Providers: []ProviderStatus{{
				Provider:           "gemini",
				SupportedProtocols: []string{ProtocolGemini},
				AvailableModels:    []string{"gemini-4-neon-high"},
				Windows:            []QuotaWindow{{ID: WindowID5h, RemainingPct: 80}},
				Pools: []QuotaPool{{
					ID:                 "claude_gpt",
					SupportedProtocols: []string{ProtocolClaudeMessages},
					AvailableModels:    []string{"claude-sonnet-4-6"},
					Windows:            []QuotaWindow{{ID: WindowID5h, RemainingPct: 60}},
				}},
			}},
		},
	}

	cloned := orig.Clone()
	cloned.Status.Providers[0].SupportedProtocols[0] = "mutated"
	cloned.Status.Providers[0].AvailableModels[0] = "mutated"
	cloned.Status.Providers[0].Windows[0].RemainingPct = 1
	cloned.Status.Providers[0].Pools[0].SupportedProtocols[0] = "mutated"
	cloned.Status.Providers[0].Pools[0].AvailableModels[0] = "mutated"
	cloned.Status.Providers[0].Pools[0].Windows[0].RemainingPct = 2

	p := orig.Status.Providers[0]
	if p.SupportedProtocols[0] != ProtocolGemini || p.AvailableModels[0] != "gemini-4-neon-high" || p.Windows[0].RemainingPct != 80 {
		t.Fatalf("provider clone aliased original: %+v", p)
	}
	pool := p.Pools[0]
	if pool.SupportedProtocols[0] != ProtocolClaudeMessages || pool.AvailableModels[0] != "claude-sonnet-4-6" || pool.Windows[0].RemainingPct != 60 {
		t.Fatalf("pool clone aliased original: %+v", pool)
	}
}
