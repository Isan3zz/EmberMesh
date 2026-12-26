package ui

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/quota"
)

func formatInt(v int) string {
	return strconv.Itoa(v)
}

func formatFloatTrim(v float64) string {
	if v == math.Trunc(v) {
		return strconv.Itoa(int(v))
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

func formatRejectReason(reason string) string {
	switch reason {
	case "reserve_threshold_reached":
		return "触及保留底线"
	case "lending_locked":
		return "对方已锁定"
	case "not_in_expiring_window":
		return "未进入临期窗口"
	case "max_concurrency_exceeded":
		return "达到并发上限"
	case "upstream_rate_limited":
		return "上游限流"
	case "transport_error":
		return "连接超时"
	case "caller_blocked":
		return "节点已屏蔽"
	default:
		if reason != "" {
			return reason
		}
		return "节点不可用"
	}
}

func formatShortTime(unixSec int64) string {
	if unixSec <= 0 {
		return "--:--:--"
	}
	return time.Unix(unixSec, 0).Local().Format("15:04:05")
}

func formatDurationMs(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

func formatCountdownDuration(sec int64) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	mins := sec / 60
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	hours := mins / 60
	remMins := mins % 60
	if hours < 24 {
		if remMins > 0 {
			return fmt.Sprintf("%dh%dm", hours, remMins)
		}
		return fmt.Sprintf("%dh", hours)
	}
	days := hours / 24
	remHours := hours % 24
	if remHours > 0 {
		return fmt.Sprintf("%dd%dh", days, remHours)
	}
	return fmt.Sprintf("%dd", days)
}

type resetTone uint8

const (
	resetToneMuted resetTone = iota
	resetToneWarn
	resetToneDanger
)

func formatResetCountdown(win quota.QuotaWindow, nowUnix int64) (string, resetTone) {
	if win.State == quota.WindowStateIdleUnstarted {
		return "未激活", resetToneMuted
	}
	if win.State == quota.WindowStateExhausted {
		if win.ResetAtUnix > 0 {
			rem := max(int64(0), win.ResetAtUnix-nowUnix)
			return formatCountdownDuration(rem) + "恢复", resetToneDanger
		}
		return "已耗尽", resetToneDanger
	}
	if win.ResetAtUnix <= 0 {
		return "运行中", resetToneMuted
	}
	rem := max(int64(0), win.ResetAtUnix-nowUnix)
	soon := (win.ID == "window_5h" || strings.Contains(win.ID, "5h")) && rem > 0 && rem <= 3600
	if soon {
		return formatCountdownDuration(rem) + "重置", resetToneWarn
	}
	return formatCountdownDuration(rem) + "重置", resetToneMuted
}

func formatPlanBadge(planType string) string {
	s := strings.ToLower(strings.TrimSpace(planType))
	if s == "" || s == "standard" {
		return ""
	}
	switch s {
	case "pro":
		return "Pro"
	case "ultra":
		return "Ultra"
	case "max":
		return "Max"
	case "plus":
		return "Plus"
	case "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	case "free":
		return "Free"
	default:
		return strings.ToUpper(s[:1]) + s[1:]
	}
}

func providerDisplayName(p quota.ProviderStatus) string {
	plan := formatPlanBadge(p.PlanType)
	if p.DisplayName != "" {
		if plan != "" {
			return p.DisplayName + " · " + plan
		}
		return p.DisplayName
	}
	var base string
	switch p.Provider {
	case "codex":
		base = "Codex"
	case "claude":
		base = "Claude"
	case "gemini":
		base = "Gemini"
	case "agy_claude_gpt":
		base = "Claude 与 GPT"
	case "gemini_argon":
		base = "Gemini Argon"
	case "copilot":
		base = "Copilot"
	default:
		base = p.Provider
	}
	if plan != "" {
		return base + " " + plan
	}
	return base
}

func poolShortSummary(pools []quota.QuotaPool) string {
	parts := make([]string, 0, len(pools))
	for _, pool := range pools {
		if len(pool.Windows) == 0 {
			continue
		}
		primary := pool.Windows[0]
		for _, w := range pool.Windows {
			if w.ID == "window_5h" {
				primary = w
				break
			}
		}
		pct := int(math.Round(max(0, min(100, primary.RemainingPct))))
		parts = append(parts, fmt.Sprintf("%s %d%%", pool.Label, pct))
	}
	return strings.Join(parts, " · ")
}

func windowShortSummary(windows []quota.QuotaWindow) string {
	parts := make([]string, 0, len(windows))
	for _, w := range windows {
		pct := int(math.Round(max(0, min(100, w.RemainingPct))))
		lbl := w.Label
		if w.ID == "window_5h" {
			lbl = "5h"
		}
		parts = append(parts, fmt.Sprintf("%s %d%%", lbl, pct))
	}
	return strings.Join(parts, " · ")
}

func getBestRemainingPct(node *quota.PeerNode) (float64, bool) {
	if node == nil || node.Status == nil {
		return 0, false
	}
	best := -1.0
	for _, p := range node.Status.Providers {
		for _, w := range p.Windows {
			if w.ID == "window_5h" && w.RemainingPct > best {
				best = w.RemainingPct
			}
		}
		if best < 0 && len(p.Windows) > 0 {
			best = p.Windows[0].RemainingPct
		}
		if best < 0 && len(p.Pools) > 0 && len(p.Pools[0].Windows) > 0 {
			best = p.Pools[0].Windows[0].RemainingPct
		}
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

type routeAttribution struct {
	InFlight       bool
	IsSelf         bool
	IsPartner      bool
	HasCreds       bool
	NodeName       string
	ActiveProvider string
	DotColor       gfx.Color
	RemainingPct   float64
	HasRemaining   bool
}

func resolveRouteAttribution(snap *emapp.MeshSnapshot, pal EmberPalette) routeAttribution {
	if snap == nil {
		return routeAttribution{
			IsSelf:   true,
			NodeName: "本机",
			DotColor: pal.AmberText,
		}
	}
	ob := snap.Outbound
	inFlight := ob.InFlightCount > 0
	nr := ob.NextRoute

	isSelf := nr.IsSelf
	isPartner := nr.IsPartner
	nodeName := nr.OwnerLabel
	if nodeName == "" {
		nodeName = nr.Hostname
	}
	if nodeName == "" {
		nodeName = snap.Self.Hostname
	}
	nodeID := nr.NodeID
	hasCreds := nr.HasCredentials

	if inFlight {
		isSelf = ob.ActiveIsSelf
		isPartner = ob.ActiveIsPartner
		if ob.ActiveNodeName != "" {
			nodeName = ob.ActiveNodeName
		}
		nodeID = ob.ActiveNodeID
		hasCreds = true
	}
	if nodeName == "" {
		nodeName = "本机"
	}

	var peerPtr *quota.PeerNode
	if isSelf {
		peerPtr = &snap.Self
	} else {
		for i := range snap.Peers {
			if snap.Peers[i].NodeID == nodeID || snap.Peers[i].Hostname == nodeName {
				peerPtr = &snap.Peers[i]
				break
			}
		}
	}
	remPct, hasRem := getBestRemainingPct(peerPtr)

	dotCol := pal.EmeraldBar
	if !isSelf {
		if isPartner {
			dotCol = pal.VioletDot
		} else {
			dotCol = pal.SkyDot
		}
	} else if !hasCreds {
		dotCol = pal.AmberBar
	}

	return routeAttribution{
		InFlight:       inFlight,
		IsSelf:         isSelf,
		IsPartner:      isPartner,
		HasCreds:       hasCreds,
		NodeName:       nodeName,
		ActiveProvider: ob.ActiveProvider,
		DotColor:       dotCol,
		RemainingPct:   remPct,
		HasRemaining:   hasRem,
	}
}

func providerTabLabel(provider string) string {
	switch config.NormalizeProviderKey(provider) {
	case "":
		return "全部"
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "gemini":
		return "Antigravity"
	case "copilot":
		return "Copilot"
	default:
		return provider
	}
}

func providerCompactLabel(provider string) string {
	switch config.NormalizeProviderKey(provider) {
	case "gemini":
		return "AGY"
	default:
		return providerTabLabel(provider)
	}
}

// effectiveRoutingConfig overlays live snapshot routing state onto cfg so both production
// snapshots and synthetic headless test snapshots render consistently.
func effectiveRoutingConfig(snap *emapp.MeshSnapshot, cfg config.Config) config.Config {
	eff := cfg.Clone()
	if snap == nil {
		return eff
	}
	if snap.RoutingMode != "" {
		eff.RoutingMode = config.RoutingMode(snap.RoutingMode)
	}
	if snap.TargetNodeID != "" {
		eff.TargetNodeID = snap.TargetNodeID
	}
	if len(snap.ProviderRoutes) > 0 {
		eff.ProviderRoutes = make(map[string]config.ProviderRoutePolicy, len(snap.ProviderRoutes))
		for k, v := range snap.ProviderRoutes {
			eff.ProviderRoutes[k] = v
		}
	}
	return eff
}

func collectMeshProviders(snap *emapp.MeshSnapshot, effCfg config.Config) []string {
	present := make(map[string]struct{}, 4)
	addNode := func(node quota.PeerNode) {
		if node.Status == nil {
			return
		}
		for _, p := range node.Status.Providers {
			if k := config.NormalizeProviderKey(p.Provider); k != "" {
				present[k] = struct{}{}
			}
		}
	}
	if snap != nil {
		addNode(snap.Self)
		for _, peer := range snap.Peers {
			addNode(peer)
		}
	}
	for k := range effCfg.ProviderRoutes {
		if nk := config.NormalizeProviderKey(k); nk != "" {
			present[nk] = struct{}{}
		}
	}
	if len(present) == 0 {
		return nil
	}

	canonicalOrder := []string{"claude", "codex", "gemini", "copilot"}
	out := make([]string, 0, len(present))
	seen := make(map[string]struct{}, len(present))
	for _, k := range canonicalOrder {
		if _, ok := present[k]; ok {
			out = append(out, k)
			seen[k] = struct{}{}
		}
	}
	var extras []string
	for k := range present {
		if _, ok := seen[k]; !ok {
			extras = append(extras, k)
		}
	}
	slices.Sort(extras)
	return append(out, extras...)
}

func nodeMatchesTarget(target string, node quota.PeerNode) bool {
	t := strings.TrimSpace(target)
	if node.IsSelf {
		return t == "" || t == "self" || (node.NodeID != "" && t == node.NodeID) || (node.Hostname != "" && t == node.Hostname)
	}
	if t == "" || t == "self" {
		return false
	}
	return (node.NodeID != "" && t == node.NodeID) || (node.Hostname != "" && t == node.Hostname)
}

func dotColorForNode(node quota.PeerNode, pal EmberPalette) gfx.Color {
	if node.IsSelf {
		return pal.EmeraldBar
	}
	if node.IsPartner {
		return pal.VioletDot
	}
	return pal.SkyDot
}

func primaryProtocolForProvider(canonicalProv string) string {
	switch canonicalProv {
	case "codex":
		return quota.ProtocolResponses
	case "claude":
		return quota.ProtocolClaudeMessages
	case "gemini":
		return quota.ProtocolGemini
	default:
		return quota.ProtocolOpenAIChat
	}
}

func providerMatchesScope(p quota.ProviderStatus, canonicalProv string, allowCrossProtocol bool) bool {
	if config.NormalizeProviderKey(p.Provider) == canonicalProv {
		return true
	}
	if !allowCrossProtocol {
		return false
	}
	wantProto := primaryProtocolForProvider(canonicalProv)
	if len(p.Pools) > 0 {
		for _, pool := range p.Pools {
			if slices.Contains(pool.SupportedProtocols, wantProto) {
				return true
			}
		}
		return false
	}
	return slices.Contains(p.SupportedProtocols, wantProto)
}

func nodeHasProvider(node quota.PeerNode, canonicalProv string, allowCrossProtocol bool) bool {
	if node.Status == nil {
		return false
	}
	for _, p := range node.Status.Providers {
		if providerMatchesScope(p, canonicalProv, allowCrossProtocol) {
			return true
		}
	}
	return false
}

func providerAvailableOnNode(node quota.PeerNode, canonicalProv string, allowCrossProtocol bool) bool {
	if node.Status == nil {
		return false
	}
	for _, p := range node.Status.Providers {
		if !providerMatchesScope(p, canonicalProv, allowCrossProtocol) {
			continue
		}
		if node.IsSelf {
			return true
		}
		if config.NormalizeProviderKey(p.Provider) == canonicalProv {
			if p.AvailableForCaller {
				return true
			}
			continue
		}
		// Cross-protocol match: check matching sub-pool availability when present.
		wantProto := primaryProtocolForProvider(canonicalProv)
		if len(p.Pools) > 0 {
			for _, pool := range p.Pools {
				if slices.Contains(pool.SupportedProtocols, wantProto) && pool.AvailableForCaller {
					return true
				}
			}
		} else if p.AvailableForCaller {
			return true
		}
	}
	return false
}

func routingModeLabel(mode config.RoutingMode) string {
	switch mode {
	case config.RoutingModeFailover:
		return "自动转移"
	case config.RoutingModeSmartBurn:
		return "临期优先"
	default:
		return "手动指定"
	}
}

func targetModeForExplicitPick(current config.RoutingMode) config.RoutingMode {
	if current == config.RoutingModeFailover {
		return config.RoutingModeFailover
	}
	return config.RoutingModeManual
}

type providerRouteSummary struct {
	Provider    string
	Label       string
	Compact     string
	Mode        config.RoutingMode
	TargetID    string
	NodeName    string
	IsSelf      bool
	IsPartner   bool
	HasOverride bool
	DotColor    gfx.Color
}

func resolveProviderRouteSummary(prov string, snap *emapp.MeshSnapshot, effCfg config.Config, pal EmberPalette) providerRouteSummary {
	nk := config.NormalizeProviderKey(prov)
	mode, target, hasOverride := effCfg.EffectiveRoutingForProvider(nk)
	out := providerRouteSummary{
		Provider:    nk,
		Label:       providerTabLabel(nk),
		Compact:     providerCompactLabel(nk),
		Mode:        mode,
		TargetID:    target,
		HasOverride: hasOverride,
	}

	if mode == config.RoutingModeSmartBurn {
		out.NodeName = "临期优先"
		out.DotColor = pal.AmberBar
		return out
	}

	if snap == nil || nodeMatchesTarget(target, snap.Self) {
		out.IsSelf = true
		out.NodeName = "本机"
		out.DotColor = pal.EmeraldBar
		return out
	}

	for _, p := range snap.Peers {
		if nodeMatchesTarget(target, p) {
			out.IsPartner = p.IsPartner
			out.NodeName = p.Hostname
			if out.NodeName == "" {
				out.NodeName = p.NodeID
			}
			out.DotColor = dotColorForNode(p, pal)
			return out
		}
	}

	out.NodeName = target
	out.DotColor = pal.SkyDot
	return out
}

func formatMiniSplitTitle(providers []string, snap *emapp.MeshSnapshot, effCfg config.Config, pal EmberPalette) string {
	if len(providers) == 0 {
		return ""
	}
	parts := make([]string, 0, len(providers))
	for _, p := range providers {
		s := resolveProviderRouteSummary(p, snap, effCfg, pal)
		dest := s.NodeName
		if s.Mode == config.RoutingModeSmartBurn {
			dest = "临期"
		}
		parts = append(parts, s.Compact+":"+dest)
	}
	return "分流 · " + strings.Join(parts, " / ")
}
