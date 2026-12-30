package ui

import (
	"fmt"
	"strconv"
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

var (
	studioPaletteDark  = buildDefaultStudioPalette(true)
	studioPaletteLight = buildDefaultStudioPalette(false)
)

func buildDefaultStudioPalette(isDark bool) StudioPalette {
	_, pal := emui.BuildTheme(isDark)
	return BuildStudioPalette(pal)
}

// StudioPaletteFor returns the cached StudioPalette for the standard dark or light EmberPalette.
func StudioPaletteFor(pal emui.EmberPalette) StudioPalette {
	if pal.IsDark {
		return studioPaletteDark
	}
	return studioPaletteLight
}

// BuildStudioPalette builds the Studio 5-tier tonal surface palette aligned
// with docs/embermesh-studio-prototype.html (Dark & Light) while deriving shared
// surface, ink, primary-button, and semantic accent tokens directly from EmberPalette.
func BuildStudioPalette(pal emui.EmberPalette) StudioPalette {
	if pal.TextPrimary.Alpha == 0 {
		_, pal = emui.BuildTheme(pal.IsDark)
	}
	if pal.IsDark {
		accEmerald := pal.EmeraldText
		accSky := pal.SkyDot
		accViolet := pal.VioletDot
		accRose := pal.RoseBar
		return StudioPalette{
			IsDark:           pal.IsDark,
			BgRail:           gfx.RGB(16, 15, 16), // #100F10
			BgApp:            pal.BgCanvas,        // #141314
			BgSidebar:        gfx.RGB(23, 22, 24), // #171618
			BgCanvas:         gfx.RGB(28, 27, 29), // #1C1B1D
			BgElevated:       gfx.RGB(36, 34, 37), // #242225
			BgPopover:        gfx.RGB(35, 33, 36), // #232124
			BgComposer:       gfx.RGB(37, 35, 38), // #252326
			BgCode:           pal.CodeBlockBg,     // #131214
			BgTerminal:       gfx.RGB(17, 16, 18), // #111012
			BgHover:          gfx.RGBA(255, 240, 236, 0.048),
			BgActive:         gfx.RGBA(255, 240, 236, 0.088),
			BgPill:           gfx.RGBA(255, 240, 236, 0.045),
			BgUserBubble:     gfx.RGB(43, 41, 45), // #2B292D
			LineSubtle:       gfx.RGBA(255, 240, 236, 0.062),
			LineDefault:      gfx.RGBA(255, 240, 236, 0.105),
			LineStrong:       gfx.RGBA(255, 240, 236, 0.17),
			Ink1:             pal.TextPrimary,        // #F5F1F0
			Ink2:             gfx.RGB(169, 161, 160), // #A9A1A0
			Ink3:             pal.TextMuted,          // #787070
			Ink4:             gfx.RGB(82, 76, 77),    // #524C4D
			BtnPrimaryBg:     pal.PrimaryBtnBg,       // #F5F1F0
			BtnPrimaryFg:     pal.PrimaryBtnFg,       // #141314
			AccEmerald:       accEmerald,
			AccAmber:         gfx.RGB(232, 164, 76), // #E8A44C
			AccOrange:        gfx.RGB(224, 123, 83), // #E07B53
			AccViolet:        accViolet,
			AccSky:           accSky,
			AccRose:          accRose,
			TintEmerald:      studioWithAlpha(accEmerald, 0.10),
			TintAmber:        gfx.RGBA(232, 164, 76, 0.12),
			TintOrange:       gfx.RGBA(224, 123, 83, 0.12),
			TintRose:         studioWithAlpha(accRose, 0.12),
			TintSky:          studioWithAlpha(accSky, 0.11),
			BrandSquircleBg:  gfx.RGB(38, 35, 39),
			BrandSquircleBd:  gfx.RGBA(255, 240, 236, 0.11),
			AgentClaude:      gfx.RGB(217, 119, 87), // #D97757
			AgentCodex:       gfx.RGB(16, 163, 127), // #10A37F
			AgentAntigravity: gfx.RGB(59, 130, 246), // #3B82F6
			AgentCustom:      gfx.RGB(139, 92, 246), // #8B5CF6
		}
	}
	accEmerald := pal.EmeraldText
	accSky := pal.SkyDot
	accViolet := pal.VioletDot
	accRose := pal.RoseText
	return StudioPalette{
		IsDark:           pal.IsDark,
		BgRail:           gfx.RGB(240, 239, 233), // #F0EFE9
		BgApp:            pal.BgCanvas,           // #FAFAFA
		BgSidebar:        gfx.RGB(246, 245, 240), // #F6F5F0
		BgCanvas:         gfx.RGB(255, 255, 255), // #FFFFFF
		BgElevated:       gfx.RGB(250, 249, 246), // #FAF9F6
		BgPopover:        gfx.RGB(255, 255, 255), // #FFFFFF
		BgComposer:       gfx.RGB(255, 255, 255), // #FFFFFF
		BgCode:           pal.CodeBlockBg,        // #F4F4F5
		BgTerminal:       gfx.RGB(17, 16, 18),    // #111012
		BgHover:          gfx.RGBA(28, 25, 23, 0.045),
		BgActive:         gfx.RGBA(28, 25, 23, 0.075),
		BgPill:           gfx.RGBA(28, 25, 23, 0.04),
		BgUserBubble:     gfx.RGB(244, 243, 238), // #F4F3EE
		LineSubtle:       gfx.RGBA(28, 25, 23, 0.07),
		LineDefault:      gfx.RGBA(28, 25, 23, 0.105),
		LineStrong:       gfx.RGBA(28, 25, 23, 0.17),
		Ink1:             pal.TextPrimary,        // #09090B
		Ink2:             gfx.RGB(87, 83, 78),    // #57534E
		Ink3:             gfx.RGB(140, 135, 127), // #8C877F
		Ink4:             gfx.RGB(184, 179, 171), // #B8B3AB
		BtnPrimaryBg:     pal.PrimaryBtnBg,       // #18181B
		BtnPrimaryFg:     pal.PrimaryBtnFg,       // #FAFAFA
		AccEmerald:       accEmerald,
		AccAmber:         gfx.RGB(217, 119, 6), // #D97706
		AccOrange:        gfx.RGB(234, 88, 12), // #EA580C
		AccViolet:        accViolet,
		AccSky:           accSky,
		AccRose:          accRose,
		TintEmerald:      studioWithAlpha(accEmerald, 0.08),
		TintAmber:        gfx.RGBA(217, 119, 6, 0.09),
		TintOrange:       gfx.RGBA(234, 88, 12, 0.09),
		TintRose:         studioWithAlpha(accRose, 0.08),
		TintSky:          studioWithAlpha(accSky, 0.08),
		BrandSquircleBg:  gfx.RGB(250, 249, 246),
		BrandSquircleBd:  gfx.RGBA(28, 25, 23, 0.10),
		AgentClaude:      gfx.RGB(217, 119, 87), // #D97757
		AgentCodex:       gfx.RGB(16, 163, 127), // #10A37F
		AgentAntigravity: gfx.RGB(59, 130, 246), // #3B82F6
		AgentCustom:      gfx.RGB(139, 92, 246), // #8B5CF6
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
		return StudioPaletteFor(c.palette)
	}
	return c.studio
}

// DefaultAgentAccentHex returns the built-in default hex accent color for an Agent kind.
func DefaultAgentAccentHex(agentKind string) string {
	switch agentKind {
	case "claude":
		return "#D97757"
	case "codex":
		return "#10A37F"
	case "antigravity":
		return "#3B82F6"
	default:
		return "#8B5CF6"
	}
}

// ParseHexColor parses "#RRGGBB" or "#RGB" (leading '#' optional) into an opaque gfx.Color.
func ParseHexColor(raw string) (gfx.Color, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return gfx.Color{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return gfx.Color{}, false
	}
	return gfx.RGB(uint8(v>>16), uint8(v>>8), uint8(v)), true
}

// FormatHexColor formats a gfx.Color into canonical uppercase "#RRGGBB".
func FormatHexColor(c gfx.Color) string {
	toByte := func(ch float32) uint8 {
		if ch <= 0 {
			return 0
		}
		if ch >= 1 {
			return 255
		}
		return uint8(ch*255 + 0.5)
	}
	return fmt.Sprintf("#%02X%02X%02X", toByte(c.Red), toByte(c.Green), toByte(c.Blue))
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

func (c *StudioController) agentAccentHex(agentKind string) string {
	if raw := c.state.AgentAccentColors[agentKind]; raw != "" {
		if parsed, ok := ParseHexColor(raw); ok {
			return FormatHexColor(parsed)
		}
	}
	return DefaultAgentAccentHex(agentKind)
}

func (c *StudioController) agentAccentColor(sp StudioPalette, agentKind string) gfx.Color {
	if raw := c.state.AgentAccentColors[agentKind]; raw != "" {
		if parsed, ok := ParseHexColor(raw); ok {
			return parsed
		}
	}
	return studioAgentAccentColor(sp, agentKind)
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
		look.Text = gfx.RGB(217, 211, 210)                 // #D9D3D2 Volcanic Carbon prose
		look.InlineCodeFill = gfx.RGBA(235, 138, 92, 0.14) // subtle warm copper pill
		look.Selection = gfx.RGBA(235, 138, 92, 0.28)
		look.Code[components.CodeComment] = gfx.RGB(120, 112, 112)
		look.Code[components.CodeString] = gfx.RGB(158, 206, 106)
		look.Code[components.CodeNumber] = gfx.RGB(235, 160, 104)
		look.Code[components.CodeKeyword] = gfx.RGB(210, 168, 255)
		look.Code[components.CodeFunction] = gfx.RGB(125, 196, 228)
		look.Code[components.CodeVariable] = gfx.RGB(232, 199, 123)
		look.Code[components.CodeFlag] = gfx.RGB(137, 220, 235)
		look.Code[components.CodeKey] = gfx.RGB(240, 176, 144)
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
