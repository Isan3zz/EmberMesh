package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
)

func (c *StudioController) renderComposer(pal emui.EmberPalette) {
	th := c.state.activeThread()
	isRunning := th != nil && c.state.RunningThreads[th.ID]

	ui.Column().FillWidth().Pad(12).Gap(8).Background(pal.BgCanvas).Children(func() {
		// Multiline IME TextArea
		ui.TextArea(&c.state.ComposerText, "对话输入框", "输入任务指令给 "+c.state.activeAgent().Name+"，支持 @引用文件...").
			FillWidth().Height(76)

		// Bottom toolbar: Unified Compute Selector Pill + Permission Mode + Send/Stop
		ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
			ui.Row().Items(ui.Center).Gap(8).Children(func() {
				c.renderUnifiedComputeSelector(pal)
				c.renderPermissionModePill(pal)
			})

			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				if isRunning {
					if emui.SmallActionBtn(pal, "停止", false, true, false).Clicked() {
						if c.hooks.InterruptThread != nil && th != nil {
							tid := th.ID
							go func() { _ = c.hooks.InterruptThread(tid) }()
						}
					}
				} else {
					disabled := strings.TrimSpace(c.state.ComposerText) == ""
					if emui.SmallActionBtn(pal, "发送", true, false, disabled).Clicked() {
						c.sendComposerMessage()
					}
				}
			})
		})
	})
}

func (c *StudioController) renderPermissionModePill(pal emui.EmberPalette) {
	mode := c.state.Draft.PermissionMode
	if th := c.state.activeThread(); th != nil && th.PermissionMode != "" {
		mode = th.PermissionMode
	}
	var label, next string
	switch mode {
	case "ask":
		label = "每次询问"
		next = "accept_edits"
	case "auto":
		label = "全自动"
		next = "ask"
	default:
		label = "自动编辑"
		next = "auto"
	}

	btn := ui.Row().Height(24).PadX(8).Radius(6).Items(ui.Center).Gap(4).
		Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
		Hit(ui.ID(), "切换工具审批模式").
		Tooltip("点击切换：每次询问 / 自动编辑 / 全自动").
		Hover(ui.Look{}.Background(pal.SurfaceHover))
	btn.Children(func() {
		ui.Icon(emui.IconShield).Size(11, 11).Color(pal.TextMuted)
		ui.Text(label).FontSize(10.5).Color(pal.TextSecondary)
	})
	if btn.Clicked() {
		if th := c.state.activeThread(); th != nil {
			th.PermissionMode = next
			if c.st != nil {
				_, _ = c.st.UpsertThread(*th)
			}
		} else {
			c.state.Draft.PermissionMode = next
		}
	}
}

