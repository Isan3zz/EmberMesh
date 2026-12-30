package quota

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"

	"embermesh/internal/config"
)

// AntigravityGroupQuota represents one independent quota pool returned by
// Cloud Code retrieveUserQuotaSummary (e.g. Gemini Models vs Claude & GPT).
type AntigravityGroupQuota struct {
	ProviderKey string
	DisplayName string
	Protocols   []string
	Windows     []QuotaWindow
}

// ActiveUsageSnapshot caches results fetched via Track 2 active usage polling.
type ActiveUsageSnapshot struct {
	FetchedAt         time.Time
	PlanType          string
	Windows           []QuotaWindow
	Groups            []AntigravityGroupQuota
	RecommendedModels []string
}

// NormalizeAntigravityTier maps Google Cloud Code / Antigravity tier identifiers
// (e.g. "g1-pro-tier", "g1-ultra-tier", "Google AI Pro") to concise plan labels.
func NormalizeAntigravityTier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch {
	case strings.Contains(s, "ultra"):
		return "ultra"
	case strings.Contains(s, "pro"):
		return "pro"
	case strings.Contains(s, "plus"):
		return "plus"
	case strings.Contains(s, "team"):
		return "team"
	case strings.Contains(s, "enterprise"):
		return "enterprise"
	case strings.Contains(s, "free"):
		return "free"
	default:
		return ""
	}
}

// ExtractAntigravityPlanTier inspects Antigravity credential metadata keys in priority order.
func ExtractAntigravityPlanTier(metadata map[string]any) string {
	if len(metadata) == 0 {
		return ""
	}
	for _, key := range []string{"paid_tier", "plan_type", "tier", "current_tier"} {
		if raw, ok := metadata[key].(string); ok {
			if norm := NormalizeAntigravityTier(raw); norm != "" {
				return norm
			}
		}
	}
	return ""
}

func isAntigravityAuth(auth *coreauth.Auth) bool {
	if auth == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(auth.Provider), "antigravity") {
		return true
	}
	if auth.Metadata != nil {
		if typ, ok := auth.Metadata["type"].(string); ok && strings.EqualFold(strings.TrimSpace(typ), "antigravity") {
			return true
		}
	}
	return false
}

// CanonicalProvider maps raw CPA provider identifiers to EmberMesh display/routing provider names.
func CanonicalProvider(raw string) string {
	return config.NormalizeProviderKey(raw)
}

func SupportedProtocolsForProvider(provider string) []string {
	switch CanonicalProvider(provider) {
	case "codex":
		return []string{ProtocolResponses, ProtocolOpenAIChat, ProtocolClaudeMessages}
	case "claude":
		return []string{ProtocolClaudeMessages, ProtocolOpenAIChat, ProtocolResponses}
	case "gemini":
		return []string{ProtocolGemini, ProtocolOpenAIChat}
	case "copilot":
		return []string{ProtocolOpenAIChat, ProtocolClaudeMessages, ProtocolResponses}
	default:
		return []string{ProtocolOpenAIChat}
	}
}

// NormalizeAuth converts an in-memory CPA *coreauth.Auth plus optional active poll snapshot
// into a primary normalized ProviderStatus using dynamic window duration classification.
func NormalizeAuth(auth *coreauth.Auth, activeSnap *ActiveUsageSnapshot, now time.Time) ProviderStatus {
	entries := NormalizeAuthEntries(auth, activeSnap, now)
	if len(entries) == 0 {
		return ProviderStatus{}
	}
	return entries[0]
}

// NormalizeAuthEntries converts a single CPA *coreauth.Auth into one or more ProviderStatus
// entries. Antigravity subscriptions expose independent quota pools (Gemini vs Claude & GPT)
// as separate entries so each pool tracks its own 5h/weekly windows and lending guard state.
func NormalizeAuthEntries(auth *coreauth.Auth, activeSnap *ActiveUsageSnapshot, now time.Time) []ProviderStatus {
	if auth == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	if isAntigravityAuth(auth) {
		return normalizeAntigravityAuthEntries(auth, activeSnap, now)
	}

	prov := CanonicalProvider(auth.Provider)
	status := ProviderStatus{
		Provider:           prov,
		SupportedProtocols: SupportedProtocolsForProvider(prov),
		TelemetrySource:    "credential_only",
		UpdatedAtUnix:      auth.UpdatedAt.Unix(),
		AccountCount:       1,
	}
	if auth.Metadata != nil {
		if plan, ok := auth.Metadata["plan_type"].(string); ok && strings.TrimSpace(plan) != "" {
			status.PlanType = strings.TrimSpace(plan)
		}
	}

	switch prov {
	case "codex":
		normalizeCodexAuth(&status, auth, activeSnap, now)
	case "claude":
		normalizeClaudeAuth(&status, auth, activeSnap, now)
	default:
		normalizeGenericAuth(&status, auth, now)
	}

	if status.PlanType == "" {
		switch prov {
		case "codex":
			status.PlanType = "pro"
		case "claude":
			status.PlanType = "max"
		default:
			status.PlanType = "standard"
		}
	}

	sortWindows(status.Windows)
	return []ProviderStatus{status}
}

