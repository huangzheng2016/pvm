//go:build darwin

package cli

import (
	"os/exec"
	"syscall"
)

func clientProcessAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

const jxaNotifyScript = `function run(argv) {
  const app = Application.currentApplication();
  app.includeStandardAdditions = true;
  app.displayNotification(argv[1] || "", { withTitle: argv[0] || "PVM" });
}`

type hostNotifier struct{}

func newHostNotifier() *hostNotifier { return &hostNotifier{} }

func (*hostNotifier) Show(title, body string) error {
	return exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", jxaNotifyScript, title, body).Run()
}

func (*hostNotifier) Close() {}
