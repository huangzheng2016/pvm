package desktop

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

const (
	stateStopped  = "stopped"
	stateStarting = "starting"
	stateReady    = "ready"
	stateFailed   = "failed"

	direct = "direct"
)

// vmInfo is the part of a GET /v1/vms entry the app uses.
type vmInfo struct {
	Spec struct {
		Name   string `json:"name"`
		Image  string `json:"image"`
		Role   string `json:"role"`
		User   string `json:"user"`
		IP     string `json:"ip"`
		TZ     string `json:"tz"`
		Locale string `json:"locale"`
		CPUs   int    `json:"cpus"`
		MemMB  int    `json:"mem_mb"`
		DiskGB int    `json:"disk_gb"`
		// QEMUBuild is the build the VM is pinned to; empty follows the
		// default build.
		QEMUBuild    string `json:"qemu_build"`
		Autostart    bool   `json:"autostart"`
		Virgl        bool   `json:"virgl"`
		VirglNext    bool   `json:"virgl_next"`
		VirglOffNext bool   `json:"virgl_off_next"`
	} `json:"spec"`
	Running bool `json:"running"`
	// RunningQEMU is the build a running VM was started with.
	RunningQEMU *struct {
		ID string `json:"id"`
	} `json:"running_qemu"`
	Power *struct {
		Mode   string    `json:"mode"`
		Since  time.Time `json:"since"`
		Reason string    `json:"reason"`
	} `json:"power"`
	// Uptime is a Go duration, for a running VM.
	Uptime   string `json:"uptime"`
	Ready    bool   `json:"ready"`
	Recovery string `json:"recovery"`
	JobID    string `json:"job_id"`
	Stage    struct {
		Stage  string `json:"stage"`
		Detail string `json:"detail"`
	} `json:"stage"`
}

// vmState is the rule `pvm ls` uses. A running VM without a stage, as
// after a daemon restart, is starting; so is one whose last stage is
// ready while an identity reset is still pending.
func vmState(in vmInfo) (state, stage, hint string) {
	switch {
	case !in.Running:
		return stateStopped, "", ""
	case in.Ready:
		return stateReady, "", ""
	case in.Stage.Stage == "failed":
		return stateFailed, "", in.Stage.Detail
	case in.Stage.Stage == "ready":
		return stateStarting, "", ""
	}
	return stateStarting, in.Stage.Stage, ""
}

// routes is the routing state of GET /v1/clusters.
type routes struct {
	VMExits     map[string]string      `json:"vm_exits"`
	DefaultExit string                 `json:"default_exit"`
	RuleGroups  map[string][]RouteRule `json:"rule_groups"`
	Rules       []struct {
		Type    string `json:"type"`
		Pattern string `json:"pattern"`
		Action  string `json:"action"`
		Exit    string `json:"exit"`
	} `json:"rules"`
}

// readRoutes returns the one cluster pvm keeps; without a cluster yet
// every VM is direct.
func (a *App) readRoutes() (routes, error) {
	var clusters []routes
	if err := a.daemon.Get("/v1/clusters", &clusters); err != nil {
		return routes{}, err
	}
	if len(clusters) == 0 {
		return routes{}, nil
	}
	return clusters[0], nil
}

func (r routes) defaultExit() string {
	if r.DefaultExit == "" {
		return direct
	}
	return r.DefaultExit
}

// exitOf returns a VM's effective exit and whether it has its own.
func (r routes) exitOf(vm string) (name string, own bool) {
	if e := r.VMExits[vm]; e != "" {
		return e, true
	}
	return r.defaultExit(), false
}

func (a *App) readVMs() ([]vmInfo, error) {
	var infos []vmInfo
	if err := a.daemon.Get("/v1/vms", &infos); err != nil {
		return nil, err
	}
	return infos, nil
}