func normalizeAntigravityAuthEntries(auth *coreauth.Auth, activeSnap *ActiveUsageSnapshot, now time.Time) []ProviderStatus {
	planType := ExtractAntigravityPlanTier(auth.Metadata)
	if activeSnap != nil && strings.TrimSpace(activeSnap.PlanType) != "" {
		if norm := NormalizeAntigravityTier(activeSnap.PlanType); norm != "" {
			planType = norm
		} else if planType == "" {
			planType = strings.ToLower(strings.TrimSpace(activeSnap.PlanType))
		}
	}

	inCooldown := auth.Disabled || auth.Unavailable || isAuthInCooldown(auth, now)
	var recoverUnix int64
	if !auth.Quota.NextRecoverAt.IsZero() {
		recoverUnix = auth.Quota.NextRecoverAt.Unix()
	}

	if activeSnap != nil && len(activeSnap.Groups) > 0 {
		updatedAt := activeSnap.FetchedAt.Unix()
		if updatedAt <= 0 {
			updatedAt = auth.UpdatedAt.Unix()
		}

		pools := make([]QuotaPool, 0, len(activeSnap.Groups))
		protoSeen := make(map[string]struct{}, 4)
		var mergedProtocols []string
		var primaryWindows []QuotaWindow

		isCachedSkeleton := activeSnap.FetchedAt.IsZero()
		for _, grp := range activeSnap.Groups {
			wins := applyTimeRecovery(cloneWindows(grp.Windows), now)
			if len(wins) == 0 && !isCachedSkeleton {
				continue
			}
			sortWindows(wins)
			if inCooldown && len(wins) > 0 {
				markPrimaryExhausted(wins, recoverUnix)
			}
			protocols := make([]string, len(grp.Protocols))
			copy(protocols, grp.Protocols)
			if len(protocols) == 0 {
				protocols = SupportedProtocolsForProvider("gemini")
			}
			for _, pr := range protocols {
				if _, ok := protoSeen[pr]; !ok {
					protoSeen[pr] = struct{}{}
					mergedProtocols = append(mergedProtocols, pr)
				}
			}
			pools = append(pools, QuotaPool{
				ID:                 grp.ProviderKey,
				Label:              grp.DisplayName,
				SupportedProtocols: protocols,
				Windows:            wins,
			})
			if grp.ProviderKey == "gemini" && len(primaryWindows) == 0 && len(wins) > 0 {
				primaryWindows = cloneWindows(wins)
			}
		}

		if len(pools) > 0 {
			if len(primaryWindows) == 0 && len(pools[0].Windows) > 0 {
				primaryWindows = cloneWindows(pools[0].Windows)
			}
			if len(mergedProtocols) == 0 {
				mergedProtocols = SupportedProtocolsForProvider("gemini")
			}
			telSrc := "active_poll"
			if isCachedSkeleton {
				telSrc = "cached_catalog"
			}
			return []ProviderStatus{{
				Provider:           "gemini",
				PlanType:           planType,
				SupportedProtocols: mergedProtocols,
				Windows:            primaryWindows,
				Pools:              pools,
				TelemetrySource:    telSrc,
				UpdatedAtUnix:      updatedAt,
				AccountCount:       1,
			}}
		}
	}

	w := QuotaWindow{
		ID:           WindowID5h,
		Label:        "5h 窗口",
		State:        WindowStateIdleUnstarted,
		RemainingPct: 100,
	}
	if inCooldown {
		w.State = WindowStateExhausted
		w.RemainingPct = 0
		w.ResetAtUnix = recoverUnix
	}
	return []ProviderStatus{{
		Provider:           "gemini",
		PlanType:           planType,
		SupportedProtocols: SupportedProtocolsForProvider("gemini"),
		Windows:            []QuotaWindow{w},
		TelemetrySource:    "credential_only",
		UpdatedAtUnix:      auth.UpdatedAt.Unix(),
		AccountCount:       1,
	}}
}

func normalizeCodexAuth(status *ProviderStatus, auth *coreauth.Auth, activeSnap *ActiveUsageSnapshot, now time.Time) {
	signals := auth.Quota.Signals
	observedAt := auth.Quota.ObservedAt

	if plan := lookupSignal(signals, "X-Codex-Plan-Type"); plan != "" {
		status.PlanType = strings.ToLower(plan)
	} else if activeSnap != nil && activeSnap.PlanType != "" {
		status.PlanType = strings.ToLower(activeSnap.PlanType)
	}

	limitReached := strings.EqualFold(lookupSignal(signals, "X-Codex-Limit-Reached"), "true") ||
		strings.EqualFold(lookupSignal(signals, "X-Codex-Allowed"), "false")

	passiveWindows := extractCodexPassiveWindows(signals, observedAt, limitReached, now)
	useActive := activeSnap != nil && len(activeSnap.Windows) > 0 &&
		(len(passiveWindows) == 0 || (!activeSnap.FetchedAt.IsZero() && activeSnap.FetchedAt.After(observedAt)))

	if useActive {
		status.Windows = applyTimeRecovery(cloneWindows(activeSnap.Windows), now)
		status.TelemetrySource = "active_poll"
		status.UpdatedAtUnix = activeSnap.FetchedAt.Unix()
	} else if len(passiveWindows) > 0 {
		status.Windows = passiveWindows
		status.TelemetrySource = "passive_cpa_signal"
		if !observedAt.IsZero() {
			status.UpdatedAtUnix = observedAt.Unix()
		}
	} else {
		// No telemetry yet: represent as idle_unstarted 100% unless CPA marked cooldown exceeded.
		w := QuotaWindow{
			ID:           WindowID5h,
			Label:        "5h 窗口",
			State:        WindowStateIdleUnstarted,
			RemainingPct: 100,
		}
		if isAuthInCooldown(auth, now) {
			w.State = WindowStateExhausted
			w.RemainingPct = 0
			w.ResetAtUnix = auth.Quota.NextRecoverAt.Unix()
		}
		status.Windows = []QuotaWindow{w}
	}

	if isAuthInCooldown(auth, now) {
		markPrimaryExhausted(status.Windows, auth.Quota.NextRecoverAt.Unix())
	}
}

func extractCodexPassiveWindows(signals map[string]string, observedAt time.Time, limitReached bool, now time.Time) []QuotaWindow {
	if len(signals) == 0 {
		return nil
	}
	byID := make(map[string]QuotaWindow, 2)

	type slotSpec struct {
		prefix        string
		fallbackID    string
		fallbackLabel string
	}
	slots := []slotSpec{
		{prefix: "X-Codex-Primary-", fallbackID: WindowID5h, fallbackLabel: "5h 窗口"},
		{prefix: "X-Codex-Secondary-", fallbackID: WindowID7d, fallbackLabel: "周限额"},
	}

	for _, slot := range slots {
		usedStr := lookupSignal(signals, slot.prefix+"Used-Percent")
		winMinStr := lookupSignal(signals, slot.prefix+"Window-Minutes")
		resetAtStr := lookupSignal(signals, slot.prefix+"Reset-At")
		resetAfterStr := lookupSignal(signals, slot.prefix+"Reset-After-Seconds")

		if usedStr == "" && winMinStr == "" && resetAtStr == "" && resetAfterStr == "" {
			continue
		}

		usedPct, hasUsed := parseFloat(usedStr)
		winMin, _ := strconv.Atoi(strings.TrimSpace(winMinStr))
		resetAt, _ := strconv.ParseInt(strings.TrimSpace(resetAtStr), 10, 64)
		resetAfter, _ := strconv.ParseInt(strings.TrimSpace(resetAfterStr), 10, 64)

		if resetAt <= 0 && resetAfter > 0 && !observedAt.IsZero() {
			resetAt = observedAt.Unix() + resetAfter
		}

		id, label := classifyCodexWindowByMinutes(winMin, slot.fallbackID, slot.fallbackLabel)
		w := buildWindowFromUsed(id, label, usedPct, hasUsed, resetAt, limitReached, now)
		byID[id] = w
	}

	if len(byID) == 0 {
		return nil
	}
	out := make([]QuotaWindow, 0, len(byID))
	for _, w := range byID {
		out = append(out, w)
	}
	return out
}

