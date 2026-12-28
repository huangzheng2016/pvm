package qemu

import (
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/huangzheng2016/pvm/internal/native"
)

const MaxExtraMounts = 13

// DiskQueues is the boot disk's virtio-blk queue count on every host;
// snapshots record it because migration needs the same device layout.
const DiskQueues = 4

type Mount struct {
	Tag      string
	HostPath string
	ReadOnly bool
}

// VirtFSSlot returns the stable PCI slot and fsdev number for a mount tag.
func VirtFSSlot(tag string) (int, error) {
	if tag == "pvmshare" {
		return 0, nil
	}
	if !strings.HasPrefix(tag, "pvm") {
		return 0, fmt.Errorf("invalid mount tag %q", tag)
	}
	n, err := strconv.Atoi(strings.TrimPrefix(tag, "pvm"))
	if err != nil || n < 0 || n >= MaxExtraMounts {
		return 0, fmt.Errorf("invalid mount tag %q", tag)
	}
	return n + 1, nil
}

func VirtFSID(slot int) string       { return fmt.Sprintf("fs%d", slot) }
func VirtFSRootPort(slot int) string { return fmt.Sprintf("rp%d", slot) }

type NetMode string

const (
	// NetSlirp is QEMU user-mode networking with hostfwd (gateway VMs
	// and standalone VMs such as image bake).
	NetSlirp NetMode = "slirp"
	// NetCluster attaches the only NIC to a cluster L2 segment via a
	// point-to-point stream socket to the gateway VM.
	NetCluster NetMode = "cluster"
)

type Network struct {
	Mode        NetMode
	SSHHostPort int
	LinkSock    string // unix socket or tcp:host:port the gateway listens on
	MAC         string
	Restrict    bool // NetSlirp only: restrict=on blocks all guest outbound NAT/DNS
}

type VMConfig struct {
	Name       string
	CPUs       int
	MemMB      int
	DiskPath   string
	SeedPath   string
	VarsPath   string // per-VM UEFI vars (aarch64)
	ConsoleLog string
	QMPSock    string
	SerialSock string
	AgentSock  string // unix socket or tcp:host:port for the virtio-serial agent channel; empty disables
	// StreamSock is the host end of the pvm.stream port, which needs
	// AgentSock for its virtio-serial bus; empty disables.
	StreamSock string
	Network    Network
	// HotplugPorts pre-creates pcie-root-ports rp10..rp(9+N) so NICs can
	// be hot-added later (pcie.0 itself does not support hotplug).
	// Gateway VMs get one port per possible cluster VM IP octet.
	HotplugPorts int
	ShareDir     string // selected host directory mounted at /share
	NoShare      bool
	MountDir     string // daemon-controlled symlinks/junctions for dynamic mount backends
	ExtraMounts  []Mount
	Accel        Accel
	// CPU picks the CPU arguments; its Accel is replaced by Accel, which a
	// failed start turns into TCG.
	CPU CPUProfile
	// GuestKernelArgs are the kernel args the next boot is known to have,
	// unless KernelArgsPending says the disk may boot without them.
	GuestKernelArgs   string
	KernelArgsPending bool
	// Incoming, when set, appends `-incoming <value>` (RAM snapshot
	// restore, e.g. "exec:/path/pvm __snapshot-pipe-in <file>").
	Incoming string
	// NoVirtFSDevices emits only the 9p backends/root-ports, leaving
	// the front-end devices out; used on restore, where the devices
	// are hot-added via QMP device_add after the migration completes.
	NoVirtFSDevices bool
	// SmbiosSpoof presents common commodity hardware in DMI instead of
	// the QEMU defaults.
	SmbiosSpoof bool
	// UUID pins the guest hardware UUID across reboots; SMBIOSSerials holds
	// the system, board and chassis serials used with SmbiosSpoof.
	UUID          string
	SMBIOSSerials [3]string
	GPU           bool // virtio-gpu display device
	// Virgl turns the GPU into virtio-vga-gl, which renders the guest's
	// OpenGL on the host's GPU through virglrenderer and egl-headless.
	Virgl   bool
	Balloon bool   // virtio-balloon with free-page-reporting and deflate-on-oom
	HostGPU string // Windows DirectX GPU preference: igpu | dgpu | system; empty leaves registry untouched
}

func validateUnixSocketPath(name, path string) error {
	if strings.HasPrefix(path, "tcp:") {
		return nil
	}
	maxLen := maxUnixSocketPathLen()
	if len(path) >= maxLen {
		return fmt.Errorf("%s Unix socket path is %d bytes (maximum %d); use a shorter PVM_HOME", name, len(path), maxLen-1)
	}
	return nil
}

