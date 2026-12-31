package quota

import (
	"net/http"
	"time"

	"embermesh/internal/config"
)

// FindShortWindow returns the primary short window (5h) or first window if present.
func FindShortWindow(prov *ProviderStatus) (*QuotaWindow, bool) {
	if prov == nil || len(prov.Windows) == 0 {
		return nil, false
	}
	for i := range prov.Windows {
		if prov.Windows[i].ID == WindowID5h {
			return &prov.Windows[i], true
		}
	}
	return &prov.Windows[0], true
}

// FindWeeklyWindow returns the weekly (7d) window if present.
func FindWeeklyWindow(prov *ProviderStatus) (*QuotaWindow, bool) {
	if prov == nil || len(prov.Windows) == 0 {
		return nil, false
	}
	for i := range prov.Windows {
		if prov.Windows[i].ID == WindowID7d {
			return &prov.Windows[i], true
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

// EvaluateLendingGuard deterministically enforces host sovereign lending policy:
// locked mode, concurrency cap, primary/secondary reserve floors, and expiring-only window.
func EvaluateLendingGuard(policy config.Config, activeStreams int, prov *ProviderStatus, now time.Time) (allowed bool, rejectReason string, statusCode int) {
	if now.IsZero() {
		now = time.Now()
	}

	if policy.LendingMode == config.LendingModeLocked {
		return false, RejectLendingLocked, http.StatusServiceUnavailable
	}

	maxStreams := policy.MaxConcurrentStreams
	if maxStreams <= 0 {
		maxStreams = config.DefaultMaxConcurrentStreams
	}
	if activeStreams >= maxStreams {
		return false, RejectMaxConcurrencyExceeded, http.StatusServiceUnavailable
	}

	if prov == nil {
		return false, RejectProviderUnavailable, http.StatusServiceUnavailable
	}

	for _, w := range prov.Windows {
		if w.State == WindowStateExhausted {
			return false, RejectUpstreamRateLimited, http.StatusTooManyRequests
		}
	}

	if shortWin, ok := FindShortWindow(prov); ok {
		if shortWin.RemainingPct <= policy.ReservePrimaryPct {
			return false, RejectReserveThresholdReached, http.StatusServiceUnavailable
		}
	}
	if weeklyWin, ok := FindWeeklyWindow(prov); ok {
		if weeklyWin.RemainingPct <= policy.ReserveSecondaryPct {
			return false, RejectReserveThresholdReached, http.StatusServiceUnavailable
		}
	}

	if policy.LendingMode == config.LendingModeExpiringOnly {
		shortWin, ok := FindShortWindow(prov)
		expiringWindowSec := int64(policy.ExpiringOnlyMinutes) * 60
		if expiringWindowSec <= 0 {
			expiringWindowSec = int64(config.DefaultExpiringOnlyMinutes) * 60
		}
		if !ok || shortWin.State != WindowStateActive || shortWin.ResetAtUnix <= now.Unix() {
			return false, RejectNotInExpiringWindow, http.StatusServiceUnavailable
		}
		if shortWin.ResetAtUnix-now.Unix() > expiringWindowSec {
			return false, RejectNotInExpiringWindow, http.StatusServiceUnavailable
		}
	}

	return true, "", http.StatusOK
}