// VM is one row of the VM list.
type VM struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	State string `json:"state"` // stopped, starting, ready or failed
	// Stage is the current stage of a starting VM, when it has one.
	Stage string `json:"stage"`
	// Hint says what to do about a failed VM.
	Hint   string `json:"hint"`
	CPUs   int    `json:"cpus"`
	MemMB  int    `json:"mem_mb"`
	DiskGB int    `json:"disk_gb"`
	Exit   string `json:"exit"` // an exit name, or direct
	// ExitOwn is false when the VM follows the default exit.
	ExitOwn bool `json:"exit_own"`
	Default bool `json:"default"`
	// QEMU is the build the VM is pinned to; empty follows the default.
	QEMU string `json:"qemu"`
	// QEMURunning is the build a running VM was started with, which it
	// keeps until it restarts; "" when stopped.
	QEMURunning string `json:"qemu_running"`
	// QEMUMissing: the build it is pinned to is not installed.
	QEMUMissing bool `json:"qemu_missing"`
	// PerfVM: under WHPX the VM gets the PerfVM CPU profile at its next
	// start, as its build is validated for it and perfvm is not off.
	PerfVM bool `json:"perfvm"`
	// Virgl, VirglNext, VirglOffNext and VirglOK reflect the VM's virgl
	// GPU state, pending cold-start toggle, and build+image support.
	Virgl        bool `json:"virgl"`
	VirglNext    bool `json:"virgl_next"`
	VirglOffNext bool `json:"virgl_off_next"`
	VirglOK      bool `json:"virgl_ok"`
	// User is the login user pvm made in the guest; IP its address on
	// the cluster network, empty before it has one.
	User string `json:"user"`
	IP   string `json:"ip"`
	// UptimeS is how long a running VM has run, in seconds.
	UptimeS int64 `json:"uptime_s"`
	// TZ and Locale are the region the VM's exit gave it.
	TZ     string `json:"tz"`
	Locale string `json:"locale"`
	// Autostart: the VM starts when the daemon starts at login.
	Autostart bool `json:"autostart"`
	// Power is how a running VM is scheduled: perf, eco or full (power:
	// off), "" when not running or not known yet; PowerReason why (idle,
	// busy, app, exec, input, start, login, off) and PowerSince since when
	// (RFC 3339).
	Power       string `json:"power"`
	PowerReason string `json:"power_reason"`
	PowerSince  string `json:"power_since"`
	// Recovery says what fits a failed or stopped VM: "", "start", "restart", or "recreate".
	Recovery string `json:"recovery"`
}

// VMs lists the user VMs; gateways are hidden.
func (a *App) VMs() ([]VM, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	infos, err := a.readVMs()
	if err != nil {
		return nil, err
	}
	rt, err := a.readRoutes()
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(a.p.ConfigFile())
	if err != nil {
		return nil, err
	}
	// an unreadable registry shows on the QEMU page, not on every VM
	builds, err := qemu.LoadState(a.p)
	if err != nil {
		builds = nil
	}
	pins, err := qemu.LoadPins()
	if err != nil {
		return nil, err
	}
	list := []VM{}
	for _, in := range infos {
		if in.Spec.Role == "gateway" || in.Spec.Role == "bake" {
			continue
		}
		v := VM{
			Name: in.Spec.Name, Image: in.Spec.Image,
			CPUs: in.Spec.CPUs, MemMB: in.Spec.MemMB, DiskGB: in.Spec.DiskGB,
			Default: in.Spec.Name == a.defaultVM(cfg),
			QEMU:    in.Spec.QEMUBuild,
			User:    in.Spec.User, IP: in.Spec.IP, TZ: in.Spec.TZ, Locale: in.Spec.Locale,
			Autostart: in.Spec.Autostart,
		}
		if in.Running && in.RunningQEMU != nil {
			v.QEMURunning = in.RunningQEMU.ID
		}
		if p := in.Power; p != nil && in.Running && p.Mode != "" {
			v.Power, v.PowerReason, v.PowerSince = p.Mode, p.Reason, p.Since.UTC().Format(time.RFC3339)
		}
		if d, err := time.ParseDuration(in.Uptime); err == nil && in.Running {
			v.UptimeS = int64(d / time.Second)
		}
		v.QEMUMissing = builds != nil && v.QEMU != "" && builds.Find(v.QEMU) == nil
		v.PerfVM = cfg.PerfVMAllowed() && perfVMBuild(builds, pins, v.QEMU)
		v.Virgl = in.Spec.Virgl
		v.VirglNext = in.Spec.VirglNext
		v.VirglOffNext = in.Spec.VirglOffNext
		v.VirglOK = virglBuild(builds, pins, v.QEMU) && image.SupportsVirgl(in.Spec.Image)
		v.State, v.Stage, v.Hint = vmState(in)
		v.Exit, v.ExitOwn = rt.exitOf(v.Name)
		v.Recovery = in.Recovery
		list = append(list, v)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, nil
}

// CatalogApp is one program of the built-in catalog.
type CatalogApp struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Homepage    string `json:"homepage"`
	Source      string `json:"source"` // official or community
	// Window is false for a program that runs in a terminal.
	Window bool   `json:"window"`
	Start  string `json:"start"`
}

