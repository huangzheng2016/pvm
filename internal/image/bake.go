package image

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

type BakeOptions struct {
	Spec      string // e.g. ubuntu:24.04
	P         *paths.Paths
	TC        *qemu.Toolchain
	Accel     qemu.Accel
	Out       io.Writer // progress log
	KeepVM    bool      // keep the build VM after success for debugging
	Fresh     bool      // discard any resumable build VM and start clean
	BuildCPUs int
	BuildMem  int
	BuildDisk int
	Proxy     ProxyConfig
}

type sshRunner struct {
	key  string
	port int
	user string
}

func (r *sshRunner) args(extra ...string) []string {
	base := []string{
		"-F", "/dev/null",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "ForwardAgent=no",
		"-i", r.key,
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		// a panicked or hung guest never closes the connection; without
		// keepalives provisioning would wait on it forever
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=8",
		"-p", strconv.Itoa(r.port),
		fmt.Sprintf("%s@127.0.0.1", r.user),
	}
	return append(base, extra...)
}

func (r *sshRunner) runScript(script string, out io.Writer) error {
	cmd := exec.Command("ssh", r.args("sudo", "bash", "-s")...)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}

func (r *sshRunner) output(args ...string) (string, error) {
	cmd := exec.Command("ssh", r.args(args...)...)
	b, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

func Bake(o *BakeOptions) (result *GoldenEntry, retErr error) {
	if o.Out == nil {
		o.Out = io.Discard
	}
	ref, err := Resolve(o.Spec)
	if err != nil {
		return nil, err
	}
	if err := o.Proxy.validate(); err != nil {
		return nil, err
	}
	if maxCPUs := qemu.MaxCPUs(runtime.GOOS); o.BuildCPUs < 0 || o.BuildCPUs > maxCPUs || o.BuildMem < 0 || o.BuildMem > 1048576 || o.BuildDisk < 0 || o.BuildDisk > 4096 {
		return nil, fmt.Errorf("invalid build resources: cpus 1..%d, mem 128..1048576 MiB, disk 1..4096 GiB (0 uses defaults)", maxCPUs)
	}
	if o.BuildMem > 0 && o.BuildMem < 128 {
		return nil, fmt.Errorf("build memory must be at least 128 MiB")
	}
	base := filepath.Join(o.P.Images, ref.FileName())
	if _, err := os.Stat(base); err != nil {
		return nil, fmt.Errorf("base image %s not found; run `pvm image fetch %s`", base, o.Spec)
	}
	stem := fmt.Sprintf("%s-%s", ref.Distro, ref.Version)
	// vm names reject dots, so the build-vm stem flattens them away.
	nameStem := strings.ReplaceAll(stem, ".", "")

	lock, err := fsutil.TryLock(filepath.Join(o.P.Images, ".bake.lock"))
	if err != nil {
		return nil, fmt.Errorf("another image build may be running: %w", err)
	}
	defer lock.Unlock()
	baseLock, err := fsutil.TryLock(base + ".lock")
	if err != nil {
		return nil, fmt.Errorf("base image is in use by another download or build; retry: %w", err)
	}
	defer baseLock.Unlock()
	cat, err := loadGoldenCatalog(o.P.Images)
	if err != nil {
		return nil, err
	}

	cpus, mem, disk := o.BuildCPUs, o.BuildMem, o.BuildDisk
	if cpus == 0 {
		cpus = 4
	}
	if mem == 0 {
		mem = 6144
	}
	if disk == 0 {
		disk = 25
	}
	name := "bake-" + nameStem
	if o.Fresh {
		if _, err := vm.Load(o.P, name); err == nil {
			stopInst := &qemu.Instance{StatePath: filepath.Join(o.P.VMDir(name), "run.json"), Toolchain: o.TC}
			if err := stopInst.Stop(); err != nil {
				return nil, fmt.Errorf("stop previous build vm %s: %w", name, err)
			}
			if err := vm.Delete(o.P, name); err != nil {
				return nil, fmt.Errorf("remove previous build vm %s: %w", name, err)
			}
		}
	}
	spec, loadErr := vm.Load(o.P, name)
	resuming := loadErr == nil
	if resuming {
		fmt.Fprintf(o.Out, "resuming build vm %s (reusing cached packages)...\n", name)
	} else {
		usedPorts, err := vm.UsedSSHPorts(o.P)
		if err != nil {
			return nil, err
		}
		port, err := vm.AllocSSHPort(usedPorts, vm.SSHPortBase)
		if err != nil {
			return nil, err
		}
		spec = &vm.Spec{
			Name: name, Image: o.Spec, User: "baker",
			ShareMode: vm.ShareNone,
			GuestUID:  vm.HostUID(),
			CPUs:      cpus, MemMB: mem, DiskGB: disk,
			SSHPort: port, BaseDisk: base,
			KernelArgs: qemu.CPUProfile{Accel: o.Accel}.KernelArgs(),
		}
		fmt.Fprintf(o.Out, "creating build vm %s (base %s)\n", name, ref.FileName())
		if err := vm.Create(o.P, o.TC, spec); err != nil {
			return nil, err
		}
	}
	cfg := spec.QEMUConfig(o.P, o.Accel, "")
	instCfg := cfg
	if !resuming {
		instCfg = firstBootConfig(cfg)
	}
	inst := &qemu.Instance{
		Cfg:       instCfg,
		StatePath: filepath.Join(o.P.VMDir(name), "run.json"),
		Toolchain: o.TC,
	}
	defer func() {
		st, err := inst.Running()
		if err == nil && st != nil {
			err = inst.Stop()
		}
		if err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("build vm %s retained because shutdown could not be verified: %w", name, err))
			return
		}
		if retErr != nil && !o.KeepVM {
			fmt.Fprintf(o.Out, "build vm %s kept for resume; rerun to continue with cached packages, or pass --fresh to start over\n", name)
			return
		}
		if !o.KeepVM {
			if err := vm.Delete(o.P, name); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("remove build vm %s: %w", name, err))
			}
		}
	}()
	if err := inst.Start(); err != nil {
		return nil, fmt.Errorf("start build vm: %w", err)
	}

	r := &sshRunner{key: spec.SSHKeyPath(o.P), port: spec.SSHPort, user: spec.User}
	// TCG software emulation is extremely slow; build VM may take 20+ minutes to boot.
	// Hardware acceleration is much faster and needs only 10 minutes.
	sshTimeout := 10 * time.Minute
	if o.Accel == qemu.AccelTCG {
		sshTimeout = 30 * time.Minute
		fmt.Fprintf(o.Out, "waiting for ssh (cloud-init first boot, TCG mode is slow — may take 20+ minutes)...\n")
	} else {
		fmt.Fprintf(o.Out, "waiting for ssh (cloud-init first boot)...\n")
	}
	if err := waitSSH(r, sshTimeout, cfg.ConsoleLog); err != nil {
		return nil, err
	}
	if resuming {
		if _, err := r.output("id", "-u", "baker"); err != nil {
			return nil, fmt.Errorf("build vm %s was already sealed (build user removed) and cannot be resumed; rerun with --fresh", name)
		}
	}
	if !resuming && spec.KernelArgs != "" {
		if err := applyKernelArgs(o.Out, r, inst, cfg, spec.KernelArgs, sshTimeout); err != nil {
			return nil, err
		}
	}

	prov, err := renderProvision(ref.Distro, spec.User, o.Proxy)
	if err != nil {
		return nil, err
	}
	if o.Accel == qemu.AccelTCG {
		fmt.Fprintf(o.Out, "provisioning (apt upgrade, docker, xfce desktop — TCG mode is slow, may take 30-60 minutes)...\n")
	} else {
		fmt.Fprintf(o.Out, "provisioning (apt upgrade, docker, xfce desktop — this takes a while)...\n")
	}
	// The provision script deletes the build user as its last action, so
	// nothing may ssh in afterwards; capture the image list from the log.
	var provLog strings.Builder
	if err := r.runScript(prov, io.MultiWriter(o.Out, &provLog)); err != nil {
		return nil, fmt.Errorf("provision: %w%s", err, guestPanicNote(cfg.ConsoleLog))
	}

	// Graceful ACPI powerdown via QMP; ssh is gone with the build user.
	// The guest powers off quickly, but the qemu process can take minutes
	// to exit under disk io load (discard=unmap, writeback flush): wait for
	// the natural exit with a long ceiling and only escalate at the end.
	fmt.Fprintf(o.Out, "shutting down build vm (QMP powerdown)...\n")
	q, err := qemu.DialQMP(inst.Cfg.QMPSock)
	if err != nil {
		return nil, fmt.Errorf("build vm shutdown: %w", err)
	}
	err = q.Powerdown()
	q.Close()
	if err != nil {
		return nil, fmt.Errorf("build vm powerdown: %w", err)
	}
	deadline := time.Now().Add(8 * time.Minute)
	shutStart := time.Now()
	lastBeat := 0
	for {
		st, err := inst.Running()
		if err != nil {
			return nil, err
		}
		if st == nil {
			fmt.Fprintf(o.Out, "build vm exited (%.0fs)\n", time.Since(shutStart).Seconds())
			break
		}
		if !time.Now().Before(deadline) {
			if err := inst.Stop(); err != nil {
				return nil, fmt.Errorf("stop build vm: %w", err)
			}
			return nil, fmt.Errorf("build vm did not shut down cleanly; refusing to publish golden image")
		}
		if elapsed := int(time.Since(shutStart).Seconds()); elapsed-lastBeat >= 15 {
			fmt.Fprintf(o.Out, "  waiting for build vm to exit (%ds; guests flushing large disks can take minutes)\n", elapsed)
			lastBeat = elapsed
		}
		time.Sleep(2 * time.Second)
	}

	digest, err := fileSHA256(base)
	if err != nil {
		return nil, err
	}
	version := 1
	if ms := cat.match(ref.Distro, ref.Version); len(ms) > 0 {
		version = ms[0].Version + 1
	}
	for {
		_, err := os.Lstat(filepath.Join(GoldenDir(o.P.Images), goldenFileName(ref.Distro, ref.Version, version)))
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return nil, err
		}
		version++
	}
	entry := GoldenEntry{
		Version: version, Distro: ref.Distro, ImageVersion: ref.Version,
		File:       goldenFileName(ref.Distro, ref.Version, version),
		BaseDigest: digest, BuiltAt: time.Now(),
		Packages:   append(append(goldenPackages(ref.Distro), DesktopPackages...), XpraPackages...),
		KernelArgs: spec.KernelArgs,
	}
	if o.TC != nil && o.TC.Build != nil {
		entry.QEMUBuild = o.TC.Build.String()
	}
	if err := os.MkdirAll(GoldenDir(o.P.Images), 0o755); err != nil {
		return nil, err
	}
	dst := filepath.Join(GoldenDir(o.P.Images), entry.File)
	tmp := dst + ".tmp"
	fmt.Fprintf(o.Out, "flattening %s -> %s\n", spec.Disk(o.P), dst)
	var convErr strings.Builder
	conv := exec.Command(o.TC.Img, "convert", "-p", "-O", "qcow2", spec.Disk(o.P), tmp)
	conv.Stdout = io.MultiWriter(o.Out, &convErr)
	conv.Stderr = io.MultiWriter(o.Out, &convErr)
	if err := conv.Run(); err != nil {
		os.Remove(tmp)
		return nil, fmt.Errorf("qemu-img convert: %v\n%s", err, tailString(convErr.String(), 2048))
	}
	if err := publishGolden(o.P.Images, tmp, dst, cat, entry); err != nil {
		return nil, err
	}
	fmt.Fprintf(o.Out, "golden image ready: %s v%d\n", o.Spec, version)
	return &entry, nil
}

