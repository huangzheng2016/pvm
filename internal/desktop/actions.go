package desktop

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

// Words the CLI reads as a subcommand where a VM name may stand, so a VM
// with such a name cannot be named there.
var (
	routeWords = []string{"ls", "add", "rm", "default", "explain", "group", "pause", "resume", "require-check"}
	appWords   = []string{"ls", "list", "stop", "attach", "config", "catalog", "install", "upgrade", "uninstall", "source", "plugin"}
)

func checkVM(name string) error { return vm.ValidateName(name) }

func checkVMNot(name, command string, words []string) error {
	if err := checkVM(name); err != nil {
		return err
	}
	if slices.Contains(words, name) {
		return fmt.Errorf("`pvm %s %s` is a subcommand, so a vm named %q cannot be used here", command, name, name)
	}
	return nil
}

func checkExit(name string) error {
	if !exit.ValidName(name) {
		return fmt.Errorf("invalid exit name %q", name)
	}
	return nil
}

// checkVia accepts a registered exit, exit group, split-rule group, direct or
// noexit, and, for a VM (followable), default; anything else, "" included, is refused.
func (a *App) checkVia(via string, followable bool) error {
	return a.checkViaTarget(via, followable, true)
}

func (a *App) checkViaTarget(via string, followable, allowRuleGroup bool) error {
	switch {
	case via == exit.RouteDirect || via == exit.RouteNoExit:
		return nil
	case via == exit.RouteDefault && followable:
		return nil
	case via == exit.RouteDefault:
		return fmt.Errorf("the default exit cannot follow itself; choose an exit, %s or %s", exit.RouteDirect, exit.RouteNoExit)
	case via == "":
		return fmt.Errorf("no exit given; choose an exit, %s, %s or %s", exit.RouteDirect, exit.RouteNoExit, exit.RouteDefault)
	}
	if err := checkExit(via); err != nil {
		return err
	}
	if _, err := exit.LoadEntry(a.exitsDir(), via); err == nil {
		return nil
	}
	if _, err := exit.GetGroup(a.p.ExitGroupsFile(), via); err == nil {
		return nil
	}
	if rt, err := a.readRoutes(); err == nil {
		if _, ok := rt.RuleGroups[via]; ok {
			if !allowRuleGroup {
				return fmt.Errorf("rule group %q cannot be nested inside another rule group", via)
			}
			return nil
		}
	}
	return fmt.Errorf("exit %q is not registered", via)
}

func one(argv ...string) []step {
	return []step{{argv: argv, display: commandLine(argv...)}}
}

func oneCancellable(argv ...string) []step {
	return []step{{argv: argv, display: commandLine(argv...), cancellable: true}}
}

// startStep starts a VM and follows it. The CLI's own wait is replaced
// by the app's, so the stages show; a person runs the plain command.
func startStep(name string) step {
	return step{argv: []string{"start", name, "--no-wait"}, display: commandLine("start", name), wait: name}
}

// StartDaemon runs `pvm daemon start`, which also clears the mark left
// by `pvm daemon stop`.
func (a *App) StartDaemon() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	return a.runTask("Start the daemon", one("daemon", "start")), nil
}

// StopDaemon needs confirmed: the page asks the user, as the daemon
// shuts every running VM down on its way out. `pvm daemon stop` leaves
// the mark that keeps the app from starting it again by itself.
func (a *App) StopDaemon(confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, errors.New("stopping the daemon was not confirmed")
	}
	return a.runTask("Stop the daemon", one("daemon", "stop")), nil
}

// upSteps bring a VM up before an action that needs it running, once
// the user agreed to start it: a stopped VM is started and a starting one
// waited for, so the action runs when it is ready. A VM that is up or
// failed needs none, as `pvm app` takes a failed VM too.
func (a *App) upSteps(name string, start bool) ([]step, error) {
	if !start {
		return nil, nil
	}
	in, err := a.findVM(name)
	if err != nil {
		return nil, err
	}
	switch state, _, _ := vmState(in); state {
	case stateStopped:
		return []step{startStep(name)}, nil
	case stateStarting:
		// only waits; a person would wait with `pvm start`
		return []step{{display: commandLine("start", name), wait: name}}, nil
	}
	return nil, nil
}

func (a *App) StartVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Start "+name, []step{startStep(name)}), nil
}

// RestartVM starts a stopped VM, or stops and starts a running/failed VM.
func (a *App) RestartVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	in, err := a.findVM(name)
	if err != nil {
		return Task{}, err
	}
	if in.Running {
		return a.runTask("Restart "+name, []step{one("stop", name)[0], startStep(name)}), nil
	}
	return a.runTask("Start "+name, []step{startStep(name)}), nil
}

