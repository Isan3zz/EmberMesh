package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

var agentMgrOAuthPollInterval = time.Second

var curatedAgentAccentHexes = []string{
	"#D97757",
	"#10A37F",
	"#3B82F6",
	"#8B5CF6",
	"#EC4899",
	"#D97706",
	"#06B6D4",
	"#64748B",
}

type agentAccountReadiness uint8

const (
	agentAcctUnlogged agentAccountReadiness = iota
	agentAcctDetected
	agentAcctReady
)

func (c *StudioController) agentMgrSelectedPtr(kind string) *bool {
	if c.state.AgentMgr.Selected == nil {
		c.state.AgentMgr.Selected = make(map[string]*bool)
	}
	ptr, ok := c.state.AgentMgr.Selected[kind]
	if !ok || ptr == nil {
		v := false
		ptr = &v
		c.state.AgentMgr.Selected[kind] = ptr
	}
	return ptr
}

func (c *StudioController) openAgentManagerModal() {
	c.closeThreadMenu()
	c.closeComputePopover()
	c.state.RenamingThreadID = ""
	c.state.ShowPermissionPopover = false
	c.state.ShowProjectMenu = false
	c.state.ShowBranchMenu = false

	m := &c.state.AgentMgr
	c.stopAgentManagerOAuthPoll()
	c.stopAgentManagerCopyTimers()
	m.ErrorText = ""
	m.NoticeText = ""
	m.OAuth = nil
	m.OAuthStatus = ""
	m.OAuthCallbackURL = ""
	m.OAuthCopiedURL = false
	m.OAuthCopiedCode = false
	m.ShowCustomACPForm = false
	m.ColorDlgOpen = false
	c.state.NewAgentError = ""

	if c.state.AgentRailInitialized {
		for _, ag := range c.state.allAgents() {
			*c.agentMgrSelectedPtr(ag.Kind) = c.state.isAgentEnabled(ag.Kind)
		}
		m.SelectionInited = true
	} else {
		for _, ag := range c.state.allAgents() {
			*c.agentMgrSelectedPtr(ag.Kind) = false
		}
		m.SelectionInited = false
	}

	c.state.ShowAddAgentDlg = true
	c.scanAgentManagerAsync()
}

func (c *StudioController) closeAgentManagerModal() {
	c.stopAgentManagerOAuthPoll()
	c.stopAgentManagerCopyTimers()
	m := &c.state.AgentMgr
	m.ScanSeq++
	m.Scanning = false
	m.BusyAction = false
	m.OAuth = nil
	m.OAuthStatus = ""
	m.OAuthCallbackURL = ""
	m.OAuthCopiedURL = false
	m.OAuthCopiedCode = false
	m.ColorDlgOpen = false
	m.ShowCustomACPForm = false
	c.state.ShowAddAgentDlg = false
}

func (c *StudioController) stopAgentManagerOAuthPoll() {
	c.oauthMu.Lock()
	stop := c.oauthStop
	c.oauthStop = nil
	c.oauthMu.Unlock()
	if stop != nil {
		stop()
	}
}

func (c *StudioController) stopAgentManagerCopyTimers() {
	c.oauthMu.Lock()
	if c.oauthCopyURLTimer != nil {
		c.oauthCopyURLTimer.Stop()
		c.oauthCopyURLTimer = nil
	}
	if c.oauthCopyCodeTimer != nil {
		c.oauthCopyCodeTimer.Stop()
		c.oauthCopyCodeTimer = nil
	}
	c.oauthMu.Unlock()
}

