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

func TestClampWindowWithResolverMixedDPIMultiMonitor(t *testing.T) {
	t.Run("window on 100pct secondary while cursor would be on 200pct primary", func(t *testing.T) {
		secondaryWork := winRect{Left: 3840, Top: 0, Right: 5760, Bottom: 1040}
		pointCalled := false
		x, y := clampWindowWithResolver(
			5400, 960, FullWindowWidth, FullWindowHeight,
			func() (winRect, float64, bool) {
				return secondaryWork, 1.0, true
			},
			func(winPoint) (winRect, float64, bool) {
				pointCalled = true
				return winRect{Left: 0, Top: 0, Right: 3840, Bottom: 2080}, 2.0, true
			},
		)
		if pointCalled {
			t.Fatal("expected MonitorFromWindow path to be used without falling back to point monitor")
		}
		// Right edge = 5760 - 6 - 380 = 5374; bottom edge = 1040 - 6 - 560 = 474
		if x != 5374 || y != 474 {
			t.Fatalf("expected (5374, 474), got (%d, %d)", x, y)
		}
	})

	t.Run("window on 150pct secondary to the right of 100pct primary", func(t *testing.T) {
		secondaryWork := winRect{Left: 1920, Top: 0, Right: 5760, Bottom: 2100}
		// Logical work area at 1.5x: X=1280, Y=0, W=2560, H=1400 (right=3840, bottom=1400)
		x, y := clampWindowWithResolver(
			3440, 1280, FullWindowWidth, FullWindowHeight,
			func() (winRect, float64, bool) {
				return secondaryWork, 1.5, true
			},
			nil,
		)
		// 3440 + 380 = 3820 <= 3834 (keep X=3440); 1280 + 560 > 1394 -> Y = 1394 - 560 = 834
		if x != 3440 || y != 834 {
			t.Fatalf("expected (3440, 834), got (%d, %d)", x, y)
		}
	})

	t.Run("window on 200pct primary monitor", func(t *testing.T) {
		primaryWork := winRect{Left: 0, Top: 0, Right: 3840, Bottom: 2080}
		// Logical work area at 2.0x: X=0, Y=0, W=1920, H=1040
		x, y := clampWindowWithResolver(
			1600, 950, FullWindowWidth, FullWindowHeight,
			func() (winRect, float64, bool) {
				return primaryWork, 2.0, true
			},
			nil,
		)
		// Right = 1920 - 6 - 380 = 1534; Bottom = 1040 - 6 - 560 = 474
		if x != 1534 || y != 474 {
			t.Fatalf("expected (1534, 474), got (%d, %d)", x, y)
		}
	})

	t.Run("window on negative-origin left monitor", func(t *testing.T) {
		leftWork := winRect{Left: -1920, Top: 0, Right: 0, Bottom: 1040}
		x, y := clampWindowWithResolver(
			-200, 960, FullWindowWidth, FullWindowHeight,
			func() (winRect, float64, bool) {
				return leftWork, 1.0, true
			},
			nil,
		)
		// Right = 0 - 6 - 380 = -386; Bottom = 1040 - 6 - 560 = 474
		if x != -386 || y != 474 {
			t.Fatalf("expected (-386, 474), got (%d, %d)", x, y)
		}
	})

	t.Run("fallback without HWND probes and re-projects by target monitor DPI", func(t *testing.T) {
		primaryWork := winRect{Left: 0, Top: 0, Right: 3840, Bottom: 2080}
		var probed []winPoint
		x, y := clampWindowWithResolver(
			1600, 950, FullWindowWidth, FullWindowHeight,
			func() (winRect, float64, bool) {
				return winRect{}, 1.0, false
			},
			func(pt winPoint) (winRect, float64, bool) {
				probed = append(probed, pt)
				return primaryWork, 2.0, true
			},
		)
		if len(probed) != 2 {
			t.Fatalf("expected initial probe plus 2.0x re-projection probe, got %d probes: %+v", len(probed), probed)
		}
		if probed[0] != (winPoint{X: 1616, Y: 966}) {
			t.Fatalf("unexpected initial probe: %+v", probed[0])
		}
		if probed[1] != (winPoint{X: 3232, Y: 1932}) {
			t.Fatalf("unexpected scaled probe: %+v", probed[1])
		}
		if x != 1534 || y != 474 {
			t.Fatalf("expected (1534, 474), got (%d, %d)", x, y)
		}
	})
}
