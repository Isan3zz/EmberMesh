package ui

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui/markdown"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/bridge"
	"embermesh/internal/workbench/store"
)

// AgentDescriptor describes one agent icon shown in the leftmost 52px Agent rail.
type AgentDescriptor struct {
	Kind         string // "claude" | "codex" | "antigravity" | "acp:<id>"
	Name         string
	ShortName    string
	ShortGlyph   string
	Protocol     string
	Icon         gfx.Icon
	ProviderKey  string // "claude" | "codex" | "gemini"
	AccentColor  func(emui.EmberPalette) gfx.Color
	StudioAccent func(StudioPalette) gfx.Color
	IsCustom     bool
	CustomConfig *store.CustomAgentConfig
}

// BuiltinAgents returns the three core first-class Agent harnesses aligned with EmberMesh's
// three subscription quota pools (Claude Code, OpenAI Codex, Google Antigravity).
func BuiltinAgents() []AgentDescriptor {
	return []AgentDescriptor{
		{
			Kind:         "claude",
			Name:         "Claude Code",
			ShortName:    "Claude",
			ShortGlyph:   "C",
			Protocol:     "stream-json",
			Icon:         IconBrandClaude,
			ProviderKey:  "claude",
			AccentColor:  func(p emui.EmberPalette) gfx.Color { return p.AmberBar },
			StudioAccent: func(sp StudioPalette) gfx.Color { return sp.AgentClaude },
		},
		{
			Kind:         "codex",
			Name:         "Codex",
			ShortName:    "Codex",
			ShortGlyph:   "X",
			Protocol:     "app-server",
			Icon:         IconBrandOpenai,
			ProviderKey:  "codex",
			AccentColor:  func(p emui.EmberPalette) gfx.Color { return p.EmeraldBar },
			StudioAccent: func(sp StudioPalette) gfx.Color { return sp.AgentCodex },
		},
		{
			Kind:         "antigravity",
			Name:         "Antigravity",
			ShortName:    "Antigravity",
			ShortGlyph:   "A",
			Protocol:     "agy acp",
			Icon:         IconBrandAntigravity,
			ProviderKey:  "gemini",
			AccentColor:  func(p emui.EmberPalette) gfx.Color { return p.SkyDot },
			StudioAccent: func(sp StudioPalette) gfx.Color { return sp.AgentAntigravity },
		},
	}
}

// DefaultModelsForProvider supplies conservative fallback model options when a remote peer
// runs an older version that does not publish ProviderStatus.AvailableModels yet.
func DefaultModelsForProvider(providerKey string) []string {
	switch config.NormalizeProviderKey(providerKey) {
	case "claude":
		return []string{"claude-opus-4-7", "claude-sonnet-4-6"}
	case "codex":
		return []string{"gpt-5.4", "gpt-5.3-codex"}
	case "gemini":
		return []string{"gemini-4-neon-high", "gemini-4-carbon", "gemini-2.5-pro"}
	default:
		return []string{"default"}
	}
}

// DraftChatState holds the ephemeral in-memory context of the direct New Chat page
// before the first message materializes a Worktree/Direct thread.
type DraftChatState struct {
	ProjectID         string
	BaseBranch        string
	AvailableBranches []string
	WorkspaceMode     store.WorkspaceMode
	Model             string
	RouteScope        string // "failover" | "manual" | "smart_burn"
	TargetNodeID      string // "" or "self" or peer NodeID
	FailoverEnabled   bool
	PermissionMode    string // "ask" | "accept_edits" | "auto"
}

// ToolCardItem represents one collapsible tool call inside an assistant turn.
type ToolCardItem struct {
	Key           string // composite (agent_path, call_id)
	AgentPath     []string
	CallID        string
	MCPServer     string
	ToolName      string
	InputSummary  string
	OutputPreview string
	IsError       bool
	Done          bool
	DurationMs    int64
	Expanded      bool
}

// PermissionCardItem represents an inline interactive tool approval card.
type PermissionCardItem struct {
	RequestID     string
	AgentPath     []string
	ToolName      string
	CommandOrPath string
	DiffPreview   string
	Resolved      bool
	Allowed       bool
	Cancelled     bool
	CancelReason  string
}

// QuotaAttributionBadge displays zero-pollution per-turn aggregated compute attribution.
type QuotaAttributionBadge struct {
	PrimaryModel       string
	NodesUsed          []string
	RequestCount       int
	TotalDurationMs    int64
	LatestRemainingPct float64
	FailoverCount      int
}

