package ui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/quota"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

var agentMgrOAuthPollInterval = time.Second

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
	c.state.Overlays.CloseAllPopovers()

	m := &c.state.AgentMgr
	if m.OAuth != nil {
		m.OAuth.Reset()
	}
	m.oauthScanSeq = 0
	m.ErrorText = ""
	m.NoticeText = ""
	m.ShowCustomACPForm = false
	m.ColorDlgOpen = false
	m.CustomForm.Error = ""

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

	c.state.Overlays.ShowAddAgentDlg = true
	c.scanAgentManagerAsync()
}

func (c *StudioController) closeAgentManagerModal() {
	m := &c.state.AgentMgr
	m.ScanSeq++
	m.oauthScanSeq = 0
	m.Scanning = false
	m.BusyAction = false
	if m.OAuth != nil {
		m.OAuth.Reset()
	}
	m.ColorDlgOpen = false
	m.ShowCustomACPForm = false
	c.state.Overlays.ShowAddAgentDlg = false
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
			if !c.state.Overlays.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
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
			if !c.state.Overlays.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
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
					return agentAcctReady, "远端网格可用 · " + c.state.nodeDisplayName(peer)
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
	if c.br == nil || c.state.AgentMgr.isBusy() {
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
			if !c.state.Overlays.ShowAddAgentDlg || c.state.AgentMgr.ScanSeq != seq {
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

func (c *StudioController) startAgentOAuth(ag AgentDescriptor) {
	m := &c.state.AgentMgr
	if c.br == nil || m.OAuth == nil || m.isBusy() {
		return
	}
	m.ErrorText = ""
	m.NoticeText = ""
	m.oauthScanSeq = m.ScanSeq
	m.OAuth.PollInterval = agentMgrOAuthPollInterval
	m.OAuth.Start(ag.ProviderKey)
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
	form := &c.state.AgentMgr.CustomForm
	name := strings.TrimSpace(form.Name)
	cmd := strings.TrimSpace(form.Command)
	if name == "" || cmd == "" {
		form.Error = "请填写 Agent 名称与启动命令"
		return
	}
	var args []string
	if rawArgs := strings.TrimSpace(form.Args); rawArgs != "" {
		args = strings.Fields(rawArgs)
	}
	ag := store.CustomAgentConfig{
		Name:         name,
		Command:      cmd,
		Args:         args,
		ProviderHint: form.ProviderHint,
	}
	if c.st != nil {
		saved, err := c.st.UpsertCustomAgent(ag)
		if err != nil {
			form.Error = err.Error()
			return
		}
		ag = saved
		c.state.CustomAgents = c.st.ListCustomAgents()
	} else {
		ag.ID = store.NewID("acp")
		c.state.CustomAgents = append(c.state.CustomAgents, ag)
	}
	*c.agentMgrSelectedPtr("acp:" + ag.ID) = true
	form.Error = ""
	form.Name = ""
	form.Command = ""
	form.Args = ""
	c.state.AgentMgr.ShowCustomACPForm = false
	c.state.AgentMgr.NoticeText = fmt.Sprintf("已添加自定义 Agent「%s」并自动勾选", ag.Name)
	c.state.AgentMgr.NoticeOK = true
}
