package harness

import (
	"context"
	"strings"
	"sync"
	"time"

	"embermesh/internal/quota"
)

const (
	DefaultSettleQuietWindow = 120 * time.Millisecond
	DefaultSettleMaxWait     = 250 * time.Millisecond
)

type turnAttrState struct {
	turnID          string
	requestCount    int
	totalDurationMs int64
	modelDurMs      map[string]int64
	firstModel      string
	nodesUsed       []string
	latestRemPct    float64
	failoverCount   int
	failoverEvents  int
	inFlight        int
	lastEventAt     time.Time
}

// TurnAttributionAggregator correlates gateway OutboundRecord & FailoverEvent telemetry
// (1 Turn : N HTTP requests) with an Agent's active turn, filtering out ~term terminal traffic
// and applying a settle barrier so late loopback SSE events are never missed (TECH_SPEC_WORKBENCH §4.5).
type TurnAttributionAggregator struct {
	mu          sync.Mutex
	quietWindow time.Duration
	maxWait     time.Duration
	sessions    map[string]*turnAttrState
	onUpdate    func(sessionID string, attr TurnAttribution)
}

func NewTurnAttributionAggregator(onUpdate func(sessionID string, attr TurnAttribution)) *TurnAttributionAggregator {
	return &TurnAttributionAggregator{
		quietWindow: DefaultSettleQuietWindow,
		maxWait:     DefaultSettleMaxWait,
		sessions:    make(map[string]*turnAttrState),
		onUpdate:    onUpdate,
	}
}

// SetSettleWindows overrides the settle barrier quiet/max durations (primarily for unit tests).
func (a *TurnAttributionAggregator) SetSettleWindows(quiet, maxWait time.Duration) {
	a.mu.Lock()
	if quiet > 0 {
		a.quietWindow = quiet
	}
	if maxWait > 0 {
		a.maxWait = maxWait
	}
	a.mu.Unlock()
}

// BeginTurn opens a fresh aggregation bucket for sessionID/turnID.
func (a *TurnAttributionAggregator) BeginTurn(sessionID, turnID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	a.mu.Lock()
	a.sessions[sid] = &turnAttrState{
		turnID:       turnID,
		modelDurMs:   make(map[string]int64),
		latestRemPct: -1,
		lastEventAt:  time.Now(),
	}
	a.mu.Unlock()
}

// OnOutboundStart increments the in-flight request counter for non-terminal agent requests.
func (a *TurnAttributionAggregator) OnOutboundStart(sessionID, source string) {
	if strings.EqualFold(strings.TrimSpace(source), "terminal") {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	a.mu.Lock()
	if st, ok := a.sessions[sid]; ok {
		st.inFlight++
		st.lastEventAt = time.Now()
	}
	a.mu.Unlock()
}

// OnOutboundDone records one completed LLM HTTP request into the active turn bucket,
// strictly ignoring built-in terminal (~term) traffic.
func (a *TurnAttributionAggregator) OnOutboundDone(rec quota.OutboundRecord) {
	if strings.EqualFold(strings.TrimSpace(rec.Source), "terminal") {
		return
	}
	sid := strings.TrimSpace(rec.SessionID)
	if sid == "" {
		return
	}

	var snapshot *TurnAttribution
	a.mu.Lock()
	st, ok := a.sessions[sid]
	if ok {
		if st.inFlight > 0 {
			st.inFlight--
		}
		st.requestCount++
		dur := rec.DurationMs
		if dur < 0 {
			dur = 0
		}
		st.totalDurationMs += dur
		if m := strings.TrimSpace(rec.Model); m != "" {
			if st.firstModel == "" {
				st.firstModel = m
			}
			weight := dur
			if weight == 0 {
				weight = 1
			}
			st.modelDurMs[m] += weight
		}
		nodeLabel := strings.TrimSpace(rec.NodeName)
		if rec.IsSelf || nodeLabel == "" {
			if rec.IsSelf {
				nodeLabel = "本机"
			} else {
				nodeLabel = rec.NodeID
			}
		}
		if nodeLabel != "" && (len(st.nodesUsed) == 0 || st.nodesUsed[len(st.nodesUsed)-1] != nodeLabel) {
			st.nodesUsed = append(st.nodesUsed, nodeLabel)
		}
		if rec.HasRemainingPct || rec.RemainingPct > 0 {
			st.latestRemPct = rec.RemainingPct
		}
		if rec.WasFailover && st.failoverEvents == 0 {
			st.failoverCount++
		}
		st.lastEventAt = time.Now()
		snap := st.buildSnapshot()
		snapshot = &snap
	}
	a.mu.Unlock()

	if snapshot != nil && a.onUpdate != nil {
		a.onUpdate(sid, *snapshot)
	}
}

// OnFailover records a failover event against the active turn for sessionID.
func (a *TurnAttributionAggregator) OnFailover(ev quota.FailoverEvent) {
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return
	}
	a.mu.Lock()
	if st, ok := a.sessions[sid]; ok {
		st.failoverEvents++
		st.failoverCount++
		st.lastEventAt = time.Now()
	}
	a.mu.Unlock()
}

