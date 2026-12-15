//go:build desktop && windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	syswin "golang.org/x/sys/windows"
)

// appID is pvm Desktop's AppUserModelID. Without one, Windows ties the
// window to the shortcut that started it: started from an app shortcut
// (pvm-desktop.exe --launch, with the app's icon), the taskbar button
// showed that app's icon instead of pvm Desktop's. With it, the window is
// pvm Desktop's wherever it was started from, and a shortcut that names
// the same ID (the Start menu's and a taskbar pin, set by
// stampShortcuts) shares its taskbar button.
const appID = "pvm.Desktop"

var (
	shell32                                     = syswin.NewLazySystemDLL("shell32.dll")
	procSetCurrentProcessExplicitAppUserModelID = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	procSHGetPropertyStoreFromParsingName       = shell32.NewProc("SHGetPropertyStoreFromParsingName")
)

// setAppID must run before the first window is made.
func setAppID() error {
	id, err := syswin.UTF16PtrFromString(appID)
	if err != nil {
		return err
	}
	if hr, _, _ := procSetCurrentProcessExplicitAppUserModelID.Call(uintptr(unsafe.Pointer(id))); hr != 0 {
		return fmt.Errorf("SetCurrentProcessExplicitAppUserModelID: %#x", hr)
	}
	return nil
}

// stampShortcuts gives the plain shortcuts of this pvm-desktop.exe, the
// installer's Start menu one and taskbar pins, pvm Desktop's
// AppUserModelID, so that a pinned button and the running window are one
// button. App shortcuts (--launch) are left as they are. The installers
// cannot write the property themselves (NSIS has no way, and wixl writes
// no MsiShortcutProperty), so pvm Desktop does at each start; a failure
// only costs a second taskbar button, so it is not reported.
func stampShortcuts(exe string) {
	var dirs []string
	if d, err := syswin.KnownFolderPath(syswin.FOLDERID_Programs, 0); err == nil {
		dirs = append(dirs, d)
	}
	if d, err := syswin.KnownFolderPath(syswin.FOLDERID_RoamingAppData, 0); err == nil {
		dirs = append(dirs, filepath.Join(d, `Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar`))
	}
	for _, dir := range dirs {
		names, err := filepath.Glob(filepath.Join(dir, "*.lnk"))
		if err != nil {
			continue
		}
		for _, path := range names {
			l, err := (links{}).Read(path)
			if err != nil || !strings.EqualFold(filepath.Clean(l.Target), filepath.Clean(exe)) || strings.TrimSpace(l.Args) != "" {
				continue
			}
			_ = setLinkAppID(path)
		}
	}
}

// IPropertyStore and PKEY_AppUserModel_ID
var (
	iidPropertyStore   = ole.NewGUID("{886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99}")
	pkeyAppUserModelID = struct {
		fmtid ole.GUID
		pid   uint32
	}{*ole.NewGUID("{9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3}"), 5}
)

const (
	gpsReadWrite = 0x2
	vtLPWSTR     = 31
)

type propertyStoreVtbl struct {
	QueryInterface, AddRef, Release     uintptr
	GetCount, GetAt, GetValue, SetValue uintptr
	Commit                              uintptr
}

// propVariant is a PROPVARIANT holding a VT_LPWSTR.
type propVariant struct {
	vt         uint16
	r1, r2, r3 uint16
	val        *uint16
	pad        uintptr
}

// setLinkAppID writes System.AppUserModel.ID into the shortcut at path,
// unless it already has it.
func setLinkAppID(path string) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
			var oe *ole.OleError
			if !errors.As(err, &oe) || oe.Code() != 1 {
				done <- err
				return
			}
		}
		defer ole.CoUninitialize()
		p, err := syswin.UTF16PtrFromString(path)
		if err != nil {
			done <- err
			return
		}
		var store *struct{ vtbl *propertyStoreVtbl }
		if hr, _, _ := procSHGetPropertyStoreFromParsingName.Call(uintptr(unsafe.Pointer(p)), 0, gpsReadWrite,
			uintptr(unsafe.Pointer(iidPropertyStore)), uintptr(unsafe.Pointer(&store))); hr != 0 {
			done <- fmt.Errorf("SHGetPropertyStoreFromParsingName: %#x", hr)
			return
		}
		defer syscallN(store.vtbl.Release, uintptr(unsafe.Pointer(store)))
		var cur propVariant
		if hr := syscallN(store.vtbl.GetValue, uintptr(unsafe.Pointer(store)), uintptr(unsafe.Pointer(&pkeyAppUserModelID)), uintptr(unsafe.Pointer(&cur))); hr == 0 && cur.vt == vtLPWSTR && cur.val != nil {
			have := syswin.UTF16PtrToString(cur.val)
			ole.CoTaskMemFree(uintptr(unsafe.Pointer(cur.val)))
			if have == appID {
				done <- nil
				return
			}
		}
		id, _ := syswin.UTF16PtrFromString(appID)
		v := propVariant{vt: vtLPWSTR, val: id}
		if hr := syscallN(store.vtbl.SetValue, uintptr(unsafe.Pointer(store)), uintptr(unsafe.Pointer(&pkeyAppUserModelID)), uintptr(unsafe.Pointer(&v))); hr != 0 {
			done <- fmt.Errorf("IPropertyStore.SetValue: %#x", hr)
			return
		}
		if hr := syscallN(store.vtbl.Commit, uintptr(unsafe.Pointer(store))); hr != 0 {
			done <- fmt.Errorf("IPropertyStore.Commit: %#x", hr)
			return
		}
		done <- nil
	}()
	return <-done
}

func syscallN(fn uintptr, args ...uintptr) uintptr {
	ret, _, _ := syscall.SyscallN(fn, args...)
	return ret
}

// linkAppID reads System.AppUserModel.ID from the shortcut at path.
func linkAppID(path string) (string, error) {
	done := make(chan struct {
		id  string
		err error
	}, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
		defer ole.CoUninitialize()
		p, _ := syswin.UTF16PtrFromString(path)
		var store *struct{ vtbl *propertyStoreVtbl }
		if hr, _, _ := procSHGetPropertyStoreFromParsingName.Call(uintptr(unsafe.Pointer(p)), 0, 0,
			uintptr(unsafe.Pointer(iidPropertyStore)), uintptr(unsafe.Pointer(&store))); hr != 0 {
			done <- struct {
				id  string
				err error
			}{"", fmt.Errorf("SHGetPropertyStoreFromParsingName: %#x", hr)}
			return
		}
		defer syscallN(store.vtbl.Release, uintptr(unsafe.Pointer(store)))
		var cur propVariant
		id := ""
		if hr := syscallN(store.vtbl.GetValue, uintptr(unsafe.Pointer(store)), uintptr(unsafe.Pointer(&pkeyAppUserModelID)), uintptr(unsafe.Pointer(&cur))); hr == 0 && cur.vt == vtLPWSTR && cur.val != nil {
			id = syswin.UTF16PtrToString(cur.val)
			ole.CoTaskMemFree(uintptr(unsafe.Pointer(cur.val)))
		}
		done <- struct {
			id  string
			err error
		}{id, nil}
	}()
	r := <-done
	return r.id, r.err
}
