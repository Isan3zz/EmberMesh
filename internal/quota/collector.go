package quota

import (
	"context"
	"encoding/json"
	"math/rand"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	sdkauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
)

const (
	activePollBaseInterval  = 10 * time.Minute
	activePollJitterMax     = 120 * time.Second
	activePollRetryInterval = 30 * time.Second
	activePollTickInterval  = 30 * time.Second
)

// Collector combines Track 1 (zero-overhead in-memory passive CPA signals) and
// Track 2 (low-frequency jittered active usage polling via CPA's /v8/management/requests/api-call).
type Collector struct {
	engine      *cpa.EmbeddedEngine
	appVersion  string
	modelLookup func(clientID string) []string

	pollMu           sync.Mutex
	mu               sync.RWMutex
	activeCache      map[string]*ActiveUsageSnapshot
	nextPollAt       map[string]time.Time
	catalogCachePath string
	initialPollDone  bool
	healthy          bool
	onChanged        func()
}

func NewCollector(engine *cpa.EmbeddedEngine, appVersion string, onChanged func()) *Collector {
	return &Collector{
		engine:      engine,
		appVersion:  appVersion,
		modelLookup: defaultRegistryModelLookup,
		activeCache: make(map[string]*ActiveUsageSnapshot),
		nextPollAt:  make(map[string]time.Time),
		healthy:     true,
		onChanged:   onChanged,
	}
}

// SetCatalogCachePath loads any previously cached official model/pool skeletons and enables
// atomic cache persistence after subsequent live active polls.
func (c *Collector) SetCatalogCachePath(path string) {
	if c == nil || strings.TrimSpace(path) == "" {
		return
	}
	loaded := LoadModelCatalogCache(path)
	c.mu.Lock()
	c.catalogCachePath = path
	for id, snap := range loaded {
		if _, exists := c.activeCache[id]; !exists {
			c.activeCache[id] = snap
		}
	}
	c.mu.Unlock()
}

func defaultRegistryModelLookup(clientID string) []string {
	if strings.TrimSpace(clientID) == "" {
		return nil
	}
	reg := cliproxy.GlobalModelRegistry()
	if reg == nil {
		return nil
	}
	return filterRegistryModelsForCoding(reg.GetModelsForClient(clientID))
}

