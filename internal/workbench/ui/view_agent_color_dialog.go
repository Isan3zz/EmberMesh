package ui

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
)

var curatedAgentAccentHexes = []string{
	"#D97757",
	"#10A37F",
	"#3B82F6",
	"#8B5CF6",
	"#EC4899",
	"#D97706",
	"#06B6D4",
	"#64748B",
}

func (c *StudioController) openAgentColorDialog(agentKind string) {
	m := &c.state.AgentMgr
	hexStr := c.agentAccentHex(agentKind)
	col, ok := ParseHexColor(hexStr)
	if !ok {
		col = studioAgentAccentColor(c.studioPalette(), agentKind)
		hexStr = FormatHexColor(col)
	}
	m.ColorDlgAgentKind = agentKind
	m.ColorDlgDraft = col
	m.ColorDlgHexInput = hexStr
	m.ColorDlgLastHex = hexStr
	m.ColorDlgPicker = ui.ColorPickerState{}
	m.ColorDlgOpen = true
}

func (c *StudioController) closeAgentColorDialog() {
	c.state.AgentMgr.ColorDlgOpen = false
}

func (c *StudioController) setAgentColorDialogDraft(col gfx.Color) {
	m := &c.state.AgentMgr
	m.ColorDlgDraft = col
	hexStr := FormatHexColor(col)
	m.ColorDlgHexInput = hexStr
	m.ColorDlgLastHex = hexStr
}

func (c *StudioController) saveAgentColorDialog() {
	m := &c.state.AgentMgr
	kind := m.ColorDlgAgentKind
	if kind == "" {
		c.closeAgentColorDialog()
		return
	}
	col := m.ColorDlgDraft
	if live, open := m.ColorDlgPicker.Draft(); open {
		col = live
	}
	finalHex := FormatHexColor(col)
	defaultHex := DefaultAgentAccentHex(kind)
	if strings.EqualFold(finalHex, defaultHex) {
		delete(c.state.AgentAccentColors, kind)
	} else {
		if c.state.AgentAccentColors == nil {
			c.state.AgentAccentColors = make(map[string]string)
		}
		c.state.AgentAccentColors[kind] = finalHex
	}
	c.persistLayoutPrefs()
	c.closeAgentColorDialog()
}

