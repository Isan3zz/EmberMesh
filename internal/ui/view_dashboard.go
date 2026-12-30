package ui

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/quota"
)

func (c *Controller) copyGatewayURL() {
	addr := "127.0.0.1:17890"
	if c.state.Snapshot != nil && c.state.Snapshot.GatewayAddr != "" {
		addr = c.state.Snapshot.GatewayAddr
	}
	_ = vapp.SetClipboardText("http://" + addr + "/v1")
	c.state.CopiedGW = true
	c.postAfter(1600*time.Millisecond, func() {
		c.state.CopiedGW = false
		c.wake.Invalidate()
	})
}

func (c *Controller) copyLoginURL() {
	if c.state.LoginURL == "" {
		return
	}
	_ = vapp.SetClipboardText(c.state.LoginURL)
	c.state.CopiedLogin = true
	c.postAfter(1600*time.Millisecond, func() {
		c.state.CopiedLogin = false
		c.wake.Invalidate()
	})
}

func (c *Controller) refreshMeshAsync() {
	if c.state.Refreshing {
		return
	}
	c.state.Refreshing = true
	go func() {
		snap, err := c.svc.RefreshMesh()
		c.postUI(func() {
			c.state.Refreshing = false
			if err != nil {
				c.state.ErrorToast = err.Error()
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func isComplianceConfirmError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, emapp.ErrComplianceRequired) || strings.Contains(err.Error(), emapp.ErrComplianceConfirmRequired)
}

func effectiveSelectedProvider(selected string, meshProviders []string) string {
	if selected == "" {
		return ""
	}
	if slices.Contains(meshProviders, selected) {
		return selected
	}
	return ""
}

func (c *Controller) setRoutingModeAsync(mode string) {
	effCfg := effectiveRoutingConfig(c.state.Snapshot, c.state.Config)
	prov := effectiveSelectedProvider(c.state.SelectedProvider, collectMeshProviders(c.state.Snapshot, effCfg))
	target := "self"
	if prov != "" {
		_, provTarget, _ := effCfg.EffectiveRoutingForProvider(prov)
		if provTarget != "" {
			target = provTarget
		} else if c.state.Snapshot != nil && c.state.Snapshot.Self.NodeID != "" {
			target = c.state.Snapshot.Self.NodeID
		}
	} else if c.state.Snapshot != nil {
		if c.state.Snapshot.TargetNodeID != "" {
			target = c.state.Snapshot.TargetNodeID
		} else if c.state.Snapshot.Self.NodeID != "" {
			target = c.state.Snapshot.Self.NodeID
		}
	}
	go func() {
		var err error
		if prov != "" {
			err = c.svc.SetProviderRoutingPolicy(prov, mode, target, true)
		} else {
			err = c.svc.SetRoutingPolicy(mode, target, true)
		}
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ErrorToast = err.Error()
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) switchNodeAsync(mode, targetID string, confirmExternal bool, node quota.PeerNode, unify bool) {
	go func() {
		var err error
		if unify {
			err = c.svc.SetUnifiedRoutingPolicy(mode, targetID, confirmExternal)
		} else {
			err = c.svc.SetRoutingPolicy(mode, targetID, confirmExternal)
		}
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				if isComplianceConfirmError(err) {
					c.state.PendingConfirm = &PendingConfirmState{
						ClearOverride: unify,
						Mode:          mode,
						Node:          node,
					}
				} else {
					c.state.ErrorToast = err.Error()
				}
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) switchProviderNodeAsync(provider, mode, targetID string, confirmExternal bool, node quota.PeerNode) {
	go func() {
		err := c.svc.SetProviderRoutingPolicy(provider, mode, targetID, confirmExternal)
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				if isComplianceConfirmError(err) {
					c.state.PendingConfirm = &PendingConfirmState{
						Provider: provider,
						Mode:     mode,
						Node:     node,
					}
				} else {
					c.state.ErrorToast = err.Error()
				}
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) clearProviderRouteAsync(provider string) {
	go func() {
		err := c.svc.ClearProviderRoutingPolicy(provider)
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ErrorToast = err.Error()
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) togglePeerBlockAsync(node quota.PeerNode) {
	go func() {
		err := c.svc.SetPeerBlocked(node.NodeID, !node.IsBlocked)
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ErrorToast = err.Error()
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) patchHostPolicyAsync(patch emapp.HostPolicyPatch) {
	go func() {
		err := c.svc.PatchHostPolicy(patch)
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ErrorToast = err.Error()
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) stopPolicyTunerTimer() {
	if c.policyTimerStop != nil {
		c.policyTimerStop()
		c.policyTimerStop = nil
	}
}

func (c *Controller) killBorrowedAsync() {
	go func() {
		_, err := c.svc.KillBorrowedStreams()
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ErrorToast = err.Error()
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) startTailscaleLoginAsync() {
	go func() {
		url, err := c.svc.StartTailscaleLogin(true)
		c.postUI(func() {
			if err != nil {
				c.state.ErrorToast = err.Error()
				if c.state.Drawer == DrawerNetwork || c.isEmbedded() {
					c.state.NetMsg = err.Error()
					c.state.NetMsgOK = false
				}
			} else if url != "" {
				c.state.LoginURL = url
				if c.state.Drawer == DrawerNetwork || c.isEmbedded() {
					c.state.NetMsg = "已打开浏览器登录，完成后将自动在线"
					c.state.NetMsgOK = true
				}
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) openDrawer(kind DrawerKind) {
	c.stopAccountsOAuthPoll()
	c.state.Drawer = kind
	switch kind {
	case DrawerAccounts:
		c.state.AccountsMsg = ""
		c.loadAccountsDataAsync()
	case DrawerAgents:
		c.state.AgentStatusMsg = ""
		c.loadAgentSnippetsAsync()
	case DrawerNetwork:
		c.state.NetMsg = ""
		c.state.syncNetworkFormFromConfig(c.svc.GetConfig())
	}
}

func (c *Controller) renderDashboardView(pal EmberPalette) {
	snap := c.state.Snapshot
	cfg := c.state.Config

	ui.Column().Fill().Children(func() {
		c.renderTopBar(pal, snap, cfg)
		c.renderHeroTelemetry(pal, snap, cfg)
		c.renderOnboardingAndAlerts(pal, snap)
		c.renderRoutingAndNodes(pal, snap, cfg)
		c.renderLendingFooter(pal, snap, cfg)
	})
}

func (c *Controller) renderTopBar(pal EmberPalette, snap *emapp.MeshSnapshot, cfg config.Config) {
	gwRunning := snap != nil && snap.GatewayRunning
	gwAddr := "127.0.0.1:17890"
	if snap != nil && snap.GatewayAddr != "" {
		gwAddr = snap.GatewayAddr
	}
	gwText := gwAddr
	if c.state.CopiedGW {
		gwText = "已复制 /v1"
	}
	windowPinned := true
	if snap != nil {
		windowPinned = snap.WindowPinned
	}

	ui.Row().FillWidth().Height(40).PadX(8).Items(ui.Center).Justify(ui.Between).Gap(4).
		Background(pal.BgHeader).MovesWindow().
		Children(func() {
			// Gateway copy button
			gwBtn := ui.Row().Shrink(1).PadX(5).PadY(4).Items(ui.Center).Gap(5).Radius(6).
				Hit(ui.ID(), "复制本地网关地址").
				Tooltip("点击复制本地网关地址 (/v1)").
				Hover(ui.Look{}.Background(pal.SurfaceHover))
			gwBtn.Children(func() {
				ui.Icon(pal.BrandIcon).Size(15, 15).Shrink(0)
				dotCol := pal.AmberBar
				if gwRunning {
					dotCol = pal.EmeraldBar
				}
				StatusDot(6, dotCol)
				ui.Text(gwText).FontSize(10.5).MonoFace(CodeMonoFace()).Color(pal.TextSecondary).
					StateFrom(gwBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
			})
			if gwBtn.Clicked() {
				c.copyGatewayURL()
			}

			// Right quick action cluster
			ui.Row().Shrink(0).Items(ui.Center).Gap(1.5).Children(func() {
				agentBtn := ui.Row().Height(23).PadX(6).Items(ui.Center).Gap(3.5).Radius(5.5).
					Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
					Hit(ui.ID(), "一键接入 Agent").
					Tooltip("一键接入 Codex / Claude / Gemini").
					Hover(ui.Look{}.Background(pal.SurfaceHover))
				agentBtn.Children(func() {
					ui.Icon(IconTerminal).Size(11.5, 11.5).Color(pal.TextSecondary)
					ui.Text("接入").FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextSecondary).
						StateFrom(agentBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
				})
				if agentBtn.Clicked() {
					c.openDrawer(DrawerAgents)
				}

				ui.Row().Width(1).Height(13).MarginX(1.5).Background(pal.BorderSubtle)

				if c.shellHooks.OpenStudio != nil {
					if ToolbarIconBtn(pal, IconTerminal, 13, "切换至 Studio 工作台", false, false).Clicked() {
						c.hidePanel(false)
						c.shellHooks.OpenStudio()
					}
				}

				if ToolbarIconBtn(pal, IconKey, 13, "订阅凭证管理", false, false).Clicked() {
					c.openDrawer(DrawerAccounts)
				}

				awakeTip := "开启防系统休眠"
				if cfg.KeepAwake {
					awakeTip = "防休眠已开启（点击关闭）"
				}
				if ToolbarIconBtn(pal, IconCoffee, 13, awakeTip, false, cfg.KeepAwake).Clicked() {
					next := !cfg.KeepAwake
					c.patchHostPolicyAsync(emapp.HostPolicyPatch{KeepAwake: &next})
				}

				if ToolbarIconBtn(pal, ThemeIcon(cfg.ThemeMode), 13, ThemeTooltip(cfg.ThemeMode), false, false).Clicked() {
					c.cycleThemeAsync()
				}

				if ToolbarIconBtn(pal, IconSliders, 13, "远程设备连接", false, false).Clicked() {
					c.openDrawer(DrawerNetwork)
				}

				if ToolbarIconBtn(pal, IconPip, 13, "迷你悬浮条模式", false, false).Clicked() {
					c.svc.SetMiniMode(true)
				}

				pinTip := "窗口置顶"
				if windowPinned {
					pinTip = "窗口已置顶（点击取消）"
				}
				if ToolbarIconBtn(pal, IconPin, 12.5, pinTip, windowPinned, false).Clicked() {
					c.svc.SetWindowPinned(!windowPinned)
				}

				if ToolbarIconBtn(pal, IconMinus, 13.5, "收起到系统托盘", false, false).Clicked() {
					c.svc.HideToTray()
				}
			})
		})
	ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
}

func (c *Controller) renderHeroTelemetry(pal EmberPalette, snap *emapp.MeshSnapshot, cfg config.Config) {
	attr := resolveRouteAttribution(snap, pal)
	effCfg := effectiveRoutingConfig(snap, cfg)
	meshProviders := collectMeshProviders(snap, effCfg)
	hasSplit := len(effCfg.ProviderRoutes) > 0 && len(meshProviders) > 0

	var selfCnt, remoteCnt int64
	var records []quota.OutboundRecord
	if snap != nil {
		selfCnt = snap.Outbound.SessionSelfCount
		remoteCnt = snap.Outbound.SessionRemoteCount
		records = snap.Outbound.RecentRecords
	}

	eyebrow := "当前路由"
	if attr.InFlight {
		eyebrow = "正在消耗"
	}

	mainTitle := "本机"
	if attr.IsSelf {
		if attr.HasCreds {
			mainTitle = "本机自有额度"
		}
	} else if attr.IsPartner {
		mainTitle = "搭子 · " + attr.NodeName
	} else {
		mainTitle = "远端 · " + attr.NodeName
	}

	padTop := float32(11)
	padBot := float32(10)
	gap := float32(6)
	if !attr.InFlight && hasSplit {
		padTop = 9
		padBot = 8
		gap = 5
	}
	ui.Column().FillWidth().PadX(14).PadTop(padTop).PadBottom(padBot).Gap(gap).Children(func() {
		// Row 1: Eyebrow + Session attribution counters + Log toggle
		ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
			ui.Text(eyebrow).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextMuted)

			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				ui.Text(fmt.Sprintf("本机 %d · 远端 %d", selfCnt, remoteCnt)).
					FontSize(11).MonoFace(CodeMonoFace()).Color(pal.TextMuted)
				ui.Text("·").FontSize(11).Color(pal.BorderActive)

				logToggle := ui.Row().PadX(4).PadY(1).Items(ui.Center).Gap(3).Radius(4).
					Hit(ui.ID(), "展开请求流水").Hover(ui.Look{}.Background(pal.SurfaceHover))
				logToggle.Children(func() {
					ui.Text(fmt.Sprintf("流水 %d", len(records))).FontSize(11).Color(pal.TextSecondary)
					chev := IconChevronRight
					if c.state.ShowRecentLog {
						chev = IconChevronDown
					}
					ui.Icon(chev).Size(11, 11).Color(pal.TextMuted)
				})
				if logToggle.Clicked() {
					c.state.ShowRecentLog = !c.state.ShowRecentLog
				}
			})
		})

		// Row 2: Active attribution source headline (or split-routing summary when idle) + In-flight pill or Setup shortcut
		if !attr.InFlight && hasSplit {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(7).Children(func() {
					StatusDot(8, pal.SkyDot)
					ui.Text("多渠道独立路由").FontSize(13.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary).Ellipsis()
				})
				ui.Text(fmt.Sprintf("%d 渠道分流", len(effCfg.ProviderRoutes))).FontSize(10.5).Color(pal.TextMuted).Shrink(0)
			})

			// Compact per-provider destination chips (clicking jumps to that provider scope)
			selectedProv := effectiveSelectedProvider(c.state.SelectedProvider, meshProviders)
			ui.Flow().FillWidth().Gap(5).Children(func() {
				for _, prov := range meshProviders {
					s := resolveProviderRouteSummary(prov, snap, effCfg, pal)
					isActiveChip := selectedProv == s.Provider
					chipBg := pal.SurfaceSubtle
					chipBorder := pal.BorderSubtle
					if isActiveChip {
						chipBg = pal.SurfaceHover
						chipBorder = pal.BorderActive
					}
					chip := ui.Row().PadX(6).PadY(2.5).Items(ui.Center).Gap(4).Radius(5).
						Background(chipBg).Border(1, chipBorder).
						Hit(ui.ID(), "查看分流 "+s.Label).
						Tooltip(fmt.Sprintf("%s：%s · %s（点击切换至该渠道视图）", s.Label, routingModeLabel(s.Mode), s.NodeName)).
						Hover(ui.Look{}.Background(pal.SurfaceHover).Border(pal.BorderActive))
					chip.Children(func() {
						StatusDot(5, s.DotColor)
						ui.Text(s.Label + " · " + s.NodeName).FontSize(10).Color(pal.TextSecondary)
					})
					if chip.Clicked() {
						if c.state.SelectedProvider == s.Provider {
							c.state.SelectedProvider = ""
						} else {
							c.state.SelectedProvider = s.Provider
						}
					}
				}
			})
		} else {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(7).Children(func() {
					StatusDot(8, attr.DotColor)
					ui.Text(mainTitle).FontSize(14).Weight(gfx.WeightSemibold).Color(pal.TextPrimary).Ellipsis()
					if attr.IsSelf && !attr.HasCreds {
						ui.Text("未配置凭证").FontSize(11).Color(pal.AmberText).Shrink(0)
					}
				})

				if attr.InFlight {
					inFlightTxt := "推理中"
					if attr.ActiveProvider != "" {
						inFlightTxt += " · " + attr.ActiveProvider
					}
					ui.Row().Shrink(0).PadX(8).PadY(3).Items(ui.Center).Gap(4).Radius(gfx.RadiusFull).
						Background(pal.SurfaceHover).Border(1, pal.BorderActive).
						Children(func() {
							ui.Icon(IconBolt).Size(11, 11).Color(pal.AmberText)
							ui.Text(inFlightTxt).FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
						})
				} else if attr.IsSelf && !attr.HasCreds {
					cfgShortcut := ui.Row().Shrink(0).PadX(6).PadY(3).Items(ui.Center).Gap(3).Radius(5).
						Hit(ui.ID(), "去配置订阅凭证").Hover(ui.Look{}.Background(pal.SurfaceHover))
					cfgShortcut.Children(func() {
						ui.Text("去配置").FontSize(11).Color(pal.TextSecondary)
						ui.Icon(IconArrowRight).Size(11, 11).Color(pal.TextSecondary)
					})
					if cfgShortcut.Clicked() {
						c.openDrawer(DrawerAccounts)
					}
				}
			})
		}

		// Expandable Recent Request Attribution History
		if c.state.ShowRecentLog {
			ui.Row().FillWidth().Height(1).MarginTop(3).Background(pal.BorderSubtle)
			ui.Scroll().FillWidth().MaxHeight(104).Children(func() {
				ui.Column().FillWidth().Gap(4).PadTop(4).Children(func() {
					if len(records) == 0 {
						ui.Text("暂无请求记录。发起 Agent 对话后将在此显示每轮额度归属。").
							FontSize(10.5).Color(pal.TextMuted)
						return
					}
					for _, rec := range records {
						r := rec
						nodeTag := r.NodeName
						if r.IsSelf {
							nodeTag = "本机"
						}
						modelLbl := r.Model
						if modelLbl == "" {
							modelLbl = r.Provider
						}
						ui.Row().FillWidth().PadX(7).PadY(4).Items(ui.Center).Justify(ui.Between).Gap(6).Radius(5).
							Background(pal.SurfaceSubtle).
							Children(func() {
								ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
									ui.Text(formatShortTime(r.TimestampUnix)).FontSize(10).MonoFace(CodeMonoFace()).Color(pal.TextMuted).Shrink(0)
									ui.Row().PadX(5).PadY(1).Radius(4).Background(pal.SurfaceHover).Shrink(0).Children(func() {
										ui.Text(nodeTag).FontSize(10).Color(pal.TextSecondary)
									})
									ui.Text(modelLbl).Grow(1).FontSize(10.5).Color(pal.TextSecondary).Ellipsis()
								})
								ui.Row().Shrink(0).Items(ui.Center).Gap(4).Children(func() {
									if r.WasFailover {
										ui.Text("转移").FontSize(10).Color(pal.AmberText)
									}
									ui.Text(formatDurationMs(r.DurationMs)).FontSize(10).MonoFace(CodeMonoFace()).Color(pal.TextMuted)
								})
							})
					}
				})
			})
		}
	})
	ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
}

func (c *Controller) approvePendingNodesAsync(nodeIDs []string) {
	ids := append([]string(nil), nodeIDs...)
	go func() {
		err := c.svc.ApproveExternalNodes(ids)
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.ErrorToast = err.Error()
			} else if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) renderOnboardingAndAlerts(pal EmberPalette, snap *emapp.MeshSnapshot) {
	needMeshStrip := snap != nil && snap.MeshState != "Running"
	hasPendingComp := snap != nil && len(snap.PendingComplianceNodeIDs) > 0
	hasFailover := c.state.FailoverToast != nil
	hasErr := c.state.ErrorToast != ""
	if !needMeshStrip && !hasPendingComp && !hasFailover && !hasErr {
		return
	}

	ui.Column().FillWidth().PadX(14).PadTop(8).Gap(6).Children(func() {
		if hasPendingComp {
			pendingIDs := snap.PendingComplianceNodeIDs
			ui.Row().FillWidth().PadX(10).PadY(8).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(10).
				Background(pal.AmberSoftBg).Border(1, pal.AmberBorder).
				Children(func() {
					ui.Column().Grow(1).Gap(1).Children(func() {
						ui.Text(fmt.Sprintf("%d 台远端节点待合规确认", len(pendingIDs))).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.AmberText)
						ui.Text("确认前不会参与临期优先或自动转移候选").FontSize(10).Color(pal.TextSecondary)
					})
					if SmallActionBtn(pal, "全部确认", true, false, false).Clicked() {
						c.approvePendingNodesAsync(pendingIDs)
					}
				})
		}
		if needMeshStrip {
			title := "组网 · " + snap.MeshState
			if snap.MeshState == "NeedsLogin" {
				title = "连接 Tailscale 组网"
			}
			ui.Row().FillWidth().PadX(10).PadY(8).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(10).
				Background(pal.SurfaceCard).Border(1, pal.BorderCard).
				Children(func() {
					ui.Row().Grow(1).Items(ui.Center).Gap(8).Children(func() {
						ui.Row().Size(26, 26).Shrink(0).Center().Radius(7).
							Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
							Children(func() {
								ui.Icon(IconNetwork).Size(13.5, 13.5).Color(pal.TextSecondary)
							})
						ui.Column().Grow(1).Gap(1).Children(func() {
							ui.Text(title).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
							ui.Text("免管理员权限 · 用户态 WireGuard 直连").FontSize(10).Color(pal.TextMuted).Ellipsis()
						})
					})
					ui.Row().Shrink(0).Items(ui.Center).Gap(5).Children(func() {
						if c.state.LoginURL != "" {
							cpIcon := IconCopy
							if c.state.CopiedLogin {
								cpIcon = IconCheck
							}
							if ToolbarIconBtn(pal, cpIcon, 12, "复制组网授权链接", false, false).Clicked() {
								c.copyLoginURL()
							}
						}
						if SmallActionBtn(pal, "登录", true, false, false).Clicked() {
							c.startTailscaleLoginAsync()
						}
					})
				})
		}

		if fo := c.state.FailoverToast; fo != nil {
			msg := fmt.Sprintf("%s %s，已切换至 %s", fo.FromNode, formatRejectReason(fo.Reason), fo.ToNode)
			FeedbackBanner(pal, true, msg, func() {
				c.state.FailoverToast = nil
			})
		}

		if c.state.ErrorToast != "" {
			FeedbackBanner(pal, false, c.state.ErrorToast, func() {
				c.state.ErrorToast = ""
			})
		}
	})
}

func (c *Controller) renderRoutingAndNodes(pal EmberPalette, snap *emapp.MeshSnapshot, cfg config.Config) {
	effCfg := effectiveRoutingConfig(snap, cfg)
	meshProviders := collectMeshProviders(snap, effCfg)
	selectedProv := effectiveSelectedProvider(c.state.SelectedProvider, meshProviders)
	hasSplit := len(effCfg.ProviderRoutes) > 0
	activeMode, _, selectedHasOverride := effCfg.EffectiveRoutingForProvider(selectedProv)
	routingMode := string(activeMode)

	var peers []quota.PeerNode
	if snap != nil {
		peers = snap.Peers
	}

	onlinePeers := 0
	partnerCount := 0
	for _, p := range peers {
		if p.Online {
			onlinePeers++
		}
		if p.IsPartner {
			partnerCount++
		}
	}

	// Provider Scope Strip (Plan A) + Routing strategy segmented bar
	ui.Column().FillWidth().PadX(14).PadTop(8).Gap(6).Children(func() {
		if len(meshProviders) > 0 {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(4).Children(func() {
				ui.Flow().Grow(1).Items(ui.Center).Gap(4).Children(func() {
					// "All" scope pill
					allActive := selectedProv == ""
					allBg := pal.SurfaceSubtle
					allBorder := pal.BorderSubtle
					allFg := pal.TextMuted
					allWeight := gfx.WeightRegular
					if allActive {
						allBg = pal.SegActiveBg
						allBorder = pal.BorderActive
						allFg = pal.TextPrimary
						allWeight = gfx.WeightMedium
					}
					allPill := ui.Row().Height(22).PadX(7).Items(ui.Center).Radius(6).
						Background(allBg).Border(1, allBorder).
						Hit(ui.ID(), "筛选渠道 全部").
						Tooltip("查看全部渠道与全局路由")
					if !allActive {
						allPill.Hover(ui.Look{}.Background(pal.SurfaceHover))
					}
					allPill.Children(func() {
						t := ui.Text("全部").FontSize(10.5).Weight(allWeight).Color(allFg)
						if !allActive {
							t.StateFrom(allPill).Hover(ui.Look{}.Color(pal.TextPrimary))
						}
					})
					if allPill.Clicked() && !allActive {
						c.state.SelectedProvider = ""
					}

					// Per-provider scope pills
					for _, prov := range meshProviders {
						s := resolveProviderRouteSummary(prov, snap, effCfg, pal)
						isActive := selectedProv == s.Provider
						pBg := pal.SurfaceSubtle
						pBorder := pal.BorderSubtle
						pFg := pal.TextSecondary
						pWeight := gfx.WeightRegular
						if isActive {
							pBg = pal.SegActiveBg
							pBorder = pal.BorderActive
							pFg = pal.TextPrimary
							pWeight = gfx.WeightMedium
						}
						tip := fmt.Sprintf("%s：%s · %s", s.Label, routingModeLabel(s.Mode), s.NodeName)
						if !s.HasOverride {
							tip += "（跟随全局）"
						}
						pill := ui.Row().Height(22).PadX(7).Items(ui.Center).Gap(4).Radius(6).
							Background(pBg).Border(1, pBorder).
							Hit(ui.ID(), "筛选渠道 "+s.Label).
							Tooltip(tip)
						if !isActive {
							pill.Hover(ui.Look{}.Background(pal.SurfaceHover))
						}
						pill.Children(func() {
							StatusDot(5, s.DotColor)
							t := ui.Text(s.Label).FontSize(10.5).Weight(pWeight).Color(pFg)
							if !isActive {
								t.StateFrom(pill).Hover(ui.Look{}.Color(pal.TextPrimary))
							}
						})
						if pill.Clicked() && !isActive {
							c.state.SelectedProvider = s.Provider
						}
					}
				})

				// Reset override link on right side when relevant
				if selectedProv == "" && hasSplit {
					resetBtn := ui.Row().Shrink(0).PadX(5).PadY(2).Items(ui.Center).Radius(4).
						Hit(ui.ID(), "恢复统一").
						Tooltip("清除各渠道独立设置，全部恢复跟随全局路由").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					resetBtn.Children(func() {
						ui.Text("恢复统一").FontSize(10).Color(pal.TextMuted).
							StateFrom(resetBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
					})
					if resetBtn.Clicked() {
						c.clearProviderRouteAsync("")
					}
				} else if selectedProv != "" && selectedHasOverride {
					followBtn := ui.Row().Shrink(0).PadX(5).PadY(2).Items(ui.Center).Radius(4).
						Hit(ui.ID(), "跟随全局").
						Tooltip("清除该渠道独立路由，恢复跟随全局默认").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					followBtn.Children(func() {
						ui.Text("跟随全局").FontSize(10).Color(pal.TextMuted).
							StateFrom(followBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
					})
					if followBtn.Clicked() {
						c.clearProviderRouteAsync(selectedProv)
					}
				}
			})
		}

		if nextMode, ok := SegmentedBar(pal, routingMode, []SegmentOption[string]{
			{ID: "manual", Label: "手动指定"},
			{ID: "failover", Label: "自动转移"},
			{ID: "smart_burn", Label: "临期优先"},
		}); ok {
			c.setRoutingModeAsync(nextMode)
		}

		// Compute nodes section header
		headerTxt := fmt.Sprintf("算力节点 · %d 在线", onlinePeers+1)
		if selectedProv != "" {
			headerTxt = fmt.Sprintf("%s 算力节点 · %d 在线", providerTabLabel(selectedProv), onlinePeers+1)
		} else if partnerCount > 0 {
			headerTxt += fmt.Sprintf(" (%d 搭子)", partnerCount)
		}
		ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
			ui.Text(headerTxt).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextMuted)

			refBtn := ui.Row().PadX(5).PadY(2).Items(ui.Center).Gap(4).Radius(5).
				Hit(ui.ID(), "刷新节点与额度").
				Tooltip("探测链路延迟并刷新额度").
				Hover(ui.Look{}.Background(pal.SurfaceHover))
			if c.state.Refreshing {
				refBtn.Opacity(0.5)
			}
			refBtn.Children(func() {
				ui.Icon(IconRefresh).Size(11.5, 11.5).Color(pal.TextMuted)
				lbl := "刷新"
				if c.state.Refreshing {
					lbl = "刷新中"
				}
				ui.Text(lbl).FontSize(11).Color(pal.TextMuted).
					StateFrom(refBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
			})
			if refBtn.Clicked() && !c.state.Refreshing {
				c.refreshMeshAsync()
			}
		})
	})

	// Scrollable Node Cards list
	ui.Scroll().Grow(1).FillWidth().Children(func() {
		ui.Column().FillWidth().PadX(14).PadTop(4).PadBottom(10).Gap(8).Children(func() {
			orderedNodes := make([]quota.PeerNode, 0, len(peers)+1)
			orderedNodes = append(orderedNodes, peers...)
			if snap != nil {
				orderedNodes = append(orderedNodes, snap.Self)
			}
			// When filtering by a single provider, surface nodes that actually hold that provider first.
			if selectedProv != "" {
				var withProv, withoutProv []quota.PeerNode
				for _, n := range orderedNodes {
					if nodeHasProvider(n, selectedProv, effCfg.AllowCrossProtocolFallback) {
						withProv = append(withProv, n)
					} else {
						withoutProv = append(withoutProv, n)
					}
				}
				orderedNodes = orderedNodes[:0]
				orderedNodes = append(orderedNodes, withProv...)
				orderedNodes = append(orderedNodes, withoutProv...)
			}
			for _, node := range orderedNodes {
				n := node
				c.renderNodeCard(pal, n, selectedProv, effCfg, hasSplit)
			}

			// Home entry card for Zero-Secret Remote Device Connection
			connectCard := ui.Row().FillWidth().PadX(11).PadY(9).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(10).
				Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
				Hit(ui.ID(), "首页连接远程设备").
				Hover(ui.Look{}.Background(pal.SurfaceHover).Border(pal.BorderCard))
			connectCard.Children(func() {
				ui.Column().Grow(1).Gap(2).Children(func() {
					ui.Text("+ 连接其他电脑 / 共享给好友").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
					ui.Text("免填任何密钥口令 · 登录或 Share 即互通").FontSize(10).Color(pal.TextMuted)
				})
				ui.Text("→").FontSize(11.5).Color(pal.TextMuted).
					StateFrom(connectCard).Hover(ui.Look{}.Color(pal.TextPrimary))
			})
			if connectCard.Clicked() {
				c.openDrawer(DrawerNetwork)
			}
		})
	})
}

func (c *Controller) renderLendingFooter(pal EmberPalette, snap *emapp.MeshSnapshot, cfg config.Config) {
	lendingMode := string(cfg.LendingMode)
	reservePct := int(cfg.ReservePrimaryPct)
	maxStreams := cfg.MaxConcurrentStreams
	if maxStreams <= 0 {
		maxStreams = 2
	}

	var activeStreams []quota.ActiveStreamInfo
	var todayServed, totalSaved int64
	if snap != nil {
		activeStreams = snap.ActiveStreams
		todayServed = snap.Stats.TodayServedCount
		totalSaved = snap.Stats.TotalFailoverSavedCount
	}

	ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
	ui.Column().FillWidth().PadX(14).PadY(10).Gap(7).Background(pal.BgFooter).Children(func() {
		// Header row: Lending title + tuner toggle
		ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
			ui.Text("出借策略").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextSecondary)

			tunerBtn := ui.Row().PadX(4).PadY(2).Items(ui.Center).Gap(3).Radius(4).
				Hit(ui.ID(), "展开出借参数微调").Hover(ui.Look{}.Background(pal.SurfaceHover))
			tunerBtn.Children(func() {
				ui.Text(fmt.Sprintf("留底 %d%% · 并发 %d", reservePct, maxStreams)).
					FontSize(11).MonoFace(CodeMonoFace()).Color(pal.TextMuted).
					StateFrom(tunerBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
				chev := IconChevronRight
				if c.state.ShowPolicyTuner {
					chev = IconChevronDown
				}
				ui.Icon(chev).Size(11.5, 11.5).Color(pal.TextMuted)
			})
			if tunerBtn.Clicked() {
				c.state.ShowPolicyTuner = !c.state.ShowPolicyTuner
				if c.state.ShowPolicyTuner {
					c.state.syncPolicyInputsFromConfig(cfg)
				} else {
					c.flushPolicyTunerOnCollapse()
				}
			}
		})

		// 3-way Sovereign Lending Mode Selector
		if nextLend, ok := SegmentedBar(pal, lendingMode, []SegmentOption[string]{
			{ID: "locked", Label: "锁定"},
			{ID: "shared_with_reserve", Label: fmt.Sprintf("常规 · 留%d%%", reservePct), HasDot: true, DotColor: pal.EmeraldBar},
			{ID: "expiring_only", Label: "仅临期", HasDot: true, DotColor: pal.AmberBar},
		}); ok {
			mode := nextLend
			c.patchHostPolicyAsync(emapp.HostPolicyPatch{LendingMode: &mode})
		}

		// Optional inline Policy Tuner (3 numeric fields + debounced validation & commit)
		if c.state.ShowPolicyTuner {
			prevRes := c.state.ReservePrimaryInput
			prevExp := c.state.ExpiringMinInput
			prevMax := c.state.MaxStreamsInput

			ui.Row().FillWidth().Pad(8).Gap(6).Radius(9).
				Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
				Children(func() {
					ui.Column().Grow(1).Basis(0).Gap(3).Children(func() {
						ui.Text("5h 保留%").FontSize(10).Color(pal.TextMuted)
						ui.TextField(&c.state.ReservePrimaryInput, "5h 保留%", "15").MonoFace(CodeMonoFace()).FontSize(11)
					})
					ui.Column().Grow(1).Basis(0).Gap(3).Children(func() {
						ui.Text("临期(分钟)").FontSize(10).Color(pal.TextMuted)
						ui.TextField(&c.state.ExpiringMinInput, "临期分钟", "60").MonoFace(CodeMonoFace()).FontSize(11)
					})
					ui.Column().Grow(1).Basis(0).Gap(3).Children(func() {
						ui.Text("并发上限").FontSize(10).Color(pal.TextMuted)
						ui.TextField(&c.state.MaxStreamsInput, "并发上限", "2").MonoFace(CodeMonoFace()).FontSize(11)
					})
				})

			resChanged := c.state.ReservePrimaryInput != prevRes
			expChanged := c.state.ExpiringMinInput != prevExp
			maxChanged := c.state.MaxStreamsInput != prevMax
			if resChanged || expChanged || maxChanged {
				if resChanged {
					c.state.PolicyDirtyReserve = true
				}
				if expChanged {
					c.state.PolicyDirtyExpiring = true
				}
				if maxChanged {
					c.state.PolicyDirtyMax = true
				}
				c.schedulePolicyTunerCommit()
			}

			if c.state.PolicyTunerError != "" {
				ui.Row().FillWidth().PadX(4).Children(func() {
					ui.Text(c.state.PolicyTunerError).FontSize(10).Color(pal.RoseText)
				})
			}
		}

		// Bottom Active Borrowing Kill-Switch Bar vs Quiet Contribution Telemetry
		if len(activeStreams) > 0 {
			ui.Row().FillWidth().PadX(9).PadY(6).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(8).
				Background(pal.SurfaceCard).Border(1, pal.BorderActive).
				Children(func() {
					ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
						StatusDot(6, pal.EmeraldBar)
						ui.Text(fmt.Sprintf("%s 借用中 ×%d", activeStreams[0].CallerName, len(activeStreams))).
							Grow(1).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
					})
					if SmallActionBtn(pal, "断开", false, true, false).Clicked() {
						c.killBorrowedAsync()
					}
				})
		} else {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
				ui.Text("空闲").FontSize(10.5).Color(pal.TextMuted)
				ui.Text(fmt.Sprintf("今日代跑 %d · 限流接管 %d", todayServed, totalSaved)).
					FontSize(10.5).MonoFace(CodeMonoFace()).Color(pal.TextMuted)
			})
		}
	})
}

