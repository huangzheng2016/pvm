package cli

import (
	"bufio"
	"bytes"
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
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/paths"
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
		return fatalf("usage: pvm image fetch <distro:version> | pvm image build <distro:version> [--keep-vm] | pvm image list")
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	switch args[0] {
	case "fetch":
		fs := newFlagSet("image fetch", "<distro:version> [--force] [--keyring /trusted/keyring.gpg]")
		keyring := fs.String("keyring", "", "trusted distribution signing keyring; requires gpgv and signed checksums")
		force := fs.Bool("force", false, "re-download even if a verified copy is cached")
		imageArgs := args[1:]
		if len(imageArgs) > 0 && !strings.HasPrefix(imageArgs[0], "-") {
			imageArgs = append(append([]string{}, imageArgs[1:]...), imageArgs[0])
		}
		if err := fs.Parse(imageArgs); err != nil || fs.NArg() != 1 {
			fs.Usage()
			return 2
		}
		ref, err := image.Resolve(fs.Arg(0))
		if err != nil {
			return fatalf("%v", err)
		}
		ref.TrustedKeyring = *keyring
		fmt.Printf("fetching %s\n  %s\n", ref.FileName(), ref.URL)
		path, err := image.Fetch(ref, p.Images, os.Stderr, *force)
		if err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("ok: %s\n", path)
		return 0
	case "build":
		opts, ok := parseImageBuildArgs(args[1:])
		if !ok {
			return 2
		}
		return cmdImageBuild(p, opts.spec, opts.keep, opts.fresh, opts.cpus, opts.mem, opts.disk)
	case "default":
		return cmdImageDefault(p, args[1:])
	case "list":
		rest := scanJSONFlag(args[1:])
		if len(rest) != 0 {
			return 2
		}
		imgs, err := image.List(p.Images)
		if err != nil {
			return fatalf("%v", err)
		}
		goldens, err := image.ListGolden(p.Images)
		if err != nil {
			return fatalf("golden catalog: %v", err)
		}
		if jsonOutput {
			if imgs == nil {
				imgs = []image.LocalImage{}
			}
			if goldens == nil {
				goldens = []image.GoldenEntry{}
			}
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"base": imgs, "golden": goldens}}))
		}
		if len(imgs) == 0 && len(goldens) == 0 {
			fmt.Println("no images; run `pvm image fetch ubuntu:26.04`")
			return 0
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tKIND\tSIZE")
		for _, im := range imgs {
			fmt.Fprintf(tw, "%s\tbase\t%d MB\n", im.Name, im.Size>>20)
		}
		for _, g := range goldens {
			path := p.Images + "/golden/" + g.File
			var size int64
			if fi, err := os.Stat(path); err == nil {
				size = fi.Size()
			}
			fmt.Fprintf(tw, "%s\tgolden\t%d MB\n", g.File, size>>20)
		}
		tw.Flush()
		return 0
	}
	return fatalf("unknown image subcommand %q", args[0])
}

