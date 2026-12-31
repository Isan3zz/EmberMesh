package ui

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/config"
	emui "embermesh/internal/ui"
)

// renderTopBar renders the prototype 42px 3-zone titlebar:
// Left: Brand Squircle + EmberMesh / Active Agent
// Center: Quiet Mesh Telemetry Pill (opens Network & Peer Pairing settings)
// Right: Sovereign Lending Capsule + Sidebar / Terminal / Diff Icon Toggles
func (c *StudioController) renderTopBar(pal emui.EmberPalette) {
	sp := c.studioPalette()
	leading, trailing := ui.TitlebarInsets()
	snap := c.state.Snapshot
	breadcrumb := "未启用 Agent"
	if c.state.hasEnabledAgents() {
		breadcrumb = c.state.activeAgent().Name
	}

	ui.Row().FillWidth().Height(StudioTitlebarH).
		PadLeft(leading + 12).PadRight(trailing + 10).
		Items(ui.Center).Gap(8).
		Background(sp.BgRail).MovesWindow().
		Children(func() {
			// Left: Authentic EmberMesh Squircle + Agent breadcrumb (1fr)
			ui.Row().Basis(0).Grow(1).Items(ui.Center).Gap(7).Clip().Children(func() {
				ui.Row().Size(22, 22).Center().Shrink(0).Radius(6).
					Background(sp.BrandSquircleBg).Border(1, sp.BrandSquircleBd).
					Children(func() {
						ui.Icon(pal.BrandIcon).Size(15, 15)
					})
				ui.Text("EmberMesh").FontSize(12.5).Weight(gfx.WeightSemibold).Color(sp.Ink1)
				ui.Text("/").FontSize(12.5).Color(sp.Ink4)
				ui.Text(breadcrumb).FontSize(12.5).Weight(gfx.WeightMedium).Color(sp.Ink2)

				if snap != nil && len(snap.PendingComplianceNodeIDs) > 0 {
					c.renderPendingCompliancePill(sp, snap.PendingComplianceNodeIDs)
				}
			})

			// Center: Quiet Mesh Telemetry Pill (click -> Command Palette)
			c.renderCenterMeshPill(sp)

			// Right: Lending Sovereignty Capsule + Shell Switch + 3 IDE Layout Toggles (1fr)
			ui.Row().Basis(0).Grow(1).Items(ui.Center).Justify(ui.End).Gap(4).Children(func() {
				c.renderLendingCapsule(sp)
				ui.Row().Width(4)
				if c.hooks.OnSwitchToDashboard != nil {
					if studioGhostIconBtn(sp, emui.IconPip, 14.5, "切换至极简仪表盘", false).Clicked() {
						c.hooks.OnSwitchToDashboard()
					}
				}
				if studioGhostIconBtn(sp, emui.IconPanelLeft, 15, "切换会话栏 (Ctrl+B)", c.state.Panels.SidebarOpen).Clicked() {
					c.state.Panels.SidebarOpen = !c.state.Panels.SidebarOpen
				}
				if studioGhostIconBtn(sp, emui.IconPanelBottom, 15, "切换终端 (Ctrl+`)", c.state.Panels.TerminalOpen).Clicked() {
					c.state.Panels.TerminalOpen = !c.state.Panels.TerminalOpen
					c.persistLayoutPrefs()
				}
				if studioGhostIconBtn(sp, emui.IconPanelRight, 15, "切换右侧工作区面板（变更 / 文件 / 搜索）", c.state.Panels.DiffOpen).Clicked() {
					c.state.Panels.DiffOpen = !c.state.Panels.DiffOpen
					c.persistLayoutPrefs()
				}
			})
		})
}

