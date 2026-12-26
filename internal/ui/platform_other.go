//go:build !windows && (!darwin || !cgo)

package ui

func applyPlatformAccessoryPolicy(_ string) {}

func focusPlatformWindow(_ string) {}

func startPlatformWindowDrag(_ string) bool {
	return false
}

func computeTrayPopoverPosition(_, _ int, _ string) (x, y int, ok bool) {
	return 0, 0, false
}

func clampWindowToWorkArea(curLogicalX, curLogicalY, _, _ int, _ string) (int, int) {
	return curLogicalX, curLogicalY
}
