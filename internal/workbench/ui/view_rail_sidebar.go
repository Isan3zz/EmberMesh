package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
)

// renderAgentRail renders the prototype leftmost 52px Agent switcher rail with official
// vector brand marks, active left accent pill, and bottom Theme + Settings gear icons.
func (c *StudioController) renderAgentRail() {
	sp := c.studioPalette()

	ui.Column().Width(StudioAgentRailW).FillHeight().PadY(12).Items(ui.Center).Justify(ui.Between).
		Background(sp.BgRail).
		Children(func() {
			// Top: Enabled Agent icons + optional divider + Add / Manage Agent button
			ui.Column().FillWidth().Items(ui.Center).Gap(8).Children(func() {
				enabled := c.state.enabledAgents()
				for _, ag := range enabled {
					c.renderRailAgentButton(sp, ag)
				}

				if len(enabled) > 0 {
					ui.Row().Width(20).Height(1).Background(sp.LineDefault)
				}

				addBtn := ui.Row().Size(36, 36).Center().Radius(10).
					Hit(ui.ID(), "添加自定义 ACP Agent").
					Tooltip("扫描、登录与管理本地编程 Agent（含自定义 ACP）").
					Hover(ui.Look{}.Background(sp.BgHover))
				addBtn.Children(func() {
					ui.Icon(IconPlus).Size(16, 16).Color(sp.Ink3)
				})
				if addBtn.Clicked() {
					c.openAgentManagerModal()
				}
			})

			// Bottom: Theme toggle + Settings gear (matching prototype & modern IDE rail)
			ui.Column().Items(ui.Center).Gap(6).Children(func() {
				themeBtn := ui.Row().Size(36, 36).Center().Radius(10).
					Hit(ui.ID(), "切换深浅外观").
					Tooltip(emui.ThemeTooltip(c.state.Config.ThemeMode)).
					Hover(ui.Look{}.Background(sp.BgHover))
				themeBtn.Children(func() {
					ui.Icon(emui.ThemeIcon(c.state.Config.ThemeMode)).Size(16, 16).Color(sp.Ink3)
				})
				if themeBtn.Clicked() {
					c.cycleThemeAsync()
				}

				gearActive := c.state.ShowSettingsModal
				gearFg := sp.Ink3
				if gearActive {
					gearFg = sp.Ink1
				}
				gearBtn := ui.Row().Size(36, 36).Center().Radius(10).
					Hit(ui.ID(), "账号与网络设置").
					Tooltip("设置（订阅账号、远程设备连接）").
					Hover(ui.Look{}.Background(sp.BgHover))
				if gearActive {
					gearBtn.Background(sp.BgActive)
				}
				gearBtn.Children(func() {
					ui.Icon(IconSettings).Size(16, 16).Color(gearFg)
				})
				if gearBtn.Clicked() {
					c.openSettingsModal(SettingsTabAccounts)
				}
			})
		})
}

func (c *StudioController) renderRailAgentButton(sp StudioPalette, desc AgentDescriptor) {
	isActive := c.state.ActiveAgentKind == desc.Kind
	isRunning := c.state.agentHasRunningThread(desc.Kind)
	hasUnread := c.state.agentHasUnreadThread(desc.Kind)
	bestPct := c.bestPoolQuotaForProvider(desc.ProviderKey)

	tip := desc.Name
	if bestPct >= 0 {
		tip = fmt.Sprintf("%s · 网格最高余量 %.0f%%", desc.Name, bestPct)
	}

	fg := sp.Ink3
	if isActive {
		fg = c.agentAccentColor(sp, desc.Kind)
	}

	ui.Row().FillWidth().Height(36).Items(ui.Center).Children(func() {
		// Left 2.5px active vertical bar (exact prototype rail-item.active::before)
		barCol := gfx.Color{}
		if isActive {
			barCol = sp.Ink1
		}
		ui.Row().Width(3).Height(18).Radius(2).Background(barCol)
		ui.Row().Width(5)

		btn := ui.Row().Size(36, 36).Center().Radius(10).
			Hit(ui.ID(), "Agent "+desc.Name).
			Tooltip(tip).
			Hover(ui.Look{}.Background(sp.BgHover))
		if isActive {
			btn.Background(sp.BgActive)
		}
		btn.Children(func() {
			ui.Stack().Fill().Children(func() {
				ui.Row().Fill().Center().Children(func() {
					ui.Icon(desc.Icon).Size(18, 18).Color(fg)
				})
				if isRunning {
					ui.Row().Fill().Justify(ui.End).Pad(5).Children(func() {
						emui.StatusDot(6, sp.AccAmber)
					})
				} else if hasUnread {
					ui.Row().Fill().Justify(ui.End).Pad(5).Children(func() {
						emui.StatusDot(6, sp.AccEmerald)
					})
				}
			})
		})
		if btn.Clicked() {
			c.switchAgent(desc.Kind)
		}
	})
}

