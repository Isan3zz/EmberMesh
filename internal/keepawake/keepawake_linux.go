//go:build linux

package keepawake

import (
	"context"
	"os/exec"
)

type linuxDriver struct {
	cmd *exec.Cmd
}

func newPlatformDriver() platformDriver {
	return &linuxDriver{}
}

func (d *linuxDriver) Enable() error {
	if d.cmd != nil {
		return nil
	}
	path, err := exec.LookPath("systemd-inhibit")
	if err != nil {
		// Graceful no-op when systemd-inhibit is unavailable in minimal Linux environments.
		return nil //nolint:nilerr // intentional graceful no-op when systemd-inhibit is absent
	}
	cmd := exec.CommandContext(context.Background(), path,
		"--what=idle:sleep",
		"--who=EmberMesh",
		"--why=EmberMesh lending active",
		"sleep", "infinity",
	)
	if err := cmd.Start(); err != nil {
		return err
	}
	d.cmd = cmd
	return nil
}

func (d *linuxDriver) Disable() error {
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

func (d *linuxDriver) Close() error {
	return d.Disable()
}
