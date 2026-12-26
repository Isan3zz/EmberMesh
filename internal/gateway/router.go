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

// SelectCandidates computes the ordered candidate route list according to manual,
// failover, or smart_burn routing policies.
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
		if target == "" || target == "self" || target == selfID || target == selfStatus.Hostname {
			return []RouteCandidate{{
				NodeID:         selfID,
				Hostname:       selfStatus.Hostname,
				TargetProvider: resolveProviderOnNode(selfStatus.Providers, meta, true, cfg.AllowCrossProtocolFallback),
				IsSelf:         true,
				ConnectionMode: "local",
			}}
		}
		for _, p := range peers {
			if p.NodeID == target || p.Hostname == target {
				if p.IsBlocked || p.TailscaleIP == "" {
					return nil
				}
				var provs []quota.ProviderStatus
				if p.Status != nil {
					provs = p.Status.Providers
				}
				return []RouteCandidate{{
					NodeID:         p.NodeID,
					Hostname:       p.Hostname,
					TailscaleIP:    p.TailscaleIP,
					TargetProvider: resolveProviderOnNode(provs, meta, false, cfg.AllowCrossProtocolFallback),
					IsSelf:         false,
					IsPartner:      p.IsPartner,
					ConnectionMode: p.ConnectionMode,
					LatencyMs:      p.LatencyMs,
				}}
			}
		}
		// Fallback to self if target disappeared.
		return []RouteCandidate{{
			NodeID:         selfID,
			Hostname:       selfStatus.Hostname,
			TargetProvider: meta.PreferredProvider,
			IsSelf:         true,
			ConnectionMode: "local",
		}}
	}

	// 2. Collect native-matching candidates across self + eligible online peers.
	candidates := collectEligibleCandidates(selfID, selfStatus, peers, meta, false)

	// Optional cross-protocol fallback when no native provider node has quota.
	if len(candidates) == 0 && cfg.AllowCrossProtocolFallback {
		candidates = collectEligibleCandidates(selfID, selfStatus, peers, meta, true)
	}

	if len(candidates) == 0 {
		// Last-resort fallback: try configured target or self so client gets a concrete upstream response.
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
		return sortFailover(candidates, targetNodeID, selfID)
	}
}

func collectEligibleCandidates(selfID string, selfStatus quota.NodeStatus, peers []quota.PeerNode, meta RequestMeta, crossProtocol bool) []RouteCandidate {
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
		if !p.Online || p.IsBlocked || p.TailscaleIP == "" || p.Status == nil {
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
			if wantProv == "gemini" && len(p.Pools) > 0 {
				poolID := "gemini"
				if meta.Protocol != "" && meta.Protocol != quota.ProtocolGemini {
					poolID = "claude_gpt"
				}
				if poolView, ok := quota.PoolAsProviderStatus(p, poolID); ok && isProviderUsable(poolView, isSelf) {
					return poolView, true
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
				poolID := "claude_gpt"
				if meta.Protocol == quota.ProtocolGemini {
					poolID = "gemini"
				}
				if poolView, ok := quota.PoolAsProviderStatus(p, poolID); ok &&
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
	return c.NodeID == pref || c.Hostname == pref || (c.IsSelf && pref == selfID)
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