func (c *StudioController) renderAgentColorDialog(pal emui.EmberPalette) {
	sp := c.studioPalette()
	m := &c.state.AgentMgr
	ag, ok := c.state.agentByKind(m.ColorDlgAgentKind)
	if !ok {
		c.closeAgentColorDialog()
		return
	}

	// Sync manual HEX typing without creating a feedback loop with ColorPicker/swatches.
	if m.ColorDlgHexInput != m.ColorDlgLastHex {
		m.ColorDlgLastHex = m.ColorDlgHexInput
		if parsed, valid := ParseHexColor(m.ColorDlgHexInput); valid {
			m.ColorDlgDraft = parsed
		}
	}

	previewColor := m.ColorDlgDraft
	if live, open := m.ColorDlgPicker.Draft(); open {
		previewColor = live
	}
	draftHex := FormatHexColor(previewColor)
	defaultHex := DefaultAgentAccentHex(ag.Kind)
	swatches := agentAccentSwatchesForKind(ag.Kind)

	backdrop := ui.Column().Fill().Pad(24).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "标识色弹窗遮罩")
	backdrop.Children(func() {
		ui.Column().Width(360).Pad(16).Gap(14).Radius(14).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), "设置会话标识色").
			Children(func() {
				// Header
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
					ui.Text(ag.Name + " · 会话标识色").FontSize(13.5).Weight(gfx.WeightSemibold).Color(sp.Ink1).Ellipsis()
					if emui.ToolbarIconBtn(pal, emui.IconClose, 13, "关闭标识色弹窗", false, false).Clicked() {
						c.closeAgentColorDialog()
					}
				})

				// Live Sidebar Thread Card Preview using exact renderThreadAgentEdgeWashWithColor
				ui.Column().FillWidth().Gap(6).Children(func() {
					ui.Text("侧栏会话卡片实时预览").FontSize(11).Color(sp.Ink3)
					ui.Stack().FillWidth().Radius(8).Clip().Background(sp.BgActive).Border(1, sp.LineSubtle).Children(func() {
						renderThreadAgentEdgeWashWithColor(sp, previewColor, true)
						ui.Column().FillWidth().PadLeft(12).PadRight(10).PadY(9).Gap(4).Children(func() {
							ui.Row().FillWidth().Items(ui.Baseline).Justify(ui.Between).Gap(6).Children(func() {
								ui.Text("示例会话 · 代码架构审查").Grow(1).FontSize(12.5).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
								ui.Text("刚刚").Shrink(0).FontSize(11).Color(sp.Ink3)
							})
							ui.Text("本机 · " + ag.Name).FontSize(10.5).Color(sp.Ink3).Ellipsis()
						})
					})
				})

				// 8 Curated Swatches
				ui.Column().FillWidth().Gap(8).Children(func() {
					ui.Row().FillWidth().Items(ui.Baseline).Justify(ui.Between).Children(func() {
						ui.Text("预设标识色").FontSize(11).Color(sp.Ink3)
						ui.Text(draftHex).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2)
					})
					ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
						for _, hexStr := range swatches {
							h := hexStr
							col, _ := ParseHexColor(h)
							selected := strings.EqualFold(draftHex, h)
							sw := ui.ColorSwatch(col, selected, "选择标识色 "+h).Size(28, 28).Flush()
							if sw.Clicked() {
								c.setAgentColorDialogDraft(col)
							}
						}
					})
				})

				// Custom Viva ColorPicker + HEX Input + Reset Default
				ui.Column().FillWidth().Gap(6).Children(func() {
					ui.Text("自定义色值").FontSize(11).Color(sp.Ink3)
					ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
						ui.ColorPicker(&m.ColorDlgPicker, &m.ColorDlgDraft, "自定义标识色").Live(true).RoundTrigger()
						if m.ColorDlgPicker.Applied() {
							hexStr := FormatHexColor(m.ColorDlgDraft)
							m.ColorDlgHexInput = hexStr
							m.ColorDlgLastHex = hexStr
						}
						ui.TextField(&m.ColorDlgHexInput, "自定义色值 HEX", "#RRGGBB").
							Grow(1).MonoFace(emui.CodeMonoFace()).FontSize(11.5)
						if !strings.EqualFold(draftHex, defaultHex) {
							resetBtn := ui.Row().Height(30).PadX(10).Center().Radius(8).Shrink(0).
								Background(sp.BgElevated).Border(1, sp.LineDefault).
								Hit(ui.ID(), "恢复默认标识色").
								Hover(ui.Look{}.Background(sp.BgHover))
							resetBtn.Children(func() {
								ui.Text("恢复默认").FontSize(11.5).Color(sp.Ink2)
							})
							if resetBtn.Clicked() {
								if defCol, ok := ParseHexColor(defaultHex); ok {
									c.setAgentColorDialogDraft(defCol)
								}
							}
						}
					})
				})

				// Footer
				ui.Row().FillWidth().Justify(ui.End).Gap(8).PadTop(2).Children(func() {
					cancelBtn := ui.Row().Height(32).PadX(14).Center().Radius(8).
						Background(sp.BgElevated).Border(1, sp.LineDefault).
						Hit(ui.ID(), "取消标识色设置").
						Hover(ui.Look{}.Background(sp.BgHover))
					cancelBtn.Children(func() {
						ui.Text("取消").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink2)
					})
					if cancelBtn.Clicked() {
						c.closeAgentColorDialog()
					}

					saveBtn := ui.Row().Height(32).PadX(16).Center().Radius(8).
						Background(sp.BtnPrimaryBg).
						Hit(ui.ID(), "保存会话标识色").
						Hover(ui.Look{}.Opacity(0.92))
					saveBtn.Children(func() {
						ui.Text("保存颜色").FontSize(12).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
					})
					if saveBtn.Clicked() {
						c.saveAgentColorDialog()
					}
				})
			})
	})
}

func agentAccentSwatchesForKind(agentKind string) []string {
	defHex := strings.ToUpper(DefaultAgentAccentHex(agentKind))
	out := make([]string, 0, len(curatedAgentAccentHexes))
	out = append(out, defHex)
	seen := map[string]bool{defHex: true}
	for _, h := range curatedAgentAccentHexes {
		up := strings.ToUpper(h)
		if seen[up] {
			continue
		}
		seen[up] = true
		out = append(out, up)
		if len(out) >= 8 {
			break
		}
	}
	return out
}
