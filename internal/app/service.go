package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"embermesh/internal/agentcfg"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/gateway"
	"embermesh/internal/keepawake"
	"embermesh/internal/mcpserver"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
)

const AppVersion = "0.1.0"

const ErrComplianceConfirmRequired = "COMPLIANCE_CONFIRM_REQUIRED"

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

type AppInfo struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	ConfigDir  string `json:"config_dir"`
	GatewayURL string `json:"gateway_url"`
}

type MeshSnapshot struct {
	GatewayAddr    string                        `json:"gateway_addr"`
	GatewayRunning bool                          `json:"gateway_running"`
	MeshState      string                        `json:"mesh_state"`
	MeshAuthURL    string                        `json:"mesh_auth_url,omitempty"`
	ThemeMode      string                        `json:"theme_mode"`
	RoutingMode    string                        `json:"routing_mode"`
	TargetNodeID   string                        `json:"target_node_id"`
	KeepAwake      bool                          `json:"keep_awake"`
	WindowPinned   bool                          `json:"window_pinned"`
	MiniMode       bool                          `json:"mini_mode"`
	Self           quota.PeerNode                `json:"self"`
	Peers          []quota.PeerNode              `json:"peers"`
	ActiveStreams  []quota.ActiveStreamInfo      `json:"active_streams"`
	Outbound       quota.OutboundActivity        `json:"outbound"`
	Stats          config.LocalContributionStats `json:"stats"`
	LastFailover   *quota.FailoverEvent          `json:"last_failover,omitempty"`
	UpdatedAtUnix  int64                         `json:"updated_at_unix"`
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
	PairingSecret              string  `json:"pairing_secret"`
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
	cfg                config.Config
	configDir          string
	configPath         string
	node               *mesh.Node
	engine             *cpa.EmbeddedEngine
	collector          *quota.Collector
	inbound            *gateway.InboundHandler
	localGW            *gateway.LocalServer
	keepAwakeMgr       *keepawake.Manager
	hooks              *RuntimeHooks
	baseTrayIcon       []byte
	lightTrayIcon      []byte
	lastFailover       *quota.FailoverEvent
	gatewayReady       bool
	windowPinned       bool
	miniMode           bool
	outboundSeq        uint64
	outboundInFlight   map[uint64]outboundInFlightEntry
	outboundRecords    []quota.OutboundRecord
	sessionSelfCount   int64
	sessionRemoteCount int64
	lastMCPRefresh     time.Time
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
	svc := &AppService{
		cfg:              cfg,
		configDir:        configDir,
		configPath:       filepath.Join(configDir, "config.json"),
		node:             node,
		engine:           engine,
		keepAwakeMgr:     keepawake.NewManager(),
		baseTrayIcon:     baseTrayIcon,
		lightTrayIcon:    AdaptTrayIconForLightSurface(baseTrayIcon),
		hooks:            hooks,
		windowPinned:     true,
		outboundInFlight: make(map[uint64]outboundInFlightEntry),
		outboundRecords:  make([]quota.OutboundRecord, 0, 15),
	}

	svc.collector = quota.NewCollector(engine, AppVersion, func() {
		svc.emitMeshSnapshot()
	})

	svc.inbound = gateway.NewInboundHandler(gateway.InboundDeps{
		GetConfig: func() config.Config {
			return svc.GetConfig()
		},
		GetSelfIdentity: func() (string, string) {
			return svc.selfIdentity()
		},
		GetSelfStatus: func(activeStreams int) quota.NodeStatus {
			nodeID, host := svc.selfIdentity()
			return svc.collector.BuildSelfNodeStatus(nodeID, host, svc.GetConfig(), activeStreams, time.Now())
		},
		FindProvider: func(provider string) (*quota.ProviderStatus, bool) {
			return svc.collector.FindProviderStatus(provider, time.Now())
		},
		CPABaseURL: func() string {
			if svc.engine == nil {
				return ""
			}
			return svc.engine.BaseURL()
		},
		CPAInternalKey: func() string {
			if svc.engine == nil {
				return ""
			}
			return svc.engine.InternalAPIKey
		},
		OnActiveChanged: func(streams []quota.ActiveStreamInfo) {
			svc.emit("mesh:active_streams", streams)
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
			if svc.node == nil {
				return nil
			}
			return svc.node.Peers()
		},
		CPABaseURL: func() string {
			if svc.engine == nil {
				return ""
			}
			return svc.engine.BaseURL()
		},
		CPAInternalKey: func() string {
			if svc.engine == nil {
				return ""
			}
			return svc.engine.InternalAPIKey
		},
		MeshTransport: func() http.RoundTripper {
			if svc.node == nil {
				return nil
			}
			return svc.node.MeshTransport()
		},
		OnPiggybackTelemetry: func(nodeID, provider string, remainingPct float64, resetUnix int64) {
			if svc.node != nil {
				svc.node.ApplyPiggybackTelemetry(nodeID, provider, remainingPct, resetUnix)
			}
		},
		OnFailover: func(ev quota.FailoverEvent) {
			svc.recordFailover(ev)
			svc.emit("mesh:failover_triggered", ev)
		},
		OnOutboundStart: func(cand gateway.RouteCandidate, meta gateway.RequestMeta, wasFailover bool) func(statusCode int, servedProvider string, remainingPct float64) {
			return svc.trackOutboundRequest(cand, meta, wasFailover)
		},
		MCPHandler: mcpserver.New(svc),
		StatusHandler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(svc.buildSnapshot())
		},
	})

	svc.attachRuntime(node, engine)

	return svc
}

