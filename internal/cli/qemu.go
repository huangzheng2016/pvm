package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/hostegress"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

const qemuUsage = "[ls [--json]] | install [<tag>] [--file <archive>] [--via <exit|group|direct>] [--use] [--unpinned] [-y] [--json] | use <tag>|official [-y] | use [<tag>|official|default] --vm <vm> [--virgl|--no-virgl] | check [<tag>|official|--default] [--read-only] | rm <tag>|official [-y] | gc [-y]"

// splitArgs separates flags from positional arguments in any order.
func splitArgs(args []string, withValue map[string]bool) (pos []string, flags map[string]string, err error) {
	flags = map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if withValue[name] && !hasVal {
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("--%s needs a value", name)
			}
			i++
			val = args[i]
		}
		flags[name] = val
	}
	return pos, flags, nil
}

func knownFlags(flags map[string]string, allowed ...string) error {
	for f := range flags {
		ok := false
		for _, a := range allowed {
			if f == a {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("unknown flag -%s", f)
		}
	}
	return nil
}

// CmdQEMU manages the QEMU builds pvm runs: project builds from the
// pvm-qemu repository and the platform's official QEMU.
func CmdQEMU(args []string) int {
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	if len(args) == 0 {
		args = []string{"ls"}
	}
	sub, rest := args[0], args[1:]
	pos, flags, err := splitArgs(rest, map[string]bool{"file": true, "vm": true, "via": true})
	if err != nil {
		return usageErr(err)
	}
	yes := boolFlag(flags, "y") || boolFlag(flags, "yes")
	switch sub {
	case "ls", "list":
		if err := knownFlags(flags, "json"); err != nil {
			return usageErr(err)
		}
		return qemuList(p, boolFlag(flags, "json"))
	case "install":
		if err := knownFlags(flags, "file", "via", "use", "unpinned", "y", "yes", "json"); err != nil || len(pos) > 1 {
			return usageErr(err)
		}
		jsonOutput = boolFlag(flags, "json")
		tag := ""
		if len(pos) == 1 {
			tag = pos[0]
		}
		return qemuInstall(p, tag, flags["file"], flags["via"], boolFlag(flags, "use"), boolFlag(flags, "unpinned"), yes)
	case "use":
		if hasFlag(flags, "vm") {
			if err := knownFlags(flags, "vm", "virgl", "no-virgl"); err != nil || len(pos) > 1 {
				return usageErr(err)
			}
			build := ""
			if len(pos) == 1 {
				build = pos[0]
			}
			return qemuUseVM(p, flags["vm"], build, boolFlag(flags, "virgl"), boolFlag(flags, "no-virgl"))
		}
		if err := knownFlags(flags, "y", "yes"); err != nil || len(pos) != 1 {
			return usageErr(err)
		}
		if pos[0] == "default" {
			return usageErr(fmt.Errorf("use default needs --vm <vm>"))
		}
		return qemuUse(p, pos[0])
	case "check":
		if err := knownFlags(flags, "default", "read-only"); err != nil || len(pos) > 1 {
			return qemuCheckUsage(err)
		}
		id := ""
		if len(pos) == 1 {
			id = pos[0]
		}
		return qemuCheck(p, id, boolFlag(flags, "read-only"))
	case "rm", "remove":
		if err := knownFlags(flags, "y", "yes"); err != nil || len(pos) != 1 {
			return usageErr(err)
		}
		return qemuRemove(p, pos[0], yes)
	case "gc":
		if err := knownFlags(flags, "y", "yes"); err != nil || len(pos) != 0 {
			return usageErr(err)
		}
		return qemuGC(p, yes)
	}
	return usageErr(fmt.Errorf("unknown qemu subcommand %q", sub))
}

func hasFlag(flags map[string]string, name string) bool {
	_, ok := flags[name]
	return ok
}

func boolFlag(flags map[string]string, name string) bool {
	v, ok := flags[name]
	if !ok {
		return false
	}
	switch strings.ToLower(v) {
	case "false", "0", "no", "off":
		return false
	}
	return true
}

func usageErr(err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "pvm: %v\n", err)
	}
	fmt.Fprintf(os.Stderr, "usage: pvm qemu %s\n", qemuUsage)
	return 2
}

