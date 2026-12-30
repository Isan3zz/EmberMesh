package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emui "embermesh/internal/ui"
)

func (c *StudioController) renderNoAgentsEmptyStage(pal emui.EmberPalette, sp StudioPalette) {
	ui.Column().Grow(1).FillHeight().Background(sp.BgCanvas).Center().Pad(28).Children(func() {
		ui.Column().MaxWidth(440).FillWidth().Pad(28).Gap(16).Radius(16).Items(ui.Center).
			Background(sp.BgElevated).Border(1, sp.LineDefault).
			Children(func() {
				ui.Row().Size(52, 52).Center().Radius(14).
					Background(sp.BrandSquircleBg).Border(1, sp.BrandSquircleBd).
					Children(func() {
						ui.Icon(pal.BrandIcon).Size(26, 26)
					})

				ui.Column().FillWidth().Items(ui.Center).Gap(8).Children(func() {
					ui.Text("尚未启用任何编程 Agent").FontSize(17).Weight(gfx.WeightSemibold).Color(sp.Ink1)
					ui.Wrap("点击左侧栏 + 或下方按钮，自动扫描本机已安装的 Agent 并登录启用。").
						FontSize(12.5).LineHeight(19).Color(sp.Ink2).TextCenter()
				})

				cta := ui.Row().Height(38).PadX(18).Center().Radius(10).Gap(6).
					Background(sp.BtnPrimaryBg).
					Hit(ui.ID(), "空态扫描启用 Agent").
					Hover(ui.Look{}.Opacity(0.92))
				cta.Children(func() {
					ui.Text("+ 扫描并启用本地 Agent").FontSize(12.5).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
				})
				if cta.Clicked() {
					c.openAgentManagerModal()
				}
			})
	})
}

func (c *StudioController) renderAgentManagerModal(pal emui.EmberPalette) {
	sp := c.studioPalette()
	m := &c.state.AgentMgr

	backdrop := ui.Column().Fill().Pad(24).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "Agent管理弹窗遮罩")
	backdrop.Children(func() {
		ui.Column().Width(560).MaxHeight(720).Radius(14).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), "扫描并启用本地 Agent").
			Children(func() {
				// Modal Header
				ui.Row().FillWidth().PadX(18).PadY(14).Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
					ui.Row().Items(ui.Center).Gap(8).Children(func() {
						ui.Text("扫描并启用本地 Agent").FontSize(14).Weight(gfx.WeightSemibold).Color(sp.Ink1)
						if m.Scanning {
							ui.Row().PadX(6).PadY(2).Radius(6).Items(ui.Center).Gap(5).Background(sp.BgPill).Children(func() {
								ui.Spinner().Size(11, 11)
								ui.Text("扫描中…").FontSize(11).Color(sp.Ink3)
							})
						}
					})
					ui.Row().Items(ui.Center).Gap(6).Children(func() {
						rescanBtn := ui.Row().Height(26).PadX(8).Center().Radius(6).Gap(4).
							Hit(ui.ID(), "顶部重新扫描 Agent").
							Tooltip("重新扫描本机已安装的 Agent CLI 与登录状态").
							Hover(ui.Look{}.Background(sp.BgHover))
						rescanBtn.Children(func() {
							ui.Icon(emui.IconRefresh).Size(12, 12).Color(sp.Ink2)
							ui.Text("刷新").FontSize(11.5).Color(sp.Ink2)
						})
						if rescanBtn.Clicked() && !m.Scanning {
							c.scanAgentManagerAsync()
						}
						if emui.ToolbarIconBtn(pal, emui.IconClose, 13, "关闭 Agent 管理弹窗", false, false).Clicked() {
							c.closeAgentManagerModal()
						}
					})
				})
				ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

				// Scrollable Body
				ui.Scroll().Grow(1).FillWidth().MaxHeight(540).Children(func() {
					ui.Column().FillWidth().Pad(16).Gap(10).Children(func() {
						if m.ErrorText != "" {
							emui.FeedbackBanner(pal, false, m.ErrorText, func() { m.ErrorText = "" })
						}
						if m.NoticeText != "" {
							emui.FeedbackBanner(pal, m.NoticeOK, m.NoticeText, func() { m.NoticeText = "" })
						}
						if m.OAuth != nil && m.OAuth.Active != nil {
							c.renderAgentManagerOAuthBanner(pal, sp)
						}

						for _, ag := range c.state.allAgents() {
							c.renderAgentManagerCard(sp, ag)
						}

						c.renderAgentManagerCustomACPSection(pal, sp)
					})
				})

				ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)

				// Modal Footer
				selectedCount := len(c.selectedAgentKindsFromManager())
				confirmLabel := fmt.Sprintf("启用选中的 Agent (%d)", selectedCount)
				if c.state.AgentRailInitialized {
					confirmLabel = fmt.Sprintf("保存启用列表 (%d)", selectedCount)
				}
				ui.Row().FillWidth().PadX(18).PadY(12).Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
					ui.Text("勾选已安装并就绪的 Agent 后显示在左侧栏").FontSize(11.5).Color(sp.Ink3)
					ui.Row().Items(ui.Center).Gap(8).Children(func() {
						cancelBtn := ui.Row().Height(32).PadX(14).Center().Radius(8).
							Background(sp.BgElevated).Border(1, sp.LineDefault).
							Hit(ui.ID(), "取消 Agent 管理").
							Hover(ui.Look{}.Background(sp.BgHover))
						cancelBtn.Children(func() {
							ui.Text("取消").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink2)
						})
						if cancelBtn.Clicked() {
							c.closeAgentManagerModal()
						}

						confirmBtn := ui.Row().Height(32).PadX(16).Center().Radius(8).
							Background(sp.BtnPrimaryBg).
							Hit(ui.ID(), "确认启用选中 Agent")
						if m.Scanning {
							confirmBtn.Opacity(0.55)
						} else {
							confirmBtn.Hover(ui.Look{}.Opacity(0.92))
						}
						confirmBtn.Children(func() {
							ui.Text(confirmLabel).FontSize(12).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
						})
						if confirmBtn.Clicked() {
							c.confirmAgentManagerSelection()
						}
					})
				})
			})
	})
}

