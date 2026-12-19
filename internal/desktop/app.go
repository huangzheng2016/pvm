// Package desktop is the backend of PVM Desktop. It reads state from the
// daemon API and the store packages, and changes state only by running
// the pvm CLI as a child process, so the app and the CLI share one
// implementation of every operation.
package desktop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/huangzheng2016/pvm/internal/agent"
	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/cli"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/shellenv"
)

const (
	readTimeout   = 10 * time.Second
	followTimeout = 20 * time.Minute // the CLI's own provisioning limit
	pollInterval  = 2 * time.Second
	// lostTimeout is how long a wait goes on while the daemon cannot be
	// read: long enough for a daemon restart.
	lostTimeout = 30 * time.Second
)

// daemonReader is the read side of daemon.Client.
type daemonReader interface {
	Healthy() bool
	Get(path string, out any) error
	// Exec runs argv in a running VM over its agent channel and returns
	// what it wrote to stdout; a non-zero exit is an error.
	Exec(vm string, argv []string) (string, error)
	// JobEvents streams progress.Event frames from GET /v1/jobs/{id}/events.
	JobEvents(ctx context.Context, id string, fn func(progress.Event)) error
	// Events streams state-change notifications from GET /v1/events.
	Events(ctx context.Context, fn func()) error
}

// clientReader bounds every read: daemon.Client alone waits 20 minutes.
type clientReader struct{ c *daemon.Client }

func (r clientReader) Healthy() bool { return r.c.Healthy() }

func (r clientReader) Get(path string, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	return r.c.GetContext(ctx, path, out)
}

func (r clientReader) JobEvents(ctx context.Context, id string, fn func(progress.Event)) error {
	resp, err := r.c.GetStreamContext(ctx, "/v1/jobs/"+url.PathEscape(id)+"/events")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var ev progress.Event
		if err := dec.Decode(&ev); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		fn(ev)
	}
}

func (r clientReader) Events(ctx context.Context, fn func()) error {
	return r.c.Events(ctx, fn)
}

func (r clientReader) Exec(vm string, argv []string) (string, error) {
	resp, err := r.c.PostStream("/v1/vms/"+url.PathEscape(vm)+"/exec", map[string]any{"cmd": argv, "timeout_s": int(readTimeout / time.Second)})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out []byte
	code := -1
	dec := json.NewDecoder(resp.Body)
	for {
		var f agent.Frame
		if err := dec.Decode(&f); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return "", err
		}
		switch {
		case f.Error != "":
			return "", errors.New(f.Error)
		case f.Done:
			code = f.ExitCode
		case f.Stream == agent.StreamStdout:
			data, err := base64.StdEncoding.DecodeString(f.DataB64)
			if err != nil {
				return "", err
			}
			out = append(out, data...)
		}
	}
	if code != 0 {
		return "", fmt.Errorf("%s exited with %d", argv[0], code)
	}
	return string(out), nil
}

// Options are the parts of the window toolkit the backend needs.
type Options struct {
	// Emit sends an event to the frontend.
	Emit func(event string, data any)
	// PickFolder shows a folder dialog and returns "" when cancelled.
	PickFolder func() (string, error)
	// PickFile shows a file dialog for files matching pattern and returns
	// "" when cancelled.
	PickFile func(title, pattern string) (string, error)
	// SaveFile shows a save dialog that suggests name and returns "" when
	// cancelled.
	SaveFile func(name string) (string, error)
	// Links makes the shortcuts of AddShortcut; nil where there are none.
	Links LinkSystem
	// Card turns the window into a shortcut's launch card; nil where
	// there is no such window.
	Card CardWindow
	// Quit closes the Desktop window (used after launching a Windows installer).
	Quit func()
}

