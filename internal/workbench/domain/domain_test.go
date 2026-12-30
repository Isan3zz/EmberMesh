package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"embermesh/internal/workbench/harness"
	"embermesh/internal/workbench/store"
)

func TestToolStepUnmarshalBothSnakeCaseAndLegacyPascalCase(t *testing.T) {
	legacyRaw := `{
		"Key": "call-1",
		"AgentPath": ["sub"],
		"CallID": "call-1",
		"MCPServer": "fs",
		"ToolKind": "shell",
		"ToolName": "bash",
		"InputSummary": "ls -la",
		"RawInput": "{\"cmd\":\"ls -la\"}",
		"OutputPreview": "ok",
		"IsError": true,
		"Done": true,
		"DurationMs": 420,
		"Expanded": true
	}`
	var legacy ToolStep
	if err := json.Unmarshal([]byte(legacyRaw), &legacy); err != nil {
		t.Fatalf("unmarshal legacy ToolStep: %v", err)
	}
	if legacy.Key != "call-1" || legacy.ToolKind != "shell" || legacy.ToolName != "bash" || !legacy.Done || !legacy.IsError || legacy.DurationMs != 420 || len(legacy.AgentPath) != 1 || legacy.AgentPath[0] != "sub" {
		t.Fatalf("unexpected legacy decoded ToolStep: %+v", legacy)
	}

	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal ToolStep: %v", err)
	}
	if strings.Contains(string(encoded), "Expanded") || strings.Contains(string(encoded), "StartedAt") {
		t.Fatalf("ephemeral UI fields must not be marshaled: %s", string(encoded))
	}
	if !strings.Contains(string(encoded), `"tool_name":"bash"`) {
		t.Fatalf("expected canonical snake_case json tags, got %s", string(encoded))
	}

	var roundTrip ToolStep
	if err := json.Unmarshal(encoded, &roundTrip); err != nil {
		t.Fatalf("unmarshal snake_case ToolStep: %v", err)
	}
	if roundTrip.Key != legacy.Key || roundTrip.ToolName != legacy.ToolName || roundTrip.DurationMs != legacy.DurationMs || !roundTrip.Done {
		t.Fatalf("round-trip mismatch: %+v vs %+v", roundTrip, legacy)
	}
}

func TestReplayStoredEventsPreservesPostCheckpointToolsAndConsistentExitBanner(t *testing.T) {
	toolStartRaw, _ := json.Marshal(harness.AgentEvent{
		Type:         harness.EventToolUseStart,
		TurnID:       "turn_1",
		CallID:       "call_post_cp",
		ToolKind:     "shell",
		ToolName:     "bash",
		InputSummary: "go test ./...",
	})
	cpRaw, _ := json.Marshal(StoredCheckpoint{
		Segments: []TurnSegment{
			{Kind: SegmentText, Text: "Working on tests..."},
		},
		Text: "Working on tests...",
	})
	exitCode := 137
	exitRaw, _ := json.Marshal(harness.AgentEvent{
		Type:     harness.EventExited,
		TurnID:   "turn_1",
		ExitCode: &exitCode,
		Reason:   "killed",
	})

	// Simulate ReadEvents order: JSONL events first (including a tool_use_start recorded after checkpoint),
	// followed by the last checkpoint file appended at the tail.
	events := []store.StoredEvent{
		{Seq: 1, Type: string(harness.EventTurnStart), TurnID: "turn_1"},
		{Seq: 2, Type: string(harness.EventToolUseStart), TurnID: "turn_1", Payload: toolStartRaw},
		{Seq: 3, Type: string(harness.EventExited), TurnID: "turn_1", Payload: exitRaw},
		{Seq: 2, Type: "turn_checkpoint", TurnID: "turn_1", Payload: cpRaw},
	}

	msgs := ReplayStoredEvents(events)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 assistant message, got %d", len(msgs))
	}
	m := msgs[0]
	foundTool := false
	for _, seg := range m.Segments {
		if seg.Kind == SegmentTools {
			for _, st := range seg.Tools {
				if st.Key == "call_post_cp" && st.Done && st.IsError {
					foundTool = true
				}
			}
		}
	}
	if !foundTool {
		t.Fatalf("expected post-checkpoint tool preserved and marked interrupted inside Segments, got %+v", m.Segments)
	}
	if m.ExitBanner != FormatAgentExitBanner(137, "killed") {
		t.Fatalf("expected consistent formatted exit banner, got %q", m.ExitBanner)
	}
}