func (c *StudioController) renderAgentManagerCard(sp StudioPalette, ag AgentDescriptor) {
	m := &c.state.AgentMgr
	installed := c.isAgentInstalledInManager(ag)
	status := m.BinaryStatuses[ag.Kind]
	acctState, acctSub := c.agentAccountStatusInManager(ag)
	accentCol := c.agentAccentColor(sp, ag.Kind)
	selPtr := c.agentMgrSelectedPtr(ag.Kind)

	badgeText := "未检测到 CLI"
	badgeBg := sp.BgPill
	badgeFg := sp.Ink3
	if ag.IsCustom {
		badgeText = "自定义 ACP"
		badgeBg = sp.BgPill
		badgeFg = sp.Ink2
	} else if installed {
		badgeText = formatAgentVersionPill(ag.Kind, status.Version)
		badgeBg = sp.TintEmerald
		badgeFg = sp.AccEmerald
	} else if m.Scanning {
		badgeText = "检测中…"
	}

	subtitle := acctSub
	if !ag.IsCustom {
		if m.Scanning && !installed {
			subtitle = "正在扫描本机环境…"
		} else if !installed {
			subtitle = "未在本机 PATH 检测到该 CLI，安装后点击重新检测"
		}
	}

	iconCol := accentCol
	if !installed && !ag.IsCustom {
		iconCol = sp.Ink3
	}

	ui.Row().FillWidth().PadX(12).PadY(10).Radius(10).Items(ui.Center).Justify(ui.Between).Gap(10).
		Background(sp.BgPill).Border(1, sp.LineSubtle).
		Children(func() {
			// Left side: Grow(1) + Clip()
			ui.Row().Grow(1).Items(ui.Center).Gap(10).Clip().Children(func() {
				ui.Checkbox(selPtr, "").Label("勾选 Agent " + ag.Kind).Disabled(!installed && !ag.IsCustom && !*selPtr)

				ui.Row().Size(32, 32).Center().Radius(8).Shrink(0).
					Background(sp.BgElevated).Border(1, sp.LineSubtle).
					Children(func() {
						ui.Icon(ag.Icon).Size(17, 17).Color(iconCol)
					})

				ui.Column().Grow(1).Gap(2).Clip().Children(func() {
					ui.Row().FillWidth().Items(ui.Center).Gap(6).Clip().Children(func() {
						ui.Text(ag.Name).Shrink(0).FontSize(12.5).Weight(gfx.WeightSemibold).Color(sp.Ink1)
						ui.Row().PadX(6).PadY(2).Radius(5).Background(badgeBg).Shrink(1).Clip().Children(func() {
							ui.Text(badgeText).FontSize(10.5).Weight(gfx.WeightMedium).Color(badgeFg).Ellipsis()
						})
					})
					ui.Text(subtitle).FontSize(11).Color(sp.Ink3).Ellipsis()
				})
			})

			// Right side: STRICT 2-COLUMN FIXED-SIZE GRID (78x32 + 92x32)
			ui.Row().Shrink(0).Items(ui.Center).Gap(8).Children(func() {
				// Slot 1: 78x32 [● 标识色]
				colorBtn := ui.Row().Width(78).Height(32).Center().Radius(8).Gap(6).Shrink(0).
					Background(sp.BgElevated).Border(1, sp.LineDefault).
					Hit(ui.ID(), "设置标识色 "+ag.Kind).
					Tooltip("设置 " + ag.Name + " 会话标识色").
					Hover(ui.Look{}.Background(sp.BgHover))
				colorBtn.Children(func() {
					emui.StatusDot(8, accentCol)
					ui.Text("标识色").FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1)
				})
				if colorBtn.Clicked() {
					c.openAgentColorDialog(ag.Kind)
				}

				// Slot 2: 92x32 uniform 4-char action / status slot
				c.renderAgentManagerActionSlot(sp, ag, installed, acctState)
			})
		})
}

