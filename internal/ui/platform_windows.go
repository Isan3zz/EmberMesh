//go:build windows

package ui

import (
	"math"
	"sync"
	"syscall"
	"unsafe"

	vapp "github.com/vivaui/viva/app"
)

var (
	modUser32 = syscall.NewLazyDLL("user32.dll")
	modKernel = syscall.NewLazyDLL("kernel32.dll")
	modShcore = syscall.NewLazyDLL("shcore.dll")
	modDwmapi = syscall.NewLazyDLL("dwmapi.dll")

	procEnumWindows              = modUser32.NewProc("EnumWindows")
	procIsWindow                 = modUser32.NewProc("IsWindow")
	procGetWindowThreadProcessID = modUser32.NewProc("GetWindowThreadProcessId")
	procGetWindowLongPtrW        = modUser32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW        = modUser32.NewProc("SetWindowLongPtrW")
	procSetWindowPos             = modUser32.NewProc("SetWindowPos")
	procGetWindowTextW           = modUser32.NewProc("GetWindowTextW")
	procGetCursorPos             = modUser32.NewProc("GetCursorPos")
	procMonitorFromPoint         = modUser32.NewProc("MonitorFromPoint")
	procMonitorFromWindow        = modUser32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW          = modUser32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow          = modUser32.NewProc("GetDpiForWindow")
	procReleaseCapture           = modUser32.NewProc("ReleaseCapture")
	procSendMessageW             = modUser32.NewProc("SendMessageW")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")
	procGetCurrentProcessID      = modKernel.NewProc("GetCurrentProcessId")
	procGetDpiForMonitor         = modShcore.NewProc("GetDpiForMonitor")
	procDwmSetWindowAttribute    = modDwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	gwlExStyle              = ^uintptr(19) // -20
	wsExToolWindow          = 0x00000080
	wsExAppWindow           = 0x00040000
	swpNoSize               = 0x0001
	swpNoMove               = 0x0002
	swpNoZOrder             = 0x0004
	swpNoActivate           = 0x0010
	swpFrameChanged         = 0x0020
	wmNCLButtonDown         = 0x00A1
	htCaption               = 2
	monitorDefaultToNearest = 2
	mdtEffectiveDpi         = 0
	dwmwaCornerPreference   = 33
	dwmwcpRound             = 2
)

type winPoint struct {
	X, Y int32
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winMonitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

type enumWindowQuery struct {
	selfPID       uintptr
	expectedTitle string
	matched       uintptr
	fallback      uintptr
}

var (
	// enumWindowsCB is allocated once for the process lifetime so repeated EnumWindows calls
	// never exhaust Go's fixed 2000-slot Windows callback table.
	enumWindowsCB   = syscall.NewCallback(enumWindowsProc)
	enumMu          sync.Mutex
	activeEnumQuery enumWindowQuery
	cachedHWNDs     = make(map[string]uintptr)
)

func enumWindowsProc(hwnd, _ uintptr) uintptr {
	var pid uint32
	_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if uintptr(pid) != activeEnumQuery.selfPID {
		return 1
	}
	var buf [128]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n > 0 {
		title := syscall.UTF16ToString(buf[:n])
		if title == activeEnumQuery.expectedTitle {
			activeEnumQuery.matched = hwnd
			return 0
		}
		if activeEnumQuery.expectedTitle == "" && activeEnumQuery.fallback == 0 {
			activeEnumQuery.fallback = hwnd
		}
	}
	return 1
}

func windowTitleEquals(hwnd uintptr, expectedTitle string) bool {
	var buf [128]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return false
	}
	return syscall.UTF16ToString(buf[:n]) == expectedTitle
}

func findAppWindow(expectedTitle string) uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()

	if cached := cachedHWNDs[expectedTitle]; cached != 0 {
		if valid, _, _ := procIsWindow.Call(cached); valid != 0 {
			if expectedTitle == "" || windowTitleEquals(cached, expectedTitle) {
				return cached
			}
		}
		delete(cachedHWNDs, expectedTitle)
	}

	selfPID, _, _ := procGetCurrentProcessID.Call()
	activeEnumQuery = enumWindowQuery{
		selfPID:       selfPID,
		expectedTitle: expectedTitle,
	}
	_, _, _ = procEnumWindows.Call(enumWindowsCB, 0)
	matched := activeEnumQuery.matched
	fallback := activeEnumQuery.fallback
	activeEnumQuery = enumWindowQuery{}

	if matched != 0 {
		cachedHWNDs[expectedTitle] = matched
		return matched
	}
	if expectedTitle == "" {
		return fallback
	}
	return 0
}

