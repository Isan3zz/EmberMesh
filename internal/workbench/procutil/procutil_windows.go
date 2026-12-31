//go:build windows

package procutil

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ntdll               = windows.NewLazySystemDLL("ntdll.dll")
	procNtResumeProcess = ntdll.NewProc("NtResumeProcess")

	selfJobOnce sync.Once
	selfJob     windows.Handle
)

// HideWindow configures cmd on Windows so background git/agent subprocesses never flash a console window.
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

// PreparePTYCmd sets CREATE_SUSPENDED on a Windows ConPTY child command so AttachProcessTree
// can bind it to a KILL_ON_JOB_CLOSE Job Object before it can spawn any descendants.
func PreparePTYCmd(attr **syscall.SysProcAttr) {
	if attr == nil {
		return
	}
	if *attr == nil {
		*attr = &syscall.SysProcAttr{}
	}
	(*attr).CreationFlags |= windows.CREATE_SUSPENDED
}

// EnsureSelfFallbackJob assigns the current process to a KILL_ON_JOB_CLOSE Job Object once,
// so even an abnormal crash of EmberMesh Studio atomically cleans up descendant agent/shell processes.
func EnsureSelfFallbackJob() {
	selfJobOnce.Do(func() {
		job, err := createKillOnCloseJob()
		if err != nil {
			return
		}
		if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
			_ = windows.CloseHandle(job)
			return
		}
		selfJob = job
	})
}

// SelfFallbackJobActive reports whether the process-wide fallback Job Object was installed.
func SelfFallbackJobActive() bool {
	return selfJob != 0
}

// ProcessGroup tracks an OS-managed subprocess tree on Windows via a dedicated Job Object.
type ProcessGroup struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	job    windows.Handle
	closed bool
}

// StartInTree launches cmd suspended (CREATE_SUSPENDED), binds it to a dedicated
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE Job Object to prevent grandchild escape races,
// and resumes execution via ntdll!NtResumeProcess.
func StartInTree(cmd *exec.Cmd) (*ProcessGroup, error) {
	if cmd == nil {
		return nil, fmt.Errorf("procutil: cmd is nil")
	}
	HideWindow(cmd)
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	job, err := attachSuspendedPID(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, err
	}

	return &ProcessGroup{
		cmd: cmd,
		job: job,
	}, nil
}

// AttachProcessTree binds a suspended Windows process (e.g. a ConPTY child started after
// PreparePTYCmd) to a dedicated JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE Job Object and resumes it.
func AttachProcessTree(pid int) (*ProcessGroup, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("procutil: invalid pid %d", pid)
	}
	job, err := attachSuspendedPID(pid)
	if err != nil {
		return nil, err
	}
	return &ProcessGroup{job: job}, nil
}

// MarkExited releases the Job Object once an externally waited root process exits,
// atomically terminating any lingering descendants.
func (g *ProcessGroup) MarkExited() {
	_ = g.Kill()
}

func attachSuspendedPID(pid int) (windows.Handle, error) {
	job, err := createKillOnCloseJob()
	if err != nil {
		return 0, err
	}

	procHandle, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME,
		false,
		uint32(pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("procutil: open process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(procHandle) }()

	if err := windows.AssignProcessToJobObject(job, procHandle); err != nil {
		_ = windows.TerminateProcess(procHandle, 1)
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("procutil: assign process to job: %w", err)
	}

	if r1, _, callErr := procNtResumeProcess.Call(uintptr(procHandle)); r1 != 0 {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("procutil: NtResumeProcess status=0x%x err=%w", r1, callErr)
	}
	return job, nil
}

// Kill atomically terminates the entire process tree by closing the Job Object handle.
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
	job := g.job
	g.job = 0
	g.mu.Unlock()

	if job != 0 {
		return windows.CloseHandle(job)
	}
	return nil
}

// Wait waits for the root subprocess to exit and releases the Job Object handle afterward.
func (g *ProcessGroup) Wait() error {
	if g == nil || g.cmd == nil {
		return nil
	}
	err := g.cmd.Wait()
	_ = g.Kill()
	return err
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("procutil: CreateJobObject: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("procutil: SetInformationJobObject: %w", err)
	}
	return job, nil
}