// filterRegistryModelsForCoding removes internal compat entries, CPA-synthesized deprecated/bare
// reroute aliases whose real target model is already present, and non-coding media models
// (image/audio/video/embedding).
func filterRegistryModelsForCoding(infos []*cliproxy.ModelInfo) []string {
	if len(infos) == 0 {
		return nil
	}
	present := make(map[string]struct{}, len(infos))
	for _, info := range infos {
		if info == nil || info.IsCompat {
			continue
		}
		if id := strings.ToLower(strings.TrimSpace(info.ID)); id != "" {
			present[id] = struct{}{}
		}
	}

	out := make([]string, 0, len(infos))
	for _, info := range infos {
		if info == nil || info.IsCompat {
			continue
		}
		id := strings.TrimSpace(info.ID)
		if id == "" {
			continue
		}
		// Drop CPA-synthesized deprecated reroute aliases (e.g. gemini-2.5-flash-thinking -> active target)
		// whenever the canonical target model itself is present in this client's live catalog.
		if src := strings.ToLower(strings.TrimSpace(info.SourceModelID)); src != "" && src != strings.ToLower(id) {
			if _, targetPresent := present[src]; targetPresent {
				continue
			}
		}
		if isNonCodingModel(id, info.SupportedOutputModalities) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// Start runs the background Track 2 active usage polling loop until ctx is canceled.
func (c *Collector) Start(ctx context.Context) {
	go func() {
		// Poll immediately once CPA is ready so official models & live quota fill in without delay.
		c.pollDue(ctx, false)

		ticker := time.NewTicker(activePollTickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.pollDue(ctx, false)
			}
		}
	}()
}

// RefreshActiveNow forces an immediate Track 2 active usage refresh across managed accounts.
func (c *Collector) RefreshActiveNow(ctx context.Context) {
	c.pollDue(ctx, true)
}

func (c *Collector) pollDue(ctx context.Context, force bool) {
	if c == nil || c.engine == nil || c.engine.CoreManager == nil || ctx.Err() != nil {
		return
	}
	c.pollMu.Lock()
	defer c.pollMu.Unlock()
	if ctx.Err() != nil {
		return
	}

	auths := c.engine.CoreManager.List()
	liveIDs := make(map[string]struct{}, len(auths))
	for _, a := range auths {
		if a != nil && a.ID != "" {
			liveIDs[a.ID] = struct{}{}
		}
	}

	// Evict stale auth.ID keys removed from CoreManager.List().
	c.mu.Lock()
	evicted := false
	for id := range c.activeCache {
		if _, alive := liveIDs[id]; !alive {
			delete(c.activeCache, id)
			evicted = true
		}
	}
	for id := range c.nextPollAt {
		if _, alive := liveIDs[id]; !alive {
			delete(c.nextPollAt, id)
		}
	}
	c.mu.Unlock()

	if len(auths) == 0 {
		if evicted {
			c.mu.RLock()
			cachePath := c.catalogCachePath
			c.mu.RUnlock()
			if cachePath != "" {
				_ = SaveModelCatalogCache(cachePath, nil)
			}
			if c.onChanged != nil {
				c.onChanged()
			}
		}
		return
	}

	now := time.Now()
	type pollTarget struct {
		auth *coreauth.Auth
		prov string
	}
	var targets []pollTarget
	for _, a := range auths {
		if a == nil || a.Disabled {
			continue
		}
		prov := CanonicalProvider(a.Provider)
		if prov != "codex" && prov != "claude" && !isAntigravityAuth(a) {
			continue
		}
		if !force && !c.isPollDue(a, now) {
			continue
		}
		targets = append(targets, pollTarget{auth: a, prov: prov})
	}

	var (
		wg           sync.WaitGroup
		passMu       sync.Mutex
		changed      bool
		anyAttempted bool
		anySucceeded bool
		anyFailed    bool
		cacheToSave  map[string]*ActiveUsageSnapshot
		cachePath    string
	)
	for _, tgt := range targets {
		t := tgt
		wg.Add(1)
		go func() {
			defer wg.Done()
			pollCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			snap, err := c.fetchActiveSnapshot(pollCtx, t.auth, t.prov)
			cancel()

			c.mu.Lock()
			if err == nil && snap != nil {
				if prev := c.activeCache[t.auth.ID]; prev != nil {
					if len(snap.RecommendedModels) == 0 && len(prev.RecommendedModels) > 0 {
						snap.RecommendedModels = prev.RecommendedModels
					}
					if len(snap.Groups) == 0 && len(prev.Groups) > 0 {
						snap.Groups = prev.Groups
					}
				}
				c.activeCache[t.auth.ID] = snap
				if len(snap.RecommendedModels) > 0 {
					c.nextPollAt[t.auth.ID] = nextJitteredPollTime(now)
				} else {
					c.nextPollAt[t.auth.ID] = now.Add(activePollRetryInterval)
				}
			} else {
				c.nextPollAt[t.auth.ID] = now.Add(activePollRetryInterval)
			}
			c.mu.Unlock()

			passMu.Lock()
			anyAttempted = true
			if err == nil && snap != nil {
				anySucceeded = true
				changed = true
			} else if err != nil {
				anyFailed = true
			}
			passMu.Unlock()
		}()
	}
	wg.Wait()

	c.mu.Lock()
	if anySucceeded {
		c.healthy = true
	} else if anyAttempted && anyFailed {
		c.healthy = false
	}
	firstDoneChanged := !c.initialPollDone
	c.initialPollDone = true
	if (changed || evicted) && c.catalogCachePath != "" {
		cachePath = c.catalogCachePath
		cacheToSave = make(map[string]*ActiveUsageSnapshot, len(c.activeCache))
		for k, v := range c.activeCache {
			cacheToSave[k] = v
		}
	}
	c.mu.Unlock()

	if cachePath != "" {
		_ = SaveModelCatalogCache(cachePath, cacheToSave)
	}
	if (changed || evicted || firstDoneChanged) && c.onChanged != nil {
		c.onChanged()
	}
}

func (c *Collector) isPollDue(a *coreauth.Auth, now time.Time) bool {
	c.mu.RLock()
	cached := c.activeCache[a.ID]
	nextAt := c.nextPollAt[a.ID]
	c.mu.RUnlock()

	// If no live active poll has completed yet (including cache-seeded skeletons with zero FetchedAt)
	// and we haven't scheduled a retry yet, poll right away.
	if (cached == nil || cached.FetchedAt.IsZero()) && nextAt.IsZero() {
		return true
	}
	if !nextAt.IsZero() && now.Before(nextAt) {
		return false
	}
	// If official models or live windows haven't been fetched yet, do not skip retry due to passive headers.
	if cached == nil || cached.FetchedAt.IsZero() || len(cached.RecommendedModels) == 0 {
		return true
	}
	// If fresh passive response headers arrived within the last 10 minutes, skip redundant active poll.
	if !a.Quota.ObservedAt.IsZero() && now.Sub(a.Quota.ObservedAt) < activePollBaseInterval {
		return false
	}
	return true
}

func nextJitteredPollTime(now time.Time) time.Time {
	jitter := time.Duration(rand.Int63n(int64(activePollJitterMax))) //nolint:gosec // non-cryptographic polling jitter
	return now.Add(activePollBaseInterval + jitter)
}

func (c *Collector) fetchActiveSnapshot(ctx context.Context, a *coreauth.Auth, prov string) (*ActiveUsageSnapshot, error) {
	authIndex := a.EnsureIndex()
	if authIndex == "" {
		return nil, nil
	}

	switch prov {
	case "codex":
		headers := map[string]string{
			"Authorization": "Bearer $TOKEN$",
		}
		if a.Metadata != nil {
			if acctID, ok := a.Metadata["account_id"].(string); ok && strings.TrimSpace(acctID) != "" {
				headers["ChatGPT-Account-Id"] = strings.TrimSpace(acctID)
			}
		}
		var snap *ActiveUsageSnapshot
		var err error
		resp, errCall := c.engine.APICall(ctx, cpa.APICallRequest{
			AuthIndex: authIndex,
			Method:    http.MethodGet,
			URL:       "https://chatgpt.com/backend-api/wham/usage",
			Header:    headers,
		})
		if errCall != nil {
			err = errCall
		} else if resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			snap, err = ParseCodexActiveUsage([]byte(resp.Body), time.Now())
		}
		if models := c.fetchCodexOfficialModels(ctx, authIndex, headers); len(models) > 0 {
			if snap == nil {
				snap = &ActiveUsageSnapshot{FetchedAt: time.Now()}
				err = nil
			}
			snap.RecommendedModels = models
		}
		return snap, err

	case "claude":
		var snap *ActiveUsageSnapshot
		var err error
		resp, errCall := c.engine.APICall(ctx, cpa.APICallRequest{
			AuthIndex: authIndex,
			Method:    http.MethodGet,
			URL:       "https://api.anthropic.com/api/oauth/usage",
			Header: map[string]string{
				"Authorization":  "Bearer $TOKEN$",
				"anthropic-beta": "oauth-2025-04-20",
			},
		})
		if errCall != nil {
			err = errCall
		} else if resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			snap, err = ParseClaudeActiveUsage([]byte(resp.Body), time.Now())
		}
		if models := c.fetchClaudeOfficialModels(ctx, authIndex); len(models) > 0 {
			if snap == nil {
				snap = &ActiveUsageSnapshot{FetchedAt: time.Now()}
				err = nil
			}
			snap.RecommendedModels = models
		}
		return snap, err

	default:
		if isAntigravityAuth(a) {
			return c.fetchAntigravitySnapshot(ctx, a, authIndex)
		}
	}
	return nil, nil
}