// Catalog lists the programs `pvm app install` knows, as the daemon
// reports them: the app may be older than the pvm it sits next to.
func (a *App) Catalog() ([]CatalogApp, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	return a.readCatalog()
}

func (a *App) readCatalog() ([]CatalogApp, error) {
	list := []CatalogApp{}
	if err := a.daemon.Get("/v1/apps/catalog", &list); err != nil {
		return nil, err
	}
	return list, nil
}

// InstalledApps lists the catalog programs installed in one VM. It is
// not part of VMs because the daemon asks the guest about running apps
// to answer it, which is too much for every poll.
func (a *App) InstalledApps(vm string) ([]CatalogApp, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	if err := checkVM(vm); err != nil {
		return nil, err
	}
	var resp struct {
		Installed map[string][]string `json:"installed"`
	}
	if err := a.daemon.Get("/v1/vms/"+url.PathEscape(vm)+"/apps", &resp); err != nil {
		return nil, err
	}
	catalog, err := a.readCatalog()
	if err != nil {
		return nil, err
	}
	list := []CatalogApp{}
	for _, c := range catalog {
		if slices.Contains(resp.Installed[vm], c.ID) {
			list = append(list, c)
		}
	}
	return list, nil
}

// appProgram is a program name AppIcons may ask about: the first word
// of a command, without a path. The daemon checks it again.
var appProgram = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// AppIcons maps programs to the icons of their desktop entries in the
// VM, as data URLs for an image. A program without one is absent. A
// stopped VM answers with what its guest last showed.
func (a *App) AppIcons(vm string, programs []string) (map[string]string, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	if err := checkVM(vm); err != nil {
		return nil, err
	}
	q := url.Values{}
	for _, p := range programs {
		if !appProgram.MatchString(p) {
			return nil, fmt.Errorf("invalid program name %q", p)
		}
		q.Add("program", p)
	}
	if len(q) == 0 {
		return map[string]string{}, nil
	}
	var icons map[string]struct {
		Type string `json:"type"`
		Data []byte `json:"data"`
	}
	if err := a.daemon.Get("/v1/vms/"+url.PathEscape(vm)+"/apps/icons?"+q.Encode(), &icons); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for p, icon := range icons {
		if icon.Type == "image/png" || icon.Type == "image/svg+xml" {
			out[p] = "data:" + icon.Type + ";base64," + base64.StdEncoding.EncodeToString(icon.Data)
		}
	}
	return out, nil
}

// AppSettings reads what `pvm app config` holds for a VM, with every
// field named: the form shows them before anything is changed.
func (a *App) AppSettings(vm string) (AppConfig, error) {
	if err := a.native(); err != nil {
		return AppConfig{}, err
	}
	if err := checkVM(vm); err != nil {
		return AppConfig{}, err
	}
	var resp struct {
		Clipboard     string  `json:"clipboard"`
		Drop          bool    `json:"drop"`
		Notifications bool    `json:"notifications"`
		Audio         string  `json:"audio"`
		AudioSilence  string  `json:"audio_silence"`
		RenderCPUs    int     `json:"render_cpus"`
		Scale         float64 `json:"scale"`
		Keyring       string  `json:"keyring"`
		Passkeys      string  `json:"passkeys"`
		GPU           string  `json:"gpu"`
		Motion        string  `json:"motion"`
		Touch         string  `json:"touch"`
		MotionMode    string  `json:"motion_mode"`
		Virgl         bool    `json:"virgl"`
		VirglNext     bool    `json:"virgl_next"`
		VirglOffNext  bool    `json:"virgl_off_next"`
		VirglOK       bool    `json:"virgl_ok"`
		RunningApps   int     `json:"running_apps"`
	}
	if err := a.daemon.Get("/v1/vms/"+url.PathEscape(vm)+"/apps/config", &resp); err != nil {
		return AppConfig{}, err
	}
	touch := resp.Touch
	if touch == "" {
		touch = "scroll"
	}
	c := AppConfig{Clipboard: resp.Clipboard, Drop: "off", Notifications: "off", Audio: resp.Audio, AudioSilence: resp.AudioSilence, RenderCPUs: strconv.Itoa(resp.RenderCPUs), Scale: strconv.FormatFloat(resp.Scale, 'f', -1, 64), Keyring: resp.Keyring, Passkeys: resp.Passkeys, GPU: resp.GPU, Motion: resp.Motion, Touch: touch, MotionMode: resp.MotionMode,
		Virgl: resp.Virgl, VirglNext: resp.VirglNext, VirglOffNext: resp.VirglOffNext, VirglOK: resp.VirglOK, RunningApps: resp.RunningApps}
	if resp.Drop {
		c.Drop = "on"
	}
	if resp.Notifications {
		c.Notifications = "on"
	}
	return c, nil
}

