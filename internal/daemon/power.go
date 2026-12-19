package daemon

import (
	"context"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// The power controller schedules each running VM's qemu by load on
// Windows: an idle VM runs in eco (efficiency cores, power throttling,
// qemu's 1 ms timer resolution ignored), a busy one in perf (performance
// cores, no throttling). Measured in docs/design/qemu.md: eco takes an
// idle VM's qemu from about a quarter of a core to under a tenth.
const (
	powerTick = time.Second
	// a VM is busy at this many vCPUs of guest work, for powerBusyTicks
	// samples in a row, and idle below half of it for powerIdleFor
	powerBusyLoad  = 0.5
	powerBusyTicks = 2
	powerIdleFor   = 60 * time.Second
	// holds keep a VM in perf for a while after something the load does
	// not show yet: an app or desktop opened, a command run, typing
	holdApp   = 120 * time.Second
	holdExec  = 30 * time.Second
	holdInput = 30 * time.Second
	holdStart = 60 * time.Second // after the VM is ready
	// a VM started at login stays in eco until ready, at most this long
	ecoBootMax = 10 * time.Minute
)

// Reasons for a VM's mode, as `pvm ls` and pvm Desktop show them.
const (
	reasonOff     = "off"     // power: off in config.yaml
	reasonIdle    = "idle"    // little guest work
	reasonBusy    = "busy"    // guest work above the threshold
	reasonApp     = "app"     // an app or desktop was opened
	reasonExec    = "exec"    // a command was run through the agent
	reasonInput   = "input"   // typing or pointer in a stream
	reasonStart   = "start"   // started by hand, until ready and a minute
	reasonLogin   = "login"   // started at login, eco until ready
	reasonUnknown = "pending" // the vCPU threads are not known yet
)

// powerVM is the controller's state of one VM, kept across its starts.
type powerVM struct {
	// the qemu instance the rest describes
	pid     int
	started time.Time
	tids    []int
	cpus    int

	lastCPU time.Duration
	lastAt  time.Time
	load    float64

	mode    qemu.PowerMode
	since   time.Time
	reason  string
	applied qemu.PowerMode
	err     string

	busyTicks int
	idleSince time.Time

	holdUntil  time.Time
	holdWhy    string
	startHold  bool // perf until ready, then holdStart
	ecoBoot    bool // eco until ready (login)
	ecoBootEnd time.Time
}

type powerHost struct {
	mu    sync.Mutex
	vms   map[string]*powerVM
	cores qemu.HostCores
	auto  bool
}

// powerView is a running VM's mode in the VM list.
type powerView struct {
	Mode   qemu.PowerMode `json:"mode"`
	Since  time.Time      `json:"since"`
	Reason string         `json:"reason"`
	// Load is the guest's work, in vCPUs busy.
	Load  float64 `json:"load"`
	Error string  `json:"error,omitempty"`
}

func (p *powerHost) vm(name string) *powerVM {
	if p.vms == nil {
		p.vms = map[string]*powerVM{}
	}
	v := p.vms[name]
	if v == nil {
		v = &powerVM{}
		p.vms[name] = v
	}
	return v
}

// powerHold keeps name in perf for d from now, unless a longer hold runs.
func (s *Server) powerHold(name string, d time.Duration, why string) {
	if !qemu.PowerSupported() {
		return
	}
	p := &s.power
	p.mu.Lock()
	v := p.vm(name)
	if until := time.Now().Add(d); until.After(v.holdUntil) {
		v.holdUntil, v.holdWhy = until, why
	}
	p.mu.Unlock()
}

// powerStartHold marks a VM started by hand: perf until ready and a minute.
func (s *Server) powerStartHold(name string) {
	p := &s.power
	p.mu.Lock()
	v := p.vm(name)
	v.startHold, v.ecoBoot = true, false
	p.mu.Unlock()
}

// powerEcoBoot marks a VM started at login: eco until ready.
func (s *Server) powerEcoBoot(name string) {
	p := &s.power
	p.mu.Lock()
	v := p.vm(name)
	v.ecoBoot, v.ecoBootEnd, v.startHold = true, time.Now().Add(ecoBootMax), false
	p.mu.Unlock()
}

func (s *Server) isPowerEcoBoot(name string) bool {
	p := &s.power
	p.mu.Lock()
	defer p.mu.Unlock()
	v := p.vms[name]
	return v != nil && v.ecoBoot && time.Now().Before(v.ecoBootEnd)
}

func (s *Server) vmPowerReady(sp *vm.Spec) bool {
	if sp == nil {
		return false
	}
	if sp.Role == "gateway" {
		if sp.ClusterID == 0 {
			return true
		}
		return s.isGatewayAgentReady(sp.ClusterID)
	}
	return s.vmReady(sp.Name)
}

// seedPowerThreads records vCPU thread IDs obtained while the caller holds the
// VM lock (for example during parallel cold boot), so the next powerStep tick
// applies eco/perf core placement immediately instead of waiting for LockVM.
func (s *Server) seedPowerThreads(name string, st *qemu.RunState, cpus int, tids []int) {
	if !qemu.PowerSupported() || st == nil || len(tids) == 0 {
		return
	}
	now := time.Now()
	s.power.mu.Lock()
	v := s.power.vm(name)
	if v.pid != st.PID || !v.started.Equal(st.Started) {
		v.pid, v.started, v.cpus = st.PID, st.Started, cpus
		v.applied, v.lastAt, v.load, v.busyTicks, v.idleSince, v.err = "", time.Time{}, 0, 0, time.Time{}, ""
		v.mode, v.since, v.reason = "", now, reasonUnknown
	}
	v.tids = append([]int(nil), tids...)
	s.power.mu.Unlock()
}

// decidePower picks v's mode from its load sample and holds. It updates
// v's counters but not v.mode.
func decidePower(v *powerVM, now time.Time, auto, ready bool) (qemu.PowerMode, string) {
	if !auto {
		return qemu.PowerFull, reasonOff
	}
	busyAt := min(powerBusyLoad, 0.4*float64(max(v.cpus, 1)))
	if v.load >= busyAt {
		v.busyTicks++
	} else {
		v.busyTicks = 0
	}
	if v.load < busyAt/2 {
		if v.idleSince.IsZero() {
			v.idleSince = now
		}
	} else {
		v.idleSince = time.Time{}
	}
	if v.ecoBoot {
		if !ready && now.Before(v.ecoBootEnd) {
			return qemu.PowerEco, reasonLogin
		}
		v.ecoBoot = false
		v.idleSince = now
	}
	if v.startHold {
		if !ready {
			return qemu.PowerPerf, reasonStart
		}
		v.startHold = false
		if until := now.Add(holdStart); until.After(v.holdUntil) {
			v.holdUntil, v.holdWhy = until, reasonStart
		}
	}
	if now.Before(v.holdUntil) {
		if v.busyTicks >= powerBusyTicks {
			return qemu.PowerPerf, reasonBusy
		}
		return qemu.PowerPerf, v.holdWhy
	}
	if v.mode == qemu.PowerPerf {
		if !v.idleSince.IsZero() && now.Sub(v.idleSince) >= powerIdleFor {
			return qemu.PowerEco, reasonIdle
		}
		if v.reason == reasonBusy || v.busyTicks > 0 {
			return qemu.PowerPerf, reasonBusy
		}
		// a hold ended: stay until a minute of idle, as after work
		return qemu.PowerPerf, v.reason
	}
	if v.busyTicks >= powerBusyTicks {
		return qemu.PowerPerf, reasonBusy
	}
	return qemu.PowerEco, reasonIdle
}

func (s *Server) runPower(ctx context.Context) {
	if !qemu.PowerSupported() {
		return
	}
	cores, err := qemu.HostCPUs()
	if err != nil {
		log.Printf("power: cannot read the host's cores (%v); VMs are throttled but not moved between cores", err)
	}
	s.power.mu.Lock()
	s.power.cores = cores
	s.power.mu.Unlock()
	if cores.Hybrid() {
		log.Printf("power: %d performance and %d efficiency logical processors", len(cores.Perf), len(cores.Eff))
	}
	t := time.NewTicker(powerTick)
	defer t.Stop()
	for i := 0; ; i++ {
		if i%5 == 0 {
			auto := true
			if cfg, err := config.Load(s.P.ConfigFile()); err == nil {
				auto = cfg.PowerAuto()
			}
			s.power.mu.Lock()
			s.power.auto = auto
			s.power.mu.Unlock()
		}
		s.powerStep(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// powerStep samples every running VM once and applies mode changes.
func (s *Server) powerStep(now time.Time) {
	specs, _ := vm.ListAll(s.P)
	type change struct {
		name    string
		pid     int
		started string
		tids    []int
		mode    qemu.PowerMode
		cores   qemu.HostCores
	}
	var changes []change
	awake := false
	seen := map[string]bool{}
	for _, sp := range specs {
		st, err := s.instance(sp).Running()
		if err != nil || st == nil {
			continue
		}
		seen[sp.Name] = true
		ready := s.vmPowerReady(sp)
		s.power.mu.Lock()
		v := s.power.vm(sp.Name)
		if v.pid != st.PID || !v.started.Equal(st.Started) {
			v.pid, v.started, v.tids, v.cpus = st.PID, st.Started, nil, sp.CPUs
			v.applied, v.lastAt, v.load, v.busyTicks, v.idleSince, v.err = "", time.Time{}, 0, 0, time.Time{}, ""
			v.mode, v.since, v.reason = "", now, reasonUnknown
		}
		needTIDs := v.tids == nil && now.Sub(st.Started) > 3*time.Second
		s.power.mu.Unlock()
		var tids []int
		if needTIDs {
			tids = s.vcpuThreads(sp.Name)
		}
		s.power.mu.Lock()
		if tids != nil {
			v.tids = tids
		}
		if v.tids != nil {
			if cpu, err := qemu.ThreadsCPUTime(v.tids); err == nil {
				if !v.lastAt.IsZero() {
					v.load = float64(cpu-v.lastCPU) / float64(now.Sub(v.lastAt))
				}
				v.lastCPU, v.lastAt = cpu, now
			} else {
				// the threads are gone or replaced; look them up again
				v.tids = nil
			}
		}
		mode, why := decidePower(v, now, s.power.auto, ready)
		if mode != v.mode {
			if v.mode != "" && v.reason != reasonUnknown {
				log.Printf("power: vm %s %s -> %s (%s, %.2f vCPUs)", sp.Name, v.mode, mode, why, v.load)
			}
			v.mode, v.since = mode, now
		}
		v.reason = why
		if v.applied != mode || (tids != nil && len(tids) > 0) {
			changes = append(changes, change{sp.Name, v.pid, st.Ident.Started, v.tids, mode, s.power.cores})
			v.applied = mode
		}
		if sp.Role != "gateway" && mode != qemu.PowerEco {
			awake = true
		}
		s.power.mu.Unlock()
	}
	s.power.mu.Lock()
	for name, v := range s.power.vms {
		if !seen[name] {
			// a stopped VM keeps only its holds for its next start
			v.pid, v.tids, v.applied, v.mode, v.reason = 0, nil, "", "", ""
		}
	}
	s.power.mu.Unlock()
	for _, c := range changes {
		err := qemu.ApplyPower(c.pid, c.started, c.tids, c.mode, c.cores)
		s.power.mu.Lock()
		v := s.power.vm(c.name)
		if err != nil {
			if v.err != err.Error() {
				log.Printf("power: vm %s: %v", c.name, err)
			}
			v.err = err.Error()
		} else {
			v.err = ""
		}
		s.power.mu.Unlock()
	}
	s.setKeepAwake(awake)
}

// vcpuThreads asks qemu for the vCPU thread ids, nil when it cannot now.
// qemu's QMP socket serves one client at a time, and a start or a
// snapshot restore holds the VM's lock while it uses it, so the lookup
// waits for a free lock and is tried again at the next tick.
func (s *Server) vcpuThreads(name string) []int {
	lock := qemu.LockVM(name)
	if !lock.TryLock() {
		return nil
	}
	defer lock.Unlock()
	q, err := qemu.DialQMP(s.P.QMPSock(name))
	if err != nil {
		return nil
	}
	defer q.Close()
	tids, err := q.VCPUThreads()
	if err != nil {
		return nil
	}
	return tids
}

// powerInfo is name's mode for the VM list, nil when not scheduled.
func (s *Server) powerInfo(name string) *powerView {
	if !qemu.PowerSupported() {
		return nil
	}
	s.power.mu.Lock()
	defer s.power.mu.Unlock()
	v := s.power.vms[name]
	if v == nil || v.pid == 0 || v.mode == "" {
		return nil
	}
	return &powerView{Mode: v.mode, Since: v.since, Reason: v.reason, Load: v.load, Error: v.err}
}

// inputConn reports a stream's host-to-guest traffic as input: typing in
// pvm ssh, or typing and moving the pointer in a VM window, which the
// VM's load shows too late. It keeps the VM in perf for holdInput.
type inputConn struct {
	net.Conn
	s       *Server
	vm      string
	min     int // bytes in a window that count as input
	after   time.Time
	winFrom time.Time
	n       int
}

// watchInput wraps conn, the host side of a stream to target in vm, when
// target is interactive. ssh's own handshake is left out; an Xpra or VNC
// client exchanges a little traffic while idle, so only more than that
// counts.
func (s *Server) watchInput(vm, target string, conn net.Conn) net.Conn {
	if !qemu.PowerSupported() {
		return conn
	}
	c := &inputConn{Conn: conn, s: s, vm: vm, min: 512, after: time.Now()}
	switch {
	case target == "tcp:22":
		c.min, c.after = 1, time.Now().Add(5*time.Second)
	case strings.HasPrefix(target, "xpra:"), strings.HasPrefix(target, "xpradesk:"), target == "novnc":
	default:
		return conn
	}
	return c
}

func (c *inputConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		now := time.Now()
		if now.Sub(c.winFrom) > 2*time.Second {
			c.winFrom, c.n = now, 0
		}
		c.n += n
		if c.n >= c.min && now.After(c.after) {
			c.s.powerHold(c.vm, holdInput, reasonInput)
			// once per window is enough
			c.n = -1 << 30
		}
	}
	return n, err
}

func (c *inputConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}
