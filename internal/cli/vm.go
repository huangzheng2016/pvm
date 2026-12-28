package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

const provisionFollowTimeout = 20 * time.Minute

type vmInfoView struct {
	Spec struct {
		Name          string `json:"name"`
		Image         string `json:"image"`
		Role          string `json:"role"`
		User          string `json:"user"`
		SSHPort       int    `json:"ssh_port"`
		IP            string `json:"ip"`
		CPUs          int    `json:"cpus"`
		MemMB         int    `json:"mem_mb"`
		DiskGB        int    `json:"disk_gb"`
		IdentityReset bool   `json:"identity_reset,omitempty"`
		SSHKeyName    string `json:"ssh_key_name,omitempty"`
		Autostart     bool   `json:"autostart,omitempty"`
		Virgl         bool   `json:"virgl,omitempty"`
	} `json:"spec"`
	Running           bool   `json:"running"`
	PID               int    `json:"pid"`
	Uptime            string `json:"uptime"`
	GatewaySSH        int    `json:"gw_ssh_port"`
	GatewayUser       string `json:"gw_user"`
	GatewaySSHKeyName string `json:"gw_ssh_key_name"`
	Ready             bool   `json:"ready"`
	Stage             struct {
		Stage  string    `json:"stage"`
		Detail string    `json:"detail"`
		Since  time.Time `json:"since"`
	} `json:"stage"`
	Stages []struct {
		Stage  string `json:"stage"`
		Detail string `json:"detail"`
	} `json:"stages"`
	// RunningQEMU is the build a running VM was started with.
	RunningQEMU *struct {
		ID      string `json:"id"`
		Source  string `json:"source"`
		Version string `json:"version"`
	} `json:"running_qemu,omitempty"`
	// Power is how the daemon schedules a running VM (Windows).
	Power *struct {
		Mode   string  `json:"mode"`
		Reason string  `json:"reason"`
		Load   float64 `json:"load"`
		Error  string  `json:"error"`
	} `json:"power"`
}

// powerText is a VM's POWER column: eco, or perf with why it is there.
func powerText(in vmInfoView) string {
	p := in.Power
	if p == nil {
		return "-"
	}
	switch {
	case p.Mode == "eco", p.Mode == "full":
		return p.Mode
	case p.Reason == "busy" || p.Reason == "":
		return p.Mode
	}
	return p.Mode + " (" + p.Reason + ")"
}

type imageBuildOptions struct {
	spec            string
	keep, fresh     bool
	cpus, mem, disk int
}

func parseImageBuildArgs(args []string) (imageBuildOptions, bool) {
	fs := newFlagSet("image build", "<distro:version> [--keep-vm] [--fresh] [--cpus 4] [--mem 6144] [--disk 25]")
	keep := fs.Bool("keep-vm", false, "keep the build VM after success for debugging")
	fresh := fs.Bool("fresh", false, "discard any resumable build VM and start clean")
	cpus := fs.Int("cpus", 4, "build vm vcpus")
	mem := fs.Int("mem", 6144, "build vm memory MB")
	disk := fs.Int("disk", 25, "build vm disk GB")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		args = append(append([]string{}, args[1:]...), args[0])
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fs.Usage()
		return imageBuildOptions{}, false
	}
	return imageBuildOptions{spec: fs.Arg(0), keep: *keep, fresh: *fresh, cpus: *cpus, mem: *mem, disk: *disk}, true
}

