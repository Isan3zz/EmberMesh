package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	emapp "embermesh/internal/app"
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

func (d *AntigravityDriver) StartSession(ctx context.Context, opts StartOptions) (SessionHandle, error) {
	if strings.TrimSpace(opts.SessionID) == "" {
		return nil, errors.New("antigravity: session_id is required")
	}
	resolvedBin, err := ResolveBinary(KindAntigravity, d.binary())
	if err != nil {
		return nil, err
	}
	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = os.TempDir()
	}

	isolatedDir := filepath.Join(runtimeDir, opts.SessionID+"-agy-dir")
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

	acp := &ACPDriver{
		DriverKind:   KindAntigravity,
		Command:      resolvedBin,
		ThoughtLevel: d.ThoughtLevel,
	}
	return acp.startWithCommand(ctx, opts, resolvedBin, args, nil, []string{isolatedDir})
}

func (d *AntigravityDriver) writeIsolatedSettings(isolatedDir string, opts StartOptions) error {
	cfgDir := filepath.Join(isolatedDir, "antigravity-cli")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return fmt.Errorf("antigravity: create isolated gemini dir: %w", err)
	}
	_ = emapp.RestrictDirToCurrentUser(isolatedDir)
	_ = emapp.RestrictDirToCurrentUser(cfgDir)

	var toolPerm string
	switch opts.PermissionMode {
	case PermAuto:
		toolPerm = "always-proceed"
	case PermAcceptEdits:
		toolPerm = "accept-edits"
	default:
		toolPerm = "ask"
	}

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
	settingsPath := filepath.Join(cfgDir, "settings.json")
	if err := os.WriteFile(settingsPath, raw, 0o600); err != nil {
		return err
	}
	_ = emapp.RestrictFileToCurrentUser(settingsPath)
	return nil
}