// CreateTemplate builds a pre-filled CreateRequest from an existing VM so the
// UI can offer "delete and create again" with the VM's settings preserved.
func (a *App) CreateTemplate(name string) (CreateRequest, error) {
	if err := a.native(); err != nil {
		return CreateRequest{}, err
	}
	if err := checkVM(name); err != nil {
		return CreateRequest{}, err
	}
	in, err := a.findVM(name)
	if err != nil {
		return CreateRequest{}, err
	}
	rt, err := a.readRoutes()
	if err != nil {
		return CreateRequest{}, err
	}
	exitVia := exit.RouteDefault
	if via, own := rt.exitOf(name); own {
		exitVia = via
	}
	appCfg, err := a.AppSettings(name)
	if err != nil {
		appCfg = AppConfig{}
	}
	a.createAppsMu.Lock()
	apps := slices.Clone(a.createApps[name])
	a.createAppsMu.Unlock()
	if apps == nil {
		apps = []string{}
		if installed, err := a.InstalledApps(name); err == nil {
			for _, app := range installed {
				apps = append(apps, app.ID)
			}
		}
	}
	return CreateRequest{
		Name:      in.Spec.Name,
		Image:     in.Spec.Image,
		User:      in.Spec.User,
		CPUs:      in.Spec.CPUs,
		MemMB:     in.Spec.MemMB,
		DiskGB:    in.Spec.DiskGB,
		Exit:      exitVia,
		AppConfig: appCfg,
		Apps:      apps,
		QEMU:      in.Spec.QEMUBuild,
		Virgl:     ((appCfg.Virgl && !appCfg.VirglOffNext) || appCfg.VirglNext) && image.SupportsVirgl(in.Spec.Image),
	}, nil
}

func (a *App) StopVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Stop "+name, one("stop", name)), nil
}

// DeleteVM needs confirmed: the page asks the user, naming the VM.
func (a *App) DeleteVM(name string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, fmt.Errorf("deleting %s was not confirmed", name)
	}
	return a.runTask("Delete "+name, one("rm", name, "-y")), nil
}

func (a *App) OpenTerminal(name string) error {
	if err := a.native(); err != nil {
		return err
	}
	if err := checkVM(name); err != nil {
		return err
	}
	return a.vmTerminal("ssh", name)
}

// vmTerminal opens `pvm ssh` in the VM's home directory. pvm ssh enters
// the guest folder of a workspace holding its working directory, and the
// child would inherit the app's own; the host home directory cannot be
// a workspace.
func (a *App) vmTerminal(args ...string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return a.sys.openTerminal(home, args)
}

// appTarget turns what the user typed into the arguments of `pvm app`:
// a URL as it is, anything else as a command split at spaces.
func appTarget(target string) ([]string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("enter a command or a URL")
	}
	if strings.ContainsFunc(target, unicode.IsControl) {
		return nil, errors.New("the command contains a control character")
	}
	// The command is split at spaces, so a quote would not group words,
	// and no shell could be given the copied command safely.
	if strings.Contains(target, `"`) {
		return nil, errors.New(`a double quote cannot be passed: the command is split at spaces (write %22 in a URL)`)
	}
	fields := strings.Fields(target)
	if u, err := url.Parse(target); len(fields) == 1 && err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return fields, nil
	}
	return append([]string{"--"}, fields...), nil
}

// RunApp shows a command or a URL of the VM as a host window. start is
// that the user agreed to start the VM first if it is stopped; without it
// `pvm app` refuses a stopped VM.
func (a *App) RunApp(name, target string, start bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(name, "app", appWords); err != nil {
		return Task{}, err
	}
	args, err := appTarget(target)
	if err != nil {
		return Task{}, err
	}
	return a.runApp("Open an app in "+name, name, start, append([]string{"app", name}, args...))
}

// runApp runs `pvm app`, after the steps that bring the VM up.
func (a *App) runApp(title, name string, start bool, argv []string) (Task, error) {
	steps, err := a.upSteps(name, start)
	if err != nil {
		return Task{}, err
	}
	return a.runTask(title, append(steps, one(argv...)...)), nil
}

// RunCatalogApp starts a catalog program with a window through `pvm app`.
// A terminal program is refused: it works on the folder it starts in, and
// this would start it in ~; a workspace terminal starts in the right one.
func (a *App) RunCatalogApp(name, id string, start bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(name, "app", appWords); err != nil {
		return Task{}, err
	}
	entry, err := a.catalogApp(id)
	if err != nil {
		return Task{}, err
	}
	if !entry.Window {
		return Task{}, fmt.Errorf("%s runs in a terminal, in the folder it should work on: open a workspace's terminal and run %s there", entry.Name, entry.Start)
	}
	return a.runApp("Open "+entry.Name+" in "+name, name, start, append([]string{"app", name, "--"}, strings.Fields(entry.Start)...))
}

func (a *App) catalogApp(id string) (CatalogApp, error) {
	if !apps.ValidID(id) {
		return CatalogApp{}, fmt.Errorf("invalid app id %q", id)
	}
	catalog, err := a.readCatalog()
	if err != nil {
		return CatalogApp{}, err
	}
	for _, c := range catalog {
		if c.ID == id {
			return c, nil
		}
	}
	return CatalogApp{}, fmt.Errorf("unknown app %q", id)
}

// OpenFiles shows the VM's file manager.
func (a *App) OpenFiles(name string, start bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(name, "app", appWords); err != nil {
		return Task{}, err
	}
	return a.runApp("Open files in "+name, name, start, []string{"app", name, "--", "thunar"})
}

