// Package daemon is the always-resident control plane: HTTP/JSON over a
// unix socket, owning all VM and cluster lifecycle. CLI commands are
// thin clients.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/huangzheng2016/pvm/internal/agent"
	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/gateway"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/keepawake"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

type Server struct {
	P   *paths.Paths
	Cfg *config.Config
	// TC and Accel fix the toolchain (tests). In the daemon they are nil,
	// and each use resolves the selected QEMU build through qsel.
	TC    *qemu.Toolchain
	Accel qemu.Accel
	// AtLogin: the login service started the daemon (daemon run
	// --at-login), so it starts the VMs set to autostart once the
	// clusters are back.
	AtLogin bool
	qsel    qemuSelect

	blockedMu sync.Mutex
	blocked   map[int]string // cluster id -> why it waits for a usable QEMU

	Clusters *cluster.Store
	relays   *relaySet

	started time.Time
	ready   atomic.Bool
	mu      sync.Mutex // guards vms cache and desktopForwards
	vms     map[string]*vm.Spec

	// desktopForwards are the per-VM pvm desktop listeners, for noVNC
	// and for Xpra
	desktopForwards     map[string]*streamForward
	desktopXpraForwards map[string]*streamForward
	apps                appHost
	passkeys            passkeyHost
	power               powerHost

	agentDialLocks sync.Map   // name -> chan struct{}
	agentMu        sync.Mutex // guards agents
	agents         map[string]*agent.Client
	agentSeq       map[string]uint64

	streamState streamState

	ctrlWatchMu sync.Mutex // guards ctrlWatch
	ctrlWatch   map[string]uint64

	// mapMu serializes every map mutation (host API, guest control,
	// clone, desktop, rollbacks, cleanup) so ownership checks, relay
	// changes and the store stay consistent against concurrent callers.
	// The gate is context-aware: a cancelled waiter gives up its slot
	// instead of blocking past its deadline.
	mapMu       mapGate
	mapForwards map[string]*streamForward // key: proto/hostPort for pvm.stream maps

	routeMu sync.Mutex // serializes route transactions
	// mihomoMu serializes changes to Mihomo exits: imports, updates,
	// chain changes and removal.
	mihomoMu sync.Mutex
	// mihomoDeploy stands in for the gateway when set (tests).
	mihomoDeploy func(name string, cfg []byte) error
	// mihomoTestMu runs one node test at a time: test cores share their
	// ports.
	mihomoTestMu sync.Mutex
	// mihomoNodeTest stands in for the gateway's node test when set
	// (tests).
	mihomoNodeTest func(ctx context.Context, cfg []byte, ports int, speed bool) ([]gateway.NodeTest, error)
	deskMu         sync.Mutex // serializes desktop start/stop per daemon

	progMu       sync.Mutex // guards prog, vmStatus, statusSaved
	prog         map[string][]StageEvent
	progSeq      map[string]uint64
	installTasks map[string]*agentInstallTask
	vmStatus     map[string]*VMStatus
	statusSaved  map[string]time.Time

	clusterMu     sync.Mutex // guards clusterStatus
	clusterStatus map[int]*ClusterStatus

	jobsMu       sync.Mutex // guards jobs, vmJob, jobOrder
	jobs         map[string]*Job
	vmJob        map[string]string
	jobOrder     []string
	stepHistOnce sync.Once
	stepHist     *progress.History

	createMu       sync.Mutex
	createInitOnce sync.Once
	createRecords  map[string]*CreateJobRecord
	createActive   map[string]*activeCreatePipeline
	daemonCtx      context.Context
	bakeImage      func(opts *image.BakeOptions) (*image.GoldenEntry, error)
	fetchBaseImage func(ctx context.Context, ref *image.Ref, dir string, onBytes func(done, total int64, cached bool)) (string, error)

	preserveDesiredOnShutdown atomic.Bool

	watchMu  sync.Mutex // guards watchSeq
	watchSeq map[string]uint64

	gwPushLocks  sync.Map // clusterID -> chan struct{} (cap 1), serializes gateway config pushes
	gwAgentLocks sync.Map // clusterID -> chan struct{} (cap 1), serializes gateway agent deployments

	// syncForwards replaces syncGatewayForwardsQMP in tests.
	syncForwards func(clusterID int) error

	eventsOnce sync.Once
	events     *eventHub
	// applyWait replaces waitGatewayApplied in tests without a gateway agent.
	applyWait func(ctx context.Context, gw *vm.Spec, sum string) error
	// Optional hooks for unit-testing parallel cold-boot ordering without QEMU.
	ensureLinkFn    func(ctx context.Context, cl *cluster.Cluster, vmName string) error
	finishClusterFn func(ctx context.Context, cl *cluster.Cluster) error
	setNICLinkFn    func(spec *vm.Spec, inst *qemu.Instance, up bool) error
	startInstFn     func(inst *qemu.Instance) error
	stopInstFn      func(inst *qemu.Instance) error
	prewarmWG       sync.WaitGroup

	wsMountOnce sync.Once
	wsMount     *mountSupervisor

	keepAwakeOnce sync.Once
	keepAwake     *keepawake.Manager
	dashboard     dashboardServer
}

type vmInfo struct {
	Spec              *vm.Spec     `json:"spec"`
	Running           bool         `json:"running"`
	PID               int          `json:"pid,omitempty"`
	Uptime            string       `json:"uptime,omitempty"`
	GatewaySSH        int          `json:"gw_ssh_port,omitempty"`
	GatewayUser       string       `json:"gw_user,omitempty"`
	GatewaySSHKeyName string       `json:"gw_ssh_key_name,omitempty"`
	Ready             bool         `json:"ready,omitempty"`
	Stage             *lastStage   `json:"stage,omitempty"`
	ProvisionState    string       `json:"provision_state,omitempty"`
	LastError         string       `json:"last_error,omitempty"`
	Recovery          string       `json:"recovery,omitempty"`
	VMCreated         bool         `json:"vm_created,omitempty"`
	JobID             string       `json:"job_id,omitempty"`
	Stages            []StageEvent `json:"stages,omitempty"`
	// RunningQEMU is the build a running VM's qemu was started with; it
	// keeps it until the VM restarts, whatever the default is now.
	RunningQEMU *qemu.BuildIdentity `json:"running_qemu,omitempty"`
	// Power is how a running VM is scheduled on the host, where pvm
	// schedules VMs by load (Windows).
	Power *powerView `json:"power,omitempty"`
}

type lastStage struct {
	Stage  string `json:"stage"`
	Detail string `json:"detail,omitempty"`
	// Since is when the VM entered this stage, so a list can show how
	// long a slow step such as cloud-init has been running.
	Since time.Time `json:"since,omitempty"`
}

func NewServer(p *paths.Paths, cfg *config.Config, tc *qemu.Toolchain, accel qemu.Accel, clusters *cluster.Store) *Server {
	return &Server{P: p, Cfg: cfg, TC: tc, Accel: accel,
		Clusters: clusters, relays: newRelaySet(), started: time.Now(), vms: map[string]*vm.Spec{}, agents: map[string]*agent.Client{}, prog: map[string][]StageEvent{}, watchSeq: map[string]uint64{}, ctrlWatch: map[string]uint64{}, mapMu: newMapGate()}
}

// agentClient returns the shared per-VM agent connection, dialing if
// needed. QEMU's chardev socket accepts exactly one host connection,
// so every exec multiplexes over this single client. Fresh connections
// are Ping-checked: a half-open or protocol-desynced channel is
// discarded instead of handed to callers. The control handler is bound
// to the VM owning the channel before the client is shared, so guest
// control requests are scoped by construction.
func (s *Server) agentClient(name string) (*agent.Client, error) {
	return s.agentClientContext(context.Background(), name)
}

func (s *Server) agentClientContext(ctx context.Context, name string) (*agent.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	v, _ := s.agentDialLocks.LoadOrStore(name, make(chan struct{}, 1))
	gate := v.(chan struct{})
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.agentMu.Lock()
	cached := s.agents[name]
	seq := s.agentSeq[name]
	s.agentMu.Unlock()
	if cached != nil && !cached.Closed() {
		return cached, nil
	}
	c, err := agent.DialSockContext(ctx, s.P.AgentSock(name))
	if err != nil {
		return nil, err
	}
	c.HandleControl(s.guestControlHandler(name))
	if _, err := c.PingContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	s.agentMu.Lock()
	if s.agentSeq[name] != seq || ctx.Err() != nil {
		s.agentMu.Unlock()
		c.Close()
		return nil, fmt.Errorf("%w: connection invalidated", agent.ErrUnreachable)
	}
	if s.agents == nil {
		s.agents = make(map[string]*agent.Client)
	}
	s.agents[name] = c
	s.agentMu.Unlock()
	return c, nil
}

func (s *Server) dropAgent(name string, c *agent.Client) {
	s.agentMu.Lock()
	if s.agents[name] == c {
		delete(s.agents, name)
	}
	s.agentMu.Unlock()
	c.Close()
}

func (s *Server) invalidateAgent(name string) {
	s.agentMu.Lock()
	if s.agentSeq == nil {
		s.agentSeq = make(map[string]uint64)
	}
	s.agentSeq[name]++
	c := s.agents[name]
	delete(s.agents, name)
	s.agentMu.Unlock()
	if c != nil {
		c.Close()
	}
	s.dropStream(name)
}

func (s *Server) instance(spec *vm.Spec) *qemu.Instance {
	var linkSock string
	if spec.Role != "gateway" && spec.ClusterID > 0 {
		linkSock = s.Clusters.LinkSock(spec.ClusterID, spec.Name)
	}
	tc, accel, err := s.qemuFor(spec)
	cfg := spec.QEMUConfig(s.P, accel, linkSock)
	if err == nil {
		cfg.CPU, err = s.cpuProfile(spec, tc, accel)
	}
	if s.P != nil && qemu.HostGPUSupported() {
		if appCfg, loadErr := config.Load(s.P.ConfigFile()); loadErr == nil {
			cfg.HostGPU = appCfg.EffectiveHostGPU()
		}
	}
	vmDir := s.P.VMDir(spec.Name)
	cfg.DiskPath = qemu.ActiveDisk(vmDir, cfg.DiskPath)
	// Inspecting and stopping a VM needs no QEMU; starting one returns err.
	return &qemu.Instance{
		Cfg:          cfg,
		StatePath:    filepath.Join(vmDir, "run.json"),
		Toolchain:    tc,
		ToolchainErr: err,
	}
}

