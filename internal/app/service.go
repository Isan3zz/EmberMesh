package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"embermesh/internal/agentcfg"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/gateway"
	"embermesh/internal/keepawake"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

const AppVersion = "0.1.0"

const ErrComplianceConfirmRequired = "COMPLIANCE_CONFIRM_REQUIRED"

// ErrComplianceRequired is returned when switching to an unapproved external peer
// without explicit user confidentiality confirmation (PRD U-03).
var ErrComplianceRequired = errors.New(ErrComplianceConfirmRequired)

const statsFlushDebounce = 10 * time.Second

// RuntimeHooks bridges AppService events, tray updates, window controls, and browser launch
// to the native desktop UI host without leaking UI framework types into core services.
type RuntimeHooks struct {
	InitRuntime        func() (*mesh.Node, *cpa.EmbeddedEngine, error)
	Emit               func(name string, data any)
	OnSnapshot         func(snap *MeshSnapshot)
	OnFailover         func(ev quota.FailoverEvent)
	OnLoginURL         func(url string)
	OnThemeChanged     func(mode config.ThemeMode)
	UpdateTray         func(label, tooltip string, icon []byte)
	IsLightTraySurface func() bool
	OpenURL            func(rawURL string) error
	SetMiniMode        func(mini bool)
	SetPinned          func(pinned bool)
	HideWindow         func()
}

type MeshSnapshot struct {
	GatewayAddr              string                                `json:"gateway_addr"`
	GatewayRunning           bool                                  `json:"gateway_running"`
	RuntimeError             string                                `json:"runtime_error,omitempty"`
	MeshState                string                                `json:"mesh_state"`
	MeshAuthURL              string                                `json:"mesh_auth_url,omitempty"`
	ThemeMode                string                                `json:"theme_mode"`
	RoutingMode              string                                `json:"routing_mode"`
	TargetNodeID             string                                `json:"target_node_id"`
	ProviderRoutes           map[string]config.ProviderRoutePolicy `json:"provider_routes,omitempty"`
	NodeAliases              map[string]string                     `json:"node_aliases,omitempty"`
	PendingComplianceNodeIDs []string                              `json:"pending_compliance_node_ids,omitempty"`
	KeepAwake                bool                                  `json:"keep_awake"`
	WindowPinned             bool                                  `json:"window_pinned"`
	MiniMode                 bool                                  `json:"mini_mode"`
	Self                     quota.PeerNode                        `json:"self"`
	Peers                    []quota.PeerNode                      `json:"peers"`
	ActiveStreams            []quota.ActiveStreamInfo              `json:"active_streams"`
	Outbound                 quota.OutboundActivity                `json:"outbound"`
	Stats                    config.LocalContributionStats         `json:"stats"`
	LastFailover             *quota.FailoverEvent                  `json:"last_failover,omitempty"`
	UpdatedAtUnix            int64                                 `json:"updated_at_unix"`
}

// Clone returns a deep copy of MeshSnapshot so concurrent fan-out consumers
// (event bus, UI hooks, tray presenter) never share mutable maps, slices, or pointers.
func (m *MeshSnapshot) Clone() *MeshSnapshot {
	if m == nil {
		return nil
	}
	cp := *m
	if m.ProviderRoutes != nil {
		cp.ProviderRoutes = maps.Clone(m.ProviderRoutes)
	}
	if m.NodeAliases != nil {
		cp.NodeAliases = maps.Clone(m.NodeAliases)
	}
	if m.PendingComplianceNodeIDs != nil {
		cp.PendingComplianceNodeIDs = slices.Clone(m.PendingComplianceNodeIDs)
	}
	cp.Self = m.Self.Clone()
	if m.Peers != nil {
		cp.Peers = make([]quota.PeerNode, len(m.Peers))
		for i := range m.Peers {
			cp.Peers[i] = m.Peers[i].Clone()
		}
	}
	if m.ActiveStreams != nil {
		cp.ActiveStreams = slices.Clone(m.ActiveStreams)
	}
	if m.Outbound.RecentRecords != nil {
		cp.Outbound.RecentRecords = slices.Clone(m.Outbound.RecentRecords)
	}
	if m.LastFailover != nil {
		fo := *m.LastFailover
		cp.LastFailover = &fo
	}
	return &cp
}

// PublicStatusSummary is the sanitized, minimal JSON payload served on unauthenticated
// loopback GET /_embermesh/status (e.g. for Claude Code statusLine). It intentionally
// omits MeshAuthURL, TailscaleIP, SessionID, ActiveStreams caller IDs, and NodeAliases.
type PublicStatusSummary struct {
	GatewayRunning bool                  `json:"gateway_running"`
	MeshState      string                `json:"mesh_state"`
	RoutingMode    string                `json:"routing_mode"`
	TargetNodeID   string                `json:"target_node_id"`
	Outbound       PublicOutboundSummary `json:"outbound"`
	Self           PublicNodeSummary     `json:"self"`
	Peers          []PublicNodeSummary   `json:"peers"`
	UpdatedAtUnix  int64                 `json:"updated_at_unix"`
}

type PublicOutboundSummary struct {
	InFlightCount      int             `json:"in_flight_count"`
	ActiveNodeName     string          `json:"active_node_name,omitempty"`
	ActiveIsSelf       bool            `json:"active_is_self"`
	ActiveIsPartner    bool            `json:"active_is_partner"`
	ActiveProvider     string          `json:"active_provider,omitempty"`
	SessionSelfCount   int64           `json:"session_self_count"`
	SessionRemoteCount int64           `json:"session_remote_count"`
	NextRoute          PublicNextRoute `json:"next_route"`
}

type PublicNextRoute struct {
	Hostname       string `json:"hostname"`
	OwnerLabel     string `json:"owner_label,omitempty"`
	IsSelf         bool   `json:"is_self"`
	IsPartner      bool   `json:"is_partner"`
	Provider       string `json:"provider,omitempty"`
	HasCredentials bool   `json:"has_credentials"`
}

type PublicNodeSummary struct {
	Hostname   string                  `json:"hostname"`
	OwnerLabel string                  `json:"owner_label,omitempty"`
	IsSelf     bool                    `json:"is_self"`
	IsPartner  bool                    `json:"is_partner"`
	Online     bool                    `json:"online"`
	Providers  []PublicProviderSummary `json:"providers,omitempty"`
}

type PublicProviderSummary struct {
	Provider     string  `json:"provider"`
	RemainingPct float64 `json:"remaining_pct"`
	ResetAtUnix  int64   `json:"reset_at_unix,omitempty"`
}

type HostPolicyInput struct {
	LendingMode          string  `json:"lending_mode"`
	ReservePrimaryPct    float64 `json:"reserve_primary_pct"`
	ReserveSecondaryPct  float64 `json:"reserve_secondary_pct"`
	ExpiringOnlyMinutes  int     `json:"expiring_only_minutes"`
	MaxConcurrentStreams int     `json:"max_concurrent_streams"`
	KeepAwake            bool    `json:"keep_awake"`
	OwnerLabel           string  `json:"owner_label"`
}

type HostPolicyPatch struct {
	LendingMode          *string  `json:"lending_mode,omitempty"`
	ReservePrimaryPct    *float64 `json:"reserve_primary_pct,omitempty"`
	ReserveSecondaryPct  *float64 `json:"reserve_secondary_pct,omitempty"`
	ExpiringOnlyMinutes  *int     `json:"expiring_only_minutes,omitempty"`
	MaxConcurrentStreams *int     `json:"max_concurrent_streams,omitempty"`
	KeepAwake            *bool    `json:"keep_awake,omitempty"`
	OwnerLabel           *string  `json:"owner_label,omitempty"`
}

type NetworkConfigInput struct {
	OwnerLabel                 *string `json:"owner_label,omitempty"`
	UpstreamAIProxyURL         string  `json:"upstream_ai_proxy_url"`
	EnterpriseMeshProxyURL     string  `json:"enterprise_mesh_proxy_url"`
	TailscaleAuthKey           string  `json:"tailscale_auth_key"`
	TailscaleControlURL        string  `json:"tailscale_control_url"`
	LocalGatewayAPIKey         string  `json:"local_gateway_api_key"`
	AllowCrossProtocolFallback bool    `json:"allow_cross_protocol_fallback"`
}

