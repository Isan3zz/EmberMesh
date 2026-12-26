//go:build darwin && cgo

package ui

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static void embermeshApplyAccessoryPolicy(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [[NSApplication sharedApplication] setActivationPolicy:NSApplicationActivationPolicyAccessory];
    });
}

static int embermeshTrayPosition(int winW, int winH, int *outX, int *outY) {
    NSPoint mouse = [NSEvent mouseLocation];
    NSScreen *target = [NSScreen mainScreen];
    for (NSScreen *scr in [NSScreen screens]) {
        if (NSPointInRect(mouse, [scr frame])) {
            target = scr;
            break;
        }
    }
    if (target == nil) {
        return 0;
    }
    NSRect full = [target frame];
    NSRect vis = [target visibleFrame];
    // Convert Cocoa bottom-left screen coordinates into top-left logical coordinates.
    NSScreen *primary = [[NSScreen screens] firstObject];
    CGFloat primaryH = primary ? [primary frame].size.height : full.size.height;

    int workX = (int)vis.origin.x;
    int workY = (int)(primaryH - (vis.origin.y + vis.size.height));
    int workW = (int)vis.size.width;
    int workH = (int)vis.size.height;
    int curX = (int)mouse.x;

    int margin = 6;
    int x = curX - winW / 2;
    int y = workY + margin;
    if (x + winW > workX + workW - margin) x = workX + workW - winW - margin;
    if (y + winH > workY + workH - margin) y = workY + workH - winH - margin;
    if (x < workX + margin) x = workX + margin;
    if (y < workY + margin) y = workY + margin;
    *outX = x;
    *outY = y;
    return 1;
}
*/
import "C"

func applyPlatformAccessoryPolicy(_ string) {
	C.embermeshApplyAccessoryPolicy()
}

func focusPlatformWindow(_ string) {}

func startPlatformWindowDrag(_ string) bool {
	return false
}

func computeTrayPopoverPosition(winW, winH int, _ string) (x, y int, ok bool) {
	var cx, cy C.int
	if C.embermeshTrayPosition(C.int(winW), C.int(winH), &cx, &cy) == 0 {
		return 0, 0, false
	}
	return int(cx), int(cy), true
}

func clampWindowToWorkArea(curLogicalX, curLogicalY, _, _ int, _ string) (int, int) {
	return curLogicalX, curLogicalY
}
