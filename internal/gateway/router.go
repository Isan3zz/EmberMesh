package gateway

import (
	"slices"
	"sort"
	"strings"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/quota"
)

type RouteCandidate struct {
	NodeID         string
	Hostname       string
	TailscaleIP    string
	TargetProvider string
	IsSelf         bool
	IsPartner      bool
	ConnectionMode string
	LatencyMs      int
	ShortWindow    *quota.QuotaWindow
}

// isPeerApproved checks whether a remote peer has been explicitly approved by the user
// (matching canonical NodeID or legacy Hostname entries).
func isPeerApproved(cfg config.Config, p quota.PeerNode) bool {
	if cfg.IsExternalNodeApproved(p.NodeID) {
		return true
	}
	if p.Hostname != "" && cfg.IsExternalNodeApproved(p.Hostname) {
		return true
	}
	return false
}

// findMatchingPeer resolves target against peers using NodeID > local NodeAliases > Hostname.
func findMatchingPeer(cfg config.Config, target string, peers []quota.PeerNode) (*quota.PeerNode, bool) {
	t := strings.TrimSpace(target)
	if t == "" {
		return nil, false
	}
	for i := range peers {
		if peers[i].NodeID == t {
			return &peers[i], true
		}
	}
	if mappedID, ok := cfg.ResolveNodeAlias(t); ok {
		for i := range peers {
			if peers[i].NodeID == mappedID {
				return &peers[i], true
			}
		}
	}
	for i := range peers {
		if peers[i].Hostname != "" && strings.EqualFold(peers[i].Hostname, t) {
			return &peers[i], true
		}
	}
	return nil, false
}

func isSelfTarget(cfg config.Config, target string, selfStatus quota.NodeStatus) bool {
	t := strings.TrimSpace(target)
	selfID := strings.TrimSpace(selfStatus.NodeID)
	if selfID == "" {
		selfID = "self"
	}
	if t == "" || strings.EqualFold(t, "self") || t == selfID {
		return true
	}
	if selfStatus.Hostname != "" && strings.EqualFold(t, selfStatus.Hostname) {
		return true
	}
	if mapped, ok := cfg.ResolveNodeAlias(t); ok {
		if strings.EqualFold(mapped, "self") || mapped == selfID {
			return true
		}
	}
	return false
}

// CheckExplicitTargetCompliance verifies whether an explicit manual remote route target
// is blocked or has not yet received user confidentiality approval (PRD U-03 / TECH_SPEC §2.4).
// Returns (resolvedNodeID, true) when the gateway must reject with 403 compliance_confirm_required.
func CheckExplicitTargetCompliance(cfg config.Config, selfStatus quota.NodeStatus, peers []quota.PeerNode, meta RequestMeta) (string, bool) {
	routingMode, targetNodeID, _ := cfg.EffectiveRoutingForProvider(meta.PreferredProvider)
	if routingMode != config.RoutingModeManual {
		return "", false
	}
	target := strings.TrimSpace(targetNodeID)
	if isSelfTarget(cfg, target, selfStatus) {
		return "", false
	}
	if peer, found := findMatchingPeer(cfg, target, peers); found {
		if peer.IsBlocked || cfg.IsNodeBlocked(peer.NodeID) || !isPeerApproved(cfg, *peer) {
			return peer.NodeID, true
		}
		return "", false
	}
	// Unknown / offline explicit remote node: still check blocklist & approval list.
	resolved := target
	if mapped, ok := cfg.ResolveNodeAlias(target); ok {
		resolved = mapped
	}
	if cfg.IsNodeBlocked(resolved) || !cfg.IsExternalNodeApproved(resolved) {
		return resolved, true
	}
	return "", false
}

