package quota

import "slices"

type WindowState string

const (
	WindowStateIdleUnstarted WindowState = "idle_unstarted"
	WindowStateActive        WindowState = "active"
	WindowStateExhausted     WindowState = "exhausted"
)

const (
	WindowID5h = "window_5h"
	WindowID7d = "window_7d"
)

const (
	ProtocolResponses      = "responses"
	ProtocolOpenAIChat     = "openai_chat"
	ProtocolClaudeMessages = "claude_messages"
	ProtocolGemini         = "gemini"
)

const (
	RejectLendingLocked           = "lending_locked"
	RejectNotInExpiringWindow     = "not_in_expiring_window"
	RejectReserveThresholdReached = "reserve_threshold_reached"
	RejectMaxConcurrencyExceeded  = "max_concurrency_exceeded"
	RejectCallerBlocked           = "caller_blocked"
	RejectUpstreamRateLimited     = "upstream_rate_limited"
	RejectProviderUnavailable     = "provider_unavailable"
)

type QuotaWindow struct {
	ID           string      `json:"id"`
	Label        string      `json:"label"`
	State        WindowState `json:"state"`
	RemainingPct float64     `json:"remaining_pct"`
	ResetAtUnix  int64       `json:"reset_at_unix"`
}

type QuotaPool struct {
	ID                 string        `json:"id"`
	Label              string        `json:"label"`
	AvailableForCaller bool          `json:"available_for_caller"`
	SupportedProtocols []string      `json:"supported_protocols,omitempty"`
	AvailableModels    []string      `json:"available_models,omitempty"`
	Windows            []QuotaWindow `json:"windows"`
}

type ProviderStatus struct {
	Provider           string        `json:"provider"`
	DisplayName        string        `json:"display_name,omitempty"`
	PlanType           string        `json:"plan_type"`
	AvailableForCaller bool          `json:"available_for_caller"`
	SupportedProtocols []string      `json:"supported_protocols"`
	AvailableModels    []string      `json:"available_models,omitempty"`
	Windows            []QuotaWindow `json:"windows"`
	Pools              []QuotaPool   `json:"pools,omitempty"`
	TelemetrySource    string        `json:"telemetry_source"`
	UpdatedAtUnix      int64         `json:"updated_at_unix"`
	AccountCount       int           `json:"account_count,omitempty"`
}

type HostPolicyStatus struct {
	LendingMode          string  `json:"lending_mode"`
	ExpiringOnlyMinutes  int     `json:"expiring_only_minutes"`
	ReservePrimaryPct    float64 `json:"reserve_primary_pct"`
	ReserveSecondaryPct  float64 `json:"reserve_secondary_pct"`
	ActiveStreams        int     `json:"active_streams"`
	MaxConcurrentStreams int     `json:"max_concurrent_streams"`
}

type NodeStatus struct {
	NodeID                 string           `json:"node_id"`
	Hostname               string           `json:"hostname"`
	OwnerLabel             string           `json:"owner_label,omitempty"`
	OS                     string           `json:"os"`
	AppVersion             string           `json:"app_version"`
	UpstreamNetworkHealthy bool             `json:"upstream_network_healthy"`
	HostPolicy             HostPolicyStatus `json:"host_policy"`
	Providers              []ProviderStatus `json:"providers"`
}

type PeerNode struct {
	NodeID         string      `json:"node_id"`
	Hostname       string      `json:"hostname"`
	Alias          string      `json:"alias,omitempty"`
	TailscaleIP    string      `json:"tailscale_ip,omitempty"`
	IsSelf         bool        `json:"is_self"`
	IsPartner      bool        `json:"is_partner"`
	IsBlocked      bool        `json:"is_blocked"`
	IsApproved     bool        `json:"is_approved"`
	Online         bool        `json:"online"`
	ConnectionMode string      `json:"connection_mode"` // "local" | "p2p" | "derp" | "offline"
	DERPRegion     string      `json:"derp_region,omitempty"`
	LatencyMs      int         `json:"latency_ms"`
	Status         *NodeStatus `json:"status,omitempty"`
	LastSyncUnix   int64       `json:"last_sync_unix"`
	Error          string      `json:"error,omitempty"`
}

func (p QuotaPool) Clone() QuotaPool {
	out := p
	out.SupportedProtocols = slices.Clone(p.SupportedProtocols)
	out.AvailableModels = slices.Clone(p.AvailableModels)
	out.Windows = slices.Clone(p.Windows)
	return out
}

func (p ProviderStatus) Clone() ProviderStatus {
	out := p
	out.SupportedProtocols = slices.Clone(p.SupportedProtocols)
	out.AvailableModels = slices.Clone(p.AvailableModels)
	out.Windows = slices.Clone(p.Windows)
	if len(p.Pools) > 0 {
		out.Pools = make([]QuotaPool, len(p.Pools))
		for i := range p.Pools {
			out.Pools[i] = p.Pools[i].Clone()
		}
	}
	return out
}