func (c *Collector) fetchAntigravitySnapshot(ctx context.Context, a *coreauth.Auth, authIndex string) (*ActiveUsageSnapshot, error) {
	var projectID string
	if a.Metadata != nil {
		if p, ok := a.Metadata["project_id"].(string); ok {
			projectID = strings.TrimSpace(p)
		}
	}
	planTier := ExtractAntigravityPlanTier(a.Metadata)

	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Content-Type":  "application/json",
		"User-Agent":    sdkauth.AntigravityUserAgent(),
	}
	if track := sdkauth.AntigravityAccountTrack(a.Metadata); track != "" {
		headers["X-Aicode-Account-Track"] = track
	}

	if projectID == "" || planTier == "" {
		discoveredProject, discoveredTier := c.probeAntigravityLoadCodeAssist(ctx, authIndex, projectID, headers)
		if projectID == "" && discoveredProject != "" {
			projectID = discoveredProject
		}
		if planTier == "" && discoveredTier != "" {
			planTier = discoveredTier
		}
	}
	if projectID == "" {
		return nil, nil
	}

	payload, err := json.Marshal(map[string]string{"project": projectID})
	if err != nil {
		return nil, err
	}

	endpoints := []string{
		"https://daily-cloudcode-pa.googleapis.com" + sdkauth.AntigravityQuotaSummaryPath,
		"https://cloudcode-pa.googleapis.com" + sdkauth.AntigravityQuotaSummaryPath,
	}

	var lastErr error
	var snap *ActiveUsageSnapshot
	for _, endpoint := range endpoints {
		resp, errCall := c.engine.APICall(ctx, cpa.APICallRequest{
			AuthIndex: authIndex,
			Method:    http.MethodPost,
			URL:       endpoint,
			Header:    headers,
			Data:      string(payload),
		})
		if errCall != nil {
			lastErr = errCall
			continue
		}
		if resp == nil {
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		parsed, errParse := ParseAntigravityActiveUsage([]byte(resp.Body), planTier, time.Now())
		if errParse != nil {
			lastErr = errParse
			continue
		}
		if parsed != nil && len(parsed.Groups) > 0 {
			snap = parsed
			break
		}
	}
	if models := c.fetchAntigravityOfficialModels(ctx, authIndex, payload, headers); len(models) > 0 {
		if snap == nil {
			snap = &ActiveUsageSnapshot{FetchedAt: time.Now(), PlanType: planTier}
		}
		snap.RecommendedModels = models
	}
	if snap != nil {
		return snap, nil
	}
	return nil, lastErr
}

