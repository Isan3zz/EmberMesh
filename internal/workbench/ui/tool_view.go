package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/harness"
)

// IconFileText is a compact Lucide-style document stroke icon for file read/write steps.
var IconFileText = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  1.8,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(14.5, 2.5),
		gfx.LineTo(6.5, 2.5),
		gfx.CubicTo(5.4, 2.5, 4.5, 3.4, 4.5, 4.5),
		gfx.LineTo(4.5, 19.5),
		gfx.CubicTo(4.5, 20.6, 5.4, 21.5, 6.5, 21.5),
		gfx.LineTo(17.5, 21.5),
		gfx.CubicTo(18.6, 21.5, 19.5, 20.6, 19.5, 19.5),
		gfx.LineTo(19.5, 7.5),
		gfx.ClosePath(),
		gfx.MoveTo(14.0, 2.5),
		gfx.LineTo(14.0, 8.0),
		gfx.LineTo(19.5, 8.0),
		gfx.MoveTo(8.5, 13.0),
		gfx.LineTo(15.5, 13.0),
		gfx.MoveTo(8.5, 17.0),
		gfx.LineTo(13.5, 17.0),
	},
}

// IconSearch is a compact Lucide-style magnifying glass stroke icon for search/grep steps.
var IconSearch = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  1.85,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(11.0, 3.5),
		gfx.CubicTo(15.14, 3.5, 18.5, 6.86, 18.5, 11.0),
		gfx.CubicTo(18.5, 15.14, 15.14, 18.5, 11.0, 18.5),
		gfx.CubicTo(6.86, 18.5, 3.5, 15.14, 3.5, 11.0),
		gfx.CubicTo(3.5, 6.86, 6.86, 3.5, 11.0, 3.5),
		gfx.MoveTo(20.5, 20.5),
		gfx.LineTo(16.65, 16.65),
	},
}

type toolVisualMeta struct {
	icon       gfx.Icon
	verb       string
	inputTitle string
}

func resolveToolVisualMeta(tool *ToolCardItem) (toolVisualMeta, string, string) {
	kind := tool.ToolKind
	target := tool.InputSummary
	rawIn := tool.RawInput
	if kind == "" {
		src := rawIn
		if src == "" {
			src = target
		}
		sum := harness.SummarizeToolCall(tool.ToolName, "", tool.MCPServer, src)
		kind, target = sum.Kind, sum.InputSummary
		if rawIn == "" {
			rawIn = sum.RawInput
		}
	}
	switch kind {
	case "shell":
		return toolVisualMeta{icon: emui.IconTerminal, verb: "运行", inputTitle: "命令"}, target, rawIn
	case "write":
		return toolVisualMeta{icon: IconPencil, verb: "写入", inputTitle: "写入内容"}, target, rawIn
	case "edit":
		return toolVisualMeta{icon: IconPencil, verb: "编辑", inputTitle: "修改内容"}, target, rawIn
	case "read":
		return toolVisualMeta{icon: IconFileText, verb: "读取", inputTitle: "目标路径"}, target, rawIn
	case "search":
		return toolVisualMeta{icon: IconSearch, verb: "搜索", inputTitle: "检索条件"}, target, rawIn
	case "web":
		return toolVisualMeta{icon: emui.IconNetwork, verb: "联网", inputTitle: "请求目标"}, target, rawIn
	case "mcp":
		verb := tool.ToolName
		if tool.MCPServer != "" {
			verb = tool.MCPServer + "/" + verb
		}
		if verb == "" {
			verb = "MCP"
		}
		return toolVisualMeta{icon: IconBrandAcp, verb: verb, inputTitle: "参数"}, target, rawIn
	default:
		verb := strings.TrimSpace(tool.ToolName)
		if verb == "" {
			verb = "调用工具"
		}
		return toolVisualMeta{icon: IconBrandAcp, verb: verb, inputTitle: "参数"}, target, rawIn
	}
}

func formatToolDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

func (c *StudioController) renderToolTimeline(sp StudioPalette, msg *ChatMessage) {
	c.renderToolSlice(sp, msg.Tools, &msg.ToolsExpanded, msg.TurnID)
}

func (c *StudioController) renderToolSlice(sp StudioPalette, tools []ToolCardItem, expanded *bool, toggleKey string) {
	if len(tools) == 0 {
		return
	}
	hasActiveOrErr := false
	for i := range tools {
		if !tools[i].Done || tools[i].IsError {
			hasActiveOrErr = true
			break
		}
	}
	if len(tools) > 4 && !hasActiveOrErr && !*expanded {
		hdr := ui.Row().PadX(8).PadY(5).Radius(7).Items(ui.Center).Gap(6).
			Hit(ui.ID(), "展开工具步骤 "+toggleKey).
			Hover(ui.Look{}.Background(sp.BgHover))
		hdr.Children(func() {
			ui.Icon(emui.IconChevronRight).Size(11, 11).Color(sp.Ink3)
			ui.Icon(emui.IconCheck).Size(12, 12).Color(sp.AccEmerald)
			ui.Text(fmt.Sprintf("已执行 %d 步工具调用", len(tools))).FontSize(12).Color(sp.Ink2)
		})
		if hdr.Clicked() {
			*expanded = true
		}
		return
	}

	ui.Column().FillWidth().Gap(3).Children(func() {
		if len(tools) > 4 && !hasActiveOrErr && *expanded {
			hdr := ui.Row().PadX(8).PadY(4).Radius(7).Items(ui.Center).Gap(6).
				Hit(ui.ID(), "收起工具步骤 "+toggleKey).
				Hover(ui.Look{}.Background(sp.BgHover))
			hdr.Children(func() {
				ui.Icon(emui.IconChevronDown).Size(11, 11).Color(sp.Ink3)
				ui.Text(fmt.Sprintf("收起 %d 步工具调用", len(tools))).FontSize(11.5).Color(sp.Ink3)
			})
			if hdr.Clicked() {
				*expanded = false
			}
		}

		renderRows := func() {
			ui.Column().Grow(1).Gap(3).Children(func() {
				for i := range tools {
					c.renderToolTimelineRow(sp, &tools[i])
				}
			})
		}

		if len(tools) >= 2 {
			ui.Row().FillWidth().Items(ui.Stretch).Gap(8).PadLeft(6).Children(func() {
				ui.Column().Width(2).FillHeight().PadY(6).Shrink(0).Children(func() {
					ui.Row().Fill().Radius(1).Background(sp.LineDefault)
				})
				renderRows()
			})
		} else {
			renderRows()
		}
	})
}

