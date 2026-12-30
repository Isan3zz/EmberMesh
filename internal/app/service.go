package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/gateway"
	"embermesh/internal/keepawake"
	"embermesh/internal/mesh"
	"embermesh/internal/quota"
	quotacollector "embermesh/internal/quota/collector"
)

const AppVersion = "0.1.0"

// RuntimeHooks bridges AppService events, window controls, and browser launch
// to the native desktop UI host without leaking UI framework types into core services.
type RuntimeHooks struct {
	InitRuntime    func() (*mesh.Node, *cpa.EmbeddedEngine, error)
	Emit           func(name string, data any)
	OnSnapshot     func(snap *MeshSnapshot)
	OnFailover     func(ev quota.FailoverEvent)
	OnLoginURL     func(url string)
	OnThemeChanged func(mode config.ThemeMode)
	OpenURL        func(rawURL string) error
	SetMiniMode    func(mini bool)
	SetPinned      func(pinned bool)
	HideWindow     func()
}

// AppService orchestrates EmberMesh's mesh node, embedded CPA engine, local gateway,
// quota collector, and native desktop UI state transitions.
type AppService struct {
	mu                 sync.RWMutex
	saveMu             sync.Mutex
	statsSaveMu        sync.Mutex
	shutdownMu         sync.Mutex
	cfg                config.Config
	configDir          string
	configPath         string
	stats              config.LocalContributionStats
	statsPath          string
	node               *mesh.Node
	engine             *cpa.EmbeddedEngine
	collector          *quotacollector.Collector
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

func NewAppService(
	cfg config.Config,
	configDir string,
	node *mesh.Node,
	engine *cpa.EmbeddedEngine,
	hooks *RuntimeHooks,
) *AppService {
	cfg.Normalize()

	trimmedDir := strings.TrimSpace(configDir)
	configPath := ""
	if trimmedDir != "" {
		configPath = filepath.Join(trimmedDir, "config.json")
	}
	loadedStats, statsPath := initStats(&cfg, trimmedDir, configPath)

	tok, err := GenerateControlToken()
	if err != nil {
		log.Printf("embermesh: initial control token generation failed: %v", err)
	}
	svc := &AppService{
		cfg:              cfg,
		configDir:        trimmedDir,
		configPath:       configPath,
		stats:            loadedStats,
		statsPath:        statsPath,
		node:             node,
		engine:           engine,
		sessionStore:     gateway.NewSessionRouteStore(),
		eventBus:         NewControlEventBus(),
		kernelRole:       "node",
		controlToken:     tok,
		keepAwakeMgr:     keepawake.NewManager(),
		hooks:            hooks,
		windowPinned:     true,
		outboundInFlight: make(map[uint64]outboundInFlightEntry),
		outboundRecords:  make([]quota.OutboundRecord, 0, maxRecentOutboundRecords),
	}

	svc.inbound = gateway.NewInboundHandler(gateway.InboundDeps{
		GetConfig:       svc.GetConfig,
		GetSelfIdentity: svc.selfIdentity,
		GetSelfStatus:   svc.buildInboundSelfStatus,
		FindProvider:    svc.findInboundProvider,
		CPABaseURL:      svc.cpaBaseURL,
		CPAInternalKey:  svc.cpaInternalKey,
		OnActiveChanged: svc.onInboundActiveChanged,
		OnRequestServed: svc.recordServed,
	})

	svc.localGW = gateway.NewLocalServer(gateway.LocalGatewayDeps{
		GetConfig:                svc.GetConfig,
		GetSelfStatus:            svc.GetSelfStatus,
		GetPeers:                 svc.currentPeers,
		CPABaseURL:               svc.cpaBaseURL,
		CPAInternalKey:           svc.cpaInternalKey,
		MeshTransport:            svc.meshTransport,
		OnPiggybackTelemetry:     svc.onPiggybackTelemetry,
		OnPiggybackPoolTelemetry: svc.onPiggybackPoolTelemetry,
		OnFailover:               svc.onGatewayFailover,
		OnOutboundStart:          svc.trackOutboundRequest,
		StatusHandler:            svc.handlePublicStatus,
		ControlHandler:           svc.ControlHandler(),
		SessionStore:             svc.sessionStore,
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

func (s *AppService) runtimeCollector() *quotacollector.Collector {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.collector
}

func (s *AppService) attachRuntime(node *mesh.Node, engine *cpa.EmbeddedEngine) {
	col := quotacollector.New(engine, AppVersion, s.emitMeshSnapshot)

	s.mu.Lock()
	s.node = node
	s.engine = engine
	s.collector = col
	cachePath := ""
	if s.configDir != "" {
		cachePath = filepath.Join(s.configDir, "model_catalog_cache.json")
	}
	blocked := s.cfg.Clone().BlockedNodeIDs
	s.mu.Unlock()

	if cachePath != "" {
		col.SetCatalogCachePath(cachePath)
	}
	if node != nil {
		node.UpdateAuthConfig(blocked)
		node.SetCallbacks(s.onNodeLoginRequired, s.onNodePeersChanged)
	}
}

// LocalGateway returns the bound local HTTP gateway server.
func (s *AppService) LocalGateway() *gateway.LocalServer { return s.localGW }

// EventBus returns the control plane SSE event bus.
func (s *AppService) EventBus() *ControlEventBus { return s.eventBus }

// SetSessionRoute registers or hot-updates a session-level routing policy.
func (s *AppService) SetSessionRoute(pol gateway.SessionRoutePolicy) gateway.SessionRoutePolicy {
	return s.sessionStore.Set(pol)
}

// DeleteSessionRoute removes an active session routing policy.
func (s *AppService) DeleteSessionRoute(sessionID string) { s.sessionStore.Delete(sessionID) }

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
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return context.Canceled
	}

	if err := s.acquireKernelLock(); err != nil {
		return err
	}
	if err := s.initRuntimeIfNeeded(ctx); err != nil {
		return err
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
	role, controlToken, startedAt := s.kernelRole, s.controlToken, s.startedAtUnix
	s.mu.Unlock()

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
	if s.keepAwakeMgr != nil && cfg.KeepAwake {
		if err := s.keepAwakeMgr.SetEnabled(true); err != nil {
			log.Printf("embermesh: enable keepawake: %v", err)
		}
	}
	if col := s.runtimeCollector(); col != nil {
		col.Start(runCtx)
	}
	if node := s.runtimeNode(); node != nil {
		if err := node.Start(runCtx, s.inbound); err != nil {
			log.Printf("embermesh: start tsnet node warning: %v", err)
		}
	}
	if err := s.startLocalGateway(runCtx, cfg.LocalGatewayPort, role, controlToken, startedAt); err != nil {
		return err
	}

	s.migrateLegacyApprovedHostnames(s.currentPeers())
	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) initRuntimeIfNeeded(ctx context.Context) error {
	if s.runtimeNode() != nil || s.runtimeEngine() != nil || s.hooks == nil || s.hooks.InitRuntime == nil {
		return nil
	}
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
	return nil
}

func (s *AppService) startLocalGateway(runCtx context.Context, port int, role, controlToken string, startedAt int64) error {
	if s.localGW == nil {
		return nil
	}
	if err := runCtx.Err(); err != nil {
		_ = s.Shutdown()
		return err
	}
	if err := s.localGW.Start(port); err != nil {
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
		_ = CleanupRuntimeInfo(s.configDir, os.Getpid())
		return context.Canceled
	}
	s.writeRuntimeInfo(role, controlToken, startedAt)
	return nil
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
	_ = CleanupRuntimeInfo(s.configDir, os.Getpid())
	s.releaseKernelLock()
	s.flushDirtyStatsOnShutdown()
	return nil
}

func (s *AppService) GetConfig() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Clone()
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
	cfgCopy.LocalStats = config.LocalContributionStats{}
	cfgPath := s.configPath
	s.mu.Unlock()
	if cfgPath == "" {
		return nil
	}
	return config.Save(cfgPath, cfgCopy)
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
