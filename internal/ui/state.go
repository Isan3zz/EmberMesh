package ui

import (
	"embermesh/internal/agentcfg"
	"embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/quota"
)

// DrawerKind selects the active secondary full-panel view.
type DrawerKind uint8

const (
	DrawerNone DrawerKind = iota
	DrawerAccounts
	DrawerAgents
	DrawerNetwork
)

// PendingConfirmState holds the target external node awaiting corporate confidentiality approval (PRD U-03).
type PendingConfirmState struct {
	Provider      string // empty = global route; non-empty = single-provider route override
	ClearOverride bool   // true = unify all providers onto this remote node
	Mode          string
	Node          quota.PeerNode
}

// UIState holds all window-thread UI state. It is mutated strictly on the Viva event-loop thread.
type UIState struct {
	Snapshot *app.MeshSnapshot
	Config   config.Config

	Drawer           DrawerKind
	SelectedProvider string // "" = all providers; otherwise canonical key ("claude" | "codex" | "gemini" | "copilot")
	Refreshing       bool
	CopiedGW         bool
	CopiedLogin      bool
	ShowPolicyTuner  bool
	ShowRecentLog    bool

	FailoverToast *quota.FailoverEvent
	ErrorToast    string
	LoginURL      string

	PendingConfirm *PendingConfirmState

	// Per-node:provider collapsed state ("<nodeID>:<provider>" -> collapsed)
	CollapsedProviders map[string]bool

	// Policy tuner inline numeric fields (bound to TextFields)
	ReservePrimaryInput string
	ExpiringMinInput    string
	MaxStreamsInput     string
	PolicyDirtyReserve  bool
	PolicyDirtyExpiring bool
	PolicyDirtyMax      bool
	PolicyTunerError    string
	PolicyInputsSynced  bool

	// Accounts drawer state
	AccountsCreds       []cpa.CredentialSummary
	AccountsDetected    []cpa.DetectedLocalAuth
	AccountsOAuth       *cpa.OAuthStartResult
	AccountsOAuthStatus string
	AccountsCallbackURL string
	AccountsBusy        bool
	AccountsMsg         string
	AccountsMsgOK       bool
	AccountsCopiedCode  bool
	AccountsCopiedURL   bool
	AccountsOAuthStop   func()

	// Agents drawer state
	AgentSnippets  []agentcfg.AgentSnippet
	AgentStatusMsg string
	AgentStatusOK  bool
	AgentCopiedID  string

	// Remote Connection & Network drawer form state
	NetOwnerLabel     string
	NetUpstreamProxy  string
	NetMeshProxy      string
	NetControlURL     string
	NetAuthKey        string
	NetLocalAPIKey    string
	NetCrossProto     bool
	NetCrossProtoLast bool
	NetShowAdvanced   bool
	NetSaving         bool
	NetLoggingOut     bool
	NetMsg            string
	NetMsgOK          bool
	NetCopiedHost     bool
	NetCopiedLogin    bool
}

func newUIState(cfg config.Config, snap *app.MeshSnapshot) UIState {
	st := UIState{
		Snapshot:           snap,
		Config:             cfg,
		CollapsedProviders: make(map[string]bool),
	}
	if snap != nil && snap.MeshAuthURL != "" {
		st.LoginURL = snap.MeshAuthURL
	}
	st.syncPolicyInputsFromConfig(cfg)
	st.syncNetworkFormFromConfig(cfg)
	return st
}

func (st *UIState) syncPolicyInputsFromConfig(cfg config.Config) {
	st.ReservePrimaryInput = formatFloatTrim(cfg.ReservePrimaryPct)
	st.ExpiringMinInput = formatInt(cfg.ExpiringOnlyMinutes)
	st.MaxStreamsInput = formatInt(cfg.MaxConcurrentStreams)
	st.PolicyDirtyReserve = false
	st.PolicyDirtyExpiring = false
	st.PolicyDirtyMax = false
	st.PolicyTunerError = ""
	st.PolicyInputsSynced = true
}

func (st *UIState) syncNetworkFormFromConfig(cfg config.Config) {
	st.NetOwnerLabel = cfg.OwnerLabel
	st.NetUpstreamProxy = cfg.UpstreamAIProxyURL
	st.NetMeshProxy = cfg.EnterpriseMeshProxyURL
	st.NetControlURL = cfg.TailscaleControlURL
	st.NetAuthKey = cfg.TailscaleAuthKey
	st.NetLocalAPIKey = cfg.LocalGatewayAPIKey
	st.NetCrossProto = cfg.AllowCrossProtocolFallback
	st.NetCrossProtoLast = cfg.AllowCrossProtocolFallback
}
