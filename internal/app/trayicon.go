package app

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sync"
)

type TrayBadgeState int

const (
	TrayStateHealthy TrayBadgeState = iota
	TrayStateRemoteQuota
	TrayStateWarning
	TrayStateCritical
	TrayStateBorrowing
)

type trayIconCacheKey struct {
	isLight bool
	state   TrayBadgeState
}

// trayIconCache caches badge-rendered tray PNGs keyed by (isLight, badgeState)
// (bounded to at most 10 entries) so high-frequency outbound updates avoid repeated
// PNG decode/encode work.
type trayIconCache struct {
	mu      sync.RWMutex
	entries map[trayIconCacheKey][]byte
}

func (c *trayIconCache) GetOrRender(isLight bool, state TrayBadgeState, basePNG []byte) []byte {
	if len(basePNG) == 0 {
		return basePNG
	}
	key := trayIconCacheKey{isLight: isLight, state: state}
	c.mu.RLock()
	if cached, ok := c.entries[key]; ok {
		c.mu.RUnlock()
		return cached
	}
	c.mu.RUnlock()

	rendered := RenderTrayIconWithBadge(basePNG, state)

	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[trayIconCacheKey][]byte, 10)
	}
	if existing, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return existing
	}
	c.entries[key] = rendered
	c.mu.Unlock()
	return rendered
}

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

// RenderTrayIconWithBadge overlays a crisp status indicator dot in the bottom-right
// corner of basePNG for Windows/Linux system trays (PRD U-01 & U-03).
func RenderTrayIconWithBadge(basePNG []byte, state TrayBadgeState) []byte {
	if len(basePNG) == 0 {
		return basePNG
	}
	src, err := png.Decode(bytes.NewReader(basePNG))
	if err != nil {
		return basePNG
	}

	bounds := src.Bounds()
	dst := image.NewRGBA(bounds)
	draw.Draw(dst, bounds, src, bounds.Min, draw.Src)

	w, h := bounds.Dx(), bounds.Dy()
	if w < 16 || h < 16 {
		return basePNG
	}

	var fill color.RGBA
	switch state {
	case TrayStateBorrowing:
		fill = color.RGBA{R: 34, G: 211, B: 238, A: 255} // cyan: someone borrowing our quota
	case TrayStateRemoteQuota:
		fill = color.RGBA{R: 249, G: 115, B: 22, A: 255} // vibrant orange: consuming another machine's quota
	case TrayStateWarning:
		fill = color.RGBA{R: 251, G: 191, B: 36, A: 255} // amber: low quota or needs login
	case TrayStateCritical:
		fill = color.RGBA{R: 244, G: 63, B: 94, A: 255} // rose/red: critical / exhausted
	default:
		fill = color.RGBA{R: 52, G: 211, B: 153, A: 255} // emerald: consuming local quota
	}
	ring := color.RGBA{R: 9, G: 9, B: 11, A: 255}

	r := w / 6
	if r < 4 {
		r = 4
	}
	ringR := r + max(2, r/3)
	cx := bounds.Max.X - ringR - 2
	cy := bounds.Max.Y - ringR - 2

	for y := cy - ringR; y <= cy+ringR; y++ {
		for x := cx - ringR; x <= cx+ringR; x++ {
			if !image.Pt(x, y).In(bounds) {
				continue
			}
			dx := x - cx
			dy := y - cy
			d2 := dx*dx + dy*dy
			if d2 <= r*r {
				dst.SetRGBA(x, y, fill)
			} else if d2 <= ringR*ringR {
				dst.SetRGBA(x, y, ring)
			}
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return basePNG
	}
	return out.Bytes()
}