func CmdImage(args []string) int {
	if len(args) == 0 {
		return fatalf("usage: pvm image <fetch|build|list|rm|prune|default> [args]")
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	switch args[0] {
	case "fetch":
		imageArgs := scanJSONFlag(args[1:])
		fs := newFlagSet("image fetch", "<distro:version> [--force] [--keyring /trusted/keyring.gpg] [--json]")
		keyring := fs.String("keyring", "", "trusted distribution signing keyring; requires gpgv and signed checksums")
		force := fs.Bool("force", false, "re-download even if a verified copy is cached")
		if len(imageArgs) > 0 && !strings.HasPrefix(imageArgs[0], "-") {
			imageArgs = append(append([]string{}, imageArgs[1:]...), imageArgs[0])
		}
		if err := fs.Parse(imageArgs); err != nil || fs.NArg() != 1 {
			fs.Usage()
			return 2
		}
		ref, err := image.Resolve(fs.Arg(0))
		if err != nil {
			return failErr(err)
		}
		ref.TrustedKeyring = *keyring
		renderer := NewProgressRenderer("Fetch "+fs.Arg(0), jsonOutput)
		tr := progress.NewTracker("image_fetch", fs.Arg(0), []progress.StepSpec{
			{ID: "download", Label: "Base image download"},
		}, nil, renderer.Emit)
		tr.Start("download", ref.FileName())
		var baseTotal int64 = -1
		var lastDone int64 = -1
		path, err := image.FetchWithProgress(ref, p.Images, io.Discard, func(done, total int64, cached bool) {
			if cached {
				tr.Done("download", fmt.Sprintf("cached (%d MiB)", total>>20), false)
				return
			}
			if baseTotal < 0 || (baseTotal == 0 && total > 0) || done < lastDone {
				baseTotal = total
				lastDone = done
				tr.SetByteBase("download", done, total, ref.FileName())
				return
			}
			lastDone = done
			tr.UpdateBytes("download", done, total, ref.FileName())
		}, *force)
		if err != nil {
			tr.Fail("download", progress.ErrInfo{Code: "image_fetch_failed", Message: err.Error()})
			return 1
		}
		tr.Done("download", ref.FileName(), false)
		tr.Complete("completed", map[string]any{"image": fs.Arg(0), "path": path})
		if !jsonOutput {
			fmt.Printf("ok: %s\n", path)
		}
		return 0
	case "build":
		buildArgs := scanJSONFlag(args[1:])
		opts, ok := parseImageBuildArgs(buildArgs)
		if !ok {
			return 2
		}
		return cmdImageBuild(p, opts.spec, opts.keep, opts.fresh, opts.cpus, opts.mem, opts.disk)
	case "default":
		return cmdImageDefault(p, args[1:])
	case "list", "ls":
		return cmdImageList(p, args[1:])
	case "rm", "del":
		return cmdImageRm(p, args[1:])
	case "prune":
		return cmdImagePrune(p, args[1:])
	}
	return fatalf("unknown image subcommand %q", args[0])
}

func cmdImageBuild(p *paths.Paths, spec string, keep, fresh bool, cpus, mem, disk int) int {
	ref, err := image.Resolve(spec)
	if err != nil {
		return failErr(err)
	}
	tc, err := resolveQEMU(p)
	if err != nil {
		return failErr(err)
	}
	accel := qemu.Detect(tc, runtime.GOOS)
	warnTCGAccel(accel)

	renderer := NewProgressRenderer("Bake "+spec, jsonOutput)
	hist := progress.NewHistory(p.StepTimes(), p.StepTimesLock())
	tr := progress.NewTracker("bake", spec, image.BakeStepSpecs(ref.Distro), hist, renderer.Emit)

	entry, err := image.Bake(&image.BakeOptions{
		Spec: spec, P: p, TC: tc, Accel: accel,
		Out: os.Stderr, FetchBase: true, Tracker: tr,
		KeepVM: keep, Fresh: fresh, BuildCPUs: cpus, BuildMem: mem, BuildDisk: disk,
		Proxy: image.ProxyConfigFromEnv(),
	})
	if err != nil {
		tr.Fail(tr.ActiveStep(), progress.ErrInfo{
			Code:       "bake_failed",
			Message:    err.Error(),
			NextAction: "pvm image build " + spec,
			Retryable:  true,
		})
		if !jsonOutput {
			fmt.Fprintf(os.Stderr, "run again (resumes build VM): pvm image build %s\n", spec)
		}
		return 1
	}
	tr.Complete("completed", map[string]any{"image": spec, "version": entry.Version, "file": entry.File})
	if !jsonOutput {
		fmt.Printf("built golden %s v%d (%s)\n", spec, entry.Version, entry.File)
	}
	return 0
}

func resolveImageSpec(image, distro, version string) (string, error) {
	if distro != "" {
		if image == "" {
			image = distro
		} else if strings.SplitN(image, ":", 2)[0] != distro {
			return "", fmt.Errorf("conflicting --image %q and --distro %q", image, distro)
		}
	}
	if version != "" {
		if image == "" {
			return "", fmt.Errorf("--version requires --image or --distro")
		}
		current := ""
		if i := strings.Index(image, ":"); i >= 0 {
			current = image[i+1:]
		}
		if current != "" && current != version {
			return "", fmt.Errorf("conflicting --image %q and --version %q", image, version)
		}
		if current == "" {
			image += ":" + version
		}
	}
	return image, nil
}

func createStepSpecs(noStart bool) []progress.StepSpec {
	specs := []progress.StepSpec{
		{ID: "image", Label: "Image"},
		{ID: "disk", Label: "Disk", HistoryKey: "create:disk"},
	}
	if !noStart {
		specs = append(specs,
			progress.StepSpec{ID: "gateway", Label: "Gateway and route", HistoryKey: "create:gateway"},
			progress.StepSpec{ID: "boot", Label: "Boot and cloud-init", HistoryKey: "create:boot"},
			progress.StepSpec{ID: "agent", Label: "Guest agent", HistoryKey: "create:agent"},
			progress.StepSpec{ID: "ready", Label: "Ready"},
		)
	}
	return specs
}

func formatCreateRetryCmd(name, spec, user string, cpus, mem, disk int, noStart, noWait, bare bool, tz, locale, gitEmail, gitName, share string, smbiosSpoof bool, qemuBuild string, virgl bool, clipboard, drop, notifications, audio, keyring, passkeys string) string {
	parts := []string{"pvm", "create", "--name", name, "--image", spec, "--user", user}
	if cpus > 0 {
		parts = append(parts, "--cpus", strconv.Itoa(cpus))
	}
	if mem > 0 {
		parts = append(parts, "--mem", strconv.Itoa(mem))
	}
	if disk > 0 {
		parts = append(parts, "--disk", strconv.Itoa(disk))
	}
	if noStart {
		parts = append(parts, "--no-start")
	}
	if noWait {
		parts = append(parts, "--no-wait")
	}
	if bare {
		parts = append(parts, "--base")
	}
	if tz != "" {
		parts = append(parts, "--tz", tz)
	}
	if locale != "" {
		parts = append(parts, "--locale", locale)
	}
	if gitEmail != "" {
		parts = append(parts, "--git-email", gitEmail)
	}
	if gitName != "" {
		parts = append(parts, "--git-name", gitName)
	}
	if share != "" && share != "private" {
		parts = append(parts, "--share", share)
	}
	if smbiosSpoof {
		parts = append(parts, "--smbios-spoof")
	}
	if qemuBuild != "" {
		parts = append(parts, "--qemu", qemuBuild)
	}
	if virgl {
		parts = append(parts, "--virgl")
	}
	if clipboard != "" {
		parts = append(parts, "--clipboard", clipboard)
	}
	if drop != "" {
		parts = append(parts, "--drop", drop)
	}
	if notifications != "" {
		parts = append(parts, "--notifications", notifications)
	}
	if audio != "" {
		parts = append(parts, "--audio", audio)
	}
	if keyring != "" {
		parts = append(parts, "--keyring", keyring)
	}
	if passkeys != "" {
		parts = append(parts, "--passkeys", passkeys)
	}
	for i, a := range parts {
		if strings.ContainsAny(a, " \t") {
			parts[i] = strconv.Quote(a)
		}
	}
	return strings.Join(parts, " ")
}

func printCreateRecoveryHint(w io.Writer, name, retryCmd, code, recovery string, vmCreated bool, inBake bool) {
	if !vmCreated {
		if code == "already_exists" {
			fmt.Fprintf(w, "vm %s already exists; inspect with: pvm list\n", name)
			return
		}
		if inBake {
			fmt.Fprintf(w, "run again (resumes build VM): %s\n", retryCmd)
		} else {
			fmt.Fprintf(w, "run again: %s\n", retryCmd)
		}
		return
	}
	switch recovery {
	case "recreate":
		fmt.Fprintf(w, "vm %s exists; delete and create again:\n  pvm rm %s -y\n  %s\n", name, name, retryCmd)
	case "start":
		fmt.Fprintf(w, "vm %s exists; run again:\n  pvm start %s\nor delete and create again:\n  pvm rm %s -y\n  %s\n", name, name, name, retryCmd)
	default:
		fmt.Fprintf(w, "vm %s exists; start again:\n  pvm stop %s\n  pvm start %s\nor delete and create again:\n  pvm rm %s -y\n  %s\n", name, name, name, name, retryCmd)
	}
}

func CmdCreate(args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("create", "--image ubuntu:26.04 | --distro ubuntu --version 26.04 --name dev1 [--user U] [--cpus 2] [--mem 4096] [--disk 20] [--exit <via>] [--app <id>...] [--qemu <tag>|official] [--virgl] [--no-start] [--detach] [--resume] [--attach] [--cancel] [--list] [--json]")
	imageSpec := fs.String("image", "", "image spec, e.g. ubuntu:26.04 or debian:13")
	distro := fs.String("distro", "", "distro alias for --image (e.g. debian)")
	version := fs.String("version", "", "version alias for --image (e.g. 13)")
	name := fs.String("name", "", "vm name")
	user := fs.String("user", "", "guest username (interactive prompt if empty)")
	cpus := fs.Int("cpus", 0, "vcpus")
	mem := fs.Int("mem", 0, "memory MB")
	disk := fs.Int("disk", 0, "disk GB")
	noStart := fs.Bool("no-start", false, "create but do not start")
	noWait := fs.Bool("no-wait", false, "return immediately after boot instead of following provisioning")
	detach := fs.Bool("detach", false, "start creation in the daemon background pipeline and return immediately")
	attach := fs.Bool("attach", false, "attach to a running daemon creation pipeline (Ctrl+C detaches without cancelling)")
	resume := fs.Bool("resume", false, "resume an interrupted or failed daemon creation pipeline")
	cancel := fs.Bool("cancel", false, "cancel a running daemon creation pipeline or discard a saved checkpoint")
	deleteOnCancel := fs.Bool("delete", false, "with --cancel, also delete the partially created VM")
	listJobs := fs.Bool("list", false, "list active, interrupted, and failed daemon creation pipelines")
	bare := fs.Bool("base", false, "create from the plain base image (skip golden, no auto-bake)")
	tz := fs.String("tz", "", "guest timezone (IANA, e.g. America/Los_Angeles; default UTC)")
	locale := fs.String("locale", "", "guest locale (default en_US.UTF-8)")
	gitEmail := fs.String("git-email", "", "git user.email in the guest (never copied from the host)")
	gitName := fs.String("git-name", "", "git user.name in the guest")
	share := fs.String("share", "private", "share mode: private | global | none")
	smbiosSpoof := fs.Bool("smbios-spoof", false, "present commodity PC hardware in DMI instead of QEMU defaults")
	qemuBuild := fs.String("qemu", "", "pin the VM to a QEMU build: a pvm-qemu tag or official (default: follow the default build)")
	virgl := fs.Bool("virgl", false, "give the VM a virgl GPU, which renders OpenGL on the host's GPU (a QEMU build with virgl; no RAM snapshots)")
	exitVia := fs.String("exit", "", "exit, exit group, rule group, direct, noexit, or default")
	var appIDs stringListFlag
	fs.Var(&appIDs, "app", "catalog app id to install once the VM is ready (repeatable or comma-separated)")
	fs.Var(&appIDs, "apps", "comma-separated catalog app ids to install once the VM is ready")
	clipboard := fs.String("clipboard", "", "app clipboard sharing: off, to-guest, to-host or both")
	drop := fs.String("drop", "", "app file drag-and-drop into ~/Downloads: off or on")
	notifications := fs.String("notifications", "", "app notifications forwarded to host OS: off or on")
	audio := fs.String("audio", "", "app audio: out (speakers), both (speakers + host mic) or off")
	audioSilence := fs.String("audio-silence", "", "app audio silence: skip or send")
	renderCPUs := fs.String("render-cpus", "", "vCPUs for Chromium renderers (0 for no limit)")
	scale := fs.String("scale", "", "host window scale: 1, 1.25, 1.5 or 2")
	keyring := fs.String("keyring", "", "app login keyring: off or host (unlocked automatically from host password)")
	passkeys := fs.String("passkeys", "", "app passkeys (WebAuthn / FIDO2): off or host (per-VM host vault with host verification)")
	gpu := fs.String("gpu", "", "app GPU mode: off or gl")
	motion := fs.String("motion", "", "app motion mode: default, system, reduce or full")
	touch := fs.String("touch", "", "app touchscreen mode on Windows hosts: scroll, mouse or off")
	yes := fs.Bool("y", false, "skip interactive functional settings prompts and accept defaults")
	yesLong := fs.Bool("yes", false, "skip interactive functional settings prompts and accept defaults")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 2
	}
	if *name == "" && len(pos) == 1 {
		*name = pos[0]
	} else if len(pos) > 0 {
		fs.Usage()
		return 2
	}

	p, err := mustPaths()
	if err != nil {
		return failErr(err)
	}
	if *listJobs {
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		return cmdCreateList(c)
	}
	if *deleteOnCancel && !*cancel {
		return fatalf("--delete is only valid with --cancel")
	}
	if *cancel {
		if *name == "" {
			return fatalf("usage: pvm create --cancel <name> [--delete]")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		return cmdCreateCancel(c, *name, *deleteOnCancel)
	}
	if *attach {
		if *name == "" {
			return fatalf("usage: pvm create --attach <name>")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		return cmdCreateAttach(c, *name)
	}
	if *resume {
		if *name == "" {
			return fatalf("usage: pvm create --resume <name> [--detach] [--no-wait]")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return failErr(err)
		}
		return cmdCreateResume(c, *name, *detach, *noWait)
	}

	spec, err := resolveImageSpec(*imageSpec, *distro, *version)
	if err != nil {
		return failErr(err)
	}
	if *share != "private" && *share != "global" && *share != "none" {
		return failErr(errors.New("--share must be private, global, or none"))
	}
	if *name == "" {
		fs.Usage()
		return 2
	}
	if err := vm.ValidateName(*name); err != nil {
		return failErr(err)
	}
	if err := validateCreateAppConfig(*clipboard, *drop, *notifications, *audio, *keyring, *passkeys); err != nil {
		return failErr(err)
	}
	if err := validateExtendedCreateAppConfig(*audioSilence, *renderCPUs, *scale, *gpu, *motion, *touch); err != nil {
		return failErr(err)
	}
	if *user == "" {
		if !stdinIsTTY() {
			return failErr(errors.New("--user is required when stdin is not interactive"))
		}
		*user = promptUsername()
	}
	skipPrompt := *yes || *yesLong || *detach
	if stdinIsTTY() && !jsonOutput && !skipPrompt && *clipboard == "" && *drop == "" && *notifications == "" && *audio == "" && *keyring == "" && *passkeys == "" {
		*clipboard, *drop, *notifications, *audio, *keyring, *passkeys = promptCreateAppSettings(os.Stdin, os.Stdout)
	}

	if spec == "" {
		spec, err = resolveDefaultImage(p)
		if err != nil {
			return failErr(err)
		}
	}
	retryCmd := formatCreateRetryCmd(*name, spec, *user, *cpus, *mem, *disk, *noStart, *noWait, *bare, *tz, *locale, *gitEmail, *gitName, *share, *smbiosSpoof, *qemuBuild, *virgl, *clipboard, *drop, *notifications, *audio, *keyring, *passkeys)
	renderer := NewProgressRenderer("Create "+*name, jsonOutput)
	hist := progress.NewHistory(p.StepTimes(), p.StepTimesLock())
	tr := progress.NewTracker("create", *name, createStepSpecs(*noStart), hist, renderer.Emit)

	failCreate := func(stepID, code, msg, recovery string, vmCreated bool) int {
		next := retryCmd
		if vmCreated {
			if recovery == "recreate" {
				next = fmt.Sprintf("pvm rm %s -y", *name)
			} else if recovery == "start" {
				next = fmt.Sprintf("pvm start %s", *name)
			} else {
				next = fmt.Sprintf("pvm stop %s", *name)
			}
		} else if code == "already_exists" {
			next = "pvm list"
		}
		tr.Fail(stepID, progress.ErrInfo{
			Code:       code,
			Message:    msg,
			FailedStep: stepID,
			VMCreated:  progress.BoolPtr(vmCreated),
			Recovery:   recovery,
			NextAction: next,
			Retryable:  !vmCreated && code != "already_exists",
		})
		if !jsonOutput {
			printCreateRecoveryHint(os.Stderr, *name, retryCmd, code, recovery, vmCreated, strings.HasPrefix(stepID, "image/"))
		}
		return 1
	}

	if *tz != "" {
		if err := vm.ValidateTZ(*tz); err != nil {
			return failCreate("image", "invalid_input", err.Error(), "", false)
		}
	}
	if *locale != "" {
		if _, err := vm.NormalizeLocale(*locale); err != nil {
			return failCreate("image", "invalid_input", err.Error(), "", false)
		}
	}
	if err := vm.ValidateSpec(&vm.Spec{User: *user, GitEmail: *gitEmail, GitName: *gitName}, nil); err != nil {
		return failCreate("image", "invalid_input", err.Error(), "", false)
	}
	if _, err := image.Resolve(spec); err != nil {
		return failCreate("image", "invalid_input", err.Error(), "", false)
	}
	if *virgl && !image.SupportsVirgl(spec) {
		return failCreate("image", "state_conflict", fmt.Sprintf("--virgl: image %s does not support the virgl GPU (its TigerVNC is older than 1.14 and lacks DRI3 -rendernode; Ubuntu 26.04 and Debian 13 have it)", spec), "", false)
	}

	supports9p := true
	if runtime.GOOS == "windows" || *qemuBuild != "" || *virgl {
		tc, err := resolveQEMUBuild(p, *qemuBuild)
		if err != nil {
			return failCreate("image", "qemu_unavailable", err.Error(), "", false)
		}
		supports9p = tc.SupportsVirtio9p()
		if *virgl && !tc.HasVirgl() {
			return failCreate("image", "state_conflict", fmt.Sprintf("--virgl: %s has no virgl GPU validated by this pvm; see pvm qemu ls", tc.Build.Label()), "", false)
		}
	}
	shareMode, warning, err := nativeShareMode(*share, shareFlagExplicit(args), supports9p, runtime.GOOS)
	if err != nil {
		return failCreate("image", "invalid_input", err.Error(), "", false)
	}
	if warning != "" {
		tr.Log("image", "warning: "+warning)
		if !jsonOutput {
			fmt.Fprintln(os.Stderr, "warning: "+warning)
		}
	}
	*share = shareMode

	c, err := ensureDaemon(p)
	if err != nil {
		return failCreate("image", "daemon_unavailable", err.Error(), "", false)
	}
	warnTCG(c)

	body := map[string]any{
		"name": *name, "image": spec, "user": *user,
		"cpus": *cpus, "mem_mb": *mem, "disk_gb": *disk,
		"start": !*noStart, "share_mode": *share,
	}
	if *bare {
		body["no_golden"] = true
	}
	if *tz != "" {
		body["tz"] = *tz
	}
	if *locale != "" {
		body["locale"] = *locale
	}
	if *gitEmail != "" {
		body["git_email"] = *gitEmail
	}
	if *gitName != "" {
		body["git_name"] = *gitName
	}
	if *smbiosSpoof {
		body["smbios_spoof"] = true
	}
	if *qemuBuild != "" {
		body["qemu_build"] = *qemuBuild
	}
	if *virgl {
		body["virgl"] = true
	}
	if *exitVia != "" {
		body["exit"] = *exitVia
	}
	if appCfg := fullCreateAppConfigBody(*clipboard, *drop, *notifications, *audio, *audioSilence, *renderCPUs, *scale, *keyring, *passkeys, *gpu, *motion, *touch); len(appCfg) > 0 {
		body["app_config"] = appCfg
	}
	if len(appIDs) > 0 {
		body["apps"] = []string(appIDs)
	}

	var rec createJobView
	if err := c.Post("/v1/create-jobs", body, &rec); err != nil {
		vmCreated := false
		code := "create_failed"
		recovery := ""
		var ae *daemon.APIError
		if errors.As(err, &ae) {
			if ae.VMCreated != nil {
				vmCreated = *ae.VMCreated
			}
			if ae.Code != "" {
				code = ae.Code
			}
			recovery = ae.Recovery
		}
		return failCreate("image", code, err.Error(), recovery, vmCreated)
	}
	if *detach {
		emitCreateAccepted(*name, rec)
		return 0
	}
	return followCreatePipeline(c, *name, rec.JobID, *noStart, *noWait, true, retryCmd)
}

func validateCreateAppConfig(clipboard, drop, notifications, audio, keyring, passkeys string) error {
	switch clipboard {
	case "", "off", "to-guest", "to-host", "both":
	default:
		return fmt.Errorf("invalid --clipboard %q (want off, to-guest, to-host or both)", clipboard)
	}
	switch drop {
	case "", "off", "on":
	default:
		return fmt.Errorf("invalid --drop %q (want off or on)", drop)
	}
	switch notifications {
	case "", "off", "on":
	default:
		return fmt.Errorf("invalid --notifications %q (want off or on)", notifications)
	}
	switch audio {
	case "", "off", "out", "both":
	default:
		return fmt.Errorf("invalid --audio %q (want off, out or both)", audio)
	}
	switch keyring {
	case "", "off", "host":
	default:
		return fmt.Errorf("invalid --keyring %q (want off or host)", keyring)
	}
	switch passkeys {
	case "", "off", "host":
	default:
		return fmt.Errorf("invalid --passkeys %q (want off or host)", passkeys)
	}
	return nil
}

func createAppConfigBody(clipboard, drop, notifications, audio, keyring, passkeys string) map[string]any {
	body := map[string]any{}
	if clipboard != "" && clipboard != "off" {
		body["clipboard"] = clipboard
	}
	if drop == "on" {
		body["drop"] = true
	}
	if notifications == "on" {
		body["notifications"] = true
	}
	if audio != "" && audio != "out" {
		body["audio"] = audio
	}
	if keyring != "" && keyring != "off" {
		body["keyring"] = keyring
	}
	if passkeys != "" && passkeys != "off" {
		body["passkeys"] = passkeys
	}
	return body
}

// promptCreateAppSettings interactively asks for common VM app settings
// (clipboard, file drop, notifications, audio, keyring, passkeys) with explanations and recommendations.
func promptCreateAppSettings(in io.Reader, out io.Writer) (clipboard, drop, notifications, audio, keyring, passkeys string) {
	r := bufio.NewReader(in)
	ask := func(prompt string) string {
		fmt.Fprint(out, prompt)
		line, _ := r.ReadString('\n')
		return strings.ToLower(strings.TrimSpace(line))
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Functional settings (can be changed later with `pvm app config`):")
	fmt.Fprintln(out, "  [1] Recommended desktop  clipboard=both, drop=on, notifications=on, audio=out, keyring=host, passkeys=host")
	fmt.Fprintln(out, "      (copy/paste, drag-and-drop to ~/Downloads, host notifications, VM speakers only, auto-unlocked keyring, per-VM passkeys)")
	fmt.Fprintln(out, "  [2] Strict isolation     clipboard=off, drop=off, notifications=off, audio=out, keyring=off, passkeys=off  (CLI default)")
	fmt.Fprintln(out, "      (no shared clipboard, file drop, notifications, microphone, host-stored keyring, or passkeys)")
	fmt.Fprintln(out, "  [3] Customize each setting")
	choice := ask("Choose preset [1/2/3, Enter=2]: ")
	switch choice {
	case "1":
		return "both", "on", "on", "out", "host", "host"
	case "", "2":
		return "", "", "", "", "", ""
	}

	fmt.Fprintln(out)
	fmt.Fprintln(out, "1) Clipboard sharing between host and VM windows:")
	fmt.Fprintln(out, "   off (isolated) | to-guest (paste into VM only) | to-host | both (recommended for daily use)")
	switch v := ask("   Clipboard [off/to-guest/to-host/both, Enter=both]: "); v {
	case "":
		clipboard = "both"
	case "off", "to-guest", "to-host", "both":
		clipboard = v
	default:
		clipboard = "off"
	}

	fmt.Fprintln(out, "2) File drag-and-drop into VM windows (uploads into ~/Downloads):")
	fmt.Fprintln(out, "   on (recommended for daily use) | off (isolated)")
	switch v := ask("   File drop [on/off, Enter=on]: "); v {
	case "", "y", "yes", "on":
		drop = "on"
	default:
		drop = "off"
	}

	fmt.Fprintln(out, "3) App notifications on the host (prefixed with [<vm>]):")
	fmt.Fprintln(out, "   on (recommended for daily use) | off (isolated)")
	switch v := ask("   Notifications [on/off, Enter=on]: "); v {
	case "", "y", "yes", "on":
		notifications = "on"
	default:
		notifications = "off"
	}

	fmt.Fprintln(out, "4) Audio forwarding:")
	fmt.Fprintln(out, "   out (VM speakers only, recommended) | both (also exposes host mic to VM) | off (muted)")
	switch v := ask("   Audio [out/both/off, Enter=out]: "); v {
	case "":
		audio = "out"
	case "out", "both", "off":
		audio = v
	default:
		audio = "out"
	}

	fmt.Fprintln(out, "5) Login keyring for GUI apps (e.g. Claude Desktop, browsers):")
	fmt.Fprintln(out, "   host (password kept on host & auto-unlocked so apps stay signed in; recommended)")
	fmt.Fprintln(out, "   off  (left to the VM; apps may prompt for keyring password or sign out after reboot)")
	switch v := ask("   Keyring [host/off, Enter=host]: "); v {
	case "", "y", "yes", "host":
		keyring = "host"
	default:
		keyring = "off"
	}

	fmt.Fprintln(out, "6) Passkeys (WebAuthn / FIDO2 sign-in in guest browsers, isolated per VM on host):")
	fmt.Fprintln(out, "   host (per-VM encrypted vault on host with host verification on every use; recommended)")
	fmt.Fprintln(out, "   off  (no virtual passkey device exposed to the VM)")
	switch v := ask("   Passkeys [host/off, Enter=host]: "); v {
	case "", "y", "yes", "host":
		passkeys = "host"
	default:
		passkeys = "off"
	}
	return clipboard, drop, notifications, audio, keyring, passkeys
}

func promptUsername() string {
	fmt.Print("guest username [pvm]: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return "pvm"
	}
	return line
}

func CmdList(args []string) int {
	args = scanJSONFlag(args)
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	var infos []vmInfoView
	if err := c.Get("/v1/vms", &infos); err != nil {
		return fatalf("%v", err)
	}
	if jsonOutput {
		if infos == nil {
			infos = []vmInfoView{}
		}
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": infos}))
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	// the daemon reports power where it schedules VMs by load (Windows)
	withPower := false
	for _, in := range infos {
		withPower = withPower || in.Power != nil
	}
	header := "NAME\tIMAGE\tROLE\tSTATUS\tIP\tCPU\tMEM\tUSER\tUPTIME"
	if withPower {
		header += "\tPOWER"
	}
	fmt.Fprintln(tw, header)
	var failed, slow []string
	now := time.Now()
	for _, in := range infos {
		if in.Spec.Role == "bake" {
			continue
		}
		status, hint := vmState(in)
		if hint != "" {
			failed = append(failed, fmt.Sprintf("%s failed: %s", in.Spec.Name, hint))
		}
		if d, ok := stageAge(in, now); ok {
			status = strings.TrimSuffix(status, ")") + ", " + shortAge(d) + ")"
			if d >= slowStage && in.Stage.Detail != "" {
				slow = append(slow, fmt.Sprintf("%s in %s for %s: %s; follow it: pvm logs %s --follow", in.Spec.Name, in.Stage.Stage, shortAge(d), in.Stage.Detail, in.Spec.Name))
			}
		}
		ip := in.Spec.IP
		if ip == "" {
			ip = "-"
		}
		role := in.Spec.Role
		mem := fmt.Sprintf("%dM", in.Spec.MemMB)
		if in.Spec.MemMB >= 1024 && in.Spec.MemMB%1024 == 0 {
			mem = fmt.Sprintf("%dG", in.Spec.MemMB/1024)
		}
		line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s",
			in.Spec.Name, in.Spec.Image, role, status, ip, in.Spec.CPUs, mem, in.Spec.User, in.Uptime)
		if withPower {
			line += "\t" + powerText(in)
		}
		fmt.Fprintln(tw, line)
	}
	tw.Flush()
	for _, line := range append(failed, slow...) {
		fmt.Fprintln(os.Stderr, "pvm:", line)
	}
	return 0
}

// slowStage is how long a start stage runs before list says what it is
// doing, such as cloud-init installing packages over a slow mirror.
const slowStage = 2 * time.Minute

// stageAge is how long a starting VM has been in its current stage; a
// daemon that does not report it, or a VM not starting, gives false.
func stageAge(in vmInfoView, now time.Time) (time.Duration, bool) {
	if !in.Running || in.Ready || in.Spec.Role == "gateway" || in.Stage.Since.IsZero() {
		return 0, false
	}
	switch in.Stage.Stage {
	case "", "ready", "failed":
		return 0, false
	}
	return max(now.Sub(in.Stage.Since), 0), true
}

func shortAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// vmState maps a list entry to its STATUS cell and, for a failed VM, the
// daemon's hint. Gateways have no readiness stages, so they stay "running".
// A running VM without stages is one a restarted daemon has not probed yet.
func vmState(in vmInfoView) (state, hint string) {
	switch {
	case !in.Running:
		return "stopped", ""
	case in.Spec.Role == "gateway":
		return "running", ""
	case in.Ready:
		return "ready", ""
	case in.Stage.Stage == "failed":
		return "failed", in.Stage.Detail
	case in.Stage.Stage == "" || in.Stage.Stage == "ready":
		return "starting", ""
	}
	return "starting (" + in.Stage.Stage + ")", ""
}

func cmdVMSimple(args []string, action string) int {
	if len(args) < 1 {
		return fatalf("usage: pvm %s <name>", action)
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	name := args[0]
	start := time.Now()
	if err := c.Post(fmt.Sprintf("/v1/vms/%s/%s", name, action), nil, nil); err != nil {
		return fatalf("%v", err)
	}
	if action == "stop" {
		fmt.Printf("%s %s (%.0fs)\n", action, name, time.Since(start).Seconds())
	} else {
		fmt.Printf("%s %s\n", action, name)
	}
	return 0
}

func CmdStart(args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("start", "[<vm>] [--no-wait] [--json]")
	noWait := fs.Bool("no-wait", false, "return after QEMU starts instead of waiting for provisioning")
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if name == "" {
		if fs.NArg() > 1 {
			fs.Usage()
			return 2
		}
		name = fs.Arg(0)
	} else if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	p, err := mustPaths()
	if err != nil {
		return failErr(err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return failErr(err)
	}
	if name, _, _, err = resolveVM(c, p, name); err != nil {
		return failErr(err)
	}
	warnTCG(c)
	endpoint := fmt.Sprintf("/v1/vms/%s/start?events=1", name)
	if *noWait {
		endpoint += "&wait=0"
	}
	resp, err := c.PostStream(endpoint, nil)
	if err != nil {
		return failErr(err)
	}
	defer resp.Body.Close()
	renderer := NewProgressRenderer("Start "+name, jsonOutput)
	dec := json.NewDecoder(resp.Body)
	var failed bool
	for {
		var ev progress.Event
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return failErr(err)
		}
		renderer.Emit(ev)
		if ev.Type == progress.EventError {
			failed = true
		}
	}
	if failed {
		return 1
	}
	if !jsonOutput {
		fmt.Printf("start %s\n", name)
	}
	return 0
}

func CmdStop(args []string) int { return cmdVMSimple(args, "stop") }

// parseResizeArgs returns the VM and the body of its resize request, or the
// exit code after it has said what is wrong.
func parseResizeArgs(args []string) (name string, body map[string]int, code int) {
	fs := newFlagSet("resize", "<name> [<disk-gb>] [--cpus N] [--mem MB]")
	cpus := fs.Int("cpus", 0, "vcpus")
	mem := fs.Int("mem", 0, "memory MB")
	if err := fs.Parse(flagsFirst(fs, args)); err != nil {
		return "", nil, 2
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if fs.NArg() < 1 || fs.NArg() > 2 || (fs.NArg() == 1 && len(given) == 0) {
		fs.Usage()
		return "", nil, 2
	}
	name = fs.Arg(0)
	// the daemon reads 0 as "leave it", so a given 0 is refused here
	body = map[string]int{}
	if given["cpus"] {
		if *cpus < 1 {
			return "", nil, fatalf("--cpus must be a positive whole number")
		}
		body["cpus"] = *cpus
	}
	if given["mem"] {
		if *mem < 1 {
			return "", nil, fatalf("--mem must be a positive whole number of MB")
		}
		body["mem_mb"] = *mem
	}
	if fs.NArg() == 2 {
		gb, err := strconv.Atoi(fs.Arg(1))
		if err != nil || gb < 1 {
			return "", nil, fatalf("size must be a whole number of GB, e.g. `pvm resize %s 40`", name)
		}
		body["size_gb"] = gb
	}
	return name, body, 0
}

func CmdResize(args []string) int {
	name, body, code := parseResizeArgs(args)
	if code != 0 {
		return code
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	var resp map[string]any
	if err := c.Post(fmt.Sprintf("/v1/vms/%s/resize", name), body, &resp); err != nil {
		return fatalf("%v", err)
	}
	if n, ok := body["cpus"]; ok {
		fmt.Printf("%s: cpus set to %d\n", name, n)
	}
	if n, ok := body["mem_mb"]; ok {
		fmt.Printf("%s: memory set to %d MB\n", name, n)
	}
	if n, ok := body["size_gb"]; ok {
		fmt.Printf("%s: disk resized to %dG\n", name, n)
	}
	if note, _ := resp["note"].(string); note != "" {
		fmt.Println(note)
	}
	return 0
}

func CmdRm(args []string) int {
	fs := newFlagSet("rm", "<name> [-y|--force]")
	yes := fs.Bool("y", false, "confirm deletion (non-interactive)")
	force := fs.Bool("force", false, "alias for -y")
	if err := fs.Parse(partitionFlags(args)); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return 2
	}
	name := fs.Arg(0)
	confirmed := *yes || *force
	if !confirmed && !stdinIsTTY() {
		return fatalf("refusing to delete %q without confirmation (non-interactive stdin); use -y to confirm", name)
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	prefix := "note: "
	if !confirmed {
		prefix = "  "
	}
	for _, n := range vmRmWorkspaceNotes(p, c, name) {
		fmt.Fprintln(os.Stderr, prefix+n)
	}
	if !confirmed && !confirmAction(os.Stdin, os.Stderr, fmt.Sprintf("delete VM '%s' (disk + metadata)?", name)) {
		fmt.Fprintln(os.Stderr, "aborted")
		return 1
	}
	if err := c.Delete("/v1/vms/"+name, nil); err != nil {
		return fatalf("%v", err)
	}
	fmt.Printf("removed %s\n", name)
	if cleared, err := ClearDefaultVMIfRemoved(p, name); err != nil {
		return fatalf("%s was the default vm and the setting could not be cleared: %v\nclear it with `pvm default --clear`", name, err)
	} else if cleared {
		fmt.Printf("%s was the default vm; the setting is cleared\n", name)
	}
	return 0
}

func CmdSSH(args []string) int {
	fs := newFlagSet("ssh", "[-t|--tty] [-T|--no-tty] [--yes] [<vm>] [command...]")
	var forceTTY, disableTTY, yes bool
	fs.BoolVar(&forceTTY, "t", false, "force a pseudo-terminal")
	fs.BoolVar(&forceTTY, "tty", false, "force a pseudo-terminal")
	fs.BoolVar(&disableTTY, "T", false, "disable pseudo-terminal allocation")
	fs.BoolVar(&disableTTY, "no-tty", false, "disable pseudo-terminal allocation")
	fs.BoolVar(&yes, "yes", false, "start a stopped vm without asking")
	fs.BoolVar(&yes, "y", false, "shorthand for --yes")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if forceTTY && disableTTY {
		return fatalf("-t and -T are mutually exclusive")
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	explicit, command, err := splitVMArg(c, fs.Args())
	if err != nil {
		return fatalf("%v", err)
	}
	name, ws, rel, err := resolveVM(c, p, explicit)
	if err != nil {
		return fatalf("%v", err)
	}
	if err := vmUp(c, name, yes); err != nil {
		return fatalf("%v", err)
	}
	dir, _ := guestDir(ws, rel)
	root := ""
	if ws != nil {
		root = ws.GuestPath
	}
	return runSSH(p, c, name, command, sshOpts{forceTTY: forceTTY, disableTTY: disableTTY, dir: dir, root: root, agentDir: agentWorkspaceDir(ws, rel)})
}

// splitVMArg takes the leading VM name off args when it names a VM, so
// `pvm ssh dev1 ls` and `pvm ssh ls` both work. Anything else is the
// command, run in the default VM; a mistyped name then fails in the guest
// as an unknown command, never as an action on another machine. A
// leading "--" ends the check: `pvm ssh -- dev1` runs dev1.
func splitVMArg(c *daemon.Client, args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, nil
	}
	if args[0] == "--" {
		return "", args[1:], nil
	}
	known, err := isVMName(c, args[0])
	if err != nil {
		return "", nil, err
	}
	if known {
		return args[0], args[1:], nil
	}
	return "", args, nil
}

func isVMName(c *daemon.Client, s string) (bool, error) {
	var infos []vmInfoView
	if err := c.Get("/v1/vms", &infos); err != nil {
		return false, err
	}
	for _, in := range infos {
		if in.Spec.Name == s {
			return true, nil
		}
	}
	return false, nil
}

type sshOpts struct {
	forceTTY, disableTTY bool
	// dir is where the session starts. A login falls back to root when dir
	// is missing in the VM; a command fails instead of running elsewhere.
	dir, root string
	// agentDir is where the agent fallback starts; empty for reverse sshfs
	// mounts, which root cannot enter.
	agentDir string
}

// workspaceCD is the shell prefix that enters o.dir. A login session
// falls back to the workspace root, since a sync workspace may not have
// every host folder yet; a command stops, since running it in another
// directory could change the wrong files.
func (o sshOpts) workspaceCD(login bool) string {
	if o.dir == "" {
		return ""
	}
	if login && o.root != "" && o.dir != o.root {
		return "{ cd " + sshShellQuote(o.dir) + " 2>/dev/null || { echo " +
			sshShellQuote("pvm: "+o.dir+" is not in the vm; starting in "+o.root) + " >&2; cd " + sshShellQuote(o.root) + "; }; } && "
	}
	return "cd " + sshShellQuote(o.dir) + " && "
}

// runSSH opens the ssh session for `pvm ssh` and `pvm workspace ssh`.
func runSSH(p *paths.Paths, c *daemon.Client, name string, command []string, o sshOpts) int {
	var info vmInfoView
	if err := c.Get("/v1/vms/"+name, &info); err != nil {
		return fatalf("%v", err)
	}
	if !info.Running {
		return fatalf("vm %s is not running; `pvm start %s`", info.Spec.Name, info.Spec.Name)
	}

	sshArgs, target := vmSSHArgs(p, &info)
	login := len(command) == 0
	tty := !o.disableTTY && (o.forceTTY || sshWantsTTY(command, stdinIsTTY(), isTTY(os.Stdout)))
	if tty {
		sshArgs = append(sshArgs, "-tt")
	}
	sshArgs = append(sshArgs, target)
	switch {
	case !login:
		sshArgs = append(sshArgs, o.workspaceCD(false)+sshLoginCommand(command, tty))
	case o.dir != "":
		sshArgs = append(sshArgs, o.workspaceCD(true)+`exec "${SHELL:-/bin/sh}" -l`)
	}

	cmd := exec.Command("ssh", sshArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	var errBuf bytes.Buffer
	cmd.Stderr = io.MultiWriter(os.Stderr, &errBuf)
	if err := cmd.Run(); err != nil {
		// Connection-level failures (exit 255 with a dial error) fall
		// back to the virtio-serial agent channel; remote command
		// failures just propagate their exit code.
		if isSSHConnFailure(err, errBuf.String()) {
			fmt.Fprintf(os.Stderr, "ssh unreachable (%s), using agent channel\n", firstLine(errBuf.String()))
			agentCD := sshOpts{dir: o.agentDir, root: o.root}.workspaceCD(login)
			var execArgs []string
			if !login {
				// The agent channel execs argv directly without a shell;
				// wrap like ssh does so compound commands keep working.
				execArgs = []string{"sh", "-c", agentCD + strings.Join(command, " ")}
			} else {
				fmt.Fprintln(os.Stderr, "note: agent channel has no TTY; starting a line-based bash")
				if agentCD != "" {
					execArgs = []string{"sh", "-c", agentCD + "exec bash -l"}
				} else {
					execArgs = []string{"bash", "-l"}
				}
			}
			return runExec(c, name, execArgs)
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		return fatalf("ssh: %v", err)
	}
	return 0
}

// vmSSHArgs returns the ssh options and login target for a VM, shared by
// `pvm ssh` and workspace transfers.
func vmSSHArgs(p *paths.Paths, info *vmInfoView) ([]string, string) {
	sshArgs := []string{
		"-F", "/dev/null",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "ForwardAgent=no",
		"-i", (&vm.Spec{SSHKeyName: info.Spec.SSHKeyName}).SSHKeyPath(p),
		// host keys rotate freely (fresh VMs, reused IPs/ports)
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ConnectionAttempts=1",
	}
	target := ""
	if info.Spec.Role == "gateway" {
		sshArgs = append(sshArgs, "-p", strconv.Itoa(info.Spec.SSHPort))
		target = fmt.Sprintf("%s@127.0.0.1", info.Spec.User)
	} else {
		// user VMs are reached over their pvm.stream channel, or through
		// the cluster gateway when they have none (sshProxy)
		sshArgs = append(sshArgs, "-o", "ProxyCommand="+sshProxy(info.Spec.Name))
		target = fmt.Sprintf("%s@%s", info.Spec.User, info.Spec.IP)
	}
	return sshArgs, target
}

func sshLoginCommand(command []string, tty bool) string {
	mode := "-lc"
	if tty {
		mode = "-lic"
	}
	return `exec "${SHELL:-/bin/sh}" ` + mode + " " + sshShellQuote(strings.Join(command, " "))
}

func sshShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func sshWantsTTY(commandArgs []string, stdinTTY, stdoutTTY bool) bool {
	return len(commandArgs) == 0 || (stdinTTY && stdoutTTY)
}

func isSSHConnFailure(err error, stderr string) bool {
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 255 {
		return false
	}
	s := strings.ToLower(stderr)
	for _, pat := range []string{"connection refused", "connection timed out", "operation timed out", "no route to host", "connection closed", "connection reset", "stdio forwarding failed", "open failed", "administratively prohibited"} {
		if strings.Contains(s, pat) {
			return true
		}
	}
	return false
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}
