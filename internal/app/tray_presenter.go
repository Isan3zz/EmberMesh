package app

import (
	"fmt"
	"slices"
	"strings"

	"embermesh/internal/config"
	"embermesh/internal/quota"
)

func (s *AppService) updateTrayUI() {
	s.updateTrayUIWithSnapshot(s.buildSnapshot())
}

// RefreshTrayUI re-renders and pushes the system tray icon/tooltip for the latest
// snapshot (for example after the OS taskbar switches between light and dark themes).
func (s *AppService) RefreshTrayUI() {
	s.updateTrayUI()
}

func (s *AppService) updateTrayUIWithSnapshot(snap *MeshSnapshot) {
	if s.hooks == nil || s.hooks.UpdateTray == nil || snap == nil {
		return
	}

	// Determine effective active node (live in-flight request wins over predicted next route).
	effectiveNodeID := snap.Outbound.NextRoute.NodeID
	effectiveIsSelf := snap.Outbound.NextRoute.IsSelf
	effectiveIsPartner := snap.Outbound.NextRoute.IsPartner
	effectiveName := snap.Outbound.NextRoute.Hostname
	if snap.Outbound.InFlightCount > 0 && snap.Outbound.ActiveNodeName != "" {
		effectiveNodeID = snap.Outbound.ActiveNodeID
		effectiveIsSelf = snap.Outbound.ActiveIsSelf
		effectiveIsPartner = snap.Outbound.ActiveIsPartner
		effectiveName = snap.Outbound.ActiveNodeName
	}

	activeNode := snap.Self
	if !effectiveIsSelf {
		for _, p := range snap.Peers {
			if p.NodeID == effectiveNodeID || p.Hostname == effectiveName {
				activeNode = p
				break
			}
		}
	}

	bestPct := -1.0
	if activeNode.Status != nil {
		for i := range activeNode.Status.Providers {
			if rem, _, ok := quota.PrimaryWindowSummary(&activeNode.Status.Providers[i]); ok {
				if rem > bestPct {
					bestPct = rem
				}
			}
		}
	}

	badgeState := TrayStateHealthy
	if len(snap.ActiveStreams) > 0 {
		badgeState = TrayStateBorrowing
	} else if !effectiveIsSelf {
		badgeState = TrayStateRemoteQuota
	} else if snap.MeshState == "NeedsLogin" {
		badgeState = TrayStateWarning
	} else if bestPct >= 0 && bestPct <= 15 {
		badgeState = TrayStateCritical
	} else if bestPct >= 0 && bestPct <= 40 {
		badgeState = TrayStateWarning
	}

	iconGlyph := "💻"
	sourceLabel := "本机"
	if !effectiveIsSelf {
		if effectiveIsPartner {
			iconGlyph = "🤝"
			sourceLabel = "搭子:" + effectiveName
		} else {
			iconGlyph = "🏠"
			sourceLabel = "远端:" + effectiveName
		}
	}

	var label string
	if len(snap.ActiveStreams) > 0 {
		label = fmt.Sprintf(" ⚡代跑×%d", len(snap.ActiveStreams))
	} else if snap.Outbound.InFlightCount > 0 {
		label = fmt.Sprintf(" ⚡%s", iconGlyph)
	} else if bestPct >= 0 {
		label = fmt.Sprintf(" %s %.0f%%", iconGlyph, bestPct)
	} else {
		label = fmt.Sprintf(" %s EmberMesh", iconGlyph)
	}

	var tooltip string
	if snap.Outbound.InFlightCount > 0 {
		tooltip = fmt.Sprintf("🔥 正在消耗【%s】额度 (%s)", sourceLabel, snap.Outbound.ActiveProvider)
	} else if splitSummary := formatTraySplitSummary(snap); splitSummary != "" {
		tooltip = fmt.Sprintf("EmberMesh · 分流 (%s)", splitSummary)
		if snap.Outbound.SessionSelfCount > 0 || snap.Outbound.SessionRemoteCount > 0 {
			tooltip += fmt.Sprintf(" · 本机%d/远端%d", snap.Outbound.SessionSelfCount, snap.Outbound.SessionRemoteCount)
		}
	} else {
		tooltip = fmt.Sprintf("EmberMesh · 当前走【%s】", sourceLabel)
		if bestPct >= 0 {
			tooltip += fmt.Sprintf(" (%.0f%%)", bestPct)
		}
		if snap.Outbound.SessionSelfCount > 0 || snap.Outbound.SessionRemoteCount > 0 {
			tooltip += fmt.Sprintf(" · 本机%d/远端%d", snap.Outbound.SessionSelfCount, snap.Outbound.SessionRemoteCount)
		}
	}
	if len(snap.ActiveStreams) > 0 {
		tooltip += fmt.Sprintf(" · 代跑中×%d", len(snap.ActiveStreams))
	}

	isLight := s.hooks.IsLightTraySurface != nil && s.hooks.IsLightTraySurface() && len(s.lightTrayIcon) > 0
	baseIcon := s.baseTrayIcon
	if isLight {
		baseIcon = s.lightTrayIcon
	}
	iconBytes := s.trayIcons.GetOrRender(isLight, badgeState, baseIcon)
	s.hooks.UpdateTray(label, tooltip, iconBytes)
}

func formatTraySplitSummary(snap *MeshSnapshot) string {
	if snap == nil || len(snap.ProviderRoutes) == 0 {
		return ""
	}
	order := []string{"claude", "codex", "gemini", "copilot"}
	seen := make(map[string]struct{}, len(snap.ProviderRoutes))
	keys := make([]string, 0, len(snap.ProviderRoutes))
	for _, k := range order {
		if _, ok := snap.ProviderRoutes[k]; ok {
			keys = append(keys, k)
			seen[k] = struct{}{}
		}
	}
	var extras []string
	for k := range snap.ProviderRoutes {
		if _, ok := seen[k]; !ok {
			extras = append(extras, k)
		}
	}
	slices.Sort(extras)
	keys = append(keys, extras...)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		pol := snap.ProviderRoutes[k]
		var lbl string
		switch k {
		case "claude":
			lbl = "Claude"
		case "codex":
			lbl = "Codex"
		case "gemini":
			lbl = "Antigravity"
		case "copilot":
			lbl = "Copilot"
		default:
			lbl = k
		}
		dest := "本机"
		if pol.RoutingMode == config.RoutingModeSmartBurn {
			dest = "临期"
		} else {
			t := strings.TrimSpace(pol.TargetNodeID)
			if t != "" && !strings.EqualFold(t, "self") && t != snap.Self.NodeID && !strings.EqualFold(t, snap.Self.Hostname) {
				dest = t
				for _, p := range snap.Peers {
					if p.NodeID == t || p.Hostname == t {
						if p.Hostname != "" {
							dest = p.Hostname
						}
						break
					}
				}
			}
		}
		parts = append(parts, lbl+":"+dest)
	}
	return strings.Join(parts, " · ")
}