// App is bound to the frontend as window.go.desktop.App. Every exported
// method is callable from the page, so helpers stay unexported.
type App struct {
	p       *paths.Paths
	daemon  daemonReader
	run     runner
	sys     system
	emit    func(event string, data any)
	pick    func() (string, error)
	backend func() (string, error)

	pickFile       func(title, pattern string) (string, error)
	saveFile       func(name string) (string, error)
	detectOfficial func() (*qemu.Official, error)
	locateCLI      func() (string, bool, error)
	xpraAvailable  func() bool
	officialMu     sync.Mutex
	officialCache  *QEMUOfficial

	followTimeout time.Duration
	pollInterval  time.Duration
	lostTimeout   time.Duration

	backendMu   sync.Mutex
	backendName string
	taskID      atomic.Int64

	runningMu sync.Mutex
	running   map[int64]string // the titles of the tasks that have not ended
	// stopping are the running tasks asked to stop after their step
	stopping map[int64]bool
	// stepCancels cancels the active subprocess of a cancellable single-step task.
	stepCancels map[int64]context.CancelFunc
	// createWatchers tracks daemon-owned create pipelines currently streamed
	// into the UI; kept separate from running so closing PVM Desktop detaches
	// without warning or stopping the daemon pipeline.
	createWatchers map[string]*createWatcher
	createTaskVM   map[int64]string
	watchCtx       context.Context

	links        LinkSystem
	card         CardWindow
	quit         func()
	shortcutMu   sync.Mutex // guards shortcuts.json
	launchMu     sync.Mutex
	launches     []Launch // what shortcuts asked for, not yet taken by the page
	workspaceMu  sync.Mutex
	pendingWS    string // host directory passed via --workspace, not yet taken by the page
	createAppsMu sync.Mutex
	createApps   map[string][]string // remembers requested catalog apps for CreateTemplate
}

func New(p *paths.Paths, o Options) *App {
	return &App{
		p:              p,
		daemon:         clientReader{daemon.NewClient(p)},
		run:            pvmRunner{home: p.Home, env: shellenv.Env, find: pvmPath},
		sys:            hostSystem(p),
		emit:           o.Emit,
		pick:           o.PickFolder,
		pickFile:       o.PickFile,
		saveFile:       o.SaveFile,
		links:          o.Links,
		card:           o.Card,
		quit:           o.Quit,
		detectOfficial: qemu.DetectOfficial,
		locateCLI:      func() (string, bool, error) { return defaultCLILocator().find() },
		xpraAvailable:  hostXpraAvailable,
		backend:        func() (string, error) { return cli.ResolveWindowsBackend(p) },
		followTimeout:  followTimeout,
		pollInterval:   pollInterval,
		lostTimeout:    lostTimeout,
		running:        map[int64]string{},
		stopping:       map[int64]bool{},
		stepCancels:    map[int64]context.CancelFunc{},
		createWatchers: map[string]*createWatcher{},
		createTaskVM:   map[int64]string{},
		createApps:     map[string][]string{},
	}
}

// RunningTasks returns the titles of the actions that have not ended,
// for the window to ask before it closes. It is a function because every
// exported method of App is callable from the page.
func RunningTasks(a *App) []string {
	a.runningMu.Lock()
	defer a.runningMu.Unlock()
	titles := make([]string, 0, len(a.running))
	for _, title := range a.running {
		titles = append(titles, title)
	}
	slices.Sort(titles)
	return titles
}

const tokenFilePattern = "exit-token-*"

// RemoveTokenFiles removes the token files of AddExit that an app which
// was killed or closed during `pvm exit add` left in the run directory.
// The CLI reads the file as it starts, so no running command needs one.
func RemoveTokenFiles(p *paths.Paths) error {
	left, err := filepath.Glob(filepath.Join(p.Run, tokenFilePattern))
	if err != nil {
		return err
	}
	var errs []error
	for _, file := range left {
		errs = append(errs, os.Remove(file))
	}
	return errors.Join(errs...)
}

