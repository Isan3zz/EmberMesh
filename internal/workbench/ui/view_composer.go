package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/store"
)

func (c *StudioController) renderComposer(pal emui.EmberPalette) {
	sp := c.studioPalette()
	th := c.state.activeThread()
	isRunning := th != nil && c.state.RunningThreads[th.ID]
	scope, _, _ := c.state.currentRoute()
	failoverOn := scope != "manual"

	ui.Column().FillWidth().Items(ui.Center).PadX(24).PadTop(4).PadBottom(16).Background(sp.BgCanvas).Children(func() {
		// Floating rounded-18 Composer Card (Airy Cindy/T3 Style)
		ui.Column().MaxWidth(studioReadingMaxW).FillWidth().Radius(18).
			Background(sp.BgComposer).Border(1, sp.LineDefault).
			Children(func() {
				c.renderComposerAttachments(sp)

				// Seamless borderless multiline input area inside rounded-16 Composer Card
				ui.Column().FillWidth().PadX(10).PadTop(8).PadBottom(2).Children(func() {
					c.composerID = ui.ID()
					ui.TextArea(&c.state.Composer.Text, "对话输入框", "描述你的任务，或点击 + 上传文件与图片…", ui.WithID(c.composerID)).
						FillWidth().Height(58).FontSize(13.5).
						Background(sp.BgComposer).Border(0, gfx.Color{})
				})

				// Bottom toolbar row
				ui.Row().FillWidth().PadX(12).PadTop(4).PadBottom(10).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
					ui.Row().Items(ui.Center).Gap(5).Children(func() {
						addBtn := ui.Row().Size(26, 26).Center().Radius(7).Shrink(0).
							Hit(ui.ID(), "添加文件或图片").
							Tooltip("上传文件或图片（支持拖拽与 Ctrl+V 粘贴截图）").
							Hover(ui.Look{}.Background(sp.BgHover))
						addBtn.Children(func() {
							ui.Icon(emui.IconPlus).Size(14, 14).Color(sp.Ink2)
						})
						if addBtn.Clicked() {
							c.browseComposerAttachments()
						}

						c.renderUnifiedComputeSelector(pal, sp)
						c.renderPermissionModePill(sp)
					})

					ui.Row().Items(ui.Center).Gap(6).Shrink(0).Children(func() {
						if failoverOn {
							foTip := ui.Row().Size(26, 26).Center().Radius(7).
								Hit(ui.ID(), "自动转移状态").
								Tooltip("自动转移已开启：429 / 锁机时无感换机").
								Hover(ui.Look{}.Background(sp.BgHover))
							foTip.Children(func() {
								ui.Icon(emui.IconSwap).Size(13, 13).Color(sp.Ink3)
							})
							if foTip.Clicked() {
								c.state.Overlays.ShowComputePopover = !c.state.Overlays.ShowComputePopover
							}
						}
						c.renderSendOrStopButton(pal, sp, th, isRunning)
					})
				})
			})
	})
}

