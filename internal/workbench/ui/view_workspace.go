package ui

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/markdown"
	"github.com/vivaui/viva/ui/messagescroller"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
)

func (c *StudioController) renderCenterColumn(pal emui.EmberPalette) {
	ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
		if c.state.TerminalOpen {
			ui.Column().Height(c.termSplit.Pos).FillWidth().Children(func() {
				c.renderChatArea(pal)
			})
			ui.Splitter(&c.termSplit).Mins(220, 140)
			ui.Column().Grow(1).FillWidth().Background(pal.BgHeader).Children(func() {
				c.renderTerminalPane(pal)
			})
		} else {
			ui.Column().Grow(1).FillWidth().Children(func() {
				c.renderChatArea(pal)
			})
		}
	})
}

func (c *StudioController) renderChatArea(pal emui.EmberPalette) {
	ui.Column().Fill().Children(func() {
		c.renderContextBar(pal)
		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

		if c.state.ToastText != "" {
			ui.Column().FillWidth().PadX(14).PadTop(8).Children(func() {
				emui.FeedbackBanner(pal, c.state.ToastOK, c.state.ToastText, func() {
					c.state.ToastText = ""
				})
			})
		}

		if th := c.state.activeThread(); th == nil {
			c.renderDraftWelcome(pal)
		} else {
			c.renderThreadMessages(pal, th)
		}

		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
		c.renderComposer(pal)
	})
}

