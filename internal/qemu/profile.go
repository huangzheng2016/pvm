package qemu

import (
	"slices"
	"strings"
)

// Capabilities this pvm vouches for in a build: those that change
// guest-visible CPU behaviour, and virgl. They come only from
// pvmqemu.json, never from an archive or a probe.
const (
	// DeclareWHPXAVX: the build passed the WHPX AVX soak with CET cleared
	// in the guest, so VMs on it get the PerfVM profile.
	DeclareWHPXAVX = "whpx_avx_ok"
	// DeclareWHPXCPUIDCET: the build honours -cet-ss/-cet-ibt under WHPX,
	// so the PerfVM profile needs no guest kernel args.
	DeclareWHPXCPUIDCET = "whpx_cpuid_cet"
	// DeclareWHPXKernelIrqchip: the build runs WHPX with kernel-irqchip=on.
	DeclareWHPXKernelIrqchip = "whpx_kernel_irqchip"
	// DeclareVirgl: the build carries virglrenderer with the patches
	// pvm validated, so a VM may get a virgl GPU (virtio-vga-gl
	// rendering through egl-headless on the host's GPU).
	DeclareVirgl = "virgl"
	// DeclareRAMDiscard: on Windows the build returns the guest's free
	// pages to the host (DiscardVirtualMemory), so the balloon reports
	// them and gives idle memory back.
	DeclareRAMDiscard = "ram_discard"
)

// KnownDeclares are the capabilities pvmqemu.json may declare.
var KnownDeclares = []string{DeclareWHPXAVX, DeclareWHPXCPUIDCET, DeclareWHPXKernelIrqchip, DeclareVirgl, DeclareRAMDiscard}

// Guest kernel args of the WHPX profiles. noxsave keeps the guest from
// enabling XSAVE, and so CET. With XSAVE on, QEMU's WHPX backend passes
// Hyper-V's CET bits through CPUID whatever -cpu says (qemu-project/qemu
// #5031), and a guest that enables user shadow stacks crashes under load,
// so the PerfVM profile clears CET in the guest kernel instead.
const (
	KernelArgsSafe = "noxsave"
	KernelArgsAVX  = "clearcpuid=user_shstk,ibt"
)

// ManagedKernelArgs are the guest kernel args pvm adds and removes.
var ManagedKernelArgs = []string{KernelArgsSafe, KernelArgsAVX}

// CPUProfile decides a VM's CPU arguments and the guest kernel args they
// need. Only WHPX has more than one profile; HVF, KVM and TCG ignore the
// other fields.
type CPUProfile struct {
	Accel Accel
	// PerfVM: the VM gets the host's CPU features, AVX among them, with
	// CET cleared (the build declares whpx_avx_ok and perfvm is not off).
	PerfVM bool
	// CPUIDCET: the build declares whpx_cpuid_cet.
	CPUIDCET bool
	// KernelIrqchip: the build declares whpx_kernel_irqchip.
	KernelIrqchip bool
}

// Profile returns the CPU profile of a VM on this build and accelerator.
// allowed is false for VMs that must not have PerfVM: all of them when
// config.yaml sets perfvm: off, and gateways.
func Profile(accel Accel, tc *Toolchain, allowed bool) CPUProfile {
	p := CPUProfile{Accel: accel}
	if accel != AccelWHPX || tc == nil {
		return p
	}
	p.KernelIrqchip = tc.Declares[DeclareWHPXKernelIrqchip]
	p.CPUIDCET = tc.Declares[DeclareWHPXCPUIDCET]
	p.PerfVM = allowed && tc.Declares[DeclareWHPXAVX]
	return p
}

// KernelArgs are the guest kernel args this profile wants the guest to
// boot with.
func (p CPUProfile) KernelArgs() string {
	if p.Accel != AccelWHPX {
		return ""
	}
	if !p.PerfVM {
		return KernelArgsSafe
	}
	if p.CPUIDCET {
		return ""
	}
	return KernelArgsAVX
}

// Args are the accelerator and CPU arguments for a boot whose kernel args
// are bootArgs; pending means the disk may boot a kernel without the args
// pvm recorded, as a base image does before cloud-init has run.
func (p CPUProfile) Args(bootArgs string, pending bool) []string {
	switch p.Accel {
	case AccelTCG:
		return []string{"-accel", "tcg,thread=multi", "-cpu", "max"}
	case AccelWHPX:
		// kernel-irqchip=on triple-faulted at boot with the first builds;
		// vmport reads force full register syncs; guest-initiated resets
		// hang, so the guest exits instead of rebooting.
		accel := "whpx,kernel-irqchip=off"
		if p.KernelIrqchip {
			accel = "whpx,kernel-irqchip=on"
		}
		return []string{"-accel", accel, "-machine", "vmport=off", "-cpu", p.whpxCPU(bootArgs, pending), "-no-reboot"}
	default: // AccelHVF, AccelKVM
		return []string{"-accel", string(p.Accel), "-cpu", "host"}
	}
}

// whpxCPU picks the CPU model that is safe for the kernel the guest boots.
// A guest whose kernel args are not known to keep CET off gets qemu64,
// which has no XSAVE, and the kernel-args reconciler then fixes them.
func (p CPUProfile) whpxCPU(bootArgs string, pending bool) string {
	if pending {
		return whpxQEMU64CPU()
	}
	have := strings.Fields(bootArgs)
	switch {
	case slices.Contains(have, KernelArgsSafe):
		return "host,-xsave"
	case p.PerfVM && (p.CPUIDCET || slices.Contains(have, KernelArgsAVX)):
		return "host,-cet-ss,-cet-ibt"
	default:
		return whpxQEMU64CPU()
	}
}
