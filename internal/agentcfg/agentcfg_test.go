package agentcfg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"embermesh/internal/config"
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

func TestMergeCodexTOMLMultilineArrayBeforeFirstTable(t *testing.T) {
	existing := `model = "gpt-5"
# User comment preserved
allowed_pairs = [
  ["a", "b"],
  ["c", "d"]
]
model_provider = "openai"

[projects."/work/repo"]
trust_level = "trusted"
`
	merged := mergeCodexTOML(existing, "http://127.0.0.1:17890/v1", "tok-1")

	// model_provider must appear exactly once, after allowed_pairs (not injected inside the array!).
	if count := strings.Count(merged, `model_provider = "embermesh"`); count != 1 {
		t.Fatalf("expected exactly 1 top-level model_provider, got %d:\n%s", count, merged)
	}
	if strings.Contains(merged, `model_provider = "openai"`) {
		t.Fatalf("old model_provider was not replaced:\n%s", merged)
	}
	wantBlock := "allowed_pairs = [\n  [\"a\", \"b\"],\n  [\"c\", \"d\"]\n]\nmodel_provider = \"embermesh\""
	if !strings.Contains(merged, wantBlock) {
		t.Fatalf("multi-line array was corrupted or model_provider misplaced:\n%s", merged)
	}
	if !strings.Contains(merged, `[projects."/work/repo"]`) {
		t.Fatalf("lost projects table:\n%s", merged)
	}
}

func TestMergeCodexTOMLMultilineStringsProtected(t *testing.T) {
	existing := `model = "gpt-5"
prompt_doc = """
Example snippet:
model_provider = "not-real"
[model_providers.embermesh]
base_url = "http://inside-basic-string"
quotes = "ok"
"""
literal_doc = '''
\"""
[mcp_servers.embermesh]
model_provider = "still-literal"
'''

[model_providers.embermesh]
stale_note = """
[projects."/fake-inside-skipped"]
"""
base_url = "http://stale"

[projects."/real"]
trust_level = "trusted"
`
	merged := mergeCodexTOML(existing, "http://127.0.0.1:17890/v1", "tok-2")

	// Multi-line strings at top-level must be completely intact.
	for _, want := range []string{
		`model_provider = "not-real"`,
		`base_url = "http://inside-basic-string"`,
		`model_provider = "still-literal"`,
		`[projects."/real"]`,
		`base_url = "http://127.0.0.1:17890/v1"`,
	} {
		if !strings.Contains(merged, want) {
			t.Fatalf("expected %q to be preserved:\n%s", want, merged)
		}
	}

	// Stale section (including fake table header inside its multi-line string) must be stripped.
	for _, forbidden := range []string{
		`http://stale`,
		`stale_note`,
		`/fake-inside-skipped`,
	} {
		if strings.Contains(merged, forbidden) {
			t.Fatalf("expected stale content %q to be stripped:\n%s", forbidden, merged)
		}
	}

	// Real top-level model_provider must be inserted after literal_doc and before [projects."/real"].
	idxLiteralEnd := strings.Index(merged, "'''")
	idxTopProvider := strings.LastIndex(merged, `model_provider = "embermesh"`)
	idxRealTable := strings.Index(merged, `[projects."/real"]`)
	if idxLiteralEnd < 0 || idxTopProvider < 0 || idxRealTable < 0 || !(idxLiteralEnd < idxTopProvider && idxTopProvider < idxRealTable) {
		t.Fatalf("top-level model_provider placed incorrectly (literal=%d, provider=%d, realTable=%d):\n%s",
			idxLiteralEnd, idxTopProvider, idxRealTable, merged)
	}
}

