package image

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// BakeStepSpecs returns the ordered steps of Bake for distro.
func BakeStepSpecs(distro string) []progress.StepSpec {
	p := "bake:" + distro + ":"
	specs := []progress.StepSpec{
		{ID: "download", Label: "Base image download"},
		{ID: "boot", Label: "First boot and cloud-init", HistoryKey: p + "boot"},
		{ID: "prefetch", Label: "Package prefetch", HistoryKey: p + "prefetch"},
	}
	if distro == "ubuntu" {
		specs = append(specs, progress.StepSpec{ID: "firefox_snap", Label: "Firefox snap and content snaps", HistoryKey: p + "firefox_snap"})
	}
	specs = append(specs,
		progress.StepSpec{ID: "apt", Label: "APT upgrade and install", HistoryKey: p + "apt"},
		progress.StepSpec{ID: "config", Label: "System configuration", HistoryKey: p + "config"},
		progress.StepSpec{ID: "shutdown", Label: "Shutdown", HistoryKey: p + "shutdown"},
		progress.StepSpec{ID: "flatten", Label: "Flattening the disk", HistoryKey: p + "flatten"},
		progress.StepSpec{ID: "publish", Label: "Publishing", HistoryKey: p + "publish"},
	)
	return specs
}

type BakeOptions struct {
	Ctx        context.Context // optional cancellation context; nil uses context.Background()
	Spec       string          // e.g. ubuntu:24.04
	P          *paths.Paths
	TC         *qemu.Toolchain
	Accel      qemu.Accel
	Out        io.Writer // progress log
	KeepVM     bool      // keep the build VM after success for debugging
	Fresh      bool      // discard any resumable build VM and start clean
	FetchBase  bool      // download the base image if not cached
	Tracker    *progress.Tracker
	StepPrefix string // e.g. "image" when nested inside create
	BuildCPUs        int
	BuildMem         int
	BuildDisk        int
	Proxy            ProxyConfig
	HTTPClient       *http.Client // optional custom HTTP client for FetchBase
	RestrictNetwork  bool         // QEMU SLIRP restrict=on (fail-closed)
	ReverseProxyAddr string       // host 127.0.0.1:port exposed to guest at 127.0.0.1:18080 via SSH -R
}

type sshRunner struct {
	ctx              context.Context
	key              string
	port             int
	user             string
	reverseProxyAddr string
}

func (r *sshRunner) context() context.Context {
	if r.ctx != nil {
		return r.ctx
	}
	return context.Background()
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
	var args []string
	if r.reverseProxyAddr != "" {
		args = append(args, "-o", "ExitOnForwardFailure=yes", "-R", "127.0.0.1:18080:"+r.reverseProxyAddr)
	}
	args = append(args, r.args("sudo", "bash", "-s")...)
	cmd := exec.CommandContext(r.context(), "ssh", args...)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}

