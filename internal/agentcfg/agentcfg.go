package agentcfg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"embermesh/internal/mcpserver"
)

type AgentSnippet struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	TargetPath   string `json:"target_path"`
	Snippet      string `json:"snippet"`
	CanAutoWrite bool   `json:"can_auto_write"`
}

type ApplyResult struct {
	AgentType  string `json:"agent_type"`
	TargetPath string `json:"target_path"`
	BackupPath string `json:"backup_path,omitempty"`
	Applied    bool   `json:"applied"`
	Message    string `json:"message"`
}

func defaultToken(localAPIKey string) string {
	if trimmed := strings.TrimSpace(localAPIKey); trimmed != "" {
		return trimmed
	}
	return "embermesh-local"
}

func GetSnippets(gatewayPort int, localAPIKey string) []AgentSnippet {
	if gatewayPort <= 0 {
		gatewayPort = 17890
	}
	baseRoot := fmt.Sprintf("http://127.0.0.1:%d", gatewayPort)
	baseV1 := baseRoot + "/v1"
	mcpURL := baseRoot + "/mcp"
	tok := defaultToken(localAPIKey)

	codexTOML := fmt.Sprintf(`model_provider = "embermesh"

[model_providers.embermesh]
name = "EmberMesh"
base_url = "%s"
wire_api = "responses"
supports_websockets = false
experimental_bearer_token = "%s"

[mcp_servers.embermesh]
url = "%s"`, baseV1, tok, mcpURL)

	codexMCPOnly := fmt.Sprintf(`[mcp_servers.embermesh]
url = "%s"`, mcpURL)

	agyMCP := `{
  "mcpServers": {
    "mesh": {
      "command": "node",
      "args": [
        "${PLUGIN_ROOT}/mcp-bridge.mjs"
      ]
    }
  }
}`

	claudeJSON := fmt.Sprintf(`{
  "env": {
    "ANTHROPIC_BASE_URL": "%s",
    "ANTHROPIC_AUTH_TOKEN": "%s"
  }
}`, baseRoot, tok)

	geminiEnv := fmt.Sprintf("# Bash / Zsh\nexport GOOGLE_GEMINI_BASE_URL=\"%s\"\nexport GEMINI_API_KEY=\"%s\"\n\n# PowerShell\n$env:GOOGLE_GEMINI_BASE_URL=\"%s\"\n$env:GEMINI_API_KEY=\"%s\"",
		baseRoot, tok, baseRoot, tok)

	openaiEnv := fmt.Sprintf("# Bash / Zsh\nexport OPENAI_BASE_URL=\"%s\"\nexport OPENAI_API_KEY=\"%s\"\n\n# PowerShell\n$env:OPENAI_BASE_URL=\"%s\"\n$env:OPENAI_API_KEY=\"%s\"",
		baseV1, tok, baseV1, tok)

	return []AgentSnippet{
		{
			ID:           "codex",
			Name:         "Codex 桌面端 / CLI（全套路由 + MCP 插件）",
			Description:  "写入 ~/.codex/config.toml：流量切至 EmberMesh（禁 WS）并同时注入内置 MCP 看板插件",
			TargetPath:   "~/.codex/config.toml",
			Snippet:      codexTOML,
			CanAutoWrite: true,
		},
		{
			ID:           "codex_mcp",
			Name:         "Codex 桌面端（仅注入 MCP 看板插件）",
			Description:  "仅向 ~/.codex/config.toml 追加 [mcp_servers.embermesh]，不改动当前默认 model_provider",
			TargetPath:   "~/.codex/config.toml",
			Snippet:      codexMCPOnly,
			CanAutoWrite: true,
		},
		{
			ID:           "agy",
			Name:         "AGY 桌面端（右侧边栏实时看板插件）",
			Description:  "安装原生 Antigravity 插件到 ~/.gemini/config/plugins/embermesh/，可在右侧边栏 + 菜单打开实时监控面板",
			TargetPath:   "~/.gemini/config/plugins/embermesh/",
			Snippet:      agyMCP,
			CanAutoWrite: true,
		},
		{
			ID:           "claude",
			Name:         "Claude Code",
			Description:  "合并写入 ~/.claude/settings.json 的 ANTHROPIC_BASE_URL 环境变量",
			TargetPath:   "~/.claude/settings.json",
			Snippet:      claudeJSON,
			CanAutoWrite: true,
		},
		{
			ID:           "gemini",
			Name:         "Gemini CLI",
			Description:  "复制环境变量后即可通过 EmberMesh 透明代理 /v1beta/* 请求",
			TargetPath:   "环境变量",
			Snippet:      geminiEnv,
			CanAutoWrite: false,
		},
		{
			ID:           "openai",
			Name:         "Cursor / Cline / OpenCode",
			Description:  "通用 OpenAI 兼容网关入口，适用于所有支持自定义 Base URL 的客户端",
			TargetPath:   "环境变量 / 客户端设置",
			Snippet:      openaiEnv,
			CanAutoWrite: false,
		},
	}
}

