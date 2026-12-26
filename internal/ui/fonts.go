package ui

import (
	"sync"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"embermesh/internal/ui/assets"
)

var registerFontOnce sync.Once

// InstallEmbeddedFonts registers Inter-Medium with the native OS text shaper once per process.
// Platform CJK fallbacks (DirectWrite / CoreText / Pango) remain active automatically for Chinese glyphs.
func InstallEmbeddedFonts() {
	registerFontOnce.Do(func() {
		if len(assets.InterMediumTTF) == 0 {
			return
		}
		family, _, err := app.RegisterFont(assets.InterMediumTTF)
		if err != nil || family == "" {
			return
		}
		if engine, ok := app.PlatformTextEngine().(gfx.FontFamilyAware); ok {
			engine.SetFontFamily(family)
		}
	})
}

func installEmbeddedFonts() {
	InstallEmbeddedFonts()
}
