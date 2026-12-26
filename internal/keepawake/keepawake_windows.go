//go:build windows

package keepawake

import (
	"errors"
	"fmt"
	"runtime"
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
// Windows execution state flags are scoped per OS thread.
type windowsDriver struct {
	cmdCh chan winCmd
}

func newPlatformDriver() platformDriver {
	d := &windowsDriver{
		cmdCh: make(chan winCmd),
	}
	go d.loop()
	return d
}

func (d *windowsDriver) loop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	for cmd := range d.cmdCh {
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

func (d *windowsDriver) send(flags uintptr, quit bool) error {
	reply := make(chan error, 1)
	d.cmdCh <- winCmd{flags: flags, quit: quit, reply: reply}
	return <-reply
}

func (d *windowsDriver) Enable() error {
	return d.send(esContinuous|esSystemRequired, false)
}

func (d *windowsDriver) Disable() error {
	return d.send(esContinuous, false)
}

func (d *windowsDriver) Close() error {
	return d.send(esContinuous, true)
}
