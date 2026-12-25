//go:build darwin

package cpa

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

func readOSKeyringSecret(ctx context.Context, service, account string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, "/usr/bin/security", "find-generic-password", "-s", service, "-a", account, "-w")
	out, err := cmd.Output()
	if err != nil {
		return nil, os.ErrNotExist
	}
	decoded, ok := decodeDarwinKeyringSecret(string(out))
	if !ok || len(decoded) == 0 {
		return nil, os.ErrNotExist
	}
	return decoded, nil
}

func readClaudeOSKeyringJSON(ctx context.Context) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, "/usr/bin/security", "find-generic-password", "-s", "Claude Code-credentials", "-w")
	out, err := cmd.Output()
	if err != nil {
		return nil, os.ErrNotExist
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return nil, os.ErrNotExist
	}
	if decoded, ok := decodeDarwinKeyringSecret(trimmed); ok && len(decoded) > 0 {
		return decoded, nil
	}
	return []byte(trimmed), nil
}
