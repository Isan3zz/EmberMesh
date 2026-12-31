package collector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/quota"
)

func newTestMgmtEngine(t *testing.T, handler http.HandlerFunc) (*cpa.EmbeddedEngine, func()) {
	t.Helper()
	srv := httptest.NewServer(handler)
	u, err := url.Parse(srv.URL)
	if err != nil {
		srv.Close()
		t.Fatalf("parse test server url: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		srv.Close()
		t.Fatalf("parse test server port: %v", err)
	}
	mgr := coreauth.NewManager(nil, nil, nil)
	eng := &cpa.EmbeddedEngine{
		CoreManager:     mgr,
		InternalPort:    port,
		InternalMgmtKey: "test-mgmt-key",
	}
	return eng, srv.Close
}

func TestCollectorConcurrentRefreshAndPerPassHealth(t *testing.T) {
	var failClaude atomic.Bool
	var failCodex atomic.Bool
	var reqCount atomic.Int64

	eng, cleanup := newTestMgmtEngine(t, func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		var call cpa.APICallRequest
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var resp cpa.APICallResponse
		switch {
		case strings.Contains(call.URL, "chatgpt.com/backend-api/wham/usage"):
			if failCodex.Load() {
				http.Error(w, "network error", http.StatusBadGateway)
				return
			}
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"plan_type":"pro","rate_limit":{"allowed":true,"primary_window":{"used_percent":25,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`,
			}
		case strings.Contains(call.URL, "chatgpt.com/backend-api/codex/models"):
			if failCodex.Load() {
				http.Error(w, "network error", http.StatusBadGateway)
				return
			}
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"models":[{"slug":"gpt-5.3-codex","visibility":"list","supported_in_api":true}]}`,
			}
		case strings.Contains(call.URL, "api.anthropic.com/api/oauth/usage"):
			if failClaude.Load() {
				http.Error(w, "network error", http.StatusBadGateway)
				return
			}
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"five_hour":{"utilization":30,"resets_at":"2030-01-01T00:00:00Z"}}`,
			}
		case strings.Contains(call.URL, "api.anthropic.com/v1/models"):
			if failClaude.Load() {
				http.Error(w, "network error", http.StatusBadGateway)
				return
			}
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"data":[{"id":"claude-sonnet-4-6"}]}`,
			}
		default:
			http.Error(w, "unexpected url", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	defer cleanup()

	ctx := context.Background()
	if _, err := eng.CoreManager.Register(ctx, &coreauth.Auth{ID: "codex-1", Provider: "codex"}); err != nil {
		t.Fatalf("register codex: %v", err)
	}
	if _, err := eng.CoreManager.Register(ctx, &coreauth.Auth{ID: "claude-1", Provider: "claude"}); err != nil {
		t.Fatalf("register claude: %v", err)
	}

	cachePath := filepath.Join(t.TempDir(), "model_catalog_cache.json")
	col := New(eng, "test", nil)
	col.modelLookup = func(string) []string { return nil }
	col.SetCatalogCachePath(cachePath)

	// 1. Mixed pass (codex succeeds, claude fails): per-pass health must remain true regardless of goroutine finish order.
	failClaude.Store(true)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			col.RefreshActiveNow(ctx)
		}()
		go func() {
			defer wg.Done()
			col.pollDue(ctx, false)
			_ = col.BuildSelfNodeStatus("self", "em-self", config.Default(), 0, time.Now())
			_, _ = col.FindProviderStatus("codex", time.Now())
		}()
	}
	wg.Wait()

	st := col.BuildSelfNodeStatus("self", "em-self", config.Default(), 0, time.Now())
	if !st.UpstreamNetworkHealthy {
		t.Fatal("expected UpstreamNetworkHealthy=true when at least one account succeeded in the pass")
	}

	// Verify catalog cache is valid JSON and no temp files remain.
	loaded := LoadModelCatalogCache(cachePath)
	if loaded["codex-1"] == nil || len(loaded["codex-1"].RecommendedModels) == 0 {
		t.Fatalf("expected codex-1 cached models, got %+v", loaded)
	}
	entries, err := os.ReadDir(filepath.Dir(cachePath))
	if err != nil {
		t.Fatalf("readdir cache dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("found leftover temp cache file: %s", e.Name())
		}
	}

	// 2. All accounts fail -> per-pass health flips cleanly to false.
	failCodex.Store(true)
	col.RefreshActiveNow(ctx)
	stFail := col.BuildSelfNodeStatus("self", "em-self", config.Default(), 0, time.Now())
	if stFail.UpstreamNetworkHealthy {
		t.Fatal("expected UpstreamNetworkHealthy=false when all attempted accounts failed")
	}

	// 3. Recovery -> per-pass health returns to true.
	failCodex.Store(false)
	failClaude.Store(false)
	col.RefreshActiveNow(ctx)
	stRec := col.BuildSelfNodeStatus("self", "em-self", config.Default(), 0, time.Now())
	if !stRec.UpstreamNetworkHealthy {
		t.Fatal("expected UpstreamNetworkHealthy=true after recovery")
	}
}

func TestCollectorEvictsRemovedCredentials(t *testing.T) {
	eng, cleanup := newTestMgmtEngine(t, func(w http.ResponseWriter, r *http.Request) {
		var call cpa.APICallRequest
		_ = json.NewDecoder(r.Body).Decode(&call)
		var resp cpa.APICallResponse
		switch {
		case strings.Contains(call.URL, "chatgpt.com/backend-api/wham/usage"):
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"plan_type":"pro","rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`,
			}
		case strings.Contains(call.URL, "chatgpt.com/backend-api/codex/models"):
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"models":[{"slug":"gpt-5.3-codex","visibility":"list","supported_in_api":true}]}`,
			}
		case strings.Contains(call.URL, "api.anthropic.com/api/oauth/usage"):
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"five_hour":{"utilization":20,"resets_at":"2030-01-01T00:00:00Z"}}`,
			}
		case strings.Contains(call.URL, "api.anthropic.com/v1/models"):
			resp = cpa.APICallResponse{
				StatusCode: http.StatusOK,
				Body:       `{"data":[{"id":"claude-sonnet-4-6"}]}`,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	defer cleanup()

	ctx := context.Background()
	_, _ = eng.CoreManager.Register(ctx, &coreauth.Auth{ID: "codex-1", Provider: "codex"})
	_, _ = eng.CoreManager.Register(ctx, &coreauth.Auth{ID: "claude-1", Provider: "claude"})

	cachePath := filepath.Join(t.TempDir(), "model_catalog_cache.json")
	col := NewCollector(eng, "test", nil)
	col.modelLookup = func(string) []string { return nil }
	col.SetCatalogCachePath(cachePath)

	col.RefreshActiveNow(ctx)

	col.mu.RLock()
	_, hasCodex := col.activeCache["codex-1"]
	_, hasClaude := col.activeCache["claude-1"]
	_, hasClaudeNext := col.nextPollAt["claude-1"]
	col.mu.RUnlock()
	if !hasCodex || !hasClaude || !hasClaudeNext {
		t.Fatalf("expected both accounts cached initially: codex=%v claude=%v next=%v", hasCodex, hasClaude, hasClaudeNext)
	}

	// Remove claude-1 from CoreManager and run a non-forced pollDue: stale entries must be evicted.
	eng.CoreManager.Remove(ctx, "claude-1")
	col.pollDue(ctx, false)

	col.mu.RLock()
	_, hasCodexAfter := col.activeCache["codex-1"]
	_, hasClaudeAfter := col.activeCache["claude-1"]
	_, hasClaudeNextAfter := col.nextPollAt["claude-1"]
	col.mu.RUnlock()
	if !hasCodexAfter || hasClaudeAfter || hasClaudeNextAfter {
		t.Fatalf("expected removed claude-1 evicted while codex-1 retained: codex=%v claude=%v next=%v",
			hasCodexAfter, hasClaudeAfter, hasClaudeNextAfter)
	}

	// Persisted cache must also drop claude-1.
	loaded := LoadModelCatalogCache(cachePath)
	if loaded["claude-1"] != nil || loaded["codex-1"] == nil {
		t.Fatalf("expected persisted cache to retain only codex-1, got %+v", loaded)
	}

	// Removing last remaining credential must also evict it cleanly in memory AND on disk.
	eng.CoreManager.Remove(ctx, "codex-1")
	col.pollDue(ctx, false)
	col.mu.RLock()
	remCache := len(col.activeCache)
	remNext := len(col.nextPollAt)
	col.mu.RUnlock()
	if remCache != 0 || remNext != 0 {
		t.Fatalf("expected empty caches when all credentials removed, got active=%d next=%d", remCache, remNext)
	}
	if reloaded := LoadModelCatalogCache(cachePath); len(reloaded) != 0 {
		t.Fatalf("expected persisted cache cleared after deleting last credential, got %+v", reloaded)
	}
}

func TestSaveModelCatalogCacheConcurrentAtomicWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "model_catalog_cache.json")

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cache := map[string]*quota.ActiveUsageSnapshot{
				"acct-" + strconv.Itoa(idx): {
					PlanType:          "pro",
					RecommendedModels: []string{"gpt-5.3-codex"},
				},
			}
			if err := SaveModelCatalogCache(path, cache); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SaveModelCatalogCache failed: %v", err)
	}

	loaded := LoadModelCatalogCache(path)
	if len(loaded) != 1 {
		t.Fatalf("expected valid single-account cache after concurrent writes, got %+v", loaded)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file after concurrent writes: %s", e.Name())
		}
	}
}
