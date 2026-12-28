package ui

import (
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"embermesh/internal/config"
)

// EmberPalette holds paired dark & light semantic colors tuned for WCAG AA readability
// across both #09090B dark surfaces and #FAFAFA/#FFFFFF crisp light surfaces.
type EmberPalette struct {
	IsDark bool

	BgCanvas      gfx.Color
	BgHeader      gfx.Color
	BgFooter      gfx.Color
	BgModal       gfx.Color
	ModalBackdrop gfx.Color

	SurfaceCard   gfx.Color
	SurfaceSubtle gfx.Color
	SurfaceHover  gfx.Color
	SurfaceActive gfx.Color

	SegTrackBg  gfx.Color
	SegActiveBg gfx.Color
	CodeBlockBg gfx.Color

	BorderSubtle gfx.Color
	BorderCard   gfx.Color
	BorderActive gfx.Color

	TextPrimary   gfx.Color
	TextSecondary gfx.Color
	TextMuted     gfx.Color

	PrimaryBtnBg      gfx.Color
	PrimaryBtnHoverBg gfx.Color
	PrimaryBtnFg      gfx.Color

	EmeraldText   gfx.Color
	EmeraldBar    gfx.Color
	EmeraldSoftBg gfx.Color
	EmeraldBorder gfx.Color

	AmberText   gfx.Color
	AmberBar    gfx.Color
	AmberSoftBg gfx.Color
	AmberBorder gfx.Color

	RoseText   gfx.Color
	RoseBar    gfx.Color
	RoseSoftBg gfx.Color
	RoseBorder gfx.Color

	SkyDot    gfx.Color
	VioletDot gfx.Color
	ZincBar   gfx.Color

	BrandIcon gfx.Icon
}

// ResolveIsDark determines whether the UI should render in dark appearance.
func ResolveIsDark(mode config.ThemeMode, sys app.Appearance) bool {
	switch mode {
	case config.ThemeModeLight:
		return false
	case config.ThemeModeDark:
		return true
	default:
		if sys == app.AppearanceLight {
			return false
		}
		return true
	}
}

// NativeAppearanceFor maps ThemeMode to Viva's native OS window/menu appearance pin.
func NativeAppearanceFor(mode config.ThemeMode) app.Appearance {
	switch mode {
	case config.ThemeModeLight:
		return app.AppearanceLight
	case config.ThemeModeDark:
		return app.AppearanceDark
	default:
		return app.AppearanceUnknown
	}
}

// ThemeIcon returns the toolbar icon matching the active ThemeMode setting.
func ThemeIcon(mode config.ThemeMode) gfx.Icon {
	switch mode {
	case config.ThemeModeLight:
		return IconSun
	case config.ThemeModeDark:
		return IconMoon
	default:
		return IconThemeAuto
	}
}

// ThemeTooltip returns a descriptive Chinese tooltip for the appearance toggle button.
func ThemeTooltip(mode config.ThemeMode) string {
	switch mode {
	case config.ThemeModeLight:
		return "外观：浅色模式（点击切换深色）"
	case config.ThemeModeDark:
		return "外观：深色模式（点击切换跟随系统）"
	default:
		return "外观：跟随系统（点击切换浅色）"
	}
}

