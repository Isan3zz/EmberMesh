package agentcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyCodexConfigPreservesSectionsAndCleansLegacyMCP(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	orig := `model = "gpt-5-codex"
model_provider = "openai"

[projects."/work/repo"]
trust_level = "trusted"

[mcp_servers.embermesh]
url = "http://127.0.0.1:17890/mcp"

[mcp_servers.demo]
command = "demo-mcp"
`
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Apply("codex", home, 17890, "local-key-1")
	if err != nil {
		t.Fatalf("Apply codex failed: %v", err)
	}
	if !res.Applied || res.BackupPath == "" {
		t.Fatalf("expected applied with backup, got %+v", res)
	}

	gotBytes, err := os.ReadFile(res.TargetPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	for _, want := range []string{
		`model_provider = "embermesh"`,
		`[model_providers.embermesh]`,
		`base_url = "http://127.0.0.1:17890/v1"`,
		`supports_websockets = false`,
		`[projects."/work/repo"]`,
		`[mcp_servers.demo]`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("codex config missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `[mcp_servers.embermesh]`) {
		t.Fatalf("expected stale [mcp_servers.embermesh] section to be stripped:\n%s", got)
	}
}

func TestApplyUnsupportedRemovedAgentTypes(t *testing.T) {
	home := t.TempDir()
	for _, removed := range []string{"agy", "codex_mcp"} {
		if _, err := Apply(removed, home, 17890, ""); err == nil {
			t.Fatalf("expected %q to return unsupported error", removed)
		}
	}
}

func TestApplyClaudeConfigMergesSettings(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	orig := `{"theme":"dark","env":{"CUSTOM_FLAG":"1"}}`
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Apply("claude", home, 17890, "")
	if err != nil {
		t.Fatalf("Apply claude failed: %v", err)
	}
	if !res.Applied {
		t.Fatalf("expected claude config applied")
	}

	raw, err := os.ReadFile(res.TargetPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["theme"] != "dark" {
		t.Fatalf("lost existing top-level key: %+v", doc)
	}
	envMap, _ := doc["env"].(map[string]any)
	if envMap["CUSTOM_FLAG"] != "1" || envMap["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:17890" {
		t.Fatalf("unexpected merged env: %+v", envMap)
	}
}

func TestSnippetsAndMergeEscapeSpecialTokenAndInlineComments(t *testing.T) {
	specialTok := "key\"with\\slash$var`cmd"
	snippets := GetSnippets(17890, specialTok)
	var codexSnippet, claudeSnippet, geminiSnippet, openaiSnippet string
	for _, s := range snippets {
		switch s.ID {
		case "codex":
			codexSnippet = s.Snippet
		case "claude":
			claudeSnippet = s.Snippet
		case "gemini":
			geminiSnippet = s.Snippet
		case "openai":
			openaiSnippet = s.Snippet
		}
	}
	if !strings.Contains(codexSnippet, `experimental_bearer_token = "key\"with\\slash$var`+"`"+`cmd"`) {
		t.Fatalf("codex snippet did not escape special token:\n%s", codexSnippet)
	}
	wantBash := `key\"with\\slash\$var\` + "`" + `cmd`
	wantPS := "key`\"with\\slash`$var``cmd"
	for name, snip := range map[string]string{"gemini": geminiSnippet, "openai": openaiSnippet} {
		if !strings.Contains(snip, `="`+wantBash+`"`) {
			t.Fatalf("%s snippet missing escaped Bash token %q:\n%s", name, wantBash, snip)
		}
		if !strings.Contains(snip, `="`+wantPS+`"`) {
			t.Fatalf("%s snippet missing escaped PowerShell token %q:\n%s", name, wantPS, snip)
		}
	}
	var claudeDoc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(claudeSnippet), &claudeDoc); err != nil {
		t.Fatalf("claude snippet is invalid JSON: %v\n%s", err, claudeSnippet)
	}
	if claudeDoc.Env["ANTHROPIC_AUTH_TOKEN"] != specialTok {
		t.Fatalf("claude snippet token mismatch: got %q want %q", claudeDoc.Env["ANTHROPIC_AUTH_TOKEN"], specialTok)
	}

	existing := `model = "gpt-5"

[model_providers.embermesh] # stale header comment
base_url = "http://old"

[mcp_servers.embermesh] # legacy mcp comment
url = "http://old/mcp"

[projects."/work/repo#1"] # keep quoted hash
trust_level = "trusted"
`
	merged := mergeCodexTOML(existing, "http://127.0.0.1:17890/v1", specialTok)
	if strings.Contains(merged, "http://old") || strings.Contains(merged, "[mcp_servers.embermesh]") {
		t.Fatalf("failed to strip commented embermesh sections:\n%s", merged)
	}
	if !strings.Contains(merged, `[projects."/work/repo#1"] # keep quoted hash`) {
		t.Fatalf("failed to preserve table with quoted hash and inline comment:\n%s", merged)
	}
	if !strings.Contains(merged, `experimental_bearer_token = "key\"with\\slash$var`+"`"+`cmd"`) {
		t.Fatalf("merged TOML did not escape special token:\n%s", merged)
	}
}
