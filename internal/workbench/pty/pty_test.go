package pty

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPTYSpawnAndSessionEnvInjection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	var shell string
	var args []string
	if runtime.GOOS == "windows" {
		shell = "cmd.exe"
		args = []string{"/C", "echo EMBER=%ANTHROPIC_BASE_URL%"}
	} else {
		shell = "/bin/sh"
		args = []string{"-c", "echo EMBER=$ANTHROPIC_BASE_URL"}
	}

	sess, err := Start(ctx, Options{
		WorkDir:          t.TempDir(),
		Cols:             80,
		Rows:             20,
		Shell:            shell,
		Args:             args,
		InjectSessionEnv: true,
		GatewayBaseURL:   "http://127.0.0.1:17890",
		SessionID:        "sess_pty_1",
		GatewayToken:     "tok_pty_1",
	})
	if err != nil {
		t.Fatalf("pty.Start failed: %v", err)
	}
	defer func() { _ = sess.Close() }()

	outCh := make(chan string, 1)
	go func() {
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, rErr := sess.Read(buf)
			if n > 0 {
				b.Write(buf[:n])
				if strings.Contains(b.String(), "/_s/sess_pty_1~term") {
					outCh <- b.String()
					return
				}
			}
			if rErr != nil {
				outCh <- b.String()
				return
			}
		}
	}()

	select {
	case out := <-outCh:
		if !strings.Contains(out, "/_s/sess_pty_1~term") {
			t.Fatalf("expected ~term gateway URL in PTY env output, got %q", out)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for PTY output")
	}
}

func runPTYGrandchildHelper(readyPath string) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 2
	}
	defer func() { _ = ln.Close() }()

	tmp := readyPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(ln.Addr().String()), 0o600); err != nil {
		return 3
	}
	if err := os.Rename(tmp, readyPath); err != nil {
		return 4
	}

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	time.Sleep(30 * time.Second)
	return 0
}

func TestPTYGrandchildHelper(t *testing.T) {
	readyPath := os.Getenv("EMBERMESH_PTY_READY_FILE")
	if readyPath == "" {
		return
	}
	os.Exit(runPTYGrandchildHelper(readyPath))
}

func TestPTYParentSleepHelper(t *testing.T) {
	if os.Getenv("EMBERMESH_PTY_PARENT_SLEEP") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestPTYCloseTerminatesProcessTree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	dir := t.TempDir()
	readyFile := filepath.Join(dir, "grandchild.addr")

	var shell string
	var args []string
	if runtime.GOOS == "windows" {
		scriptPath := filepath.Join(dir, "spawn.cmd")
		script := "@echo off\r\n" +
			"start /B \"\" \"" + os.Args[0] + "\" -test.run=TestPTYGrandchildHelper\r\n" +
			"\"" + os.Args[0] + "\" -test.run=TestPTYParentSleepHelper\r\n"
		if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
		shell = "cmd.exe"
		args = []string{"/C", scriptPath}
	} else {
		shell = "/bin/sh"
		args = []string{"-c", `"` + os.Args[0] + `" -test.run=^TestPTYGrandchildHelper$ & "` + os.Args[0] + `" -test.run=^TestPTYParentSleepHelper$`}
	}

	sess, err := Start(ctx, Options{
		WorkDir: dir,
		Cols:    80,
		Rows:    20,
		Shell:   shell,
		Args:    args,
		ExtraEnv: map[string]string{
			"EMBERMESH_PTY_READY_FILE":   readyFile,
			"EMBERMESH_PTY_PARENT_SLEEP": "1",
		},
	})
	if err != nil {
		t.Fatalf("pty.Start failed: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// Drain PTY output in background so shell never stalls on output buffers.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, rErr := sess.Read(buf); rErr != nil {
				return
			}
		}
	}()

	// Wait for the grandchild process to bind its local probe listener.
	var addr string
	waitDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(waitDeadline) {
		if raw, err := os.ReadFile(readyFile); err == nil && strings.TrimSpace(string(raw)) != "" {
			addr = strings.TrimSpace(string(raw))
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if addr == "" {
		t.Fatal("timed out waiting for PTY grandchild helper to start")
	}

	conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("expected grandchild listener %s to be reachable before Close: %v", addr, err)
	}
	_ = conn.Close()

	// Closing the PTY session must atomically terminate the entire process tree (including grandchild).
	if err := sess.Close(); err != nil {
		t.Fatalf("sess.Close failed: %v", err)
	}

	killDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(killDeadline) {
		c, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr != nil {
			return // Grandchild terminated!
		}
		_ = c.Close()
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("grandchild process at %s survived PTY Close()!", addr)
}
