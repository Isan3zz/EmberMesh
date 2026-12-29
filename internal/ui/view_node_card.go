package ui

import (
	"fmt"
	"math"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/config"
	"embermesh/internal/quota"
)

func (c *Controller) renderNodeCard(pal EmberPalette, node quota.PeerNode, selectedProvider string, effCfg config.Config, hasSplit bool) {
	var allProviders []quota.ProviderStatus
	var hostPolicy *quota.HostPolicyStatus
	badgeText := ""
	if node.Status != nil {
		allProviders = node.Status.Providers
		hostPolicy = &node.Status.HostPolicy
		badgeText = node.Status.OwnerLabel
	}
	if badgeText == "" {
		if node.IsSelf {
			badgeText = "本机"
		} else if node.IsPartner {
			badgeText = "搭子"
		}
	}

	// Filter displayed providers when focused on a single provider tab.
	providers := allProviders
	if selectedProvider != "" {
		filtered := make([]quota.ProviderStatus, 0, len(allProviders))
		for _, p := range allProviders {
			if providerMatchesScope(p, selectedProvider, effCfg.AllowCrossProtocolFallback) {
				filtered = append(filtered, p)
			}
		}
		providers = filtered
	}

	activeMode, activeTarget, _ := effCfg.EffectiveRoutingForProvider(selectedProvider)
	routingMode := string(activeMode)
	isSingleScope := selectedProvider != ""

	var isSelected bool
	if isSingleScope {
		isSelected = nodeMatchesTarget(activeTarget, node)
	} else if !hasSplit {
		isSelected = nodeMatchesTarget(effCfg.TargetNodeID, node)
	}

	canSelect := node.Online && !node.IsBlocked
	if isSingleScope && !node.IsSelf {
		canSelect = canSelect && providerAvailableOnNode(node, selectedProvider, effCfg.AllowCrossProtocolFallback)
	}

	// In "All" view with active per-provider split, avoid whole-card background clicks wiping custom splits;
	// explicit top-right "全切/全借" button handles unifying all channels onto one node.
	allowCardClick := canSelect && !isSelected && (isSingleScope || !hasSplit)

	cardBg := pal.SurfaceCard
	cardBorder := pal.BorderCard
	if isSelected {
		cardBg = pal.SurfaceActive
		cardBorder = pal.BorderActive
	}

	card := ui.Column().FillWidth().Pad(11).Gap(9).Radius(11).
		Background(cardBg).Border(1, cardBorder)
	if node.IsBlocked {
		card.Opacity(0.55)
	} else if !node.Online || (isSingleScope && !node.IsSelf && len(providers) == 0) {
		card.Opacity(0.68)
	} else if allowCardClick {
		card.Hit(ui.ID(), "选择节点 "+node.Hostname).
			Hover(ui.Look{}.Background(pal.SurfaceHover).Border(pal.BorderActive))
	}

	nowUnix := time.Now().Unix()

	card.Children(func() {
		// Header Row
		ui.Row().FillWidth().Items(ui.Start).Justify(ui.Between).Gap(8).Children(func() {
			// Left Identity + Link Telemetry
			ui.Column().Grow(1).Gap(4).Children(func() {
				ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
					devIcon := IconServer
					if node.IsSelf {
						devIcon = IconLaptop
					} else if node.IsPartner {
						devIcon = IconUsers
					}
					icCol := pal.TextMuted
					if isSelected {
						icCol = pal.TextPrimary
					}
					ui.Icon(devIcon).Size(13.5, 13.5).Color(icCol).Shrink(0)
					ui.Text(node.Hostname).FontSize(12.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
					if badgeText != "" {
						ui.Row().PadX(5).PadY(1.5).Radius(4).Background(pal.SurfaceHover).Shrink(0).Children(func() {
							ui.Text(badgeText).FontSize(10).Color(pal.TextSecondary)
						})
					}
				})

				// Link Latency & Remote Sovereign Policy Summary
				ui.Row().FillWidth().Items(ui.Center).Gap(5).Children(func() {
					if node.IsSelf {
						ui.Text("回环直连 · 0ms").FontSize(10.5).Color(pal.TextMuted)
					} else if !node.Online {
						ui.Text("离线").FontSize(10.5).Color(pal.TextMuted)
					} else if node.ConnectionMode == "p2p" {
						StatusDot(6, pal.EmeraldBar)
						ui.Text(fmt.Sprintf("P2P 直连 · %dms", node.LatencyMs)).FontSize(10.5).MonoFace(CodeMonoFace()).Color(pal.TextSecondary)
					} else {
						StatusDot(6, pal.AmberBar)
						relayTxt := "中继"
						if node.DERPRegion != "" {
							relayTxt += " " + node.DERPRegion
						}
						ui.Text(fmt.Sprintf("%s · %dms", relayTxt, node.LatencyMs)).FontSize(10.5).MonoFace(CodeMonoFace()).Color(pal.TextSecondary)
					}

					if !node.IsSelf && hostPolicy != nil {
						switch hostPolicy.LendingMode {
						case "locked":
							ui.Text("· 已锁定").FontSize(10.5).Color(pal.TextMuted)
						case "expiring_only":
							ui.Text(fmt.Sprintf("· 临期开放 (≤%dm)", hostPolicy.ExpiringOnlyMinutes)).FontSize(10.5).Color(pal.AmberText)
						default:
							ui.Text(fmt.Sprintf("· 留底 %.0f%%", hostPolicy.ReservePrimaryPct)).FontSize(10.5).Color(pal.TextMuted)
						}
					}
				})
			})

			// Right Action Buttons
			ui.Row().Shrink(0).Items(ui.Center).Gap(5).Children(func() {
				if !node.IsSelf && node.IsPartner {
					blkLabel := "屏蔽"
					if node.IsBlocked {
						blkLabel = "恢复"
					}
					if SmallActionBtn(pal, blkLabel, false, !node.IsBlocked, false).Clicked() {
						c.togglePeerBlockAsync(node)
					}
				}

				if isSelected && (!isSingleScope || activeMode != config.RoutingModeSmartBurn) {
					curTxt := "当前"
					if routingMode == "smart_burn" {
						curTxt = "临期路由"
					} else if isSingleScope && activeMode == config.RoutingModeFailover {
						curTxt = "首选"
					}
					ui.Row().Height(24).PadX(8).Items(ui.Center).Gap(5).Radius(6).
						Background(pal.SurfaceHover).Border(1, pal.BorderSubtle).
						Children(func() {
							StatusDot(6, pal.EmeraldBar)
							ui.Text(curTxt).FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
						})
				} else {
					actLabel := "切换"
					if node.IsPartner {
						actLabel = "借用"
					}
					if !isSingleScope && hasSplit {
						actLabel = "全切"
						if node.IsPartner {
							actLabel = "全借"
						}
					}
					if SmallActionBtn(pal, actLabel, false, false, !canSelect).Clicked() {
						target := node.NodeID
						if node.IsSelf {
							target = "self"
						}
						if isSingleScope {
							nextMode := targetModeForExplicitPick(activeMode)
							c.switchProviderNodeAsync(selectedProvider, string(nextMode), target, false, node)
						} else if hasSplit {
							nextMode := targetModeForExplicitPick(effCfg.RoutingMode)
							c.switchNodeAsync(string(nextMode), target, false, node, true)
						} else {
							c.switchNodeAsync(routingMode, target, false, node, false)
						}
					}
				}
			})
		})

		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

		// Providers & Quota Windows
		if len(providers) == 0 {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
				emptyMsg := "未共享可用订阅凭证"
				if isSingleScope {
					emptyMsg = "此节点未配置 " + providerTabLabel(selectedProvider) + " 凭证"
				} else if node.IsSelf {
					emptyMsg = "未配置本地凭证 · 零敏感落盘"
				} else if node.Error != "" {
					emptyMsg = "同步异常: " + node.Error
				}
				ui.Row().Grow(1).Items(ui.Center).Gap(5).Children(func() {
					ui.Icon(IconShield).Size(12, 12).Color(pal.TextMuted).Shrink(0)
					ui.Text(emptyMsg).Grow(1).FontSize(10.5).Color(pal.TextMuted).Ellipsis()
				})
				if node.IsSelf {
					cfgBtn := ui.Row().Shrink(0).PadX(5).PadY(2).Items(ui.Center).Gap(3).Radius(4).
						Hit(ui.ID(), "配置本机订阅凭证").Hover(ui.Look{}.Background(pal.SurfaceHover))
					cfgBtn.Children(func() {
						ui.Text("配置").FontSize(10.5).Color(pal.TextSecondary)
						ui.Icon(IconArrowRight).Size(11, 11).Color(pal.TextSecondary)
					})
					if cfgBtn.Clicked() {
						c.openDrawer(DrawerAccounts)
					}
				}
			})
		} else {
			ui.Column().FillWidth().Gap(7).Children(func() {
				for _, prov := range providers {
					p := prov
					c.renderProviderBox(pal, node, p, nowUnix, effCfg, !isSingleScope)
				}
			})
		}
	})

	if card.Clicked() && allowCardClick {
		target := node.NodeID
		if node.IsSelf {
			target = "self"
		}
		if isSingleScope {
			nextMode := targetModeForExplicitPick(activeMode)
			c.switchProviderNodeAsync(selectedProvider, string(nextMode), target, false, node)
		} else {
			c.switchNodeAsync(routingMode, target, false, node, false)
		}
	}
}