// AppService orchestrates EmberMesh's mesh node, embedded CPA engine, local gateway,
// quota collector, and native desktop UI state transitions.
type AppService struct {
	mu                 sync.RWMutex
	saveMu             sync.Mutex
	shutdownMu         sync.Mutex
	cfg                config.Config
	configDir          string
	configPath         string
	node               *mesh.Node
	engine             *cpa.EmbeddedEngine
	collector          *quota.Collector
	inbound            *gateway.InboundHandler
	localGW            *gateway.LocalServer
	sessionStore       *gateway.SessionRouteStore
	eventBus           *ControlEventBus
	kernelLock         *KernelLock
	kernelRole         string
	controlToken       string
	startedAtUnix      int64
	peersOverride      func() []quota.PeerNode // optional test override for peer injection
	keepAwakeMgr       *keepawake.Manager
	hooks              *RuntimeHooks
	baseTrayIcon       []byte
	lightTrayIcon      []byte
	trayIcons          trayIconCache
	lastFailover       *quota.FailoverEvent
	gatewayReady       bool
	cpaExitErr         string
	closed             bool
	statsDirty         bool
	statsFlushTimer    *time.Timer
	windowPinned       bool
	miniMode           bool
	outboundSeq        uint64
	outboundInFlight   map[uint64]outboundInFlightEntry
	outboundRecords    []quota.OutboundRecord
	sessionSelfCount   int64
	sessionRemoteCount int64
	cancel             context.CancelFunc
}

type outboundInFlightEntry struct {
	nodeID    string
	nodeName  string
	isSelf    bool
	isPartner bool
	provider  string
	model     string
}

func NewAppService(
	cfg config.Config,
	configDir string,
	node *mesh.Node,
	engine *cpa.EmbeddedEngine,
	baseTrayIcon []byte,
	hooks *RuntimeHooks,
) *AppService {
	cfg.Normalize()
	tok, err := GenerateControlToken()
	if err != nil {
		log.Printf("embermesh: initial control token generation failed: %v", err)
	}
	svc := &AppService{
		cfg:              cfg,
		configDir:        configDir,
		configPath:       filepath.Join(configDir, "config.json"),
		node:             node,
		engine:           engine,
		sessionStore:     gateway.NewSessionRouteStore(),
		eventBus:         NewControlEventBus(),
		kernelRole:       "node",
		controlToken:     tok,
		keepAwakeMgr:     keepawake.NewManager(),
		baseTrayIcon:     baseTrayIcon,
		lightTrayIcon:    AdaptTrayIconForLightSurface(baseTrayIcon),
		hooks:            hooks,
		windowPinned:     true,
		outboundInFlight: make(map[uint64]outboundInFlightEntry),
		outboundRecords:  make([]quota.OutboundRecord, 0, 15),
	}

	svc.inbound = gateway.NewInboundHandler(gateway.InboundDeps{
		GetConfig: func() config.Config {
			return svc.GetConfig()
		},
		GetSelfIdentity: func() (string, string) {
			return svc.selfIdentity()
		},
		GetSelfStatus: func(activeStreams int) quota.NodeStatus {
			nodeID, host := svc.selfIdentity()
			return svc.runtimeCollector().BuildSelfNodeStatus(nodeID, host, svc.GetConfig(), activeStreams, time.Now())
		},
		FindProvider: func(provider string) (*quota.ProviderStatus, bool) {
			return svc.runtimeCollector().FindProviderStatus(provider, time.Now())
		},
		CPABaseURL: func() string {
			eng := svc.runtimeEngine()
			if eng == nil {
				return ""
			}
			return eng.BaseURL()
		},
		CPAInternalKey: func() string {
			eng := svc.runtimeEngine()
			if eng == nil {
				return ""
			}
			return eng.InternalAPIKey
		},
		OnActiveChanged: func(streams []quota.ActiveStreamInfo) {
			svc.emit("mesh:active_streams", streams)
			svc.eventBus.Publish("active_streams", streams)
			svc.emitMeshSnapshot()
		},
		OnRequestServed: func(durationMs int64) {
			svc.recordServed(durationMs)
		},
	})

	svc.localGW = gateway.NewLocalServer(gateway.LocalGatewayDeps{
		GetConfig: func() config.Config {
			return svc.GetConfig()
		},
		GetSelfStatus: func() quota.NodeStatus {
			return svc.GetSelfStatus()
		},
		GetPeers: func() []quota.PeerNode {
			return svc.currentPeers()
		},
		CPABaseURL: func() string {
			eng := svc.runtimeEngine()
			if eng == nil {
				return ""
			}
			return eng.BaseURL()
		},
		CPAInternalKey: func() string {
			eng := svc.runtimeEngine()
			if eng == nil {
				return ""
			}
			return eng.InternalAPIKey
		},
		MeshTransport: func() http.RoundTripper {
			n := svc.runtimeNode()
			if n == nil {
				return nil
			}
			return n.MeshTransport()
		},
		OnPiggybackTelemetry: func(nodeID, provider string, remainingPct float64, resetUnix int64) {
			if n := svc.runtimeNode(); n != nil {
				n.ApplyPiggybackTelemetry(nodeID, provider, remainingPct, resetUnix)
			}
		},
		OnPiggybackPoolTelemetry: func(nodeID, provider, poolID string, remainingPct float64, resetUnix int64) {
			if n := svc.runtimeNode(); n != nil {
				n.ApplyPiggybackPoolTelemetry(nodeID, provider, poolID, remainingPct, resetUnix)
			}
		},
		OnFailover: func(ev quota.FailoverEvent) {
			svc.recordFailover(ev)
			svc.emit("mesh:failover_triggered", ev)
			svc.eventBus.Publish("failover", ev)
		},
		OnOutboundStart: func(cand gateway.RouteCandidate, meta gateway.RequestMeta, wasFailover bool) func(statusCode int, servedProvider string, remainingPct float64) {
			return svc.trackOutboundRequest(cand, meta, wasFailover)
		},
		StatusHandler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(svc.buildPublicStatus())
		},
		ControlHandler: svc.ControlHandler(),
		SessionStore:   svc.sessionStore,
	})

	svc.attachRuntime(node, engine)

	return svc
}

func (s *AppService) runtimeNode() *mesh.Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.node
}

func (s *AppService) runtimeEngine() *cpa.EmbeddedEngine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.engine
}

func (s *AppService) runtimeCollector() *quota.Collector {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.collector
}

func (s *AppService) attachRuntime(node *mesh.Node, engine *cpa.EmbeddedEngine) {
	col := quota.NewCollector(engine, AppVersion, func() {
		s.emitMeshSnapshot()
	})

	s.mu.Lock()
	s.node = node
	s.engine = engine
	s.collector = col
	cachePath := ""
	if s.configDir != "" {
		cachePath = filepath.Join(s.configDir, "model_catalog_cache.json")
	}
	cfg := s.cfg.Clone()
	s.mu.Unlock()

	if cachePath != "" {
		col.SetCatalogCachePath(cachePath)
	}

	if node != nil {
		node.UpdateAuthConfig(cfg.BlockedNodeIDs)
		node.SetCallbacks(
			func(authURL string) {
				s.emit("mesh:login_required", authURL)
				if authURL != "" {
					s.eventBus.Publish("login_url", map[string]string{"url": authURL})
				}
				if s.hooks != nil && s.hooks.OnLoginURL != nil && authURL != "" {
					s.hooks.OnLoginURL(authURL)
				}
				s.emitMeshSnapshot()
			},
			func() {
				s.migrateLegacyApprovedHostnames(s.currentPeers())
				s.emitMeshSnapshot()
			},
		)
	}
}

// SetKernelRole records the host role written into runtime.json ("node" or "studio").
func (s *AppService) SetKernelRole(role string) {
	s.mu.Lock()
	if trimmed := strings.TrimSpace(role); trimmed != "" {
		s.kernelRole = trimmed
	}
	s.mu.Unlock()
}

// AttachKernelLock binds an already-acquired KernelLock onto AppService before Start().
func (s *AppService) AttachKernelLock(lock *KernelLock, role string) {
	s.mu.Lock()
	s.kernelLock = lock
	if trimmed := strings.TrimSpace(role); trimmed != "" {
		s.kernelRole = trimmed
	}
	s.mu.Unlock()
}

// ControlToken returns the active loopback control plane bearer token.
func (s *AppService) ControlToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.controlToken
}