func (c *Controller) validatePolicyTunerInputs() (emapp.HostPolicyPatch, bool, string) {
	resPct, err1 := strconv.ParseFloat(strings.TrimSpace(c.state.ReservePrimaryInput), 64)
	if err1 != nil || math.IsNaN(resPct) || math.IsInf(resPct, 0) || resPct < config.MinReservePct || resPct > config.MaxReservePct {
		return emapp.HostPolicyPatch{}, false, fmt.Sprintf("5h 保留比例需为 %s–%s", formatFloatTrim(config.MinReservePct), formatFloatTrim(config.MaxReservePct))
	}
	expMin, err2 := strconv.Atoi(strings.TrimSpace(c.state.ExpiringMinInput))
	if err2 != nil || expMin < config.MinExpiringOnlyMinutes || expMin > config.MaxExpiringOnlyMinutes {
		return emapp.HostPolicyPatch{}, false, fmt.Sprintf("临期阈值需为 %d–%d 分钟", config.MinExpiringOnlyMinutes, config.MaxExpiringOnlyMinutes)
	}
	maxStr, err3 := strconv.Atoi(strings.TrimSpace(c.state.MaxStreamsInput))
	if err3 != nil || maxStr < config.MinConcurrentStreams || maxStr > config.MaxConcurrentStreamsLimit {
		return emapp.HostPolicyPatch{}, false, fmt.Sprintf("并发上限需为 %d–%d", config.MinConcurrentStreams, config.MaxConcurrentStreamsLimit)
	}

	var patch emapp.HostPolicyPatch
	hasDirty := false
	if c.state.PolicyDirtyReserve {
		v := resPct
		patch.ReservePrimaryPct = &v
		hasDirty = true
	}
	if c.state.PolicyDirtyExpiring {
		v := expMin
		patch.ExpiringOnlyMinutes = &v
		hasDirty = true
	}
	if c.state.PolicyDirtyMax {
		v := maxStr
		patch.MaxConcurrentStreams = &v
		hasDirty = true
	}
	return patch, hasDirty, ""
}