// renderContextBar renders the context strip directly above the chat area:
// - Draft mode: Project selector + Base Branch selector + Workspace Mode toggle.
// - Active Thread mode: Read-only project/branch badges + Open in IDE action.
func (c *StudioController) renderContextBar(pal emui.EmberPalette) {
	th := c.state.activeThread()

	ui.Row().FillWidth().Height(36).PadX(14).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(pal.BgCanvas).
		Children(func() {
			if th == nil {
				// Draft mode: mutable project, base branch, and workspace mode selectors.
				ui.Row().Items(ui.Center).Gap(8).Children(func() {
					projLabel := "选择项目"
					var selectedProj store.Project
					hasProj := false
					if p, ok := c.state.projectByID(c.state.Draft.ProjectID); ok {
						projLabel = p.Name
						selectedProj = p
						hasProj = true
					}

					projAnchor := ui.Row().Height(24).PadX(8).Radius(6).Items(ui.Center).Gap(5).
						Background(pal.SurfaceSubtle).Border(1, pal.BorderCard).
						Hit(ui.ID(), "选择项目下拉").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					projAnchor.Children(func() {
						ui.Text("项目:").FontSize(10.5).Color(pal.TextMuted)
						ui.Text(projLabel).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
						ui.Icon(emui.IconChevronDown).Size(11, 11).Color(pal.TextMuted)
					})
					if projAnchor.Clicked() {
						c.state.ShowProjectMenu = !c.state.ShowProjectMenu
						c.state.ShowBranchMenu = false
					}
					ui.Popover(projAnchor, &c.state.ShowProjectMenu, ui.PopoverSpec{
						Side:    style.PopoverBottom,
						Width:   240,
						Padding: 6,
					}, func() {
						ui.Column().FillWidth().Gap(3).Children(func() {
							for _, p := range c.state.Projects {
								proj := p
								row := ui.Row().FillWidth().PadX(8).PadY(5).Radius(5).Items(ui.Center).Justify(ui.Between).
									Hit(ui.ID(), "选用项目 "+proj.Name).
									Hover(ui.Look{}.Background(pal.SurfaceHover))
								row.Children(func() {
									ui.Text(proj.Name).FontSize(11.5).Color(pal.TextPrimary).Ellipsis()
									if proj.ID == c.state.Draft.ProjectID {
										ui.Icon(emui.IconCheck).Size(12, 12).Color(pal.EmeraldText)
									}
								})
								if row.Clicked() {
									c.selectDraftProject(proj.ID)
									c.state.ShowProjectMenu = false
								}
							}
							ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
							addRow := ui.Row().FillWidth().PadX(8).PadY(5).Radius(5).Items(ui.Center).
								Hit(ui.ID(), "下拉新建项目").
								Hover(ui.Look{}.Background(pal.SurfaceHover))
							addRow.Children(func() {
								ui.Text("+ 新建 / 导入项目").FontSize(11).Weight(gfx.WeightMedium).Color(pal.SkyDot)
							})
							if addRow.Clicked() {
								c.state.ShowProjectMenu = false
								c.state.NewProjError = ""
								c.state.ShowNewProjectDlg = true
							}
						})
					})

					// Base branch selector (when project is selected)
					if hasProj {
						brLabel := c.state.Draft.BaseBranch
						if brLabel == "" {
							brLabel = "main"
						}
						brAnchor := ui.Row().Height(24).PadX(8).Radius(6).Items(ui.Center).Gap(5).
							Background(pal.SurfaceSubtle).Border(1, pal.BorderCard).
							Hit(ui.ID(), "选择基线分支").
							Hover(ui.Look{}.Background(pal.SurfaceHover))
						brAnchor.Children(func() {
							ui.Text("分支:").FontSize(10.5).Color(pal.TextMuted)
							ui.Text(brLabel).FontSize(11).Mono().Color(pal.TextPrimary)
							ui.Icon(emui.IconChevronDown).Size(11, 11).Color(pal.TextMuted)
						})
						if brAnchor.Clicked() {
							c.state.ShowBranchMenu = !c.state.ShowBranchMenu
							c.state.ShowProjectMenu = false
						}
						ui.Popover(brAnchor, &c.state.ShowBranchMenu, ui.PopoverSpec{
							Side:    style.PopoverBottom,
							Width:   220,
							Padding: 6,
						}, func() {
							ui.Column().FillWidth().Gap(3).Children(func() {
								branches := c.state.Draft.AvailableBranches
								if len(branches) == 0 {
									ui.Text("无可用分支（空仓库）").FontSize(11).Color(pal.TextMuted)
									return
								}
								for _, b := range branches {
									br := b
									row := ui.Row().FillWidth().PadX(8).PadY(5).Radius(5).Items(ui.Center).Justify(ui.Between).
										Hit(ui.ID(), "选用分支 "+br).
										Hover(ui.Look{}.Background(pal.SurfaceHover))
									row.Children(func() {
										ui.Text(br).FontSize(11).Mono().Color(pal.TextPrimary).Ellipsis()
										if br == c.state.Draft.BaseBranch {
											ui.Icon(emui.IconCheck).Size(12, 12).Color(pal.EmeraldText)
										}
									})
									if row.Clicked() {
										c.state.Draft.BaseBranch = br
										c.state.ShowBranchMenu = false
									}
								}
							})
						})

						// Workspace Mode toggle (Worktree vs Direct; auto-locked Direct if empty/non-git)
						canWorktree := selectedProj.IsGitRepo && selectedProj.HasCommits
						if !canWorktree {
							c.state.Draft.WorkspaceMode = store.WorkspaceModeDirect
						}
						wtBtn := emui.SmallActionBtn(pal, "隔离 Worktree", c.state.Draft.WorkspaceMode == store.WorkspaceModeWorktree, false, !canWorktree)
						if wtBtn.Clicked() && canWorktree {
							c.state.Draft.WorkspaceMode = store.WorkspaceModeWorktree
						}
						dirBtn := emui.SmallActionBtn(pal, "直接工作区", c.state.Draft.WorkspaceMode == store.WorkspaceModeDirect, false, false)
						if dirBtn.Clicked() {
							c.state.Draft.WorkspaceMode = store.WorkspaceModeDirect
						}
					}
				})

				ui.Text("发出首条消息后物化工作区").FontSize(10.5).Color(pal.TextMuted)
				return
			}

			// Materialized active thread: locked read-only context pills + Open in IDE
			ui.Row().Items(ui.Center).Gap(8).Children(func() {
				projName := th.ProjectID
				if p, ok := c.state.projectByID(th.ProjectID); ok {
					projName = p.Name
				}
				ui.Row().PadX(7).PadY(2.5).Radius(5).Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).Children(func() {
					ui.Text(projName).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
				})
				brDisplay := th.BaseBranch
				if th.WorkspaceMode == store.WorkspaceModeWorktree && th.WorkBranch != "" {
					brDisplay = th.WorkBranch + " ← " + th.BaseBranch
				} else if brDisplay != "" {
					brDisplay = "Direct · " + brDisplay
				}
				if brDisplay != "" {
					ui.Row().PadX(7).PadY(2.5).Radius(5).Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).Children(func() {
						ui.Text(brDisplay).FontSize(10.5).Mono().Color(pal.TextSecondary)
					})
				}
			})

			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				if c.hooks.OpenInIDE != nil && th.WorkDir != "" {
					if emui.SmallActionBtn(pal, "在 IDE 打开", false, false, false).Clicked() {
						dir := th.WorkDir
						go func() { _ = c.hooks.OpenInIDE(dir) }()
					}
				}
			})
		})
}