// applyPlatformAccessoryPolicy hides the frameless popover from the Windows taskbar & Alt+Tab
// while enabling native Windows 11 hardware-rounded corners and DWM shadow.
func applyPlatformAccessoryPolicy(windowTitle string) {
	hwnd := findAppWindow(windowTitle)
	if hwnd == 0 {
		return
	}
	exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
	nextStyle := (exStyle | wsExToolWindow) &^ wsExAppWindow
	if nextStyle != exStyle {
		_, _, _ = procSetWindowLongPtrW.Call(hwnd, gwlExStyle, nextStyle)
		_, _, _ = procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
	}
	if procDwmSetWindowAttribute.Find() == nil {
		pref := uint32(dwmwcpRound)
		_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaCornerPreference, uintptr(unsafe.Pointer(&pref)), unsafe.Sizeof(pref))
	}
}

// focusPlatformWindow brings the tray popover to the foreground cleanly on Windows.
func focusPlatformWindow(windowTitle string) {
	if hwnd := findAppWindow(windowTitle); hwnd != 0 {
		_, _, _ = procSetForegroundWindow.Call(hwnd)
	}
}

// startPlatformWindowDrag hands an active pointer drag on a frameless drag bar directly to
// the native Windows DWM caption move loop for zero-latency multi-DPI dragging.
func startPlatformWindowDrag(windowTitle string) bool {
	hwnd := findAppWindow(windowTitle)
	if hwnd == 0 {
		return false
	}
	_, _, _ = procReleaseCapture.Call()
	_, _, _ = procSendMessageW.Call(hwnd, wmNCLButtonDown, htCaption, 0)
	return true
}

func monitorFromPoint(pt winPoint) uintptr {
	ptVal := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
	hmon, _, _ := procMonitorFromPoint.Call(ptVal, monitorDefaultToNearest)
	return hmon
}

func monitorInfoByHandle(hmon uintptr) (winMonitorInfo, bool) {
	if hmon == 0 {
		return winMonitorInfo{}, false
	}
	var info winMonitorInfo
	info.Size = uint32(unsafe.Sizeof(info))
	r, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return winMonitorInfo{}, false
	}
	return info, true
}

func monitorScale(hmon, hwnd uintptr, preferWindowDPI bool) float64 {
	if preferWindowDPI && hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi > 0 {
			return float64(dpi) / 96.0
		}
	}
	if hmon != 0 && procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		hr, _, _ := procGetDpiForMonitor.Call(hmon, mdtEffectiveDpi, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
		if hr == 0 && dpiX > 0 {
			return float64(dpiX) / 96.0
		}
	}
	if !preferWindowDPI && hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi > 0 {
			return float64(dpi) / 96.0
		}
	}
	return 1.0
}

func physicalWorkAreaToLogical(work winRect, scale float64) (workX, workY, workW, workH int) {
	if scale <= 0 {
		scale = 1.0
	}
	workX = int(math.Round(float64(work.Left) / scale))
	workY = int(math.Round(float64(work.Top) / scale))
	workW = int(math.Round(float64(work.Right-work.Left) / scale))
	workH = int(math.Round(float64(work.Bottom-work.Top) / scale))
	return workX, workY, workW, workH
}

func projectLogicalPointToPhysical(logicalX, logicalY int, scale float64) winPoint {
	if scale <= 0 {
		scale = 1.0
	}
	return winPoint{
		X: int32(math.Round(float64(logicalX) * scale)),
		Y: int32(math.Round(float64(logicalY) * scale)),
	}
}

func clampLogicalRectToPhysicalWorkArea(curLogicalX, curLogicalY, winW, winH int, work winRect, scale float64, margin int) (int, int) {
	workX, workY, workW, workH := physicalWorkAreaToLogical(work, scale)
	if workW <= 0 || workH <= 0 {
		return curLogicalX, curLogicalY
	}
	return clampBox(curLogicalX, curLogicalY, winW, winH, workX, workY, workW, workH, margin)
}

func windowMonitorWorkArea(hwnd uintptr) (work winRect, scale float64, ok bool) {
	if hwnd == 0 {
		return winRect{}, 1.0, false
	}
	hmon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
	info, ok := monitorInfoByHandle(hmon)
	if !ok {
		return winRect{}, 1.0, false
	}
	return info.Work, monitorScale(hmon, hwnd, true), true
}

func pointMonitorWorkArea(pt winPoint) (work winRect, scale float64, ok bool) {
	hmon := monitorFromPoint(pt)
	info, ok := monitorInfoByHandle(hmon)
	if !ok {
		return winRect{}, 1.0, false
	}
	return info.Work, monitorScale(hmon, 0, false), true
}

func monitorLogicalWorkArea(pt winPoint, windowTitle string) (workX, workY, workW, workH, curX, curY int, mon winRect, scale float64, ok bool) {
	hmon := monitorFromPoint(pt)
	info, ok := monitorInfoByHandle(hmon)
	if !ok {
		return 0, 0, 0, 0, 0, 0, winRect{}, 1, false
	}

	scale = monitorScale(hmon, findAppWindow(windowTitle), false)
	workX, workY, workW, workH = physicalWorkAreaToLogical(info.Work, scale)
	curX = int(math.Round(float64(pt.X) / scale))
	curY = int(math.Round(float64(pt.Y) / scale))
	return workX, workY, workW, workH, curX, curY, info.Monitor, scale, true
}

