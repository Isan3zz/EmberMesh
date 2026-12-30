package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/markdown"

	emapp "embermesh/internal/app"
	"embermesh/internal/config"
	"embermesh/internal/cpa"
	"embermesh/internal/quota"
	emui "embermesh/internal/ui"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

// AgentDescriptor describes one agent icon shown in the leftmost 52px Agent rail.
type AgentDescriptor struct {
	Kind         string // "claude" | "codex" | "antigravity" | "acp:<id>"
	Name         string
	ShortName    string
	ShortGlyph   string
	Icon         gfx.Icon
	ProviderKey  string // "claude" | "codex" | "gemini"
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
			Icon:         IconBrandClaude,
			ProviderKey:  "claude",
			StudioAccent: func(sp StudioPalette) gfx.Color { return sp.AgentClaude },
		},
		{
			Kind:         "codex",
			Name:         "Codex",
			ShortName:    "Codex",
			ShortGlyph:   "X",
			Icon:         IconBrandOpenai,
			ProviderKey:  "codex",
			StudioAccent: func(sp StudioPalette) gfx.Color { return sp.AgentCodex },
		},
		{
			Kind:         "antigravity",
			Name:         "Antigravity",
			ShortName:    "Antigravity",
			ShortGlyph:   "A",
			Icon:         IconBrandAntigravity,
			ProviderKey:  "gemini",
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
	Effort            string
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
	ToolKind      string // "shell" | "read" | "write" | "edit" | "search" | "web" | "mcp" | "tool"
	ToolName      string
	InputSummary  string
	RawInput      string
	OutputPreview string
	IsError       bool
	Done          bool
	DurationMs    int64
	StartedAt     time.Time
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

// TurnSegmentKind classifies an ordered segment within an interleaved assistant turn.
type TurnSegmentKind string

const (
	SegmentThinking TurnSegmentKind = "thinking"
	SegmentText     TurnSegmentKind = "text"
	SegmentTools    TurnSegmentKind = "tools"
)

// TurnSegment represents one chronological block (thinking, tool burst, or text prose) inside a turn.
type TurnSegment struct {
	Kind                TurnSegmentKind `json:"kind"`
	Text                string          `json:"text,omitempty"`
	ThinkingKind        string          `json:"thinking_kind,omitempty"`
	ThinkingDurationMs  int64           `json:"thinking_duration_ms,omitempty"`
	ThinkingExpanded    bool            `json:"-"`
	ThinkingUserToggled bool            `json:"-"`
	StartedAt           time.Time       `json:"-"`
	Tools               []ToolCardItem  `json:"tools,omitempty"`
	ToolsExpanded       bool            `json:"-"`

	mdState *markdown.State
}

// ChatMessage represents one rendered turn block in the conversation stream.
type ChatMessage struct {
	TurnID              string
	Role                string // "user" | "assistant" | "system"
	Segments            []TurnSegment
	Thinking            string
	ThinkingKind        string // "text" | "redacted" | "empty"
	ThinkingExpanded    bool
	ThinkingUserToggled bool
	ThinkingDurationMs  int64
	StartedAt           time.Time
	Text                string
	Attachments         []harness.Attachment
	ModelApplied        string
	Effort              string
	Tools               []ToolCardItem
	ToolsExpanded       bool
	GroupExpanded       map[int]bool
	Permissions         []PermissionCardItem
	Failovers           []string
	RetryNotice         string
	Attribution         *QuotaAttributionBadge
	Streaming           bool
	ExitBanner          string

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

// AgentManagerState holds ephemeral UI state for the '+' local Agent scan, login/sync,
// enablement modal, and its standalone per-agent session accent color popup dialog.
type AgentManagerState struct {
	Scanning         bool
	ScanSeq          uint64
	BinaryStatuses   map[string]harness.BinaryStatus // agentKind -> latest probe status
	LocalCreds       []cpa.CredentialSummary
	DetectedAuths    []cpa.DetectedLocalAuth
	Selected         map[string]*bool // stable *bool per agentKind for ui.Checkbox
	SelectionInited  bool
	BusyAction       bool
	SyncingAgentKind string
	ErrorText        string
	NoticeText       string
	NoticeOK         bool

	// Active inline OAuth flow inside Agent Manager modal
	OAuthAgentKind   string
	OAuth            *cpa.OAuthStartResult
	OAuthStatus      string
	OAuthCallbackURL string
	OAuthCopiedURL   bool
	OAuthCopiedCode  bool

	// Collapsible custom ACP registration section inside the Agent Manager modal
	ShowCustomACPForm bool

	// Standalone per-agent session accent color popup dialog
	ColorDlgOpen      bool
	ColorDlgAgentKind string
	ColorDlgDraft     gfx.Color
	ColorDlgHexInput  string
	ColorDlgLastHex   string
	ColorDlgPicker    ui.ColorPickerState
}

// StudioHooks connects Phase 2 (Harness), Phase 3 (Worktree/Diff/Terminal), and Phase 4 (ACP/Hunk)
// engines cleanly into the Viva Studio shell without coupling UI layout to backend implementations.
type StudioHooks struct {
	ListBranches          func(projectPath string) []string
	CreateOrImportProject func(isCreate bool, name, dirPath string, initGit bool, initBranch string) (store.Project, error)
	DetectAgents          func() map[string]harness.BinaryStatus
	MaterializeAndSend    func(agentKind string, draft DraftChatState, text string, attachments []harness.Attachment) (*store.ThreadMeta, error)
	SendPrompt            func(thread store.ThreadMeta, text string, attachments []harness.Attachment) error
	SwitchModel           func(thread store.ThreadMeta, model string) error
	RespondPermission     func(threadID, requestID string, allow, remember bool) error
	InterruptThread       func(threadID string) error
	DeleteThreadWorkspace func(thread store.ThreadMeta) error
	ForkThread            func(thread store.ThreadMeta) (*store.ThreadMeta, error)
	OpenInIDE             func(workDir string) error
	PickDirectory         func(title, initialDir string) (string, error)
	PickFiles             func(title string) ([]string, error)
	HighlightCode         func(language, line string, dst []markdown.CodeRun) []markdown.CodeRun
	RenderDiffPane        func(pal emui.EmberPalette, thread *store.ThreadMeta)
	RenderTerminalPane    func(pal emui.EmberPalette, thread *store.ThreadMeta)
	OnThreadSelected      func(thread *store.ThreadMeta)
	OnSwitchToDashboard   func()
}

// StudioState holds all window-thread UI state for EmberMesh Studio.
type StudioState struct {
	Snapshot *emapp.MeshSnapshot
	Config   config.Config

	ActiveAgentKind      string
	ActiveThreadID       string // empty => Direct New Chat Draft page
	Draft                DraftChatState
	AgentRailInitialized bool
	EnabledAgentKinds    []string
	AgentAccentColors    map[string]string
	AgentMgr             AgentManagerState

	Projects              []store.Project
	Threads               []store.ThreadMeta
	CustomAgents          []store.CustomAgentConfig
	CollapsedProjects     map[string]bool
	CollapsedComputeNodes map[string]bool
	RunningThreads        map[string]bool
	InterruptingThreads   map[string]bool
	UnreadThreads         map[string]bool
	LoadedThreads         map[string]bool
	MessagesByThread      map[string][]*ChatMessage

	ComposerText         string
	ComposerAttachments  []harness.Attachment
	ComposerPickingFiles bool
	BranchSearch         string

	SidebarOpen  bool
	DiffOpen     bool
	TerminalOpen bool

	// Popovers & Drawers
	ShowProjectMenu       bool
	ShowBranchMenu        bool
	ShowComputePopover    bool
	ComputeEffortSubOpen  bool
	ComputeEffortNodeKey  string
	ComputeEffortFamily   *ModelFamilyOption
	ShowPermissionPopover bool
	ShowLendingDrawer     bool
	ShowSettingsModal     bool
	SettingsTab           SettingsTab
	ShowNewProjectDlg     bool
	ShowAddAgentDlg       bool
	ShowCloseConfirm      bool
	PendingCompliance     *ComplianceRequest

	// Inline node alias editor inside Compute Popover
	EditingAliasNodeID string
	EditingAliasInput  string

	ThreadMenuID      string
	ThreadMenuOpen    bool
	RenamingThreadID  string
	RenameThreadInput string

	// New / Import project modal form state
	NewProjModeCreate bool // false = import existing, true = create new folder
	NewProjName       string
	NewProjPath       string
	NewProjInitGit    bool
	NewProjBranch     string
	NewProjPicking    bool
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
			Icon:         IconBrandAcp,
			ProviderKey:  prov,
			StudioAccent: func(sp StudioPalette) gfx.Color { return sp.AgentCustom },
			IsCustom:     true,
			CustomConfig: &agCopy,
		})
	}
	return agents
}

