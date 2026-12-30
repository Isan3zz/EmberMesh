//go:build linux

package keepawake

import (
	"strings"
	"testing"
)

func TestLinuxDriverReturnsErrorWhenSystemdInhibitMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	mgr := NewManager()
	defer func() { _ = mgr.Close() }()

	err := mgr.SetEnabled(true)
	if err == nil {
		t.Fatal("expected error when systemd-inhibit is missing from PATH")
	}
	if !strings.Contains(err.Error(), "systemd-inhibit") {
		t.Fatalf("expected error mentioning systemd-inhibit, got: %v", err)
	}
	if mgr.Enabled() {
		t.Fatal("expected Manager.Enabled() to remain false when systemd-inhibit is missing")
	}
}