func (c *StudioController) renderToolTimelineRow(sp StudioPalette, tool *ToolCardItem) {
	meta, target, rawIn := resolveToolVisualMeta(tool)

	iconCol := sp.Ink3
	if !tool.Done {
		iconCol = sp.AccSky
	} else if tool.IsError {
		iconCol = sp.AccRose
	}

	hdr := ui.Row().FillWidth().PadX(8).PadY(5).Radius(7).Items(ui.Center).Justify(ui.Between).Gap(8).
		Hit(ui.ID(), "工具调用 "+tool.Key).
		Hover(ui.Look{}.Background(sp.BgHover))
	if tool.IsError {
		hdr.Background(sp.TintRose)
	} else if tool.Expanded {
		hdr.Background(sp.BgPill)
	}
	hdr.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(7).Clip().Children(func() {
			ui.Icon(meta.icon).Size(13, 13).Color(iconCol).Shrink(0)
			ui.Row().Grow(1).Items(ui.Baseline).Gap(7).Clip().Children(func() {
				ui.Text(meta.verb).FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1).Shrink(0)
				if target != "" {
					ui.Text(target).Grow(1).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2).Ellipsis()
				}
			})
		})
		ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
			if !tool.Done {
				ui.Spinner().Size(11, 11)
			} else if tool.IsError {
				ui.Icon(emui.IconClose).Size(11, 11).Color(sp.AccRose)
			} else {
				ui.Icon(emui.IconCheck).Size(11.5, 11.5).Color(sp.AccEmerald)
			}
			if dur := formatToolDuration(tool.DurationMs); dur != "" {
				ui.Text(dur).FontSize(11.5).Color(sp.Ink3)
			}
			chev := emui.IconChevronRight
			chevCol := sp.Ink4
			if tool.Expanded {
				chev = emui.IconChevronDown
				chevCol = sp.Ink2
			}
			ui.Icon(chev).Size(10.5, 10.5).Color(chevCol)
		})
	})
	if hdr.Clicked() {
		tool.Expanded = !tool.Expanded
	}
	if tool.Expanded {
		c.renderToolDetailDrawer(sp, meta, target, rawIn, tool)
	}
}

func (c *StudioController) renderToolDetailDrawer(sp StudioPalette, meta toolVisualMeta, target, rawIn string, tool *ToolCardItem) {
	inputBody := strings.TrimSpace(rawIn)
	if inputBody == "" {
		inputBody = strings.TrimSpace(target)
	}
	outputBody := strings.TrimSpace(tool.OutputPreview)
	if outputBody != "" {
		outputBody = harness.FormatToolOutput(outputBody)
	}

	borderCol := sp.LineSubtle
	if tool.IsError {
		borderCol = studioWithAlpha(sp.AccRose, 0.35)
	}

	ui.Column().FillWidth().PadLeft(20).PadTop(2).PadBottom(4).Children(func() {
		ui.Column().FillWidth().PadX(10).PadY(8).Gap(6).Radius(8).
			Background(sp.BgCode).Border(1, borderCol).
			Children(func() {
				if inputBody != "" {
					ui.Column().FillWidth().Gap(3).Children(func() {
						ui.Text(meta.inputTitle).FontSize(10.5).Weight(gfx.WeightMedium).Color(sp.Ink3)
						ui.Wrap(harness.TruncatePreview(inputBody, 1200)).FontSize(11.5).MonoFace(emui.CodeMonoFace()).LineHeight(18).Color(sp.Ink1)
					})
				}
				if outputBody != "" {
					if inputBody != "" {
						ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
					}
					outLabel := "输出"
					outLabelCol := sp.Ink3
					outTextCol := sp.Ink2
					if tool.IsError {
						outLabel = "错误输出"
						outLabelCol = sp.AccRose
						outTextCol = sp.AccRose
					}
					ui.Column().FillWidth().Gap(3).Children(func() {
						ui.Text(outLabel).FontSize(10.5).Weight(gfx.WeightMedium).Color(outLabelCol)
						ui.Wrap(harness.TruncatePreview(outputBody, 1600)).FontSize(11.5).MonoFace(emui.CodeMonoFace()).LineHeight(18).Color(outTextCol)
					})
				} else if !tool.Done {
					ui.Text("正在执行中…").FontSize(11).Color(sp.Ink3)
				} else if inputBody == "" {
					ui.Text("无更多输出").FontSize(11).Color(sp.Ink3)
				}
			})
	})
}