// AppConfig is what `pvm app config` sets. An empty field is left as it
// is in the VM.
type AppConfig struct {
	Clipboard     string `json:"clipboard"`     // off, to-guest, to-host or both
	Drop          string `json:"drop"`          // on or off
	Notifications string `json:"notifications"` // on or off
	Audio         string `json:"audio"`         // off, out or both
	// AudioSilence is skip or send: whether the VM sends sound while it
	// plays nothing.
	AudioSilence string `json:"audio_silence"`
	// RenderCPUs is the vCPUs a Chromium app's renderers may use, as a
	// number; 0 is no limit.
	RenderCPUs string `json:"render_cpus"`
	// Scale is how much the host enlarges the VM's windows: 1, 1.25, 1.5
	// or 2.
	Scale string `json:"scale"`
	// Keyring is off or host: whether pvm encrypts the VM's login keyring
	// with a password kept on the host and unlocks it for the apps.
	Keyring string `json:"keyring"`
	// Passkeys is off or host: whether pvm exposes a per-VM virtual FIDO2
	// authenticator backed by an encrypted vault on the host.
	Passkeys string `json:"passkeys"`
	// GPU is how Chromium and Electron apps draw: off or gl.
	GPU string `json:"gpu"`
	// Motion is whether apps animate: default, system (follow Windows),
	// reduce or full; MotionMode is what default is for the VM, read only.
	Motion string `json:"motion"`
	// Touch is how touchscreen input works on Windows hosts: scroll, mouse
	// or off.
	Touch      string `json:"touch"`
	MotionMode string `json:"motion_mode"`
	// Virgl, VirglNext, VirglOffNext, VirglOK and RunningApps are read only:
	// whether the VM has the virgl GPU that gpu gl draws on, schedules it
	// on/off at its next start, whether its build+image support one, and
	// how many apps are recorded on the running VM.
	Virgl        bool `json:"virgl"`
	VirglNext    bool `json:"virgl_next"`
	VirglOffNext bool `json:"virgl_off_next"`
	VirglOK      bool `json:"virgl_ok"`
	RunningApps  int  `json:"running_apps"`
}

// maxRenderCPUs is the daemon's bound on --render-cpus.
const maxRenderCPUs = 256

func (c AppConfig) args() ([]string, error) {
	var args []string
	for _, f := range []struct {
		flag, value string
		allowed     []string
	}{
		{"--clipboard", c.Clipboard, []string{"off", "to-guest", "to-host", "both"}},
		{"--drop", c.Drop, []string{"on", "off"}},
		{"--notifications", c.Notifications, []string{"on", "off"}},
		{"--audio", c.Audio, []string{"off", "out", "both"}},
		{"--audio-silence", c.AudioSilence, []string{"skip", "send"}},
		{"--scale", c.Scale, []string{"1", "1.25", "1.5", "2"}},
		{"--keyring", c.Keyring, []string{"off", "host"}},
		{"--passkeys", c.Passkeys, []string{"off", "host"}},
		{"--gpu", c.GPU, []string{"off", "gl"}},
		{"--motion", c.Motion, []string{"default", "system", "reduce", "full"}},
		{"--touch", c.Touch, []string{"scroll", "mouse", "off"}},
	} {
		if f.value == "" {
			continue
		}
		if !slices.Contains(f.allowed, f.value) {
			return nil, fmt.Errorf("%s must be one of %s", f.flag, strings.Join(f.allowed, ", "))
		}
		args = append(args, f.flag, f.value)
	}
	if c.RenderCPUs != "" {
		n, err := strconv.Atoi(c.RenderCPUs)
		if err != nil || n < 0 || n > maxRenderCPUs || strconv.Itoa(n) != c.RenderCPUs {
			return nil, fmt.Errorf("--render-cpus must be a number from 0 (no limit) to %d", maxRenderCPUs)
		}
		args = append(args, "--render-cpus", c.RenderCPUs)
	}
	return args, nil
}

func (a *App) ConfigureApps(name string, c AppConfig) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	args, err := c.args()
	if err != nil {
		return Task{}, err
	}
	if len(args) == 0 {
		return Task{}, errors.New("nothing to change")
	}
	return a.runTask("App settings of "+name, one(append([]string{"app", "config", name}, args...)...)), nil
}

// installStep checks the ids against the catalog. A VM named like a
// catalog app is refused: `pvm app install` would read it as an app.
func (a *App) installStep(name string, ids []string) (step, error) {
	if len(ids) == 0 {
		return step{}, errors.New("choose a program to install")
	}
	if _, err := a.catalogApp(name); err == nil {
		return step{}, fmt.Errorf("`pvm app install` reads %q as a program, so nothing can be installed in a vm of that name from here", name)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if _, err := a.catalogApp(id); err != nil {
			return step{}, err
		}
		if seen[id] {
			return step{}, fmt.Errorf("app %q is listed twice", id)
		}
		seen[id] = true
	}
	argv := append([]string{"app", "install", name}, ids...)
	return step{argv: argv, display: commandLine(argv...), json: true}, nil
}

// InstallApps installs catalog programs in a running VM.
func (a *App) InstallApps(name string, ids []string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	s, err := a.installStep(name, ids)
	if err != nil {
		return Task{}, err
	}
	return a.runTask("Install programs in "+name, []step{s}), nil
}

func (a *App) SetDefaultVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Default vm: "+name, one("default", name)), nil
}

func (a *App) ClearDefaultVM() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	return a.runTask("Clear the default vm", one("default", "--clear")), nil
}