func (c *StudioController) armOAuthCopyURLReset() {
	c.oauthMu.Lock()
	if c.oauthCopyURLTimer != nil {
		c.oauthCopyURLTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(1500*time.Millisecond, func() {
		c.oauthMu.Lock()
		if c.oauthCopyURLTimer == timer {
			c.oauthCopyURLTimer = nil
		}
		c.oauthMu.Unlock()
		c.postUI(func() { c.state.AgentMgr.OAuthCopiedURL = false })
	})
	c.oauthCopyURLTimer = timer
	c.oauthMu.Unlock()
}

func (c *StudioController) armOAuthCopyCodeReset() {
	c.oauthMu.Lock()
	if c.oauthCopyCodeTimer != nil {
		c.oauthCopyCodeTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(1500*time.Millisecond, func() {
		c.oauthMu.Lock()
		if c.oauthCopyCodeTimer == timer {
			c.oauthCopyCodeTimer = nil
		}
		c.oauthMu.Unlock()
		c.postUI(func() { c.state.AgentMgr.OAuthCopiedCode = false })
	})
	c.oauthCopyCodeTimer = timer
	c.oauthMu.Unlock()
}

func (c *StudioController) scanAgentManagerAsync() {
	m := &c.state.AgentMgr
	m.ScanSeq++
	seq := m.ScanSeq
	m.Scanning = true
	m.ErrorText = ""
	detectFn := c.hooks.DetectAgents
	br := c.br

	go func() {
		var (
			wg       sync.WaitGroup
			statuses map[string]harness.BinaryStatus
			creds    []cpa.CredentialSummary
			detected []cpa.DetectedLocalAuth
			snap     *emapp.MeshSnapshot
		)

		if detectFn != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				statuses = detectFn()
			}()
		}
		if br != nil {
			wg.Add(3)
			go func() {
				defer wg.Done()
				creds, _ = br.ListLocalCredentials()
			}()
			go func() {
				defer wg.Done()
				detected, _ = br.DetectLocalCredentials()
			}()
			go func() {
				defer wg.Done()
				snap, _ = br.GetMeshSnapshot()
			}()
		}
		wg.Wait()

		c.postUI(func() {
			if !c.state.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
				return
			}
			c.state.AgentMgr.Scanning = false
			if statuses == nil {
				statuses = make(map[string]harness.BinaryStatus)
			}
			c.state.AgentMgr.BinaryStatuses = statuses
			c.state.AgentMgr.LocalCreds = creds
			c.state.AgentMgr.DetectedAuths = detected
			if snap != nil {
				c.ApplySnapshotOnUI(snap)
			}
			if !c.state.AgentRailInitialized && !c.state.AgentMgr.SelectionInited {
				c.state.AgentMgr.SelectionInited = true
				for _, ag := range BuiltinAgents() {
					st := statuses[ag.Kind]
					*c.agentMgrSelectedPtr(ag.Kind) = st.Available
				}
			}
		})
	}()
}

func (c *StudioController) refreshAgentManagerAccountsAsync(notice string, noticeOK bool) {
	br := c.br
	if br == nil {
		return
	}
	seq := c.state.AgentMgr.ScanSeq
	go func() {
		var (
			wg       sync.WaitGroup
			creds    []cpa.CredentialSummary
			detected []cpa.DetectedLocalAuth
			snap     *emapp.MeshSnapshot
		)
		wg.Add(3)
		go func() {
			defer wg.Done()
			creds, _ = br.ListLocalCredentials()
		}()
		go func() {
			defer wg.Done()
			detected, _ = br.DetectLocalCredentials()
		}()
		go func() {
			defer wg.Done()
			snap, _ = br.GetMeshSnapshot()
		}()
		wg.Wait()

		c.postUI(func() {
			if !c.state.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
				return
			}
			c.state.AgentMgr.LocalCreds = creds
			c.state.AgentMgr.DetectedAuths = detected
			if snap != nil {
				c.ApplySnapshotOnUI(snap)
			}
			if notice != "" {
				c.state.AgentMgr.NoticeText = notice
				c.state.AgentMgr.NoticeOK = noticeOK
			}
		})
	}()
}

func (c *StudioController) isAgentInstalledInManager(ag AgentDescriptor) bool {
	if ag.IsCustom {
		return true
	}
	st, ok := c.state.AgentMgr.BinaryStatuses[ag.Kind]
	return ok && st.Available
}

