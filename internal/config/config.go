package config

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"embermesh/internal/fssec"
)

const (
	CurrentSchemaVersion        = 1
	DefaultLocalGatewayPort     = 17890
	MinReservePct               = 0.0
	MaxReservePct               = 95.0
	DefaultReservePrimaryPct    = 15.0
	DefaultReserveSecondaryPct  = 10.0
	MinExpiringOnlyMinutes      = 5
	MaxExpiringOnlyMinutes      = 240
	DefaultExpiringOnlyMinutes  = 60
	DefaultMaxConcurrentStreams = 2
	MinConcurrentStreams        = 1
	MaxConcurrentStreamsLimit   = 3
)

type RoutingMode string

const (
	RoutingModeManual    RoutingMode = "manual"
	RoutingModeFailover  RoutingMode = "failover"
	RoutingModeSmartBurn RoutingMode = "smart_burn"
)

// ProviderRoutePolicy defines an optional per-provider routing override
// (e.g. gemini/antigravity -> self, codex -> peer A, claude -> peer B).
type ProviderRoutePolicy struct {
	RoutingMode  RoutingMode `json:"routing_mode"`
	TargetNodeID string      `json:"target_node_id,omitempty"`
}

type LendingMode string

const (
	LendingModeLocked            LendingMode = "locked"
	LendingModeSharedWithReserve LendingMode = "shared_with_reserve"
	LendingModeExpiringOnly      LendingMode = "expiring_only"
)

type ThemeMode string

const (
	ThemeModeSystem ThemeMode = "system"
	ThemeModeLight  ThemeMode = "light"
	ThemeModeDark   ThemeMode = "dark"
)

// LocalContributionStats tracks strictly zero-payload local counters (never prompts/code).
type LocalContributionStats struct {
	StatsDate               string `json:"stats_date,omitempty"`
	TodayServedCount        int64  `json:"today_served_count"`
	TotalServedCount        int64  `json:"total_served_count"`
	TotalFailoverSavedCount int64  `json:"total_failover_saved_count"`
	TotalServedDurationMs   int64  `json:"total_served_duration_ms"`
}

type Config struct {
	SchemaVersion              int                            `json:"schema_version,omitempty"`
	LocalGatewayPort           int                            `json:"local_gateway_port"`
	LocalGatewayAPIKey         string                         `json:"local_gateway_api_key,omitempty"`
	ThemeMode                  ThemeMode                      `json:"theme_mode,omitempty"`
	OwnerLabel                 string                         `json:"owner_label,omitempty"`
	RoutingMode                RoutingMode                    `json:"routing_mode"`
	TargetNodeID               string                         `json:"target_node_id,omitempty"`
	ProviderRoutes             map[string]ProviderRoutePolicy `json:"provider_routes,omitempty"`
	AllowCrossProtocolFallback bool                           `json:"allow_cross_protocol_fallback"`
	LendingMode                LendingMode                    `json:"lending_mode"`
	ReservePrimaryPct          float64                        `json:"reserve_primary_pct"`
	ReserveSecondaryPct        float64                        `json:"reserve_secondary_pct"`
	ExpiringOnlyMinutes        int                            `json:"expiring_only_minutes"`
	MaxConcurrentStreams       int                            `json:"max_concurrent_streams"`
	KeepAwake                  bool                           `json:"keep_awake"`
	UpstreamAIProxyURL         string                         `json:"upstream_ai_proxy_url,omitempty"`
	EnterpriseMeshProxyURL     string                         `json:"enterprise_mesh_proxy_url,omitempty"`
	TailscaleAuthKey           string                         `json:"tailscale_auth_key,omitempty"`
	TailscaleControlURL        string                         `json:"tailscale_control_url,omitempty"`
	BlockedNodeIDs             []string                       `json:"blocked_node_ids,omitempty"`
	ApprovedExternalNodeIDs    []string                       `json:"approved_external_node_ids,omitempty"`
	NodeAliases                map[string]string              `json:"node_aliases,omitempty"`
	SkippedAutoImportProviders []string                       `json:"skipped_auto_import_providers,omitempty"`
	LocalStats                 LocalContributionStats         `json:"local_stats"`
}

