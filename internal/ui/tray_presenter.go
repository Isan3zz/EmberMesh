package ui

import (
	"fmt"
	"slices"
	"strings"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/provider"
	"embermesh/internal/quota"
)

type trayPresentation struct {
	label      string
	tooltip    string
	badgeState TrayBadgeState
}

func (c *Controller) renderTrayUpdate(snap *emapp.MeshSnapshot) (label, tooltip string, iconBytes []byte) {
	if snap == nil {
		return "", "", nil
	}
	pres := buildTrayPresentation(snap)
	lightFn := c.isLightSurface
	if lightFn == nil {
		lightFn = isLightTraySurface
	}
	isLight := lightFn() && len(c.lightTrayIcon) > 0
	baseIcon := c.baseTrayIcon
	if isLight {
		baseIcon = c.lightTrayIcon
	}
	iconBytes = c.trayIcons.GetOrRender(isLight, pres.badgeState, baseIcon)
	return pres.label, pres.tooltip, iconBytes
}

// refreshTrayWithSnapshot renders and pushes the system tray label, tooltip, and badged icon
// directly on the UI thread with zero callback round-trip through AppService.
func (c *Controller) refreshTrayWithSnapshot(snap *emapp.MeshSnapshot) {
	if c == nil || c.tray == nil || snap == nil {
		return
	}
	label, tooltip, iconBytes := c.renderTrayUpdate(snap)
	c.applyTrayUpdateOnUI(label, tooltip, iconBytes)
}

func buildTrayPresentation(snap *emapp.MeshSnapshot) trayPresentation {
	if snap == nil {
		return trayPresentation{}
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

	return trayPresentation{
		label:      label,
		tooltip:    tooltip,
		badgeState: badgeState,
	}
}

func formatTraySplitSummary(snap *emapp.MeshSnapshot) string {
	if snap == nil || len(snap.ProviderRoutes) == 0 {
		return ""
	}
	order := provider.DisplayOrder()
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
		lbl := provider.DisplayName(k)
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