func (c *StudioController) renderDraftWelcome(pal emui.EmberPalette) {
	ag := c.state.activeAgent()
	projName := "未选择项目"
	if p, ok := c.state.projectByID(c.state.Draft.ProjectID); ok {
		projName = p.Name
	}

	ui.Column().Grow(1).FillWidth().Center().Pad(28).Gap(12).Children(func() {
		ui.Row().Size(44, 44).Center().Radius(12).
			Background(pal.SurfaceCard).Border(1, pal.BorderCard).
			Children(func() {
				ui.Text(ag.ShortGlyph).FontSize(18).Weight(gfx.WeightSemibold).Color(ag.AccentColor(pal))
			})
		ui.Text("新建 " + ag.Name + " 对话").FontSize(18).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
		ui.Wrap(fmt.Sprintf("当前目标：%s · 基线分支 %s · %s 模式。在下方输入框选择算力节点与模型后即可直接开跑。",
			projName, c.state.Draft.BaseBranch, c.state.Draft.WorkspaceMode)).
			FontSize(12).LineHeight(18).Color(pal.TextMuted)
	})
}

func (c *StudioController) renderThreadMessages(pal emui.EmberPalette, th *store.ThreadMeta) {
	msgs := c.state.MessagesByThread[th.ID]

	c.msgScroller.Content = func() {
		ui.Column().FillWidth().PadX(20).PadY(16).Gap(14).Children(func() {
			if len(msgs) == 0 {
				ui.Text("会话已就绪，输入指令开始协作。").FontSize(12).Color(pal.TextMuted)
				return
			}
			for _, m := range msgs {
				c.renderChatMessage(pal, th, m)
			}
		})
	}
	messagescroller.View("对话流", &c.msgScroller).Grow(1).FillWidth()
}

