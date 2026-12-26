package bridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"embermesh/internal/agentcfg"
	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/gateway"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

// Mode describes how EmberMesh Studio is currently connected to the EmberMesh core kernel.
type Mode string

const (
	ModeAttached     Mode = "attached"
	ModeEmbedded     Mode = "embedded"
	ModeReconnecting Mode = "reconnecting"
	ModeDegraded     Mode = "degraded"
)

// EventCallbacks receives live push notifications from the active kernel (SSE or in-process bus).
type EventCallbacks struct {
	OnSnapshot      func(*emapp.MeshSnapshot)
	OnOutboundDone  func(quota.OutboundRecord)
	OnFailover      func(quota.FailoverEvent)
	OnActiveStreams func([]quota.ActiveStreamInfo)
	OnLoginURL      func(string)
	OnModeChanged   func(Mode)
}

// Bridge is the unified control-plane interface consumed by StudioService and Studio UI.
// It embeds emapp.MeshController so internal/ui shared panels work identically in Attached and Embedded modes.
type Bridge interface {
	emapp.MeshController

	Mode() Mode
	GatewayBaseURL() string
	HasActiveBorrowedStreams() bool

	SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error)
	DeleteSessionRoute(sessionID string) error
	ListSessionRoutes() ([]gateway.SessionRoutePolicy, error)

	Subscribe(cb EventCallbacks) func()
	TakeoverEmbedded(ctx context.Context) error
	Close() error
}

// OpenOptions configures how Studio establishes its kernel connection.
type OpenOptions struct {
	DataDir             string
	Config              config.Config
	AutoSpawnNode       bool
	InitEmbeddedRuntime func() (*mesh.Node, *cpa.EmbeddedEngine, error)
	OpenURL             func(string) error
	TrayIcon            []byte
}

// Manager implements Bridge and seamlessly supports transitioning from Degraded RemoteNodeBridge
// to EmbeddedBridge on user request without breaking existing references or subscribers.
type Manager struct {
	opts OpenOptions

	mu     sync.RWMutex
	active bridgeImpl
	mode   Mode
	subs   map[uint64]EventCallbacks
	nextID uint64
	closed bool
}

type bridgeImpl interface {
	emapp.MeshController
	Mode() Mode
	GatewayBaseURL() string
	HasActiveBorrowedStreams() bool
	SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error)
	DeleteSessionRoute(sessionID string) error
	ListSessionRoutes() ([]gateway.SessionRoutePolicy, error)
	Close() error
}

var _ Bridge = (*Manager)(nil)

// Open discovers an existing embermesh-node runtime, optionally spawns a sibling embermesh-node --silent,
// or falls back to starting an in-process embedded kernel (TECH_SPEC_WORKBENCH §3.4).
func Open(ctx context.Context, opts OpenOptions) (*Manager, error) {
	if opts.DataDir == "" {
		dir, err := config.AppDataDir()
		if err != nil {
			return nil, err
		}
		opts.DataDir = dir
	}
	m := &Manager{
		opts: opts,
		subs: make(map[uint64]EventCallbacks),
	}

	// 1. Probe existing healthy runtime.json (already running embermesh-node).
	if remote, ok := tryConnectRemote(ctx, opts.DataDir, opts.OpenURL, m.dispatchCallbacks()); ok {
		m.active = remote
		m.mode = ModeAttached
		return m, nil
	}

	// 2. If sibling embermesh-node binary exists and auto-spawn is enabled, start it silently and attach.
	if opts.AutoSpawnNode {
		if nodeBin := findSiblingNodeBinary(); nodeBin != "" {
			if err := spawnDetachedSilent(nodeBin); err == nil {
				deadline := time.Now().Add(2500 * time.Millisecond)
				for time.Now().Before(deadline) {
					if ctx.Err() != nil {
						break
					}
					if remote, ok := tryConnectRemote(ctx, opts.DataDir, opts.OpenURL, m.dispatchCallbacks()); ok {
						m.active = remote
						m.mode = ModeAttached
						return m, nil
					}
					time.Sleep(120 * time.Millisecond)
				}
			}
		}
	}

	// 3. Standalone single-binary fallback: claim kernel.lock and start in-process embedded kernel.
	emb, err := startEmbeddedBridge(ctx, opts, m.dispatchCallbacks())
	if err != nil {
		// Race condition: node finished starting just as we tried to claim kernel.lock; re-probe remote once.
		if errors.Is(err, emapp.ErrKernelLocked) {
			if remote, ok := tryConnectRemote(ctx, opts.DataDir, opts.OpenURL, m.dispatchCallbacks()); ok {
				m.active = remote
				m.mode = ModeAttached
				return m, nil
			}
		}
		return nil, err
	}
	m.active = emb
	m.mode = ModeEmbedded
	return m, nil
}

