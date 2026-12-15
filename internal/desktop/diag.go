package desktop

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/huangzheng2016/pvm/internal/cli"
)

// The diagnostics page and the update notice. Every check is a read-only
// pvm command run as a task, so its output is the CLI's own.

func (a *App) Doctor() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	return a.runTask("Check this computer", one("doctor")), nil
}

// CheckVM runs the active isolation and egress checks of a running VM.
func (a *App) CheckVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Check "+name, one("check", name)), nil
}

// AuditVM runs the read-only privacy audit of a VM.
func (a *App) AuditVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Audit "+name, one("audit", name, "--privacy")), nil
}

// ExportDiag writes the redacted diagnostic zip to path, from
// PickSaveFile. offline leaves out the probes that reach the network.
func (a *App) ExportDiag(path string, offline bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".zip") {
		return Task{}, fmt.Errorf("%q is not a full path to a .zip file", path)
	}
	argv := []string{"diag", path}
	if offline {
		argv = append(argv, "--offline")
	}
	return a.runTask("Export a diagnostic zip", one(argv...)), nil
}

// PickSaveFile shows a save dialog that suggests name and returns ""
// when cancelled.
func (a *App) PickSaveFile(name string) (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	if a.saveFile == nil {
		return "", errors.New("this window cannot save files")
	}
	if name != filepath.Base(name) {
		return "", fmt.Errorf("%q is not a file name", name)
	}
	return a.saveFile(name)
}

// Upgrade is the release the last update check of the CLI found, when it
// is newer than this pvm, or "". The app itself never checks.
func (a *App) Upgrade() (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	return cli.CachedUpgrade(a.p), nil
}

// CheckForUpgrade runs `pvm upgrade --check`, which only reports.
func (a *App) CheckForUpgrade() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	return a.runTask("Check for a new pvm", one("upgrade", "--check")), nil
}
