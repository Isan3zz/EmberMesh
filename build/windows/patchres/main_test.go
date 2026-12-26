package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPatchExeFailsWhenIconMissingOrEmpty(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "dummy.exe")
	if err := os.WriteFile(exePath, []byte("not-a-pe"), 0o600); err != nil {
		t.Fatal(err)
	}

	missingIco := filepath.Join(dir, "does-not-exist.ico")
	if err := patchExe(exePath, missingIco); err == nil || !strings.Contains(err.Error(), "read icon") {
		t.Fatalf("expected read icon error for missing icon, got: %v", err)
	}

	emptyIco := filepath.Join(dir, "empty.ico")
	if err := os.WriteFile(emptyIco, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := patchExe(exePath, emptyIco); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Fatalf("expected empty icon error, got: %v", err)
	}

	missingExe := filepath.Join(dir, "missing.exe")
	if err := patchExe(missingExe, emptyIco); err == nil || !strings.Contains(err.Error(), "read exe") {
		t.Fatalf("expected read exe error, got: %v", err)
	}
}