func Default() Config {
	return Config{
		SchemaVersion:        CurrentSchemaVersion,
		LocalGatewayPort:     DefaultLocalGatewayPort,
		ThemeMode:            ThemeModeSystem,
		RoutingMode:          RoutingModeManual,
		LendingMode:          LendingModeLocked,
		ReservePrimaryPct:    DefaultReservePrimaryPct,
		ReserveSecondaryPct:  DefaultReserveSecondaryPct,
		ExpiringOnlyMinutes:  DefaultExpiringOnlyMinutes,
		MaxConcurrentStreams: DefaultMaxConcurrentStreams,
	}
}

// Normalize clamps out-of-range fields and ensures valid enum values.
func (c *Config) Normalize() {
	if c == nil {
		return
	}
	if c.SchemaVersion <= 0 {
		c.SchemaVersion = CurrentSchemaVersion
	}
	if c.LocalGatewayPort <= 0 || c.LocalGatewayPort > 65535 {
		c.LocalGatewayPort = DefaultLocalGatewayPort
	}
	normTheme := ThemeMode(strings.ToLower(strings.TrimSpace(string(c.ThemeMode))))
	switch normTheme {
	case ThemeModeSystem, ThemeModeLight, ThemeModeDark:
		c.ThemeMode = normTheme
	default:
		c.ThemeMode = ThemeModeSystem
	}
	switch c.RoutingMode {
	case RoutingModeManual, RoutingModeFailover, RoutingModeSmartBurn:
	default:
		c.RoutingMode = RoutingModeManual
	}
	switch c.LendingMode {
	case LendingModeLocked, LendingModeSharedWithReserve, LendingModeExpiringOnly:
	default:
		c.LendingMode = LendingModeLocked
	}
	if math.IsNaN(c.ReservePrimaryPct) || math.IsInf(c.ReservePrimaryPct, 0) || c.ReservePrimaryPct < MinReservePct {
		c.ReservePrimaryPct = DefaultReservePrimaryPct
	} else if c.ReservePrimaryPct > MaxReservePct {
		c.ReservePrimaryPct = MaxReservePct
	}
	if math.IsNaN(c.ReserveSecondaryPct) || math.IsInf(c.ReserveSecondaryPct, 0) || c.ReserveSecondaryPct < MinReservePct {
		c.ReserveSecondaryPct = DefaultReserveSecondaryPct
	} else if c.ReserveSecondaryPct > MaxReservePct {
		c.ReserveSecondaryPct = MaxReservePct
	}
	if c.ExpiringOnlyMinutes <= 0 {
		c.ExpiringOnlyMinutes = DefaultExpiringOnlyMinutes
	} else if c.ExpiringOnlyMinutes < MinExpiringOnlyMinutes {
		c.ExpiringOnlyMinutes = MinExpiringOnlyMinutes
	} else if c.ExpiringOnlyMinutes > MaxExpiringOnlyMinutes {
		c.ExpiringOnlyMinutes = MaxExpiringOnlyMinutes
	}
	if c.MaxConcurrentStreams <= 0 {
		c.MaxConcurrentStreams = DefaultMaxConcurrentStreams
	} else if c.MaxConcurrentStreams < MinConcurrentStreams {
		c.MaxConcurrentStreams = MinConcurrentStreams
	} else if c.MaxConcurrentStreams > MaxConcurrentStreamsLimit {
		c.MaxConcurrentStreams = MaxConcurrentStreamsLimit
	}
	c.OwnerLabel = strings.TrimSpace(c.OwnerLabel)
	c.TargetNodeID = strings.TrimSpace(c.TargetNodeID)
	c.LocalGatewayAPIKey = strings.TrimSpace(c.LocalGatewayAPIKey)
	c.UpstreamAIProxyURL = strings.TrimSpace(c.UpstreamAIProxyURL)
	c.EnterpriseMeshProxyURL = strings.TrimSpace(c.EnterpriseMeshProxyURL)
	c.TailscaleAuthKey = strings.TrimSpace(c.TailscaleAuthKey)
	c.TailscaleControlURL = strings.TrimSpace(c.TailscaleControlURL)
	c.BlockedNodeIDs = dedupeTrimStrings(c.BlockedNodeIDs)
	c.ApprovedExternalNodeIDs = dedupeTrimStrings(c.ApprovedExternalNodeIDs)
	c.SkippedAutoImportProviders = dedupeProviderKeys(c.SkippedAutoImportProviders)
	if len(c.NodeAliases) > 0 {
		cleanedAliases := make(map[string]string, len(c.NodeAliases))
		for k, v := range c.NodeAliases {
			nk := strings.TrimSpace(k)
			nv := strings.TrimSpace(v)
			if nk == "" || nv == "" {
				continue
			}
			cleanedAliases[nk] = nv
		}
		if len(cleanedAliases) == 0 {
			c.NodeAliases = nil
		} else {
			c.NodeAliases = cleanedAliases
		}
	} else {
		c.NodeAliases = nil
	}
	if len(c.ProviderRoutes) > 0 {
		keys := make([]string, 0, len(c.ProviderRoutes))
		for k := range c.ProviderRoutes {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		cleaned := make(map[string]ProviderRoutePolicy, len(c.ProviderRoutes))
		for _, k := range keys {
			nk := NormalizeProviderKey(k)
			if nk == "" {
				continue
			}
			pol := c.ProviderRoutes[k]
			switch pol.RoutingMode {
			case RoutingModeManual, RoutingModeFailover, RoutingModeSmartBurn:
			default:
				pol.RoutingMode = c.RoutingMode
			}
			pol.TargetNodeID = strings.TrimSpace(pol.TargetNodeID)
			cleaned[nk] = pol
		}
		if len(cleaned) == 0 {
			c.ProviderRoutes = nil
		} else {
			c.ProviderRoutes = cleaned
		}
	} else {
		c.ProviderRoutes = nil
	}
}

// NormalizeProviderKey canonicalizes provider aliases for per-provider routing maps.
func NormalizeProviderKey(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "codex", "openai":
		return "codex"
	case "claude", "anthropic":
		return "claude"
	case "antigravity", "gemini", "gemini-cli":
		return "gemini"
	case "copilot", "github-copilot":
		return "copilot"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// Clone returns a deep copy of Config safe for concurrent readers without sharing maps or slices.
func (c Config) Clone() Config {
	cp := c
	if c.ProviderRoutes != nil {
		cp.ProviderRoutes = maps.Clone(c.ProviderRoutes)
	}
	if c.BlockedNodeIDs != nil {
		cp.BlockedNodeIDs = slices.Clone(c.BlockedNodeIDs)
	}
	if c.ApprovedExternalNodeIDs != nil {
		cp.ApprovedExternalNodeIDs = slices.Clone(c.ApprovedExternalNodeIDs)
	}
	if c.NodeAliases != nil {
		cp.NodeAliases = maps.Clone(c.NodeAliases)
	}
	if c.SkippedAutoImportProviders != nil {
		cp.SkippedAutoImportProviders = slices.Clone(c.SkippedAutoImportProviders)
	}
	return cp
}

// EffectiveRoutingForProvider resolves the routing mode and target node for a specific provider,
// falling back to global RoutingMode and TargetNodeID when no per-provider override exists.
func (c Config) EffectiveRoutingForProvider(provider string) (mode RoutingMode, targetNodeID string, hasOverride bool) {
	nk := NormalizeProviderKey(provider)
	if nk != "" && len(c.ProviderRoutes) > 0 {
		if pol, ok := c.ProviderRoutes[nk]; ok {
			mode = pol.RoutingMode
			switch mode {
			case RoutingModeManual, RoutingModeFailover, RoutingModeSmartBurn:
			default:
				mode = c.RoutingMode
			}
			return mode, strings.TrimSpace(pol.TargetNodeID), true
		}
	}
	return c.RoutingMode, strings.TrimSpace(c.TargetNodeID), false
}

// SetProviderRoute creates or updates a per-provider routing override.
func (c *Config) SetProviderRoute(provider string, mode RoutingMode, targetNodeID string) {
	nk := NormalizeProviderKey(provider)
	if nk == "" {
		return
	}
	switch mode {
	case RoutingModeManual, RoutingModeFailover, RoutingModeSmartBurn:
	default:
		mode = c.RoutingMode
		if mode == "" {
			mode = RoutingModeManual
		}
	}
	if c.ProviderRoutes == nil {
		c.ProviderRoutes = make(map[string]ProviderRoutePolicy)
	}
	c.ProviderRoutes[nk] = ProviderRoutePolicy{
		RoutingMode:  mode,
		TargetNodeID: strings.TrimSpace(targetNodeID),
	}
}

// ClearProviderRoute removes the per-provider routing override for a single provider.
func (c *Config) ClearProviderRoute(provider string) {
	nk := NormalizeProviderKey(provider)
	if nk == "" || len(c.ProviderRoutes) == 0 {
		return
	}
	delete(c.ProviderRoutes, nk)
	if len(c.ProviderRoutes) == 0 {
		c.ProviderRoutes = nil
	}
}

// ClearAllProviderRoutes resets all per-provider routing overrides back to global routing.
func (c *Config) ClearAllProviderRoutes() {
	c.ProviderRoutes = nil
}

func (c *Config) IsNodeBlocked(nodeID string) bool {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return false
	}
	return slices.Contains(c.BlockedNodeIDs, id)
}

func (c *Config) SetNodeBlocked(nodeID string, blocked bool) {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return
	}
	if blocked {
		if !slices.Contains(c.BlockedNodeIDs, id) {
			c.BlockedNodeIDs = append(c.BlockedNodeIDs, id)
		}
		return
	}
	c.BlockedNodeIDs = slices.DeleteFunc(c.BlockedNodeIDs, func(item string) bool {
		return item == id
	})
}