func (c *Collector) fetchCodexOfficialModels(ctx context.Context, authIndex string, headers map[string]string) []string {
	reqHeaders := make(map[string]string, len(headers)+2)
	for k, v := range headers {
		reqHeaders[k] = v
	}
	if _, ok := reqHeaders["User-Agent"]; !ok {
		reqHeaders["User-Agent"] = "codex_cli_rs/0.177.1"
	}
	if _, ok := reqHeaders["Originator"]; !ok {
		reqHeaders["Originator"] = "codex_cli_rs"
	}
	resp, err := c.engine.APICall(ctx, cpa.APICallRequest{
		AuthIndex: authIndex,
		Method:    http.MethodGet,
		URL:       "https://chatgpt.com/backend-api/codex/models?client_version=0.177.1",
		Header:    reqHeaders,
	})
	if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	return ParseCodexOfficialModels([]byte(resp.Body))
}

func (c *Collector) fetchClaudeOfficialModels(ctx context.Context, authIndex string) []string {
	resp, err := c.engine.APICall(ctx, cpa.APICallRequest{
		AuthIndex: authIndex,
		Method:    http.MethodGet,
		URL:       "https://api.anthropic.com/v1/models",
		Header: map[string]string{
			"Authorization":     "Bearer $TOKEN$",
			"anthropic-version": "2023-06-01",
			"anthropic-beta":    "oauth-2025-04-20",
		},
	})
	if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	return ParseClaudeOfficialModels([]byte(resp.Body))
}