// ChatMessage represents one rendered turn block in the conversation stream.
type ChatMessage struct {
	TurnID           string
	Role             string // "user" | "assistant" | "system"
	Thinking         string
	ThinkingKind     string // "text" | "redacted" | "empty"
	ThinkingExpanded bool
	Text             string
	ModelApplied     string
	Effort           string
	Tools            []ToolCardItem
	Permissions      []PermissionCardItem
	Failovers        []string
	RetryNotice      string
	Attribution      *QuotaAttributionBadge
	Streaming        bool
	ExitBanner       string

	mdState *markdown.State
}

// SettingsTab selects which shared internal/ui settings panel is shown inside Studio's Settings dialog.
type SettingsTab uint8

const (
	SettingsTabAccounts SettingsTab = iota
	SettingsTabNetwork
)

// ComplianceRequest represents either a single external node confirmation or an upgrade batch confirmation.
type ComplianceRequest struct {
	IsBatch     bool
	NodeIDs     []string
	SingleNode  quota.PeerNode
	TargetModel string
	Scope       string
}

// StudioHooks connects Phase 2 (Harness), Phase 3 (Worktree/Diff/Terminal), and Phase 4 (ACP/Hunk)
// engines cleanly into the Viva Studio shell without coupling UI layout to backend implementations.
type StudioHooks struct {
	ListBranches          func(projectPath string) []string
	CreateOrImportProject func(isCreate bool, name, dirPath string, initGit bool, initBranch string) (store.Project, error)
	MaterializeAndSend    func(agentKind string, draft DraftChatState, text string) (*store.ThreadMeta, error)
	SendPrompt            func(thread store.ThreadMeta, text string) error
	SwitchModel           func(thread store.ThreadMeta, model string) error
	RespondPermission     func(threadID, requestID string, allow, remember bool) error
	InterruptThread       func(threadID string) error
	DeleteThreadWorkspace func(thread store.ThreadMeta) error
	OpenInIDE             func(workDir string) error
	HighlightCode         func(language, line string, dst []markdown.CodeRun) []markdown.CodeRun
	RenderDiffPane        func(pal emui.EmberPalette, thread *store.ThreadMeta)
	RenderTerminalPane    func(pal emui.EmberPalette, thread *store.ThreadMeta)
	OnThreadSelected      func(thread *store.ThreadMeta)
}

// StudioState holds all window-thread UI state for EmberMesh Studio.
type StudioState struct {
	Snapshot   *emapp.MeshSnapshot
	Config     config.Config
	BridgeMode bridge.Mode

	ActiveAgentKind string
	ActiveThreadID  string // empty => Direct New Chat Draft page
	Draft           DraftChatState

	Projects          []store.Project
	Threads           []store.ThreadMeta
	CustomAgents      []store.CustomAgentConfig
	CollapsedProjects map[string]bool
	RunningThreads    map[string]bool
	MessagesByThread  map[string][]*ChatMessage

	ComposerText string
	BranchSearch string

	SidebarOpen  bool
	DiffOpen     bool
	TerminalOpen bool

	// Popovers & Drawers
	ShowProjectMenu    bool
	ShowBranchMenu     bool
	ShowComputePopover bool
	ShowLendingDrawer  bool
	ShowSettingsModal  bool
	SettingsTab        SettingsTab
	ShowNewProjectDlg  bool
	ShowAddAgentDlg    bool
	ShowCommandPalette bool
	ShowCloseConfirm   bool
	PendingCompliance  *ComplianceRequest

	// Inline node alias editor inside Compute Popover
	EditingAliasNodeID string
	EditingAliasInput  string

	// New / Import project modal form state
	NewProjModeCreate bool // false = import existing, true = create new folder
	NewProjName       string
	NewProjPath       string
	NewProjInitGit    bool
	NewProjBranch     string
	NewProjError      string

	// Add Custom ACP Agent modal form state
	NewAgentName         string
	NewAgentCommand      string
	NewAgentArgs         string
	NewAgentProviderHint string
	NewAgentError        string

	// Feedback / status banners
	ToastText     string
	ToastOK       bool
	FailoverToast *quota.FailoverEvent
}

func (s *StudioState) allAgents() []AgentDescriptor {
	agents := BuiltinAgents()
	for i := range s.CustomAgents {
		ag := s.CustomAgents[i]
		glyph := "P"
		if trimmed := strings.TrimSpace(ag.Name); trimmed != "" {
			r := []rune(trimmed)
			glyph = strings.ToUpper(string(r[0]))
		}
		prov := config.NormalizeProviderKey(ag.ProviderHint)
		if prov == "" {
			prov = "gemini"
		}
		agCopy := ag
		agents = append(agents, AgentDescriptor{
			Kind:         "acp:" + ag.ID,
			Name:         ag.Name,
			ShortName:    ag.Name,
			ShortGlyph:   glyph,
			Protocol:     "acp",
			Icon:         IconBrandAcp,
			ProviderKey:  prov,
			AccentColor:  func(p emui.EmberPalette) gfx.Color { return p.VioletDot },
			StudioAccent: func(sp StudioPalette) gfx.Color { return sp.AgentCustom },
			IsCustom:     true,
			CustomConfig: &agCopy,
		})
	}
	return agents
}