// SelectCandidates computes the ordered candidate route list according to manual,
// failover, or smart_burn routing policies.
//
// Security & correctness guarantees (TECH_SPEC_WORKBENCH §2.4):
//   - Manual mode targeting an external node NEVER silently falls back to self when offline/unavailable.
//   - Failover and smart_burn modes strictly skip external nodes not present in ApprovedExternalNodeIDs.
func SelectCandidates(cfg config.Config, selfStatus quota.NodeStatus, peers []quota.PeerNode, meta RequestMeta, now time.Time) []RouteCandidate {
	if now.IsZero() {
		now = time.Now()
	}

	selfID := selfStatus.NodeID
	if selfID == "" {
		selfID = "self"
	}

	routingMode, targetNodeID, _ := cfg.EffectiveRoutingForProvider(meta.PreferredProvider)

	// 1. Manual mode: strictly route to configured target node without silent switch.
	if routingMode == config.RoutingModeManual {
		target := strings.TrimSpace(targetNodeID)
		if isSelfTarget(cfg, target, selfStatus) {
			return []RouteCandidate{{
				NodeID:         selfID,
				Hostname:       selfStatus.Hostname,
				TargetProvider: resolveProviderOnNode(selfStatus.Providers, meta, true, cfg.AllowCrossProtocolFallback),
				IsSelf:         true,
				ConnectionMode: "local",
			}}
		}
		peer, found := findMatchingPeer(cfg, target, peers)
		if !found || !peer.Online || peer.IsBlocked || cfg.IsNodeBlocked(peer.NodeID) || peer.TailscaleIP == "" || !isPeerApproved(cfg, *peer) {
			// Strict manual: do NOT silently burn local quota when pinned remote target is unavailable or unapproved.
			return nil
		}
		var provs []quota.ProviderStatus
		if peer.Status != nil {
			provs = peer.Status.Providers
		}
		return []RouteCandidate{{
			NodeID:         peer.NodeID,
			Hostname:       peer.Hostname,
			TailscaleIP:    peer.TailscaleIP,
			TargetProvider: resolveProviderOnNode(provs, meta, false, cfg.AllowCrossProtocolFallback),
			IsSelf:         false,
			IsPartner:      peer.IsPartner,
			ConnectionMode: peer.ConnectionMode,
			LatencyMs:      peer.LatencyMs,
		}}
	}

	// 2. Collect native-matching candidates across self + eligible approved online peers.
	candidates := collectEligibleCandidates(cfg, selfID, selfStatus, peers, meta, false)

	// Optional cross-protocol fallback when no native provider node has quota.
	if len(candidates) == 0 && cfg.AllowCrossProtocolFallback {
		candidates = collectEligibleCandidates(cfg, selfID, selfStatus, peers, meta, true)
	}

	if len(candidates) == 0 {
		// Last-resort fallback: try self so client gets a concrete upstream response.
		return []RouteCandidate{{
			NodeID:         selfID,
			Hostname:       selfStatus.Hostname,
			TargetProvider: meta.PreferredProvider,
			IsSelf:         true,
			ConnectionMode: "local",
		}}
	}

	switch routingMode {
	case config.RoutingModeSmartBurn:
		return sortSmartBurn(candidates, now)
	default: // RoutingModeFailover
		prefTarget, _ := resolveSelectorTarget(targetNodeID, cfg, selfStatus, peers)
		return sortFailover(candidates, prefTarget, selfID)
	}
}

