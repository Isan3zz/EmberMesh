package ui

import (
	"fmt"
	"strings"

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
			// Top: Official brand Agent icons + divider + Add Custom ACP button
			ui.Column().FillWidth().Items(ui.Center).Gap(8).Children(func() {
				for _, ag := range c.state.allAgents() {
					c.renderRailAgentButton(sp, ag)
				}

				ui.Row().Width(20).Height(1).Background(sp.LineDefault)

				addBtn := ui.Row().Size(36, 36).Center().Radius(10).
					Hit(ui.ID(), "添加自定义 ACP Agent").
					Tooltip("接入自定义 ACP Agent（OpenCode / Goose / Gemini CLI 等）").
					Hover(ui.Look{}.Background(sp.BgHover))
				addBtn.Children(func() {
					ui.Icon(IconPlus).Size(16, 16).Color(sp.Ink3)
				})
				if addBtn.Clicked() {
					c.state.NewAgentError = ""
					c.state.ShowAddAgentDlg = true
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
					Tooltip("设置（订阅账号、网络与配对配置）").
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
	bestPct := c.bestPoolQuotaForProvider(desc.ProviderKey)

	tip := desc.Name
	if bestPct >= 0 {
		tip = fmt.Sprintf("%s · 网格最高余量 %.0f%%", desc.Name, bestPct)
	}

	fg := sp.Ink3
	if isActive && desc.StudioAccent != nil {
		fg = desc.StudioAccent(sp)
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
		generalThreads := c.state.threadsForProjectAndAgent("", c.state.ActiveAgentKind)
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
							ui.Text(fmt.Sprintf("%d", len(generalThreads))).FontSize(10).Mono().Color(sp.Ink3)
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
			threads := c.state.threadsForProjectAndAgent(proj.ID, c.state.ActiveAgentKind)
			hasDraftHere := c.state.ActiveThreadID == "" && c.state.Draft.ProjectID == proj.ID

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
							ui.Text(fmt.Sprintf("%d", len(threads))).FontSize(10).Mono().Color(sp.Ink3)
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
					if hasDraftHere {
						c.renderSidebarDraftRow(sp, proj)
					}
					for _, t := range threads {
						c.renderThreadRow(sp, t)
					}
					if len(threads) == 0 && !hasDraftHere {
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

func (c *StudioController) renderSidebarDraftRow(sp StudioPalette, proj store.Project) {
	brText := "非 Git 目录"
	if proj.IsGitRepo {
		brText = c.state.Draft.BaseBranch
		if brText == "" {
			brText = proj.DefaultBranch
		}
	}
	wmText := string(c.state.Draft.WorkspaceMode)
	if wmText == "" {
		wmText = "worktree"
	}

	ui.Column().FillWidth().PadX(10).PadY(8).Radius(8).Gap(4).
		Background(sp.BgActive).Border(1, sp.LineStrong).
		Children(func() {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(7).Children(func() {
					emui.StatusDot(6, sp.AccSky)
					ui.Text("新对话").FontSize(12.5).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
				})
				ui.Row().PadX(6).PadY(1).Radius(4).Background(sp.TintSky).Children(func() {
					ui.Text("草稿").FontSize(10).Color(sp.AccSky)
				})
			})
			ui.Row().FillWidth().PadLeft(13).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
				ui.Text(brText).FontSize(10.5).Mono().Color(sp.Ink3).Ellipsis()
				ui.Text(wmText).FontSize(10).Mono().Color(sp.Ink3)
			})
		})
}

func (c *StudioController) renderThreadRow(sp StudioPalette, th store.ThreadMeta) {
	isSelected := c.state.ActiveThreadID == th.ID
	node, pct := c.resolveThreadNodeTelemetry(th)
	dotCol := studioNodeDotColor(sp, th.RouteScope, node)

	titleCol := sp.Ink2
	pctCol := sp.Ink3
	titleWeight := gfx.WeightRegular
	if isSelected {
		titleCol = sp.Ink1
		pctCol = sp.Ink2
		titleWeight = gfx.WeightMedium
	}

	nodeName := "本机"
	if c.state.Snapshot != nil && node != nil {
		nodeName = nodeDisplayName(*node, c.state.Snapshot.NodeAliases)
	}
	if th.RouteScope == "smart_burn" {
		nodeName = "临期 · " + nodeName
	}

	branchSub := th.WorkBranch
	if branchSub == "" {
		branchSub = th.BaseBranch
	}

	row := ui.Column().FillWidth().PadX(10).PadY(8).Radius(8).Gap(4).
		Hit(ui.ID(), "会话 "+th.Title).
		Hover(ui.Look{}.Background(sp.BgHover))
	if isSelected {
		row.Background(sp.BgActive)
	}
	row.Children(func() {
		ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
			ui.Row().Grow(1).Items(ui.Center).Gap(7).Children(func() {
				emui.StatusDot(6, dotCol)
				ui.Text(th.Title).FontSize(12.5).Weight(titleWeight).Color(titleCol).Ellipsis()
			})
			ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
				if pct >= 0 {
					ui.Text(formatCompactPct(pct)).FontSize(10.5).Mono().Color(pctCol)
				}
				if isSelected {
					delBtn := ui.Row().Size(16, 16).Center().Radius(4).
						Hit(ui.ID(), "删除会话 "+th.Title).
						Tooltip("删除会话").
						Hover(ui.Look{}.Background(sp.TintRose))
					delBtn.Children(func() {
						ui.Icon(emui.IconClose).Size(9.5, 9.5).Color(sp.Ink3)
					})
					if delBtn.Clicked() {
						c.deleteThread(th.ID)
					}
				}
			})
		})

		ui.Row().FillWidth().PadLeft(13).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
			ui.Text(branchSub).FontSize(10.5).Mono().Color(sp.Ink3).Ellipsis()
			ui.Text(nodeName).FontSize(10.5).Color(sp.Ink3)
		})
	})
	if row.Clicked() {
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
	agentThreads := 0
	for _, th := range c.state.Threads {
		if th.AgentKind == c.state.ActiveAgentKind && !th.Archived {
			agentThreads++
		}
	}

	ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
	ui.Row().FillWidth().Height(34).PadX(12).Items(ui.Center).Justify(ui.Between).Children(func() {
		ui.Row().Items(ui.Center).Gap(6).Children(func() {
			emui.StatusDot(6, sp.AccEmerald)
			ui.Text(portText).FontSize(11).Mono().Color(sp.Ink3)
		})
		ui.Text(fmt.Sprintf("%d 项目 · %d 会话", len(c.state.Projects), agentThreads)).FontSize(11).Color(sp.Ink3)
	})
}

