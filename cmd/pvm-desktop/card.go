//go:build desktop && windows

package main

import (
	"errors"
	"sync"
	"syscall"
	"unsafe"

	syswin "golang.org/x/sys/windows"

	"github.com/huangzheng2016/pvm/internal/desktop"
)

// card turns the window into a launch card with user32 itself: Wails v2
// has one window, its own calls activate it, and it places a window in
// physical pixels while sizing it in logical ones.
type card struct {
	mu    sync.Mutex
	hwnd  syswin.HWND
	on    bool
	saved windowPlacement
	// minSize sets the smallest size the window can be dragged to, in
	// logical pixels; a card is smaller than the window's own.
	minSize func(width, height int)
	// width and height are the window's own smallest size.
	width, height int
}

var _ desktop.CardWindow = (*card)(nil)

var (
	user32                 = syswin.NewLazySystemDLL("user32.dll")
	shcore                 = syswin.NewLazySystemDLL("shcore.dll")
	procGetWindowPlacement = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement = user32.NewProc("SetWindowPlacement")
	procSetWindowPos       = user32.NewProc("SetWindowPos")
	procShowWindow         = user32.NewProc("ShowWindow")
	procMonitorFromPoint   = user32.NewProc("MonitorFromPoint")
	procGetMonitorInfo     = user32.NewProc("GetMonitorInfoW")
	procGetCursorPos       = user32.NewProc("GetCursorPos")
	procSetForeground      = user32.NewProc("SetForegroundWindow")
	procGetForeground      = user32.NewProc("GetForegroundWindow")
	procGetDpiForMonitor   = shcore.NewProc("GetDpiForMonitor")
)

type point struct{ X, Y int32 }

type rect struct{ Left, Top, Right, Bottom int32 }

// windowPlacement is WINDOWPLACEMENT, 44 bytes.
type windowPlacement struct {
	Length  uint32
	Flags   uint32
	ShowCmd uint32
	MinPos  point
	MaxPos  point
	Normal  rect
}

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

const (
	swHide           = 0
	swShowNormal     = 1
	swShowMinimized  = 2
	swShowMaximized  = 3
	swShowNoActivate = 4
	swShowMinNoAct   = 7

	wpfRestoreToMaximized = 2

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoActivate   = 0x0010
	swpShowWindow   = 0x0040
	monitorNearest  = 2
	monitorPrimary  = 1
	mdtEffectiveDPI = 0
)

var (
	hwndTopmost   = ^uintptr(0)     // HWND_TOPMOST, -1
	hwndNoTopmost = ^uintptr(0) - 1 // HWND_NOTOPMOST, -2
)

// found is what findWindow saw; the callback is made once, as a process
// can make only so many.
var (
	found       syswin.HWND
	findWindows = syscall.NewCallback(func(h syswin.HWND, _ uintptr) uintptr {
		var pid uint32
		if _, err := syswin.GetWindowThreadProcessId(h, &pid); err != nil || pid != syswin.GetCurrentProcessId() {
			return 1
		}
		name := make([]uint16, 64)
		if n, err := syswin.GetClassName(h, &name[0], int32(len(name))); err == nil && syswin.UTF16ToString(name[:n]) == "wailsWindow" {
			found = h
			return 0
		}
		return 1
	})
)

// window is the app's own window, the Wails class in this process. It
// is found once: the app has the one window for as long as it runs.
func (c *card) window() (syswin.HWND, error) {
	if c.hwnd != 0 {
		return c.hwnd, nil
	}
	found = 0
	// EnumWindows reports the stop as an error
	_ = syswin.EnumWindows(findWindows, nil)
	if found == 0 {
		return 0, errors.New("the PVM Desktop window was not found")
	}
	c.hwnd = found
	return c.hwnd, nil
}

func call(p *syswin.LazyProc, args ...uintptr) error {
	if r, _, err := p.Call(args...); r == 0 {
		return err
	}
	return nil
}