func (c *StudioController) renderSendOrStopButton(pal emui.EmberPalette, sp StudioPalette, th *store.ThreadMeta, isRunning bool) {
	if isRunning {
		isInterrupting := th != nil && c.state.InterruptingThreads[th.ID]
		tip := "中断当前回合"
		if isInterrupting {
			tip = "正在中断…"
		}
		ui.Key("composer-stop")
		stopBtn := ui.Row().Size(28, 28).Center().Radius(99).
			Background(sp.TintRose).Border(1, sp.AccRose).
			Hit(ui.ID(), "停止生成").
			Tooltip(tip)
		if !isInterrupting {
			stopBtn.Hover(ui.Look{}.Background(sp.BgActive))
		}
		stopBtn.Children(func() {
			iconCol := sp.AccRose
			if isInterrupting {
				iconCol = sp.Ink3
			}
			ui.Icon(emui.IconStop).Size(12, 12).Color(iconCol)
		})
		if stopBtn.Clicked() && !isInterrupting && th != nil {
			tid := th.ID
			if c.hooks.InterruptThread == nil {
				c.state.RunningThreads[tid] = false
				delete(c.state.InterruptingThreads, tid)
				return
			}
			if c.state.InterruptingThreads == nil {
				c.state.InterruptingThreads = make(map[string]bool)
			}
			c.state.InterruptingThreads[tid] = true
			go func() { _ = c.hooks.InterruptThread(tid) }()
		}
		return
	}

	disabled := strings.TrimSpace(c.state.Composer.Text) == "" && len(c.state.Composer.Attachments) == 0
	bg := sp.BtnPrimaryBg
	fg := sp.BtnPrimaryFg
	if disabled {
		bg = sp.BgActive
		fg = sp.Ink3
	}
	ui.Key("composer-send")
	sendBtn := ui.Row().Size(28, 28).Center().Radius(99).
		Background(bg).
		Hit(ui.ID(), "发送消息").
		Tooltip("发送 (Enter · Shift+Enter 换行)").
		Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
	sendBtn.Children(func() {
		ui.Icon(emui.IconArrowUp).Size(14, 14).Color(fg)
	})
	if sendBtn.Clicked() && !disabled {
		c.sendComposerMessage()
	}
}

func (c *StudioController) renderPermissionModePill(sp StudioPalette) {
	mode := c.state.Draft.PermissionMode
	if th := c.state.activeThread(); th != nil && th.PermissionMode != "" {
		mode = th.PermissionMode
	}
	if mode != "ask" && mode != "auto" {
		mode = "accept_edits"
	}
	type permOpt struct {
		id, label, desc string
	}
	opts := []permOpt{
		{id: "ask", label: "逐次询问", desc: "改文件或执行命令前先确认"},
		{id: "accept_edits", label: "自动编辑", desc: "自动允许改代码，执行命令前确认"},
		{id: "auto", label: "全自动", desc: "自动允许改文件与执行终端命令"},
	}
	curLabel := "自动编辑"
	for _, o := range opts {
		if o.id == mode {
			curLabel = o.label
			break
		}
	}

	anchor := ui.Row().Height(26).PadX(7).Radius(7).Items(ui.Center).Gap(4).Shrink(0).
		Hit(ui.ID(), "切换工具审批模式").
		Tooltip("选择本会话的工具审批策略").
		Hover(ui.Look{}.Background(sp.BgHover))
	anchor.Children(func() {
		ui.Icon(emui.IconShield).Size(12, 12).Color(sp.Ink3)
		ui.Text(curLabel).FontSize(11.5).Color(sp.Ink2)
		ui.Icon(emui.IconChevronDown).Size(10, 10).Color(sp.Ink3)
	})
	if anchor.Clicked() {
		c.state.Overlays.CloseComputePopover()
		c.state.Overlays.ShowPermissionPopover = !c.state.Overlays.ShowPermissionPopover
	}

	ui.Popover(anchor, &c.state.Overlays.ShowPermissionPopover, ui.PopoverSpec{
		Side:    style.PopoverTop,
		Width:   252,
		Padding: 1,
	}, func() {
		ui.Column().FillWidth().Background(sp.BgPopover).Radius(12).Children(func() {
			ui.Row().FillWidth().PadX(12).PadY(8).Items(ui.Baseline).Justify(ui.Between).Children(func() {
				ui.Text("工具审批策略").FontSize(11.5).Weight(gfx.WeightSemibold).Color(sp.Ink1)
				ui.Text("本会话生效").FontSize(10.5).Color(sp.Ink3)
			})
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
			ui.Column().FillWidth().Pad(6).Gap(2).Children(func() {
				for _, opt := range opts {
					o := opt
					selected := o.id == mode
					row := ui.Row().FillWidth().PadX(8).PadY(6).Radius(7).Items(ui.Center).Justify(ui.Between).Gap(6).
						Hit(ui.ID(), "审批策略 "+o.id).
						Hover(ui.Look{}.Background(sp.BgHover))
					if selected {
						row.Background(sp.BgActive)
					}
					row.Children(func() {
						ui.Column().Grow(1).Gap(2).Children(func() {
							ui.Text(o.label).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1)
							ui.Text(o.desc).FontSize(10).Color(sp.Ink3)
						})
						if selected {
							ui.Icon(emui.IconCheck).Size(12, 12).Color(sp.AccEmerald)
						}
					})
					if row.Clicked() {
						c.state.Overlays.ShowPermissionPopover = false
						if th := c.state.activeThread(); th != nil {
							th.PermissionMode = o.id
							c.setThreadPermissionModeAsync(*th, o.id)
						} else {
							c.state.Draft.PermissionMode = o.id
						}
					}
				}
			})
		})
	})
}

