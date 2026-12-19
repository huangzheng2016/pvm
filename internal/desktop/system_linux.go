//go:build linux

package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/shellenv"
)

func hostSystem(p *paths.Paths) system {
	return system{
		openTerminal:    openTerminal,
		openFolder:      openFolder,
		appAtLogin:      appAtLogin,
		setAppAtLogin:   setAppAtLogin,
		daemonAtLogin:   func() (bool, error) { return daemonServiceAtLogin(p) },
		daemonTaskOld:   func() bool { return daemonServiceOld(p) },
		explorerMenu:    func() (bool, error) { return false, nil },
		setExplorerMenu: func(bool) error { return errors.New("Windows Explorer integration is only supported on Windows") },
		launchInstaller: func(_, path string) error { return openFolder(filepath.Dir(path)) },
	}
}

func openFolder(path string) error {
	if fi, err := os.Stat(path); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", path)
	}
	for _, c := range [][]string{{"xdg-open", path}, {"gio", "open", path}} {
		if bin, err := shellenv.LookPath(c[0]); err == nil {
			return startDetached("", bin, c[1:])
		}
	}
	return errors.New("neither xdg-open nor gio was found to open a folder")
}

var terminalCandidates = []string{
	"xdg-terminal-exec", "ptyxis", "kgx", "gnome-terminal", "konsole", "xfce4-terminal", "xterm",
}

func openTerminal(dir string, args []string) error {
	pvm, err := pvmPath()
	if err != nil {
		return err
	}
	argv := append([]string{pvm}, args...)
	var names []string
	if term := strings.TrimSpace(os.Getenv("TERMINAL")); term != "" {
		names = append(names, term)
	}
	names = append(names, terminalCandidates...)
	for _, name := range names {
		bin, err := shellenv.LookPath(name)
		if err != nil {
			continue
		}
		return startDetached(dir, bin, terminalArgs(filepath.Base(bin), dir, argv))
	}
	return errors.New("no terminal emulator found; install gnome-terminal, konsole, ptyxis or xterm, or set TERMINAL")
}

// terminalArgs builds the arguments that open argv in dir in terminal.
func terminalArgs(terminal, dir string, argv []string) []string {
	var out []string
	switch terminal {
	case "xdg-terminal-exec":
		// takes the command directly and inherits the working directory
		return argv
	case "ptyxis":
		out = append(out, "--new-window")
		if dir != "" {
			out = append(out, "--working-directory="+dir)
		}
		return append(out, append([]string{"--"}, argv...)...)
	case "kgx", "gnome-terminal":
		if dir != "" {
			out = append(out, "--working-directory="+dir)
		}
		return append(out, append([]string{"--"}, argv...)...)
	case "konsole":
		if dir != "" {
			out = append(out, "--workdir", dir)
		}
		return append(out, append([]string{"-e"}, argv...)...)
	case "xfce4-terminal":
		if dir != "" {
			out = append(out, "--working-directory="+dir)
		}
		return append(out, append([]string{"-x"}, argv...)...)
	default:
		// xterm and most $TERMINAL values take -e and inherit the directory
		return append([]string{"-e"}, argv...)
	}
}

// startDetached starts a GUI helper in its own session so it outlives the
// app, and reaps it once it exits.
func startDetached(dir, bin string, args []string) error {
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devnull.Close()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = shellenv.Env()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, devnull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", bin, err)
	}
	go cmd.Wait()
	return nil
}

func autostartPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "autostart", "pvm-desktop.desktop"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "autostart", "pvm-desktop.desktop"), nil
}

func appAtLogin() (bool, error) {
	path, err := autostartPath()
	if err != nil {
		return false, err
	}
	return readAutostartEntry(path)
}

func setAppAtLogin(on bool) error {
	path, err := autostartPath()
	if err != nil {
		return err
	}
	if !on {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsutil.AtomicWrite(path, []byte(autostartEntry(exe)), 0o644)
}

// desktopEntryQuote quotes one argument of a Desktop Entry Exec key.
func desktopEntryQuote(arg string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`)
	return `"` + r.Replace(arg) + `"`
}

func autostartEntry(exe string) string {
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=PVM Desktop\n" +
		"Exec=" + desktopEntryQuote(exe) + "\n" +
		"Terminal=false\n" +
		"X-GNOME-Autostart-enabled=true\n"
}

func readAutostartEntry(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	enabled := false
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "Type":
			enabled = strings.TrimSpace(v) == "Application"
		case "Hidden", "X-GNOME-Autostart-enabled":
			if strings.EqualFold(strings.TrimSpace(v), "false") && k == "X-GNOME-Autostart-enabled" {
				return false, nil
			}
			if strings.EqualFold(strings.TrimSpace(v), "true") && k == "Hidden" {
				return false, nil
			}
		}
	}
	return enabled, nil
}