func (c *StudioController) renderAgentManagerActionSlot(sp StudioPalette, ag AgentDescriptor, installed bool, acctState agentAccountReadiness) {
	m := &c.state.AgentMgr
	if !installed && !ag.IsCustom {
		btn := ui.Row().Width(92).Height(32).Center().Radius(8).Shrink(0).
			Background(sp.BgElevated).Border(1, sp.LineDefault).
			Hit(ui.ID(), "重新扫描本机 Agent").
			Hover(ui.Look{}.Background(sp.BgHover))
		if m.Scanning {
			btn.Opacity(0.55)
		}
		btn.Children(func() {
			ui.Text("重新检测").FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink2)
		})
		if btn.Clicked() && !m.Scanning {
			c.scanAgentManagerAsync()
		}
		return
	}

	if acctState == agentAcctReady {
		ui.Row().Width(92).Height(32).Center().Radius(8).Gap(6).Shrink(0).
			Background(sp.TintEmerald).Border(1, studioWithAlpha(sp.AccEmerald, 0.25)).
			Children(func() {
				emui.StatusDot(6, sp.AccEmerald)
				ui.Text("已就绪").FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.AccEmerald)
			})
		return
	}

	busy := m.isBusy()
	if acctState == agentAcctDetected {
		btn := ui.Row().Width(92).Height(32).Center().Radius(8).Shrink(0).
			Background(sp.BtnPrimaryBg).
			Hit(ui.ID(), "同步账号 "+ag.Kind).
			Hover(ui.Look{}.Opacity(0.92))
		if busy {
			btn.Opacity(0.55)
		}
		btn.Children(func() {
			ui.Text("同步账号").FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
		})
		if btn.Clicked() && !busy {
			c.syncAgentAccountAsync(ag)
		}
		return
	}

	btn := ui.Row().Width(92).Height(32).Center().Radius(8).Shrink(0).
		Background(sp.BtnPrimaryBg).
		Hit(ui.ID(), "登录账号 "+ag.Kind).
		Hover(ui.Look{}.Opacity(0.92))
	if busy {
		btn.Opacity(0.55)
	}
	btn.Children(func() {
		ui.Text("登录账号").FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
	})
	if btn.Clicked() && !busy {
		c.startAgentOAuth(ag)
	}
}

func (c *StudioController) renderAgentManagerOAuthBanner(pal emui.EmberPalette, sp StudioPalette) {
	m := &c.state.AgentMgr
	if m.OAuth == nil || m.OAuth.Active == nil {
		return
	}
	oauth := m.OAuth.Active
	ui.Column().FillWidth().Pad(12).Gap(8).Radius(10).
		Background(sp.BgElevated).Border(1, pal.BorderActive).
		Children(func() {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
					emui.StatusDot(6, sp.AccAmber)
					ui.Text(m.OAuth.Status).Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
				})
				urlLbl := "复制链接"
				if m.OAuth.CopiedURL {
					urlLbl = "已复制"
				}
				if emui.SmallActionBtn(pal, urlLbl, false, false, false).Clicked() {
					m.OAuth.CopyURL()
				}
			})

			if oauth.UserCode != "" {
				ui.Row().FillWidth().PadX(10).PadY(8).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(8).
					Background(sp.TintAmber).Border(1, studioWithAlpha(sp.AccAmber, 0.35)).
					Children(func() {
						ui.Column().Gap(2).Children(func() {
							ui.Text("设备验证码").FontSize(10.5).Color(sp.Ink2)
							ui.Text(oauth.UserCode).FontSize(15).MonoFace(emui.CodeMonoFace()).Weight(gfx.WeightSemibold).Color(sp.AccAmber)
						})
						codeLbl := "复制验证码"
						if m.OAuth.CopiedCode {
							codeLbl = "已复制"
						}
						if emui.SmallActionBtn(pal, codeLbl, true, false, false).Clicked() {
							m.OAuth.CopyCode()
						}
					})
			}

			if oauth.Flow != "device" {
				ui.Wrap("若浏览器未自动完成本地回调，可粘贴完整回调 URL 手动提交：").FontSize(11).Color(sp.Ink3)
				ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
					ui.TextField(&m.OAuth.CallbackURL, "Agent OAuth 回调 URL", "http://localhost:1455/auth/callback?...").
						Grow(1).MonoFace(emui.CodeMonoFace()).FontSize(11)
					canSubmit := !m.isBusy() && strings.TrimSpace(m.OAuth.CallbackURL) != ""
					if emui.SmallActionBtn(pal, "提交回调", true, false, !canSubmit).Clicked() {
						m.OAuth.SubmitCallback()
					}
				})
			}
		})
}

