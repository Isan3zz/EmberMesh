package ui

import (
	"fmt"
	"strings"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/quota"
)

const tailscaleMachinesAdminURL = "https://login.tailscale.com/admin/machines"

func (h *SettingsHost) openExternalURL(rawURL string) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return
	}
	fn := h.openURL
	if fn == nil {
		fn = vapp.OpenURL
	}
	_ = fn(u)
}

func (h *SettingsHost) copyHostBadge(host string) {
	hHost := strings.TrimSpace(host)
	if hHost == "" {
		return
	}
	_ = vapp.SetClipboardText(hHost)
	h.state.NetCopiedHost = true
	h.state.NetMsg = "已复制本机节点名 " + hHost
	h.state.NetMsgOK = true
	h.postAfter(1600*time.Millisecond, func() {
		h.state.NetCopiedHost = false
		h.invalidate()
	})
}

func (h *SettingsHost) copyOrFetchLoginURLAsync() {
	if u := strings.TrimSpace(h.state.LoginURL); u != "" {
		_ = vapp.SetClipboardText(u)
		h.state.NetCopiedLogin = true
		h.state.NetMsg = "已复制登录链接"
		h.state.NetMsgOK = true
		h.postAfter(1600*time.Millisecond, func() {
			h.state.NetCopiedLogin = false
			h.invalidate()
		})
		return
	}
	if h.svc == nil {
		return
	}
	go func() {
		url, err := h.svc.StartTailscaleLogin(false)
		h.post(func() {
			if err != nil {
				h.state.NetMsg = err.Error()
				h.state.NetMsgOK = false
			} else if strings.TrimSpace(url) == "" {
				h.state.NetMsg = "暂未获取到登录链接，请稍后重试"
				h.state.NetMsgOK = false
			} else {
				h.state.LoginURL = url
				if h.onLoginURL != nil {
					h.onLoginURL(url)
				}
				_ = vapp.SetClipboardText(url)
				h.state.NetCopiedLogin = true
				h.state.NetMsg = "已复制登录链接"
				h.state.NetMsgOK = true
				h.postAfter(1600*time.Millisecond, func() {
					h.state.NetCopiedLogin = false
					h.invalidate()
				})
			}
			h.invalidate()
		})
	}()
}

func (h *SettingsHost) startTailscaleLoginAsync() {
	if h.svc == nil {
		return
	}
	go func() {
		url, err := h.svc.StartTailscaleLogin(true)
		h.post(func() {
			if err != nil {
				h.state.NetMsg = err.Error()
				h.state.NetMsgOK = false
				if h.onError != nil {
					h.onError(err.Error())
				}
			} else if url != "" {
				h.state.LoginURL = url
				h.state.NetMsg = "已打开浏览器登录，完成后将自动在线"
				h.state.NetMsgOK = true
				if h.onLoginURL != nil {
					h.onLoginURL(url)
				}
			}
			h.invalidate()
		})
	}()
}

func (h *SettingsHost) logoutTailscaleAsync() {
	if h.svc == nil || h.state.NetLoggingOut {
		return
	}
	h.state.NetLoggingOut = true
	h.state.NetMsg = ""
	go func() {
		err := h.svc.LogoutTailscale()
		snap, _ := h.svc.GetMeshSnapshot()
		h.post(func() {
			h.state.NetLoggingOut = false
			if err != nil {
				h.state.NetMsg = "退出组网账号失败：" + err.Error()
				h.state.NetMsgOK = false
				if h.onError != nil {
					h.onError(err.Error())
				}
			} else {
				h.state.LoginURL = ""
				if h.onLoginURL != nil {
					h.onLoginURL("")
				}
				if snap != nil {
					h.handleSnapshotOnUI(snap)
				}
				h.state.NetMsg = "已退出原组网账号，点击「一键浏览器登录」即可登录新账号"
				h.state.NetMsgOK = true
			}
			h.invalidate()
		})
	}()
}

