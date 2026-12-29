package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

type oauthProviderCard struct {
	ID    string
	Name  string
	Badge string
	Desc  string
}

var oauthProviders = [4]oauthProviderCard{
	{ID: "codex", Name: "OpenAI Codex", Badge: "推荐", Desc: "ChatGPT Plus / Pro"},
	{ID: "claude", Name: "Claude Code", Badge: "Anthropic", Desc: "Claude Pro / Max"},
	{ID: "gemini", Name: "Google Antigravity", Badge: "Google", Desc: "Gemini Pro / Ultra"},
	{ID: "copilot", Name: "GitHub Copilot", Badge: "GitHub", Desc: "Copilot Subscription"},
}

func (c *Controller) renderDrawerHeader(pal EmberPalette, title string, onBack func()) {
	if c.embeddedClose != nil {
		onBack = c.embeddedClose
	}
	ui.Row().FillWidth().Height(42).PadX(10).Items(ui.Center).Gap(6).
		Background(pal.BgHeader).MovesWindow().
		Children(func() {
			if ToolbarIconBtn(pal, IconChevronLeft, 15, "返回主面板", false, false).Clicked() {
				onBack()
			}
			ui.Text(title).FontSize(12.5).Weight(gfx.WeightSemibold).Color(pal.TextPrimary)
		})
	ui.Row().FillWidth().Height(1).Background(pal.BorderSubtle)
}

func (c *Controller) stopAccountsOAuthPoll() {
	if c.state.AccountsOAuthStop != nil {
		c.state.AccountsOAuthStop()
		c.state.AccountsOAuthStop = nil
	}
}

