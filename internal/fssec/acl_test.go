package fssec

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestrictDirAndFileToCurrentUser(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "secret-dir")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := RestrictDirToCurrentUser(sub); err != nil {
		t.Fatalf("RestrictDirToCurrentUser: %v", err)
	}

	f := filepath.Join(sub, "token.json")
	if err := os.WriteFile(f, []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := RestrictFileToCurrentUser(f); err != nil {
		t.Fatalf("RestrictFileToCurrentUser: %v", err)
	}
	got, err := os.ReadFile(f)
	if err != nil || string(got) != `{"ok":true}` {
		t.Fatalf("expected readable secret file after ACL restriction, got %q err=%v", string(got), err)
	}
}
