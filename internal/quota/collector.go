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
	activePollBaseInterval = 10 * time.Minute
	activePollJitterMax    = 120 * time.Second
	activePollTickInterval = 60 * time.Second
)

// Collector combines Track 1 (zero-overhead in-memory passive CPA signals) and
// Track 2 (low-frequency jittered active usage polling via CPA's /v8/management/requests/api-call).
type Collector struct {
	engine      *cpa.EmbeddedEngine
	appVersion  string
	modelLookup func(clientID string) []string

	mu          sync.RWMutex
	activeCache map[string]*ActiveUsageSnapshot
	nextPollAt  map[string]time.Time
	healthy     bool
	onChanged   func()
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
		// Initial lightweight probe shortly after embedded CPA comes up.
		select {
		case <-ctx.Done():
			return
		case <-time.After(800 * time.Millisecond):
		}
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
	if c == nil || c.engine == nil || c.engine.CoreManager == nil {
		return
	}
	auths := c.engine.CoreManager.List()
	if len(auths) == 0 {
		return
	}

	now := time.Now()
	changed := false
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

		pollCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		snap, err := c.fetchActiveSnapshot(pollCtx, a, prov)
		cancel()

		c.mu.Lock()
		c.nextPollAt[a.ID] = nextJitteredPollTime(now)
		if err == nil && snap != nil {
			c.activeCache[a.ID] = snap
			c.healthy = true
			changed = true
		} else if err != nil {
			c.healthy = false
		}
		c.mu.Unlock()
	}

	if changed && c.onChanged != nil {
		c.onChanged()
	}
}

func (c *Collector) isPollDue(a *coreauth.Auth, now time.Time) bool {
	c.mu.RLock()
	cached := c.activeCache[a.ID]
	nextAt := c.nextPollAt[a.ID]
	c.mu.RUnlock()

	// If no passive signal and no cached active poll exist yet, poll right away.
	if a.Quota.ObservedAt.IsZero() && cached == nil && nextAt.IsZero() {
		return true
	}
	if !nextAt.IsZero() && now.Before(nextAt) {
		return false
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
		resp, err := c.engine.APICall(ctx, cpa.APICallRequest{
			AuthIndex: authIndex,
			Method:    http.MethodGet,
			URL:       "https://chatgpt.com/backend-api/wham/usage",
			Header:    headers,
		})
		if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, err
		}
		return ParseCodexActiveUsage([]byte(resp.Body), time.Now())

	case "claude":
		resp, err := c.engine.APICall(ctx, cpa.APICallRequest{
			AuthIndex: authIndex,
			Method:    http.MethodGet,
			URL:       "https://api.anthropic.com/api/oauth/usage",
			Header: map[string]string{
				"Authorization":  "Bearer $TOKEN$",
				"anthropic-beta": "oauth-2025-04-20",
			},
		})
		if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, err
		}
		return ParseClaudeActiveUsage([]byte(resp.Body), time.Now())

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
		snap, errParse := ParseAntigravityActiveUsage([]byte(resp.Body), planTier, time.Now())
		if errParse != nil {
			lastErr = errParse
			continue
		}
		if snap != nil && len(snap.Groups) > 0 {
			return snap, nil
		}
	}
	return nil, lastErr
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
	c.mu.RUnlock()

	providers := AggregateProvidersWithModels(auths, cacheCopy, c.modelLookup, now)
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
	if now.IsZero() {
		now = time.Now()
	}
	target := CanonicalProvider(provider)
	var auths []*coreauth.Auth
	if c != nil && c.engine != nil && c.engine.CoreManager != nil {
		auths = c.engine.CoreManager.List()
	}

	c.mu.RLock()
	cacheCopy := make(map[string]*ActiveUsageSnapshot, len(c.activeCache))
	for k, v := range c.activeCache {
		cacheCopy[k] = v
	}
	c.mu.RUnlock()

	providers := AggregateProvidersWithModels(auths, cacheCopy, c.modelLookup, now)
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