func (s *StudioState) activeAgent() AgentDescriptor {
	for _, a := range s.allAgents() {
		if a.Kind == s.ActiveAgentKind {
			return a
		}
	}
	return BuiltinAgents()[0]
}

func (s *StudioState) activeThread() *store.ThreadMeta {
	if s.ActiveThreadID == "" {
		return nil
	}
	for i := range s.Threads {
		if s.Threads[i].ID == s.ActiveThreadID {
			return &s.Threads[i]
		}
	}
	return nil
}

func (s *StudioState) projectByID(id string) (store.Project, bool) {
	for _, p := range s.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return store.Project{}, false
}

func (s *StudioState) threadsForProjectAndAgent(projectID, agentKind string) []store.ThreadMeta {
	var out []store.ThreadMeta
	for _, th := range s.Threads {
		if th.ProjectID == projectID && th.AgentKind == agentKind && !th.Archived {
			out = append(out, th)
		}
	}
	return out
}

func (s *StudioState) agentHasRunningThread(agentKind string) bool {
	for _, th := range s.Threads {
		if th.AgentKind == agentKind && s.RunningThreads[th.ID] {
			return true
		}
	}
	return false
}

// currentRoute returns the effective (scope, targetNodeID, model) for either the active thread or Draft.
func (s *StudioState) currentRoute() (scope, targetNodeID, model string) {
	if th := s.activeThread(); th != nil {
		scope = th.RouteScope
		if scope == "" {
			scope = "failover"
		}
		return scope, th.TargetNodeID, th.Model
	}
	scope = s.Draft.RouteScope
	if scope == "" {
		scope = "failover"
	}
	return scope, s.Draft.TargetNodeID, s.Draft.Model
}

func nodeDisplayName(node quota.PeerNode, aliases map[string]string) string {
	if node.IsSelf {
		if a := strings.TrimSpace(aliases["self"]); a != "" {
			return a
		}
		if a := strings.TrimSpace(node.Alias); a != "" {
			return a
		}
		if node.Status != nil && strings.TrimSpace(node.Status.OwnerLabel) != "" {
			return strings.TrimSpace(node.Status.OwnerLabel)
		}
		return "本机"
	}
	if a := strings.TrimSpace(node.Alias); a != "" {
		return a
	}
	if a := strings.TrimSpace(aliases[node.NodeID]); a != "" {
		return a
	}
	if node.Status != nil && strings.TrimSpace(node.Status.OwnerLabel) != "" {
		return strings.TrimSpace(node.Status.OwnerLabel)
	}
	if strings.TrimSpace(node.Hostname) != "" {
		return node.Hostname
	}
	return node.NodeID
}

// modelsAndQuotaForNode resolves available models and 5h window percentage on node for providerKey.
func modelsAndQuotaForNode(node quota.PeerNode, providerKey string) (models []string, pct float64, winState string, hasProvider bool) {
	pct = -1
	winState = string(quota.WindowStateIdleUnstarted)
	if node.Status == nil {
		return nil, -1, winState, false
	}
	want := config.NormalizeProviderKey(providerKey)
	for i := range node.Status.Providers {
		p := &node.Status.Providers[i]
		if quota.CanonicalProvider(p.Provider) != want {
			continue
		}
		if want == "gemini" && len(p.Pools) > 0 {
			if gemPool, ok := quota.PoolAsProviderStatus(p, "gemini"); ok {
				models = quota.FilterCodingModelsPreserveOrder(gemPool.AvailableModels)
				if w, okW := quota.FindShortWindow(gemPool); okW {
					pct = w.RemainingPct
					winState = string(w.State)
				}
			}
		} else {
			models = quota.FilterCodingModelsPreserveOrder(p.AvailableModels)
			if w, okW := quota.FindShortWindow(p); okW {
				pct = w.RemainingPct
				winState = string(w.State)
			}
		}
		if len(models) == 0 {
			models = DefaultModelsForProvider(want)
		}
		return models, pct, winState, true
	}
	return nil, -1, winState, false
}

func formatCompactPct(pct float64) string {
	if pct < 0 {
		return "--"
	}
	return fmt.Sprintf("%.0f%%", pct)
}
