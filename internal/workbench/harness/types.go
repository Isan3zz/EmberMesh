package harness

import (
	"context"
	"strings"
)

type HarnessKind string

const (
	KindClaudeCode  HarnessKind = "claude"
	KindCodex       HarnessKind = "codex"
	KindAntigravity HarnessKind = "antigravity"
	KindCustomACP   HarnessKind = "acp"
)

type PermissionMode string

const (
	PermAsk         PermissionMode = "ask"
	PermAcceptEdits PermissionMode = "accept_edits"
	PermAuto        PermissionMode = "auto"
)

type BinaryStatus struct {
	Kind      HarnessKind `json:"kind"`
	Available bool        `json:"available"`
	Path      string      `json:"path,omitempty"`
	Version   string      `json:"version,omitempty"`
	Error     string      `json:"error,omitempty"`
}

type Attachment struct {
	Kind      string `json:"kind"` // "file" | "image"
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

type StartOptions struct {
	ThreadID       string
	SessionID      string // Session key injected into /_s/<SessionID>
	WorkDir        string // Thread workspace root (Worktree or Direct)
	GatewayBaseURL string // e.g. http://127.0.0.1:17890
	GatewayToken   string // Per-session 32B random hex session_token
	Model          string // Optional initial model override
	Effort         string // Optional thinking/reasoning effort ("low"|"medium"|"high"|"xhigh"|"max")
	PermissionMode PermissionMode
	ResumeNativeID string // Native CLI session/thread ID for resume
	RuntimeDir     string // Per-user protected runtime directory for temporary settings files
	ExtraEnv       map[string]string
}

type PromptInput struct {
	TurnID         string
	Text           string
	Model          string         // Optional turn-level model override
	Effort         string         // Optional turn-level thinking/reasoning effort override
	PermissionMode PermissionMode // Optional turn-level permission mode override
	Attachments    []Attachment
}

type PermissionDecision struct {
	RequestID string
	Allow     bool
	Remember  bool
	Reason    string
}

// TokenUsage follows "unreported => nil, explicit zero => &0, never inferred" (TECH_SPEC_WORKBENCH §4.2).
type TokenUsage struct {
	Input         *int `json:"input,omitempty"`
	Output        *int `json:"output,omitempty"`
	Reasoning     *int `json:"reasoning,omitempty"`
	CacheRead     *int `json:"cache_read,omitempty"`
	CacheWrite    *int `json:"cache_write,omitempty"`
	ContextUsed   *int `json:"context_used,omitempty"`
	ContextWindow *int `json:"context_window,omitempty"`
}

func IntPtr(v int) *int { return &v }

type EventType string

const (
	EventSessionReady        EventType = "session_ready"
	EventTurnStart           EventType = "turn_start"
	EventThinkingDelta       EventType = "thinking_delta"
	EventTextDelta           EventType = "text_delta"
	EventToolUseStart        EventType = "tool_use_start"
	EventToolResult          EventType = "tool_result"
	EventPermissionRequest   EventType = "permission_request"
	EventPermissionCancelled EventType = "permission_cancelled"
	EventRuntimeState        EventType = "runtime_state"
	EventRetry               EventType = "retry"
	EventQuotaAttribution    EventType = "quota_attribution"
	EventFailoverNotice      EventType = "failover_notice"
	EventTitleUpdated        EventType = "title_updated"
	EventTurnComplete        EventType = "turn_complete"
	EventExited              EventType = "exited"
)

// TurnAttribution holds zero-pollution per-turn aggregated gateway compute metadata.
type TurnAttribution struct {
	TurnID             string   `json:"turn_id"`
	RequestCount       int      `json:"request_count"`
	PrimaryModel       string   `json:"primary_model,omitempty"`
	NodesUsed          []string `json:"nodes_used,omitempty"`
	TotalDurationMs    int64    `json:"total_duration_ms"`
	LatestRemainingPct float64  `json:"latest_remaining_pct"`
	FailoverCount      int      `json:"failover_count,omitempty"`
}

type FailoverNotice struct {
	FromNode string `json:"from_node"`
	ToNode   string `json:"to_node"`
	Reason   string `json:"reason"`
}

// AgentEvent is the flat pure-Go normalized runtime event emitted by every Harness adapter.
type AgentEvent struct {
	Seq             uint64           `json:"seq"`
	Type            EventType        `json:"type"`
	TurnID          string           `json:"turn_id,omitempty"`
	Title           string           `json:"title,omitempty"`
	AgentPath       []string         `json:"agent_path,omitempty"`
	MessageID       string           `json:"message_id,omitempty"`
	ThinkingKind    string           `json:"thinking_kind,omitempty"` // "text" | "redacted" | "empty"
	Delta           string           `json:"delta,omitempty"`
	CallID          string           `json:"call_id,omitempty"`
	MCPServer       string           `json:"mcp_server,omitempty"`
	ToolKind        string           `json:"tool_kind,omitempty"` // "shell" | "read" | "write" | "edit" | "search" | "web" | "mcp" | "tool"
	ToolName        string           `json:"tool_name,omitempty"`
	InputSummary    string           `json:"input_summary,omitempty"`
	RawInput        string           `json:"raw_input,omitempty"`
	OutputPreview   string           `json:"output_preview,omitempty"`
	IsError         bool             `json:"is_error,omitempty"`
	DurationMs      int64            `json:"duration_ms,omitempty"`
	RequestID       string           `json:"request_id,omitempty"`
	CommandOrPath   string           `json:"command_or_path,omitempty"`
	DiffPreview     string           `json:"diff_preview,omitempty"`
	ModelApplied    string           `json:"model_applied,omitempty"`
	Effort          string           `json:"effort,omitempty"`
	Usage           *TokenUsage      `json:"usage,omitempty"`
	ExitCode        *int             `json:"exit_code,omitempty"`
	Reason          string           `json:"reason,omitempty"`
	Attempt         int              `json:"attempt,omitempty"`
	DelayMs         int64            `json:"delay_ms,omitempty"`
	NativeSessionID string           `json:"native_session_id,omitempty"`
	Harness         HarnessKind      `json:"harness,omitempty"`
	Capabilities    []string         `json:"capabilities,omitempty"`
	UserText        string           `json:"user_text,omitempty"`
	MergedThinking  string           `json:"merged_thinking,omitempty"`
	MergedText      string           `json:"merged_text,omitempty"`
	StopReason      string           `json:"stop_reason,omitempty"`
	Attribution     *TurnAttribution `json:"attribution,omitempty"`
	Failover        *FailoverNotice  `json:"failover,omitempty"`
	OutsideTurn     bool             `json:"outside_turn,omitempty"`
	Timestamp       int64            `json:"ts"`
}

// SessionHandle represents one live running third-party Agent subprocess session.
type SessionHandle interface {
	SendPrompt(ctx context.Context, input PromptInput) error
	SetModel(ctx context.Context, model string) error
	RespondPermission(ctx context.Context, dec PermissionDecision) error
	Interrupt(ctx context.Context) error
	NativeSessionID() string
	Events() <-chan AgentEvent
	Close() error
}

// Driver detects and spawns sessions for a specific Agent CLI harness.
type Driver interface {
	Kind() HarnessKind
	Detect(ctx context.Context) BinaryStatus
	StartSession(ctx context.Context, opts StartOptions) (SessionHandle, error)
}

const MaxToolPreviewBytes = 16 << 10

// ToolCompositeKey uniquely identifies a tool call across concurrent main and subagent trees.
func ToolCompositeKey(agentPath []string, callID string) string {
	if len(agentPath) == 0 {
		return callID
	}
	return strings.Join(agentPath, "/") + "::" + callID
}

// TruncatePreview truncates verbose tool output to at most maxBytes UTF-8-safely.
func TruncatePreview(s string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = MaxToolPreviewBytes
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "\n...[truncated]"
}

// ScrubEnv returns a copy of base environment variables with dropKeys removed (case-insensitively)
// and overrides applied cleanly.
func ScrubEnv(base []string, dropKeys []string, overrides map[string]string) []string {
	drop := make(map[string]struct{}, len(dropKeys)+len(overrides))
	for _, k := range dropKeys {
		drop[strings.ToUpper(strings.TrimSpace(k))] = struct{}{}
	}
	for k := range overrides {
		drop[strings.ToUpper(strings.TrimSpace(k))] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToUpper(kv[:eq])
		if _, blocked := drop[key]; blocked {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if strings.TrimSpace(k) != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// ParseMCPToolName splits Claude/ACP prefixed MCP tool names (e.g. "mcp__github__create_issue")
// into (server, toolName). Non-MCP built-in tools return ("", rawName).
func ParseMCPToolName(rawName string) (mcpServer, toolName string) {
	if strings.HasPrefix(rawName, "mcp__") {
		rest := strings.TrimPrefix(rawName, "mcp__")
		if idx := strings.Index(rest, "__"); idx > 0 {
			return rest[:idx], rest[idx+2:]
		}
	}
	return "", rawName
}