func (s *NodeStatus) Clone() *NodeStatus {
	if s == nil {
		return nil
	}
	out := *s
	if len(s.Providers) > 0 {
		out.Providers = make([]ProviderStatus, len(s.Providers))
		for i := range s.Providers {
			out.Providers[i] = s.Providers[i].Clone()
		}
	}
	return &out
}

func (p PeerNode) Clone() PeerNode {
	out := p
	out.Status = p.Status.Clone()
	return out
}

// PoolAsProviderStatus extracts a specific sub-pool from a multi-pool ProviderStatus
// (e.g. "gemini" or "claude_gpt" under an Antigravity subscription) as a standalone
// ProviderStatus view so routing and lending guards evaluate that pool's exact windows.
func PoolAsProviderStatus(p *ProviderStatus, poolID string) (*ProviderStatus, bool) {
	if p == nil || len(p.Pools) == 0 {
		return nil, false
	}
	for i := range p.Pools {
		if p.Pools[i].ID != poolID {
			continue
		}
		pool := p.Pools[i]
		protocols := pool.SupportedProtocols
		if len(protocols) == 0 {
			protocols = p.SupportedProtocols
		}
		return &ProviderStatus{
			Provider:           p.Provider,
			DisplayName:        pool.Label,
			PlanType:           p.PlanType,
			AvailableForCaller: pool.AvailableForCaller,
			SupportedProtocols: protocols,
			AvailableModels:    pool.AvailableModels,
			Windows:            pool.Windows,
			TelemetrySource:    p.TelemetrySource,
			UpdatedAtUnix:      p.UpdatedAtUnix,
			AccountCount:       p.AccountCount,
		}, true
	}
	return nil, false
}

type ActiveStreamInfo struct {
	StreamID      string `json:"stream_id"`
	CallerNodeID  string `json:"caller_node_id"`
	CallerName    string `json:"caller_name"`
	Provider      string `json:"provider"`
	TargetNodeID  string `json:"target_node_id,omitempty"`
	StartedAtUnix int64  `json:"started_at_unix"`
}

type FailoverEvent struct {
	SessionID     string `json:"session_id,omitempty"`
	FromNode      string `json:"from_node"`
	ToNode        string `json:"to_node"`
	Provider      string `json:"provider"`
	Reason        string `json:"reason"`
	TimestampUnix int64  `json:"timestamp_unix"`
}

// NextRoutePreview predicts which node will serve the next local Agent request.
type NextRoutePreview struct {
	NodeID         string `json:"node_id"`
	Hostname       string `json:"hostname"`
	OwnerLabel     string `json:"owner_label,omitempty"`
	IsSelf         bool   `json:"is_self"`
	IsPartner      bool   `json:"is_partner"`
	Provider       string `json:"provider,omitempty"`
	HasCredentials bool   `json:"has_credentials"`
}

// OutboundRecord records zero-payload metadata of a locally initiated request so the user
// can see immediately whether local quota or a remote peer's quota was consumed.
type OutboundRecord struct {
	ID              string  `json:"id"`
	SessionID       string  `json:"session_id,omitempty"`
	Source          string  `json:"source,omitempty"` // "agent" | "terminal"
	TimestampUnix   int64   `json:"timestamp_unix"`
	NodeID          string  `json:"node_id"`
	NodeName        string  `json:"node_name"`
	IsSelf          bool    `json:"is_self"`
	IsPartner       bool    `json:"is_partner"`
	Provider        string  `json:"provider"`
	Model           string  `json:"model,omitempty"`
	Protocol        string  `json:"protocol"`
	StatusCode      int     `json:"status_code"`
	DurationMs      int64   `json:"duration_ms"`
	RemainingPct    float64 `json:"remaining_pct,omitempty"`
	HasRemainingPct bool    `json:"has_remaining_pct,omitempty"`
	WasFailover     bool    `json:"was_failover,omitempty"`
}

// OutboundStartEvent notifies turn attribution aggregators that a session-scoped
// gateway request has started so the settle barrier tracks in-flight requests accurately.
type OutboundStartEvent struct {
	SessionID string `json:"session_id,omitempty"`
	Source    string `json:"source,omitempty"`
}

// OutboundActivity summarizes live in-flight and recent outbound quota attribution.
type OutboundActivity struct {
	InFlightCount      int              `json:"in_flight_count"`
	ActiveNodeID       string           `json:"active_node_id,omitempty"`
	ActiveNodeName     string           `json:"active_node_name,omitempty"`
	ActiveIsSelf       bool             `json:"active_is_self"`
	ActiveIsPartner    bool             `json:"active_is_partner"`
	ActiveProvider     string           `json:"active_provider,omitempty"`
	ActiveModel        string           `json:"active_model,omitempty"`
	SessionSelfCount   int64            `json:"session_self_count"`
	SessionRemoteCount int64            `json:"session_remote_count"`
	NextRoute          NextRoutePreview `json:"next_route"`
	RecentRecords      []OutboundRecord `json:"recent_records"`
}