// renderThreadSidebar renders the prototype 244px project-grouped conversation sidebar.
func (c *StudioController) renderThreadSidebar(_ emui.EmberPalette) {
	sp := c.studioPalette()
	ag := c.state.activeAgent()
	bestPct := c.bestPoolQuotaForProvider(ag.ProviderKey)
	subText := "网格算力就绪"
	if bestPct >= 0 {
		subText = fmt.Sprintf("可用余量最高 %.0f%%", bestPct)
	}

	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		// Agent Identity + Soft Cindy/T3 New Chat & compact Add Project icon button
		ui.Column().FillWidth().PadX(12).PadTop(12).PadBottom(10).Gap(10).Children(func() {
			ui.Column().FillWidth().Gap(2).Children(func() {
				ui.Text(ag.Name).FontSize(13).Weight(gfx.WeightSemibold).Color(sp.Ink1).Ellipsis()
				ui.Text(subText).FontSize(11).Color(sp.Ink3).Ellipsis()
			})

			ui.Row().FillWidth().Gap(6).Children(func() {
				newChatBtn := ui.Row().Grow(1).Height(32).PadX(10).Items(ui.Center).Radius(8).Gap(7).
					Background(sp.BgActive).Border(1, sp.LineSubtle).
					Hit(ui.ID(), "新建对话").
					Tooltip("直接打开新对话页面").
					Hover(ui.Look{}.Background(sp.BgHover))
				newChatBtn.Children(func() {
					ui.Icon(IconPlus).Size(13, 13).Color(sp.Ink2)
					ui.Text("新建对话").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
				})
				if newChatBtn.Clicked() {
					c.openNewDraftChat("")
				}

				newProjBtn := ui.Row().Size(32, 32).Center().Radius(8).Shrink(0).
					Border(1, sp.LineSubtle).
					Hit(ui.ID(), "新建项目").
					Tooltip("导入本地仓库或新建项目目录").
					Hover(ui.Look{}.Background(sp.BgHover))
				newProjBtn.Children(func() {
					ui.Icon(IconFolderPlus).Size(14, 14).Color(sp.Ink2)
				})
				if newProjBtn.Clicked() {
					c.state.NewProjError = ""
					c.state.ShowNewProjectDlg = true
				}
			})
		})

		ui.Row().FillWidth().PadX(12).Children(func() {
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		})

		// Scrollable project-grouped sessions list
		ui.Scroll().Grow(1).FillWidth().Children(func() {
			c.renderSidebarProjectList(sp)
		})

		c.renderSidebarFooter(sp)
	})
}