func (c *Controller) renderProviderBox(pal EmberPalette, node quota.PeerNode, prov quota.ProviderStatus, nowUnix int64, effCfg config.Config, showInlinePick bool) {
	nodeKey := node.NodeID
	if nodeKey == "" {
		nodeKey = node.Hostname
	}
	collapseKey := nodeKey + ":" + prov.Provider
	isCollapsed := c.state.CollapsedProviders[collapseKey]

	summary := ""
	if isCollapsed {
		if len(prov.Pools) > 0 {
			summary = poolShortSummary(prov.Pools)
		} else {
			summary = windowShortSummary(prov.Windows)
		}
	}

	canonicalProv := config.NormalizeProviderKey(prov.Provider)
	pMode, pTarget, _ := effCfg.EffectiveRoutingForProvider(canonicalProv)
	isProvActive := pMode != config.RoutingModeSmartBurn && nodeMatchesTarget(pTarget, node)
	provCanSelect := node.Online && !node.IsBlocked && (node.IsSelf || prov.AvailableForCaller)

	ui.Column().FillWidth().PadX(9).PadY(7).Gap(6).Radius(8).
		Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
		Children(func() {
			// Header row: collapsible provider title on left + availability & Plan B inline select pill on right
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
				hdr := ui.Row().Grow(1).Items(ui.Center).Gap(5).Radius(4).
					Hit(ui.ID(), "折叠或展开 "+providerDisplayName(prov)).
					Hover(ui.Look{}.Background(pal.SurfaceHover))
				hdr.Children(func() {
					chev := IconChevronDown
					if isCollapsed {
						chev = IconChevronRight
					}
					ui.Icon(chev).Size(11.5, 11.5).Color(pal.TextMuted).Shrink(0)
					ui.Text(providerDisplayName(prov)).Grow(1).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
				})
				if hdr.Clicked() {
					c.state.CollapsedProviders[collapseKey] = !isCollapsed
				}

				ui.Row().Shrink(0).Items(ui.Center).Gap(5).Children(func() {
					if !node.IsSelf {
						availTxt := "受限"
						availCol := pal.TextMuted
						if prov.AvailableForCaller {
							availTxt = "可借用"
							availCol = pal.EmeraldText
						}
						ui.Text(availTxt).FontSize(10).Color(availCol).Shrink(0)
					}

					if showInlinePick && canonicalProv != "" {
						if isProvActive {
							actTxt := "当前"
							if pMode == config.RoutingModeFailover {
								actTxt = "首选"
							}
							ui.Row().Height(19).PadX(6).Items(ui.Center).Gap(4).Radius(4.5).
								Background(pal.SurfaceHover).Border(1, pal.BorderSubtle).
								Children(func() {
									StatusDot(5, dotColorForNode(node, pal))
									ui.Text(actTxt).FontSize(9.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
								})
						} else if provCanSelect {
							pickLabel := fmt.Sprintf("选用 %s 的 %s", node.Hostname, providerTabLabel(canonicalProv))
							pickBtn := ui.Row().Height(19).PadX(6).Items(ui.Center).Radius(4.5).
								Background(pal.SurfaceCard).Border(1, pal.BorderCard).
								Hit(ui.ID(), pickLabel).
								Tooltip("单独将 " + providerTabLabel(canonicalProv) + " 路由到此节点").
								Hover(ui.Look{}.Background(pal.PrimaryBtnBg).Border(pal.PrimaryBtnBg))
							pickBtn.Children(func() {
								ui.Text("选用").FontSize(9.5).Weight(gfx.WeightMedium).Color(pal.TextSecondary).
									StateFrom(pickBtn).Hover(ui.Look{}.Color(pal.PrimaryBtnFg))
							})
							if pickBtn.Clicked() {
								target := node.NodeID
								if node.IsSelf {
									target = "self"
								}
								nextMode := targetModeForExplicitPick(pMode)
								c.switchProviderNodeAsync(canonicalProv, string(nextMode), target, false, node)
							}
						}
					}
				})
			})

			if isCollapsed && summary != "" {
				ui.Text(summary).FillWidth().PadLeft(16).FontSize(10).MonoFace(CodeMonoFace()).Color(pal.TextMuted).Ellipsis()
			}

			if !isCollapsed {
				ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
				if len(prov.Pools) > 0 {
					ui.Column().FillWidth().Gap(6).Children(func() {
						for idx, pool := range prov.Pools {
							pl := pool
							if idx > 0 {
								ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
							}
							ui.Column().FillWidth().Gap(4).Children(func() {
								ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
									ui.Text(pl.Label).FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextSecondary)
									if !node.IsSelf {
										pTxt := "受限"
										pCol := pal.TextMuted
										if pl.AvailableForCaller {
											pTxt = "可借用"
											pCol = pal.EmeraldText
										}
										ui.Text(pTxt).FontSize(10).Color(pCol)
									}
								})
								c.renderQuotaWindows(pal, pl.Windows, nowUnix)
							})
						}
					})
				} else {
					c.renderQuotaWindows(pal, prov.Windows, nowUnix)
				}
			}
		})
}

