package ui

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// renderComplianceModal renders the corporate code confidentiality confirmation overlay (PRD U-03 / V-UI-10).
func (c *Controller) renderComplianceModal(pal EmberPalette) {
	pending := c.state.PendingConfirm
	if pending == nil {
		return
	}

	roleDesc := "（你的远端设备）"
	if pending.Node.IsPartner {
		roleDesc = "（搭子设备）"
	}

	// Full-window modal backdrop blocking clicks underneath
	backdrop := ui.Column().Fill().Pad(18).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "合规确认遮罩")
	backdrop.Children(func() {
		ui.Column().FillWidth().Pad(16).Gap(10).Radius(14).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), "切换至远端节点确认").
			Children(func() {
				ui.Text("切换至远端节点确认").FontSize(13).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)

				targetDesc := "本机推理请求"
				if pending.Provider != "" {
					targetDesc = "本机 " + providerTabLabel(pending.Provider) + " 推理请求"
				}
				ui.Wrap("即将把" + targetDesc + "经端到端加密隧道转发至 " + pending.Node.Hostname + roleDesc + "。").
					FontSize(11).LineHeight(17).Color(pal.TextSecondary)

				ui.Column().FillWidth().Gap(5).PadLeft(4).Children(func() {
					bullets := []string{
						"• 文件读写与终端命令均保留在本机执行；",
						"• 推理上下文经 WireGuard 内存流透传，对端零正文落盘；",
						"• 请确认当前项目符合所在组织的数据合规要求。",
					}
					for _, line := range bullets {
						ui.Wrap(line).FontSize(10.5).LineHeight(16).Color(pal.TextMuted)
					}
				})

				ui.Row().FillWidth().Justify(ui.End).Gap(8).PadTop(4).Children(func() {
					cancelBtn := SmallActionBtn(pal, "取消", false, false, false)
					if cancelBtn.Clicked() {
						c.state.PendingConfirm = nil
					}
					confirmBtn := SmallActionBtn(pal, "确认切换", true, false, false)
					if confirmBtn.Clicked() {
						prov := pending.Provider
						unify := pending.ClearOverride
						mode := pending.Mode
						targetID := pending.Node.NodeID
						node := pending.Node
						c.state.PendingConfirm = nil
						if prov != "" {
							c.switchProviderNodeAsync(prov, mode, targetID, true, node)
						} else {
							c.switchNodeAsync(mode, targetID, true, node, unify)
						}
					}
				})
			})
	})
}
