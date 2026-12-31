package ui

import (
	"context"
	"time"

	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
)

// MeshController aliases app.MeshController so shared internal/ui views depend only on the pure-Go interface.
type MeshController = emapp.MeshController

// TrayBackend extends MeshController with lifecycle and window controls exclusive to embermesh-node.
type TrayBackend interface {
	MeshController
	Start(ctx context.Context) error
	Shutdown() error
	SetWindowPinned(pinned bool)
	HideToTray()
}

// SettingsBackend is the narrow control-plane interface required by SettingsHost
// for shared Accounts and Network views. MeshController and *emapp.AppService satisfy it automatically.
type SettingsBackend interface {
	emapp.SnapshotReader
	emapp.AccountControl
	emapp.NetworkControl
	SetPeerBlocked(nodeID string, blocked bool) error
}

var (
	_ TrayBackend     = (*emapp.AppService)(nil)
	_ SettingsBackend = (MeshController)(nil)
	_ SettingsBackend = (*emapp.AppService)(nil)
)

// SettingsState holds UI-thread state for the shared Accounts and Network views.
type SettingsState struct {
	Snapshot *emapp.MeshSnapshot
	Config   config.Config
	LoginURL string

	// Accounts panel state (active OAuth flow state lives in SettingsHost.oauth)
	AccountsCreds    []cpa.CredentialSummary
	AccountsDetected []cpa.DetectedLocalAuth
	AccountsBusy     bool
	AccountsMsg      string
	AccountsMsgOK    bool

	// Remote Connection & Network panel form state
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
	NetRefreshing     bool
	NetLoggingOut     bool
	NetMsg            string
	NetMsgOK          bool
	NetCopiedHost     bool
	NetCopiedLogin    bool
}

func (st *SettingsState) syncNetworkFormFromConfig(cfg config.Config) {
	st.NetOwnerLabel = cfg.OwnerLabel
	st.NetUpstreamProxy = cfg.UpstreamAIProxyURL
	st.NetMeshProxy = cfg.EnterpriseMeshProxyURL
	st.NetControlURL = cfg.TailscaleControlURL
	st.NetAuthKey = cfg.TailscaleAuthKey
	st.NetLocalAPIKey = cfg.LocalGatewayAPIKey
	st.NetCrossProto = cfg.AllowCrossProtocolFallback
	st.NetCrossProtoLast = cfg.AllowCrossProtocolFallback
}

// SettingsHost is the standalone owner of the shared Accounts and Network settings panels.
// Both the minimalist tray Controller and EmberMesh Studio compose SettingsHost directly.
type SettingsHost struct {
	svc            SettingsBackend
	oauth          *OAuthFlowController
	timers         timerManager
	postUI         func(func())
	onSnapshot     func(*emapp.MeshSnapshot)
	onThemeChanged func(config.ThemeMode)
	onLoginURL     func(string)
	onError        func(string)
	openURL        func(string) error
	wake           *vapp.Invalidator
	vivaApp        func() *vapp.Application

	state SettingsState
}

// NewSettingsHost creates a reusable host for internal/ui's shared Accounts and Network settings views.
func NewSettingsHost(backend SettingsBackend, postUI func(func()), onThemeChanged func(config.ThemeMode)) *SettingsHost {
	var cfg config.Config
	var snap *emapp.MeshSnapshot
	if backend != nil {
		cfg = backend.GetConfig()
		snap, _ = backend.GetMeshSnapshot()
	}

	h := &SettingsHost{
		svc:            backend,
		postUI:         postUI,
		onThemeChanged: onThemeChanged,
		openURL:        vapp.OpenURL,
		state: SettingsState{
			Snapshot: snap,
			Config:   cfg,
		},
	}
	if snap != nil && snap.MeshAuthURL != "" {
		h.state.LoginURL = snap.MeshAuthURL
	}
	h.state.syncNetworkFormFromConfig(cfg)

	h.oauth = NewOAuthFlowController(backend, h.post)
	h.oauth.OnChange = func() {
		h.invalidate()
	}
	h.oauth.OnSuccess = func(_ string, msg string) {
		h.state.AccountsMsg = msg
		h.state.AccountsMsgOK = true
		h.loadAccountsDataAsync()
	}
	h.oauth.OnError = func(msg string) {
		h.state.AccountsMsg = msg
		h.state.AccountsMsgOK = false
		h.invalidate()
	}
	return h
}

func (h *SettingsHost) post(fn func()) {
	if fn == nil {
		return
	}
	if h.postUI != nil {
		h.postUI(fn)
		return
	}
	fn()
	h.invalidate()
}

func (h *SettingsHost) postLatestSnapshot(fn func()) {
	h.post(fn)
}

func (h *SettingsHost) postAfter(d time.Duration, fn func()) func() {
	var appRef *vapp.Application
	if h.vivaApp != nil {
		appRef = h.vivaApp()
	}
	return h.timers.postAfter(d, appRef, h.post, fn)
}

func (h *SettingsHost) activeTimerCount() int {
	return h.timers.activeCount()
}

func (h *SettingsHost) invalidate() {
	if h.wake != nil {
		h.wake.Invalidate()
	}
}