// firstBootConfig boots the base image as one without the guest kernel
// args: the cloud image does not carry them until cloud-init has
// installed the grub drop-in, and under WHPX a kernel without noxsave
// must not run on the host CPU model (see qemu.CPUProfile.Args).
func firstBootConfig(cfg qemu.VMConfig) qemu.VMConfig {
	cfg.KernelArgsPending = true
	return cfg
}

// applyKernelArgs waits for cloud-init to install the kernel args into
// grub, then cold-boots the build VM with the full config, the way the
// daemon does for gateways. Provisioning, and with it the systemd upgrade,
// must run on a kernel that has the args.
func applyKernelArgs(out io.Writer, r *sshRunner, inst *qemu.Instance, cfg qemu.VMConfig, args string, sshTimeout time.Duration) error {
	fmt.Fprintf(out, "waiting for cloud-init to install kernel args %q...\n", args)
	if o, err := r.output("sudo", "cloud-init", "status", "--wait"); err != nil {
		return fmt.Errorf("cloud-init wait: %v\n%s", err, o)
	}
	check := "sync"
	for _, a := range strings.Fields(args) {
		check += " && grep -qwF -- '" + a + "' /boot/grub/grub.cfg"
	}
	if o, err := r.output("sudo", "sh", "-c", shellQuote(check)); err != nil {
		return fmt.Errorf("guest grub lacks kernel args %q: %v\n%s", args, err, o)
	}
	fmt.Fprintf(out, "cold-booting build vm to apply kernel args...\n")
	if err := inst.Stop(); err != nil {
		return fmt.Errorf("stop build vm for kernel args: %w", err)
	}
	// The host can release the old QEMU's ssh forward port shortly after
	// the process is gone; restarting before then fails the hostfwd bind.
	if err := waitTCPPortFree(r.port, 15*time.Second); err != nil {
		return fmt.Errorf("restart build vm for kernel args: %w", err)
	}
	inst.Cfg = cfg
	if err := inst.Start(); err != nil {
		return fmt.Errorf("restart build vm for kernel args: %w", err)
	}
	if err := waitSSH(r, sshTimeout, cfg.ConsoleLog); err != nil {
		return err
	}
	cmdline, err := r.output("cat", "/proc/cmdline")
	if err != nil {
		return fmt.Errorf("read guest kernel cmdline: %w", err)
	}
	have := strings.Fields(cmdline)
	for _, a := range strings.Fields(args) {
		if !slices.Contains(have, a) {
			return fmt.Errorf("build vm booted without kernel arg %q (cmdline: %s)", a, cmdline)
		}
	}
	return nil
}

