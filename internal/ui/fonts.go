package ui

import (
	_ "embed"
	"sync"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

//go:embed assets/Inter-Medium.ttf
var interMediumTTF []byte

var registerFontOnce sync.Once

// installEmbeddedFonts registers Inter-Medium with the native OS text shaper once per process.
// Platform CJK fallbacks (DirectWrite / CoreText / Pango) remain active automatically for Chinese glyphs.
func installEmbeddedFonts() {
	registerFontOnce.Do(func() {
		if len(interMediumTTF) == 0 {
			return
		}
		family, _, err := app.RegisterFont(interMediumTTF)
		if err != nil || family == "" {
			return
		}
		if engine, ok := app.PlatformTextEngine().(gfx.FontFamilyAware); ok {
			engine.SetFontFamily(family)
		}
	})
}