func findSiblingNodeBinary() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(exe)
	var names []string
	if runtime.GOOS == "windows" {
		names = []string{"embermesh-node.exe", "embermesh.exe"}
	} else {
		names = []string{"embermesh-node", "embermesh"}
	}
	for _, name := range names {
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func (m *Manager) dispatchCallbacks() EventCallbacks {
	return EventCallbacks{
		OnSnapshot: func(snap *emapp.MeshSnapshot) {
			for _, cb := range m.snapshotSubs() {
				if cb.OnSnapshot != nil {
					cb.OnSnapshot(snap)
				}
			}
		},
		OnOutboundDone: func(rec quota.OutboundRecord) {
			for _, cb := range m.snapshotSubs() {
				if cb.OnOutboundDone != nil {
					cb.OnOutboundDone(rec)
				}
			}
		},
		OnFailover: func(ev quota.FailoverEvent) {
			for _, cb := range m.snapshotSubs() {
				if cb.OnFailover != nil {
					cb.OnFailover(ev)
				}
			}
		},
		OnActiveStreams: func(streams []quota.ActiveStreamInfo) {
			for _, cb := range m.snapshotSubs() {
				if cb.OnActiveStreams != nil {
					cb.OnActiveStreams(streams)
				}
			}
		},
		OnLoginURL: func(u string) {
			for _, cb := range m.snapshotSubs() {
				if cb.OnLoginURL != nil {
					cb.OnLoginURL(u)
				}
			}
		},
		OnModeChanged: func(mode Mode) {
			m.mu.Lock()
			m.mode = mode
			m.mu.Unlock()
			for _, cb := range m.snapshotSubs() {
				if cb.OnModeChanged != nil {
					cb.OnModeChanged(mode)
				}
			}
		},
	}
}

func (m *Manager) snapshotSubs() []EventCallbacks {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]EventCallbacks, 0, len(m.subs))
	for _, cb := range m.subs {
		out = append(out, cb)
	}
	return out
}

func (m *Manager) Subscribe(cb EventCallbacks) func() {
	m.mu.Lock()
	m.nextID++
	id := m.nextID
	m.subs[id] = cb
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *Manager) current() bridgeImpl {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active
}

func (m *Manager) Mode() Mode {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode
}

func (m *Manager) GatewayBaseURL() string {
	if cur := m.current(); cur != nil {
		return cur.GatewayBaseURL()
	}
	return ""
}

func (m *Manager) HasActiveBorrowedStreams() bool {
	if cur := m.current(); cur != nil {
		return cur.HasActiveBorrowedStreams()
	}
	return false
}

// TakeoverEmbedded transitions a degraded Attached Studio into an in-process Embedded kernel
// by claiming kernel.lock and starting AppService directly.
func (m *Manager) TakeoverEmbedded(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("bridge is closed")
	}
	if m.mode == ModeEmbedded {
		m.mu.Unlock()
		return nil
	}
	old := m.active
	m.mu.Unlock()

	emb, err := startEmbeddedBridge(ctx, m.opts, m.dispatchCallbacks())
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.active = emb
	m.mode = ModeEmbedded
	m.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}
	for _, cb := range m.snapshotSubs() {
		if cb.OnModeChanged != nil {
			cb.OnModeChanged(ModeEmbedded)
		}
	}
	if snap, err := emb.GetMeshSnapshot(); err == nil && snap != nil {
		for _, cb := range m.snapshotSubs() {
			if cb.OnSnapshot != nil {
				cb.OnSnapshot(snap)
			}
		}
	}
	return nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	cur := m.active
	m.mu.Unlock()
	if cur != nil {
		return cur.Close()
	}
	return nil
}

