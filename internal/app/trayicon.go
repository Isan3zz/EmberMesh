package app

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

type TrayBadgeState int

const (
	TrayStateHealthy TrayBadgeState = iota
	TrayStateRemoteQuota
	TrayStateWarning
	TrayStateCritical
	TrayStateBorrowing
)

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
	ring := color.RGBA{R: 15, G: 17, B: 23, A: 255}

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
