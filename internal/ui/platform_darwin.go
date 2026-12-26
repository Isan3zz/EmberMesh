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

static void embermeshClampBox(int *x, int *y, int winW, int winH, NSRect vis, CGFloat primaryH) {
    int workX = (int)vis.origin.x;
    int workY = (int)(primaryH - (vis.origin.y + vis.size.height));
    int workW = (int)vis.size.width;
    int workH = (int)vis.size.height;
    int margin = 6;

    if (*x + winW > workX + workW - margin) *x = workX + workW - winW - margin;
    if (*y + winH > workY + workH - margin) *y = workY + workH - winH - margin;
    if (*x < workX + margin) *x = workX + margin;
    if (*y < workY + margin) *y = workY + margin;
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

    int workY = (int)(primaryH - (vis.origin.y + vis.size.height));
    int x = (int)mouse.x - winW / 2;
    int y = workY + 6;
    embermeshClampBox(&x, &y, winW, winH, vis, primaryH);
    *outX = x;
    *outY = y;
    return 1;
}

static int embermeshClampToVisibleFrame(int curX, int curY, int winW, int winH, int *outX, int *outY) {
    NSArray<NSScreen *> *screens = [NSScreen screens];
    NSScreen *primary = [screens firstObject];
    NSScreen *target = [NSScreen mainScreen];
    if (target == nil) {
        target = primary;
    }
    if (target == nil) {
        return 0;
    }
    CGFloat primaryH = primary ? [primary frame].size.height : [target frame].size.height;
    // Probe just inside the window's existing top-left corner (converted to Cocoa bottom-left Y)
    // so expanding a Mini HUD near the bottom edge stays on the same display.
    NSPoint probe = NSMakePoint((CGFloat)(curX + 16), primaryH - (CGFloat)(curY + 16));
    for (NSScreen *scr in screens) {
        if (NSPointInRect(probe, [scr frame])) {
            target = scr;
            break;
        }
    }
    int x = curX;
    int y = curY;
    embermeshClampBox(&x, &y, winW, winH, [target visibleFrame], primaryH);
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

func clampWindowToWorkArea(curLogicalX, curLogicalY, winW, winH int, _ string) (int, int) {
	var ox, oy C.int
	if C.embermeshClampToVisibleFrame(C.int(curLogicalX), C.int(curLogicalY), C.int(winW), C.int(winH), &ox, &oy) == 0 {
		return curLogicalX, curLogicalY
	}
	return int(ox), int(oy)
}

// isLightTraySurface returns false on macOS because AppKit template status icons
// automatically adapt to light and dark menu bars.
func isLightTraySurface() bool {
	return false
}
