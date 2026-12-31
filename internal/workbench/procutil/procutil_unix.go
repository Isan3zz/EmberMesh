//go:build !windows

package procutil

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const (
	unixKillWaitGrace       = 2 * time.Second
	unixKillNoWaiterGrace   = 200 * time.Millisecond
	unixKillPollInterval    = 20 * time.Millisecond
	unixDescendantExitGrace = 200 * time.Millisecond
)

// HideWindow is a no-op on non-Windows platforms.
func HideWindow(_ *exec.Cmd) {}

// EnsureSelfFallbackJob is a no-op on Unix platforms (process groups clean up child trees).
func EnsureSelfFallbackJob() {}

// PreparePTYCmd is a no-op on Unix because go-pty already launches the child with
// Setsid: true (making the child its own session and process-group leader).
func PreparePTYCmd(_ **syscall.SysProcAttr) {}

// ProcessGroup tracks an OS-managed subprocess tree on Unix via Setpgid / Setsid.
type ProcessGroup struct {
	mu            sync.Mutex
	cmd           *exec.Cmd
	pgid          int
	doneCh        chan struct{}
	doneOnce      sync.Once
	waitEntered   chan struct{}
	waitEnterOnce sync.Once
	waitRunOnce   sync.Once
	waitErr       error
	closed        bool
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
		cmd:         cmd,
		pgid:        pgid,
		doneCh:      make(chan struct{}),
		waitEntered: make(chan struct{}),
	}, nil
}

// AttachProcessTree binds an already-started process-group leader PID (such as a PTY shell
// launched with Setsid: true) into a ProcessGroup so Kill terminates all descendants.
func AttachProcessTree(pid int) (*ProcessGroup, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("procutil: invalid pid %d", pid)
	}
	return &ProcessGroup{
		pgid:        pid,
		doneCh:      make(chan struct{}),
		waitEntered: make(chan struct{}),
	}, nil
}

func (g *ProcessGroup) closeDone() {
	if g == nil || g.doneCh == nil {
		return
	}
	g.doneOnce.Do(func() {
		close(g.doneCh)
	})
}

func (g *ProcessGroup) markWaitEntered() {
	if g == nil || g.waitEntered == nil {
		return
	}
	g.waitEnterOnce.Do(func() {
		close(g.waitEntered)
	})
}

func (g *ProcessGroup) cleanLingeringDescendants() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.closed = true
	pgid := g.pgid
	g.mu.Unlock()

	if pgid <= 0 {
		return
	}
	if err := syscall.Kill(-pgid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return
	}
	deadline := time.NewTimer(unixDescendantExitGrace)
	defer deadline.Stop()
	ticker := time.NewTicker(unixKillPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			return
		case <-ticker.C:
			if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
				return
			}
		}
	}
}

// MarkExited records that an externally waited root process (e.g. PTY shell) has exited
// and terminates any lingering descendants in the process group.
func (g *ProcessGroup) MarkExited() {
	if g == nil {
		return
	}
	g.closeDone()
	g.cleanLingeringDescendants()
}

// Kill sends SIGTERM to the process group, escalating to SIGKILL if processes remain alive.
// If Wait() has never been invoked, Kill uses a short grace period before escalating rather
// than blocking for the full 2-second Wait grace.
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
	waitEntered := g.waitEntered
	g.mu.Unlock()

	if pgid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pgid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return nil
	}

	// Fast-path check: if doneCh is already closed, group root is reaped.
	select {
	case <-doneCh:
		if !errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		return nil
	default:
	}

	// Determine whether Wait() is actively waiting; if not, keep grace brief so Kill()
	// never stalls for 2 full seconds when Wait() was never invoked.
	waiterActive := false
	if waitEntered != nil {
		select {
		case <-waitEntered:
			waiterActive = true
		default:
		}
	}

	poll := time.NewTicker(unixKillPollInterval)
	defer poll.Stop()

	if !waiterActive {
		shortTimer := time.NewTimer(unixKillNoWaiterGrace)
		defer shortTimer.Stop()
		for !waiterActive {
			select {
			case <-doneCh:
				return nil
			case <-waitEntered:
				waiterActive = true
			case <-poll.C:
				if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
					return nil
				}
			case <-shortTimer.C:
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
				return nil
			}
		}
	}

	fullTimer := time.NewTimer(unixKillWaitGrace)
	defer fullTimer.Stop()
	for {
		select {
		case <-doneCh:
			return nil
		case <-poll.C:
			if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
				return nil
			}
		case <-fullTimer.C:
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			return nil
		}
	}
}

// Wait waits for the root subprocess to exit, safely closes the completion channel once,
// and cleans up any lingering grandchildren still running in -pgid.
func (g *ProcessGroup) Wait() error {
	if g == nil || g.cmd == nil {
		return nil
	}
	g.markWaitEntered()
	g.waitRunOnce.Do(func() {
		g.waitErr = g.cmd.Wait()
		g.closeDone()
		g.cleanLingeringDescendants()
	})
	return g.waitErr
}