func (h *SettingsHost) togglePeerBlockAsync(node quota.PeerNode) {
	if h.svc == nil {
		return
	}
	go func() {
		err := h.svc.SetPeerBlocked(node.NodeID, !node.IsBlocked)
		snap, _ := h.svc.GetMeshSnapshot()
		h.post(func() {
			if err != nil {
				h.state.NetMsg = err.Error()
				h.state.NetMsgOK = false
				if h.onError != nil {
					h.onError(err.Error())
				}
				h.invalidate()
				return
			}
			if snap != nil {
				h.handleSnapshotOnUI(snap)
			} else {
				h.invalidate()
			}
		})
	}()
}

func (h *SettingsHost) refreshNetworkPeersAsync() {
	if h.svc == nil || h.state.NetRefreshing {
		return
	}
	h.state.NetRefreshing = true
	go func() {
		snap, err := h.svc.RefreshMesh()
		h.post(func() {
			h.state.NetRefreshing = false
			if err != nil {
				h.state.NetMsg = err.Error()
				h.state.NetMsgOK = false
				h.invalidate()
				return
			}
			if snap != nil {
				h.handleSnapshotOnUI(snap)
			} else {
				h.invalidate()
			}
		})
	}()
}

func (h *SettingsHost) saveNetworkConfigAsync() {
	if h.svc == nil || h.state.NetSaving {
		return
	}
	h.state.NetSaving = true
	h.state.NetMsg = ""

	ownerLabel := strings.TrimSpace(h.state.NetOwnerLabel)
	netIn := emapp.NetworkConfigInput{
		OwnerLabel:                 &ownerLabel,
		UpstreamAIProxyURL:         strings.TrimSpace(h.state.NetUpstreamProxy),
		EnterpriseMeshProxyURL:     strings.TrimSpace(h.state.NetMeshProxy),
		TailscaleAuthKey:           strings.TrimSpace(h.state.NetAuthKey),
		TailscaleControlURL:        strings.TrimSpace(h.state.NetControlURL),
		LocalGatewayAPIKey:         strings.TrimSpace(h.state.NetLocalAPIKey),
		AllowCrossProtocolFallback: h.state.NetCrossProto,
	}

	go func() {
		err := h.svc.UpdateNetworkConfig(netIn)
		snap, _ := h.svc.GetMeshSnapshot()
		h.post(func() {
			h.state.NetSaving = false
			if err != nil {
				h.state.NetMsg = err.Error()
				h.state.NetMsgOK = false
			} else {
				h.state.NetMsg = "配置已热更新并保存"
				h.state.NetMsgOK = true
			}
			if snap != nil {
				h.handleSnapshotOnUI(snap)
			} else {
				h.invalidate()
			}
		})
	}()
}

func (h *SettingsHost) advancedNetworkConfiguredCount() int {
	n := 0
	for _, v := range []string{
		h.state.NetUpstreamProxy,
		h.state.NetMeshProxy,
		h.state.NetControlURL,
		h.state.NetAuthKey,
		h.state.NetLocalAPIKey,
	} {
		if strings.TrimSpace(v) != "" {
			n++
		}
	}
	return n
}

func (h *SettingsHost) renderNetworkBody(pal EmberPalette) {
	snap := h.state.Snapshot

	ui.Scroll().Grow(1).FillWidth().Children(func() {
		ui.Column().FillWidth().Pad(14).Gap(10).Children(func() {
			if h.state.NetMsg != "" {
				FeedbackBanner(pal, h.state.NetMsgOK, h.state.NetMsg, func() {
					h.state.NetMsg = ""
				})
			}

			// Card 1: Mesh Status, Self Identity & Connected Peers
			h.renderNetworkStatusCard(pal, snap)

			// Card 2: Zero-Secret Two-Way Connection Guide
			h.renderNetworkGuideCard(pal, snap)

			// Card 3: General Preferences
			h.renderNetworkPrefsCard(pal)

			// Card 4: Collapsed-by-default Advanced Network & Private Deployment
			h.renderNetworkAdvancedCard(pal)
		})
	})
}