func TestMergeCodexTOMLStripsSubTablesAndQuotedSpacedHeaders(t *testing.T) {
	existing := `model = "gpt-5"

[ model_providers . "embermesh" ] # spaced & quoted
name = "Old"

[model_providers.embermesh.http_headers]
X-Old-Header = "old"

[ model_providers . 'embermesh' . nested ]
foo = "bar"

[mcp_servers."embermesh"]
url = "http://old/mcp"

[mcp_servers.embermesh.env]
OLD_ENV = "1"

# Keep user's other providers and similarly named tables
[model_providers.embermesh_custom]
name = "Custom"

[model_providers.openai]
name = "OpenAI"

[mcp_servers.demo]
command = "demo"
`
	merged := mergeCodexTOML(existing, "http://127.0.0.1:17890/v1", "tok-3")

	for _, forbidden := range []string{
		`name = "Old"`,
		`[model_providers.embermesh.http_headers]`,
		`X-Old-Header`,
		`foo = "bar"`,
		`http://old/mcp`,
		`[mcp_servers.embermesh.env]`,
		`OLD_ENV`,
	} {
		if strings.Contains(merged, forbidden) {
			t.Fatalf("expected managed sub-table/quoted content %q to be stripped:\n%s", forbidden, merged)
		}
	}

	for _, want := range []string{
		`# Keep user's other providers and similarly named tables`,
		`[model_providers.embermesh_custom]`,
		`name = "Custom"`,
		`[model_providers.openai]`,
		`name = "OpenAI"`,
		`[mcp_servers.demo]`,
		`command = "demo"`,
		`[model_providers.embermesh]`,
		`experimental_bearer_token = "tok-3"`,
	} {
		if !strings.Contains(merged, want) {
			t.Fatalf("expected preserved content %q:\n%s", want, merged)
		}
	}
}

func TestApplySecondRunPreservesOriginalBackup(t *testing.T) {
	home := t.TempDir()

	// Codex: first Apply creates backup from original user config; second Apply must keep original backup intact.
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	origCodex := "model = \"gpt-5\"\nmodel_provider = \"openai\"\n"
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(origCodex), 0o600); err != nil {
		t.Fatal(err)
	}

	res1, err := Apply("codex", home, 17890, "key-v1")
	if err != nil {
		t.Fatalf("first codex Apply failed: %v", err)
	}
	res2, err := Apply("codex", home, 17891, "key-v2")
	if err != nil {
		t.Fatalf("second codex Apply failed: %v", err)
	}
	if res2.BackupPath != res1.BackupPath || res2.BackupPath == "" {
		t.Fatalf("expected consistent non-empty codex BackupPath, got res1=%q res2=%q", res1.BackupPath, res2.BackupPath)
	}
	codexBak, err := os.ReadFile(res2.BackupPath)
	if err != nil {
		t.Fatalf("ReadFile codex backup failed: %v", err)
	}
	if string(codexBak) != origCodex {
		t.Fatalf("codex backup was overwritten: got %q want %q", string(codexBak), origCodex)
	}
	codexNow, err := os.ReadFile(res2.TargetPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(codexNow), `http://127.0.0.1:17891/v1`) || !strings.Contains(string(codexNow), `"key-v2"`) {
		t.Fatalf("second codex Apply did not update target config:\n%s", string(codexNow))
	}

	// Claude: same backup-preservation guarantee.
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	origClaude := `{"theme":"original-dark","env":{"KEEP":"yes"}}`
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(origClaude), 0o600); err != nil {
		t.Fatal(err)
	}

	cRes1, err := Apply("claude", home, 17890, "claude-v1")
	if err != nil {
		t.Fatalf("first claude Apply failed: %v", err)
	}
	cRes2, err := Apply("claude", home, 17892, "claude-v2")
	if err != nil {
		t.Fatalf("second claude Apply failed: %v", err)
	}
	if cRes2.BackupPath != cRes1.BackupPath || cRes2.BackupPath == "" {
		t.Fatalf("expected consistent non-empty claude BackupPath, got res1=%q res2=%q", cRes1.BackupPath, cRes2.BackupPath)
	}
	claudeBak, err := os.ReadFile(cRes2.BackupPath)
	if err != nil {
		t.Fatalf("ReadFile claude backup failed: %v", err)
	}
	if string(claudeBak) != origClaude {
		t.Fatalf("claude backup was overwritten: got %q want %q", string(claudeBak), origClaude)
	}

	// Verify no leftover temp files in either directory.
	for _, dir := range []string{codexDir, claudeDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".tmp") {
				t.Fatalf("leftover temp file in %s: %s", dir, entry.Name())
			}
		}
	}
}