// Apply writes or merges the selected CLI/Desktop agent configuration under homeDir, creating a .bak backup first.
func Apply(agentType, homeDir string, gatewayPort int, localAPIKey string) (*ApplyResult, error) {
	if strings.TrimSpace(homeDir) == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home directory: %w", err)
		}
		homeDir = h
	}
	if gatewayPort <= 0 {
		gatewayPort = 17890
	}

	switch strings.ToLower(strings.TrimSpace(agentType)) {
	case "codex":
		return applyCodexConfig(homeDir, gatewayPort, localAPIKey, false)
	case "codex_mcp":
		return applyCodexConfig(homeDir, gatewayPort, localAPIKey, true)
	case "agy":
		return applyAGYPlugin(homeDir, gatewayPort)
	case "claude":
		return applyClaudeConfig(homeDir, gatewayPort, localAPIKey)
	case "gemini", "openai":
		return &ApplyResult{
			AgentType: strings.ToLower(strings.TrimSpace(agentType)),
			Applied:   false,
			Message:   "请点击复制环境变量配置并在终端或客户端设置中使用",
		}, nil
	default:
		return nil, fmt.Errorf("unsupported agent type: %s", agentType)
	}
}

func applyCodexConfig(homeDir string, gatewayPort int, localAPIKey string, mcpOnly bool) (*ApplyResult, error) {
	targetPath := filepath.Join(homeDir, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
		return nil, fmt.Errorf("create ~/.codex dir: %w", err)
	}

	var existing string
	var backupPath string
	if raw, err := os.ReadFile(targetPath); err == nil {
		existing = string(raw)
		backupPath = targetPath + ".embermesh.bak"
		if err := os.WriteFile(backupPath, raw, 0o600); err != nil {
			return nil, fmt.Errorf("backup codex config: %w", err)
		}
	}

	baseV1 := fmt.Sprintf("http://127.0.0.1:%d/v1", gatewayPort)
	mcpURL := fmt.Sprintf("http://127.0.0.1:%d/mcp", gatewayPort)
	tok := defaultToken(localAPIKey)

	var updated string
	var msg string
	if mcpOnly {
		updated = mergeCodexMCPOnlyTOML(existing, mcpURL)
		msg = "已向 ~/.codex/config.toml 注入 [mcp_servers.embermesh] 插件（未改动原模型路由），重启 Codex 桌面端即可使用"
	} else {
		updated = mergeCodexTOML(existing, baseV1, mcpURL, tok)
		msg = "已写入 Codex 桌面端/CLI 全套配置（supports_websockets = false + MCP 看板插件），重启 Codex 即可生效"
	}

	if err := os.WriteFile(targetPath, []byte(updated), 0o600); err != nil {
		return nil, fmt.Errorf("write codex config: %w", err)
	}

	agentID := "codex"
	if mcpOnly {
		agentID = "codex_mcp"
	}
	return &ApplyResult{
		AgentType:  agentID,
		TargetPath: targetPath,
		BackupPath: backupPath,
		Applied:    true,
		Message:    msg,
	}, nil
}

