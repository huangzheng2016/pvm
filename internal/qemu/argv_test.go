package qemu

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/native"
)

func testCfg(accel Accel) *VMConfig {
	return &VMConfig{
		Name: "t1", CPUs: 2, MemMB: 2048,
		DiskPath: "/d/disk.qcow2", SeedPath: "/d/seed.iso", VarsPath: "/d/vars.fd",
		ConsoleLog: "/d/console.log", QMPSock: "/d/qmp.sock", SerialSock: "/d/serial.sock",
		Network:     Network{Mode: NetSlirp, SSHHostPort: 10022},
		ShareDir:    "/share",
		MountDir:    "/d/mounts",
		ExtraMounts: []Mount{{Tag: "pvm0", HostPath: "/d/mounts/slot1"}},
		Accel:       accel,
	}
}

func joined(args []string) string { return strings.Join(args, " ") }

func TestBuildArgsDynamicMountSlots(t *testing.T) {
	no9p(t)
	cfg := testCfg(AccelHVF)
	cfg.ExtraMounts = []Mount{{Tag: "pvm2", HostPath: "/d/mounts/slot3"}}
	args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	for _, want := range []string{
		"pcie-root-port,id=rp13,",
		"local,id=fs1,path=/d/mounts/slot1,security_model=none",
		"local,id=fs13,path=/d/mounts/slot13,security_model=none",
		"virtio-9p-pci-non-transitional,id=fs3,fsdev=fs3,mount_tag=pvm2,bus=rp3",
	} {
		if !strings.Contains(j, want) {
			t.Errorf("args missing %q\nargs: %s", want, j)
		}
	}
	if strings.Contains(j, "mount_tag=pvm0") || strings.Contains(j, "mount_tag=pvm1") {
		t.Errorf("inactive slots must not have front-end devices: %s", j)
	}
	if got := strings.Count(j, "mount_tag="); got != 2 {
		t.Errorf("front-end count = %d, want default share plus pvm2\nargs: %s", got, j)
	}
}

func TestVirtFSSlot(t *testing.T) {
	for tag, want := range map[string]int{"pvmshare": 0, "pvm0": 1, "pvm12": 13} {
		got, err := VirtFSSlot(tag)
		if err != nil || got != want {
			t.Errorf("VirtFSSlot(%q) = %d, %v; want %d", tag, got, err, want)
		}
	}
	for _, tag := range []string{"pvm", "pvm-1", "pvm13", "other"} {
		if _, err := VirtFSSlot(tag); err == nil {
			t.Errorf("VirtFSSlot(%q) must fail", tag)
		}
	}
}

func TestBuildArgsNativeHVF(t *testing.T) {
	tc := &Toolchain{FirmwareDir: "/fw"}
	args, err := BuildArgs(tc, testCfg(AccelHVF))
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	want := []string{
		"-accel hvf", "-cpu host",
		"hostfwd=tcp:127.0.0.1:10022-:22",
		"mount_tag=pvmshare", "mount_tag=pvm0",
		"security_model=none",
		"-qmp unix:/d/qmp.sock,server=on,wait=off",
		"-L /fw",
	}
	if native.Arch == "arm64" {
		want = append(want, "-machine virt", "if=pflash,format=raw,readonly=on,file=/fw/edk2-aarch64-code.fd", "if=pflash,format=raw,file=/d/vars.fd")
	} else {
		want = append(want, "-machine q35")
	}
	for _, w := range want {
		if !strings.Contains(j, w) {
			t.Errorf("args missing %q\nargs: %s", w, j)
		}
	}
}

func TestBuildArgsSlirpRestrict(t *testing.T) {
	cfg := testCfg(AccelHVF)
	cfg.Network.Restrict = true
	args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	want := "user,id=net0,ipv6=off,restrict=on,hostfwd=tcp:127.0.0.1:10022-:22"
	if !strings.Contains(j, want) {
		t.Errorf("args missing %q\nargs: %s", want, j)
	}
}