// refreshSockets gives a VM that is about to start new ports for the
// sockets QEMU listens on whose stored ports can no longer be bound,
// which happens on Windows when a reboot reserves a range covering them.
// A gateway also listens on its VMs' links; those whose port changes are
// rebuilt by onGatewayStarted, and a running VM's NIC is repaired there.
func (s *Server) refreshSockets(spec *vm.Spec) error {
	// a running QEMU holds its own ports, which then fail to bind too
	if st, err := s.instance(spec).Running(); err != nil || st != nil {
		return nil
	}
	changed, err := s.P.RefreshVMSockets(spec.Name)
	if err != nil {
		return fmt.Errorf("refresh %s sockets: %w", spec.Name, err)
	}
	if changed {
		log.Printf("vm %s: stored socket ports are no longer usable; picked new ones", spec.Name)
	}
	if cl := s.clustersByGatewayName(spec.Name); cl != nil {
		for name := range cl.VMs {
			ok, err := s.Clusters.RefreshLinkSock(cl.ID, name)
			if err != nil {
				return fmt.Errorf("refresh %s link: %w", name, err)
			}
			if ok {
				log.Printf("vm %s: link port is no longer usable; picked a new one", name)
			}
		}
	}
	return nil
}

func (s *Server) clustersByGatewayName(name string) *cluster.Cluster {
	for _, cl := range s.Clusters.List() {
		if cl.Gateway == name {
			return cl
		}
	}
	return nil
}

func (s *Server) getSpec(name string) (*vm.Spec, error) {
	s.mu.Lock()
	cached := copySpec(s.vms[name])
	s.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	spec, err := vm.Load(s.P, name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("vm %q %w", name, errVMNotFound)
		}
		return nil, err
	}
	// Readers never publish a disk snapshot: a concurrent mutation may
	// have committed or deleted the VM while the file was being read.
	return spec, nil
}

func copySpec(spec *vm.Spec) *vm.Spec {
	if spec == nil {
		return nil
	}
	next := *spec
	next.Mounts = append([]vm.GuestMount(nil), spec.Mounts...)
	return &next
}

func (s *Server) cacheSpec(spec *vm.Spec) {
	s.mu.Lock()
	if s.vms == nil {
		s.vms = make(map[string]*vm.Spec)
	}
	s.vms[spec.Name] = copySpec(spec)
	s.mu.Unlock()
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ready": s.ready.Load()})
	})
	mux.HandleFunc("GET /v1/status", s.handleStatus)
	mux.HandleFunc("GET /v1/vms", s.handleList)
	mux.HandleFunc("POST /v1/vms", s.handleCreate)
	mux.HandleFunc("GET /v1/vms/{name}", s.handleGet)
	mux.HandleFunc("DELETE /v1/vms/{name}", s.handleDelete)
	mux.HandleFunc("POST /v1/vms/{name}/start", s.handleStart)
	mux.HandleFunc("POST /v1/vms/{name}/autostart", s.handleAutostartSet)
	mux.HandleFunc("POST /v1/autostart", s.handleAutostartRun)
	mux.HandleFunc("POST /v1/vms/{name}/stop", s.handleStop)
	mux.HandleFunc("POST /v1/vms/{name}/clone", s.handleClone)
	mux.HandleFunc("POST /v1/vms/{name}/resize", s.handleResize)
	mux.HandleFunc("POST /v1/vms/{name}/qemu", s.handleVMQEMU)
	mux.HandleFunc("POST /v1/vms/{name}/compact", s.handleCompact)
	mux.HandleFunc("POST /v1/vms/{name}/snapshot", s.handleSnapshotCreate)
	mux.HandleFunc("GET /v1/vms/{name}/snapshot", s.handleSnapshotGet)
	mux.HandleFunc("DELETE /v1/vms/{name}/snapshot", s.handleSnapshotDelete)
	mux.HandleFunc("POST /v1/vms/{name}/exec", s.handleExec)
	mux.HandleFunc("POST /v1/vms/{name}/exec/stdin", s.handleExecStdin)
	mux.HandleFunc("GET /v1/vms/{name}/mounts", s.handleMountList)
	mux.HandleFunc("POST /v1/vms/{name}/mounts", s.handleMountAdd)
	mux.HandleFunc("DELETE /v1/vms/{name}/mounts", s.handleMountRemove)
	mux.HandleFunc("GET /v1/clusters", s.handleClusters)
	mux.HandleFunc("POST /v1/clusters/{id}/push", s.handleClusterPush)
	mux.HandleFunc("POST /v1/dashboard", s.handleDashboardOpen)
	mux.HandleFunc("GET /v1/maps", s.handleMapList)
	mux.HandleFunc("POST /v1/maps", s.handleMapAdd)
	mux.HandleFunc("DELETE /v1/maps/{port}/{proto}", s.handleMapRemove)
	mux.HandleFunc("GET /v1/routes", s.handleRouteList)
	mux.HandleFunc("DELETE /v1/routes", s.handleLegacyRoutesClear)
	mux.HandleFunc("POST /v1/routes/default", s.handleDefaultRoute)
	mux.HandleFunc("POST /v1/routes/pause", s.handleRoutePause(false))
	mux.HandleFunc("POST /v1/routes/resume", s.handleRoutePause(true))
	mux.HandleFunc("POST /v1/route-groups", s.handleRouteGroupCreate)
	mux.HandleFunc("PUT /v1/route-groups/{name}", s.handleRouteGroupSet)
	mux.HandleFunc("DELETE /v1/route-groups/{name}", s.handleRouteGroupRemove)
	mux.HandleFunc("POST /v1/route-groups/{name}/rules", s.handleRouteGroupAddRule)
	mux.HandleFunc("POST /v1/route-groups/{name}/move", s.handleRouteGroupMoveRule)
	mux.HandleFunc("DELETE /v1/route-groups/{name}/rules/{index}", s.handleRouteGroupRemoveRule)
	mux.HandleFunc("GET /v1/exit-groups", s.handleExitGroupList)
	mux.HandleFunc("PUT /v1/exit-groups/{name}", s.handleExitGroupSet)
	mux.HandleFunc("DELETE /v1/exit-groups/{name}", s.handleExitGroupRemove)
	mux.HandleFunc("POST /v1/vms/{name}/route", s.handleVMRoute)
	mux.HandleFunc("POST /v1/vms/{name}/require-check", s.handleRequireCheck)
	mux.HandleFunc("POST /v1/vms/{name}/desktop", s.handleDesktop)
	mux.HandleFunc("DELETE /v1/vms/{name}/desktop", s.handleDesktopStop)
	mux.HandleFunc("POST /v1/vms/{name}/desktop/xpra", s.handleDesktopXpra)
	mux.HandleFunc("POST /v1/vms/{name}/apps", s.handleAppStart)
	mux.HandleFunc("GET /v1/vms/{name}/apps", s.handleAppList)
	mux.HandleFunc("GET /v1/vms/{name}/apps/icons", s.handleAppIcons)
	mux.HandleFunc("GET /v1/apps", s.handleAppList)
	mux.HandleFunc("DELETE /v1/vms/{name}/apps", s.handleAppStop)
	mux.HandleFunc("DELETE /v1/vms/{name}/apps/{id}", s.handleAppStop)
	mux.HandleFunc("POST /v1/vms/{name}/apps/attach", s.handleAppAttach)
	mux.HandleFunc("GET /v1/vms/{name}/apps/config", s.handleAppConfigGet)
	mux.HandleFunc("PUT /v1/vms/{name}/apps/config", s.handleAppConfig)
	mux.HandleFunc("POST /v1/vms/{name}/apps/prepare", s.handleAppPrepare)
	mux.HandleFunc("GET /v1/apps/catalog", s.handleAppCatalog)
	mux.HandleFunc("GET /v1/apps/sources", s.handleAppSourceList)
	mux.HandleFunc("POST /v1/apps/sources", s.handleAppSourceAdd)
	mux.HandleFunc("DELETE /v1/apps/sources/{name}", s.handleAppSourceRemove)
	mux.HandleFunc("POST /v1/apps/sources/sync", s.handleAppSourceSync)
	mux.HandleFunc("GET /v1/apps/plugins", s.handleAppPluginList)
	mux.HandleFunc("POST /v1/apps/plugins/install", s.handleAppPluginInstall)
	mux.HandleFunc("DELETE /v1/apps/plugins/{id}", s.handleAppPluginRemove)
	mux.HandleFunc("GET /v1/vms/{name}/apps/installed", s.handleVMInstalledApps)
	mux.HandleFunc("POST /v1/vms/{name}/apps/install", s.handleAppInstall)
	mux.HandleFunc("POST /v1/vms/{name}/apps/upgrade", s.handleAppUpgrade)
	mux.HandleFunc("POST /v1/vms/{name}/apps/uninstall", s.handleAppUninstall)
	mux.HandleFunc("GET /v1/vms/{name}/console", s.handleConsole)
	mux.HandleFunc("GET /v1/vms/{name}/stream", s.handleStream)
	mux.HandleFunc("GET /v1/vms/{name}/audit", s.handleVMAudit)
	mux.HandleFunc("GET /v1/vms/{name}/check", s.handleVMCheck)
	mux.HandleFunc("POST /v1/vms/{name}/check", s.handleVMCheck)
	mux.HandleFunc("POST /v1/exits/{name}/probe", s.handleExitProbe)
	mux.HandleFunc("POST /v1/exits/import", s.handleExitImport)
	mux.HandleFunc("GET /v1/exits/{name}/nodes", s.handleMihomoNodes)
	mux.HandleFunc("DELETE /v1/exits/{name}/mihomo", s.handleMihomoRemove)
	mux.HandleFunc("POST /v1/exits/{name}/mihomo", s.handleMihomoSet)
	mux.HandleFunc("POST /v1/exits/{name}/update", s.handleMihomoUpdate)
	mux.HandleFunc("POST /v1/exits/{name}/nodes/test", s.handleMihomoTest)
	mux.HandleFunc("GET /v1/diag/gateway/{id}", s.handleGatewayDiag)
	mux.HandleFunc("GET /v1/jobs", s.handleJobList)
	mux.HandleFunc("GET /v1/jobs/{id}", s.handleJobGet)
	mux.HandleFunc("GET /v1/jobs/{id}/events", s.handleJobEvents)
	mux.HandleFunc("GET /v1/create-jobs", s.handleCreateJobList)
	mux.HandleFunc("POST /v1/create-jobs", s.handleCreateJobStart)
	mux.HandleFunc("GET /v1/create-jobs/{name}", s.handleCreateJobGet)
	mux.HandleFunc("POST /v1/create-jobs/{name}/resume", s.handleCreateJobResume)
	mux.HandleFunc("POST /v1/create-jobs/{name}/cancel", s.handleCreateJobCancel)
	mux.HandleFunc("GET /v1/dns", s.handleDNSList)
	mux.HandleFunc("GET /v1/workspaces/{id}/mount", s.handleWorkspaceMountGet)
	mux.HandleFunc("POST /v1/workspaces/{id}/mount", s.handleWorkspaceMountStart)
	mux.HandleFunc("DELETE /v1/workspaces/{id}/mount", s.handleWorkspaceMountStop)
	mux.HandleFunc("GET /v1/events", s.handleEvents)
	mux.HandleFunc("POST /v1/shutdown", s.handleShutdown)
	return s.stateNotifyMiddleware(mux)
}