// Exit is one exit node. Tokens, keys and addresses inside the tunnel
// stay in the backend.
type Exit struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"` // agent (pvm-exit over WireGuard), warp or mihomo
	Endpoint string `json:"endpoint"`
	// Server is an agent exit's control plane.
	Server string `json:"server"`
	// Transport is udp or tcp, for agent exits.
	Transport string `json:"transport"`
	// TZ and Locale are the ones set, "" for automatic: TZAuto is the
	// zone found from the exit's address, "" before a VM used the exit,
	// and the locale is then en_US.UTF-8.
	TZ      string `json:"tz"`
	TZAuto  string `json:"tz_auto"`
	Locale  string `json:"locale"`
	Default bool   `json:"default"`
	// IPMode is how pvm treats the exit's address moving: static, dynamic
	// or off. IPScope is how far a dynamic one may move, and Anchor where
	// it was first seen.
	IPMode  string `json:"ip_mode"`
	IPScope string `json:"ip_scope"`
	Anchor  string `json:"anchor"`
	// AnchorIP is the exit address the policy was anchored to.
	AnchorIP string `json:"anchor_ip"`
	// Node is a Mihomo exit's exit node, and Chain the nodes its traffic
	// passes, Node last.
	Node  string   `json:"node"`
	Chain []string `json:"chain"`
	// File is the config file a Mihomo exit's nodes came from, and
	// Subscription the link they come from instead.
	File         string        `json:"file"`
	Subscription *Subscription `json:"subscription"`
	// VMs are the VMs whose traffic leaves through this exit, by their own
	// route or by following the default.
	VMs []string `json:"vms"`
	// Rules are the split rules that name this exit.
	Rules []string `json:"rules"`
	// SSH is where pvm reaches an agent exit's VPS to make invites, as
	// pvm exit deploy or pvm exit invite --ssh last did; "" when unknown.
	SSH string `json:"ssh"`
}

// Subscription is a Mihomo exit's subscription. Its link holds the
// provider's token and stays in the backend: the page shows the host.
type Subscription struct {
	Host string `json:"host"`
	// Every is off, 6h, 12h, 24h or 7d.
	Every string `json:"every"`
	// UpdatedAt is RFC 3339, "" before the first update; Error is why it
	// failed.
	UpdatedAt string `json:"updated_at"`
	Error     string `json:"error"`
	// Added and Removed are the nodes the last update brought and took.
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	// Kept are nodes of the chain that left the subscription; the exit
	// keeps using them until the user picks others.
	Kept []string `json:"kept"`
	// NextUpdate is when the daemon next downloads it (RFC 3339), at the
	// latest 10 minutes later and only while the gateway runs; "" when
	// it is updated only by hand.
	NextUpdate string `json:"next_update"`
}

// DefaultExit is the exit VMs without their own follow: direct or a
// name, which may be that of an exit that was removed.
func (a *App) DefaultExit() (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	rt, err := a.readRoutes()
	if err != nil {
		return "", err
	}
	return rt.defaultExit(), nil
}

func (a *App) exitsDir() string { return filepath.Join(a.p.Home, "exits") }

// Exits lists the exits with who uses each.
func (a *App) Exits() ([]Exit, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	entries, err := exit.ListEntries(a.exitsDir())
	if err != nil {
		return nil, err
	}
	infos, err := a.readVMs()
	if err != nil {
		return nil, err
	}
	rt, err := a.readRoutes()
	if err != nil {
		return nil, err
	}
	list := []Exit{}
	for _, e := range entries {
		list = append(list, exitView(e, infos, rt))
	}
	return list, nil
}