func (c *StudioController) renderSidebarProjectList(sp StudioPalette) {
	ui.Column().FillWidth().PadX(8).PadY(8).Gap(10).Children(func() {
		generalThreads := c.state.threadsForProject("")
		if len(generalThreads) > 0 {
			const genKey = "__general__"
			collapsed := c.state.CollapsedProjects[genKey]
			ui.Column().FillWidth().Gap(3).Children(func() {
				ui.Row().FillWidth().Height(26).PadX(6).Items(ui.Center).Justify(ui.Between).Gap(4).Radius(7).
					Hover(ui.Look{}.Background(sp.BgHover)).
					Children(func() {
						hdrHit := ui.Row().Grow(1).Items(ui.Center).Gap(5).Hit(ui.ID(), "项目分组 自由对话")
						hdrHit.Children(func() {
							chev := emui.IconChevronDown
							if collapsed {
								chev = emui.IconChevronRight
							}
							ui.Icon(chev).Size(11, 11).Color(sp.Ink3)
							ui.Text("自由对话").FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink2)
							ui.Text(fmt.Sprintf("%d", len(generalThreads))).FontSize(11.5).Color(sp.Ink3)
						})
						if hdrHit.Clicked() {
							c.state.CollapsedProjects[genKey] = !collapsed
						}
						quickNew := ui.Row().Size(20, 20).Center().Radius(5).
							Hit(ui.ID(), "在自由对话新建对话").
							Tooltip("新建自由对话").
							Hover(ui.Look{}.Background(sp.BgActive))
						quickNew.Children(func() {
							ui.Icon(IconPlus).Size(11, 11).Color(sp.Ink3)
						})
						if quickNew.Clicked() {
							c.state.CollapsedProjects[genKey] = false
							c.state.ActiveThreadID = ""
							c.selectDraftProject("")
							if c.hooks.OnThreadSelected != nil {
								c.hooks.OnThreadSelected(nil)
							}
						}
					})
				if !collapsed {
					ui.Column().FillWidth().PadLeft(4).Gap(2).Children(func() {
						for _, t := range generalThreads {
							c.renderThreadRow(sp, t)
						}
					})
				}
			})
		}

		if len(c.state.Projects) == 0 {
			ui.Column().FillWidth().Pad(12).Gap(6).Radius(10).
				Background(sp.BgPill).Border(1, sp.LineSubtle).
				Children(func() {
					ui.Text("本地项目（可选）").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink2)
					ui.Wrap("无需项目即可直接对话；如需按代码仓库分组与隔离 Worktree，可点击上方「新建项目」。").
						FontSize(11).LineHeight(16).Color(sp.Ink3)
				})
			return
		}

		for _, p := range c.state.Projects {
			proj := p
			collapsed := c.state.CollapsedProjects[proj.ID]
			threads := c.state.threadsForProject(proj.ID)

			ui.Column().FillWidth().Gap(3).Children(func() {
				ui.Row().FillWidth().Height(26).PadX(6).Items(ui.Center).Justify(ui.Between).Gap(4).Radius(7).
					Hover(ui.Look{}.Background(sp.BgHover)).
					Children(func() {
						hdrHit := ui.Row().Grow(1).Items(ui.Center).Gap(5).Hit(ui.ID(), "项目分组 "+proj.Name)
						hdrHit.Children(func() {
							chev := emui.IconChevronDown
							if collapsed {
								chev = emui.IconChevronRight
							}
							ui.Icon(chev).Size(11, 11).Color(sp.Ink3)
							ui.Icon(IconFolder).Size(13, 13).Color(sp.Ink3)
							ui.Text(proj.Name).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink2).Ellipsis()
							ui.Text(fmt.Sprintf("%d", len(threads))).FontSize(11.5).Color(sp.Ink3)
						})
						if hdrHit.Clicked() {
							c.state.CollapsedProjects[proj.ID] = !collapsed
						}

						quickNew := ui.Row().Size(20, 20).Center().Radius(5).
							Hit(ui.ID(), "在项目 "+proj.Name+" 新建对话").
							Tooltip("在 " + proj.Name + " 中新建对话").
							Hover(ui.Look{}.Background(sp.BgActive))
						quickNew.Children(func() {
							ui.Icon(IconPlus).Size(11, 11).Color(sp.Ink3)
						})
						if quickNew.Clicked() {
							c.state.CollapsedProjects[proj.ID] = false
							c.openNewDraftChat(proj.ID)
						}
					})

				if collapsed {
					return
				}
				ui.Column().FillWidth().PadLeft(4).Gap(2).Children(func() {
					for _, t := range threads {
						c.renderThreadRow(sp, t)
					}
					if len(threads) == 0 {
						emptyBtn := ui.Row().FillWidth().PadX(10).PadY(6).Radius(7).
							Hit(ui.ID(), "空项目新建对话 "+proj.Name).
							Hover(ui.Look{}.Background(sp.BgHover))
						emptyBtn.Children(func() {
							ui.Text("暂无会话 · 点击新建对话").FontSize(11.5).Color(sp.Ink3)
						})
						if emptyBtn.Clicked() {
							c.openNewDraftChat(proj.ID)
						}
					}
				})
			})
		}
	})
}

