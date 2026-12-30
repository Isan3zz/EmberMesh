package ui

import (
	"context"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
)

// MeshController aliases app.MeshController so shared internal/ui views depend only on the pure-Go interface.
type MeshController = emapp.MeshController

// TrayBackend extends MeshController with lifecycle and window controls exclusive to embermesh-node.
type TrayBackend interface {
	MeshController
	Start(ctx context.Context) error
	Shutdown() error
	RefreshTrayUI()
	SetMiniMode(mini bool)
	SetWindowPinned(pinned bool)
	HideToTray()
}

var _ TrayBackend = (*emapp.AppService)(nil)

// embeddedBackendAdapter adapts any MeshController (such as Studio's Attached/Embedded bridge)
// so Studio can embed internal/ui's shared AccountsView and NetworkView directly with zero code duplication.
type embeddedBackendAdapter struct {
	MeshController
}

func (embeddedBackendAdapter) Start(context.Context) error { return nil }
func (embeddedBackendAdapter) Shutdown() error             { return nil }
func (embeddedBackendAdapter) RefreshTrayUI()              {}
func (embeddedBackendAdapter) SetMiniMode(bool)            {}
func (embeddedBackendAdapter) SetWindowPinned(bool)        {}
func (embeddedBackendAdapter) HideToTray()                 {}

// SettingsHost embeds internal/ui's shared Accounts and Network views inside another Viva host
// (such as EmberMesh Studio's Settings dialog) backed by any MeshController.
type SettingsHost struct {
	ctrl *Controller
}

// NewSettingsHost creates a reusable host for internal/ui's shared Accounts and Network settings views.
func NewSettingsHost(backend MeshController, postUI func(func()), onThemeChanged func(config.ThemeMode)) *SettingsHost {
	c := NewController(embeddedBackendAdapter{MeshController: backend}, nil, true)
	c.embedded = true
	c.customPostUI = postUI
	c.onExternalThemeChange = onThemeChanged
	return &SettingsHost{ctrl: c}
}

// RefreshAccounts triggers asynchronous loading of managed & detected local credentials.
func (h *SettingsHost) RefreshAccounts() {
	if h == nil || h.ctrl == nil {
		return
	}
	h.ctrl.state.AccountsMsg = ""
	h.ctrl.loadAccountsDataAsync()
}

// SyncNetworkForm reloads the Remote Connection form fields and snapshot from the backend.
func (h *SettingsHost) SyncNetworkForm() {
	if h == nil || h.ctrl == nil {
		return
	}
	cfg := h.ctrl.svc.GetConfig()
	h.ctrl.state.Config = cfg
	h.ctrl.state.NetMsg = ""
	h.ctrl.state.syncNetworkFormFromConfig(cfg)
	if snap, err := h.ctrl.svc.GetMeshSnapshot(); err == nil && snap != nil {
		h.ctrl.state.Snapshot = snap
		h.ctrl.state.MiniMode = snap.MiniMode
		if snap.MeshAuthURL != "" {
			h.ctrl.state.LoginURL = snap.MeshAuthURL
		}
	}
}

// ApplySnapshot refreshes the shared settings host state from a new MeshSnapshot.
func (h *SettingsHost) ApplySnapshot(snap *emapp.MeshSnapshot) {
	if h == nil || h.ctrl == nil || snap == nil {
		return
	}
	h.ctrl.state.Snapshot = snap
	h.ctrl.state.MiniMode = snap.MiniMode
	if snap.MeshAuthURL != "" {
		h.ctrl.state.LoginURL = snap.MeshAuthURL
	}
	h.ctrl.state.Config = h.ctrl.svc.GetConfig()
}

// ApplyLoginURL updates the pending Tailscale interactive login URL inside the shared settings host.
func (h *SettingsHost) ApplyLoginURL(url string) {
	if h == nil || h.ctrl == nil || url == "" {
		return
	}
	h.ctrl.state.LoginURL = url
}

// SetOpenURL overrides the external URL launcher (used by headless tests to avoid spawning a browser).
func (h *SettingsHost) SetOpenURL(fn func(string) error) {
	if h == nil || h.ctrl == nil {
		return
	}
	h.ctrl.openURL = fn
}

// RenderAccounts renders the shared Accounts & OAuth panel (without tray drawer header).
func (h *SettingsHost) RenderAccounts(pal EmberPalette, onClose func()) {
	if h == nil || h.ctrl == nil {
		return
	}
	h.ctrl.embeddedClose = onClose
	h.ctrl.renderAccountsView(pal)
}

// RenderNetwork renders the shared Network & Pairing panel (without tray drawer header).
func (h *SettingsHost) RenderNetwork(pal EmberPalette, onClose func()) {
	if h == nil || h.ctrl == nil {
		return
	}
	h.ctrl.embeddedClose = onClose
	h.ctrl.renderNetworkView(pal)
}

// Stop cleans up any active OAuth polling goroutine and pending UI timers.
func (h *SettingsHost) Stop() {
	if h == nil || h.ctrl == nil {
		return
	}
	h.ctrl.stopAccountsOAuthPoll()
	h.ctrl.stopAllTimers()
}