func exitView(e *exit.Entry, infos []vmInfo, rt routes) Exit {
	v := Exit{
		Name: e.Name, Kind: "agent", Endpoint: e.Endpoint,
		TZ: e.TZ, TZAuto: e.AutoTZ, Locale: e.Locale,
		Default: rt.DefaultExit == e.Name, SSH: e.SSH,
		VMs: []string{}, Rules: []string{}, Chain: []string{},
	}
	switch {
	case e.IsWARP():
		v.Kind = "warp"
	case e.IsMihomo():
		v.Kind = "mihomo"
		if m := e.Mihomo; m != nil {
			v.Node = m.Selected
			v.Chain = append(v.Chain, m.Hops()...)
			v.File = m.File
			if s := m.Subscription; s != nil {
				v.Subscription = &Subscription{
					Host: s.Host, Every: s.Every, Error: s.Error,
					Added: nonNil(s.Added), Removed: nonNil(s.Removed), Kept: nonNil(s.Kept),
				}
				if !s.UpdatedAt.IsZero() {
					v.Subscription.UpdatedAt = s.UpdatedAt.UTC().Format(time.RFC3339)
				}
				if next := s.NextUpdate(); !next.IsZero() {
					v.Subscription.NextUpdate = next.UTC().Format(time.RFC3339)
				}
			}
		}
	default:
		v.Transport = e.Transport
		v.Server = e.Server
	}
	v.IPMode = "off"
	if p := e.Policy; p != nil {
		v.IPMode, v.IPScope, v.AnchorIP = p.Mode, p.Scope, p.AnchorIP
		var at []string
		for _, part := range []string{p.City, p.Region, p.Country} {
			if part != "" && !slices.Contains(at, part) {
				at = append(at, part)
			}
		}
		v.Anchor = strings.Join(at, ", ")
	}
	for _, in := range infos {
		if in.Spec.Role == "gateway" || in.Spec.Role == "bake" {
			continue
		}
		if name, _ := rt.exitOf(in.Spec.Name); name == e.Name {
			v.VMs = append(v.VMs, in.Spec.Name)
		}
	}
	// a route can outlive the list entry of its VM
	for vm, name := range rt.VMExits {
		if name == e.Name && !slices.Contains(v.VMs, vm) {
			v.VMs = append(v.VMs, vm)
		}
	}
	sort.Strings(v.VMs)
	for _, r := range rt.Rules {
		if r.Exit == e.Name {
			v.Rules = append(v.Rules, r.Type+" "+r.Pattern)
		}
	}
	var rgNames []string
	for g := range rt.RuleGroups {
		rgNames = append(rgNames, g)
	}
	sort.Strings(rgNames)
	for _, g := range rgNames {
		for _, r := range rt.RuleGroups[g] {
			if r.Action == "proxy" && r.Exit == e.Name {
				v.Rules = append(v.Rules, g+": "+r.Type+" "+r.Pattern)
			}
		}
	}
	return v
}

// Workspace is one host folder bound to a VM.
type Workspace struct {
	ID        string `json:"id"`
	VM        string `json:"vm"`
	Mode      string `json:"mode"` // mount, sync or copy
	HostPath  string `json:"host_path"`
	GuestPath string `json:"guest_path"`
	ReadOnly  bool   `json:"read_only"`
	// LastTransfer is RFC 3339, or empty when nothing was transferred.
	LastTransfer string `json:"last_transfer"`
}

func (a *App) Workspaces() ([]Workspace, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	all, err := workspace.NewStore(a.p).List()
	if err != nil {
		return nil, err
	}
	list := []Workspace{}
	for _, ws := range all {
		v := Workspace{
			ID: ws.ID, VM: ws.VM, Mode: string(ws.Mode),
			HostPath: ws.HostPath, GuestPath: ws.GuestPath, ReadOnly: ws.ReadOnly,
		}
		if !ws.LastTransfer.IsZero() {
			v.LastTransfer = ws.LastTransfer.Format(time.RFC3339)
		}
		list = append(list, v)
	}
	return list, nil
}

