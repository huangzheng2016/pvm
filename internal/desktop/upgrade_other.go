//go:build !windows

package desktop

import (
	"os"
	"runtime"
)

func detectInstallerKind() string {
	if runtime.GOOS == "darwin" {
		return "dmg"
	}
	if _, err := os.Stat("/usr/bin/pvm-desktop"); err == nil {
		return "deb"
	}
	return "tar.gz"
}