func (c *StudioController) renderAgentManagerCustomACPSection(pal emui.EmberPalette, sp StudioPalette) {
	m := &c.state.AgentMgr
	form := &m.CustomForm
	ui.Column().FillWidth().Radius(10).Background(sp.BgPill).Border(1, sp.LineSubtle).Children(func() {
		hdr := ui.Row().FillWidth().PadX(12).PadY(9).Items(ui.Center).Justify(ui.Between).Radius(10).
			Hit(ui.ID(), "展开自定义 ACP 命令").
			Hover(ui.Look{}.Background(sp.BgHover))
		hdr.Children(func() {
			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				ui.Icon(emui.IconPlus).Size(12, 12).Color(sp.Ink2)
				ui.Text("接入自定义 ACP 命令").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink2)
			})
			chev := emui.IconChevronRight
			if m.ShowCustomACPForm {
				chev = emui.IconChevronDown
			}
			ui.Icon(chev).Size(12, 12).Color(sp.Ink3)
		})
		if hdr.Clicked() {
			m.ShowCustomACPForm = !m.ShowCustomACPForm
			form.Error = ""
		}

		if !m.ShowCustomACPForm {
			return
		}
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		ui.Column().FillWidth().Pad(12).Gap(8).Children(func() {
			if form.Error != "" {
				emui.FeedbackBanner(pal, false, form.Error, func() { form.Error = "" })
			}
			ui.Row().FillWidth().Gap(8).Children(func() {
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("显示名称").FontSize(11).Color(sp.Ink2)
					ui.TextField(&form.Name, "ACP名称输入", "例如：OpenCode / Goose").FillWidth().FontSize(11.5)
				})
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("可执行命令").FontSize(11).Color(sp.Ink2)
					ui.TextField(&form.Command, "ACP命令输入", "例如：opencode").FillWidth().FontSize(11.5)
				})
			})
			ui.Row().FillWidth().Gap(8).Children(func() {
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("启动参数（空格分隔）").FontSize(11).Color(sp.Ink2)
					ui.TextField(&form.Args, "ACP参数输入", "例如：acp").FillWidth().FontSize(11.5)
				})
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("默认路由算力池").FontSize(11).Color(sp.Ink2)
					if nextProv, ok := emui.SegmentedBar(pal, form.ProviderHint, []emui.SegmentOption[string]{
						{ID: "gemini", Label: "Antigravity"},
						{ID: "claude", Label: "Claude"},
						{ID: "codex", Label: "Codex"},
					}); ok {
						form.ProviderHint = nextProv
					}
				})
			})
			ui.Row().FillWidth().Justify(ui.End).PadTop(2).Children(func() {
				if emui.SmallActionBtn(pal, "添加至左侧栏", true, false, false).Clicked() {
					c.submitCustomACPInManager()
				}
			})
		})
	})
}

func formatAgentVersionPill(kind, rawVersion string) string {
	v := strings.TrimSpace(rawVersion)
	if idx := strings.IndexAny(v, "\r\n"); idx >= 0 {
		v = strings.TrimSpace(v[:idx])
	}
	if v == "" {
		return "✓ 已安装"
	}
	if len(v) > 26 {
		v = strings.TrimSpace(v[:26]) + "…"
	}
	if strings.Contains(strings.ToLower(v), strings.ToLower(kind)) {
		return "✓ " + v
	}
	return "✓ " + kind + " " + v
}
