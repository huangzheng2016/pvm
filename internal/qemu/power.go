package qemu

// PowerMode is how a running VM's qemu is scheduled on the host.
type PowerMode string

const (
	// PowerFull: config.yaml sets power: off; the vCPUs run wherever and
	// as fast as the host allows, with no power throttling.
	PowerFull PowerMode = "full"
	// PowerPerf: a busy VM; the vCPUs run on the performance cores of a
	// hybrid CPU, with no power throttling.
	PowerPerf PowerMode = "perf"
	// PowerEco: an idle VM; the vCPUs run on the efficiency cores, under
	// the host's power throttling, and qemu's 1 ms timer resolution is
	// ignored, which takes most of its idle CPU time away.
	PowerEco PowerMode = "eco"
)

// HostCores are the host's logical processors by kind, as Windows CPU
// set ids: Perf has the highest efficiency class, Eff the others. On a
// CPU whose cores are all of one kind Eff is empty.
type HostCores struct {
	Perf []uint32
	Eff  []uint32
}

// Hybrid reports whether the host has both performance and efficiency
// cores.
func (h HostCores) Hybrid() bool { return len(h.Perf) > 0 && len(h.Eff) > 0 }

// cpuSetsFor picks the CPU sets for a VM's vCPUs in mode: the performance
// cores when there are at least as many as vCPUs, the efficiency cores in
// eco, and none (anywhere) otherwise.
func (h HostCores) cpuSetsFor(mode PowerMode, vcpus int) []uint32 {
	if !h.Hybrid() {
		return nil
	}
	switch mode {
	case PowerPerf:
		if vcpus <= len(h.Perf) {
			return h.Perf
		}
	case PowerEco:
		return h.Eff
	}
	return nil
}
