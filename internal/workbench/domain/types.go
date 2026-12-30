package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"embermesh/internal/config"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

// BuiltinAgentMeta describes a first-class built-in Agent independent of UI icons or palettes.
type BuiltinAgentMeta struct {
	Kind        string // "claude" | "codex" | "antigravity"
	Name        string
	ShortName   string
	ShortGlyph  string
	ProviderKey string // "claude" | "codex" | "gemini"
}

// BuiltinAgentsMeta returns the three built-in Agent harnesses aligned with EmberMesh's
// subscription quota pools (Claude Code, OpenAI Codex, Google Antigravity).
func BuiltinAgentsMeta() []BuiltinAgentMeta {
	return []BuiltinAgentMeta{
		{
			Kind:        "claude",
			Name:        "Claude Code",
			ShortName:   "Claude",
			ShortGlyph:  "C",
			ProviderKey: "claude",
		},
		{
			Kind:        "codex",
			Name:        "Codex",
			ShortName:   "Codex",
			ShortGlyph:  "X",
			ProviderKey: "codex",
		},
		{
			Kind:        "antigravity",
			Name:        "Antigravity",
			ShortName:   "Antigravity",
			ShortGlyph:  "A",
			ProviderKey: "gemini",
		},
	}
}

// DefaultModelsForProvider supplies conservative fallback model options when a remote peer
// does not publish ProviderStatus.AvailableModels.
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

