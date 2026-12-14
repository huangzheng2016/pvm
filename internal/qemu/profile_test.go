package qemu

import (
	"slices"
	"strings"
	"testing"
)

// HVF, KVM and TCG arguments are the same as before CPU profiles.
func TestProfileArgsOtherAccelsUnchanged(t *testing.T) {
	tc := &Toolchain{Declares: map[string]bool{DeclareWHPXAVX: true}}
	for accel, want := range map[Accel]string{
		AccelHVF: "-accel hvf -cpu host",
		AccelKVM: "-accel kvm -cpu host",
		AccelTCG: "-accel tcg,thread=multi -cpu max",
	} {
		p := Profile(accel, tc, true)
		if p.PerfVM || p.KernelArgs() != "" {
			t.Errorf("%s: profile %+v wants kernel args %q", accel, p, p.KernelArgs())
		}
		for _, pending := range []bool{false, true} {
			if got := strings.Join(p.Args("", pending), " "); got != want {
				t.Errorf("%s pending=%v: %q, want %q", accel, pending, got, want)
			}
		}
	}
}

func TestProfileWHPX(t *testing.T) {
	ok := &Toolchain{Declares: map[string]bool{DeclareWHPXAVX: true}}
	fixed := &Toolchain{Declares: map[string]bool{DeclareWHPXAVX: true, DeclareWHPXCPUIDCET: true}}
	plain := &Toolchain{}
	cpu := func(p CPUProfile, boot string, pending bool) string {
		args := p.Args(boot, pending)
		i := slices.Index(args, "-cpu")
		return args[i+1]
	}
	cases := []struct {
		name     string
		tc       *Toolchain
		allowed  bool
		args     string // KernelArgs()
		boot     string
		pending  bool
		cpuModel string
	}{
		{"safe", plain, true, KernelArgsSafe, KernelArgsSafe, false, "host,-xsave"},
		{"first boot", plain, true, KernelArgsSafe, KernelArgsSafe, true, "qemu64"},
		{"perfvm", ok, true, KernelArgsAVX, KernelArgsAVX, false, "host,-cet-ss,-cet-ibt"},
		{"perfvm before reconcile", ok, true, KernelArgsAVX, KernelArgsSafe, false, "host,-xsave"},
		{"perfvm args pending", ok, true, KernelArgsAVX, KernelArgsAVX, true, "qemu64"},
		{"perfvm off or gateway", ok, false, KernelArgsSafe, KernelArgsAVX, false, "qemu64"},
		{"build without perfvm", plain, true, KernelArgsSafe, KernelArgsAVX, false, "qemu64"},
		{"no args recorded", ok, true, KernelArgsAVX, "", false, "qemu64"},
		{"cpuid honoured", fixed, true, "", "", false, "host,-cet-ss,-cet-ibt"},
		{"cpuid honoured, old args", fixed, true, "", KernelArgsSafe, false, "host,-xsave"},
	}
	for _, c := range cases {
		p := Profile(AccelWHPX, c.tc, c.allowed)
		if got := p.KernelArgs(); got != c.args {
			t.Errorf("%s: kernel args %q, want %q", c.name, got, c.args)
		}
		if got := cpu(p, c.boot, c.pending); !strings.HasPrefix(got, c.cpuModel) {
			t.Errorf("%s: -cpu %q, want %q", c.name, got, c.cpuModel)
		}
		args := strings.Join(p.Args(c.boot, c.pending), " ")
		if !strings.HasPrefix(args, "-accel whpx,kernel-irqchip=off -machine vmport=off -cpu ") || !strings.HasSuffix(args, " -no-reboot") {
			t.Errorf("%s: %s", c.name, args)
		}
	}
	irq := Profile(AccelWHPX, &Toolchain{Declares: map[string]bool{DeclareWHPXKernelIrqchip: true}}, true)
	if got := irq.Args(KernelArgsSafe, false); got[1] != "whpx,kernel-irqchip=on" {
		t.Errorf("kernel irqchip: %v", got)
	}
}

func TestPinsDeclares(t *testing.T) {
	pins, err := LoadPins()
	if err != nil {
		t.Fatal(err)
	}
	if !pins.Builds["11.1.3-pvm1"].Declares[DeclareWHPXAVX] {
		t.Error("11.1.3-pvm1 must declare whpx_avx_ok")
	}
	if d := pins.DeclaresFor(BuildIdentity{ID: OfficialID, Source: SourceOfficial, Channel: "msys2", Version: "11.1.3"}); d[DeclareWHPXAVX] {
		t.Error("no official build is validated for AVX")
	}
	bad := strings.Replace(string(pinsJSON), `"whpx_avx_ok": true`, `"whpx_xsave": true`, 1)
	if _, err := parsePins([]byte(bad)); err == nil || !strings.Contains(err.Error(), "unknown capability") {
		t.Errorf("unknown capability accepted: %v", err)
	}
}
