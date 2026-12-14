//go:build linux

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func ServiceInstall(p *paths.Paths) error {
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
	unit := fmt.Sprintf(`[Unit]
Description=pvm daemon

[Service]
ExecStart=%s daemon run --at-login
Restart=on-failure

[Install]
WantedBy=default.target
`, exe)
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

// RefreshLoginService leaves the service alone here: rewriting it would
// restart the daemon. `pvm autostart` asks for `pvm daemon install`.
func RefreshLoginService(p *paths.Paths) (bool, error) { return false, nil }