// renderUnifiedComputeSelector renders the bottom telemetry capsule and its machine-grouped
// Node x Model x Quota Popover (PRD S-MESH-01, TECH_SPEC_WORKBENCH §2.3 & §7.2).
func (c *StudioController) renderUnifiedComputeSelector(pal emui.EmberPalette) {
	scope, targetNodeID, model := c.state.currentRoute()
	snap := c.state.Snapshot
	ag := c.state.activeAgent()

	var selectedNode *quota.PeerNode
	nodeLabel := "本机"
	pct := -1.0
	winState := string(quota.WindowStateIdleUnstarted)

	if scope == "smart_burn" {
		nodeLabel = "临期优先"
	} else if snap != nil {
		if targetNodeID == "" || targetNodeID == "self" || targetNodeID == snap.Self.NodeID {
			n := snap.Self
			selectedNode = &n
			nodeLabel = nodeDisplayName(n, snap.NodeAliases)
			_, pct, winState, _ = modelsAndQuotaForNode(n, ag.ProviderKey)
		} else {
			for _, p := range snap.Peers {
				if p.NodeID == targetNodeID || p.Hostname == targetNodeID {
					cp := p
					selectedNode = &cp
					nodeLabel = nodeDisplayName(cp, snap.NodeAliases)
					_, pct, winState, _ = modelsAndQuotaForNode(cp, ag.ProviderKey)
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

	dotCol := nodeDotColor(pal, scope, selectedNode)

	anchor := ui.Row().Height(26).PadX(9).Radius(7).Items(ui.Center).Gap(7).
		Background(pal.SurfaceCard).Border(1, pal.BorderCard).
		Hit(ui.ID(), "选择算力节点与模型").
		Tooltip("点击一步切换算力节点、模型与转移策略（0 进程重启）").
		Hover(ui.Look{}.Background(pal.SurfaceHover))
	anchor.Children(func() {
		emui.StatusDot(7, dotCol)
		ui.Text(nodeLabel).FontSize(11).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
		ui.Text("·").FontSize(11).Color(pal.TextMuted)
		ui.Text(model).FontSize(11).Mono().Color(pal.TextSecondary)
		if pct >= 0 {
			ui.Row().Width(38).Children(func() {
				emui.QuotaProgressBar(pal, pct, winState, 3)
			})
			ui.Text(formatCompactPct(pct)).FontSize(10.5).Mono().Color(pal.TextMuted)
		}
		ui.Icon(emui.IconChevronDown).Size(11, 11).Color(pal.TextMuted)
	})
	if anchor.Clicked() {
		c.state.ShowComputePopover = !c.state.ShowComputePopover
		c.state.EditingAliasNodeID = ""
	}

	ui.Popover(anchor, &c.state.ShowComputePopover, ui.PopoverSpec{
		Side:    style.PopoverTop,
		Width:   360,
		Padding: 10,
	}, func() {
		c.renderComputePopoverBody(pal, scope, targetNodeID, model)
	})
}

func (c *StudioController) renderComputePopoverBody(pal emui.EmberPalette, scope, targetNodeID, curModel string) {
	snap := c.state.Snapshot
	ag := c.state.activeAgent()

	ui.Column().FillWidth().Gap(10).Children(func() {
		// 1. Top Strategy Row: Smart Burn + Failover Toggle
		ui.Row().FillWidth().Gap(6).Children(func() {
			isSB := scope == "smart_burn"
			sbBg := pal.SurfaceSubtle
			sbBorder := pal.BorderSubtle
			if isSB {
				sbBg = pal.AmberSoftBg
				sbBorder = pal.AmberBorder
			}
			sbCard := ui.Row().Grow(1).PadX(9).PadY(7).Radius(8).Items(ui.Center).Gap(6).
				Background(sbBg).Border(1, sbBorder).
				Hit(ui.ID(), "临期优先策略").
				Hover(ui.Look{}.Background(pal.SurfaceHover))
			sbCard.Children(func() {
				emui.StatusDot(7, pal.AmberBar)
				ui.Column().Gap(1).Children(func() {
					ui.Text("临期优先 (Smart Burn)").FontSize(11).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
					ui.Text("优先消耗最快重置的已授权窗口").FontSize(9.5).Color(pal.TextMuted)
				})
			})
			if sbCard.Clicked() {
				c.selectSmartBurn()
			}

			failoverOn := scope != "manual"
			foLabel := "自动转移: 开"
			if !failoverOn {
				foLabel = "严格锁定"
			}
			if isSB {
				foLabel = "自动转移: 已含"
			}
			foBtn := emui.SmallActionBtn(pal, foLabel, failoverOn && !isSB, false, isSB)
			if foBtn.Clicked() && !isSB {
				c.toggleFailover(!failoverOn)
			}
		})

		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

		// 2. Machine-grouped Node x Model list
		ui.Scroll().FillWidth().MaxHeight(300).Children(func() {
			ui.Column().FillWidth().Gap(8).Children(func() {
				var nodes []quota.PeerNode
				var aliases map[string]string
				if snap != nil {
					nodes = append(nodes, snap.Self)
					nodes = append(nodes, snap.Peers...)
					aliases = snap.NodeAliases
				} else {
					nodes = append(nodes, quota.PeerNode{NodeID: "self", Hostname: "local", IsSelf: true, IsApproved: true, Online: true})
				}

				for _, n := range nodes {
					node := n
					if !node.IsSelf && !node.Online {
						continue
					}
					c.renderComputeNodeGroup(pal, node, aliases, ag.ProviderKey, scope, targetNodeID, curModel)
				}
			})
		})
	})
}

func (c *StudioController) renderComputeNodeGroup(
	pal emui.EmberPalette,
	node quota.PeerNode,
	aliases map[string]string,
	providerKey string,
	scope, targetNodeID, curModel string,
) {
	displayName := nodeDisplayName(node, aliases)
	models, pct, winState, hasProvider := modelsAndQuotaForNode(node, providerKey)
	if !hasProvider && node.IsSelf {
		models = DefaultModelsForProvider(providerKey)
	}
	dotCol := nodeDotColor(pal, "manual", &node)

	nodeKey := node.NodeID
	if node.IsSelf {
		nodeKey = "self"
	}
	isPinnedNode := scope != "smart_burn" && ((node.IsSelf && (targetNodeID == "" || targetNodeID == "self" || targetNodeID == node.NodeID)) || (!node.IsSelf && targetNodeID == node.NodeID))

	ui.Column().FillWidth().Pad(8).Gap(6).Radius(8).
		Background(pal.SurfaceCard).Border(1, pal.BorderSubtle).
		Children(func() {
			// Node header with inline rename editor
			if c.state.EditingAliasNodeID == nodeKey {
				ui.Row().FillWidth().Items(ui.Center).Gap(5).Children(func() {
					ui.TextField(&c.state.EditingAliasInput, "节点别名输入", "输入自定义备注名...").Grow(1).FontSize(11)
					if emui.SmallActionBtn(pal, "保存", true, false, false).Clicked() {
						c.saveNodeAliasAsync(nodeKey, c.state.EditingAliasInput)
					}
					if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
						c.state.EditingAliasNodeID = ""
					}
				})
			} else {
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
					ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
						emui.StatusDot(7, dotCol)
						ui.Text(displayName).FontSize(11.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary).Ellipsis()
						if !node.IsSelf && !node.IsApproved {
							ui.Row().PadX(5).PadY(1).Radius(4).Background(pal.AmberSoftBg).Children(func() {
								ui.Text("待确认").FontSize(9.5).Color(pal.AmberText)
							})
						}
						if !node.IsSelf && node.LatencyMs > 0 {
							ui.Text(fmt.Sprintf("%dms", node.LatencyMs)).FontSize(10).Mono().Color(pal.TextMuted)
						}
					})

					ui.Row().Shrink(0).Items(ui.Center).Gap(5).Children(func() {
						if pct >= 0 {
							ui.Text(formatCompactPct(pct)).FontSize(10.5).Mono().Color(pal.TextSecondary)
						}
						renameBtn := ui.Row().PadX(5).PadY(1).Radius(4).
							Hit(ui.ID(), "重命名节点 "+nodeKey).
							Tooltip("修改节点本地显示名称").
							Hover(ui.Look{}.Background(pal.SurfaceHover))
						renameBtn.Children(func() {
							ui.Text("改名").FontSize(10).Color(pal.TextMuted)
						})
						if renameBtn.Clicked() {
							c.state.EditingAliasNodeID = nodeKey
							c.state.EditingAliasInput = displayName
						}
					})
				})
			}

			if pct >= 0 {
				emui.QuotaProgressBar(pal, pct, winState, 3)
			}

			if len(models) == 0 {
				ui.Text("此节点未配置该渠道凭证").FontSize(10.5).Color(pal.TextMuted)
				return
			}

			// Clickable model rows under this machine
			ui.Column().FillWidth().Gap(3).Children(func() {
				for _, m := range models {
					modelID := m
					selected := isPinnedNode && curModel == modelID
					rowBg := gfx.Color{}
					if selected {
						rowBg = pal.SurfaceActive
					}
					row := ui.Row().FillWidth().PadX(8).PadY(5).Radius(6).Items(ui.Center).Justify(ui.Between).
						Hit(ui.ID(), "选择模型 "+nodeKey+" "+modelID).
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					if rowBg.Alpha > 0 {
						row.Background(rowBg).Border(1, pal.BorderActive)
					}
					row.Children(func() {
						ui.Text(modelID).FontSize(11).Mono().Color(pal.TextPrimary)
						if selected {
							ui.Icon(emui.IconCheck).Size(12, 12).Color(pal.EmeraldText)
						}
					})
					if row.Clicked() {
						c.selectNodeAndModel(node, modelID)
					}
				}
			})
		})
}
