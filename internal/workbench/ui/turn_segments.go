package ui

import (
	"time"

	"embermesh/internal/workbench/harness"
)

// CollapseOpenThinking freezes duration and collapses non-user-toggled thinking segments.
func (m *ChatMessage) CollapseOpenThinking(now time.Time) {
	for i := range m.Segments {
		seg := &m.Segments[i]
		if seg.Kind != SegmentThinking {
			continue
		}
		if seg.ThinkingDurationMs == 0 && !seg.StartedAt.IsZero() && (seg.Text != "" || seg.ThinkingKind != "") {
			seg.ThinkingDurationMs = now.Sub(seg.StartedAt).Milliseconds()
		}
		if !seg.ThinkingUserToggled {
			seg.ThinkingExpanded = false
		}
	}
}

// AppendThinkingDelta appends a thinking chunk into the active thinking segment,
// or starts a new chronological thinking segment if the previous segment was text/tools.
func (m *ChatMessage) AppendThinkingDelta(kind, delta string, now time.Time) (int, bool) {
	if len(m.Segments) > 0 && m.Segments[len(m.Segments)-1].Kind == SegmentThinking {
		seg := &m.Segments[len(m.Segments)-1]
		if kind == "redacted" {
			seg.ThinkingKind = "redacted"
		} else {
			seg.Text += delta
			if seg.Text != "" {
				seg.ThinkingKind = "text"
				if m.Streaming && !seg.ThinkingUserToggled {
					seg.ThinkingExpanded = true
				}
			} else if seg.ThinkingKind == "" && kind != "" {
				seg.ThinkingKind = kind
			}
		}
		return len(m.Segments) - 1, false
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
		seg.ThinkingExpanded = m.Streaming
	}
	m.Segments = append(m.Segments, seg)
	return len(m.Segments) - 1, true
}

// AppendTextDelta appends a prose chunk into the active text segment,
// closing any preceding thinking block and starting a new text segment after tools.
func (m *ChatMessage) AppendTextDelta(delta string, now time.Time) (int, bool) {
	if delta == "" {
		if len(m.Segments) > 0 && m.Segments[len(m.Segments)-1].Kind == SegmentText {
			return len(m.Segments) - 1, false
		}
		return -1, false
	}
	m.CollapseOpenThinking(now)
	if len(m.Segments) > 0 && m.Segments[len(m.Segments)-1].Kind == SegmentText {
		m.Segments[len(m.Segments)-1].Text += delta
		return len(m.Segments) - 1, false
	}
	m.Segments = append(m.Segments, TurnSegment{
		Kind: SegmentText,
		Text: delta,
	})
	return len(m.Segments) - 1, true
}

// SetSegmentContent updates a specific segment's full text in place (safe for coalesced UI streaming).
func (m *ChatMessage) SetSegmentContent(segIdx int, kind TurnSegmentKind, thinkKind, content string, now time.Time) {
	if segIdx < 0 {
		return
	}
	if kind == SegmentText {
		m.CollapseOpenThinking(now)
	}
	for len(m.Segments) <= segIdx {
		m.Segments = append(m.Segments, TurnSegment{Kind: kind, StartedAt: now})
	}
	seg := &m.Segments[segIdx]
	seg.Kind = kind
	seg.Text = content
	if kind == SegmentThinking {
		if thinkKind == "redacted" {
			seg.ThinkingKind = "redacted"
		} else if content != "" {
			seg.ThinkingKind = "text"
			if m.Streaming && !seg.ThinkingUserToggled && segIdx == len(m.Segments)-1 {
				seg.ThinkingExpanded = true
			}
		} else if seg.ThinkingKind == "" && thinkKind != "" {
			seg.ThinkingKind = thinkKind
		}
	}
}

// UpsertToolStart inserts or updates a tool step inside the chronological tool segment.
func (m *ChatMessage) UpsertToolStart(item ToolCardItem, now time.Time) {
	m.CollapseOpenThinking(now)
	for si := range m.Segments {
		if m.Segments[si].Kind != SegmentTools {
			continue
		}
		for ti := range m.Segments[si].Tools {
			if m.Segments[si].Tools[ti].Key == item.Key {
				t := &m.Segments[si].Tools[ti]
				if item.ToolKind != "" {
					t.ToolKind = item.ToolKind
				}
				if item.ToolName != "" {
					t.ToolName = item.ToolName
				}
				if item.InputSummary != "" {
					t.InputSummary = item.InputSummary
				}
				if item.RawInput != "" {
					t.RawInput = item.RawInput
				}
				return
			}
		}
	}
	if len(m.Segments) > 0 && m.Segments[len(m.Segments)-1].Kind == SegmentTools {
		m.Segments[len(m.Segments)-1].Tools = append(m.Segments[len(m.Segments)-1].Tools, item)
		return
	}
	m.Segments = append(m.Segments, TurnSegment{
		Kind:  SegmentTools,
		Tools: []ToolCardItem{item},
	})
}

