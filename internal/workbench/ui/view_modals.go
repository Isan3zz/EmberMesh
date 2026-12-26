package ui

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/command"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	emui "embermesh/internal/ui"
)

func (c *StudioController) renderOverlays(pal emui.EmberPalette) {
	// 1. Sovereign Lending Slide-Over Drawer
	ui.Drawer(&c.state.ShowLendingDrawer, "本机算力出借主权", ui.DrawerSpec{
		Size:        340,
		Description: "与托盘模式完全共享同一内核出借策略",
	}, func() {
		c.renderLendingDrawerBody(pal)
	}, nil)

	// 2. Settings Dialog (100% reuses internal/ui's AccountsView and NetworkView via MeshController!)
	if c.state.ShowSettingsModal {
		c.renderSettingsDialog(pal)
	}

	// 3. Create / Import Project Dialog
	if c.state.ShowNewProjectDlg {
		c.renderNewProjectDialog(pal)
	}

	// 4. Add Custom ACP Agent Dialog
	if c.state.ShowAddAgentDlg {
		c.renderAddCustomAgentDialog(pal)
	}

	// 5. Command Palette (Ctrl+K / Cmd+K)
	if c.state.ShowCommandPalette {
		c.renderCommandPaletteModal(pal)
	}

	// 6. Compliance Confirmation Modal (single external node or upgrade batch migration)
	if c.state.PendingCompliance != nil {
		c.renderComplianceModal(pal)
	}

	// 7. Embedded-mode Active Borrowed Stream Close Guard
	if c.state.ShowCloseConfirm {
		c.renderCloseConfirmModal(pal)
	}
}

func (c *StudioController) renderLendingDrawerBody(pal emui.EmberPalette) {
	cfg := c.state.Config
	if c.br != nil {
		cfg = c.br.GetConfig()
		c.state.Config = cfg
	}
	snap := c.state.Snapshot

	ui.Column().FillWidth().Gap(12).Children(func() {
		ui.Column().FillWidth().Gap(5).Children(func() {
			ui.Text("出借模式").FontSize(11).Color(pal.TextSecondary)
			if next, ok := emui.SegmentedBar(pal, cfg.LendingMode, []emui.SegmentOption[config.LendingMode]{
				{ID: config.LendingModeLocked, Label: "锁定不借", HasDot: true, DotColor: pal.ZincBar},
				{ID: config.LendingModeSharedWithReserve, Label: "留底共享", HasDot: true, DotColor: pal.EmeraldBar},
				{ID: config.LendingModeExpiringOnly, Label: "临期共享", HasDot: true, DotColor: pal.AmberBar},
			}); ok && c.br != nil {
				modeStr := string(next)
				go func() {
					_ = c.br.PatchHostPolicy(emapp.HostPolicyPatch{LendingMode: &modeStr})
					if s, err := c.br.GetMeshSnapshot(); err == nil && s != nil {
						c.postLatestSnapshot(func() { c.ApplySnapshotOnUI(s) })
					}
				}()
			}
		})

		ui.Row().FillWidth().Pad(10).Radius(8).Items(ui.Center).Justify(ui.Between).
			Background(pal.SurfaceCard).Border(1, pal.BorderSubtle).
			Children(func() {
				ui.Column().Gap(2).Children(func() {
					ui.Text("主窗口保底水位").FontSize(11).Color(pal.TextPrimary)
					ui.Text("低于此余量自动拒绝外部借用").FontSize(10).Color(pal.TextMuted)
				})
				ui.Text(fmt.Sprintf("%.0f%%", cfg.ReservePrimaryPct)).FontSize(13).Mono().Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
			})

		activeCount := 0
		if snap != nil {
			activeCount = len(snap.ActiveStreams)
		}
		ui.Column().FillWidth().Pad(10).Gap(6).Radius(8).
			Background(pal.SurfaceCard).Border(1, pal.BorderSubtle).
			Children(func() {
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text("当前外部代跑流").FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
					ui.Text(fmt.Sprintf("%d / %d", activeCount, cfg.MaxConcurrentStreams)).FontSize(11).Mono().Color(pal.TextSecondary)
				})
				if snap != nil {
					for _, st := range snap.ActiveStreams {
						ui.Text(fmt.Sprintf("• %s (%s)", st.CallerName, st.Provider)).FontSize(10.5).Color(pal.TextMuted)
					}
				}
				if emui.SmallActionBtn(pal, "一键掐断外部借用并锁定", false, true, false).Clicked() && c.br != nil {
					go func() {
						_, _ = c.br.KillBorrowedStreams()
						if s, err := c.br.GetMeshSnapshot(); err == nil && s != nil {
							c.postLatestSnapshot(func() { c.ApplySnapshotOnUI(s) })
						}
					}()
				}
			})
	})
}