func renderThreadAgentEdgeWashWithColor(sp StudioPalette, accent gfx.Color, active bool) {
	barCol := studioWithAlpha(accent, 0.72)
	washStart := studioWithAlpha(accent, 0.11)
	washMid := studioWithAlpha(accent, 0.035)
	if !sp.IsDark {
		washStart = studioWithAlpha(accent, 0.085)
		washMid = studioWithAlpha(accent, 0.025)
	}
	if active {
		barCol = accent
		if sp.IsDark {
			washStart = studioWithAlpha(accent, 0.18)
			washMid = studioWithAlpha(accent, 0.06)
		} else {
			washStart = studioWithAlpha(accent, 0.13)
			washMid = studioWithAlpha(accent, 0.045)
		}
	}
	washEnd := studioWithAlpha(accent, 0)

	ui.Stack().Fill().Children(func() {
		// Smooth rounded short rightward fade wash (clipped natively by GPU Radius(8))
		ui.Row().Fill().Radius(8).GradientStops(ui.ToRight,
			gfx.Stop(0, washStart),
			gfx.Stop(0.11, washMid),
			gfx.Stop(0.24, washEnd),
			gfx.Stop(1, washEnd),
		)
		// Crisp inset vertical accent marker tucked inside the rounded left edge
		ui.Row().Fill().PadLeft(2).PadY(6).Children(func() {
			ui.Row().Width(2.5).FillHeight().Radius(2).Background(barCol)
		})
	})
}

func (c *StudioController) renderThreadAgentEdgeWash(sp StudioPalette, agentKind string, active bool) {
	renderThreadAgentEdgeWashWithColor(sp, c.agentAccentColor(sp, agentKind), active)
}

var iconMoreHorizontal = gfx.Icon{
	ViewBox: 24.0,
	Stroke:  2.8,
	Cap:     gfx.CapRound,
	Join:    gfx.JoinRound,
	Commands: []gfx.PathCommand{
		gfx.MoveTo(5.0, 12.0),
		gfx.LineTo(5.01, 12.0),
		gfx.MoveTo(12.0, 12.0),
		gfx.LineTo(12.01, 12.0),
		gfx.MoveTo(19.0, 12.0),
		gfx.LineTo(19.01, 12.0),
	},
}

func (c *StudioController) populateThreadMenu(m *ui.MenuItems, th store.ThreadMeta) {
	if m.Item("重命名").Icon(IconPencil).Clicked() {
		c.startRenameThread(th)
	}
	pinLabel := "置顶会话"
	if th.Pinned {
		pinLabel = "取消置顶"
	}
	if m.Item(pinLabel).Icon(emui.IconPin).Clicked() {
		c.togglePinThread(th.ID)
	}
	if m.Item("Fork 会话").Icon(IconGitBranch).Clicked() {
		c.forkThread(th)
	}
	m.Separator()
	if m.Item("删除会话").Icon(emui.IconClose).Destructive().Clicked() {
		c.deleteThread(th.ID)
	}
}

