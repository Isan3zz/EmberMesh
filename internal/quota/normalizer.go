package quota

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// ActiveUsageSnapshot caches results fetched via Track 2 active usage polling.
type ActiveUsageSnapshot struct {
	FetchedAt time.Time
	PlanType  string
	Windows   []QuotaWindow
}

// CanonicalProvider maps raw CPA provider identifiers to EmberMesh display/routing provider names.
func CanonicalProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "codex", "openai":
		return "codex"
	case "claude", "anthropic":
		return "claude"
	case "antigravity", "gemini", "gemini-cli":
		return "gemini"
	case "copilot", "github-copilot":
		return "copilot"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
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
// into a normalized ProviderStatus using dynamic window duration classification.
func NormalizeAuth(auth *coreauth.Auth, activeSnap *ActiveUsageSnapshot, now time.Time) ProviderStatus {
	if auth == nil {
		return ProviderStatus{}
	}
	if now.IsZero() {
		now = time.Now()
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
	return status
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
		prefix          string
		fallbackID      string
		fallbackLabel   string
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

	// Start with active poll windows if available as baseline percentages.
	winMap := make(map[string]QuotaWindow, 2)
	if activeSnap != nil && len(activeSnap.Windows) > 0 {
		for _, w := range applyTimeRecovery(cloneWindows(activeSnap.Windows), now) {
			winMap[w.ID] = w
		}
		status.TelemetrySource = "active_poll"
		if !activeSnap.FetchedAt.IsZero() {
			status.UpdatedAtUnix = activeSnap.FetchedAt.Unix()
		}
	}

	// Overlay passive Anthropic-Ratelimit-Unified-* signals (authoritative for instant fuse).
	if len(signals) > 0 {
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

// AggregateProviders groups active credentials by canonical provider name, picking the
// healthiest account snapshot for each provider while recording total account count.
func AggregateProviders(auths []*coreauth.Auth, activeCache map[string]*ActiveUsageSnapshot, now time.Time) []ProviderStatus {
	if len(auths) == 0 {
		return []ProviderStatus{}
	}
	if now.IsZero() {
		now = time.Now()
	}

	grouped := make(map[string][]ProviderStatus)
	for _, a := range auths {
		if a == nil || a.Disabled {
			continue
		}
		var snap *ActiveUsageSnapshot
		if activeCache != nil {
			snap = activeCache[a.ID]
		}
		st := NormalizeAuth(a, snap, now)
		if st.Provider == "" {
			continue
		}
		grouped[st.Provider] = append(grouped[st.Provider], st)
	}

	out := make([]ProviderStatus, 0, len(grouped))
	for _, items := range grouped {
		sort.Slice(items, func(i, j int) bool {
			return providerHealthScore(items[i]) > providerHealthScore(items[j])
		})
		best := items[0]
		best.AccountCount = len(items)
		out = append(out, best)
	}

	providerOrder := map[string]int{"codex": 0, "claude": 1, "gemini": 2, "copilot": 3}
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
