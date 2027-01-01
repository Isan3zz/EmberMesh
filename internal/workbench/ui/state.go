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
	"embermesh/internal/workbench/domain"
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
	metas := domain.BuiltinAgentsMeta()
	out := make([]AgentDescriptor, 0, len(metas))
	for _, m := range metas {
		desc := AgentDescriptor{
			Kind:        m.Kind,
			Name:        m.Name,
			ShortName:   m.ShortName,
			ShortGlyph:  m.ShortGlyph,
			ProviderKey: m.ProviderKey,
		}
		switch m.Kind {
		case "claude":
			desc.Icon = emui.IconBrandClaude
			desc.StudioAccent = func(sp StudioPalette) gfx.Color { return sp.AgentClaude }
		case "codex":
			desc.Icon = emui.IconBrandOpenai
			desc.StudioAccent = func(sp StudioPalette) gfx.Color { return sp.AgentCodex }
		case "antigravity":
			desc.Icon = emui.IconBrandAntigravity
			desc.StudioAccent = func(sp StudioPalette) gfx.Color { return sp.AgentAntigravity }
		default:
			desc.Icon = emui.IconBrandAcp
			desc.StudioAccent = func(sp StudioPalette) gfx.Color { return sp.AgentCustom }
		}
		out = append(out, desc)
	}
	return out
}

// DefaultModelsForProvider supplies conservative fallback model options when a remote peer
// runs an older version that does not publish ProviderStatus.AvailableModels yet.
func DefaultModelsForProvider(providerKey string) []string {
	return domain.DefaultModelsForProvider(providerKey)
}

// DraftChatState holds the ephemeral in-memory context of the direct New Chat page
// before the first message materializes a Worktree/Direct thread.
type DraftChatState = domain.DraftChatSpec