// Forwarding implementations of emui.MeshController & session route controls:

func (m *Manager) GetConfig() config.Config {
	if cur := m.current(); cur != nil {
		return cur.GetConfig()
	}
	return config.Default()
}

func (m *Manager) GetMeshSnapshot() (*emapp.MeshSnapshot, error) {
	return m.current().GetMeshSnapshot()
}

func (m *Manager) RefreshMesh() (*emapp.MeshSnapshot, error) {
	return m.current().RefreshMesh()
}

func (m *Manager) SetThemeMode(mode string) error {
	return m.current().SetThemeMode(mode)
}

func (m *Manager) SetRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error {
	return m.current().SetRoutingPolicy(mode, targetNodeID, confirmExternal)
}

func (m *Manager) SetUnifiedRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error {
	return m.current().SetUnifiedRoutingPolicy(mode, targetNodeID, confirmExternal)
}

func (m *Manager) SetProviderRoutingPolicy(provider, mode, targetNodeID string, confirmExternal bool) error {
	return m.current().SetProviderRoutingPolicy(provider, mode, targetNodeID, confirmExternal)
}

func (m *Manager) ClearProviderRoutingPolicy(provider string) error {
	return m.current().ClearProviderRoutingPolicy(provider)
}

func (m *Manager) PatchHostPolicy(patch emapp.HostPolicyPatch) error {
	return m.current().PatchHostPolicy(patch)
}

func (m *Manager) KillBorrowedStreams() (int, error) {
	return m.current().KillBorrowedStreams()
}

func (m *Manager) SetPeerBlocked(nodeID string, blocked bool) error {
	return m.current().SetPeerBlocked(nodeID, blocked)
}

func (m *Manager) ApproveExternalNodes(nodeIDs []string) error {
	return m.current().ApproveExternalNodes(nodeIDs)
}

func (m *Manager) SetNodeAlias(nodeID, alias string) error {
	return m.current().SetNodeAlias(nodeID, alias)
}

func (m *Manager) GeneratePairingSecret() (string, error) {
	return m.current().GeneratePairingSecret()
}

func (m *Manager) UpdateNetworkConfig(input emapp.NetworkConfigInput) error {
	return m.current().UpdateNetworkConfig(input)
}

func (m *Manager) StartTailscaleLogin(openBrowser bool) (string, error) {
	return m.current().StartTailscaleLogin(openBrowser)
}

func (m *Manager) ListLocalCredentials() ([]cpa.CredentialSummary, error) {
	return m.current().ListLocalCredentials()
}

func (m *Manager) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error) {
	return m.current().DetectLocalCredentials()
}

func (m *Manager) SyncLocalCredentials(provider string) ([]string, error) {
	return m.current().SyncLocalCredentials(provider)
}

func (m *Manager) RemoveLocalCredential(name string) error {
	return m.current().RemoveLocalCredential(name)
}

func (m *Manager) StartProviderOAuth(provider string, openBrowser bool) (*cpa.OAuthStartResult, error) {
	return m.current().StartProviderOAuth(provider, openBrowser)
}

func (m *Manager) PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error) {
	return m.current().PollProviderOAuth(state)
}

func (m *Manager) SubmitProviderOAuthCallback(provider, state, redirectURL string) error {
	return m.current().SubmitProviderOAuthCallback(provider, state, redirectURL)
}

func (m *Manager) GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error) {
	return m.current().GetAgentConfigSnippets()
}

func (m *Manager) ApplyAgentConfig(agentType string) (*agentcfg.ApplyResult, error) {
	return m.current().ApplyAgentConfig(agentType)
}

func (m *Manager) SetSessionRoute(pol gateway.SessionRoutePolicy) (gateway.SessionRoutePolicy, error) {
	return m.current().SetSessionRoute(pol)
}

func (m *Manager) DeleteSessionRoute(sessionID string) error {
	return m.current().DeleteSessionRoute(sessionID)
}

func (m *Manager) ListSessionRoutes() ([]gateway.SessionRoutePolicy, error) {
	return m.current().ListSessionRoutes()
}
