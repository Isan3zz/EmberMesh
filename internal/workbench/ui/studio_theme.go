package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui/markdown"

	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
)

// StudioPalette implements the High-Craft Tonal Design System from
// docs/embermesh-studio-prototype.html (Dark & Light) on top of EmberPalette.
// Distinct tonal steps separate the 52px Rail, 244px Sidebar, Chat Canvas,
// Elevated Composer/Cards, Popovers, Code/Diff surface, and Terminal surface.
type StudioPalette struct {
	IsDark bool

	BgRail       gfx.Color
	BgApp        gfx.Color
	BgSidebar    gfx.Color
	BgCanvas     gfx.Color
	BgElevated   gfx.Color
	BgPopover    gfx.Color
	BgComposer   gfx.Color
	BgCode       gfx.Color
	BgTerminal   gfx.Color
	BgHover      gfx.Color
	BgActive     gfx.Color
	BgPill       gfx.Color
	BgUserBubble gfx.Color

	LineSubtle  gfx.Color
	LineDefault gfx.Color
	LineStrong  gfx.Color

	Ink1 gfx.Color
	Ink2 gfx.Color
	Ink3 gfx.Color
	Ink4 gfx.Color

	BtnPrimaryBg gfx.Color
	BtnPrimaryFg gfx.Color

	AccEmerald gfx.Color
	AccAmber   gfx.Color
	AccOrange  gfx.Color
	AccViolet  gfx.Color
	AccSky     gfx.Color
	AccRose    gfx.Color

	TintEmerald gfx.Color
	TintAmber   gfx.Color
	TintOrange  gfx.Color
	TintRose    gfx.Color
	TintSky     gfx.Color

	BrandSquircleBg gfx.Color
	BrandSquircleBd gfx.Color

	AgentClaude      gfx.Color
	AgentCodex       gfx.Color
	AgentAntigravity gfx.Color
	AgentCustom      gfx.Color
}

