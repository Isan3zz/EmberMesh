package quota

import (
	"context"
	"math/rand"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	activePollBaseInterval = 10 * time.Minute
	activePollJitterMax    = 120 * time.Second
	activePollTickInterval = 60 * time.Second
)

// Collector combines Track 1 (zero-overhead in-memory passive CPA signals) and
// Track 2 (low-frequency jittered active usage polling via CPA's /v8/management/requests/api-call).
type Collector struct {
	engine     *cpa.EmbeddedEngine
	appVersion string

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
		activeCache: make(map[string]*ActiveUsageSnapshot),
		nextPollAt:  make(map[string]time.Time),
		healthy:     true,
		onChanged:   onChanged,
	}
}

// Start runs the background Track 2 active usage polling loop until ctx is canceled.
func (c *Collector) Start(ctx context.Context) {
	go func() {
		// Initial lightweight probe shortly after embedded CPA comes up.
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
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
		if prov != "codex" && prov != "claude" {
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
	jitter := time.Duration(rand.Int63n(int64(activePollJitterMax)))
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
	}
	return nil, nil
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

	providers := AggregateProviders(auths, cacheCopy, now)
	for i := range providers {
		allowed, _, _ := EvaluateLendingGuard(cfg, activeStreams, &providers[i], now)
		providers[i].AvailableForCaller = allowed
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

	providers := AggregateProviders(auths, cacheCopy, now)
	for i := range providers {
		if providers[i].Provider == target {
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