func (s *StudioState) enabledAgents() []AgentDescriptor {
	if len(s.EnabledAgentKinds) == 0 {
		return nil
	}
	enabledSet := make(map[string]bool, len(s.EnabledAgentKinds))
	for _, k := range s.EnabledAgentKinds {
		enabledSet[k] = true
	}
	all := s.allAgents()
	out := make([]AgentDescriptor, 0, len(s.EnabledAgentKinds))
	for _, ag := range all {
		if enabledSet[ag.Kind] {
			out = append(out, ag)
		}
	}
	return out
}

func (s *StudioState) hasEnabledAgents() bool {
	return len(s.enabledAgents()) > 0
}

func (s *StudioState) isAgentEnabled(kind string) bool {
	for _, k := range s.EnabledAgentKinds {
		if k == kind {
			return true
		}
	}
	return false
}

func (s *StudioState) agentByKind(kind string) (AgentDescriptor, bool) {
	for _, a := range s.allAgents() {
		if a.Kind == kind {
			return a, true
		}
	}
	return AgentDescriptor{}, false
}

func (s *StudioState) activeAgent() AgentDescriptor {
	enabled := s.enabledAgents()
	for _, a := range enabled {
		if a.Kind == s.ActiveAgentKind {
			return a
		}
	}
	for _, a := range s.allAgents() {
		if a.Kind == s.ActiveAgentKind {
			return a
		}
	}
	if len(enabled) > 0 {
		return enabled[0]
	}
	return BuiltinAgents()[0]
}

