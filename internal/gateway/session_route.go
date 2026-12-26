package gateway

import (
	"crypto/subtle"
	"sort"
	"strings"
	"sync"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/quota"
)

// SessionRouteScope controls how a Studio thread session selects compute nodes.
type SessionRouteScope string

const (
	SessionScopeInherit   SessionRouteScope = "inherit"    // Follow tray global / per-provider routing config.
	SessionScopeManual    SessionRouteScope = "manual"     // Strictly lock target node (503 when unavailable, never silent fallback to self).
	SessionScopeFailover  SessionRouteScope = "failover"   // Prefer target node; failover to other approved nodes before first byte.
	SessionScopeSmartBurn SessionRouteScope = "smart_burn" // Prefer soonest-expiring approved active window (inherently includes failover).
)

// SessionRoutePolicy defines the mutable per-session compute route registered via /_embermesh/control/sessions/{id}/route.
type SessionRoutePolicy struct {
	SessionID                  string            `json:"session_id"`
	Scope                      SessionRouteScope `json:"scope"`
	TargetNodeID               string            `json:"target_node_id,omitempty"`
	AllowCrossProtocolFallback *bool             `json:"allow_cross_protocol_fallback,omitempty"`
	Label                      string            `json:"label,omitempty"`         // Local UI display label only; never transmitted remotely.
	SessionToken               string            `json:"session_token,omitempty"` // 32B random hex token; redacted on GET /sessions.
	UpdatedAtUnix              int64             `json:"updated_at_unix"`
}

// SessionRouteStore holds in-memory session routing policies for concurrent O(1) lookup.
type SessionRouteStore struct {
	mu       sync.RWMutex
	policies map[string]SessionRoutePolicy
}

func NewSessionRouteStore() *SessionRouteStore {
	return &SessionRouteStore{
		policies: make(map[string]SessionRoutePolicy),
	}
}

func ParseSessionRouteScope(raw string) (SessionRouteScope, bool) {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "-", "_")
	switch SessionRouteScope(norm) {
	case "", SessionScopeInherit:
		return SessionScopeInherit, true
	case SessionScopeManual:
		return SessionScopeManual, true
	case SessionScopeFailover:
		return SessionScopeFailover, true
	case SessionScopeSmartBurn:
		return SessionScopeSmartBurn, true
	default:
		return "", false
	}
}

// Set inserts or updates a session route policy.
// If SessionToken is empty on update and an existing policy already has one, the existing token is preserved.
func (s *SessionRouteStore) Set(pol SessionRoutePolicy) SessionRoutePolicy {
	if s == nil {
		return pol
	}
	pol.SessionID = strings.TrimSpace(pol.SessionID)
	pol.TargetNodeID = strings.TrimSpace(pol.TargetNodeID)
	pol.Label = strings.TrimSpace(pol.Label)
	pol.SessionToken = strings.TrimSpace(pol.SessionToken)
	if scope, ok := ParseSessionRouteScope(string(pol.Scope)); ok {
		pol.Scope = scope
	} else {
		pol.Scope = SessionScopeInherit
	}
	if pol.UpdatedAtUnix <= 0 {
		pol.UpdatedAtUnix = time.Now().Unix()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if pol.SessionToken == "" {
		if prev, exists := s.policies[pol.SessionID]; exists {
			pol.SessionToken = prev.SessionToken
		}
	}
	s.policies[pol.SessionID] = pol
	return pol
}

func (s *SessionRouteStore) Get(sessionID string) (SessionRoutePolicy, bool) {
	if s == nil {
		return SessionRoutePolicy{}, false
	}
	s.mu.RLock()
	pol, ok := s.policies[strings.TrimSpace(sessionID)]
	s.mu.RUnlock()
	return pol, ok
}

func (s *SessionRouteStore) Delete(sessionID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.policies, strings.TrimSpace(sessionID))
	s.mu.Unlock()
}

