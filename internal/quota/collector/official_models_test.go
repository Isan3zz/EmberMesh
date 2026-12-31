package collector

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"

	"embermesh/internal/quota"
)

func TestParseAntigravityRecommendedModels(t *testing.T) {
	payload := `{
		"models": {
			"gemini-4-neon-high": {"recommended": true},
			"gemini-4-carbon": {"recommended": true},
			"claude-opus-4-6-thinking": {"recommended": true},
			"gemini-nano-banana-3": {"recommended": true},
			"gemini-pro-orchestrator-neon": {"isInternal": true, "recommended": true},
			"gemini-2.5-flash": {"recommended": false},
			"gemini-3.1-flash-image": {"recommended": true},
			"gemini-2.5-pro": {"recommended": true}
		},
		"deprecatedModelIds": {
			"gemini-2.5-pro": {"newModelId": "gemini-4-carbon"}
		},
		"agentModelSorts": [
			{"groups": [{"modelIds": ["gemini-4-neon-high", "gemini-4-carbon", "gemini-nano-banana-3", "gemini-pro-orchestrator-neon", "gemini-2.5-pro"]}]},
			{"groups": [{"modelIds": ["claude-opus-4-6-thinking", "gemini-3.1-flash-image"]}]}
		]
	}`
	got := ParseAntigravityRecommendedModels([]byte(payload))
	want := []string{"gemini-4-neon-high", "gemini-4-carbon", "claude-opus-4-6-thinking"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseAntigravityRecommendedModels(agentModelSorts) = %v, want %v", got, want)
	}

	// Fallback when agentModelSorts is absent: use recommended: true excluding hidden/deprecated.
	fallback := `{
		"models": {
			"gemini-4-carbon": {"recommended": true},
			"gemini-4-neon-high": {"isRecommended": true},
			"gemini-2.5-flash": {"recommended": false},
			"gemini-disabled": {"recommended": true, "disabled": true},
			"gemini-old": {"recommended": true}
		},
		"deprecatedModelIds": {"gemini-old": {}}
	}`
	gotFallback := ParseAntigravityRecommendedModels([]byte(fallback))
	wantFallback := []string{"gemini-4-neon-high", "gemini-4-carbon"}
	if !reflect.DeepEqual(gotFallback, wantFallback) {
		t.Fatalf("ParseAntigravityRecommendedModels(fallback) = %v, want %v", gotFallback, wantFallback)
	}
}

func TestParseCodexOfficialModels(t *testing.T) {
	payload := `{
		"models": [
			{"slug": "gpt-5.3-codex", "visibility": "list", "priority": 2, "supported_in_api": true},
			{"slug": "gpt-6-luna", "visibility": "list", "priority": 1, "supported_in_api": true},
			{"slug": "gpt-6-chat-thinking", "visibility": "hide", "priority": 0, "supported_in_api": false},
			{"slug": "codex-auto-review", "visibility": "hide", "priority": 3, "supported_in_api": true},
			{"slug": "codex-auto-review", "visibility": "list", "priority": 4, "supported_in_api": true},
			{"slug": "gpt-5.4-webonly", "visibility": "list", "priority": 5, "supported_in_api": false},
			{"slug": "gpt-realtime-mini", "visibility": "list", "priority": 6, "supported_in_api": true}
		]
	}`
	got := ParseCodexOfficialModels([]byte(payload))
	want := []string{"gpt-6-luna", "gpt-5.3-codex"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseCodexOfficialModels = %v, want %v", got, want)
	}
	if filtered := quota.FilterCodingModelsPreserveOrder([]string{"gpt-6-luna", "codex-auto-review", "gpt-5.6-terra"}); !reflect.DeepEqual(filtered, []string{"gpt-6-luna", "gpt-5.6-terra"}) {
		t.Fatalf("FilterCodingModelsPreserveOrder leaked internal review model: %v", filtered)
	}
}

func TestParseClaudeOfficialModels(t *testing.T) {
	payload := `{
		"data": [
			{"id": "claude-3-5-sonnet-20241022"},
			{"id": "claude-sonnet-4-5-20250929"},
			{"id": "claude-sonnet-4-6-20260217"},
			{"id": "claude-sonnet-4-6"},
			{"id": "claude-opus-4-6"},
			{"id": "claude-opus-4-5-20251101"},
			{"id": "claude-haiku-4-5-20251001"},
			{"id": "claude-3-haiku-20240307"}
		]
	}`
	got := ParseClaudeOfficialModels([]byte(payload))
	want := []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5-20251001"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseClaudeOfficialModels = %v, want %v", got, want)
	}
}

