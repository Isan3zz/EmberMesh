package agentcfg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

var (
	bashDoubleQuoteReplacer = strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		`$`, `\$`,
		"`", "\\`",
	)
	psDoubleQuoteReplacer = strings.NewReplacer(
		"`", "``",
		`"`, "`\"",
		`$`, "`$",
	)
)

func escapeBashDoubleQuoted(s string) string {
	return bashDoubleQuoteReplacer.Replace(s)
}

func escapePowerShellDoubleQuoted(s string) string {
	return psDoubleQuoteReplacer.Replace(s)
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
	tok := defaultToken(localAPIKey)

	codexTOML := fmt.Sprintf(`model_provider = "embermesh"

[model_providers.embermesh]
name = "EmberMesh"
base_url = %q
wire_api = "responses"
supports_websockets = false
experimental_bearer_token = %q`, baseV1, tok)

	type claudeEnvSnippet struct {
		BaseURL   string `json:"ANTHROPIC_BASE_URL"`
		AuthToken string `json:"ANTHROPIC_AUTH_TOKEN"`
	}
	claudeBytes, _ := json.MarshalIndent(struct {
		Env claudeEnvSnippet `json:"env"`
	}{
		Env: claudeEnvSnippet{BaseURL: baseRoot, AuthToken: tok},
	}, "", "  ")
	claudeJSON := string(claudeBytes)

	bashTok := escapeBashDoubleQuoted(tok)
	psTok := escapePowerShellDoubleQuoted(tok)
	bashRoot := escapeBashDoubleQuoted(baseRoot)
	psRoot := escapePowerShellDoubleQuoted(baseRoot)
	bashV1 := escapeBashDoubleQuoted(baseV1)
	psV1 := escapePowerShellDoubleQuoted(baseV1)

	geminiEnv := fmt.Sprintf("# Bash / Zsh\nexport GOOGLE_GEMINI_BASE_URL=\"%s\"\nexport GEMINI_API_KEY=\"%s\"\n\n# PowerShell\n$env:GOOGLE_GEMINI_BASE_URL=\"%s\"\n$env:GEMINI_API_KEY=\"%s\"",
		bashRoot, bashTok, psRoot, psTok)

	openaiEnv := fmt.Sprintf("# Bash / Zsh\nexport OPENAI_BASE_URL=\"%s\"\nexport OPENAI_API_KEY=\"%s\"\n\n# PowerShell\n$env:OPENAI_BASE_URL=\"%s\"\n$env:OPENAI_API_KEY=\"%s\"",
		bashV1, bashTok, psV1, psTok)

	return []AgentSnippet{
		{
			ID:           "codex",
			Name:         "Codex 桌面端 / CLI",
			Description:  "写入 ~/.codex/config.toml：将流量路由至 EmberMesh 本地网关（自动禁用 WebSocket）",
			TargetPath:   "~/.codex/config.toml",
			Snippet:      codexTOML,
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
		return applyCodexConfig(homeDir, gatewayPort, localAPIKey)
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

func applyCodexConfig(homeDir string, gatewayPort int, localAPIKey string) (*ApplyResult, error) {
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
	tok := defaultToken(localAPIKey)
	updated := mergeCodexTOML(existing, baseV1, tok)

	if err := os.WriteFile(targetPath, []byte(updated), 0o600); err != nil {
		return nil, fmt.Errorf("write codex config: %w", err)
	}

	return &ApplyResult{
		AgentType:  "codex",
		TargetPath: targetPath,
		BackupPath: backupPath,
		Applied:    true,
		Message:    "已写入 Codex 桌面端/CLI 路由配置（supports_websockets = false），重启 Codex 即可生效",
	}, nil
}

// mergeCodexTOML updates top-level model_provider and [model_providers.embermesh],
// strips any legacy [mcp_servers.embermesh] entry, and preserves all other user tables.
func mergeCodexTOML(existing, baseURL, token string) string {
	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	var out []string

	inFirstSection := true
	sawTopModelProvider := false
	skipSection := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		code := stripTOMLComment(trimmed)
		if strings.HasPrefix(code, "[") && strings.HasSuffix(code, "]") {
			if inFirstSection && !sawTopModelProvider {
				out = append(out, `model_provider = "embermesh"`, "")
				sawTopModelProvider = true
			}
			inFirstSection = false
			if strings.EqualFold(code, "[model_providers.embermesh]") || strings.EqualFold(code, "[mcp_servers.embermesh]") {
				skipSection = true
				continue
			}
			skipSection = false
		}

		if skipSection {
			continue
		}

		if inFirstSection && strings.HasPrefix(code, "model_provider") && strings.Contains(code, "=") {
			key := strings.TrimSpace(strings.SplitN(code, "=", 2)[0])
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
		fmt.Sprintf(`base_url = %q`, baseURL),
		`wire_api = "responses"`,
		`supports_websockets = false`,
		fmt.Sprintf(`experimental_bearer_token = %q`, token),
		"",
	}
	out = append(out, section...)
	return strings.Join(out, "\n")
}

// stripTOMLComment removes a trailing # comment outside quoted TOML strings.
func stripTOMLComment(s string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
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
