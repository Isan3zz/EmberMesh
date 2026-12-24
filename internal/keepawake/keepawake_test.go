package keepawake

import "testing"

func TestManagerLifecycle(t *testing.T) {
	mgr := NewManager()
	defer func() {
		if err := mgr.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
	}()

	if mgr.Enabled() {
		t.Fatal("expected keepawake to start disabled")
	}
	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("SetEnabled(true) failed: %v", err)
	}
	if !mgr.Enabled() {
		t.Fatal("expected keepawake to be enabled")
	}
	// Idempotent enable
	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("second SetEnabled(true) failed: %v", err)
	}
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("SetEnabled(false) failed: %v", err)
	}
	if mgr.Enabled() {
		t.Fatal("expected keepawake to be disabled")
	}
}