func (c *Controller) loadAccountsDataAsync() {
	go func() {
		creds, err1 := c.svc.ListLocalCredentials()
		detected, err2 := c.svc.DetectLocalCredentials()
		snap, _ := c.svc.GetMeshSnapshot()
		c.postUI(func() {
			if err1 != nil {
				c.state.AccountsMsg = err1.Error()
				c.state.AccountsMsgOK = false
			} else if err2 != nil {
				c.state.AccountsMsg = err2.Error()
				c.state.AccountsMsgOK = false
			}
			c.state.AccountsCreds = creds
			c.state.AccountsDetected = detected
			if snap != nil {
				c.applySnapshotOnUI(snap)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) startProviderOAuthAsync(providerID string) {
	if c.state.AccountsBusy {
		return
	}
	c.stopAccountsOAuthPoll()
	c.state.AccountsBusy = true
	c.state.AccountsMsg = ""
	c.state.AccountsOAuthStatus = ""
	go func() {
		res, err := c.svc.StartProviderOAuth(providerID, true)
		c.postUI(func() {
			c.state.AccountsBusy = false
			if err != nil {
				c.state.AccountsMsg = err.Error()
				c.state.AccountsMsgOK = false
				c.wake.Invalidate()
				return
			}
			if res != nil {
				c.state.AccountsOAuth = res
				if res.Flow == "device" || res.UserCode != "" {
					c.state.AccountsOAuthStatus = "请在浏览器中输入设备验证码完成授权"
				} else {
					c.state.AccountsOAuthStatus = "等待浏览器完成授权..."
				}
				c.startAccountsOAuthPoll(res.State, res.Provider)
			}
			c.wake.Invalidate()
		})
	}()
}

func (c *Controller) startAccountsOAuthPoll(stateToken, provider string) {
	c.stopAccountsOAuthPoll()
	if stateToken == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.state.AccountsOAuthStop = cancel

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		timeout := time.NewTimer(10 * time.Minute)
		defer timeout.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timeout.C:
				c.postUI(func() {
					c.stopAccountsOAuthPoll()
					c.state.AccountsOAuth = nil
					c.state.AccountsOAuthStatus = ""
					c.state.AccountsMsg = fmt.Sprintf("%s 授权超时（10 分钟未完成），请重新发起授权", provider)
					c.state.AccountsMsgOK = false
					c.wake.Invalidate()
				})
				return
			case <-ticker.C:
				res, err := c.svc.PollProviderOAuth(stateToken)
				if err != nil || res == nil {
					continue
				}
				if strings.EqualFold(res.Status, "ok") {
					c.postUI(func() {
						c.stopAccountsOAuthPoll()
						c.state.AccountsOAuth = nil
						c.state.AccountsOAuthStatus = ""
						c.state.AccountsCallbackURL = ""
						c.state.AccountsMsg = fmt.Sprintf("%s 凭证已保存至本机隔离目录", provider)
						c.state.AccountsMsgOK = true
						c.loadAccountsDataAsync()
					})
					return
				}
				if strings.EqualFold(res.Status, "error") {
					errText := res.Error
					if errText == "" {
						errText = "未知错误"
					}
					c.postUI(func() {
						c.stopAccountsOAuthPoll()
						c.state.AccountsOAuth = nil
						c.state.AccountsMsg = "授权失败: " + errText
						c.state.AccountsMsgOK = false
						c.wake.Invalidate()
					})
					return
				}
			}
		}
	}()
}

func (c *Controller) submitManualCallbackAsync() {
	oauth := c.state.AccountsOAuth
	cbURL := strings.TrimSpace(c.state.AccountsCallbackURL)
	if oauth == nil || cbURL == "" || c.state.AccountsBusy {
		return
	}
	c.state.AccountsBusy = true
	provider, st := oauth.Provider, oauth.State
	go func() {
		err := c.svc.SubmitProviderOAuthCallback(provider, st, cbURL)
		c.postUI(func() {
			c.state.AccountsBusy = false
			if err != nil && !strings.Contains(strings.ToLower(err.Error()), "already completed") {
				c.state.AccountsMsg = err.Error()
				c.state.AccountsMsgOK = false
				c.wake.Invalidate()
				return
			}
			c.stopAccountsOAuthPoll()
			c.state.AccountsCallbackURL = ""
			c.state.AccountsOAuth = nil
			c.state.AccountsOAuthStatus = ""
			c.state.AccountsMsg = "回调验证通过，凭证已保存至本机隔离目录"
			c.state.AccountsMsgOK = true
			c.loadAccountsDataAsync()
		})
	}()
}

func (c *Controller) syncLocalAuthsAsync(provider string) {
	if c.state.AccountsBusy {
		return
	}
	c.state.AccountsBusy = true
	c.state.AccountsMsg = ""
	go func() {
		synced, err := c.svc.SyncLocalCredentials(provider)
		c.postUI(func() {
			c.state.AccountsBusy = false
			if err != nil {
				c.state.AccountsMsg = err.Error()
				c.state.AccountsMsgOK = false
			} else if len(synced) == 0 {
				c.state.AccountsMsg = "未检测到可导入的本机已登录凭证"
				c.state.AccountsMsgOK = false
			} else {
				c.state.AccountsMsg = "已直接识别并同步：" + strings.Join(synced, "、")
				c.state.AccountsMsgOK = true
			}
			c.loadAccountsDataAsync()
		})
	}()
}

func (c *Controller) removeLocalCredAsync(name string) {
	if c.state.AccountsBusy {
		return
	}
	c.state.AccountsBusy = true
	go func() {
		err := c.svc.RemoveLocalCredential(name)
		c.postUI(func() {
			c.state.AccountsBusy = false
			if err != nil {
				c.state.AccountsMsg = err.Error()
				c.state.AccountsMsgOK = false
			}
			c.loadAccountsDataAsync()
		})
	}()
}

func (c *Controller) renderAccountsView(pal EmberPalette) {
	ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
		c.renderDrawerHeader(pal, "订阅凭证", func() {
			c.stopAccountsOAuthPoll()
			c.state.Drawer = DrawerNone
		})

		ui.Scroll().Grow(1).FillWidth().Children(func() {
			ui.Column().FillWidth().Pad(14).Gap(13).Children(func() {
				if c.state.AccountsMsg != "" {
					FeedbackBanner(pal, c.state.AccountsMsgOK, c.state.AccountsMsg, func() {
						c.state.AccountsMsg = ""
					})
				}

				// 1. Active OAuth Flow Box
				if oauth := c.state.AccountsOAuth; oauth != nil {
					ui.Column().FillWidth().Pad(11).Gap(9).Radius(11).
						Background(pal.SurfaceCard).Border(1, pal.BorderActive).
						Children(func() {
							ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
								ui.Row().Grow(1).Items(ui.Center).Gap(6).Children(func() {
									StatusDot(6, pal.AmberBar)
									ui.Text(c.state.AccountsOAuthStatus).Grow(1).FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
								})
								urlLbl := "复制链接"
								if c.state.AccountsCopiedURL {
									urlLbl = "已复制"
								}
								if SmallActionBtn(pal, urlLbl, false, false, false).Clicked() {
									_ = vapp.SetClipboardText(oauth.URL)
									c.state.AccountsCopiedURL = true
									c.postAfter(1500*time.Millisecond, func() {
										c.state.AccountsCopiedURL = false
										c.wake.Invalidate()
									})
								}
							})

							if oauth.UserCode != "" {
								ui.Row().FillWidth().PadX(10).PadY(8).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(8).
									Background(pal.AmberSoftBg).Border(1, pal.AmberBorder).
									Children(func() {
										ui.Column().Gap(2).Children(func() {
											ui.Text("GitHub 设备验证码").FontSize(10).Color(pal.TextSecondary)
											ui.Text(oauth.UserCode).FontSize(15).MonoFace(CodeMonoFace()).Weight(gfx.WeightSemibold).Color(pal.AmberText)
										})
										codeLbl := "复制验证码"
										if c.state.AccountsCopiedCode {
											codeLbl = "已复制"
										}
										if SmallActionBtn(pal, codeLbl, true, false, false).Clicked() {
											_ = vapp.SetClipboardText(oauth.UserCode)
											c.state.AccountsCopiedCode = true
											c.postAfter(1500*time.Millisecond, func() {
												c.state.AccountsCopiedCode = false
												c.wake.Invalidate()
											})
										}
									})
							}

							if oauth.Flow != "device" {
								ui.Wrap("若隐私浏览器未自动触发本地回调，可在此粘贴跳转后的完整回调 URL：").
									FontSize(10.5).Color(pal.TextMuted)
								ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
									ui.TextField(&c.state.AccountsCallbackURL, "回调 URL", "http://localhost:1455/auth/callback?...").
										Grow(1).MonoFace(CodeMonoFace()).FontSize(11)
									canSubmit := !c.state.AccountsBusy && strings.TrimSpace(c.state.AccountsCallbackURL) != ""
									if SmallActionBtn(pal, "提交", true, false, !canSubmit).Clicked() {
										c.submitManualCallbackAsync()
									}
								})
							}
						})
				}

				// 2. Auto-Detected Local Signed-In Client Accounts
				detected := c.state.AccountsDetected
				ui.Column().FillWidth().Gap(7).Children(func() {
					ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
						ui.Text(fmt.Sprintf("本机已登录账号 (%d)", len(detected))).
							FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextMuted)

						ui.Row().Items(ui.Center).Gap(8).Children(func() {
							scanBtn := ui.Row().PadX(5).PadY(2).Items(ui.Center).Gap(3).Radius(4).
								Hit(ui.ID(), "扫描本机账号").Hover(ui.Look{}.Background(pal.SurfaceHover))
							scanBtn.Children(func() {
								ui.Icon(IconRefresh).Size(11, 11).Color(pal.TextMuted)
								ui.Text("扫描").FontSize(11).Color(pal.TextMuted).
									StateFrom(scanBtn).Hover(ui.Look{}.Color(pal.TextPrimary))
							})
							if scanBtn.Clicked() && !c.state.AccountsBusy {
								c.loadAccountsDataAsync()
							}

							if len(detected) > 0 {
								syncAllBtn := ui.Row().PadX(5).PadY(2).Items(ui.Center).Radius(4).
									Hit(ui.ID(), "全部同步").Hover(ui.Look{}.Background(pal.SurfaceHover))
								syncAllBtn.Children(func() {
									ui.Text("全部同步").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
								})
								if syncAllBtn.Clicked() && !c.state.AccountsBusy {
									c.syncLocalAuthsAsync("all")
								}
							}
						})
					})

					if len(detected) == 0 {
						ui.Column().FillWidth().Pad(10).Radius(10).
							Background(pal.SurfaceCard).Border(1, pal.BorderCard).
							Children(func() {
								ui.Wrap("未检测到本机已登录的 Antigravity / Codex / Claude Code 凭证，可使用下方浏览器授权添加。").
									FontSize(11).LineHeight(16).Color(pal.TextMuted)
							})
					} else {
						for _, item := range detected {
							det := item
							ui.Row().FillWidth().PadX(10).PadY(8).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(10).
								Background(pal.SurfaceCard).Border(1, pal.BorderCard).
								Children(func() {
									ui.Column().Grow(1).Gap(2).Children(func() {
										ui.Row().Items(ui.Center).Gap(5).Children(func() {
											ui.Text(det.ClientName).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
											if det.AlreadyImported {
												ui.Row().PadX(5).PadY(1).Radius(4).Background(pal.EmeraldSoftBg).Shrink(0).Children(func() {
													ui.Text("已同步").FontSize(9.5).Color(pal.EmeraldText)
												})
											}
										})
										ui.Text(det.AccountHint + " · " + det.Source).FontSize(10.5).Color(pal.TextMuted).Ellipsis()
									})

									btnLbl := "一键导入"
									if det.AlreadyImported {
										btnLbl = "重新同步"
									}
									if SmallActionBtn(pal, btnLbl, !det.AlreadyImported, false, c.state.AccountsBusy).Clicked() {
										c.syncLocalAuthsAsync(det.Provider)
									}
								})
						}
					}
				})

				// 3. 2x2 Browser OAuth Provider Grid
				ui.Column().FillWidth().Gap(7).Children(func() {
					ui.Text("浏览器授权添加 / 切换其他账号").FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextMuted)
					for rowIdx := 0; rowIdx < 2; rowIdx++ {
						rBase := rowIdx * 2
						ui.Row().FillWidth().Gap(8).Children(func() {
							for colIdx := 0; colIdx < 2; colIdx++ {
								p := oauthProviders[rBase+colIdx]
								card := ui.Column().Grow(1).Basis(0).Pad(9).Gap(4).Radius(10).
									Background(pal.SurfaceCard).Border(1, pal.BorderCard).
									Hit(ui.ID(), "授权 "+p.Name).
									Hover(ui.Look{}.Background(pal.SurfaceHover).Border(pal.BorderActive))
								if c.state.AccountsBusy {
									card.Opacity(0.5)
								}
								card.Children(func() {
									ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(4).Children(func() {
										ui.Text(p.Name).Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary).Ellipsis()
										ui.Row().PadX(4).PadY(1).Radius(4).Background(pal.SurfaceHover).Shrink(0).Children(func() {
											ui.Text(p.Badge).FontSize(9.5).Color(pal.TextMuted)
										})
									})
									ui.Text(p.Desc).FontSize(10).Color(pal.TextMuted).Ellipsis()
								})
								if card.Clicked() && !c.state.AccountsBusy {
									c.startProviderOAuthAsync(p.ID)
								}
							}
						})
					}
				})

				// 4. Managed Local Credentials
				creds := c.state.AccountsCreds
				ui.Column().FillWidth().Gap(7).Children(func() {
					ui.Text(fmt.Sprintf("本机已托管 (%d)", len(creds))).
						FontSize(11).Weight(gfx.WeightMedium).Color(pal.TextMuted)

					if len(creds) == 0 {
						ui.Row().FillWidth().Pad(11).Gap(8).Items(ui.Start).Radius(10).
							Background(pal.SurfaceCard).Border(1, pal.BorderCard).
							Children(func() {
								ui.Icon(IconShield).Size(14, 14).Color(pal.TextMuted).Shrink(0).MarginTop(2)
								ui.Wrap("当前为零落盘无号模式。本机不保存任何账号 Token，可直接借用远端主力机算力；凭证仅保存在本机隔离目录，永不跨设备同步。").
									Grow(1).FontSize(10.5).LineHeight(16).Color(pal.TextSecondary)
							})
					} else {
						for _, cred := range creds {
							cr := cred
							ident := cr.Email
							if ident == "" {
								ident = cr.FileName
							}
							if ident == "" {
								ident = cr.ID
							}
							removeKey := cr.FileName
							if removeKey == "" {
								removeKey = cr.ID
							}
							ui.Row().FillWidth().PadX(10).PadY(8).Items(ui.Center).Justify(ui.Between).Gap(8).Radius(10).
								Background(pal.SurfaceCard).Border(1, pal.BorderCard).
								Children(func() {
									ui.Column().Grow(1).Gap(2).Children(func() {
										ui.Row().Items(ui.Center).Gap(5).Children(func() {
											ui.Text(strings.ToUpper(cr.Provider)).FontSize(11.5).Weight(gfx.WeightMedium).Color(pal.TextPrimary)
											if cr.PlanType != "" {
												ui.Row().PadX(5).PadY(1).Radius(4).Background(pal.SurfaceHover).Children(func() {
													ui.Text(cr.PlanType).FontSize(9.5).Color(pal.TextSecondary)
												})
											}
										})
										ui.Text(ident).FontSize(10.5).Color(pal.TextMuted).Ellipsis()
									})
									if SmallActionBtn(pal, "移除", false, true, c.state.AccountsBusy).Clicked() {
										c.removeLocalCredAsync(removeKey)
									}
								})
						}
					}
				})
			})
		})
	})
}