// ListSanitized returns all active session policies with SessionToken strictly cleared.
func (s *SessionRouteStore) ListSanitized() []SessionRoutePolicy {
	if s == nil {
		return []SessionRoutePolicy{}
	}
	s.mu.RLock()
	out := make([]SessionRoutePolicy, 0, len(s.policies))
	for _, pol := range s.policies {
		pol.SessionToken = ""
		out = append(out, pol)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].SessionID < out[j].SessionID
	})
	return out
}

func (s *SessionRouteStore) VerifyToken(sessionID, provided string) bool {
	pol, ok := s.Get(sessionID)
	if !ok || pol.SessionToken == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(pol.SessionToken), []byte(provided)) == 1
}

type routePrefixInfo struct {
	MatchedSession bool
	MatchedNode    bool
	Malformed      bool
	SessionID      string
	Source         string // "agent" | "terminal"
	NodeSelector   string
	ForwardPath    string
}

// stripRoutePrefix extracts optional /_s/<sid>[~term]/... or /_node/<selector>/... prefixes
// and restores the canonical upstream forwardPath.
func stripRoutePrefix(path string) routePrefixInfo {
	if strings.HasPrefix(path, "/_s/") {
		rest := strings.TrimPrefix(path, "/_s/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return routePrefixInfo{MatchedSession: true, Malformed: true}
		}
		rawKey := strings.TrimSpace(rest[:slash])
		fwd := rest[slash:]
		if rawKey == "" || fwd == "" || fwd == "/" {
			return routePrefixInfo{MatchedSession: true, Malformed: true}
		}
		source := "agent"
		sid := rawKey
		if strings.HasSuffix(rawKey, "~term") {
			source = "terminal"
			sid = strings.TrimSuffix(rawKey, "~term")
		}
		if sid == "" {
			return routePrefixInfo{MatchedSession: true, Malformed: true}
		}
		return routePrefixInfo{
			MatchedSession: true,
			SessionID:      sid,
			Source:         source,
			ForwardPath:    fwd,
		}
	}

	if strings.HasPrefix(path, "/_node/") {
		rest := strings.TrimPrefix(path, "/_node/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			return routePrefixInfo{MatchedNode: true, Malformed: true}
		}
		sel := strings.TrimSpace(rest[:slash])
		fwd := rest[slash:]
		if sel == "" || fwd == "" || fwd == "/" {
			return routePrefixInfo{MatchedNode: true, Malformed: true}
		}
		return routePrefixInfo{
			MatchedNode:  true,
			NodeSelector: sel,
			ForwardPath:  fwd,
		}
	}

	return routePrefixInfo{ForwardPath: path}
}

func isSmartBurnSelector(selector string) bool {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(selector)), "-", "_")
	return norm == "smart_burn"
}

// resolveSelectorTarget resolves a selector (NodeID, local alias, or hostname) into a canonical target ID.
// Resolution priority: exact NodeID > local NodeAliases (case-insensitive) > Hostname (case-insensitive).
func resolveSelectorTarget(selector string, cfg config.Config, selfStatus quota.NodeStatus, peers []quota.PeerNode) (targetID string, isSelf bool) {
	sel := strings.TrimSpace(selector)
	selfID := strings.TrimSpace(selfStatus.NodeID)
	if selfID == "" {
		selfID = "self"
	}
	if sel == "" || strings.EqualFold(sel, "self") || sel == selfID {
		return "self", true
	}

	// 1. Exact NodeID match against peers.
	for _, p := range peers {
		if p.NodeID == sel {
			return p.NodeID, false
		}
	}

	// 2. Local NodeAliases match (case-insensitive).
	if mappedID, ok := cfg.ResolveNodeAlias(sel); ok {
		if strings.EqualFold(mappedID, "self") || mappedID == selfID {
			return "self", true
		}
		return mappedID, false
	}

	// 3. Hostname match (case-insensitive) against self then peers.
	if selfStatus.Hostname != "" && strings.EqualFold(selfStatus.Hostname, sel) {
		return "self", true
	}
	for _, p := range peers {
		if p.Hostname != "" && strings.EqualFold(p.Hostname, sel) {
			return p.NodeID, false
		}
	}

	return sel, false
}