func (c *StudioController) renderSettingsDialog(pal emui.EmberPalette) {
	backdrop := ui.Column().Fill().Pad(28).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "设置弹窗遮罩")
	backdrop.Children(func() {
		ui.Column().Width(560).Height(560).Radius(12).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), "账号与网络设置窗口").
			Children(func() {
				ui.Row().FillWidth().Height(42).PadX(12).Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Row().Items(ui.Center).Gap(6).Children(func() {
						if emui.SmallActionBtn(pal, "订阅账号", c.state.SettingsTab == SettingsTabAccounts, false, false).Clicked() {
							c.openSettingsModal(SettingsTabAccounts)
						}
						if emui.SmallActionBtn(pal, "网络与配对", c.state.SettingsTab == SettingsTabNetwork, false, false).Clicked() {
							c.openSettingsModal(SettingsTabNetwork)
						}
					})
					if emui.ToolbarIconBtn(pal, emui.IconClose, 13, "关闭设置", false, false).Clicked() {
						c.state.ShowSettingsModal = false
					}
				})
				ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
				ui.Column().Grow(1).FillWidth().Children(func() {
					if c.settingsHost == nil {
						return
					}
					onClose := func() { c.state.ShowSettingsModal = false }
					if c.state.SettingsTab == SettingsTabAccounts {
						c.settingsHost.RenderAccounts(pal, onClose)
					} else {
						c.settingsHost.RenderNetwork(pal, onClose)
					}
				})
			})
	})
}

func (c *StudioController) renderNewProjectDialog(pal emui.EmberPalette) {
	backdrop := ui.Column().Fill().Pad(24).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "项目弹窗遮罩")
	backdrop.Children(func() {
		ui.Column().Width(440).Pad(16).Gap(10).Radius(12).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), "新建或导入本地项目").
			Children(func() {
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text("新建 / 导入本地项目").FontSize(13.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
					if emui.ToolbarIconBtn(pal, emui.IconClose, 13, "关闭项目弹窗", false, false).Clicked() {
						c.state.ShowNewProjectDlg = false
					}
				})

				if nextMode, ok := emui.SegmentedBar(pal, c.state.NewProjModeCreate, []emui.SegmentOption[bool]{
					{ID: false, Label: "导入已有本地目录"},
					{ID: true, Label: "新建本地项目"},
				}); ok {
					c.state.NewProjModeCreate = nextMode
				}

				if c.state.NewProjError != "" {
					emui.FeedbackBanner(pal, false, c.state.NewProjError, func() { c.state.NewProjError = "" })
				}

				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("项目名称（可选）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NewProjName, "项目名称输入框", "例如：embermesh").FillWidth().FontSize(11.5)
				})
				ui.Column().FillWidth().Gap(4).Children(func() {
					pathLabel := "本地目录绝对路径"
					if c.state.NewProjModeCreate {
						pathLabel = "父目录或新项目绝对路径"
					}
					ui.Text(pathLabel).FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NewProjPath, "项目路径输入框", `例如：D:\projects\my-app`).FillWidth().FontSize(11.5)
				})

				if c.state.NewProjModeCreate {
					ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
						gitToggle := emui.SmallActionBtn(pal, "初始化 Git 仓库", c.state.NewProjInitGit, false, false)
						if gitToggle.Clicked() {
							c.state.NewProjInitGit = !c.state.NewProjInitGit
						}
						if c.state.NewProjInitGit {
							ui.TextField(&c.state.NewProjBranch, "默认分支名", "main").Width(120).FontSize(11)
						}
					})
				}

				ui.Row().FillWidth().Justify(ui.End).Gap(8).PadTop(4).Children(func() {
					if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
						c.state.ShowNewProjectDlg = false
					}
					if emui.SmallActionBtn(pal, "确认添加", true, false, false).Clicked() {
						c.submitNewProject()
					}
				})
			})
	})
}

