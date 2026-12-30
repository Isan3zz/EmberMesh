package quota

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/provider"
)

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
	// CanonicalProvider delegates to provider.Normalize and stays consistent with config.NormalizeProviderKey.
	for _, raw := range []string{"antigravity", "gemini-cli", "openai", "anthropic", "github-copilot", "  Codex ", ""} {
		if got, want := CanonicalProvider(raw), provider.Normalize(raw); got != want {
			t.Errorf("CanonicalProvider(%q) = %q, want %q", raw, got, want)
		}
		if got, want := CanonicalProvider(raw), config.NormalizeProviderKey(raw); got != want {
			t.Errorf("CanonicalProvider(%q) = %q, want config.NormalizeProviderKey=%q", raw, got, want)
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

func TestPoolAsProviderStatusAndPrimaryWindowSummary(t *testing.T) {
	prov := &ProviderStatus{
		Provider:           "gemini",
		PlanType:           "pro",
		SupportedProtocols: []string{ProtocolGemini, ProtocolOpenAIChat},
		TelemetrySource:    "active_poll",
		UpdatedAtUnix:      1766564500,
		AccountCount:       2,
		Pools: []QuotaPool{
			{
				ID:                 "gemini",
				Label:              "Gemini",
				AvailableForCaller: true,
				AvailableModels:    []string{"gemini-4-neon-high"},
				Windows:            []QuotaWindow{{ID: WindowID5h, RemainingPct: 75, ResetAtUnix: 1766568000}},
			},
			{
				ID:                 "claude_gpt",
				Label:              "Claude 与 GPT",
				AvailableForCaller: false,
				SupportedProtocols: []string{ProtocolClaudeMessages},
				Windows:            []QuotaWindow{{ID: WindowID5h, RemainingPct: 40, ResetAtUnix: 1766569000}},
			},
		},
	}

	gemView, ok := PoolAsProviderStatus(prov, "gemini")
	if !ok || gemView.DisplayName != "Gemini" || !gemView.AvailableForCaller || !reflect.DeepEqual(gemView.SupportedProtocols, prov.SupportedProtocols) {
		t.Fatalf("unexpected gemini PoolAsProviderStatus: ok=%v view=%+v", ok, gemView)
	}
	rem, resetAt, hasSummary := PrimaryWindowSummary(gemView)
	if !hasSummary || rem != 75 || resetAt != 1766568000 {
		t.Fatalf("PrimaryWindowSummary(gemView) = (%v, %v, %v), want (75, 1766568000, true)", rem, resetAt, hasSummary)
	}

	cgView, ok := PoolAsProviderStatus(prov, "claude_gpt")
	if !ok || cgView.AvailableForCaller || !reflect.DeepEqual(cgView.SupportedProtocols, []string{ProtocolClaudeMessages}) {
		t.Fatalf("unexpected claude_gpt PoolAsProviderStatus: ok=%v view=%+v", ok, cgView)
	}

	if _, ok := PoolAsProviderStatus(prov, "nonexistent"); ok {
		t.Fatal("expected nonexistent pool to return false")
	}
	if _, ok := PoolAsProviderStatus(nil, "gemini"); ok {
		t.Fatal("expected nil provider to return false")
	}
	if _, _, ok := PrimaryWindowSummary(nil); ok {
		t.Fatal("expected nil provider PrimaryWindowSummary to return false")
	}
}

func TestSortModelsForCodingAndFilterPreserveOrder(t *testing.T) {
	ranked := SortModelsForCoding([]string{
		"gemini-2.5-flash-lite",
		"gemini-3.5-flash",
		"gemini-3.5-pro",
		"gemini-4-neon-high",
		"gemini-3.5-pro", // duplicate
		"   ",
	})
	want := []string{"gemini-4-neon-high", "gemini-3.5-pro", "gemini-3.5-flash", "gemini-2.5-flash-lite"}
	if !reflect.DeepEqual(ranked, want) {
		t.Fatalf("SortModelsForCoding = %v, want %v", ranked, want)
	}

	filtered := FilterCodingModelsPreserveOrder([]string{
		"gpt-6-luna",
		"codex-auto-review",
		"gemini-3.1-flash-image",
		"gpt-5.6-terra",
		"GPT-6-LUNA", // case-insensitive duplicate
	})
	if !reflect.DeepEqual(filtered, []string{"gpt-6-luna", "gpt-5.6-terra"}) {
		t.Fatalf("FilterCodingModelsPreserveOrder = %v, want [gpt-6-luna gpt-5.6-terra]", filtered)
	}
}

func TestNormalizeAntigravityTierAndProviderOrderRank(t *testing.T) {
	if got := NormalizeAntigravityTier("g1-ultra-tier"); got != "ultra" {
		t.Fatalf("NormalizeAntigravityTier(ultra) = %q", got)
	}
	if got := NormalizeAntigravityTier("Google AI Pro"); got != "pro" {
		t.Fatalf("NormalizeAntigravityTier(pro) = %q", got)
	}
	if got := ExtractAntigravityPlanTier(map[string]any{"current_tier": "free-tier", "paid_tier": "g1-pro-tier"}); got != "pro" {
		t.Fatalf("ExtractAntigravityPlanTier priority failed: got %q, want pro", got)
	}

	if ProviderOrderRank("codex") != provider.BackendOrderRank("codex") ||
		ProviderOrderRank("claude") != provider.BackendOrderRank("claude") ||
		ProviderOrderRank("gemini") != provider.BackendOrderRank("gemini") ||
		ProviderOrderRank("unknown") != provider.BackendOrderRank("unknown") {
		t.Fatal("ProviderOrderRank diverged from provider.BackendOrderRank")
	}

	if protos := SupportedProtocolsForProvider("anthropic"); !reflect.DeepEqual(protos, []string{ProtocolClaudeMessages, ProtocolOpenAIChat, ProtocolResponses}) {
		t.Fatalf("unexpected protocols for anthropic: %v", protos)
	}
}
