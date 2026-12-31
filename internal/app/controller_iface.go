package app

import (
	"embermesh/internal/agentcfg"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
)

// SnapshotReader provides read-only access to configuration, live mesh snapshots,
// and explicit mesh state refreshes.
type SnapshotReader interface {
	GetConfig() config.Config
	GetMeshSnapshot() (*MeshSnapshot, error)
	RefreshMesh() (*MeshSnapshot, error)
}

// RoutingControl manages global and per-provider routing policies, external node
// confidentiality approvals, and local node display aliases.
type RoutingControl interface {
	SetRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error
	SetUnifiedRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error
	SetProviderRoutingPolicy(provider, mode, targetNodeID string, confirmExternal bool) error
	ClearProviderRoutingPolicy(provider string) error
	ApproveExternalNodes(nodeIDs []string) error
	SetNodeAlias(nodeID, alias string) error
}

// LendingControl manages sovereign host lending policy, emergency borrowed-stream
// termination, and per-peer blocklists.
type LendingControl interface {
	PatchHostPolicy(patch HostPolicyPatch) error
	KillBorrowedStreams() (int, error)
	SetPeerBlocked(nodeID string, blocked bool) error
}

// NetworkControl manages appearance theme mode, split-proxy / Tailscale network
// settings, and interactive Tailscale login/logout.
type NetworkControl interface {
	SetThemeMode(mode string) error
	UpdateNetworkConfig(input NetworkConfigInput) error
	StartTailscaleLogin(openBrowser bool) (string, error)
	LogoutTailscale() error
}

// AccountControl manages local subscription credentials, OAuth flows, and
// one-click coding agent configuration snippets.
type AccountControl interface {
	ListLocalCredentials() ([]cpa.CredentialSummary, error)
	DetectLocalCredentials() ([]cpa.DetectedLocalAuth, error)
	SyncLocalCredentials(provider string) ([]string, error)
	RemoveLocalCredential(name string) error
	StartProviderOAuth(provider string, openBrowser bool) (*cpa.OAuthStartResult, error)
	PollProviderOAuth(state string) (*cpa.OAuthStatusResult, error)
	SubmitProviderOAuthCallback(provider, state, redirectURL string) error
	GetAgentConfigSnippets() ([]agentcfg.AgentSnippet, error)
	ApplyAgentConfig(agentType string) (*agentcfg.ApplyResult, error)
}

// MeshController defines the shared pure-Go control-plane interface implemented by
// in-process *AppService and Studio's Attach-or-Embed bridge.
type MeshController interface {
	SnapshotReader
	RoutingControl
	LendingControl
	NetworkControl
	AccountControl
}

var (
	_ SnapshotReader = (*AppService)(nil)
	_ RoutingControl = (*AppService)(nil)
	_ LendingControl = (*AppService)(nil)
	_ NetworkControl = (*AppService)(nil)
	_ AccountControl = (*AppService)(nil)
	_ MeshController = (*AppService)(nil)
)
