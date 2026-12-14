//go:build !windows

package daemon

import (
	"os/exec"
	"runtime"
	"strings"
)

// hostReducedMotion reports whether the host asks for reduced motion:
// macOS's Reduce motion. Linux hosts have no one setting, so they report
// none.
func hostReducedMotion() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	out, err := exec.Command("defaults", "read", "com.apple.universalaccess", "reduceMotion").Output()
	return err == nil && strings.TrimSpace(string(out)) == "1"
}
