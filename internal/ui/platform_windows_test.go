//go:build windows

package ui

import (
	"sync"
	"testing"
)

// TestFindAppWindowDoesNotLeakCallbacks exceeds Go's fixed 2000-slot Windows
// syscall.NewCallback table to prove repeated window lookups never leak callbacks.
func TestFindAppWindowDoesNotLeakCallbacks(t *testing.T) {
	cachedAppHWND.Store(0)
	const iterations = 2500
	for i := 0; i < iterations; i++ {
		_ = findAppWindow("EmberMesh-NonExistent-Window-Title")
	}

	// Verify concurrent lookups remain synchronized and leak-free.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = findAppWindow("EmberMesh-NonExistent-Window-Title")
			}
		}()
	}
	wg.Wait()
}