func (s *AppService) attachRuntime(node *mesh.Node, engine *cpa.EmbeddedEngine) {
	s.mu.Lock()
	s.node = node
	s.engine = engine
	s.collector = quota.NewCollector(engine, AppVersion, func() {
		s.emitMeshSnapshot()
	})
	cfg := s.cfg
	s.mu.Unlock()

	if node != nil {
		node.UpdateAuthConfig(cfg.PairingSecret, cfg.BlockedNodeIDs)
		node.SetCallbacks(
			func(authURL string) {
				s.emit("mesh:login_required", authURL)
				if s.hooks != nil && s.hooks.OnLoginURL != nil && authURL != "" {
					s.hooks.OnLoginURL(authURL)
				}
				s.emitMeshSnapshot()
			},
			func() {
				s.emitMeshSnapshot()
			},
		)
	}
}

// Start initializes and launches the embedded CPA engine, keep-awake manager, quota collector,
// tsnet mesh node, and local universal streaming gateway.
func (s *AppService) Start(ctx context.Context) error {
	if s.node == nil && s.engine == nil && s.hooks != nil && s.hooks.InitRuntime != nil {
		node, engine, err := s.hooks.InitRuntime()
		if err != nil {
			return fmt.Errorf("init runtime: %w", err)
		}
		s.attachRuntime(node, engine)
	}

	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel = cancel
	cfg := s.cfg
	s.mu.Unlock()

	// 1. Start embedded CLIProxyAPI/v8 SDK engine on internal loopback port.
	if s.engine != nil {
		go func() {
			if err := s.engine.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("embermesh: embedded cpa exited: %v", err)
			}
		}()
		if err := s.engine.WaitReady(runCtx); err != nil {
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
	if s.collector != nil {
		s.collector.Start(runCtx)
	}

	// 4. Start embedded tsnet mesh node non-blockingly.
	if s.node != nil {
		if err := s.node.Start(runCtx, s.inbound); err != nil {
			log.Printf("embermesh: start tsnet node warning: %v", err)
		}
	}

	// 5. Start local universal streaming gateway strictly on 127.0.0.1:<port>.
	if s.localGW != nil {
		if err := s.localGW.Start(cfg.LocalGatewayPort); err != nil {
			log.Printf("embermesh: start local gateway warning: %v", err)
		} else {
			s.mu.Lock()
			s.gatewayReady = true
			s.mu.Unlock()
		}
	}

	s.updateTrayUI()
	return nil
}

// Shutdown cleanly stops the local gateway, keep-awake state, tsnet node, and embedded CPA engine.
func (s *AppService) Shutdown() error {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	shutdownCtx, done := context.WithTimeout(context.Background(), 4*time.Second)
	defer done()

	if s.localGW != nil {
		_ = s.localGW.Shutdown(shutdownCtx)
	}
	if s.keepAwakeMgr != nil {
		_ = s.keepAwakeMgr.Close()
	}
	if s.node != nil {
		_ = s.node.Close()
	}
	if s.engine != nil {
		_ = s.engine.Shutdown(shutdownCtx)
	}
	return nil
}

func (s *AppService) AppInfo() AppInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return AppInfo{
		Name:       "EmberMesh",
		Version:    AppVersion,
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		ConfigDir:  s.configDir,
		GatewayURL: fmt.Sprintf("http://127.0.0.1:%d/v1", s.cfg.LocalGatewayPort),
	}
}

func (s *AppService) GetConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *AppService) GetSelfStatus() quota.NodeStatus {
	nodeID, host := s.selfIdentity()
	active := 0
	if s.inbound != nil {
		active = s.inbound.ActiveStreamCount()
	}
	return s.collector.BuildSelfNodeStatus(nodeID, host, s.GetConfig(), active, time.Now())
}

