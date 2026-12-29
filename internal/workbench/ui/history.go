package ui

import (
	"encoding/json"
	"strings"

	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

// StoredUserMessage is the JSON payload persisted for Type="user_message" in threads/<id>.jsonl.
type StoredUserMessage struct {
	Text        string               `json:"text"`
	Attachments []harness.Attachment `json:"attachments,omitempty"`
}

// StoredAssistantMessage is the JSON payload persisted for Type="assistant_message" on turn completion.
type StoredAssistantMessage struct {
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

// ReplayStoredEvents reconstructs ordered ChatMessage bubbles from a thread's JSONL event log.
func ReplayStoredEvents(events []store.StoredEvent) []*ChatMessage {
	var msgs []*ChatMessage
	findOrAddAssistant := func(turnID string) *ChatMessage {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" && (turnID == "" || msgs[i].TurnID == turnID) {
				return msgs[i]
			}
		}
		m := &ChatMessage{TurnID: turnID, Role: "assistant"}
		msgs = append(msgs, m)
		return m
	}

	for _, ev := range events {
		applyStoredEvent(&msgs, findOrAddAssistant, ev)
	}
	out := msgs[:0]
	for _, m := range msgs {
		if m.Role == "assistant" {
			m.Streaming = false
			if m.MarkInterruptedTools("上次会话在工具返回结果前中断（应用关闭或进程重启）") && m.ExitBanner == "" {
				m.ExitBanner = "上次执行在返回结果前中断，可继续发送消息重试"
			}
			if len(m.Segments) == 0 && m.Text == "" && m.Thinking == "" && m.ThinkingKind == "" && len(m.Tools) == 0 && m.ExitBanner == "" && m.Attribution == nil {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func applyStoredEvent(msgs *[]*ChatMessage, findAssistant func(string) *ChatMessage, ev store.StoredEvent) {
	switch ev.Type {
	case "user_message":
		var p StoredUserMessage
		if json.Unmarshal(ev.Payload, &p) == nil && (strings.TrimSpace(p.Text) != "" || len(p.Attachments) > 0) {
			*msgs = append(*msgs, &ChatMessage{
				TurnID:      ev.TurnID,
				Role:        "user",
				Text:        p.Text,
				Attachments: p.Attachments,
			})
		}

	case string(harness.EventTurnStart):
		_ = findAssistant(ev.TurnID)

	case string(harness.EventToolUseStart):
		var aev harness.AgentEvent
		if json.Unmarshal(ev.Payload, &aev) != nil {
			return
		}
		m := findAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
		kind, name, summary, rawIn := aev.ToolKind, aev.ToolName, aev.InputSummary, aev.RawInput
		if kind == "" {
			src := rawIn
			if src == "" {
				src = summary
			}
			sum := harness.SummarizeToolCall(name, "", aev.MCPServer, src)
			kind, summary = sum.Kind, sum.InputSummary
			if rawIn == "" {
				rawIn = sum.RawInput
			}
		}
		key := harness.ToolCompositeKey(aev.AgentPath, aev.CallID)
		for i := range m.Tools {
			if m.Tools[i].Key == key {
				if kind != "" {
					m.Tools[i].ToolKind = kind
				}
				if name != "" {
					m.Tools[i].ToolName = name
				}
				if summary != "" {
					m.Tools[i].InputSummary = summary
				}
				if rawIn != "" {
					m.Tools[i].RawInput = rawIn
				}
				return
			}
		}
		m.Tools = append(m.Tools, ToolCardItem{
			Key:          key,
			AgentPath:    aev.AgentPath,
			CallID:       aev.CallID,
			MCPServer:    aev.MCPServer,
			ToolKind:     kind,
			ToolName:     name,
			InputSummary: summary,
			RawInput:     rawIn,
		})

	case string(harness.EventToolResult):
		var aev harness.AgentEvent
		if json.Unmarshal(ev.Payload, &aev) != nil {
			return
		}
		m := findAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
		key := harness.ToolCompositeKey(aev.AgentPath, aev.CallID)
		for i := range m.Tools {
			if m.Tools[i].Key == key {
				m.Tools[i].Done = true
				m.Tools[i].IsError = aev.IsError
				m.Tools[i].OutputPreview = aev.OutputPreview
				m.Tools[i].DurationMs = aev.DurationMs
				break
			}
		}

	default:
		applyStoredAssistantEvent(findAssistant, ev)
	}
}

func applyStoredAssistantEvent(findAssistant func(string) *ChatMessage, ev store.StoredEvent) {
	switch ev.Type {
	case "turn_checkpoint":
		var cp struct {
			Segments []TurnSegment `json:"segments,omitempty"`
			Text     string        `json:"text"`
			Thinking string        `json:"thinking"`
		}
		if json.Unmarshal(ev.Payload, &cp) != nil {
			return
		}
		m := findAssistant(ev.TurnID)
		if len(cp.Segments) > 0 {
			m.Segments = cp.Segments
		}
		if cp.Text != "" {
			m.Text = cp.Text
		}
		if cp.Thinking != "" {
			m.ThinkingKind = "text"
			m.Thinking = cp.Thinking
		}

	case "assistant_message":
		var p StoredAssistantMessage
		if json.Unmarshal(ev.Payload, &p) != nil {
			return
		}
		m := findAssistant(ev.TurnID)
		m.Streaming = false
		if len(p.Segments) > 0 {
			m.Segments = p.Segments
			m.Tools = nil
		}
		if p.Text != "" {
			m.Text = p.Text
		}
		if p.Thinking != "" {
			m.Thinking = p.Thinking
		}
		if p.ThinkingKind != "" {
			m.ThinkingKind = p.ThinkingKind
		}
		if p.ThinkingDurationMs > 0 {
			m.ThinkingDurationMs = p.ThinkingDurationMs
		}
		if p.ModelApplied != "" {
			m.ModelApplied = p.ModelApplied
		}
		if p.ExitBanner != "" {
			m.ExitBanner = p.ExitBanner
		} else if strings.HasPrefix(p.StopReason, "error:") {
			m.ExitBanner = strings.TrimSpace(strings.TrimPrefix(p.StopReason, "error:"))
		}
		if p.Attribution != nil {
			m.Attribution = toQuotaAttributionBadge(p.Attribution)
		}

	case string(harness.EventTurnComplete):
		var aev harness.AgentEvent
		if json.Unmarshal(ev.Payload, &aev) != nil {
			return
		}
		m := findAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
		m.Streaming = false
		if aev.ModelApplied != "" && m.ModelApplied == "" {
			m.ModelApplied = aev.ModelApplied
		}
		if strings.HasPrefix(aev.StopReason, "error:") && m.ExitBanner == "" {
			m.ExitBanner = strings.TrimSpace(strings.TrimPrefix(aev.StopReason, "error:"))
		}
		if aev.Attribution != nil && m.Attribution == nil {
			m.Attribution = toQuotaAttributionBadge(aev.Attribution)
		}

	case string(harness.EventExited):
		var aev harness.AgentEvent
		if json.Unmarshal(ev.Payload, &aev) != nil || aev.ExitCode == nil || *aev.ExitCode == 0 {
			return
		}
		m := findAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
		m.Streaming = false
		if m.ExitBanner == "" {
			m.ExitBanner = strings.TrimSpace(aev.Reason)
		}
	}
}

func toQuotaAttributionBadge(a *harness.TurnAttribution) *QuotaAttributionBadge {
	if a == nil {
		return nil
	}
	return &QuotaAttributionBadge{
		PrimaryModel:       a.PrimaryModel,
		NodesUsed:          a.NodesUsed,
		RequestCount:       a.RequestCount,
		TotalDurationMs:    a.TotalDurationMs,
		LatestRemainingPct: a.LatestRemainingPct,
		FailoverCount:      a.FailoverCount,
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
