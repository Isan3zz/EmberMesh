//go:build windows

package keepawake

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
)

const (
	esContinuous     uintptr = 0x80000000
	esSystemRequired uintptr = 0x00000001
)

var (
	kernel32DLL                 = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecutionState = kernel32DLL.NewProc("SetThreadExecutionState")
)

type winCmd struct {
	flags uintptr
	quit  bool
	reply chan error
}

// windowsDriver runs SetThreadExecutionState on a dedicated OS-locked thread because
// Windows execution state flags are scoped per OS thread. The worker goroutine is
// started lazily on Enable() and released on Disable()/Close() so KeepAwake == false
// never pins an OS thread.
type windowsDriver struct {
	mu      sync.Mutex
	cmdCh   chan winCmd
	done    chan struct{}
	started bool
	closed  bool
}

func newPlatformDriver() platformDriver {
	return &windowsDriver{}
}

func (d *windowsDriver) loop(cmdCh chan winCmd, done chan struct{}) {
	defer close(done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	for cmd := range cmdCh {
		var err error
		if cmd.flags != 0 {
			r1, _, callErr := procSetThreadExecutionState.Call(cmd.flags)
			if r1 == 0 {
				if callErr != nil && !errors.Is(callErr, syscall.Errno(0)) {
					err = fmt.Errorf("SetThreadExecutionState: %w", callErr)
				} else {
					err = fmt.Errorf("SetThreadExecutionState returned 0")
				}
			}
		}
		if cmd.reply != nil {
			cmd.reply <- err
		}
		if cmd.quit {
			return
		}
	}
}

func (d *windowsDriver) sendLocked(flags uintptr, quit bool) error {
	reply := make(chan error, 1)
	d.cmdCh <- winCmd{flags: flags, quit: quit, reply: reply}
	return <-reply
}

func (d *windowsDriver) stopLocked() error {
	if !d.started {
		return nil
	}
	err := d.sendLocked(esContinuous, true)
	<-d.done
	d.started = false
	d.cmdCh = nil
	d.done = nil
	return err
}

func (d *windowsDriver) Enable() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	if !d.started {
		d.cmdCh = make(chan winCmd)
		d.done = make(chan struct{})
		d.started = true
		go d.loop(d.cmdCh, d.done)
	}
	return d.sendLocked(esContinuous|esSystemRequired, false)
}

func (d *windowsDriver) Disable() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || !d.started {
		return nil
	}
	return d.stopLocked()
}

func (d *windowsDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.stopLocked()
}