// BuildStudioPalette builds the Studio 5-tier tonal surface palette aligned
// 1:1 with docs/embermesh-studio-prototype.html (Dark & Light).
func BuildStudioPalette(pal emui.EmberPalette) StudioPalette {
	if pal.IsDark {
		return StudioPalette{
			IsDark:           true,
			BgRail:           gfx.RGB(13, 14, 17), // #0D0E11
			BgApp:            gfx.RGB(15, 16, 20), // #0F1014
			BgSidebar:        gfx.RGB(17, 18, 22), // #111216
			BgCanvas:         gfx.RGB(21, 22, 27), // #15161B
			BgElevated:       gfx.RGB(27, 29, 36), // #1B1D24
			BgPopover:        gfx.RGB(28, 30, 38), // #1C1E26
			BgComposer:       gfx.RGB(27, 28, 34), // #1B1C22
			BgCode:           gfx.RGB(16, 17, 21), // #101115
			BgTerminal:       gfx.RGB(15, 16, 20), // #0F1014
			BgHover:          gfx.RGBA(255, 255, 255, 0.045),
			BgActive:         gfx.RGBA(255, 255, 255, 0.075),
			BgPill:           gfx.RGBA(255, 255, 255, 0.04),
			BgUserBubble:     gfx.RGB(32, 34, 42), // #20222A
			LineSubtle:       gfx.RGBA(255, 255, 255, 0.055),
			LineDefault:      gfx.RGBA(255, 255, 255, 0.085),
			LineStrong:       gfx.RGBA(255, 255, 255, 0.14),
			Ink1:             gfx.RGB(237, 237, 240), // #EDEDF0
			Ink2:             gfx.RGB(156, 156, 168), // #9C9CA8
			Ink3:             gfx.RGB(102, 103, 117), // #666775
			Ink4:             gfx.RGB(70, 71, 82),    // #464752
			BtnPrimaryBg:     gfx.RGB(237, 237, 240), // #EDEDF0
			BtnPrimaryFg:     gfx.RGB(17, 18, 22),    // #111216
			AccEmerald:       gfx.RGB(52, 211, 153),  // #34D399
			AccAmber:         gfx.RGB(245, 158, 11),  // #F59E0B
			AccOrange:        gfx.RGB(249, 115, 22),  // #F97316
			AccViolet:        gfx.RGB(167, 139, 250), // #A78BFA
			AccSky:           gfx.RGB(56, 189, 248),  // #38BDF8
			AccRose:          gfx.RGB(251, 113, 133), // #FB7185
			TintEmerald:      gfx.RGBA(52, 211, 153, 0.10),
			TintAmber:        gfx.RGBA(245, 158, 11, 0.11),
			TintOrange:       gfx.RGBA(249, 115, 22, 0.11),
			TintRose:         gfx.RGBA(251, 113, 133, 0.11),
			TintSky:          gfx.RGBA(56, 189, 248, 0.10),
			BrandSquircleBg:  gfx.RGB(32, 34, 42),
			BrandSquircleBd:  gfx.RGBA(255, 255, 255, 0.08),
			AgentClaude:      gfx.RGB(217, 119, 87),  // #D97757
			AgentCodex:       gfx.RGB(16, 163, 127),  // #10A37F
			AgentAntigravity: gfx.RGB(59, 130, 246),  // #3B82F6
			AgentCustom:      gfx.RGB(167, 139, 250), // #A78BFA
		}
	}
	return StudioPalette{
		IsDark:           false,
		BgRail:           gfx.RGB(240, 239, 233), // #F0EFE9
		BgApp:            gfx.RGB(245, 244, 239), // #F5F4EF
		BgSidebar:        gfx.RGB(246, 245, 240), // #F6F5F0
		BgCanvas:         gfx.RGB(255, 255, 255), // #FFFFFF
		BgElevated:       gfx.RGB(250, 249, 246), // #FAF9F6
		BgPopover:        gfx.RGB(255, 255, 255), // #FFFFFF
		BgComposer:       gfx.RGB(255, 255, 255), // #FFFFFF
		BgCode:           gfx.RGB(250, 249, 246), // #FAF9F6
		BgTerminal:       gfx.RGB(21, 22, 27),    // #15161B
		BgHover:          gfx.RGBA(28, 25, 23, 0.045),
		BgActive:         gfx.RGBA(28, 25, 23, 0.075),
		BgPill:           gfx.RGBA(28, 25, 23, 0.04),
		BgUserBubble:     gfx.RGB(244, 243, 238), // #F4F3EE
		LineSubtle:       gfx.RGBA(28, 25, 23, 0.07),
		LineDefault:      gfx.RGBA(28, 25, 23, 0.105),
		LineStrong:       gfx.RGBA(28, 25, 23, 0.17),
		Ink1:             gfx.RGB(24, 24, 27),    // #18181B
		Ink2:             gfx.RGB(87, 83, 78),    // #57534E
		Ink3:             gfx.RGB(140, 135, 127), // #8C877F
		Ink4:             gfx.RGB(184, 179, 171), // #B8B3AB
		BtnPrimaryBg:     gfx.RGB(24, 24, 27),    // #18181B
		BtnPrimaryFg:     gfx.RGB(255, 255, 255), // #FFFFFF
		AccEmerald:       gfx.RGB(5, 150, 105),   // #059669
		AccAmber:         gfx.RGB(217, 119, 6),   // #D97706
		AccOrange:        gfx.RGB(234, 88, 12),   // #EA580C
		AccViolet:        gfx.RGB(124, 58, 237),  // #7C3AED
		AccSky:           gfx.RGB(2, 132, 199),   // #0284C7
		AccRose:          gfx.RGB(225, 29, 72),   // #E11D48
		TintEmerald:      gfx.RGBA(5, 150, 105, 0.08),
		TintAmber:        gfx.RGBA(217, 119, 6, 0.09),
		TintOrange:       gfx.RGBA(234, 88, 12, 0.09),
		TintRose:         gfx.RGBA(225, 29, 72, 0.08),
		TintSky:          gfx.RGBA(2, 132, 199, 0.08),
		BrandSquircleBg:  gfx.RGB(250, 249, 246),
		BrandSquircleBd:  gfx.RGBA(28, 25, 23, 0.10),
		AgentClaude:      gfx.RGB(217, 119, 87), // #D97757
		AgentCodex:       gfx.RGB(16, 163, 127), // #10A37F
		AgentAntigravity: gfx.RGB(59, 130, 246), // #3B82F6
		AgentCustom:      gfx.RGB(124, 58, 237), // #7C3AED
	}
}

// tuneVivaThemeForStudio aligns Viva's native controls (Popover, Drawer, Splitter, TextArea,
// Markdown) with Studio's tonal surface palette so there are no jarring flat-black seams.
func tuneVivaThemeForStudio(t *gfx.Theme, sp StudioPalette) {
	t.Background = sp.BgCanvas
	t.Foreground = sp.Ink1
	t.Card = sp.BgElevated
	t.CardForeground = sp.Ink1
	t.CardElevated = sp.BgPopover
	t.Popover = sp.BgPopover
	t.PopoverForeground = sp.Ink1
	t.Muted = sp.BgPill
	t.MutedForeground = sp.Ink3
	t.Border = sp.LineDefault
	t.Hover = sp.BgHover
	t.Input = sp.LineDefault
	t.Primary = sp.BtnPrimaryBg
	t.PrimaryForeground = sp.BtnPrimaryFg
	t.Success = sp.AccEmerald
	t.Warning = sp.AccAmber
	t.Danger = sp.AccRose
	t.Info = sp.AccSky
	t.Metrics.RadiusControl = 8
	t.Metrics.RadiusSurface = 12
}

func (c *StudioController) studioPalette() StudioPalette {
	if c.studio.Ink1.Alpha == 0 {
		return BuildStudioPalette(c.palette)
	}
	return c.studio
}

func studioAgentAccentColor(sp StudioPalette, agentKind string) gfx.Color {
	switch agentKind {
	case "claude":
		return sp.AgentClaude
	case "codex":
		return sp.AgentCodex
	case "antigravity":
		return sp.AgentAntigravity
	default:
		return sp.AgentCustom
	}
}