func waitTCPPortFree(port int, timeout time.Duration) error {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(timeout)
	for {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			return l.Close()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("ssh port %d still in use after %s: %v", port, timeout, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// guestPanicNote returns the guest kernel's panic line from the console
// log, formatted for appending to an error, or "" when there is none.
func guestPanicNote(consoleLog string) string {
	if line := guestPanic(consoleLog); line != "" {
		return "\nbuild vm kernel panicked: " + line + "\nrerun with --keep-vm to keep its console log (" + consoleLog + ")"
	}
	return ""
}

func guestPanic(consoleLog string) string {
	f, err := os.Open(consoleLog)
	if err != nil {
		return ""
	}
	defer f.Close()
	const tail = 256 << 10
	if fi, err := f.Stat(); err == nil && fi.Size() > tail {
		f.Seek(fi.Size()-tail, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	i := bytes.LastIndex(b, []byte("Kernel panic - not syncing"))
	if i < 0 {
		return ""
	}
	line := b[i:]
	if j := bytes.IndexAny(line, "\r\n"); j >= 0 {
		line = line[:j]
	}
	return strings.TrimSpace(string(line))
}

func waitSSH(r *sshRunner, timeout time.Duration, consoleLog string) error {
	deadline := time.Now().Add(timeout)
	start := time.Now()
	var last error
	for time.Now().Before(deadline) {
		if line := guestPanic(consoleLog); line != "" {
			return fmt.Errorf("build vm kernel panicked before ssh came up: %s", line)
		}
		cmd := exec.Command("ssh", r.args("true")...)
		if err := cmd.Run(); err == nil {
			return nil
		} else {
			last = err
		}
		if elapsed := int(time.Since(start).Seconds()); elapsed > 0 && elapsed%15 < 5 {
			fmt.Fprintf(os.Stderr, "  still waiting for ssh (%ds elapsed)\n", elapsed)
		}
		time.Sleep(5 * time.Second)
	}
	return fmt.Errorf("ssh not ready after %s: %v", timeout, last)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func tailString(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func publishGolden(imagesDir, tmp, dst string, cat *goldenCatalog, entry GoldenEntry) error {
	if err := os.Link(tmp, dst); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("publish golden image without overwriting existing versions: %w", err)
	}
	os.Remove(tmp)
	cat.Entries = append(cat.Entries, entry)
	if err := cat.save(imagesDir); err != nil {
		if removeErr := os.Remove(dst); removeErr != nil {
			return errors.Join(err, fmt.Errorf("catalog save failed and unpublished golden %s remains; preserve or move it before retrying: %w", entry.File, removeErr))
		}
		return fmt.Errorf("golden publication rolled back after catalog save failed: %w", err)
	}
	return nil
}
