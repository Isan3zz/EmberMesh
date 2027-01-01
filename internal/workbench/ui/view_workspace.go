package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/markdown"

	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
)

const studioReadingMaxW float32 = 760

func (c *StudioController) renderCenterColumn(pal emui.EmberPalette) {
	sp := c.studioPalette()
	ui.Column().Fill().Background(sp.BgCanvas).Children(func() {
		if c.state.Panels.TerminalOpen {
			ui.Column().Height(c.termSplit.Pos).FillWidth().Children(func() {
				c.renderChatArea(pal)
			})
			ui.Splitter(&c.termSplit).Mins(240, 140)
			ui.Column().Grow(1).FillWidth().Background(sp.BgTerminal).Children(func() {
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
	sp := c.studioPalette()
	ui.Column().Fill().Background(sp.BgCanvas).Children(func() {
		c.renderContextBar(sp)
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

		if c.state.ToastText != "" {
			ui.Column().FillWidth().PadX(16).PadTop(8).Children(func() {
				emui.FeedbackBanner(pal, c.state.ToastOK, c.state.ToastText, func() {
					c.state.ToastText = ""
				})
			})
		}

		if th := c.state.activeThread(); th == nil {
			c.renderDraftWelcome(sp)
		} else {
			c.renderThreadMessages(pal, sp, th)
		}

		// Floating centered Composer Dock (no harsh full-width divider, exact prototype look)
		c.renderComposer(pal)
	})
}

func (c *StudioController) renderContextBar(sp StudioPalette) {
	th := c.state.activeThread()

	ui.Row().FillWidth().Height(40).PadX(16).Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.BgCanvas).
		Children(func() {
			if th == nil {
				c.renderDraftContextControls(sp)
			} else {
				c.renderThreadContextBadges(sp, th)
			}

			// Right: Open in External IDE (VS Code)
			workDir := ""
			if th != nil {
				workDir = th.WorkDir
			} else if p, ok := c.state.projectByID(c.state.Draft.ProjectID); ok {
				workDir = p.Path
			}
			ideBtn := ui.Row().Height(28).PadX(9).Radius(7).Items(ui.Center).Gap(5).Shrink(0).
				Hit(ui.ID(), "在外部编辑器中打开").
				Tooltip("在外部编辑器中打开当前工作区").
				Hover(ui.Look{}.Background(sp.BgHover))
			ideBtn.Children(func() {
				ui.Icon(emui.IconExternalLink).Size(13, 13).Color(sp.Ink3)
				ui.Text("VS Code").FontSize(11.5).Color(sp.Ink2)
			})
			if ideBtn.Clicked() && c.hooks.OpenInIDE != nil && workDir != "" {
				dir := workDir
				go func() { _ = c.hooks.OpenInIDE(dir) }()
			}
		})
}

func (c *StudioController) renderDraftContextControls(sp StudioPalette) {
	selectedProj, hasProj := c.state.projectByID(c.state.Draft.ProjectID)

	ui.Row().Items(ui.Center).Gap(6).Children(func() {
		c.renderDraftProjectPicker(sp, selectedProj, hasProj)
		if !hasProj {
			c.state.Draft.WorkspaceMode = store.WorkspaceModeDirect
			return
		}
		ui.Text("/").FontSize(12).Color(sp.Ink4)
		c.renderDraftBranchPicker(sp, selectedProj, hasProj)

		// Workspace Mode toggle pill
		canWorktree := hasProj && selectedProj.IsGitRepo && selectedProj.HasCommits
		if !canWorktree {
			c.state.Draft.WorkspaceMode = store.WorkspaceModeDirect
		}
		isWT := c.state.Draft.WorkspaceMode == store.WorkspaceModeWorktree
		wmLabel := "Direct"
		wmDot := sp.AccSky
		if isWT {
			wmLabel = "Worktree"
			wmDot = sp.AccEmerald
		}
		wmBtn := ui.Row().Height(28).PadX(8).Radius(7).Items(ui.Center).Gap(5).Shrink(0).
			Hit(ui.ID(), "切换工作区模式").
			Tooltip("切换工作区模式：隔离 Worktree 或 直接工作区").
			Hover(ui.Look{}.Background(sp.BgHover))
		wmBtn.Children(func() {
			emui.StatusDot(6, wmDot)
			ui.Text(wmLabel).FontSize(12).Color(sp.Ink3)
		})
		if wmBtn.Clicked() && canWorktree {
			if isWT {
				c.state.Draft.WorkspaceMode = store.WorkspaceModeDirect
			} else {
				c.state.Draft.WorkspaceMode = store.WorkspaceModeWorktree
			}
		}
	})
}

func (c *StudioController) renderDraftProjectPicker(sp StudioPalette, selected store.Project, hasProj bool) {
	projLabel := "自由对话"
	if hasProj {
		projLabel = selected.Name
	}

	projAnchor := ui.Row().Height(28).PadX(8).Radius(7).Items(ui.Center).Gap(6).Shrink(0).
		Hit(ui.ID(), "选择项目下拉").
		Hover(ui.Look{}.Background(sp.BgHover))
	projAnchor.Children(func() {
		ui.Icon(emui.IconFolder).Size(13, 13).Color(sp.Ink2)
		ui.Text(projLabel).FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
		ui.Icon(emui.IconChevronDown).Size(11, 11).Color(sp.Ink3)
	})
	if projAnchor.Clicked() {
		next := !c.state.Overlays.ShowProjectMenu
		c.state.Overlays.CloseAllPopovers()
		c.state.Overlays.ShowProjectMenu = next
	}

	ui.Popover(projAnchor, &c.state.Overlays.ShowProjectMenu, ui.PopoverSpec{
		Side:    style.PopoverBottom,
		Width:   272,
		Padding: 1,
	}, func() {
		ui.Column().FillWidth().Background(sp.BgPopover).Radius(12).Children(func() {
			ui.Row().FillWidth().PadX(12).PadY(8).Items(ui.Center).Justify(ui.Between).Children(func() {
				ui.Text("选择已建立的项目").FontSize(11).Weight(gfx.WeightMedium).Color(sp.Ink3)
				ui.Text(fmt.Sprintf("%d", len(c.state.Projects))).FontSize(11).Color(sp.Ink3)
			})
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
			ui.Scroll().FillWidth().MaxHeight(220).Children(func() {
				ui.Column().FillWidth().Pad(6).Gap(2).Children(func() {
					freeSel := strings.TrimSpace(c.state.Draft.ProjectID) == ""
					freeRow := ui.Row().FillWidth().PadX(10).PadY(7).Radius(8).Items(ui.Center).Justify(ui.Between).Gap(8).
						Hit(ui.ID(), "选用项目 自由对话").
						Hover(ui.Look{}.Background(sp.BgHover))
					if freeSel {
						freeRow.Background(sp.BgActive)
					}
					freeRow.Children(func() {
						ui.Column().Grow(1).Gap(2).Children(func() {
							ui.Text("自由对话").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
							ui.Text("不绑定本地项目目录，直接对话").FontSize(10.5).Color(sp.Ink3)
						})
						if freeSel {
							emui.StatusDot(6, sp.AccEmerald)
						}
					})
					if freeRow.Clicked() {
						c.selectDraftProject("")
						c.state.Overlays.ShowProjectMenu = false
					}

					for _, p := range c.state.Projects {
						proj := p
						sel := proj.ID == c.state.Draft.ProjectID
						row := ui.Row().FillWidth().PadX(10).PadY(7).Radius(8).Items(ui.Center).Justify(ui.Between).Gap(8).
							Hit(ui.ID(), "选用项目 "+proj.Name).
							Hover(ui.Look{}.Background(sp.BgHover))
						if sel {
							row.Background(sp.BgActive)
						}
						row.Children(func() {
							ui.Column().Grow(1).Gap(2).Children(func() {
								ui.Text(proj.Name).FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
								ui.Text(proj.Path).FontSize(10.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink3).Ellipsis()
							})
							if sel {
								emui.StatusDot(6, sp.AccEmerald)
							}
						})
						if row.Clicked() {
							c.selectDraftProject(proj.ID)
							c.state.Overlays.ShowProjectMenu = false
						}
					}
				})
			})
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
			ui.Column().FillWidth().Pad(6).Children(func() {
				addRow := ui.Row().FillWidth().PadX(10).PadY(7).Radius(8).Items(ui.Center).Gap(7).
					Hit(ui.ID(), "下拉新建项目").
					Hover(ui.Look{}.Background(sp.BgHover))
				addRow.Children(func() {
					ui.Icon(emui.IconPlus).Size(13, 13).Color(sp.AccEmerald)
					ui.Text("新建或导入项目…").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
				})
				if addRow.Clicked() {
					c.state.Overlays.ShowProjectMenu = false
					c.state.NewProj.Error = ""
					c.state.Overlays.ShowNewProjectDlg = true
				}
			})
		})
	})
}

func (c *StudioController) renderDraftBranchPicker(sp StudioPalette, proj store.Project, hasProj bool) {
	brLabel := "非 Git 目录"
	editable := hasProj && proj.IsGitRepo && proj.HasCommits
	if hasProj && proj.IsGitRepo {
		b := c.state.Draft.BaseBranch
		if b == "" {
			b = proj.DefaultBranch
		}
		if b == "" {
			b = "main"
		}
		brLabel = b
	}

	brAnchor := ui.Row().Height(28).PadX(8).Radius(7).Items(ui.Center).Gap(6).Shrink(0).
		Hit(ui.ID(), "选择基线分支").
		Hover(ui.Look{}.Background(sp.BgHover))
	brAnchor.Children(func() {
		ui.Icon(emui.IconGitBranch).Size(13, 13).Color(sp.Ink2)
		ui.Text(brLabel).FontSize(12).MonoFace(emui.CodeMonoFace()).Color(sp.Ink1)
		if editable {
			ui.Icon(emui.IconChevronDown).Size(11, 11).Color(sp.Ink3)
		}
	})
	if brAnchor.Clicked() && editable {
		next := !c.state.Overlays.ShowBranchMenu
		c.state.Overlays.CloseAllPopovers()
		c.state.Overlays.ShowBranchMenu = next
		c.state.Composer.BranchSearch = ""
	}

	ui.Popover(brAnchor, &c.state.Overlays.ShowBranchMenu, ui.PopoverSpec{
		Side:    style.PopoverBottom,
		Width:   280,
		Padding: 1,
	}, func() {
		ui.Column().FillWidth().Background(sp.BgPopover).Radius(12).Children(func() {
			ui.Column().FillWidth().Pad(8).Children(func() {
				ui.TextField(&c.state.Composer.BranchSearch, "筛选已有分支", "筛选已有分支…").FillWidth().FontSize(11.5)
			})
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
			ui.Scroll().FillWidth().MaxHeight(210).Children(func() {
				ui.Column().FillWidth().Pad(6).Gap(2).Children(func() {
					q := strings.ToLower(strings.TrimSpace(c.state.Composer.BranchSearch))
					matched := 0
					for _, b := range c.state.Draft.AvailableBranches {
						if q != "" && !strings.Contains(strings.ToLower(b), q) {
							continue
						}
						matched++
						br := b
						sel := br == c.state.Draft.BaseBranch
						row := ui.Row().FillWidth().PadX(10).PadY(6).Radius(8).Items(ui.Center).Justify(ui.Between).Gap(8).
							Hit(ui.ID(), "选用分支 "+br).
							Hover(ui.Look{}.Background(sp.BgHover))
						if sel {
							row.Background(sp.BgActive)
						}
						row.Children(func() {
							ui.Row().Grow(1).Items(ui.Center).Gap(7).Children(func() {
								ui.Icon(emui.IconGitBranch).Size(12, 12).Color(sp.Ink3)
								ui.Text(br).FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink1).Ellipsis()
							})
							if sel {
								emui.StatusDot(6, sp.AccEmerald)
							}
						})
						if row.Clicked() {
							c.state.Draft.BaseBranch = br
							c.state.Overlays.ShowBranchMenu = false
							c.syncRightInspectorWorkspace()
						}
					}
					if matched == 0 {
						ui.Row().FillWidth().PadY(12).Center().Children(func() {
							ui.Text("未匹配到已有分支").FontSize(11.5).Color(sp.Ink3)
						})
					}
				})
			})
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
			ui.Column().FillWidth().PadX(12).PadY(7).Background(sp.BgSidebar).Children(func() {
				ui.Wrap("隔离 Worktree 模式将基于所选分支派生 ember/* 工作分支").FontSize(10.5).Color(sp.Ink3)
			})
		})
	})
}

func (c *StudioController) renderThreadContextBadges(sp StudioPalette, th *store.ThreadMeta) {
	if strings.TrimSpace(th.ProjectID) == "" {
		ui.Row().Items(ui.Center).Gap(6).Children(func() {
			ui.Row().Height(28).PadX(8).Radius(8).Items(ui.Center).Gap(6).Children(func() {
				emui.StatusDot(5.5, sp.AccSky)
				ui.Text("自由对话").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
			})
		})
		return
	}
	projName := th.ProjectID
	if p, ok := c.state.projectByID(th.ProjectID); ok {
		projName = p.Name
	}
	brDisplay := th.BaseBranch
	if th.WorkspaceMode == store.WorkspaceModeWorktree && th.WorkBranch != "" {
		brDisplay = th.WorkBranch + " ← " + th.BaseBranch
	}
	wmLabel := "直接工作区"
	wmDot := sp.AccSky
	if th.WorkspaceMode == store.WorkspaceModeWorktree {
		wmLabel = "隔离 Worktree"
		wmDot = sp.AccEmerald
	}

	ui.Row().Items(ui.Center).Gap(6).Children(func() {
		ui.Row().Height(28).PadX(8).Radius(8).Items(ui.Center).Gap(6).
			Hover(ui.Look{}.Background(sp.BgHover)).
			Children(func() {
				ui.Icon(emui.IconFolder).Size(13, 13).Color(sp.Ink3)
				ui.Text(projName).FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
			})
		ui.Text("/").FontSize(12).Color(sp.Ink4)
		if brDisplay != "" {
			ui.Row().Height(28).PadX(8).Radius(8).Items(ui.Center).Gap(6).
				Hover(ui.Look{}.Background(sp.BgHover)).
				Children(func() {
					ui.Icon(emui.IconGitBranch).Size(13, 13).Color(sp.Ink3)
					ui.Text(brDisplay).FontSize(12).MonoFace(emui.CodeMonoFace()).Color(sp.Ink1)
				})
		}
		ui.Row().Height(28).PadX(8).Radius(7).Items(ui.Center).Gap(5).
			Children(func() {
				emui.StatusDot(5.5, wmDot)
				ui.Text(wmLabel).FontSize(12).Color(sp.Ink3)
			})
	})
}

func (c *StudioController) renderDraftWelcome(sp StudioPalette) {
	ag := c.state.activeAgent()
	projName := "自由对话"
	isGit := false
	if p, ok := c.state.projectByID(c.state.Draft.ProjectID); ok {
		projName = p.Name
		isGit = p.IsGitRepo
	}
	br := c.state.Draft.BaseBranch
	if br == "" {
		br = "main"
	}

	scope, targetNodeID, _ := c.state.currentRoute()
	nodeLabel := "本机"
	if scope == "smart_burn" {
		nodeLabel = "临期优先"
	} else if c.state.Snapshot != nil {
		if targetNodeID == "" || targetNodeID == "self" || targetNodeID == c.state.Snapshot.Self.NodeID {
			nodeLabel = c.state.nodeDisplayName(c.state.Snapshot.Self)
		} else {
			for _, p := range c.state.Snapshot.Peers {
				if p.NodeID == targetNodeID || p.Hostname == targetNodeID {
					nodeLabel = c.state.nodeDisplayName(p)
					break
				}
			}
		}
	}

	modeText := "直接工作区"
	if isGit && c.state.Draft.WorkspaceMode == store.WorkspaceModeWorktree {
		modeText = "隔离 Worktree"
	}
	subLine := fmt.Sprintf("%s · %s · %s", projName, nodeLabel, modeText)
	if isGit {
		subLine = fmt.Sprintf("%s / %s · %s · %s", projName, br, nodeLabel, modeText)
	}

	starters := []struct{ label, prompt string }{
		{"审查当前分支改动", fmt.Sprintf("检查 %s 当前 %s 的代码变更，指出潜在竞态或边界问题。", projName, br)},
		{"定位并修复单测", fmt.Sprintf("运行 %s 的单元测试，定位失败用例并直接给出最小修复。", projName)},
		{"梳理核心模块结构", fmt.Sprintf("快速梳理 %s 的目录与核心调用链，整理一份简洁阅读路径。", projName)},
	}

	accent := c.agentAccentColor(sp, ag.Kind)

	ui.Column().Grow(1).FillWidth().Center().PadX(24).Children(func() {
		ui.Column().MaxWidth(540).FillWidth().Items(ui.Center).Gap(16).Children(func() {
			// Airy Cindy-style brand mark halo (no heavy card clutter)
			ui.Row().Size(50, 50).Center().Radius(16).
				Background(sp.BgPill).
				Children(func() {
					ui.Icon(ag.Icon).Size(24, 24).Color(accent)
				})

			ui.Column().Items(ui.Center).Gap(6).Children(func() {
				ui.Text(ag.Name + " 已就绪").FontSize(20).Weight(gfx.WeightSemibold).Color(sp.Ink1)
				ui.Text(subLine).FontSize(12.5).Color(sp.Ink3)
			})

			// Whisper-light Starter Prompt Pills
			ui.Row().Items(ui.Center).Gap(8).PadTop(6).Children(func() {
				for _, st := range starters {
					item := st
					pill := ui.Row().Height(30).PadX(14).Center().Radius(99).
						Background(sp.BgPill).Border(1, sp.LineSubtle).
						Hit(ui.ID(), "快捷提示 "+item.label).
						Hover(ui.Look{}.Background(sp.BgActive))
					pill.Children(func() {
						ui.Text(item.label).FontSize(12).Color(sp.Ink2)
					})
					if pill.Clicked() {
						c.state.Composer.Text = item.prompt
					}
				}
			})
		})
	})
}

func (c *StudioController) renderThreadMessages(pal emui.EmberPalette, sp StudioPalette, th *store.ThreadMeta) {
	msgs := c.state.MessagesByThread[th.ID]

	ui.Scroll().Grow(1).FillWidth().Children(func() {
		ui.Column().FillWidth().Items(ui.Center).PadX(24).PadY(18).Children(func() {
			ui.Column().MaxWidth(studioReadingMaxW).FillWidth().Gap(18).Children(func() {
				if len(msgs) == 0 {
					ui.Text("会话已就绪，输入指令开始协作。").FontSize(12.5).Color(sp.Ink3)
					return
				}
				for _, m := range msgs {
					c.renderChatMessage(pal, sp, th, m)
				}
				if c.state.RunningThreads[th.ID] {
					last := msgs[len(msgs)-1]
					if last.Role != "assistant" || !last.Streaming {
						ui.Row().PadX(6).PadY(4).Items(ui.Center).Gap(8).Children(func() {
							ui.Spinner().Size(13, 13)
							ui.Text("正在连接并思考…").FontSize(12).Color(sp.Ink3)
						})
					}
				}
			})
		})
	})
}

func (c *StudioController) renderChatMessage(pal emui.EmberPalette, sp StudioPalette, th *store.ThreadMeta, m *ChatMessage) {
	if m.Role == "user" {
		ui.Row().FillWidth().Justify(ui.End).Children(func() {
			ui.Column().MaxWidth(580).PadX(16).PadY(10).Radius(16).Gap(6).
				Background(sp.BgUserBubble).Border(1, sp.LineSubtle).
				Children(func() {
					c.renderMessageAttachments(sp, m.Attachments)
					if strings.TrimSpace(m.Text) != "" {
						ui.Wrap(m.Text).FontSize(14).LineHeight(22).Color(sp.Ink1)
						c.renderUserMessageFileRefs(sp, m)
					}
				})
		})
		return
	}

	// Assistant editorial frameless turn block (interleaved segments in true chronological order)
	hasPendingPerm := false
	for i := range m.Permissions {
		if !m.Permissions[i].Resolved && !m.Permissions[i].Cancelled {
			hasPendingPerm = true
			break
		}
	}
	hasRunningTool := m.HasRunningTool()

	ui.Column().FillWidth().Gap(10).Children(func() {
		for _, fo := range m.Failovers {
			ui.Row().FillWidth().PadX(12).PadY(8).Radius(10).Items(ui.Center).Gap(8).
				Background(sp.TintAmber).
				Children(func() {
					ui.Icon(emui.IconSwap).Size(13, 13).Color(sp.AccAmber)
					ui.Text("算力自动转移：" + fo).FontSize(12).Weight(gfx.WeightMedium).Color(sp.AccAmber)
				})
		}

		if len(m.Segments) > 0 {
			for i := 0; i < len(m.Segments); {
				if m.Segments[i].Kind == SegmentText {
					c.renderMarkdownBlock(sp, fmt.Sprintf("回复正文 %s_%d", m.TurnID, i), m.Segments[i].Text, &m.Segments[i].mdState, &m.Segments[i].mdLinks)
					i++
					continue
				}
				j := i + 1
				for j < len(m.Segments) && m.Segments[j].Kind != SegmentText {
					j++
				}
				c.renderProcessSegmentGroup(sp, m, i, j, hasPendingPerm)
				i = j
			}
		} else {
			liveTopThink := m.Streaming && m.Text == "" && len(m.Tools) == 0 && len(m.Permissions) == 0
			c.renderThinkingBlock(sp, m.TurnID, m.Thinking, m.ThinkingKind, m.ThinkingDurationMs, liveTopThink, &m.ThinkingExpanded, &m.ThinkingUserToggled)
			if len(m.Tools) > 0 {
				c.renderToolTimeline(sp, m)
			}
			c.renderMarkdownBlock(sp, "回复正文 "+m.TurnID, m.Text, &m.mdState, &m.mdLinks)
		}

		for i := range m.Permissions {
			c.renderPermissionCard(pal, sp, th, &m.Permissions[i])
		}

		if m.Streaming && !hasPendingPerm {
			if statusLbl := streamingProgressLabel(m, hasRunningTool); statusLbl != "" {
				ui.Row().PadX(4).PadY(2).Items(ui.Center).Gap(7).Children(func() {
					ui.Spinner().Size(12, 12)
					ui.Text(statusLbl).Grow(1).FontSize(11.5).Color(sp.Ink3).Ellipsis()
				})
			}
		}

		if m.RetryNotice != "" {
			ui.Text("重试中：" + m.RetryNotice).FontSize(11).Color(sp.AccAmber)
		}
		if m.ExitBanner != "" {
			ui.Row().FillWidth().PadX(12).PadY(8).Radius(10).
				Background(sp.TintRose).Border(1, sp.AccRose).
				Children(func() {
					ui.Text(m.ExitBanner).FontSize(11.5).Color(sp.AccRose)
				})
		}

		if !m.Streaming && m.Attribution != nil {
			c.renderAttributionFooter(sp, m.Attribution)
		}
	})
}

func formatProcessGroupLabel(thinkCount int, thinkMs int64, toolCount int, hasRunning bool) string {
	var parts []string
	if toolCount > 0 {
		if hasRunning {
			parts = append(parts, fmt.Sprintf("正在执行 %d 步操作", toolCount))
		} else {
			parts = append(parts, fmt.Sprintf("已执行 %d 步操作", toolCount))
		}
	}
	if thinkCount > 0 {
		if thinkMs >= 500 {
			parts = append(parts, fmt.Sprintf("思考 %.1fs", float64(thinkMs)/1000.0))
		} else if thinkCount > 1 {
			parts = append(parts, fmt.Sprintf("思考 %d 次", thinkCount))
		} else {
			parts = append(parts, "已思考")
		}
	}
	if len(parts) == 0 {
		return "执行过程"
	}
	return strings.Join(parts, " · ")
}

func (c *StudioController) renderProcessSegmentGroup(sp StudioPalette, m *ChatMessage, startIdx, endIdx int, hasPendingPerm bool) {
	renderItem := func(idx int) {
		seg := &m.Segments[idx]
		switch seg.Kind {
		case SegmentThinking:
			isLive := m.Streaming && !hasPendingPerm && idx == len(m.Segments)-1
			c.renderThinkingBlock(sp, fmt.Sprintf("%s_%d", m.TurnID, idx), seg.Text, seg.ThinkingKind, seg.ThinkingDurationMs, isLive, &seg.ThinkingExpanded, &seg.ThinkingUserToggled)
		case SegmentTools:
			c.renderToolSlice(sp, seg.Tools, &seg.ToolsExpanded, fmt.Sprintf("%s_%d", m.TurnID, idx))
		}
	}

	var thinkCount, toolCount int
	var thinkMs int64
	var hasRunning, hasErr bool
	for idx := startIdx; idx < endIdx; idx++ {
		seg := &m.Segments[idx]
		if seg.Kind == SegmentThinking {
			thinkCount++
			thinkMs += seg.ThinkingDurationMs
		} else if seg.Kind == SegmentTools {
			toolCount += len(seg.Tools)
			for ti := range seg.Tools {
				if !seg.Tools[ti].Done {
					hasRunning = true
				}
				if seg.Tools[ti].IsError {
					hasErr = true
				}
			}
		}
	}
	if endIdx-startIdx == 1 && (m.Segments[startIdx].Kind == SegmentThinking || toolCount <= 1) {
		renderItem(startIdx)
		return
	}
	isTail := endIdx == len(m.Segments)
	expanded := (m.Streaming && isTail) || hasRunning || hasErr || (hasPendingPerm && isTail)
	if v, ok := m.GroupExpanded[startIdx]; ok {
		expanded = v
	}
	setExpanded := func(v bool) {
		if m.GroupExpanded == nil {
			m.GroupExpanded = make(map[int]bool)
		}
		m.GroupExpanded[startIdx] = v
	}
	summary := formatProcessGroupLabel(thinkCount, thinkMs, toolCount, hasRunning)
	if !expanded {
		hdr := ui.Row().PadX(6).PadY(4).Radius(7).Items(ui.Center).Gap(6).
			Hit(ui.ID(), fmt.Sprintf("展开执行过程 %s_%d", m.TurnID, startIdx)).
			Hover(ui.Look{}.Background(sp.BgHover))
		hdr.Children(func() {
			ui.Icon(emui.IconChevronRight).Size(11, 11).Color(sp.Ink3)
			if toolCount > 0 && !hasErr && !hasRunning {
				ui.Icon(emui.IconCheck).Size(11.5, 11.5).Color(sp.AccEmerald)
			}
			ui.Text(summary).FontSize(12).Color(sp.Ink2)
		})
		if hdr.Clicked() {
			setExpanded(true)
		}
		return
	}
	ui.Column().FillWidth().Gap(6).Children(func() {
		hdr := ui.Row().PadX(6).PadY(3).Radius(6).Items(ui.Center).Gap(6).
			Hit(ui.ID(), fmt.Sprintf("收起执行过程 %s_%d", m.TurnID, startIdx)).
			Hover(ui.Look{}.Background(sp.BgHover))
		hdr.Children(func() {
			ui.Icon(emui.IconChevronDown).Size(11, 11).Color(sp.Ink3)
			ui.Text(summary).FontSize(11.5).Color(sp.Ink3)
		})
		if hdr.Clicked() {
			setExpanded(false)
		}
		ui.Row().FillWidth().Items(ui.Stretch).Gap(10).PadLeft(8).Children(func() {
			ui.Column().Width(1.5).FillHeight().PadY(4).Shrink(0).Children(func() {
				ui.Row().Fill().Radius(1).Background(sp.LineSubtle)
			})
			ui.Column().Grow(1).Gap(6).Children(func() {
				for idx := startIdx; idx < endIdx; idx++ {
					renderItem(idx)
				}
			})
		})
	})
}

func (c *StudioController) renderThinkingBlock(sp StudioPalette, hitKey, text, kind string, durationMs int64, live bool, expanded, userToggled *bool) {
	if text == "" && kind != "redacted" {
		if live {
			ui.Row().PadX(6).PadY(3).Items(ui.Center).Gap(8).Children(func() {
				ui.Spinner().Size(13, 13)
				ui.Text("思考中…").FontSize(12).Color(sp.Ink3)
			})
		}
		return
	}
	chev := emui.IconChevronRight
	if *expanded {
		chev = emui.IconChevronDown
	}
	thinkHdr := ui.Row().PadX(6).PadY(3).Radius(6).Items(ui.Center).Gap(6).
		Hit(ui.ID(), "展开思考过程 "+hitKey).
		Hover(ui.Look{}.Background(sp.BgHover))
	thinkHdr.Children(func() {
		if live {
			ui.Spinner().Size(12, 12)
			ui.Text("思考中…").FontSize(12).Color(sp.Ink2)
			ui.Icon(chev).Size(11, 11).Color(sp.Ink3)
			return
		}
		ui.Icon(chev).Size(12, 12).Color(sp.Ink3)
		lbl := "已思考"
		if kind == "redacted" {
			lbl = "已思考（加密推理过程）"
		} else if durationMs >= 500 {
			lbl = fmt.Sprintf("已思考 · %.1fs", float64(durationMs)/1000.0)
		}
		ui.Text(lbl).FontSize(12).Color(sp.Ink3)
	})
	if thinkHdr.Clicked() && kind != "redacted" {
		*expanded = !*expanded
		*userToggled = true
	}
	if *expanded && text != "" {
		ui.Row().FillWidth().PadLeft(8).Gap(10).Children(func() {
			ui.Row().Width(2).FillHeight().Radius(1).Background(sp.LineDefault)
			ui.Wrap(text).FontSize(12.5).LineHeight(20).Color(sp.Ink3)
		})
	}
}

func (c *StudioController) renderMarkdownBlock(sp StudioPalette, label, text string, statePtr **markdown.State, linkCache *markdownLinkCache) {
	if text == "" {
		return
	}
	if *statePtr == nil {
		*statePtr = &markdown.State{
			Style: markdown.Style{
				Size:       14,
				CodeSize:   12.5,
				LineHeight: 24,
				Face:       emui.ProseFontFace(),
				MonoFace:   emui.CodeMonoFace(),
				FillTables: true,
				Highlight:  c.hooks.HighlightCode,
			},
		}
		bindMarkdownFileLinkPointer(*statePtr, func(relPath string, line int) {
			c.openWorkspaceFileInInspector(relPath, line, false)
		})
	}
	source := text
	if workDir := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir); workDir != "" && linkCache != nil {
		index, indexRev := c.workspaceFileIndexFor(workDir)
		source = linkCache.resolve(workDir, "", text, index, indexRev)
	}
	(*statePtr).Look = studioMarkdownLook(sp)
	(*statePtr).Source = source
	h := (*statePtr).Height()
	if h <= 0 {
		h = float32(strings.Count(text, "\n")+2) * 24
		c.wake.Invalidate()
	}
	markdown.View(label, *statePtr).FillWidth().Height(h)
}

func compactPermissionTitle(perm *PermissionCardItem) string {
	s := strings.TrimSpace(perm.ToolName)
	if s == "" {
		s = strings.TrimSpace(perm.CommandOrPath)
	}
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

func streamingProgressLabel(m *ChatMessage, hasRunningTool bool) string {
	if hasRunningTool {
		return ""
	}
	if len(m.Segments) > 0 {
		switch m.Segments[len(m.Segments)-1].Kind {
		case SegmentThinking:
			return ""
		case SegmentText:
			return "正在生成…"
		case SegmentTools:
			return "正在思考并整理回复…"
		}
	}
	if m.Text != "" {
		return "正在生成…"
	}
	if len(m.Tools) == 0 && len(m.Permissions) > 0 {
		for i := len(m.Permissions) - 1; i >= 0; i-- {
			p := &m.Permissions[i]
			if p.Resolved && p.Allowed && !p.Cancelled {
				if title := compactPermissionTitle(p); title != "" {
					return "运行中 · " + title
				}
				return "正在执行命令…"
			}
		}
	}
	if len(m.Tools) > 0 || len(m.Permissions) > 0 {
		return "正在思考并整理回复…"
	}
	return ""
}

func (c *StudioController) renderPermissionCard(pal emui.EmberPalette, sp StudioPalette, th *store.ThreadMeta, perm *PermissionCardItem) {
	if perm.Cancelled || (perm.Resolved && perm.Allowed) {
		return
	}
	if perm.Resolved {
		ui.Row().FillWidth().PadX(6).PadY(2).Items(ui.Center).Gap(6).Children(func() {
			ui.Icon(emui.IconClose).Size(10, 10).Color(sp.AccRose)
			lbl := "已拒绝执行"
			if title := compactPermissionTitle(perm); title != "" {
				lbl += " · " + title
			}
			ui.Text(lbl).Grow(1).FontSize(11).Color(sp.Ink3).Ellipsis()
		})
		return
	}
	scopeLabel := "本地工作区"
	if th != nil && th.WorkspaceMode == store.WorkspaceModeWorktree {
		scopeLabel = "Worktree 范围"
	}
	var permRelPath string
	var permLine int
	var permHasFile bool
	if perm.CommandOrPath != "" {
		if wd := strings.TrimSpace(c.activeRightWorkspaceContext().WorkDir); wd != "" {
			index, indexRev := c.workspaceFileIndexFor(wd)
			permRelPath, permLine, permHasFile = perm.fileCache.resolve(wd, perm.CommandOrPath, index, indexRev)
		}
	}
	ui.Column().FillWidth().Pad(14).Gap(10).Radius(12).
		Background(sp.BgElevated).Border(1, sp.LineDefault).
		Children(func() {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(10).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(7).Children(func() {
					emui.StatusDot(6, sp.AccAmber)
					ui.Text("请求执行命令 · " + compactPermissionTitle(perm)).Grow(1).FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
				})
				ui.Text(scopeLabel).Shrink(0).FontSize(11).Color(sp.Ink3)
			})
			if perm.CommandOrPath != "" {
				ui.Column().FillWidth().PadX(12).PadY(8).Radius(8).
					Background(sp.BgCode).Border(1, sp.LineSubtle).
					Children(func() {
						ui.Wrap(perm.CommandOrPath).FontSize(11.5).MonoFace(emui.CodeMonoFace()).LineHeight(17).Color(sp.Ink1)
					})
			}
			sendDecision := func(allow, remember bool) {
				perm.Resolved = true
				perm.Allowed = allow
				if c.hooks.RespondPermission != nil {
					reqID := perm.RequestID
					threadID := th.ID
					go func() {
						if err := c.hooks.RespondPermission(threadID, reqID, allow, remember); err != nil {
							c.postUI(func() {
								c.state.ToastText = "发送审批响应失败：" + err.Error()
								c.state.ToastOK = false
							})
						}
					}()
				}
			}
			ui.Row().Items(ui.Center).Gap(8).Children(func() {
				allowBtn := ui.Row().Height(28).PadX(12).Center().Radius(8).
					Background(sp.BtnPrimaryBg).
					Hit(ui.ID(), "允许一次 "+perm.RequestID).
					Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
				allowBtn.Children(func() {
					ui.Text("允许一次").FontSize(12).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
				})
				if allowBtn.Clicked() {
					sendDecision(true, false)
				}

				alwaysBtn := ui.Row().Height(28).PadX(12).Center().Radius(8).
					Background(sp.BgPill).Border(1, sp.LineSubtle).
					Hit(ui.ID(), "本线程自动允许 "+perm.RequestID).
					Hover(ui.Look{}.Background(sp.BgActive))
				alwaysBtn.Children(func() {
					ui.Text("本线程自动允许").FontSize(12).Color(sp.Ink2)
				})
				if alwaysBtn.Clicked() {
					sendDecision(true, true)
				}

				denyBtn := ui.Row().Height(28).PadX(10).Center().Radius(8).
					Hit(ui.ID(), "拒绝 "+perm.RequestID).
					Hover(ui.Look{}.Background(sp.TintRose))
				denyBtn.Children(func() {
					ui.Text("拒绝").FontSize(12).Color(sp.AccRose)
				})
				if denyBtn.Clicked() {
					sendDecision(false, false)
				}

				if permHasFile {
					viewBtn := ui.Row().Height(28).PadX(10).Center().Radius(8).Gap(5).
						Background(sp.BgPill).Border(1, sp.LineSubtle).
						Hit(ui.ID(), "查看审批文件 "+perm.RequestID).
						Tooltip("在右侧面板查看 " + formatFileLocation(permRelPath, permLine)).
						Hover(ui.Look{}.Background(sp.TintSky))
					viewBtn.Children(func() {
						ui.Icon(emui.IconFileText).Size(12, 12).Color(sp.AccSky)
						ui.Text("查看文件").FontSize(12).Color(sp.AccSky)
					})
					if viewBtn.Clicked() {
						c.openWorkspaceFileInInspector(permRelPath, permLine, false)
					}
				}
			})
		})
}

func (c *StudioController) renderAttributionFooter(sp StudioPalette, a *QuotaAttributionBadge) {
	nodesText := "本机"
	if len(a.NodesUsed) > 0 {
		nodesText = strings.Join(a.NodesUsed, " → ")
	}
	modelLabel := FormatModelDisplayName(a.PrimaryModel)
	if modelLabel == "" {
		modelLabel = a.PrimaryModel
	}
	summary := fmt.Sprintf("%s · %s · %d次请求 · %.1fs",
		nodesText, modelLabel, a.RequestCount, float64(a.TotalDurationMs)/1000.0)
	if a.LatestRemainingPct >= 0 {
		summary += fmt.Sprintf(" · 余 %.0f%%", a.LatestRemainingPct)
	}
	ui.Row().Items(ui.Center).PadTop(2).Children(func() {
		ui.Text(summary).FontSize(11.5).Color(sp.Ink3)
	})
}

func (c *StudioController) renderDiffPane(pal emui.EmberPalette) {
	if c.hooks.RenderDiffPane != nil {
		c.hooks.RenderDiffPane(pal, c.state.activeThread())
		return
	}
	if c.rightPanel != nil {
		c.rightPanel.Render(pal, c.InvalidateUI)
		return
	}
	if c.diffPanel != nil {
		c.diffPanel.Render(pal, c.state.activeThread(), c.InvalidateUI)
		return
	}
	sp := c.studioPalette()
	ui.Column().Fill().Background(sp.BgSidebar).Children(func() {
		ui.Row().FillWidth().Height(40).PadX(12).Items(ui.Center).Justify(ui.Between).Children(func() {
			ui.Text("变更").FontSize(12).Weight(gfx.WeightSemibold).Color(sp.Ink1)
			ui.Text("0").FontSize(12).Color(sp.Ink3)
		})
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		ui.Column().Grow(1).FillWidth().Center().Pad(16).Gap(6).Children(func() {
			ui.Text("工作区干净，暂无未提交变更").FontSize(12).Color(sp.Ink3)
		})
	})
}

func (c *StudioController) renderTerminalPane(pal emui.EmberPalette) {
	if c.hooks.RenderTerminalPane != nil {
		c.hooks.RenderTerminalPane(pal, c.state.activeThread())
		return
	}
	if c.termPanel != nil {
		c.termPanel.Render(pal, c.state.activeThread(), func() {
			c.state.Panels.TerminalOpen = false
			c.persistLayoutPrefs()
		})
		return
	}
	sp := c.studioPalette()
	ui.Column().Fill().Background(sp.BgTerminal).Children(func() {
		ui.Row().FillWidth().Height(32).PadX(12).Items(ui.Center).Justify(ui.Between).Background(sp.BgSidebar).Children(func() {
			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				ui.Icon(emui.IconTerminal).Size(12, 12).Color(sp.AccEmerald)
				ui.Text("pwsh").FontSize(11.5).MonoFace(emui.CodeMonoFace()).Color(sp.Ink1)
			})
			if studioGhostIconBtn(sp, emui.IconChevronDown, 13, "收起终端", false).Clicked() {
				c.state.Panels.TerminalOpen = false
				c.persistLayoutPrefs()
			}
		})
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		ui.Column().Grow(1).FillWidth().Center().Children(func() {
			ui.Text("终端未启动").FontSize(12).Color(sp.Ink3)
		})
	})
}
