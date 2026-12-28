package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/netcheck"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

// fakeDaemon answers reads from JSON kept per path.
type fakeDaemon struct {
	mu        sync.Mutex
	healthy   bool
	routes    map[string]string
	jobEvents map[string][]progress.Event
	// onGet runs before each read, to change the answers between polls.
	onGet func(path string)
}

func (d *fakeDaemon) Healthy() bool { return d.healthy }

func (d *fakeDaemon) set(path, body string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.routes[path] = body
}

func (d *fakeDaemon) Get(path string, out any) error {
	if d.onGet != nil {
		d.onGet(path)
	}
	d.mu.Lock()
	body, ok := d.routes[path]
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("no route %s", path)
	}
	return json.Unmarshal([]byte(body), out)
}

// Exec answers from the route "exec <vm> <argv...>".
func (d *fakeDaemon) Exec(vm string, argv []string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	body, ok := d.routes["exec "+vm+" "+strings.Join(argv, " ")]
	if !ok {
		return "", fmt.Errorf("no exec route for %s", vm)
	}
	return body, nil
}

func (d *fakeDaemon) JobEvents(_ context.Context, id string, onEvent func(progress.Event)) error {
	d.mu.Lock()
	evs, ok := d.jobEvents[id]
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("no job events for %s", id)
	}
	for _, ev := range evs {
		onEvent(ev)
	}
	return nil
}

func (d *fakeDaemon) Events(ctx context.Context, _ func()) error {
	<-ctx.Done()
	return ctx.Err()
}

// fakeRunner records every pvm command and fails those picked by fail.
type fakeRunner struct {
	mu    sync.Mutex
	calls []command
	fail  func(c command) bool
	// during runs while the command "runs".
	during func(c command, line func(string))
}

func (r *fakeRunner) run(c command, line func(string)) (int, error) {
	r.mu.Lock()
	r.calls = append(r.calls, c)
	r.mu.Unlock()
	if r.during != nil {
		r.during(c, line)
	}
	if r.fail != nil && r.fail(c) {
		line("pvm: it broke")
		return 1, nil
	}
	return 0, nil
}

func (r *fakeRunner) argvs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		out = append(out, strings.Join(c.argv, " "))
	}
	return out
}

type fixture struct {
	app    *App
	daemon *fakeDaemon
	runner *fakeRunner

	mu        sync.Mutex
	events    []any
	terminals []string
	folders   []string
	atLogin   *bool
}

const (
	userVMs  = `[{"spec":{"name":"dev1","image":"ubuntu:24.04","role":"user","cpus":2,"mem_mb":2048,"disk_gb":20},"running":true,"ready":true,"stage":{"stage":"ready"}}]`
	catalog  = `[{"id":"claude-desktop","name":"Claude Desktop","window":true,"start":"claude-desktop"},{"id":"codex","name":"Codex CLI","start":"codex"}]`
	clusters = `[{"id":1,"gateway":"pvm-gw1"}]`
)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		daemon: &fakeDaemon{
			healthy:   true,
			jobEvents: map[string][]progress.Event{},
			routes: map[string]string{
			"/v1/vms":          userVMs,
			"/v1/clusters":     clusters,
			"/v1/apps/catalog": catalog,
			"/v1/status":       `{"version":"1.2.3","accel":"whpx","tcg_fallback":1}`,
		}},
		runner: &fakeRunner{},
	}
	f.app = New(p, Options{
		Emit: func(event string, data any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.events = append(f.events, map[string]any{"event": event, "data": data})
		},
		PickFolder: func() (string, error) { return "picked", nil },
	})
	f.app.daemon = f.daemon
	f.app.run = f.runner
	f.app.locateCLI = func() (string, bool, error) { return "", false, errors.New("no pvm in tests") }
	f.app.xpraAvailable = func() bool { return false }
	f.app.backend = func() (string, error) { return "native", nil }
	f.app.pollInterval = time.Millisecond
	f.app.followTimeout = 2 * time.Second
	f.app.lostTimeout = 2 * time.Second
	f.app.sys = system{
		openTerminal: func(dir string, args []string) error {
			f.terminals = append(f.terminals, dir+"|"+strings.Join(args, " "))
			return nil
		},
		openFolder:    func(path string) error { f.folders = append(f.folders, path); return nil },
		appAtLogin:    func() (bool, error) { return f.atLogin != nil && *f.atLogin, nil },
		setAppAtLogin: func(on bool) error { f.atLogin = &on; return nil },
		daemonAtLogin: func() (bool, error) { return true, nil },
		daemonTaskOld: func() bool { return false },
	}
	return f
}

