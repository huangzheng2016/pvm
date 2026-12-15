//go:build linux

package daemon

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func currentUsername() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return strconv.Itoa(os.Getuid())
}

// checkUserBus locates the systemd user bus for sessions such as `ssh host
// cmd` or su that did not inherit XDG_RUNTIME_DIR.
func checkUserBus(getenv func(string) string, stat func(string) (os.FileInfo, error), uid int, username string) (string, error) {
	if getenv("WSL_DISTRO_NAME") != "" {
		if _, err := stat("/run/systemd/system"); err != nil {
			return "", fmt.Errorf("WSL2 is not running systemd: set [boot] systemd=true in /etc/wsl.conf, run `wsl --shutdown`, reopen WSL, then retry `pvm daemon install`")
		}
	}
	if dir := getenv("XDG_RUNTIME_DIR"); dir != "" {
		if _, err := stat(filepath.Join(dir, "bus")); err != nil {
			return "", fmt.Errorf("no systemd user bus at %s/bus: log in over ssh or a console session, or run `sudo loginctl enable-linger %s`, then retry", dir, username)
		}
		return dir, nil
	}
	dir := fmt.Sprintf("/run/user/%d", uid)
	if _, err := stat(filepath.Join(dir, "bus")); err != nil {
		return "", fmt.Errorf("no systemd user session (%s/bus is missing): log in over ssh or a console session, or run `sudo loginctl enable-linger %s`, then retry", dir, username)
	}
	return dir, nil
}

// systemdEscape quotes a value inside a double-quoted unit directive;
// percent signs are doubled so systemd does not expand them as specifiers.
func systemdEscape(s string) string {
	s = strings.NewReplacer("\r", "", "\n", "").Replace(s)
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)
	return r.Replace(s)
}

func systemdUnescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		b.WriteByte(s[i])
	}
	return strings.ReplaceAll(b.String(), "%%", "%")
}

// unitFirstArg extracts the first value token of a unit directive such as
// ExecStart= or Environment=.
func unitFirstArg(line string) string {
	_, val, _ := strings.Cut(strings.TrimSpace(line), "=")
	s := strings.TrimSpace(val)
	s = strings.TrimLeft(s, "-@:+!")
	if s == "" {
		return ""
	}
	if s[0] != '"' && s[0] != '\'' {
		if i := strings.IndexAny(s, " \t"); i >= 0 {
			s = s[:i]
		}
		return systemdUnescape(s)
	}
	quote := s[0]
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == quote {
			return systemdUnescape(s[1:i])
		}
	}
	return ""
}

func linuxUnit(exe, pathEnv, pvmHome string) string {
	pvmHomeLine := ""
	if pvmHome != "" {
		pvmHomeLine = fmt.Sprintf("Environment=\"PVM_HOME=%s\"\n", systemdEscape(pvmHome))
	}
	return fmt.Sprintf(`[Unit]
Description=pvm daemon

[Service]
ExecStart="%s" daemon run --at-login
Environment="PATH=%s"
%sRestart=on-failure

[Install]
WantedBy=default.target
`, systemdEscape(exe), systemdEscape(pathEnv), pvmHomeLine)
}

func warnIfNoLinger(w io.Writer, run func(name string, args ...string) ([]byte, error), username string) {
	out, err := run("loginctl", "show-user", username, "-p", "Linger", "--value")
	if err != nil || strings.TrimSpace(string(out)) != "yes" {
		fmt.Fprintf(w, "warning: after logout systemd will stop user services and running VMs for %s; run: sudo loginctl enable-linger %s\n", username, username)
	}
}

func ServiceInstall(p *paths.Paths) error {
	username := currentUsername()
	runtimeDir, err := checkUserBus(os.Getenv, os.Stat, os.Getuid(), username)
	if err != nil {
		return err
	}
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		if err := os.Setenv("XDG_RUNTIME_DIR", runtimeDir); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pvmHome, err := servicePVMHomeEnv()
	if err != nil {
		return err
	}
	unit := linuxUnit(exe, servicePathEnv(home), pvmHome)
	path := filepath.Join(dir, "pvm.service")
	if err := fsutil.AtomicWrite(path, []byte(unit), 0o644); err != nil {
		return err
	}
	if out, err := exec.Command("systemctl", "--user", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("daemon-reload: %v\n%s", err, out)
	}
	if out, err := exec.Command("systemctl", "--user", "enable", "--now", "pvm.service").CombinedOutput(); err != nil {
		return fmt.Errorf("enable: %v\n%s", err, out)
	}
	warnIfNoLinger(os.Stderr, func(name string, args ...string) ([]byte, error) {
		return exec.Command(name, args...).Output()
	}, username)
	return nil
}

// ServiceAtLogin reports the user unit: ServiceNone when there is none,
// ServiceOld when it predates autostart, else ServiceCurrent.
func ServiceAtLogin(p *paths.Paths) (ServiceState, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return ServiceNone, err
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "pvm.service"))
	if os.IsNotExist(err) {
		return ServiceNone, nil
	} else if err != nil {
		return ServiceNone, err
	}
	return serviceState(string(b)), nil
}

func ServiceUninstall(p *paths.Paths) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exec.Command("systemctl", "--user", "disable", "--now", "pvm.service").Run()
	return os.Remove(filepath.Join(home, ".config", "systemd", "user", "pvm.service"))
}

// RefreshLoginService rewrites a user unit that predates autostart on disk
// and reloads systemd, keeping the unit's program and leaving the running
// daemon alone.
func RefreshLoginService(p *paths.Paths) (bool, error) {
	if os.Getenv("PVM_HOME") != "" {
		return false, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	path := filepath.Join(home, ".config", "systemd", "user", "pvm.service")
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	def := string(b)
	if serviceState(def) != ServiceOld {
		return false, nil
	}
	exe, pathEnv := "", ""
	for _, line := range strings.Split(def, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "ExecStart=") {
			exe = unitFirstArg(l)
		} else if strings.HasPrefix(l, "Environment=") {
			if v := unitFirstArg(l); strings.HasPrefix(v, "PATH=") {
				pathEnv = strings.TrimPrefix(v, "PATH=")
			}
		}
	}
	if exe == "" {
		return false, fmt.Errorf("the user service %s names no program; run `pvm daemon install`", path)
	}
	if pathEnv == "" {
		pathEnv = servicePathEnv(home)
	}
	if err := fsutil.AtomicWrite(path, []byte(linuxUnit(exe, pathEnv, "")), 0o644); err != nil {
		return false, err
	}
	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	return true, nil
}

func servicePVMHomeEnv() (string, error) {
	if env := os.Getenv("PVM_HOME"); env != "" {
		return paths.NormalizeHome(env)
	}
	return "", nil
}