func (h *SettingsHost) renderNetworkStatusCard(pal EmberPalette, snap *emapp.MeshSnapshot) {
	ui.Column().FillWidth().Pad(12).Gap(10).Radius(10).
		Background(pal.SurfaceCard).Border(1, pal.BorderCard).
		Children(func() {
			if snap == nil || snap.MeshState != "Running" {
				ui.Row().FillWidth().Items(ui.Center).Gap(7).Children(func() {
					StatusDot(7, pal.AmberBar)
					ui.Text("一键登录免费 Tailscale 组网").FontSize(12).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
				})
				ui.Wrap("内置用户态加密直连，免公网 IP、免安装客户端、全程无需填写任何密钥或口令。").
					FontSize(11).LineHeight(16).Color(pal.TextSecondary)

				ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
					loginBtn := ui.Row().Height(28).PadX(12).Center().Radius(7).
						Background(pal.PrimaryBtnBg).
						Hit(ui.ID(), "一键登录组网").
						Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
					loginBtn.Children(func() {
						ui.Text("一键浏览器登录").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.PrimaryBtnFg)
					})
					if loginBtn.Clicked() {
						h.startTailscaleLoginAsync()
					}

					cpLbl := "复制登录链接"
					if h.state.NetCopiedLogin {
						cpLbl = "已复制链接"
					}
					copyBtn := ui.Row().Height(28).PadX(10).Center().Radius(7).
						Background(pal.SurfaceSubtle).Border(1, pal.BorderCard).
						Hit(ui.ID(), "复制登录链接").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					copyBtn.Children(func() {
						ui.Text(cpLbl).FontSize(11.5).Color(pal.TextSecondary).
							StateFrom(copyBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
					})
					if copyBtn.Clicked() {
						h.copyOrFetchLoginURLAsync()
					}
				})
				return
			}

			// Online Status Header Row
			selfHost := strings.TrimSpace(snap.Self.Hostname)
			if selfHost == "" {
				selfHost = "em-local"
			}
			selfIP := strings.TrimSpace(snap.Self.TailscaleIP)

			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
					StatusDot(7, pal.EmeraldBar)
					ui.Text("组网在线").FontSize(11).Weight(gfx.WeightSemibold).Color(pal.EmeraldText).Shrink(0)

					hostBadge := ui.Row().PadX(6).PadY(2).Radius(5).Items(ui.Center).Gap(4).Shrink(1).
						Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
						Hit(ui.ID(), "复制本机节点名").
						Tooltip("点击复制本机节点名").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					hostBadge.Children(func() {
						ui.Text(selfHost).FontSize(11).MonoFace(CodeMonoFace()).Color(pal.TextPrimary).Ellipsis()
						cpIc := IconCopy
						cpCol := pal.TextMuted
						if h.state.NetCopiedHost {
							cpIc = IconCheck
							cpCol = pal.EmeraldText
						}
						ui.Icon(cpIc).Size(10.5, 10.5).Color(cpCol).Shrink(0)
					})
					if hostBadge.Clicked() {
						h.copyHostBadge(selfHost)
					}

					if selfIP != "" {
						ui.Text(selfIP).FontSize(11).Color(pal.TextMuted).Shrink(1).Ellipsis()
					}
				})

				refLbl := "刷新"
				if h.state.NetRefreshing {
					refLbl = "刷新中"
				}
				refBtn := ui.Row().Height(22).PadX(7).Radius(5).Items(ui.Center).Gap(4).Shrink(0).
					Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
					Hit(ui.ID(), "刷新远程设备").
					Tooltip("探测远程设备状态与链路延迟").
					Hover(ui.Look{}.Background(pal.SurfaceHover))
				if h.state.NetRefreshing {
					refBtn.Opacity(0.5)
				}
				refBtn.Children(func() {
					ui.Icon(IconRefresh).Size(10.5, 10.5).Color(pal.TextMuted)
					ui.Text(refLbl).FontSize(11).Color(pal.TextSecondary).
						StateFrom(refBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
				})
				if refBtn.Clicked() && !h.state.NetRefreshing {
					h.refreshNetworkPeersAsync()
				}
			})

			// Logged-in Tailscale Account & Switch Account Row
			acctText := strings.TrimSpace(snap.MeshAccount)
			if acctText == "" {
				acctText = "已授权组网节点"
			}
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(8).Clip().Children(func() {
					ui.Text("组网账号").FontSize(11).Color(pal.TextSecondary).Shrink(0)
					ui.Text(acctText).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
				})

				outLbl := "切换账号"
				if h.state.NetLoggingOut {
					outLbl = "退出中…"
				}
				outBtn := ui.Row().Height(22).PadX(8).Radius(5).Center().Shrink(0).
					Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle)
				if h.state.NetLoggingOut {
					outBtn.Opacity(0.5).HitWith(ui.ID(), "切换组网账号", gfx.HitOptions{Disabled: true})
				} else {
					outBtn.Hit(ui.ID(), "切换组网账号").
						Tooltip("退出当前 Tailscale 账号并重新登录其他账号").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
				}
				outBtn.Children(func() {
					ui.Text(outLbl).FontSize(11).Color(pal.TextSecondary).
						StateFrom(outBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
				})
				if outBtn.Clicked() && !h.state.NetLoggingOut {
					h.logoutTailscaleAsync()
				}
			})

			// Inline Owner Label Row
			ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
				ui.Text("本机名称").FontSize(11).Color(pal.TextSecondary).Shrink(0)
				ui.TextField(&h.state.NetOwnerLabel, "节点备注名", "例如：家里主力台式机").Grow(1).FontSize(11.5)
				saveLbl := "保存"
				if h.state.NetSaving {
					saveLbl = "保存中"
				}
				saveBtn := ui.Row().Height(26).PadX(10).Center().Radius(6).Shrink(0).
					Background(pal.PrimaryBtnBg)
				if h.state.NetSaving {
					saveBtn.Opacity(0.5).HitWith(ui.ID(), "保存本机名称", gfx.HitOptions{Disabled: true})
				} else {
					saveBtn.Hit(ui.ID(), "保存本机名称").Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
				}
				saveBtn.Children(func() {
					ui.Text(saveLbl).FontSize(11).Weight(gfx.WeightMedium).Color(pal.PrimaryBtnFg)
				})
				if saveBtn.Clicked() && !h.state.NetSaving {
					h.saveNetworkConfigAsync()
				}
			})

			// Discovered Remote Devices List
			ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
			if len(snap.Peers) == 0 {
				ui.Wrap("暂未发现其他在线设备，按下方任一方式连接即可自动出现：").
					FontSize(11).LineHeight(16).Color(pal.TextMuted)
			} else {
				ui.Column().FillWidth().Gap(6).Children(func() {
					for _, peer := range snap.Peers {
						p := peer
						h.renderNetworkPeerRow(pal, p, snap.NodeAliases)
					}
				})
			}
		})
}

