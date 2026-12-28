package harness

import (
	"strings"
	"testing"
)

func TestSummarizeToolCallAntigravityWriteAndShell(t *testing.T) {
	writeSum := SummarizeToolCall("File password_gen.py", "edit", "", map[string]any{
		"Path":    `C:\Users\hyc\AppData\Roaming\EmberMesh\studio\scratch\password_gen.py`,
		"Content": "\"\"\"Simple password generator.\"\"\"\nimport argparse\n",
	})
	if writeSum.Kind != "write" {
		t.Fatalf("write kind = %q, want write", writeSum.Kind)
	}
	if writeSum.InputSummary != "scratch/password_gen.py" {
		t.Fatalf("write InputSummary = %q, want scratch/password_gen.py", writeSum.InputSummary)
	}
	if strings.Contains(writeSum.InputSummary, `{"Content"`) {
		t.Fatalf("InputSummary must not leak raw JSON: %q", writeSum.InputSummary)
	}
	if !strings.Contains(writeSum.RawInput, "import argparse") {
		t.Fatalf("RawInput should contain unescaped file content, got %q", writeSum.RawInput)
	}

	shellSum := SummarizeToolCall("python password_gen.py", "execute", "", map[string]any{
		"CommandLine":       "python password_gen.py -n 3 -l 12",
		"WaitMsBeforeAsync": 5000,
		"toolSummary":       "Run password generator",
	})
	if shellSum.Kind != "shell" {
		t.Fatalf("shell kind = %q, want shell", shellSum.Kind)
	}
	if shellSum.InputSummary != "python password_gen.py -n 3 -l 12" {
		t.Fatalf("shell InputSummary = %q, want clean command line", shellSum.InputSummary)
	}
	if !strings.HasPrefix(shellSum.RawInput, "$ python password_gen.py -n 3 -l 12") {
		t.Fatalf("shell RawInput = %q", shellSum.RawInput)
	}
}

func TestFormatToolOutputUnwrapsJSON(t *testing.T) {
	got := FormatToolOutput(`{"stdout":"hello\n","stderr":"warn"}`)
	if got != "hello\nwarn" {
		t.Fatalf("FormatToolOutput = %q, want %q", got, "hello\\nwarn")
	}
	plain := FormatToolOutput("exit status 1")
	if plain != "exit status 1" {
		t.Fatalf("FormatToolOutput plain = %q", plain)
	}
}

func TestBuildACPPermissionOutcomeMatchesRealOptionIDs(t *testing.T) {
	// Real Google Antigravity (`agy acp`) sends optionId "allow" / "deny" with kind "allow_once" / "reject_once".
	agyOpts := parseACPPermissionOptions([]any{
		map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
		map[string]any{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
	})
	allowOnce := buildACPPermissionOutcome(agyOpts, true, false)
	if allowOnce["outcome"] != "selected" || allowOnce["optionId"] != "allow" {
		t.Fatalf("agy allow_once = %+v, want selected/allow", allowOnce)
	}
	allowAlways := buildACPPermissionOutcome(agyOpts, true, true)
	if allowAlways["outcome"] != "selected" || allowAlways["optionId"] != "allow" {
		t.Fatalf("agy allow_always fallback = %+v, want selected/allow", allowAlways)
	}
	deny := buildACPPermissionOutcome(agyOpts, false, false)
	if deny["outcome"] != "selected" || deny["optionId"] != "deny" {
		t.Fatalf("agy deny = %+v, want selected/deny", deny)
	}

	// Empty options on deny must emit outcome=cancelled with NO invalid optionId field.
	cancelled := buildACPPermissionOutcome(nil, false, false)
	if cancelled["outcome"] != "cancelled" || cancelled["optionId"] != nil {
		t.Fatalf("empty deny = %+v, want cancelled without optionId", cancelled)
	}
}
