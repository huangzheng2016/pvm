package desktop

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/shellenv"
)

// system is what the app asks of the desktop itself, apart from pvm.
type system struct {
	// openTerminal runs pvm with args in a new terminal window, in dir
	// when it is set.
	openTerminal  func(dir string, args []string) error
	openFolder    func(path string) error
	appAtLogin    func() (bool, error)
	setAppAtLogin func(on bool) error
	// daemonAtLogin is whether `pvm daemon install` registered its login service.
	daemonAtLogin func() (bool, error)
	// daemonTaskOld is whether that service predates autostart, and so
	// starts no VMs at login.
	daemonTaskOld func() bool
	// explorerMenu reports/toggles the Windows Explorer "Create PVM workspace"
	// context menu entry under HKCU\Software\Classes.
	explorerMenu    func() (bool, error)
	setExplorerMenu func(on bool) error
	// launchInstaller launches a verified installer (Windows) or reveals it
	// in the file manager (macOS/Linux).
	launchInstaller func(kind, path string) error
}

func daemonServiceAtLogin(p *paths.Paths) (bool, error) {
	st, err := daemon.ServiceAtLogin(p)
	if err != nil {
		return false, err
	}
	return st != daemon.ServiceNone, nil
}

func daemonServiceOld(p *paths.Paths) bool {
	st, err := daemon.ServiceAtLogin(p)
	return err == nil && st == daemon.ServiceOld
}

func nativeTitlebar(goos string) string {
	switch goos {
	case "darwin":
		return "inset"
	case "linux":
		return "system"
	default:
		return ""
	}
}

func appMenuLabel(goos string) string {
	switch goos {
	case "darwin":
		return "Applications"
	case "linux":
		return "Applications menu"
	default:
		return "Start menu"
	}
}

func hostXpraAvailable() bool {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	// pvmRunner gives pvm the login shell's cached PATH; look for xpra in
	// the same PATH so the preflight agrees with `pvm app`. A client of
	// the wrong release line still passes here and `pvm app` names it.
	return xpraAvailable(runtime.GOOS, exeDir, os.Getenv, os.Stat, shellenv.LookPath)
}

// xpraAvailable reports whether a host Xpra client is installed, without
// running it.
func xpraAvailable(goos, exeDir string, getenv func(string) string, stat func(string) (os.FileInfo, error), lookPath func(string) (string, error)) bool {
	exists := func(p string) bool {
		_, err := stat(p)
		return p != "" && err == nil
	}
	if p := getenv("PVM_XPRA"); exists(p) {
		return true
	}
	switch goos {
	case "darwin":
		return exists("/Applications/Xpra.app")
	case "windows":
		if exeDir != "" && exists(filepath.Join(exeDir, "xpra", "Xpra.exe")) {
			return true
		}
		for _, env := range []string{"ProgramFiles", "ProgramW6432"} {
			if d := getenv(env); d != "" && exists(filepath.Join(d, "Xpra", "Xpra.exe")) {
				return true
			}
		}
		return false
	default:
		_, err := lookPath("xpra")
		return err == nil
	}
}