func cmdImageBuild(p *paths.Paths, spec string, keep, fresh bool, cpus, mem, disk int) int {
	tc, err := resolveQEMU(p)
	if err != nil {
		return fatalf("%v", err)
	}
	accel := qemu.Detect(tc, runtime.GOOS)
	warnTCGAccel(accel)
	entry, err := image.Bake(&image.BakeOptions{
		Spec: spec, P: p, TC: tc, Accel: accel,
		Out:    os.Stderr,
		KeepVM: keep, Fresh: fresh, BuildCPUs: cpus, BuildMem: mem, BuildDisk: disk,
		Proxy: image.ProxyConfigFromEnv(),
	})
	if err != nil {
		return fatalf("image build: %v", err)
	}
	fmt.Printf("built golden %s v%d (%s)\n", spec, entry.Version, entry.File)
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

func CmdCreate(args []string) int {
	fs := newFlagSet("create", "--image ubuntu:26.04 | --distro ubuntu --version 26.04 --name dev1 [--user U] [--cpus 2] [--mem 4096] [--disk 20] [--qemu <tag>|official] [--virgl] [--no-start]")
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
	bare := fs.Bool("base", false, "create from the plain base image (skip golden, no auto-bake)")
	tz := fs.String("tz", "", "guest timezone (IANA, e.g. America/Los_Angeles; default UTC)")
	locale := fs.String("locale", "", "guest locale (default en_US.UTF-8)")
	gitEmail := fs.String("git-email", "", "git user.email in the guest (never copied from the host)")
	gitName := fs.String("git-name", "", "git user.name in the guest")
	share := fs.String("share", "private", "share mode: private | global | none")
	smbiosSpoof := fs.Bool("smbios-spoof", false, "present commodity PC hardware in DMI instead of QEMU defaults")
	qemuBuild := fs.String("qemu", "", "pin the VM to a QEMU build: a pvm-qemu tag or official (default: follow the default build)")
	virgl := fs.Bool("virgl", false, "give the VM a virgl GPU, which renders OpenGL on the host's GPU (a QEMU build with virgl; no RAM snapshots)")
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
	spec, err := resolveImageSpec(*imageSpec, *distro, *version)
	if err != nil {
		return fatalf("%v", err)
	}
	if *share != "private" && *share != "global" && *share != "none" {
		return fatalf("--share must be private, global, or none")
	}
	if *name == "" {
		fs.Usage()
		return 2
	}
	if err := vm.ValidateName(*name); err != nil {
		return fatalf("%v", err)
	}
	if *user == "" {
		if !stdinIsTTY() {
			return fatalf("--user is required when stdin is not interactive")
		}
		*user = promptUsername()
	}

	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	if spec == "" {
		spec, err = resolveDefaultImage(p)
		if err != nil {
			return fatalf("%v", err)
		}
	}
	supports9p := true
	if runtime.GOOS == "windows" || *qemuBuild != "" || *virgl {
		tc, err := resolveQEMUBuild(p, *qemuBuild)
		if err != nil {
			return fatalf("%v", err)
		}
		supports9p = tc.SupportsVirtio9p()
		if *virgl && !tc.HasVirgl() {
			return fatalf("--virgl: %s has no virgl GPU validated by this pvm; see pvm qemu ls", tc.Build.Label())
		}
	}
	shareMode, warning, err := nativeShareMode(*share, shareFlagExplicit(args), supports9p, runtime.GOOS)
	if err != nil {
		return fatalf("%v", err)
	}
	if warning != "" {
		fmt.Fprintln(os.Stderr, "warning: "+warning)
	}
	*share = shareMode
	imgDistro, imgVersion, _ := strings.Cut(spec, ":")
	var golden *image.GoldenEntry
	if !*bare && imgDistro != "" {
		golden, err = image.LatestGolden(p.Images, imgDistro, imgVersion)
		if err != nil {
			return fatalf("golden catalog: %v", err)
		}
	}
	if !*bare && imgDistro != "" && golden == nil {
		stem := strings.ReplaceAll(spec, ":", "-") + "-" + native.Arch + ".qcow2"
		if _, err := os.Stat(p.Images + "/" + stem); err != nil {
			ref, err := image.Resolve(spec)
			if err != nil {
				return fatalf("%v", err)
			}
			if _, err := image.Fetch(ref, p.Images, os.Stderr); err != nil {
				return fatalf("fetch base image: %v", err)
			}
		}
		fmt.Printf("no golden image for %s yet; baking one now (one-time)...\n", spec)
		if rc := cmdImageBuild(p, spec, false, false, 4, 6144, 25); rc != 0 {
			return fatalf("golden bake failed; retry, or use --base to create from the plain base image")
		}
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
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
	var out vmInfoView
	if err := describeImage(spec, p, *bare); err != nil {
		return fatalf("image: %v", err)
	}
	start := time.Now()
	if err := c.Post("/v1/vms", body, &out); err != nil {
		return fatalf("create: %v", err)
	}
	pw := progressWriter()
	fmt.Fprintf(pw, "[2/5] disk+seed: overlay + cloud-init (done in %.1fs)\n", time.Since(start).Seconds())
	fmt.Fprintf(pw, "[3/5] cluster: ip=%s via gateway\n", out.Spec.IP)
	fmt.Fprintf(pw, "created %s (user=%s ip=%s)\n", out.Spec.Name, out.Spec.User, out.Spec.IP)
	if *noStart {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": out}))
		}
		fmt.Println("not started (--no-start)")
		return 0
	}
	fmt.Fprintln(pw, "[4/5] boot: qemu started; waiting for provisioning and agent")
	if *noWait {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "accepted", "data": map[string]any{"vm": *name, "next_action": "pvm job ls --vm " + *name}}))
		}
		fmt.Printf("provisioning in background; watch: pvm logs %s --follow\n", *name)
		return 0
	}
	fmt.Fprintln(pw, "[5/5] provision: following (ctrl-c to detach; vm keeps provisioning)")
	if rc := followProvision(c, *name, provisionFollowTimeout); rc != 0 {
		return rc
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"vm": *name, "ready": true, "ip": out.Spec.IP}}))
	}
	fmt.Printf("ready in %.0fs; ssh: pvm ssh %s\n", time.Since(start).Seconds(), *name)
	return 0
}

func describeImage(spec string, p *paths.Paths, bare bool) error {
	kind := "base"
	file := ""
	var size int64
	distro, version, ok := strings.Cut(spec, ":")
	if ok && !bare {
		g, err := image.LatestGolden(p.Images, distro, version)
		if err != nil {
			return err
		}
		if g != nil {
			kind = fmt.Sprintf("golden v%d", g.Version)
			file = g.File
			if fi, err := os.Stat(p.Images + "/golden/" + g.File); err == nil {
				size = fi.Size()
			}
		}
	}
	if file == "" {
		stem := strings.ReplaceAll(spec, ":", "-") + "-" + native.Arch + ".qcow2"
		file = stem
		if fi, err := os.Stat(p.Images + "/" + stem); err == nil {
			size = fi.Size()
		} else {
			return fmt.Errorf("image missing; run `pvm image fetch %s`", spec)
		}
	}
	fmt.Printf("[1/5] image: %s (%s, %.1fG)\n", spec, kind, float64(size)/1e9)
	return nil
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
	fs := newFlagSet("start", "[<vm>] [--no-wait]")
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
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	if name, _, _, err = resolveVM(c, p, name); err != nil {
		return fatalf("%v", err)
	}
	warnTCG(c)
	if err := c.Post(fmt.Sprintf("/v1/vms/%s/start", name), nil, nil); err != nil {
		return fatalf("%v", err)
	}
	fmt.Printf("start %s\n", name)
	if *noWait {
		return 0
	}
	return followProvision(c, name, provisionFollowTimeout)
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
	ClearDefaultVMIfRemoved(p, name)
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
