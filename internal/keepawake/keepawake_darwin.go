//go:build darwin

package keepawake

import (
	"context"
	"os"
	"os/exec"
	"strconv"
)

type darwinDriver struct {
	cmd *exec.Cmd
}

func newPlatformDriver() platformDriver {
	return &darwinDriver{}
}

func (d *darwinDriver) Enable() error {
	if d.cmd != nil {
		return nil
	}
	cmd := exec.CommandContext(context.Background(), "caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return err
	}
	d.cmd = cmd
	return nil
}

func (d *darwinDriver) Disable() error {
	if d.cmd == nil {
		return nil
	}
	cmd := d.cmd
	d.cmd = nil
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
	return nil
}

func (d *darwinDriver) Close() error {
	return d.Disable()
}