func (c *Collector) fetchAntigravityOfficialModels(ctx context.Context, authIndex string, payload []byte, headers map[string]string) []string {
	endpoints := []string{
		"https://daily-cloudcode-pa.googleapis.com" + sdkauth.AntigravityModelsPath,
		"https://cloudcode-pa.googleapis.com" + sdkauth.AntigravityModelsPath,
	}
	for _, endpoint := range endpoints {
		resp, err := c.engine.APICall(ctx, cpa.APICallRequest{
			AuthIndex: authIndex,
			Method:    http.MethodPost,
			URL:       endpoint,
			Header:    headers,
			Data:      string(payload),
		})
		if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		if models := ParseAntigravityRecommendedModels([]byte(resp.Body)); len(models) > 0 {
			return models
		}
	}
	return nil
}

func (c *Collector) probeAntigravityLoadCodeAssist(ctx context.Context, authIndex, existingProject string, headers map[string]string) (projectID, planTier string) {
	reqBody := map[string]any{
		"metadata": map[string]string{"ideType": "ANTIGRAVITY"},
		"mode":     "FULL_ELIGIBILITY_CHECK",
	}
	if existingProject != "" {
		reqBody["cloudaicompanionProject"] = existingProject
	}
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return "", ""
	}
	endpoints := []string{
		"https://daily-cloudcode-pa.googleapis.com" + sdkauth.AntigravityLoadCodeAssistPath,
		"https://cloudcode-pa.googleapis.com" + sdkauth.AntigravityLoadCodeAssistPath,
	}
	for _, endpoint := range endpoints {
		resp, errCall := c.engine.APICall(ctx, cpa.APICallRequest{
			AuthIndex: authIndex,
			Method:    http.MethodPost,
			URL:       endpoint,
			Header:    headers,
			Data:      string(rawReq),
		})
		if errCall != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(resp.Body), &doc); err != nil || doc == nil {
			continue
		}
		switch v := doc["cloudaicompanionProject"].(type) {
		case string:
			projectID = strings.TrimSpace(v)
		case map[string]any:
			if id, ok := v["id"].(string); ok {
				projectID = strings.TrimSpace(id)
			}
		}
		for _, tierKey := range []string{"paidTier", "paid_tier", "currentTier", "current_tier"} {
			tierObj, _ := doc[tierKey].(map[string]any)
			if tierObj == nil {
				continue
			}
			for _, f := range []string{"id", "name"} {
				if raw, ok := tierObj[f].(string); ok {
					if norm := NormalizeAntigravityTier(raw); norm != "" {
						planTier = norm
						break
					}
				}
			}
			if planTier != "" {
				break
			}
		}
		if projectID != "" || planTier != "" {
			return projectID, planTier
		}
	}
	return "", ""
}