// Settings is the state of the Settings screen.
type Settings struct {
	DefaultVM string `json:"default_vm"`
	// DaemonAtLogin is whether the daemon's login service is installed, and
	// DaemonAtLoginOld whether it predates autostart (it starts no VMs).
	DaemonAtLogin    bool `json:"daemon_at_login"`
	DaemonAtLoginOld bool `json:"daemon_at_login_old"`
	AppAtLogin       bool `json:"app_at_login"`
	// Power is config.yaml's power: auto schedules VMs by load, off runs
	// them at full speed.
	Power string `json:"power"`
	// HostGPU is config.yaml's host_gpu: igpu, dgpu, or system.
	HostGPU string `json:"host_gpu"`
	// ExplorerMenu is whether the Windows Explorer "Create PVM workspace"
	// context menu is registered under HKCU.
	ExplorerMenu bool `json:"explorer_menu"`
}

func (a *App) Settings() (Settings, error) {
	if err := a.native(); err != nil {
		return Settings{}, err
	}
	cfg, err := config.Load(a.p.ConfigFile())
	if err != nil {
		return Settings{}, err
	}
	s := Settings{DefaultVM: a.defaultVM(cfg), Power: "auto", HostGPU: cfg.EffectiveHostGPU()}
	if !cfg.PowerAuto() {
		s.Power = "off"
	}
	if s.DaemonAtLogin, err = a.sys.daemonAtLogin(); err != nil {
		return Settings{}, err
	}
	s.DaemonAtLoginOld = s.DaemonAtLogin && a.sys.daemonTaskOld()
	if s.AppAtLogin, err = a.sys.appAtLogin(); err != nil {
		return Settings{}, err
	}
	if a.sys.explorerMenu != nil {
		if on, err := a.sys.explorerMenu(); err == nil {
			s.ExplorerMenu = on
		}
	}
	return s, nil
}

// Image is one choice of the Create form.
type Image struct {
	Spec string `json:"spec"`
	// Golden is true when a baked image is cached, so create needs no
	// download or bake.
	Golden bool `json:"golden"`
}

func (a *App) Images() ([]Image, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	list := []Image{}
	for _, spec := range image.Supported() {
		distro, version, _ := strings.Cut(spec, ":")
		g, err := image.LatestGolden(a.p.Images, distro, version)
		if err != nil {
			return nil, fmt.Errorf("read golden image catalog: %w", err)
		}
		list = append(list, Image{Spec: spec, Golden: g != nil})
	}
	return list, nil
}

// ImageRecord is one cached golden or base image on disk, with dependency and
// recipe-freshness metadata for the Images management page.
type ImageRecord struct {
	Spec          string   `json:"spec"`
	Distro        string   `json:"distro"`
	ImageVersion  string   `json:"image_version"`
	Kind          string   `json:"kind"` // "golden" or "base"
	Version       int      `json:"version"`
	File          string   `json:"file"`
	SizeBytes     int64    `json:"size_bytes"`
	BuiltAt       string   `json:"built_at"`
	QEMUBuild     string   `json:"qemu_build"`
	RecipeVersion int      `json:"recipe_version"`
	Outdated      bool     `json:"outdated"`
	Latest        bool     `json:"latest"`
	Default       bool     `json:"default"`
	UsedBy        []string `json:"used_by"`
}