func TestApplyClaudeConfigRejectsNonObjectEnv(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"string_env", `{"theme":"dark","env":"not-an-object"}`},
		{"array_env", `{"theme":"dark","env":["A=1"]}`},
		{"number_env", `{"theme":"dark","env":42}`},
		{"null_env", `{"theme":"dark","env":null}`},
		{"null_root", `null`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			claudeDir := filepath.Join(home, ".claude")
			if err := os.MkdirAll(claudeDir, 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(claudeDir, "settings.json")
			if err := os.WriteFile(target, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err := Apply("claude", home, 17890, "tok"); err == nil {
				t.Fatalf("expected error for %s (%s), got nil", tc.name, tc.raw)
			}

			// File must remain untouched and no backup written on validation error.
			after, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != tc.raw {
				t.Fatalf("target file modified despite error: got %q want %q", string(after), tc.raw)
			}
		})
	}
}

func TestApplyReturnsReadErrorOnUnreadableTarget(t *testing.T) {
	// Making the target path a directory causes os.ReadFile to fail with a non-ErrNotExist error on all OSes.
	home := t.TempDir()
	codexTargetDir := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(codexTargetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("codex", home, 0, "tok"); err == nil {
		t.Fatal("expected Apply codex to fail when config.toml is unreadable (directory)")
	}

	claudeTargetDir := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(claudeTargetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("claude", home, 0, "tok"); err == nil {
		t.Fatal("expected Apply claude to fail when settings.json is unreadable (directory)")
	}
}

func TestDefaultPortFallbackUsesConfigConstant(t *testing.T) {
	wantPort := fmt.Sprintf("127.0.0.1:%d", config.DefaultLocalGatewayPort)
	snippets := GetSnippets(0, "")
	for _, s := range snippets {
		if !strings.Contains(s.Snippet, wantPort) {
			t.Fatalf("snippet %q did not fall back to default port %s:\n%s", s.ID, wantPort, s.Snippet)
		}
	}
}

func TestMergeCodexTOMLStripsTopLevelDottedManagedKeys(t *testing.T) {
	existing := `model = "gpt-5"
model_providers.embermesh.base_url = "http://old-dotted"
model_providers."embermesh".http_headers.X-Old = "1"
model_providers.embermesh.note = """
stale multiline note
"""
mcp_servers.embermesh.url = "http://old-dotted/mcp"
mcp_servers . 'embermesh' . args = [
  "--stale-arg"
]
model_providers.openai.base_url = "https://api.openai.com/v1"
model_providers.embermesh_custom.base_url = "http://custom"
mcp_servers.demo.command = "demo"

[model_providers]
embermesh.base_url = "http://old-under-parent"
openai.name = "OpenAI"

[mcp_servers]
embermesh = { url = "http://old-inline-mcp" }
demo.url = "http://demo-mcp"
`
	merged := mergeCodexTOML(existing, "http://127.0.0.1:17890/v1", "tok-dotted")

	for _, forbidden := range []string{
		`http://old-dotted`,
		`X-Old`,
		`stale multiline note`,
		`http://old-dotted/mcp`,
		`--stale-arg`,
		`http://old-under-parent`,
		`http://old-inline-mcp`,
	} {
		if strings.Contains(merged, forbidden) {
			t.Fatalf("expected managed dotted key content %q to be stripped:\n%s", forbidden, merged)
		}
	}

	for _, want := range []string{
		`model = "gpt-5"`,
		`model_provider = "embermesh"`,
		`model_providers.openai.base_url = "https://api.openai.com/v1"`,
		`model_providers.embermesh_custom.base_url = "http://custom"`,
		`mcp_servers.demo.command = "demo"`,
		`openai.name = "OpenAI"`,
		`demo.url = "http://demo-mcp"`,
		`[model_providers.embermesh]`,
		`base_url = "http://127.0.0.1:17890/v1"`,
		`experimental_bearer_token = "tok-dotted"`,
	} {
		if !strings.Contains(merged, want) {
			t.Fatalf("expected preserved content %q:\n%s", want, merged)
		}
	}
}