func (s *Server) jsonOK(v any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, v) }
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	specs, err := vm.ListAll(s.P)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	tc, accel, qerr := s.qemu()
	running, tcgFallback := 0, 0
	changed := []map[string]any{}
	// The builds VMs are pinned to; the default's VMs are listed under "".
	pinned := map[string][]string{}
	for _, sp := range specs {
		if sp.QEMUBuild != "" {
			pinned[sp.QEMUBuild] = append(pinned[sp.QEMUBuild], sp.Name)
		}
		vtc, vaccel, _ := s.qemuFor(sp)
		if st, err := s.instance(sp).Running(); err != nil {
			writeErr(w, 500, fmt.Errorf("inspect VM %s: %w", sp.Name, err))
			return
		} else if st != nil {
			running++
			if vaccel != "" && st.Accel != "" && st.Accel != vaccel {
				tcgFallback++
			}
			if vtc != nil && st.QEMUBuild != nil && !st.QEMUBuild.Same(vtc.Build) {
				changed = append(changed, map[string]any{"vm": sp.Name, "build": st.QEMUBuild.String()})
			}
		}
	}
	builds := []map[string]any{}
	for _, id := range slices.Sorted(maps.Keys(pinned)) {
		entry := map[string]any{"id": id, "vms": pinned[id]}
		if btc, baccel, err := s.qemuBuild(id); err != nil {
			entry["problem"] = err.Error()
		} else {
			entry["label"], entry["accel"] = buildString(btc), baccel
		}
		builds = append(builds, entry)
	}
	// The QEMU fields are named differently from v1.3.x's "qemu" and
	// "bundled", so a CLI and daemon of different versions fail visibly.
	status := map[string]any{
		"blocked_clusters": s.blockedClusters(),
		"qemu_changed":     changed,
		"qemu_builds":      builds,
		"qemu_problems":    []string{},
		"accel_forced":     os.Getenv("PVM_QEMU_ACCEL") != "",
	}
	if qerr != nil {
		status["qemu_problems"] = []string{qerr.Error()}
	} else if b := tc.Build; b != nil {
		status["qemu_build"] = map[string]any{"default": b.ID, "source": b.Source, "channel": b.Channel, "version": b.Version, "label": b.Label(), "path": tc.System, "accel": accel}
	}
	for k, v := range map[string]any{
		"version":      buildinfo.Version,
		"ready":        s.ready.Load(),
		"pid":          os.Getpid(),
		"uptime":       time.Since(s.started).Round(time.Second).String(),
		"vms":          len(specs),
		"running":      running,
		"accel":        accel,
		"tcg_fallback": tcgFallback,
		"clusters":     s.clusterStatuses(),
	} {
		status[k] = v
	}
	writeJSON(w, 200, status)
}

func (s *Server) setBlocked(id int, why string) {
	s.blockedMu.Lock()
	defer s.blockedMu.Unlock()
	if why == "" {
		delete(s.blocked, id)
		return
	}
	if s.blocked == nil {
		s.blocked = map[int]string{}
	}
	s.blocked[id] = why
}

func (s *Server) hasBlockedClusters() bool {
	s.blockedMu.Lock()
	defer s.blockedMu.Unlock()
	return len(s.blocked) > 0
}

// blockedClusters lists the clusters waiting for a usable QEMU.
func (s *Server) blockedClusters() []map[string]any {
	s.blockedMu.Lock()
	defer s.blockedMu.Unlock()
	out := []map[string]any{}
	for id, why := range s.blocked {
		out = append(out, map[string]any{"cluster": id, "reason": why})
	}
	return out
}

func (s *Server) buildVMInfo(sp *vm.Spec) (vmInfo, error) {
	info := vmInfo{Spec: sp}
	if sp.Role != "gateway" && sp.ClusterID > 0 && s.Clusters != nil {
		if cl := s.Clusters.Get(sp.ClusterID); cl != nil {
			if gw, err := s.getSpec(cl.Gateway); err == nil {
				info.GatewaySSH = gw.SSHPort
				info.GatewayUser = gw.User
				info.GatewaySSHKeyName = gw.SSHKeyName
			}
		}
	}
	if st, err := s.instance(sp).Running(); err != nil {
		return info, fmt.Errorf("inspect VM %s: %w", sp.Name, err)
	} else if st != nil {
		info.Running = true
		info.PID = st.PID
		info.Uptime = time.Since(st.Started).Round(time.Second).String()
		info.Power = s.powerInfo(sp.Name)
		info.RunningQEMU = st.QEMUBuild
	}
	events := s.stages(sp.Name)
	info.Ready = info.Running && !sp.IdentityReset && stagesReady(events)
	if n := len(events); n > 0 {
		since := events[n-1].At
		for i := n - 2; i >= 0 && events[i].Stage == events[n-1].Stage; i-- {
			since = events[i].At
		}
		info.Stage = &lastStage{Stage: events[n-1].Stage, Detail: events[n-1].Detail, Since: since}
	}
	if sp.Role != "gateway" {
		st := s.getVMStatus(sp.Name)
		if info.Running && !info.Ready && st.CurrentJob != "" {
			if job, ok := s.getJob(st.CurrentJob); ok && job.Status == JobRunning {
				info.JobID = job.ID
			}
		}
		if !info.Ready && st.ProvisionState == ProvisionFailed {
			if !info.Running && st.Recovery != "recreate" {
				info.Recovery = "start"
			} else if st.Recovery != "" {
				info.Recovery = st.Recovery
			} else {
				info.Recovery = "restart"
			}
		}
	}
	return info, nil
}

func (s *Server) collectInfos() ([]vmInfo, error) {
	specs, listErr := vm.ListAll(s.P)
	infos := make([]vmInfo, 0, len(specs))
	for _, sp := range specs {
		info, err := s.buildVMInfo(sp)
		if err != nil {
			listErr = errors.Join(listErr, err)
		}
		infos = append(infos, info)
	}
	return infos, listErr
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	infos, err := s.collectInfos()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, infos)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	spec, err := s.getSpec(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	info, err := s.buildVMInfo(spec)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	info.Stages = s.stages(spec.Name)
	st := s.getVMStatus(spec.Name)
	info.ProvisionState = st.ProvisionState
	info.LastError = st.LastError
	if job, ok := s.getJob(st.CurrentJob); ok && job.Status == JobRunning {
		info.JobID = job.ID
	}
	writeJSON(w, 200, info)
}

func (s *Server) handleClusters(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Clusters.List())
}

type createRequest struct {
	Name        string `json:"name"`
	Image       string `json:"image"`
	User        string `json:"user"`
	CPUs        int    `json:"cpus"`
	MemMB       int    `json:"mem_mb"`
	DiskGB      int    `json:"disk_gb"`
	Start       bool   `json:"start"`
	TZ          string `json:"tz,omitempty"`
	Locale      string `json:"locale,omitempty"`
	GitEmail    string `json:"git_email,omitempty"`
	GitName     string `json:"git_name,omitempty"`
	SmbiosSpoof bool   `json:"smbios_spoof,omitempty"`
	NoGolden    bool   `json:"no_golden,omitempty"`
	ShareMode   string `json:"share_mode,omitempty"`
	// QEMUBuild pins the VM to a registered build; empty follows the default.
	QEMUBuild string `json:"qemu_build,omitempty"`
	// Virgl gives the VM a virgl GPU; the build must declare virgl.
	Virgl bool `json:"virgl,omitempty"`
}

func (s *Server) writeCreateErr(w http.ResponseWriter, code int, vmName string, forceNotCreated bool, err error) {
	ae := classifyError(code, err)
	created := false
	if !forceNotCreated && vmName != "" && s.P != nil {
		if _, statErr := os.Lstat(s.P.VMDir(vmName)); statErr == nil {
			created = true
		}
	}
	ae.VMCreated = &created
	writeJSON(w, code, ae)
}

