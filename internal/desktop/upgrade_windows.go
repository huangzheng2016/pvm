//go:build windows

package desktop

import "golang.org/x/sys/windows/registry"

func detectInstallerKind() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\pvm\msi`, registry.QUERY_VALUE)
	if err == nil {
		k.Close()
		return "msi"
	}
	return "exe"
}
