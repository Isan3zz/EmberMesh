package ui

import (
	"reflect"
	"testing"
)

func TestGroupModelsByEffort_AntigravitySuffixCollapse(t *testing.T) {
	raw := []string{
		"gemini-4-neon-xhigh",
		"gemini-4-neon-high",
		"gemini-4-neon-medium",
		"gemini-4-neon-low",
		"gemini-4-carbon-high",
		"gemini-4-carbon-low",
		"gemini-3.5-flash-lite",
	}
	fams := GroupModelsByEffort(raw, "gemini")
	if len(fams) != 3 {
		t.Fatalf("expected 3 grouped families, got %d: %+v", len(fams), fams)
	}
	if fams[0].BaseID != "gemini-4-neon" || !fams[0].UsesSuffixID {
		t.Fatalf("unexpected family 0: %+v", fams[0])
	}
	if want := []string{"low", "medium", "high", "xhigh"}; !reflect.DeepEqual(fams[0].Efforts, want) {
		t.Fatalf("neon efforts = %v, want %v", fams[0].Efforts, want)
	}
	if fams[0].DefaultEffort != "high" || fams[0].DefaultModel != "gemini-4-neon-high" {
		t.Fatalf("neon default = (%q, %q), want (high, gemini-4-neon-high)", fams[0].DefaultEffort, fams[0].DefaultModel)
	}
	if eff, id := fams[0].ResolveEffort("xhigh"); eff != "xhigh" || id != "gemini-4-neon-xhigh" {
		t.Fatalf("ResolveEffort(xhigh) = (%q, %q)", eff, id)
	}
	// Switching from xhigh neon to carbon (only low/high) falls back cleanly to high.
	if eff, id := fams[1].ResolveEffort("xhigh"); eff != "high" || id != "gemini-4-carbon-high" {
		t.Fatalf("carbon fallback ResolveEffort(xhigh) = (%q, %q)", eff, id)
	}
	// Non-thinking model has no effort options.
	if len(fams[2].Efforts) != 0 || fams[2].DefaultModel != "gemini-3.5-flash-lite" {
		t.Fatalf("flash-lite should have no efforts: %+v", fams[2])
	}
}

func TestGroupModelsByEffort_CodexAndClaude(t *testing.T) {
	codex := GroupModelsByEffort([]string{"gpt-5.4", "gpt-5.3-codex"}, "codex")
	if len(codex) != 2 || codex[0].UsesSuffixID || !reflect.DeepEqual(codex[0].Efforts, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("unexpected codex families: %+v", codex)
	}
	if eff, id := codex[0].ResolveEffort("medium"); eff != "medium" || id != "gpt-5.4" {
		t.Fatalf("codex ResolveEffort(medium) = (%q, %q)", eff, id)
	}

	claude := GroupModelsByEffort([]string{"claude-opus-4-6", "claude-haiku-4-5-20251001"}, "claude")
	if len(claude) != 2 || !reflect.DeepEqual(claude[0].Efforts, []string{"low", "medium", "high", "max"}) {
		t.Fatalf("unexpected claude opus family: %+v", claude[0])
	}
	if len(claude[1].Efforts) != 0 {
		t.Fatalf("claude haiku should not expose thinking efforts: %+v", claude[1])
	}
}