func (c *StudioController) agentAccountStatusInManager(ag AgentDescriptor) (agentAccountReadiness, string) {
	if ag.IsCustom {
		if ag.CustomConfig != nil {
			cmdLine := strings.TrimSpace(ag.CustomConfig.Command)
			if len(ag.CustomConfig.Args) > 0 {
				cmdLine += " " + strings.Join(ag.CustomConfig.Args, " ")
			}
			if cmdLine != "" {
				return agentAcctReady, "自定义 ACP · " + cmdLine
			}
		}
		return agentAcctReady, "自定义 ACP 命令已就绪"
	}

	want := config.NormalizeProviderKey(ag.ProviderKey)
	for _, cred := range c.state.AgentMgr.LocalCreds {
		if cred.Disabled || cred.Unavailable {
			continue
		}
		if config.NormalizeProviderKey(cred.Provider) != want {
			continue
		}
		ident := strings.TrimSpace(cred.Email)
		if ident == "" {
			ident = strings.TrimSpace(cred.Label)
		}
		if ident != "" {
			return agentAcctReady, "本机账号已托管 · " + ident
		}
		return agentAcctReady, "本机账号已托管"
	}

	if snap := c.state.Snapshot; snap != nil {
		for _, peer := range snap.Peers {
			if peer.IsSelf || !peer.Online || !peer.IsApproved || peer.Status == nil {
				continue
			}
			for _, p := range peer.Status.Providers {
				if quota.CanonicalProvider(p.Provider) == want && p.AvailableForCaller {
					return agentAcctReady, "远端网格可用 · " + nodeDisplayName(peer, snap.NodeAliases)
				}
			}
		}
	}

	for _, det := range c.state.AgentMgr.DetectedAuths {
		if config.NormalizeProviderKey(det.Provider) != want {
			continue
		}
		if hint := strings.TrimSpace(det.AccountHint); hint != "" {
			return agentAcctDetected, "检测到本机 CLI 登录 · " + hint
		}
		return agentAcctDetected, "检测到本机 CLI 已登录，点击同步"
	}

	return agentAcctUnlogged, "未登录订阅账号，点击右侧登录"
}

func (c *StudioController) syncAgentAccountAsync(ag AgentDescriptor) {
	if c.br == nil || c.state.AgentMgr.BusyAction {
		return
	}
	m := &c.state.AgentMgr
	seq := m.ScanSeq
	m.BusyAction = true
	m.ErrorText = ""
	m.NoticeText = ""
	providerKey := ag.ProviderKey
	br := c.br

	go func() {
		synced, err := br.SyncLocalCredentials(providerKey)
		creds, _ := br.ListLocalCredentials()
		detected, _ := br.DetectLocalCredentials()
		snap, _ := br.GetMeshSnapshot()
		c.postUI(func() {
			if !c.state.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
				return
			}
			c.state.AgentMgr.BusyAction = false
			c.state.AgentMgr.LocalCreds = creds
			c.state.AgentMgr.DetectedAuths = detected
			if snap != nil {
				c.ApplySnapshotOnUI(snap)
			}
			if err != nil {
				c.state.AgentMgr.ErrorText = err.Error()
				return
			}
			ready, _ := c.agentAccountStatusInManager(ag)
			if len(synced) == 0 && ready != agentAcctReady {
				c.state.AgentMgr.ErrorText = fmt.Sprintf("未检测到可导入的「%s」本机登录凭证，请改用浏览器登录", ag.Name)
				return
			}
			c.state.AgentMgr.NoticeText = fmt.Sprintf("已完成「%s」账号同步", ag.Name)
			c.state.AgentMgr.NoticeOK = true
		})
	}()
}

func (c *StudioController) startAgentOAuthAsync(ag AgentDescriptor) {
	if c.br == nil || c.state.AgentMgr.BusyAction {
		return
	}
	c.stopAgentManagerOAuthPoll()
	m := &c.state.AgentMgr
	seq := m.ScanSeq
	m.BusyAction = true
	m.ErrorText = ""
	m.NoticeText = ""
	providerKey := ag.ProviderKey
	br := c.br

	go func() {
		res, err := br.StartProviderOAuth(providerKey, true)
		c.postUI(func() {
			if !c.state.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
				return
			}
			c.state.AgentMgr.BusyAction = false
			if err != nil {
				c.state.AgentMgr.ErrorText = err.Error()
				return
			}
			if res == nil {
				c.state.AgentMgr.ErrorText = "未能启动浏览器授权流程"
				return
			}
			c.state.AgentMgr.OAuth = res
			c.state.AgentMgr.OAuthCallbackURL = ""
			if res.Flow == "device" || res.UserCode != "" {
				c.state.AgentMgr.OAuthStatus = fmt.Sprintf("请在浏览器中输入设备验证码完成「%s」授权", ag.Name)
			} else {
				c.state.AgentMgr.OAuthStatus = fmt.Sprintf("等待浏览器完成「%s」授权…", ag.Name)
			}
			c.startAgentManagerOAuthPoll(res.State, ag)
		})
	}()
}

