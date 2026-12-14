package qemu

import (
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

type Accel string

const (
	AccelHVF  Accel = "hvf"
	AccelKVM  Accel = "kvm"
	AccelWHPX Accel = "whpx"
	AccelTCG  Accel = "tcg"
)

func ParseAccel(s string) (Accel, bool) {
	switch Accel(s) {
	case AccelHVF, AccelKVM, AccelWHPX, AccelTCG:
		return Accel(s), true
	}
	return "", false
}

func Detect(t *Toolchain, goos string) Accel {
	if env := os.Getenv("PVM_QEMU_ACCEL"); env != "" {
		if a, ok := ParseAccel(env); ok {
			return a
		}
	}
	switch goos {
	case "darwin":
		if probe(t, "-machine", "virt,accel=hvf") {
			return AccelHVF
		}
	case "linux":
		if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err == nil {
			f.Close()
			return AccelKVM
		}
	case "windows":
		if windowsHypervisorPlatformEnabled() && probe(t, "-machine", "q35,accel=whpx,kernel-irqchip=off", "-L", t.FirmwareDir) {
			return AccelWHPX
		}
	}
	return AccelTCG
}

// probe starts qemu briefly with the given machine args; if it is still
// alive after a short delay the accelerator works.
func probe(t *Toolchain, args ...string) bool {
	if t == nil || t.System == "" {
		return false
	}
	args = append(args, "-display", "none", "-S")
	cmd := exec.Command(t.System, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	fsutil.ConfigureHiddenCmd(cmd)
	if err := cmd.Start(); err != nil {
		return false
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		return false
	case <-time.After(300 * time.Millisecond):
		cmd.Process.Kill()
		<-done
		return true
	}
}

// MaxCPUs bounds vCPUs per VM. Windows QEMU's aio-win32 waits on a single
// 64-handle WaitForMultipleObjects set; above 16 vCPUs with per-vCPU virtio
// queues it aborts on handle exhaustion.
func MaxCPUs(goos string) int {
	if goos == "windows" {
		return 16
	}
	return 64
}

func (a Accel) Fallback() (Accel, bool) {
	if a != AccelTCG {
		return AccelTCG, true
	}
	return a, false
}

// HV_NO_DEVICE means macOS Hypervisor.framework refuses new VMs (typically
// after long uptime / sleep cycles) until the host reboots.
func FallbackHint(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if strings.Contains(msg, "HV_NO_DEVICE") {
		return " (macOS Hypervisor.framework is refusing new VMs; reboot the host to restore hardware acceleration)"
	}
	if strings.Contains(msg, "WHPX:") || strings.Contains(msg, "Windows Hypervisor Platform") {
		return " (Windows Hypervisor Platform is unavailable; enable it in Windows Features and reboot to restore hardware acceleration)"
	}
	return ""
}