// DraftChatSpec holds the pure-Go configuration for materializing a new Agent thread from a draft page.
type DraftChatSpec struct {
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

// ToolStep represents one persistent tool invocation step inside an assistant turn.
// Explicit snake_case JSON tags prevent ephemeral UI fields from leaking onto disk, while
// UnmarshalJSON remains backward-compatible with legacy PascalCase records.
type ToolStep struct {
	Key           string    `json:"key"`
	AgentPath     []string  `json:"agent_path,omitempty"`
	CallID        string    `json:"call_id,omitempty"`
	MCPServer     string    `json:"mcp_server,omitempty"`
	ToolKind      string    `json:"tool_kind,omitempty"`
	ToolName      string    `json:"tool_name,omitempty"`
	InputSummary  string    `json:"input_summary,omitempty"`
	RawInput      string    `json:"raw_input,omitempty"`
	OutputPreview string    `json:"output_preview,omitempty"`
	IsError       bool      `json:"is_error,omitempty"`
	Done          bool      `json:"done,omitempty"`
	DurationMs    int64     `json:"duration_ms,omitempty"`
	StartedAt     time.Time `json:"-"`
}

// UnmarshalJSON decodes both canonical snake_case ToolStep records and legacy untagged
// PascalCase ToolCardItem JSON records persisted by earlier Studio builds.
func (t *ToolStep) UnmarshalJSON(data []byte) error {
	type alias struct {
		// Canonical snake_case fields
		Key           *string  `json:"key"`
		AgentPath     []string `json:"agent_path"`
		CallID        *string  `json:"call_id"`
		MCPServer     *string  `json:"mcp_server"`
		ToolKind      *string  `json:"tool_kind"`
		ToolName      *string  `json:"tool_name"`
		InputSummary  *string  `json:"input_summary"`
		RawInput      *string  `json:"raw_input"`
		OutputPreview *string  `json:"output_preview"`
		IsError       *bool    `json:"is_error"`
		Done          *bool    `json:"done"`
		DurationMs    *int64   `json:"duration_ms"`

		// Legacy PascalCase fields from untagged wbui.ToolCardItem
		LegacyKey           *string  `json:"Key"`
		LegacyAgentPath     []string `json:"AgentPath"`
		LegacyCallID        *string  `json:"CallID"`
		LegacyMCPServer     *string  `json:"MCPServer"`
		LegacyToolKind      *string  `json:"ToolKind"`
		LegacyToolName      *string  `json:"ToolName"`
		LegacyInputSummary  *string  `json:"InputSummary"`
		LegacyRawInput      *string  `json:"RawInput"`
		LegacyOutputPreview *string  `json:"OutputPreview"`
		LegacyIsError       *bool    `json:"IsError"`
		LegacyDone          *bool    `json:"Done"`
		LegacyDurationMs    *int64   `json:"DurationMs"`
	}

	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	pickStr := func(primary, legacy *string) string {
		if primary != nil {
			return *primary
		}
		if legacy != nil {
			return *legacy
		}
		return ""
	}
	pickBool := func(primary, legacy *bool) bool {
		if primary != nil {
			return *primary
		}
		if legacy != nil {
			return *legacy
		}
		return false
	}
	pickInt64 := func(primary, legacy *int64) int64 {
		if primary != nil {
			return *primary
		}
		if legacy != nil {
			return *legacy
		}
		return 0
	}

	t.Key = pickStr(a.Key, a.LegacyKey)
	if len(a.AgentPath) > 0 {
		t.AgentPath = a.AgentPath
	} else if len(a.LegacyAgentPath) > 0 {
		t.AgentPath = a.LegacyAgentPath
	} else {
		t.AgentPath = nil
	}
	t.CallID = pickStr(a.CallID, a.LegacyCallID)
	t.MCPServer = pickStr(a.MCPServer, a.LegacyMCPServer)
	t.ToolKind = pickStr(a.ToolKind, a.LegacyToolKind)
	t.ToolName = pickStr(a.ToolName, a.LegacyToolName)
	t.InputSummary = pickStr(a.InputSummary, a.LegacyInputSummary)
	t.RawInput = pickStr(a.RawInput, a.LegacyRawInput)
	t.OutputPreview = pickStr(a.OutputPreview, a.LegacyOutputPreview)
	t.IsError = pickBool(a.IsError, a.LegacyIsError)
	t.Done = pickBool(a.Done, a.LegacyDone)
	t.DurationMs = pickInt64(a.DurationMs, a.LegacyDurationMs)
	t.StartedAt = time.Time{}
	return nil
}

// TurnSegmentKind classifies an ordered chronological block within an assistant turn.
type TurnSegmentKind string

const (
	SegmentThinking TurnSegmentKind = "thinking"
	SegmentText     TurnSegmentKind = "text"
	SegmentTools    TurnSegmentKind = "tools"
)

// TurnSegment represents one chronological block (thinking, tool burst, or prose) inside a turn.
type TurnSegment struct {
	Kind               TurnSegmentKind `json:"kind"`
	Text               string          `json:"text,omitempty"`
	ThinkingKind       string          `json:"thinking_kind,omitempty"`
	ThinkingDurationMs int64           `json:"thinking_duration_ms,omitempty"`
	Tools              []ToolStep      `json:"tools,omitempty"`
	StartedAt          time.Time       `json:"-"`
}

// Clone returns a detached copy of TurnSegment with copied Tools slice.
func (s TurnSegment) Clone() TurnSegment {
	out := s
	if len(s.Tools) > 0 {
		out.Tools = make([]ToolStep, len(s.Tools))
		for i, t := range s.Tools {
			if len(t.AgentPath) > 0 {
				t.AgentPath = append([]string(nil), t.AgentPath...)
			}
			out.Tools[i] = t
		}
	}
	return out
}

// PermissionPrompt represents an interactive tool approval request emitted by a harness.
type PermissionPrompt struct {
	RequestID     string
	AgentPath     []string
	ToolName      string
	CommandOrPath string
	DiffPreview   string
}

// QuotaAttribution captures zero-payload per-turn compute attribution displayed in the footer.
type QuotaAttribution struct {
	PrimaryModel       string
	NodesUsed          []string
	RequestCount       int
	TotalDurationMs    int64
	LatestRemainingPct float64
	FailoverCount      int
}

// AttributionFromHarness converts a harness.TurnAttribution into a detached QuotaAttribution.
func AttributionFromHarness(a *harness.TurnAttribution) *QuotaAttribution {
	if a == nil {
		return nil
	}
	return &QuotaAttribution{
		PrimaryModel:       a.PrimaryModel,
		NodesUsed:          append([]string(nil), a.NodesUsed...),
		RequestCount:       a.RequestCount,
		TotalDurationMs:    a.TotalDurationMs,
		LatestRemainingPct: a.LatestRemainingPct,
		FailoverCount:      a.FailoverCount,
	}
}

// StoredUserMessage is the JSON payload persisted for Type="user_message" in threads/<id>.jsonl.
type StoredUserMessage struct {
	SchemaVersion int                  `json:"schema_version,omitempty"`
	Text          string               `json:"text"`
	Attachments   []harness.Attachment `json:"attachments,omitempty"`
}

// StoredAssistantMessage is the JSON payload persisted for Type="assistant_message" on turn completion.
type StoredAssistantMessage struct {
	SchemaVersion      int                      `json:"schema_version,omitempty"`
	Segments           []TurnSegment            `json:"segments,omitempty"`
	Text               string                   `json:"text,omitempty"`
	Thinking           string                   `json:"thinking,omitempty"`
	ThinkingKind       string                   `json:"thinking_kind,omitempty"`
	ThinkingDurationMs int64                    `json:"thinking_duration_ms,omitempty"`
	ModelApplied       string                   `json:"model_applied,omitempty"`
	StopReason         string                   `json:"stop_reason,omitempty"`
	ExitBanner         string                   `json:"exit_banner,omitempty"`
	Attribution        *harness.TurnAttribution `json:"attribution,omitempty"`
}

// StoredCheckpoint is the JSON payload persisted for Type="turn_checkpoint" during live streaming.
type StoredCheckpoint struct {
	SchemaVersion int           `json:"schema_version,omitempty"`
	Segments      []TurnSegment `json:"segments,omitempty"`
	Text          string        `json:"text,omitempty"`
	Thinking      string        `json:"thinking,omitempty"`
}

// FormatAgentExitBanner formats a non-zero Agent process exit consistently across live runs and history replay.
func FormatAgentExitBanner(exitCode int, reason string) string {
	trimmed := strings.TrimSpace(reason)
	if trimmed != "" {
		return fmt.Sprintf("Agent 进程异常退出 (exit=%d): %s", exitCode, trimmed)
	}
	return fmt.Sprintf("Agent 进程异常退出 (exit=%d)", exitCode)
}
