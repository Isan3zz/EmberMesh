//go:build !windows

package bridge

import (
	"context"
	"os/exec"
	"syscall"
)

func spawnDetachedSilent(binaryPath string) error {
	// Intentionally detached background daemon: do not tie process lifetime to a request context.
	cmd := exec.CommandContext(context.Background(), binaryPath, "--silent")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	return cmd.Start()
}