// SetVMExit needs confirmed: a running VM is stopped and started again
// to apply the route.
func (a *App) SetVMExit(name, via string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(name, "route", routeWords); err != nil {
		return Task{}, err
	}
	if err := a.checkVia(via, true); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, fmt.Errorf("changing the exit of %s was not confirmed; a running vm restarts", name)
	}
	return a.runTask("Exit of "+name+": "+via, one("route", name, "--via", via)), nil
}

func (a *App) SetDefaultExit(via string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := a.checkVia(via, false); err != nil {
		return Task{}, err
	}
	return a.runTask("Default exit: "+via, one("route", "default", "--via", via)), nil
}

// SetVMQEMU pins a VM to build, a pvm-qemu tag or official, or with
// "default" lets it follow the default build; the build decides whether
// it is a PerfVM.
// `pvm qemu use --vm` takes a stopped VM, so a running one is stopped
// first and started again afterwards, which restart must allow.
func (a *App) SetVMQEMU(name, build string, restart bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if build != "default" {
		if err := checkBuild(build); err != nil {
			return Task{}, err
		}
	}
	infos, err := a.readVMs()
	if err != nil {
		return Task{}, err
	}
	at := slices.IndexFunc(infos, func(in vmInfo) bool { return in.Spec.Name == name && in.Spec.Role != "gateway" && in.Spec.Role != "bake" })
	if at < 0 {
		return Task{}, fmt.Errorf("vm %s does not exist", name)
	}
	steps := one("qemu", "use", build, "--vm", name)
	if infos[at].Running {
		if !restart {
			return Task{}, fmt.Errorf("%s is running, and restarting it to change its QEMU was not confirmed", name)
		}
		steps = append(append(one("stop", name), steps...), startStep(name))
	}
	return a.runTask("QEMU of "+name+": "+build, steps), nil
}

// CreateRequest is the Create form.
type CreateRequest struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	User   string `json:"user"`
	CPUs   int    `json:"cpus"`
	MemMB  int    `json:"mem_mb"`
	DiskGB int    `json:"disk_gb"`
	// Exit is an exit name, direct or noexit; default or empty follows the
	// default exit.
	Exit      string    `json:"exit"`
	AppConfig AppConfig `json:"app_config"`
	// Apps are the catalog programs to install once the VM is ready.
	Apps []string `json:"apps"`
	// QEMU pins the VM to a build; empty follows the default build.
	QEMU string `json:"qemu"`
	// Virgl gives the VM a virgl GPU, which GPU drawing on the VM's GPU
	// needs; its build must have one.
	Virgl bool `json:"virgl"`
}

// checkBuild accepts a build a VM can be pinned to: a pvm-qemu tag or
// official.
func checkBuild(id string) error {
	if id != qemu.OfficialID && !qemu.ValidTag(id) {
		return fmt.Errorf("invalid QEMU build %q", id)
	}
	return nil
}

func (r CreateRequest) check() error {
	if err := checkVM(r.Name); err != nil {
		return err
	}
	if !slices.Contains(image.Supported(), r.Image) {
		return fmt.Errorf("unknown image %q", r.Image)
	}
	if err := vm.ValidateSpec(&vm.Spec{User: r.User}, nil); err != nil {
		return err
	}
	if r.QEMU != "" {
		if err := checkBuild(r.QEMU); err != nil {
			return err
		}
	}
	return Resources{CPUs: r.CPUs, MemMB: r.MemMB, DiskGB: r.DiskGB}.check()
}

// Resources are the vcpus, memory and disk of a VM.
type Resources struct {
	CPUs   int `json:"cpus"`
	MemMB  int `json:"mem_mb"`
	DiskGB int `json:"disk_gb"`
}

// check applies the daemon's own limits.
func (r Resources) check() error {
	for _, n := range []struct {
		name          string
		v, least, max int
	}{{"cpus", r.CPUs, 1, 64}, {"memory (MB)", r.MemMB, 128, 1048576}, {"disk (GB)", r.DiskGB, 1, 4096}} {
		if n.v < n.least || n.v > n.max {
			return fmt.Errorf("%s %d out of range [%d,%d]", n.name, n.v, n.least, n.max)
		}
	}
	return nil
}

// ResizeVM brings a VM to r, passing `pvm resize` only what differs; the
// disk can only grow. `pvm resize` takes a stopped VM, so a running one
// is stopped first and started again afterwards, which restart must
// allow: the page tells the user before it asks.
func (a *App) ResizeVM(name string, r Resources, restart bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if err := r.check(); err != nil {
		return Task{}, err
	}
	infos, err := a.readVMs()
	if err != nil {
		return Task{}, err
	}
	at := slices.IndexFunc(infos, func(in vmInfo) bool { return in.Spec.Name == name && in.Spec.Role != "gateway" && in.Spec.Role != "bake" })
	if at < 0 {
		return Task{}, fmt.Errorf("vm %s does not exist", name)
	}
	now := infos[at]
	argv := []string{"resize", name}
	if r.DiskGB < now.Spec.DiskGB {
		return Task{}, fmt.Errorf("the disk of %s is %d GB and can only grow", name, now.Spec.DiskGB)
	}
	if r.DiskGB > now.Spec.DiskGB {
		argv = append(argv, strconv.Itoa(r.DiskGB))
	}
	if r.CPUs != now.Spec.CPUs {
		argv = append(argv, "--cpus", strconv.Itoa(r.CPUs))
	}
	if r.MemMB != now.Spec.MemMB {
		argv = append(argv, "--mem", strconv.Itoa(r.MemMB))
	}
	if len(argv) == 2 {
		return Task{}, errors.New("nothing to change")
	}
	steps := one(argv...)
	if now.Running {
		if !restart {
			return Task{}, fmt.Errorf("%s is running, and restarting it to resize was not confirmed", name)
		}
		steps = append(append(one("stop", name), steps...), startStep(name))
	}
	return a.runTask("Resize "+name, steps), nil
}