func (c *StudioController) renderAddCustomAgentDialog(pal emui.EmberPalette) {
	backdrop := ui.Column().Fill().Pad(24).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "自定义Agent弹窗遮罩")
	backdrop.Children(func() {
		ui.Column().Width(420).Pad(16).Gap(10).Radius(12).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), "接入自定义 ACP Agent").
			Children(func() {
				ui.Text("接入自定义 ACP Agent").FontSize(13.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
				if c.state.NewAgentError != "" {
					emui.FeedbackBanner(pal, false, c.state.NewAgentError, func() { c.state.NewAgentError = "" })
				}
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("显示名称").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NewAgentName, "ACP名称输入", "例如：OpenCode / Goose").FillWidth().FontSize(11.5)
				})
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("可执行命令").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NewAgentCommand, "ACP命令输入", "例如：opencode").FillWidth().FontSize(11.5)
				})
				ui.Column().FillWidth().Gap(4).Children(func() {
					ui.Text("启动参数（空格分隔）").FontSize(11).Color(pal.TextSecondary)
					ui.TextField(&c.state.NewAgentArgs, "ACP参数输入", "例如：acp").FillWidth().FontSize(11.5)
				})
				ui.Row().FillWidth().Justify(ui.End).Gap(8).PadTop(4).Children(func() {
					if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
						c.state.ShowAddAgentDlg = false
					}
					if emui.SmallActionBtn(pal, "添加至左侧栏", true, false, false).Clicked() {
						c.submitNewCustomAgent()
					}
				})
			})
	})
}

func (c *StudioController) renderCommandPaletteModal(pal emui.EmberPalette) {
	backdrop := ui.Column().Fill().Pad(48).Items(ui.Center).Background(pal.ModalBackdrop).
		Hit(ui.ID(), "命令面板遮罩")
	backdrop.Children(func() {
		ui.Column().Width(500).Pad(8).Radius(12).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Children(func() {
				command.View("命令面板", &c.cmdState).FillWidth().Height(300)
			})
	})
	if backdrop.Clicked() {
		c.state.ShowCommandPalette = false
	}
}

func (c *StudioController) renderComplianceModal(pal emui.EmberPalette) {
	req := c.state.PendingCompliance
	if req == nil {
		return
	}

	title := "切换至远端节点确认"
	desc := fmt.Sprintf("即将把本机推理请求经 WireGuard 端到端加密隧道转发至 %s。", req.SingleNode.Hostname)
	if req.IsBatch {
		title = "批量确认远端合规节点"
		desc = fmt.Sprintf("当前启用了自动路由策略，检测到 %d 台尚未确认的在线远端节点（%v）。确认后方可参与临期优先与自动转移候选。",
			len(req.NodeIDs), req.NodeIDs)
	}

	backdrop := ui.Column().Fill().Pad(24).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "合规确认遮罩")
	backdrop.Children(func() {
		ui.Column().Width(420).Pad(16).Gap(10).Radius(12).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), title).
			Children(func() {
				ui.Text(title).FontSize(13.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
				ui.Wrap(desc).FontSize(11.5).LineHeight(17).Color(pal.TextSecondary)
				ui.Column().FillWidth().Gap(4).PadLeft(4).Children(func() {
					for _, bullet := range []string{
						"• 代码文件读写与终端执行严格保留在本机；",
						"• 推理流量走内存流透传，对端零正文落盘；",
						"• 请确认当前工作区符合所在组织的数据合规策略。",
					} {
						ui.Wrap(bullet).FontSize(10.5).LineHeight(16).Color(pal.TextMuted)
					}
				})
				ui.Row().FillWidth().Justify(ui.End).Gap(8).PadTop(4).Children(func() {
					if emui.SmallActionBtn(pal, "取消", false, false, false).Clicked() {
						c.state.PendingCompliance = nil
					}
					confirmLbl := "确认切换"
					if req.IsBatch {
						confirmLbl = "全部确认"
					}
					if emui.SmallActionBtn(pal, confirmLbl, true, false, false).Clicked() {
						c.approveComplianceAsync(*req)
					}
				})
			})
	})
}

func (c *StudioController) renderCloseConfirmModal(pal emui.EmberPalette) {
	backdrop := ui.Column().Fill().Pad(24).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "关窗确认遮罩")
	backdrop.Children(func() {
		ui.Column().Width(400).Pad(16).Gap(10).Radius(12).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Children(func() {
				ui.Text("当前有外部搭子正在借用本机额度").FontSize(13.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
				ui.Wrap("Studio 当前运行于独立内核模式，关闭窗口将释放内核（若有后台托盘待命，约 1~3 秒接管期间在途请求会中断）。确认退出吗？").
					FontSize(11.5).LineHeight(17).Color(pal.TextSecondary)
				ui.Row().FillWidth().Justify(ui.End).Gap(8).PadTop(4).Children(func() {
					if emui.SmallActionBtn(pal, "保持运行", false, false, false).Clicked() {
						c.state.ShowCloseConfirm = false
						c.pendingAllow = nil
					}
					if emui.SmallActionBtn(pal, "确认关闭", false, true, false).Clicked() {
						c.state.ShowCloseConfirm = false
						allow := c.pendingAllow
						c.pendingAllow = nil
						c.persistLayoutPrefs()
						if allow != nil {
							allow()
						}
					}
				})
			})
	})
}
