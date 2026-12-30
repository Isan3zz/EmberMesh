package ui

import (
	"embermesh/internal/workbench/domain"
	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

// StoredUserMessage aliases the canonical pure-Go user message persistence payload.
type StoredUserMessage = domain.StoredUserMessage

// StoredAssistantMessage is the JSON payload persisted for Type="assistant_message" on turn completion.
// Kept structurally compatible with both UI TurnSegment snapshots and domain.StoredAssistantMessage JSON.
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

// ReplayStoredEvents delegates JSONL replay to the pure-Go domain reducer and converts
// the resulting ReplayedMessages into Viva UI ChatMessage models.
func ReplayStoredEvents(events []store.StoredEvent) []*ChatMessage {
	replayed := domain.ReplayStoredEvents(events)
	out := make([]*ChatMessage, 0, len(replayed))
	for _, rm := range replayed {
		msg := &ChatMessage{
			TurnID:             rm.TurnID,
			Role:               rm.Role,
			Text:               rm.Text,
			Thinking:           rm.Thinking,
			ThinkingKind:       rm.ThinkingKind,
			ThinkingDurationMs: rm.ThinkingDurationMs,
			Attachments:        append([]harness.Attachment(nil), rm.Attachments...),
			ModelApplied:       rm.ModelApplied,
			Attribution:        domainAttributionToUI(rm.Attribution),
			ExitBanner:         rm.ExitBanner,
		}
		if len(rm.Segments) > 0 {
			hasNonToolSeg := false
			hasTextSeg := false
			hasThinkingSeg := false
			for _, s := range rm.Segments {
				switch s.Kind {
				case domain.SegmentText:
					hasNonToolSeg = true
					hasTextSeg = true
				case domain.SegmentThinking:
					hasNonToolSeg = true
					hasThinkingSeg = true
				}
			}
			if !hasNonToolSeg {
				// Tool-only segments (e.g. legacy assistant_message without Segments, or
				// interrupted tool-only turn): flatten into legacy msg.Tools so msg.Thinking
				// and msg.Text render alongside tools without being shadowed.
				for _, s := range rm.Segments {
					for _, t := range s.Tools {
						msg.Tools = append(msg.Tools, domainToolStepToUI(t))
					}
				}
			} else {
				segs := make([]TurnSegment, 0, len(rm.Segments)+2)
				if !hasThinkingSeg && (rm.Thinking != "" || rm.ThinkingKind != "") {
					segs = append(segs, TurnSegment{
						Kind:               SegmentThinking,
						Text:               rm.Thinking,
						ThinkingKind:       rm.ThinkingKind,
						ThinkingDurationMs: rm.ThinkingDurationMs,
					})
				}
				for _, s := range rm.Segments {
					segs = append(segs, domainSegmentToUI(s))
				}
				if !hasTextSeg && rm.Text != "" {
					segs = append(segs, TurnSegment{
						Kind: SegmentText,
						Text: rm.Text,
					})
				}
				msg.Segments = segs
			}
		}
		out = append(out, msg)
	}
	return out
}
