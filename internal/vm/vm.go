package vm

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/keys"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
)

const (
	ShareNone    = "none"
	SharePrivate = "private"
	ShareGlobal  = "global"
)

type Spec struct {
	Name  string `json:"name"`
	Image string `json:"image"` // e.g. ubuntu:24.04
	Role  string `json:"role"`  // user | gateway
	User  string `json:"user"`
	// GuestUID pins the guest user's uid to the host user's uid so 9p
	// shares behave sanely (same trick as lima/docker-desktop).
	GuestUID int    `json:"guest_uid"`
	CPUs     int    `json:"cpus"`
	MemMB    int    `json:"mem_mb"`
	DiskGB   int    `json:"disk_gb"`
	SSHPort  int    `json:"ssh_port"` // slirp hostfwd (gateways only)
	BaseDisk string `json:"base_disk"`
	// Golden is the golden image version the VM was cloned from
	// (0 = plain base image). Golden clones skip first-boot apt.
	Golden  int  `json:"golden,omitempty"`
	GPU     bool `json:"gpu,omitempty"`
	Balloon bool `json:"balloon,omitempty"`
	// KernelArgs are guest kernel parameters the accelerator requires.
	// cloud-init installs them into grub, so they apply from the boot
	// after the one that runs cloud-init.
	KernelArgs string `json:"kernel_args,omitempty"`
	// KernelArgsPending is set while the disk may boot a kernel without
	// KernelArgs, as a base image does before cloud-init has run. The VM
	// then runs on the CPU model that is safe without them, and the
	// daemon clears it and cold-boots once grub carries them.
	KernelArgsPending bool `json:"kernel_args_pending,omitempty"`
	// QEMUBuild pins the VM to a registered QEMU build (a pvm-qemu tag or
	// "official"); empty follows the default build.
	QEMUBuild string `json:"qemu_build,omitempty"`
	// Virgl gives the VM a virgl GPU, which needs a build that declares
	// virgl; see qemu.VMConfig.Virgl.
	Virgl bool `json:"virgl,omitempty"`
	// VirglNext asks for the virgl GPU from the VM's next cold start: set
	// while it ran (pvm qemu use --vm --virgl, or pvm Desktop when an
	// app setting needs it), as a GPU can only be added to a stopped VM.
	VirglNext bool `json:"virgl_next,omitempty"`
	// VirglOffNext turns off the virgl GPU at the VM's next cold start
	// when --no-virgl was requested while the VM ran.
	VirglOffNext bool `json:"virgl_off_next,omitempty"`

	// cluster membership (user VMs)
	ClusterID int    `json:"cluster_id,omitempty"`
	IP        string `json:"ip,omitempty"`
	MAC       string `json:"mac,omitempty"`

	CreatedAt  time.Time    `json:"created_at"`
	Mounts     []GuestMount `json:"mounts,omitempty"`
	ShareMode  string       `json:"share_mode,omitempty"`
	SSHKeyName string       `json:"ssh_key_name,omitempty"`

	// Region/identity profile. TZ/Locale are applied by cloud-init at
	// first boot; PrevTZ/PrevLocale remember the pre-route values so
	// `route --via direct` can restore them.
	TZ          string `json:"tz,omitempty"`
	Locale      string `json:"locale,omitempty"`
	GitEmail    string `json:"git_email,omitempty"`
	GitName     string `json:"git_name,omitempty"`
	SmbiosSpoof bool   `json:"smbios_spoof,omitempty"`

	// HardwareIdentity pins the QEMU -uuid and per-VM SMBIOS serials.
	UUID          string         `json:"uuid,omitempty"`
	SMBIOSSerials *SMBIOSSerials `json:"smbios_serials,omitempty"`
	PrevTZ        string         `json:"prev_tz,omitempty"`
	PrevLocale    string         `json:"prev_locale,omitempty"`
	// RegionPending is set when the VM's exit changed while it was
	// stopped: the timezone/locale of that exit can only be set in a
	// running guest, so the next start does it before the VM is ready.
	RegionPending bool `json:"region_pending,omitempty"`

	// Autostart starts the VM when the daemon starts at login (pvm
	// autostart), in eco until it is ready.
	Autostart bool `json:"autostart,omitempty"`

	// IdentityReset marks a fresh clone whose guest identity (hostname,
	// machine-id, ssh host keys) must be regenerated after first boot.
	IdentityReset bool `json:"identity_reset,omitempty"`
}

var nameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,31}$`)

func ValidateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("invalid vm name %q (letters/digits/-_, <=32, must start with a letter)", name)
	}
	return nil
}

func (s *Spec) dir(p *paths.Paths) string  { return p.VMDir(s.Name) }
func (s *Spec) Disk(p *paths.Paths) string { return filepath.Join(s.dir(p), "disk.qcow2") }
func (s *Spec) Seed(p *paths.Paths) string { return filepath.Join(s.dir(p), "seed.img") }
func (s *Spec) Vars(p *paths.Paths) string { return filepath.Join(s.dir(p), "vars.fd") }
func (s *Spec) SpecPath(p *paths.Paths) string {
	return filepath.Join(s.dir(p), "vm.json")
}

func Load(p *paths.Paths, name string) (*Spec, error) {
	data, err := os.ReadFile(p.VMs + "/" + name + "/vm.json")
	if err != nil {
		return nil, err
	}
	var spec Spec
	if err := json.Unmarshal(data, &spec); err != nil {
		return nil, err
	}
	if spec.ShareMode == "" {
		spec.ShareMode = ShareGlobal
	}
	if err := ValidateShareMode(spec.ShareMode); err != nil {
		return nil, err
	}
	if spec.SSHKeyName != "" {
		if err := ValidateName(spec.SSHKeyName); err != nil {
			return nil, fmt.Errorf("invalid ssh key name: %w", err)
		}
	}
	return &spec, nil
}

func ListAll(p *paths.Paths) ([]*Spec, error) {
	entries, err := os.ReadDir(p.VMs)
	if err != nil {
		return nil, err
	}
	var out []*Spec
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		s, err := Load(p, e.Name())
		if err != nil {
			errs = append(errs, fmt.Errorf("load vm %s: %w", e.Name(), err))
			continue
		}
		out = append(out, s)
	}
	return out, errors.Join(errs...)
}

func (s *Spec) Save(p *paths.Paths) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(s.SpecPath(p), data, 0o600)
}

func (s *Spec) SSHKeyPath(p *paths.Paths) string {
	if s.SSHKeyName == "" {
		return p.SSHKey()
	}
	return p.VMSSHKey(s.SSHKeyName)
}

func (s *Spec) SharedDir(p *paths.Paths) string {
	if s.Role == "gateway" || s.ShareMode == ShareNone {
		return ""
	}
	if s.ShareMode == SharePrivate {
		return p.VMShare(s.Name)
	}
	return p.Share
}

// HostUID returns a valid unprivileged guest UID aligned with the host user.
// Root and Windows hosts use 1000 because guest uid 0 cannot be created as a normal user.
func HostUID() int {
	return guestUID(os.Getuid())
}

func guestUID(hostUID int) int {
	if hostUID <= 0 {
		return 1000
	}
	return hostUID
}

func (s *Spec) QEMUConfig(p *paths.Paths, accel qemu.Accel, linkSock string) qemu.VMConfig {
	dir := s.dir(p)
	mountDir := ""
	if s.Role != "gateway" {
		mountDir = p.MountDir(s.Name)
	}
	mounts := make([]qemu.Mount, 0, len(s.Mounts))
	for _, m := range s.Mounts {
		slot, _ := qemu.VirtFSSlot(m.Tag)
		mounts = append(mounts, qemu.Mount{Tag: m.Tag, HostPath: p.MountSlot(s.Name, slot), ReadOnly: m.ReadOnly})
	}
	var net qemu.Network
	hotplug := 0
	switch {
	case s.Role == "gateway":
		net = qemu.Network{Mode: qemu.NetSlirp, SSHHostPort: s.SSHPort}
		hotplug = native.PCIRootPorts() // rp10.., one per cluster VM slot
	case linkSock != "":
		net = qemu.Network{Mode: qemu.NetCluster, LinkSock: linkSock, MAC: s.MAC}
	default:
		// no cluster attachment (image bake and other standalone VMs)
		net = qemu.Network{Mode: qemu.NetSlirp, SSHHostPort: s.SSHPort}
	}
	return qemu.VMConfig{
		Name:              s.Name,
		CPUs:              s.CPUs,
		MemMB:             s.MemMB,
		DiskPath:          s.Disk(p),
		SeedPath:          s.Seed(p),
		VarsPath:          s.Vars(p),
		ConsoleLog:        filepath.Join(dir, "console.log"),
		QMPSock:           p.QMPSock(s.Name),
		SerialSock:        p.SerialSock(s.Name),
		AgentSock:         p.AgentSock(s.Name),
		StreamSock:        p.StreamSock(s.Name),
		Network:           net,
		HotplugPorts:      hotplug,
		ShareDir:          s.SharedDir(p),
		NoShare:           s.SharedDir(p) == "",
		MountDir:          mountDir,
		ExtraMounts:       mounts,
		Accel:             accel,
		GuestKernelArgs:   s.KernelArgs,
		KernelArgsPending: s.KernelArgsPending,
		SmbiosSpoof:       s.SmbiosSpoof,
		UUID:              s.UUID,
		SMBIOSSerials:     s.smbiosSerialsArray(),
		GPU:               s.GPU,
		Virgl:             s.Virgl,
		Balloon:           s.Balloon,
	}
}

type SMBIOSSerials struct {
	System  string `json:"system"`
	Board   string `json:"board"`
	Chassis string `json:"chassis"`
}

func (s *Spec) smbiosSerialsArray() [3]string {
	if s.SMBIOSSerials == nil {
		return [3]string{}
	}
	return [3]string{s.SMBIOSSerials.System, s.SMBIOSSerials.Board, s.SMBIOSSerials.Chassis}
}

// EnsureHardwareIdentity assigns a stable random UUIDv4 and SMBIOS serials
// once per VM. Existing identities are never rotated implicitly.
func (s *Spec) EnsureHardwareIdentity() error {
	if s.UUID == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		s.UUID = fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	}
	if s.SMBIOSSerials == nil {
		sys, err := randomSerial()
		if err != nil {
			return err
		}
		board, err := randomSerial()
		if err != nil {
			return err
		}
		chassis, err := randomSerial()
		if err != nil {
			return err
		}
		s.SMBIOSSerials = &SMBIOSSerials{System: sys, Board: board, Chassis: chassis}
	}
	return nil
}

const serialAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func randomSerial() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	for i, v := range b {
		b[i] = serialAlphabet[int(v)%len(serialAlphabet)]
	}
	return string(b[:]), nil
}

// Create builds the VM directory: overlay disk, UEFI vars, seed ISO,
// spec file. It does not start the VM.
func Create(p *paths.Paths, tc *qemu.Toolchain, spec *Spec) error {
	if err := ValidateName(spec.Name); err != nil {
		return err
	}
	if _, err := os.Stat(spec.BaseDisk); err != nil {
		return fmt.Errorf("base image %s not found; run `pvm image fetch %s`", spec.BaseDisk, spec.Image)
	}
	if spec.ShareMode == "" {
		spec.ShareMode = SharePrivate
	}
	if spec.Role == "gateway" {
		spec.ShareMode = ShareNone
	}
	if err := ValidateShareMode(spec.ShareMode); err != nil {
		return err
	}
	dir := spec.dir(p)
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("vm %q already exists", spec.Name)
	}
	if err := os.MkdirAll(p.VMs, 0o700); err != nil {
		return err
	}
	lockPath := filepath.Join(p.VMs, ".creating-"+spec.Name+".lock")
	lock, err := fsutil.TryLock(lockPath)
	if err != nil {
		return fmt.Errorf("vm %q is already being created: %w", spec.Name, err)
	}
	defer func() {
		lock.Unlock()
		_ = os.Remove(lockPath)
	}()
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("vm %q already exists", spec.Name)
	}
	stageDir := filepath.Join(p.VMs, ".creating-"+spec.Name)
	_ = os.RemoveAll(stageDir)
	if err := os.Mkdir(stageDir, 0o700); err != nil {
		return err
	}
	created := false
	defer func() {
		if !created {
			_ = os.RemoveAll(stageDir)
		}
	}()

	if spec.ShareMode == SharePrivate {
		stageShare := filepath.Join(stageDir, "share")
		if err := os.Mkdir(stageShare, 0o755); err != nil {
			return err
		}
		if err := preparePrivateShare(stageShare, spec.GuestUID); err != nil {
			return err
		}
	}
	if err := spec.EnsureHardwareIdentity(); err != nil {
		return fmt.Errorf("generate hardware identity: %w", err)
	}
	spec.SSHKeyName = spec.Name
	sshPub, err := keys.Ensure(spec.SSHKeyPath(p))
	if err != nil {
		return fmt.Errorf("prepare VM SSH key: %w", err)
	}

	overlay := filepath.Join(stageDir, "disk.qcow2")
	createCmd := exec.Command(tc.Img, "create", "-f", "qcow2", "-b", RelativeBacking(p, overlay, spec.BaseDisk), "-F", "qcow2", overlay)
	fsutil.ConfigureHiddenCmd(createCmd)
	out, err := createCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-img create: %v\n%s", err, out)
	}
	if spec.DiskGB > 0 {
		// Never shrink: a golden base may already be larger than the
		// requested size (e.g. baked from a 25G build disk).
		cur, err := virtualSizeGB(tc, overlay)
		if err != nil {
			return err
		}
		if spec.DiskGB > cur {
			resizeCmd := exec.Command(tc.Img, "resize", overlay, fmt.Sprintf("%dG", spec.DiskGB))
			fsutil.ConfigureHiddenCmd(resizeCmd)
			out, err := resizeCmd.CombinedOutput()
			if err != nil {
				return fmt.Errorf("qemu-img resize: %v\n%s", err, out)
			}
		}
	}

	if native.Arch == "arm64" {
		// 64 MiB blank pflash; OVMF formats it on first boot.
		if err := os.WriteFile(filepath.Join(stageDir, "vars.fd"), make([]byte, 64*1024*1024), 0o600); err != nil {
			return err
		}
	}

	ud, err := userData(spec, sshPub, spec.Mounts)
	if spec.Role == "gateway" {
		ud, err = gatewayUserData(spec, sshPub)
	}
	if err != nil {
		return err
	}
	if err := WriteSeed(filepath.Join(stageDir, "seed.img"), ud, metaData(spec)); err != nil {
		return fmt.Errorf("seed image: %w", err)
	}

	spec.CreatedAt = time.Now()
	specData, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(filepath.Join(stageDir, "vm.json"), specData, 0o600); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("vm %q already exists", spec.Name)
	}
	var renameErr error
	for i := 0; i < 5; i++ {
		if renameErr = os.Rename(stageDir, dir); renameErr == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if renameErr != nil {
		return fmt.Errorf("finalize vm dir %s: %w", spec.Name, renameErr)
	}
	created = true
	return nil
}

// Delete removes the VM directory. Caller must stop the VM first.
// Delete removes the VM's folder. On Windows a process that looks up one
// of the VM's socket endpoints while the folder is being removed writes
// its .tcp file back (paths.SocketEndpoint), and the folder is then not
// empty; that can only happen while the folder exists, so another pass
// clears it.
func Delete(p *paths.Paths, name string) error {
	var err error
	for i := 0; i < 5; i++ {
		if err = os.RemoveAll(p.VMDir(name)); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

func UsedSSHPorts(p *paths.Paths) (map[int]bool, error) {
	used := map[int]bool{}
	specs, err := ListAll(p)
	if err != nil {
		return nil, err
	}
	for _, s := range specs {
		if s.SSHPort > 0 {
			used[s.SSHPort] = true
		}
	}
	return used, nil
}