func (c *StudioController) resolveThreadNodeTelemetry(th store.ThreadMeta) (*quota.PeerNode, float64) {
	snap := c.state.Snapshot
	if snap == nil {
		return nil, -1
	}
	provKey := c.state.activeAgent().ProviderKey
	if th.RouteScope == "smart_burn" {
		best := -1.0
		var bestNode *quota.PeerNode
		nodes := append([]quota.PeerNode{snap.Self}, snap.Peers...)
		for i := range nodes {
			n := nodes[i]
			if !n.IsSelf && (!n.Online || !n.IsApproved) {
				continue
			}
			if pct, _, _ := nodeQuotaMetaForModel(n, provKey, th.Model); pct > best {
				best = pct
				cp := n
				bestNode = &cp
			}
		}
		return bestNode, best
	}

	target := th.TargetNodeID
	if target == "" || target == "self" || target == snap.Self.NodeID {
		n := snap.Self
		pct, _, _ := nodeQuotaMetaForModel(n, provKey, th.Model)
		return &n, pct
	}
	for _, p := range snap.Peers {
		if p.NodeID == target || p.Hostname == target {
			cp := p
			pct, _, _ := nodeQuotaMetaForModel(cp, provKey, th.Model)
			return &cp, pct
		}
	}
	n := snap.Self
	pct, _, _ := nodeQuotaMetaForModel(n, provKey, th.Model)
	return &n, pct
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