func (c *StudioController) renderChatMessage(pal emui.EmberPalette, th *store.ThreadMeta, m *ChatMessage) {
	if m.Role == "user" {
		ui.Row().FillWidth().Justify(ui.End).Children(func() {
			ui.Column().PadX(12).PadY(8).Radius(10).
				Background(pal.SurfaceActive).Border(1, pal.BorderCard).
				Children(func() {
					ui.Wrap(m.Text).FontSize(12.5).LineHeight(19).Color(pal.TextPrimary)
				})
		})
		return
	}

	// Assistant / editorial frameless block
	ui.Column().FillWidth().Gap(8).Children(func() {
		if m.Thinking != "" || m.ThinkingKind == "redacted" {
			thinkHdr := ui.Row().PadX(8).PadY(4).Radius(6).Items(ui.Center).Gap(5).
				Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
				Hit(ui.ID(), "展开思考过程 "+m.TurnID).
				Hover(ui.Look{}.Background(pal.SurfaceHover))
			thinkHdr.Children(func() {
				lbl := "思考过程"
				if m.ThinkingKind == "redacted" {
					lbl = "已思考（加密内容）"
				}
				ui.Text(lbl).FontSize(11).Color(pal.TextMuted)
			})
			if thinkHdr.Clicked() && m.ThinkingKind != "redacted" {
				m.ThinkingExpanded = !m.ThinkingExpanded
			}
			if m.ThinkingExpanded && m.Thinking != "" {
				ui.Column().FillWidth().Pad(10).Radius(8).Background(pal.SurfaceSubtle).Children(func() {
					ui.Wrap(m.Thinking).FontSize(11.5).LineHeight(17).Color(pal.TextMuted)
				})
			}
		}

		for _, fo := range m.Failovers {
			ui.Row().FillWidth().PadX(10).PadY(5).Radius(6).
				Background(pal.AmberSoftBg).Border(1, pal.AmberBorder).
				Children(func() {
					ui.Text("⚡ " + fo).FontSize(11).Color(pal.AmberText)
				})
		}

		for i := range m.Tools {
			tool := &m.Tools[i]
			tHdr := ui.Row().FillWidth().PadX(9).PadY(6).Radius(7).Items(ui.Center).Justify(ui.Between).
				Background(pal.SurfaceCard).Border(1, pal.BorderSubtle).
				Hit(ui.ID(), "工具调用 "+tool.Key).
				Hover(ui.Look{}.Background(pal.SurfaceHover))
			tHdr.Children(func() {
				ui.Row().Items(ui.Center).Gap(6).Children(func() {
					dot := pal.AmberBar
					if tool.Done {
						dot = pal.EmeraldBar
						if tool.IsError {
							dot = pal.RoseBar
						}
					}
					emui.StatusDot(6, dot)
					title := tool.ToolName
					if tool.MCPServer != "" {
						title = tool.MCPServer + " / " + title
					}
					ui.Text(title).FontSize(11.5).Weight(gfx.WeightMedium).Mono().Color(pal.TextPrimary)
					if tool.InputSummary != "" {
						ui.Text(tool.InputSummary).FontSize(11).Color(pal.TextMuted).Ellipsis()
					}
				})
				if tool.DurationMs > 0 {
					ui.Text(fmt.Sprintf("%dms", tool.DurationMs)).FontSize(10).Mono().Color(pal.TextMuted)
				}
			})
			if tHdr.Clicked() {
				tool.Expanded = !tool.Expanded
			}
			if tool.Expanded && tool.OutputPreview != "" {
				ui.Column().FillWidth().Pad(8).Radius(6).Background(pal.CodeBlockBg).Children(func() {
					ui.Wrap(tool.OutputPreview).FontSize(11).Mono().LineHeight(16).Color(pal.TextSecondary)
				})
			}
		}

		for i := range m.Permissions {
			perm := &m.Permissions[i]
			if perm.Cancelled {
				continue
			}
			ui.Column().FillWidth().Pad(10).Gap(6).Radius(8).
				Background(pal.AmberSoftBg).Border(1, pal.AmberBorder).
				Children(func() {
					ui.Text("工具执行审批：" + perm.ToolName).FontSize(11.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
					if perm.CommandOrPath != "" {
						ui.Wrap(perm.CommandOrPath).FontSize(11).Mono().Color(pal.TextSecondary)
					}
					if !perm.Resolved {
						ui.Row().Gap(6).Children(func() {
							if emui.SmallActionBtn(pal, "允许本次", true, false, false).Clicked() {
								perm.Resolved = true
								perm.Allowed = true
								if c.hooks.RespondPermission != nil {
									reqID := perm.RequestID
									go func() { _ = c.hooks.RespondPermission(th.ID, reqID, true, false) }()
								}
							}
							if emui.SmallActionBtn(pal, "本线程始终允许", false, false, false).Clicked() {
								perm.Resolved = true
								perm.Allowed = true
								if c.hooks.RespondPermission != nil {
									reqID := perm.RequestID
									go func() { _ = c.hooks.RespondPermission(th.ID, reqID, true, true) }()
								}
							}
							if emui.SmallActionBtn(pal, "拒绝", false, true, false).Clicked() {
								perm.Resolved = true
								perm.Allowed = false
								if c.hooks.RespondPermission != nil {
									reqID := perm.RequestID
									go func() { _ = c.hooks.RespondPermission(th.ID, reqID, false, false) }()
								}
							}
						})
					} else {
						lbl := "已拒绝"
						if perm.Allowed {
							lbl = "已允许"
						}
						ui.Text(lbl).FontSize(10.5).Color(pal.TextMuted)
					}
				})
		}

		if m.Text != "" {
			if m.mdState == nil {
				m.mdState = &markdown.State{
					Style: markdown.Style{
						Size:       13,
						LineHeight: 20,
						Highlight:  c.hooks.HighlightCode,
					},
				}
			}
			m.mdState.Source = m.Text
			h := m.mdState.Height()
			if h < 24 {
				h = 24
			}
			markdown.View("回复正文 "+m.TurnID, m.mdState).FillWidth().Height(h)
		}

		if m.RetryNotice != "" {
			ui.Text("重试中：" + m.RetryNotice).FontSize(10.5).Color(pal.AmberText)
		}
		if m.ExitBanner != "" {
			ui.Row().FillWidth().PadX(10).PadY(6).Radius(6).
				Background(pal.RoseSoftBg).Border(1, pal.RoseBorder).
				Children(func() {
					ui.Text(m.ExitBanner).FontSize(11).Color(pal.RoseText)
				})
		}

		if m.Attribution != nil {
			a := m.Attribution
			nodesText := "本机"
			if len(a.NodesUsed) > 0 {
				nodesText = ""
				for idx, n := range a.NodesUsed {
					if idx > 0 {
						nodesText += " → "
					}
					nodesText += n
				}
			}
			summary := fmt.Sprintf("⚡ %s · %s · %d次请求 · %.1fs",
				nodesText, a.PrimaryModel, a.RequestCount, float64(a.TotalDurationMs)/1000.0)
			if a.LatestRemainingPct >= 0 {
				summary += fmt.Sprintf(" · 5h余 %.0f%%", a.LatestRemainingPct)
			}
			ui.Text(summary).FontSize(10.5).Mono().Color(pal.TextMuted)
		}
	})
}

func (c *StudioController) renderDiffPane(pal emui.EmberPalette) {
	if c.hooks.RenderDiffPane != nil {
		c.hooks.RenderDiffPane(pal, c.state.activeThread())
		return
	}
	ui.Column().Fill().Children(func() {
		ui.Row().FillWidth().Height(36).PadX(12).Items(ui.Center).Justify(ui.Between).Children(func() {
			ui.Text("代码变更审查 (Diff)").FontSize(11.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
			ui.Text("只读").FontSize(10).Color(pal.TextMuted)
		})
		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Gap(6).Children(func() {
			ui.Text("暂无未提交变更").FontSize(12).Color(pal.TextSecondary)
			ui.Text("Worktree 实时 Diff 引擎将在 Phase 3 接入").FontSize(11).Color(pal.TextMuted)
		})
	})
}

func (c *StudioController) renderTerminalPane(pal emui.EmberPalette) {
	if c.hooks.RenderTerminalPane != nil {
		c.hooks.RenderTerminalPane(pal, c.state.activeThread())
		return
	}
	ui.Column().Fill().Children(func() {
		ui.Row().FillWidth().Height(30).PadX(12).Items(ui.Center).Justify(ui.Between).Children(func() {
			ui.Text("内置终端").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
			if emui.ToolbarIconBtn(pal, emui.IconClose, 11, "折叠终端", false, false).Clicked() {
				c.state.TerminalOpen = false
				c.persistLayoutPrefs()
			}
		})
		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
		ui.Column().Grow(1).FillWidth().Center().Children(func() {
			ui.Text("纯 Go GPU 终端将在 Phase 3 接入").FontSize(11.5).Color(pal.TextMuted)
		})
	})
}