func (c *StudioController) renderThreadRowRight(sp StudioPalette, th store.ThreadMeta, moreID, delID gfx.ID, showActions bool, timeStr string) {
	ui.Row().Shrink(0).Items(ui.Center).Gap(3).Children(func() {
		if showActions {
			moreBtn := ui.Row().Size(18, 18).Center().Radius(5).
				Hit(moreID, "更多操作 "+th.Title).
				Tooltip("更多操作").
				Hover(ui.Look{}.Background(sp.BgActive))
			moreBtn.Children(func() {
				ui.Icon(iconMoreHorizontal).Size(12, 12).Color(sp.Ink2)
			})
			if moreBtn.Clicked() {
				if c.state.ThreadMenuID == th.ID && c.state.ThreadMenuOpen {
					c.closeThreadMenu()
				} else {
					c.state.ThreadMenuID = th.ID
					c.state.ThreadMenuOpen = true
				}
			}
			if c.state.ThreadMenuID == th.ID {
				ui.Menu(moreBtn, &c.state.ThreadMenuOpen, func(m *ui.MenuItems) {
					m.Beside()
					m.WidthRange(148, 220)
					c.populateThreadMenu(m, th)
				})
			}

			delBtn := ui.Row().Size(18, 18).Center().Radius(5).
				Hit(delID, "删除会话 "+th.Title).
				Tooltip("删除会话").
				Hover(ui.Look{}.Background(sp.TintRose))
			delBtn.Children(func() {
				ui.Icon(emui.IconClose).Size(9.5, 9.5).Color(sp.Ink3)
			})
			if delBtn.Clicked() {
				c.deleteThread(th.ID)
			}
			return
		}
		if th.Pinned {
			ui.Icon(emui.IconPin).Size(10, 10).Color(sp.Ink3)
		}
		if timeStr != "" {
			ui.Text(timeStr).FontSize(11).Color(sp.Ink3)
		}
	})
}

func (c *StudioController) renderThreadRenameRow(sp StudioPalette, th store.ThreadMeta) {
	ui.Row().FillWidth().Items(ui.Center).Gap(4).Children(func() {
		ui.TextField(&c.state.RenameThreadInput, "重命名会话输入", "输入新标题…").Grow(1).FontSize(12)
		saveBtn := ui.Row().Size(20, 20).Center().Radius(5).
			Hit(ui.ID(), "保存会话重命名 "+th.ID).
			Tooltip("保存").
			Hover(ui.Look{}.Background(sp.TintEmerald))
		saveBtn.Children(func() {
			ui.Icon(emui.IconCheck).Size(11, 11).Color(sp.AccEmerald)
		})
		if saveBtn.Clicked() {
			c.commitRenameThread(th.ID)
		}
		cancelBtn := ui.Row().Size(20, 20).Center().Radius(5).
			Hit(ui.ID(), "取消会话重命名 "+th.ID).
			Tooltip("取消").
			Hover(ui.Look{}.Background(sp.BgActive))
		cancelBtn.Children(func() {
			ui.Icon(emui.IconClose).Size(9.5, 9.5).Color(sp.Ink3)
		})
		if cancelBtn.Clicked() {
			c.state.RenamingThreadID = ""
		}
	})
}

