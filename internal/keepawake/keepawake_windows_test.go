//go:build windows

package keepawake

import "testing"

func TestWindowsDriverLazyStartAndRelease(t *testing.T) {
	mgr := NewManager()
	drv, ok := mgr.driver.(*windowsDriver)
	if !ok {
		t.Fatalf("expected *windowsDriver, got %T", mgr.driver)
	}

	drv.mu.Lock()
	startedInitially := drv.started
	drv.mu.Unlock()
	if startedInitially {
		t.Fatal("windowsDriver must NOT spawn worker goroutine before first Enable()")
	}

	// Disable before Enable must remain unstarted and succeed.
	if err := drv.Disable(); err != nil {
		t.Fatalf("Disable before Enable failed: %v", err)
	}
	drv.mu.Lock()
	startedAfterDisable := drv.started
	drv.mu.Unlock()
	if startedAfterDisable {
		t.Fatal("windowsDriver must remain unstarted after Disable() no-op")
	}

	// First Enable lazily starts worker.
	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("SetEnabled(true) failed: %v", err)
	}
	drv.mu.Lock()
	startedAfterEnable := drv.started
	drv.mu.Unlock()
	if !startedAfterEnable {
		t.Fatal("windowsDriver should be started after Enable()")
	}

	// Disable releases OS-locked worker cleanly.
	if err := mgr.SetEnabled(false); err != nil {
		t.Fatalf("SetEnabled(false) failed: %v", err)
	}
	drv.mu.Lock()
	startedAfterSecondDisable := drv.started
	drv.mu.Unlock()
	if startedAfterSecondDisable {
		t.Fatal("windowsDriver should release worker goroutine after Disable()")
	}

	// Re-enable works and Close shuts down worker cleanly and idempotently.
	if err := mgr.SetEnabled(true); err != nil {
		t.Fatalf("re-enable SetEnabled(true) failed: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("idempotent direct Close failed: %v", err)
	}
	if err := drv.Disable(); err != nil {
		t.Fatalf("direct Disable after Close failed: %v", err)
	}
	drv.mu.Lock()
	stillStarted := drv.started
	isClosed := drv.closed
	drv.mu.Unlock()
	if stillStarted || !isClosed {
		t.Fatalf("expected closed & stopped windowsDriver, got started=%v closed=%v", stillStarted, isClosed)
	}
}

func TestWindowsDriverCloseWithoutEnableNeverStarts(t *testing.T) {
	drv := newPlatformDriver().(*windowsDriver)
	if err := drv.Close(); err != nil {
		t.Fatalf("Close without Enable failed: %v", err)
	}
	if err := drv.Close(); err != nil {
		t.Fatalf("second Close without Enable failed: %v", err)
	}
	if err := drv.Enable(); err != nil {
		t.Fatalf("Enable after Close should be no-op, got: %v", err)
	}
	drv.mu.Lock()
	started := drv.started
	drv.mu.Unlock()
	if started {
		t.Fatal("windowsDriver must never start when closed without Enable")
	}
}