// renderUnifiedComputeSelector renders the prototype full-pill compute capsule
// and its 420px machine-grouped Node x Model x Quota Popover.
func (c *StudioController) renderUnifiedComputeSelector(pal emui.EmberPalette, sp StudioPalette) {
	scope, targetNodeID, model := c.state.currentRoute()
	snap := c.state.Snapshot
	ag := c.state.activeAgent()

	nodeLabel := "本机"
	pct := -1.0
	resetStr := ""

	if scope == "smart_burn" {
		nodeLabel = "临期优先"
		if snap != nil {
			nodes := append([]quota.PeerNode{snap.Self}, snap.Peers...)
			for i := range nodes {
				n := nodes[i]
				if !n.IsSelf && (!n.Online || !n.IsApproved) {
					continue
				}
				p5, _, rStr := nodeQuotaMetaForModel(n, ag.ProviderKey, model)
				if p5 > pct {
					pct = p5
					resetStr = rStr
				}
			}
		}
	} else if snap != nil {
		if targetNodeID == "" || targetNodeID == "self" || targetNodeID == snap.Self.NodeID {
			n := snap.Self
			nodeLabel = c.state.nodeDisplayName(n)
			pct, _, resetStr = nodeQuotaMetaForModel(n, ag.ProviderKey, model)
		} else {
			for _, p := range snap.Peers {
				if p.NodeID == targetNodeID || p.Hostname == targetNodeID {
					nodeLabel = c.state.nodeDisplayName(p)
					pct, _, resetStr = nodeQuotaMetaForModel(p, ag.ProviderKey, model)
					break
				}
			}
		}
	}
	if model == "" {
		defs := DefaultModelsForProvider(ag.ProviderKey)
		if len(defs) > 0 {
			model = defs[0]
		}
	}

	displayModel, _ := SplitModelEffortSuffix(model)
	if displayModel == "" {
		displayModel = model
	}
	rawModels := c.state.activeNodeModelsForProvider(ag.ProviderKey)
	activeFam, activeEff, _, _ := ResolveModelAndEffort(GroupModelsByEffort(rawModels, ag.ProviderKey), model, c.state.currentEffort())
	effortBadge := ""
	if len(activeFam.Efforts) > 0 && activeEff != "" {
		effortBadge, _ = EffortDisplayLabel(activeEff)
	}

	anchor := ui.Row().Height(28).PadX(8).Radius(7).Items(ui.Center).Gap(5).Shrink(0).
		Hit(ui.ID(), "选择算力节点与模型").
		Tooltip("一步切换算力节点、模型、思考强度与转移策略（0 进程重启）").
		Hover(ui.Look{}.Background(sp.BgHover))
	anchor.Children(func() {
		ui.Text(nodeLabel).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink2)
		ui.Text("/").FontSize(11.5).Color(sp.Ink4)
		ui.Text(FormatModelDisplayName(displayModel)).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1)
		if effortBadge != "" {
			ui.Text("·").FontSize(11.5).Color(sp.Ink4)
			ui.Text(effortBadge).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink2)
		}
		if pct >= 0 {
			ui.Text("·").FontSize(11.5).Color(sp.Ink4)
			ui.Text(formatCompactPct(pct)).FontSize(11.5).Color(sp.Ink3)
			if resetStr != "" {
				ui.Text(resetStr).FontSize(11.5).Color(sp.Ink4)
			}
		}
		ui.Icon(emui.IconChevronDown).Size(10.5, 10.5).Color(sp.Ink3)
	})
	if anchor.Clicked() {
		c.state.Overlays.ShowPermissionPopover = false
		if c.state.Overlays.ShowComputePopover {
			c.state.Overlays.CloseComputePopover()
		} else {
			c.state.Overlays.ShowComputePopover = true
			c.state.Overlays.ComputeEffortSubOpen = false
			c.state.Overlays.ComputeEffortNodeKey = ""
			c.state.Overlays.ComputeEffortFamily = nil
			c.state.Overlays.EditingAliasNodeID = ""
		}
	}
	if !c.state.Overlays.ShowComputePopover {
		c.state.Overlays.ComputeEffortSubOpen = false
		c.state.Overlays.ComputeEffortNodeKey = ""
		c.state.Overlays.ComputeEffortFamily = nil
	}

	const (
		computePopPad    float32 = 1
		computePopLeftW  float32 = 380
		computePopDivW   float32 = 1
		computePopRightW float32 = 188
	)
	showSubEffort := c.state.Overlays.ComputeEffortSubOpen && c.state.Overlays.ComputeEffortFamily != nil && len(c.state.Overlays.ComputeEffortFamily.Efforts) > 0
	popW := computePopLeftW + 2*computePopPad
	if showSubEffort {
		popW = computePopLeftW + computePopDivW + computePopRightW + 2*computePopPad
	}

	ui.Popover(anchor, &c.state.Overlays.ShowComputePopover, ui.PopoverSpec{
		Side:    style.PopoverTop,
		Align:   ui.Start,
		Width:   popW,
		Padding: computePopPad,
	}, func() {
		c.renderComputePopoverBody(pal, sp, scope, targetNodeID, model, showSubEffort, computePopLeftW, computePopDivW, computePopRightW)
	})
}

