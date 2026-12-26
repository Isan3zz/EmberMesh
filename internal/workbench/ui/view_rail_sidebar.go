package ui

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
)

// renderAgentRail renders the leftmost 52px Agent switcher rail (Claude / Codex / Antigravity / Custom ACP + Add).
func (c *StudioController) renderAgentRail(pal emui.EmberPalette) {
	ui.Column().Width(StudioAgentRailW).FillHeight().PadY(10).Items(ui.Center).Justify(ui.Between).
		Background(pal.BgHeader).
		Children(func() {
			// Top: Agent icons + Add Custom ACP button
			ui.Column().Items(ui.Center).Gap(8).Children(func() {
				for _, ag := range c.state.allAgents() {
					desc := ag
					isActive := c.state.ActiveAgentKind == desc.Kind
					isRunning := c.state.agentHasRunningThread(desc.Kind)

					bg := pal.SurfaceSubtle
					border := pal.BorderSubtle
					fg := pal.TextSecondary
					if isActive {
						bg = pal.SurfaceActive
						border = pal.BorderActive
						fg = pal.TextPrimary
					}

					btn := ui.Row().Size(34, 34).Center().Radius(9).
						Background(bg).Border(1, border).
						Hit(ui.ID(), "Agent "+desc.Name).
						Tooltip(desc.Name).
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					btn.Children(func() {
						ui.Column().Items(ui.Center).Gap(2).Children(func() {
							ui.Text(desc.ShortGlyph).FontSize(13).Weight(gfx.WeightSemibold).Color(fg)
							dotCol := desc.AccentColor(pal)
							if isActive || isRunning {
								emui.StatusDot(4.5, dotCol)
							}
						})
					})
					if btn.Clicked() {
						c.switchAgent(desc.Kind)
					}
				}

				addBtn := ui.Row().Size(34, 34).Center().Radius(9).
					Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
					Hit(ui.ID(), "添加自定义 ACP Agent").
					Tooltip("接入自定义 ACP Agent").
					Hover(ui.Look{}.Background(pal.SurfaceHover))
				addBtn.Children(func() {
					ui.Text("+").FontSize(16).Weight(gfx.WeightMedium).Color(pal.TextMuted)
				})
				if addBtn.Clicked() {
					c.state.NewAgentError = ""
					c.state.ShowAddAgentDlg = true
				}
			})

			// Bottom: Theme + Accounts/Network Settings shortcuts
			ui.Column().Items(ui.Center).Gap(6).Children(func() {
				if emui.ToolbarIconBtn(pal, emui.IconKey, 14, "订阅账号管理", c.state.ShowSettingsModal && c.state.SettingsTab == SettingsTabAccounts, false).Clicked() {
					c.openSettingsModal(SettingsTabAccounts)
				}
				if emui.ToolbarIconBtn(pal, emui.IconNetwork, 14, "网络与配对设置", c.state.ShowSettingsModal && c.state.SettingsTab == SettingsTabNetwork, false).Clicked() {
					c.openSettingsModal(SettingsTabNetwork)
				}
			})
		})
}

// renderThreadSidebar renders the project-grouped conversation list with top "+ 新建对话" and "+ 新建项目" buttons.
func (c *StudioController) renderThreadSidebar(pal emui.EmberPalette) {
	ag := c.state.activeAgent()

	ui.Column().Fill().Children(func() {
		// Top pinned action header: "+ 新建对话" (direct draft) & "+ 新建项目"
		ui.Column().FillWidth().Pad(10).Gap(6).Children(func() {
			ui.Row().FillWidth().Gap(6).Children(func() {
				newChatBtn := ui.Row().Grow(1).Height(28).PadX(8).Center().Radius(7).
					Background(pal.PrimaryBtnBg).
					Hit(ui.ID(), "新建对话").
					Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
				newChatBtn.Children(func() {
					ui.Text("+ 新建对话").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.PrimaryBtnFg)
				})
				if newChatBtn.Clicked() {
					c.openNewDraftChat("")
				}

				newProjBtn := ui.Row().Height(28).PadX(8).Center().Radius(7).
					Background(pal.SurfaceSubtle).Border(1, pal.BorderCard).
					Hit(ui.ID(), "新建项目").
					Tooltip("新建或导入本地项目").
					Hover(ui.Look{}.Background(pal.SurfaceHover))
				newProjBtn.Children(func() {
					ui.Text("+ 项目").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextSecondary)
				})
				if newProjBtn.Clicked() {
					c.state.NewProjError = ""
					c.state.ShowNewProjectDlg = true
				}
			})

			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
				ui.Text(ag.Name + " 会话").FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextMuted)
				ui.Text(fmt.Sprintf("%d 个项目", len(c.state.Projects))).FontSize(10).Color(pal.TextMuted)
			})
		})

		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

		// Project-grouped thread list (empty projects stay visible with quick [+] button)
		ui.Scroll().Grow(1).FillWidth().Children(func() {
			ui.Column().FillWidth().Pad(8).Gap(6).Children(func() {
				if len(c.state.Projects) == 0 {
					ui.Column().FillWidth().Pad(12).Gap(6).Radius(8).
						Background(pal.SurfaceCard).Border(1, pal.BorderSubtle).
						Children(func() {
							ui.Text("尚未添加本地项目").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextSecondary)
							ui.Wrap("点击上方「+ 项目」导入已有 Git 仓库或创建新项目目录，即可按项目分组管理对话与 Worktree。").
								FontSize(10.5).LineHeight(15).Color(pal.TextMuted)
						})
					return
				}

				for _, p := range c.state.Projects {
					proj := p
					collapsed := c.state.CollapsedProjects[proj.ID]
					threads := c.state.threadsForProjectAndAgent(proj.ID, c.state.ActiveAgentKind)

					ui.Column().FillWidth().Gap(3).Children(func() {
						// Project group header
						ui.Row().FillWidth().Height(26).PadX(6).Items(ui.Center).Justify(ui.Between).Gap(4).Radius(6).
							Hover(ui.Look{}.Background(pal.SurfaceHover)).
							Children(func() {
								hdrHit := ui.Row().Grow(1).Items(ui.Center).Gap(5).
									Hit(ui.ID(), "项目分组 "+proj.Name)
								hdrHit.Children(func() {
									chev := emui.IconChevronDown
									if collapsed {
										chev = emui.IconChevronRight
									}
									ui.Icon(chev).Size(11, 11).Color(pal.TextMuted)
									ui.Text(proj.Name).FontSize(11.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary).Ellipsis()
									ui.Text(fmt.Sprintf("%d", len(threads))).FontSize(10).Mono().Color(pal.TextMuted)
								})
								if hdrHit.Clicked() {
									c.state.CollapsedProjects[proj.ID] = !collapsed
								}

								quickNew := ui.Row().Size(20, 20).Center().Radius(5).
									Hit(ui.ID(), "在项目 "+proj.Name+" 新建对话").
									Tooltip("在 " + proj.Name + " 中新建对话").
									Hover(ui.Look{}.Background(pal.SurfaceActive))
								quickNew.Children(func() {
									ui.Text("+").FontSize(13).Color(pal.TextSecondary)
								})
								if quickNew.Clicked() {
									c.openNewDraftChat(proj.ID)
								}
							})

						if collapsed {
							return
						}
						if len(threads) == 0 {
							ui.Row().FillWidth().PadLeft(22).PadY(3).Children(func() {
								ui.Text("暂无 " + ag.Name + " 会话").FontSize(10.5).Color(pal.TextMuted)
							})
							return
						}

						for _, t := range threads {
							c.renderThreadRow(pal, t)
						}
					})
				}
			})
		})
	})
}