// mergeCodexTOML updates top-level model_provider, [model_providers.embermesh], and
// [mcp_servers.embermesh] while preserving all other user tables.
func mergeCodexTOML(existing, baseURL, mcpURL, token string) string {
	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	var out []string

	inFirstSection := true
	sawTopModelProvider := false
	skipSection := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if inFirstSection && !sawTopModelProvider {
				out = append(out, `model_provider = "embermesh"`, "")
				sawTopModelProvider = true
			}
			inFirstSection = false
			if strings.EqualFold(trimmed, "[model_providers.embermesh]") || strings.EqualFold(trimmed, "[mcp_servers.embermesh]") {
				skipSection = true
				continue
			}
			skipSection = false
		}

		if skipSection {
			continue
		}

		if inFirstSection && strings.HasPrefix(trimmed, "model_provider") && strings.Contains(trimmed, "=") {
			key := strings.TrimSpace(strings.SplitN(trimmed, "=", 2)[0])
			if key == "model_provider" {
				out = append(out, `model_provider = "embermesh"`)
				sawTopModelProvider = true
				continue
			}
		}

		out = append(out, line)
	}

	if !sawTopModelProvider {
		out = append([]string{`model_provider = "embermesh"`, ""}, out...)
	}

	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}

	section := []string{
		"",
		"[model_providers.embermesh]",
		`name = "EmberMesh"`,
		fmt.Sprintf(`base_url = "%s"`, baseURL),
		`wire_api = "responses"`,
		`supports_websockets = false`,
		fmt.Sprintf(`experimental_bearer_token = "%s"`, token),
		"",
		"[mcp_servers.embermesh]",
		fmt.Sprintf(`url = "%s"`, mcpURL),
		"",
	}
	out = append(out, section...)
	return strings.Join(out, "\n")
}

// mergeCodexMCPOnlyTOML adds or refreshes only [mcp_servers.embermesh] without touching model_provider.
func mergeCodexMCPOnlyTOML(existing, mcpURL string) string {
	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	var out []string
	skipSection := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if strings.EqualFold(trimmed, "[mcp_servers.embermesh]") {
				skipSection = true
				continue
			}
			skipSection = false
		}
		if skipSection {
			continue
		}
		out = append(out, line)
	}

	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if len(out) > 0 {
		out = append(out, "")
	}
	out = append(out,
		"[mcp_servers.embermesh]",
		fmt.Sprintf(`url = "%s"`, mcpURL),
		"",
	)
	return strings.Join(out, "\n")
}

