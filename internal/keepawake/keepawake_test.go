package keepawake

import (
	"errors"
	"testing"
)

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

func TestManagerCloseWithoutEnable(t *testing.T) {
	mgr := NewManager()
	if mgr.Enabled() {
		t.Fatal("expected new manager to start disabled")
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close without Enable failed: %v", err)
	}
	// Idempotent Close
	if err := mgr.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	// Post-Close SetEnabled calls must be safe no-ops.
	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("SetEnabled(true) after Close failed: %v", err)
	}
	if mgr.Enabled() {
		t.Fatal("expected manager to remain disabled after Close")
	}
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("SetEnabled(false) after Close failed: %v", err)
	}
}

func TestManagerIdempotentDisableReEnableAndClose(t *testing.T) {
	mgr := NewManager()

	// Repeated Disable before any Enable must be safe no-ops.
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("initial SetEnabled(false) failed: %v", err)
	}
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("second initial SetEnabled(false) failed: %v", err)
	}

	// Enable -> Disable -> Disable -> Enable -> Close -> Close
	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("first SetEnabled(true) failed: %v", err)
	}
	if !mgr.Enabled() {
		t.Fatal("expected enabled after first SetEnabled(true)")
	}
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("SetEnabled(false) failed: %v", err)
	}
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("idempotent SetEnabled(false) failed: %v", err)
	}
	if mgr.Enabled() {
		t.Fatal("expected disabled after SetEnabled(false)")
	}

	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("re-enable SetEnabled(true) failed: %v", err)
	}
	if !mgr.Enabled() {
		t.Fatal("expected enabled after re-enable")
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if mgr.Enabled() {
		t.Fatal("expected disabled after Close")
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("idempotent Close failed: %v", err)
	}
}

type fakeDriver struct {
	enableErr    error
	enableCalls  int
	disableCalls int
	closeCalls   int
}

func (f *fakeDriver) Enable() error {
	f.enableCalls++
	return f.enableErr
}

func (f *fakeDriver) Disable() error {
	f.disableCalls++
	return nil
}

func (f *fakeDriver) Close() error {
	f.closeCalls++
	return nil
}

func TestManagerEnableErrorLeavesDisabled(t *testing.T) {
	wantErr := errors.New("systemd-inhibit not found")
	drv := &fakeDriver{enableErr: wantErr}
	mgr := &Manager{driver: drv}

	err := mgr.SetEnabled(true)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected error %v, got %v", wantErr, err)
	}
	if mgr.Enabled() {
		t.Fatal("Manager.Enabled() must stay false when driver.Enable() fails")
	}
	if drv.enableCalls != 1 || drv.disableCalls != 0 {
		t.Fatalf("unexpected driver calls: enable=%d disable=%d", drv.enableCalls, drv.disableCalls)
	}
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("SetEnabled(false) failed: %v", err)
	}
	if drv.disableCalls != 0 {
		t.Fatalf("expected no Disable call when already disabled, got %d", drv.disableCalls)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if drv.closeCalls != 1 {
		t.Fatalf("expected 1 Close call, got %d", drv.closeCalls)
	}
}