func (f *fixture) saveExit(t *testing.T, e *exit.Entry) {
	t.Helper()
	if err := exit.SaveEntry(f.app.exitsDir(), e); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) saveWorkspace(t *testing.T, id, vm string) string {
	t.Helper()
	host := t.TempDir()
	ws := &workspace.Workspace{ID: id, VM: vm, Mode: workspace.ModeSync, HostPath: host,
		GuestPath: workspace.GuestPathFor(id), LastTransfer: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err := workspace.NewStore(f.app.p).Save(ws); err != nil {
		t.Fatal(err)
	}
	return host
}

func TestVMState(t *testing.T) {
	type stage = struct {
		Stage  string `json:"stage"`
		Detail string `json:"detail"`
	}
	for _, tc := range []struct {
		name             string
		in               vmInfo
		state, stg, hint string
	}{
		{"stopped", vmInfo{}, stateStopped, "", ""},
		{"stopped keeps no stage", vmInfo{Stage: stage{Stage: "failed", Detail: "x"}}, stateStopped, "", ""},
		{"ready", vmInfo{Running: true, Ready: true, Stage: stage{Stage: "ready"}}, stateReady, "", ""},
		{"no stage yet", vmInfo{Running: true}, stateStarting, "", ""},
		{"boot", vmInfo{Running: true, Stage: stage{Stage: "boot"}}, stateStarting, "boot", ""},
		{"provision", vmInfo{Running: true, Stage: stage{Stage: "provision", Detail: "cloud-init"}}, stateStarting, "provision", ""},
		{"identity reset pending", vmInfo{Running: true, Stage: stage{Stage: "ready"}}, stateStarting, "", ""},
		{"failed", vmInfo{Running: true, Stage: stage{Stage: "failed", Detail: "see pvm logs dev1"}}, stateFailed, "", "see pvm logs dev1"},
	} {
		state, stg, hint := vmState(tc.in)
		if state != tc.state || stg != tc.stg || hint != tc.hint {
			t.Errorf("%s: got %q %q %q, want %q %q %q", tc.name, state, stg, hint, tc.state, tc.stg, tc.hint)
		}
	}
}

func TestState(t *testing.T) {
	f := newFixture(t)
	st, err := f.app.State()
	if err != nil {
		t.Fatal(err)
	}
	if !st.DaemonHealthy || st.DaemonStopped || st.DaemonVersion != "1.2.3" || st.Accel != "whpx" || st.TCGFallback != 1 || st.DataDir != f.app.p.Home {
		t.Fatalf("state = %+v", st)
	}
	if st.HostCPUs != runtime.NumCPU() {
		t.Fatalf("host cpus = %d, want %d", st.HostCPUs, runtime.NumCPU())
	}

	f.daemon.healthy = false
	if err := os.WriteFile(f.app.p.DaemonStopMark(), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = f.app.State()
	if err != nil {
		t.Fatal(err)
	}
	if st.DaemonHealthy || !st.DaemonStopped || st.DaemonVersion != "" {
		t.Fatalf("stopped state = %+v", st)
	}
}

func TestDisk(t *testing.T) {
	f := newFixture(t)
	argv := "df -B1M --output=used,size /"
	f.daemon.set("exec dev1 "+argv, " Used 1M-blocks\n 9011    20030\n")
	d, err := f.app.Disk("dev1")
	if err != nil || d != (Disk{UsedMB: 9011, TotalMB: 20030}) {
		t.Fatalf("disk = %+v, %v", d, err)
	}
	for _, out := range []string{"", "Used 1M-blocks\n", " Used 1M-blocks\n 9011M 20030M\n", "a\nb\nc\n"} {
		f.daemon.set("exec dev1 "+argv, out)
		if d, err := f.app.Disk("dev1"); err == nil {
			t.Errorf("df output %q read as %+v", out, d)
		}
	}
	if _, err := f.app.Disk("../x"); err == nil {
		t.Error("an invalid VM name was taken")
	}
}

func TestReads(t *testing.T) {
	f := newFixture(t)
	f.daemon.set("/v1/vms", `[
		{"spec":{"name":"pvm-gw1","role":"gateway"},"running":true},
		{"spec":{"name":"dev2","role":"user","cpus":4,"mem_mb":4096,"disk_gb":40,"user":"dev","ip":"100.99.1.12","tz":"Europe/Berlin","locale":"de_DE.UTF-8","qemu_build":"11.0.2-pvm1"},
			"running":true,"uptime":"2h14m3.5s","stage":{"stage":"failed","detail":"cloud-init failed; pvm logs dev2"}},
		{"spec":{"name":"dev1","role":"user"},"running":true,"stage":{"stage":"ssh"}},
		{"spec":{"name":"dev3","role":"user"}}]`)
	f.daemon.set("/v1/clusters", `[{"id":1,"gateway":"pvm-gw1","default_exit":"my-exit",
		"vm_exits":{"dev2":"direct","gone":"my-exit"},
		"rules":[{"type":"domain-suffix","pattern":"example.com","action":"proxy","exit":"my-exit"}]}]`)
	if err := config.SetDefaultVM(f.app.p.ConfigFile(), "dev3"); err != nil {
		t.Fatal(err)
	}
	f.saveExit(t, &exit.Entry{Name: "my-exit", Server: "vps.example.com:18443", TunnelIP: "100.99.0.2", Endpoint: "vps.example.com:51820", Transport: "tcp", AutoTZ: "Europe/Berlin", Locale: "de_DE.UTF-8",
		Policy: &netcheck.ExitPolicy{Mode: "dynamic", Scope: "country", AnchorIP: "203.0.113.10", Country: "DE", Region: "Berlin", City: "Berlin"}})
	f.saveExit(t, &exit.Entry{Name: "my-sub", Provider: exit.ProviderMihomo, Mihomo: &exit.MihomoSpec{Selected: "JP 01", Chain: []string{"HK 01", "JP 01"}}})
	f.saveExit(t, &exit.Entry{Name: "my-warp", Provider: exit.ProviderWARP, TZ: "Asia/Tokyo"})

	vms, err := f.app.VMs()
	if err != nil {
		t.Fatal(err)
	}
	want := []VM{
		{Name: "dev1", State: stateStarting, Stage: "ssh", Exit: "my-exit"},
		{Name: "dev2", State: stateFailed, Hint: "cloud-init failed; pvm logs dev2", CPUs: 4, MemMB: 4096, DiskGB: 40, Exit: "direct", ExitOwn: true,
			QEMU: "11.0.2-pvm1", QEMUMissing: true, User: "dev", IP: "100.99.1.12", UptimeS: 8043, TZ: "Europe/Berlin", Locale: "de_DE.UTF-8"},
		{Name: "dev3", State: stateStopped, Exit: "my-exit", Default: true},
	}
	if !reflect.DeepEqual(vms, want) {
		t.Fatalf("vms = %+v\nwant  %+v", vms, want)
	}

	exits, err := f.app.Exits()
	if err != nil {
		t.Fatal(err)
	}
	wantExits := []Exit{
		{Name: "my-exit", Kind: "agent", Endpoint: "vps.example.com:51820", Server: "vps.example.com:18443", Transport: "tcp", TZAuto: "Europe/Berlin", Locale: "de_DE.UTF-8",
			IPMode: "dynamic", IPScope: "country", Anchor: "Berlin, DE", AnchorIP: "203.0.113.10", Chain: []string{},
			Default: true, VMs: []string{"dev1", "dev3", "gone"}, Rules: []string{"domain-suffix example.com"}},
		{Name: "my-sub", Kind: "mihomo", IPMode: "off", Node: "JP 01", Chain: []string{"HK 01", "JP 01"}, VMs: []string{}, Rules: []string{}},
		{Name: "my-warp", Kind: "warp", TZ: "Asia/Tokyo", IPMode: "off", Chain: []string{}, VMs: []string{}, Rules: []string{}},
	}
	if !reflect.DeepEqual(exits, wantExits) {
		t.Fatalf("exits = %+v\nwant   %+v", exits, wantExits)
	}

	host := f.saveWorkspace(t, "web", "dev1")
	wss, err := f.app.Workspaces()
	if err != nil {
		t.Fatal(err)
	}
	wantWS := []Workspace{{ID: "web", VM: "dev1", Mode: "sync", HostPath: host, GuestPath: "/workspace/web", LastTransfer: "2026-01-02T03:04:05Z"}}
	if !reflect.DeepEqual(wss, wantWS) {
		t.Fatalf("workspaces = %+v", wss)
	}

	settings, err := f.app.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if settings != (Settings{DefaultVM: "dev3", DaemonAtLogin: true, Power: "auto", HostGPU: "igpu"}) {
		t.Fatalf("settings = %+v", settings)
	}

	f.daemon.set("/v1/vms/dev1/apps", `{"apps":[],"installed":{"dev1":["codex"]}}`)
	installed, err := f.app.InstalledApps("dev1")
	if err != nil {
		t.Fatal(err)
	}
	if len(installed) != 1 || installed[0].ID != "codex" || installed[0].Window {
		t.Fatalf("installed = %+v", installed)
	}

	images, err := f.app.Images()
	if err != nil {
		t.Fatal(err)
	}
	if len(images) == 0 || images[0] != (Image{Spec: "ubuntu:26.04"}) {
		t.Fatalf("images = %+v", images)
	}

	defaults, err := f.app.CreateDefaults()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	if defaults != (CreateDefaults{User: "pvm", CPUs: cfg.Defaults.CPUs, MemMB: cfg.Defaults.MemMB, DiskGB: cfg.Defaults.DiskGB, Exit: "my-exit"}) {
		t.Fatalf("create defaults = %+v", defaults)
	}
}

// TestActionArgv pins the exact pvm command of every action.
func TestActionArgv(t *testing.T) {
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit"})
	host := f.saveWorkspace(t, "web", "dev1")
	loose := f.saveWorkspace(t, "loose", "")
	app := f.app
	f.daemon.set("/v1/routes", `{"legacy_rules":[{"type":"domain-suffix","pattern":"example.com","action":"proxy","exit":"my-exit"},
		{"type":"domain-suffix","pattern":"example.org","action":"proxy","exit":"noexit"}]}`)
	f.daemon.set("/v1/clusters", `[{"id":1,"gateway":"pvm-gw1","rule_groups":{"work-rules":[{"type":"domain-suffix","pattern":"example.com","action":"proxy","exit":"my-exit"},{"type":"domain-suffix","pattern":"example.org","action":"proxy","exit":"noexit"}]}}]`)
	prevVer := buildinfo.Version
	buildinfo.Version = "v1.5.11"
	t.Cleanup(func() { buildinfo.Version = prevVer })
	if err := os.MkdirAll(f.app.p.Run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.app.p.Run, "version-check.json"), []byte(`{"checked_at":"2026-12-17T00:00:00Z","latest":"v1.6.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	task := func(fn func() (Task, error)) func() error {
		return func() error {
			tk, err := fn()
			if err == nil && !tk.OK {
				err = errors.New(tk.Error)
			}
			return err
		}
	}
	for _, tc := range []struct {
		name string
		do   func() error
		want []string
		dir  string
	}{
		{"daemon start", task(app.StartDaemon), []string{"daemon start"}, ""},
		{"daemon stop", task(func() (Task, error) { return app.StopDaemon(true) }), []string{"daemon stop"}, ""},
		{"start", task(func() (Task, error) { return app.StartVM("dev1") }), []string{"start dev1 --no-wait"}, ""},
		{"stop", task(func() (Task, error) { return app.StopVM("dev1") }), []string{"stop dev1"}, ""},
		{"delete", task(func() (Task, error) { return app.DeleteVM("dev1", true) }), []string{"rm dev1 -y"}, ""},
		{"app command", task(func() (Task, error) { return app.RunApp("dev1", " gedit  notes.txt ", false) }), []string{"app dev1 -- gedit notes.txt"}, ""},
		{"app flag-like command", task(func() (Task, error) { return app.RunApp("dev1", "--no-attach", false) }), []string{"app dev1 -- --no-attach"}, ""},
		{"app url", task(func() (Task, error) { return app.RunApp("dev1", "https://example.com/a?b=c", false) }), []string{"app dev1 https://example.com/a?b=c"}, ""},
		{"app not a url", task(func() (Task, error) { return app.RunApp("dev1", "ftp://example.com", false) }), []string{"app dev1 -- ftp://example.com"}, ""},
		{"catalog window app", task(func() (Task, error) { return app.RunCatalogApp("dev1", "claude-desktop", false) }), []string{"app dev1 -- claude-desktop"}, ""},
		{"files", task(func() (Task, error) { return app.OpenFiles("dev1", false) }), []string{"app dev1 -- thunar"}, ""},
		{"app settings", task(func() (Task, error) {
			return app.ConfigureApps("dev1", AppConfig{Clipboard: "both", Drop: "on", Notifications: "on", Audio: "off", Passkeys: "host"})
		}), []string{"app config dev1 --clipboard both --drop on --notifications on --audio off --passkeys host"}, ""},
		{"app settings, one", task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Drop: "off"}) }), []string{"app config dev1 --drop off"}, ""},
		{"app settings, render cpus", task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{RenderCPUs: "0"}) }), []string{"app config dev1 --render-cpus 0"}, ""},
		{"app settings, audio silence", task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{AudioSilence: "send"}) }), []string{"app config dev1 --audio-silence send"}, ""},
		{"app settings, scale", task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Scale: "1.25"}) }), []string{"app config dev1 --scale 1.25"}, ""},
		{"app settings, keyring", task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Keyring: "host"}) }), []string{"app config dev1 --keyring host"}, ""},
		{"app settings, gpu", task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{GPU: "gl"}) }), []string{"app config dev1 --gpu gl"}, ""},
		{"app settings, touch", task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Touch: "mouse"}) }), []string{"app config dev1 --touch mouse"}, ""},
		{"install", task(func() (Task, error) { return app.InstallApps("dev1", []string{"codex", "claude-desktop"}) }), []string{"app install dev1 codex claude-desktop"}, ""},
		{"default vm", task(func() (Task, error) { return app.SetDefaultVM("dev1") }), []string{"default dev1"}, ""},
		{"clear default vm", task(app.ClearDefaultVM), []string{"default --clear"}, ""},
		{"resize a running vm", task(func() (Task, error) {
			return app.ResizeVM("dev1", Resources{CPUs: 4, MemMB: 2048, DiskGB: 40}, true)
		}), []string{"stop dev1", "resize dev1 40 --cpus 4", "start dev1 --no-wait"}, ""},
		{"vm qemu, running", task(func() (Task, error) { return app.SetVMQEMU("dev1", "11.1.3-pvm1", true) }),
			[]string{"stop dev1", "qemu use 11.1.3-pvm1 --vm dev1", "start dev1 --no-wait"}, ""},
		{"vm qemu, default", task(func() (Task, error) { return app.SetVMQEMU("dev1", "default", true) }),
			[]string{"stop dev1", "qemu use default --vm dev1", "start dev1 --no-wait"}, ""},
		{"host gpu", task(func() (Task, error) { return app.SetHostGPU("igpu") }), []string{"host-gpu igpu"}, ""},
		{"disable virgl", task(func() (Task, error) { return app.DisableVirgl("dev1") }), []string{"qemu use --vm dev1 --no-virgl"}, ""},
		{"vm exit", task(func() (Task, error) { return app.SetVMExit("dev1", "my-exit", true) }), []string{"route dev1 --via my-exit"}, ""},
		{"vm direct", task(func() (Task, error) { return app.SetVMExit("dev1", "direct", true) }), []string{"route dev1 --via direct"}, ""},
		{"vm noexit", task(func() (Task, error) { return app.SetVMExit("dev1", "noexit", true) }), []string{"route dev1 --via noexit"}, ""},
		{"vm follows default", task(func() (Task, error) { return app.SetVMExit("dev1", "default", true) }), []string{"route dev1 --via default"}, ""},
		{"default noexit", task(func() (Task, error) { return app.SetDefaultExit("noexit") }), []string{"route default --via noexit"}, ""},
		{"default exit", task(func() (Task, error) { return app.SetDefaultExit("my-exit") }), []string{"route default --via my-exit"}, ""},
		{"add warp", task(func() (Task, error) { return app.AddWarpExit("my-warp") }), []string{"exit add-warp my-warp"}, ""},
		{"test exit", task(func() (Task, error) { return app.TestExit("my-exit", false) }), []string{"exit test my-exit"}, ""},
		{"speed test", task(func() (Task, error) { return app.TestExit("my-exit", true) }), []string{"exit test my-exit --speed"}, ""},
		{"test exit with", task(func() (Task, error) {
			return app.TestExitWith("my-exit", ExitTestRequest{Speed: true, Transport: "both", Concurrency: 4})
		}), []string{"exit test my-exit --speed --transport both --concurrency 4"}, ""},
		{"set exit transport", task(func() (Task, error) { return app.SetExitTransport("my-exit", "tcp") }), []string{"exit set my-exit --transport tcp"}, ""},
		{"bake image", task(func() (Task, error) { return app.BakeImage("ubuntu:24.04", true) }), []string{"image build ubuntu:24.04 --fresh"}, ""},
		{"fetch image", task(func() (Task, error) { return app.FetchImage("ubuntu:24.04") }), []string{"image fetch ubuntu:24.04"}, ""},
		{"set default image", task(func() (Task, error) { return app.SetDefaultImage("ubuntu:24.04") }), []string{"image default ubuntu:24.04"}, ""},
		{"remove image", task(func() (Task, error) { return app.RemoveImage("ubuntu:24.04", 1, false, true) }), []string{"image rm ubuntu:24.04 v1 -y"}, ""},
		{"prune images", task(func() (Task, error) { return app.PruneImages(true) }), []string{"image prune -y"}, ""},
		{"uninstall app", task(func() (Task, error) { return app.UninstallApp("dev1", "firefox", false, true) }), []string{"app uninstall dev1 firefox -y"}, ""},
		{"upgrade cli", task(func() (Task, error) { return app.UpgradeCLI() }), []string{"upgrade -y"}, ""},
		{"download desktop upgrade", task(func() (Task, error) { return app.DownloadDesktopUpgrade() }), []string{"upgrade --desktop --to v1.6.0 -y"}, ""},
		{"remove exit", task(func() (Task, error) { return app.RemoveExit("my-exit", "noexit", true) }),
			[]string{"route group remove-rule work-rules 1", "route group remove-rule work-rules 0", "route group add work-rules proxy --domain-suffix example.com --via noexit", "route group add work-rules proxy --domain-suffix example.org --via noexit", "exit rm my-exit"}, ""},
		{"deploy exit", task(func() (Task, error) { return app.DeployExit("my-vps", "root@vps.example.com", "auto") }),
			[]string{"exit deploy my-vps --ssh root@vps.example.com --ssh-opt=-o --ssh-opt=BatchMode=yes"}, ""},
		{"workspace app", task(func() (Task, error) { return app.RunWorkspaceApp("web", "code .", false) }), []string{"app dev1 -- code ."}, host},
		{"workspace app, no vm", task(func() (Task, error) { return app.RunWorkspaceApp("loose", "code .", false) }), []string{"app -- code ."}, loose},
		{"workspace files", task(func() (Task, error) { return app.OpenWorkspaceFiles("web", false) }), []string{"app dev1 -- thunar /workspace/web"}, host},
		{"push", task(func() (Task, error) { return app.SyncWorkspace("web", "push") }), []string{"workspace push web"}, ""},
		{"pull", task(func() (Task, error) { return app.SyncWorkspace("web", "pull") }), []string{"workspace pull web"}, ""},
		{"clone", task(func() (Task, error) { return app.CloneWorkspace("web", host) }), []string{"workspace clone web " + host}, ""},
		{"create workspace", task(func() (Task, error) {
			return app.CreateWorkspace(CreateWorkspaceRequest{ID: "api", VM: "dev1", Mode: "mount", HostPath: host, ReadOnly: true})
		}), []string{"workspace create api dev1 --mode mount --path " + host + " --read-only"}, ""},
		{"create workspace, confirmed", task(func() (Task, error) {
			return app.CreateWorkspace(CreateWorkspaceRequest{ID: "api", VM: "dev1", Mode: "copy", HostPath: host, Confirmed: true})
		}), []string{"workspace create api dev1 --mode copy --path " + host + " -y"}, ""},
		{"remove workspace", task(func() (Task, error) { return app.RemoveWorkspace("web", true) }), []string{"workspace rm web -y"}, ""},
		{"daemon at login", task(func() (Task, error) { return app.SetDaemonAtLogin(true) }), []string{"daemon install"}, ""},
		{"no daemon at login", task(func() (Task, error) { return app.SetDaemonAtLogin(false) }), []string{"daemon uninstall"}, ""},
		{"create, default exit", task(func() (Task, error) {
			return app.CreateVM(CreateRequest{Name: "dev9", Image: "debian:13", User: "pvm", CPUs: 2, MemMB: 2048, DiskGB: 20})
		}), []string{
			"create --name dev9 --image debian:13 --user pvm --cpus 2 --mem 2048 --disk 20 --detach",
		}, ""},
		{"create, pinned", task(func() (Task, error) {
			return app.CreateVM(CreateRequest{Name: "dev9", Image: "debian:13", User: "pvm", CPUs: 2, MemMB: 2048, DiskGB: 20, QEMU: "official"})
		}), []string{
			"create --name dev9 --image debian:13 --user pvm --cpus 2 --mem 2048 --disk 20 --qemu official --detach",
		}, ""},
		{"snapshot", task(func() (Task, error) { return app.SaveSnapshot("dev1", true) }), []string{"snapshot create dev1"}, ""},
		{"snapshot rm", task(func() (Task, error) { return app.RemoveSnapshot("dev1", true) }), []string{"snapshot rm dev1"}, ""},
		{"map", task(func() (Task, error) { return app.MapPort("dev1", 8080, 80, false) }), []string{"map dev1 8080:80"}, ""},
		{"map udp", task(func() (Task, error) { return app.MapPort("dev1", 5353, 53, true) }), []string{"map dev1 5353:53 --udp"}, ""},
		{"unmap", task(func() (Task, error) { return app.UnmapPort(5353, true) }), []string{"map rm 5353 --udp"}, ""},
		{"mount", task(func() (Task, error) { return app.AddMount("dev1", host, "/mnt/web", true) }), []string{"mount dev1 --read-only " + host + ":/mnt/web"}, ""},
		{"unmount", task(func() (Task, error) { return app.RemoveMount("dev1", "/mnt/web") }), []string{"mount rm dev1 /mnt/web"}, ""},
		{"clear legacy rules", task(func() (Task, error) { return app.ClearLegacyRouteRules(true) }), []string{"route legacy clear -y"}, ""},
		{"explain", task(func() (Task, error) { return app.ExplainRoute("dev1", "example.com") }), []string{"route explain dev1 example.com"}, ""},
		{"exit set", task(func() (Task, error) {
			return app.SetExitOptions("my-exit", ExitOptions{TZ: "Asia/Tokyo", IPMode: "dynamic", IPScope: "country", Rebind: true})
		}), []string{"exit set my-exit --tz Asia/Tokyo --ip-mode dynamic --ip-scope country --rebind"}, ""},
		{"client config", task(func() (Task, error) { return app.ExportClientConfig("my-exit", filepath.Join(host, "phone.conf")) }),
			[]string{"exit client-config my-exit --output " + filepath.Join(host, "phone.conf")}, ""},
		{"import", task(func() (Task, error) { return app.ImportMihomoExit("my-sub", filepath.Join(host, "sub.yaml"), "JP 01") }),
			[]string{"exit import my-sub --file " + filepath.Join(host, "sub.yaml") + " --select JP 01"}, ""},
		{"update subscription", task(func() (Task, error) { return app.UpdateMihomoExit("my-sub") }), []string{"exit update my-sub"}, ""},
		{"chain", task(func() (Task, error) { return app.SetMihomoChain("my-sub", []string{"HK 01", "JP 01"}) }),
			[]string{"exit set my-sub --chain HK 01,JP 01"}, ""},
		{"update every", task(func() (Task, error) { return app.SetMihomoUpdateEvery("my-sub", "6h") }), []string{"exit set my-sub --update-every 6h"}, ""},
		{"doctor", task(app.Doctor), []string{"doctor"}, ""},
		{"check", task(func() (Task, error) { return app.CheckVM("dev1") }), []string{"check dev1"}, ""},
		{"audit", task(func() (Task, error) { return app.AuditVM("dev1") }), []string{"audit dev1 --privacy"}, ""},
		{"diag", task(func() (Task, error) { return app.ExportDiag(filepath.Join(host, "pvm-diag.zip"), true) }),
			[]string{"diag " + filepath.Join(host, "pvm-diag.zip") + " --offline"}, ""},
		{"upgrade check", task(app.CheckForUpgrade), []string{"upgrade --check"}, ""},
	} {
		f.runner.calls = nil
		if strings.HasPrefix(tc.name, "create, ") {
			f.daemon.set("/v1/vms", strings.ReplaceAll(userVMs, "dev1", "dev9"))
		}
		if err := tc.do(); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := f.runner.argvs(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: ran %q, want %q", tc.name, got, tc.want)
		}
		if dir := f.runner.calls[0].dir; dir != tc.dir {
			t.Errorf("%s: dir %q, want %q", tc.name, dir, tc.dir)
		}
	}

	// actions that open a window instead of running a task
	f.runner.calls = nil
	for _, err := range []error{
		app.OpenTerminal("dev1"),
		app.OpenWorkspaceTerminal("web"),
		app.OpenWorkspaceTerminal("loose"),
		app.OpenWorkspaceFolder("web"),
		app.SetAppAtLogin(true),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	// a VM's terminal starts in ~, whatever the app's working directory
	wantTerminals := []string{home + "|ssh dev1", host + "|ssh dev1", loose + "|ssh"}
	if !slices.Equal(f.terminals, wantTerminals) {
		t.Errorf("terminals = %q, want %q", f.terminals, wantTerminals)
	}
	if !slices.Equal(f.folders, []string{host}) {
		t.Errorf("folders = %q", f.folders)
	}
	if f.atLogin == nil || !*f.atLogin {
		t.Error("the login item was not set")
	}
	if dir, err := app.PickFolder(); err != nil || dir != "picked" {
		t.Errorf("PickFolder = %q, %v", dir, err)
	}
	if len(f.runner.calls) != 0 {
		t.Errorf("window actions ran pvm: %q", f.runner.argvs())
	}
}

// TestRefusals checks that a bad name, a value the CLI would misread or
// a missing confirmation stops an action before pvm runs.
func TestRefusals(t *testing.T) {
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit"})
	f.saveWorkspace(t, "web", "dev1")
	f.saveWorkspace(t, "odd", "config")
	app := f.app
	host := t.TempDir()
	f.daemon.set("/v1/routes", `{"legacy_rules":[]}`)
	create := CreateRequest{Name: "dev9", Image: "debian:13", User: "pvm", CPUs: 2, MemMB: 2048, DiskGB: 20}
	with := func(change func(*CreateRequest)) func() error {
		r := create
		change(&r)
		return func() error { _, err := app.CreateVM(r); return err }
	}
	task := func(fn func() (Task, error)) func() error {
		return func() error { _, err := fn(); return err }
	}
	for name, do := range map[string]func() error{
		"start flag":              task(func() (Task, error) { return app.StartVM("--no-wait") }),
		"start empty":             task(func() (Task, error) { return app.StartVM("") }),
		"stop path":               task(func() (Task, error) { return app.StopVM("../dev1") }),
		"delete flag":             task(func() (Task, error) { return app.DeleteVM("-y", true) }),
		"delete unconfirmed":      task(func() (Task, error) { return app.DeleteVM("dev1", false) }),
		"daemon stop unconfirmed": task(func() (Task, error) { return app.StopDaemon(false) }),
		"snapshot unconfirmed":    task(func() (Task, error) { return app.SaveSnapshot("dev1", false) }),
		"map port 0":              task(func() (Task, error) { return app.MapPort("dev1", 0, 80, false) }),
		"map vm ls":               task(func() (Task, error) { return app.MapPort("ls", 8080, 80, false) }),
		"unmap too high":          task(func() (Task, error) { return app.UnmapPort(70000, false) }),
		"mount relative":          task(func() (Task, error) { return app.AddMount("dev1", host, "mnt", false) }),
		"mount no host":           task(func() (Task, error) { return app.AddMount("dev1", "", "/mnt", false) }),
		"clear legacy unconfirmed": task(func() (Task, error) { return app.ClearLegacyRouteRules(false) }),
		"explain flag":          task(func() (Task, error) { return app.ExplainRoute("dev1", "-x") }),
		"exit set nothing":      task(func() (Task, error) { return app.SetExitOptions("my-exit", ExitOptions{}) }),
		"exit set unknown":      task(func() (Task, error) { return app.SetExitOptions("nope", ExitOptions{TZ: "UTC"}) }),
		"exit set flag":         task(func() (Task, error) { return app.SetExitOptions("my-exit", ExitOptions{TZ: "--x"}) }),
		"client relative":       task(func() (Task, error) { return app.ExportClientConfig("my-exit", "phone.conf") }),
		"import reserved":       task(func() (Task, error) { return app.ImportMihomoExit("direct", filepath.Join(host, "a.yaml"), "") }),
		"import node flag":      task(func() (Task, error) { return app.ImportMihomoExit("my-sub", filepath.Join(host, "a.yaml"), "-x") }),
		"subscription http":     task(func() (Task, error) { return app.ImportMihomoSubscription("my-sub", "http://sub.example.com/s", "") }),
		"subscription reserved": task(func() (Task, error) { return app.ImportMihomoSubscription("noexit", "https://sub.example.com/s", "") }),
		"subscription node": task(func() (Task, error) {
			return app.ImportMihomoSubscription("my-sub", "https://sub.example.com/s", "a,b")
		}),
		"read both": func() error {
			_, err := app.ReadMihomoNodes(MihomoSource{Name: "my-sub", File: filepath.Join(host, "a.yaml"), Link: "https://sub.example.com/s"})
			return err
		},
		"read none":               func() error { _, err := app.ReadMihomoNodes(MihomoSource{Name: "my-sub"}); return err },
		"chain empty":             task(func() (Task, error) { return app.SetMihomoChain("my-sub", nil) }),
		"chain comma":             task(func() (Task, error) { return app.SetMihomoChain("my-sub", []string{"HK 01,JP 01"}) }),
		"chain twice":             task(func() (Task, error) { return app.SetMihomoChain("my-sub", []string{"HK 01", "HK 01"}) }),
		"update every bad":        task(func() (Task, error) { return app.SetMihomoUpdateEvery("my-sub", "1h") }),
		"diag not zip":            task(func() (Task, error) { return app.ExportDiag(filepath.Join(host, "a.txt"), false) }),
		"save picker path":        func() error { _, err := app.PickSaveFile("../a.zip"); return err },
		"terminal":                func() error { return app.OpenTerminal("-T") },
		"app vm":                  task(func() (Task, error) { return app.RunApp("dev 1", "gedit", false) }),
		"app subcommand vm":       task(func() (Task, error) { return app.RunApp("stop", "gedit", false) }),
		"app empty":               task(func() (Task, error) { return app.RunApp("dev1", "  ", false) }),
		"app control":             task(func() (Task, error) { return app.RunApp("dev1", "gedit\x00", false) }),
		"app quote":               task(func() (Task, error) { return app.RunApp("dev1", `sh -c "a&b"`, false) }),
		"catalog id":              task(func() (Task, error) { return app.RunCatalogApp("dev1", "--all", false) }),
		"catalog unknown":         task(func() (Task, error) { return app.RunCatalogApp("dev1", "nope", false) }),
		"catalog terminal app":    task(func() (Task, error) { return app.RunCatalogApp("dev1", "codex", false) }),
		"files vm":                task(func() (Task, error) { return app.OpenFiles("ls", false) }),
		"config value":            task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Clipboard: "--drop"}) }),
		"config drop":             task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Drop: "true"}) }),
		"config nothing":          task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{}) }),
		"config render cpus":      task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{RenderCPUs: "-1"}) }),
		"config render cpus text": task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{RenderCPUs: "02"}) }),
		"config scale":            task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Scale: "1.75"}) }),
		"config keyring":          task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{Keyring: "plain"}) }),
		"config gpu":              task(func() (Task, error) { return app.ConfigureApps("dev1", AppConfig{GPU: "vulkan"}) }),
		"install none":            task(func() (Task, error) { return app.InstallApps("dev1", nil) }),
		"install flag":            task(func() (Task, error) { return app.InstallApps("dev1", []string{"--yes"}) }),
		"install unknown":         task(func() (Task, error) { return app.InstallApps("dev1", []string{"nope"}) }),
		"install twice":           task(func() (Task, error) { return app.InstallApps("dev1", []string{"codex", "codex"}) }),
		"install in app name":     task(func() (Task, error) { return app.InstallApps("codex", []string{"codex"}) }),
		"default vm":              task(func() (Task, error) { return app.SetDefaultVM("--clear") }),
		"resize flag vm":          task(func() (Task, error) { return app.ResizeVM("--cpus", Resources{CPUs: 4, MemMB: 2048, DiskGB: 20}, true) }),
		"resize unknown vm":       task(func() (Task, error) { return app.ResizeVM("dev7", Resources{CPUs: 4, MemMB: 2048, DiskGB: 20}, true) }),
		"resize cpus":             task(func() (Task, error) { return app.ResizeVM("dev1", Resources{CPUs: 65, MemMB: 2048, DiskGB: 20}, true) }),
		"resize mem":              task(func() (Task, error) { return app.ResizeVM("dev1", Resources{CPUs: 2, MemMB: 0, DiskGB: 20}, true) }),
		"resize shrink":           task(func() (Task, error) { return app.ResizeVM("dev1", Resources{CPUs: 2, MemMB: 2048, DiskGB: 10}, true) }),
		"resize nothing":          task(func() (Task, error) { return app.ResizeVM("dev1", Resources{CPUs: 2, MemMB: 2048, DiskGB: 20}, true) }),
		"resize, no restart":      task(func() (Task, error) { return app.ResizeVM("dev1", Resources{CPUs: 4, MemMB: 2048, DiskGB: 20}, false) }),
		"qemu flag build":         task(func() (Task, error) { return app.SetVMQEMU("dev1", "--virgl", true) }),
		"qemu bad build":          task(func() (Task, error) { return app.SetVMQEMU("dev1", "latest", true) }),
		"qemu unknown vm":         task(func() (Task, error) { return app.SetVMQEMU("dev7", "default", true) }),
		"qemu, no restart":        task(func() (Task, error) { return app.SetVMQEMU("dev1", "default", false) }),
		"host gpu invalid":        task(func() (Task, error) { return app.SetHostGPU("auto") }),
		"disable virgl invalid":   task(func() (Task, error) { return app.DisableVirgl("-x") }),
		"route subcommand vm":     task(func() (Task, error) { return app.SetVMExit("default", "my-exit", true) }),
		"route unconfirmed":       task(func() (Task, error) { return app.SetVMExit("dev1", "my-exit", false) }),
		"route unknown exit":      task(func() (Task, error) { return app.SetVMExit("dev1", "other", true) }),
		"route flag exit":         task(func() (Task, error) { return app.SetVMExit("dev1", "--via", true) }),
		"default exit":            task(func() (Task, error) { return app.SetDefaultExit("") }),
		"default follows itself":  task(func() (Task, error) { return app.SetDefaultExit("default") }),
		"route empty":             task(func() (Task, error) { return app.SetVMExit("dev1", "", true) }),
		"add exit name": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "--token", Server: "vps.example.com:18443", Token: "YOUR_TOKEN"})
		}),
		"add exit direct": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "direct", Server: "vps.example.com:18443", Token: "YOUR_TOKEN"})
		}),
		"add exit server": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-exit2", Server: "vps.example.com", Token: "YOUR_TOKEN"})
		}),
		"add exit flag": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-exit2", Server: "--token:1", Token: "YOUR_TOKEN"})
		}),
		"add exit no token": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-exit2", Server: "vps.example.com:18443"})
		}),
		"add exit two tokens": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-exit2", Server: "vps.example.com:18443", Token: "a b"})
		}),
		"add exit invite and token": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-exit2", Invite: "pvmx1:abc", Token: "YOUR_TOKEN"})
		}),
		"add exit not an invite": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-exit2", Invite: "--server"})
		}),
		"add exit invite two words": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-exit2", Invite: "pvmx1:abc def"})
		}),
		"add warp":          task(func() (Task, error) { return app.AddWarpExit("my warp") }),
		"test exit":         task(func() (Task, error) { return app.TestExit("--speed", false) }),
		"remove exit":       task(func() (Task, error) { return app.RemoveExit("my-exit", "noexit", false) }),
		"remove exit name":  task(func() (Task, error) { return app.RemoveExit("-x", "noexit", true) }),
		"deploy, ssh flag":  task(func() (Task, error) { return app.DeployExit("my-vps", "-oProxyCommand=x", "") }),
		"deploy, two words": task(func() (Task, error) { return app.DeployExit("my-vps", "root@vps.example.com x", "") }),
		"deploy, transport": task(func() (Task, error) { return app.DeployExit("my-vps", "root@vps.example.com", "quic") }),
		"add, transport": task(func() (Task, error) {
			return app.AddExit(AddExitRequest{Name: "my-vps", Server: "vps.example.com:18443", Token: "YOUR_TOKEN", Transport: "quic"})
		}),
		"workspace folder":    func() error { return app.OpenWorkspaceFolder("../web") },
		"workspace missing":   func() error { return app.OpenWorkspaceTerminal("none") },
		"workspace app vm":    task(func() (Task, error) { return app.RunWorkspaceApp("odd", "gedit", false) }),
		"workspace app empty": task(func() (Task, error) { return app.RunWorkspaceApp("web", "", false) }),
		"sync id":             task(func() (Task, error) { return app.SyncWorkspace("--prefer", "push") }),
		"sync direction":      task(func() (Task, error) { return app.SyncWorkspace("web", "rm") }),
		"clone id":            task(func() (Task, error) { return app.CloneWorkspace("--x", host) }),
		"clone dest":          task(func() (Task, error) { return app.CloneWorkspace("web", "relative") }),
		"new workspace id": task(func() (Task, error) {
			return app.CreateWorkspace(CreateWorkspaceRequest{ID: "Web", VM: "dev1", Mode: "mount", HostPath: host})
		}),
		"new workspace vm": task(func() (Task, error) {
			return app.CreateWorkspace(CreateWorkspaceRequest{ID: "api", VM: "--mode", Mode: "mount", HostPath: host})
		}),
		"new workspace mode": task(func() (Task, error) {
			return app.CreateWorkspace(CreateWorkspaceRequest{ID: "api", VM: "dev1", Mode: "--path", HostPath: host})
		}),
		"new workspace path": task(func() (Task, error) {
			return app.CreateWorkspace(CreateWorkspaceRequest{ID: "api", VM: "dev1", Mode: "mount", HostPath: "-y"})
		}),
		"new workspace ro": task(func() (Task, error) {
			return app.CreateWorkspace(CreateWorkspaceRequest{ID: "api", VM: "dev1", Mode: "sync", HostPath: host, ReadOnly: true})
		}),
		"remove workspace":    task(func() (Task, error) { return app.RemoveWorkspace("web", false) }),
		"remove workspace id": task(func() (Task, error) { return app.RemoveWorkspace("-y", true) }),
		"create name":         with(func(r *CreateRequest) { r.Name = "--no-start" }),
		"create route word":   with(func(r *CreateRequest) { r.Name, r.Exit = "explain", "my-exit" }),
		"create image":        with(func(r *CreateRequest) { r.Image = "--base" }),
		"create user":         with(func(r *CreateRequest) { r.User = "--user" }),
		"create cpus":         with(func(r *CreateRequest) { r.CPUs = 0 }),
		"create mem":          with(func(r *CreateRequest) { r.MemMB = 64 }),
		"create disk":         with(func(r *CreateRequest) { r.DiskGB = -1 }),
		"create exit":         with(func(r *CreateRequest) { r.Exit = "other" }),
		"create audio":        with(func(r *CreateRequest) { r.AppConfig.Audio = "loud" }),
		"create silence":      with(func(r *CreateRequest) { r.AppConfig.AudioSilence = "quiet" }),
		"create scale":        with(func(r *CreateRequest) { r.AppConfig.Scale = "1.0" }),
		"create keyring":      with(func(r *CreateRequest) { r.AppConfig.Keyring = "on" }),
		"create app":          with(func(r *CreateRequest) { r.Apps = []string{"nope"} }),
	} {
		if err := do(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if len(f.runner.calls) != 0 {
		t.Errorf("refused actions ran pvm: %q", f.runner.argvs())
	}
	if len(f.terminals)+len(f.folders) != 0 {
		t.Errorf("refused actions opened %q %q", f.terminals, f.folders)
	}
}

// A stopped VM is resized as it is, with no restart to allow; only a
// running one is stopped and started again around the change.
func TestResizeAStoppedVM(t *testing.T) {
	f := newFixture(t)
	f.daemon.set("/v1/vms", `[{"spec":{"name":"dev1","role":"user","cpus":2,"mem_mb":2048,"disk_gb":20}},
		{"spec":{"name":"pvm-gw1","role":"gateway","cpus":1,"mem_mb":1024,"disk_gb":10}}]`)
	tk, err := f.app.ResizeVM("dev1", Resources{CPUs: 2, MemMB: 4096, DiskGB: 20}, false)
	if err != nil || !tk.OK {
		t.Fatalf("resize: %+v, %v", tk, err)
	}
	if got, want := f.runner.argvs(), []string{"resize dev1 --mem 4096"}; !slices.Equal(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
	if len(tk.Steps) != 1 || tk.Steps[0].Command != "pvm resize dev1 --mem 4096" {
		t.Errorf("steps = %+v", tk.Steps)
	}
	if _, err := f.app.ResizeVM("pvm-gw1", Resources{CPUs: 2, MemMB: 1024, DiskGB: 10}, true); err == nil {
		t.Error("a gateway was resized")
	}
}

// A workspace on a stopped VM starts it first: the CLI needs it running.
func TestCreateWorkspaceStartsAStoppedVM(t *testing.T) {
	f := newFixture(t)
	f.daemon.set("/v1/vms", `[{"spec":{"name":"dev1","role":"user"}}]`)
	f.runner.during = func(c command, _ func(string)) {
		if c.argv[0] == "start" {
			f.daemon.set("/v1/vms", userVMs)
		}
	}
	host := t.TempDir()
	tk, err := f.app.CreateWorkspace(CreateWorkspaceRequest{ID: "api", VM: "dev1", Mode: "mount", HostPath: host, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.runner.argvs(), []string{"start dev1 --no-wait", "workspace create api dev1 --mode mount --path " + host}; !slices.Equal(got, want) {
		t.Errorf("ran %q, want %q (task %+v)", got, want, tk)
	}
}

func TestAppSettings(t *testing.T) {
	f := newFixture(t)
	for body, want := range map[string]AppConfig{
		`{"clipboard":"off","drop":false,"notifications":false,"audio":"out","audio_silence":"skip","render_cpus":2,"scale":1,"keyring":"off","passkeys":"off","gpu":"off","touch":"scroll"}`:    {Clipboard: "off", Drop: "off", Notifications: "off", Audio: "out", AudioSilence: "skip", RenderCPUs: "2", Scale: "1", Keyring: "off", Passkeys: "off", GPU: "off", Touch: "scroll"},
		`{"clipboard":"both","drop":true,"notifications":true,"audio":"off","audio_silence":"send","render_cpus":0,"scale":1.25,"keyring":"host","passkeys":"host","gpu":"gl","touch":"mouse"}`: {Clipboard: "both", Drop: "on", Notifications: "on", Audio: "off", AudioSilence: "send", RenderCPUs: "0", Scale: "1.25", Keyring: "host", Passkeys: "host", GPU: "gl", Touch: "mouse"},
	} {
		f.daemon.set("/v1/vms/dev1/apps/config", body)
		got, err := f.app.AppSettings("dev1")
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", body, got, err, want)
		}
		// what was read can be sent back as it is
		if _, err := got.args(); err != nil {
			t.Errorf("%+v is not what ConfigureApps takes: %v", got, err)
		}
	}
	if _, err := f.app.AppSettings("../dev1"); err == nil {
		t.Error("a path was read as a vm name")
	}
}

func TestRemoveExitNamesItsUsers(t *testing.T) {
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit"})
	f.daemon.set("/v1/clusters", `[{"id":1,"default_exit":"my-exit","vm_exits":{"dev1":"my-exit"},
		"rule_groups":{"work-rules":[{"type":"domain-suffix","pattern":"example.com","action":"direct"},
		{"type":"cidr","pattern":"203.0.113.0/24","action":"proxy","exit":"my-exit"}]}}]`)
	_, err := f.app.RemoveExit("my-exit", "", true)
	want := "exit my-exit is still used by: the default exit, vm dev1, rule group work-rules; choose where they go"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant  %s", err, want)
	}
	_, err = f.app.RemoveExit("my-exit", "noexit", false)
	want = "removing exit my-exit was not confirmed; it is still used by: the default exit, vm dev1, rule group work-rules"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant  %s", err, want)
	}
	// to direct the proxy rule becomes a direct rule; the rule before it stays
	tk, err := f.app.RemoveExit("my-exit", "direct", true)
	if err != nil || !tk.OK {
		t.Fatalf("remove: %v %+v", err, tk)
	}
	for _, to := range []string{"my-exit", "other", "work-rules"} {
		if _, err := f.app.RemoveExit("my-exit", to, true); err == nil {
			t.Fatalf("moved to %s", to)
		}
	}
	want2 := []string{"route default --via direct", "route dev1 --via direct", "route group remove-rule work-rules 1", "route group add work-rules direct --cidr 203.0.113.0/24", "exit rm my-exit"}
	if got := f.runner.argvs(); !reflect.DeepEqual(got, want2) {
		t.Fatalf("argv = %q\nwant   %q", got, want2)
	}
}

var fullCreate = CreateRequest{
	Name: "dev9", Image: "ubuntu:24.04", User: "dev", CPUs: 4, MemMB: 4096, DiskGB: 40,
	Exit: "my-exit", AppConfig: AppConfig{Clipboard: "both", Drop: "on", Audio: "out"},
	Apps: []string{"codex"},
}

// readyAfterStart makes dev9 appear running once pvm started it, and
// ready two polls later. No gateway runs before, as for the first VM.
func readyAfterStart(f *fixture) {
	gw := `{"spec":{"name":"pvm-gw1","role":"gateway"},"running":false}`
	f.daemon.set("/v1/vms", "["+gw+"]")
	polls := 0
	f.runner.during = func(c command, _ func(string)) {
		if c.argv[0] == "start" {
			f.daemon.onGet = func(path string) {
				if path != "/v1/vms" {
					return
				}
				polls++
				vm := `{"spec":{"name":"dev9","role":"user"},"running":true,"stage":{"stage":"provision"}}`
				if polls > 2 {
					vm = `{"spec":{"name":"dev9","role":"user"},"running":true,"ready":true,"stage":{"stage":"ready"}}`
				}
				f.daemon.set("/v1/vms", "["+gw+","+vm+"]")
			}
		}
	}
}

func TestCreateSetsTheExitBeforeTheFirstBoot(t *testing.T) {
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit"})
	f.runner.during = func(c command, line func(string)) {
		line(`{"type":"result","op":"create","target":"dev9","job_id":"job-dev9","status":"accepted"}`)
	}
	f.daemon.jobEvents["job-dev9"] = []progress.Event{
		{Type: progress.EventProgress, Op: "create", Target: "dev9", StepID: "disk", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateDone},
			{ID: "disk", Label: "Disk", State: progress.StateDone},
			{ID: "route", Label: "Exit route", State: progress.StateDone},
			{ID: "app_config", Label: "App settings", State: progress.StateDone},
			{ID: "gateway", Label: "Gateway and route", State: progress.StateDone},
			{ID: "boot", Label: "Boot and cloud-init", State: progress.StateRunning},
		}},
		{Type: progress.EventLog, Op: "create", Target: "dev9", StepID: "boot", Line: "dev9: starting (provision)"},
		{Type: progress.EventLog, Op: "create", Target: "dev9", StepID: "ready", Line: "dev9: ready"},
		{Type: progress.EventResult, Op: "create", Target: "dev9", Status: "completed", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateDone},
			{ID: "disk", Label: "Disk", State: progress.StateDone},
			{ID: "route", Label: "Exit route", State: progress.StateDone},
			{ID: "app_config", Label: "App settings", State: progress.StateDone},
			{ID: "gateway", Label: "Gateway and route", State: progress.StateDone},
			{ID: "boot", Label: "Boot and cloud-init", State: progress.StateDone},
			{ID: "agent", Label: "Guest agent", State: progress.StateDone},
			{ID: "ready", Label: "Ready", State: progress.StateDone},
			{ID: "apps", Label: "Install apps", State: progress.StateDone},
		}},
	}
	tk, err := f.app.CreateVM(fullCreate)
	if err != nil || !tk.OK {
		t.Fatalf("create: %+v, %v", tk, err)
	}
	want := []string{
		"create --name dev9 --image ubuntu:24.04 --user dev --cpus 4 --mem 4096 --disk 40 --exit my-exit --clipboard both --drop on --audio out --app codex --detach",
	}
	if got := f.runner.argvs(); !slices.Equal(got, want) {
		t.Fatalf("ran %q\nwant %q", got, want)
	}
	var lines []string
	for _, e := range f.events {
		if out, ok := e.(map[string]any)["data"].(TaskOutput); ok {
			lines = append(lines, fmt.Sprintf("%d %s", out.Step, out.Line))
		}
	}
	if wantLines := []string{"3 dev9: starting (provision)", "3 dev9: ready"}; !slices.Equal(lines, wantLines) {
		t.Fatalf("output %q, want %q", lines, wantLines)
	}
}

// The chosen exit is set on the VM also when it is the default one, so
// the VM stays on it when the default changes later.
func TestCreatePinsTheDefaultExit(t *testing.T) {
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit"})
	f.daemon.set("/v1/clusters", `[{"id":1,"default_exit":"my-exit"}]`)
	r := fullCreate
	r.AppConfig, r.Apps = AppConfig{}, nil
	tk, err := f.app.CreateVM(r)
	if err != nil || !tk.OK {
		t.Fatalf("create: %+v, %v", tk, err)
	}
	want := []string{
		"create --name dev9 --image ubuntu:24.04 --user dev --cpus 4 --mem 4096 --disk 40 --exit my-exit --detach",
	}
	if got := f.runner.argvs(); !slices.Equal(got, want) {
		t.Fatalf("ran %q\nwant %q", got, want)
	}
}

func TestCreateStopsAtTheFailedStep(t *testing.T) {
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit"})
	f.runner.during = func(c command, line func(string)) {
		line(`{"type":"result","op":"create","target":"dev9","job_id":"job-fail","status":"accepted"}`)
	}
	f.daemon.jobEvents["job-fail"] = []progress.Event{
		{
			Type:   progress.EventError,
			Op:     "create",
			Target: "dev9",
			StepID: "route",
			Status: "error",
			Steps: []progress.Step{
				{ID: "image", Label: "Image", State: progress.StateDone},
				{ID: "disk", Label: "Disk", State: progress.StateDone},
				{ID: "route", Label: "Exit route", State: progress.StateFailed},
				{ID: "app_config", Label: "App settings", State: progress.StatePending},
			},
			Error: &progress.ErrInfo{
				Code:       "route_failed",
				Message:    "pvm: it broke (exit status 1)",
				FailedStep: "route",
				VMCreated:  progress.BoolPtr(true),
			},
		},
	}
	tk, err := f.app.CreateVM(fullCreate)
	if err != nil {
		t.Fatal(err)
	}
	if tk.OK || !tk.Done || !tk.VMCreated || tk.FailedStep != "route" {
		t.Fatalf("task = %+v", tk)
	}
	if tk.Steps[0].State != stepDone || tk.Steps[1].State != stepFailed || tk.Steps[2].State != stepPending {
		t.Fatalf("step states = %+v", tk.Steps)
	}
	wantRemaining := []string{
		"pvm app config dev9 --clipboard both --drop on --audio out",
		"pvm start dev9",
		"pvm app install dev9 codex",
	}
	if !slices.Equal(tk.Remaining, wantRemaining) {
		t.Fatalf("remaining = %q, want %q", tk.Remaining, wantRemaining)
	}
	for _, argv := range f.runner.argvs() {
		if strings.HasPrefix(argv, "rm") {
			t.Fatalf("the app deleted the vm: %s", argv)
		}
	}
}

// A wait ends when the daemon stays away, and says so at once.
func TestFollowGivesUpWhenTheListCannotBeRead(t *testing.T) {
	f := newFixture(t)
	f.app.lostTimeout = 20 * time.Millisecond
	f.runner.during = func(command, func(string)) {
		f.daemon.mu.Lock()
		delete(f.daemon.routes, "/v1/vms")
		f.daemon.mu.Unlock()
	}
	start := time.Now()
	tk, err := f.app.StartVM("dev1")
	if err != nil {
		t.Fatal(err)
	}
	want := "stopped waiting for dev1, the vm list cannot be read: no route /v1/vms; once the daemon runs, `pvm start dev1` waits for it again"
	if tk.OK || tk.Error != want {
		t.Fatalf("task = %+v", tk)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("gave up after %s", time.Since(start))
	}
	var lines []string
	for _, e := range f.events {
		if out, ok := e.(map[string]any)["data"].(TaskOutput); ok {
			lines = append(lines, out.Line)
		}
	}
	if wantLines := []string{"cannot read the vm list, trying again: no route /v1/vms"}; !slices.Equal(lines, wantLines) {
		t.Fatalf("output %q, want %q", lines, wantLines)
	}
}

// A read that fails for a moment, as over a daemon restart, does not end
// the wait.
func TestFollowSurvivesADaemonRestart(t *testing.T) {
	f := newFixture(t)
	reads := 0
	f.runner.during = func(command, func(string)) {
		f.daemon.onGet = func(string) {
			reads++
			f.daemon.mu.Lock()
			defer f.daemon.mu.Unlock()
			if reads < 3 {
				delete(f.daemon.routes, "/v1/vms")
			} else {
				f.daemon.routes["/v1/vms"] = userVMs
			}
		}
	}
	if tk, err := f.app.StartVM("dev1"); err != nil || !tk.OK {
		t.Fatalf("task = %+v, %v", tk, err)
	}
}

func TestRunningTasks(t *testing.T) {
	f := newFixture(t)
	var during []string
	f.runner.during = func(command, func(string)) { during = RunningTasks(f.app) }
	if _, err := f.app.StopVM("dev1"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(during, []string{"Stop dev1"}) || len(RunningTasks(f.app)) != 0 {
		t.Fatalf("during %q, after %q", during, RunningTasks(f.app))
	}
}

// A stopped task ends its running step and skips the rest.
func TestStopTask(t *testing.T) {
	f := newFixture(t)
	if err := f.app.StopTask(99); err == nil {
		t.Fatal("a task that does not run was stopped")
	}
	f.runner.during = func(c command, _ func(string)) {
		if c.argv[0] == "stop" {
			a := f.app
			a.runningMu.Lock()
			var id int64
			for id = range a.running {
			}
			a.runningMu.Unlock()
			if err := a.StopTask(id); err != nil {
				t.Error(err)
			}
		}
	}
	tk, err := f.app.ResizeVM("dev1", Resources{CPUs: 4, MemMB: 2048, DiskGB: 40}, true)
	if err != nil {
		t.Fatal(err)
	}
	if tk.OK || !tk.Done || tk.Steps[0].State != stepDone || tk.Steps[1].State != stepPending ||
		!slices.Equal(tk.Remaining, []string{"pvm resize dev1 40 --cpus 4", "pvm start dev1"}) {
		t.Fatalf("task = %+v", tk)
	}
	if got := f.runner.argvs(); !slices.Equal(got, []string{"stop dev1"}) {
		t.Fatalf("ran %q", got)
	}
}

func TestRemoveTokenFiles(t *testing.T) {
	f := newFixture(t)
	left := filepath.Join(f.app.p.Run, "exit-token-123")
	other := filepath.Join(f.app.p.Run, "daemon.stopped")
	for _, file := range []string{left, other} {
		if err := os.WriteFile(file, []byte("YOUR_TOKEN\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveTokenFiles(f.app.p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("token file left: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
}

func TestStartFollowsTheStages(t *testing.T) {
	stopped := `[{"spec":{"name":"dev1","role":"user"}}]`
	running := func(rest string) string {
		return `[{"spec":{"name":"dev1","role":"user"},"running":true` + rest + `}]`
	}
	for _, tc := range []struct {
		name  string
		polls []string
		ok    bool
		err   string
	}{
		{"ready", []string{running(""), running(`,"stage":{"stage":"provision"}`), running(`,"stage":{"stage":"agent"}`),
			running(`,"ready":true,"stage":{"stage":"ready"}`)}, true, ""},
		{"failed", []string{running(`,"stage":{"stage":"ssh"}`), running(`,"stage":{"stage":"failed","detail":"cloud-init failed; see pvm logs dev1"}`)},
			false, "dev1 failed: cloud-init failed; see pvm logs dev1"},
		{"stopped", []string{stopped}, false, "dev1 stopped before it was ready; see `pvm logs dev1`"},
		{"gone", []string{`[]`}, false, "vm dev1 does not exist"},
		{"timeout", []string{running(`,"stage":{"stage":"provision"}`)}, false,
			"dev1 was not ready after 50ms; watch it with `pvm logs dev1 --follow`"},
	} {
		f := newFixture(t)
		f.app.followTimeout = 50 * time.Millisecond
		n := 0
		f.daemon.onGet = func(string) {
			f.daemon.set("/v1/vms", tc.polls[min(n, len(tc.polls)-1)])
			n++
		}
		tk, err := f.app.StartVM("dev1")
		if err != nil {
			t.Fatal(err)
		}
		if tk.OK != tc.ok || tk.Error != tc.err {
			t.Errorf("%s: ok %v error %q, want %v %q", tc.name, tk.OK, tk.Error, tc.ok, tc.err)
		}
		if tk.Steps[0].Command != "pvm start dev1" {
			t.Errorf("%s: step %q", tc.name, tk.Steps[0].Command)
		}
	}
}

// TestActionsStartTheVMFirst runs the actions that take start on a VM in
// each state: a stopped one is started and followed first, a starting one
// only waited for, and one that is up runs the action alone.
func TestActionsStartTheVMFirst(t *testing.T) {
	const (
		stopped  = `[{"spec":{"name":"dev1","role":"user"}}]`
		starting = `[{"spec":{"name":"dev1","role":"user"},"running":true,"stage":{"stage":"ssh"}}]`
	)
	for _, ac := range []struct {
		name string
		do   func(a *App, start bool) (Task, error)
		argv string
	}{
		{"app", func(a *App, start bool) (Task, error) { return a.RunApp("dev1", "gedit", start) }, "app dev1 -- gedit"},
		{"catalog app", func(a *App, start bool) (Task, error) { return a.RunCatalogApp("dev1", "claude-desktop", start) }, "app dev1 -- claude-desktop"},
		{"files", func(a *App, start bool) (Task, error) { return a.OpenFiles("dev1", start) }, "app dev1 -- thunar"},
		{"workspace app", func(a *App, start bool) (Task, error) { return a.RunWorkspaceApp("web", "gedit", start) }, "app dev1 -- gedit"},
		{"workspace files", func(a *App, start bool) (Task, error) { return a.OpenWorkspaceFiles("web", start) }, "app dev1 -- thunar /workspace/web"},
	} {
		for _, tc := range []struct {
			state string
			vms   string
			start bool
			ran   []string
			steps []string
		}{
			{"stopped", stopped, true, []string{"start dev1 --no-wait", ac.argv}, []string{"pvm start dev1", "pvm " + ac.argv}},
			{"starting", starting, true, []string{ac.argv}, []string{"pvm start dev1", "pvm " + ac.argv}},
			{"ready", userVMs, true, []string{ac.argv}, []string{"pvm " + ac.argv}},
			{"stopped, no start", stopped, false, []string{ac.argv}, []string{"pvm " + ac.argv}},
		} {
			f := newFixture(t)
			f.saveWorkspace(t, "web", "dev1")
			f.daemon.set("/v1/vms", tc.vms)
			// a started VM comes up; a starting one is ready after the
			// read that decided the steps
			f.runner.during = func(c command, _ func(string)) {
				if c.argv[0] == "start" {
					f.daemon.set("/v1/vms", userVMs)
				}
			}
			reads := 0
			f.daemon.onGet = func(path string) {
				if path != "/v1/vms" {
					return
				}
				if reads++; tc.vms == starting && reads > 1 {
					f.daemon.set("/v1/vms", userVMs)
				}
			}
			tk, err := ac.do(f.app, tc.start)
			if err != nil || !tk.OK {
				t.Errorf("%s, %s: %+v, %v", ac.name, tc.state, tk, err)
				continue
			}
			if got := f.runner.argvs(); !slices.Equal(got, tc.ran) {
				t.Errorf("%s, %s: ran %q, want %q", ac.name, tc.state, got, tc.ran)
			}
			var steps []string
			for _, s := range tk.Steps {
				steps = append(steps, s.Command)
			}
			if !slices.Equal(steps, tc.steps) {
				t.Errorf("%s, %s: steps %q, want %q", ac.name, tc.state, steps, tc.steps)
			}
		}
	}

	// a start that does not get the VM ready leaves the action to run by hand
	f := newFixture(t)
	f.daemon.set("/v1/vms", stopped)
	tk, err := f.app.OpenFiles("dev1", true)
	if err != nil || tk.OK || tk.Error != "dev1 stopped before it was ready; see `pvm logs dev1`" {
		t.Fatalf("failed start: %+v, %v", tk, err)
	}
	if got := f.runner.argvs(); !slices.Equal(got, []string{"start dev1 --no-wait"}) {
		t.Fatalf("failed start ran %q", got)
	}
	if !slices.Equal(tk.Remaining, []string{"pvm app dev1 -- thunar"}) {
		t.Fatalf("remaining %q", tk.Remaining)
	}

	// a VM that is not there is refused before anything runs
	f.runner.calls = nil
	if _, err := f.app.RunApp("dev9", "gedit", true); err == nil || err.Error() != "vm dev9 does not exist" {
		t.Fatalf("missing vm: %v", err)
	}
	if len(f.runner.calls) != 0 {
		t.Fatalf("missing vm ran %q", f.runner.argvs())
	}
}

// TestSecretsStayInTheBackend runs an action that uses a token against
// stores that hold keys, and looks for them in everything the page gets.
func TestSecretsStayInTheBackend(t *testing.T) {
	const token = "YOUR_TOKEN"
	secrets := []string{token, "PRIVATE_KEY", "WARP_TOKEN", "WARP_LICENSE", "WARP_DEVICE", "FINGERPRINT", "203.0.113.7"}
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit", Server: "vps.example.com:18443", Token: token, Fingerprint: "FINGERPRINT",
		WGPrivateKey: "PRIVATE_KEY", Endpoint: "vps.example.com:51820", TunnelIP: "203.0.113.7"})
	f.saveExit(t, &exit.Entry{Name: "my-warp", Provider: exit.ProviderWARP,
		WARP: &exit.WARPAccount{DeviceID: "WARP_DEVICE", Token: "WARP_TOKEN", License: "WARP_LICENSE"}, WGPrivateKey: "PRIVATE_KEY"})

	tokenFile := ""
	f.runner.during = func(c command, line func(string)) {
		if slices.Contains(c.argv, token) {
			t.Errorf("the token is on the command line: %q", c.argv)
		}
		tokenFile = c.argv[slices.Index(c.argv, "--token-file")+1]
		if filepath.Dir(tokenFile) != f.app.p.Run {
			t.Errorf("token file %s is not in the run directory", tokenFile)
		}
		fi, err := os.Stat(tokenFile)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("token file mode %v", fi.Mode())
		}
		if data, _ := os.ReadFile(tokenFile); strings.TrimSpace(string(data)) != token {
			t.Errorf("token file holds %q", data)
		}
		line("enrolling with token " + token)
	}
	var page []any
	for _, failing := range []bool{false, true} {
		f.runner.fail = func(command) bool { return failing }
		tk, err := f.app.AddExit(AddExitRequest{Name: "my-exit2", Server: "vps.example.com:18443", Token: token, Transport: "tcp"})
		if err != nil || tk.OK == failing {
			t.Fatalf("add exit: %+v, %v", tk, err)
		}
		ran := f.runner.argvs()
		if want := "exit add my-exit2 --server vps.example.com:18443 --token-file " + tokenFile + " --transport tcp"; ran[len(ran)-1] != want {
			t.Fatalf("ran %q, want %q", ran[len(ran)-1], want)
		}
		if _, err := os.Stat(tokenFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("token file left behind (failing=%v): %v", failing, err)
		}
		page = append(page, tk)
	}
	if left, _ := filepath.Glob(filepath.Join(f.app.p.Run, "exit-token-*")); len(left) != 0 {
		t.Fatalf("token files left: %q", left)
	}

	exits, err := f.app.Exits()
	if err != nil {
		t.Fatal(err)
	}
	_, removeErr := f.app.RemoveExit("my-exit", "noexit", false)
	state, err := f.app.State()
	if err != nil {
		t.Fatal(err)
	}
	page = append(page, exits, removeErr.Error(), state, f.events)
	data, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "enrolling with token ***") {
		t.Fatalf("the output line is missing: %s", data)
	}
	for _, s := range secrets {
		if strings.Contains(string(data), s) {
			t.Errorf("%q reached the page: %s", s, data)
		}
	}
}

// boundMethods is everything the page can call. A new exported method
// on App is reachable from JavaScript; add it here on purpose.
var boundMethods = []string{
	"AddAppSource", "AddExit", "AddMount", "AddShortcut", "AddWarpExit", "AppIcons", "AppPlugins", "AppSettings", "AppSources", "ApplyDesktopUpgrade", "AuditVM", "BakeImage", "CancelCreateVM", "Catalog", "CheckForUpgrade", "CheckQEMUAgain", "CheckVM",
	"CleanQEMU", "ClearDefaultVM", "ClearLegacyRouteRules", "CloneWorkspace", "ConfigureApps", "CreateDefaults", "CreateExitInvite", "CreateJobs", "CreateRouteGroup", "CreateTemplate", "CreateVM", "CreateWorkspace", "DefaultExit", "DeleteVM", "DeployExit", "DesktopUpgrade", "DisableVirgl", "Disk", "Doctor", "DownloadDesktopUpgrade", "EnableVirgl",
	"EndLaunchCard", "ExitGroups", "Exits", "ExplainRoute", "ExportClientConfig", "ExportDiag", "FetchImage", "ImageRecords", "Images", "ImportMihomoExit", "ImportMihomoSubscription", "InstallAppPlugin", "InstallAppPluginVia", "InstallApps", "InstallQEMU", "InstallQEMUBuild",
	"InstallQEMUFromFile", "InstallQEMUVia", "InstalledApps", "LaunchCard", "MapPort", "MihomoNodeHealth", "MihomoNodes", "Mounts", "OpenDataFolder", "OpenFiles", "OpenTerminal", "OpenWorkspaceFiles",
	"OpenWorkspaceFolder", "OpenWorkspaceTerminal", "PendingWorkspace", "PickFolder", "PickMihomoFile", "PickPluginPackage", "PickQEMUArchive", "PickSaveFile", "Ports", "PruneImages",
	"QEMUBuilds", "QEMULeftovers", "QEMUPinned", "ReadMihomoNodes", "RemoveAppPlugin", "RemoveAppSource", "RemoveExit", "RemoveExitGroup", "RemoveImage", "RemoveMount", "RemoveQEMU", "RemoveRouteGroup", "RemoveShortcut", "RemoveSnapshot", "RemoveWorkspace", "ResizeVM", "RestartVM", "ResumeCreateVM", "RouteGroups", "RouteRules",
	"RunApp", "RunCatalogApp", "RunWorkspaceApp", "SaveRouteGroup", "SaveSnapshot", "SetAppAtLogin", "SetDaemonAtLogin",
	"SetDefaultExit", "SetDefaultImage", "SetDefaultVM", "SetExitGroup", "SetExitOptions", "SetExitTransport", "SetExplorerMenu", "SetHostGPU", "SetMihomoChain", "SetMihomoUpdateEvery", "SetPower", "SetVMAutostart", "SetVMExit", "SetVMQEMU", "Settings", "Shortcuts", "Snapshot", "StartDaemon", "StartVM",
	"State", "StopDaemon", "StopTask", "StopVM", "SyncAppSources", "SyncAppSourcesVia", "SyncWorkspace", "TakeLaunches", "TestExit", "TestExitWith", "UninstallApp", "UnmapPort", "UpdateMihomoExit", "Upgrade", "UpgradeApps", "UpgradeCLI", "UseOfficialQEMU", "UseQEMU", "VMInstalledApps", "VMs",
	"WatchCreateVM", "Workspaces",
}

// qemuMethods set up native QEMU, which is how the WSL page moves the app
// to the native backend, so they work under every backend.
var qemuMethods = []string{"CheckQEMUAgain", "CleanQEMU", "InstallQEMU", "InstallQEMUBuild", "InstallQEMUFromFile", "InstallQEMUVia", "PickQEMUArchive", "QEMUBuilds",
	"QEMULeftovers", "QEMUPinned", "RemoveQEMU", "UseOfficialQEMU", "UseQEMU"}

func TestBoundMethods(t *testing.T) {
	typ := reflect.TypeFor[*App]()
	var got []string
	for i := range typ.NumMethod() {
		got = append(got, typ.Method(i).Name)
	}
	if !slices.Equal(got, boundMethods) {
		t.Fatalf("bound methods changed:\n got %q\nwant %q", got, boundMethods)
	}
	for i := range typ.Elem().NumField() {
		if f := typ.Elem().Field(i); f.IsExported() {
			t.Errorf("field %s is exported", f.Name)
		}
	}
}

// TestWSLRefusal calls every bound method with zero arguments under the
// WSL2 backend: only State and the QEMU setup answer.
func TestWSLRefusal(t *testing.T) {
	f := newFixture(t)
	f.app.backend = func() (string, error) { return "wsl", nil }
	st, err := f.app.State()
	if err != nil || st.Backend != "wsl" || st.DaemonHealthy {
		t.Fatalf("state = %+v, %v", st, err)
	}
	v := reflect.ValueOf(f.app)
	for i := range v.NumMethod() {
		name := v.Type().Method(i).Name
		if name == "State" || slices.Contains(qemuMethods, name) {
			continue
		}
		m := v.Method(i)
		args := make([]reflect.Value, m.Type().NumIn())
		for j := range args {
			args[j] = reflect.Zero(m.Type().In(j))
		}
		out := m.Call(args)
		if err, _ := out[len(out)-1].Interface().(error); !errors.Is(err, errWSL) {
			t.Errorf("%s: err = %v, want the WSL refusal", name, err)
		}
	}
	if len(f.runner.calls)+len(f.terminals)+len(f.folders) != 0 || f.atLogin != nil {
		t.Error("an action ran under the WSL backend")
	}
}

// TestPvmRunner runs a stand-in for pvm: arguments reach it unchanged,
// both streams come back as lines and the exit code is reported.
func TestPvmRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "pvm")
	// pwd -P resolves links as EvalSymlinks does below: the macOS temporary
	// folder is under /var, a link to /private/var.
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\"\npwd -P\necho oops >&2\nexit 3\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	r := pvmRunner{find: func() (string, error) { return script, nil }}
	var mu sync.Mutex
	var lines []string
	code, err := r.run(command{argv: []string{"app", "dev1", "--", "a b", "$(id)", "--x"}, dir: dir}, func(s string) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, s)
	})
	if err != nil || code != 3 {
		t.Fatalf("code %d, err %v", code, err)
	}
	slices.Sort(lines)
	want := []string{"$(id)", "--", "--x", "a b", "app", "dev1", "oops"}
	if cwd, err := filepath.EvalSymlinks(dir); err == nil {
		want = append(want, cwd)
	}
	slices.Sort(want)
	if !slices.Equal(lines, want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}

	r.find = func() (string, error) { return "", errors.New("pvm.exe is not next to PVM Desktop") }
	if _, err := r.run(command{argv: []string{"ls"}}, func(string) {}); err == nil {
		t.Fatal("a missing pvm ran")
	}
}

func TestLineWriter(t *testing.T) {
	var got []string
	w := &lineWriter{line: func(s string) { got = append(got, s) }}
	for _, chunk := range []string{"one\r\ntw", "o\rthree\n\nlast"} {
		w.Write([]byte(chunk))
	}
	w.flush()
	if want := []string{"one", "two", "three", "last"}; !slices.Equal(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

// TestQEMUSetupUnderWSL: the QEMU page runs pvm qemu with the native
// backend forced, and the backend is resolved again afterwards.
func TestQEMUSetupUnderWSL(t *testing.T) {
	f := newFixture(t)
	backends := 0
	f.app.backend = func() (string, error) { backends++; return "wsl", nil }
	f.app.detectOfficial = func() (*qemu.Official, error) { return nil, errors.New("not installed") }
	st, err := f.app.State()
	if err != nil || st.QEMU.Ready || st.QEMU.Official.Found || st.Marker != buildinfo.DesktopQEMUMarker {
		t.Fatalf("state = %+v, %v", st, err)
	}
	task, err := f.app.InstallQEMU()
	if err != nil || !task.OK {
		t.Fatalf("install: %+v, %v", task, err)
	}
	if len(f.runner.calls) != 1 {
		t.Fatalf("calls = %+v", f.runner.calls)
	}
	c := f.runner.calls[0]
	var wantEnv []string
	if runtime.GOOS == "windows" {
		wantEnv = []string{"PVM_BACKEND=native"}
	}
	if !slices.Equal(c.argv, []string{"qemu", "install", "--use", "-y"}) || !slices.Equal(c.env, wantEnv) {
		t.Errorf("call = %+v", c)
	}
	f.app.State()
	if backends != 2 {
		t.Errorf("backend resolved %d times, want again after the install", backends)
	}
	if _, err := f.app.UseQEMU("latest"); err == nil {
		t.Error("UseQEMU took a bad id")
	}
	if _, err := f.app.RemoveQEMU("11.1.3-pvm1", false); err == nil {
		t.Error("RemoveQEMU ran unconfirmed")
	}
	if _, err := f.app.InstallQEMUFromFile("relative.tar.gz"); err == nil {
		t.Error("InstallQEMUFromFile took a relative path")
	}
}

func TestQEMUBuildsAndPins(t *testing.T) {
	f := newFixture(t)
	pins, err := qemu.LoadPins()
	if err != nil {
		t.Fatal(err)
	}
	tag := pins.RecommendedTag()
	if tag == "" {
		t.Skip("this pvm pins no build for the host")
	}
	dir := filepath.Join(f.app.p.QEMUBuilds(), tag, "x86_64")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "qemu-system"), make([]byte, 3<<20), 0o755); err != nil {
		t.Fatal(err)
	}
	st := &qemu.State{Schema: 1, Default: tag, Builds: []qemu.Build{{BuildIdentity: qemu.BuildIdentity{ID: tag, Source: qemu.SourceProject}, Dir: dir}}}
	if err := st.Save(f.app.p); err != nil {
		t.Fatal(err)
	}
	builds, err := f.app.QEMUBuilds()
	if err != nil || len(builds) != 1 || builds[0].SizeMB != 3 || builds[0].InstalledAt == "" {
		t.Fatalf("builds = %+v, %v", builds, err)
	}
	pinned, err := f.app.QEMUPinned()
	if err != nil || len(pinned) == 0 {
		t.Fatalf("pinned = %+v, %v", pinned, err)
	}
	for _, p := range pinned {
		if p.ID == tag && (!p.Recommended || !p.Installed || p.SizeMB == 0) {
			t.Errorf("recommended build = %+v", p)
		}
	}

	if _, err := f.app.InstallQEMUBuild("latest"); err == nil {
		t.Error("InstallQEMUBuild took a bad tag")
	}
	if _, err := f.app.CleanQEMU(false); err == nil {
		t.Error("CleanQEMU ran unconfirmed")
	}
	if _, err := f.app.InstallQEMUBuild(tag); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.CleanQEMU(true); err != nil {
		t.Fatal(err)
	}
	ran := f.runner.argvs()
	if want := []string{"qemu install " + tag + " -y", "qemu gc -y"}; !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
}

// An invite is a one-time secret: like a token it goes to the CLI in a
// private file, never on the command line or to the page.
func TestInviteStaysInTheBackend(t *testing.T) {
	const invite = "pvmx1:YOUR_INVITE"
	f := newFixture(t)
	inviteFile := ""
	f.runner.during = func(c command, line func(string)) {
		if slices.Contains(c.argv, invite) {
			t.Errorf("the invite is on the command line: %q", c.argv)
		}
		inviteFile = c.argv[len(c.argv)-1]
		if filepath.Dir(inviteFile) != f.app.p.Run {
			t.Errorf("invite file %s is not in the run directory", inviteFile)
		}
		if data, _ := os.ReadFile(inviteFile); strings.TrimSpace(string(data)) != invite {
			t.Errorf("invite file holds %q", data)
		}
		line("redeeming " + invite)
	}
	tk, err := f.app.AddExit(AddExitRequest{Name: "my-exit2", Invite: invite})
	if err != nil || !tk.OK {
		t.Fatalf("add exit: %+v, %v", tk, err)
	}
	ran := f.runner.argvs()
	if want := "exit add my-exit2 --invite-file " + inviteFile; ran[len(ran)-1] != want {
		t.Fatalf("ran %q, want %q", ran[len(ran)-1], want)
	}
	if _, err := os.Stat(inviteFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invite file left behind: %v", err)
	}
	data, err := json.Marshal([]any{tk, f.events})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "YOUR_INVITE") || !strings.Contains(string(data), "redeeming ***") {
		t.Fatalf("the page got the invite or lost the line: %s", data)
	}
}

func TestVMDetailReads(t *testing.T) {
	f := newFixture(t)
	f.daemon.set("/v1/maps", `[{"vm":"dev1","host_port":8080,"guest_port":80,"proto":"tcp"},{"vm":"dev2","host_port":2222,"guest_port":22,"proto":"tcp"}]`)
	f.daemon.set("/v1/vms/dev1/mounts", `[{"tag":"m0","host":"/srv/web","guest":"/mnt/web","profile":"coherent","read_only":true}]`)
	f.daemon.set("/v1/vms/dev2/mounts", `null`)
	f.daemon.set("/v1/routes", `{"legacy_rules":[{"type":"cidr","pattern":"10.0.0.0/8","action":"direct"}],"vm_exits":{}}`)

	if ports, err := f.app.Ports("dev1"); err != nil || !reflect.DeepEqual(ports, []PortMap{{HostPort: 8080, GuestPort: 80, Proto: "tcp"}}) {
		t.Errorf("ports = %+v, %v", ports, err)
	}
	if mounts, err := f.app.Mounts("dev1"); err != nil || !reflect.DeepEqual(mounts, []Mount{{Host: "/srv/web", Guest: "/mnt/web", ReadOnly: true}}) {
		t.Errorf("mounts = %+v, %v", mounts, err)
	}
	if mounts, err := f.app.Mounts("dev2"); err != nil || mounts == nil || len(mounts) != 0 {
		t.Errorf("no mounts = %#v, %v", mounts, err)
	}
	if rules, err := f.app.RouteRules(); err != nil || !reflect.DeepEqual(rules, []RouteRule{{Type: "cidr", Pattern: "10.0.0.0/8", Action: "direct"}}) {
		t.Errorf("rules = %+v, %v", rules, err)
	}

	// base64 of "PNG" and of "<svg/>"; the third type is not an image
	f.daemon.set("/v1/vms/dev1/apps/icons?program=firefox&program=thunar&program=x", `{"firefox":{"type":"image/png","data":"iVBORw=="},"thunar":{"type":"image/svg+xml","data":"PHN2Zy8+"},"x":{"type":"text/html","data":"PHA+"}}`)
	if icons, err := f.app.AppIcons("dev1", []string{"firefox", "thunar", "x"}); err != nil || !reflect.DeepEqual(icons, map[string]string{
		"firefox": "data:image/png;base64,iVBORw==",
		"thunar":  "data:image/svg+xml;base64,PHN2Zy8+",
	}) {
		t.Errorf("icons = %+v, %v", icons, err)
	}
	for _, bad := range []string{"/usr/bin/firefox", "a b", "", "-x", "a;b"} {
		if _, err := f.app.AppIcons("dev1", []string{bad}); err == nil {
			t.Errorf("program %q was not refused", bad)
		}
	}

	if s, err := f.app.Snapshot("dev1"); err != nil || s.Exists {
		t.Errorf("no snapshot = %+v, %v", s, err)
	}
	dir := f.app.p.VMDir("dev1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	man := `{"name":"dev1","cpus":2,"mem_mb":4096,"qemu_build":{"id":"11.1.3-pvm1"},"created_at":"2026-12-01T08:00:00+08:00","consumed":true}`
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(man), 0o600); err != nil {
		t.Fatal(err)
	}
	want := Snapshot{Exists: true, CPUs: 2, MemMB: 4096, CreatedAt: "2026-12-01T00:00:00Z", Consumed: true, Build: "11.1.3-pvm1"}
	if s, err := f.app.Snapshot("dev1"); err != nil || s != want {
		t.Errorf("snapshot = %+v, %v", s, err)
	}
}

// A subscription link reaches the CLI in a private file, is cut from the
// output and the page sees only its host.
func TestMihomoSubscriptionLink(t *testing.T) {
	const link = "https://sub.example.com/api/v1/client/subscribe?token=YOUR_TOKEN"
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-sub", Provider: exit.ProviderMihomo, Mihomo: &exit.MihomoSpec{
		Selected: "JP 01", Chain: []string{"HK 01", "JP 01"}, Port: 17890,
		Subscription: &exit.MihomoSubscription{Host: "sub.example.com", Every: "24h", UpdatedAt: time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC), Kept: []string{"HK 01"}},
	}})
	f.runner.during = func(c command, line func(string)) {
		if slices.Contains(c.argv, link) {
			t.Errorf("the link is on the command line: %q", c.argv)
		}
		file := c.argv[slices.Index(c.argv, "--subscription-file")+1]
		if data, _ := os.ReadFile(file); strings.TrimSpace(string(data)) != link {
			t.Errorf("subscription file holds %q", data)
		}
		if slices.Contains(c.argv, "--list") {
			line("{")
			line(`  "status": "completed",`)
			line(`  "data": {"name": "my-new", "host": "sub.example.com", "nodes": ["HK 01", "JP 01"]}`)
			line("}")
			return
		}
		line("downloading " + link)
	}
	nodes, err := f.app.ReadMihomoNodes(MihomoSource{Name: "my-new", Link: link})
	if err != nil || !slices.Equal(nodes, []string{"HK 01", "JP 01"}) {
		t.Fatalf("ReadMihomoNodes = %q, %v", nodes, err)
	}
	tk, err := f.app.ImportMihomoSubscription("my-new", link, "JP 01")
	if err != nil || !tk.OK {
		t.Fatalf("import: %+v, %v", tk, err)
	}
	if left, _ := filepath.Glob(filepath.Join(f.app.p.Run, "*")); len(left) != 0 {
		t.Errorf("files left in the run directory: %q", left)
	}
	exits, err := f.app.Exits()
	if err != nil {
		t.Fatal(err)
	}
	sub := exits[0].Subscription
	if sub == nil || sub.Host != "sub.example.com" || sub.UpdatedAt != "2026-12-06T01:00:00Z" || !slices.Equal(sub.Kept, []string{"HK 01"}) ||
		!slices.Equal(exits[0].Chain, []string{"HK 01", "JP 01"}) {
		t.Fatalf("exit view = %+v %+v", exits[0], sub)
	}
	data, _ := json.Marshal([]any{tk, exits, f.events})
	if strings.Contains(string(data), "YOUR_TOKEN") {
		t.Fatalf("the link reached the page: %s", data)
	}
	if !strings.Contains(string(data), "--subscription -") {
		t.Errorf("the shown command is not the stdin form: %s", data)
	}

	// an error the CLI prints in JSON comes back as the error
	f.runner.during = func(c command, line func(string)) {
		line("{")
		line(`  "status": "error",`)
		line(`  "error": {"message": "download the subscription from sub.example.com: the server answered 403 Forbidden"}`)
		line("}")
	}
	if _, err := f.app.ReadMihomoNodes(MihomoSource{Name: "my-new", Link: link}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("ReadMihomoNodes error = %v", err)
	}
}

func TestCreateProgressEventsAndRetryClassification(t *testing.T) {
	f := newFixture(t)
	f.runner.during = func(c command, line func(string)) {
		if !c.json {
			t.Errorf("expected create step to set json=true, got %+v", c)
		}
		line(`{"type":"progress","op":"create","step_id":"bake.packages","eta_sec":42,"elapsed_ms":1200,"steps":[{"id":"bake","label":"Prepare golden image","state":"running","steps":[{"id":"bake.packages","label":"Install packages","state":"running","done":5,"total":10,"unit":"packages"}]}]}`)
		line(`{"type":"error","op":"create","elapsed_ms":2000,"steps":[{"id":"bake","label":"Prepare golden image","state":"failed","steps":[{"id":"bake.packages","label":"Install packages","state":"failed"}]}],"error":{"code":"internal","message":"apt failed","failed_step":"bake.packages","vm_created":false}}`)
	}
	f.runner.fail = func(c command) bool { return c.argv[0] == "create" }

	r := CreateRequest{Name: "dev9", Image: "ubuntu:24.04", User: "dev", CPUs: 2, MemMB: 2048, DiskGB: 20}
	tk, err := f.app.CreateVM(r)
	if err != nil {
		t.Fatal(err)
	}
	if tk.OK || tk.VMCreated || !tk.CanRetryCreate {
		t.Fatalf("expected retryable create failure with vm_created=false: %+v", tk)
	}
	if tk.FailedStep != "bake.packages" || tk.Error != "apt failed" {
		t.Fatalf("failed_step=%q error=%q", tk.FailedStep, tk.Error)
	}
	if len(tk.Steps[0].Substeps) != 1 || tk.Steps[0].Substeps[0].ID != "bake" {
		t.Fatalf("substeps = %+v", tk.Steps[0].Substeps)
	}
}

func TestRestartVMAndCreateTemplate(t *testing.T) {
	f := newFixture(t)
	f.saveExit(t, &exit.Entry{Name: "my-exit"})
	f.daemon.set("/v1/vms", `[{"spec":{"name":"dev1","image":"ubuntu:24.04","user":"dev","role":"user","cpus":4,"mem_mb":4096,"disk_gb":40},"running":false,"ready":false,"stage":{"stage":"failed","recovery":"restart"}}]`)
	f.daemon.set("/v1/clusters", `[{"id":1,"vm_exits":{"dev1":"my-exit"}}]`)
	f.daemon.set("/v1/vms/dev1/apps/config", `{"clipboard":"both","drop":true,"audio":"out"}`)
	f.daemon.set("/v1/vms/dev1/apps", `{"apps":[],"installed":{"dev1":["codex"]}}`)

	tpl, err := f.app.CreateTemplate("dev1")
	if err != nil {
		t.Fatal(err)
	}
	if tpl.Name != "dev1" || tpl.Image != "ubuntu:24.04" || tpl.User != "dev" || tpl.CPUs != 4 || tpl.MemMB != 4096 || tpl.DiskGB != 40 || tpl.Exit != "my-exit" {
		t.Fatalf("unexpected template: %+v", tpl)
	}
	if !slices.Equal(tpl.Apps, []string{"codex"}) || tpl.AppConfig.Clipboard != "both" {
		t.Fatalf("unexpected template apps/config: %+v", tpl)
	}

	f.daemon.set("/v1/vms", `[{"spec":{"name":"dev1","image":"ubuntu:24.04","role":"user","cpus":2,"mem_mb":2048,"disk_gb":20},"running":true,"ready":true,"stage":{"stage":"ready"}}]`)
	tk, err := f.app.RestartVM("dev1")
	if err != nil || !tk.OK {
		t.Fatalf("RestartVM: %+v, %v", tk, err)
	}
	if got := f.runner.argvs(); !slices.Equal(got, []string{"stop dev1", "start dev1 --no-wait"}) {
		t.Fatalf("RestartVM ran %q", got)
	}
}

func TestDownloadDesktopUpgradeRequiresNewerTag(t *testing.T) {
	f := newFixture(t)
	prevVer := buildinfo.Version
	buildinfo.Version = "v1.6.0"
	t.Cleanup(func() { buildinfo.Version = prevVer })

	if _, err := f.app.DownloadDesktopUpgrade(); err == nil {
		t.Fatal("expected error when no update cache exists")
	}
	if len(f.runner.calls) != 0 {
		t.Fatalf("expected no task run, got %v", f.runner.calls)
	}

	if err := os.MkdirAll(f.app.p.Run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.app.p.Run, "version-check.json"), []byte(`{"checked_at":"2026-12-17T00:00:00Z","latest":"v1.6.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DownloadDesktopUpgrade(); err == nil {
		t.Fatal("expected error when cached tag is not newer than desktop version")
	}
	if len(f.runner.calls) != 0 {
		t.Fatalf("expected no task run, got %v", f.runner.calls)
	}
}