func (c *Config) IsExternalNodeApproved(nodeID string) bool {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return false
	}
	return slices.Contains(c.ApprovedExternalNodeIDs, id)
}

func (c *Config) ApproveExternalNode(nodeID string) {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return
	}
	if !slices.Contains(c.ApprovedExternalNodeIDs, id) {
		c.ApprovedExternalNodeIDs = append(c.ApprovedExternalNodeIDs, id)
	}
}

func (c *Config) ApproveExternalNodes(nodeIDs ...string) {
	for _, id := range nodeIDs {
		c.ApproveExternalNode(id)
	}
}

// MigrateApprovedExternalNode replaces a legacy hostname-based approval entry with the canonical NodeID.
func (c *Config) MigrateApprovedExternalNode(legacyKey, canonicalNodeID string) bool {
	oldKey := strings.TrimSpace(legacyKey)
	newID := strings.TrimSpace(canonicalNodeID)
	if oldKey == "" || newID == "" || oldKey == newID {
		return false
	}
	idx := slices.Index(c.ApprovedExternalNodeIDs, oldKey)
	if idx < 0 {
		return false
	}
	c.ApprovedExternalNodeIDs = slices.Delete(c.ApprovedExternalNodeIDs, idx, idx+1)
	c.ApproveExternalNode(newID)
	return true
}