func (c *StudioController) startAgentManagerOAuthPoll(stateToken string, ag AgentDescriptor) {
	c.stopAgentManagerOAuthPoll()
	if stateToken == "" || c.br == nil {
		return
	}
	c.closeMu.Lock()
	closed := c.closed
	c.closeMu.Unlock()
	if closed {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.oauthMu.Lock()
	c.oauthStop = cancel
	c.oauthMu.Unlock()
	seq := c.state.AgentMgr.ScanSeq
	br := c.br
	interval := agentMgrOAuthPollInterval
	if interval <= 0 {
		interval = time.Second
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		timeout := time.NewTimer(10 * time.Minute)
		defer timeout.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timeout.C:
				c.postUI(func() {
					if !c.state.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
						return
					}
					c.stopAgentManagerOAuthPoll()
					c.state.AgentMgr.OAuth = nil
					c.state.AgentMgr.OAuthStatus = ""
					c.state.AgentMgr.ErrorText = fmt.Sprintf("「%s」授权超时，请重新发起登录", ag.Name)
				})
				return
			case <-ticker.C:
				res, err := br.PollProviderOAuth(stateToken)
				if err != nil || res == nil {
					continue
				}
				if strings.EqualFold(res.Status, "ok") {
					c.postUI(func() {
						c.stopAgentManagerOAuthPoll()
						c.state.AgentMgr.OAuth = nil
						c.state.AgentMgr.OAuthStatus = ""
						c.state.AgentMgr.OAuthCallbackURL = ""
						c.state.AgentMgr.ErrorText = ""
						c.refreshAgentManagerAccountsAsync(fmt.Sprintf("「%s」账号已登录就绪", ag.Name), true)
					})
					return
				}
				if strings.EqualFold(res.Status, "error") {
					errText := strings.TrimSpace(res.Error)
					if errText == "" {
						errText = "未知错误"
					}
					c.postUI(func() {
						c.stopAgentManagerOAuthPoll()
						c.state.AgentMgr.OAuth = nil
						c.state.AgentMgr.OAuthStatus = ""
						c.state.AgentMgr.ErrorText = "授权失败：" + errText
					})
					return
				}
			}
		}
	}()
}

func (c *StudioController) submitAgentOAuthCallbackAsync() {
	m := &c.state.AgentMgr
	oauth := m.OAuth
	cbURL := strings.TrimSpace(m.OAuthCallbackURL)
	if oauth == nil || cbURL == "" || m.BusyAction || c.br == nil {
		return
	}
	m.BusyAction = true
	m.ErrorText = ""
	seq := m.ScanSeq
	provider, st := oauth.Provider, oauth.State
	br := c.br

	go func() {
		err := br.SubmitProviderOAuthCallback(provider, st, cbURL)
		c.postUI(func() {
			if !c.state.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
				return
			}
			c.state.AgentMgr.BusyAction = false
			if err != nil && !strings.Contains(strings.ToLower(err.Error()), "already completed") {
				c.state.AgentMgr.ErrorText = err.Error()
				return
			}
			c.stopAgentManagerOAuthPoll()
			c.state.AgentMgr.OAuth = nil
			c.state.AgentMgr.OAuthStatus = ""
			c.state.AgentMgr.OAuthCallbackURL = ""
			c.refreshAgentManagerAccountsAsync("回调验证通过，账号已就绪", true)
		})
	}()
}

func (c *StudioController) selectedAgentKindsFromManager() []string {
	var out []string
	for _, ag := range c.state.allAgents() {
		if ptr := c.state.AgentMgr.Selected[ag.Kind]; ptr != nil && *ptr {
			out = append(out, ag.Kind)
		}
	}
	return out
}