func collectEligibleCandidates(cfg config.Config, selfID string, selfStatus quota.NodeStatus, peers []quota.PeerNode, meta RequestMeta, crossProtocol bool) []RouteCandidate {
	var out []RouteCandidate

	if prov, ok := matchProvider(selfStatus.Providers, meta, true, crossProtocol); ok {
		w, _ := quota.FindShortWindow(prov)
		out = append(out, RouteCandidate{
			NodeID:         selfID,
			Hostname:       selfStatus.Hostname,
			TargetProvider: prov.Provider,
			IsSelf:         true,
			ConnectionMode: "local",
			LatencyMs:      0,
			ShortWindow:    w,
		})
	}

	for _, p := range peers {
		if !p.Online || p.IsBlocked || cfg.IsNodeBlocked(p.NodeID) || p.TailscaleIP == "" || p.Status == nil {
			continue
		}
		// Compliance guard across ALL automatic routing modes (failover & smart_burn):
		// never silently route traffic to an external node not explicitly approved by the user.
		if !isPeerApproved(cfg, p) {
			continue
		}
		if prov, ok := matchProvider(p.Status.Providers, meta, false, crossProtocol); ok {
			w, _ := quota.FindShortWindow(prov)
			out = append(out, RouteCandidate{
				NodeID:         p.NodeID,
				Hostname:       p.Hostname,
				TailscaleIP:    p.TailscaleIP,
				TargetProvider: prov.Provider,
				IsSelf:         false,
				IsPartner:      p.IsPartner,
				ConnectionMode: p.ConnectionMode,
				LatencyMs:      p.LatencyMs,
				ShortWindow:    w,
			})
		}
	}
	return out
}

// selectProviderPoolView selects the matching Antigravity sub-pool for a request,
// prioritizing explicit model membership (AvailableModels) and model-family classification
// (quota.ClassifyAntigravityModelPool) before falling back to wire protocol.
func selectProviderPoolView(p *quota.ProviderStatus, meta RequestMeta) (*quota.ProviderStatus, string) {
	if p == nil {
		return nil, ""
	}
	if len(p.Pools) == 0 {
		return p, ""
	}

	model := strings.TrimSpace(meta.Model)
	if clean, _ := splitVirtualModelSelector(model); clean != "" {
		model = clean
	}

	if model != "" {
		// 1. Exact case-insensitive match against a pool's advertised AvailableModels.
		for i := range p.Pools {
			for _, m := range p.Pools[i].AvailableModels {
				if strings.EqualFold(strings.TrimSpace(m), model) {
					if view, ok := quota.PoolAsProviderStatus(p, p.Pools[i].ID); ok {
						return view, p.Pools[i].ID
					}
				}
			}
		}
		// 2. Model-family classification (gemini_argon, claude_gpt, gemini).
		if poolID := quota.ClassifyAntigravityModelPool(model); poolID != "" {
			if view, ok := quota.PoolAsProviderStatus(p, poolID); ok {
				return view, poolID
			}
			return nil, ""
		}
	}

	// 3. Fallback to wire protocol ONLY when model is empty or unclassified.
	poolID := "claude_gpt"
	if meta.IsModelsList || meta.Protocol == "" || meta.Protocol == quota.ProtocolGemini {
		poolID = "gemini"
	}
	if view, ok := quota.PoolAsProviderStatus(p, poolID); ok {
		return view, poolID
	}
	if meta.IsModelsList {
		if view, ok := quota.PoolAsProviderStatus(p, p.Pools[0].ID); ok {
			return view, p.Pools[0].ID
		}
	}
	return nil, ""
}

func matchProvider(providers []quota.ProviderStatus, meta RequestMeta, isSelf bool, crossProtocol bool) (*quota.ProviderStatus, bool) {
	if len(providers) == 0 {
		return nil, false
	}
	wantProv := quota.CanonicalProvider(meta.PreferredProvider)

	// Pass 1: native preferred provider match (or any available for /v1/models or unspecified model).
	// Subscriptions (codex, claude, gemini, copilot) remain strictly separated peer-level pools.
	for i := range providers {
		p := &providers[i]
		if meta.IsModelsList || wantProv == "" || quota.CanonicalProvider(p.Provider) == wantProv {
			if len(p.Pools) > 0 {
				if poolView, _ := selectProviderPoolView(p, meta); poolView != nil && isProviderUsable(poolView, isSelf) {
					return poolView, true
				}
				if meta.IsModelsList {
					for j := range p.Pools {
						if poolView, ok := quota.PoolAsProviderStatus(p, p.Pools[j].ID); ok && isProviderUsable(poolView, isSelf) {
							return poolView, true
						}
					}
				}
				continue
			}
			if isProviderUsable(p, isSelf) {
				return p, true
			}
		}
	}

	// Pass 2: cross-protocol fallback when explicitly enabled.
	if crossProtocol && meta.Protocol != "" {
		for i := range providers {
			p := &providers[i]
			if len(p.Pools) > 0 {
				if poolView, _ := selectProviderPoolView(p, meta); poolView != nil &&
					isProviderUsable(poolView, isSelf) &&
					slices.Contains(poolView.SupportedProtocols, meta.Protocol) {
					return poolView, true
				}
				continue
			}
			if !isProviderUsable(p, isSelf) {
				continue
			}
			if slices.Contains(p.SupportedProtocols, meta.Protocol) {
				return p, true
			}
		}
	}
	return nil, false
}