func qemuCheckUsage(err error) int {
	usageErr(err)
	return 2
}

// resolveQEMU is the default build for work the CLI does itself (building
// golden images, the Windows 9p decision).
func resolveQEMU(p *paths.Paths) (*qemu.Toolchain, error) { return qemu.Resolve(p) }

// resolveQEMUBuild resolves the build a VM pinned to id would run on; an
// empty id is the default.
func resolveQEMUBuild(p *paths.Paths, id string) (*qemu.Toolchain, error) {
	if id == "" {
		return resolveQEMU(p)
	}
	if id != qemu.OfficialID && !qemu.ValidTag(id) {
		return nil, fmt.Errorf("invalid QEMU build %q (want a pvm-qemu tag or official)", id)
	}
	st, err := qemu.LoadState(p)
	if err != nil {
		return nil, err
	}
	return qemu.ResolveBuild(p, st, id)
}

type qemuListBuild struct {
	qemu.Build
	Default bool   `json:"default"`
	Label   string `json:"label"`
	SizeMB  int64  `json:"size_mb,omitempty"`
	Problem string `json:"problem,omitempty"`
	// PerfVM: this pvm validated the build for PerfVM under WHPX.
	PerfVM bool `json:"perfvm,omitempty"`
	// Virgl: this pvm validated the build's virgl GPU.
	Virgl bool `json:"virgl,omitempty"`
	// VMs are the VMs pinned to the build.
	VMs []string `json:"vms,omitempty"`
}

type qemuListing struct {
	Default     string            `json:"default"`
	Builds      []qemuListBuild   `json:"builds"`
	Recommended string            `json:"recommended"`
	Revoked     map[string]string `json:"revoked,omitempty"`
	Official    *qemu.Official    `json:"official,omitempty"`
	OfficialErr string            `json:"official_missing,omitempty"`
	Leftovers   []qemu.Leftover   `json:"leftovers,omitempty"`
}

