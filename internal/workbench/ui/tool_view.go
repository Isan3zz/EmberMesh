package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/worktree"
)

type toolVisualMeta struct {
	kind       string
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
		return toolVisualMeta{kind: kind, icon: emui.IconTerminal, verb: "运行", inputTitle: "命令"}, target, rawIn
	case "write":
		return toolVisualMeta{kind: kind, icon: emui.IconPencil, verb: "写入", inputTitle: "写入内容"}, target, rawIn
	case "edit":
		return toolVisualMeta{kind: kind, icon: emui.IconPencil, verb: "编辑", inputTitle: "修改内容"}, target, rawIn
	case "read":
		return toolVisualMeta{kind: kind, icon: emui.IconFileText, verb: "读取", inputTitle: "目标路径"}, target, rawIn
	case "search":
		return toolVisualMeta{kind: kind, icon: emui.IconSearch, verb: "搜索", inputTitle: "检索条件"}, target, rawIn
	case "web":
		return toolVisualMeta{kind: kind, icon: emui.IconNetwork, verb: "联网", inputTitle: "请求目标"}, target, rawIn
	case "mcp":
		verb := tool.ToolName
		if tool.MCPServer != "" {
			verb = tool.MCPServer + "/" + verb
		}
		if verb == "" {
			verb = "MCP"
		}
		return toolVisualMeta{kind: kind, icon: emui.IconBrandAcp, verb: verb, inputTitle: "参数"}, target, rawIn
	default:
		verb := strings.TrimSpace(tool.ToolName)
		if verb == "" {
			verb = "调用工具"
		}
		return toolVisualMeta{kind: kind, icon: emui.IconBrandAcp, verb: verb, inputTitle: "参数"}, target, rawIn
	}
}

func isFileToolKind(kind string) bool {
	return kind == "read" || kind == "edit" || kind == "write"
}

func resolvedToolKind(tool *ToolCardItem, target, rawIn string) string {
	if tool == nil {
		return ""
	}
	if tool.ToolKind != "" {
		return tool.ToolKind
	}
	src := rawIn
	if src == "" {
		src = target
	}
	return harness.SummarizeToolCall(tool.ToolName, "", tool.MCPServer, src).Kind
}

func (c *StudioController) resolveToolCardFile(tool *ToolCardItem, target, rawIn string) (relPath string, line int, ok bool) {
	if tool == nil || !isFileToolKind(resolvedToolKind(tool, target, rawIn)) {
		return "", 0, false
	}
	if strings.TrimSpace(target) == "" && strings.TrimSpace(rawIn) == "" {
		return "", 0, false
	}
	wd := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir)
	if wd == "" {
		return "", 0, false
	}
	sig := target + "\x00" + rawIn
	index, indexRev := c.workspaceFileIndexFor(wd)
	if tool.resolvedChecked &&
		tool.resolvedWorkDir == wd &&
		tool.resolvedSig == sig &&
		tool.resolvedIndexRev == indexRev &&
		(tool.resolvedRelPath != "" || tool.resolvedDone == tool.Done) {
		return tool.resolvedRelPath, tool.resolvedLine, tool.resolvedRelPath != ""
	}
	var rel string
	var ln int
	var matched bool
	if index != nil {
		rel, ln, matched = index.ResolveToolFilePath(target, rawIn)
	} else {
		rel, ln, matched = worktree.ResolveToolFilePath(wd, target, rawIn)
	}
	tool.resolvedWorkDir = wd
	tool.resolvedSig = sig
	tool.resolvedDone = tool.Done
	tool.resolvedIndexRev = indexRev
	tool.resolvedChecked = true
	if matched {
		tool.resolvedRelPath = rel
		tool.resolvedLine = ln
		return rel, ln, true
	}
	tool.resolvedRelPath = ""
	tool.resolvedLine = 0
	return "", 0, false
}

func formatToolDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return emui.FormatDurationMs(ms)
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
	relPath, line, hasFile := c.resolveToolCardFile(tool, target, rawIn)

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
			ui.Row().Grow(1).Items(ui.Center).Gap(7).Clip().Children(func() {
				ui.Text(meta.verb).FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1).Shrink(0)
				if target != "" {
					if hasFile {
						fileLink := ui.Row().PadX(5).PadY(1).Radius(4).Items(ui.Center).Clip().
							Hit(ui.ID(), "打开工具文件 "+relPath).
							Tooltip("在右侧面板查看 " + formatFileLocation(relPath, line)).
							Hover(ui.Look{}.Background(sp.TintSky))
						fileLink.Children(func() {
							ui.Text(target).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.AccSky).Ellipsis()
						})
						if fileLink.Clicked() {
							c.openWorkspaceFileInInspector(relPath, line, false)
						}
					} else {
						ui.Text(target).Grow(1).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2).Ellipsis()
					}
				}
			})
		})
		ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
			if hasFile {
				openBtn := ui.Row().Size(20, 20).Center().Radius(5).
					Hit(ui.ID(), "在右侧打开 "+relPath).
					Tooltip("在右侧打开 " + relPath).
					Hover(ui.Look{}.Background(sp.BgActive))
				openBtn.Children(func() {
					ui.Icon(emui.IconFileText).Size(11.5, 11.5).Color(sp.Ink2)
				})
				if openBtn.Clicked() {
					c.openWorkspaceFileInInspector(relPath, line, false)
				}
			}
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
	relPath, line, hasFile := c.resolveToolCardFile(tool, target, rawIn)
	showDiffBtn := hasFile && (meta.kind == "edit" || meta.kind == "write") && c.diffPanel != nil && c.diffPanel.HasChangedFile(relPath)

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
				if hasFile {
					c.renderToolDrawerFileActions(sp, relPath, line, showDiffBtn)
					if inputBody != "" || outputBody != "" || !tool.Done {
						ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
					}
				}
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

func (c *StudioController) renderToolDrawerFileActions(sp StudioPalette, relPath string, line int, showDiffBtn bool) {
	loc := relPath
	if line > 0 {
		loc = fmt.Sprintf("%s:%d", relPath, line)
	}
	ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
		ui.Text(loc).Grow(1).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3).Ellipsis()
		ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
			if showDiffBtn {
				if viewerCompactPillBtn(sp, emui.IconEye, "查看变更", "在变更面板查看 "+relPath, false).Clicked() {
					c.openWorkspaceFileInInspector(relPath, 0, true)
				}
			}
			if viewerCompactPillBtn(sp, emui.IconFileText, "打开文件", "在文件面板打开 "+relPath, false).Clicked() {
				c.openWorkspaceFileInInspector(relPath, line, false)
			}
		})
	})
}