func classifyCodexWindowByMinutes(windowMinutes int, fallbackID, fallbackLabel string) (string, string) {
	switch {
	case windowMinutes > 0 && windowMinutes <= 360:
		return WindowID5h, "5h 窗口"
	case windowMinutes >= 1440:
		return WindowID7d, "周限额"
	default:
		return fallbackID, fallbackLabel
	}
}

func classifyCodexWindowBySeconds(limitWindowSeconds int, fallbackID, fallbackLabel string) (string, string) {
	switch {
	case limitWindowSeconds > 0 && limitWindowSeconds <= 21600:
		return WindowID5h, "5h 窗口"
	case limitWindowSeconds >= 86400:
		return WindowID7d, "周限额"
	default:
		return fallbackID, fallbackLabel
	}
}

func buildWindowFromUsed(id, label string, usedPct float64, hasUsed bool, resetAt int64, forceExhausted bool, now time.Time) QuotaWindow {
	// If the reset timestamp is already in the past, the window has rolled over to fresh 100% idle.
	if resetAt > 0 && now.Unix() >= resetAt {
		return QuotaWindow{
			ID:           id,
			Label:        label,
			State:        WindowStateIdleUnstarted,
			RemainingPct: 100,
			ResetAtUnix:  0,
		}
	}

	remaining := 100.0
	if hasUsed {
		remaining = clampPct(100.0 - usedPct)
	}
	state := WindowStateActive
	if forceExhausted || remaining <= 0 {
		state = WindowStateExhausted
		if forceExhausted && !hasUsed {
			remaining = 0
		}
	} else if (!hasUsed || usedPct == 0) && resetAt <= 0 {
		state = WindowStateIdleUnstarted
		remaining = 100
	}

	return QuotaWindow{
		ID:           id,
		Label:        label,
		State:        state,
		RemainingPct: roundOneDecimal(remaining),
		ResetAtUnix:  resetAt,
	}
}

func normalizeClaudeAuth(status *ProviderStatus, auth *coreauth.Auth, activeSnap *ActiveUsageSnapshot, now time.Time) {
	signals := auth.Quota.Signals
	observedAt := auth.Quota.ObservedAt

	hasActive := activeSnap != nil && len(activeSnap.Windows) > 0
	activeNewer := hasActive && !activeSnap.FetchedAt.IsZero() && (observedAt.IsZero() || activeSnap.FetchedAt.After(observedAt))

	// Start with active poll windows if available as baseline percentages.
	winMap := make(map[string]QuotaWindow, 2)
	if hasActive {
		for _, w := range applyTimeRecovery(cloneWindows(activeSnap.Windows), now) {
			winMap[w.ID] = w
		}
		status.TelemetrySource = "active_poll"
		if !activeSnap.FetchedAt.IsZero() {
			status.UpdatedAtUnix = activeSnap.FetchedAt.Unix()
		}
	}

	// Overlay passive Anthropic-Ratelimit-Unified-* signals only when not superseded by a newer active poll snapshot.
	if len(signals) > 0 && !activeNewer {
		unifiedStatus := strings.ToLower(lookupSignal(signals, "Anthropic-Ratelimit-Unified-Status"))
		unifiedReset, _ := strconv.ParseInt(lookupSignal(signals, "Anthropic-Ratelimit-Unified-Reset"), 10, 64)

		parseClaudePassiveSlot := func(slotKey, winID, label string) {
			st := strings.ToLower(lookupSignal(signals, "Anthropic-Ratelimit-Unified-"+slotKey+"-Status"))
			utilStr := lookupSignal(signals, "Anthropic-Ratelimit-Unified-"+slotKey+"-Utilization")
			resetStr := lookupSignal(signals, "Anthropic-Ratelimit-Unified-"+slotKey+"-Reset")
			resetAt, _ := strconv.ParseInt(resetStr, 10, 64)
			if resetAt <= 0 && unifiedReset > 0 && st == "rejected" {
				resetAt = unifiedReset
			}

			if st == "" && utilStr == "" && resetStr == "" {
				return
			}

			// In Anthropic response headers, utilization is a 0.0..1.0 ratio (e.g. 0.42 = 42% used).
			usedPct := 0.0
			hasUtil := false
			if u, ok := parseFloat(utilStr); ok {
				hasUtil = true
				if u <= 1.0 {
					usedPct = u * 100.0
				} else {
					usedPct = u
				}
			}

			// Preserve active poll remaining if passive header only reports "allowed" without utilization.
			existing, hasExisting := winMap[winID]
			if !hasUtil && st != "rejected" && hasExisting && activeSnap != nil && !activeSnap.FetchedAt.IsZero() {
				if resetAt > 0 {
					existing.ResetAtUnix = resetAt
				}
				winMap[winID] = existing
				return
			}

			rejected := st == "rejected"
			w := buildWindowFromUsed(winID, label, usedPct, hasUtil, resetAt, rejected, now)
			if rejected {
				w.State = WindowStateExhausted
				w.RemainingPct = 0
			}
			winMap[winID] = w
		}

		parseClaudePassiveSlot("5h", WindowID5h, "5h 窗口")
		parseClaudePassiveSlot("7d", WindowID7d, "周限额")

		if unifiedStatus == "rejected" {
			if w5, ok := winMap[WindowID5h]; ok {
				if w5.State != WindowStateExhausted {
					if w7, ok7 := winMap[WindowID7d]; !ok7 || w7.State != WindowStateExhausted {
						w5.State = WindowStateExhausted
						w5.RemainingPct = 0
						if unifiedReset > 0 {
							w5.ResetAtUnix = unifiedReset
						}
						winMap[WindowID5h] = w5
					}
				}
			} else {
				winMap[WindowID5h] = QuotaWindow{
					ID:           WindowID5h,
					Label:        "5h 窗口",
					State:        WindowStateExhausted,
					RemainingPct: 0,
					ResetAtUnix:  unifiedReset,
				}
			}
		}

		if len(winMap) > 0 {
			status.TelemetrySource = "passive_cpa_signal"
			if !observedAt.IsZero() {
				status.UpdatedAtUnix = observedAt.Unix()
			}
		}
	}

	if len(winMap) == 0 {
		w := QuotaWindow{
			ID:           WindowID5h,
			Label:        "5h 窗口",
			State:        WindowStateIdleUnstarted,
			RemainingPct: 100,
		}
		if isAuthInCooldown(auth, now) {
			w.State = WindowStateExhausted
			w.RemainingPct = 0
			w.ResetAtUnix = auth.Quota.NextRecoverAt.Unix()
		}
		winMap[WindowID5h] = w
	}

	out := make([]QuotaWindow, 0, len(winMap))
	for _, w := range winMap {
		out = append(out, w)
	}
	status.Windows = applyTimeRecovery(out, now)

	if isAuthInCooldown(auth, now) {
		markPrimaryExhausted(status.Windows, auth.Quota.NextRecoverAt.Unix())
	}
}