func studioWithAlpha(c gfx.Color, alpha float32) gfx.Color {
	c.Alpha = alpha
	return c
}

func studioMarkdownLook(sp StudioPalette) markdown.Look {
	look := markdown.Look{
		Text:           sp.Ink1,
		Muted:          sp.Ink2,
		Link:           sp.AccSky,
		CodeFill:       sp.BgCode,
		InlineCodeFill: studioWithAlpha(sp.AccSky, 0.14),
		Line:           sp.LineStrong,
		Selection:      studioWithAlpha(sp.AccSky, 0.28),
		Radius:         8,
	}
	if sp.IsDark {
		look.Text = gfx.RGB(218, 222, 232) // #DADEE8 softer than pure white for better visual hierarchy
		look.Code[components.CodeComment] = gfx.RGB(110, 118, 138)
		look.Code[components.CodeString] = gfx.RGB(134, 239, 172)
		look.Code[components.CodeNumber] = gfx.RGB(253, 186, 116)
		look.Code[components.CodeKeyword] = gfx.RGB(196, 181, 253)
		look.Code[components.CodeFunction] = gfx.RGB(125, 211, 252)
		look.Code[components.CodeVariable] = gfx.RGB(253, 230, 138)
		look.Code[components.CodeFlag] = gfx.RGB(103, 232, 249)
		look.Code[components.CodeKey] = gfx.RGB(147, 197, 253)
		look.Code[components.CodeAdded] = sp.AccEmerald
		look.Code[components.CodeRemoved] = sp.AccRose
		return look
	}
	look.Text = gfx.RGB(36, 41, 52) // #242934
	look.InlineCodeFill = studioWithAlpha(sp.AccSky, 0.12)
	look.Code[components.CodeComment] = gfx.RGB(110, 119, 129)
	look.Code[components.CodeString] = gfx.RGB(17, 99, 41)
	look.Code[components.CodeNumber] = gfx.RGB(149, 56, 0)
	look.Code[components.CodeKeyword] = gfx.RGB(130, 80, 223)
	look.Code[components.CodeFunction] = gfx.RGB(5, 80, 174)
	look.Code[components.CodeVariable] = gfx.RGB(154, 103, 0)
	look.Code[components.CodeFlag] = gfx.RGB(14, 116, 144)
	look.Code[components.CodeKey] = gfx.RGB(10, 48, 105)
	look.Code[components.CodeAdded] = sp.AccEmerald
	look.Code[components.CodeRemoved] = sp.AccRose
	return look
}

func formatResetCountdown(resetUnix int64) string {
	if resetUnix <= 0 {
		return ""
	}
	rem := time.Until(time.Unix(resetUnix, 0))
	if rem <= 0 {
		return "即将重置"
	}
	mins := int(rem.Minutes())
	if mins < 60 {
		if mins < 1 {
			mins = 1
		}
		return fmt.Sprintf("%dm", mins)
	}
	if mins >= 24*60 {
		d := mins / (24 * 60)
		remMins := mins % (24 * 60)
		h := remMins / 60
		m := remMins % 60
		switch {
		case h == 0 && m == 0:
			return fmt.Sprintf("%dd", d)
		case m == 0:
			return fmt.Sprintf("%dd%dh", d, h)
		default:
			return fmt.Sprintf("%dd%dh%dm", d, h, m)
		}
	}
	h := mins / 60
	m := mins % 60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%02dm", h, m)
}

func formatThreadRelativeTime(unixSec int64, now time.Time) string {
	if unixSec <= 0 {
		return ""
	}
	ts := time.Unix(unixSec, 0)
	diff := now.Sub(ts)
	if diff < time.Minute {
		return "刚刚"
	}
	if diff < time.Hour {
		return fmt.Sprintf("%dm", int(diff.Minutes()))
	}
	if diff < 24*time.Hour {
		return fmt.Sprintf("%dh", int(diff.Hours()))
	}
	if diff < 7*24*time.Hour {
		return fmt.Sprintf("%dd", int(diff.Hours()/24))
	}
	if ts.Year() == now.Year() {
		return ts.Format("01-02")
	}
	return ts.Format("2006-01-02")
}

func nodeQuotaMetaForModel(node quota.PeerNode, providerKey, modelID string) (pct5h, pctWeek float64, resetStr string) {
	pools, ok := nodeModelPoolsForProvider(node, providerKey)
	if !ok || len(pools) == 0 {
		return -1, -1, ""
	}
	chosen := pools[0]
	if curBase, _ := SplitModelEffortSuffix(modelID); curBase != "" && len(pools) > 1 {
		for _, pl := range pools {
			for _, m := range pl.Models {
				mb, _ := SplitModelEffortSuffix(m)
				if strings.EqualFold(mb, curBase) || strings.EqualFold(m, modelID) {
					chosen = pl
					return chosen.Pct5h, chosen.PctWeek, chosen.ResetStr
				}
			}
		}
	}
	return chosen.Pct5h, chosen.PctWeek, chosen.ResetStr
}