// BuildTheme constructs Viva's gfx.Theme and EmberMesh's extended EmberPalette.
// Transition is zeroed so idle windows incur zero background animation frames.
func BuildTheme(isDark bool) (gfx.Theme, EmberPalette) {
	if isDark {
		t := gfx.DarkTheme()
		t.Metrics = t.Metrics.WithDensity(gfx.DensityCompact)
		t.Background = gfx.RGB(20, 19, 20) // #141314 Volcanic Carbon
		t.Foreground = gfx.RGB(245, 241, 240)
		t.Card = gfx.RGB(28, 27, 29)
		t.CardForeground = gfx.RGB(245, 241, 240)
		t.CardElevated = gfx.RGB(36, 34, 37)
		t.Popover = gfx.RGB(35, 33, 36)
		t.PopoverForeground = gfx.RGB(245, 241, 240)
		t.Muted = gfx.RGB(43, 41, 45)
		t.MutedForeground = gfx.RGB(169, 161, 160)
		t.Border = gfx.RGBA(255, 240, 236, 0.10)
		t.Hover = gfx.RGBA(255, 240, 236, 0.06)
		t.Input = gfx.RGBA(255, 240, 236, 0.12)
		t.Primary = gfx.RGB(245, 241, 240)
		t.PrimaryForeground = gfx.RGB(20, 19, 20)
		t.Secondary = gfx.RGB(43, 41, 45)
		t.SecondaryForeground = gfx.RGB(245, 241, 240)
		t.Success = gfx.RGB(74, 222, 128)
		t.Warning = gfx.RGB(232, 164, 76)
		t.Danger = gfx.RGB(232, 122, 130)
		t.Info = gfx.RGB(108, 182, 232)
		t.Metrics.ControlHeight = 28
		t.Metrics.RadiusControl = 6
		t.Metrics.RadiusSurface = 11
		t.Metrics.FontSizeS = 10.5
		t.Metrics.FontSizeM = 12
		t.Metrics.FontSizeL = 14
		t.Transition = gfx.Motion{}

		pal := EmberPalette{
			IsDark:            true,
			BgCanvas:          gfx.RGB(20, 19, 20),
			BgHeader:          gfx.RGB(20, 19, 20),
			BgFooter:          gfx.RGB(20, 19, 20),
			BgModal:           gfx.RGB(28, 27, 29),
			ModalBackdrop:     gfx.RGBA(0, 0, 0, 0.78),
			SurfaceCard:       gfx.RGBA(255, 240, 236, 0.035),
			SurfaceSubtle:     gfx.RGBA(255, 240, 236, 0.025),
			SurfaceHover:      gfx.RGBA(255, 240, 236, 0.055),
			SurfaceActive:     gfx.RGBA(255, 240, 236, 0.075),
			SegTrackBg:        gfx.RGBA(255, 240, 236, 0.04),
			SegActiveBg:       gfx.RGB(43, 41, 45),
			CodeBlockBg:       gfx.RGB(19, 18, 20),
			BorderSubtle:      gfx.RGBA(255, 240, 236, 0.065),
			BorderCard:        gfx.RGBA(255, 240, 236, 0.09),
			BorderActive:      gfx.RGBA(255, 240, 236, 0.17),
			TextPrimary:       gfx.RGB(245, 241, 240),
			TextSecondary:     gfx.RGB(217, 211, 210),
			TextMuted:         gfx.RGB(120, 112, 112),
			PrimaryBtnBg:      gfx.RGB(245, 241, 240),
			PrimaryBtnHoverBg: gfx.RGB(255, 252, 250),
			PrimaryBtnFg:      gfx.RGB(20, 19, 20),
			EmeraldText:       gfx.RGB(52, 211, 153),
			EmeraldBar:        gfx.RGB(52, 211, 153),
			EmeraldSoftBg:     gfx.RGBA(16, 185, 129, 0.12),
			EmeraldBorder:     gfx.RGBA(16, 185, 129, 0.24),
			AmberText:         gfx.RGB(251, 191, 36),
			AmberBar:          gfx.RGB(251, 191, 36),
			AmberSoftBg:       gfx.RGBA(251, 191, 36, 0.12),
			AmberBorder:       gfx.RGBA(251, 191, 36, 0.26),
			RoseText:          gfx.RGB(253, 164, 175),
			RoseBar:           gfx.RGB(251, 113, 133),
			RoseSoftBg:        gfx.RGBA(244, 63, 94, 0.13),
			RoseBorder:        gfx.RGBA(244, 63, 94, 0.28),
			SkyDot:            gfx.RGB(56, 189, 248),
			VioletDot:         gfx.RGB(167, 139, 250),
			ZincBar:           gfx.RGB(113, 113, 122),
			BrandIcon:         IconBrandDark,
		}
		return t, pal
	}

	// Crisp High-Contrast Light Theme (#FAFAFA canvas + #FFFFFF elevated cards)
	t := gfx.LightTheme()
	t.Metrics = t.Metrics.WithDensity(gfx.DensityCompact)
	t.Background = gfx.RGB(250, 250, 250) // Zinc-50
	t.Foreground = gfx.RGB(9, 9, 11)      // Zinc-950
	t.Card = gfx.RGB(255, 255, 255)
	t.CardForeground = gfx.RGB(9, 9, 11)
	t.CardElevated = gfx.RGB(255, 255, 255)
	t.Popover = gfx.RGB(255, 255, 255)
	t.PopoverForeground = gfx.RGB(9, 9, 11)
	t.Muted = gfx.RGB(244, 244, 245)
	t.MutedForeground = gfx.RGB(113, 113, 122)
	t.Border = gfx.RGBA(24, 24, 27, 0.10)
	t.Hover = gfx.RGBA(24, 24, 27, 0.05)
	t.Input = gfx.RGBA(24, 24, 27, 0.14)
	t.Primary = gfx.RGB(24, 24, 27)
	t.PrimaryForeground = gfx.RGB(250, 250, 250)
	t.Secondary = gfx.RGB(244, 244, 245)
	t.SecondaryForeground = gfx.RGB(24, 24, 27)
	t.Success = gfx.RGB(5, 150, 105)
	t.Warning = gfx.RGB(217, 119, 6)
	t.Danger = gfx.RGB(225, 29, 72)
	t.Info = gfx.RGB(2, 132, 199)
	t.Metrics.ControlHeight = 28
	t.Metrics.RadiusControl = 6
	t.Metrics.RadiusSurface = 11
	t.Metrics.FontSizeS = 10.5
	t.Metrics.FontSizeM = 12
	t.Metrics.FontSizeL = 14
	t.Transition = gfx.Motion{}

	pal := EmberPalette{
		IsDark:            false,
		BgCanvas:          gfx.RGB(250, 250, 250),
		BgHeader:          gfx.RGB(255, 255, 255),
		BgFooter:          gfx.RGB(255, 255, 255),
		BgModal:           gfx.RGB(255, 255, 255),
		ModalBackdrop:     gfx.RGBA(9, 9, 11, 0.36),
		SurfaceCard:       gfx.RGB(255, 255, 255),
		SurfaceSubtle:     gfx.RGB(244, 244, 245),
		SurfaceHover:      gfx.RGB(244, 244, 245),
		SurfaceActive:     gfx.RGB(255, 255, 255),
		SegTrackBg:        gfx.RGB(238, 238, 240),
		SegActiveBg:       gfx.RGB(255, 255, 255),
		CodeBlockBg:       gfx.RGB(244, 244, 245),
		BorderSubtle:      gfx.RGBA(24, 24, 27, 0.08),
		BorderCard:        gfx.RGBA(24, 24, 27, 0.10),
		BorderActive:      gfx.RGBA(24, 24, 27, 0.34),
		TextPrimary:       gfx.RGB(9, 9, 11),
		TextSecondary:     gfx.RGB(63, 63, 70),
		TextMuted:         gfx.RGB(113, 113, 122),
		PrimaryBtnBg:      gfx.RGB(24, 24, 27),
		PrimaryBtnHoverBg: gfx.RGB(39, 39, 42),
		PrimaryBtnFg:      gfx.RGB(250, 250, 250),
		EmeraldText:       gfx.RGB(5, 150, 105),  // Emerald-600
		EmeraldBar:        gfx.RGB(16, 185, 129), // Emerald-500
		EmeraldSoftBg:     gfx.RGBA(16, 185, 129, 0.10),
		EmeraldBorder:     gfx.RGBA(5, 150, 105, 0.25),
		AmberText:         gfx.RGB(180, 83, 9),   // Amber-700 for crisp legibility on white
		AmberBar:          gfx.RGB(245, 158, 11), // Amber-500
		AmberSoftBg:       gfx.RGBA(245, 158, 11, 0.12),
		AmberBorder:       gfx.RGBA(217, 119, 6, 0.28),
		RoseText:          gfx.RGB(190, 18, 60), // Rose-700
		RoseBar:           gfx.RGB(244, 63, 94), // Rose-500
		RoseSoftBg:        gfx.RGBA(225, 29, 72, 0.08),
		RoseBorder:        gfx.RGBA(225, 29, 72, 0.24),
		SkyDot:            gfx.RGB(2, 132, 199),  // Sky-600
		VioletDot:         gfx.RGB(124, 58, 237), // Violet-600
		ZincBar:           gfx.RGB(161, 161, 170),
		BrandIcon:         IconBrandLight,
	}
	return t, pal
}