func provisionStepSpecs(withDisk bool) []progress.StepSpec {
	var specs []progress.StepSpec
	if withDisk {
		specs = append(specs, progress.StepSpec{ID: "disk", Label: "Disk", HistoryKey: "create:disk"})
	}
	specs = append(specs,
		progress.StepSpec{ID: "gateway", Label: "Gateway and route", HistoryKey: "create:gateway"},
		progress.StepSpec{ID: "boot", Label: "Boot and cloud-init", HistoryKey: "create:boot"},
		progress.StepSpec{ID: "agent", Label: "Guest agent", HistoryKey: "create:agent"},
		progress.StepSpec{ID: "ready", Label: "Ready"},
	)
	return specs
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeCreateErr(w, 400, "", true, err)
		return
	}
	if err := vm.ValidateName(req.Name); err != nil {
		s.writeCreateErr(w, 400, "", true, err)
		return
	}
	lock := qemu.LockVM(req.Name)
	lock.Lock()
	locked := true
	unlock := func() {
		if locked {
			locked = false
			lock.Unlock()
		}
	}
	defer unlock()

	if _, err := os.Lstat(s.P.VMDir(req.Name)); err == nil {
		s.writeCreateErr(w, 409, req.Name, true, fmt.Errorf("vm %q already exists", req.Name))
		return
	} else if !errors.Is(err, os.ErrNotExist) {
		s.writeCreateErr(w, 500, req.Name, true, fmt.Errorf("inspect target VM directory: %w", err))
		return
	}
	if s.hasCreateJob(req.Name) {
		s.writeCreateErr(w, 409, req.Name, true, fmt.Errorf("vm %q has an unfinished creation; resume or cancel it first", req.Name))
		return
	}
	if req.ShareMode == "" {
		req.ShareMode = vm.SharePrivate
	}
	if req.ShareMode != vm.SharePrivate && req.ShareMode != vm.ShareGlobal && req.ShareMode != vm.ShareNone {
		s.writeCreateErr(w, 400, req.Name, true, fmt.Errorf("share_mode must be private, global or none"))
		return
	}
	s.resetStages(req.Name)
	if req.CPUs == 0 {
		req.CPUs = s.Cfg.Defaults.CPUs
	}
	if req.MemMB == 0 {
		req.MemMB = s.Cfg.Defaults.MemMB
	}
	if req.DiskGB == 0 {
		req.DiskGB = s.Cfg.Defaults.DiskGB
	}
	if req.User == "" {
		req.User = "pvm"
	}
	if maxCPUs := qemu.MaxCPUs(runtime.GOOS); req.CPUs < 1 || req.CPUs > maxCPUs {
		s.writeCreateErr(w, 400, req.Name, true, fmt.Errorf("cpus %d out of range [1,%d]", req.CPUs, maxCPUs))
		return
	}
	if err := checkMemMB(req.MemMB, hostMemMB()); err != nil {
		s.writeCreateErr(w, 400, req.Name, true, err)
		return
	}
	if req.DiskGB < 1 || req.DiskGB > 4096 {
		s.writeCreateErr(w, 400, req.Name, true, fmt.Errorf("disk_gb %d out of range [1,4096]", req.DiskGB))
		return
	}

	mounts := []vm.GuestMount{}
	if req.TZ != "" {
		if err := vm.ValidateTZ(req.TZ); err != nil {
			s.writeCreateErr(w, 400, req.Name, true, err)
			return
		}
	}
	if req.Locale != "" {
		l, err := vm.NormalizeLocale(req.Locale)
		if err != nil {
			s.writeCreateErr(w, 400, req.Name, true, err)
			return
		}
		req.Locale = l
	}
	if err := vm.ValidateSpec(&vm.Spec{User: req.User, GitEmail: req.GitEmail, GitName: req.GitName}, mounts); err != nil {
		s.writeCreateErr(w, 400, req.Name, true, err)
		return
	}

	if _, err := image.Resolve(req.Image); err != nil {
		s.writeCreateErr(w, 400, req.Name, true, err)
		return
	}
	base := filepath.Join(s.P.Images, fmt.Sprintf("%s-%s.qcow2", imageFileStem(req.Image), native.Arch))
	goldenVer := 0
	pin := &vm.Spec{Name: req.Name, QEMUBuild: req.QEMUBuild}
	if req.QEMUBuild != "" && !validBuildID(req.QEMUBuild) {
		s.writeCreateErr(w, 400, req.Name, true, fmt.Errorf("invalid QEMU build %q (want a pvm-qemu tag or official)", req.QEMUBuild))
		return
	}
	tc, accel, err := s.qemuFor(pin)
	if err != nil {
		s.writeCreateErr(w, 409, req.Name, true, err)
		return
	}
	prof, err := s.cpuProfile(pin, tc, accel)
	if err != nil {
		s.writeCreateErr(w, 500, req.Name, true, err)
		return
	}
	if err := checkVirglRequest(req.Virgl, tc); err != nil {
		s.writeCreateErr(w, 409, req.Name, true, err)
		return
	}
	if err := checkVirglImage(req.Virgl, req.Image); err != nil {
		s.writeCreateErr(w, 409, req.Name, true, err)
		return
	}
	kernelArgs := prof.KernelArgs()
	// a base image has never booted with the args; a golden image boots
	// with those it was sealed with, which may not be these
	argsPending := kernelArgs != ""
	if distro, version, ok := strings.Cut(req.Image, ":"); ok && !req.NoGolden {
		g, err := image.LatestGolden(s.P.Images, distro, version)
		if err != nil {
			s.writeCreateErr(w, 500, req.Name, true, fmt.Errorf("read golden image catalog: %w", err))
			return
		}
		if g != nil {
			base = filepath.Join(image.GoldenDir(s.P.Images), g.File)
			goldenVer = g.Version
			argsPending = !g.BootsWith(kernelArgs)
		}
	}
	if _, err := os.Stat(base); err != nil {
		s.writeCreateErr(w, 400, req.Name, true, fmt.Errorf("base image for %s not found; run `pvm image fetch %s`", req.Image, req.Image))
		return
	}

	streamEvents := r.URL.Query().Get("events") == "1"
	waitReady := r.URL.Query().Get("wait") != "0"
	var (
		job     *Job
		tr      *progress.Tracker
		enc     *json.Encoder
		rc      *http.ResponseController
		writeMu sync.Mutex
	)
	streamSend := func(ev progress.Event) {
		if job != nil {
			s.publishJobEvent(job.ID, ev)
		}
		if !streamEvents {
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if enc.Encode(ev) == nil {
			_ = rc.Flush()
		}
	}
	if streamEvents {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		rc = http.NewResponseController(w)
		enc = json.NewEncoder(w)
		job = s.startJob("create", req.Name)
		specs := []progress.StepSpec{{ID: "disk", Label: "Disk", HistoryKey: "create:disk"}}
		if req.Start {
			specs = provisionStepSpecs(true)
		}
		tr = progress.NewTracker("create", req.Name, specs, s.stepHistory(), streamSend)
		tr.SetJobID(job.ID)
		tr.Start("disk", filepath.Base(base))
	}

	failCreate := func(httpCode int, stepID string, err error) {
		ae := classifyError(httpCode, err)
		created := false
		if _, statErr := os.Lstat(s.P.VMDir(req.Name)); statErr == nil {
			created = true
		}
		ae.VMCreated = &created
		ae.FailedStep = stepID
		if !streamEvents {
			writeJSON(w, httpCode, ae)
			return
		}
		tr.Fail(stepID, progress.ErrInfo{
			Code:       ae.Code,
			Message:    ae.Message,
			FailedStep: stepID,
			VMCreated:  &created,
			Recovery:   ae.Recovery,
			NextAction: ae.NextAction,
			Retryable:  ae.Retryable,
		})
		s.finishJob(job.ID, err)
	}

	cl, err := s.Clusters.Ensure(cluster.DefaultClusterID)
	if err != nil {
		failCreate(500, "disk", err)
		return
	}
	vnet, err := s.Clusters.AddVM(cl.ID, req.Name)
	if err != nil {
		failCreate(500, "disk", err)
		return
	}
	s.stage(req.Name, "cluster", cl.Gateway)

	spec := &vm.Spec{
		Name: req.Name, Image: req.Image, Role: "user", User: req.User,
		GuestUID: vm.HostUID(),
		CPUs:     req.CPUs, MemMB: req.MemMB, DiskGB: req.DiskGB,
		BaseDisk: base, Mounts: mounts, Golden: goldenVer, GPU: true, Balloon: true,
		KernelArgs: kernelArgs, KernelArgsPending: argsPending,
		ClusterID: cl.ID, IP: vnet.IP, MAC: vnet.MAC,
		TZ: req.TZ, Locale: req.Locale,
		GitEmail: req.GitEmail, GitName: req.GitName,
		SmbiosSpoof: req.SmbiosSpoof, ShareMode: req.ShareMode,
		QEMUBuild: req.QEMUBuild, Virgl: req.Virgl,
	}
	createStart := time.Now()
	if err := vm.Create(s.P, tc, spec); err != nil {
		if lerr := s.removeVMMember(cl.ID, req.Name); lerr != nil {
			failCreate(500, "disk", fmt.Errorf("create failed (%v) and membership cleanup is incomplete (%v); retry the same create to finish", err, lerr))
			return
		}
		failCreate(500, "disk", err)
		return
	}
	s.stage(req.Name, "disk+seed", fmt.Sprintf("%s (%.1fs)", filepath.Base(base), time.Since(createStart).Seconds()))
	s.mu.Lock()
	s.vms[spec.Name] = copySpec(spec)
	s.mu.Unlock()
	if tr != nil {
		tr.Done("disk", fmt.Sprintf("overlay + cloud-init (ip=%s)", spec.IP), true)
	}

	info := vmInfo{Spec: spec, Running: req.Start, VMCreated: true}
	if !req.Start {
		if streamEvents {
			tr.Complete("completed", info)
			s.finishJob(job.ID, nil)
			return
		}
		writeJSON(w, 201, info)
		return
	}

	bootStart := time.Now()
	task := s.beginAgentInstall(spec.Name)
	_, _, err = s.startVMWithProgress(task.ctx, spec, tr)
	s.finishAgentInstall(spec.Name, task)
	if err != nil {
		stepID := "boot"
		if tr != nil && tr.ActiveStep() != "" {
			stepID = tr.ActiveStep()
		}
		if rerr := s.rollbackFailedCreate(spec, cl); rerr != nil {
			failCreate(500, stepID, fmt.Errorf("start failed (%v) and %v", err, rerr))
			return
		}
		failCreate(500, stepID, fmt.Errorf("start failed; create rolled back: %w", err))
		return
	}
	s.stage(req.Name, "boot", fmt.Sprintf("qemu pid up (%.1fs)", time.Since(bootStart).Seconds()))
	if !streamEvents {
		j := s.ensureAgentAsyncWithJob(spec, nil, nil)
		if j != nil {
			info.JobID = j.ID
		}
		writeJSON(w, 201, info)
		return
	}

	// Switch tracker emission to job-only once we hand off to async provisioning
	// (if waitReady, we stream from the job subscription below).
	var subCh <-chan progress.Event
	var unsub func()
	if waitReady {
		_, subCh, unsub, _ = s.subscribeJob(job.ID)
	}
	// Replace tracker emitter with job publisher so async goroutine never writes to closed ResponseWriter.
	bgTracker := progress.NewTracker("create", req.Name, provisionStepSpecs(true), s.stepHistory(), func(ev progress.Event) {
		s.publishJobEvent(job.ID, ev)
	})
	bgTracker.SetJobID(job.ID)
	bgTracker.MergeSteps(tr.Snapshot().Steps, "boot")
	s.ensureAgentAsyncWithJob(spec, job, bgTracker)
	if !waitReady {
		writeMu.Lock()
		_ = enc.Encode(progress.Event{
			Type:   progress.EventResult,
			Op:     "create",
			Target: req.Name,
			JobID:  job.ID,
			Steps:  tr.Snapshot().Steps,
			Status: "accepted",
			Data:   map[string]any{"vm": req.Name, "job_id": job.ID, "vm_created": true, "ip": spec.IP, "next_action": "pvm job " + job.ID + " --follow"},
			At:     time.Now(),
		})
		_ = rc.Flush()
		writeMu.Unlock()
		return
	}
	if unsub != nil {
		defer unsub()
	}
	// Release VM lock while waiting for guest provisioning so stop/logs/status stay responsive.
	unlock()
	for subCh != nil {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-subCh:
			if !ok {
				return
			}
			writeMu.Lock()
			if enc.Encode(ev) != nil {
				writeMu.Unlock()
				return
			}
			_ = rc.Flush()
			writeMu.Unlock()
		}
	}
}

