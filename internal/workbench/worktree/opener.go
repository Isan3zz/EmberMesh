package worktree

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"embermesh/internal/workbench/procutil"
)

type EditorInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Path    string `json:"path"`
}

var knownEditors = []EditorInfo{
	{ID: "code", Name: "VS Code", Command: "code"},
	{ID: "cursor", Name: "Cursor", Command: "cursor"},
	{ID: "windsurf", Name: "Windsurf", Command: "windsurf"},
	{ID: "zed", Name: "Zed", Command: "zed"},
	{ID: "goland", Name: "GoLand", Command: "goland"},
	{ID: "idea", Name: "IntelliJ IDEA", Command: "idea"},
}

// DetectEditors scans PATH for installed external IDEs.
func DetectEditors() []EditorInfo {
	var out []EditorInfo
	for _, ed := range knownEditors {
		if p, err := exec.LookPath(ed.Command); err == nil {
			cp := ed
			cp.Path = p
			out = append(out, cp)
		}
	}
	return out
}

// OpenInEditor launches an external IDE (or falls back to the OS file manager if editorID is empty/unavailable).
func OpenInEditor(editorID, workDir, filePath string, line int) error {
	if strings.TrimSpace(workDir) == "" {
		return fmt.Errorf("workDir is required")
	}
	if editorID == "" {
		if eds := DetectEditors(); len(eds) > 0 {
			editorID = eds[0].ID
		}
	}
	for _, ed := range knownEditors {
		if ed.ID == editorID {
			if p, err := exec.LookPath(ed.Command); err == nil {
				args := []string{workDir}
				if filePath != "" {
					if line > 0 && (ed.ID == "code" || ed.ID == "cursor" || ed.ID == "windsurf") {
						args = append(args, "--goto", fmt.Sprintf("%s:%d", filePath, line))
					} else {
						args = append(args, filePath)
					}
				}
				cmd := exec.CommandContext(context.Background(), p, args...)
				procutil.HideWindow(cmd)
				return startDetached(cmd)
			}
		}
	}
	return OpenInFileManager(workDir)
}

// OpenInFileManager opens dir in Windows Explorer / macOS Finder / Linux xdg-open.
func OpenInFileManager(dir string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(context.Background(), "explorer.exe", dir)
	case "darwin":
		cmd = exec.CommandContext(context.Background(), "open", dir)
	default:
		cmd = exec.CommandContext(context.Background(), "xdg-open", dir)
	}
	procutil.HideWindow(cmd)
	return startDetached(cmd)
}

// RevealInFileManager opens the OS file manager with filePath selected
// (or its parent directory on Linux/other platforms).
func RevealInFileManager(filePath string) error {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" {
		return fmt.Errorf("filePath is required")
	}
	cleanPath := filepath.Clean(trimmed)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(context.Background(), "explorer.exe", "/select,"+cleanPath)
	case "darwin":
		cmd = exec.CommandContext(context.Background(), "open", "-R", cleanPath)
	default:
		cmd = exec.CommandContext(context.Background(), "xdg-open", filepath.Dir(cleanPath))
	}
	procutil.HideWindow(cmd)
	return startDetached(cmd)
}

// startDetached starts cmd and reaps it in a background goroutine so launched IDEs and
// file managers never leave zombie processes on Unix.
func startDetached(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
