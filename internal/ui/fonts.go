package ui

import (
	"sync"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"embermesh/internal/ui/assets"
)

var registerFontOnce sync.Once

var proseFontFaceOnce = sync.OnceValue(func() gfx.FontFace {
	return gfx.FontStack(
		gfx.FontFamily("Inter"),
		"PingFang SC",
		"HarmonyOS Sans SC",
		"MiSans",
		"Noto Sans SC",
		"Source Han Sans SC",
		"Microsoft YaHei UI",
	)
})

var codeMonoFaceOnce = sync.OnceValue(func() gfx.MonoFace {
	return gfx.MonoStack(
		gfx.MonoFamily("JetBrains Mono"),
		"PingFang SC",
		"HarmonyOS Sans SC",
		"MiSans",
		"Noto Sans SC",
		"Source Han Sans SC",
		"Microsoft YaHei UI",
	)
})

// ProseFontFace returns the cached proportional font stack (Inter + modern CJK sans fallbacks).
func ProseFontFace() gfx.FontFace {
	return proseFontFaceOnce()
}

// CodeMonoFace returns the cached monospace font stack (JetBrains Mono + modern CJK sans fallbacks).
func CodeMonoFace() gfx.MonoFace {
	return codeMonoFaceOnce()
}

// InstallEmbeddedFonts registers embedded multi-weight Inter and JetBrains Mono fonts once per process.
// Platform CJK fallbacks remain active for Chinese glyphs via ProseFontFace / CodeMonoFace.
func InstallEmbeddedFonts() {
	registerFontOnce.Do(func() {
		interFonts := [][]byte{
			assets.InterRegularTTF,
			assets.InterMediumTTF,
			assets.InterSemiBoldTTF,
		}
		var interFamily string
		for _, data := range interFonts {
			if len(data) == 0 {
				continue
			}
			if family, _, err := app.RegisterFont(data); err == nil && family != "" && interFamily == "" {
				interFamily = family
			}
		}
		for _, data := range [][]byte{
			assets.JetBrainsMonoRegularTTF,
			assets.JetBrainsMonoMediumTTF,
		} {
			if len(data) == 0 {
				continue
			}
			_, _, _ = app.RegisterFont(data)
		}
		if interFamily != "" {
			if engine, ok := app.PlatformTextEngine().(gfx.FontFamilyAware); ok {
				engine.SetFontFamily(interFamily)
			}
		}
	})
}

func installEmbeddedFonts() {
	InstallEmbeddedFonts()
}