func (h *SettingsHost) renderNetworkPeerRow(pal EmberPalette, p quota.PeerNode, snapAliases map[string]string) {
	dotCol := pal.ZincBar
	if p.IsBlocked {
		dotCol = pal.RoseBar
	} else if p.Online {
		dotCol = pal.EmeraldBar
	}

	name := ResolveNodeDisplayName(p, snapAliases, h.state.Config.NodeAliases)
	roleLabel := "我的设备"
	if p.IsPartner {
		roleLabel = "好友共享"
	}

	ui.Row().FillWidth().PadX(8).PadY(6).Radius(7).Items(ui.Center).Justify(ui.Between).Gap(6).
		Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
		Children(func() {
			ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
				StatusDot(6, dotCol)
				ui.Text(name).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
				ui.Text(roleLabel).FontSize(11).Color(pal.TextMuted).Shrink(0)
				if p.Online && p.LatencyMs > 0 {
					ui.Text(fmt.Sprintf("%dms", p.LatencyMs)).FontSize(11).Color(pal.TextMuted).Shrink(0)
				}
			})

			if p.IsPartner {
				blkLbl := "屏蔽"
				bg := pal.RoseSoftBg
				bd := pal.RoseBorder
				fg := pal.RoseText
				if p.IsBlocked {
					blkLbl = "恢复"
					bg = pal.SurfaceCard
					bd = pal.BorderCard
					fg = pal.TextSecondary
				}
				blkBtn := ui.Row().Height(22).PadX(8).Center().Radius(5).Shrink(0).
					Background(bg).Border(1, bd).
					Hit(ui.ID(), blkLbl+" "+p.Hostname).
					Hover(ui.Look{}.Background(pal.SurfaceHover))
				blkBtn.Children(func() {
					ui.Text(blkLbl).FontSize(10.5).Weight(gfx.WeightMedium).Color(fg)
				})
				if blkBtn.Clicked() {
					h.togglePeerBlockAsync(p)
				}
			}
		})
}

