//go:build !windows

package qemu

import (
	"errors"
	"time"
)

var errPowerUnsupported = errors.New("scheduling VMs by load is only done on Windows")

// PowerSupported reports whether pvm schedules VMs by load on this host:
// only Windows, whose power throttling and CPU sets pvm drives.
func PowerSupported() bool { return false }

// keepFullSpeed has nothing to do: only Windows throttles qemu by itself.
func keepFullSpeed(int) {}

func HostCPUs() (HostCores, error) { return HostCores{}, errPowerUnsupported }

func ApplyPower(int, string, []int, PowerMode, HostCores) error { return errPowerUnsupported }

func ThreadsCPUTime([]int) (time.Duration, error) { return 0, errPowerUnsupported }