func (h *SettingsHost) stopOAuth() {
	if h != nil && h.oauth != nil {
		h.oauth.Stop()
	}
}

func (h *SettingsHost) handleSnapshotOnUI(snap *emapp.MeshSnapshot) {
	if h == nil || snap == nil {
		return
	}
	h.ApplySnapshot(snap)
	if h.onSnapshot != nil {
		h.onSnapshot(snap)
	}
	h.invalidate()
}

func (h *SettingsHost) syncNetworkFormOnly() {
	if h == nil || h.svc == nil {
		return
	}
	cfg := h.svc.GetConfig()
	h.state.Config = cfg
	h.state.NetMsg = ""
	h.state.syncNetworkFormFromConfig(cfg)
}

func (h *SettingsHost) setThemeAsync(mode config.ThemeMode) {
	if h == nil || h.svc == nil {
		return
	}
	h.state.Config.ThemeMode = mode
	if h.onThemeChanged != nil {
		h.onThemeChanged(mode)
	}
	h.invalidate()
	go func() {
		if err := h.svc.SetThemeMode(string(mode)); err != nil {
			h.post(func() {
				h.state.NetMsg = err.Error()
				h.state.NetMsgOK = false
				if h.onError != nil {
					h.onError(err.Error())
				}
				h.invalidate()
			})
		}
	}()
}

// RefreshAccounts triggers asynchronous loading of managed & detected local credentials.
func (h *SettingsHost) RefreshAccounts() {
	if h == nil {
		return
	}
	h.state.AccountsMsg = ""
	h.loadAccountsDataAsync()
}

func syncLoginURLFromSnapshot(curURL, prevMeshState string, snap *emapp.MeshSnapshot) string {
	if snap == nil {
		return curURL
	}
	if snap.MeshAuthURL != "" {
		return snap.MeshAuthURL
	}
	if snap.MeshState == "Running" || (prevMeshState == "Running" && snap.MeshState == "NeedsLogin") {
		return ""
	}
	return curURL
}

// SyncNetworkForm reloads the Remote Connection form fields and snapshot from the backend.
func (h *SettingsHost) SyncNetworkForm() {
	if h == nil || h.svc == nil {
		return
	}
	cfg := h.svc.GetConfig()
	h.state.Config = cfg
	h.state.NetMsg = ""
	h.state.syncNetworkFormFromConfig(cfg)
	if snap, err := h.svc.GetMeshSnapshot(); err == nil && snap != nil {
		prevMeshState := ""
		if h.state.Snapshot != nil {
			prevMeshState = h.state.Snapshot.MeshState
		}
		h.state.Snapshot = snap
		h.state.LoginURL = syncLoginURLFromSnapshot(h.state.LoginURL, prevMeshState, snap)
	}
}

// ApplySnapshot refreshes the shared settings host state from a new MeshSnapshot.
func (h *SettingsHost) ApplySnapshot(snap *emapp.MeshSnapshot) {
	if h == nil || snap == nil {
		return
	}
	prevMeshState := ""
	if h.state.Snapshot != nil {
		prevMeshState = h.state.Snapshot.MeshState
	}
	h.state.Snapshot = snap
	h.state.LoginURL = syncLoginURLFromSnapshot(h.state.LoginURL, prevMeshState, snap)
	if h.svc != nil {
		h.state.Config = h.svc.GetConfig()
	}
}

// ApplySnapshotAsync delivers an updated MeshSnapshot onto the host UI thread.
func (h *SettingsHost) ApplySnapshotAsync(snap *emapp.MeshSnapshot) {
	if h == nil || snap == nil {
		return
	}
	h.postLatestSnapshot(func() {
		h.ApplySnapshot(snap)
		h.invalidate()
	})
}

// ApplyLoginURL updates the pending Tailscale interactive login URL inside the shared settings host.
func (h *SettingsHost) ApplyLoginURL(url string) {
	if h == nil || url == "" {
		return
	}
	h.state.LoginURL = url
}

// SetOpenURL overrides the external URL launcher (used by headless tests to avoid spawning a browser).
func (h *SettingsHost) SetOpenURL(fn func(string) error) {
	if h == nil {
		return
	}
	h.openURL = fn
}

// RenderAccounts renders the shared Accounts & OAuth panel (without tray drawer header).
func (h *SettingsHost) RenderAccounts(pal EmberPalette, onClose func()) {
	if h == nil {
		return
	}
	_ = onClose
	ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
		h.renderAccountsBody(pal)
	})
}

// RenderNetwork renders the shared Network & Pairing panel (without tray drawer header).
func (h *SettingsHost) RenderNetwork(pal EmberPalette, onClose func()) {
	if h == nil {
		return
	}
	_ = onClose
	ui.Column().Fill().Background(pal.BgCanvas).Children(func() {
		h.renderNetworkBody(pal)
	})
}

// Stop cleans up any active OAuth polling goroutine and pending UI timers.
func (h *SettingsHost) Stop() {
	if h == nil {
		return
	}
	h.stopOAuth()
	h.timers.stopAll()
}
