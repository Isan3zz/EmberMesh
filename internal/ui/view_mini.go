package ui

import (
	"fmt"
	"math"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// renderMiniHUD renders the compact 292x72 floating HUD bar (PRD V-UI-06).
func (c *Controller) renderMiniHUD(pal EmberPalette) {
	snap := c.state.Snapshot
	attr := resolveRouteAttribution(snap, pal)
	effCfg := effectiveRoutingConfig(snap, c.state.Config)
	meshProviders := collectMeshProviders(snap, effCfg)
	hasSplit := len(effCfg.ProviderRoutes) > 0 && len(meshProviders) > 0

	title := "本机 · 未配置凭证"
	dotCol := attr.DotColor
	if !attr.InFlight && hasSplit {
		title = formatMiniSplitTitle(meshProviders, snap, effCfg, pal)
		dotCol = pal.SkyDot
	} else if attr.IsSelf {
		if attr.HasCreds {
			title = "本机自有额度"
		}
	} else if attr.IsPartner {
		title = "搭子 · " + attr.NodeName
	} else {
		title = "远端 · " + attr.NodeName
	}

	pctVal := 0.0
	if attr.HasRemaining {
		pctVal = attr.RemainingPct
	} else if attr.HasCreds {
		pctVal = 100.0
	}

	pctText := "--"
	if attr.HasRemaining {
		pctText = fmt.Sprintf("%d%%", int(math.Round(attr.RemainingPct)))
	}

	var selfCnt, remoteCnt int64
	if snap != nil {
		selfCnt = snap.Outbound.SessionSelfCount
		remoteCnt = snap.Outbound.SessionRemoteCount
	}

	ui.Column().Fill().PadX(12).PadY(9).Justify(ui.Between).
		Background(pal.BgCanvas).Border(1, pal.BorderActive).MovesWindow().
		Children(func() {
			// Top Row: Brand + Attribution + Actions
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
					ui.Icon(pal.BrandIcon).Size(15, 15).Shrink(0)
					StatusDot(6, dotCol)
					ui.Text(title).Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
				})

				ui.Row().Shrink(0).Items(ui.Center).Gap(3).Children(func() {
					if attr.InFlight {
						ui.Row().PadX(6).PadY(2).Radius(4).Background(pal.SurfaceHover).Children(func() {
							ui.Text("推理中").FontSize(10).Weight(gfx.WeightMedium).Color(pal.TextSecondary)
						})
					}
					expandBtn := ToolbarIconBtn(pal, IconExpand, 12, "展开完整面板", false, false)
					if expandBtn.Clicked() {
						c.svc.SetMiniMode(false)
					}
					hideBtn := ToolbarIconBtn(pal, IconMinus, 13, "收起到系统托盘", false, false)
					if hideBtn.Clicked() {
						c.svc.HideToTray()
					}
				})
			})

			// Bottom Row: Quota Bar + Pct + Session Ratio
			ui.Row().FillWidth().Items(ui.Center).Gap(9).Children(func() {
				ui.Row().Grow(1).Height(3.5).Radius(gfx.RadiusFull).Background(pal.BorderCard).Clip().
					Draw(func(d *ui.DrawContext) {
						clamped := float32(max(0.0, min(100.0, pctVal)))
						if clamped <= 0 {
							return
						}
						w := d.Rect.Width * (clamped / 100.0)
						if w < 3.5 {
							w = 3.5
						}
						d.Canvas.Rounded(ui.Rect{
							X: d.Rect.X, Y: d.Rect.Y, Width: w, Height: d.Rect.Height,
						}, 2, d.Fade(attr.DotColor))
					})

				ui.Text(pctText).FontSize(10.5).MonoFace(CodeMonoFace()).Color(pal.TextSecondary).Shrink(0)
				ui.Text(fmt.Sprintf("%d/%d", selfCnt, remoteCnt)).FontSize(10.5).MonoFace(CodeMonoFace()).Color(pal.TextMuted).Shrink(0)
			})
		})
}