func (h *SettingsHost) renderNetworkGuideCard(pal EmberPalette, snap *emapp.MeshSnapshot) {
	emHost := "em-<本机名>"
	if snap != nil && strings.TrimSpace(snap.Self.Hostname) != "" {
		emHost = strings.TrimSpace(snap.Self.Hostname)
	}

	ui.Column().FillWidth().Pad(12).Gap(9).Radius(10).
		Background(pal.SurfaceCard).Border(1, pal.BorderCard).
		Children(func() {
			// Way 1: Own devices
			ui.Column().FillWidth().Gap(3).Children(func() {
				ui.Text("① 连我自己的其他电脑").FontSize(11.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
				ui.Wrap("在另一台电脑打开 EmberMesh，登录同一个 Tailscale 账号，即刻自动发现互通。").
					FontSize(11).LineHeight(16).Color(pal.TextSecondary)
			})

			ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

			// Way 2: Friends / Colleagues Node Sharing
			ui.Column().FillWidth().Gap(5).Children(func() {
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
					ui.Text("② 与朋友 / 同事共享额度（免口令）").FontSize(11.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary).Ellipsis()
					adminBtn := ui.Row().Height(22).PadX(8).Center().Radius(5).Shrink(0).
						Background(pal.SurfaceSubtle).Border(1, pal.BorderCard).
						Hit(ui.ID(), "打开 Tailscale 机器后台").
						Tooltip("打开 Tailscale Machines 控制台进行节点共享").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					adminBtn.Children(func() {
						ui.Text("打开 Tailscale 后台 ↗").FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
					})
					if adminBtn.Clicked() {
						h.openExternalURL(tailscaleMachinesAdminURL)
					}
				})

				ui.Wrap("在后台认准 " + emHost + "（带 em- 前缀，别选错桌面客户端），点右侧 ... → Share... → Copy share link 发给好友点接受即通。").
					FontSize(11).LineHeight(16).Color(pal.TextSecondary)

				ui.Row().FillWidth().PadX(9).PadY(7).Radius(7).
					Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
					Children(func() {
						ui.Wrap("谁 Share 节点，对方就能借谁的额度；双向互借只需双方互发一次 Share 链接（随时可一键屏蔽或锁定出借）。").
							FontSize(10.5).LineHeight(15.5).Color(pal.TextMuted)
					})
			})
		})
}

func (h *SettingsHost) renderNetworkPrefsCard(pal EmberPalette) {
	ui.Column().FillWidth().Pad(12).Gap(10).Radius(10).
		Background(pal.SurfaceCard).Border(1, pal.BorderCard).
		Children(func() {
			ui.Column().FillWidth().Gap(5).Children(func() {
				ui.Text("界面外观").FontSize(11).Color(pal.TextSecondary)
				if nextTheme, ok := SegmentedBar(pal, h.state.Config.ThemeMode, []SegmentOption[config.ThemeMode]{
					{ID: config.ThemeModeSystem, Label: "跟随系统"},
					{ID: config.ThemeModeLight, Label: "浅色模式"},
					{ID: config.ThemeModeDark, Label: "深色模式"},
				}); ok {
					h.setThemeAsync(nextTheme)
				}
			})

			ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)

			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(10).Children(func() {
				ui.Column().Grow(1).Gap(2).Children(func() {
					ui.Text("同渠道耗尽时允许跨渠道兜底").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
					ui.Text("例如 Codex 耗尽时自动回退至其他可用渠道").FontSize(10).Color(pal.TextMuted)
				})
				ui.Switch(&h.state.NetCrossProto, "允许跨渠道兜底")
			})
			if h.state.NetCrossProto != h.state.NetCrossProtoLast && !h.state.NetSaving {
				h.state.NetCrossProtoLast = h.state.NetCrossProto
				h.saveNetworkConfigAsync()
			}
		})
}

