package quota

import (
	"net/http"
	"testing"
	"time"

	"embermesh/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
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
				"X-Codex-Plan-Type":               "pro",
				"X-Codex-Primary-Used-Percent":    "16.5",
				"X-Codex-Primary-Window-Minutes":  "10080",
				"X-Codex-Primary-Reset-At":        "1766880000",
				"X-Codex-Secondary-Used-Percent":  "18.0",
				"X-Codex-Secondary-Window-Minutes": "300",
				"X-Codex-Secondary-Reset-At":      "1766566800",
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
}