// StreamPortDevice is the -device value of the pvm.stream port; run state
// args containing it show the running VM has the port.
const StreamPortDevice = "virtserialport,chardev=pvmstream,name=pvm.stream"

// VirglDevice is the -device value of a virgl GPU.
const VirglDevice = "virtio-vga-gl"

func keyval(s string) string { return strings.ReplaceAll(s, ",", ",,") }

func chardevSocketArg(id, endpoint, logfile string) string {
	var base string
	if after, ok := strings.CutPrefix(endpoint, "tcp:"); ok {
		host, port, err := net.SplitHostPort(after)
		if err != nil {
			host, port = "127.0.0.1", after
		}
		// Nagle would hold back small writes such as pointer events
		base = fmt.Sprintf("socket,id=%s,host=%s,port=%s,server=on,wait=off,nodelay=on", id, keyval(host), keyval(port))
	} else {
		base = fmt.Sprintf("socket,id=%s,path=%s,server=on,wait=off", id, keyval(endpoint))
	}
	if logfile != "" {
		base += ",logfile=" + keyval(logfile)
	}
	return base
}

func qmpEndpointArg(endpoint string) string {
	if after, ok := strings.CutPrefix(endpoint, "tcp:"); ok {
		return fmt.Sprintf("tcp:%s,server=on,wait=off", keyval(after))
	}
	return fmt.Sprintf("unix:%s,server=on,wait=off", keyval(endpoint))
}

func rngObjectArg() string {
	if runtime.GOOS == "windows" {
		return "rng-builtin,id=rng0"
	}
	return "rng-random,id=rng0,filename=/dev/urandom"
}

