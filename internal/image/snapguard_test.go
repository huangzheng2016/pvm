package image

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestSnapGuardScriptsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for name, s := range map[string]string{"install": SnapGuardScript, "guard": snapGuard} {
		cmd := exec.Command(bash, "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s script: %v\n%s", name, err, out)
		}
	}
	// on Windows, python3 may be the Microsoft Store's placeholder
	if py, err := exec.LookPath("python3"); err == nil && runtime.GOOS != "windows" {
		cmd := exec.Command(py, "-c", "import sys; compile(sys.stdin.read(), 'snap-blocked', 'exec')")
		cmd.Stdin = strings.NewReader(snapBlocked)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("dialog: %v\n%s", err, out)
		}
	}
	// the real command keeps the name it was called by: snap picks the app
	// from it
	if !strings.Contains(snapGuard, `exec -a "$0" /usr/bin/snap.real "$@"`) {
		t.Error("the guard must pass everything else to snap.real under its own name")
	}
}