func (c *StudioController) renderThreadRow(sp StudioPalette, th store.ThreadMeta) {
	rowID := ui.ID()
	moreID := ui.ID()
	delID := ui.ID()
	if c.state.ThreadMenuID == th.ID && !c.state.ThreadMenuOpen {
		c.state.ThreadMenuID = ""
	}
	isHovered := false
	if canvas := ui.Canvas(); canvas != nil {
		hov := canvas.Hovered()
		isHovered = hov != (gfx.ID{}) && (hov == rowID || hov == moreID || hov == delID)
	}

	isSelected := c.state.ActiveThreadID == th.ID
	isRunning := c.state.RunningThreads[th.ID]
	isUnread := c.state.UnreadThreads[th.ID]
	isMenuOpen := c.state.ThreadMenuID == th.ID && c.state.ThreadMenuOpen
	isRenaming := c.state.RenamingThreadID == th.ID
	showActions := !isRenaming && (isHovered || isMenuOpen)
	nodeName := c.resolveThreadNodeLabel(th)

	titleCol := sp.Ink2
	titleWeight := gfx.WeightRegular
	if isSelected {
		titleCol = sp.Ink1
		titleWeight = gfx.WeightMedium
	}

	ts := th.UpdatedAtUnix
	if ts <= 0 {
		ts = th.CreatedAtUnix
	}
	timeStr := formatThreadRelativeTime(ts, time.Now())

	row := ui.Stack().FillWidth().Radius(8).Clip().
		Hit(rowID, "会话 "+th.Title).
		Hover(ui.Look{}.Background(sp.BgHover))
	if isSelected || isMenuOpen {
		row.Background(sp.BgActive)
	}
	row.Children(func() {
		c.renderThreadAgentEdgeWash(sp, th.AgentKind, isSelected)

		ui.Column().FillWidth().PadLeft(12).PadRight(10).PadY(8).Gap(5).Children(func() {
			if isRenaming {
				c.renderThreadRenameRow(sp, th)
			} else {
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
					ui.Text(th.Title).Grow(1).FontSize(12.5).Weight(titleWeight).Color(titleCol).Ellipsis()
					c.renderThreadRowRight(sp, th, moreID, delID, showActions, timeStr)
				})
			}

			activityLbl, activityCol, pendingPerm := c.resolveThreadActivityMeta(sp, th, isRunning, isUnread)
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(4).Children(func() {
					ui.Text(nodeName).Shrink(0).FontSize(10.5).Color(sp.Ink3)
					if activityLbl != "" {
						ui.Text("·").Shrink(0).FontSize(10.5).Color(sp.Ink4)
						ui.Text(activityLbl).Grow(1).FontSize(10.5).Color(activityCol).Ellipsis()
					}
				})
				if isRunning || isUnread || pendingPerm {
					ui.Row().Shrink(0).Size(14, 14).Center().Children(func() {
						if pendingPerm {
							ui.Row().Size(12, 12).Center().Radius(6).Background(sp.TintAmber).Children(func() {
								emui.StatusDot(6, sp.AccAmber)
							})
						} else if isRunning {
							ui.Spinner().Size(11, 11)
						} else {
							ui.Row().Size(12, 12).Center().Radius(6).Background(sp.TintEmerald).Children(func() {
								emui.StatusDot(6, sp.AccEmerald)
							})
						}
					})
				}
			})
		})
	})
	ui.ContextMenu(row, func(m *ui.MenuItems) {
		c.populateThreadMenu(m, th)
	})
	if !isRenaming && row.Clicked() {
		c.selectThread(th.ID)
	}
}

func (c *StudioController) renderSidebarFooter(sp StudioPalette) {
	portText := ":17890"
	if c.state.Snapshot != nil && c.state.Snapshot.GatewayAddr != "" {
		if idx := strings.LastIndex(c.state.Snapshot.GatewayAddr, ":"); idx >= 0 {
			portText = c.state.Snapshot.GatewayAddr[idx:]
		}
	}
	totalThreads := 0
	for _, th := range c.state.Threads {
		if th.Archived {
			continue
		}
		if c.state.AgentRailInitialized && th.AgentKind != "" && !c.state.isAgentEnabled(th.AgentKind) {
			continue
		}
		totalThreads++
	}

	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
	ui.Row().FillWidth().Height(34).PadX(12).Items(ui.Center).Justify(ui.Between).Children(func() {
		ui.Row().Items(ui.Center).Gap(6).Children(func() {
			emui.StatusDot(6, sp.AccEmerald)
			ui.Text(portText).FontSize(11).Color(sp.Ink3)
		})
		ui.Text(fmt.Sprintf("%d 项目 · %d 会话", len(c.state.Projects), totalThreads)).FontSize(11).Color(sp.Ink3)
	})
}

func runningToolActivityLabel(kind string) string {
	switch kind {
	case "shell":
		return "运行命令中"
	case "write", "edit":
		return "编辑文件中"
	case "read":
		return "读取文件中"
	case "search":
		return "搜索代码中"
	case "web":
		return "联网查询中"
	default:
		return "执行工具中"
	}
}

