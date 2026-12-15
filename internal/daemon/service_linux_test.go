//go:build linux

package daemon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestServiceLinuxUnitEscapesExecStart(t *testing.T) {
	exe := `/home/a b/bin\pvm "q" 100%`
	pathEnv := servicePathEnv("/home/a b")
	unit := linuxUnit(exe, pathEnv, "")
	want := `ExecStart="/home/a b/bin\\pvm \"q\" 100%%" daemon run --at-login`
	if !strings.Contains(unit, want) {
		t.Fatalf("unit missing %s:\n%s", want, unit)
	}
	if !strings.Contains(unit, `Environment="PATH=/home/a b/.local/bin:/usr/local/bin:/usr/bin:/bin"`) {
		t.Fatalf("unit missing PATH:\n%s", unit)
	}
	for _, line := range strings.Split(unit, "\n") {
		if strings.HasPrefix(line, "ExecStart=") {
			if got := unitFirstArg(line); got != exe {
				t.Fatalf("unitFirstArg = %q, want %q", got, exe)
			}
		}
	}
	if got := unitFirstArg(`ExecStart=/opt/pvm%20/bin/pvm daemon run`); got != "/opt/pvm%20/bin/pvm" {
		t.Fatalf("unquoted ExecStart = %q", got)
	}
	if got := unitFirstArg(`ExecStart=/opt/pvm%%bin/pvm daemon run`); got != "/opt/pvm%bin/pvm" {
		t.Fatalf("percent ExecStart = %q", got)
	}
}

func TestServiceLinuxUnitIncludesPVMHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PVM_HOME", "")
	if got, err := servicePVMHomeEnv(); err != nil || got != "" {
		t.Fatalf("unset PVM_HOME = %q, %v", got, err)
	}
	if unit := linuxUnit("/usr/bin/pvm", "/usr/bin", ""); strings.Contains(unit, "PVM_HOME") {
		t.Fatalf("unset PVM_HOME leaked into unit:\n%s", unit)
	}

	t.Setenv("PVM_HOME", `~/pvm "state" 100%`)
	want := filepath.Join(home, `pvm "state" 100%`)
	pvmHome, err := servicePVMHomeEnv()
	if err != nil || pvmHome != want {
		t.Fatalf("servicePVMHomeEnv = %q, %v; want %q", pvmHome, err, want)
	}
	unit := linuxUnit("/usr/bin/pvm", "/usr/bin", pvmHome)
	if !strings.Contains(unit, `Environment="PVM_HOME=`) || !strings.Contains(unit, `100%%"`) {
		t.Fatalf("unit missing escaped PVM_HOME:\n%s", unit)
	}
	found := false
	for _, line := range strings.Split(unit, "\n") {
		if strings.HasPrefix(line, "Environment=") {
			if got := unitFirstArg(line); got == "PVM_HOME="+want {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("PVM_HOME did not roundtrip through unit:\n%s", unit)
	}
}

func TestServiceLinuxCheckUserBus(t *testing.T) {
	missing := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	present := func(string) (os.FileInfo, error) { return nil, nil }
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if _, err := checkUserBus(env(map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}), missing, 1000, "dev"); err == nil || !strings.Contains(err.Error(), "/etc/wsl.conf") {
		t.Fatalf("WSL without systemd: %v", err)
	}
	if dir, err := checkUserBus(env(map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}), present, 1000, "dev"); err != nil || dir != "/run/user/1000" {
		t.Fatalf("WSL with systemd: %q %v", dir, err)
	}
	if _, err := checkUserBus(env(nil), missing, 1000, "dev"); err == nil || !strings.Contains(err.Error(), "enable-linger dev") {
		t.Fatalf("missing bus: %v", err)
	}
	if _, err := checkUserBus(env(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}), func(p string) (os.FileInfo, error) {
		if strings.HasSuffix(p, "/bus") {
			return nil, errors.New("missing")
		}
		return nil, nil
	}, 1000, "dev"); err == nil || !strings.Contains(err.Error(), "/run/user/1000/bus") {
		t.Fatalf("XDG_RUNTIME_DIR without bus: %v", err)
	}
}

func TestServiceLinuxWarnIfNoLinger(t *testing.T) {
	var buf bytes.Buffer
	warnIfNoLinger(&buf, func(string, ...string) ([]byte, error) { return []byte("no\n"), nil }, "dev")
	if !strings.Contains(buf.String(), "sudo loginctl enable-linger dev") {
		t.Fatalf("linger=no warning: %q", buf.String())
	}
	buf.Reset()
	warnIfNoLinger(&buf, func(string, ...string) ([]byte, error) { return []byte("yes\n"), nil }, "dev")
	if buf.Len() != 0 {
		t.Fatalf("linger=yes should not warn: %q", buf.String())
	}
	buf.Reset()
	warnIfNoLinger(&buf, func(string, ...string) ([]byte, error) { return nil, errors.New("no loginctl") }, "dev")
	if !strings.Contains(buf.String(), "enable-linger dev") {
		t.Fatalf("loginctl error warning: %q", buf.String())
	}
}

func TestServiceLinuxRefreshLoginService(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PVM_HOME", "")
	p := paths.New(t.TempDir())
	dir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	unitPath := filepath.Join(dir, "pvm.service")
	if done, err := RefreshLoginService(p); err != nil || done {
		t.Fatalf("missing unit: done=%v err=%v", done, err)
	}
	oldExe := "/opt/pvm old/bin/pvm"
	old := "[Unit]\nDescription=pvm daemon\n\n[Service]\nExecStart=\"" + oldExe + "\" daemon run\nRestart=on-failure\n"
	if err := os.WriteFile(unitPath, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err := ServiceAtLogin(p); err != nil || st != ServiceOld {
		t.Fatalf("old unit state=%s err=%v", st, err)
	}
	done, err := RefreshLoginService(p)
	if err != nil || !done {
		t.Fatalf("refresh: done=%v err=%v", done, err)
	}
	b, _ := os.ReadFile(unitPath)
	if serviceState(string(b)) != ServiceCurrent || !strings.Contains(string(b), oldExe) || !strings.Contains(string(b), `Environment="PATH=`) {
		t.Fatalf("refreshed unit:\n%s", b)
	}
	if done, err := RefreshLoginService(p); err != nil || done {
		t.Fatalf("second refresh: done=%v err=%v", done, err)
	}

	os.WriteFile(unitPath, []byte(old), 0o644)
	t.Setenv("PVM_HOME", t.TempDir())
	if done, err := RefreshLoginService(p); err != nil || done {
		t.Fatalf("custom PVM_HOME: done=%v err=%v", done, err)
	}
	after, _ := os.ReadFile(unitPath)
	if string(after) != old {
		t.Fatal("custom PVM_HOME refresh rewrote the unit")
	}
}
