//go:build linux

package cli

import (
	"os/exec"
	"syscall"
)

func clientProcessAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

type hostNotifier struct{}

func newHostNotifier() *hostNotifier { return &hostNotifier{} }

func (*hostNotifier) Show(title, body string) error {
	if path, err := exec.LookPath("notify-send"); err == nil {
		return exec.Command(path, "--app-name=PVM", "--", title, body).Run()
	}
	return exec.Command(
		"gdbus", "call", "--session",
		"--dest", "org.freedesktop.Notifications",
		"--object-path", "/org/freedesktop/Notifications",
		"--method", "org.freedesktop.Notifications.Notify",
		"PVM", "0", "", title, body, "[]", "{}", "-1",
	).Run()
}

func (*hostNotifier) Close() {}
