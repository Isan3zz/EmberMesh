//go:build windows

package ui

import (
	"sync"
	"testing"
)

// TestFindAppWindowDoesNotLeakCallbacks exceeds Go's fixed 2000-slot Windows
// syscall.NewCallback table to prove repeated window lookups never leak callbacks.
func TestFindAppWindowDoesNotLeakCallbacks(t *testing.T) {
	enumMu.Lock()
	clear(cachedHWNDs)
	enumMu.Unlock()

	const iterations = 2500
	for i := 0; i < iterations; i++ {
		if hwnd := findAppWindow("EmberMesh-NonExistent-Window-Title"); hwnd != 0 {
			t.Fatalf("expected 0 for non-existent title (no cross-window fallback), got 0x%x", hwnd)
		}
	}

	// Verify concurrent lookups remain synchronized and leak-free.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if hwnd := findAppWindow("EmberMesh-NonExistent-Window-Title"); hwnd != 0 {
					t.Errorf("expected 0 for non-existent title, got 0x%x", hwnd)
				}
			}
		}()
	}
	wg.Wait()
}