// BuildArgs constructs the full qemu argv (excluding the binary itself).
func BuildArgs(t *Toolchain, c *VMConfig) ([]string, error) {
	for _, socket := range []struct{ name, path string }{{"QMP", c.QMPSock}, {"serial", c.SerialSock}, {"agent", c.AgentSock}, {"stream", c.StreamSock}, {"network link", c.Network.LinkSock}} {
		if err := validateUnixSocketPath(socket.name, socket.path); err != nil {
			return nil, err
		}
	}
	if c.CPUs <= 0 {
		c.CPUs = 2
	}
	if c.MemMB <= 0 {
		c.MemMB = 4096
	}
	if max := MaxCPUs(runtime.GOOS); c.CPUs > max {
		return nil, fmt.Errorf("cpus %d exceeds the %s limit of %d", c.CPUs, runtime.GOOS, max)
	}
	// every start comes here; the build may have changed since virgl was
	// turned on, and the VM never starts without the GPU it asked for
	if c.Virgl && (t == nil || !t.HasVirgl()) {
		label := "this QEMU"
		if t != nil && t.Build != nil {
			label = t.Build.Label()
		}
		return nil, fmt.Errorf("%s has a virgl GPU, but %s has none validated by this pvm; pin it to a build that has one (pvm qemu ls), or turn virgl off: pvm qemu use --vm %s --no-virgl", c.Name, label, c.Name)
	}
	args := []string{}

	if native.Arch == "arm64" {
		args = append(args, "-machine", "virt")
		if t.FirmwareDir == "" {
			return nil, fmt.Errorf("aarch64 VMs need UEFI firmware (edk2-aarch64-code.fd); firmware dir unknown")
		}
		code := filepath.Join(t.FirmwareDir, "edk2-aarch64-code.fd")
		args = append(args,
			"-drive", "if=pflash,format=raw,readonly=on,file="+keyval(code),
			"-drive", "if=pflash,format=raw,file="+keyval(c.VarsPath),
		)
	} else {
		// SeaBIOS default; amd64 cloud images are hybrid and boot fine.
		args = append(args, "-machine", "q35")
	}

	if t != nil && t.FirmwareDir != "" {
		args = append(args, "-L", t.FirmwareDir)
	}
	cpu := c.CPU
	cpu.Accel = c.Accel
	args = append(args, cpu.Args(c.GuestKernelArgs, c.KernelArgsPending)...)
	if c.UUID != "" {
		args = append(args, "-uuid", c.UUID)
	}
	if c.SmbiosSpoof {
		// A coherent desktop persona: VMs have no battery/ACPI power
		// supply, so a laptop model would contradict itself. Serials and
		// UUID are unique per VM so spoofed VMs do not cluster by DMI.
		sys := "type=1,manufacturer=Dell Inc.,product=OptiPlex 7010,version=01"
		board := "type=2,manufacturer=Dell Inc.,product=0GY6YJ,version=A01"
		chassis := "type=3,manufacturer=Dell Inc.,version=01"
		if c.UUID != "" {
			sys += ",uuid=" + c.UUID
		}
		if c.SMBIOSSerials[0] != "" {
			sys += ",serial=" + c.SMBIOSSerials[0]
		}
		if c.SMBIOSSerials[1] != "" {
			board += ",serial=" + c.SMBIOSSerials[1]
		}
		if c.SMBIOSSerials[2] != "" {
			chassis += ",serial=" + c.SMBIOSSerials[2]
		}
		args = append(args,
			"-smbios", "type=0,vendor=Dell Inc.,version=2.7.0,date=03/16/2023",
			"-smbios", sys,
			"-smbios", board,
			"-smbios", chassis,
		)
	}
	display := "none"
	if c.Virgl {
		display = "egl-headless"
	}
	args = append(args,
		"-m", strconv.Itoa(c.MemMB),
		"-smp", strconv.Itoa(c.CPUs),
		"-display", display,
		"-chardev", chardevSocketArg("ser0", c.SerialSock, c.ConsoleLog),
		"-serial", "chardev:ser0",
	)
	args = append(args,
		"-drive", fmt.Sprintf("file=%s,format=qcow2,if=none,id=bootdisk,cache=writeback,discard=unmap,detect-zeroes=unmap", keyval(c.DiskPath)),
		"-device", fmt.Sprintf("virtio-blk-pci,drive=bootdisk,num-queues=%d", DiskQueues),
	)
	args = append(args,
		"-drive", fmt.Sprintf("file=%s,format=raw,if=virtio,readonly=on", keyval(c.SeedPath)),
		"-object", rngObjectArg(),
		"-device", "virtio-rng-pci,rng=rng0",
		"-qmp", qmpEndpointArg(c.QMPSock),
	)
	switch {
	case c.Virgl:
		args = append(args, "-device", VirglDevice)
	case c.GPU:
		args = append(args, "-device", "virtio-gpu-pci")
	}
	if c.Balloon {
		// The daemon samples guest memory every few seconds; a sudden
		// allocation outruns it, so the guest may take pages back from
		// the balloon before its OOM killer runs.
		args = append(args, "-device", balloonDevice(t, runtime.GOOS))
	}
	if c.Incoming != "" {
		args = append(args, "-incoming", c.Incoming)
	}

	if c.AgentSock != "" {
		args = append(args,
			"-device", "virtio-serial-pci",
			"-chardev", chardevSocketArg("pvmagent", c.AgentSock, ""),
			"-device", "virtserialport,chardev=pvmagent,name=pvm.agent",
		)
		if c.StreamSock != "" {
			args = append(args,
				"-chardev", chardevSocketArg("pvmstream", c.StreamSock, ""),
				"-device", StreamPortDevice,
			)
		}
	}

	args = append(args, netArgs(c.Network)...)
	for i := 0; i < c.HotplugPorts; i++ {
		// root ports need explicit chassis+addr; slots 8-15 x 8
		// functions = 64 ports, clear of the auto-assigned low slots
		// used by our boot devices. fn0 must declare multifunction so
		// functions 1-7 may share the slot.
		mf := ""
		if i%8 == 0 {
			mf = ",multifunction=on"
		}
		args = append(args, "-device", fmt.Sprintf("pcie-root-port,id=rp%d,bus=pcie.0,addr=0x%x.%d,chassis=%d%s", 10+i, 8+i/8, i%8, i+1, mf))
	}

	if t != nil && !t.SupportsVirtio9p() {
		if !c.NoShare || len(c.ExtraMounts) > 0 {
			return nil, fmt.Errorf("current QEMU build does not support virtio-9p; use --share none, WSL2 mode, or a QEMU build with VirtFS enabled")
		}
		return args, nil
	}

	fs := []Mount{{Tag: "pvmshare", HostPath: c.ShareDir}}
	if c.MountDir != "" {
		fs = make([]Mount, 1+MaxExtraMounts)
		fs[0] = Mount{Tag: "pvmshare", HostPath: c.ShareDir}
		for slot := 1; slot <= MaxExtraMounts; slot++ {
			fs[slot].HostPath = filepath.Join(c.MountDir, fmt.Sprintf("slot%d", slot))
		}
	}
	for _, m := range c.ExtraMounts {
		if c.MountDir == "" {
			return nil, fmt.Errorf("mount %s needs a dynamic mount directory", m.Tag)
		}
		slot, err := VirtFSSlot(m.Tag)
		if err != nil || slot == 0 {
			return nil, fmt.Errorf("invalid extra mount tag %q", m.Tag)
		}
		if fs[slot].Tag != "" {
			return nil, fmt.Errorf("duplicate mount tag %q", m.Tag)
		}
		if m.HostPath == "" {
			return nil, fmt.Errorf("mount %s has an empty backend path", m.Tag)
		}
		fs[slot] = m
	}
	for i, m := range fs {
		if i == 0 && c.NoShare {
			continue
		}
		readOnly := "off"
		if m.ReadOnly {
			readOnly = "on"
		}
		id := VirtFSID(i)
		rp := VirtFSRootPort(i)
		// security_model=none: server does all host I/O as the qemu
		// process user; guest-side enforcement is disabled by mounting
		// with access=any (see cloud-init). mapped-xattr was tried and
		// rejects even root readdir on macOS hosts.
		// Inactive slots keep only their backend and root port. The daemon
		// retargets the backend symlink before hot-adding the front-end.
		args = append(args,
			"-device", fmt.Sprintf("pcie-root-port,id=%s,bus=pcie.0,addr=0x%x,chassis=%d", rp, 0x10+i, 128+i),
			"-fsdev", fmt.Sprintf("local,id=%s,path=%s,security_model=none,readonly=%s", id, keyval(m.HostPath), readOnly),
		)
		if m.Tag != "" && !c.NoVirtFSDevices {
			args = append(args,
				"-device", fmt.Sprintf("virtio-9p-pci-non-transitional,id=%s,fsdev=%s,mount_tag=%s,bus=%s", id, id, m.Tag, rp),
			)
		}
	}
	return args, nil
}

