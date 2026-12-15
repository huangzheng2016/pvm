//go:build windows

package qemu

import "github.com/huangzheng2016/pvm/internal/netutil"

// systemProxy reads the static proxy from the Internet settings, which Go
// does not use on its own. pac reports a proxy script.
func systemProxy() (server string, pac bool) {
	return netutil.PrimarySystemProxy()
}
