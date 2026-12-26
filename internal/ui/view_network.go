package ui

import (
	"strings"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (c *Controller) generatePairingSecretAsync() {
	go func() {
		sec, err := c.svc.GeneratePairingSecret()
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.NetMsg = err.Error()
				c.state.NetMsgOK = false
			} else {
				c.state.NetPairingSecret = sec
				_ = vapp.SetClipboardText(sec)
				c.state.NetMsg = "已生成并复制新配对密钥"
				c.state.NetMsgOK = true
			}
			if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) saveNetworkConfigAsync() {
	if c.state.NetSaving {
		return
	}
	c.state.NetSaving = true
	c.state.NetMsg = ""

	netIn := emapp.NetworkConfigInput{
		UpstreamAIProxyURL:         strings.TrimSpace(c.state.NetUpstreamProxy),
		EnterpriseMeshProxyURL:     strings.TrimSpace(c.state.NetMeshProxy),
		PairingSecret:              strings.TrimSpace(c.state.NetPairingSecret),
		TailscaleAuthKey:           strings.TrimSpace(c.state.NetAuthKey),
		TailscaleControlURL:        strings.TrimSpace(c.state.NetControlURL),
		LocalGatewayAPIKey:         strings.TrimSpace(c.state.NetLocalAPIKey),
		AllowCrossProtocolFallback: c.state.NetCrossProto,
	}
	cfg := c.svc.GetConfig()
	hostIn := emapp.HostPolicyInput{
		LendingMode:          string(cfg.LendingMode),
		ReservePrimaryPct:    cfg.ReservePrimaryPct,
		ReserveSecondaryPct:  cfg.ReserveSecondaryPct,
		ExpiringOnlyMinutes:  cfg.ExpiringOnlyMinutes,
		MaxConcurrentStreams: cfg.MaxConcurrentStreams,
		KeepAwake:            cfg.KeepAwake,
		OwnerLabel:           strings.TrimSpace(c.state.NetOwnerLabel),
	}

	go func() {
		err := c.svc.UpdateNetworkConfig(netIn)
		if err == nil {
			err = c.svc.UpdateHostPolicy(hostIn)
		}
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			c.state.NetSaving = false
			if err != nil {
				c.state.NetMsg = err.Error()
				c.state.NetMsgOK = false
			} else {
				c.state.NetMsg = "配置已热更新并保存"
				c.state.NetMsgOK = true
			}
			if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) renderNetworkView(pal EmberPalette) {
	ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
		c.renderDrawerHeader(pal, "网络与配对设置", func() {
			c.state.Drawer = DrawerNone
		})

		ui.Scroll().Grow(1).FillWidth().Children(func() {
			ui.Column().FillWidth().Pad(14).Gap(11).Children(func() {
				if c.state.NetMsg != "" {
					FeedbackBanner(pal, c.state.NetMsgOK, c.state.NetMsg, func() {
						c.state.NetMsg = ""
					})
				}

				// 0. Theme Appearance Selector (System / Light / Dark)
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("界面外观").FontSize(11).Color(pal.TextSecondary)
					if nextTheme, ok := SegmentedBar(pal, c.state.Config.ThemeMode, []SegmentOption[config.ThemeMode]{
						{ID: config.ThemeModeSystem, Label: "跟随系统"},
						{ID: config.ThemeModeLight, Label: "浅色模式"},
						{ID: config.ThemeModeDark, Label: "深色模式"},
					}); ok {
						c.setThemeAsync(nextTheme)
					}
				})

				// 1. Owner Label (CJK IME enabled)
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("节点备注名（对端可见）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NetOwnerLabel, "节点备注名", "例如：家里主力机").FillWidth().FontSize(11.5)
				})

				// 2. Partner Pairing Secret (HMAC-SHA256)
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
						ui.Text("搭子配对密钥（HMAC-SHA256）").FontSize(11).Color(pal.TextSecondary)
						ui.Row().Items(ui.Center).Gap(6).Children(func() {
							genBtn := ui.Row().PadX(5).PadY(1).Radius(4).
								Hit(ui.ID(), "生成配对密钥").Hover(ui.Look{}.Background(pal.SurfaceHover))
							genBtn.Children(func() {
								ui.Text("生成密钥").FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
							})
							if genBtn.Clicked() {
								c.generatePairingSecretAsync()
							}

							if c.state.NetPairingSecret != "" {
								cpLbl := "复制"
								if c.state.NetCopiedSecret {
									cpLbl = "已复制"
								}
								cpBtn := ui.Row().PadX(5).PadY(1).Radius(4).
									Hit(ui.ID(), "复制配对密钥").Hover(ui.Look{}.Background(pal.SurfaceHover))
								cpBtn.Children(func() {
									ui.Text(cpLbl).FontSize(10.5).Color(pal.TextSecondary)
								})
								if cpBtn.Clicked() {
									_ = vapp.SetClipboardText(c.state.NetPairingSecret)
									c.state.NetCopiedSecret = true
									c.postAfter(1500*time.Millisecond, func() {
										c.state.NetCopiedSecret = false
										c.wake.Invalidate()
									})
								}
							}
						})
					})
					ui.TextField(&c.state.NetPairingSecret, "搭子配对密钥", "em_pair_...（同号个人设备免填）").
						FillWidth().Mono().FontSize(11)
				})

				// 3. Upstream AI Outbound Proxy
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("AI 出站代理（仅用于海外模型 API）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NetUpstreamProxy, "AI 出站代理", "socks5://127.0.0.1:7890（留空直连）").
						FillWidth().Mono().FontSize(11)
				})

				// 4. Enterprise Mesh Proxy
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("内网组网代理（可选，受限办公网连 DERP）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NetMeshProxy, "内网组网代理", "留空默认国内直连（自动隔离系统代理）").
						FillWidth().Mono().FontSize(11)
				})

				// 5. Custom Control URL (Headscale)
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("Control URL（可选，私有 Headscale）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NetControlURL, "Control URL", "默认官方控制面（修改需重启）").
						FillWidth().Mono().FontSize(11)
				})

				// 6. Tailscale AuthKey (Masked Password Field)
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("Tailscale AuthKey（可选）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NetAuthKey, "Tailscale AuthKey", "tskey-auth-...（修改需重启）").
						FillWidth().Mono().FontSize(11).Secure()
				})

				// 7. Local Gateway API Key
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("本地网关鉴权密钥（可选）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NetLocalAPIKey, "本地网关鉴权密钥", "留空则本机 127.0.0.1 免密接入").
						FillWidth().Mono().FontSize(11)
				})

				// 8. Cross-Protocol Fallback Switch
				ui.Row().FillWidth().PadX(11).PadY(9).Items(ui.Center).Justify(ui.Between).Gap(10).Radius(10).
					Background(pal.SurfaceCard).Border(1, pal.BorderCard).
					Children(func() {
						ui.Column().Grow(1).Gap(2).Children(func() {
							ui.Text("同渠道耗尽时允许跨协议兜底").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
							ui.Text("例如 Codex 耗尽时自动回退至其他可用渠道").FontSize(10).Color(pal.TextMuted)
						})
						ui.Switch(&c.state.NetCrossProto, "允许跨协议兜底")
					})
			})
		})

		// Fixed Save Footer
		ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
		ui.Row().FillWidth().PadX(14).PadY(10).Background(pal.BgFooter).Children(func() {
			saveLbl := "保存更改"
			if c.state.NetSaving {
				saveLbl = "保存中..."
			}
			saveBtn := ui.Row().FillWidth().Height(30).Center().Radius(8).
				Background(pal.PrimaryBtnBg)
			if c.state.NetSaving {
				saveBtn.Opacity(0.5).HitWith(ui.ID(), saveLbl, gfx.HitOptions{Disabled: true})
			} else {
				saveBtn.Hit(ui.ID(), saveLbl).Hover(ui.Look{}.Background(pal.PrimaryBtnHoverBg))
			}
			saveBtn.Children(func() {
				ui.Text(saveLbl).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.PrimaryBtnFg)
			})
			if saveBtn.Clicked() && !c.state.NetSaving {
				c.saveNetworkConfigAsync()
			}
		})
	})
}