func qemuList(p *paths.Paths, asJSON bool) int {
	st, err := qemu.LoadState(p)
	if err != nil {
		return fatalf("%v", err)
	}
	pins, err := qemu.LoadPins()
	if err != nil {
		return fatalf("%v", err)
	}
	l := qemuListing{Default: st.Default, Recommended: pins.RecommendedTag(), Revoked: pins.Revoked}
	for _, b := range st.Builds {
		declares := pins.DeclaresFor(b.BuildIdentity)
		lb := qemuListBuild{Build: b, Default: b.ID == st.Default, Label: b.Label(), PerfVM: declares[qemu.DeclareWHPXAVX], Virgl: declares[qemu.DeclareVirgl] && b.Caps.Virgl}
		if lb.VMs, err = pinnedVMs(p, b.ID); err != nil {
			return fatalf("%v", err)
		}
		if b.Dir != "" {
			lb.SizeMB = dirSizeMB(filepath.Dir(b.Dir))
		}
		if reason := pins.RevokedReason(b.ID); reason != "" && b.Source == qemu.SourceProject {
			lb.Problem = "withdrawn: " + reason
		}
		l.Builds = append(l.Builds, lb)
	}
	if o, err := qemu.DetectOfficial(); err == nil {
		l.Official = o
	} else {
		l.OfficialErr = err.Error()
	}
	l.Leftovers = qemu.Leftovers(p)
	if asJSON {
		data, _ := json.MarshalIndent(l, "", "  ")
		fmt.Println(string(data))
		return 0
	}
	if len(l.Builds) == 0 {
		fmt.Println("no QEMU builds registered")
	} else {
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		header := "DEFAULT\tBUILD\tSOURCE\tQEMU\tVIRTIO-9P"
		if runtime.GOOS == "windows" {
			header += "\tPERFVM"
		}
		fmt.Fprintln(tw, header+"\tVIRGL\tSIZE\tPINNED\tPATH")
		for _, b := range l.Builds {
			mark, size := "", ""
			if b.Default {
				mark = "*"
			}
			if b.SizeMB > 0 {
				size = fmt.Sprintf("%d MB", b.SizeMB)
			}
			src := "project build"
			if b.Source == qemu.SourceOfficial {
				src = qemu.ChannelLabel(b.Channel)
			}
			nine, perf, virgl, pinned := "no", "no", "no", "-"
			if b.Caps.Virtio9p {
				nine = "yes"
			}
			if b.PerfVM {
				perf = "yes"
			}
			if b.Virgl {
				virgl = "yes"
			}
			if len(b.VMs) > 0 {
				pinned = strings.Join(b.VMs, ",")
			}
			line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s", mark, b.ID, src, b.Version, nine)
			if runtime.GOOS == "windows" {
				line += "\t" + perf
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", line, virgl, size, pinned, b.System)
		}
		tw.Flush()
		for _, b := range l.Builds {
			if b.Problem != "" {
				fmt.Printf("%s: %s\n", b.ID, b.Problem)
			}
		}
	}
	if l.Recommended != "" {
		state := "not installed: pvm qemu install"
		if st.Find(l.Recommended) != nil {
			state = "installed"
		}
		fmt.Printf("recommended by this pvm: %s (%s)\n", l.Recommended, state)
	}
	if l.Official != nil && st.Find(qemu.OfficialID) == nil {
		fmt.Printf("found %s %s at %s; to use it: pvm qemu use official\n", qemu.ChannelLabel(l.Official.Channel), l.Official.PackageVersion, l.Official.System)
	}
	if n := len(l.Leftovers); n > 0 {
		fmt.Printf("%d leftover folder(s) can be removed: pvm qemu gc\n", n)
	}
	return 0
}

func dirSizeMB(dir string) int64 {
	var n int64
	filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			n += fi.Size()
		}
		return nil
	})
	return n >> 20
}