func normalizeEnabledAgentKinds(raw []string, customAgents []store.CustomAgentConfig) []string {
	if len(raw) == 0 {
		return nil
	}
	want := make(map[string]bool, len(raw))
	for _, k := range raw {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			want[trimmed] = true
		}
	}
	var out []string
	for _, b := range BuiltinAgents() {
		if want[b.Kind] {
			out = append(out, b.Kind)
		}
	}
	for _, ag := range customAgents {
		kind := "acp:" + ag.ID
		if want[kind] {
			out = append(out, kind)
		}
	}
	return out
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

func (s *StudioState) threadsForProject(projectID string) []store.ThreadMeta {
	var out []store.ThreadMeta
	for _, th := range s.Threads {
		if th.Archived || th.ProjectID != projectID {
			continue
		}
		if s.AgentRailInitialized && th.AgentKind != "" && !s.isAgentEnabled(th.AgentKind) {
			continue
		}
		out = append(out, th)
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

func (s *StudioState) agentHasUnreadThread(agentKind string) bool {
	for _, th := range s.Threads {
		if th.AgentKind == agentKind && s.UnreadThreads[th.ID] {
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

func (s *StudioState) currentEffort() string {
	if th := s.activeThread(); th != nil {
		if strings.TrimSpace(th.Effort) != "" {
			return strings.TrimSpace(th.Effort)
		}
		_, emb := SplitModelEffortSuffix(th.Model)
		return emb
	}
	if strings.TrimSpace(s.Draft.Effort) != "" {
		return strings.TrimSpace(s.Draft.Effort)
	}
	_, emb := SplitModelEffortSuffix(s.Draft.Model)
	return emb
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

// nodeModelPool represents one quota pool (e.g. Antigravity's Gemini vs Claude & GPT)
// with its own independent model list, 5h/weekly remaining percentages, and reset time.
type nodeModelPool struct {
	ID           string
	Label        string
	Models       []string
	Pct5h        float64
	PctWeek      float64
	ResetStr     string
	WeekResetStr string
	Expiring     bool
	WinState     string
}

func extractWindowMeta(windows []quota.QuotaWindow) (pct5h, pctWeek float64, resetStr, weekResetStr string, expiring bool, winState string) {
	pct5h, pctWeek = -1, -1
	winState = string(quota.WindowStateIdleUnstarted)
	ps := &quota.ProviderStatus{Windows: windows}
	if w, ok := quota.FindShortWindow(ps); ok {
		pct5h = w.RemainingPct
		winState = string(w.State)
		resetStr = formatResetCountdown(w.ResetAtUnix)
		if w.ResetAtUnix > 0 && time.Until(time.Unix(w.ResetAtUnix, 0)) <= time.Hour {
			expiring = true
		}
	}
	for _, w := range windows {
		if w.ID != quota.WindowID5h {
			pctWeek = w.RemainingPct
			weekResetStr = formatResetCountdown(w.ResetAtUnix)
			break
		}
	}
	return
}

// nodeModelPoolsForProvider returns all independent quota pools (e.g. Gemini + Claude & GPT
// for Antigravity) with each pool's own models and window telemetry.
func nodeModelPoolsForProvider(node quota.PeerNode, providerKey string) (pools []nodeModelPool, hasProvider bool) {
	if node.Status == nil {
		return nil, false
	}
	want := config.NormalizeProviderKey(providerKey)
	for i := range node.Status.Providers {
		p := &node.Status.Providers[i]
		if quota.CanonicalProvider(p.Provider) != want {
			continue
		}
		if len(p.Pools) > 0 {
			out := make([]nodeModelPool, 0, len(p.Pools))
			for _, pool := range p.Pools {
				p5, pw, rst, wrst, exp, st := extractWindowMeta(pool.Windows)
				lbl := strings.TrimSpace(pool.Label)
				if lbl == "" {
					lbl = pool.ID
				}
				out = append(out, nodeModelPool{
					ID:           pool.ID,
					Label:        lbl,
					Models:       quota.FilterCodingModelsPreserveOrder(pool.AvailableModels),
					Pct5h:        p5,
					PctWeek:      pw,
					ResetStr:     rst,
					WeekResetStr: wrst,
					Expiring:     exp,
					WinState:     st,
				})
			}
			return out, true
		}
		p5, pw, rst, wrst, exp, st := extractWindowMeta(p.Windows)
		mods := quota.FilterCodingModelsPreserveOrder(p.AvailableModels)
		if len(mods) == 0 && !(node.IsSelf && p.TelemetrySource == "credential_only") {
			mods = DefaultModelsForProvider(want)
		}
		return []nodeModelPool{{
			ID:           want,
			Models:       mods,
			Pct5h:        p5,
			PctWeek:      pw,
			ResetStr:     rst,
			WeekResetStr: wrst,
			Expiring:     exp,
			WinState:     st,
		}}, true
	}
	return nil, false
}

// nodeModelsForProvider resolves merged available models across all pools on node for providerKey.
func nodeModelsForProvider(node quota.PeerNode, providerKey string) ([]string, bool) {
	pools, ok := nodeModelPoolsForProvider(node, providerKey)
	if !ok || len(pools) == 0 {
		return nil, false
	}
	var merged []string
	for _, pl := range pools {
		merged = append(merged, pl.Models...)
	}
	merged = quota.FilterCodingModelsPreserveOrder(merged)
	if len(merged) == 0 {
		merged = DefaultModelsForProvider(config.NormalizeProviderKey(providerKey))
	}
	return merged, true
}

func formatCompactPct(pct float64) string {
	if pct < 0 {
		return "--"
	}
	return fmt.Sprintf("%.0f%%", pct)
}
