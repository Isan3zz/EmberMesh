package app

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/gateway"
	"embermesh/internal/quota"
)

const (
	statsFlushDebounce       = 10 * time.Second
	maxRecentOutboundRecords = 15
)

// initStats loads <configDir>/stats.json or performs a one-time migration from legacy
// config.json local_stats. It always clears cfg.LocalStats so config.json stops carrying counters.
func initStats(cfg *config.Config, configDir, configPath string) (config.LocalContributionStats, string) {
	if configDir == "" {
		loaded := cfg.LocalStats
		cfg.LocalStats = config.LocalContributionStats{}
		return loaded, ""
	}
	statsPath := filepath.Join(configDir, config.StatsFilename)
	loaded, migrated, err := config.LoadOrMigrateStats(configDir, cfg.LocalStats)
	if err != nil {
		log.Printf("embermesh: load/migrate stats.json warning: %v", err)
		if !cfg.LocalStats.IsZero() {
			loaded = cfg.LocalStats
		}
	}
	cfg.LocalStats = config.LocalContributionStats{}
	if migrated && configPath != "" {
		if _, errStat := os.Stat(configPath); errStat == nil {
			if errSave := config.Save(configPath, cfg.Clone()); errSave != nil {
				log.Printf("embermesh: persist cleaned config.json after stats migration warning: %v", errSave)
			}
		}
	}
	return loaded, statsPath
}

type outboundInFlightEntry struct {
	nodeID    string
	nodeName  string
	isSelf    bool
	isPartner bool
	provider  string
	model     string
}

func (s *AppService) trackOutboundRequest(cand gateway.RouteCandidate, meta gateway.RequestMeta, wasFailover bool) func(statusCode int, servedProvider string, remainingPct float64) {
	startedAt := time.Now()
	prov := cand.TargetProvider
	if prov == "" {
		prov = meta.PreferredProvider
	}

	s.mu.Lock()
	s.outboundSeq++
	id := s.outboundSeq
	s.outboundInFlight[id] = outboundInFlightEntry{
		nodeID:    cand.NodeID,
		nodeName:  cand.Hostname,
		isSelf:    cand.IsSelf,
		isPartner: cand.IsPartner,
		provider:  prov,
		model:     meta.Model,
	}
	s.mu.Unlock()

	if !wasFailover && strings.TrimSpace(meta.SessionID) != "" {
		s.eventBus.Publish("outbound_start", quota.OutboundStartEvent{
			SessionID: meta.SessionID,
			Source:    meta.Source,
		})
	}

	snap := s.buildSnapshot()
	s.emit("mesh:outbound_updated", snap.Outbound)
	s.publishSnapshot(snap)

	var once sync.Once
	return func(statusCode int, servedProvider string, remainingPct float64) {
		once.Do(func() {
			var completedRec *quota.OutboundRecord
			s.mu.Lock()
			delete(s.outboundInFlight, id)
			if statusCode > 0 {
				finalProv := servedProvider
				if finalProv == "" {
					finalProv = prov
				}
				if cand.IsSelf {
					s.sessionSelfCount++
				} else {
					s.sessionRemoteCount++
				}
				rec := quota.OutboundRecord{
					ID:            fmt.Sprintf("req-%d", id),
					SessionID:     meta.SessionID,
					Source:        meta.Source,
					TimestampUnix: time.Now().Unix(),
					NodeID:        cand.NodeID,
					NodeName:      cand.Hostname,
					IsSelf:        cand.IsSelf,
					IsPartner:     cand.IsPartner,
					Provider:      finalProv,
					Model:         meta.Model,
					Protocol:      meta.Protocol,
					StatusCode:    statusCode,
					DurationMs:    time.Since(startedAt).Milliseconds(),
					WasFailover:   wasFailover,
				}
				if remainingPct >= 0 {
					rec.RemainingPct = remainingPct
					rec.HasRemainingPct = true
				}
				completedRec = &rec
				// Prepend newest record and cap ring buffer at maxRecentOutboundRecords.
				s.outboundRecords = append([]quota.OutboundRecord{rec}, s.outboundRecords...)
				if len(s.outboundRecords) > maxRecentOutboundRecords {
					s.outboundRecords = s.outboundRecords[:maxRecentOutboundRecords]
				}
			}
			s.mu.Unlock()

			if completedRec != nil {
				s.eventBus.Publish("outbound_done", *completedRec)
			}
			after := s.buildSnapshot()
			s.emit("mesh:outbound_updated", after.Outbound)
			s.publishSnapshot(after)
		})
	}
}