func normalizeGenericAuth(status *ProviderStatus, auth *coreauth.Auth, now time.Time) {
	w := QuotaWindow{
		ID:           WindowID5h,
		Label:        "可用状态",
		State:        WindowStateActive,
		RemainingPct: 100,
	}
	if auth.Disabled || auth.Unavailable || isAuthInCooldown(auth, now) {
		w.State = WindowStateExhausted
		w.RemainingPct = 0
		if !auth.Quota.NextRecoverAt.IsZero() {
			w.ResetAtUnix = auth.Quota.NextRecoverAt.Unix()
		}
	}
	status.Windows = []QuotaWindow{w}
}

// ParseCodexActiveUsage parses https://chatgpt.com/backend-api/wham/usage JSON.
func ParseCodexActiveUsage(body []byte, now time.Time) (*ActiveUsageSnapshot, error) {
	var raw struct {
		PlanType  string `json:"plan_type"`
		RateLimit struct {
			Allowed       *bool `json:"allowed"`
			LimitReached  bool  `json:"limit_reached"`
			PrimaryWindow *struct {
				UsedPercent        float64 `json:"used_percent"`
				LimitWindowSeconds int     `json:"limit_window_seconds"`
				ResetAfterSeconds  int64   `json:"reset_after_seconds"`
				ResetAt            int64   `json:"reset_at"`
			} `json:"primary_window"`
			SecondaryWindow *struct {
				UsedPercent        float64 `json:"used_percent"`
				LimitWindowSeconds int     `json:"limit_window_seconds"`
				ResetAfterSeconds  int64   `json:"reset_after_seconds"`
				ResetAt            int64   `json:"reset_at"`
			} `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	forceExhausted := raw.RateLimit.LimitReached || (raw.RateLimit.Allowed != nil && !*raw.RateLimit.Allowed)
	byID := make(map[string]QuotaWindow, 2)

	if pw := raw.RateLimit.PrimaryWindow; pw != nil {
		resetAt := pw.ResetAt
		if resetAt <= 0 && pw.ResetAfterSeconds > 0 {
			resetAt = now.Unix() + pw.ResetAfterSeconds
		}
		id, label := classifyCodexWindowBySeconds(pw.LimitWindowSeconds, WindowID5h, "5h 窗口")
		byID[id] = buildWindowFromUsed(id, label, pw.UsedPercent, true, resetAt, forceExhausted, now)
	}
	if sw := raw.RateLimit.SecondaryWindow; sw != nil {
		resetAt := sw.ResetAt
		if resetAt <= 0 && sw.ResetAfterSeconds > 0 {
			resetAt = now.Unix() + sw.ResetAfterSeconds
		}
		id, label := classifyCodexWindowBySeconds(sw.LimitWindowSeconds, WindowID7d, "周限额")
		byID[id] = buildWindowFromUsed(id, label, sw.UsedPercent, true, resetAt, false, now)
	}

	windows := make([]QuotaWindow, 0, len(byID))
	for _, w := range byID {
		windows = append(windows, w)
	}
	sortWindows(windows)
	return &ActiveUsageSnapshot{
		FetchedAt: now,
		PlanType:  strings.ToLower(strings.TrimSpace(raw.PlanType)),
		Windows:   windows,
	}, nil
}

// ParseClaudeActiveUsage parses https://api.anthropic.com/api/oauth/usage JSON
// where utilization is a 0..100 percentage and resets_at is an RFC3339 timestamp.
func ParseClaudeActiveUsage(body []byte, now time.Time) (*ActiveUsageSnapshot, error) {
	type bucket struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    string   `json:"resets_at"`
	}
	var raw struct {
		FiveHour *bucket `json:"five_hour"`
		SevenDay *bucket `json:"seven_day"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	parseBucket := func(b *bucket, id, label string) *QuotaWindow {
		if b == nil || b.Utilization == nil {
			return nil
		}
		var resetAt int64
		if ts := strings.TrimSpace(b.ResetsAt); ts != "" {
			if t, err := time.Parse(time.RFC3339, ts); err == nil {
				resetAt = t.Unix()
			}
		}
		w := buildWindowFromUsed(id, label, *b.Utilization, true, resetAt, false, now)
		return &w
	}

	var windows []QuotaWindow
	if w5 := parseBucket(raw.FiveHour, WindowID5h, "5h 窗口"); w5 != nil {
		windows = append(windows, *w5)
	}
	if w7 := parseBucket(raw.SevenDay, WindowID7d, "周限额"); w7 != nil {
		windows = append(windows, *w7)
	}
	sortWindows(windows)
	return &ActiveUsageSnapshot{
		FetchedAt: now,
		Windows:   windows,
	}, nil
}

// ParseAntigravityActiveUsage parses Cloud Code POST /v1internal:retrieveUserQuotaSummary
// JSON into normalized per-group quota windows (Gemini Models, Claude & GPT, Argon).
func ParseAntigravityActiveUsage(body []byte, fallbackPlanType string, now time.Time) (*ActiveUsageSnapshot, error) {
	if now.IsZero() {
		now = time.Now()
	}
	var top map[string]any
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, err
	}
	root := unwrapAntigravityQuotaRoot(top)

	rawGroups := extractAntigravityRawGroups(root)
	if len(rawGroups) == 0 {
		return &ActiveUsageSnapshot{
			FetchedAt: now,
			PlanType:  NormalizeAntigravityTier(fallbackPlanType),
		}, nil
	}

	byProvider := make(map[string]*AntigravityGroupQuota)
	order := make([]string, 0, len(rawGroups))

	for _, rg := range rawGroups {
		byWinID := make(map[string]QuotaWindow, 2)
		bucketFamily := ""
		for _, b := range rg.buckets {
			if bucketFamily == "" {
				if fam := extractAntigravityBucketFamily(b); fam != "" {
					bucketFamily = fam
				}
			}
			w, ok := parseAntigravityBucketWindow(b, now)
			if !ok {
				continue
			}
			byWinID[w.ID] = w
		}
		if len(byWinID) == 0 {
			continue
		}

		provKey, displayName, protocols := classifyAntigravityQuotaGroup(rg.displayName, bucketFamily)
		grp, exists := byProvider[provKey]
		if !exists {
			grp = &AntigravityGroupQuota{
				ProviderKey: provKey,
				DisplayName: displayName,
				Protocols:   protocols,
			}
			byProvider[provKey] = grp
			order = append(order, provKey)
		}

		merged := make(map[string]QuotaWindow, len(grp.Windows)+len(byWinID))
		for _, w := range grp.Windows {
			merged[w.ID] = w
		}
		for id, w := range byWinID {
			merged[id] = w
		}
		grp.Windows = grp.Windows[:0]
		for _, w := range merged {
			grp.Windows = append(grp.Windows, w)
		}
		sortWindows(grp.Windows)
	}

	groups := make([]AntigravityGroupQuota, 0, len(order))
	var primaryWindows []QuotaWindow
	for _, key := range order {
		grp := byProvider[key]
		if grp == nil || len(grp.Windows) == 0 {
			continue
		}
		groups = append(groups, *grp)
		if key == "gemini" && len(primaryWindows) == 0 {
			primaryWindows = cloneWindows(grp.Windows)
		}
	}
	if len(primaryWindows) == 0 && len(groups) > 0 {
		primaryWindows = cloneWindows(groups[0].Windows)
	}

	return &ActiveUsageSnapshot{
		FetchedAt: now,
		PlanType:  NormalizeAntigravityTier(fallbackPlanType),
		Windows:   primaryWindows,
		Groups:    groups,
	}, nil
}

type rawAntigravityGroup struct {
	displayName string
	buckets     []map[string]any
}

func unwrapAntigravityQuotaRoot(top map[string]any) map[string]any {
	if top == nil {
		return nil
	}
	for _, key := range []string{"response", "quotaSummary", "quota_summary"} {
		if nested, ok := top[key].(map[string]any); ok && nested != nil {
			if _, hasGroups := nested["groups"]; hasGroups {
				return nested
			}
			if _, hasBuckets := nested["buckets"]; hasBuckets {
				return nested
			}
			if qs, okQS := nested["quotaSummary"].(map[string]any); okQS && qs != nil {
				return qs
			}
			if qs, okQS := nested["quota_summary"].(map[string]any); okQS && qs != nil {
				return qs
			}
		}
	}
	return top
}

func extractAntigravityRawGroups(root map[string]any) []rawAntigravityGroup {
	if root == nil {
		return nil
	}
	if rawArr, ok := root["groups"].([]any); ok && len(rawArr) > 0 {
		out := make([]rawAntigravityGroup, 0, len(rawArr))
		for _, item := range rawArr {
			gm, ok := item.(map[string]any)
			if !ok || gm == nil {
				continue
			}
			g := rawAntigravityGroup{
				displayName: firstStringField(gm, "displayName", "display_name"),
			}
			if bArr, ok := gm["buckets"].([]any); ok {
				for _, bi := range bArr {
					if bm, ok := bi.(map[string]any); ok && bm != nil {
						g.buckets = append(g.buckets, bm)
					}
				}
			}
			if len(g.buckets) > 0 {
				out = append(out, g)
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	if rawBuckets, ok := root["buckets"].([]any); ok && len(rawBuckets) > 0 {
		byFamily := make(map[string]*rawAntigravityGroup)
		order := make([]string, 0, len(rawBuckets))
		for idx, bi := range rawBuckets {
			bm, ok := bi.(map[string]any)
			if !ok || bm == nil {
				continue
			}
			fam := extractAntigravityBucketFamily(bm)
			if fam == "" {
				fam = "group-" + strconv.Itoa(idx)
			}
			grp, exists := byFamily[fam]
			if !exists {
				dn := firstStringField(bm, "displayName", "display_name")
				if dn == "" {
					dn = fam
				}
				grp = &rawAntigravityGroup{displayName: dn}
				byFamily[fam] = grp
				order = append(order, fam)
			}
			grp.buckets = append(grp.buckets, bm)
		}
		out := make([]rawAntigravityGroup, 0, len(order))
		for _, fam := range order {
			out = append(out, *byFamily[fam])
		}
		return out
	}

	return nil
}

func firstStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func extractAntigravityBucketFamily(b map[string]any) string {
	bid := strings.ToLower(firstStringField(b, "bucketId", "bucket_id"))
	if bid == "" {
		return ""
	}
	for _, suffix := range []string{"-5h", "_5h", "-weekly", "_weekly", "-7d", "_7d"} {
		if strings.HasSuffix(bid, suffix) {
			return strings.TrimSuffix(bid, suffix)
		}
	}
	return bid
}

func parseAntigravityBucketWindow(b map[string]any, now time.Time) (QuotaWindow, bool) {
	if b == nil {
		return QuotaWindow{}, false
	}
	if disabled, ok := b["disabled"].(bool); ok && disabled {
		return QuotaWindow{}, false
	}

	frac, hasFrac := parseAntigravityRemainingFraction(b)
	if !hasFrac {
		return QuotaWindow{}, false
	}

	var resetAt int64
	if ts := firstStringField(b, "resetTime", "reset_time"); ts != "" {
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			resetAt = t.Unix()
		} else if t, err := time.Parse(time.RFC3339, ts); err == nil {
			resetAt = t.Unix()
		}
	}

	winID, label, okCadence := resolveAntigravityBucketCadence(b, resetAt, now)
	if !okCadence {
		return QuotaWindow{}, false
	}

	if resetAt > 0 && now.Unix() >= resetAt {
		return QuotaWindow{
			ID:           winID,
			Label:        label,
			State:        WindowStateIdleUnstarted,
			RemainingPct: 100,
			ResetAtUnix:  0,
		}, true
	}

	pct := roundOneDecimal(clampPct(frac * 100.0))
	state := WindowStateActive
	if pct <= 0 {
		state = WindowStateExhausted
		pct = 0
	} else if pct >= 100 && resetAt <= 0 {
		state = WindowStateIdleUnstarted
		pct = 100
	}

	return QuotaWindow{
		ID:           winID,
		Label:        label,
		State:        state,
		RemainingPct: pct,
		ResetAtUnix:  resetAt,
	}, true
}

func parseAntigravityRemainingFraction(b map[string]any) (float64, bool) {
	// Flat canonical keys take precedence (including explicit null -> unentitled).
	for _, key := range []string{"remainingFraction", "remaining_fraction"} {
		if val, exists := b[key]; exists {
			return parseStrictFractionValue(val)
		}
	}
	if nested, ok := b["remaining"].(map[string]any); ok && nested != nil {
		for _, key := range []string{"remainingFraction", "remaining_fraction"} {
			if val, exists := nested[key]; exists {
				return parseStrictFractionValue(val)
			}
		}
	}
	return 0, false
}

func parseStrictFractionValue(raw any) (float64, bool) {
	if raw == nil {
		return 0, false
	}
	var v float64
	switch t := raw.(type) {
	case float64:
		v = t
	case int:
		v = float64(t)
	case int64:
		v = float64(t)
	case string:
		trimmed := strings.TrimSpace(t)
		if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "0x") {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return 0, false
		}
		v = parsed
	default:
		return 0, false
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
		return 0, false
	}
	return v, true
}

func resolveAntigravityBucketCadence(b map[string]any, resetAt int64, now time.Time) (string, string, bool) {
	if rawWin, exists := b["window"]; exists {
		winStr, _ := rawWin.(string)
		switch strings.ToLower(strings.TrimSpace(winStr)) {
		case "5h":
			return WindowID5h, "5h 窗口", true
		case "weekly", "7d":
			return WindowID7d, "周限额", true
		default:
			return "", "", false
		}
	}

	bid := strings.ToLower(firstStringField(b, "bucketId", "bucket_id"))
	switch {
	case strings.HasSuffix(bid, "-5h") || strings.HasSuffix(bid, "_5h"):
		return WindowID5h, "5h 窗口", true
	case strings.HasSuffix(bid, "-weekly") || strings.HasSuffix(bid, "_weekly") || strings.HasSuffix(bid, "-7d") || strings.HasSuffix(bid, "_7d"):
		return WindowID7d, "周限额", true
	}

	labelHint := strings.ToLower(firstStringField(b, "refreshWindowLabel", "refresh_window_label", "displayName", "display_name"))
	switch {
	case strings.Contains(labelHint, "5h") || strings.Contains(labelHint, "5 hour") || strings.Contains(labelHint, "5-hour") || strings.Contains(labelHint, "5 小时"):
		return WindowID5h, "5h 窗口", true
	case strings.Contains(labelHint, "week") || strings.Contains(labelHint, "7d") || strings.Contains(labelHint, "每周") || strings.Contains(labelHint, "周限额"):
		return WindowID7d, "周限额", true
	}

	if resetAt > now.Unix() {
		delta := resetAt - now.Unix()
		if delta <= 6*3600 {
			return WindowID5h, "5h 窗口", true
		}
		if delta >= 24*3600 {
			return WindowID7d, "周限额", true
		}
	}
	return "", "", false
}

func classifyAntigravityQuotaGroup(displayName, bucketFamily string) (poolID, label string, protocols []string) {
	combined := strings.ToLower(strings.TrimSpace(displayName + " " + bucketFamily))
	switch {
	case strings.Contains(combined, "argon"):
		return "gemini_argon", "Gemini Argon", []string{ProtocolGemini, ProtocolOpenAIChat}
	case strings.Contains(combined, "claude") ||
		strings.Contains(combined, "gpt") ||
		strings.Contains(combined, "codex") ||
		strings.Contains(combined, "3p") ||
		strings.Contains(combined, "third") ||
		strings.Contains(combined, "perplexity"):
		return "claude_gpt", "Claude 与 GPT", []string{ProtocolClaudeMessages, ProtocolOpenAIChat, ProtocolResponses}
	default:
		return "gemini", "Gemini", []string{ProtocolGemini, ProtocolOpenAIChat}
	}
}

// AggregateProviders groups active credentials by canonical provider name, picking the
// healthiest account snapshot for each provider while recording total account count.
func AggregateProviders(auths []*coreauth.Auth, activeCache map[string]*ActiveUsageSnapshot, now time.Time) []ProviderStatus {
	return AggregateProvidersWithModels(auths, activeCache, nil, now)
}

// AggregateProvidersWithModels aggregates credentials and enriches each provider and
// Antigravity sub-pool with its exact in-memory model IDs from CPA's GlobalModelRegistry.
func AggregateProvidersWithModels(
	auths []*coreauth.Auth,
	activeCache map[string]*ActiveUsageSnapshot,
	modelLookup func(clientID string) []string,
	now time.Time,
) []ProviderStatus {
	if len(auths) == 0 {
		return []ProviderStatus{}
	}
	if now.IsZero() {
		now = time.Now()
	}

	grouped := make(map[string][]ProviderStatus)
	providerAuth := make(map[string][]string)
	poolAuth := make(map[string]map[string][]string)
	providerModels := make(map[string]map[string]struct{})
	poolModels := make(map[string]map[string]map[string]struct{}) // provider -> poolID -> model set

	addModel := func(dst map[string]struct{}, id string) {
		if t := strings.TrimSpace(id); t != "" && !isNonCodingModel(t, nil) {
			dst[t] = struct{}{}
		}
	}
	appendOrdered := func(dst []string, id string) []string {
		t := strings.TrimSpace(id)
		if t == "" || isNonCodingModel(t, nil) {
			return dst
		}
		for _, ex := range dst {
			if strings.EqualFold(ex, t) {
				return dst
			}
		}
		return append(dst, t)
	}

	for _, a := range auths {
		if a == nil || a.Disabled {
			continue
		}
		var snap *ActiveUsageSnapshot
		if activeCache != nil {
			snap = activeCache[a.ID]
		}
		var recModels, clientModels []string
		if snap != nil && len(snap.RecommendedModels) > 0 {
			recModels = snap.RecommendedModels
		} else if modelLookup != nil && strings.TrimSpace(a.ID) != "" {
			clientModels = modelLookup(a.ID)
		}
		for _, st := range NormalizeAuthEntries(a, snap, now) {
			if st.Provider == "" {
				continue
			}
			if len(recModels) > 0 {
				for _, m := range recModels {
					providerAuth[st.Provider] = appendOrdered(providerAuth[st.Provider], m)
					if pid := classifyAntigravityModelPool(m, st.Pools); pid != "" {
						if poolAuth[st.Provider] == nil {
							poolAuth[st.Provider] = make(map[string][]string, len(st.Pools))
						}
						poolAuth[st.Provider][pid] = appendOrdered(poolAuth[st.Provider][pid], m)
					}
				}
			} else if len(clientModels) > 0 {
				if providerModels[st.Provider] == nil {
					providerModels[st.Provider] = make(map[string]struct{}, len(clientModels))
				}
				for _, m := range clientModels {
					addModel(providerModels[st.Provider], m)
					if pid := classifyAntigravityModelPool(m, st.Pools); pid != "" {
						if poolModels[st.Provider] == nil {
							poolModels[st.Provider] = make(map[string]map[string]struct{}, len(st.Pools))
						}
						if poolModels[st.Provider][pid] == nil {
							poolModels[st.Provider][pid] = make(map[string]struct{})
						}
						addModel(poolModels[st.Provider][pid], m)
					}
				}
			}
			grouped[st.Provider] = append(grouped[st.Provider], st)
		}
	}

	out := make([]ProviderStatus, 0, len(grouped))
	for prov, items := range grouped {
		sort.Slice(items, func(i, j int) bool {
			return providerHealthScore(items[i]) > providerHealthScore(items[j])
		})
		best := items[0]
		best.AccountCount = len(items)
		hasAuthModels := len(providerAuth[prov]) > 0
		if hasAuthModels {
			best.AvailableModels = providerAuth[prov]
		} else if set := providerModels[prov]; len(set) > 0 {
			best.AvailableModels = sortCodingModels(set)
		}
		if len(best.Pools) > 0 {
			poolsCopy := make([]QuotaPool, len(best.Pools))
			copy(poolsCopy, best.Pools)
			for i := range poolsCopy {
				if hasAuthModels {
					poolsCopy[i].AvailableModels = poolAuth[prov][poolsCopy[i].ID]
				} else if mset := poolModels[prov][poolsCopy[i].ID]; len(mset) > 0 {
					poolsCopy[i].AvailableModels = sortCodingModels(mset)
				}
			}
			best.Pools = poolsCopy
		}
		out = append(out, best)
	}

	providerOrder := map[string]int{
		"codex":   0,
		"claude":  1,
		"gemini":  2,
		"copilot": 3,
	}
	sort.Slice(out, func(i, j int) bool {
		oi, oki := providerOrder[out[i].Provider]
		oj, okj := providerOrder[out[j].Provider]
		if oki && okj && oi != oj {
			return oi < oj
		}
		if oki != okj {
			return oki
		}
		return out[i].Provider < out[j].Provider
	})
	return out
}

// ClassifyAntigravityModelPool maps a model ID to its canonical Antigravity quota pool
// ("gemini_argon", "claude_gpt", or "gemini"), returning "" when the model family is unrecognized.
func ClassifyAntigravityModelPool(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return ""
	}
	switch {
	case strings.Contains(lower, "argon"):
		return "gemini_argon"
	case strings.Contains(lower, "claude") ||
		strings.Contains(lower, "gpt") ||
		strings.Contains(lower, "codex") ||
		strings.HasPrefix(lower, "o1") ||
		strings.HasPrefix(lower, "o3") ||
		strings.HasPrefix(lower, "o4") ||
		strings.HasPrefix(lower, "anthropic/") ||
		strings.HasPrefix(lower, "openai/") ||
		strings.Contains(lower, "3p") ||
		strings.Contains(lower, "third") ||
		strings.Contains(lower, "perplexity"):
		return "claude_gpt"
	case strings.Contains(lower, "gemini") || strings.HasPrefix(lower, "google/"):
		return "gemini"
	default:
		return ""
	}
}

func classifyAntigravityModelPool(modelID string, pools []QuotaPool) string {
	if strings.TrimSpace(modelID) == "" || len(pools) == 0 {
		return ""
	}
	hasPool := func(id string) bool {
		for _, p := range pools {
			if p.ID == id {
				return true
			}
		}
		return false
	}
	if poolID := ClassifyAntigravityModelPool(modelID); poolID != "" && hasPool(poolID) {
		return poolID
	}
	if hasPool("gemini") {
		return "gemini"
	}
	return pools[0].ID
}

// isNonCodingModel returns true for image/audio/video/embedding/realtime/moderation models
// that should not clutter a coding workbench's model picker.
func isNonCodingModel(modelID string, outputModalities []string) bool {
	if len(outputModalities) > 0 {
		hasText := false
		for _, mod := range outputModalities {
			if strings.EqualFold(strings.TrimSpace(mod), "text") {
				hasText = true
				break
			}
		}
		if !hasText {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if lower == "" {
		return true
	}
	for _, token := range []string{
		"-image", "_image", "imagen", "veo-", "veo_", "sora", "dall-e",
		"tts", "whisper", "transcribe", "embedding", "embed-", "moderation",
		"realtime", "-live", "_live", "-audio", "_audio", "music", "lyria",
		"chirp", "genie", "robotics", "deep-research",
		"nano-banana", "orchestrator",
		// Internal Codex Guardian automatic permission-review models (never user-selectable).
		"auto-review", "auto_review", "codex-review", "guardian",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// FilterCodingModelsPreserveOrder strips non-coding models and duplicates while preserving
// the authoritative upstream picker order (e.g. Antigravity agentModelSorts / Codex priority).
func FilterCodingModelsPreserveOrder(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]string, 0, len(models))
	for _, m := range models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" || isNonCodingModel(trimmed, nil) {
			continue
		}
		low := strings.ToLower(trimmed)
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func sortCodingModels(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		vaMajor, vaMinor := extractModelVersion(a)
		vbMajor, vbMinor := extractModelVersion(b)
		if vaMajor != vbMajor {
			return vaMajor > vbMajor
		}
		if vaMinor != vbMinor {
			return vaMinor > vbMinor
		}
		ta, tb := modelCodingTierScore(a), modelCodingTierScore(b)
		if ta != tb {
			return ta > tb
		}
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	return out
}

func extractModelVersion(id string) (major, minor int) {
	lower := strings.ToLower(id)
	for i := 0; i < len(lower); i++ {
		if lower[i] < '0' || lower[i] > '9' {
			continue
		}
		// Skip date stamps like 20250514 (4+ digits).
		j := i
		for j < len(lower) && lower[j] >= '0' && lower[j] <= '9' {
			j++
		}
		if j-i >= 4 {
			i = j
			continue
		}
		maj, _ := strconv.Atoi(lower[i:j])
		min := 0
		if j+1 < len(lower) && (lower[j] == '.' || lower[j] == '-') && lower[j+1] >= '0' && lower[j+1] <= '9' {
			k := j + 1
			for k < len(lower) && lower[k] >= '0' && lower[k] <= '9' {
				k++
			}
			if k-(j+1) <= 2 {
				min, _ = strconv.Atoi(lower[j+1 : k])
				j = k
			}
		}
		if maj > major || (maj == major && min > minor) {
			major, minor = maj, min
		}
		i = j
	}
	return major, minor
}

func modelCodingTierScore(id string) int {
	lower := strings.ToLower(id)
	score := 30
	switch {
	case strings.Contains(lower, "opus") || strings.Contains(lower, "ultra"):
		score = 60
	case strings.Contains(lower, "neon"):
		score = 55
	case strings.Contains(lower, "pro") || strings.Contains(lower, "codex"):
		score = 50
	case strings.Contains(lower, "sonnet") || strings.Contains(lower, "carbon"):
		score = 45
	case strings.Contains(lower, "flash") || strings.Contains(lower, "hydrogen"):
		score = 30
	case strings.Contains(lower, "haiku") || strings.Contains(lower, "mini"):
		score = 20
	}
	if strings.Contains(lower, "xhigh") {
		score += 4
	} else if strings.Contains(lower, "high") {
		score += 2
	}
	if strings.Contains(lower, "lite") || strings.Contains(lower, "nano") {
		score -= 10
	}
	if strings.Contains(lower, "thinking") {
		score -= 5
	}
	return score
}

func providerHealthScore(p ProviderStatus) float64 {
	if w, ok := FindShortWindow(&p); ok {
		if w.State == WindowStateExhausted {
			return -1
		}
		return w.RemainingPct
	}
	return 50
}

func lookupSignal(signals map[string]string, key string) string {
	if len(signals) == 0 {
		return ""
	}
	if v, ok := signals[key]; ok {
		return strings.TrimSpace(v)
	}
	for k, v := range signals {
		if strings.EqualFold(k, key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func parseFloat(raw string) (float64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func roundOneDecimal(v float64) float64 {
	return math.Round(v*10) / 10
}

func isAuthInCooldown(auth *coreauth.Auth, now time.Time) bool {
	if auth == nil {
		return false
	}
	if auth.Quota.Exceeded && (auth.Quota.NextRecoverAt.IsZero() || auth.Quota.NextRecoverAt.After(now)) {
		return true
	}
	return false
}

func markPrimaryExhausted(windows []QuotaWindow, recoverUnix int64) {
	if len(windows) == 0 {
		return
	}
	for i := range windows {
		if windows[i].ID == WindowID5h {
			windows[i].State = WindowStateExhausted
			windows[i].RemainingPct = 0
			if recoverUnix > 0 {
				windows[i].ResetAtUnix = recoverUnix
			}
			return
		}
	}
	windows[0].State = WindowStateExhausted
	windows[0].RemainingPct = 0
	if recoverUnix > 0 {
		windows[0].ResetAtUnix = recoverUnix
	}
}

func applyTimeRecovery(windows []QuotaWindow, now time.Time) []QuotaWindow {
	for i := range windows {
		if windows[i].ResetAtUnix > 0 && now.Unix() >= windows[i].ResetAtUnix {
			windows[i].State = WindowStateIdleUnstarted
			windows[i].RemainingPct = 100
			windows[i].ResetAtUnix = 0
		}
	}
	return windows
}

func cloneWindows(in []QuotaWindow) []QuotaWindow {
	out := make([]QuotaWindow, len(in))
	copy(out, in)
	return out
}

func sortWindows(windows []QuotaWindow) {
	order := map[string]int{WindowID5h: 0, WindowID7d: 1}
	sort.Slice(windows, func(i, j int) bool {
		oi, oki := order[windows[i].ID]
		oj, okj := order[windows[j].ID]
		if oki && okj && oi != oj {
			return oi < oj
		}
		if oki != okj {
			return oki
		}
		return windows[i].ID < windows[j].ID
	})
}