func TestBuildArgsNativeTCG(t *testing.T) {
	tc := &Toolchain{FirmwareDir: "/fw"}
	args, err := BuildArgs(tc, testCfg(AccelTCG))
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	if native.Arch == "amd64" {
		if strings.Contains(j, "pflash") {
			t.Errorf("amd64 SeaBIOS boot must not use pflash: %s", j)
		}
		if !strings.Contains(j, "-machine q35") {
			t.Errorf("amd64 args missing q35: %s", j)
		}
	} else if !strings.Contains(j, "-machine virt") {
		t.Errorf("arm64 args missing virt: %s", j)
	}
	for _, want := range []string{"-accel tcg,thread=multi", "-cpu max"} {
		if !strings.Contains(j, want) {
			t.Errorf("args missing %q", want)
		}
	}
}

func TestBuildArgsBootDiskMultiQueue(t *testing.T) {
	for _, cpus := range []int{1, 2, 8} {
		cfg := testCfg(AccelHVF)
		cfg.CPUs = cpus
		args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
		if err != nil {
			t.Fatal(err)
		}
		j := joined(args)
		if !strings.Contains(j, "if=none,id=bootdisk,") || !strings.Contains(j, "-device virtio-blk-pci,drive=bootdisk,num-queues=4") {
			t.Fatalf("cpus=%d boot disk must use virtio-blk-pci with 4 queues:\n%s", cpus, j)
		}
		if strings.Contains(j, "if=virtio,cache=writeback") {
			t.Fatalf("cpus=%d boot disk still uses if=virtio:\n%s", cpus, j)
		}
	}
}

func TestBuildArgsNativeNeedsFirmware(t *testing.T) {
	if native.Arch != "arm64" {
		t.Skip("UEFI firmware check is arm64-specific")
	}
	_, err := BuildArgs(&Toolchain{}, testCfg(AccelHVF))
	if err == nil {
		t.Fatal("expected error when firmware dir unknown")
	}
}

func TestBuildArgsGPU(t *testing.T) {
	cfg := testCfg(AccelHVF)
	args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(joined(args), "virtio-gpu") {
		t.Error("gpu off must not add virtio-gpu")
	}
	cfg.GPU = true
	args, err = BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(joined(args), "-device virtio-gpu-pci") {
		t.Error("gpu on must add virtio-gpu-pci")
	}
	if strings.Contains(joined(args), "virtio-balloon") {
		t.Error("balloon off must not add virtio-balloon")
	}
	cfg.Balloon = true
	args, err = BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := "virtio-balloon-pci,free-page-reporting=on,deflate-on-oom=on"
	if runtime.GOOS == "windows" {
		want = "virtio-balloon-pci,free-page-reporting=off,deflate-on-oom=on"
	}
	if !strings.Contains(joined(args), want) {
		t.Errorf("balloon on must add %s", want)
	}
	if got := balloonDevice(&Toolchain{}, "windows"); !strings.Contains(got, "free-page-reporting=off") {
		t.Errorf("windows without ram_discard: %s", got)
	}
	if got := balloonDevice(&Toolchain{Declares: map[string]bool{DeclareRAMDiscard: true}}, "windows"); !strings.Contains(got, "free-page-reporting=on") {
		t.Errorf("windows with ram_discard: %s", got)
	}
	if got := balloonDevice(&Toolchain{}, "linux"); !strings.Contains(got, "free-page-reporting=on") {
		t.Errorf("linux: %s", got)
	}
}

func TestAccelArgsAndFallback(t *testing.T) {
	if got := (CPUProfile{Accel: AccelTCG}).Args("", false); !strings.Contains(joined(got), "thread=multi") {
		t.Errorf("tcg args: %v", got)
	}
	if fb, ok := AccelHVF.Fallback(); !ok || fb != AccelTCG {
		t.Errorf("hvf fallback = %v,%v", fb, ok)
	}
	if _, ok := AccelTCG.Fallback(); ok {
		t.Error("tcg has no further fallback")
	}
	if h := FallbackHint(errors.New("ret = HV_NO_DEVICE (0xfae94006)")); !strings.Contains(h, "reboot the host") {
		t.Errorf("HV_NO_DEVICE hint: %q", h)
	}
	if !socketBindFailed(errors.New("qemu exited early: exit status 1\n-chardev socket,id=ser0,host=127.0.0.1,port=54659: Failed to bind socket: Input/output error")) {
		t.Fatal("a socket bind failure would fall back to another accelerator")
	}
	if !socketBindFailed(errors.New("qemu exited early: exit status 1\n-netdev user,id=net0,ipv6=off,hostfwd=tcp:127.0.0.1:10022-:22: Could not set up host forwarding rule 'tcp:127.0.0.1:10022-:22'")) {
		t.Fatal("a busy host forward port would fall back to another accelerator")
	}
	if socketBindFailed(errors.New("WHPX: No accelerator found")) {
		t.Fatal("an accelerator failure counted as a socket bind failure")
	}
	if h := FallbackHint(errors.New("some other error")); h != "" {
		t.Errorf("unrelated error must have no hint: %q", h)
	}
}

