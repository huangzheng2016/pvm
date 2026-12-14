package daemon

import (
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/qemu"
)

func TestCmdlineMatches(t *testing.T) {
	avx, safe := qemu.KernelArgsAVX, qemu.KernelArgsSafe
	for _, c := range []struct {
		cmdline, want string
		ok            bool
	}{
		{"BOOT_IMAGE=/vmlinuz root=/dev/vda1 ro noxsave quiet", safe, true},
		{"BOOT_IMAGE=/vmlinuz root=/dev/vda1 ro quiet", safe, false},
		{"BOOT_IMAGE=/vmlinuz ro " + avx + " quiet", avx, true},
		// both directions: the old arg must be gone too
		{"BOOT_IMAGE=/vmlinuz ro noxsave " + avx, avx, false},
		{"BOOT_IMAGE=/vmlinuz ro noxsave", "", false},
		{"BOOT_IMAGE=/vmlinuz ro quiet", "", true},
		// a longer arg is not the managed one
		{"BOOT_IMAGE=/vmlinuz ro clearcpuid=user_shstk", avx, false},
	} {
		if got := cmdlineMatches(c.cmdline, c.want); got != c.ok {
			t.Errorf("cmdline %q, want %q: %v, want %v", c.cmdline, c.want, got, c.ok)
		}
	}
}

func TestKernelArgsCheck(t *testing.T) {
	check := kernelArgsCheck(qemu.KernelArgsAVX)
	for _, want := range []string{
		"&& sudo grep -qwF -- 'clearcpuid=user_shstk,ibt' /boot/grub/grub.cfg",
		"&& ! sudo grep -qwF -- 'noxsave' /boot/grub/grub.cfg",
	} {
		if !strings.Contains(check, want) {
			t.Errorf("check %q lacks %q", check, want)
		}
	}
	if none := kernelArgsCheck(""); strings.Count(none, "&& ! sudo grep") != len(qemu.ManagedKernelArgs) {
		t.Errorf("no args must check every managed arg is absent: %q", none)
	}
}
