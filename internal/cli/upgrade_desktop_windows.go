//go:build windows

package cli

import "golang.org/x/sys/windows/registry"

func detectDesktopInstaller() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\pvm\msi`, registry.QUERY_VALUE)
	if err == nil {
		k.Close()
		return "msi"
	}
	return "exe"
}