// rollbackFailedCreate removes a VM whose start failed after create:
// precise map/relay cleanup from the latest store, then the VM itself.
// On lock timeout nothing is deleted and the returned error tells the
// caller to finish with `pvm rm` (idempotent).
func (s *Server) rollbackFailedCreate(spec *vm.Spec, cl *cluster.Cluster) error {
	if err := s.instance(spec).Stop(); err != nil {
		return fmt.Errorf("cleanup could not stop VM: %w; run `pvm rm %s`", err, spec.Name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), rollbackLockTimeout)
	defer cancel()
	if err := s.mapMu.Lock(ctx); err != nil {
		return fmt.Errorf("cleanup incomplete (map lock: %v); run `pvm rm %s` to finish", err, spec.Name)
	}
	defer s.mapMu.Unlock()
	if err := s.closeVMResources(spec.Name, cl); err != nil {
		return fmt.Errorf("cleanup incomplete: %w; run `pvm rm %s`", err, spec.Name)
	}
	var cleanupErr error
	// When start failed before the cluster's gateway existed, there is no
	// gateway to unlink from or push config to.
	if _, err := s.getSpec(cl.Gateway); err == nil {
		cleanupErr = errors.Join(s.removeLink(cl, spec.Name), s.pushBounded(cl.ID))
	}
	if err := vm.Delete(s.P, spec.Name); err != nil {
		return fmt.Errorf("remove VM files: %w; run `pvm rm %s`", err, spec.Name)
	}
	s.mu.Lock()
	delete(s.vms, spec.Name)
	s.mu.Unlock()
	if cleanupErr != nil {
		return fmt.Errorf("VM files and membership removed but gateway cleanup is incomplete: %w; run `pvm daemon restart`", cleanupErr)
	}
	return nil
}

func (s *Server) finishClusterStart(ctx context.Context, cl *cluster.Cluster) error {
	if s.finishClusterFn != nil {
		return s.finishClusterFn(ctx, cl)
	}
	// Provision the agent before pushing its first config: a gateway under
	// TCG may need several minutes for cloud-init, longer than the retry loop.
	if err := s.deployGatewayAgentCtx(ctx, cl); err != nil {
		return fmt.Errorf("deploy gateway agent: %w", err)
	}
	if err := s.pushGatewayConfigRetryCtx(ctx, cl.ID); err != nil {
		return err
	}
	return nil
}

func (s *Server) prepareClusterStart(ctx context.Context, spec *vm.Spec) error {
	if spec.Role == "gateway" || spec.ClusterID == 0 {
		return nil
	}
	cl, _, err := s.ensureClusterWithMode(spec.ClusterID, s.isPowerEcoBoot(spec.Name))
	if err != nil {
		return err
	}
	if err := s.ensureLinkRetry(ctx, cl, spec.Name); err != nil {
		return err
	}
	return s.finishClusterStart(ctx, cl)
}

func (s *Server) setVMNICLink(spec *vm.Spec, inst *qemu.Instance, up bool) error {
	if s.setNICLinkFn != nil {
		return s.setNICLinkFn(spec, inst, up)
	}
	var q *qemu.QMP
	var err error
	for i := 0; i < 10; i++ {
		q, err = qemu.DialQMP(s.P.QMPSock(spec.Name))
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("qmp dial %s: %w", spec.Name, err)
	}
	defer q.Close()
	if err := q.SetLink("nic0", up); err != nil {
		return fmt.Errorf("set_link nic0 up=%v: %w", up, err)
	}
	if !up {
		if tids, terr := q.VCPUThreads(); terr == nil && len(tids) > 0 {
			if st, rerr := inst.Running(); rerr == nil && st != nil {
				s.seedPowerThreads(spec.Name, st, spec.CPUs, tids)
			}
		}
	}
	return nil
}

func (s *Server) startVM(ctx context.Context, spec *vm.Spec) (*qemu.Instance, *qemu.SnapshotManifest, error) {
	return s.startVMWithProgress(ctx, spec, nil)
}

func (s *Server) startVMWithProgress(ctx context.Context, spec *vm.Spec, tr *progress.Tracker) (*qemu.Instance, *qemu.SnapshotManifest, error) {
	if spec.Role == "gateway" {
		cl := s.clustersByGatewayName(spec.Name)
		preRunning := s.runningClusterMembers(cl)
		if err := s.refreshSockets(spec); err != nil {
			return nil, nil, err
		}
		s.powerStartHold(spec.Name)
		inst := s.instance(spec)
		if err := inst.Start(); err != nil {
			return nil, nil, err
		}
		if cl != nil {
			s.updateClusterStatus(cl.ID, func(cs *ClusterStatus) { cs.GatewayRunning = true; cs.GatewayAgentReady = false })
			go s.onGatewayStarted(cl, preRunning)
		}
		s.watchVM(spec)
		return inst, nil, nil
	}
	if err := s.prepareMountSlots(spec); err != nil {
		return nil, nil, err
	}
	if err := s.refreshSockets(spec); err != nil {
		return nil, nil, err
	}

	var (
		cl          *cluster.Cluster
		gwSpec      *vm.Spec
		gwPIDBefore int
	)
	if spec.ClusterID > 0 {
		if tr != nil {
			tr.Start("gateway", "starting gateway and pushing route")
		}
		var err error
		cl, _, err = s.ensureClusterWithMode(spec.ClusterID, s.isPowerEcoBoot(spec.Name))
		if err != nil {
			return nil, nil, err
		}
		if gs, gerr := s.getSpec(cl.Gateway); gerr == nil {
			gwSpec = gs
			if gst, rerr := s.instance(gs).Running(); rerr == nil && gst != nil {
				gwPIDBefore = gst.PID
			}
		}
		if s.ensureLinkFn != nil {
			if err := s.ensureLinkFn(ctx, cl, spec.Name); err != nil {
				return nil, nil, err
			}
		} else if err := s.ensureLinkRetry(ctx, cl, spec.Name); err != nil {
			return nil, nil, err
		}
	}

	if err := s.applyVirglNext(spec); err != nil {
		return nil, nil, err
	}
	inst := s.instance(spec)
	man, err := inst.PrepareRestore(s.P.VMDir(spec.Name))
	if err != nil {
		return nil, nil, err
	}

	startInst := func() error {
		if s.startInstFn != nil {
			return s.startInstFn(inst)
		}
		return inst.Start()
	}
	stopInst := func() {
		if s.stopInstFn != nil {
			_ = s.stopInstFn(inst)
			return
		}
		_ = inst.Stop()
	}

	// Hardware-accelerated cold boots overlap user VM UEFI/kernel boot with
	// gateway boot + config push while keeping nic0 carrier down until
	// pvm-gateway confirms routes and kill-switch rules are active.
	parallelBoot := spec.ClusterID > 0 && man == nil && inst.Cfg.Accel != qemu.AccelTCG && gwSpec != nil && !gwSpec.KernelArgsPending
	if parallelBoot {
		if err := startInst(); err != nil {
			return nil, nil, err
		}
		if err := s.setVMNICLink(spec, inst, false); err != nil {
			stopInst()
			return nil, nil, fmt.Errorf("gate cluster link before route ready: %w", err)
		}
		if tr != nil {
			tr.Detail("gateway", "booting VM and gateway in parallel")
		}
		if err := s.finishClusterStart(ctx, cl); err != nil {
			stopInst()
			return nil, nil, err
		}
		if s.startInstFn == nil {
			st, rerr := inst.Running()
			if rerr != nil {
				stopInst()
				return nil, nil, rerr
			}
			if st == nil {
				return nil, nil, fmt.Errorf("vm %s exited during gateway setup", spec.Name)
			}
			gwStAfter, gerr := s.instance(gwSpec).Running()
			if gerr != nil {
				stopInst()
				return nil, nil, gerr
			}
			if gwStAfter == nil {
				stopInst()
				return nil, nil, fmt.Errorf("gateway %s stopped during setup", cl.Gateway)
			}
			if gwPIDBefore != 0 && gwStAfter.PID != gwPIDBefore {
				if err := s.ensureLinkRetry(ctx, cl, spec.Name); err != nil {
					stopInst()
					return nil, nil, err
				}
				if err := s.repairClientLinkNoLock(cl, spec); err != nil {
					stopInst()
					return nil, nil, fmt.Errorf("repair cluster link after gateway restart: %w", err)
				}
			} else if err := s.setVMNICLink(spec, inst, true); err != nil {
				stopInst()
				return nil, nil, fmt.Errorf("enable cluster link: %w", err)
			}
		} else if err := s.setVMNICLink(spec, inst, true); err != nil {
			stopInst()
			return nil, nil, fmt.Errorf("enable cluster link: %w", err)
		}
		if tr != nil {
			tr.Done("gateway", "route active", true)
			tr.Start("boot", "starting QEMU")
		}
	} else {
		if spec.ClusterID > 0 {
			if err := s.finishClusterStart(ctx, cl); err != nil {
				return nil, nil, err
			}
			if tr != nil {
				tr.Done("gateway", "route active", true)
				tr.Start("boot", "starting QEMU")
			}
		} else if tr != nil {
			tr.Start("boot", "starting QEMU")
		}
		if err := startInst(); err != nil {
			return nil, nil, err
		}
	}
	s.setDesiredRunning(spec.Name, true)
	s.watchVM(spec)
	s.updateKeepAwake()
	return inst, man, nil
}

