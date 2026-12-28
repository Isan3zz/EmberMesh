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
}

func TestProcutilSleepHelper(t *testing.T) {
	if os.Getenv("EMBERMESH_PROCUTIL_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
}