// CleanupTokenFiles removes leftover token files at shutdown, unless a
// task is still running: its step may be writing or reading one right now,
// so those are left for RemoveTokenFiles at the next startup.
func CleanupTokenFiles(a *App) error {
	if len(RunningTasks(a)) > 0 {
		return nil
	}
	return RemoveTokenFiles(a.p)
}

// resolveBackend caches the answer: in auto mode it probes the daemon,
// QEMU and WSL, which is too slow for every poll.
func (a *App) resolveBackend() (string, error) {
	a.backendMu.Lock()
	defer a.backendMu.Unlock()
	if a.backendName == "" {
		name, err := a.backend()
		if err != nil {
			return "", err
		}
		a.backendName = name
	}
	return a.backendName, nil
}

var errWSL = errors.New("PVM Desktop works with the native Windows backend only; with the WSL2 backend use the pvm command line")

// native refuses every operation under the WSL2 backend, where the
// daemon and its state live inside WSL.
func (a *App) native() error {
	name, err := a.resolveBackend()
	if err != nil {
		return err
	}
	if name != "native" {
		return errWSL
	}
	return nil
}

// State is what the app shows before anything else and in About.
type State struct {
	Backend       string `json:"backend"` // native or wsl
	DaemonHealthy bool   `json:"daemon_healthy"`
	// DaemonStopped is true when the user stopped the daemon on purpose;
	// the app then offers to start it instead of starting it.
	DaemonStopped bool   `json:"daemon_stopped"`
	AppVersion    string `json:"app_version"`
	DaemonVersion string `json:"daemon_version"`
	Accel         string `json:"accel"`
	// TCGFallback counts running VMs that fell back to software emulation.
	TCGFallback int    `json:"tcg_fallback"`
	DataDir     string `json:"data_dir"`
	// HostCPUs is the host's logical processors: the most vcpus the
	// forms offer for one VM.
	HostCPUs int `json:"host_cpus"`
	// HostMemMB is the host's memory.
	HostMemMB int       `json:"host_mem_mb"`
	QEMU      QEMUState `json:"qemu"`
	// PerfVMOff: config.yaml sets perfvm: off, so no VM is a PerfVM.
	PerfVMOff bool `json:"perfvm_off"`
	// Marker tells pvm.exe that this PVM Desktop can set up QEMU builds.
	Marker          string `json:"marker"`
	Platform        string `json:"platform"`         // runtime.GOOS: darwin, linux or windows
	NativeTitlebar  string `json:"native_titlebar"`  // "" on windows (custom buttons), "inset" on darwin, "system" on linux
	PowerScheduling bool   `json:"power_scheduling"` // qemu.PowerSupported()
	AppMenuLabel    string `json:"app_menu_label"`   // "Start menu" / "Applications" / "Applications menu"
	CLIPath               string `json:"cli_path"`                // resolved pvm binary path, "" if not found
	BundledCLI            bool   `json:"bundled_cli"`             // true when pvm sits next to the desktop executable
	XpraAvailable         bool   `json:"xpra_available"`          // host Xpra client found (/Applications/Xpra.app on darwin, xpra on PATH for linux, bundled on windows)
	ExplorerMenuSupported bool   `json:"explorer_menu_supported"` // true on Windows where Explorer context menu is supported
}

// daemonStatus is the part of /v1/status the app reads.
type daemonStatus struct {
	Version         string   `json:"version"`
	Accel           string   `json:"accel"`
	TCGFallback     int      `json:"tcg_fallback"`
	QEMUProblems    []string `json:"qemu_problems"`
	BlockedClusters []struct {
		Cluster int    `json:"cluster"`
		Reason  string `json:"reason"`
	} `json:"blocked_clusters"`
}