// applyAGYPlugin installs the native Antigravity (AGY) plugin bundle under ~/.gemini/config/plugins/embermesh/.
func applyAGYPlugin(homeDir string, gatewayPort int) (*ApplyResult, error) {
	pluginDir := filepath.Join(homeDir, ".gemini", "config", "plugins", "embermesh")
	if err := os.MkdirAll(filepath.Join(pluginDir, "assets"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(pluginDir, "skills", "embermesh"), 0o755); err != nil {
		return nil, err
	}

	mcpURL := fmt.Sprintf("http://127.0.0.1:%d/mcp", gatewayPort)

	pluginManifest := map[string]any{
		"name":        "embermesh",
		"displayName": "EmberMesh 算力网格",
		"description": "实时查看当前推理消耗本机还是远端机 AI 额度、监控多设备 5h/周余量，并在侧边栏一键切换算力节点或锁死出借。",
		"version":     "0.1.0",
		"logo":        "assets/logo.svg",
		"suggestedPrompts": []string{
			"打开 EmberMesh 看板看看我现在用的是本机额度还是远端机额度",
			"查看所有在线 EmberMesh 算力节点的 5h 与周剩余额度",
			"把 EmberMesh 路由策略切换为临期额度优先（smart_burn）",
		},
	}
	manifestBytes, err := json.MarshalIndent(pluginManifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestBytes = append(manifestBytes, '\n')
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), manifestBytes, 0o644); err != nil {
		return nil, err
	}

	mcpConfig := map[string]any{
		"mcpServers": map[string]any{
			"mesh": map[string]any{
				"command": "node",
				"args":    []string{"${PLUGIN_ROOT}/mcp-bridge.mjs"},
			},
		},
	}
	mcpBytes, err := json.MarshalIndent(mcpConfig, "", "  ")
	if err != nil {
		return nil, err
	}
	mcpBytes = append(mcpBytes, '\n')
	if err := os.WriteFile(filepath.Join(pluginDir, "mcp_config.json"), mcpBytes, 0o644); err != nil {
		return nil, err
	}

	if err := os.WriteFile(filepath.Join(pluginDir, "mcp-bridge.mjs"), []byte(mcpserver.BridgeMJS()), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "panel.html"), []byte(mcpserver.PanelHTML()), 0o644); err != nil {
		return nil, err
	}

	execPath := ""
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		lowerBase := strings.ToLower(filepath.Base(exe))
		if !strings.Contains(lowerBase, ".test") && !strings.HasPrefix(lowerBase, "__debug_bin") {
			execPath = exe
		}
	}
	bridgeCfg := map[string]any{
		"mcpUrl":         mcpURL,
		"executablePath": execPath,
		"autoStart":      true,
	}
	bridgeCfgBytes, err := json.MarshalIndent(bridgeCfg, "", "  ")
	if err != nil {
		return nil, err
	}
	bridgeCfgBytes = append(bridgeCfgBytes, '\n')
	if err := os.WriteFile(filepath.Join(pluginDir, "bridge_config.json"), bridgeCfgBytes, 0o644); err != nil {
		return nil, err
	}

	logoSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 128 128" width="128" height="128">
  <defs>
    <linearGradient id="emBg" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="#2c2f35"/>
      <stop offset="100%" stop-color="#191c20"/>
    </linearGradient>
    <linearGradient id="emSilver" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="#e7eaee"/>
      <stop offset="100%" stop-color="#cfd4dc"/>
    </linearGradient>
    <linearGradient id="emFlame" x1="0.2" y1="0" x2="0.5" y2="1">
      <stop offset="0%" stop-color="#ffb11b"/>
      <stop offset="52%" stop-color="#ff7a18"/>
      <stop offset="100%" stop-color="#f44316"/>
    </linearGradient>
  </defs>
  <rect x="8" y="8" width="112" height="112" rx="26" fill="url(#emBg)" stroke="rgba(255,255,255,0.08)" stroke-width="1"/>
  <path d="M46.67 52.09 C49.27 49.21 52.04 46.48 54.47 43.45 C55.47 42.21 56.41 40.90 57.26 39.54 C57.82 38.67 58.33 37.76 58.77 36.83 C59.29 35.71 59.75 34.57 60.11 33.39 C60.40 32.44 60.66 31.47 60.77 30.47 C61.05 27.96 60.78 25.41 60.79 22.87 C62.38 24.49 64.19 25.92 65.58 27.72 C66.61 29.07 67.45 30.57 68.16 32.12 C68.61 33.10 68.95 34.14 69.22 35.19 C69.45 36.12 69.64 37.07 69.69 38.03 C69.76 39.67 69.61 41.34 69.31 42.96 C69.10 44.04 68.76 45.10 68.34 46.13 C67.75 47.60 67.00 49.02 66.17 50.38 C65.45 51.56 64.61 52.66 63.74 53.74 C62.24 55.59 60.55 57.27 58.95 59.04 L62.16 62.99 L55.83 69.05 L52.52 65.65 C51.09 67.49 49.44 69.18 48.21 71.16 C47.63 72.10 47.17 73.11 46.78 74.13 C46.37 75.20 46.03 76.30 45.84 77.42 C45.66 78.44 45.60 79.49 45.64 80.52 C45.68 81.44 45.81 82.36 46.04 83.24 C46.44 84.78 46.97 86.31 47.72 87.72 C48.30 88.80 49.06 89.78 49.89 90.69 C50.72 91.61 51.65 92.44 52.65 93.16 C54.18 94.26 55.93 95.02 57.57 95.95 C58.65 95.13 59.79 94.38 60.81 93.49 C61.74 92.68 62.61 91.80 63.42 90.87 C64.09 90.12 64.72 89.33 65.25 88.48 C65.68 87.78 66.07 87.04 66.35 86.27 C66.60 85.57 66.78 84.84 66.84 84.10 C66.91 83.32 66.88 82.52 66.72 81.75 C66.48 80.59 65.89 79.53 65.47 78.41 L71.80 72.63 C72.32 73.30 72.92 73.92 73.36 74.65 C74.03 75.75 74.58 76.93 75.01 78.15 C75.36 79.16 75.60 80.21 75.74 81.27 C75.88 82.30 75.95 83.35 75.84 84.38 C75.67 86.05 75.24 87.69 74.68 89.28 C74.38 90.12 73.96 90.92 73.51 91.69 C72.90 92.74 72.22 93.74 71.45 94.68 C69.85 96.64 68.04 98.43 66.18 100.15 C64.29 101.88 62.20 103.39 60.22 105.02 C58.91 104.80 57.59 104.68 56.31 104.38 C54.98 104.06 53.67 103.66 52.40 103.14 C50.74 102.45 49.13 101.63 47.60 100.69 C46.45 99.97 45.37 99.14 44.34 98.26 C43.41 97.48 42.52 96.64 41.72 95.74 C40.51 94.39 39.41 92.94 38.42 91.41 C37.74 90.35 37.12 89.24 36.61 88.08 C35.99 86.67 35.48 85.21 35.10 83.72 C34.73 82.31 34.50 80.87 34.35 79.42 C34.23 78.14 34.18 76.85 34.26 75.57 C34.35 74.00 34.58 72.44 34.92 70.90 C35.15 69.82 35.46 68.75 35.85 67.71 C36.40 66.24 37.06 64.80 37.81 63.42 C38.37 62.36 39.02 61.35 39.71 60.36 C40.58 59.11 41.52 57.90 42.50 56.73 C43.83 55.13 45.28 53.63 46.67 52.09 Z" fill="url(#emSilver)"/>
  <path d="M68.46 104.91 C68.23 104.95 68.00 104.99 67.76 105.04 L66.02 103.29 C67.90 101.53 69.94 99.93 71.66 98.01 C73.04 96.49 74.01 94.63 75.39 93.11 C76.38 92.01 77.67 91.22 78.61 90.09 C79.51 89.02 80.28 87.82 80.87 86.56 C81.47 85.28 81.88 83.91 82.16 82.53 C82.46 81.03 82.60 79.48 82.54 77.96 C82.49 76.32 82.17 74.70 81.79 73.11 C81.46 71.71 81.02 70.34 80.46 69.02 C79.61 66.99 78.42 65.12 77.40 63.17 C77.25 63.20 77.08 63.18 76.94 63.27 C75.38 64.21 74.74 66.19 73.50 67.53 C70.72 70.56 67.36 73.03 64.57 76.05 C63.91 76.77 63.25 77.50 62.72 78.33 C62.21 79.14 61.78 80.02 61.47 80.93 C61.26 81.57 61.10 82.24 61.06 82.91 C61.02 83.73 61.10 84.56 61.28 85.35 C61.53 86.42 62.05 87.40 62.44 88.42 C61.41 89.50 60.43 90.63 59.34 91.66 C58.46 92.49 57.70 93.60 56.56 94.02 C56.42 94.07 56.26 94.02 56.10 94.02 C55.63 93.33 55.09 92.69 54.67 91.96 C53.94 90.68 53.29 89.33 52.84 87.92 C52.48 86.80 52.26 85.64 52.16 84.47 C52.07 83.31 52.08 82.14 52.26 80.99 C52.50 79.43 52.94 77.88 53.58 76.44 C54.22 74.97 55.13 73.62 56.09 72.34 C56.94 71.19 57.94 70.16 58.94 69.13 C61.84 66.12 65.22 63.59 68.01 60.49 C69.56 58.77 71.03 56.96 72.26 55.00 C72.98 53.86 73.54 52.63 74.06 51.38 C74.43 50.46 74.75 49.52 75.00 48.56 C75.33 47.33 75.58 46.07 75.74 44.81 C75.94 43.26 75.93 41.69 76.03 40.13 C77.62 41.90 79.32 43.59 80.82 45.44 C82.16 47.09 83.39 48.83 84.56 50.60 C85.80 52.49 86.95 54.43 88.01 56.42 C88.67 57.65 89.27 58.92 89.83 60.21 C90.58 61.97 91.29 63.77 91.87 65.60 C92.32 67.01 92.71 68.44 92.99 69.89 C93.37 71.89 93.66 73.91 93.74 75.94 C93.80 77.31 93.73 78.69 93.55 80.06 C93.32 81.85 92.96 83.63 92.42 85.35 C91.97 86.80 91.37 88.21 90.65 89.55 C89.78 91.19 88.76 92.76 87.61 94.22 C86.80 95.26 85.87 96.21 84.91 97.12 C83.86 98.10 82.77 99.04 81.59 99.86 C80.24 100.81 78.81 101.67 77.31 102.37 C75.83 103.08 74.27 103.64 72.69 104.08 C71.30 104.47 69.87 104.64 68.46 104.91 Z" fill="url(#emFlame)"/>
