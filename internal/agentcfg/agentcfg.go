package agentcfg

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"embermesh/internal/config"
	"embermesh/internal/fssec"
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
	if gatewayPort <= 0 || gatewayPort > 65535 {
		gatewayPort = config.DefaultLocalGatewayPort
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
	if gatewayPort <= 0 || gatewayPort > 65535 {
		gatewayPort = config.DefaultLocalGatewayPort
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

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := fssec.RestrictFileToCurrentUser(tmpPath); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := fssec.RestrictFileToCurrentUser(tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	if err := fssec.RestrictFileToCurrentUser(path); err != nil {
		return err
	}
	return nil
}

// ensureBackup creates targetPath+".embermesh.bak" only if it does not already exist,
// preserving the original pre-EmberMesh user configuration across repeated Apply calls.
func ensureBackup(targetPath string, raw []byte) (string, error) {
	backupPath := targetPath + ".embermesh.bak"
	if _, err := os.Stat(backupPath); err == nil {
		return backupPath, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := writeFileAtomic(backupPath, raw); err != nil {
		return "", err
	}
	return backupPath, nil
}

func applyCodexConfig(homeDir string, gatewayPort int, localAPIKey string) (*ApplyResult, error) {
	targetPath := filepath.Join(homeDir, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
		return nil, fmt.Errorf("create ~/.codex dir: %w", err)
	}

	var existing string
	var backupPath string
	raw, err := os.ReadFile(targetPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read codex config: %w", err)
		}
	} else {
		existing = string(raw)
		backupPath, err = ensureBackup(targetPath, raw)
		if err != nil {
			return nil, fmt.Errorf("backup codex config: %w", err)
		}
	}

	baseV1 := fmt.Sprintf("http://127.0.0.1:%d/v1", gatewayPort)
	tok := defaultToken(localAPIKey)
	updated := mergeCodexTOML(existing, baseV1, tok)

	if err := writeFileAtomic(targetPath, []byte(updated)); err != nil {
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

type tomlStringMode int

const (
	tomlStringNone tomlStringMode = iota
	tomlStringMultiBasic
	tomlStringMultiLiteral
)

type tomlScanState struct {
	strMode      tomlStringMode
	bracketDepth int
	braceDepth   int
}

func (s tomlScanState) isGround() bool {
	return s.strMode == tomlStringNone && s.bracketDepth == 0 && s.braceDepth == 0
}

// mergeCodexTOML updates top-level model_provider and [model_providers.embermesh],
// strips managed [model_providers.embermesh.*] and legacy [mcp_servers.embermesh.*] tables,
// and preserves all other user tables, multi-line values, and comments.
func mergeCodexTOML(existing, baseURL, token string) string {
	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	var out []string

	inFirstSection := true
	sawTopModelProvider := false
	skipSection := false
	skipContinuation := false
	var currentTable []string
	var pendingSkippedComments []string
	var state tomlScanState

	for _, line := range lines {
		if skipContinuation {
			state = scanTOMLLine(line, state)
			if state.isGround() {
				skipContinuation = false
			}
			continue
		}

		if state.isGround() {
			if headerKeys, ok := parseTOMLTableHeader(line); ok {
				if inFirstSection && !sawTopModelProvider {
					out = append(out, `model_provider = "embermesh"`, "")
					sawTopModelProvider = true
				}
				inFirstSection = false
				currentTable = headerKeys
				if isManagedEmberMeshTable(headerKeys) {
					skipSection = true
					pendingSkippedComments = nil
					continue
				}
				if skipSection && len(pendingSkippedComments) > 0 {
					out = append(out, pendingSkippedComments...)
				}
				pendingSkippedComments = nil
				skipSection = false
				out = append(out, line)
				continue
			}

			if skipSection {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "#") {
					pendingSkippedComments = append(pendingSkippedComments, line)
				} else {
					pendingSkippedComments = nil
				}
				state = scanTOMLLine(line, state)
				continue
			}

			if keyPath, ok := parseTOMLKeyPath(line); ok {
				if inFirstSection && len(keyPath) == 1 && keyPath[0] == "model_provider" {
					if !sawTopModelProvider {
						out = append(out, `model_provider = "embermesh"`)
						sawTopModelProvider = true
					}
					state = scanTOMLLine(line, state)
					if !state.isGround() {
						skipContinuation = true
					}
					continue
				}
				if isManagedEmberMeshKeyPath(currentTable, keyPath) {
					state = scanTOMLLine(line, state)
					if !state.isGround() {
						skipContinuation = true
					}
					continue
				}
			}
		}

		state = scanTOMLLine(line, state)
		if skipSection {
			pendingSkippedComments = nil
			continue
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

func scanTOMLLine(line string, st tomlScanState) tomlScanState {
	for i := 0; i < len(line); {
		switch st.strMode {
		case tomlStringMultiBasic:
			if line[i] == '\\' {
				if i+1 < len(line) {
					i += 2
				} else {
					i++
				}
				continue
			}
			if line[i] == '"' {
				runLen := 1
				for i+runLen < len(line) && line[i+runLen] == '"' {
					runLen++
				}
				if runLen >= 3 {
					if runLen > 5 {
						runLen = 5
					}
					st.strMode = tomlStringNone
				}
				i += runLen
				continue
			}
			i++

		case tomlStringMultiLiteral:
			if line[i] == '\'' {
				runLen := 1
				for i+runLen < len(line) && line[i+runLen] == '\'' {
					runLen++
				}
				if runLen >= 3 {
					if runLen > 5 {
						runLen = 5
					}
					st.strMode = tomlStringNone
				}
				i += runLen
				continue
			}
			i++

		default: // tomlStringNone
			switch line[i] {
			case '#':
				return st
			case '"':
				if i+2 < len(line) && line[i+1] == '"' && line[i+2] == '"' {
					st.strMode = tomlStringMultiBasic
					i += 3
					continue
				}
				i++
				for i < len(line) {
					if line[i] == '\\' {
						if i+1 < len(line) {
							i += 2
						} else {
							i++
						}
						continue
					}
					if line[i] == '"' {
						i++
						break
					}
					i++
				}
			case '\'':
				if i+2 < len(line) && line[i+1] == '\'' && line[i+2] == '\'' {
					st.strMode = tomlStringMultiLiteral
					i += 3
					continue
				}
				i++
				for i < len(line) {
					if line[i] == '\'' {
						i++
						break
					}
					i++
				}
			case '[':
				st.bracketDepth++
				i++
			case ']':
				if st.bracketDepth > 0 {
					st.bracketDepth--
				}
				i++
			case '{':
				st.braceDepth++
				i++
			case '}':
				if st.braceDepth > 0 {
					st.braceDepth--
				}
				i++
			default:
				i++
			}
		}
	}
	return st
}

func isTOMLBareKeyByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

func parseTOMLKeySegment(s string, i int) (string, int, bool) {
	if i >= len(s) {
		return "", i, false
	}
	switch s[i] {
	case '"':
		if i+2 < len(s) && s[i+1] == '"' && s[i+2] == '"' {
			return "", i, false
		}
		start := i
		i++
		for i < len(s) {
			if s[i] == '\\' {
				if i+1 >= len(s) {
					return "", start, false
				}
				i += 2
				continue
			}
			if s[i] == '"' {
				raw := s[start : i+1]
				unquoted, err := strconv.Unquote(raw)
				if err != nil {
					unquoted = s[start+1 : i]
				}
				return unquoted, i + 1, true
			}
			i++
		}
		return "", start, false
	case '\'':
		if i+2 < len(s) && s[i+1] == '\'' && s[i+2] == '\'' {
			return "", i, false
		}
		start := i + 1
		i++
		for i < len(s) {
			if s[i] == '\'' {
				return s[start:i], i + 1, true
			}
			i++
		}
		return "", start - 1, false
	default:
		start := i
		for i < len(s) && isTOMLBareKeyByte(s[i]) {
			i++
		}
		if i == start {
			return "", start, false
		}
		return s[start:i], i, true
	}
}

// parseTOMLTableHeader parses a TOML table ([a.b]) or array-of-tables ([[a.b]]) header,
// returning its unquoted key path segments if the line is a valid header.
func parseTOMLTableHeader(line string) ([]string, bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	isArray := strings.HasPrefix(s, "[[")
	i := 1
	if isArray {
		i = 2
	}
	var keys []string
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		key, next, ok := parseTOMLKeySegment(s, i)
		if !ok {
			return nil, false
		}
		keys = append(keys, key)
		i = next
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == '.' {
			i++
			continue
		}
		break
	}
	if isArray {
		if i+1 >= len(s) || s[i] != ']' || s[i+1] != ']' {
			return nil, false
		}
		i += 2
	} else {
		if i >= len(s) || s[i] != ']' {
			return nil, false
		}
		i++
	}
	rest := strings.TrimSpace(s[i:])
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return nil, false
	}
	return keys, len(keys) > 0
}

func isManagedEmberMeshTable(keys []string) bool {
	if len(keys) < 2 {
		return false
	}
	if strings.EqualFold(keys[0], "model_providers") && strings.EqualFold(keys[1], "embermesh") {
		return true
	}
	if strings.EqualFold(keys[0], "mcp_servers") && strings.EqualFold(keys[1], "embermesh") {
		return true
	}
	return false
}

func isManagedEmberMeshKeyPath(currentTable, keys []string) bool {
	if len(currentTable) == 0 {
		return isManagedEmberMeshTable(keys)
	}
	if len(currentTable) == 1 && len(keys) >= 1 {
		return (strings.EqualFold(currentTable[0], "model_providers") || strings.EqualFold(currentTable[0], "mcp_servers")) &&
			strings.EqualFold(keys[0], "embermesh")
	}
	return false
}

// parseTOMLKeyPath parses a TOML key-value assignment's key path (e.g. a.b."c" = ...)
// and returns its unquoted segments if the line begins with a valid key followed by '='.
func parseTOMLKeyPath(line string) ([]string, bool) {
	s := strings.TrimLeft(line, " \t")
	if s == "" || s[0] == '#' || s[0] == '[' {
		return nil, false
	}
	var keys []string
	i := 0
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		key, next, ok := parseTOMLKeySegment(s, i)
		if !ok {
			return nil, false
		}
		keys = append(keys, key)
		i = next
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == '.' {
			i++
			continue
		}
		break
	}
	if i >= len(s) || s[i] != '=' {
		return nil, false
	}
	return keys, len(keys) > 0
}

func applyClaudeConfig(homeDir string, gatewayPort int, localAPIKey string) (*ApplyResult, error) {
	targetPath := filepath.Join(homeDir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
		return nil, fmt.Errorf("create ~/.claude dir: %w", err)
	}

	doc := make(map[string]any)
	var backupPath string
	var hasExisting bool
	raw, err := os.ReadFile(targetPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read claude settings: %w", err)
		}
	} else if len(strings.TrimSpace(string(raw))) > 0 {
		hasExisting = true
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("existing ~/.claude/settings.json is not valid JSON: %w", err)
		}
		if doc == nil {
			return nil, fmt.Errorf("existing ~/.claude/settings.json must be a JSON object")
		}
	}

	var envMap map[string]any
	if rawEnv, exists := doc["env"]; exists {
		m, ok := rawEnv.(map[string]any)
		if !ok {
			gotType := fmt.Sprintf("%T", rawEnv)
			if rawEnv == nil {
				gotType = "null"
			}
			return nil, fmt.Errorf("existing ~/.claude/settings.json \"env\" field must be a JSON object, got %s", gotType)
		}
		envMap = m
	} else {
		envMap = make(map[string]any)
	}

	if hasExisting {
		backupPath, err = ensureBackup(targetPath, raw)
		if err != nil {
			return nil, fmt.Errorf("backup claude settings: %w", err)
		}
	}

	envMap["ANTHROPIC_BASE_URL"] = fmt.Sprintf("http://127.0.0.1:%d", gatewayPort)
	envMap["ANTHROPIC_AUTH_TOKEN"] = defaultToken(localAPIKey)
	doc["env"] = envMap

	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')
	if err := writeFileAtomic(targetPath, encoded); err != nil {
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
