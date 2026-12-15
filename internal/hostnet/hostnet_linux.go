//go:build linux

package hostnet

import (
	"errors"
	"os"
	"syscall"
)

func selectPhysical() (*Interface, error) {
	raw, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return nil, err
	}
	return selectLinuxPhysical(string(raw), "/sys/class/net")
}

func bindControl(name string, _ int) func(string, string, syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		if skipBindForAddress(address) {
			return nil
		}
		var serr error
		if err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, name)
			// SO_BINDTODEVICE requires CAP_NET_RAW on Linux; an unprivileged
			// host process must not lose connectivity just because of binding.
			if errors.Is(serr, syscall.EPERM) {
				serr = nil
			}
		}); err != nil {
			return err
		}
		return serr
	}
}