// workArea is the work area of the monitor under the cursor, where the
// shortcut was opened, with that monitor's DPI.
func workArea() (rect, uint32, error) {
	var at point
	if err := call(procGetCursorPos, uintptr(unsafe.Pointer(&at))); err != nil {
		return rect{}, 0, err
	}
	mon, _, _ := procMonitorFromPoint.Call(uintptr(*(*int64)(unsafe.Pointer(&at))), monitorNearest)
	info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if err := call(procGetMonitorInfo, mon, uintptr(unsafe.Pointer(&info))); err != nil {
		return rect{}, 0, err
	}
	var dpiX, dpiY uint32
	if r, _, _ := procGetDpiForMonitor.Call(mon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY))); r != 0 || dpiX == 0 {
		dpiX = 96
	}
	return info.Work, dpiX, nil
}

// primaryWork is the work area of the primary monitor: placements are in
// workspace coordinates, which start at its corner.
func primaryWork() rect {
	mon, _, _ := procMonitorFromPoint.Call(0, monitorPrimary)
	info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	_ = call(procGetMonitorInfo, mon, uintptr(unsafe.Pointer(&info)))
	return info.Work
}

func (c *card) Card(width, height int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	hwnd, err := c.window()
	if err != nil {
		return err
	}
	work, dpi, err := workArea()
	if err != nil {
		return err
	}
	// the window the user is in keeps the focus, even where showing the
	// card makes it active: a restore from minimised may
	before, _, _ := procGetForeground.Call()
	defer func() {
		if now, _, _ := procGetForeground.Call(); now == uintptr(hwnd) && before != 0 && before != uintptr(hwnd) {
			procSetForeground.Call(before)
		}
	}()
	scale := func(n int) int32 { return int32(n * int(dpi) / 96) }
	w, h, margin := scale(width), scale(height), scale(12)
	r := rect{Right: work.Right - margin, Bottom: work.Bottom - margin}
	r.Left, r.Top = r.Right-w, r.Bottom-h
	if !c.on {
		c.saved = windowPlacement{Length: uint32(unsafe.Sizeof(windowPlacement{}))}
		if err := call(procGetWindowPlacement, uintptr(hwnd), uintptr(unsafe.Pointer(&c.saved))); err != nil {
			return err
		}
		c.minSize(1, 1)
		// out of a minimised or maximised window straight into the card,
		// without taking the focus
		p := c.saved
		p.Flags, p.ShowCmd = 0, swShowNoActivate
		base := primaryWork()
		p.Normal = rect{r.Left - base.Left, r.Top - base.Top, r.Right - base.Left, r.Bottom - base.Top}
		if err := call(procSetWindowPlacement, uintptr(hwnd), uintptr(unsafe.Pointer(&p))); err != nil {
			c.minSize(c.width, c.height)
			return err
		}
		c.on = true
	}
	return call(procSetWindowPos, uintptr(hwnd), hwndTopmost, uintptr(r.Left), uintptr(r.Top), uintptr(w), uintptr(h), swpNoActivate|swpShowWindow)
}

func (c *card) Uncard(show bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.on {
		return nil
	}
	hwnd, err := c.window()
	if err != nil {
		return err
	}
	c.on = false
	_ = call(procSetWindowPos, uintptr(hwnd), hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	// Wails resizes a window smaller than its new smallest size at once:
	// hidden, that does not show
	procShowWindow.Call(uintptr(hwnd), swHide)
	c.minSize(c.width, c.height)
	p := c.saved
	switch {
	case show && p.ShowCmd == swShowMinimized && p.Flags&wpfRestoreToMaximized != 0:
		p.ShowCmd = swShowMaximized
	case show && p.ShowCmd == swShowMinimized:
		p.ShowCmd = swShowNormal
	case show:
	case p.ShowCmd == swShowMinimized:
		p.ShowCmd = swShowMinNoAct
	case p.ShowCmd != swShowMaximized:
		p.ShowCmd = swShowNoActivate
	}
	if err := call(procSetWindowPlacement, uintptr(hwnd), uintptr(unsafe.Pointer(&p))); err != nil {
		return err
	}
	if show {
		// allowed: the click on the card was this process's input
		procSetForeground.Call(uintptr(hwnd))
	}
	return nil
}
