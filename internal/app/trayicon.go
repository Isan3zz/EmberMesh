package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// AdaptTrayIconForLightSurface recolors the light-silver neutral flame of the
// dark-surface base tray PNG into the Zinc charcoal gradient used by IconBrandLight
// (#52525B -> #3F3F46) so the tray icon stays crisp and consistent with the light
// UI brand icon on light taskbars. Warm flame pixels and alpha are preserved untouched.
func AdaptTrayIconForLightSurface(basePNG []byte) []byte {
	if len(basePNG) == 0 {
		return basePNG
	}
	src, err := png.Decode(bytes.NewReader(basePNG))
	if err != nil {
		return basePNG
	}

	bounds := src.Bounds()
	minY := bounds.Max.Y
	maxY := bounds.Min.Y - 1

	isNeutralBright := func(px color.NRGBA) bool {
		if px.A == 0 {
			return false
		}
		mx := max(px.R, max(px.G, px.B))
		mn := min(px.R, min(px.G, px.B))
		return mx >= 120 && mx-mn <= 40
	}

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			px := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			if isNeutralBright(px) {
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxY < minY {
		return basePNG
	}

	// Match IconBrandLight left flame vertical gradient: #52525B -> #3F3F46.
	const (
		topR, topG, topB = 82.0, 82.0, 91.0
		botR, botG, botB = 63.0, 63.0, 70.0
	)
	span := float64(maxY - minY)

	dst := image.NewNRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		t := 0.0
		if span > 0 {
			t = float64(y-minY) / span
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
		}
		cr := uint8(math.Round(topR + t*(botR-topR)))
		cg := uint8(math.Round(topG + t*(botG-topG)))
		cb := uint8(math.Round(topB + t*(botB-topB)))

		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			px := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			if isNeutralBright(px) {
				px.R = cr
				px.G = cg
				px.B = cb
			}
			dst.SetNRGBA(x, y, px)
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return basePNG
	}
	return out.Bytes()
}