// ToolCardItem represents one collapsible tool call inside an assistant turn.
type ToolCardItem struct {
	Key           string    `json:"key"` // composite (agent_path, call_id)
	AgentPath     []string  `json:"agent_path,omitempty"`
	CallID        string    `json:"call_id,omitempty"`
	MCPServer     string    `json:"mcp_server,omitempty"`
	ToolKind      string    `json:"tool_kind,omitempty"` // "shell" | "read" | "write" | "edit" | "search" | "web" | "mcp" | "tool"
	ToolName      string    `json:"tool_name,omitempty"`
	InputSummary  string    `json:"input_summary,omitempty"`
	RawInput      string    `json:"raw_input,omitempty"`
	OutputPreview string    `json:"output_preview,omitempty"`
	IsError       bool      `json:"is_error,omitempty"`
	Done          bool      `json:"done,omitempty"`
	DurationMs    int64     `json:"duration_ms,omitempty"`
	StartedAt     time.Time `json:"-"`
	Expanded      bool      `json:"-"`

	// Cached workspace file resolution (UI-thread only; avoids per-frame os.Stat).
	resolvedWorkDir  string `json:"-"`
	resolvedRelPath  string `json:"-"`
	resolvedLine     int    `json:"-"`
	resolvedChecked  bool   `json:"-"`
	resolvedDone     bool   `json:"-"`
	resolvedIndexRev uint64 `json:"-"`
	resolvedSig      string `json:"-"`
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

	fileCache workspaceSingleFileCache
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
type TurnSegmentKind = domain.TurnSegmentKind

const (
	SegmentThinking = domain.SegmentThinking
	SegmentText     = domain.SegmentText
	SegmentTools    = domain.SegmentTools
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
	mdLinks markdownLinkCache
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

	mdState      *markdown.State
	mdLinks      markdownLinkCache
	userFileRefs userFileRefsCache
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

// CustomACPFormState holds input fields for registering a custom ACP agent inside Agent Manager.
type CustomACPFormState struct {
	Name         string
	Command      string
	Args         string
	ProviderHint string
	Error        string
}

// AgentManagerState holds ephemeral UI state for the '+' local Agent scan, login/sync,
// enablement modal, and its standalone per-agent session accent color popup dialog.
type AgentManagerState struct {
	Scanning        bool
	ScanSeq         uint64
	oauthScanSeq    uint64
	BinaryStatuses  map[string]harness.BinaryStatus // agentKind -> latest probe status
	LocalCreds      []cpa.CredentialSummary
	DetectedAuths   []cpa.DetectedLocalAuth
	Selected        map[string]*bool // stable *bool per agentKind for ui.Checkbox
	SelectionInited bool
	BusyAction      bool
	ErrorText       string
	NoticeText      string
	NoticeOK        bool

	// Shared OAuth flow controller (browser / device-code flow, polling, callback, copy timers)
	OAuth *emui.OAuthFlowController

	// Collapsible custom ACP registration section inside the Agent Manager modal
	ShowCustomACPForm bool
	CustomForm        CustomACPFormState

	// Standalone per-agent session accent color popup dialog
	ColorDlgOpen      bool
	ColorDlgAgentKind string
	ColorDlgDraft     gfx.Color
	ColorDlgHexInput  string
	ColorDlgLastHex   string
	ColorDlgPicker    ui.ColorPickerState
}

func (m *AgentManagerState) isBusy() bool {
	return m.BusyAction || (m.OAuth != nil && m.OAuth.Busy)
}

// ComposerState holds draft prompt text, pending attachments, and branch picker filter state.
type ComposerState struct {
	Text         string
	Attachments  []harness.Attachment
	PickingFiles bool
	BranchSearch string
}

// PanelLayoutState holds visibility toggles for Studio's resizable workspace panes.
type PanelLayoutState struct {
	SidebarOpen  bool
	DiffOpen     bool
	TerminalOpen bool
}

// OverlayState groups all popover, drawer, modal, inline-editor, and thread-menu state
// while preserving native Viva *bool bindings on each field.
type OverlayState struct {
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
}

// CloseComputePopover closes the compute selector popover, its effort sub-pane, and any inline alias edit.
func (o *OverlayState) CloseComputePopover() {
	o.ShowComputePopover = false
	o.ComputeEffortSubOpen = false
	o.ComputeEffortNodeKey = ""
	o.ComputeEffortFamily = nil
	o.EditingAliasNodeID = ""
	o.EditingAliasInput = ""
}

// CloseThreadMenu closes the sidebar thread overflow menu.
func (o *OverlayState) CloseThreadMenu() {
	o.ThreadMenuID = ""
	o.ThreadMenuOpen = false
}

// CloseAllPopovers dismisses all transient popovers, dropdown menus, and inline editors.
func (o *OverlayState) CloseAllPopovers() {
	o.CloseComputePopover()
	o.ShowPermissionPopover = false
	o.ShowProjectMenu = false
	o.ShowBranchMenu = false
	o.CloseThreadMenu()
	o.RenamingThreadID = ""
}

// HasOpenPopover reports whether any transient popover, menu, or inline thread rename is open.
func (o *OverlayState) HasOpenPopover() bool {
	return o.ShowComputePopover ||
		o.ShowPermissionPopover ||
		o.ShowProjectMenu ||
		o.ShowBranchMenu ||
		o.ThreadMenuID != "" ||
		o.ThreadMenuOpen ||
		o.RenamingThreadID != ""
}

// HasBlockingModal reports whether any blocking modal dialog is currently presented.
func (o *OverlayState) HasBlockingModal() bool {
	return o.ShowSettingsModal ||
		o.ShowNewProjectDlg ||
		o.ShowAddAgentDlg ||
		o.ShowCloseConfirm ||
		o.PendingCompliance != nil
}

// NewProjectFormState holds form fields and async status for the Create / Import Project modal.
type NewProjectFormState struct {
	ModeCreate bool // false = import existing, true = create new folder
	Name       string
	Path       string
	InitGit    bool
	Branch     string
	Picking    bool
	Busy       bool
	Error      string
}

// StudioHooks connects Phase 2 (Harness), Phase 3 (Worktree/Diff/Terminal), and Phase 4 (ACP/Hunk)
// engines cleanly into the Viva Studio shell without coupling UI layout to backend implementations.
type StudioHooks struct {
	Backend               domain.StudioBackend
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

	Composer ComposerState
	Panels   PanelLayoutState
	Overlays OverlayState
	NewProj  NewProjectFormState

	// Feedback / status banners
	ToastText string
	ToastOK   bool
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
			Icon:         emui.IconBrandAcp,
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

func (s *StudioState) nodeDisplayName(node quota.PeerNode) string {
	var snapAliases map[string]string
	if s.Snapshot != nil {
		snapAliases = s.Snapshot.NodeAliases
	}
	return emui.ResolveNodeDisplayName(node, snapAliases, s.Config.NodeAliases)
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
	now := time.Now()
	ps := &quota.ProviderStatus{Windows: windows}
	if w, ok := quota.FindShortWindow(ps); ok {
		pct5h = w.RemainingPct
		winState = string(w.State)
		resetStr = emui.FormatResetCountdownShort(w.ResetAtUnix, now)
		if w.ResetAtUnix > 0 && time.Unix(w.ResetAtUnix, 0).Sub(now) <= time.Hour {
			expiring = true
		}
	}
	for _, w := range windows {
		if w.ID != quota.WindowID5h {
			pctWeek = w.RemainingPct
			weekResetStr = emui.FormatResetCountdownShort(w.ResetAtUnix, now)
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