func (c *StudioController) renderComputePopoverBody(
	pal emui.EmberPalette,
	sp StudioPalette,
	scope, targetNodeID, curModel string,
	showSubEffort bool,
	leftW, divW, rightW float32,
) {
	snap := c.state.Snapshot
	ag := c.state.activeAgent()

	ui.Row().FillWidth().Background(sp.BgPopover).Radius(12).Items(ui.Stretch).Children(func() {
		ui.Column().Width(leftW).Shrink(0).Children(func() {
			// Header: "Claude · 选择节点与模型" + clean human caption (no internal /_s/ jargon)
			ui.Row().FillWidth().PadX(14).PadY(10).Items(ui.Baseline).Justify(ui.Between).Children(func() {
				ui.Text(ag.ShortName + " · 选择节点与模型").FontSize(12.5).Weight(gfx.WeightSemibold).Color(sp.Ink1)
				ui.Text("本会话独立生效").FontSize(11).Color(sp.Ink3)
			})
			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

			// 2-column strategy row: Smart Burn + Failover Toggle
			ui.Row().FillWidth().PadX(12).PadY(10).Gap(8).Children(func() {
				isSB := scope == "smart_burn"
				sbBg := sp.BgPill
				sbBd := sp.LineSubtle
				if isSB {
					sbBg = sp.TintOrange
					sbBd = sp.AccOrange
				}
				sbCard := ui.Column().Grow(1).PadX(10).PadY(8).Radius(10).Gap(3).
					Background(sbBg).Border(1, sbBd).
					Hit(ui.ID(), "临期优先策略").
					Hover(ui.Look{}.Background(sp.BgActive))
				sbCard.Children(func() {
					ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
						ui.Row().Items(ui.Center).Gap(6).Children(func() {
							ui.Icon(emui.IconFlame).Size(13, 13).Color(sp.AccOrange)
							ui.Text("临期优先").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
						})
						if isSB {
							emui.StatusDot(6, sp.AccOrange)
						}
					})
					ui.Text("自动烧最快重置的节点").FontSize(10.5).Color(sp.Ink3)
				})
				if sbCard.Clicked() {
					c.selectSmartBurn()
				}

				failoverOn := scope == "failover"
				foBg := sp.BgPill
				foBd := sp.LineSubtle
				if failoverOn {
					foBg = sp.TintSky
					foBd = sp.AccSky
				}
				foDesc := "429 / 锁机时无感换机"
				if isSB {
					foDesc = "已包含 · 点击切回指定节点转移"
				} else if !failoverOn {
					foDesc = "已关闭 · 严格锁定当前节点"
				}
				foCard := ui.Column().Grow(1).PadX(10).PadY(8).Radius(10).Gap(3).
					Background(foBg).Border(1, foBd).
					Hit(ui.ID(), "切换自动转移").
					Hover(ui.Look{}.Background(sp.BgActive))
				foCard.Children(func() {
					ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
						ui.Row().Items(ui.Center).Gap(6).Children(func() {
							ui.Icon(emui.IconSwap).Size(13, 13).Color(sp.AccSky)
							ui.Text("自动转移").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink1)
						})
						if failoverOn || isSB {
							emui.StatusDot(6, sp.AccSky)
						}
					})
					ui.Text(foDesc).FontSize(10.5).Color(sp.Ink3)
				})
				if foCard.Clicked() {
					c.toggleFailover(!failoverOn)
				}
			})

			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

			// Machine-grouped Node x Model list
			ui.Scroll().FillWidth().MaxHeight(265).Children(func() {
				ui.Column().FillWidth().Pad(8).Gap(10).Children(func() {
					var nodes []quota.PeerNode
					if snap != nil {
						nodes = append(nodes, snap.Self)
						nodes = append(nodes, snap.Peers...)
					} else {
						nodes = append(nodes, quota.PeerNode{NodeID: "self", Hostname: "local", IsSelf: true, IsApproved: true, Online: true})
					}
					for _, n := range nodes {
						node := n
						if !node.IsSelf && !node.Online {
							continue
						}
						c.renderComputeNodeGroup(pal, sp, node, ag.ProviderKey, scope, targetNodeID, curModel)
					}
				})
			})

			ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
			connectRow := ui.Row().FillWidth().PadX(12).PadY(9).Items(ui.Center).Justify(ui.Between).Gap(8).
				Hit(ui.ID(), "弹窗底部连接远程设备").
				Hover(ui.Look{}.Background(sp.BgHover))
			connectRow.Children(func() {
				ui.Text("+ 连接其他电脑 / 共享给好友").FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.AccSky)
				ui.Text("去配置 →").FontSize(11.5).Color(sp.Ink3)
			})
			if connectRow.Clicked() {
				c.state.Overlays.CloseComputePopover()
				c.openSettingsModal(SettingsTabNetwork)
			}
		}) // end left column

		if showSubEffort && c.state.Overlays.ComputeEffortSubOpen && c.state.Overlays.ComputeEffortFamily != nil && len(c.state.Overlays.ComputeEffortFamily.Efforts) > 0 {
			subFam := *c.state.Overlays.ComputeEffortFamily
			ui.Column().Width(divW).Shrink(0).Background(sp.LineSubtle)
			c.renderComputeEffortSubPane(sp, subFam, rightW)
		}
	})
}