func (s *AppService) scheduleStatsFlushLocked() {
	s.statsDirty = true
	if s.closed {
		return
	}
	if s.statsFlushTimer != nil {
		return
	}
	s.statsFlushTimer = time.AfterFunc(statsFlushDebounce, func() {
		s.flushDirtyStats()
	})
}

func (s *AppService) flushDirtyStats() {
	s.statsSaveMu.Lock()
	defer s.statsSaveMu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.statsFlushTimer = nil
	if !s.statsDirty || s.statsPath == "" {
		s.mu.Unlock()
		return
	}
	statsCopy := s.stats
	statsPath := s.statsPath
	s.statsDirty = false
	s.mu.Unlock()
	if err := config.SaveStats(statsPath, statsCopy); err != nil {
		log.Printf("embermesh: save stats.json warning: %v", err)
	}
}

// flushDirtyStatsOnShutdown performs the final synchronous stats.json persistence on Shutdown,
// bypassing s.closed strictly for draining stats accumulated prior to teardown without touching config.json.
func (s *AppService) flushDirtyStatsOnShutdown() {
	s.statsSaveMu.Lock()
	defer s.statsSaveMu.Unlock()
	s.mu.Lock()
	if s.statsFlushTimer != nil {
		s.statsFlushTimer.Stop()
		s.statsFlushTimer = nil
	}
	if !s.statsDirty || s.statsPath == "" {
		s.mu.Unlock()
		return
	}
	statsCopy := s.stats
	statsPath := s.statsPath
	s.statsDirty = false
	s.mu.Unlock()
	if err := config.SaveStats(statsPath, statsCopy); err != nil {
		log.Printf("embermesh: flush stats.json on shutdown warning: %v", err)
	}
}

func (s *AppService) recordServed(durationMs int64) {
	s.mu.Lock()
	s.stats.RecordServed(durationMs, time.Now())
	s.scheduleStatsFlushLocked()
	s.mu.Unlock()
	s.emitMeshSnapshot()
}

func (s *AppService) recordFailover(ev quota.FailoverEvent) {
	s.mu.Lock()
	cp := ev
	s.lastFailover = &cp
	s.stats.RecordFailover(time.Now())
	s.scheduleStatsFlushLocked()
	s.mu.Unlock()
	if s.hooks != nil && s.hooks.OnFailover != nil {
		s.hooks.OnFailover(ev)
	}
	s.emitMeshSnapshot()
}

func (s *AppService) onInboundActiveChanged(streams []quota.ActiveStreamInfo) {
	s.emit("mesh:active_streams", streams)
	s.eventBus.Publish("active_streams", streams)
	s.emitMeshSnapshot()
}

func (s *AppService) onGatewayFailover(ev quota.FailoverEvent) {
	s.recordFailover(ev)
	s.emit("mesh:failover_triggered", ev)
	s.eventBus.Publish("failover", ev)
}

func (s *AppService) onPiggybackTelemetry(nodeID, providerName string, remainingPct float64, resetUnix int64) {
	if n := s.runtimeNode(); n != nil {
		n.ApplyPiggybackTelemetry(nodeID, providerName, remainingPct, resetUnix)
	}
}

func (s *AppService) onPiggybackPoolTelemetry(nodeID, providerName, poolID string, remainingPct float64, resetUnix int64) {
	if n := s.runtimeNode(); n != nil {
		n.ApplyPiggybackPoolTelemetry(nodeID, providerName, poolID, remainingPct, resetUnix)
	}
}

func (s *AppService) handleCPAExit(err error) {
	if err == nil {
		return
	}
	log.Printf("embermesh: embedded cpa exited unexpectedly: %v", err)
	s.mu.Lock()
	s.cpaExitErr = err.Error()
	s.mu.Unlock()
	s.emit("cpa:exited", map[string]any{"error": err.Error()})
	s.emitMeshSnapshot()
}
