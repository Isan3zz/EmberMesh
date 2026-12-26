package pty

import (
	"context"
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