func (s *Server) deployClusterAgent(cl *cluster.Cluster) {
	s.updateClusterStatus(cl.ID, func(cs *ClusterStatus) { cs.GatewayRunning = true; cs.GatewayAgentReady = false })
	task := s.beginAgentInstall(cl.Gateway)
	defer s.finishAgentInstall(cl.Gateway, task)
	if err := s.deployGatewayAgentCtx(task.ctx, cl); err != nil {
		if task.ctx.Err() == nil {
			log.Printf("deploy gateway agent: %v", err)
			s.markClusterError(cl.ID, err)
		}
		return
	}
	s.updateClusterStatus(cl.ID, func(cs *ClusterStatus) { cs.GatewayAgentReady = true; cs.LastError = "" })
}

func imageFileStem(imageSpec string) string {
	out := make([]byte, 0, len(imageSpec))
	for _, c := range imageSpec {
		if c == ':' {
			out = append(out, '-')
		} else {
			out = append(out, byte(c))
		}
	}
	return string(out)
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	spec, err := s.getSpec(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	s.cancelAgentInstall(spec.Name)
	lock := qemu.LockVM(spec.Name)
	lock.Lock()
	locked := true
	unlock := func() {
		if locked {
			locked = false
			lock.Unlock()
		}
	}
	defer unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	streamEvents := r.URL.Query().Get("events") == "1"
	waitReady := r.URL.Query().Get("wait") != "0"

	if running, err := s.instance(spec).Running(); err != nil {
		writeErr(w, 500, err)
		return
	} else if running != nil {
		task := s.beginAgentInstall(spec.Name)
		defer s.finishAgentInstall(spec.Name, task)
		if err := s.prepareClusterStart(task.ctx, spec); err != nil {
			writeErr(w, 500, err)
			return
		}
		var job *Job
		if !s.vmReady(spec.Name) || spec.IdentityReset {
			s.resetStages(spec.Name)
			if spec.IdentityReset {
				s.maybeIdentityReset(spec)
			} else {
				job = s.ensureAgentAsyncWithJob(spec, nil, nil)
			}
		}
		if !streamEvents {
			resp := map[string]any{"started": spec.Name, "already_running": true}
			if job != nil {
				resp["job_id"] = job.ID
			}
			writeJSON(w, 200, resp)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		rc := http.NewResponseController(w)
		enc := json.NewEncoder(w)
		if job == nil || !waitReady {
			st := "completed"
			if job != nil {
				st = "accepted"
			}
			_ = enc.Encode(progress.Event{
				Type: progress.EventResult, Op: "start", Target: spec.Name, Status: st,
				Data: map[string]any{"started": spec.Name, "already_running": true}, At: time.Now(),
			})
			_ = rc.Flush()
			return
		}
		backlog, ch, unsub, err := s.subscribeJob(job.ID)
		if err != nil {
			return
		}
		defer unsub()
		unlock()
		for _, ev := range backlog {
			if enc.Encode(ev) != nil {
				return
			}
			_ = rc.Flush()
		}
		for ch != nil {
			select {
			case <-r.Context().Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				if enc.Encode(ev) != nil {
					return
				}
				_ = rc.Flush()
			}
		}
		return
	}

	s.resetStages(spec.Name)
	s.powerStartHold(spec.Name)

	var (
		job     *Job
		tr      *progress.Tracker
		enc     *json.Encoder
		rc      *http.ResponseController
		writeMu sync.Mutex
	)
	if streamEvents {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		rc = http.NewResponseController(w)
		enc = json.NewEncoder(w)
		job = s.startJob("provision", spec.Name)
		tr = progress.NewTracker("start", spec.Name, provisionStepSpecs(false), s.stepHistory(), func(ev progress.Event) {
			s.publishJobEvent(job.ID, ev)
			writeMu.Lock()
			defer writeMu.Unlock()
			if enc.Encode(ev) == nil {
				_ = rc.Flush()
			}
		})
		tr.SetJobID(job.ID)
	}

	task := s.beginAgentInstall(spec.Name)
	defer s.finishAgentInstall(spec.Name, task)
	inst, man, err := s.startVMWithProgress(task.ctx, spec, tr)
	if err != nil {
		if streamEvents {
			stepID := tr.ActiveStep()
			if stepID == "" {
				stepID = "boot"
			}
			tr.Fail(stepID, progress.ErrInfo{Code: "start_failed", Message: err.Error(), FailedStep: stepID, Recovery: "start"})
			s.finishJob(job.ID, err)
			return
		}
		writeErr(w, 500, err)
		return
	}
	if !streamEvents {
		var j *Job
		if spec.IdentityReset {
			s.maybeIdentityReset(spec)
		} else {
			j = s.ensureAgentAsyncWithJob(spec, nil, nil)
		}
		if man != nil {
			if err := s.finishRestore(spec, inst); err != nil {
				writeErr(w, 500, err)
				return
			}
			resp := map[string]any{"started": spec.Name, "restored": man.CreatedAt}
			if j != nil {
				resp["job_id"] = j.ID
			}
			writeJSON(w, 200, resp)
			return
		}
		resp := map[string]any{"started": spec.Name}
		if j != nil {
			resp["job_id"] = j.ID
		}
		writeJSON(w, 200, resp)
		return
	}

	if man != nil {
		if err := s.finishRestore(spec, inst); err != nil {
			tr.Fail("boot", progress.ErrInfo{Code: "restore_failed", Message: err.Error(), FailedStep: "boot", Recovery: "start"})
			s.finishJob(job.ID, err)
			return
		}
	}
	var subCh <-chan progress.Event
	var unsub func()
	if waitReady {
		_, subCh, unsub, _ = s.subscribeJob(job.ID)
	}
	bgTracker := progress.NewTracker("start", spec.Name, provisionStepSpecs(false), s.stepHistory(), func(ev progress.Event) {
		s.publishJobEvent(job.ID, ev)
	})
	bgTracker.SetJobID(job.ID)
	bgTracker.MergeSteps(tr.Snapshot().Steps, "boot")
	if spec.IdentityReset {
		s.maybeIdentityReset(spec)
		s.finishJob(job.ID, nil)
		return
	}
	s.ensureAgentAsyncWithJob(spec, job, bgTracker)
	if !waitReady {
		writeMu.Lock()
		_ = enc.Encode(progress.Event{
			Type: progress.EventResult, Op: "start", Target: spec.Name, JobID: job.ID,
			Steps: tr.Snapshot().Steps, Status: "accepted",
			Data: map[string]any{"started": spec.Name, "job_id": job.ID}, At: time.Now(),
		})
		_ = rc.Flush()
		writeMu.Unlock()
		return
	}
	if unsub != nil {
		defer unsub()
	}
	unlock()
	for subCh != nil {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-subCh:
			if !ok {
				return
			}
			writeMu.Lock()
			if enc.Encode(ev) != nil {
				writeMu.Unlock()
				return
			}
			_ = rc.Flush()
			writeMu.Unlock()
		}
	}
}

func (s *Server) sshGuest(spec *vm.Spec, remoteCmd string) error {
	_, err := s.sshRun(spec, remoteCmd)
	return err
}

func (s *Server) handleSnapshotCreate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	spec, err := s.getSpec(name)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	lock := qemu.LockVM(name)
	lock.Lock()
	defer lock.Unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}

	if spec.Virgl {
		writeErr(w, 409, fmt.Errorf("%s: %w", name, qemu.ErrVirglSnapshot))
		return
	}
	if err := qemu.CheckSnapshotCreate(s.P.VMDir(name)); err != nil {
		writeErr(w, 409, err)
		return
	}

	// 9p mounts hold guest fid state the fresh QEMU process cannot
	// reconstruct; lazily unmount them before migration (best effort).
	var mounts []string
	if spec.ShareMode != vm.ShareNone {
		mounts = append(mounts, "/share")
	}
	for _, m := range spec.Mounts {
		mounts = append(mounts, m.Guest)
	}
	quoted := make([]string, len(mounts))
	for i, m := range mounts {
		quoted[i] = shellQuote(m)
	}
	if len(quoted) > 0 {
		if err := s.sshGuest(spec, "sudo sync; sudo umount -l "+strings.Join(quoted, " ")); err != nil {
			log.Printf("snapshot %s: pre-migrate umount failed (continuing): %v", name, err)
		}
	}

	if err := s.instance(spec).CreateSnapshot(s.P.VMDir(name), buildinfo.Version); err != nil {
		if st, stateErr := s.instance(spec).Running(); stateErr == nil && st != nil && len(quoted) > 0 {
			if mountErr := s.sshGuest(spec, "for target in "+strings.Join(quoted, " ")+"; do mountpoint -q \"$target\" || sudo mount \"$target\" || exit; done"); mountErr != nil {
				err = errors.Join(err, fmt.Errorf("restore guest mounts after failed snapshot: %w", mountErr))
			}
		}
		writeErr(w, 500, err)
		return
	}
	man, err := qemu.LoadManifest(s.P.VMDir(name))
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 201, man)
}

func (s *Server) handleSnapshotGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.getSpec(name); err != nil {
		writeErr(w, 404, err)
		return
	}
	man, err := qemu.LoadManifest(s.P.VMDir(name))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, man)
}

