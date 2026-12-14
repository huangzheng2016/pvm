//go:build windows

package daemon

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

const windowsTaskName = "pvm-daemon"

// windowsTask is the task definition: run `pvm daemon start --at-login`,
// which also starts the VMs set to autostart, when this
// user logs on. `schtasks /SC ONLOGON` means any user's logon, which
// needs an administrator; a logon trigger and principal limited to the
// current user do not. The task starts the daemon hidden and detached
// through `daemon start` and exits, instead of running `daemon run` in a
// console window that would stay open for the whole session.
func windowsTask(userID, exe string) []byte {
	esc := func(s string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	text := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers>
    <LogonTrigger><Enabled>true</Enabled><UserId>` + esc(userID) + `</UserId></LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author"><UserId>` + esc(userID) + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>` + esc(exe) + `</Command><Arguments>daemon start --at-login</Arguments></Exec>
  </Actions>
</Task>
`
	// schtasks reads the file as UTF-16, as the declaration says
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xFE})
	for _, u := range utf16.Encode([]rune(text)) {
		buf.Write([]byte{byte(u), byte(u >> 8)})
	}
	return buf.Bytes()
}

// schtasks writes its reason ("Access is denied.") on a line of its own;
// one line keeps it next to the error wherever only the first line shows.
func schtasksErr(what string, err error, out []byte) error {
	return fmt.Errorf("schtasks %s: %v: %s", what, err, strings.Join(strings.Fields(string(out)), " "))
}

func ServiceInstall(p *paths.Paths) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	if err := createTask(exe); err != nil {
		return err
	}
	runCmd := exec.Command("schtasks", "/Run", "/TN", windowsTaskName)
	fsutil.ConfigureHiddenCmd(runCmd)
	_ = runCmd.Run()
	return nil
}

// RefreshLoginService rewrites a login task that predates autostart, so
// that it starts the autostart VMs from the next login, without running
// it now. It keeps the task's program, which is the installed pvm and
// not necessarily this one, and leaves the task alone for a daemon of
// another pvm home (PVM_HOME), which the task does not start. A
// missing task stays missing.
func RefreshLoginService(p *paths.Paths) (bool, error) {
	if os.Getenv("PVM_HOME") != "" {
		return false, nil
	}
	cmd := exec.Command("schtasks", "/Query", "/TN", windowsTaskName, "/XML")
	fsutil.ConfigureHiddenCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false, nil
	}
	def := decodeUTF16(out)
	if serviceState(def) != ServiceOld {
		return false, nil
	}
	exe := taskCommand(def)
	if exe == "" {
		return false, fmt.Errorf("the login task %s names no program; run `pvm daemon install`", windowsTaskName)
	}
	return true, createTask(exe)
}

// taskCommand is the program a task definition runs.
func taskCommand(def string) string {
	var t struct {
		Actions struct {
			Exec struct {
				Command string `xml:"Command"`
			} `xml:"Exec"`
		} `xml:"Actions"`
	}
	// the definition declares UTF-16, which it no longer is once decoded
	def = strings.Replace(def, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	if err := xml.Unmarshal([]byte(def), &t); err != nil {
		return ""
	}
	return strings.TrimSpace(t.Actions.Exec.Command)
}

func createTask(exe string) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	def := windowsTask(u.Username, exe)
	f, err := os.CreateTemp("", "pvm-daemon-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(def)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	cmd := exec.Command("schtasks", "/Create", "/F", "/TN", windowsTaskName, "/XML", f.Name())
	fsutil.ConfigureHiddenCmd(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return schtasksErr("create", err, out)
	}
	return nil
}

// ServiceAtLogin reports the login task: ServiceNone when there is none,
// ServiceOld when it predates autostart, else ServiceCurrent.
func ServiceAtLogin(p *paths.Paths) (ServiceState, error) {
	cmd := exec.Command("schtasks", "/Query", "/TN", windowsTaskName, "/XML")
	fsutil.ConfigureHiddenCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		// schtasks fails the same way for a missing task and others
		return ServiceNone, nil
	}
	return serviceState(decodeUTF16(out)), nil
}

func decodeUTF16(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		return string(utf16.Decode(u))
	}
	// UTF-16 without a byte order mark
	return strings.ReplaceAll(string(b), "\x00", "")
}

func ServiceUninstall(p *paths.Paths) error {
	cmd := exec.Command("schtasks", "/Delete", "/F", "/TN", windowsTaskName)
	fsutil.ConfigureHiddenCmd(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return schtasksErr("delete", err, out)
	}
	return nil
}