func (r *sshRunner) output(args ...string) (string, error) {
	cmd := exec.CommandContext(r.context(), "ssh", r.args(args...)...)
	b, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

func Bake(o *BakeOptions) (result *GoldenEntry, retErr error) {
	ctx := o.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	stepID := func(id string) string {
		if o.StepPrefix != "" {
			return o.StepPrefix + "/" + id
		}
		return id
	}
	logOut := o.Out
	if o.Tracker != nil {
		// Suppress raw verbose stream on Out when a structured Tracker renders progress.
		logOut = io.Discard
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
	if o.Tracker != nil {
		o.Tracker.Start(stepID("download"), ref.FileName())
	}
	if fi, err := os.Stat(base); err != nil {
		if !o.FetchBase {
			return nil, fmt.Errorf("base image %s not found; run `pvm image fetch %s`", base, o.Spec)
		}
		var baseTotal int64 = -1
		var lastDone int64 = -1
		if _, err := FetchWithClientContext(ctx, o.HTTPClient, ref, o.P.Images, logOut, func(done, total int64, cached bool) {
			if o.Tracker == nil {
				return
			}
			if cached {
				o.Tracker.Done(stepID("download"), fmt.Sprintf("cached (%d MiB)", total>>20), false)
				return
			}
			if baseTotal < 0 || (baseTotal == 0 && total > 0) || done < lastDone {
				baseTotal = total
				lastDone = done
				o.Tracker.SetByteBase(stepID("download"), done, total, ref.FileName())
				return
			}
			lastDone = done
			o.Tracker.UpdateBytes(stepID("download"), done, total, ref.FileName())
		}); err != nil {
			return nil, fmt.Errorf("fetch base image: %w", err)
		}
		if o.Tracker != nil {
			o.Tracker.Done(stepID("download"), ref.FileName(), false)
		}
	} else if o.Tracker != nil {
		o.Tracker.Done(stepID("download"), fmt.Sprintf("cached (%d MiB)", fi.Size()>>20), false)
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
	sealedCleanPath := filepath.Join(o.P.VMDir(name), "sealed-clean")
	sealedUncleanPath := filepath.Join(o.P.VMDir(name), "sealed-unclean")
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
	resumingSealed := false
	if resuming {
		if _, err := os.Stat(sealedCleanPath); err == nil {
			if _, derr := os.Stat(spec.Disk(o.P)); derr == nil {
				resumingSealed = true
			}
		}
		if !resumingSealed {
			if _, err := os.Stat(sealedUncleanPath); err == nil {
				// Build user was already deleted before an unclean shutdown; recreate cleanly.
				stopInst := &qemu.Instance{StatePath: filepath.Join(o.P.VMDir(name), "run.json"), Toolchain: o.TC}
				_ = stopInst.Stop()
				if err := vm.Delete(o.P, name); err != nil {
					return nil, fmt.Errorf("remove sealed build vm %s: %w", name, err)
				}
				resuming = false
			}
		}
	}
	if resumingSealed {
		fmt.Fprintf(logOut, "resuming sealed build vm %s (skipping to flatten)...\n", name)
		if o.Tracker != nil {
			o.Tracker.Log(stepID("flatten"), fmt.Sprintf("resuming sealed build vm %s (skipping to flatten)", name))
			for _, id := range []string{"boot", "prefetch", "firefox_snap", "apt", "config", "shutdown"} {
				o.Tracker.Skip(stepID(id), "resumed from sealed build VM")
			}
		}
	} else {
		if o.Tracker != nil {
			o.Tracker.Start(stepID("boot"), "starting build VM")
		}
		if resuming {
			fmt.Fprintf(logOut, "resuming build vm %s (reusing cached packages)...\n", name)
			if o.Tracker != nil {
				o.Tracker.Detail(stepID("boot"), "resuming build VM (reusing cached packages)")
				o.Tracker.Log(stepID("boot"), fmt.Sprintf("resuming build vm %s (reusing cached packages)", name))
			}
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
				Name: name, Image: o.Spec, Role: "bake", User: "baker",
				ShareMode: vm.ShareNone,
				GuestUID:  vm.HostUID(),
				CPUs:      cpus, MemMB: mem, DiskGB: disk,
				SSHPort: port, BaseDisk: base,
				KernelArgs: qemu.CPUProfile{Accel: o.Accel}.KernelArgs(),
			}
			fmt.Fprintf(logOut, "creating build vm %s (base %s)\n", name, ref.FileName())
			if err := vm.Create(o.P, o.TC, spec); err != nil {
				return nil, err
			}
		}
	}
	if !resumingSealed {
		if _, err := o.P.RefreshVMSockets(name); err != nil {
			return nil, fmt.Errorf("refresh build vm sockets: %w", err)
		}
	}
	cfg := spec.QEMUConfig(o.P, o.Accel, "")
	if o.RestrictNetwork {
		cfg.Network.Restrict = true
	}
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
			fmt.Fprintf(logOut, "build vm %s kept for resume; rerun to continue with cached packages, or pass --fresh to start over\n", name)
			if o.Tracker != nil {
				o.Tracker.Log("", fmt.Sprintf("build vm %s kept for resume; rerun to continue with cached packages, or pass --fresh to start over", name))
			}
			return
		}
		if !o.KeepVM {
			if err := vm.Delete(o.P, name); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("remove build vm %s: %w", name, err))
			}
		}
	}()

	if !resumingSealed {
		if err := inst.Start(); err != nil {
			return nil, fmt.Errorf("start build vm: %w", err)
		}

		r := &sshRunner{ctx: ctx, key: spec.SSHKeyPath(o.P), port: spec.SSHPort, user: spec.User, reverseProxyAddr: o.ReverseProxyAddr}
		// TCG software emulation is extremely slow; build VM may take 20+ minutes to boot.
		// Hardware acceleration is much faster and needs only 10 minutes.
		sshTimeout := 10 * time.Minute
		if o.Accel == qemu.AccelTCG {
			sshTimeout = 30 * time.Minute
			fmt.Fprintf(logOut, "waiting for ssh (cloud-init first boot, TCG mode is slow — may take 20+ minutes)...\n")
		} else {
			fmt.Fprintf(logOut, "waiting for ssh (cloud-init first boot)...\n")
		}
		if o.Tracker != nil {
			o.Tracker.Detail(stepID("boot"), "waiting for SSH and cloud-init")
		}
		if err := waitSSH(r, sshTimeout, cfg.ConsoleLog, logOut); err != nil {
			return nil, err
		}
		if resuming {
			if _, err := r.output("id", "-u", "baker"); err != nil {
				return nil, fmt.Errorf("build vm %s was already sealed (build user removed) and cannot be resumed; rerun with --fresh", name)
			}
		}
		if !resuming && spec.KernelArgs != "" {
			if o.Tracker != nil {
				o.Tracker.Detail(stepID("boot"), "applying kernel arguments")
			}
			if err := applyKernelArgs(logOut, o.P, name, r, inst, cfg, spec.KernelArgs, sshTimeout); err != nil {
				return nil, err
			}
		}

		prov, err := renderProvision(ref.Distro, spec.User, o.Proxy)
		if err != nil {
			return nil, err
		}
		if o.Accel == qemu.AccelTCG {
			fmt.Fprintf(logOut, "provisioning (apt upgrade, docker, xfce desktop — TCG mode is slow, may take 30-60 minutes)...\n")
		} else {
			fmt.Fprintf(logOut, "provisioning (apt upgrade, docker, xfce desktop — this takes a while)...\n")
		}
		// The provision script deletes the build user as its last action, so
		// nothing may ssh in afterwards; parse structured progress markers on the fly.
		parser := newBakeProgressParser(o.Tracker, stepID, logOut)
		provErr := r.runScript(prov, parser)
		parser.Close()
		if provErr != nil {
			if parser.sealed {
				_ = fsutil.AtomicWrite(sealedUncleanPath, []byte("1\n"), 0o600)
			}
			return nil, fmt.Errorf("provision: %w%s", provErr, guestPanicNote(cfg.ConsoleLog))
		}
		if o.Tracker != nil {
			o.Tracker.Done(stepID("config"), "", true)
			o.Tracker.Start(stepID("shutdown"), "QMP powerdown")
		}

		// Graceful ACPI powerdown via QMP; ssh is gone with the build user.
		// The guest powers off quickly, but the qemu process can take minutes
		// to exit under disk io load (discard=unmap, writeback flush): wait for
		// the natural exit with a long ceiling and only escalate at the end.
		fmt.Fprintf(logOut, "shutting down build vm (QMP powerdown)...\n")
		q, err := qemu.DialQMP(inst.Cfg.QMPSock)
		if err != nil {
			_ = fsutil.AtomicWrite(sealedUncleanPath, []byte("1\n"), 0o600)
			return nil, fmt.Errorf("build vm shutdown: %w", err)
		}
		err = q.Powerdown()
		q.Close()
		if err != nil {
			_ = fsutil.AtomicWrite(sealedUncleanPath, []byte("1\n"), 0o600)
			return nil, fmt.Errorf("build vm powerdown: %w", err)
		}
		deadline := time.Now().Add(8 * time.Minute)
		shutStart := time.Now()
		lastBeat := 0
		for {
			st, err := inst.Running()
			if err != nil {
				_ = fsutil.AtomicWrite(sealedUncleanPath, []byte("1\n"), 0o600)
				return nil, err
			}
			if st == nil {
				fmt.Fprintf(logOut, "build vm exited (%.0fs)\n", time.Since(shutStart).Seconds())
				break
			}
			if !time.Now().Before(deadline) {
				_ = fsutil.AtomicWrite(sealedUncleanPath, []byte("1\n"), 0o600)
				if err := inst.Stop(); err != nil {
					return nil, fmt.Errorf("stop build vm: %w", err)
				}
				return nil, fmt.Errorf("build vm did not shut down cleanly; refusing to publish golden image")
			}
			if elapsed := int(time.Since(shutStart).Seconds()); elapsed-lastBeat >= 15 {
				msg := fmt.Sprintf("waiting for build vm to exit (%ds; flushing disk)", elapsed)
				fmt.Fprintf(logOut, "  %s\n", msg)
				if o.Tracker != nil {
					o.Tracker.Detail(stepID("shutdown"), msg)
				}
				lastBeat = elapsed
			}
			if err := ctx.Err(); err != nil {
				_ = fsutil.AtomicWrite(sealedUncleanPath, []byte("1\n"), 0o600)
				return nil, err
			}
			select {
			case <-ctx.Done():
				_ = fsutil.AtomicWrite(sealedUncleanPath, []byte("1\n"), 0o600)
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
		_ = fsutil.AtomicWrite(sealedCleanPath, []byte("1\n"), 0o600)
		if o.Tracker != nil {
			o.Tracker.Done(stepID("shutdown"), "", true)
		}
	}

	if o.Tracker != nil {
		o.Tracker.Start(stepID("flatten"), "converting disk image")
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
		File:          goldenFileName(ref.Distro, ref.Version, version),
		BaseDigest:    digest, BuiltAt: time.Now(),
		Packages:      append(append(goldenPackages(ref.Distro), DesktopPackages...), XpraPackages...),
		KernelArgs:    spec.KernelArgs,
		RecipeVersion: CurrentRecipeVersion,
	}
	if o.TC != nil && o.TC.Build != nil {
		entry.QEMUBuild = o.TC.Build.String()
	}
	if err := os.MkdirAll(GoldenDir(o.P.Images), 0o755); err != nil {
		return nil, err
	}
	dst := filepath.Join(GoldenDir(o.P.Images), entry.File)
	tmp := dst + ".tmp"
	fmt.Fprintf(logOut, "flattening %s -> %s\n", spec.Disk(o.P), dst)
	var convErr strings.Builder
	conv := exec.CommandContext(ctx, o.TC.Img, "convert", "-p", "-O", "qcow2", spec.Disk(o.P), tmp)
	convOut := io.MultiWriter(logOut, &convErr)
	if o.Tracker != nil {
		convOut = io.MultiWriter(newQemuImgProgressWriter(o.Tracker, stepID("flatten")), &convErr)
	}
	conv.Stdout = convOut
	conv.Stderr = convOut
	if err := conv.Run(); err != nil {
		os.Remove(tmp)
		return nil, fmt.Errorf("qemu-img convert: %v\n%s", err, tailString(convErr.String(), 2048))
	}
	if o.Tracker != nil {
		o.Tracker.Done(stepID("flatten"), "100%", true)
		o.Tracker.Start(stepID("publish"), entry.File)
	}
	if err := publishGolden(o.P.Images, tmp, dst, cat, entry); err != nil {
		return nil, err
	}
	if o.Tracker != nil {
		o.Tracker.Done(stepID("publish"), fmt.Sprintf("%s v%d", o.Spec, version), true)
	}
	fmt.Fprintf(logOut, "golden image ready: %s v%d\n", o.Spec, version)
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
func applyKernelArgs(out io.Writer, p *paths.Paths, vmName string, r *sshRunner, inst *qemu.Instance, cfg qemu.VMConfig, args string, sshTimeout time.Duration) error {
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
	if p != nil && vmName != "" {
		if _, err := p.RefreshVMSockets(vmName); err != nil {
			return fmt.Errorf("refresh build vm sockets for kernel args: %w", err)
		}
		cfg.QMPSock = p.QMPSock(vmName)
		cfg.SerialSock = p.SerialSock(vmName)
		cfg.AgentSock = p.AgentSock(vmName)
		cfg.StreamSock = p.StreamSock(vmName)
	}
	inst.Cfg = cfg
	if err := inst.Start(); err != nil {
		return fmt.Errorf("restart build vm for kernel args: %w", err)
	}
	if err := waitSSH(r, sshTimeout, cfg.ConsoleLog, out); err != nil {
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

func waitSSH(r *sshRunner, timeout time.Duration, consoleLog string, out io.Writer) error {
	ctx := r.context()
	deadline := time.Now().Add(timeout)
	start := time.Now()
	var last error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if line := guestPanic(consoleLog); line != "" {
			return fmt.Errorf("build vm kernel panicked before ssh came up: %s", line)
		}
		cmd := exec.CommandContext(ctx, "ssh", r.args("true")...)
		if err := cmd.Run(); err == nil {
			return nil
		} else {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			last = err
		}
		if elapsed := int(time.Since(start).Seconds()); elapsed > 0 && elapsed%15 < 5 {
			if out != nil {
				fmt.Fprintf(out, "  still waiting for ssh (%ds elapsed)\n", elapsed)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return fmt.Errorf("ssh not ready after %s: %v", timeout, last)
}

type bakeProgressParser struct {
	tr            *progress.Tracker
	stepID        func(string) string
	out           io.Writer
	buf           []byte
	curStep       string
	sealed        bool
	prefetchPkgs  int64
	prefetchDoneP int64
	prefetchTotal int64
	prefetchDoneB int64
	aptTotal      int64
	aptSeen       map[string]bool
	snapBaseSet   bool
}

func newBakeProgressParser(tr *progress.Tracker, stepID func(string) string, out io.Writer) *bakeProgressParser {
	return &bakeProgressParser{
		tr:      tr,
		stepID:  stepID,
		out:     out,
		curStep: "boot",
		aptSeen: map[string]bool{},
	}
}

func (p *bakeProgressParser) Write(data []byte) (int, error) {
	p.buf = append(p.buf, data...)
	for {
		i := bytes.IndexAny(p.buf, "\r\n")
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(p.buf[:i]))
		p.buf = p.buf[i+1:]
		if line != "" {
			p.handleLine(line)
		}
	}
	return len(data), nil
}

func (p *bakeProgressParser) Close() error {
	if line := strings.TrimSpace(string(p.buf)); line != "" {
		p.handleLine(line)
	}
	p.buf = nil
	return nil
}

func (p *bakeProgressParser) transition(next string) {
	if p.tr != nil && p.curStep != "" && p.curStep != next {
		p.tr.Done(p.stepID(p.curStep), "", true)
	}
	p.curStep = next
	if p.tr != nil {
		p.tr.Start(p.stepID(next), "")
	}
}

func (p *bakeProgressParser) handleLine(line string) {
	switch {
	case strings.HasPrefix(line, "[pvm:step] "):
		next := strings.TrimSpace(strings.TrimPrefix(line, "[pvm:step] "))
		if next != "" {
			p.transition(next)
		}
		return
	case line == "[pvm:sealed]":
		p.sealed = true
		return
	case strings.HasPrefix(line, "[pvm:prefetch-plan] "):
		fields := strings.Fields(strings.TrimPrefix(line, "[pvm:prefetch-plan] "))
		if len(fields) >= 4 {
			p.prefetchPkgs, _ = strconv.ParseInt(fields[0], 10, 64)
			p.prefetchTotal, _ = strconv.ParseInt(fields[1], 10, 64)
			p.prefetchDoneP, _ = strconv.ParseInt(fields[2], 10, 64)
			p.prefetchDoneB, _ = strconv.ParseInt(fields[3], 10, 64)
			if p.tr != nil && p.prefetchTotal > 0 {
				detail := fmt.Sprintf("%d / %d packages", p.prefetchDoneP, p.prefetchPkgs)
				p.tr.SetByteBase(p.stepID("prefetch"), p.prefetchDoneB, p.prefetchTotal, detail)
			}
		}
		return
	case strings.HasPrefix(line, "[pvm:prefetch-done] "):
		sz, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "[pvm:prefetch-done] ")), 10, 64)
		p.prefetchDoneP++
		if sz > 0 {
			p.prefetchDoneB += sz
		}
		if p.tr != nil && p.prefetchTotal > 0 {
			doneB := min(p.prefetchDoneB, p.prefetchTotal)
			doneP := min(p.prefetchDoneP, p.prefetchPkgs)
			detail := fmt.Sprintf("%d / %d packages", doneP, p.prefetchPkgs)
			p.tr.UpdateBytes(p.stepID("prefetch"), doneB, p.prefetchTotal, detail)
		}
		return
	case strings.HasPrefix(line, "[pvm:snap] "):
		rest := strings.TrimPrefix(line, "[pvm:snap] ")
		parts := strings.SplitN(rest, " ", 3)
		if len(parts) >= 2 && p.tr != nil {
			doneB, _ := strconv.ParseInt(parts[0], 10, 64)
			totalB, _ := strconv.ParseInt(parts[1], 10, 64)
			summary := ""
			if len(parts) == 3 {
				summary = strings.TrimSpace(parts[2])
			}
			if totalB > 0 {
				if !p.snapBaseSet {
					p.snapBaseSet = true
					p.tr.SetByteBase(p.stepID("firefox_snap"), doneB, totalB, summary)
				} else {
					p.tr.UpdateBytes(p.stepID("firefox_snap"), doneB, totalB, summary)
				}
			} else if summary != "" {
				p.tr.Detail(p.stepID("firefox_snap"), summary)
			}
		}
		return
	case strings.HasPrefix(line, "[pvm:apt-total] "):
		p.aptTotal, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "[pvm:apt-total] ")), 10, 64)
		if p.tr != nil && p.aptTotal > 0 {
			p.tr.UpdateCount(p.stepID("apt"), progress.UnitPackages, int64(len(p.aptSeen)), p.aptTotal, fmt.Sprintf("0 / %d packages", p.aptTotal))
		}
		return
	}

	if p.curStep == "apt" && strings.HasPrefix(line, "Setting up ") {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			p.aptSeen[fields[2]] = true
			done := int64(len(p.aptSeen))
			total := max(p.aptTotal, done)
			if p.tr != nil {
				p.tr.UpdateCount(p.stepID("apt"), progress.UnitPackages, done, total, fmt.Sprintf("%d / %d packages", done, total))
			}
		}
	} else if msg, ok := strings.CutPrefix(line, "[provision] "); ok && p.tr != nil && p.curStep != "" {
		if p.curStep == "config" || p.curStep == "boot" {
			p.tr.Detail(p.stepID(p.curStep), strings.TrimSuffix(msg, "..."))
		}
	}

	if p.out != nil {
		fmt.Fprintln(p.out, line)
	}
	if p.tr != nil {
		p.tr.Log(p.stepID(p.curStep), line)
	}
}

var qemuImgPctRe = regexp.MustCompile(`\((\d+(?:\.\d+)?)/100%\)`)

type qemuImgProgressWriter struct {
	tr     *progress.Tracker
	stepID string
	buf    []byte
}

func newQemuImgProgressWriter(tr *progress.Tracker, stepID string) *qemuImgProgressWriter {
	return &qemuImgProgressWriter{tr: tr, stepID: stepID}
}

func (w *qemuImgProgressWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexAny(w.buf, "\r\n")
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(w.buf[:i]))
		w.buf = w.buf[i+1:]
		if m := qemuImgPctRe.FindStringSubmatch(line); len(m) == 2 {
			if pct, err := strconv.ParseFloat(m[1], 64); err == nil {
				n := int64(math.Round(pct))
				w.tr.UpdateCount(w.stepID, progress.UnitPercent, n, 100, fmt.Sprintf("%.0f%%", pct))
			}
		}
	}
	return len(p), nil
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