func qemuInstall(p *paths.Paths, tag, file, via string, use, unpinned, yes bool) int {
	if !yes {
		if !stdinIsTTY() {
			return failErr(errors.New("pvm qemu install needs -y when not run at a terminal"))
		}
		what := "the QEMU build this pvm recommends"
		if tag != "" {
			what = "QEMU build " + tag
		}
		if file != "" {
			what = file
		}
		if !confirmYes(os.Stdin, os.Stdout, "Install "+what+" from the pvm-qemu project?") {
			return 1
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	target := tag
	if target == "" && file != "" {
		target = filepath.Base(file)
	}
	title := "Install QEMU"
	if target != "" {
		title += " " + target
	}
	renderer := NewProgressRenderer(title, jsonOutput)
	hist := progress.NewHistory(p.StepTimes(), p.StepTimesLock())
	tr := progress.NewTracker("qemu_install", target, qemu.InstallStepSpecs(), hist, renderer.Emit)

	opts := qemu.InstallOptions{
		Tag: tag, File: file, Use: use, Unpinned: unpinned,
		Tracker: tr,
		Log: func(s string) {
			tr.Log(tr.ActiveStep(), s)
		},
	}
	if strings.TrimSpace(via) != "" && file == "" {
		router, rerr := hostegress.Open(ctx, p, strings.TrimSpace(via))
		if rerr != nil {
			tr.Fail(tr.ActiveStep(), progress.ErrInfo{
				Code:    "qemu_install_failed",
				Message: fmt.Sprintf("open exit %q: %v", via, rerr),
			})
			return 1
		}
		defer router.Close()
		opts.HTTPClient = router.HTTPClient(30 * time.Second)
	}

	res, err := qemu.Install(ctx, p, opts)
	if err != nil {
		tr.Fail(tr.ActiveStep(), progress.ErrInfo{
			Code:    "qemu_install_failed",
			Message: err.Error(),
		})
		return 1
	}
	b := res.Build
	tr.Complete("completed", map[string]any{
		"id":                b.ID,
		"version":           b.Version,
		"already_installed": res.AlreadyInstalled,
		"made_default":      res.MadeDefault,
	})
	if !jsonOutput {
		switch {
		case res.AlreadyInstalled && res.MadeDefault:
			fmt.Printf("%s is already installed; it is now the default\n", b.ID)
		case res.AlreadyInstalled:
			fmt.Printf("%s is already installed\n", b.ID)
		case res.MadeDefault:
			fmt.Printf("installed %s (QEMU %s) and made it the default\n", b.ID, b.Version)
		default:
			fmt.Printf("installed %s (QEMU %s); to use it: pvm qemu use %s\n", b.ID, b.Version, b.ID)
		}
	}
	return 0
}

func qemuUse(p *paths.Paths, id string) int {
	if id == qemu.OfficialID {
		b, err := qemu.UseOfficial(p, true)
		if err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("using %s (%s)\n", b.Label(), b.System)
		printRunningOnOther(p)
		return 0
	}
	if err := qemu.Verify(p, id); err != nil {
		return fatalf("%v", err)
	}
	if err := qemu.UpdateState(p, func(s *qemu.State) error {
		if s.Find(id) == nil {
			return fmt.Errorf("QEMU build %s is not installed; install it: pvm qemu install %s --use", id, id)
		}
		s.Default = id
		return nil
	}); err != nil {
		return fatalf("%v", err)
	}
	fmt.Printf("using %s\n", id)
	printRunningOnOther(p)
	return 0
}

// qemuUseVM pins a stopped VM to a build, or back to the default, and sets
// its virgl GPU; the daemon applies the guest kernel args of the build's
// CPU profile at its next start.
func qemuUseVM(p *paths.Paths, name, build string, virgl, noVirgl bool) int {
	if err := vm.ValidateName(name); err != nil {
		return fatalf("%v", err)
	}
	if virgl && noVirgl {
		return usageErr(fmt.Errorf("--virgl and --no-virgl are mutually exclusive"))
	}
	body := map[string]any{}
	if build != "" {
		body["build"] = build
	}
	if virgl || noVirgl {
		body["virgl"] = virgl
	}
	if len(body) == 0 {
		return usageErr(fmt.Errorf("give a build (a tag, official or default) or --virgl/--no-virgl"))
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	var resp struct {
		QEMUBuild      string `json:"qemu_build"`
		Build          string `json:"build"`
		PerfVM         bool   `json:"perfvm"`
		NoPerfVM       string `json:"no_perfvm,omitempty"`
		Virgl          bool   `json:"virgl"`
		VirglNext      bool   `json:"virgl_next"`
		VirglOffNext   bool   `json:"virgl_off_next"`
		Running        bool   `json:"running"`
		KernelArgs     string `json:"kernel_args"`
		WantKernelArgs string `json:"want_kernel_args"`
	}
	if err := c.Post(fmt.Sprintf("/v1/vms/%s/qemu", name), body, &resp); err != nil {
		return fatalf("%v", err)
	}
	pin := resp.QEMUBuild
	if pin == "" {
		pin = "the default build"
	}
	fmt.Printf("%s: QEMU %s (now %s)\n", name, pin, resp.Build)
	switch {
	case resp.PerfVM:
		fmt.Printf("%s: PerfVM from its next start (the host's CPU features, AVX among them)\n", name)
	case resp.NoPerfVM != "":
		fmt.Printf("%s: compatible CPU, without AVX, from its next start: %s\n", name, resp.NoPerfVM)
	}
	if virgl || noVirgl {
		switch {
		case resp.VirglNext:
			fmt.Printf("%s: it runs, so it gets the virgl GPU at its next cold start (pvm stop %s && pvm start %s); a VM with a virgl GPU has no RAM snapshots\n", name, name, name)
		case resp.VirglOffNext:
			fmt.Printf("%s: it runs, so the virgl GPU turns off at its next cold start (pvm stop %s && pvm start %s)\n", name, name, name)
		case resp.Running && resp.Virgl:
			fmt.Printf("%s: pending virgl off cancelled; virgl GPU stays on\n", name)
		case resp.Running && !resp.Virgl:
			fmt.Printf("%s: pending virgl on cancelled; virgl GPU stays off\n", name)
		case resp.Virgl:
			fmt.Printf("%s: virgl GPU on from its next start; apps started with pvm app or shown by pvm desktop render OpenGL on the host's GPU (needs TigerVNC 1.14 or newer in the vm, as in Ubuntu 26.04 and Debian 13)\n", name)
		default:
			fmt.Printf("%s: virgl GPU off from its next start\n", name)
		}
	}
	if resp.WantKernelArgs != resp.KernelArgs {
		fmt.Printf("%s: its next start sets the guest kernel args to %s and restarts it to apply them\n", name, kernelArgsText(resp.WantKernelArgs))
	}
	return 0
}

func kernelArgsText(args string) string {
	if args == "" {
		return "none"
	}
	return args
}

// printRunningOnOther names VMs that keep their QEMU until they restart.
func printRunningOnOther(p *paths.Paths) {
	if _, err := qemu.Resolve(p); err != nil {
		return
	}
	fmt.Println("running VMs keep the QEMU they started with until they restart; RAM snapshots restore only into the build that wrote them")
}

// qemuCheck: exit 0 ok, 3 not set up, 1 failing, 2 usage.
func qemuCheck(p *paths.Paths, id string, readOnly bool) int {
	err := qemu.Verify(p, id)
	switch {
	case err == nil:
		st, _ := qemu.LoadState(p)
		shown := id
		if shown == "" && st != nil {
			shown = st.Default
		}
		fmt.Printf("%s passed its checks\n", shown)
		return 0
	case errors.Is(err, qemu.ErrNotSetUp):
		fmt.Fprintf(os.Stderr, "pvm: %v\n", err)
		return 3
	}
	fmt.Fprintf(os.Stderr, "pvm: %v\n", err)
	return 1
}

func qemuRemove(p *paths.Paths, id string, yes bool) int {
	if !yes {
		if !stdinIsTTY() {
			return fatalf("pvm qemu rm needs -y when not run at a terminal")
		}
		if !confirmAction(os.Stdin, os.Stdout, "Remove QEMU build "+id+"?") {
			return 1
		}
	}
	if err := qemu.Remove(p, id, func(dir string) bool { return qemu.InUse(p, dir) }, func(id string) ([]string, error) { return pinnedVMs(p, id) }); err != nil {
		return fatalf("%v", err)
	}
	fmt.Printf("removed %s\n", id)
	return 0
}

// pinnedVMs lists the VMs pinned to build id.
func pinnedVMs(p *paths.Paths, id string) ([]string, error) {
	specs, err := vm.ListAll(p)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range specs {
		if s.QEMUBuild == id {
			names = append(names, s.Name)
		}
	}
	return names, nil
}

func qemuGC(p *paths.Paths, yes bool) int {
	list := qemu.Leftovers(p)
	if len(list) == 0 {
		fmt.Println("nothing to remove")
		return 0
	}
	var total int64
	for _, l := range list {
		fmt.Printf("%6d MB  %s  (%s)\n", l.Size>>20, l.Path, l.Reason)
		total += l.Size
	}
	if !yes {
		if !stdinIsTTY() {
			return fatalf("pvm qemu gc needs -y when not run at a terminal")
		}
		if !confirmAction(os.Stdin, os.Stdout, fmt.Sprintf("Delete these (%d MB)?", total>>20)) {
			return 1
		}
	}
	failed := 0
	for _, l := range list {
		if qemu.InUse(p, l.Path) {
			fmt.Fprintf(os.Stderr, "pvm: kept %s: a VM runs from it\n", l.Path)
			failed++
			continue
		}
		if err := os.RemoveAll(l.Path); err != nil {
			fmt.Fprintf(os.Stderr, "pvm: %v\n", err)
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	fmt.Printf("removed %d MB\n", total>>20)
	return 0
}