// CreateVM moved to create.go (daemon-owned resumable create pipeline).

// AddExitRequest is the form for a pvm-exit node: an
// invite from `pvm-exit invite`, or a server and a token.
type AddExitRequest struct {
	Name   string `json:"name"`
	Invite string `json:"invite"` // pvmx1:...; replaces server and token
	Server string `json:"server"` // host:port
	Token  string `json:"token"`
	// Transport is auto, udp or tcp; "" is auto.
	Transport string `json:"transport"`
}

func transportArgs(transport string) ([]string, error) {
	switch transport {
	case "", "auto":
		return nil, nil
	case "udp", "tcp":
		return []string{"--transport", transport}, nil
	}
	return nil, fmt.Errorf("unknown transport %q", transport)
}

func checkNewExit(name string) error {
	if err := checkExit(name); err != nil {
		return err
	}
	if name == direct {
		return fmt.Errorf("an exit cannot be named %q", direct)
	}
	return nil
}

// AddExit hands the invite or token to the CLI in a private file under
// the run directory, removed when the command ends: a secret on the
// command line would show in the process list.
func (a *App) AddExit(r AddExitRequest) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkNewExit(r.Name); err != nil {
		return Task{}, err
	}
	tr, err := transportArgs(r.Transport)
	if err != nil {
		return Task{}, err
	}
	if r.Invite != "" {
		if r.Server != "" || r.Token != "" {
			return Task{}, errors.New("an invite carries the server and token: leave them empty")
		}
		if !strings.HasPrefix(r.Invite, "pvmx1:") || !oneWord(r.Invite) {
			return Task{}, errors.New("the invite must be one pvmx1:... word, as `pvm-exit invite` prints it")
		}
		f, err := a.secretFile(r.Invite)
		if err != nil {
			return Task{}, errors.New("cannot write the invite file")
		}
		defer os.Remove(f)
		return a.runTask("Add exit "+r.Name, []step{{
			argv:    append([]string{"exit", "add", r.Name, "--invite-file", f}, tr...),
			display: commandLine(append([]string{"exit", "add", r.Name, "--invite", "<invite>"}, tr...)...),
			secrets: []string{r.Invite},
		}}), nil
	}
	if host, port, err := net.SplitHostPort(r.Server); err != nil || host == "" || port == "" ||
		strings.HasPrefix(r.Server, "-") || strings.ContainsFunc(r.Server, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) {
		return Task{}, errors.New("the server must be host:port")
	}
	if !oneWord(r.Token) {
		return Task{}, errors.New("the token must be one word")
	}
	f, err := a.secretFile(r.Token)
	if err != nil {
		return Task{}, errors.New("cannot write the token file")
	}
	defer os.Remove(f)
	return a.runTask("Add exit "+r.Name, []step{{
		argv:    append([]string{"exit", "add", r.Name, "--server", r.Server, "--token-file", f}, tr...),
		display: commandLine(append([]string{"exit", "add", r.Name, "--server", r.Server, "--token-file", "<token file>"}, tr...)...),
		secrets: []string{r.Token},
	}}), nil
}

func oneWord(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) })
}

// DeployExit installs pvm-exit on a VPS over SSH and adds it as exit
// name, with the user's own SSH keys. BatchMode keeps ssh from asking
// anything: a host it has not met, or a key with a passphrase and no
// agent, fails with ssh's own message.
func (a *App) DeployExit(name, target, transport string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkNewExit(name); err != nil {
		return Task{}, err
	}
	if !oneWord(target) || strings.HasPrefix(target, "-") {
		return Task{}, errors.New("the SSH address must be one word such as root@vps.example.com")
	}
	tr, err := transportArgs(transport)
	if err != nil {
		return Task{}, err
	}
	argv := append([]string{"exit", "deploy", name, "--ssh", target, "--ssh-opt=-o", "--ssh-opt=BatchMode=yes"}, tr...)
	return a.runTask("Deploy exit "+name, one(argv...)), nil
}