func (c *StudioController) renderComputeNodeGroup(
	pal emui.EmberPalette,
	sp StudioPalette,
	node quota.PeerNode,
	providerKey string,
	scope, targetNodeID, curModel string,
) {
	displayName := c.state.nodeDisplayName(node)
	pools, hasProvider := nodeModelPoolsForProvider(node, providerKey)
	syncingLocal := node.IsSelf && !hasProvider && (c.state.Snapshot == nil || !c.state.Snapshot.GatewayRunning)
	if !hasProvider && node.IsSelf && !syncingLocal {
		pools = []nodeModelPool{{
			ID:       providerKey,
			Models:   DefaultModelsForProvider(providerKey),
			Pct5h:    -1,
			PctWeek:  -1,
			WinState: string(quota.WindowStateIdleUnstarted),
		}}
	}
	nodeKey := node.NodeID
	if node.IsSelf {
		nodeKey = "self"
	}
	roleLabel := "自有远端"
	if node.IsSelf {
		roleLabel = "当前设备"
	} else if node.IsPartner {
		roleLabel = "搭子机"
	}
	isPinnedNode := scope != "smart_burn" && ((node.IsSelf && (targetNodeID == "" || targetNodeID == "self" || targetNodeID == node.NodeID)) || (!node.IsSelf && targetNodeID == node.NodeID))
	isCollapsed := c.state.CollapsedComputeNodes[nodeKey]

	ui.Column().FillWidth().Pad(8).Gap(6).Radius(10).
		Background(sp.BgPill).Border(1, sp.LineSubtle).
		Children(func() {
			if c.state.Overlays.EditingAliasNodeID == nodeKey {
				ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
					ui.TextField(&c.state.Overlays.EditingAliasInput, "节点别名输入", "输入自定义备注名…").Grow(1).FontSize(11.5)
					if emui.SmallActionBtn(pal, "保存", true, false, false).Clicked() {
						c.saveNodeAliasAsync(nodeKey, c.state.Overlays.EditingAliasInput)
					}
					if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
						c.state.Overlays.EditingAliasNodeID = ""
					}
				})
			} else {
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
					ui.Row().Grow(1).Items(ui.Center).Gap(4).Children(func() {
						chev := emui.IconChevronDown
						if isCollapsed {
							chev = emui.IconChevronRight
						}
						toggleBtn := ui.Row().PadX(4).PadY(2).Radius(6).Items(ui.Center).Gap(5).
							Hit(ui.ID(), "折叠节点 "+nodeKey).
							Hover(ui.Look{}.Background(sp.BgHover))
						toggleBtn.Children(func() {
							ui.Icon(chev).Size(10.5, 10.5).Color(sp.Ink3)
							ui.Row().Items(ui.Baseline).Gap(5).Children(func() {
								ui.Text(displayName).FontSize(12).Weight(gfx.WeightSemibold).Color(sp.Ink1).Ellipsis()
								ui.Text(roleLabel).FontSize(11).Color(sp.Ink3)
								if !node.IsSelf && node.LatencyMs > 0 {
									ui.Text(fmt.Sprintf("%dms", node.LatencyMs)).FontSize(11).Color(sp.Ink3)
								}
							})
							if !node.IsSelf && !node.IsApproved {
								ui.Row().PadX(6).PadY(1).Radius(4).Background(sp.TintAmber).Children(func() {
									ui.Text("待确认").FontSize(9.5).Color(sp.AccAmber)
								})
							}
						})
						if toggleBtn.Clicked() {
							if c.state.CollapsedComputeNodes == nil {
								c.state.CollapsedComputeNodes = make(map[string]bool)
							}
							nextCollapsed := !isCollapsed
							c.state.CollapsedComputeNodes[nodeKey] = nextCollapsed
							if nextCollapsed && c.state.Overlays.ComputeEffortSubOpen && c.state.Overlays.ComputeEffortNodeKey == nodeKey {
								c.state.Overlays.ComputeEffortSubOpen = false
								c.state.Overlays.ComputeEffortNodeKey = ""
								c.state.Overlays.ComputeEffortFamily = nil
							}
						}
						renameBtn := ui.Row().Size(20, 20).Center().Radius(5).
							Hit(ui.ID(), "重命名节点 "+nodeKey).
							Tooltip("修改节点本地显示名称").
							Hover(ui.Look{}.Background(sp.BgActive))
						renameBtn.Children(func() {
							ui.Icon(emui.IconPencil).Size(11, 11).Color(sp.Ink3)
						})
						if renameBtn.Clicked() {
							c.state.Overlays.EditingAliasNodeID = nodeKey
							c.state.Overlays.EditingAliasInput = displayName
						}
					})

					if len(pools) == 1 {
						c.renderPoolQuotaBadge(sp, pools[0])
					} else if isCollapsed && len(pools) > 1 {
						c.renderCollapsedMultiPoolBadge(sp, pools)
					}
				})
			}

			if isCollapsed {
				return
			}

			if syncingLocal {
				ui.Row().FillWidth().PadX(10).PadY(6).Children(func() {
					ui.Text("正在同步可用模型与额度…").FontSize(11).Color(sp.Ink3)
				})
				return
			}
			if len(pools) == 0 {
				ui.Text("此节点未配置该渠道凭证").FontSize(11).Color(sp.Ink3)
				return
			}

			curBase, _ := SplitModelEffortSuffix(curModel)
			multiPool := len(pools) > 1
			ui.Column().FillWidth().Gap(6).Children(func() {
				for _, plItem := range pools {
					pl := plItem
					c.renderComputePoolSection(sp, node, nodeKey, providerKey, pl, multiPool, isPinnedNode, curBase)
				}
			})
		})
}

