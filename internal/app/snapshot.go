package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/quota"
)

type MeshSnapshot struct {
	GatewayAddr              string                                `json:"gateway_addr"`
	GatewayRunning           bool                                  `json:"gateway_running"`
	RuntimeError             string                                `json:"runtime_error,omitempty"`
	MeshState                string                                `json:"mesh_state"`
	MeshAccount              string                                `json:"mesh_account,omitempty"`
	MeshAuthURL              string                                `json:"mesh_auth_url,omitempty"`
	ThemeMode                string                                `json:"theme_mode"`
	RoutingMode              string                                `json:"routing_mode"`
	TargetNodeID             string                                `json:"target_node_id"`
	ProviderRoutes           map[string]config.ProviderRoutePolicy `json:"provider_routes,omitempty"`
	NodeAliases              map[string]string                     `json:"node_aliases,omitempty"`
	PendingComplianceNodeIDs []string                              `json:"pending_compliance_node_ids,omitempty"`
	KeepAwake                bool                                  `json:"keep_awake"`
	WindowPinned             bool                                  `json:"window_pinned"`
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
// omits MeshAccount, MeshAuthURL, TailscaleIP, SessionID, ActiveStreams caller IDs, and NodeAliases.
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
	meshAccount := ""
	authURL := ""
	selfNodeID := "self"
	selfHost := "local"
	selfIP := ""

	if node := s.runtimeNode(); node != nil {
		meshState, authURL, selfNodeID, selfHost, selfIP = node.State()
		meshAccount = node.Account()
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
	var lastFO *quota.FailoverEvent
	if s.lastFailover != nil {
		cp := *s.lastFailover
		lastFO = &cp
	}
	stats := s.stats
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
		MeshAccount:              meshAccount,
		MeshAuthURL:              authURL,
		ThemeMode:                string(cfg.ThemeMode),
		RoutingMode:              string(cfg.RoutingMode),
		TargetNodeID:             target,
		ProviderRoutes:           cfg.ProviderRoutes,
		NodeAliases:              cfg.NodeAliases,
		PendingComplianceNodeIDs: pendingCompliance,
		KeepAwake:                cfg.KeepAwake,
		WindowPinned:             pinned,
		Self:                     selfPeer,
		Peers:                    peers,
		ActiveStreams:            activeStreams,
		Outbound:                 outbound,
		Stats:                    stats,
		LastFailover:             lastFO,
		UpdatedAtUnix:            now.Unix(),
	}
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
}

func (s *AppService) emitMeshSnapshot() {
	s.publishSnapshot(s.buildSnapshot())
}

func (s *AppService) handlePublicStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s.buildPublicStatus())
}

func (s *AppService) buildInboundSelfStatus(activeStreams int) quota.NodeStatus {
	nodeID, host := s.selfIdentity()
	return s.runtimeCollector().BuildSelfNodeStatus(nodeID, host, s.GetConfig(), activeStreams, time.Now())
}

func (s *AppService) findInboundProvider(providerName string) (*quota.ProviderStatus, bool) {
	return s.runtimeCollector().FindProviderStatus(providerName, time.Now())
}

func (s *AppService) cpaBaseURL() string {
	if eng := s.runtimeEngine(); eng != nil {
		return eng.BaseURL()
	}
	return ""
}

func (s *AppService) cpaInternalKey() string {
	if eng := s.runtimeEngine(); eng != nil {
		return eng.InternalAPIKey
	}
	return ""
}

func (s *AppService) meshTransport() http.RoundTripper {
	if n := s.runtimeNode(); n != nil {
		return n.MeshTransport()
	}
	return nil
}
