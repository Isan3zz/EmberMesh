package domain

import (
	"encoding/json"
	"strings"
	"time"

	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

// TurnAccumulator builds chronological TurnSegments for a single assistant turn.
// It is shared identically by live streaming (StudioService) and JSONL history replay.
type TurnAccumulator struct {
	Segments           []TurnSegment
	Text               string
	Thinking           string
	ThinkingKind       string
	ThinkingDurationMs int64
	StartedAt          time.Time
	ModelApplied       string
	ExitBanner         string
	Attribution        *QuotaAttribution
	Streaming          bool
}

// CloseOpenThinking freezes duration for any open thinking segment.
func (t *TurnAccumulator) CloseOpenThinking(now time.Time) {
	for i := range t.Segments {
		seg := &t.Segments[i]
		if seg.Kind != SegmentThinking {
			continue
		}
		if seg.ThinkingDurationMs == 0 && !seg.StartedAt.IsZero() && (seg.Text != "" || seg.ThinkingKind != "") {
			seg.ThinkingDurationMs = now.Sub(seg.StartedAt).Milliseconds()
		}
	}
}

// AppendThinkingDelta appends a thinking chunk into the active thinking segment,
// or creates a new thinking segment after text/tools.
func (t *TurnAccumulator) AppendThinkingDelta(kind, delta string, now time.Time) (int, bool) {
	if len(t.Segments) > 0 && t.Segments[len(t.Segments)-1].Kind == SegmentThinking {
		seg := &t.Segments[len(t.Segments)-1]
		if kind == "redacted" {
			seg.ThinkingKind = "redacted"
		} else {
			seg.Text += delta
			if seg.Text != "" {
				seg.ThinkingKind = "text"
			} else if seg.ThinkingKind == "" && kind != "" {
				seg.ThinkingKind = kind
			}
		}
		return len(t.Segments) - 1, false
	}
	seg := TurnSegment{
		Kind:         SegmentThinking,
		Text:         delta,
		ThinkingKind: kind,
		StartedAt:    now,
	}
	if kind == "redacted" {
		seg.ThinkingKind = "redacted"
	} else if seg.Text != "" {
		seg.ThinkingKind = "text"
	}
	t.Segments = append(t.Segments, seg)
	return len(t.Segments) - 1, true
}

// AppendTextDelta appends a prose chunk into the active text segment,
// closing any preceding thinking segment and starting a new text segment after tools.
func (t *TurnAccumulator) AppendTextDelta(delta string, now time.Time) (int, bool) {
	if delta == "" {
		if len(t.Segments) > 0 && t.Segments[len(t.Segments)-1].Kind == SegmentText {
			return len(t.Segments) - 1, false
		}
		return -1, false
	}
	t.CloseOpenThinking(now)
	if len(t.Segments) > 0 && t.Segments[len(t.Segments)-1].Kind == SegmentText {
		t.Segments[len(t.Segments)-1].Text += delta
		return len(t.Segments) - 1, false
	}
	t.Segments = append(t.Segments, TurnSegment{
		Kind: SegmentText,
		Text: delta,
	})
	return len(t.Segments) - 1, true
}

// UpsertToolStart inserts or updates a tool invocation inside the chronological tool segment.
func (t *TurnAccumulator) UpsertToolStart(item ToolStep, now time.Time) {
	t.CloseOpenThinking(now)
	for si := range t.Segments {
		if t.Segments[si].Kind != SegmentTools {
			continue
		}
		for ti := range t.Segments[si].Tools {
			if t.Segments[si].Tools[ti].Key == item.Key {
				cur := &t.Segments[si].Tools[ti]
				if item.ToolKind != "" {
					cur.ToolKind = item.ToolKind
				}
				if item.ToolName != "" {
					cur.ToolName = item.ToolName
				}
				if item.InputSummary != "" {
					cur.InputSummary = item.InputSummary
				}
				if item.RawInput != "" {
					cur.RawInput = item.RawInput
				}
				return
			}
		}
	}
	if len(t.Segments) > 0 && t.Segments[len(t.Segments)-1].Kind == SegmentTools {
		t.Segments[len(t.Segments)-1].Tools = append(t.Segments[len(t.Segments)-1].Tools, item)
		return
	}
	t.Segments = append(t.Segments, TurnSegment{
		Kind:  SegmentTools,
		Tools: []ToolStep{item},
	})
}

// CompleteToolResult marks a matching tool step complete inside Segments.
func (t *TurnAccumulator) CompleteToolResult(key string, isError bool, output string, durationMs int64, now time.Time) {
	for si := range t.Segments {
		if t.Segments[si].Kind != SegmentTools {
			continue
		}
		for ti := range t.Segments[si].Tools {
			if t.Segments[si].Tools[ti].Key == key {
				step := &t.Segments[si].Tools[ti]
				step.Done = true
				step.IsError = isError
				step.OutputPreview = output
				if durationMs > 0 {
					step.DurationMs = durationMs
				} else if !step.StartedAt.IsZero() && !now.IsZero() {
					step.DurationMs = now.Sub(step.StartedAt).Milliseconds()
				}
				return
			}
		}
	}
}

// MarkInterruptedTools marks any still-running tool steps in Segments as interrupted.
func (t *TurnAccumulator) MarkInterruptedTools(reason string) bool {
	interrupted := false
	for si := range t.Segments {
		if t.Segments[si].Kind != SegmentTools {
			continue
		}
		for ti := range t.Segments[si].Tools {
			step := &t.Segments[si].Tools[ti]
			if step.Done {
				continue
			}
			step.Done = true
			step.IsError = true
			if step.OutputPreview == "" && reason != "" {
				step.OutputPreview = reason
			}
			interrupted = true
		}
	}
	return interrupted
}

// FinalizeSegments marks the turn finished and freezes thinking/incomplete tool states.
func (t *TurnAccumulator) FinalizeSegments(now time.Time) {
	t.Streaming = false
	t.CloseOpenThinking(now)
	t.MarkInterruptedTools("执行已结束（工具未返回结果）")
}

// SnapshotSegments returns a detached deep copy of Segments suitable for persistence or UI push.
func (t *TurnAccumulator) SnapshotSegments() []TurnSegment {
	if len(t.Segments) == 0 {
		return nil
	}
	out := make([]TurnSegment, len(t.Segments))
	for i, s := range t.Segments {
		out[i] = s.Clone()
	}
	return out
}

// ReplayedMessage is the pure-Go message produced by replaying a thread's JSONL event log.
type ReplayedMessage struct {
	TurnID             string
	Role               string // "user" | "assistant"
	Segments           []TurnSegment
	Text               string
	Thinking           string
	ThinkingKind       string
	ThinkingDurationMs int64
	Attachments        []harness.Attachment
	ModelApplied       string
	Attribution        *QuotaAttribution
	ExitBanner         string
}

// ReplayStoredEvents deterministically reconstructs ordered messages from a thread's JSONL event log
// (plus any crash checkpoint), storing all tool steps uniformly inside Segments so post-checkpoint
// interrupted tools are never lost or shadowed.
func ReplayStoredEvents(events []store.StoredEvent) []ReplayedMessage {
	type replayEntry struct {
		turnID      string
		role        string
		acc         TurnAccumulator
		attachments []harness.Attachment
	}

	var entries []*replayEntry
	findOrAddAssistant := func(turnID string) *replayEntry {
		for i := len(entries) - 1; i >= 0; i-- {
			if entries[i].role == "assistant" && (turnID == "" || entries[i].turnID == turnID) {
				return entries[i]
			}
		}
		e := &replayEntry{turnID: turnID, role: "assistant"}
		entries = append(entries, e)
		return e
	}

	for _, ev := range events {
		switch ev.Type {
		case "user_message":
			var p StoredUserMessage
			if json.Unmarshal(ev.Payload, &p) == nil && (strings.TrimSpace(p.Text) != "" || len(p.Attachments) > 0) {
				e := &replayEntry{
					turnID:      ev.TurnID,
					role:        "user",
					attachments: p.Attachments,
				}
				e.acc.Text = p.Text
				entries = append(entries, e)
			}

		case string(harness.EventTurnStart):
			_ = findOrAddAssistant(ev.TurnID)

		case string(harness.EventToolUseStart):
			var aev harness.AgentEvent
			if json.Unmarshal(ev.Payload, &aev) != nil {
				continue
			}
			e := findOrAddAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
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
			e.acc.UpsertToolStart(ToolStep{
				Key:          harness.ToolCompositeKey(aev.AgentPath, aev.CallID),
				AgentPath:    aev.AgentPath,
				CallID:       aev.CallID,
				MCPServer:    aev.MCPServer,
				ToolKind:     kind,
				ToolName:     name,
				InputSummary: summary,
				RawInput:     rawIn,
			}, time.Time{})

		case string(harness.EventToolResult):
			var aev harness.AgentEvent
			if json.Unmarshal(ev.Payload, &aev) != nil {
				continue
			}
			e := findOrAddAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
			key := harness.ToolCompositeKey(aev.AgentPath, aev.CallID)
			e.acc.CompleteToolResult(key, aev.IsError, aev.OutputPreview, aev.DurationMs, time.Time{})

		case "turn_checkpoint":
			var cp StoredCheckpoint
			if json.Unmarshal(ev.Payload, &cp) != nil {
				continue
			}
			e := findOrAddAssistant(ev.TurnID)
			if len(cp.Segments) > 0 {
				// Preserve any tool steps recorded in the JSONL after the checkpoint was written.
				existingTools := collectToolSteps(e.acc.Segments)
				e.acc.Segments = cp.Segments
				for _, step := range existingTools {
					if !hasToolKey(e.acc.Segments, step.Key) {
						e.acc.UpsertToolStart(step, time.Time{})
					} else if step.Done {
						e.acc.CompleteToolResult(step.Key, step.IsError, step.OutputPreview, step.DurationMs, time.Time{})
					}
				}
			}
			if cp.Text != "" {
				e.acc.Text = cp.Text
			}
			if cp.Thinking != "" {
				e.acc.ThinkingKind = "text"
				e.acc.Thinking = cp.Thinking
			}

		case "assistant_message":
			var p StoredAssistantMessage
			if json.Unmarshal(ev.Payload, &p) != nil {
				continue
			}
			e := findOrAddAssistant(ev.TurnID)
			e.acc.Streaming = false
			if len(p.Segments) > 0 {
				e.acc.Segments = p.Segments
			}
			if p.Text != "" {
				e.acc.Text = p.Text
			}
			if p.Thinking != "" {
				e.acc.Thinking = p.Thinking
			}
			if p.ThinkingKind != "" {
				e.acc.ThinkingKind = p.ThinkingKind
			}
			if p.ThinkingDurationMs > 0 {
				e.acc.ThinkingDurationMs = p.ThinkingDurationMs
			}
			if p.ModelApplied != "" {
				e.acc.ModelApplied = p.ModelApplied
			}
			if p.ExitBanner != "" {
				e.acc.ExitBanner = p.ExitBanner
			} else if strings.HasPrefix(p.StopReason, "error:") {
				e.acc.ExitBanner = strings.TrimSpace(strings.TrimPrefix(p.StopReason, "error:"))
			}
			if p.Attribution != nil {
				e.acc.Attribution = AttributionFromHarness(p.Attribution)
			}

		case string(harness.EventTurnComplete):
			var aev harness.AgentEvent
			if json.Unmarshal(ev.Payload, &aev) != nil {
				continue
			}
			e := findOrAddAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
			e.acc.Streaming = false
			if aev.ModelApplied != "" && e.acc.ModelApplied == "" {
				e.acc.ModelApplied = aev.ModelApplied
			}
			if strings.HasPrefix(aev.StopReason, "error:") && e.acc.ExitBanner == "" {
				e.acc.ExitBanner = strings.TrimSpace(strings.TrimPrefix(aev.StopReason, "error:"))
			}
			if aev.Attribution != nil && e.acc.Attribution == nil {
				e.acc.Attribution = AttributionFromHarness(aev.Attribution)
			}

		case string(harness.EventExited):
			var aev harness.AgentEvent
			if json.Unmarshal(ev.Payload, &aev) != nil || aev.ExitCode == nil || *aev.ExitCode == 0 {
				continue
			}
			e := findOrAddAssistant(firstNonEmpty(ev.TurnID, aev.TurnID))
			e.acc.Streaming = false
			if e.acc.ExitBanner == "" {
				e.acc.ExitBanner = FormatAgentExitBanner(*aev.ExitCode, aev.Reason)
			}
		}
	}

	out := make([]ReplayedMessage, 0, len(entries))
	for _, e := range entries {
		if e.role == "assistant" {
			e.acc.Streaming = false
			if e.acc.MarkInterruptedTools("上次会话在工具返回结果前中断（应用关闭或进程重启）") && e.acc.ExitBanner == "" {
				e.acc.ExitBanner = "上次执行在返回结果前中断，可继续发送消息重试"
			}
			if len(e.acc.Segments) == 0 && e.acc.Text == "" && e.acc.Thinking == "" && e.acc.ThinkingKind == "" && e.acc.ExitBanner == "" && e.acc.Attribution == nil {
				continue
			}
		}
		out = append(out, ReplayedMessage{
			TurnID:             e.turnID,
			Role:               e.role,
			Segments:           e.acc.SnapshotSegments(),
			Text:               e.acc.Text,
			Thinking:           e.acc.Thinking,
			ThinkingKind:       e.acc.ThinkingKind,
			ThinkingDurationMs: e.acc.ThinkingDurationMs,
			Attachments:        e.attachments,
			ModelApplied:       e.acc.ModelApplied,
			Attribution:        e.acc.Attribution,
			ExitBanner:         e.acc.ExitBanner,
		})
	}
	return out
}

func collectToolSteps(segs []TurnSegment) []ToolStep {
	var out []ToolStep
	for _, s := range segs {
		if s.Kind == SegmentTools {
			out = append(out, s.Tools...)
		}
	}
	return out
}

func hasToolKey(segs []TurnSegment, key string) bool {
	for _, s := range segs {
		if s.Kind != SegmentTools {
			continue
		}
		for _, t := range s.Tools {
			if t.Key == key {
				return true
			}
		}
	}
	return false
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
