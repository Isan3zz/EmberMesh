package ui

import (
	"fmt"
	"runtime"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/config"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/bridge"
)

func (c *StudioController) renderTopBar(pal emui.EmberPalette) {
	leading, trailing := ui.TitlebarInsets()
	snap := c.state.Snapshot
	ag := c.state.activeAgent()

	ui.Row().FillWidth().Height(StudioTitlebarH).
		PadLeft(leading + 10).PadRight(trailing + 10).
		Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(pal.BgHeader).MovesWindow().
		Children(func() {
			// Left cluster: Brand + Active Agent badge + Bridge / Mesh pill
			ui.Row().Items(ui.Center).Gap(8).Shrink(0).Children(func() {
				ui.Icon(pal.BrandIcon).Size(16, 16)
				ui.Text(StudioWindowTitle).FontSize(12.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)

				ui.Row().PadX(6).PadY(2).Radius(5).Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
					Items(ui.Center).Gap(4).
					Children(func() {
						emui.StatusDot(6, ag.AccentColor(pal))
						ui.Text(ag.Name).FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextSecondary)
					})

				c.renderBridgePill(pal)

				if snap != nil && len(snap.PendingComplianceNodeIDs) > 0 {
					ids := snap.PendingComplianceNodeIDs
					badge := ui.Row().PadX(7).PadY(2.5).Radius(5).Items(ui.Center).Gap(5).
						Background(pal.AmberSoftBg).Border(1, pal.AmberBorder).
						Hit(ui.ID(), "待合规确认节点").
						Hover(ui.Look{}.Background(pal.SurfaceHover))
					badge.Children(func() {
						ui.Text(fmt.Sprintf("%d 台远端待确认", len(ids))).FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.AmberText)
					})
					if badge.Clicked() {
						c.state.PendingCompliance = &ComplianceRequest{
							IsBatch: true,
							NodeIDs: append([]string(nil), ids...),
						}
					}
				}
			})

			// Right cluster: Command Palette, Diff/Terminal toggles, Sovereign Lending capsule, Theme, Settings
			ui.Row().Items(ui.Center).Gap(5).Shrink(0).Children(func() {
				cmdShortcut := "Ctrl+K"
				if runtime.GOOS == "darwin" {
					cmdShortcut = "⌘K"
				}
				cmdBtn := ui.Row().Height(24).PadX(8).Radius(6).Items(ui.Center).Gap(5).
					Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
					Hit(ui.ID(), "打开命令面板").
					Hover(ui.Look{}.Background(pal.SurfaceHover))
				cmdBtn.Children(func() {
					ui.Text("命令").FontSize(10.5).Color(pal.TextSecondary)
					ui.Text(cmdShortcut).FontSize(10).Mono().Color(pal.TextMuted)
				})
				if cmdBtn.Clicked() {
					c.openCommandPalette()
				}

				diffBtn := emui.SmallActionBtn(pal, "Diff", c.state.DiffOpen, false, false)
				if diffBtn.Clicked() {
					c.state.DiffOpen = !c.state.DiffOpen
					c.persistLayoutPrefs()
				}

				termBtn := emui.SmallActionBtn(pal, "终端", c.state.TerminalOpen, false, false)
				if termBtn.Clicked() {
					c.state.TerminalOpen = !c.state.TerminalOpen
					c.persistLayoutPrefs()
				}

				c.renderLendingCapsule(pal)

				if emui.ToolbarIconBtn(pal, emui.ThemeIcon(c.state.Config.ThemeMode), 13, emui.ThemeTooltip(c.state.Config.ThemeMode), false, false).Clicked() {
					c.cycleThemeAsync()
				}
				if emui.ToolbarIconBtn(pal, emui.IconSliders, 13, "账号与网络设置", c.state.ShowSettingsModal, false).Clicked() {
					c.openSettingsModal(SettingsTabAccounts)
				}
			})
		})
}

func (c *StudioController) renderBridgePill(pal emui.EmberPalette) {
	dotCol := pal.EmeraldBar
	label := "已附着节点"
	switch c.state.BridgeMode {
	case bridge.ModeEmbedded:
		dotCol = pal.SkyDot
		label = "独立内核"
	case bridge.ModeReconnecting:
		dotCol = pal.AmberBar
		label = "重连托盘..."
	case bridge.ModeDegraded:
		dotCol = pal.RoseBar
		label = "后台托盘已退出"
	}

	ui.Row().PadX(7).PadY(2.5).Radius(5).Items(ui.Center).Gap(5).
		Background(pal.SurfaceSubtle).Border(1, pal.BorderSubtle).
		Children(func() {
			emui.StatusDot(6, dotCol)
			ui.Text(label).FontSize(10.5).Color(pal.TextSecondary)
			if c.state.BridgeMode == bridge.ModeDegraded {
				if emui.SmallActionBtn(pal, "进程内接管内核", true, false, false).Clicked() {
					c.takeoverEmbeddedAsync()
				}
			}
		})
}

func (c *StudioController) renderLendingCapsule(pal emui.EmberPalette) {
	snap := c.state.Snapshot
	mode := c.state.Config.LendingMode
	activeStreams := 0
	if snap != nil {
		activeStreams = len(snap.ActiveStreams)
		if snap.Self.Status != nil && snap.Self.Status.HostPolicy.LendingMode != "" {
			mode = config.LendingMode(snap.Self.Status.HostPolicy.LendingMode)
		}
	}

	dotCol := pal.ZincBar
	label := "已锁出借"
	bg := pal.SurfaceSubtle
	border := pal.BorderSubtle
	switch mode {
	case config.LendingModeSharedWithReserve:
		dotCol = pal.EmeraldBar
		label = "留底共享"
	case config.LendingModeExpiringOnly:
		dotCol = pal.AmberBar
		label = "临期共享"
	}
	if activeStreams > 0 {
		dotCol = pal.AmberBar
		label = fmt.Sprintf("代跑×%d", activeStreams)
		bg = pal.AmberSoftBg
		border = pal.AmberBorder
	}

	btn := ui.Row().Height(24).PadX(8).Radius(6).Items(ui.Center).Gap(5).
		Background(bg).Border(1, border).
		Hit(ui.ID(), "本机出借主权").
		Tooltip("调整本机算力出借策略或一键掐断外部借用").
		Hover(ui.Look{}.Background(pal.SurfaceHover))
	btn.Children(func() {
		emui.StatusDot(6, dotCol)
		ui.Text(label).FontSize(10.5).Weight(gfx.WeightMedium).Color(pal.TextSecondary)
	})
	if btn.Clicked() {
		c.state.ShowLendingDrawer = !c.state.ShowLendingDrawer
	}
}