// computeTrayPopoverPosition calculates logical screen coordinates anchored near the cursor / system tray.
func computeTrayPopoverPosition(winW, winH int, windowTitle string) (x, y int, ok bool) {
	var pt winPoint
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return 0, 0, false
	}
	workX, workY, workW, workH, curX, curY, mon, scale, ok := monitorLogicalWorkArea(pt, windowTitle)
	if !ok || workW <= 0 || workH <= 0 {
		return 0, 0, false
	}

	const margin = 6
	monTop := int(math.Round(float64(mon.Top) / scale))
	monLeft := int(math.Round(float64(mon.Left) / scale))

	// Center horizontally on cursor, then clamp to work area.
	x = curX - winW/2
	if workX > monLeft && curX < workX+48 {
		// Left-docked taskbar
		x = workX + margin
		y = curY - winH/2
	} else if workY > monTop && curY < workY+48 {
		// Top-docked taskbar
		y = workY + margin
	} else {
		// Standard bottom-docked (or right-docked / auto-hide) taskbar: place right above bottom work edge
		y = workY + workH - winH - margin
	}

	x, y = clampBox(x, y, winW, winH, workX, workY, workW, workH, margin)
	return x, y, true
}

func clampWindowWithResolver(
	curLogicalX, curLogicalY, winW, winH int,
	windowMonitor func() (winRect, float64, bool),
	pointMonitor func(winPoint) (winRect, float64, bool),
) (int, int) {
	// Prefer querying the window's own monitor and DPI directly so mixed-DPI multi-monitor
	// setups never misproject the window's coordinates using the cursor monitor's scale.
	if windowMonitor != nil {
		if work, scale, ok := windowMonitor(); ok {
			return clampLogicalRectToPhysicalWorkArea(curLogicalX, curLogicalY, winW, winH, work, scale, 6)
		}
	}

	if pointMonitor == nil {
		return curLogicalX, curLogicalY
	}
	probe := winPoint{
		X: int32(curLogicalX + 16),
		Y: int32(curLogicalY + 16),
	}
	work, scale, ok := pointMonitor(probe)
	if !ok {
		return curLogicalX, curLogicalY
	}
	if math.Abs(scale-1.0) > 1e-6 {
		scaledProbe := projectLogicalPointToPhysical(curLogicalX+16, curLogicalY+16, scale)
		if sWork, sScale, sOK := pointMonitor(scaledProbe); sOK {
			work, scale = sWork, sScale
		}
	}
	return clampLogicalRectToPhysicalWorkArea(curLogicalX, curLogicalY, winW, winH, work, scale, 6)
}

// clampWindowToWorkArea keeps an expanded window (e.g. 292x72 -> 380x560) strictly inside the monitor's work area.
func clampWindowToWorkArea(curLogicalX, curLogicalY, winW, winH int, windowTitle string) (x, y int) {
	return clampWindowWithResolver(
		curLogicalX, curLogicalY, winW, winH,
		func() (winRect, float64, bool) {
			return windowMonitorWorkArea(findAppWindow(windowTitle))
		},
		pointMonitorWorkArea,
	)
}

func clampBox(x, y, w, h, workX, workY, workW, workH, margin int) (int, int) {
	if x+w > workX+workW-margin {
		x = workX + workW - w - margin
	}
	if y+h > workY+workH-margin {
		y = workY + workH - h - margin
	}
	if x < workX+margin {
		x = workX + margin
	}
	if y < workY+margin {
		y = workY + margin
	}
	return x, y
}

// isLightTraySurface reports whether the Windows taskbar/system tray uses a light background.
// Windows controls taskbar appearance independently via SystemUsesLightTheme (unlike app windows
// which read AppsUseLightTheme).
func isLightTraySurface() bool {
	if light, ok := readWindowsPersonalizeDWORD("SystemUsesLightTheme"); ok {
		return light
	}
	return vapp.SystemAppearance() == vapp.AppearanceLight
}

func readWindowsPersonalizeDWORD(valueName string) (bool, bool) {
	subkey, err := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`)
	if err != nil {
		return false, false
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subkey, 0, syscall.KEY_READ, &key); err != nil {
		return false, false
	}
	defer func() { _ = syscall.RegCloseKey(key) }()

	name, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return false, false
	}
	var typ uint32
	var val uint32
	size := uint32(unsafe.Sizeof(val))
	if err := syscall.RegQueryValueEx(key, name, nil, &typ, (*byte)(unsafe.Pointer(&val)), &size); err != nil {
		return false, false
	}
	if typ != syscall.REG_DWORD || size < 4 {
		return false, false
	}
	return val != 0, true
}
