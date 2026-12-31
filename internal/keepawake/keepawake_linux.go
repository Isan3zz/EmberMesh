//go:build linux

package keepawake

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
)

type linuxDriver struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{}
}

func newPlatformDriver() platformDriver {
	return &linuxDriver{}
}

func (d *linuxDriver) Enable() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cmd != nil {
		select {
		case <-d.done:
			d.cmd = nil
			d.done = nil
		default:
			return nil
		}
	}
	path, err := exec.LookPath("systemd-inhibit")
	if err != nil {
		return fmt.Errorf("keepawake unavailable on linux: systemd-inhibit not found: %w", err)
	}
	cmd := exec.CommandContext(context.Background(), path,
		"--what=idle:sleep",
		"--who=EmberMesh",
		"--why=EmberMesh lending active",
		"sleep", "infinity",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Pdeathsig: syscall.SIGTERM,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	d.cmd = cmd
	d.done = done
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return nil
}

func (d *linuxDriver) Disable() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cmd == nil {
		return nil
	}
	cmd := d.cmd
	done := d.done
	d.cmd = nil
	d.done = nil
	select {
	case <-done:
		return nil
	default:
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	<-done
	return nil
}

func (d *linuxDriver) Close() error {
	return d.Disable()
}
