//go:build !windows

package cli

import (
	"os"
	"runtime"
)

func detectDesktopInstaller() string {
	if runtime.GOOS == "darwin" {
		return "dmg"
	}
	if _, err := os.Stat("/usr/bin/pvm-desktop"); err == nil {
		return "deb"
	}
	return "tar.gz"
}
