package ui

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// SegmentOption defines one tab in a 3-way segmented pill control.
type SegmentOption[T comparable] struct {
	ID       T
	Label    string
	DotColor gfx.Color
	HasDot   bool
}

// StatusDot renders a solid semantic status indicator circle.
func StatusDot(size float32, col gfx.Color) ui.Box {
	return ui.Row().Size(size, size).Radius(size / 2).Background(col).Shrink(0)
}

// ToolbarIconBtn renders a 24x24 quiet icon button for headers with active/amber states and hover tip.
func ToolbarIconBtn(pal EmberPalette, icon gfx.Icon, iconSize float32, tip string, active bool, amberHighlight bool) ui.Box {
	bg := gfx.Color{}
	fg := pal.TextMuted
	hoverBg := pal.SurfaceHover
	if amberHighlight {
		bg = pal.AmberSoftBg
		fg = pal.AmberText
	} else if active {
		bg = pal.SurfaceHover
		fg = pal.TextPrimary
	}

	btn := ui.Row().Size(24, 24).Shrink(0).Center().Radius(5.5).
		Hit(ui.ID(), tip).
		Tooltip(tip).
		Hover(ui.Look{}.Background(hoverBg))
	if bg.Alpha > 0 {
		btn.Background(bg)
	}
	btn.Children(func() {
		ic := ui.Icon(icon).Size(iconSize, iconSize).Color(fg)
		if !amberHighlight && !active {
			ic.StateFrom(btn).Hover(ui.Look{}.Color(pal.TextPrimary))
		}
	})
	return btn
}

// SmallActionBtn renders a compact pill button (Primary, Danger, or Subtle Secondary).
func SmallActionBtn(pal EmberPalette, label string, primary bool, danger bool, disabled bool) ui.Box {
	bg := pal.SurfaceHover
	border := pal.BorderCard
	fg := pal.TextSecondary
	hoverBg := pal.PrimaryBtnBg
	hoverFg := pal.PrimaryBtnFg

	if primary {
		bg = pal.PrimaryBtnBg
		border = pal.PrimaryBtnBg
		fg = pal.PrimaryBtnFg
		hoverBg = pal.PrimaryBtnHoverBg
		hoverFg = pal.PrimaryBtnFg
	} else if danger {
		bg = pal.RoseSoftBg
		border = pal.RoseBorder
		fg = pal.RoseText
		hoverBg = pal.RoseBorder
		hoverFg = pal.RoseText
	}

	btn := ui.Row().Height(24).PadX(9).Shrink(0).Items(ui.Center).Justify(ui.Center).Radius(6).
		Background(bg).Border(1, border)
	if disabled {
		btn.Opacity(0.42).HitWith(ui.ID(), label, gfx.HitOptions{Disabled: true})
	} else {
		btn.Hit(ui.ID(), label).Hover(ui.Look{}.Background(hoverBg))
	}
	btn.Children(func() {
		txt := ui.Text(label).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
		if !disabled && !primary && !danger {
			txt.StateFrom(btn).Hover(ui.Look{}.Color(hoverFg))
		}
	})
	return btn
}

// SegmentedBar renders a crisp N-column Linear/Raycast segmented selector.
func SegmentedBar[T comparable](pal EmberPalette, current T, options []SegmentOption[T]) (chosen T, changed bool) {
	chosen = current
	ui.Row().FillWidth().Pad(2).Gap(2).Radius(8).
		Background(pal.SegTrackBg).Border(1, pal.BorderSubtle).
		Children(func() {
			for _, opt := range options {
				item := opt
				isActive := item.ID == current
				cell := ui.Row().Grow(1).Basis(0).Height(25).Center().Gap(5).Radius(6).
					Hit(ui.ID(), item.Label)
				if isActive {
					cell.Background(pal.SegActiveBg)
					if !pal.IsDark {
						cell.Border(1, pal.BorderCard)
					} else {
						cell.Border(1, gfx.RGBA(255, 255, 255, 0.08))
					}
				} else {
					cell.Hover(ui.Look{}.Background(pal.SurfaceHover))
				}
				cell.Children(func() {
					if isActive && item.HasDot {
						StatusDot(6, item.DotColor)
					}
					fg := pal.TextMuted
					weight := gfx.WeightRegular
					if isActive {
						fg = pal.TextPrimary
						weight = gfx.WeightMedium
					}
					txt := ui.Text(item.Label).FontSize(11).Weight(weight).Color(fg)
					if !isActive {
						txt.StateFrom(cell).Hover(ui.Look{}.Color(pal.TextSecondary))
					}
				})
				if cell.Clicked() && !isActive {
					chosen = item.ID
					changed = true
				}
			}
		})
	return chosen, changed
}

// QuotaBarColor returns the semantic progress fill color for a quota window.
func QuotaBarColor(pal EmberPalette, pct float64, state string) gfx.Color {
	if state == "exhausted" || pct <= 15 {
		return pal.RoseBar
	}
	if state == "idle_unstarted" {
		return pal.ZincBar
	}
	if pct <= 40 {
		return pal.AmberBar
	}
	return pal.EmeraldBar
}

// QuotaProgressBar draws a sleek rounded progress track and proportional fill bar.
func QuotaProgressBar(pal EmberPalette, pct float64, state string, height float32) ui.Box {
	clamped := float32(pct)
	if clamped < 0 {
		clamped = 0
	} else if clamped > 100 {
		clamped = 100
	}
	fillCol := QuotaBarColor(pal, pct, state)
	trackCol := pal.BorderCard

	return ui.Row().Grow(1).Height(height).Radius(gfx.RadiusFull).Background(trackCol).Clip().
		Draw(func(d *ui.DrawContext) {
			if clamped <= 0 {
				return
			}
			w := d.Rect.Width * (clamped / 100.0)
			if w < height && w > 0 {
				w = height
			}
			d.Canvas.Rounded(ui.Rect{
				X:      d.Rect.X,
				Y:      d.Rect.Y,
				Width:  w,
				Height: d.Rect.Height,
			}, height/2, d.Fade(fillCol))
		})
}

// FeedbackBanner renders a dismissible emerald (ok) or rose (error) notification banner.
func FeedbackBanner(pal EmberPalette, ok bool, text string, onDismiss func()) {
	if text == "" {
		return
	}
	bg := pal.RoseSoftBg
	border := pal.RoseBorder
	fg := pal.RoseText
	if ok {
		bg = pal.EmeraldSoftBg
		border = pal.EmeraldBorder
		fg = pal.EmeraldText
	}
	ui.Row().FillWidth().PadX(10).PadY(7).Gap(8).Items(ui.Center).Radius(8).
		Background(bg).Border(1, border).
		Children(func() {
			ui.Wrap(text).Grow(1).FontSize(11).Color(fg)
			if onDismiss != nil {
				closeBtn := ui.Row().Size(18, 18).Shrink(0).Center().Radius(4).
					Hit(ui.ID(), "关闭提示").Hover(ui.Look{}.Background(pal.SurfaceHover))
				closeBtn.Children(func() {
					ui.Icon(IconClose).Size(12, 12).Color(fg)
				})
				if closeBtn.Clicked() {
					onDismiss()
				}
			}
		})
}
