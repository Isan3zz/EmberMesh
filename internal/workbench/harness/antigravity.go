package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"embermesh/internal/fssec"
)

// AntigravityDriver launches Google Antigravity CLI (`agy acp --process-per-session`) using a
// per-session isolated `--gemini-dir <dir>` so ACP session workers honor EmberMesh's custom
// gateway provider & explicit toolPermission policy without modifying `~/.gemini/antigravity-cli/settings.json`
// (TECH_SPEC_WORKBENCH §4.3 — verified against agy 1.6.1 ACP worker behavior).
type AntigravityDriver struct {
	BinaryPath      string
	ExtraArgs       []string
	AvailableModels []string
	ThoughtLevel    string
}

func NewAntigravityDriver() *AntigravityDriver {
	return &AntigravityDriver{
		BinaryPath: "agy",
		AvailableModels: []string{
			"gemini-4-neon-high",
			"gemini-4-carbon",
			"gemini-2.5-pro",
		},
	}
}

func (d *AntigravityDriver) Kind() HarnessKind { return KindAntigravity }

func (d *AntigravityDriver) binary() string {
	if strings.TrimSpace(d.BinaryPath) != "" {
		return d.BinaryPath
	}
	return "agy"
}

func (d *AntigravityDriver) Detect(ctx context.Context) BinaryStatus {
	acp := &ACPDriver{
		DriverKind: KindAntigravity,
		Command:    d.binary(),
	}
	return acp.Detect(ctx)
}

// AntigravitySessionDir returns the persistent per-session --gemini-dir path used by AntigravityDriver
// so `agy acp` can successfully execute session/resume across Studio restarts.
func AntigravitySessionDir(runtimeDir, sessionID string) string {
	sid := sanitizeSessionID(sessionID)
	if strings.TrimSpace(runtimeDir) != "" {
		return filepath.Join(filepath.Dir(filepath.Clean(runtimeDir)), "agy-sessions", sid)
	}
	return filepath.Join(os.TempDir(), "embermesh-agy-sessions", sid)
}

// sanitizeSessionID strips path separators, traversal segments (".."), and unsafe characters
// so session directories are strictly single direct children under agy-sessions/.
func sanitizeSessionID(raw string) string {
	s := strings.TrimSpace(raw)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "session"
	}
	return out
}

func (d *AntigravityDriver) StartSession(ctx context.Context, opts StartOptions) (SessionHandle, error) {
	if strings.TrimSpace(opts.SessionID) == "" {
		return nil, errors.New("antigravity: session_id is required")
	}
	resolvedBin, err := ResolveBinary(KindAntigravity, d.binary())
	if err != nil {
		return nil, err
	}

	isolatedDir := AntigravitySessionDir(opts.RuntimeDir, opts.SessionID)
	if err := d.writeIsolatedSettings(isolatedDir, opts); err != nil {
		return nil, err
	}

	args := append([]string(nil), d.ExtraArgs...)
	args = append(args,
		"acp",
		"--gemini-dir", isolatedDir,
		"--process-per-session",
		"--disable-telemetry",
	)

	var settingsMu sync.Mutex
	acp := &ACPDriver{
		DriverKind:   KindAntigravity,
		Command:      resolvedBin,
		ThoughtLevel: d.ThoughtLevel,
		OnSetModel: func(model string) error {
			settingsMu.Lock()
			defer settingsMu.Unlock()
			return ensureAntigravityCustomModel(isolatedDir, opts.GatewayBaseURL, opts.SessionID, model)
		},
		OnSetPermissionMode: func(mode PermissionMode) error {
			settingsMu.Lock()
			defer settingsMu.Unlock()
			return updateAntigravityToolPermission(isolatedDir, mode)
		},
	}
	// Do NOT delete isolatedDir on session Close() so agy acp can session/resume across restarts;
	// StudioService cleans it up when the thread itself is deleted.
	return acp.startWithCommand(ctx, opts, resolvedBin, args, nil, nil)
}

func (d *AntigravityDriver) writeIsolatedSettings(isolatedDir string, opts StartOptions) error {
	cfgDir := filepath.Join(isolatedDir, "antigravity-cli")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return fmt.Errorf("antigravity: create isolated gemini dir: %w", err)
	}
	_ = fssec.RestrictDirToCurrentUser(isolatedDir)
	_ = fssec.RestrictDirToCurrentUser(cfgDir)

	toolPerm := antigravityToolPermission(opts.PermissionMode)

	sessionBase := strings.TrimRight(opts.GatewayBaseURL, "/") + "/_s/" + opts.SessionID
	models := append([]string(nil), d.AvailableModels...)
	if m := strings.TrimSpace(opts.Model); m != "" {
		found := false
		for _, existing := range models {
			if existing == m {
				found = true
				break
			}
		}
		if !found {
			models = append([]string{m}, models...)
		}
	}

	customModels := make([]map[string]any, 0, len(models))
	for _, m := range models {
		customModels = append(customModels, map[string]any{
			"id":          m,
			"displayName": m,
			"model":       fmt.Sprintf("gemini-api://%s/models/%s", sessionBase, m),
		})
	}

	settingsDoc := map[string]any{
		"modelProvider":  "gemini",
		"toolPermission": toolPerm,
		"customModelsConfig": map[string]any{
			"customModels": customModels,
		},
	}

	raw, err := json.MarshalIndent(settingsDoc, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(filepath.Join(cfgDir, "settings.json"), raw)
}

func ensureAntigravityCustomModel(isolatedDir, gatewayBaseURL, sessionID, model string) error {
	m := strings.TrimSpace(model)
	if m == "" || strings.TrimSpace(isolatedDir) == "" {
		return nil
	}
	settingsPath := filepath.Join(isolatedDir, "antigravity-cli", "settings.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return fmt.Errorf("antigravity: read settings for SetModel: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("antigravity: parse settings for SetModel: %w", err)
	}
	cfgObj, _ := doc["customModelsConfig"].(map[string]any)
	if cfgObj == nil {
		cfgObj = map[string]any{}
		doc["customModelsConfig"] = cfgObj
	}
	existing, _ := cfgObj["customModels"].([]any)
	for _, entry := range existing {
		if em, ok := entry.(map[string]any); ok {
			if id, _ := em["id"].(string); id == m {
				return nil
			}
		}
	}
	sessionBase := strings.TrimRight(gatewayBaseURL, "/") + "/_s/" + sessionID
	existing = append(existing, map[string]any{
		"id":          m,
		"displayName": m,
		"model":       fmt.Sprintf("gemini-api://%s/models/%s", sessionBase, m),
	})
	cfgObj["customModels"] = existing
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(settingsPath, out)
}

func antigravityToolPermission(mode PermissionMode) string {
	switch mode {
	case PermAuto:
		return "always-proceed"
	case PermAcceptEdits:
		return "accept-edits"
	default:
		return "ask"
	}
}

func updateAntigravityToolPermission(isolatedDir string, mode PermissionMode) error {
	if strings.TrimSpace(isolatedDir) == "" {
		return nil
	}
	settingsPath := filepath.Join(isolatedDir, "antigravity-cli", "settings.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return fmt.Errorf("antigravity: read settings for PermissionMode: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("antigravity: parse settings for PermissionMode: %w", err)
	}
	doc["toolPermission"] = antigravityToolPermission(mode)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(settingsPath, out)
}

func writePrivateFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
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
	_ = os.Chmod(tmpPath, 0o600)
	_ = fssec.RestrictFileToCurrentUser(tmpPath)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	_ = fssec.RestrictFileToCurrentUser(targetPath)
	return nil
}
