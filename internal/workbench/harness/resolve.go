package harness

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ResolveBinary resolves a CLI binary from PATH first, then checks common user install
// directories (e.g. %LOCALAPPDATA%\agy\bin, ~/.local/bin, %APPDATA%\npm) so newly
// installed CLIs work immediately without restarting EmberMesh or Explorer.
func ResolveBinary(kind HarnessKind, configured string) (string, error) {
	name := strings.TrimSpace(configured)
	if name == "" {
		return "", formatMissingBinaryError(kind, configured)
	}
	if filepath.IsAbs(name) || strings.ContainsAny(name, `/\`) {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			return name, nil
		}
		return "", formatMissingBinaryError(kind, name)
	}
	if resolved, err := exec.LookPath(name); err == nil && resolved != "" {
		return resolved, nil
	}
	for _, cand := range fallbackBinaryCandidates(name) {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", formatMissingBinaryError(kind, name)
}

func fallbackBinaryCandidates(name string) []string {
	home, _ := os.UserHomeDir()
	var dirs []string
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			dirs = append(dirs,
				filepath.Join(local, "agy", "bin"),
				filepath.Join(local, "Programs", name),
				filepath.Join(local, "Programs", name, "bin"),
			)
		}
		if appData := os.Getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "npm"))
		}
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, ".agy", "bin"),
			)
		}
		exts := []string{".exe", ".cmd"}
		if filepath.Ext(name) != "" {
			exts = []string{""}
		}
		out := make([]string, 0, len(dirs)*len(exts))
		for _, dir := range dirs {
			for _, ext := range exts {
				out = append(out, filepath.Join(dir, name+ext))
			}
		}
		return out
	}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".agy", "bin"),
		)
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

func formatMissingBinaryError(kind HarnessKind, name string) error {
	switch kind {
	case KindAntigravity:
		if runtime.GOOS == "windows" {
			return fmt.Errorf("未检测到 Antigravity CLI（agy），请先在 PowerShell 执行 irm https://antigravity.google/cli/install.ps1 | iex 安装（也可先切换左侧 Claude / Codex）: %w", exec.ErrNotFound)
		}
		return fmt.Errorf("未检测到 Antigravity CLI（agy），请先安装 Antigravity CLI（也可先切换左侧 Claude / Codex）: %w", exec.ErrNotFound)
	case KindClaudeCode:
		return fmt.Errorf("未检测到 Claude Code CLI（claude），请先安装 Claude Code 后重试: %w", exec.ErrNotFound)
	case KindCodex:
		return fmt.Errorf("未检测到 OpenAI Codex CLI（codex），请先安装 Codex CLI 后重试: %w", exec.ErrNotFound)
	default:
		return fmt.Errorf("未检测到 Agent 可执行文件 %q（请确认已安装或在配置中填写绝对路径）: %w", strings.TrimSpace(name), exec.ErrNotFound)
	}
}