func (s *AppService) GetMeshSnapshot() (*MeshSnapshot, error) {
	return s.buildSnapshot(), nil
}

func (s *AppService) RefreshMesh() (*MeshSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if s.collector != nil {
		s.collector.RefreshActiveNow(ctx)
	}
	if s.node != nil {
		s.node.RefreshPeers(ctx)
	}
	snap := s.buildSnapshot()
	s.emit("mesh:peers_updated", snap)
	s.updateTrayUI()
	return snap, nil
}

// SetRoutingPolicy atomically switches routing mode and target node.
// Enforces PRD U-03 corporate code confidentiality confirmation on first switch to an unapproved remote/partner node.
func (s *AppService) SetRoutingPolicy(mode string, targetNodeID string, confirmExternal bool) error {
	rm := config.RoutingMode(strings.TrimSpace(mode))
	switch rm {
	case config.RoutingModeManual, config.RoutingModeFailover, config.RoutingModeSmartBurn:
	default:
		return fmt.Errorf("invalid routing mode: %s", mode)
	}

	target := strings.TrimSpace(targetNodeID)
	selfID, selfHost := s.selfIdentity()
	isRemote := target != "" && target != "self" && target != selfID && target != selfHost

	s.mu.Lock()
	if isRemote && !s.cfg.IsExternalNodeApproved(target) {
		if !confirmExternal {
			s.mu.Unlock()
			return errors.New(ErrComplianceConfirmRequired)
		}
		s.cfg.ApproveExternalNode(target)
	}
	s.cfg.RoutingMode = rm
	s.cfg.TargetNodeID = target
	s.mu.Unlock()

	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

// saveCurrentConfig serializes config.json persistence and always flushes the latest in-memory config,
// preventing concurrent updates from overwriting newer state with stale snapshots.
func (s *AppService) saveCurrentConfig() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.RLock()
	cfgCopy := s.cfg
	s.mu.RUnlock()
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

// UpdateHostPolicy updates sovereign lending mode, reserve thresholds, concurrency, keep-awake, and label.
func (s *AppService) UpdateHostPolicy(input HostPolicyInput) error {
	lm := config.LendingMode(strings.TrimSpace(input.LendingMode))
	switch lm {
	case config.LendingModeLocked, config.LendingModeSharedWithReserve, config.LendingModeExpiringOnly:
	default:
		return fmt.Errorf("invalid lending mode: %s", input.LendingMode)
	}

	s.mu.Lock()
	s.cfg.LendingMode = lm
	if input.ReservePrimaryPct >= 0 {
		s.cfg.ReservePrimaryPct = input.ReservePrimaryPct
	}
	if input.ReserveSecondaryPct >= 0 {
		s.cfg.ReserveSecondaryPct = input.ReserveSecondaryPct
	}
	if input.ExpiringOnlyMinutes > 0 {
		s.cfg.ExpiringOnlyMinutes = input.ExpiringOnlyMinutes
	}
	if input.MaxConcurrentStreams > 0 {
		s.cfg.MaxConcurrentStreams = input.MaxConcurrentStreams
	}
	s.cfg.KeepAwake = input.KeepAwake
	s.cfg.OwnerLabel = strings.TrimSpace(input.OwnerLabel)
	s.cfg.Normalize()
	keepAwake := s.cfg.KeepAwake
	s.mu.Unlock()

	if s.keepAwakeMgr != nil {
		_ = s.keepAwakeMgr.SetEnabled(keepAwake)
	}
	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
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
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return fmt.Errorf("node_id is required")
	}

	s.mu.Lock()
	s.cfg.SetNodeBlocked(id, blocked)
	cfgCopy := s.cfg
	s.mu.Unlock()

	if s.node != nil {
		s.node.UpdateAuthConfig(cfgCopy.PairingSecret, cfgCopy.BlockedNodeIDs)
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

func (s *AppService) GeneratePairingSecret() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	secret := "em_pair_" + hex.EncodeToString(buf)

	s.mu.Lock()
	s.cfg.PairingSecret = secret
	cfgCopy := s.cfg
	s.mu.Unlock()

	if s.node != nil {
		s.node.UpdateAuthConfig(cfgCopy.PairingSecret, cfgCopy.BlockedNodeIDs)
	}
	if err := s.saveCurrentConfig(); err != nil {
		return "", err
	}
	s.emitMeshSnapshot()
	return secret, nil
}

// UpdateNetworkConfig hot-updates split-proxy URLs, pairing secret, Tailscale settings, owner label, and fallback flags atomically.
func (s *AppService) UpdateNetworkConfig(input NetworkConfigInput) error {
	upstreamProxy := strings.TrimSpace(input.UpstreamAIProxyURL)
	meshProxy := strings.TrimSpace(input.EnterpriseMeshProxyURL)

	// 1. Update tsnet enterprise mesh proxy isolation first (validates URL).
	if err := mesh.UpdateEnterpriseMeshProxy(meshProxy); err != nil {
		return fmt.Errorf("invalid enterprise mesh proxy url: %w", err)
	}

	// 2. Hot-update embedded CPA upstream AI proxy URL.
	if s.engine != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.engine.UpdateUpstreamProxy(ctx, cpa.ResolveUpstreamAIProxy(upstreamProxy))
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
	s.cfg.PairingSecret = strings.TrimSpace(input.PairingSecret)
	s.cfg.TailscaleAuthKey = strings.TrimSpace(input.TailscaleAuthKey)
	s.cfg.TailscaleControlURL = strings.TrimSpace(input.TailscaleControlURL)
	s.cfg.LocalGatewayAPIKey = strings.TrimSpace(input.LocalGatewayAPIKey)
	s.cfg.AllowCrossProtocolFallback = input.AllowCrossProtocolFallback
	s.cfg.Normalize()
	cfgCopy := s.cfg
	s.mu.Unlock()

	if s.node != nil {
		s.node.UpdateAuthConfig(cfgCopy.PairingSecret, cfgCopy.BlockedNodeIDs)
	}
	if err := s.saveCurrentConfig(); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) StartTailscaleLogin(openBrowser bool) (string, error) {
	if s.node == nil {
		return "", errors.New("mesh node unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	authURL, err := s.node.RequestInteractiveLogin(ctx)
	if err != nil {
		return "", err
	}
	if openBrowser && authURL != "" && s.hooks != nil && s.hooks.OpenURL != nil {
		_ = s.hooks.OpenURL(authURL)
	}
	return authURL, nil
}

func (s *AppService) StartProviderOAuth(provider string, openBrowser bool) (*cpa.OAuthStartResult, error) {
	if s.engine == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	effectiveProxy := cpa.ResolveUpstreamAIProxy(s.GetConfig().UpstreamAIProxyURL)
	res, err := s.engine.StartOAuth(ctx, provider, effectiveProxy)
	if err != nil {
		return nil, err
	}
	if openBrowser && res.URL != "" && s.hooks != nil && s.hooks.OpenURL != nil {
		_ = s.hooks.OpenURL(res.URL)
	}
	return res, nil
}

func (s *AppService) PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error) {
	if s.engine == nil {
		return nil, errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := s.engine.GetOAuthStatus(ctx, state)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(res.Status, "ok") {
		for _, cred := range s.engine.ListCredentials() {
			s.setAutoImportSkipped(cred.Provider, false)
		}
		go func() {
			rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer rCancel()
			if s.collector != nil {
				s.collector.RefreshActiveNow(rCtx)
			}
			s.emitMeshSnapshot()
		}()
	}
	return res, nil
}

func (s *AppService) SubmitProviderOAuthCallback(provider, state, redirectURL string) error {
	if s.engine == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.engine.SubmitOAuthCallback(ctx, provider, state, redirectURL); err != nil {
		return err
	}
	if canon := quota.CanonicalProvider(provider); canon != "" {
		s.setAutoImportSkipped(canon, false)
	}
	go func() {
		rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer rCancel()
		if s.collector != nil {
			s.collector.RefreshActiveNow(rCtx)
		}
		s.emitMeshSnapshot()
	}()
	return nil
}

func (s *AppService) ImportLocalCodexAuth(customPath string) error {
	if s.engine == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.engine.ImportLocalCodexAuth(ctx, customPath); err != nil {
		return err
	}
	s.setAutoImportSkipped("codex", false)
	if s.collector != nil {
		s.collector.RefreshActiveNow(ctx)
	}
	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error) {
	if s.engine == nil {
		return []cpa.DetectedLocalAuth{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.engine.DetectLocalCredentials(ctx), nil
}

// SyncLocalCredentials imports locally signed-in client accounts (Antigravity, Codex,
// Claude Code) into embedded CPA without browser OAuth callbacks.
func (s *AppService) SyncLocalCredentials(provider string) ([]string, error) {
	if s.engine == nil {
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

	tryOne("gemini", "Google Antigravity", s.engine.ImportLocalAntigravityAuth)
	tryOne("codex", "OpenAI Codex", func(c context.Context) error {
		return s.engine.ImportLocalCodexAuth(c, "")
	})
	tryOne("claude", "Claude Code", func(c context.Context) error {
		return s.engine.ImportLocalClaudeAuth(c, "")
	})

	if len(imported) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return []string{}, nil
	}

	if s.collector != nil {
		s.collector.RefreshActiveNow(ctx)
	}
	s.emitMeshSnapshot()
	return imported, nil
}

func (s *AppService) autoSyncLocalCredentials(parentCtx context.Context) {
	if s.engine == nil {
		return
	}
	cfg := s.GetConfig()
	existing := make(map[string]bool)
	for _, cred := range s.engine.ListCredentials() {
		if canon := quota.CanonicalProvider(cred.Provider); canon != "" {
			existing[canon] = true
		}
	}

	ctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
	defer cancel()

	if !existing["gemini"] && !cfg.IsAutoImportSkipped("gemini") {
		_ = s.engine.ImportLocalAntigravityAuth(ctx)
	}
	if !existing["codex"] && !cfg.IsAutoImportSkipped("codex") {
		_ = s.engine.ImportLocalCodexAuth(ctx, "")
	}
	if !existing["claude"] && !cfg.IsAutoImportSkipped("claude") {
		_ = s.engine.ImportLocalClaudeAuth(ctx, "")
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
	if s.engine == nil {
		return []cpa.CredentialSummary{}, nil
	}
	return s.engine.ListCredentials(), nil
}

func (s *AppService) RemoveLocalCredential(name string) error {
	if s.engine == nil {
		return errors.New("embedded cpa engine unavailable")
	}
	trimmed := strings.TrimSpace(name)
	var removedProvider string
	for _, cred := range s.engine.ListCredentials() {
		if cred.FileName == trimmed || cred.ID == trimmed {
			removedProvider = quota.CanonicalProvider(cred.Provider)
			break
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.engine.DeleteCredential(ctx, name); err != nil {
		return err
	}

	// If the user explicitly removed the last credential for a provider, remember
	// that choice so restarting EmberMesh respects zero-credential borrower mode.
	if removedProvider != "" {
		stillHas := false
		for _, cred := range s.engine.ListCredentials() {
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
	if res != nil && res.Applied && s.engine != nil {
		normType := strings.ToLower(strings.TrimSpace(agentType))
		switch normType {
		case "codex":
			hasCodex := false
			for _, cred := range s.engine.ListCredentials() {
				if quota.CanonicalProvider(cred.Provider) == "codex" {
					hasCodex = true
					break
				}
			}
			if !hasCodex {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				if errImport := s.engine.ImportLocalCodexAuth(ctx, ""); errImport == nil {
					s.setAutoImportSkipped("codex", false)
					if s.collector != nil {
						s.collector.RefreshActiveNow(ctx)
					}
					s.emitMeshSnapshot()
					res.Message += "（已自动同步导入本机 ~/.codex/auth.json 凭证）"
				}
				cancel()
			}
		case "agy":
			hasGemini := false
			for _, cred := range s.engine.ListCredentials() {
				if quota.CanonicalProvider(cred.Provider) == "gemini" {
					hasGemini = true
					break
				}
			}
			if !hasGemini {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				if errImport := s.engine.ImportLocalAntigravityAuth(ctx); errImport == nil {
					s.setAutoImportSkipped("gemini", false)
					if s.collector != nil {
						s.collector.RefreshActiveNow(ctx)
					}
					s.emitMeshSnapshot()
					res.Message += "（已自动同步本机 Antigravity 登录凭证）"
				}
				cancel()
			}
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

// MCPSnapshot implements mcpserver.Controller for built-in :17890/mcp.
func (s *AppService) MCPSnapshot(forceRefresh bool) (string, any, error) {
	needRefresh := false
	if s.collector != nil {
		if forceRefresh {
			s.mu.Lock()
			if time.Since(s.lastMCPRefresh) >= 5*time.Second {
				s.lastMCPRefresh = time.Now()
				needRefresh = true
			}
			s.mu.Unlock()
		} else if s.collector.HasUnpolledCredentials() {
			s.mu.Lock()
			if time.Since(s.lastMCPRefresh) >= 5*time.Second {
				s.lastMCPRefresh = time.Now()
				needRefresh = true
			}
			s.mu.Unlock()
		}
	}
	if needRefresh {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s.collector.RefreshActiveNow(ctx)
		if forceRefresh && s.node != nil {
			s.node.RefreshPeers(ctx)
		}
		cancel()
	}
	snap := s.buildSnapshot()
	return formatMCPSummary(snap), snap, nil
}

// MCPSwitchRoute implements mcpserver.Controller.
func (s *AppService) MCPSwitchRoute(mode, targetNode string) (string, any, error) {
	cfg := s.GetConfig()
	nextMode := strings.TrimSpace(mode)
	if nextMode == "" {
		nextMode = string(cfg.RoutingMode)
	}
	nextTarget := strings.TrimSpace(targetNode)
	if nextTarget == "" {
		nextTarget = cfg.TargetNodeID
	}
	if err := s.SetRoutingPolicy(nextMode, nextTarget, true); err != nil {
		return "", nil, err
	}
	snap := s.buildSnapshot()
	return "已更新 EmberMesh 路由策略。\n\n" + formatMCPSummary(snap), snap, nil
}

// MCPSetLending implements mcpserver.Controller.
func (s *AppService) MCPSetLending(lendingMode string, killBorrowed bool) (string, any, error) {
	if killBorrowed {
		killed, err := s.KillBorrowedStreams()
		if err != nil {
			return "", nil, err
		}
		snap := s.buildSnapshot()
		return fmt.Sprintf("已掐断 %d 条在途外部借用流并锁定出借。\n\n%s", killed, formatMCPSummary(snap)), snap, nil
	}
	cfg := s.GetConfig()
	mode := strings.TrimSpace(lendingMode)
	if mode == "" {
		mode = string(cfg.LendingMode)
	}
	if err := s.UpdateHostPolicy(HostPolicyInput{
		LendingMode:          mode,
		ReservePrimaryPct:    cfg.ReservePrimaryPct,
		ReserveSecondaryPct:  cfg.ReserveSecondaryPct,
		ExpiringOnlyMinutes:  cfg.ExpiringOnlyMinutes,
		MaxConcurrentStreams: cfg.MaxConcurrentStreams,
		KeepAwake:            cfg.KeepAwake,
		OwnerLabel:           cfg.OwnerLabel,
	}); err != nil {
		return "", nil, err
	}
	snap := s.buildSnapshot()
	return "已更新本机出借主权策略。\n\n" + formatMCPSummary(snap), snap, nil
}

func formatMCPSummary(snap *MeshSnapshot) string {
	if snap == nil {
		return "EmberMesh snapshot unavailable"
	}
	var b strings.Builder
	ob := snap.Outbound
	effIsSelf := ob.NextRoute.IsSelf
	effIsPartner := ob.NextRoute.IsPartner
	effName := ob.NextRoute.Hostname
	if ob.NextRoute.OwnerLabel != "" {
		effName = ob.NextRoute.OwnerLabel
	}
	if ob.InFlightCount > 0 && ob.ActiveNodeName != "" {
		effIsSelf = ob.ActiveIsSelf
		effIsPartner = ob.ActiveIsPartner
		effName = ob.ActiveNodeName
	}

	sourceDesc := "本机自有额度"
	if !effIsSelf {
		if effIsPartner {
			sourceDesc = fmt.Sprintf("搭子设备 (%s)", effName)
		} else {
			sourceDesc = fmt.Sprintf("另一台机 (%s)", effName)
		}
	} else if !ob.NextRoute.HasCredentials && ob.InFlightCount == 0 {
		sourceDesc = "本机（未登录凭证）"
	}

	fmt.Fprintf(&b, "当前额度归属：%s\n", sourceDesc)
	fmt.Fprintf(&b, "路由模式：%s | 组网状态：%s | 本次会话：本机 %d 次 / 远端 %d 次\n",
		snap.RoutingMode, snap.MeshState, ob.SessionSelfCount, ob.SessionRemoteCount)

	allNodes := append([]quota.PeerNode{snap.Self}, snap.Peers...)
	for _, n := range allNodes {
		tag := "本机"
		if !n.IsSelf {
			if n.IsPartner {
				tag = "搭子"
			} else {
				tag = "远端"
			}
		}
		if n.Status == nil || len(n.Status.Providers) == 0 {
			fmt.Fprintf(&b, "- [%s] %s (%s): 无本地凭证\n", tag, n.Hostname, n.ConnectionMode)
			continue
		}
		var parts []string
		for _, p := range n.Status.Providers {
			title := formatProviderTitle(p)
			if len(p.Pools) > 0 {
				var sub []string
				for _, pool := range p.Pools {
					poolView := quota.ProviderStatus{Provider: p.Provider, Windows: pool.Windows}
					if rem, _, ok := quota.PrimaryWindowSummary(&poolView); ok {
						sub = append(sub, fmt.Sprintf("%s %.0f%%", pool.Label, rem))
					}
				}
				if len(sub) > 0 {
					parts = append(parts, fmt.Sprintf("%s (%s)", title, strings.Join(sub, " / ")))
					continue
				}
			}
			if rem, _, ok := quota.PrimaryWindowSummary(&p); ok {
				parts = append(parts, fmt.Sprintf("%s %.0f%%", title, rem))
			}
		}
		fmt.Fprintf(&b, "- [%s] %s (%s, %dms): %s\n", tag, n.Hostname, n.ConnectionMode, n.LatencyMs, strings.Join(parts, ", "))
	}
	return strings.TrimSpace(b.String())
}

func formatProviderTitle(p quota.ProviderStatus) string {
	base := p.DisplayName
	if base == "" {
		switch p.Provider {
		case "codex":
			base = "Codex"
		case "claude":
			base = "Claude"
		case "gemini":
			base = "Gemini"
		case "copilot":
			base = "Copilot"
		default:
			base = p.Provider
		}
	}
	plan := strings.TrimSpace(strings.ToLower(p.PlanType))
	if plan == "" || plan == "standard" {
		return base
	}
	return base + " " + strings.ToUpper(plan[:1]) + plan[1:]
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

	snap := s.buildSnapshot()
	s.emit("mesh:outbound_updated", snap.Outbound)
	s.emit("mesh:peers_updated", snap)
	s.updateTrayUIWithSnapshot(snap)

	var once sync.Once
	return func(statusCode int, servedProvider string, remainingPct float64) {
		once.Do(func() {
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
				}
				// Prepend newest record and cap ring buffer at maxRecentOutboundRecords.
				s.outboundRecords = append([]quota.OutboundRecord{rec}, s.outboundRecords...)
				if len(s.outboundRecords) > maxRecentOutboundRecords {
					s.outboundRecords = s.outboundRecords[:maxRecentOutboundRecords]
				}
			}
			s.mu.Unlock()

			after := s.buildSnapshot()
			s.emit("mesh:outbound_updated", after.Outbound)
			s.emit("mesh:peers_updated", after)
			s.updateTrayUIWithSnapshot(after)
		})
	}
}

func (s *AppService) selfIdentity() (string, string) {
	if s.node != nil {
		_, _, id, host, _ := s.node.State()
		return id, host
	}
	return "self", "local"
}

func (s *AppService) buildSnapshot() *MeshSnapshot {
	cfg := s.GetConfig()
	now := time.Now()

	meshState := "Offline"
	authURL := ""
	selfNodeID := "self"
	selfHost := "local"
	selfIP := ""
	var peers []quota.PeerNode

	if s.node != nil {
		meshState, authURL, selfNodeID, selfHost, selfIP = s.node.State()
		peers = s.node.Peers()
	}
	if peers == nil {
		peers = []quota.PeerNode{}
	}

	var activeStreams []quota.ActiveStreamInfo
	if s.inbound != nil {
		activeStreams = s.inbound.ActiveStreams()
	}
	if activeStreams == nil {
		activeStreams = []quota.ActiveStreamInfo{}
	}

	selfStatus := s.collector.BuildSelfNodeStatus(selfNodeID, selfHost, cfg, len(activeStreams), now)
	selfPeer := quota.PeerNode{
		NodeID:         selfNodeID,
		Hostname:       selfHost,
		TailscaleIP:    selfIP,
		IsSelf:         true,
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
		GatewayAddr:    gwAddr,
		GatewayRunning: gwReady,
		MeshState:      meshState,
		MeshAuthURL:    authURL,
		ThemeMode:      string(cfg.ThemeMode),
		RoutingMode:    string(cfg.RoutingMode),
		TargetNodeID:   target,
		KeepAwake:      cfg.KeepAwake,
		WindowPinned:   pinned,
		MiniMode:       mini,
		Self:           selfPeer,
		Peers:          peers,
		ActiveStreams:  activeStreams,
		Outbound:       outbound,
		Stats:          stats,
		LastFailover:   lastFO,
		UpdatedAtUnix:  now.Unix(),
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

func (s *AppService) emit(name string, data any) {
	if s.hooks != nil && s.hooks.Emit != nil {
		s.hooks.Emit(name, data)
	}
}

func (s *AppService) emitMeshSnapshot() {
	snap := s.buildSnapshot()
	s.emit("mesh:peers_updated", snap)
	if s.hooks != nil && s.hooks.OnSnapshot != nil {
		s.hooks.OnSnapshot(snap)
	}
	s.updateTrayUIWithSnapshot(snap)
}

func (s *AppService) updateTrayUI() {
	s.updateTrayUIWithSnapshot(s.buildSnapshot())
}

// RefreshTrayUI re-renders and pushes the system tray icon/tooltip for the latest
// snapshot (for example after the OS taskbar switches between light and dark themes).
func (s *AppService) RefreshTrayUI() {
	s.updateTrayUI()
}

func (s *AppService) updateTrayUIWithSnapshot(snap *MeshSnapshot) {
	if s.hooks == nil || s.hooks.UpdateTray == nil || snap == nil {
		return
	}

	// Determine effective active node (live in-flight request wins over predicted next route).
	effectiveNodeID := snap.Outbound.NextRoute.NodeID
	effectiveIsSelf := snap.Outbound.NextRoute.IsSelf
	effectiveIsPartner := snap.Outbound.NextRoute.IsPartner
	effectiveName := snap.Outbound.NextRoute.Hostname
	if snap.Outbound.InFlightCount > 0 && snap.Outbound.ActiveNodeName != "" {
		effectiveNodeID = snap.Outbound.ActiveNodeID
		effectiveIsSelf = snap.Outbound.ActiveIsSelf
		effectiveIsPartner = snap.Outbound.ActiveIsPartner
		effectiveName = snap.Outbound.ActiveNodeName
	}

	activeNode := snap.Self
	if !effectiveIsSelf {
		for _, p := range snap.Peers {
			if p.NodeID == effectiveNodeID || p.Hostname == effectiveName {
				activeNode = p
				break
			}
		}
	}

	bestPct := -1.0
	if activeNode.Status != nil {
		for i := range activeNode.Status.Providers {
			if rem, _, ok := quota.PrimaryWindowSummary(&activeNode.Status.Providers[i]); ok {
				if rem > bestPct {
					bestPct = rem
				}
			}
		}
	}

	badgeState := TrayStateHealthy
	if len(snap.ActiveStreams) > 0 {
		badgeState = TrayStateBorrowing
	} else if !effectiveIsSelf {
		badgeState = TrayStateRemoteQuota
	} else if snap.MeshState == "NeedsLogin" {
		badgeState = TrayStateWarning
	} else if bestPct >= 0 && bestPct <= 15 {
		badgeState = TrayStateCritical
	} else if bestPct >= 0 && bestPct <= 40 {
		badgeState = TrayStateWarning
	}

	iconGlyph := "💻"
	sourceLabel := "本机"
	if !effectiveIsSelf {
		if effectiveIsPartner {
			iconGlyph = "🤝"
			sourceLabel = "搭子:" + effectiveName
		} else {
			iconGlyph = "🏠"
			sourceLabel = "远端:" + effectiveName
		}
	}

	var label string
	if len(snap.ActiveStreams) > 0 {
		label = fmt.Sprintf(" ⚡代跑×%d", len(snap.ActiveStreams))
	} else if snap.Outbound.InFlightCount > 0 {
		label = fmt.Sprintf(" ⚡%s", iconGlyph)
	} else if bestPct >= 0 {
		label = fmt.Sprintf(" %s %.0f%%", iconGlyph, bestPct)
	} else {
		label = fmt.Sprintf(" %s EmberMesh", iconGlyph)
	}

	var tooltip string
	if snap.Outbound.InFlightCount > 0 {
		tooltip = fmt.Sprintf("🔥 正在消耗【%s】额度 (%s)", sourceLabel, snap.Outbound.ActiveProvider)
	} else {
		tooltip = fmt.Sprintf("EmberMesh · 当前走【%s】", sourceLabel)
		if bestPct >= 0 {
			tooltip += fmt.Sprintf(" (%.0f%%)", bestPct)
		}
		if snap.Outbound.SessionSelfCount > 0 || snap.Outbound.SessionRemoteCount > 0 {
			tooltip += fmt.Sprintf(" · 本机%d/远端%d", snap.Outbound.SessionSelfCount, snap.Outbound.SessionRemoteCount)
		}
	}
	if len(snap.ActiveStreams) > 0 {
		tooltip += fmt.Sprintf(" · 代跑中×%d", len(snap.ActiveStreams))
	}

	baseIcon := s.baseTrayIcon
	if s.hooks.IsLightTraySurface != nil && s.hooks.IsLightTraySurface() && len(s.lightTrayIcon) > 0 {
		baseIcon = s.lightTrayIcon
	}
	iconBytes := RenderTrayIconWithBadge(baseIcon, badgeState)
	s.hooks.UpdateTray(label, tooltip, iconBytes)
}

func (s *AppService) recordServed(durationMs int64) {
	s.mu.Lock()
	s.cfg.RecordServedRequest(durationMs, time.Now())
	s.mu.Unlock()
	_ = s.saveCurrentConfig()
	s.emitMeshSnapshot()
}

func (s *AppService) recordFailover(ev quota.FailoverEvent) {
	s.mu.Lock()
	cp := ev
	s.lastFailover = &cp
	s.cfg.RecordFailoverSaved(time.Now())
	s.mu.Unlock()
	_ = s.saveCurrentConfig()
	if s.hooks != nil && s.hooks.OnFailover != nil {
		s.hooks.OnFailover(ev)
	}
	s.emitMeshSnapshot()
}