func (c *StudioController) renderThreadRow(pal emui.EmberPalette, th store.ThreadMeta) {
	isSelected := c.state.ActiveThreadID == th.ID
	bg := gfx.Color{}
	border := gfx.Color{}
	if isSelected {
		bg = pal.SurfaceActive
		border = pal.BorderActive
	}

	node, pct := c.resolveThreadNodeTelemetry(th)
	dotCol := nodeDotColor(pal, th.RouteScope, node)

	row := ui.Row().FillWidth().PadX(8).PadY(6).Radius(7).Items(ui.Center).Justify(ui.Between).Gap(6).
		Hit(ui.ID(), "会话 "+th.Title).
		Hover(ui.Look{}.Background(pal.SurfaceHover))
	if bg.Alpha > 0 {
		row.Background(bg).Border(1, border)
	}
	row.Children(func() {
		ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
			emui.StatusDot(6.5, dotCol)
			ui.Column().Grow(1).Gap(2).Children(func() {
				ui.Text(th.Title).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
				branchSub := th.WorkBranch
				if th.WorkspaceMode == store.WorkspaceModeWorktree && th.BaseBranch != "" && th.WorkBranch != "" {
					branchSub = th.WorkBranch + " ← " + th.BaseBranch
				} else if th.BaseBranch != "" {
					branchSub = "Direct · " + th.BaseBranch
				}
				if branchSub != "" {
					ui.Text(branchSub).FontSize(10).Mono().Color(pal.TextMuted).Ellipsis()
				}
			})
		})

		ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
			if pct >= 0 {
				ui.Text(formatCompactPct(pct)).FontSize(10).Mono().Color(pal.TextMuted)
			}
			delBtn := ui.Row().Size(18, 18).Center().Radius(4).
				Hit(ui.ID(), "删除会话 "+th.Title).
				Tooltip("删除会话").
				Hover(ui.Look{}.Background(pal.RoseSoftBg))
			delBtn.Children(func() {
				ui.Icon(emui.IconClose).Size(10, 10).Color(pal.TextMuted)
			})
			if delBtn.Clicked() {
				c.deleteThread(th.ID)
			}
		})
	})
	if row.Clicked() {
		c.selectThread(th.ID)
	}
}

func (c *StudioController) resolveThreadNodeTelemetry(th store.ThreadMeta) (*quota.PeerNode, float64) {
	snap := c.state.Snapshot
	if snap == nil {
		return nil, -1
	}
	provKey := c.state.activeAgent().ProviderKey
	if th.RouteScope == "smart_burn" {
		best := -1.0
		nodes := append([]quota.PeerNode{snap.Self}, snap.Peers...)
		for _, n := range nodes {
			if !n.IsSelf && (!n.Online || !n.IsApproved) {
				continue
			}
			_, pct, _, ok := modelsAndQuotaForNode(n, provKey)
			if ok && pct > best {
				best = pct
			}
		}
		return nil, best
	}

	target := th.TargetNodeID
	if target == "" || target == "self" || target == snap.Self.NodeID {
		n := snap.Self
		_, pct, _, _ := modelsAndQuotaForNode(n, provKey)
		return &n, pct
	}
	for _, p := range snap.Peers {
		if p.NodeID == target || p.Hostname == target {
			cp := p
			_, pct, _, _ := modelsAndQuotaForNode(cp, provKey)
			return &cp, pct
		}
	}
	n := snap.Self
	_, pct, _, _ := modelsAndQuotaForNode(n, provKey)
	return &n, pct
}