func (c *StudioController) renderCollapsedMultiPoolBadge(sp StudioPalette, pools []nodeModelPool) {
	ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
		shown := 0
		for _, pl := range pools {
			if pl.Pct5h < 0 {
				continue
			}
			if shown > 0 {
				ui.Text("·").FontSize(11).Color(sp.Ink4)
			}
			pctCol := sp.AccEmerald
			if pl.Pct5h <= 0 {
				pctCol = sp.AccRose
			} else if pl.Pct5h <= 20 || pl.Expiring {
				pctCol = sp.AccAmber
			}
			ui.Text(formatCompactPct(pl.Pct5h)).FontSize(11).Weight(gfx.WeightMedium).Color(pctCol)
			shown++
		}
	})
}

func (c *StudioController) renderPoolQuotaBadge(sp StudioPalette, pl nodeModelPool) {
	if pl.Pct5h < 0 && pl.PctWeek < 0 {
		return
	}
	tip := "5h 窗口余量（括号内为重置倒计时）"
	if pl.PctWeek >= 0 {
		tip = "5h 窗口余量 / 周余量（括号内为各自重置倒计时）"
	}
	ui.Row().Shrink(0).Items(ui.Center).Gap(2).Hit(ui.ID(), tip).Tooltip(tip).Children(func() {
		if pl.Pct5h >= 0 {
			pctCol := sp.AccEmerald
			if pl.Pct5h <= 0 {
				pctCol = sp.AccRose
			} else if pl.Pct5h <= 20 || pl.Expiring {
				pctCol = sp.AccAmber
			}
			ui.Text(formatCompactPct(pl.Pct5h)).FontSize(11).Weight(gfx.WeightMedium).Color(pctCol)
			if pl.ResetStr != "" {
				rCol := sp.Ink3
				if pl.Expiring {
					rCol = sp.AccAmber
				}
				ui.Text("(" + pl.ResetStr + ")").FontSize(11).Color(rCol)
			}
		}
		if pl.PctWeek >= 0 {
			if pl.Pct5h >= 0 {
				ui.Text("/").FontSize(11).Color(sp.Ink4)
			}
			weekText := formatCompactPct(pl.PctWeek)
			if pl.WeekResetStr != "" {
				weekText += "(" + pl.WeekResetStr + ")"
			}
			ui.Text(weekText).FontSize(11).Color(sp.Ink3)
		}
	})
}