func (c *StudioController) resolveThreadActivityMeta(sp StudioPalette, th store.ThreadMeta, isRunning, isUnread bool) (string, gfx.Color, bool) {
	var last *ChatMessage
	msgs := c.state.MessagesByThread[th.ID]
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && msgs[i].Role == "assistant" {
			last = msgs[i]
			break
		}
	}
	if isRunning {
		if last == nil {
			return "思考中", sp.Ink2, false
		}
		for i := range last.Permissions {
			if !last.Permissions[i].Resolved && !last.Permissions[i].Cancelled {
				return "待审批", sp.AccAmber, true
			}
		}
		for si := len(last.Segments) - 1; si >= 0; si-- {
			if last.Segments[si].Kind == SegmentTools {
				for ti := len(last.Segments[si].Tools) - 1; ti >= 0; ti-- {
					if !last.Segments[si].Tools[ti].Done {
						return runningToolActivityLabel(last.Segments[si].Tools[ti].ToolKind), sp.Ink2, false
					}
				}
			}
		}
		for ti := len(last.Tools) - 1; ti >= 0; ti-- {
			if !last.Tools[ti].Done {
				return runningToolActivityLabel(last.Tools[ti].ToolKind), sp.Ink2, false
			}
		}
		if len(last.Segments) > 0 {
			switch last.Segments[len(last.Segments)-1].Kind {
			case SegmentText:
				return "生成回复中", sp.Ink2, false
			case SegmentTools:
				return "整理回复中", sp.Ink2, false
			default:
				return "思考中", sp.Ink2, false
			}
		}
		if last.Text != "" {
			return "生成回复中", sp.Ink2, false
		}
		if len(last.Tools) > 0 {
			return "整理回复中", sp.Ink2, false
		}
		return "思考中", sp.Ink2, false
	}
	if last != nil && last.ExitBanner != "" {
		return "执行中断", sp.AccRose, false
	}
	if isUnread {
		return "已完成", sp.AccEmerald, false
	}
	if base, _ := SplitModelEffortSuffix(th.Model); base != "" {
		return FormatModelDisplayName(base), sp.Ink3, false
	}
	return "", sp.Ink3, false
}

func (c *StudioController) resolveThreadNodeLabel(th store.ThreadMeta) string {
	snap := c.state.Snapshot
	if snap == nil {
		if th.TargetNodeID != "" && th.TargetNodeID != "self" {
			return th.TargetNodeID
		}
		if th.RouteScope == "smart_burn" {
			return "临期 · 本机"
		}
		return "本机"
	}

	if th.RouteScope == "smart_burn" {
		provKey := c.state.activeAgent().ProviderKey
		best := -1.0
		bestName := "本机"
		nodes := append([]quota.PeerNode{snap.Self}, snap.Peers...)
		for i := range nodes {
			n := nodes[i]
			if !n.IsSelf && (!n.Online || !n.IsApproved) {
				continue
			}
			if pct, _, _ := nodeQuotaMetaForModel(n, provKey, th.Model); pct > best {
				best = pct
				bestName = nodeDisplayName(n, snap.NodeAliases)
			}
		}
		return "临期 · " + bestName
	}

	target := th.TargetNodeID
	if target == "" || target == "self" || target == snap.Self.NodeID {
		return "本机"
	}
	for _, p := range snap.Peers {
		if p.NodeID == target || p.Hostname == target {
			return nodeDisplayName(p, snap.NodeAliases)
		}
	}
	if alias := strings.TrimSpace(snap.NodeAliases[target]); alias != "" {
		return alias
	}
	return target
}

func (c *StudioController) bestPoolQuotaForProvider(providerKey string) float64 {
	snap := c.state.Snapshot
	if snap == nil {
		return -1
	}
	_, _, curModel := c.state.currentRoute()
	best := -1.0
	nodes := append([]quota.PeerNode{snap.Self}, snap.Peers...)
	for _, n := range nodes {
		if !n.IsSelf && (!n.Online || !n.IsApproved) {
			continue
		}
		if pct, _, _ := nodeQuotaMetaForModel(n, providerKey, curModel); pct > best {
			best = pct
		}
	}
	return best
}