func TestAggregateProvidersWithModels_PrefersRecommendedModels(t *testing.T) {
	now := time.Now()
	auths := []*coreauth.Auth{
		{ID: "ag-1", Provider: "antigravity", UpdatedAt: now},
	}
	cache := map[string]*quota.ActiveUsageSnapshot{
		"ag-1": {
			FetchedAt: now,
			PlanType:  "pro",
			Groups: []quota.AntigravityGroupQuota{
				{
					ProviderKey: "gemini",
					DisplayName: "Gemini",
					Windows:     []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 95}},
				},
				{
					ProviderKey: "claude_gpt",
					DisplayName: "Claude & GPT",
					Windows:     []quota.QuotaWindow{{ID: quota.WindowID5h, State: quota.WindowStateActive, RemainingPct: 90}},
				},
			},
			RecommendedModels: []string{"gemini-4-carbon", "gemini-4-neon-high", "claude-opus-4-6-thinking"},
		},
	}
	noisyLookup := func(clientID string) []string {
		return []string{"gemini-2.5-flash", "gemini-3-flash", "gemini-nano-banana-3", "gemini-pro-orchestrator-neon"}
	}
	got := AggregateProvidersWithModels(auths, cache, noisyLookup, now)
	if len(got) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(got))
	}
	wantAll := []string{"gemini-4-carbon", "gemini-4-neon-high", "claude-opus-4-6-thinking"}
	if !reflect.DeepEqual(got[0].AvailableModels, wantAll) {
		t.Fatalf("AvailableModels = %v, want %v", got[0].AvailableModels, wantAll)
	}
	wantGemPool := []string{"gemini-4-carbon", "gemini-4-neon-high"}
	wantClaudePool := []string{"claude-opus-4-6-thinking"}
	for _, p := range got[0].Pools {
		if p.ID == "gemini" && !reflect.DeepEqual(p.AvailableModels, wantGemPool) {
			t.Fatalf("gemini pool models = %v, want %v", p.AvailableModels, wantGemPool)
		}
		if p.ID == "claude_gpt" && !reflect.DeepEqual(p.AvailableModels, wantClaudePool) {
			t.Fatalf("claude_gpt pool models = %v, want %v", p.AvailableModels, wantClaudePool)
		}
	}
}

func TestCollectorIsPollDue_RetriesUntilOfficialModelsLoaded(t *testing.T) {
	now := time.Now()
	c := NewCollector(nil, "test", nil)
	auth := &coreauth.Auth{ID: "ag-retry", Provider: "antigravity"}
	// Even with very fresh passive headers, an account missing RecommendedModels must retry once nextPollAt passes.
	auth.Quota.ObservedAt = now.Add(-10 * time.Second)
	c.activeCache[auth.ID] = &quota.ActiveUsageSnapshot{FetchedAt: now.Add(-time.Minute)}
	c.nextPollAt[auth.ID] = now.Add(-time.Second)

	if !c.isPollDue(auth, now) {
		t.Fatal("expected isPollDue=true when RecommendedModels is still empty and retry deadline passed")
	}

	// Once RecommendedModels is populated, fresh passive headers suppress redundant active polling.
	c.activeCache[auth.ID].RecommendedModels = []string{"gemini-4-neon-high"}
	if c.isPollDue(auth, now) {
		t.Fatal("expected isPollDue=false when RecommendedModels is populated and passive headers are fresh")
	}
}

func TestModelCatalogCache_InstantPoolsWithoutStaleQuota(t *testing.T) {
	now := time.Now()
	cachePath := filepath.Join(t.TempDir(), "model_catalog_cache.json")
	live := map[string]*quota.ActiveUsageSnapshot{
		"ag-1": {
			FetchedAt:         now,
			PlanType:          "ultra",
			RecommendedModels: []string{"gemini-4-neon-high", "claude-opus-5-5"},
			Groups: []quota.AntigravityGroupQuota{
				{ProviderKey: "gemini", DisplayName: "Gemini", Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, RemainingPct: 95}}},
				{ProviderKey: "claude_gpt", DisplayName: "Claude 与 GPT", Windows: []quota.QuotaWindow{{ID: quota.WindowID5h, RemainingPct: 100}}},
			},
		},
	}
	if err := SaveModelCatalogCache(cachePath, live); err != nil {
		t.Fatalf("SaveModelCatalogCache failed: %v", err)
	}

	c := NewCollector(nil, "test", nil)
	c.SetCatalogCachePath(cachePath)
	seeded := c.activeCache["ag-1"]
	if seeded == nil || !seeded.FetchedAt.IsZero() {
		t.Fatalf("expected zero FetchedAt on cached skeleton, got %+v", seeded)
	}
	for _, g := range seeded.Groups {
		if len(g.Windows) != 0 {
			t.Fatalf("cached catalog must not carry stale quota windows, got %+v", g.Windows)
		}
	}

	auth := &coreauth.Auth{ID: "ag-1", Provider: "antigravity"}
	if !c.isPollDue(auth, now) {
		t.Fatal("expected isPollDue=true for cache-seeded skeleton so live quota still polls immediately")
	}

	got := AggregateProvidersWithModels([]*coreauth.Auth{auth}, c.activeCache, func(string) []string {
		return []string{"gemini-2.5-flash", "gemini-3-flash"}
	}, now)
	if len(got) != 1 || got[0].TelemetrySource != "cached_catalog" || len(got[0].Pools) != 2 {
		t.Fatalf("expected immediate 2-pool cached_catalog, got %+v", got)
	}
	if !reflect.DeepEqual(got[0].Pools[0].AvailableModels, []string{"gemini-4-neon-high"}) ||
		!reflect.DeepEqual(got[0].Pools[1].AvailableModels, []string{"claude-opus-5-5"}) {
		t.Fatalf("unexpected cached pool models: %+v", got[0].Pools)
	}
}