func (c *StudioController) renderComputePoolSection(
	sp StudioPalette,
	node quota.PeerNode,
	nodeKey, providerKey string,
	pl nodeModelPool,
	showHeader, isPinnedNode bool,
	curBase string,
) {
	families := GroupModelsByEffort(pl.Models, providerKey)
	ui.Column().FillWidth().Gap(3).Children(func() {
		if showHeader {
			ui.Row().FillWidth().PadX(6).PadTop(2).Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
				ui.Text(pl.Label).FontSize(11).Weight(gfx.WeightMedium).Color(sp.Ink3)
				c.renderPoolQuotaBadge(sp, pl)
			})
		}
		if len(families) == 0 {
			msg := "暂无该子池推荐模型"
			if !showHeader && node.IsSelf {
				msg = "正在同步可用模型与额度…"
			}
			if pl.Pct5h >= 0 || (!showHeader && node.IsSelf) {
				ui.Row().FillWidth().PadX(10).PadY(5).Radius(8).Items(ui.Center).Children(func() {
					ui.Text(msg).FontSize(11).Color(sp.Ink3)
				})
			}
			return
		}
		for _, famItem := range families {
			fam := famItem
			selected := isPinnedNode && strings.EqualFold(curBase, fam.BaseID)
			hasEfforts := len(fam.Efforts) > 0
			row := ui.Row().FillWidth().PadX(10).PadY(6).Radius(8).Items(ui.Center).Justify(ui.Between).Gap(8).
				Hit(ui.ID(), "选择模型 "+nodeKey+" "+fam.BaseID).
				Hover(ui.Look{}.Background(sp.BgHover))
			if selected {
				row.Background(sp.BgActive).Border(1, sp.LineStrong)
			}
			row.Children(func() {
				famName := fam.DisplayName
				if famName == "" {
					famName = FormatModelDisplayName(fam.BaseID)
				}
				ui.Text(famName).FontSize(12).Color(sp.Ink1).Ellipsis()
				ui.Row().Shrink(0).Items(ui.Center).Gap(6).Children(func() {
					if selected && hasEfforts {
						activeEff, _ := fam.ResolveEffort(c.state.currentEffort())
						lblCN, _ := EffortDisplayLabel(activeEff)
						ui.Text(lblCN).FontSize(12).Color(sp.Ink2)
					}
					if selected {
						ui.Icon(emui.IconCheck).Size(12, 12).Color(sp.AccEmerald)
					}
					if hasEfforts {
						isSubOpenHere := c.state.Overlays.ComputeEffortSubOpen &&
							c.state.Overlays.ComputeEffortNodeKey == nodeKey &&
							c.state.Overlays.ComputeEffortFamily != nil &&
							strings.EqualFold(c.state.Overlays.ComputeEffortFamily.BaseID, fam.BaseID)
						chev := emui.IconChevronRight
						chevCol := sp.Ink4
						if isSubOpenHere {
							chev = emui.IconChevronLeft
							chevCol = sp.Ink2
						} else if selected {
							chevCol = sp.Ink2
						}
						ui.Icon(chev).Size(11, 11).Color(chevCol)
					}
				})
			})
			if row.Clicked() {
				c.selectNodeAndFamily(node, fam)
			}
		}
	})
}