// FinalizeTurn runs the settle barrier (waiting until inFlight==0 and quietWindow has elapsed,
// capped at maxWait) so loopback SSE outbound_done events arriving slightly after stdout turn_complete
// are accurately folded into the final attribution before persistence.
func (a *TurnAttributionAggregator) FinalizeTurn(ctx context.Context, sessionID, turnID string) *TurnAttribution {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}

	a.mu.Lock()
	quiet := a.quietWindow
	maxWait := a.maxWait
	a.mu.Unlock()

	deadline := time.Now().Add(maxWait)
	for {
		a.mu.Lock()
		st, ok := a.sessions[sid]
		if !ok || (turnID != "" && st.turnID != turnID) {
			a.mu.Unlock()
			return nil
		}
		settled := st.inFlight == 0 && time.Since(st.lastEventAt) >= quiet
		if settled || !time.Now().Before(deadline) {
			snap := st.buildSnapshot()
			delete(a.sessions, sid)
			a.mu.Unlock()
			if snap.RequestCount == 0 {
				return nil
			}
			return &snap
		}
		a.mu.Unlock()

		waitStep := 15 * time.Millisecond
		if rem := time.Until(deadline); rem < waitStep {
			waitStep = rem
		}
		if waitStep <= 0 {
			continue
		}
		select {
		case <-ctx.Done():
			a.mu.Lock()
			st, ok := a.sessions[sid]
			if !ok {
				a.mu.Unlock()
				return nil
			}
			snap := st.buildSnapshot()
			delete(a.sessions, sid)
			a.mu.Unlock()
			if snap.RequestCount == 0 {
				return nil
			}
			return &snap
		case <-time.After(waitStep):
		}
	}
}

func isAuxiliarySideModel(model string) bool {
	lm := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(lm, "flash-lite") ||
		strings.Contains(lm, "auto-review") ||
		strings.Contains(lm, "guardian") ||
		strings.Contains(lm, "-haiku")
}

func (st *turnAttrState) buildSnapshot() TurnAttribution {
	hasPrimaryCandidate := false
	for m := range st.modelDurMs {
		if !isAuxiliarySideModel(m) {
			hasPrimaryCandidate = true
			break
		}
	}
	primaryModel := st.firstModel
	var bestWeight int64 = -1
	for m, w := range st.modelDurMs {
		if hasPrimaryCandidate && isAuxiliarySideModel(m) {
			continue
		}
		if w > bestWeight || (w == bestWeight && m < primaryModel) {
			bestWeight = w
			primaryModel = m
		}
	}
	nodes := make([]string, len(st.nodesUsed))
	copy(nodes, st.nodesUsed)
	return TurnAttribution{
		TurnID:             st.turnID,
		RequestCount:       st.requestCount,
		PrimaryModel:       primaryModel,
		NodesUsed:          nodes,
		TotalDurationMs:    st.totalDurationMs,
		LatestRemainingPct: st.latestRemPct,
		FailoverCount:      st.failoverCount,
	}
}