func (c *StudioController) confirmAgentManagerSelection() {
	if c.state.AgentMgr.Scanning {
		c.state.AgentMgr.ErrorText = "正在检测本机 CLI 与账号状态，请稍候…"
		return
	}
	selected := c.selectedAgentKindsFromManager()
	if !c.state.AgentRailInitialized && len(selected) == 0 {
		c.state.AgentMgr.ErrorText = "请至少勾选 1 个已安装的 Agent 以开始使用"
		return
	}

	for _, kind := range selected {
		ag, ok := c.state.agentByKind(kind)
		if !ok || ag.IsCustom {
			continue
		}
		if !c.isAgentInstalledInManager(ag) {
			c.state.AgentMgr.ErrorText = fmt.Sprintf("「%s」未检测到本地 CLI，请先安装或取消勾选", ag.Name)
			return
		}
		if status, _ := c.agentAccountStatusInManager(ag); status != agentAcctReady {
			c.state.AgentMgr.ErrorText = fmt.Sprintf("请先完成「%s」的账号同步或登录再启用", ag.Name)
			return
		}
	}

	prevThreadID := c.state.ActiveThreadID
	c.state.AgentRailInitialized = true
	c.state.EnabledAgentKinds = normalizeEnabledAgentKinds(selected, c.state.CustomAgents)
	if len(c.state.EnabledAgentKinds) == 0 {
		c.state.ActiveAgentKind = ""
		c.state.ActiveThreadID = ""
	} else {
		if !c.state.isAgentEnabled(c.state.ActiveAgentKind) {
			c.state.ActiveAgentKind = c.state.EnabledAgentKinds[0]
			c.state.ActiveThreadID = ""
			c.initDraftDefaults()
		}
		if th := c.state.activeThread(); th != nil && !c.state.isAgentEnabled(th.AgentKind) {
			c.state.ActiveThreadID = ""
		}
	}
	if prevThreadID != c.state.ActiveThreadID && c.hooks.OnThreadSelected != nil {
		c.hooks.OnThreadSelected(c.state.activeThread())
	}

	c.persistLayoutPrefs()
	c.closeAgentManagerModal()
	if len(c.state.EnabledAgentKinds) > 0 {
		c.state.ToastText = fmt.Sprintf("已启用 %d 个编程 Agent", len(c.state.EnabledAgentKinds))
		c.state.ToastOK = true
	}
}

func (c *StudioController) submitCustomACPInManager() {
	name := strings.TrimSpace(c.state.NewAgentName)
	cmd := strings.TrimSpace(c.state.NewAgentCommand)
	if name == "" || cmd == "" {
		c.state.NewAgentError = "请填写 Agent 名称与启动命令"
		return
	}
	var args []string
	if rawArgs := strings.TrimSpace(c.state.NewAgentArgs); rawArgs != "" {
		args = strings.Fields(rawArgs)
	}
	ag := store.CustomAgentConfig{
		Name:         name,
		Command:      cmd,
		Args:         args,
		ProviderHint: c.state.NewAgentProviderHint,
	}
	if c.st != nil {
		saved, err := c.st.UpsertCustomAgent(ag)
		if err != nil {
			c.state.NewAgentError = err.Error()
			return
		}
		ag = saved
		c.state.CustomAgents = c.st.ListCustomAgents()
	} else {
		ag.ID = store.NewID("acp")
		c.state.CustomAgents = append(c.state.CustomAgents, ag)
	}
	*c.agentMgrSelectedPtr("acp:" + ag.ID) = true
	c.state.NewAgentError = ""
	c.state.NewAgentName = ""
	c.state.NewAgentCommand = ""
	c.state.NewAgentArgs = ""
	c.state.AgentMgr.ShowCustomACPForm = false
	c.state.AgentMgr.NoticeText = fmt.Sprintf("已添加自定义 Agent「%s」并自动勾选", ag.Name)
	c.state.AgentMgr.NoticeOK = true
}

func (c *StudioController) openAgentColorDialog(agentKind string) {
	m := &c.state.AgentMgr
	hexStr := c.agentAccentHex(agentKind)
	col, ok := ParseHexColor(hexStr)
	if !ok {
		col = studioAgentAccentColor(c.studioPalette(), agentKind)
		hexStr = FormatHexColor(col)
	}
	m.ColorDlgAgentKind = agentKind
	m.ColorDlgDraft = col
	m.ColorDlgHexInput = hexStr
	m.ColorDlgLastHex = hexStr
	m.ColorDlgPicker = ui.ColorPickerState{}
	m.ColorDlgOpen = true
}