// secretFile writes secret to a new private file in the run directory,
// which RemoveTokenFiles clears if the app ends before the caller does.
func (a *App) secretFile(secret string) (string, error) {
	f, err := os.CreateTemp(a.p.Run, tokenFilePattern)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(secret + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (a *App) AddWarpExit(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkNewExit(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Add exit "+name, one("exit", "add-warp", name)), nil
}

// ExitTestRequest configures `pvm exit test` beyond the simple speed toggle.
type ExitTestRequest struct {
	Speed       bool   `json:"speed"`
	Transport   string `json:"transport"` // "", "configured", "udp", "tcp", "both"
	Node        string `json:"node"`
	ChainOnly   bool   `json:"chain_only"`
	Concurrency int    `json:"concurrency"`
}

func (a *App) TestExit(name string, speed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	argv := []string{"exit", "test", name}
	if speed {
		argv = append(argv, "--speed")
	}
	return a.runTask("Test exit "+name, oneCancellable(argv...)), nil
}

func (a *App) TestExitWith(name string, req ExitTestRequest) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	argv := []string{"exit", "test", name}
	if req.Speed {
		argv = append(argv, "--speed")
	}
	if req.Transport != "" {
		switch req.Transport {
		case "configured", "udp", "tcp", "both":
			argv = append(argv, "--transport", req.Transport)
		default:
			return Task{}, fmt.Errorf("invalid transport %q (want configured, udp, tcp or both)", req.Transport)
		}
	}
	if req.Node != "" {
		if strings.HasPrefix(req.Node, "-") || strings.ContainsAny(req.Node, "\n\r") {
			return Task{}, fmt.Errorf("%q is not a node name", req.Node)
		}
		argv = append(argv, "--node", req.Node)
	}
	if req.ChainOnly {
		argv = append(argv, "--chain-only")
	}
	if req.Concurrency > 0 {
		if req.Concurrency > 32 {
			req.Concurrency = 32
		}
		argv = append(argv, "--concurrency", strconv.Itoa(req.Concurrency))
	}
	return a.runTask("Test exit "+name, oneCancellable(argv...)), nil
}

func (a *App) SetExitTransport(name, transport string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	switch transport {
	case "auto", "udp", "tcp":
	default:
		return Task{}, fmt.Errorf("invalid transport %q (want auto, udp or tcp)", transport)
	}
	return a.runTask("Change transport of "+name+" to "+transport, one("exit", "set", name, "--transport", transport)), nil
}

// RemoveExit removes exit name. All references (exit groups, legacy global
// rules, default route, VM routes, and rule groups) are checked upfront before
// running any command so removal never leaves a half-migrated state.
func (a *App) RemoveExit(name, moveTo string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if _, err := exit.LoadEntry(a.exitsDir(), name); err != nil {
		return Task{}, fmt.Errorf("exit %q is not registered", name)
	}
	groups, err := exit.GroupsReferencing(a.p.ExitGroupsFile(), name)
	if err != nil {
		return Task{}, err
	}
	if len(groups) > 0 {
		return Task{}, fmt.Errorf("exit %s is still a member of exit group(s) %s; update or remove the group first with `pvm exit group set|rm`", name, strings.Join(groups, ", "))
	}
	rt, err := a.readRoutes()
	if err != nil {
		return Task{}, err
	}
	var legacy []string
	for _, r := range rt.Rules {
		if (r.Action == "" || r.Action == "proxy") && r.Exit == name {
			legacy = append(legacy, r.Type+" "+r.Pattern)
		}
	}
	if len(legacy) > 0 {
		return Task{}, fmt.Errorf("exit %s is still referenced by legacy global rules (%s); clear legacy global rules first with `pvm route legacy clear -y`", name, strings.Join(legacy, ", "))
	}
	var users []string
	var steps []step
	if rt.DefaultExit == name {
		users = append(users, "the default exit")
		steps = append(steps, one("route", "default", "--via", moveTo)...)
	}
	var vms []string
	for vm, via := range rt.VMExits {
		if via == name {
			vms = append(vms, vm)
		}
	}
	slices.Sort(vms)
	for _, vm := range vms {
		users = append(users, "vm "+vm)
		steps = append(steps, one("route", vm, "--via", moveTo)...)
	}
	var rgNames []string
	for rg := range rt.RuleGroups {
		rgNames = append(rgNames, rg)
	}
	slices.Sort(rgNames)
	hasRuleRef := false
	for _, rg := range rgNames {
		was := rt.RuleGroups[rg]
		moved := slices.Clone(was)
		changed := false
		for i, r := range moved {
			if r.Action == "proxy" && r.Exit == name {
				if !changed {
					users = append(users, "rule group "+rg)
				}
				hasRuleRef = true
				changed = true
				// a proxy rule cannot go direct; a direct rule does
				if moveTo == exit.RouteDirect {
					moved[i].Action, moved[i].Exit = "direct", ""
				} else {
					moved[i].Exit = moveTo
				}
			}
		}
		if changed {
			steps = append(steps, groupRuleSteps(rg, was, moved)...)
		}
	}
	if len(users) > 0 {
		if moveTo == "" {
			return Task{}, fmt.Errorf("exit %s is still used by: %s; choose where they go", name, strings.Join(users, ", "))
		}
		if moveTo == name {
			return Task{}, fmt.Errorf("the users of %s cannot move to %s itself", name, name)
		}
		if err := a.checkViaTarget(moveTo, false, !hasRuleRef); err != nil {
			return Task{}, err
		}
	}
	if !confirmed {
		if len(users) > 0 {
			return Task{}, fmt.Errorf("removing exit %s was not confirmed; it is still used by: %s", name, strings.Join(users, ", "))
		}
		return Task{}, fmt.Errorf("removing exit %s was not confirmed", name)
	}
	steps = append(steps, one("exit", "rm", name)...)
	return a.runTask("Remove exit "+name, steps), nil
}

func (a *App) loadWorkspace(id string) (*workspace.Workspace, error) {
	if err := workspace.ValidID(id); err != nil {
		return nil, err
	}
	return workspace.NewStore(a.p).Load(id)
}

// workspaceVM returns the VM argument of a command run from the
// workspace's host folder. A workspace without a VM leaves it to the CLI.
func workspaceVM(ws *workspace.Workspace, command string, words []string) ([]string, error) {
	if ws.VM == "" {
		return nil, nil
	}
	if err := checkVMNot(ws.VM, command, words); err != nil {
		return nil, err
	}
	return []string{ws.VM}, nil
}

func (a *App) OpenWorkspaceFolder(id string) error {
	if err := a.native(); err != nil {
		return err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return err
	}
	return a.sys.openFolder(ws.HostPath)
}

// OpenDataFolder shows pvm's data folder in Explorer.
func (a *App) OpenDataFolder() error {
	if err := a.native(); err != nil {
		return err
	}
	return a.sys.openFolder(a.p.Home)
}

// OpenWorkspaceTerminal runs `pvm ssh` in the host folder, which starts
// the session in the matching guest folder.
func (a *App) OpenWorkspaceTerminal(id string) error {
	if err := a.native(); err != nil {
		return err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return err
	}
	vmArg, err := workspaceVM(ws, "ssh", nil)
	if err != nil {
		return err
	}
	return a.sys.openTerminal(ws.HostPath, append([]string{"ssh"}, vmArg...))
}

// RunWorkspaceApp runs `pvm app` from the host folder, so a command
// starts in the matching guest folder. start is as for RunApp.
func (a *App) RunWorkspaceApp(id, target string, start bool) (Task, error) {
	return a.workspaceApp(id, "Open an app in workspace "+id, start, func(*workspace.Workspace) ([]string, error) {
		return appTarget(target)
	})
}

// OpenWorkspaceFiles shows the file manager in the guest folder.
func (a *App) OpenWorkspaceFiles(id string, start bool) (Task, error) {
	return a.workspaceApp(id, "Open files in workspace "+id, start, func(ws *workspace.Workspace) ([]string, error) {
		return []string{"--", "thunar", ws.GuestPath}, nil
	})
}

func (a *App) workspaceApp(id, title string, start bool, target func(*workspace.Workspace) ([]string, error)) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	ws, err := a.loadWorkspace(id)
	if err != nil {
		return Task{}, err
	}
	vmArg, err := workspaceVM(ws, "app", appWords)
	if err != nil {
		return Task{}, err
	}
	args, err := target(ws)
	if err != nil {
		return Task{}, err
	}
	// a workspace without a VM leaves the choice to `pvm app`, so there is
	// none to start
	steps, err := a.upSteps(ws.VM, start && ws.VM != "")
	if err != nil {
		return Task{}, err
	}
	argv := append(append([]string{"app"}, vmArg...), args...)
	return a.runTask(title, append(steps, step{argv: argv, dir: ws.HostPath, display: commandLine(argv...)})), nil
}

// SyncWorkspace runs `pvm workspace push` or `pull`.
func (a *App) SyncWorkspace(id, direction string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := workspace.ValidID(id); err != nil {
		return Task{}, err
	}
	if direction != "push" && direction != "pull" {
		return Task{}, fmt.Errorf("direction must be push or pull, not %q", direction)
	}
	return a.runTask("Workspace "+id+": "+direction, one("workspace", direction, id)), nil
}

// CloneWorkspace brings the VM's copy of a workspace back into dest on
// the host, which the CLI wants missing or empty: clone never overwrites.
func (a *App) CloneWorkspace(id, dest string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := workspace.ValidID(id); err != nil {
		return Task{}, err
	}
	if !filepath.IsAbs(dest) {
		return Task{}, fmt.Errorf("%q is not an absolute folder", dest)
	}
	return a.runTask("Workspace "+id+": clone", one("workspace", "clone", id, dest)), nil
}

// CreateWorkspaceRequest is the workspace form.
type CreateWorkspaceRequest struct {
	ID       string `json:"id"`
	VM       string `json:"vm"`
	Mode     string `json:"mode"` // mount, sync or copy
	HostPath string `json:"host_path"`
	ReadOnly bool   `json:"read_only"`
	// Confirmed lets the CLI upload more than 1 GiB, which it otherwise
	// asks about.
	Confirmed bool `json:"confirmed"`
	// Start starts a stopped VM first, or waits for a starting one: the
	// CLI needs it running.
	Start bool `json:"start"`
}

func (a *App) CreateWorkspace(r CreateWorkspaceRequest) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := workspace.ValidID(r.ID); err != nil {
		return Task{}, err
	}
	if err := checkVM(r.VM); err != nil {
		return Task{}, err
	}
	mode, err := workspace.ParseMode(r.Mode)
	if err != nil {
		return Task{}, err
	}
	if r.ReadOnly && mode != workspace.ModeMount {
		return Task{}, errors.New("read-only applies to mount mode only")
	}
	if !filepath.IsAbs(r.HostPath) {
		return Task{}, errors.New("choose the host folder")
	}
	argv := []string{"workspace", "create", r.ID, r.VM, "--mode", r.Mode, "--path", r.HostPath}
	if r.ReadOnly {
		argv = append(argv, "--read-only")
	}
	if r.Confirmed {
		argv = append(argv, "-y")
	}
	steps, err := a.upSteps(r.VM, r.Start)
	if err != nil {
		return Task{}, err
	}
	return a.runTask("Create workspace "+r.ID, append(steps, one(argv...)...)), nil
}