// State works under every backend; it is how the page learns that the
// backend is WSL2.
func (a *App) State() (State, error) {
	backend, err := a.resolveBackend()
	if err != nil {
		return State{}, err
	}
	st := State{
		Backend:         backend,
		AppVersion:      buildinfo.Version,
		DataDir:         a.p.Home,
		HostCPUs:        runtime.NumCPU(),
		HostMemMB:       native.HostMemMB(),
		Marker:          buildinfo.DesktopQEMUMarker,
		Platform:        runtime.GOOS,
		NativeTitlebar:  nativeTitlebar(runtime.GOOS),
		PowerScheduling:       qemu.PowerSupported(),
		AppMenuLabel:          appMenuLabel(runtime.GOOS),
		ExplorerMenuSupported: runtime.GOOS == "windows",
	}
	if path, bundled, err := a.locateCLI(); err == nil {
		st.CLIPath, st.BundledCLI = path, bundled
	}
	st.XpraAvailable = a.xpraAvailable()
	if backend != "native" {
		st.QEMU = a.readQEMU(nil)
		return st, nil
	}
	if _, err := os.Stat(a.p.DaemonStopMark()); err == nil {
		st.DaemonStopped = true
	}
	// a config.yaml pvm cannot read fails the VM list, which says why
	if cfg, err := config.Load(a.p.ConfigFile()); err == nil {
		st.PerfVMOff = !cfg.PerfVMAllowed()
	}
	if !a.daemon.Healthy() {
		st.QEMU = a.readQEMU(nil)
		return st, nil
	}
	st.DaemonHealthy = true
	var status daemonStatus
	if err := a.daemon.Get("/v1/status", &status); err != nil {
		return State{}, fmt.Errorf("daemon status: %w", err)
	}
	st.DaemonVersion, st.Accel, st.TCGFallback = status.Version, status.Accel, status.TCGFallback
	st.QEMU = a.readQEMU(&status)
	return st, nil
}

// WatchDaemon subscribes to the daemon's /v1/events stream with automatic
// reconnect and forwards each state-change notification as a Wails "state"
// event so the UI can refresh without blind polling.
func WatchDaemon(ctx context.Context, a *App) {
	if a == nil || a.daemon == nil {
		return
	}
	a.runningMu.Lock()
	a.watchCtx = ctx
	a.runningMu.Unlock()
	for {
		if ctx.Err() != nil {
			return
		}
		if a.daemon.Healthy() {
			a.autoAttachCreateJobs(ctx)
			_ = a.daemon.Events(ctx, func() {
				a.autoAttachCreateJobs(ctx)
				if a.emit != nil {
					a.emit("state", nil)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// WorkspaceFlag is passed by Windows Explorer's "Create PVM workspace" menu.
const WorkspaceFlag = "--workspace"

// WorkspaceArg extracts and cleans --workspace <dir> (or --workspace=<dir>)
// from process arguments.
func WorkspaceArg(args []string) (string, bool) {
	raw := ""
	for i, a := range args {
		if a == WorkspaceFlag && i+1 < len(args) {
			raw = args[i+1]
			break
		}
		if v, ok := hasPrefix(a, WorkspaceFlag+"="); ok {
			raw = v
			break
		}
	}
	if raw == "" {
		return "", false
	}
	cleaned := filepath.Clean(raw)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	return cleaned, true
}

func hasPrefix(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):], true
	}
	return "", false
}

// QueueWorkspace stores a host directory passed via --workspace and notifies
// the frontend via the "workspace" event so the Workspaces modal pre-fills it.
func QueueWorkspace(a *App, dir string) {
	if a == nil || dir == "" {
		return
	}
	a.workspaceMu.Lock()
	a.pendingWS = dir
	a.workspaceMu.Unlock()
	if a.emit != nil {
		a.emit("workspace", dir)
	}
}

// PendingWorkspace returns and clears any host directory passed via --workspace
// on cold start or second-instance handoff.
func (a *App) PendingWorkspace() (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	a.workspaceMu.Lock()
	dir := a.pendingWS
	a.pendingWS = ""
	a.workspaceMu.Unlock()
	return dir, nil
}