// SetNodeAlias sets or clears a local display alias for a nodeID (or "self").
func (c *Config) SetNodeAlias(nodeID, alias string) {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return
	}
	trimmed := strings.TrimSpace(alias)
	if trimmed == "" {
		if len(c.NodeAliases) > 0 {
			delete(c.NodeAliases, id)
			if len(c.NodeAliases) == 0 {
				c.NodeAliases = nil
			}
		}
		return
	}
	if c.NodeAliases == nil {
		c.NodeAliases = make(map[string]string)
	}
	c.NodeAliases[id] = trimmed
}

// GetNodeAlias returns the configured local alias for nodeID, or empty string if unset.
func (c Config) GetNodeAlias(nodeID string) string {
	id := strings.TrimSpace(nodeID)
	if id == "" || len(c.NodeAliases) == 0 {
		return ""
	}
	return strings.TrimSpace(c.NodeAliases[id])
}

// ResolveNodeAlias looks up a nodeID by case-insensitive local alias value.
func (c Config) ResolveNodeAlias(selector string) (string, bool) {
	sel := strings.TrimSpace(selector)
	if sel == "" || len(c.NodeAliases) == 0 {
		return "", false
	}
	// Deterministic resolution order when multiple entries exist.
	keys := make([]string, 0, len(c.NodeAliases))
	for k := range c.NodeAliases {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if strings.EqualFold(strings.TrimSpace(c.NodeAliases[k]), sel) {
			return k, true
		}
	}
	return "", false
}

