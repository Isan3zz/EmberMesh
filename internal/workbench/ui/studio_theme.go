package ui

import (
	"fmt"
	"time"

	"github.com/vivaui/viva/gfx"

	"embermesh/internal/config"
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
			BgRail:           gfx.RGB(8, 8, 10),   // #08080A
			BgApp:            gfx.RGB(10, 10, 12), // #0A0A0C
			BgSidebar:        gfx.RGB(14, 14, 17), // #0E0E11
			BgCanvas:         gfx.RGB(17, 17, 20), // #111114
			BgElevated:       gfx.RGB(22, 22, 26), // #16161A
			BgPopover:        gfx.RGB(24, 24, 29), // #18181D
			BgComposer:       gfx.RGB(21, 21, 25), // #151519
			BgCode:           gfx.RGB(12, 12, 15), // #0C0C0F
			BgTerminal:       gfx.RGB(11, 11, 14), // #0B0B0E
			BgHover:          gfx.RGBA(255, 255, 255, 0.048),
			BgActive:         gfx.RGBA(255, 255, 255, 0.082),
			BgPill:           gfx.RGBA(255, 255, 255, 0.05),
			BgUserBubble:     gfx.RGB(27, 27, 33), // #1B1B21
			LineSubtle:       gfx.RGBA(255, 255, 255, 0.055),
			LineDefault:      gfx.RGBA(255, 255, 255, 0.085),
			LineStrong:       gfx.RGBA(255, 255, 255, 0.14),
			Ink1:             gfx.RGB(244, 244, 246), // #F4F4F6
			Ink2:             gfx.RGB(168, 168, 179), // #A8A8B3
			Ink3:             gfx.RGB(108, 108, 120), // #6C6C78
			Ink4:             gfx.RGB(75, 75, 85),    // #4B4B55
			BtnPrimaryBg:     gfx.RGB(244, 244, 246), // #F4F4F6
			BtnPrimaryFg:     gfx.RGB(10, 10, 12),    // #0A0A0C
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
			BrandSquircleBg:  gfx.RGB(32, 35, 41),
			BrandSquircleBd:  gfx.RGBA(255, 255, 255, 0.10),
			AgentClaude:      gfx.RGB(217, 119, 87),  // #D97757
			AgentCodex:       gfx.RGB(52, 211, 153),  // #34D399
			AgentAntigravity: gfx.RGB(96, 165, 250),  // #60A5FA
			AgentCustom:      gfx.RGB(167, 139, 250), // #A78BFA
		}
	}
	return StudioPalette{
		IsDark:           false,
		BgRail:           gfx.RGB(236, 236, 239), // #ECECEF
		BgApp:            gfx.RGB(243, 243, 245), // #F3F3F5
		BgSidebar:        gfx.RGB(246, 246, 248), // #F6F6F8
		BgCanvas:         gfx.RGB(255, 255, 255), // #FFFFFF
		BgElevated:       gfx.RGB(255, 255, 255), // #FFFFFF
		BgPopover:        gfx.RGB(255, 255, 255), // #FFFFFF
		BgComposer:       gfx.RGB(255, 255, 255), // #FFFFFF
		BgCode:           gfx.RGB(248, 248, 250), // #F8F8FA
		BgTerminal:       gfx.RGB(20, 20, 24),    // #141418 (always-dark terminal surface)
		BgHover:          gfx.RGBA(15, 15, 20, 0.048),
		BgActive:         gfx.RGBA(15, 15, 20, 0.082),
		BgPill:           gfx.RGBA(15, 15, 20, 0.045),
		BgUserBubble:     gfx.RGB(243, 243, 246), // #F3F3F6
		LineSubtle:       gfx.RGBA(15, 15, 20, 0.065),
		LineDefault:      gfx.RGBA(15, 15, 20, 0.095),
		LineStrong:       gfx.RGBA(15, 15, 20, 0.16),
		Ink1:             gfx.RGB(17, 17, 20),    // #111114
		Ink2:             gfx.RGB(82, 82, 92),    // #52525C
		Ink3:             gfx.RGB(131, 131, 144), // #838390
		Ink4:             gfx.RGB(176, 176, 188), // #B0B0BC
		BtnPrimaryBg:     gfx.RGB(20, 20, 24),    // #141418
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
		BrandSquircleBg:  gfx.RGB(250, 250, 252),
		BrandSquircleBd:  gfx.RGBA(15, 15, 20, 0.12),
		AgentClaude:      gfx.RGB(217, 119, 87), // #D97757
		AgentCodex:       gfx.RGB(16, 163, 127), // #10A37F
		AgentAntigravity: gfx.RGB(37, 99, 235),  // #2563EB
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

func studioNodeDotColor(sp StudioPalette, scope string, node *quota.PeerNode) gfx.Color {
	if scope == "smart_burn" {
		return sp.AccOrange
	}
	if node == nil || node.IsSelf {
		return sp.AccEmerald
	}
	if node.IsPartner {
		return sp.AccViolet
	}
	return sp.AccSky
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
	h := mins / 60
	m := mins % 60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%02dm", h, m)
}

func nodeQuotaMeta(node quota.PeerNode, providerKey string) (pct5h, pctWeek float64, resetStr string, expiring bool) {
	pct5h, pctWeek = -1, -1
	if node.Status == nil {
		return
	}
	want := config.NormalizeProviderKey(providerKey)
	for i := range node.Status.Providers {
		p := &node.Status.Providers[i]
		if quota.CanonicalProvider(p.Provider) != want {
			continue
		}
		target := p
		if want == "gemini" && len(p.Pools) > 0 {
			if gp, ok := quota.PoolAsProviderStatus(p, "gemini"); ok && gp != nil {
				target = gp
			}
		}
		if w, ok := quota.FindShortWindow(target); ok {
			pct5h = w.RemainingPct
			resetStr = formatResetCountdown(w.ResetAtUnix)
			if w.ResetAtUnix > 0 && time.Until(time.Unix(w.ResetAtUnix, 0)) <= time.Hour {
				expiring = true
			}
		}
		for _, w := range target.Windows {
			if w.ID != quota.WindowID5h {
				pctWeek = w.RemainingPct
				break
			}
		}
		return
	}
	return
}