func (c *StudioController) setAgentColorDialogDraft(col gfx.Color) {
	m := &c.state.AgentMgr
	m.ColorDlgDraft = col
	hexStr := FormatHexColor(col)
	m.ColorDlgHexInput = hexStr
	m.ColorDlgLastHex = hexStr
}

func (c *StudioController) saveAgentColorDialog() {
	m := &c.state.AgentMgr
	kind := m.ColorDlgAgentKind
	if kind == "" {
		m.ColorDlgOpen = false
		return
	}
	col := m.ColorDlgDraft
	if live, open := m.ColorDlgPicker.Draft(); open {
		col = live
	}
	finalHex := FormatHexColor(col)
	defaultHex := DefaultAgentAccentHex(kind)
	if strings.EqualFold(finalHex, defaultHex) {
		delete(c.state.AgentAccentColors, kind)
	} else {
		if c.state.AgentAccentColors == nil {
			c.state.AgentAccentColors = make(map[string]string)
		}
		c.state.AgentAccentColors[kind] = finalHex
	}
	c.persistLayoutPrefs()
	m.ColorDlgOpen = false
}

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
						if m.OAuth != nil {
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

	busy := m.BusyAction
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
		c.startAgentOAuthAsync(ag)
	}
}

func (c *StudioController) renderAgentManagerOAuthBanner(pal emui.EmberPalette, sp StudioPalette) {
	m := &c.state.AgentMgr
	oauth := m.OAuth
	if oauth == nil {
		return
	}
	ui.Column().FillWidth().Pad(12).Gap(8).Radius(10).
		Background(sp.BgElevated).Border(1, pal.BorderActive).
		Children(func() {
			ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
				ui.Row().Grow(1).Items(ui.Center).Gap(6).Clip().Children(func() {
					emui.StatusDot(6, sp.AccAmber)
					ui.Text(m.OAuthStatus).Grow(1).FontSize(11.5).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
				})
				urlLbl := "复制链接"
				if m.OAuthCopiedURL {
					urlLbl = "已复制"
				}
				if emui.SmallActionBtn(pal, urlLbl, false, false, false).Clicked() {
					_ = vapp.SetClipboardText(oauth.URL)
					m.OAuthCopiedURL = true
					c.armOAuthCopyURLReset()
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
						if m.OAuthCopiedCode {
							codeLbl = "已复制"
						}
						if emui.SmallActionBtn(pal, codeLbl, true, false, false).Clicked() {
							_ = vapp.SetClipboardText(oauth.UserCode)
							m.OAuthCopiedCode = true
							c.armOAuthCopyCodeReset()
						}
					})
			}

			if oauth.Flow != "device" {
				ui.Wrap("若浏览器未自动完成本地回调，可粘贴完整回调 URL 手动提交：").FontSize(11).Color(sp.Ink3)
				ui.Row().FillWidth().Items(ui.Center).Gap(6).Children(func() {
					ui.TextField(&m.OAuthCallbackURL, "Agent OAuth 回调 URL", "http://localhost:1455/auth/callback?...").
						Grow(1).MonoFace(emui.CodeMonoFace()).FontSize(11)
					canSubmit := !m.BusyAction && strings.TrimSpace(m.OAuthCallbackURL) != ""
					if emui.SmallActionBtn(pal, "提交回调", true, false, !canSubmit).Clicked() {
						c.submitAgentOAuthCallbackAsync()
					}
				})
			}
		})
}

