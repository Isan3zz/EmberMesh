package app

import (
	"embermesh/internal/agentcfg"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
)

// MeshController defines the shared pure-Go control-plane interface implemented by
// in-process *AppService and Studio's Attach-or-Embed bridge.
type MeshController interface {
	GetConfig() config.Config
	GetMeshSnapshot() (*MeshSnapshot, error)
	RefreshMesh() (*MeshSnapshot, error)

	SetThemeMode(mode string) error
	SetRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error
	SetUnifiedRoutingPolicy(mode, targetNodeID string, confirmExternal bool) error
	SetProviderRoutingPolicy(provider, mode, targetNodeID string, confirmExternal bool) error
	ClearProviderRoutingPolicy(provider string) error

	PatchHostPolicy(patch HostPolicyPatch) error
	KillBorrowedStreams() (int, error)
	SetPeerBlocked(nodeID string, blocked bool) error
	ApproveExternalNodes(nodeIDs []string) error
	SetNodeAlias(nodeID, alias string) error

	GeneratePairingSecret() (string, error)
	UpdateNetworkConfig(input NetworkConfigInput) error
	StartTailscaleLogin(openBrowser bool) (string, error)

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

var _ MeshController = (*AppService)(nil)
