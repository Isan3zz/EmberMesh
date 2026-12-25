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
    <linearGradient id="emGrad" x1="0%" y1="0%" x2="100%" y2="100%">
      <stop offset="0%" stop-color="#f97316"/>
      <stop offset="100%" stop-color="#fbbf24"/>
    </linearGradient>
  </defs>
  <rect x="14" y="14" width="100" height="100" rx="24" fill="#111827" stroke="url(#emGrad)" stroke-width="5"/>
  <path d="M64 31c12 14 22 25 22 40 0 13-10 23-22 23S42 84 42 71c0-8 4-16 10-23 1 7 5 11 10 13-2-10 0-21 2-30z" fill="url(#emGrad)"/>
  <circle cx="40" cy="44" r="5" fill="#34d399"/>
  <circle cx="88" cy="44" r="5" fill="#38bdf8"/>
  <line x1="45" y1="44" x2="83" y2="44" stroke="#94a3b8" stroke-width="2.5" stroke-dasharray="4 4"/>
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