func TestParseAccel(t *testing.T) {
	if _, ok := ParseAccel("kvm"); !ok {
		t.Error("kvm should parse")
	}
	if _, ok := ParseAccel("nope"); ok {
		t.Error("nope should not parse")
	}
}

func TestQemuArch(t *testing.T) {
	want := "x86_64"
	if native.Arch == "arm64" {
		want = "aarch64"
	}
	if got := QemuArch(); got != want {
		t.Fatalf("QemuArch() = %q, want %q", got, want)
	}
}

// The gateway starts with only its ssh forward; port maps are added over
// QMP, because Windows QEMU starves sockets past the 64th.
func TestNetArgsSlirpForwardsOnlySSH(t *testing.T) {
	args := joined(netArgs(Network{Mode: NetSlirp, SSHHostPort: 10022}))
	if !strings.Contains(args, "user,id=net0,ipv6=off,hostfwd=tcp:127.0.0.1:10022-:22 ") {
		t.Errorf("slirp args = %s", args)
	}
	if strings.Count(args, "hostfwd=") != 1 {
		t.Errorf("slirp forwards more than ssh: %s", args)
	}
}

func TestParseHostForwards(t *testing.T) {
	out := `Hub -1 (net0):
  Protocol[State]    FD  Source Address  Port   Dest. Address  Port RecvQ SendQ
  TCP[ESTABLISHED]  2248       10.0.2.15 60214    192.0.2.10 18444     0     0
  TCP[HOST_FORWARD] 838       127.0.0.1 10022       10.0.2.15    22     0     0
  TCP[HOST_FORWARD] 834       127.0.0.1 30000       10.0.2.15 30000     0     0
  UDP[HOST_FORWARD] 7a0       127.0.0.1 30001       10.0.2.15 30001     0     0
  UDP[236 sec]      9f4       10.0.2.15 41234     192.0.2.53    53     0     0
`
	got := parseHostForwards(out)
	want := []HostForward{{"tcp", 10022}, {"tcp", 30000}, {"udp", 30001}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("parseHostForwards = %v, want %v", got, want)
	}
}

func TestNetArgsCluster(t *testing.T) {
	args := joined(netArgs(Network{Mode: NetCluster, LinkSock: "/l/dev1.sock", MAC: "52:54:00:01:00:0a"}))
	for _, want := range []string{
		"pcie-root-port,id=rp-link",
		"-netdev stream,id=net0,server=off,addr.type=unix,addr.path=/l/dev1.sock",
		"virtio-net-pci,id=nic0,netdev=net0,mac=52:54:00:01:00:0a,bus=rp-link",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("cluster args missing %q\ngot: %s", want, args)
		}
	}
}

func TestBuildArgsSmbiosSpoof(t *testing.T) {
	c := testCfg(AccelHVF)
	c.SmbiosSpoof = true
	args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, c)
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	for _, want := range []string{"product=OptiPlex 7010", "type=0,vendor=Dell Inc.", "type=3,manufacturer=Dell Inc."} {
		if !strings.Contains(j, want) {
			t.Errorf("spoof args missing %q: %s", want, j)
		}
	}
	args, err = BuildArgs(&Toolchain{FirmwareDir: "/fw"}, testCfg(AccelHVF))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(joined(args), "-smbios") {
		t.Error("smbios must stay at QEMU defaults unless spoofing is requested")
	}
}