// BuildSelfNodeStatus constructs the live NodeStatus for both local UI and /internal/v1/status.
func (c *Collector) BuildSelfNodeStatus(nodeID, hostname string, cfg config.Config, activeStreams int, now time.Time) NodeStatus {
	if now.IsZero() {
		now = time.Now()
	}
	var auths []*coreauth.Auth
	if c != nil && c.engine != nil && c.engine.CoreManager != nil {
		auths = c.engine.CoreManager.List()
	}

	c.mu.RLock()
	cacheCopy := make(map[string]*ActiveUsageSnapshot, len(c.activeCache))
	for k, v := range c.activeCache {
		cacheCopy[k] = v
	}
	healthy := c.healthy
	lookup := c.modelLookup
	if c.engine != nil && !c.initialPollDone {
		lookup = nil
	}
	c.mu.RUnlock()

	providers := AggregateProvidersWithModels(auths, cacheCopy, lookup, now)
	for i := range providers {
		if len(providers[i].Pools) > 0 {
			anyAllowed := false
			for j := range providers[i].Pools {
				poolView := ProviderStatus{
					Provider: providers[i].Provider,
					Windows:  providers[i].Pools[j].Windows,
				}
				poolAllowed, _, _ := EvaluateLendingGuard(cfg, activeStreams, &poolView, now)
				providers[i].Pools[j].AvailableForCaller = poolAllowed
				if poolAllowed {
					anyAllowed = true
				}
			}
			providers[i].AvailableForCaller = anyAllowed
		} else {
			allowed, _, _ := EvaluateLendingGuard(cfg, activeStreams, &providers[i], now)
			providers[i].AvailableForCaller = allowed
		}
	}

	return NodeStatus{
		NodeID:                 nodeID,
		Hostname:               hostname,
		OwnerLabel:             cfg.OwnerLabel,
		OS:                     runtime.GOOS,
		AppVersion:             c.appVersion,
		UpstreamNetworkHealthy: healthy,
		HostPolicy: HostPolicyStatus{
			LendingMode:          string(cfg.LendingMode),
			ExpiringOnlyMinutes:  cfg.ExpiringOnlyMinutes,
			ReservePrimaryPct:    cfg.ReservePrimaryPct,
			ReserveSecondaryPct:  cfg.ReserveSecondaryPct,
			ActiveStreams:        activeStreams,
			MaxConcurrentStreams: cfg.MaxConcurrentStreams,
		},
		Providers: providers,
	}
}

// PoolAsProviderStatus extracts a specific sub-pool from a multi-pool ProviderStatus
// (e.g. "gemini" or "claude_gpt" under an Antigravity subscription) as a standalone
// ProviderStatus view so routing and lending guards evaluate that pool's exact windows.
func PoolAsProviderStatus(p *ProviderStatus, poolID string) (*ProviderStatus, bool) {
	if p == nil || len(p.Pools) == 0 {
		return nil, false
	}
	for i := range p.Pools {
		if p.Pools[i].ID != poolID {
			continue
		}
		pool := p.Pools[i]
		protocols := pool.SupportedProtocols
		if len(protocols) == 0 {
			protocols = p.SupportedProtocols
		}
		return &ProviderStatus{
			Provider:           p.Provider,
			DisplayName:        pool.Label,
			PlanType:           p.PlanType,
			AvailableForCaller: pool.AvailableForCaller,
			SupportedProtocols: protocols,
			AvailableModels:    pool.AvailableModels,
			Windows:            pool.Windows,
			TelemetrySource:    p.TelemetrySource,
			UpdatedAtUnix:      p.UpdatedAtUnix,
			AccountCount:       p.AccountCount,
		}, true
	}
	return nil, false
}

// FindProviderStatus returns the current normalized ProviderStatus for a canonical provider name.
func (c *Collector) FindProviderStatus(provider string, now time.Time) (*ProviderStatus, bool) {
	if c == nil {
		return nil, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	target := CanonicalProvider(provider)
	var auths []*coreauth.Auth
	if c.engine != nil && c.engine.CoreManager != nil {
		auths = c.engine.CoreManager.List()
	}

	c.mu.RLock()
	cacheCopy := make(map[string]*ActiveUsageSnapshot, len(c.activeCache))
	for k, v := range c.activeCache {
		cacheCopy[k] = v
	}
	lookup := c.modelLookup
	c.mu.RUnlock()

	providers := AggregateProvidersWithModels(auths, cacheCopy, lookup, now)
	for i := range providers {
		if providers[i].Provider == target {
			if target == "gemini" {
				if view, ok := PoolAsProviderStatus(&providers[i], "gemini"); ok {
					return view, true
				}
			}
			return &providers[i], true
		}
	}
	return nil, false
}

// PrimaryWindowSummary extracts the short window remaining % and reset timestamp for piggyback headers.
func PrimaryWindowSummary(prov *ProviderStatus) (remainingPct float64, resetUnix int64, ok bool) {
	w, found := FindShortWindow(prov)
	if !found {
		return 0, 0, false
	}
	return w.RemainingPct, w.ResetAtUnix, true
}
