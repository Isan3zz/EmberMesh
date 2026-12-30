//go:build darwin

package keepawake

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"sync"
)

type darwinDriver struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{}
}

func newPlatformDriver() platformDriver {
	return &darwinDriver{}
}

func (d *darwinDriver) Enable() error {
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
	cmd := exec.CommandContext(context.Background(), "caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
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

func (d *darwinDriver) Disable() error {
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

func (d *darwinDriver) Close() error {
	return d.Disable()
}
