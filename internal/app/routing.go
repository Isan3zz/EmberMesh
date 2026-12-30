package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/gateway"
	"embermesh/internal/provider"
	"embermesh/internal/quota"
)

const ErrComplianceConfirmRequired = "COMPLIANCE_CONFIRM_REQUIRED"

// ErrComplianceRequired is returned when switching to an unapproved external peer
// without explicit user confidentiality confirmation (PRD U-03).
var ErrComplianceRequired = errors.New(ErrComplianceConfirmRequired)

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
func (s *AppService) SetProviderRoutingPolicy(providerKey, mode, targetNodeID string, confirmExternal bool) error {
	prov := provider.Normalize(providerKey)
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
// (or all providers when providerKey is empty) so traffic falls back to global default routing.
func (s *AppService) ClearProviderRoutingPolicy(providerKey string) error {
	prov := provider.Normalize(providerKey)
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

func (s *AppService) onNodePeersChanged() {
	s.migrateLegacyApprovedHostnames(s.currentPeers())
	s.emitMeshSnapshot()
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