func (s *Server) handleSnapshotDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	spec, err := s.getSpec(name)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	lock := qemu.LockVM(name)
	lock.Lock()
	defer lock.Unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if st, err := s.instance(spec).Running(); err != nil {
		writeErr(w, 500, err)
		return
	} else if st != nil {
		writeErr(w, 409, fmt.Errorf("vm %s is running; stop it before removing the snapshot", name))
		return
	}
	if err := qemu.RemoveSnapshot(s.P.VMDir(name)); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"removed": name})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	spec, err := s.getSpec(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	s.cancelAgentInstall(spec.Name)
	lock := qemu.LockVM(spec.Name)
	lock.Lock()
	locked := true
	unlock := func() {
		if locked {
			locked = false
			lock.Unlock()
		}
	}
	defer unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.closeAppClients(spec)
	if err := s.instance(spec).Stop(); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.invalidateAgent(spec.Name)
	s.resetStages(spec.Name)
	s.setDesiredRunning(spec.Name, false)
	s.updateKeepAwake()
	writeJSON(w, 200, map[string]any{"stopped": spec.Name})
}

func (s *Server) deleteVMForCancel(name string) (bool, error) {
	spec, err := s.getSpec(name)
	if errors.Is(err, errVMNotFound) {
		if cl := s.orphanMemberCluster(name); cl != nil {
			s.cancelAgentInstall(name)
			lock := qemu.LockVM(name)
			lock.Lock()
			defer lock.Unlock()
			if _, lerr := vm.Load(s.P, name); !errors.Is(lerr, os.ErrNotExist) {
				return false, fmt.Errorf("vm %q changed during delete; retry", name)
			}
			in := &qemu.Instance{StatePath: filepath.Join(s.P.VMDir(name), "run.json")}
			if st, rerr := in.Running(); rerr != nil || st != nil {
				return false, fmt.Errorf("vm %q has no vm.json but its QEMU may still be running (%s); stop that process, then retry", name, in.StatePath)
			}
			s.resetStages(name)
			lockCtx, lockCancel := mapLockCtx()
			defer lockCancel()
			if lerr := s.mapMu.Lock(lockCtx); lerr != nil {
				return false, fmt.Errorf("map lock: %v", lerr)
			}
			defer s.mapMu.Unlock()
			if cerr := s.closeVMResources(name, cl); cerr != nil {
				return false, fmt.Errorf("remove cluster state: %w", cerr)
			}
			var cleanupErr error
			if s.isGatewayRunning(cl.ID) {
				cleanupErr = errors.Join(s.removeLink(cl, name), s.pushBounded(cl.ID))
			}
			if derr := vm.Delete(s.P, name); derr != nil {
				return false, derr
			}
			s.mu.Lock()
			delete(s.vms, name)
			s.mu.Unlock()
			return true, cleanupErr
		}
		if _, statErr := os.Lstat(s.P.VMDir(name)); errors.Is(statErr, os.ErrNotExist) {
			return false, nil
		} else if statErr != nil {
			return false, statErr
		}
		// Partial VM directory without vm.json or cluster membership.
		lock := qemu.LockVM(name)
		lock.Lock()
		defer lock.Unlock()
		in := &qemu.Instance{StatePath: filepath.Join(s.P.VMDir(name), "run.json")}
		if st, rerr := in.Running(); rerr != nil || st != nil {
			return false, fmt.Errorf("vm %q has no vm.json but its QEMU may still be running (%s)", name, in.StatePath)
		}
		if derr := vm.Delete(s.P, name); derr != nil {
			return false, derr
		}
		s.resetStages(name)
		return true, nil
	}
	if err != nil {
		return false, err
	}
	s.cancelAgentInstall(spec.Name)
	lock := qemu.LockVM(name)
	lock.Lock()
	defer lock.Unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		return false, err
	}
	s.closeAppClients(spec)
	if err := s.instance(spec).Stop(); err != nil {
		return false, fmt.Errorf("cannot stop %s safely (%v); not deleting", name, err)
	}
	s.stopDesktopForward(name)
	s.stopDesktopXpraForward(name)
	s.stopAppForward(name)
	s.invalidateAgent(name)
	s.resetStages(name)
	var cl *cluster.Cluster
	if spec.Role != "gateway" && spec.ClusterID > 0 {
		cl = s.Clusters.Get(spec.ClusterID)
	}
	lockCtx, lockCancel := mapLockCtx()
	defer lockCancel()
	if err := s.mapMu.Lock(lockCtx); err != nil {
		return false, fmt.Errorf("map lock: %v; the vm is untouched", err)
	}
	defer s.mapMu.Unlock()
	if err := s.closeVMResources(name, cl); err != nil {
		return false, fmt.Errorf("remove cluster state: %w; VM files retained", err)
	}
	var cleanupErr error
	if cl != nil && s.isGatewayRunning(cl.ID) {
		cleanupErr = errors.Join(s.removeLink(cl, name), s.pushBounded(cl.ID))
	}
	if err := vm.Delete(s.P, name); err != nil {
		return false, err
	}
	s.mu.Lock()
	delete(s.vms, name)
	s.mu.Unlock()
	s.resetStages(name)
	s.discardStoppedCreateRecord(name)
	if cleanupErr != nil {
		return true, fmt.Errorf("VM files and membership deleted, but gateway cleanup is incomplete: %w; run `pvm daemon restart` to reconcile gateway state", cleanupErr)
	}
	return true, nil
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.isCreatePipelineActive(name) {
		writeErr(w, 409, fmt.Errorf("create job %q is currently running; cancel it first with `pvm create --cancel %s --delete`", name, name))
		return
	}
	spec, err := s.getSpec(name)
	if errors.Is(err, errVMNotFound) {
		if cl := s.orphanMemberCluster(name); cl != nil {
			s.deleteOrphanMember(w, name, cl)
			return
		}
	}
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	s.cancelAgentInstall(spec.Name)
	lock := qemu.LockVM(name)
	lock.Lock()
	defer lock.Unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.closeAppClients(spec)
	if err := s.instance(spec).Stop(); err != nil {
		writeErr(w, 500, fmt.Errorf("cannot stop %s safely (%v); not deleting", name, err))
		return
	}
	s.stopDesktopForward(name)
	s.stopDesktopXpraForward(name)
	s.stopAppForward(name)
	s.invalidateAgent(name)
	s.resetStages(name)
	var cl *cluster.Cluster
	if spec.Role != "gateway" && spec.ClusterID > 0 {
		cl = s.Clusters.Get(spec.ClusterID)
	}
	lockCtx, lockCancel := mapLockCtx()
	defer lockCancel()
	if err := s.mapMu.Lock(lockCtx); err != nil {
		writeErr(w, 500, fmt.Errorf("map lock: %v; the vm is untouched, retry the delete", err))
		return
	}
	defer s.mapMu.Unlock()
	if err := s.closeVMResources(name, cl); err != nil {
		writeErr(w, 500, fmt.Errorf("remove cluster state: %w; VM files retained, retry delete", err))
		return
	}
	var cleanupErr error
	if cl != nil && s.isGatewayRunning(cl.ID) {
		cleanupErr = errors.Join(s.removeLink(cl, name), s.pushBounded(cl.ID))
	}
	if err := vm.Delete(s.P, name); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.mu.Lock()
	delete(s.vms, name)
	s.mu.Unlock()
	s.resetStages(name)
	s.discardStoppedCreateRecord(name)
	if cleanupErr != nil {
		writeErr(w, 500, fmt.Errorf("VM files and membership deleted, but gateway cleanup is incomplete: %w; run `pvm daemon restart` to reconcile gateway state", cleanupErr))
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": name})
}

var shutdownCh = make(chan struct{}, 1)

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	s.preserveDesiredOnShutdown.Store(r.URL.Query().Get("restore") == "1")
	writeJSON(w, 200, map[string]any{"bye": true})
	select {
	case shutdownCh <- struct{}{}:
	default:
	}
}

func (s *Server) StopAllVMs() {
	preserve := s.preserveDesiredOnShutdown.Load()
	s.progMu.Lock()
	for _, task := range s.installTasks {
		task.cancel()
	}
	s.progMu.Unlock()
	infos, err := s.collectInfos()
	if err != nil {
		log.Printf("VM enumeration incomplete during shutdown: %v", err)
	}
	// The Xpra servers are stopped over ssh through the gateways, which go
	// down below as well: a server left running lost its clients, which
	// started again and kept reconnecting. So all of them stop first,
	// while every gateway runs.
	stopInfosParallel(infos, 8, s.closeAppClients)
	stopInfosParallel(infos, 8, func(spec *vm.Spec) {
		s.cancelAgentInstall(spec.Name)
		lock := qemu.LockVM(spec.Name)
		lock.Lock()
		defer lock.Unlock()
		if !preserve {
			s.setDesiredRunning(spec.Name, false)
		}
		s.closeAppClients(spec)
		if err := s.instance(spec).Stop(); err != nil {
			log.Printf("graceful stop %s: %v", spec.Name, err)
		}
	})
	s.updateKeepAwake()
}

// updateKeepAwake keeps the host awake while a VM runs. Where the power
// controller runs, it decides instead: only VMs out of eco keep the host
// awake (setKeepAwake).
func (s *Server) updateKeepAwake() {
	if qemu.PowerSupported() {
		return
	}
	s.keepAwakeOnce.Do(func() { s.keepAwake = keepawake.NewManager() })
	active := false
	if specs, err := vm.ListAll(s.P); err == nil {
		for _, sp := range specs {
			if st, err := s.instance(sp).Running(); err == nil && st != nil {
				active = true
				break
			}
		}
	}
	s.keepAwake.SetActive(active)
}

func (s *Server) setKeepAwake(active bool) {
	s.keepAwakeOnce.Do(func() { s.keepAwake = keepawake.NewManager() })
	s.keepAwake.SetActive(active)
}

func stopInfosParallel(infos []vmInfo, limit int, stop func(*vm.Spec)) {
	if limit < 1 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, info := range infos {
		if !info.Running {
			continue
		}
		wg.Add(1)
		go func(spec *vm.Spec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			stop(spec)
		}(info.Spec)
	}
	wg.Wait()
}

func (s *Server) recoverClusters(ctx ...context.Context) {
	var done <-chan struct{}
	if len(ctx) > 0 && ctx[0] != nil {
		done = ctx[0].Done()
	}
	for attempt := 0; ; attempt++ {
		if s.recoverClustersOnce() || done == nil {
			return
		}
		delay := 5 * time.Second
		if attempt > 5 {
			delay = 30 * time.Second
		}
		select {
		case <-done:
			return
		case <-time.After(delay):
		}
	}
}

