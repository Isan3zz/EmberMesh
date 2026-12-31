package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/mesh"
)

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

func (s *AppService) LogoutTailscale() error {
	node := s.runtimeNode()
	if node == nil {
		return errors.New("mesh node unavailable")
	}
	if s.inbound != nil {
		s.inbound.KillAllStreams()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := node.Logout(ctx); err != nil {
		return err
	}
	s.emitMeshSnapshot()
	return nil
}

func (s *AppService) onNodeLoginRequired(authURL string) {
	s.emit("mesh:login_required", authURL)
	if authURL != "" {
		s.eventBus.Publish("login_url", map[string]string{"url": authURL})
	}
	if s.hooks != nil && s.hooks.OnLoginURL != nil && authURL != "" {
		s.hooks.OnLoginURL(authURL)
	}
	s.emitMeshSnapshot()
}