func (a *App) defaultImageSpec() string {
	raw, err := os.ReadFile(filepath.Join(a.p.Home, "defaults.json"))
	if err != nil {
		return ""
	}
	var st struct {
		DefaultImage string `json:"default_image"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return ""
	}
	return st.DefaultImage
}

func (a *App) ImageRecords() ([]ImageRecord, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	imgs, err := image.List(a.p.Images)
	if err != nil {
		return nil, err
	}
	goldens, err := image.ListGolden(a.p.Images)
	if err != nil {
		return nil, fmt.Errorf("read golden image catalog: %w", err)
	}
	users, err := image.FindImageUsers(a.p.VMs)
	if err != nil {
		return nil, fmt.Errorf("scan vm backing files: %w", err)
	}
	defImg := a.defaultImageSpec()
	latestVer := map[string]int{}
	for _, g := range goldens {
		key := g.Distro + ":" + g.ImageVersion
		if g.Version > latestVer[key] {
			latestVer[key] = g.Version
		}
	}
	list := make([]ImageRecord, 0, len(goldens)+len(imgs))
	for _, g := range goldens {
		spec := g.Distro + ":" + g.ImageVersion
		full := filepath.Join(image.GoldenDir(a.p.Images), g.File)
		var size int64
		if fi, err := os.Stat(full); err == nil {
			size = fi.Size()
		}
		builtAt := ""
		if !g.BuiltAt.IsZero() {
			builtAt = g.BuiltAt.UTC().Format(time.RFC3339)
		}
		list = append(list, ImageRecord{
			Spec:          spec,
			Distro:        g.Distro,
			ImageVersion:  g.ImageVersion,
			Kind:          "golden",
			Version:       g.Version,
			File:          g.File,
			SizeBytes:     size,
			BuiltAt:       builtAt,
			QEMUBuild:     g.QEMUBuild,
			RecipeVersion: g.RecipeVersion,
			Outdated:      g.Outdated(),
			Latest:        g.Version == latestVer[spec],
			Default:       defImg != "" && spec == defImg,
			UsedBy:        nonNil(image.ImageUsersForPath(users, full)),
		})
	}
	for _, im := range imgs {
		stem := strings.TrimSuffix(im.Name, ".qcow2")
		parts := strings.Split(stem, "-")
		distro, ver, spec := "", "", stem
		if len(parts) >= 3 {
			distro = parts[0]
			ver = strings.Join(parts[1:len(parts)-1], "-")
			spec = distro + ":" + ver
		}
		list = append(list, ImageRecord{
			Spec:         spec,
			Distro:       distro,
			ImageVersion: ver,
			Kind:         "base",
			File:         im.Name,
			SizeBytes:    im.Size,
			Default:      defImg != "" && spec == defImg,
			UsedBy:       nonNil(image.ImageUsersForPath(users, im.Path)),
		})
	}
	return list, nil
}

// CreateDefaults fills the Create form.
type CreateDefaults struct {
	User   string `json:"user"`
	CPUs   int    `json:"cpus"`
	MemMB  int    `json:"mem_mb"`
	DiskGB int    `json:"disk_gb"`
	// Exit is the default exit a new VM follows, or direct.
	Exit string `json:"exit"`
}

// CreateDefaults reads config.yaml as the CLI does. A running daemon
// keeps the values it loaded at its start, so create always passes the
// form's numbers instead of relying on either.
func (a *App) CreateDefaults() (CreateDefaults, error) {
	if err := a.native(); err != nil {
		return CreateDefaults{}, err
	}
	cfg, err := config.Load(a.p.ConfigFile())
	if err != nil {
		return CreateDefaults{}, err
	}
	rt, err := a.readRoutes()
	if err != nil {
		return CreateDefaults{}, err
	}
	return CreateDefaults{
		User: "pvm",
		CPUs: cfg.Defaults.CPUs, MemMB: cfg.Defaults.MemMB, DiskGB: cfg.Defaults.DiskGB,
		Exit: rt.defaultExit(),
	}, nil
}

// nonNil keeps a list a JSON array for the page.
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// perfVMBuild reports whether the build a VM runs on, pinned or the
// default, is validated for PerfVM.
func perfVMBuild(builds *qemu.State, pins *qemu.Pins, pinned string) bool {
	if builds == nil {
		return false
	}
	id := pinned
	if id == "" {
		id = builds.Default
	}
	b := builds.Find(id)
	return b != nil && pins.DeclaresFor(b.BuildIdentity)[qemu.DeclareWHPXAVX]
}

func virglBuild(builds *qemu.State, pins *qemu.Pins, pinned string) bool {
	if builds == nil {
		return false
	}
	id := pinned
	if id == "" {
		id = builds.Default
	}
	b := builds.Find(id)
	return b != nil && pins.DeclaresFor(b.BuildIdentity)[qemu.DeclareVirgl] && b.Caps.Virgl
}

// defaultVM returns the VM `pvm default` keeps in defaults.json, falling back
// to legacy default_vm in config.yaml so existing v1.5.x hosts keep working.
func (a *App) defaultVM(cfg *config.Config) string {
	var st struct {
		DefaultVM string `json:"default_vm"`
	}
	if raw, err := os.ReadFile(filepath.Join(a.p.Home, "defaults.json")); err == nil {
		if err := json.Unmarshal(raw, &st); err == nil && st.DefaultVM != "" {
			return st.DefaultVM
		}
	}
	if cfg != nil {
		return cfg.DefaultVM
	}
	return ""
}
