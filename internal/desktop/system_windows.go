//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/huangzheng2016/pvm/internal/paths"
)

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue    = "pvm-desktop"
	windowsTerm = "wt.exe"
)

func hostSystem(p *paths.Paths) system {
	return system{
		openTerminal:    openTerminal,
		openFolder:      openFolder,
		appAtLogin:      appAtLogin,
		setAppAtLogin:   setAppAtLogin,
		daemonAtLogin:   func() (bool, error) { return daemonServiceAtLogin(p) },
		daemonTaskOld:   func() bool { return daemonServiceOld(p) },
		explorerMenu:    explorerMenu,
		setExplorerMenu: setExplorerMenu,
		launchInstaller: launchWindowsInstaller,
	}
}

// terminalArgv is the Windows Terminal command line that runs argv in
// dir, when it is set. Windows Terminal splits its arguments at every
// ";" without a backslash before it, also inside a quoted one, so a
// folder or an argument with a ";" would start another command.
func terminalArgv(terminal, dir string, argv []string) []string {
	wt := []string{terminal}
	if dir != "" {
		wt = append(wt, "-d", dir)
	}
	wt = append(wt, argv...)
	for i := 1; i < len(wt); i++ {
		wt[i] = strings.ReplaceAll(wt[i], ";", `\;`)
	}
	return wt
}

// explorerLine is the command line that opens path in Explorer. Explorer
// splits its own command line at "," and "=", as in /select,path, unless
// the path is quoted; a Windows path holds no double quote.
func explorerLine(explorer, path string) string {
	return `"` + explorer + `" "` + path + `"`
}

// spawn starts a process that outlives the app. It calls CreateProcess
// itself because os/exec always hands the child its own standard
// handles: a console program started that way would see the null device
// instead of its new console, and `pvm ssh` would not be interactive.
func spawn(dir string, argv []string, flags uint32) error {
	return spawnLine(dir, windows.ComposeCommandLine(argv), flags)
}

// spawnLine takes the command line as the program will read it.
func spawnLine(dir, commandLine string, flags uint32) error {
	if err := createProcess(dir, commandLine, flags|windows.CREATE_BREAKAWAY_FROM_JOB); err == nil {
		return nil
	}
	// The job the app runs in may not allow breakaway; without it, closing
	// the GUI would let the job kill the daemon or terminal it started.
	return createProcess(dir, commandLine, flags)
}

func createProcess(dir, commandLine string, flags uint32) error {
	line, err := windows.UTF16PtrFromString(commandLine)
	if err != nil {
		return err
	}
	var cwd *uint16
	if dir != "" {
		if cwd, err = windows.UTF16PtrFromString(dir); err != nil {
			return err
		}
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	// the program is a full path, so nothing is searched for
	if err := windows.CreateProcess(nil, line, nil, nil, false, flags, nil, cwd, &si, &pi); err != nil {
		return fmt.Errorf("start %s: %w", commandLine, err)
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}

// openTerminal prefers Windows Terminal and falls back to a console
// window of the command itself.
func openTerminal(dir string, args []string) error {
	pvm, err := pvmPath()
	if err != nil {
		return err
	}
	argv := append([]string{pvm}, args...)
	terminal, err := exec.LookPath(windowsTerm)
	if err != nil {
		return spawn(dir, argv, windows.CREATE_NEW_CONSOLE)
	}
	return spawn("", terminalArgv(terminal, dir, argv), 0)
}

func openFolder(path string) error {
	if fi, err := os.Stat(path); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", path)
	}
	// by its full path: a bare name is looked up in the app's current
	// directory before the Windows directory
	windir, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	return spawnLine("", explorerLine(filepath.Join(windir, "explorer.exe"), path), 0)
}

func appAtLogin() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func setAppAtLogin(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		if err := k.DeleteValue(runValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	return k.SetStringValue(runValue, `"`+exe+`"`)
}

var (
	pvmPrefsKey           = `Software\pvm`
	explorerMenuPrefValue = "ExplorerMenu"
	explorerMenuKeys      = []string{
		`Software\Classes\Directory\shell\pvm.workspace`,
		`Software\Classes\Directory\Background\shell\pvm.workspace`,
	}
)

func explorerMenu() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, explorerMenuKeys[0]+`\command`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	val, _, err := k.GetStringValue("")
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return err == nil && strings.TrimSpace(val) != "", err
}

func writeExplorerMenuPref(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, pvmPrefsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	val := "0"
	if on {
		val = "1"
	}
	return k.SetStringValue(explorerMenuPrefValue, val)
}

func setExplorerMenu(on bool) error {
	if err := writeExplorerMenuPref(on); err != nil {
		return err
	}
	if !on {
		for _, base := range explorerMenuKeys {
			_ = registry.DeleteKey(registry.CURRENT_USER, base+`\command`)
			if err := registry.DeleteKey(registry.CURRENT_USER, base); err != nil && !errors.Is(err, registry.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	// %V\. prevents drive roots like C:\ from escaping the closing quote.
	cmdLine := `"` + exe + `" --workspace "%V\."`
	icon := exe + ",0"
	for _, base := range explorerMenuKeys {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, base, registry.SET_VALUE)
		if err != nil {
			return err
		}
		if err := k.SetStringValue("", "Create PVM workspace"); err != nil {
			k.Close()
			return err
		}
		if err := k.SetStringValue("MUIVerb", "Create PVM workspace"); err != nil {
			k.Close()
			return err
		}
		if err := k.SetStringValue("Icon", icon); err != nil {
			k.Close()
			return err
		}
		k.Close()

		ck, _, err := registry.CreateKey(registry.CURRENT_USER, base+`\command`, registry.SET_VALUE)
		if err != nil {
			return err
		}
		if err := ck.SetStringValue("", cmdLine); err != nil {
			ck.Close()
			return err
		}
		ck.Close()
	}
	return nil
}

func launchWindowsInstaller(kind, path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	if kind == "msi" {
		sysdir, err := windows.GetSystemDirectory()
		if err != nil {
			return err
		}
		return spawn("", []string{filepath.Join(sysdir, "msiexec.exe"), "/i", path}, 0)
	}
	// Launch interactively (without /S) so pvm-running.ps1 runs in prompt mode
	// and can safely stop a running daemon/VMs before replacing binaries.
	return spawn("", []string{path}, 0)
}