func (h *SettingsHost) renderNetworkAdvancedCard(pal EmberPalette) {
	advCount := h.advancedNetworkConfiguredCount()
	chev := IconChevronRight
	if h.state.NetShowAdvanced {
		chev = IconChevronDown
	}

	ui.Column().FillWidth().Radius(10).
		Background(pal.SurfaceCard).Border(1, pal.BorderCard).
		Children(func() {
			headerBtn := ui.Row().FillWidth().PadX(12).PadY(10).Items(ui.Center).Justify(ui.Between).Gap(6).Radius(10).
				Hit(ui.ID(), "展开高级网络设置").
				Hover(ui.Look{}.Background(pal.SurfaceHover))
			headerBtn.Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
					ui.Text("高级网络与私有部署（一般无需填写）").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextSecondary).Ellipsis()
					if advCount > 0 {
						ui.Row().PadX(6).PadY(1).Radius(4).Shrink(0).
							Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
							Children(func() {
								ui.Text(fmt.Sprintf("已配置 %d 项", advCount)).FontSize(10.5).Color(pal.TextMuted)
							})
					}
				})
				ui.Icon(chev).Size(12, 12).Color(pal.TextMuted).Shrink(0)
			})
			if headerBtn.Clicked() {
				h.state.NetShowAdvanced = !h.state.NetShowAdvanced
			}

			if !h.state.NetShowAdvanced {
				return
			}

			ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
			ui.Column().FillWidth().Pad(12).Gap(10).Children(func() {
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("AI 出站代理（仅用于海外模型 API）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&h.state.NetUpstreamProxy, "AI 出站代理", "socks5://127.0.0.1:7890（留空直连）").
						FillWidth().MonoFace(CodeMonoFace()).FontSize(11)
				})

				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("内网组网代理（可选，受限办公网连 DERP）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&h.state.NetMeshProxy, "内网组网代理", "留空默认国内直连（自动隔离系统代理）").
						FillWidth().MonoFace(CodeMonoFace()).FontSize(11)
				})

				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("Control URL（可选，私有 Headscale）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&h.state.NetControlURL, "Control URL", "默认官方控制面（修改需重启）").
						FillWidth().MonoFace(CodeMonoFace()).FontSize(11)
				})

				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("Tailscale AuthKey（可选）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&h.state.NetAuthKey, "Tailscale AuthKey", "tskey-auth-...（修改需重启）").
						FillWidth().MonoFace(CodeMonoFace()).FontSize(11).Secure()
				})

				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("本地网关鉴权密钥（可选）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&h.state.NetLocalAPIKey, "本地网关鉴权密钥", "留空则本机 127.0.0.1 免密接入").
						FillWidth().MonoFace(CodeMonoFace()).FontSize(11).Secure()
				})

				saveLbl := "保存高级设置"
				if h.state.NetSaving {
					saveLbl = "保存中..."
				}
				saveBtn := ui.Row().FillWidth().Height(28).Center().Radius(7).
					Background(pal.PrimaryBtnBg)
				if h.state.NetSaving {
					saveBtn.Opacity(0.5).HitWith(ui.ID(), "保存高级网络设置", gfx.HitOptions{Disabled: true})
				} else {
					saveBtn.Hit(ui.ID(), "保存高级网络设置").Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
				}
				saveBtn.Children(func() {
					ui.Text(saveLbl).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.PrimaryBtnFg)
				})
				if saveBtn.Clicked() && !h.state.NetSaving {
					h.saveNetworkConfigAsync()
				}
			})
		})
}