func TestBuildArgsCommaPathsWithQEMU(t *testing.T) {
	system, err := exec.LookPath("qemu-system-" + QemuArch())
	if err != nil {
		t.Skip("native QEMU unavailable")
	}
	img, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img unavailable")
	}
	fw := filepath.Join(filepath.Dir(system), "..", "share", "qemu")
	if _, err := os.Stat(fw); err != nil {
		fw = ""
	}
	tc := &Toolchain{System: system, Img: img, FirmwareDir: fw}
	if native.Arch == "arm64" && tc.FirmwareDir == "" {
		t.Skip("UEFI firmware unavailable")
	}
	dir, err := os.MkdirTemp(shortTemp(), "pvm,qemu")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	disk := filepath.Join(dir, "disk.qcow2")
	if out, err := exec.Command(img, "create", "-f", "qcow2", disk, "16M").CombinedOutput(); err != nil {
		t.Fatalf("create disk: %v: %s", err, out)
	}
	seed, vars := filepath.Join(dir, "seed.img"), filepath.Join(dir, "vars.fd")
	for path, size := range map[string]int64{seed: 1 << 20, vars: 64 << 20} {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	sshPort, _ := strconv.Atoi(port)
	cfg := &VMConfig{CPUs: 1, MemMB: 128, DiskPath: disk, SeedPath: seed, VarsPath: vars, QMPSock: filepath.Join(dir, "q.sock"), SerialSock: filepath.Join(dir, "s.sock"), AgentSock: filepath.Join(dir, "a.sock"), ConsoleLog: filepath.Join(dir, "console.log"), ShareDir: dir, Accel: AccelTCG, Network: Network{Mode: NetSlirp, SSHHostPort: sshPort}}

	cfg.MountDir = filepath.Join(dir, "mounts")
	for slot := 1; slot <= MaxExtraMounts; slot++ {
		if err := os.MkdirAll(filepath.Join(cfg.MountDir, "slot"+strconv.Itoa(slot)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg.ExtraMounts = []Mount{{Tag: "pvm0", HostPath: filepath.Join(cfg.MountDir, "slot1"), ReadOnly: true}}
	args, err := BuildArgs(tc, cfg)
	if err != nil {
		t.Fatal(err)
	}
	args = append(args, "-S")
	logPath := filepath.Join(dir, "qemu.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(system, args...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.QMPSock); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	q, err := DialQMP(cfg.QMPSock)
	if err != nil {
		data, _ := os.ReadFile(logPath)
		t.Fatalf("QMP with comma paths: %v: %s", err, data)
	}
	defer q.Close()
	if status, err := q.Status(); err != nil || status != "prelaunch" {
		t.Fatalf("QEMU status=%q err=%v", status, err)
	}
	udp := HostForward{Proto: "udp", Port: sshPort}
	if err := q.AddHostForward(udp); err != nil {
		t.Fatalf("add UDP host forward: %v", err)
	}
	forwards, err := q.HostForwards()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(forwards, udp) {
		t.Fatalf("UDP host forward missing after add: %v", forwards)
	}
	if err := q.RemoveHostForward(udp); err != nil {
		t.Fatalf("remove UDP host forward: %v", err)
	}
	forwards, err = q.HostForwards()
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(forwards, udp) {
		t.Fatalf("UDP host forward remains after remove: %v", forwards)
	}
	if !slices.Contains(forwards, HostForward{Proto: "tcp", Port: sshPort}) {
		t.Fatalf("SSH host forward changed: %v", forwards)
	}
	if err := q.Quit(); err != nil {
		t.Fatal(err)
	}
}

func TestBuildArgsRejectsLongUnixSockets(t *testing.T) {
	maxLen := maxUnixSocketPathLen()
	for _, field := range []string{"qmp", "serial", "agent", "link"} {
		for _, unicode := range []bool{false, true} {
			cfg := testCfg(AccelHVF)
			path := strings.Repeat("a", maxLen)
			if unicode {
				path = strings.Repeat("界", maxLen/3+1)
			}
			switch field {
			case "qmp":
				cfg.QMPSock = path
			case "serial":
				cfg.SerialSock = path
			case "agent":
				cfg.AgentSock = path
			case "link":
				cfg.Network.LinkSock = path
			}
			if _, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg); err == nil || !strings.Contains(err.Error(), "shorter PVM_HOME") {
				t.Fatalf("%s unicode=%v: %v", field, unicode, err)
			}
		}
	}
	if err := validateUnixSocketPath("QMP", strings.Repeat("a", maxLen-1)); err != nil {
		t.Fatal(err)
	}
}

func TestBuildArgsTCPEndpointsAndWHPX(t *testing.T) {
	cfg := testCfg(AccelWHPX)
	cfg.GuestKernelArgs = (CPUProfile{Accel: AccelWHPX}).KernelArgs()
	cfg.QMPSock = "tcp:127.0.0.1:45001"
	cfg.SerialSock = "tcp:127.0.0.1:45002"
	cfg.AgentSock = "tcp:127.0.0.1:45003"
	cfg.StreamSock = "tcp:127.0.0.1:45004"
	cfg.Network = Network{Mode: NetCluster, LinkSock: "tcp:127.0.0.1:31110", MAC: "52:54:00:01:00:0a"}
	args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	for _, want := range []string{
		"-accel whpx,kernel-irqchip=off -machine vmport=off -cpu host,-xsave -no-reboot",
		"-qmp tcp:127.0.0.1:45001,server=on,wait=off",
		"socket,id=ser0,host=127.0.0.1,port=45002,server=on,wait=off",
		"socket,id=pvmagent,host=127.0.0.1,port=45003,server=on,wait=off,nodelay=on",
		"socket,id=pvmstream,host=127.0.0.1,port=45004,server=on,wait=off,nodelay=on -device " + StreamPortDevice,
		"stream,id=net0,server=off,addr.type=inet,addr.host=127.0.0.1,addr.port=31110",
	} {
		if !strings.Contains(j, want) {
			t.Errorf("args missing %q\nargs: %s", want, j)
		}
	}
}

func TestBuildArgsWHPXWithoutNoxsaveKeepsQemu64(t *testing.T) {
	args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, testCfg(AccelWHPX))
	if err != nil {
		t.Fatal(err)
	}
	j := joined(args)
	if !strings.Contains(j, "-cpu qemu64") || strings.Contains(j, "-cpu host") {
		t.Fatalf("guest without noxsave must keep qemu64: %s", j)
	}
}

// no9p skips a test on Windows: Windows QEMU has no virtio-9p.
func no9p(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows QEMU has no virtio-9p")
	}
}

func TestBuildArgsVirgl(t *testing.T) {
	cfg := testCfg(AccelHVF)
	cfg.GPU = true
	args, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s := joined(args); !strings.Contains(s, "-display none") || strings.Contains(s, "egl-headless") || strings.Contains(s, VirglDevice) {
		t.Errorf("without virgl: %s", s)
	}
	cfg.Virgl = true
	args, err = BuildArgs(&Toolchain{FirmwareDir: "/fw", Caps: Caps{Virgl: true}, Declares: map[string]bool{DeclareVirgl: true}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := joined(args)
	if !strings.Contains(s, "-display egl-headless") || !strings.Contains(s, "-device "+VirglDevice) {
		t.Errorf("virgl must use egl-headless and %s: %s", VirglDevice, s)
	}
	if strings.Contains(s, "-display none") || strings.Contains(s, "virtio-gpu-pci") {
		t.Errorf("virgl replaces the plain display and GPU: %s", s)
	}
}

func TestHasVirgl(t *testing.T) {
	for _, tc := range []struct {
		declared, probed, want bool
	}{{true, true, true}, {true, false, false}, {false, true, false}, {false, false, false}} {
		tcn := &Toolchain{Caps: Caps{Virgl: tc.probed}, Declares: map[string]bool{DeclareVirgl: tc.declared}}
		if got := tcn.HasVirgl(); got != tc.want {
			t.Errorf("declared %v probed %v: HasVirgl %v, want %v", tc.declared, tc.probed, got, tc.want)
		}
	}
}

func TestBuildArgsRefusesVirglWithoutIt(t *testing.T) {
	cfg := testCfg(AccelHVF)
	cfg.Virgl = true
	if _, err := BuildArgs(&Toolchain{FirmwareDir: "/fw"}, cfg); err == nil || !strings.Contains(err.Error(), "--no-virgl") {
		t.Fatalf("virgl on a build without it must be refused: %v", err)
	}
}
