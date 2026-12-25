package agentcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyCodexConfigPreservesSectionsAndAddsMCP(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	orig := `model = "gpt-5-codex"
model_provider = "openai"

[projects."/work/repo"]
trust_level = "trusted"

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
		`[mcp_servers.embermesh]`,
		`url = "http://127.0.0.1:17890/mcp"`,
		`[projects."/work/repo"]`,
		`[mcp_servers.demo]`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("codex config missing %q:\n%s", want, got)
		}
	}
}

func TestApplyCodexMCPOnlyPreservesModelProvider(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	orig := `model = "gpt-5-codex"
model_provider = "openai"
`
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Apply("codex_mcp", home, 17890, "")
	if err != nil {
		t.Fatalf("Apply codex_mcp failed: %v", err)
	}
	gotBytes, err := os.ReadFile(res.TargetPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if !strings.Contains(got, `model_provider = "openai"`) || !strings.Contains(got, `[mcp_servers.embermesh]`) || strings.Contains(got, `[model_providers.embermesh]`) {
		t.Fatalf("codex_mcp altered model_provider unexpectedly:\n%s", got)
	}
}

func TestApplyAGYPluginBundle(t *testing.T) {
	home := t.TempDir()
	res, err := Apply("agy", home, 17890, "")
	if err != nil {
		t.Fatalf("Apply agy failed: %v", err)
	}
	if !res.Applied {
		t.Fatalf("expected agy applied")
	}

	for _, rel := range []string{
		"plugin.json",
		"mcp_config.json",
		"mcp-bridge.mjs",
		"panel.html",
		"bridge_config.json",
		filepath.Join("assets", "logo.svg"),
		filepath.Join("skills", "embermesh", "SKILL.md"),
	} {
		p := filepath.Join(res.TargetPath, rel)
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			t.Fatalf("missing or empty AGY plugin file %s: err=%v", p, err)
		}
	}

	rawManifest, _ := os.ReadFile(filepath.Join(res.TargetPath, "plugin.json"))
	var m map[string]any
	if err := json.Unmarshal(rawManifest, &m); err != nil || m["name"] != "embermesh" || m["displayName"] == "" {
		t.Fatalf("invalid plugin.json: %s", string(rawManifest))
	}

	rawMCP, _ := os.ReadFile(filepath.Join(res.TargetPath, "mcp_config.json"))
	if !strings.Contains(string(rawMCP), `"command": "node"`) || !strings.Contains(string(rawMCP), `${PLUGIN_ROOT}/mcp-bridge.mjs`) {
		t.Fatalf("invalid mcp_config.json: %s", string(rawMCP))
	}

	rawBridgeCfg, _ := os.ReadFile(filepath.Join(res.TargetPath, "bridge_config.json"))
	if !strings.Contains(string(rawBridgeCfg), `"http://127.0.0.1:17890/mcp"`) {
		t.Fatalf("invalid bridge_config.json: %s", string(rawBridgeCfg))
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