func (c *StudioController) renderComputeEffortSubPane(sp StudioPalette, fam ModelFamilyOption, width float32) {
	activeEff, _ := fam.ResolveEffort(c.state.currentEffort())

	ui.Column().Width(width).Shrink(0).Children(func() {
		ui.Row().FillWidth().PadX(12).PadY(10).Items(ui.Center).Justify(ui.Between).Children(func() {
			ui.Text("思考强度").FontSize(12.5).Weight(gfx.WeightSemibold).Color(sp.Ink1)
		})
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

		ui.Column().FillWidth().PadX(10).PadTop(8).PadBottom(2).Children(func() {
			famName := fam.DisplayName
			if famName == "" {
				famName = FormatModelDisplayName(fam.BaseID)
			}
			ui.Text(famName).FontSize(11).Color(sp.Ink3).Ellipsis()
		})

		ui.Column().FillWidth().Pad(6).Gap(3).Children(func() {
			for _, e := range fam.Efforts {
				eff := e
				lblCN, lblEN := EffortDisplayLabel(eff)
				selected := eff == activeEff
				row := ui.Row().FillWidth().PadX(10).PadY(7).Radius(8).Items(ui.Center).Justify(ui.Between).Gap(6).
					Hit(ui.ID(), "思考强度 "+eff).
					Hover(ui.Look{}.Background(sp.BgHover))
				if selected {
					row.Background(sp.BgActive).Border(1, sp.LineStrong)
				}
				row.Children(func() {
					ui.Row().Items(ui.Center).Gap(6).Children(func() {
						ui.Text(lblCN).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1)
						ui.Text(lblEN).FontSize(11.5).Color(sp.Ink3)
					})
					if selected {
						ui.Icon(emui.IconCheck).Size(12, 12).Color(sp.AccEmerald)
					}
				})
				if row.Clicked() {
					_, concrete := fam.ResolveEffort(eff)
					c.selectEffort(eff, concrete)
				}
			}
		})
	})
}