func (c *Controller) renderQuotaWindows(pal EmberPalette, windows []quota.QuotaWindow, nowUnix int64) {
	ui.Column().FillWidth().Gap(4).Children(func() {
		for _, win := range windows {
			w := win
			pct := max(0.0, min(100.0, w.RemainingPct))
			resetTxt, tone := formatResetCountdown(w, nowUnix)
			resetCol := pal.TextMuted
			resetWeight := gfx.WeightRegular
			switch tone {
			case resetToneWarn:
				resetCol = pal.AmberText
				resetWeight = gfx.WeightMedium
			case resetToneDanger:
				resetCol = pal.RoseText
			}

			ui.Row().FillWidth().Items(ui.Center).Gap(7).Children(func() {
				ui.Text(w.Label).Width(42).Shrink(0).FontSize(10.5).Color(pal.TextMuted).Ellipsis()
				QuotaProgressBar(pal, pct, string(w.State), 3.5)
				ui.Text(fmt.Sprintf("%d%%", int(math.Round(pct)))).
					Width(32).Shrink(0).TextEnd().FontSize(10.5).MonoFace(CodeMonoFace()).Color(pal.TextSecondary)
				ui.Text(resetTxt).
					Width(66).Shrink(0).TextEnd().FontSize(10).Weight(resetWeight).Color(resetCol).Ellipsis()
			})
		}
	})
}
