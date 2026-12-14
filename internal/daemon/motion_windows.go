//go:build windows

package daemon

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSystemParametersInfo = windows.NewLazySystemDLL("user32.dll").NewProc("SystemParametersInfoW")

// spiGetClientAreaAnimation is SPI_GETCLIENTAREAANIMATION: Windows'
// Settings > Accessibility > Visual effects > Animation effects.
const spiGetClientAreaAnimation = 0x1042

// hostReducedMotion reports whether Windows has animation effects off.
func hostReducedMotion() bool {
	var on int32
	if r, _, _ := procSystemParametersInfo.Call(spiGetClientAreaAnimation, 0, uintptr(unsafe.Pointer(&on)), 0); r == 0 {
		return false
	}
	return on == 0
}