// netArgs renders the -netdev/-device pair for the configured mode.
func netArgs(n Network) []string {
	switch n.Mode {
	case NetCluster:
		// the NIC sits on its own root port so the daemon can
		// hot-replace it (device_del/netdev_add/device_add) after a
		// gateway reboot: stream netdevs have no client reconnect.
		// device id nic0, netdev id net0: QMP object ids share one
		// namespace, so they must differ. slot 0x1e keeps clear of the
		// NIC hotplug range (0x8-0xf) and the 9p share ports (0x10+).
		netdevSpec := fmt.Sprintf("stream,id=net0,server=off,addr.type=unix,addr.path=%s", keyval(n.LinkSock))
		if after, ok := strings.CutPrefix(n.LinkSock, "tcp:"); ok {
			host, port, err := net.SplitHostPort(after)
			if err != nil {
				host, port = "127.0.0.1", after
			}
			netdevSpec = fmt.Sprintf("stream,id=net0,server=off,addr.type=inet,addr.host=%s,addr.port=%s", keyval(host), keyval(port))
		}
		return []string{
			"-device", "pcie-root-port,id=rp-link,bus=pcie.0,addr=0x1e.0,chassis=96",
			"-netdev", netdevSpec,
			"-device", fmt.Sprintf("virtio-net-pci,id=nic0,netdev=net0,mac=%s,bus=rp-link", keyval(n.MAC)),
		}
	default: // NetSlirp
		// Port maps are added over QMP as they are created
		// (QMP.AddHostForward). Windows QEMU polls slirp's sockets with
		// select(), whose fd_set holds 64; libslirp lists listening TCP
		// sockets first, so forwarding the whole map pool up front left
		// UDP and even ssh unpolled.
		fwd := fmt.Sprintf("hostfwd=tcp:127.0.0.1:%d-:22", n.SSHHostPort)
		spec := "user,id=net0,ipv6=off,"
		if n.Restrict {
			spec += "restrict=on,"
		}
		return []string{
			"-netdev", spec + fwd,
			"-device", "virtio-net-pci,netdev=net0",
		}
	}
}

// balloonDevice is the balloon's -device on goos. Free page reporting
// hands the guest's free pages back to the host. qemu on Windows cannot
// discard them unless the build declares ram_discard, and the reports
// then froze the whole guest for seconds while its memory churned
// (measured under WHPX: a 10 ms sleep woke up to 6 s late during
// stress-ng --vm, and 0.08 s without reporting), so it is off there.
func balloonDevice(t *Toolchain, goos string) string {
	reporting := "on"
	if goos == "windows" && (t == nil || !t.Declares[DeclareRAMDiscard]) {
		reporting = "off"
	}
	return "virtio-balloon-pci,free-page-reporting=" + reporting + ",deflate-on-oom=on"
}
