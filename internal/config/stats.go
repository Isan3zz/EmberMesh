package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"embermesh/internal/fssec"
)

// StatsFilename is the standalone file in the EmberMesh config directory used to persist
// high-churn local contribution counters independently of config.json.
const StatsFilename = "stats.json"

// LocalContributionStats tracks strictly zero-payload local counters (never prompts/code).
type LocalContributionStats struct {
	StatsDate               string `json:"stats_date,omitempty"`
	TodayServedCount        int64  `json:"today_served_count"`
	TotalServedCount        int64  `json:"total_served_count"`
	TotalFailoverSavedCount int64  `json:"total_failover_saved_count"`
	TotalServedDurationMs   int64  `json:"total_served_duration_ms"`
}

// IsZero reports whether all counter and date fields are unset/zero.
func (s LocalContributionStats) IsZero() bool {
	return strings.TrimSpace(s.StatsDate) == "" &&
		s.TodayServedCount == 0 &&
		s.TotalServedCount == 0 &&
		s.TotalFailoverSavedCount == 0 &&
		s.TotalServedDurationMs == 0
}

// RolloverIfNeeded resets TodayServedCount when the calendar date changes.
func (s *LocalContributionStats) RolloverIfNeeded(now time.Time) {
	if s == nil {
		return
	}
	today := now.Format("2006-01-02")
	if s.StatsDate != today {
		s.StatsDate = today
		s.TodayServedCount = 0
	}
}

// RecordServed increments served request counters and elapsed duration.
func (s *LocalContributionStats) RecordServed(durationMs int64, now time.Time) {
	if s == nil {
		return
	}
	s.RolloverIfNeeded(now)
	s.TodayServedCount++
	s.TotalServedCount++
	if durationMs > 0 {
		s.TotalServedDurationMs += durationMs
	}
}

// RecordFailover increments the failover-saved counter.
func (s *LocalContributionStats) RecordFailover(now time.Time) {
	if s == nil {
		return
	}
	s.RolloverIfNeeded(now)
	s.TotalFailoverSavedCount++
}

// RolloverStatsIfNeeded is an alias for RolloverIfNeeded matching legacy Config method naming.
func (s *LocalContributionStats) RolloverStatsIfNeeded(now time.Time) {
	s.RolloverIfNeeded(now)
}

// RecordServedRequest is an alias for RecordServed matching legacy Config method naming.
func (s *LocalContributionStats) RecordServedRequest(durationMs int64, now time.Time) {
	s.RecordServed(durationMs, now)
}

// RecordFailoverSaved is an alias for RecordFailover matching legacy Config method naming.
func (s *LocalContributionStats) RecordFailoverSaved(now time.Time) {
	s.RecordFailover(now)
}

// LoadStats reads LocalContributionStats from path.
// If the file does not exist, it returns (zero, false, nil).
// If the file contains corrupt JSON, it backs up the raw bytes to "<path>.corrupt.bak".
func LoadStats(path string) (LocalContributionStats, bool, error) {
	var stats LocalContributionStats
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LocalContributionStats{}, false, nil
		}
		return LocalContributionStats{}, false, err
	}
	if err := json.Unmarshal(data, &stats); err != nil {
		if len(data) > 0 {
			bakPath := path + ".corrupt.bak"
			if os.WriteFile(bakPath, data, 0o600) == nil {
				_ = fssec.RestrictFileToCurrentUser(bakPath)
			}
		}
		return LocalContributionStats{}, true, err
	}
	stats.StatsDate = strings.TrimSpace(stats.StatsDate)
	return stats, true, nil
}

// SaveStats atomically writes LocalContributionStats to path with current-user permissions.
func SaveStats(path string, stats LocalContributionStats) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("stats path is empty")
	}
	stats.StatsDate = strings.TrimSpace(stats.StatsDate)
	data, err := json.MarshalIndent(stats, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, "stats-*.tmp", data)
}

// LoadOrMigrateStats loads <configDir>/stats.json if present; otherwise, if legacyStats is non-zero,
// persists legacyStats to stats.json and returns migrated=true so callers can clear legacy config.json data.
func LoadOrMigrateStats(configDir string, legacyStats LocalContributionStats) (stats LocalContributionStats, migrated bool, err error) {
	if strings.TrimSpace(configDir) == "" {
		return LocalContributionStats{}, false, errors.New("config directory is empty")
	}
	statsPath := filepath.Join(configDir, StatsFilename)
	loaded, exists, err := LoadStats(statsPath)
	if err != nil {
		return LocalContributionStats{}, false, err
	}
	if exists {
		return loaded, false, nil
	}
	if !legacyStats.IsZero() {
		if err := SaveStats(statsPath, legacyStats); err != nil {
			return legacyStats, false, err
		}
		return legacyStats, true, nil
	}
	return LocalContributionStats{}, false, nil
}
