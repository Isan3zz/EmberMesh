package procutil

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestStartInTreeAndKill(t *testing.T) {
	EnsureSelfFallbackJob()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Re-invoke the test binary itself in a helper sleep mode so the test is 100% portable.
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcutilSleepHelper$")
	cmd.Env = append(os.Environ(), "EMBERMESH_PROCUTIL_HELPER=1")

	pg, err := StartInTree(cmd)
	if err != nil {
		t.Fatalf("StartInTree failed: %v", err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- pg.Wait()
	}()

	time.Sleep(120 * time.Millisecond)
	if err := pg.Kill(); err != nil {
		t.Fatalf("Kill failed: %v", err)
	}

	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for killed process group to exit")
	}

	// Idempotent Wait() and MarkExited() must never panic (e.g. double-close on Unix).
	_ = pg.Wait()
	pg.MarkExited()
}

func TestKillWithoutWaitDoesNotBlockTwoSeconds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcutilSleepHelper$")
	cmd.Env = append(os.Environ(), "EMBERMESH_PROCUTIL_HELPER=1")

	pg, err := StartInTree(cmd)
	if err != nil {
		t.Fatalf("StartInTree failed: %v", err)
	}
	time.Sleep(80 * time.Millisecond)

	start := time.Now()
	if err := pg.Kill(); err != nil {
		t.Fatalf("Kill failed: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed >= 1500*time.Millisecond {
		t.Fatalf("Kill() without prior Wait() blocked too long: %v", elapsed)
	}
	_ = pg.Wait()
}

func TestScrubEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"openai_api_key=host-secret",
		"ANTHROPIC_BASE_URL=https://api.anthropic.com",
		"KEEP_ME=ok",
		"MALFORMED_NO_EQ",
	}
	got := ScrubEnv(base, []string{"OPENAI_API_KEY"}, map[string]string{
		"ANTHROPIC_BASE_URL": "http://127.0.0.1:17890/_s/s1",
		"NEW_VAR":            "123",
	})
	seen := make(map[string]string, len(got))
	for _, kv := range got {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				seen[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	if _, leaked := seen["openai_api_key"]; leaked {
		t.Fatalf("expected case-insensitive drop of openai_api_key, got %v", got)
	}
	if seen["KEEP_ME"] != "ok" || seen["PATH"] != "/usr/bin" {
		t.Fatalf("expected unrelated env vars preserved, got %v", got)
	}
	if seen["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:17890/_s/s1" || seen["NEW_VAR"] != "123" {
		t.Fatalf("expected overrides applied, got %v", got)
	}
}

func TestProcutilSleepHelper(t *testing.T) {
	if os.Getenv("EMBERMESH_PROCUTIL_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}
