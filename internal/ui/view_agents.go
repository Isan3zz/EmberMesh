package ui

import (
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"embermesh/internal/agentcfg"
)

func (c *Controller) loadAgentSnippetsAsync() {
	go func() {
		list, err := c.svc.GetAgentConfigSnippets()
		c.postUI(func() {
			if err != nil {
				c.state.AgentStatusMsg = err.Error()
				c.state.AgentStatusOK = false
			} else {
				c.state.AgentSnippets = list
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) applyAgentConfigAsync(id string) {
	c.state.AgentStatusMsg = ""
	go func() {
		res, err := c.svc.ApplyAgentConfig(id)
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err != nil {
				c.state.AgentStatusMsg = "写入失败: " + err.Error()
				c.state.AgentStatusOK = false
			} else if res != nil {
				c.state.AgentStatusMsg = res.Message
				c.state.AgentStatusOK = true
			}
			if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) copyAgentSnippet(s agentcfg.AgentSnippet) {
	_ = vapp.SetClipboardText(s.Snippet)
	c.state.AgentCopiedID = s.ID
	c.postAfter(1800*time.Millisecond, func() {
		if c.state.AgentCopiedID == s.ID {
			c.state.AgentCopiedID = ""
			c.wake.Invalidate()
		}
	})
}

func (c *Controller) renderAgentsView(pal EmberPalette) {
	ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
		c.renderDrawerHeader(pal, "Agent 接入配置", func() {
			c.state.Drawer = DrawerNone
		})

		ui.Scroll().Grow(1).FillWidth().Children(func() {
			ui.Column().FillWidth().Pad(14).Gap(10).Children(func() {
				if c.state.AgentStatusMsg != "" {
					FeedbackBanner(pal, c.state.AgentStatusOK, c.state.AgentStatusMsg, func() {
						c.state.AgentStatusMsg = ""
					})
				}

				for _, item := range c.state.AgentSnippets {
					s := item
					isCopied := c.state.AgentCopiedID == s.ID
					ui.Column().FillWidth().Pad(11).Gap(8).Radius(11).
						Background(pal.SurfaceCard).Border(1, pal.BorderCard).
						Children(func() {
							ui.Row().FillWidth().Items(ui.Start).Justify(ui.Between).Gap(8).Children(func() {
								ui.Column().Grow(1).Gap(2).Children(func() {
									ui.Text(s.Name).FontSize(12).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
									ui.Wrap(s.Description).FontSize(10.5).LineHeight(15).Color(pal.TextMuted)
								})

								ui.Row().Shrink(0).Items(ui.Center).Gap(5).Children(func() {
									cpLbl := "复制"
									if isCopied {
										cpLbl = "已复制"
									}
									if SmallActionBtn(pal, cpLbl, false, false, false).Clicked() {
										c.copyAgentSnippet(s)
									}
									if s.CanAutoWrite {
										if SmallActionBtn(pal, "写入", true, false, false).Clicked() {
											c.applyAgentConfigAsync(s.ID)
										}
									}
								})
							})

							ui.Column().FillWidth().Pad(9).Radius(7).
								Background(pal.CodeBlockBg).Border(1, pal.BorderSubtle).
								Children(func() {
									ui.Wrap(s.Snippet).FillWidth().MonoFace(CodeMonoFace()).FontSize(10).LineHeight(15).Color(pal.TextSecondary)
								})
						})
				}
			})
		})
	})
}
