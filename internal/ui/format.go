package ui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"

	emapp "embermesh/internal/app"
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