func (c *StudioController) renderCenterMeshPill(sp StudioPalette) {
	snap := c.state.Snapshot
	running := snap != nil && snap.MeshState == "Running"
	onlinePeers := 0
	bestLatency := 0
	if running {
		for _, p := range snap.Peers {
			if p.Online && !p.IsSelf {
				onlinePeers++
				if p.LatencyMs > 0 && (bestLatency == 0 || p.LatencyMs < bestLatency) {
					bestLatency = p.LatencyMs
				}
			}
		}
	}

	dotCol := sp.AccAmber
	label := "未连接远程 · 点击组网"
	meta := ""
	if running {
		dotCol = sp.AccEmerald
		if onlinePeers == 0 {
			label = "本机已组网 · + 连接远程"
		} else {
			label = fmt.Sprintf("已连 %d 台远程", onlinePeers)
			if bestLatency > 0 {
				meta = fmt.Sprintf("%dms", bestLatency)
			}
		}
	}

	btn := ui.Row().Height(28).PadX(10).Radius(7).Items(ui.Center).Gap(7).Shrink(0).
		Hit(ui.ID(), "打开网络与节点配对设置").
		Tooltip("查看组网状态与远程设备连接").
		Hover(ui.Look{}.Background(sp.BgHover))
	btn.Children(func() {
		ui.Row().Items(ui.Center).Gap(6).Children(func() {
			emui.StatusDot(6, dotCol)
			ui.Text(label).FontSize(11.5).Color(sp.Ink2)
		})
		if meta != "" {
			ui.Text("·").FontSize(11.5).Color(sp.Ink4)
			ui.Text(meta).FontSize(11.5).Color(sp.Ink3)
		}
	})
	if btn.Clicked() {
		c.openSettingsModal(SettingsTabNetwork)
	}
}

func (c *StudioController) renderPendingCompliancePill(sp StudioPalette, ids []string) {
	btn := ui.Row().Height(24).PadX(8).Radius(6).Items(ui.Center).Gap(5).
		Background(sp.TintAmber).Border(1, sp.AccAmber).
		Hit(ui.ID(), "待合规确认节点").
		Hover(ui.Look{}.Background(sp.BgActive))
	btn.Children(func() {
		emui.StatusDot(5.5, sp.AccAmber)
		ui.Text(fmt.Sprintf("%d 台远端待确认", len(ids))).FontSize(10.5).Weight(gfx.WeightMedium).Color(sp.AccAmber)
	})
	if btn.Clicked() {
		c.state.Overlays.PendingCompliance = &ComplianceRequest{
			IsBatch: true,
			NodeIDs: append([]string(nil), ids...),
		}
	}
}

func (c *StudioController) renderLendingCapsule(sp StudioPalette) {
	snap := c.state.Snapshot
	mode := c.state.Config.LendingMode
	reserve := c.state.Config.ReservePrimaryPct
	maxStreams := c.state.Config.MaxConcurrentStreams
	if maxStreams <= 0 {
		maxStreams = 2
	}
	activeStreams := 0
	if snap != nil {
		activeStreams = len(snap.ActiveStreams)
		if snap.Self.Status != nil && snap.Self.Status.HostPolicy.LendingMode != "" {
			mode = config.LendingMode(snap.Self.Status.HostPolicy.LendingMode)
		}
	}

	dotCol := sp.Ink3
	label := "已锁出借"
	switch mode {
	case config.LendingModeSharedWithReserve:
		dotCol = sp.AccSky
		label = fmt.Sprintf("出借 · 留%.0f%%", reserve)
	case config.LendingModeExpiringOnly:
		dotCol = sp.AccAmber
		label = "仅借临期"
	}
	if activeStreams > 0 {
		dotCol = sp.AccSky
	}

	btn := ui.Row().Height(28).PadX(9).Radius(7).Items(ui.Center).Gap(6).
		Hit(ui.ID(), "本机出借主权").
		Tooltip("调整本机算力出借策略或一键掐断外部借用").
		Hover(ui.Look{}.Background(sp.BgHover))
	btn.Children(func() {
		emui.StatusDot(6, dotCol)
		ui.Text(label).FontSize(11.5).Color(sp.Ink2)
		if activeStreams > 0 {
			ui.Text(fmt.Sprintf("%d/%d", activeStreams, maxStreams)).FontSize(11.5).Color(sp.AccSky)
		}
	})
	if btn.Clicked() {
		c.state.Overlays.ShowLendingDrawer = !c.state.Overlays.ShowLendingDrawer
	}
}

func studioGhostIconBtn(sp StudioPalette, icon gfx.Icon, size float32, tip string, active bool) ui.Box {
	fg := sp.Ink2
	if active {
		fg = sp.Ink1
	}
	btn := ui.Row().Size(28, 28).Center().Radius(7).
		Hit(ui.ID(), tip).
		Tooltip(tip).
		Hover(ui.Look{}.Background(sp.BgHover))
	if active {
		btn.Background(sp.BgActive)
	}
	btn.Children(func() {
		ui.Icon(icon).Size(size, size).Color(fg)
	})
	return btn
}