// RemoveWorkspace needs confirmed. It forgets the workspace; the files
// on both sides stay.
func (a *App) RemoveWorkspace(id string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := workspace.ValidID(id); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, fmt.Errorf("removing workspace %s was not confirmed", id)
	}
	return a.runTask("Remove workspace "+id, one("workspace", "rm", id, "-y")), nil
}

// PickFolder shows the folder dialog; it returns "" when cancelled.
func (a *App) PickFolder() (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	if a.pick == nil {
		return "", errors.New("no folder dialog here")
	}
	return a.pick()
}

// SetDaemonAtLogin adds or removes the daemon's login service.
func (a *App) SetDaemonAtLogin(on bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if on {
		return a.runTask("Start the daemon at login", one("daemon", "install")), nil
	}
	return a.runTask("Do not start the daemon at login", one("daemon", "uninstall")), nil
}

func (a *App) SetAppAtLogin(on bool) error {
	if err := a.native(); err != nil {
		return err
	}
	return a.sys.setAppAtLogin(on)
}

// SetVMAutostart sets whether a VM starts when the daemon starts at login.
func (a *App) SetVMAutostart(name string, on bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := vm.ValidateName(name); err != nil {
		return Task{}, err
	}
	if on {
		return a.runTask("Start "+name+" at sign-in", one("autostart", name, "on")), nil
	}
	return a.runTask("Do not start "+name+" at sign-in", one("autostart", name, "off")), nil
}

