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

// renderTopBar renders the prototype 42px 3-zone titlebar:
// Left: Brand Squircle + EmberMesh / Active Agent
// Center: Quiet Mesh Telemetry Pill (opens Ctrl+K Command Palette)
// Right: Sovereign Lending Capsule + Sidebar / Terminal / Diff Icon Toggles
func (c *StudioController) renderTopBar(pal emui.EmberPalette) {
	sp := c.studioPalette()
	leading, trailing := ui.TitlebarInsets()
	snap := c.state.Snapshot
	ag := c.state.activeAgent()

	ui.Row().FillWidth().Height(StudioTitlebarH).
		PadLeft(leading + 12).PadRight(trailing + 10).
		Items(ui.Center).Justify(ui.Between).Gap(8).
		Background(sp.BgRail).MovesWindow().
		Children(func() {
			// Left: Authentic EmberMesh Squircle + Agent breadcrumb
			ui.Row().Items(ui.Center).Gap(7).Shrink(0).Children(func() {
				ui.Row().Size(22, 22).Center().Radius(6).
					Background(sp.BrandSquircleBg).Border(1, sp.BrandSquircleBd).
					Children(func() {
						ui.Icon(pal.BrandIcon).Size(15, 15)
					})
				ui.Text("EmberMesh").FontSize(12.5).Weight(gfx.WeightSemibold).Color(sp.Ink1)
				ui.Text("/").FontSize(12).Color(sp.Ink4)
				ui.Text(ag.Name).FontSize(12.5).Weight(gfx.WeightMedium).Color(sp.Ink2)

				if c.state.BridgeMode == bridge.ModeDegraded {
					c.renderDegradedTakeoverPill(sp)
				}
				if snap != nil && len(snap.PendingComplianceNodeIDs) > 0 {
					c.renderPendingCompliancePill(sp, snap.PendingComplianceNodeIDs)
				}
			})

			// Center: Quiet Mesh Telemetry Pill (click -> Command Palette)
			c.renderCenterMeshPill(sp)

			// Right: Lending Sovereignty Capsule + 3 IDE Layout Toggles
			ui.Row().Items(ui.Center).Gap(4).Shrink(0).Children(func() {
				c.renderLendingCapsule(sp)
				ui.Row().Width(4)
				if studioGhostIconBtn(sp, IconPanelLeft, 15, "切换会话栏 (Ctrl+B)", c.state.SidebarOpen).Clicked() {
					c.state.SidebarOpen = !c.state.SidebarOpen
				}
				if studioGhostIconBtn(sp, IconPanelBottom, 15, "切换终端 (Ctrl+`)", c.state.TerminalOpen).Clicked() {
					c.state.TerminalOpen = !c.state.TerminalOpen
					c.persistLayoutPrefs()
				}
				if studioGhostIconBtn(sp, IconPanelRight, 15, "切换变更审查面板", c.state.DiffOpen).Clicked() {
					c.state.DiffOpen = !c.state.DiffOpen
					c.persistLayoutPrefs()
				}
			})
		})
}

func (c *StudioController) renderCenterMeshPill(sp StudioPalette) {
	snap := c.state.Snapshot
	onlineNodes := 1
	bestLatency := 0
	if snap != nil {
		for _, p := range snap.Peers {
			if p.Online {
				onlineNodes++
				if p.LatencyMs > 0 && (bestLatency == 0 || p.LatencyMs < bestLatency) {
					bestLatency = p.LatencyMs
				}
			}
		}
	}

	dotCol := sp.AccEmerald
	modeText := "Attach"
	switch c.state.BridgeMode {
	case bridge.ModeEmbedded:
		modeText = "Embedded"
	case bridge.ModeReconnecting:
		dotCol = sp.AccAmber
		modeText = "重连中"
	case bridge.ModeDegraded:
		dotCol = sp.AccRose
		modeText = "已断开"
	}

	meta := modeText
	if bestLatency > 0 {
		meta = fmt.Sprintf("P2P %dms · %s", bestLatency, modeText)
	}
	kbd := "Ctrl+K"
	if runtime.GOOS == "darwin" {
		kbd = "⌘K"
	}

	btn := ui.Row().Height(28).PadX(10).Radius(7).Items(ui.Center).Gap(8).
		Background(sp.BgPill).Border(1, sp.LineSubtle).
		Hit(ui.ID(), "打开命令面板").
		Tooltip("打开命令面板 (" + kbd + ")").
		Hover(ui.Look{}.Background(sp.BgActive))
	btn.Children(func() {
		ui.Row().Items(ui.Center).Gap(6).Children(func() {
			emui.StatusDot(6, dotCol)
			ui.Text(fmt.Sprintf("Mesh · %d 节点", onlineNodes)).FontSize(11.5).Color(sp.Ink1)
		})
		ui.Row().Width(1).Height(12).Background(sp.LineDefault)
		ui.Text(meta).FontSize(11.5).Mono().Color(sp.Ink3)
		ui.Row().PadX(6).PadY(1.5).Radius(4).Background(sp.BgCanvas).Border(1, sp.LineSubtle).Children(func() {
			ui.Text(kbd).FontSize(10).Mono().Color(sp.Ink3)
		})
	})
	if btn.Clicked() {
		c.openCommandPalette()
	}
}

func (c *StudioController) renderDegradedTakeoverPill(sp StudioPalette) {
	btn := ui.Row().Height(24).PadX(8).Radius(6).Items(ui.Center).Gap(5).
		Background(sp.TintRose).Border(1, sp.AccRose).
		Hit(ui.ID(), "进程内接管内核").
		Hover(ui.Look{}.Background(sp.BgActive))
	btn.Children(func() {
		emui.StatusDot(5.5, sp.AccRose)
		ui.Text("托盘已退出 · 接管内核").FontSize(10.5).Weight(gfx.WeightMedium).Color(sp.AccRose)
	})
	if btn.Clicked() {
		c.takeoverEmbeddedAsync()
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
		c.state.PendingCompliance = &ComplianceRequest{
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

	btn := ui.Row().Height(28).PadX(10).Radius(7).Items(ui.Center).Gap(7).
		Background(sp.BgPill).Border(1, sp.LineSubtle).
		Hit(ui.ID(), "本机出借主权").
		Tooltip("调整本机算力出借策略或一键掐断外部借用").
		Hover(ui.Look{}.Background(sp.BgActive))
	btn.Children(func() {
		emui.StatusDot(6, dotCol)
		ui.Text(label).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1)
		ui.Row().PadX(6).PadY(1).Radius(99).Background(sp.TintSky).Children(func() {
			ui.Text(fmt.Sprintf("%d/%d", activeStreams, maxStreams)).FontSize(10.5).Mono().Color(sp.AccSky)
		})
	})
	if btn.Clicked() {
		c.state.ShowLendingDrawer = !c.state.ShowLendingDrawer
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