func isProviderUsable(p *quota.ProviderStatus, isSelf bool) bool {
	if p == nil {
		return false
	}
	for _, w := range p.Windows {
		if w.State == quota.WindowStateExhausted {
			return false
		}
	}
	if !isSelf && !p.AvailableForCaller {
		return false
	}
	return true
}

func resolveProviderOnNode(providers []quota.ProviderStatus, meta RequestMeta, isSelf bool, crossProtocol bool) string {
	if p, ok := matchProvider(providers, meta, isSelf, crossProtocol); ok {
		return p.Provider
	}
	return meta.PreferredProvider
}

func sortFailover(candidates []RouteCandidate, preferredTarget, selfID string) []RouteCandidate {
	pref := strings.TrimSpace(preferredTarget)
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		aPref := isPreferredNode(a, pref, selfID)
		bPref := isPreferredNode(b, pref, selfID)
		if aPref != bPref {
			return aPref
		}
		ra, rb := connRank(a), connRank(b)
		if ra != rb {
			return ra < rb
		}
		if a.LatencyMs != b.LatencyMs {
			return a.LatencyMs < b.LatencyMs
		}
		return remainingPctOf(a) > remainingPctOf(b)
	})
	return candidates
}

// sortSmartBurn strictly prioritizes active ticking windows sorted by shortest ResetAtUnix
// ascending, and only falls back to idle_unstarted sleeping windows after all active windows.
func sortSmartBurn(candidates []RouteCandidate, now time.Time) []RouteCandidate {
	nowUnix := now.Unix()
	isActiveTicking := func(c RouteCandidate) bool {
		return c.ShortWindow != nil &&
			c.ShortWindow.State == quota.WindowStateActive &&
			c.ShortWindow.ResetAtUnix > nowUnix
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		aAct := isActiveTicking(a)
		bAct := isActiveTicking(b)
		if aAct != bAct {
			return aAct
		}
		if aAct && bAct {
			if a.ShortWindow.ResetAtUnix != b.ShortWindow.ResetAtUnix {
				return a.ShortWindow.ResetAtUnix < b.ShortWindow.ResetAtUnix
			}
			if a.LatencyMs != b.LatencyMs {
				return a.LatencyMs < b.LatencyMs
			}
			return remainingPctOf(a) > remainingPctOf(b)
		}
		// Tier 2 (idle_unstarted or unknown reset): prefer self, then P2P, then lower latency.
		ra, rb := connRank(a), connRank(b)
		if ra != rb {
			return ra < rb
		}
		return a.LatencyMs < b.LatencyMs
	})
	return candidates
}

func isPreferredNode(c RouteCandidate, pref, selfID string) bool {
	if pref == "" || pref == "self" {
		return c.IsSelf
	}
	return c.NodeID == pref || strings.EqualFold(c.Hostname, pref) || (c.IsSelf && pref == selfID)
}

func connRank(c RouteCandidate) int {
	if c.IsSelf || c.ConnectionMode == "local" {
		return 0
	}
	if c.ConnectionMode == "p2p" {
		return 1
	}
	return 2
}

func remainingPctOf(c RouteCandidate) float64 {
	if c.ShortWindow == nil {
		return 0
	}
	return c.ShortWindow.RemainingPct
}
