package provider

import (
	"slices"
	"testing"
)

func TestNormalizeAndToCPAConsistency(t *testing.T) {
	cases := []struct {
		raw      string
		wantKey  string
		wantCPA  string
		wantName string
		wantCmp  string
	}{
		{"codex", Codex, "codex", "Codex", "Codex"},
		{"OpenAI", Codex, "codex", "Codex", "Codex"},
		{"claude", Claude, "claude", "Claude", "Claude"},
		{"anthropic", Claude, "claude", "Claude", "Claude"},
		{"gemini", Gemini, "antigravity", "Antigravity", "AGY"},
		{"gemini-cli", Gemini, "antigravity", "Antigravity", "AGY"},
		{"antigravity", Gemini, "antigravity", "Antigravity", "AGY"},
		{"copilot", Copilot, "copilot", "Copilot", "Copilot"},
		{"github-copilot", Copilot, "copilot", "Copilot", "Copilot"},
		{"custom-llm", "custom-llm", "custom-llm", "custom-llm", "custom-llm"},
		{"", "", "", "", ""},
	}
	for _, tc := range cases {
		if got := Normalize(tc.raw); got != tc.wantKey {
			t.Errorf("Normalize(%q) = %q, want %q", tc.raw, got, tc.wantKey)
		}
		if got := ToCPA(tc.raw); got != tc.wantCPA {
			t.Errorf("ToCPA(%q) = %q, want %q", tc.raw, got, tc.wantCPA)
		}
		if got := DisplayName(tc.raw); got != tc.wantName {
			t.Errorf("DisplayName(%q) = %q, want %q", tc.raw, got, tc.wantName)
		}
		if got := CompactLabel(tc.raw); got != tc.wantCmp {
			t.Errorf("CompactLabel(%q) = %q, want %q", tc.raw, got, tc.wantCmp)
		}
	}
}

func TestDisplayOrderAndDefaultModels(t *testing.T) {
	order := DisplayOrder()
	if !slices.Equal(order, []string{Claude, Codex, Gemini, Copilot}) {
		t.Fatalf("unexpected display order: %v", order)
	}
	if models := DefaultModels("antigravity"); len(models) == 0 || models[0] != "gemini-4-neon-high" {
		t.Fatalf("unexpected antigravity default models: %v", models)
	}
	if rank := BackendOrderRank("openai"); rank != 0 {
		t.Fatalf("expected openai/codex rank 0, got %d", rank)
	}
	if rank := BackendOrderRank("unknown"); rank != 99 {
		t.Fatalf("expected unknown rank 99, got %d", rank)
	}
}