// LocalGateway returns the bound local HTTP gateway server.
func (s *AppService) LocalGateway() *gateway.LocalServer {
	return s.localGW
}

// EventBus returns the control plane SSE event bus.
func (s *AppService) EventBus() *ControlEventBus {
	return s.eventBus
}

// SetSessionRoute registers or hot-updates a session-level routing policy.
func (s *AppService) SetSessionRoute(pol gateway.SessionRoutePolicy) gateway.SessionRoutePolicy {
	return s.sessionStore.Set(pol)
}

// DeleteSessionRoute removes an active session routing policy.
func (s *AppService) DeleteSessionRoute(sessionID string) {
	s.sessionStore.Delete(sessionID)
}

// ListSessionRoutes returns all active session routing policies with session_token redacted.
func (s *AppService) ListSessionRoutes() []gateway.SessionRoutePolicy {
	return s.sessionStore.ListSanitized()
}

// CancelSessionStreams immediately cancels in-flight non-terminal agent streams for sessionID.
func (s *AppService) CancelSessionStreams(sessionID string) int {
	if s.localGW == nil {
		return 0
	}
	return s.localGW.CancelSessionStreams(sessionID)
}

// Start acquires kernel.lock (if not already held), then initializes and launches the embedded CPA engine,
// keep-awake manager, quota collector, tsnet mesh node, local universal streaming gateway, and runtime.json.
func (s *AppService) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return context.Canceled
	}
	s.mu.RUnlock()

	// 0. Enforce kernel.lock BEFORE touching tsnet state or embedded cpa-config.yaml (TECH_SPEC_WORKBENCH §3.1).
	if s.configDir != "" {
		s.mu.Lock()
		lock := s.kernelLock
		if lock == nil {
			lock = NewKernelLock(s.configDir)
		}
		s.mu.Unlock()
		if !lock.Locked() {
			acquired, err := lock.TryAcquire()
			if err != nil {
				return fmt.Errorf("acquire kernel lock: %w", err)
			}
			if !acquired {
				return ErrKernelLocked
			}
			s.mu.Lock()
			s.kernelLock = lock
			s.mu.Unlock()
		}
	}

	if s.runtimeNode() == nil && s.runtimeEngine() == nil && s.hooks != nil && s.hooks.InitRuntime != nil {
		node, engine, err := s.hooks.InitRuntime()
		if err != nil {
			s.releaseKernelLock()
			return fmt.Errorf("init runtime: %w", err)
		}
		s.mu.RLock()
		closedNow := s.closed
		s.mu.RUnlock()
		if ctx.Err() != nil || closedNow {
			if node != nil {
				_ = node.Close()
			}
			if engine != nil {
				sdCtx, done := context.WithTimeout(context.Background(), 2*time.Second)
				_ = engine.Shutdown(sdCtx)
				done()
			}
			s.releaseKernelLock()
			if err := ctx.Err(); err != nil {
				return err
			}
			return context.Canceled
		}
		s.attachRuntime(node, engine)
	}

	s.mu.Lock()
	if s.closed || ctx.Err() != nil {
		s.mu.Unlock()
		_ = s.Shutdown()
		if err := ctx.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if s.controlToken == "" {
		tok, err := GenerateControlToken()
		if err != nil {
			s.mu.Unlock()
			_ = s.Shutdown()
			return fmt.Errorf("generate control token: %w", err)
		}
		s.controlToken = tok
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.cpaExitErr = ""
	s.startedAtUnix = time.Now().Unix()
	cfg := s.cfg.Clone()
	role := s.kernelRole
	controlToken := s.controlToken
	startedAt := s.startedAtUnix
	s.mu.Unlock()

	// 1. Start embedded CLIProxyAPI/v8 SDK engine on internal loopback port.
	if eng := s.runtimeEngine(); eng != nil {
		go func() {
			if err := eng.Run(runCtx); err != nil && runCtx.Err() == nil {
				s.handleCPAExit(err)
			}
		}()
		if err := eng.WaitReady(runCtx); err != nil {
			log.Printf("embermesh: embedded cpa wait ready warning: %v", err)
		} else {
			s.autoSyncLocalCredentials(runCtx)
		}
	}

	// 2. Sync KeepAwake state.
	if s.keepAwakeMgr != nil && cfg.KeepAwake {
		if err := s.keepAwakeMgr.SetEnabled(true); err != nil {
			log.Printf("embermesh: enable keepawake: %v", err)
		}
	}

	// 3. Start Track 1 + Track 2 quota collector.
	if col := s.runtimeCollector(); col != nil {
		col.Start(runCtx)
	}

	// 4. Start embedded tsnet mesh node non-blockingly.
	if node := s.runtimeNode(); node != nil {
		if err := node.Start(runCtx, s.inbound); err != nil {
			log.Printf("embermesh: start tsnet node warning: %v", err)
		}
	}

	// 5. Start local universal streaming gateway strictly on 127.0.0.1:<port>.
	if s.localGW != nil {
		if err := runCtx.Err(); err != nil {
			_ = s.Shutdown()
			return err
		}
		if err := s.localGW.Start(cfg.LocalGatewayPort); err != nil {
			_ = s.Shutdown()
			return fmt.Errorf("start local gateway: %w", err)
		}
		s.mu.Lock()
		closedAfterStart := s.closed
		if !closedAfterStart {
			s.gatewayReady = true
		}
		s.mu.Unlock()
		if closedAfterStart {
			sdCtx, done := context.WithTimeout(context.Background(), 2*time.Second)
			_ = s.localGW.Shutdown(sdCtx)
			done()
			if s.configDir != "" {
				_ = CleanupRuntimeInfo(s.configDir, os.Getpid())
			}
			return context.Canceled
		}
		if s.configDir != "" {
			if err := WriteRuntimeInfo(s.configDir, RuntimeInfo{
				PID:           os.Getpid(),
				Role:          role,
				Version:       AppVersion,
				GatewayAddr:   s.localGW.Addr(),
				ControlToken:  controlToken,
				StartedAtUnix: startedAt,
			}); err != nil {
				log.Printf("embermesh: write runtime.json warning: %v", err)
			}
		}
	}

	s.migrateLegacyApprovedHostnames(s.currentPeers())
	s.updateTrayUI()
	return nil
}

func (s *AppService) releaseKernelLock() {
	s.mu.Lock()
	lock := s.kernelLock
	s.kernelLock = nil
	s.mu.Unlock()
	if lock != nil {
		_ = lock.Release()
	}
}

// Shutdown cleanly stops the local gateway, SSE event bus, keep-awake state, tsnet node,
// embedded CPA engine, runtime.json metadata, and kernel.lock. Safe to call multiple times.
func (s *AppService) Shutdown() error {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	// Mark closed and disarm debounce timer FIRST so no concurrent recordServed/recordFailover
	// callback can spawn a dangling time.AfterFunc timer during or after teardown.
	s.closed = true
	s.gatewayReady = false
	cancel := s.cancel
	s.cancel = nil
	if s.statsFlushTimer != nil {
		s.statsFlushTimer.Stop()
		s.statsFlushTimer = nil
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if s.eventBus != nil {
		s.eventBus.Close()
	}

	shutdownCtx, done := context.WithTimeout(context.Background(), 4*time.Second)
	defer done()

	if s.localGW != nil {
		_ = s.localGW.Shutdown(shutdownCtx)
	}
	if s.keepAwakeMgr != nil {
		_ = s.keepAwakeMgr.Close()
	}
	if node := s.runtimeNode(); node != nil {
		_ = node.Close()
	}
	if eng := s.runtimeEngine(); eng != nil {
		_ = eng.Shutdown(shutdownCtx)
	}
	if s.configDir != "" {
		_ = CleanupRuntimeInfo(s.configDir, os.Getpid())
	}
	s.releaseKernelLock()

	// Final forced flush of any pending debounced stats (bypassing s.closed strictly for
	// this shutdown flush), serialized via saveMu so all temp files are closed before return.
	s.flushDirtyStatsOnShutdown()
	return nil
}

func (s *AppService) handleCPAExit(err error) {
	if err == nil {
		return
	}
	log.Printf("embermesh: embedded cpa exited unexpectedly: %v", err)
	s.mu.Lock()
	s.cpaExitErr = err.Error()
	s.mu.Unlock()
	s.emit("cpa:exited", map[string]any{"error": err.Error()})
	s.emitMeshSnapshot()
}

func (s *AppService) GetConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Clone()
}

func (s *AppService) GetSelfStatus() quota.NodeStatus {
	nodeID, host := s.selfIdentity()
	active := 0
	if s.inbound != nil {
		active = s.inbound.ActiveStreamCount()
	}
	return s.runtimeCollector().BuildSelfNodeStatus(nodeID, host, s.GetConfig(), active, time.Now())
}

func (s *AppService) GetMeshSnapshot() (*MeshSnapshot, error) {
	return s.buildSnapshot(), nil
}

func (s *AppService) RefreshMesh() (*MeshSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if col := s.runtimeCollector(); col != nil {
		col.RefreshActiveNow(ctx)
	}
	if node := s.runtimeNode(); node != nil {
		node.RefreshPeers(ctx)
	}
	s.migrateLegacyApprovedHostnames(s.currentPeers())
	snap := s.buildSnapshot()
	s.publishSnapshot(snap)
	return snap, nil
}

// SetRoutingPolicy atomically switches global default routing mode and target node.
// Enforces PRD U-03 corporate code confidentiality confirmation on first switch to an unapproved remote/partner node.
func (s *AppService) SetRoutingPolicy(mode string, targetNodeID string, confirmExternal bool) error {
	return s.setGlobalRoutingPolicy(mode, targetNodeID, confirmExternal, false)
}

// SetUnifiedRoutingPolicy atomically switches global routing mode and target node while clearing
// any per-provider routing overrides so all providers route uniformly.
func (s *AppService) SetUnifiedRoutingPolicy(mode string, targetNodeID string, confirmExternal bool) error {
	return s.setGlobalRoutingPolicy(mode, targetNodeID, confirmExternal, true)
}

func (s *AppService) setGlobalRoutingPolicy(mode string, targetNodeID string, confirmExternal bool, clearOverrides bool) error {
	rm, err := parseRoutingMode(mode)
	if err != nil {
		return err
	}

	target := strings.TrimSpace(targetNodeID)
	selfID, selfHost := s.selfIdentity()
	peers := s.currentPeers()

	s.mu.Lock()
	canonicalTarget := s.resolveCanonicalPeerIDWith(target, selfID, selfHost, peers, s.cfg)
	isRemote := canonicalTarget != "" && !s.isSelfIdentifier(canonicalTarget, selfID, selfHost, s.cfg)
	if isRemote && !s.cfg.IsExternalNodeApproved(canonicalTarget) && !s.cfg.IsExternalNodeApproved(target) {
		if !confirmExternal {
			s.mu.Unlock()
			return ErrComplianceRequired
		}
		s.cfg.ApproveExternalNode(canonicalTarget)
	}
	s.cfg.RoutingMode = rm
	s.cfg.TargetNodeID = canonicalTarget
	if clearOverrides {
		s.cfg.ClearAllProviderRoutes()
	}
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

// SetProviderRoutingPolicy atomically configures an independent routing mode and target node
// for a single AI provider (e.g. "codex", "claude", "gemini"/Antigravity).
// Enforces PRD U-03 corporate code confidentiality confirmation on first switch to an unapproved remote/partner node.
func (s *AppService) SetProviderRoutingPolicy(provider, mode, targetNodeID string, confirmExternal bool) error {
	prov := config.NormalizeProviderKey(provider)
	if prov == "" {
		return s.SetRoutingPolicy(mode, targetNodeID, confirmExternal)
	}
	rm, err := parseRoutingMode(mode)
	if err != nil {
		return err
	}

	target := strings.TrimSpace(targetNodeID)
	selfID, selfHost := s.selfIdentity()
	peers := s.currentPeers()

	s.mu.Lock()
	canonicalTarget := s.resolveCanonicalPeerIDWith(target, selfID, selfHost, peers, s.cfg)
	isRemote := canonicalTarget != "" && !s.isSelfIdentifier(canonicalTarget, selfID, selfHost, s.cfg)
	if isRemote && !s.cfg.IsExternalNodeApproved(canonicalTarget) && !s.cfg.IsExternalNodeApproved(target) {
		if !confirmExternal {
			s.mu.Unlock()
			return ErrComplianceRequired
		}
		s.cfg.ApproveExternalNode(canonicalTarget)
	}
	s.cfg.SetProviderRoute(prov, rm, canonicalTarget)
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

// ClearProviderRoutingPolicy clears the per-provider routing override for one provider
// (or all providers when provider is empty) so traffic falls back to global default routing.
func (s *AppService) ClearProviderRoutingPolicy(provider string) error {
	prov := config.NormalizeProviderKey(provider)
	s.mu.Lock()
	if prov == "" {
		s.cfg.ClearAllProviderRoutes()
	} else {
		s.cfg.ClearProviderRoute(prov)
	}
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

// ApproveExternalNodes records one or more external nodes as confidentiality-approved,
// canonicalizing peer hostnames/aliases to NodeIDs whenever online metadata is available.
func (s *AppService) ApproveExternalNodes(nodeIDs []string) error {
	if len(nodeIDs) == 0 {
		return fmt.Errorf("at least one node_id is required")
	}
	canonical := make([]string, 0, len(nodeIDs))
	for _, raw := range nodeIDs {
		id := s.resolveCanonicalPeerID(raw)
		if id != "" && id != "self" {
			canonical = append(canonical, id)
		}
	}
	if len(canonical) == 0 {
		return fmt.Errorf("no valid external node_id supplied")
	}

	s.mu.Lock()
	s.cfg.ApproveExternalNodes(canonical...)
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

// SetNodeAlias updates or clears a local display alias for nodeID (or "self").
func (s *AppService) SetNodeAlias(nodeID, alias string) error {
	rawID := strings.TrimSpace(nodeID)
	if rawID == "" {
		return fmt.Errorf("node_id is required")
	}
	selfID, selfHost := s.selfIdentity()
	peers := s.currentPeers()

	s.mu.Lock()
	id := s.resolveCanonicalPeerIDWith(rawID, selfID, selfHost, peers, s.cfg)
	s.cfg.SetNodeAlias(id, alias)
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) isSelfIdentifier(target, selfID, selfHost string, cfg config.Config) bool {
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "self") {
		return true
	}
	if selfID != "" && t == selfID {
		return true
	}
	if selfHost != "" && strings.EqualFold(t, selfHost) {
		return true
	}
	if alias := cfg.GetNodeAlias("self"); alias != "" && strings.EqualFold(t, alias) {
		return true
	}
	if selfID != "" {
		if alias := cfg.GetNodeAlias(selfID); alias != "" && strings.EqualFold(t, alias) {
			return true
		}
	}
	if mapped, ok := cfg.ResolveNodeAlias(t); ok {
		if strings.EqualFold(mapped, "self") || (selfID != "" && mapped == selfID) {
			return true
		}
	}
	return false
}

func (s *AppService) resolveCanonicalPeerIDWith(raw, selfID, selfHost string, peers []quota.PeerNode, cfg config.Config) string {
	id := strings.TrimSpace(raw)
	if id == "" {
		return ""
	}
	if s.isSelfIdentifier(id, selfID, selfHost, cfg) {
		return "self"
	}
	for _, p := range peers {
		if p.NodeID == id {
			return p.NodeID
		}
	}
	if mapped, ok := cfg.ResolveNodeAlias(id); ok {
		if s.isSelfIdentifier(mapped, selfID, selfHost, cfg) {
			return "self"
		}
		return mapped
	}
	for _, p := range peers {
		if p.Hostname != "" && strings.EqualFold(p.Hostname, id) && p.NodeID != "" {
			return p.NodeID
		}
	}
	return id
}

func (s *AppService) resolveCanonicalPeerID(raw string) string {
	selfID, selfHost := s.selfIdentity()
	peers := s.currentPeers()
	cfg := s.GetConfig()
	return s.resolveCanonicalPeerIDWith(raw, selfID, selfHost, peers, cfg)
}

func (s *AppService) currentPeers() []quota.PeerNode {
	if s.peersOverride != nil {
		return s.peersOverride()
	}
	node := s.runtimeNode()
	if node == nil {
		return nil
	}
	return node.Peers()
}

func (s *AppService) migrateLegacyApprovedHostnames(peers []quota.PeerNode) {
	if len(peers) == 0 {
		return
	}
	changed := false
	s.mu.Lock()
	for _, p := range peers {
		if p.NodeID == "" || p.Hostname == "" || p.NodeID == p.Hostname {
			continue
		}
		if s.cfg.MigrateApprovedExternalNode(p.Hostname, p.NodeID) {
			changed = true
		}
	}
	s.mu.Unlock()
	if changed {
		_ = s.saveCurrentConfig()
	}
}

func parseRoutingMode(mode string) (config.RoutingMode, error) {
	rm := config.RoutingMode(strings.TrimSpace(mode))
	switch rm {
	case config.RoutingModeManual, config.RoutingModeFailover, config.RoutingModeSmartBurn:
		return rm, nil
	default:
		return "", fmt.Errorf("invalid routing mode: %s", mode)
	}
}

// saveCurrentConfig serializes config.json persistence and always flushes the latest in-memory config,
// preventing concurrent updates from overwriting newer state with stale snapshots.
func (s *AppService) saveCurrentConfig() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	cfgCopy := s.cfg.Clone()
	s.statsDirty = false
	if s.statsFlushTimer != nil {
		s.statsFlushTimer.Stop()
		s.statsFlushTimer = nil
	}
	s.mu.Unlock()
	return config.Save(s.configPath, cfgCopy)
}

// PatchHostPolicy validates and applies a field-level host policy patch atomically against the latest config.
func (s *AppService) PatchHostPolicy(patch HostPolicyPatch) error {
	var parsedMode config.LendingMode
	if patch.LendingMode != nil {
		parsedMode = config.LendingMode(strings.TrimSpace(*patch.LendingMode))
		switch parsedMode {
		case config.LendingModeLocked, config.LendingModeSharedWithReserve, config.LendingModeExpiringOnly:
		default:
			return fmt.Errorf("invalid lending mode: %s", *patch.LendingMode)
		}
	}
	if patch.ReservePrimaryPct != nil {
		v := *patch.ReservePrimaryPct
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 95 {
			return fmt.Errorf("reserve_primary_pct must be between 0 and 95")
		}
	}
	if patch.ReserveSecondaryPct != nil {
		v := *patch.ReserveSecondaryPct
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 95 {
			return fmt.Errorf("reserve_secondary_pct must be between 0 and 95")
		}
	}
	if patch.ExpiringOnlyMinutes != nil {
		v := *patch.ExpiringOnlyMinutes
		if v < 5 || v > 240 {
			return fmt.Errorf("expiring_only_minutes must be between 5 and 240")
		}
	}
	if patch.MaxConcurrentStreams != nil {
		v := *patch.MaxConcurrentStreams
		if v < config.MinConcurrentStreams || v > config.MaxConcurrentStreamsLimit {
			return fmt.Errorf("max_concurrent_streams must be between %d and %d", config.MinConcurrentStreams, config.MaxConcurrentStreamsLimit)
		}
	}

	s.mu.Lock()
	if patch.LendingMode != nil {
		s.cfg.LendingMode = parsedMode
	}
	if patch.ReservePrimaryPct != nil {
		s.cfg.ReservePrimaryPct = *patch.ReservePrimaryPct
	}
	if patch.ReserveSecondaryPct != nil {
		s.cfg.ReserveSecondaryPct = *patch.ReserveSecondaryPct
	}
	if patch.ExpiringOnlyMinutes != nil {
		s.cfg.ExpiringOnlyMinutes = *patch.ExpiringOnlyMinutes
	}
	if patch.MaxConcurrentStreams != nil {
		s.cfg.MaxConcurrentStreams = *patch.MaxConcurrentStreams
	}
	if patch.KeepAwake != nil {
		s.cfg.KeepAwake = *patch.KeepAwake
	}
	if patch.OwnerLabel != nil {
		s.cfg.OwnerLabel = strings.TrimSpace(*patch.OwnerLabel)
	}
	s.cfg.Normalize()
	keepAwake := s.cfg.KeepAwake
	s.mu.Unlock()

	if patch.KeepAwake != nil && s.keepAwakeMgr != nil {
		_ = s.keepAwakeMgr.SetEnabled(keepAwake)
	}
	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

// UpdateHostPolicy updates sovereign lending mode, reserve thresholds, concurrency, keep-awake, and label
// using the same strict validation bounds as PatchHostPolicy.
func (s *AppService) UpdateHostPolicy(input HostPolicyInput) error {
	mode := input.LendingMode
	resPrimary := input.ReservePrimaryPct
	resSecondary := input.ReserveSecondaryPct
	expiring := input.ExpiringOnlyMinutes
	maxStreams := input.MaxConcurrentStreams
	keepAwake := input.KeepAwake
	ownerLabel := input.OwnerLabel
	return s.PatchHostPolicy(HostPolicyPatch{
		LendingMode:          &mode,
		ReservePrimaryPct:    &resPrimary,
		ReserveSecondaryPct:  &resSecondary,
		ExpiringOnlyMinutes:  &expiring,
		MaxConcurrentStreams: &maxStreams,
		KeepAwake:            &keepAwake,
		OwnerLabel:           &ownerLabel,
	})
}

// KillBorrowedStreams cancels all in-flight external inference streams and locks lending immediately (PRD U-03).
func (s *AppService) KillBorrowedStreams() (int, error) {
	killed := 0
	if s.inbound != nil {
		killed = s.inbound.KillAllStreams()
	}

	s.mu.Lock()
	s.cfg.LendingMode = config.LendingModeLocked
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return killed, err
	}
	s.emitMeshSnapshot()
	return killed, nil
}

func (s *AppService) SetPeerBlocked(nodeID string, blocked bool) error {
	rawID := strings.TrimSpace(nodeID)
	if rawID == "" {
		return fmt.Errorf("node_id is required")
	}
	selfID, selfHost := s.selfIdentity()
	peers := s.currentPeers()

	s.mu.Lock()
	id := s.resolveCanonicalPeerIDWith(rawID, selfID, selfHost, peers, s.cfg)
	if id == "" || s.isSelfIdentifier(id, selfID, selfHost, s.cfg) {
		s.mu.Unlock()
		return fmt.Errorf("cannot block local self node")
	}
	s.cfg.SetNodeBlocked(id, blocked)
	if !blocked && rawID != id {
		s.cfg.SetNodeBlocked(rawID, false)
	}
	cfgCopy := s.cfg.Clone()
	s.mu.Unlock()

	if node := s.runtimeNode(); node != nil {
		node.UpdateAuthConfig(cfgCopy.BlockedNodeIDs)
	}
	if blocked && s.inbound != nil {
		s.inbound.KillStreamsByNode(id)
	}
	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

// UpdateNetworkConfig hot-updates split-proxy URLs, Tailscale settings, owner label, and fallback flags atomically.
func (s *AppService) UpdateNetworkConfig(input NetworkConfigInput) error {
	upstreamProxy := strings.TrimSpace(input.UpstreamAIProxyURL)
	meshProxy := strings.TrimSpace(input.EnterpriseMeshProxyURL)

	// 1. Update tsnet enterprise mesh proxy isolation first (validates URL).
	if err := mesh.UpdateEnterpriseMeshProxy(meshProxy); err != nil {
		return fmt.Errorf("invalid enterprise mesh proxy url: %w", err)
	}

	// 2. Hot-update embedded CPA upstream AI proxy URL.
	if eng := s.runtimeEngine(); eng != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := eng.UpdateUpstreamProxy(ctx, cpa.ResolveUpstreamAIProxy(upstreamProxy))
		cancel()
		if err != nil {
			log.Printf("embermesh: hot-update cpa proxy warning: %v", err)
		}
	}

	s.mu.Lock()
	if input.OwnerLabel != nil {
		s.cfg.OwnerLabel = strings.TrimSpace(*input.OwnerLabel)
	}
	s.cfg.UpstreamAIProxyURL = upstreamProxy
	s.cfg.EnterpriseMeshProxyURL = meshProxy
	s.cfg.TailscaleAuthKey = strings.TrimSpace(input.TailscaleAuthKey)
	s.cfg.TailscaleControlURL = strings.TrimSpace(input.TailscaleControlURL)
	s.cfg.LocalGatewayAPIKey = strings.TrimSpace(input.LocalGatewayAPIKey)
	s.cfg.AllowCrossProtocolFallback = input.AllowCrossProtocolFallback
	s.cfg.Normalize()
	cfgCopy := s.cfg.Clone()
	s.mu.Unlock()

	if node := s.runtimeNode(); node != nil {
		node.UpdateAuthConfig(cfgCopy.BlockedNodeIDs)
	}
	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) StartTailscaleLogin(openBrowser bool) (string, error) {
	node := s.runtimeNode()
	if node == nil {
		return "", errors.New("mesh node unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	authURL, err := node.RequestInteractiveLogin(ctx)
	if err != nil {
		return "", err
	}
	if openBrowser && authURL != "" && s.hooks != nil && s.hooks.OpenURL != nil {
		_ = s.hooks.OpenURL(authURL)
	}
	return authURL, nil
}

func (s *AppService) StartProviderOAuth(provider string, openBrowser bool) (*cpa.OAuthStartResult, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	effectiveProxy := cpa.ResolveUpstreamAIProxy(s.GetConfig().UpstreamAIProxyURL)
	res, err := eng.StartOAuth(ctx, provider, effectiveProxy)
	if err != nil {
		return nil, err
	}
	if openBrowser && res.URL != "" && s.hooks != nil && s.hooks.OpenURL != nil {
		_ = s.hooks.OpenURL(res.URL)
	}
	return res, nil
}

func (s *AppService) PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := eng.GetOAuthStatus(ctx, state)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(res.Status, "ok") {
		for _, cred := range eng.ListCredentials() {
			s.setAutoImportSkipped(cred.Provider, false)
		}
		go func() {
			rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer rCancel()
			if col := s.runtimeCollector(); col != nil {
				col.RefreshActiveNow(rCtx)
			}
			s.emitMeshSnapshot()
		}()
	}
	return res, nil
}

func (s *AppService) SubmitProviderOAuthCallback(provider, state, redirectURL string) error {
	eng := s.runtimeEngine()
	if eng == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := eng.SubmitOAuthCallback(ctx, provider, state, redirectURL); err != nil {
		return err
	}
	if canon := quota.CanonicalProvider(provider); canon != "" {
		s.setAutoImportSkipped(canon, false)
	}
	go func() {
		rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer rCancel()
		if col := s.runtimeCollector(); col != nil {
			col.RefreshActiveNow(rCtx)
		}
		s.emitMeshSnapshot()
	}()
	return nil
}

func (s *AppService) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return []cpa.DetectedLocalAuth{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return eng.DetectLocalCredentials(ctx), nil
}

// SyncLocalCredentials imports locally signed-in client accounts (Antigravity, Codex,
// Claude Code) into embedded CPA without browser OAuth callbacks.
func (s *AppService) SyncLocalCredentials(provider string) ([]string, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	target := strings.ToLower(strings.TrimSpace(provider))
	if target == "" || target == "all" {
		target = "all"
	} else {
		target = quota.CanonicalProvider(target)
	}

	var imported []string
	var lastErr error

	tryOne := func(canon, displayName string, fn func(context.Context) error) {
		if target != "all" && target != canon {
			return
		}
		if err := fn(ctx); err != nil {
			if target != "all" {
				lastErr = err
			}
			return
		}
		s.setAutoImportSkipped(canon, false)
		imported = append(imported, displayName)
	}

	tryOne("gemini", "Google Antigravity", eng.ImportLocalAntigravityAuth)
	tryOne("codex", "OpenAI Codex", func(c context.Context) error {
		return eng.ImportLocalCodexAuth(c, "")
	})
	tryOne("claude", "Claude Code", func(c context.Context) error {
		return eng.ImportLocalClaudeAuth(c, "")
	})

	if len(imported) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return []string{}, nil
	}

	if col := s.runtimeCollector(); col != nil {
		col.RefreshActiveNow(ctx)
	}
	s.emitMeshSnapshot()
	return imported, nil
}

func (s *AppService) autoSyncLocalCredentials(parentCtx context.Context) {
	eng := s.runtimeEngine()
	if eng == nil {
		return
	}
	cfg := s.GetConfig()
	existing := make(map[string]bool)
	for _, cred := range eng.ListCredentials() {
		if canon := quota.CanonicalProvider(cred.Provider); canon != "" {
			existing[canon] = true
		}
	}

	ctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
	defer cancel()

	if !existing["gemini"] && !cfg.IsAutoImportSkipped("gemini") {
		_ = eng.ImportLocalAntigravityAuth(ctx)
	}
	if !existing["codex"] && !cfg.IsAutoImportSkipped("codex") {
		_ = eng.ImportLocalCodexAuth(ctx, "")
	}
	if !existing["claude"] && !cfg.IsAutoImportSkipped("claude") {
		_ = eng.ImportLocalClaudeAuth(ctx, "")
	}
}

func (s *AppService) setAutoImportSkipped(canonicalProvider string, skipped bool) {
	p := quota.CanonicalProvider(canonicalProvider)
	if p == "" {
		return
	}
	s.mu.Lock()
	changed := s.cfg.IsAutoImportSkipped(p) != skipped
	if changed {
		s.cfg.SetAutoImportSkipped(p, skipped)
	}
	s.mu.Unlock()
	if changed {
		_ = s.saveCurrentConfig()
	}
}

func (s *AppService) ListLocalCredentials() ([]cpa.CredentialSummary, error) {
	eng := s.runtimeEngine()
	if eng == nil {
		return []cpa.CredentialSummary{}, nil
	}
	return eng.ListCredentials(), nil
}

func (s *AppService) RemoveLocalCredential(name string) error {
	eng := s.runtimeEngine()
	if eng == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	trimmed := strings.TrimSpace(name)
	var removedProvider string
	for _, cred := range eng.ListCredentials() {
		if cred.FileName == trimmed || cred.ID == trimmed {
			removedProvider = quota.CanonicalProvider(cred.Provider)
			break
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := eng.DeleteCredential(ctx, name); err != nil {
		return err
	}

	// If the user explicitly removed the last credential for a provider, remember
	// that choice so restarting EmberMesh respects zero-credential borrower mode.
	if removedProvider != "" {
		stillHas := false
		for _, cred := range eng.ListCredentials() {
			if quota.CanonicalProvider(cred.Provider) == removedProvider {
				stillHas = true
				break
			}
		}
		if !stillHas {
			s.setAutoImportSkipped(removedProvider, true)
		}
	}

	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error) {
	cfg := s.GetConfig()
	return agentcfg.GetSnippets(cfg.LocalGatewayPort, cfg.LocalGatewayAPIKey), nil
}

func (s *AppService) ApplyAgentConfig(agentType string) (*agentcfg.ApplyResult, error) {
	cfg := s.GetConfig()
	res, err := agentcfg.Apply(agentType, "", cfg.LocalGatewayPort, cfg.LocalGatewayAPIKey)
	if err != nil {
		return nil, err
	}
	eng := s.runtimeEngine()
	if res != nil && res.Applied && eng != nil && strings.EqualFold(strings.TrimSpace(agentType), "codex") {
		hasCodex := false
		for _, cred := range eng.ListCredentials() {
			if quota.CanonicalProvider(cred.Provider) == "codex" {
				hasCodex = true
				break
			}
		}
		if !hasCodex {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			if errImport := eng.ImportLocalCodexAuth(ctx, ""); errImport == nil {
				s.setAutoImportSkipped("codex", false)
				if col := s.runtimeCollector(); col != nil {
					col.RefreshActiveNow(ctx)
				}
				s.emitMeshSnapshot()
				res.Message += "（已自动同步导入本机 ~/.codex/auth.json 凭证）"
			}
			cancel()
		}
	}
	return res, nil
}

func (s *AppService) SetMiniMode(mini bool) {
	s.mu.Lock()
	s.miniMode = mini
	s.mu.Unlock()
	if s.hooks != nil && s.hooks.SetMiniMode != nil {
		s.hooks.SetMiniMode(mini)
	}
	s.emitMeshSnapshot()
}

func (s *AppService) SetWindowPinned(pinned bool) {
	s.mu.Lock()
	s.windowPinned = pinned
	s.mu.Unlock()
	if s.hooks != nil && s.hooks.SetPinned != nil {
		s.hooks.SetPinned(pinned)
	}
	s.emitMeshSnapshot()
}

func (s *AppService) HideToTray() {
	if s.hooks != nil && s.hooks.HideWindow != nil {
		s.hooks.HideWindow()
	}
}

// SetThemeMode validates and persists the UI appearance preference ("system" | "light" | "dark").
func (s *AppService) SetThemeMode(mode string) error {
	tm := config.ThemeMode(strings.ToLower(strings.TrimSpace(mode)))
	switch tm {
	case config.ThemeModeSystem, config.ThemeModeLight, config.ThemeModeDark:
	default:
		return fmt.Errorf("invalid theme mode: %s", mode)
	}

	s.mu.Lock()
	s.cfg.ThemeMode = tm
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	if s.hooks != nil && s.hooks.OnThemeChanged != nil {
		s.hooks.OnThemeChanged(tm)
	}
	s.emitMeshSnapshot()
	return nil
}

// CycleThemeMode advances the appearance mode in order: system -> light -> dark -> system.
func (s *AppService) CycleThemeMode() (config.ThemeMode, error) {
	cur := s.GetConfig().ThemeMode
	var next config.ThemeMode
	switch cur {
	case config.ThemeModeSystem:
		next = config.ThemeModeLight
	case config.ThemeModeLight:
		next = config.ThemeModeDark
	default:
		next = config.ThemeModeSystem
	}
	if err := s.SetThemeMode(string(next)); err != nil {
		return cur, err
	}
	return next, nil
}

const maxRecentOutboundRecords = 15

func (s *AppService) trackOutboundRequest(cand gateway.RouteCandidate, meta gateway.RequestMeta, wasFailover bool) func(statusCode int, servedProvider string, remainingPct float64) {
	startedAt := time.Now()
	prov := cand.TargetProvider
	if prov == "" {
		prov = meta.PreferredProvider
	}

	s.mu.Lock()
	s.outboundSeq++
	id := s.outboundSeq
	s.outboundInFlight[id] = outboundInFlightEntry{
		nodeID:    cand.NodeID,
		nodeName:  cand.Hostname,
		isSelf:    cand.IsSelf,
		isPartner: cand.IsPartner,
		provider:  prov,
		model:     meta.Model,
	}
	s.mu.Unlock()

	if !wasFailover && strings.TrimSpace(meta.SessionID) != "" {
		s.eventBus.Publish("outbound_start", quota.OutboundStartEvent{
			SessionID: meta.SessionID,
			Source:    meta.Source,
		})
	}

	snap := s.buildSnapshot()
	s.emit("mesh:outbound_updated", snap.Outbound)
	s.publishSnapshot(snap)

	var once sync.Once
	return func(statusCode int, servedProvider string, remainingPct float64) {
		once.Do(func() {
			var completedRec *quota.OutboundRecord
			s.mu.Lock()
			delete(s.outboundInFlight, id)
			if statusCode > 0 {
				finalProv := servedProvider
				if finalProv == "" {
					finalProv = prov
				}
				if cand.IsSelf {
					s.sessionSelfCount++
				} else {
					s.sessionRemoteCount++
				}
				rec := quota.OutboundRecord{
					ID:            fmt.Sprintf("req-%d", id),
					SessionID:     meta.SessionID,
					Source:        meta.Source,
					TimestampUnix: time.Now().Unix(),
					NodeID:        cand.NodeID,
					NodeName:      cand.Hostname,
					IsSelf:        cand.IsSelf,
					IsPartner:     cand.IsPartner,
					Provider:      finalProv,
					Model:         meta.Model,
					Protocol:      meta.Protocol,
					StatusCode:    statusCode,
					DurationMs:    time.Since(startedAt).Milliseconds(),
					WasFailover:   wasFailover,
				}
				if remainingPct >= 0 {
					rec.RemainingPct = remainingPct
					rec.HasRemainingPct = true
				}
				completedRec = &rec
				// Prepend newest record and cap ring buffer at maxRecentOutboundRecords.
				s.outboundRecords = append([]quota.OutboundRecord{rec}, s.outboundRecords...)
				if len(s.outboundRecords) > maxRecentOutboundRecords {
					s.outboundRecords = s.outboundRecords[:maxRecentOutboundRecords]
				}
			}
			s.mu.Unlock()

			if completedRec != nil {
				s.eventBus.Publish("outbound_done", *completedRec)
			}
			after := s.buildSnapshot()
			s.emit("mesh:outbound_updated", after.Outbound)
			s.publishSnapshot(after)
		})
	}
}

func (s *AppService) selfIdentity() (string, string) {
	if node := s.runtimeNode(); node != nil {
		_, _, id, host, _ := node.State()
		return id, host
	}
	return "self", "local"
}

func (s *AppService) buildSnapshot() *MeshSnapshot {
	now := time.Now()

	meshState := "Offline"
	authURL := ""
	selfNodeID := "self"
	selfHost := "local"
	selfIP := ""

	if node := s.runtimeNode(); node != nil {
		meshState, authURL, selfNodeID, selfHost, selfIP = node.State()
	}
	rawPeers := s.currentPeers()

	cfg := s.GetConfig()
	peers := make([]quota.PeerNode, len(rawPeers))
	for i := range rawPeers {
		peers[i] = rawPeers[i].Clone()
	}

	autoRoutingActive := cfg.RoutingMode == config.RoutingModeFailover || cfg.RoutingMode == config.RoutingModeSmartBurn
	if !autoRoutingActive {
		for _, pol := range cfg.ProviderRoutes {
			if pol.RoutingMode == config.RoutingModeFailover || pol.RoutingMode == config.RoutingModeSmartBurn {
				autoRoutingActive = true
				break
			}
		}
	}

	var pendingCompliance []string
	for i := range peers {
		peers[i].Alias = cfg.GetNodeAlias(peers[i].NodeID)
		approved := cfg.IsExternalNodeApproved(peers[i].NodeID) ||
			(peers[i].Hostname != "" && cfg.IsExternalNodeApproved(peers[i].Hostname))
		peers[i].IsApproved = approved
		if autoRoutingActive && peers[i].Online && !peers[i].IsBlocked && !approved && peers[i].NodeID != "" {
			pendingCompliance = append(pendingCompliance, peers[i].NodeID)
		}
	}
	slices.Sort(pendingCompliance)

	var activeStreams []quota.ActiveStreamInfo
	if s.inbound != nil {
		activeStreams = s.inbound.ActiveStreams()
	}
	if activeStreams == nil {
		activeStreams = []quota.ActiveStreamInfo{}
	}

	selfAlias := cfg.GetNodeAlias("self")
	if selfAlias == "" && selfNodeID != "" {
		selfAlias = cfg.GetNodeAlias(selfNodeID)
	}
	selfStatus := s.runtimeCollector().BuildSelfNodeStatus(selfNodeID, selfHost, cfg, len(activeStreams), now)
	selfPeer := quota.PeerNode{
		NodeID:         selfNodeID,
		Hostname:       selfHost,
		Alias:          selfAlias,
		TailscaleIP:    selfIP,
		IsSelf:         true,
		IsApproved:     true,
		Online:         true,
		ConnectionMode: "local",
		LatencyMs:      0,
		Status:         &selfStatus,
		LastSyncUnix:   now.Unix(),
	}

	gwAddr := fmt.Sprintf("127.0.0.1:%d", cfg.LocalGatewayPort)
	if s.localGW != nil && s.localGW.Addr() != "" {
		gwAddr = s.localGW.Addr()
	}

	s.mu.RLock()
	gwReady := s.gatewayReady
	cpaExitErr := s.cpaExitErr
	pinned := s.windowPinned
	mini := s.miniMode
	var lastFO *quota.FailoverEvent
	if s.lastFailover != nil {
		cp := *s.lastFailover
		lastFO = &cp
	}
	stats := s.cfg.LocalStats
	inFlightCount := len(s.outboundInFlight)
	var latestInFlight outboundInFlightEntry
	var maxID uint64
	for id, entry := range s.outboundInFlight {
		if id >= maxID {
			maxID = id
			latestInFlight = entry
		}
	}
	recordsCopy := make([]quota.OutboundRecord, len(s.outboundRecords))
	copy(recordsCopy, s.outboundRecords)
	selfCnt := s.sessionSelfCount
	remoteCnt := s.sessionRemoteCount
	s.mu.RUnlock()

	if stats.StatsDate != now.Format("2006-01-02") {
		stats.TodayServedCount = 0
	}

	target := cfg.TargetNodeID
	if target == "" {
		target = selfNodeID
	}

	// Predict which node will serve the next request under the active routing strategy.
	nextRoute := computeNextRoutePreview(cfg, selfStatus, peers, now)

	outbound := quota.OutboundActivity{
		InFlightCount:      inFlightCount,
		ActiveNodeID:       latestInFlight.nodeID,
		ActiveNodeName:     latestInFlight.nodeName,
		ActiveIsSelf:       latestInFlight.isSelf,
		ActiveIsPartner:    latestInFlight.isPartner,
		ActiveProvider:     latestInFlight.provider,
		ActiveModel:        latestInFlight.model,
		SessionSelfCount:   selfCnt,
		SessionRemoteCount: remoteCnt,
		NextRoute:          nextRoute,
		RecentRecords:      recordsCopy,
	}

	return &MeshSnapshot{
		GatewayAddr:              gwAddr,
		GatewayRunning:           gwReady && s.localGW != nil && cpaExitErr == "",
		RuntimeError:             cpaExitErr,
		MeshState:                meshState,
		MeshAuthURL:              authURL,
		ThemeMode:                string(cfg.ThemeMode),
		RoutingMode:              string(cfg.RoutingMode),
		TargetNodeID:             target,
		ProviderRoutes:           cfg.ProviderRoutes,
		NodeAliases:              cfg.NodeAliases,
		PendingComplianceNodeIDs: pendingCompliance,
		KeepAwake:                cfg.KeepAwake,
		WindowPinned:             pinned,
		MiniMode:                 mini,
		Self:                     selfPeer,
		Peers:                    peers,
		ActiveStreams:            activeStreams,
		Outbound:                 outbound,
		Stats:                    stats,
		LastFailover:             lastFO,
		UpdatedAtUnix:            now.Unix(),
	}
}

func computeNextRoutePreview(cfg config.Config, selfStatus quota.NodeStatus, peers []quota.PeerNode, now time.Time) quota.NextRoutePreview {
	cands := gateway.SelectCandidates(cfg, selfStatus, peers, gateway.RequestMeta{
		Protocol: quota.ProtocolResponses,
	}, now)
	if len(cands) == 0 {
		return quota.NextRoutePreview{
			NodeID:         selfStatus.NodeID,
			Hostname:       selfStatus.Hostname,
			OwnerLabel:     selfStatus.OwnerLabel,
			IsSelf:         true,
			HasCredentials: len(selfStatus.Providers) > 0,
		}
	}
	first := cands[0]
	preview := quota.NextRoutePreview{
		NodeID:    first.NodeID,
		Hostname:  first.Hostname,
		IsSelf:    first.IsSelf,
		IsPartner: first.IsPartner,
		Provider:  first.TargetProvider,
	}
	if first.IsSelf {
		preview.OwnerLabel = selfStatus.OwnerLabel
		preview.HasCredentials = len(selfStatus.Providers) > 0
		return preview
	}
	for _, p := range peers {
		if p.NodeID == first.NodeID || p.Hostname == first.Hostname {
			if p.Status != nil {
				preview.OwnerLabel = p.Status.OwnerLabel
				preview.HasCredentials = len(p.Status.Providers) > 0
			}
			break
		}
	}
	return preview
}

func (s *AppService) buildPublicStatus() PublicStatusSummary {
	snap := s.buildSnapshot()
	peers := make([]PublicNodeSummary, 0, len(snap.Peers))
	for _, p := range snap.Peers {
		peers = append(peers, toPublicNodeSummary(p))
	}
	return PublicStatusSummary{
		GatewayRunning: snap.GatewayRunning,
		MeshState:      snap.MeshState,
		RoutingMode:    snap.RoutingMode,
		TargetNodeID:   snap.TargetNodeID,
		Outbound: PublicOutboundSummary{
			InFlightCount:      snap.Outbound.InFlightCount,
			ActiveNodeName:     snap.Outbound.ActiveNodeName,
			ActiveIsSelf:       snap.Outbound.ActiveIsSelf,
			ActiveIsPartner:    snap.Outbound.ActiveIsPartner,
			ActiveProvider:     snap.Outbound.ActiveProvider,
			SessionSelfCount:   snap.Outbound.SessionSelfCount,
			SessionRemoteCount: snap.Outbound.SessionRemoteCount,
			NextRoute: PublicNextRoute{
				Hostname:       snap.Outbound.NextRoute.Hostname,
				OwnerLabel:     snap.Outbound.NextRoute.OwnerLabel,
				IsSelf:         snap.Outbound.NextRoute.IsSelf,
				IsPartner:      snap.Outbound.NextRoute.IsPartner,
				Provider:       snap.Outbound.NextRoute.Provider,
				HasCredentials: snap.Outbound.NextRoute.HasCredentials,
			},
		},
		Self:          toPublicNodeSummary(snap.Self),
		Peers:         peers,
		UpdatedAtUnix: snap.UpdatedAtUnix,
	}
}

func toPublicNodeSummary(p quota.PeerNode) PublicNodeSummary {
	summary := PublicNodeSummary{
		Hostname:  p.Hostname,
		IsSelf:    p.IsSelf,
		IsPartner: p.IsPartner,
		Online:    p.Online,
	}
	if p.Status != nil {
		summary.OwnerLabel = p.Status.OwnerLabel
		if len(p.Status.Providers) > 0 {
			summary.Providers = make([]PublicProviderSummary, 0, len(p.Status.Providers))
			for i := range p.Status.Providers {
				prov := &p.Status.Providers[i]
				item := PublicProviderSummary{Provider: prov.Provider}
				if rem, resetUnix, ok := quota.PrimaryWindowSummary(prov); ok {
					item.RemainingPct = rem
					item.ResetAtUnix = resetUnix
				}
				summary.Providers = append(summary.Providers, item)
			}
		}
	}
	return summary
}

func (s *AppService) emit(name string, data any) {
	if s.hooks != nil && s.hooks.Emit != nil {
		s.hooks.Emit(name, data)
	}
}

func (s *AppService) publishSnapshot(snap *MeshSnapshot) {
	if snap == nil {
		return
	}
	if s.hooks != nil && s.hooks.Emit != nil {
		s.emit("mesh:peers_updated", snap.Clone())
	}
	if s.eventBus != nil {
		s.eventBus.Publish("snapshot", snap.Clone())
	}
	if s.hooks != nil && s.hooks.OnSnapshot != nil {
		s.hooks.OnSnapshot(snap.Clone())
	}
	if s.hooks != nil && s.hooks.UpdateTray != nil {
		s.updateTrayUIWithSnapshot(snap.Clone())
	}
}

func (s *AppService) emitMeshSnapshot() {
	s.publishSnapshot(s.buildSnapshot())
}

func (s *AppService) scheduleStatsFlushLocked() {
	s.statsDirty = true
	if s.closed {
		return
	}
	if s.statsFlushTimer != nil {
		return
	}
	s.statsFlushTimer = time.AfterFunc(statsFlushDebounce, func() {
		s.flushDirtyStats()
	})
}

func (s *AppService) flushDirtyStats() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	dirty := s.statsDirty
	s.statsFlushTimer = nil
	s.mu.Unlock()
	if !dirty {
		return
	}
	_ = s.saveCurrentConfig()
}

// flushDirtyStatsOnShutdown performs the final synchronous config persistence on Shutdown,
// bypassing s.closed strictly for draining stats accumulated prior to teardown.
func (s *AppService) flushDirtyStatsOnShutdown() {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	if s.statsFlushTimer != nil {
		s.statsFlushTimer.Stop()
		s.statsFlushTimer = nil
	}
	if !s.statsDirty {
		s.mu.Unlock()
		return
	}
	cfgCopy := s.cfg.Clone()
	s.statsDirty = false
	s.mu.Unlock()
	_ = config.Save(s.configPath, cfgCopy)
}

func (s *AppService) recordServed(durationMs int64) {
	s.mu.Lock()
	s.cfg.RecordServedRequest(durationMs, time.Now())
	s.scheduleStatsFlushLocked()
	s.mu.Unlock()
	s.emitMeshSnapshot()
}

func (s *AppService) recordFailover(ev quota.FailoverEvent) {
	s.mu.Lock()
	cp := ev
	s.lastFailover = &cp
	s.cfg.RecordFailoverSaved(time.Now())
	s.scheduleStatsFlushLocked()
	s.mu.Unlock()
	if s.hooks != nil && s.hooks.OnFailover != nil {
		s.hooks.OnFailover(ev)
	}
	s.emitMeshSnapshot()
}