func (c *StudioController) renderAgentManagerCustomACPSection(pal emui.EmberPalette, sp StudioPalette) {
	m := &c.state.AgentMgr
	ui.Column().FillWidth().Radius(10).Background(sp.BgPill).Border(1, sp.LineSubtle).Children(func() {
		hdr := ui.Row().FillWidth().PadX(12).PadY(9).Items(ui.Center).Justify(ui.Between).Radius(10).
			Hit(ui.ID(), "展开自定义 ACP 命令").
			Hover(ui.Look{}.Background(sp.BgHover))
		hdr.Children(func() {
			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				ui.Icon(IconPlus).Size(12, 12).Color(sp.Ink2)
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
			c.state.NewAgentError = ""
		}

		if !m.ShowCustomACPForm {
			return
		}
		ui.Row().FillWidth().Height(1).Background(sp.LineSubtle)
		ui.Column().FillWidth().Pad(12).Gap(8).Children(func() {
			if c.state.NewAgentError != "" {
				emui.FeedbackBanner(pal, false, c.state.NewAgentError, func() { c.state.NewAgentError = "" })
			}
			ui.Row().FillWidth().Gap(8).Children(func() {
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("显示名称").FontSize(11).Color(sp.Ink2)
					ui.TextField(&c.state.NewAgentName, "ACP名称输入", "例如：OpenCode / Goose").FillWidth().FontSize(11.5)
				})
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("可执行命令").FontSize(11).Color(sp.Ink2)
					ui.TextField(&c.state.NewAgentCommand, "ACP命令输入", "例如：opencode").FillWidth().FontSize(11.5)
				})
			})
			ui.Row().FillWidth().Gap(8).Children(func() {
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("启动参数（空格分隔）").FontSize(11).Color(sp.Ink2)
					ui.TextField(&c.state.NewAgentArgs, "ACP参数输入", "例如：acp").FillWidth().FontSize(11.5)
				})
				ui.Column().Grow(1).Basis(0).Gap(4).Children(func() {
					ui.Text("默认路由算力池").FontSize(11).Color(sp.Ink2)
					if nextProv, ok := emui.SegmentedBar(pal, c.state.NewAgentProviderHint, []emui.SegmentOption[string]{
						{ID: "gemini", Label: "Antigravity"},
						{ID: "claude", Label: "Claude"},
						{ID: "codex", Label: "Codex"},
					}); ok {
						c.state.NewAgentProviderHint = nextProv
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

func (c *StudioController) renderAgentColorDialog(pal emui.EmberPalette) {
	sp := c.studioPalette()
	m := &c.state.AgentMgr
	ag, ok := c.state.agentByKind(m.ColorDlgAgentKind)
	if !ok {
		m.ColorDlgOpen = false
		return
	}

	// Sync manual HEX typing without creating a feedback loop with ColorPicker/swatches.
	if m.ColorDlgHexInput != m.ColorDlgLastHex {
		m.ColorDlgLastHex = m.ColorDlgHexInput
		if parsed, valid := ParseHexColor(m.ColorDlgHexInput); valid {
			m.ColorDlgDraft = parsed
		}
	}

	previewColor := m.ColorDlgDraft
	if live, open := m.ColorDlgPicker.Draft(); open {
		previewColor = live
	}
	draftHex := FormatHexColor(previewColor)
	defaultHex := DefaultAgentAccentHex(ag.Kind)
	swatches := agentAccentSwatchesForKind(ag.Kind)

	backdrop := ui.Column().Fill().Pad(24).Center().Background(pal.ModalBackdrop).
		Hit(ui.ID(), "标识色弹窗遮罩")
	backdrop.Children(func() {
		ui.Column().Width(360).Pad(16).Gap(14).Radius(14).
			Background(pal.BgModal).Border(1, pal.BorderActive).Shadow(gfx.ShadowLG).
			Hit(ui.ID(), "设置会话标识色").
			Children(func() {
				// Header
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(8).Children(func() {
					ui.Text(ag.Name + " · 会话标识色").FontSize(13.5).Weight(gfx.WeightSemibold).Color(sp.Ink1).Ellipsis()
					if emui.ToolbarIconBtn(pal, emui.IconClose, 13, "关闭标识色弹窗", false, false).Clicked() {
						m.ColorDlgOpen = false
					}
				})

				// Live Sidebar Thread Card Preview using exact renderThreadAgentEdgeWashWithColor
				ui.Column().FillWidth().Gap(6).Children(func() {
					ui.Text("侧栏会话卡片实时预览").FontSize(11).Color(sp.Ink3)
					ui.Stack().FillWidth().Radius(8).Clip().Background(sp.BgActive).Border(1, sp.LineSubtle).Children(func() {
						renderThreadAgentEdgeWashWithColor(sp, previewColor, true)
						ui.Column().FillWidth().PadLeft(12).PadRight(10).PadY(9).Gap(4).Children(func() {
							ui.Row().FillWidth().Items(ui.Baseline).Justify(ui.Between).Gap(6).Children(func() {
								ui.Text("示例会话 · 代码架构审查").Grow(1).FontSize(12.5).Weight(gfx.WeightMedium).Color(sp.Ink1).Ellipsis()
								ui.Text("刚刚").Shrink(0).FontSize(11).Color(sp.Ink3)
							})
							ui.Text("本机 · " + ag.Name).FontSize(10.5).Color(sp.Ink3).Ellipsis()
						})
					})
				})

				// 8 Curated Swatches
				ui.Column().FillWidth().Gap(8).Children(func() {
					ui.Row().FillWidth().Items(ui.Baseline).Justify(ui.Between).Children(func() {
						ui.Text("预设标识色").FontSize(11).Color(sp.Ink3)
						ui.Text(draftHex).FontSize(11).MonoFace(emui.CodeMonoFace()).Color(sp.Ink2)
					})
					ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
						for _, hexStr := range swatches {
							h := hexStr
							col, _ := ParseHexColor(h)
							selected := strings.EqualFold(draftHex, h)
							sw := ui.ColorSwatch(col, selected, "选择标识色 "+h).Size(28, 28).Flush()
							if sw.Clicked() {
								c.setAgentColorDialogDraft(col)
							}
						}
					})
				})

				// Custom Viva ColorPicker + HEX Input + Reset Default
				ui.Column().FillWidth().Gap(6).Children(func() {
					ui.Text("自定义色值").FontSize(11).Color(sp.Ink3)
					ui.Row().FillWidth().Items(ui.Center).Gap(8).Children(func() {
						ui.ColorPicker(&m.ColorDlgPicker, &m.ColorDlgDraft, "自定义标识色").Live(true).RoundTrigger()
						if m.ColorDlgPicker.Applied() {
							hexStr := FormatHexColor(m.ColorDlgDraft)
							m.ColorDlgHexInput = hexStr
							m.ColorDlgLastHex = hexStr
						}
						ui.TextField(&m.ColorDlgHexInput, "自定义色值 HEX", "#RRGGBB").
							Grow(1).MonoFace(emui.CodeMonoFace()).FontSize(11.5)
						if !strings.EqualFold(draftHex, defaultHex) {
							resetBtn := ui.Row().Height(30).PadX(10).Center().Radius(8).Shrink(0).
								Background(sp.BgElevated).Border(1, sp.LineDefault).
								Hit(ui.ID(), "恢复默认标识色").
								Hover(ui.Look{}.Background(sp.BgHover))
							resetBtn.Children(func() {
								ui.Text("恢复默认").FontSize(11.5).Color(sp.Ink2)
							})
							if resetBtn.Clicked() {
								if defCol, ok := ParseHexColor(defaultHex); ok {
									c.setAgentColorDialogDraft(defCol)
								}
							}
						}
					})
				})

				// Footer
				ui.Row().FillWidth().Justify(ui.End).Gap(8).PadTop(2).Children(func() {
					cancelBtn := ui.Row().Height(32).PadX(14).Center().Radius(8).
						Background(sp.BgElevated).Border(1, sp.LineDefault).
						Hit(ui.ID(), "取消标识色设置").
						Hover(ui.Look{}.Background(sp.BgHover))
					cancelBtn.Children(func() {
						ui.Text("取消").FontSize(12).Weight(gfx.WeightMedium).Color(sp.Ink2)
					})
					if cancelBtn.Clicked() {
						m.ColorDlgOpen = false
					}

					saveBtn := ui.Row().Height(32).PadX(16).Center().Radius(8).
						Background(sp.BtnPrimaryBg).
						Hit(ui.ID(), "保存会话标识色").
						Hover(ui.Look{}.Opacity(0.92))
					saveBtn.Children(func() {
						ui.Text("保存颜色").FontSize(12).Weight(gfx.WeightMedium).Color(sp.BtnPrimaryFg)
					})
					if saveBtn.Clicked() {
						c.saveAgentColorDialog()
					}
				})
			})
	})
}

func agentAccentSwatchesForKind(agentKind string) []string {
	defHex := strings.ToUpper(DefaultAgentAccentHex(agentKind))
	out := make([]string, 0, len(curatedAgentAccentHexes))
	out = append(out, defHex)
	seen := map[string]bool{defHex: true}
	for _, h := range curatedAgentAccentHexes {
		up := strings.ToUpper(h)
		if seen[up] {
			continue
		}
		seen[up] = true
		out = append(out, up)
		if len(out) >= 8 {
			break
		}
	}
	return out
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