// SetPower sets config.yaml's power: auto or off.
func (a *App) SetPower(mode string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if mode != "auto" && mode != "off" {
		return Task{}, fmt.Errorf("invalid power %q (want auto or off)", mode)
	}
	return a.runTask("Power: "+mode, one("power", mode)), nil
}

// SetHostGPU sets config.yaml's host_gpu: igpu, dgpu or system.
func (a *App) SetHostGPU(mode string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if mode != "igpu" && mode != "dgpu" && mode != "system" {
		return Task{}, fmt.Errorf("invalid host_gpu %q (want igpu, dgpu or system)", mode)
	}
	return a.runTask("Host GPU: "+mode, one("host-gpu", mode)), nil
}

// EnableVirgl gives a VM the virgl GPU: at once when it is stopped, else
// from its next start.
func (a *App) EnableVirgl(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Give "+name+" the virgl GPU", one("qemu", "use", "--vm", name, "--virgl")), nil
}

// DisableVirgl turns off a VM's virgl GPU: at once when it is stopped, else
// from its next cold start.
func (a *App) DisableVirgl(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Turn off "+name+"'s virgl GPU", one("qemu", "use", "--vm", name, "--no-virgl")), nil
}

func (a *App) BakeImage(spec string, fresh bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if _, err := image.Resolve(spec); err != nil {
		return Task{}, err
	}
	argv := []string{"image", "build", spec}
	if fresh {
		argv = append(argv, "--fresh")
	}
	return a.runTask("Bake image "+spec, oneCancellable(argv...)), nil
}

func (a *App) FetchImage(spec string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if _, err := image.Resolve(spec); err != nil {
		return Task{}, err
	}
	return a.runTask("Fetch base image "+spec, oneCancellable("image", "fetch", spec)), nil
}

func (a *App) SetDefaultImage(spec string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if spec == "" {
		return a.runTask("Clear default image", one("image", "default", "--clear")), nil
	}
	if _, err := image.Resolve(spec); err != nil {
		return Task{}, err
	}
	return a.runTask("Set default image to "+spec, one("image", "default", spec)), nil
}

func (a *App) RemoveImage(spec string, version int, base bool, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, fmt.Errorf("removing image %s was not confirmed", spec)
	}
	if _, err := image.Resolve(spec); err != nil {
		return Task{}, err
	}
	argv := []string{"image", "rm", spec}
	if base {
		argv = append(argv, "--base")
	} else if version > 0 {
		argv = append(argv, fmt.Sprintf("v%d", version))
	}
	argv = append(argv, "-y")
	return a.runTask("Remove image "+spec, one(argv...)), nil
}

func (a *App) PruneImages(confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, errors.New("pruning images was not confirmed")
	}
	return a.runTask("Prune unused images", one("image", "prune", "-y")), nil
}

// UninstallApp removes one catalog app from a VM without deleting user data
// under ~. It starts the VM first when start is set.
func (a *App) UninstallApp(vmName, id string, start, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(vmName, "app", appWords); err != nil {
		return Task{}, err
	}
	if !apps.ValidID(id) {
		return Task{}, fmt.Errorf("invalid app id %q", id)
	}
	if !confirmed {
		return Task{}, fmt.Errorf("uninstalling %s from %s was not confirmed", id, vmName)
	}
	steps, err := a.upSteps(vmName, start)
	if err != nil {
		return Task{}, err
	}
	steps = append(steps, one("app", "uninstall", vmName, id, "-y")...)
	return a.runTask("Uninstall "+id+" from "+vmName, steps), nil
}

// SetExplorerMenu enables or disables the Windows Explorer "Create PVM workspace"
// context menu entry under HKCU.
func (a *App) SetExplorerMenu(on bool) error {
	if err := a.native(); err != nil {
		return err
	}
	if a.sys.setExplorerMenu == nil {
		return errors.New("Windows Explorer integration is only supported on Windows")
	}
	return a.sys.setExplorerMenu(on)
}
