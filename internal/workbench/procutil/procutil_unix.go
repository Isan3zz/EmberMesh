//go:build !windows

package procutil

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// HideWindow is a no-op on non-Windows platforms.
func HideWindow(_ *exec.Cmd) {}

// EnsureSelfFallbackJob is a no-op on Unix platforms (process groups clean up child trees).
func EnsureSelfFallbackJob() {}

// ProcessGroup tracks an OS-managed subprocess tree on Unix via Setpgid.
type ProcessGroup struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	pgid   int
	doneCh chan struct{}
	closed bool
}

// StartInTree launches cmd in its own process group (Setpgid: true) so Kill terminates all descendants.
func StartInTree(cmd *exec.Cmd) (*ProcessGroup, error) {
	if cmd == nil {
		return nil, fmt.Errorf("procutil: cmd is nil")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true

	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pgid := cmd.Process.Pid
	return &ProcessGroup{
		cmd:    cmd,
		pgid:   pgid,
		doneCh: make(chan struct{}),
	}, nil
}

// Kill sends SIGTERM to the process group, escalating to SIGKILL after 2 seconds.
func (g *ProcessGroup) Kill() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	pgid := g.pgid
	doneCh := g.doneCh
	g.mu.Unlock()

	if pgid <= 0 {
		return nil
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	select {
	case <-doneCh:
		return nil
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return nil
	}
}

// Wait waits for the root subprocess to exit and closes the completion channel.
func (g *ProcessGroup) Wait() error {
	if g == nil || g.cmd == nil {
		return nil
	}
	err := g.cmd.Wait()
	select {
	case <-g.doneCh:
	default:
		close(g.doneCh)
	}
	return err
}
