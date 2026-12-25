//go:build !windows && !darwin

package cpa

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"time"
)

func readOSKeyringSecret(ctx context.Context, service, account string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, "secret-tool", "lookup", "service", service, "username", account)
	out, err := cmd.Output()
	if err != nil {
		return nil, os.ErrNotExist
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return nil, os.ErrNotExist
	}
	return trimmed, nil
}

func readClaudeOSKeyringJSON(_ context.Context) ([]byte, error) {
	return nil, os.ErrNotExist
}