</svg>
`
	if err := os.WriteFile(filepath.Join(pluginDir, "assets", "logo.svg"), []byte(logoSVG), 0o644); err != nil {
		return nil, err
	}

	skillMD := `---
name: embermesh
description: >-
  Monitor and control EmberMesh P2P AI subscription quota sharing: inspect whether
  requests are consuming local quota or a remote peer's quota, view 5h/weekly
  remaining percentages across devices, open the live EmberMesh side-pane dashboard,
  switch routing nodes/strategies, or lock/kill external lending.
---

# EmberMesh Quota Mesh Skill

Use the bundled ` + "`embermesh_mesh`" + ` MCP tools whenever the user asks about:
- Whether they are currently consuming local quota or another machine's quota
- Remaining 5-hour / weekly AI quotas across EmberMesh nodes
- Opening the live EmberMesh dashboard in the side pane
- Switching routing mode (` + "`manual`" + `, ` + "`failover`" + `, ` + "`smart_burn`" + `) or target node
- Locking local lending or killing active external borrowers

## Tools

1. ` + "`embermesh_dashboard`" + `: Fetches the live snapshot and opens the interactive EmberMesh UI panel (also launchable from the side pane "+" menu or left sidebar).
2. ` + "`embermesh_switch_route`" + `: Switches routing mode (` + "`manual`" + `, ` + "`failover`" + `, ` + "`smart_burn`" + `) and/or target node (` + "`self`" + ` or peer hostname/node_id).
3. ` + "`embermesh_set_lending`" + `: Updates local lending policy (` + "`locked`" + `, ` + "`shared_with_reserve`" + `, ` + "`expiring_only`" + `) or disconnects active borrowers (` + "`kill_borrowed: true`" + `).
`
	if err := os.WriteFile(filepath.Join(pluginDir, "skills", "embermesh", "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		return nil, err
	}

	readme := fmt.Sprintf("# EmberMesh Antigravity Plugin\n\nConnects Antigravity Desktop to local EmberMesh (`%s`) with an interactive Side Pane (`aux_pane`) and Global dashboard.\n", mcpURL)
	if err := os.WriteFile(filepath.Join(pluginDir, "README.md"), []byte(readme), 0o644); err != nil {
		return nil, err
	}

	return &ApplyResult{
		AgentType:  "agy",
		TargetPath: pluginDir,
		Applied:    true,
		Message:    "已安装 AGY 原生插件至 ~/.gemini/config/plugins/embermesh/（支持打开侧边栏自动静默唤醒 EmberMesh 托盘服务）",
	}, nil
}

func applyClaudeConfig(homeDir string, gatewayPort int, localAPIKey string) (*ApplyResult, error) {
	targetPath := filepath.Join(homeDir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
		return nil, fmt.Errorf("create ~/.claude dir: %w", err)
	}

	doc := make(map[string]any)
	var backupPath string
	if raw, err := os.ReadFile(targetPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		backupPath = targetPath + ".embermesh.bak"
		if err := os.WriteFile(backupPath, raw, 0o600); err != nil {
			return nil, fmt.Errorf("backup claude settings: %w", err)
		}
		if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
			return nil, fmt.Errorf("existing ~/.claude/settings.json is not valid JSON: %w", err)
		}
	}

	envMap, _ := doc["env"].(map[string]any)
	if envMap == nil {
		envMap = make(map[string]any)
	}
	envMap["ANTHROPIC_BASE_URL"] = fmt.Sprintf("http://127.0.0.1:%d", gatewayPort)
	envMap["ANTHROPIC_AUTH_TOKEN"] = defaultToken(localAPIKey)
	doc["env"] = envMap

	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(targetPath, encoded, 0o600); err != nil {
		return nil, fmt.Errorf("write claude settings: %w", err)
	}

	return &ApplyResult{
		AgentType:  "claude",
		TargetPath: targetPath,
		BackupPath: backupPath,
		Applied:    true,
		Message:    "已合并写入 Claude Code settings.json，新终端启动 claude 即可生效",
	}, nil
}