// CompleteToolResult marks a matching tool step complete inside Segments (or legacy Tools).
func (m *ChatMessage) CompleteToolResult(key string, isError bool, output string, durationMs int64, now time.Time) {
	applyDone := func(t *ToolCardItem) {
		t.Done = true
		t.IsError = isError
		t.OutputPreview = output
		if durationMs > 0 {
			t.DurationMs = durationMs
		} else if !t.StartedAt.IsZero() {
			t.DurationMs = now.Sub(t.StartedAt).Milliseconds()
		}
	}
	for si := range m.Segments {
		if m.Segments[si].Kind != SegmentTools {
			continue
		}
		for ti := range m.Segments[si].Tools {
			if m.Segments[si].Tools[ti].Key == key {
				applyDone(&m.Segments[si].Tools[ti])
				return
			}
		}
	}
	for ti := range m.Tools {
		if m.Tools[ti].Key == key {
			applyDone(&m.Tools[ti])
			return
		}
	}
}

// MarkInterruptedTools marks any still-running tool steps in Segments/Tools as interrupted
// so closed, exited, or replayed historical turns never spin indefinitely.
func (m *ChatMessage) MarkInterruptedTools(reason string) bool {
	interrupted := false
	mark := func(t *ToolCardItem) {
		if t.Done {
			return
		}
		t.Done = true
		t.IsError = true
		if t.OutputPreview == "" && reason != "" {
			t.OutputPreview = reason
		}
		interrupted = true
	}
	for si := range m.Segments {
		if m.Segments[si].Kind != SegmentTools {
			continue
		}
		for ti := range m.Segments[si].Tools {
			mark(&m.Segments[si].Tools[ti])
		}
	}
	for ti := range m.Tools {
		mark(&m.Tools[ti])
	}
	return interrupted
}

// FinalizeSegments marks the turn complete and collapses non-user-toggled thinking blocks.
func (m *ChatMessage) FinalizeSegments(now time.Time) {
	m.Streaming = false
	m.CollapseOpenThinking(now)
	m.MarkInterruptedTools("执行已结束（工具未返回结果）")
}

// HasRunningTool reports whether any tool step in Segments or legacy Tools is still running.
func (m *ChatMessage) HasRunningTool() bool {
	for si := range m.Segments {
		if m.Segments[si].Kind != SegmentTools {
			continue
		}
		for ti := range m.Segments[si].Tools {
			if !m.Segments[si].Tools[ti].Done {
				return true
			}
		}
	}
	for ti := range m.Tools {
		if !m.Tools[ti].Done {
			return true
		}
	}
	return false
}

// SnapshotSegments returns a detached deep copy of Segments suitable for JSON persistence.
func (m *ChatMessage) SnapshotSegments() []TurnSegment {
	if len(m.Segments) == 0 {
		return nil
	}
	out := make([]TurnSegment, len(m.Segments))
	for i, s := range m.Segments {
		s.mdState = nil
		s.ThinkingExpanded = false
		s.ThinkingUserToggled = false
		s.ToolsExpanded = false
		if len(s.Tools) > 0 {
			s.Tools = append([]ToolCardItem(nil), s.Tools...)
		}
		out[i] = s
	}
	return out
}

// CloneForFork returns a detached deep copy of ChatMessage for forked threads,
// stripping active streaming/pending-approval state so forks never spin indefinitely.
func (m *ChatMessage) CloneForFork() *ChatMessage {
	cp := *m
	cp.Streaming = false
	cp.ThinkingExpanded = false
	cp.ThinkingUserToggled = false
	cp.GroupExpanded = nil
	cp.mdState = nil
	cp.Segments = m.SnapshotSegments()
	for si := range cp.Segments {
		for ti := range cp.Segments[si].Tools {
			cp.Segments[si].Tools[ti].Done = true
		}
	}
	if len(m.Tools) > 0 {
		cp.Tools = append([]ToolCardItem(nil), m.Tools...)
		for ti := range cp.Tools {
			cp.Tools[ti].Done = true
		}
	}
	if len(m.Attachments) > 0 {
		cp.Attachments = append([]harness.Attachment(nil), m.Attachments...)
	}
	cp.Permissions = nil
	return &cp
}
