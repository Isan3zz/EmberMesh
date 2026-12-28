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