func (c *Config) IsAutoImportSkipped(provider string) bool {
	p := NormalizeProviderKey(provider)
	if p == "" {
		return false
	}
	for _, item := range c.SkippedAutoImportProviders {
		if NormalizeProviderKey(item) == p {
			return true
		}
	}
	return false
}

func (c *Config) SetAutoImportSkipped(provider string, skipped bool) {
	p := NormalizeProviderKey(provider)
	if p == "" {
		return
	}
	if skipped {
		for i, item := range c.SkippedAutoImportProviders {
			if NormalizeProviderKey(item) == p {
				c.SkippedAutoImportProviders[i] = p
				return
			}
		}
		c.SkippedAutoImportProviders = append(c.SkippedAutoImportProviders, p)
		return
	}
	c.SkippedAutoImportProviders = slices.DeleteFunc(c.SkippedAutoImportProviders, func(item string) bool {
		return NormalizeProviderKey(item) == p
	})
	if len(c.SkippedAutoImportProviders) == 0 {
		c.SkippedAutoImportProviders = nil
	}
}

func (c *Config) RolloverStatsIfNeeded(now time.Time) {
	today := now.Format("2006-01-02")
	if c.LocalStats.StatsDate != today {
		c.LocalStats.StatsDate = today
		c.LocalStats.TodayServedCount = 0
	}
}

func (c *Config) RecordServedRequest(durationMs int64, now time.Time) {
	c.RolloverStatsIfNeeded(now)
	c.LocalStats.TodayServedCount++
	c.LocalStats.TotalServedCount++
	if durationMs > 0 {
		c.LocalStats.TotalServedDurationMs += durationMs
	}
}

func (c *Config) RecordFailoverSaved(now time.Time) {
	c.RolloverStatsIfNeeded(now)
	c.LocalStats.TotalFailoverSavedCount++
}

func dedupeProviderKeys(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		key := NormalizeProviderKey(s)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func dedupeTrimStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func AppDataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "embermesh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg.Normalize()
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		if len(data) > 0 {
			bakPath := path + ".corrupt.bak"
			if os.WriteFile(bakPath, data, 0o600) == nil {
				_ = fssec.RestrictFileToCurrentUser(bakPath)
			}
		}
		def := Default()
		def.Normalize()
		return def, err
	}
	cfg.Normalize()
	return cfg, nil
}

func Save(path string, cfg Config) error {
	cfg.Normalize()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := fssec.RestrictDirToCurrentUser(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := fssec.RestrictFileToCurrentUser(tmpPath); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := fssec.RestrictFileToCurrentUser(tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	if err := fssec.RestrictFileToCurrentUser(path); err != nil {
		return err
	}
	return nil
}