func (c *Controller) schedulePolicyTunerCommit() {
	c.stopPolicyTunerTimer()
	_, hasDirty, errMsg := c.validatePolicyTunerInputs()
	c.state.PolicyTunerError = errMsg
	if errMsg != "" || !hasDirty {
		return
	}
	c.policyTimerStop = c.postAfter(300*time.Millisecond, func() {
		c.policyTimerStop = nil
		patch, dirty, msg := c.validatePolicyTunerInputs()
		c.state.PolicyTunerError = msg
		if msg == "" && dirty {
			c.state.PolicyDirtyReserve = false
			c.state.PolicyDirtyExpiring = false
			c.state.PolicyDirtyMax = false
			c.patchHostPolicyAsync(patch)
		}
		c.wake.Invalidate()
	})
}

func (c *Controller) flushPolicyTunerOnCollapse() {
	c.stopPolicyTunerTimer()
	patch, dirty, errMsg := c.validatePolicyTunerInputs()
	c.state.PolicyDirtyReserve = false
	c.state.PolicyDirtyExpiring = false
	c.state.PolicyDirtyMax = false
	c.state.PolicyTunerError = ""
	if errMsg == "" && dirty {
		c.patchHostPolicyAsync(patch)
	} else {
		c.state.syncPolicyInputsFromConfig(c.state.Config)
	}
}