func (s *Server) clusterHasActiveUserVM(cl *cluster.Cluster) bool {
	if cl == nil {
		return false
	}
	for _, vn := range cl.VMs {
		spec, err := s.getSpec(vn.Name)
		if err != nil || spec.Role == "gateway" {
			continue
		}
		if st, err := s.instance(spec).Running(); err == nil && st != nil {
			return true
		}
		if s.getVMStatus(spec.Name).DesiredRunning {
			return true
		}
	}
	return false
}

func (s *Server) recoverClustersOnce() bool {
	healthy := true
	for _, cl := range s.Clusters.List() {
		s.updateClusterStatus(cl.ID, func(cs *ClusterStatus) { cs.GatewayRunning = false; cs.GatewayAgentReady = false })
		_, started, err := s.ensureClusterWithMode(cl.ID, !s.clusterHasActiveUserVM(cl))
		if err != nil {
			// Without a usable QEMU the gateway cannot start. The cluster
			// waits (nothing forwards its traffic, so its VMs stay cut
			// off) without making the daemon unready: pvm ls, rm and
			// pvm qemu still work, and the watcher retries.
			if qemu.IsUnusable(err) {
				s.setBlocked(cl.ID, err.Error())
				log.Printf("recover cluster %d: blocked: %v", cl.ID, err)
				continue
			}
			healthy = false
			s.markClusterError(cl.ID, err)
			log.Printf("recover cluster %d: %v", cl.ID, err)
			continue
		}
		s.setBlocked(cl.ID, "")
		s.updateClusterStatus(cl.ID, func(cs *ClusterStatus) { cs.GatewayRunning = true })
		// Restore relays from the CURRENT store inside mapMu: a snapshot
		// taken earlier could rebind a port whose map was just removed,
		// and the stale relay would later forward another VM's traffic.
		if err := s.recoverRelays(); err != nil {
			healthy = false
			s.markClusterError(cl.ID, err)
			log.Printf("recover relays: %v", err)
		}
		var members []*vm.Spec
		for _, vn := range cl.VMs {
			if spec, err := s.getSpec(vn.Name); err == nil {
				members = append(members, spec)
			}
		}
		s.recoverDesktopForwards(members)
		s.recoverDesktopXpraForwards(members)
		s.recoverAppForwards(members)
		var running []*vm.Spec
		for _, vn := range cl.VMs {
			spec, err := s.getSpec(vn.Name)
			if errors.Is(err, errVMNotFound) {
				// Its files are gone, so nothing of it can run; keeping
				// the daemon unready would also block the `pvm rm` that
				// cleans it up.
				log.Printf("recover VM %s: %v; run `pvm rm %s` to drop its leftover cluster membership", vn.Name, err, vn.Name)
				continue
			}
			if err != nil {
				healthy = false
				log.Printf("recover VM %s: %v", vn.Name, err)
				continue
			}
			st, err := s.instance(spec).Running()
			if err != nil {
				healthy = false
				log.Printf("recover VM status %s: %v", vn.Name, err)
				continue
			}
			if st != nil {
				if err := s.ensureLink(cl, vn.Name); err != nil {
					healthy = false
					log.Printf("recover link %s: %v", vn.Name, err)
				}
				running = append(running, spec)
			} else if spec.Role != "gateway" && s.getVMStatus(spec.Name).DesiredRunning {
				go s.restoreDesiredVM(spec)
			}
		}
		// Control for this cluster opens only after its relays match
		// the store, so guests cannot observe half-recovered state.
		for _, spec := range running {
			if spec.IdentityReset {
				s.maybeIdentityReset(spec)
			} else {
				s.ensureAgentAsync(spec)
			}
		}
		if !started {
			go s.deployClusterAgent(cl)
		}
	}
	s.updateKeepAwake()
	s.ready.Store(healthy)
	return healthy
}

// finishRestore resumes a VM that startVM began restoring from its RAM
// snapshot. Without it the guest stays paused after the incoming
// migration. On failure the VM is stopped and marked failed.
func (s *Server) finishRestore(spec *vm.Spec, inst *qemu.Instance) error {
	if err := inst.WaitRestored(s.P.VMDir(spec.Name)); err != nil {
		inst.Stop()
		s.invalidateAgent(spec.Name)
		s.resetStages(spec.Name)
		s.stage(spec.Name, "failed", "snapshot restore failed; retry pvm start after inspecting the error")
		return fmt.Errorf("restore failed, vm stopped: %w", err)
	}
	// Shares were hot-unplugged before the snapshot and re-attached
	// after the restore; remount them (ssh needs a moment after
	// resume).
	go func() {
		for i := 0; i < 15; i++ {
			if err := s.sshGuest(spec, "sudo mount -a"); err == nil {
				return
			}
			time.Sleep(2 * time.Second)
		}
		log.Printf("restore %s: remount of 9p shares failed", spec.Name)
	}()
	return nil
}

// restoreDesiredVM restarts a VM that was running before a daemon restart
// (with restore=1) or a host reboot.
func (s *Server) restoreDesiredVM(spec *vm.Spec) {
	lock := qemu.LockVM(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	fresh, err := vm.Load(s.P, spec.Name)
	if err != nil || !s.getVMStatus(fresh.Name).DesiredRunning {
		return
	}
	if st, err := s.instance(fresh).Running(); err != nil || st != nil {
		return
	}
	log.Printf("auto-restoring previously running VM %s", fresh.Name)
	s.resetStages(fresh.Name)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	inst, man, err := s.startVM(ctx, fresh)
	if err != nil {
		log.Printf("auto-restore VM %s: %v", fresh.Name, err)
		s.stage(fresh.Name, "failed", fmt.Sprintf("auto-restore failed: %v; run `pvm start %s`", err, fresh.Name))
		return
	}
	if man != nil {
		if err := s.finishRestore(fresh, inst); err != nil {
			log.Printf("auto-restore VM %s: %v", fresh.Name, err)
			s.stage(fresh.Name, "failed", fmt.Sprintf("auto-restore failed: %v; run `pvm start %s`", err, fresh.Name))
			return
		}
	}
	if fresh.IdentityReset {
		s.maybeIdentityReset(fresh)
	} else {
		s.ensureAgentAsync(fresh)
	}
}

// recoverRelays re-establishes relays for exactly what the store holds
// at lock time: a remove that committed before the lock must not see
// its port rebound, or the stale relay later forwards another VM's
// traffic once the pool port is reused.
func (s *Server) recoverRelays() error {
	ctx, cancel := mapLockCtx()
	defer cancel()
	if err := s.mapMu.Lock(ctx); err != nil {
		return fmt.Errorf("map lock: %w", err)
	}
	defer s.mapMu.Unlock()
	var errs []error
	for _, cl := range s.Clusters.List() {
		for _, m := range cl.Maps {
			if err := s.restoreMapRelay(m); err != nil {
				errs = append(errs, fmt.Errorf("restore relay %s/%d: %w", m.Proto, m.HostPort, err))
			}
		}
	}
	return errors.Join(errs...)
}

func Run(p *paths.Paths, srv *Server) error {
	raiseFileLimit()
	defer func() {
		// Once.Do synchronizes with any in-flight initialization without
		// creating a new Manager during shutdown.
		srv.keepAwakeOnce.Do(func() {})
		if srv.keepAwake != nil {
			srv.keepAwake.Close()
		}
	}()
	// Hold the run lock for the daemon lifetime: a second daemon could
	// overwrite cluster state with stale in-memory data. The CLI autospawn
	// lock is separate and only serialises spawning.
	runLock, err := fsutil.TryLock(p.DaemonRunLock())
	if err != nil {
		holder := "unknown"
		if b, rerr := os.ReadFile(p.DaemonRunLock()); rerr == nil && len(b) > 0 {
			holder = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("another pvm daemon is already running (pid %s)", holder)
	}
	defer runLock.Unlock()
	sock := p.DaemonSock()
	if err := checkUnixSocketPath(sock); err != nil {
		return err
	}
	os.WriteFile(p.DaemonRunLock(), []byte(fmt.Sprint(os.Getpid())), 0o600)

	var ln net.Listener
	handler := srv.handler()
	if runtime.GOOS == "windows" {
		token, err := ensureAdminToken(p)
		if err != nil {
			return fmt.Errorf("prepare daemon admin token: %w", err)
		}
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		if err := fsutil.AtomicWrite(p.DaemonAddr(), []byte(ln.Addr().String()+"\n"), 0o600); err != nil {
			ln.Close()
			return err
		}
		defer os.Remove(p.DaemonAddr())
		handler = daemonAuthMiddleware(token, handler)
	} else {
		os.Remove(sock)
		ln, err = net.Listen("unix", sock)
		if err != nil {
			return err
		}
		os.Chmod(sock, 0o600)
		defer os.Remove(sock)
	}

	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	srv.daemonCtx = serveCtx
	srv.initCreatePipelines()
	httpSrv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return serveCtx }}
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.Serve(ln) }()
	go func() {
		srv.recoverClusters(serveCtx)
		if srv.AtLogin && serveCtx.Err() == nil {
			srv.autostartVMs()
		}
	}()
	go srv.watchQEMU(serveCtx.Done())
	go srv.runAdmissionLoop(serveCtx)
	go srv.runMihomoUpdates(serveCtx)
	go srv.runPower(serveCtx)
	go func() {
		// an upgrade keeps the login task it had; one from before
		// autostart starts no VMs
		if done, err := RefreshLoginService(p); err != nil {
			log.Printf("login service: %v", err)
		} else if done {
			log.Printf("login service updated to start the autostart VMs")
		}
	}()
	wsMountsDone := make(chan struct{})
	go func() {
		srv.workspaceMounts().run(serveCtx, 5*time.Second)
		close(wsMountsDone)
	}()

	select {
	case <-sigCh:
	case <-shutdownCh:
	case err := <-errCh:
		return err
	}

	cancelServe()
	srv.waitCreatePipelines(10 * time.Second)
	<-wsMountsDone
	log.Println("daemon shutting down: stopping VMs")
	srv.StopAllVMs()
	// Release the singleton lock before closing the health socket: CLI
	// restart spawns the next daemon as soon as health goes dark.
	runLock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		_ = httpSrv.Close()
	}
	ln.Close()
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, classifyError(code, err))
}
