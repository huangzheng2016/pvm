//go:build darwin

package qemu

import "github.com/huangzheng2016/pvm/internal/netutil"

func systemProxy() (string, bool) { return netutil.PrimarySystemProxy() }
