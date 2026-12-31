package pty

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	gopty "github.com/aymanbagabas/go-pty"

	"embermesh/internal/workbench/procutil"
)

// Options configures a cross-platform pure-Go PTY shell session (Windows ConPTY / Unix PTY).
type Options struct {
	WorkDir          string
	Cols             int
	Rows             int
	Shell            string
	Args             []string
	InjectSessionEnv bool
	GatewayBaseURL   string
	SessionID        string
	GatewayToken     string
	ExtraEnv         map[string]string
}

// Session wraps a running PTY master and shell subprocess tree.
type Session struct {
	ptmx gopty.Pty
	cmd  *gopty.Cmd
	pg   *procutil.ProcessGroup

	waitOnce sync.Once
	waitDone chan struct{}
	waitErr  error

	mu     sync.Mutex
	closed bool
}

// DetectShell selects the best native shell available on the host OS.
func DetectShell() (string, []string) {
	if runtime.GOOS == "windows" {
		for _, candidate := range []string{"pwsh.exe", "powershell.exe", "cmd.exe"} {
			if p, err := exec.LookPath(candidate); err == nil {
				if strings.EqualFold(candidate, "cmd.exe") {
					return p, nil
				}
				return p, []string{"-NoLogo"}
			}
		}
		return "cmd.exe", nil
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		return sh, []string{"-l"}
	}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "/bin/sh", nil
}

// Start spawns a new pure-Go PTY session (Windows ConPTY or Unix PTY, CGO_ENABLED=0).
func Start(ctx context.Context, opts Options) (*Session, error) {
	cols := opts.Cols
	rows := opts.Rows
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 24
	}

	ptmx, err := gopty.New()
	if err != nil {
		return nil, fmt.Errorf("pty.New: %w", err)
	}
	if err := ptmx.Resize(cols, rows); err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("pty.Resize: %w", err)
	}

	shell := strings.TrimSpace(opts.Shell)
	args := opts.Args
	if shell == "" {
		shell, args = DetectShell()
	}
	if resolved, lookErr := exec.LookPath(shell); lookErr == nil {
		shell = resolved
	}

	cmd := ptmx.CommandContext(ctx, shell, args...)
	if strings.TrimSpace(opts.WorkDir) != "" {
		cmd.Dir = opts.WorkDir
	}

	overrides := map[string]string{
		"TERM":      "xterm-256color",
		"COLORTERM": "truecolor",
	}
	var dropKeys []string
	if opts.InjectSessionEnv && opts.GatewayBaseURL != "" && opts.SessionID != "" {
		// Drop host provider keys so embedded terminal agents cannot leak to host credentials.
		dropKeys = []string{
			"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN",
			"OPENAI_API_KEY", "OPENAI_BASE_URL",
			"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL",
		}
		// Use ~term suffix so gateway shares thread routing policy while isolating terminal attribution!
		termBase := strings.TrimRight(opts.GatewayBaseURL, "/") + "/_s/" + opts.SessionID + "~term"
		overrides["ANTHROPIC_BASE_URL"] = termBase
		overrides["ANTHROPIC_AUTH_TOKEN"] = opts.GatewayToken
		overrides["OPENAI_BASE_URL"] = termBase + "/v1"
		overrides["OPENAI_API_KEY"] = opts.GatewayToken
		overrides["GOOGLE_GEMINI_BASE_URL"] = termBase
		overrides["GEMINI_API_KEY"] = opts.GatewayToken
		overrides["EMBERMESH_SESSION_ID"] = opts.SessionID
	}
	for k, v := range opts.ExtraEnv {
		overrides[k] = v
	}
	cmd.Env = procutil.ScrubEnv(os.Environ(), dropKeys, overrides)
	procutil.PreparePTYCmd(&cmd.SysProcAttr)

	var pgPtr atomic.Pointer[procutil.ProcessGroup]
	cmd.Cancel = func() error {
		if pg := pgPtr.Load(); pg != nil {
			return pg.Kill()
		}
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}

	if err := cmd.Start(); err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("pty cmd.Start(%s): %w", shell, err)
	}

	pg, err := procutil.AttachProcessTree(cmd.Process.Pid)
	if err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = ptmx.Close()
		_ = cmd.Wait()
		return nil, fmt.Errorf("pty attach process tree: %w", err)
	}
	pgPtr.Store(pg)

	s := &Session{
		ptmx:     ptmx,
		cmd:      cmd,
		pg:       pg,
		waitDone: make(chan struct{}),
	}
	go s.reap()
	return s, nil
}

func (s *Session) reap() {
	s.waitOnce.Do(func() {
		if s.cmd != nil {
			s.waitErr = s.cmd.Wait()
		}
		if s.pg != nil {
			s.pg.MarkExited()
		}
		close(s.waitDone)
	})
}

func (s *Session) Read(p []byte) (int, error) {
	return s.ptmx.Read(p)
}

func (s *Session) Write(p []byte) (int, error) {
	return s.ptmx.Write(p)
}

func (s *Session) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	return s.ptmx.Resize(cols, rows)
}

func (s *Session) Wait() error {
	if s == nil || s.waitDone == nil {
		return nil
	}
	<-s.waitDone
	return s.waitErr
}

func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	if runtime.GOOS == "windows" {
		var killErr error
		if s.pg != nil {
			killErr = s.pg.Kill()
		} else if s.cmd != nil && s.cmd.Process != nil {
			killErr = s.cmd.Process.Kill()
		}
		closeErr := s.ptmx.Close()
		if closeErr != nil {
			return closeErr
		}
		return killErr
	}

	// On Unix, closing the PTY master first sends SIGHUP to the session foreground group,
	// then pg.Kill() terminates the entire process group (-pgid) so no descendants escape.
	closeErr := s.ptmx.Close()
	var killErr error
	if s.pg != nil {
		killErr = s.pg.Kill()
	} else if s.cmd != nil && s.cmd.Process != nil {
		killErr = s.cmd.Process.Kill()
	}
	if closeErr != nil {
		return closeErr
	}
	return killErr
}
