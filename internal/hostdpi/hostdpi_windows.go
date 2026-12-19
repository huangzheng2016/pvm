//go:build windows

package hostdpi

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32DLL                      = windows.NewLazySystemDLL("user32.dll")
	shcoreDLL                      = windows.NewLazySystemDLL("shcore.dll")
	procSetThreadDpiAwarenessCtx   = user32DLL.NewProc("SetThreadDpiAwarenessContext")
	procMonitorFromPoint           = user32DLL.NewProc("MonitorFromPoint")
	procGetDpiForSystem            = user32DLL.NewProc("GetDpiForSystem")
	procGetDpiForMonitor           = shcoreDLL.NewProc("GetDpiForMonitor")
)

// DisplayScale returns the primary monitor's effective scale factor on Windows.
// It temporarily raises thread DPI awareness to Per-Monitor Aware V2 so an
// unmanifested console binary (pvm.exe) reads the true DPI rather than 96.
func DisplayScale() float64 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (DPI_AWARENESS_CONTEXT)-4
	if procSetThreadDpiAwarenessCtx.Find() == nil {
		if prev, _, _ := procSetThreadDpiAwarenessCtx.Call(^uintptr(3)); prev != 0 {
			defer procSetThreadDpiAwarenessCtx.Call(prev)
		}
	}

	if procMonitorFromPoint.Find() == nil && procGetDpiForMonitor.Find() == nil {
		// POINT{0, 0} packed into a single 64-bit register; MONITOR_DEFAULTTOPRIMARY = 1.
		hmon, _, _ := procMonitorFromPoint.Call(0, 1)
		if hmon != 0 {
			var dpiX, dpiY uint32
			// MDT_EFFECTIVE_DPI = 0
			hr, _, _ := procGetDpiForMonitor.Call(hmon, 0, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
			if hr == 0 && dpiX > 0 {
				return NormalizeScale(float64(dpiX) / 96.0)
			}
		}
	}

	if procGetDpiForSystem.Find() == nil {
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi > 0 {
			return NormalizeScale(float64(dpi) / 96.0)
		}
	}
	return 1
}
