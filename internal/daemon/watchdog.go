package daemon

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

type stallInput struct {
	SSHReady        bool
	ConsoleProgress bool
	CPUPercent      float64
	Attempts        int
	StallTicks      int
}

type stallAction int

const (
	stallContinue stallAction = iota
	stallRestart
	stallWarn
)

// Require two quiet ticks: the progress baseline becomes meaningful one
// interval after the deadline, and firmware/initramfs handoffs are normal.
// Slow-but-progressing TCG boots and repeated stalls must not be restarted.
func decideStall(in stallInput) stallAction {
	if in.SSHReady || in.ConsoleProgress || in.CPUPercent < 95 {
		return stallContinue
	}
	if in.StallTicks < 2 {
		return stallContinue
	}
	if in.Attempts < 1 {
		return stallRestart
	}
	return stallWarn
}

func (s *Server) nextWatchSeq(name string) uint64 {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.watchSeq == nil {
		s.watchSeq = map[string]uint64{}
	}
	s.watchSeq[name]++
	return s.watchSeq[name]
}

func (s *Server) currentWatchSeq(name string) uint64 {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	return s.watchSeq[name]
}

// A newer start supersedes older watchers.
func (s *Server) watchVM(spec *vm.Spec) {
	seq := s.nextWatchSeq(spec.Name)
	go s.watchVMLoop(spec, seq)
	s.watchBalloon(spec, seq)
}

func (s *Server) watchVMLoop(spec *vm.Spec, seq uint64) {
	threshold := 90 * time.Second
	if spec.Role == "gateway" {
		threshold = 180 * time.Second
	}
	deadline := time.Now().Add(threshold)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	var lastConsoleSize = consoleSize(s.P.VMDir(spec.Name) + "/console.log")
	var cpuHist cpuInterval
	attempts := 0
	stallTicks := 0
	for range ticker.C {
		if s.currentWatchSeq(spec.Name) != seq {
			return
		}
		inst := s.instance(spec)
		st, err := inst.Running()
		if err != nil || st == nil {
			return
		}
		cpu, cpuOK := 0.0, false
		if secs, err := procCPUTime(st.PID); err == nil {
			cpu, cpuOK = cpuHist.sample(st.PID, st.Ident.Started, secs, time.Now())
		}
		size := consoleSize(s.P.VMDir(spec.Name) + "/console.log")
		progress := lastConsoleSize >= 0 && size > lastConsoleSize
		if lastConsoleSize > 0 && size >= 0 && size < lastConsoleSize {
			// Rotated or truncated between ticks: reset the baseline rather
			// than treating a smaller file as a silent, stalled boot.
			progress = size > 0
		}
		lastConsoleSize = size
		if time.Now().Before(deadline) {
			continue
		}
		if s.vmReady(spec.Name) {
			return
		}
		if _, err := s.sshRun(spec, "true"); err == nil {
			return
		}
		if progress {
			stallTicks = 0
			continue
		}
		if !cpuOK {
			continue
		}
		if cpu < 95 {
			stallTicks = 0
		} else {
			stallTicks++
		}
		action := decideStall(stallInput{
			SSHReady: false, ConsoleProgress: false, CPUPercent: cpu, Attempts: attempts, StallTicks: stallTicks,
		})
		switch action {
		case stallRestart:
			log.Printf("vm %s: possible UEFI boot stall (cpu %.0f%%, no console progress); restarting once", spec.Name, cpu)
			if err := s.restartStalledVM(spec); err != nil {
				log.Printf("vm %s: restart after boot stall failed: %v", spec.Name, err)
				return
			}
			attempts++
			stallTicks = 0
			deadline = time.Now().Add(threshold)
			lastConsoleSize = consoleSize(s.P.VMDir(spec.Name) + "/console.log")
			cpuHist = cpuInterval{}
		case stallWarn:
			log.Printf("vm %s: boot still stalled after one restart (cpu %.0f%%); giving up", spec.Name, cpu)
			return
		}
	}
}

func (s *Server) restartStalledVM(spec *vm.Spec) error {
	lock := qemu.LockVM(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	if err := s.instance(spec).Stop(); err != nil {
		return err
	}
	s.refreshSockets(spec)
	return s.instance(spec).Start()
}

func consoleSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return fi.Size()
}

// cpuInterval measures CPU usage between watchdog ticks. ps's %cpu is a
// lifetime average, so a VM that blocked after a busy initramfs still reads
// near 100% for minutes; only a busy interval indicates a spinning boot stall.
type cpuInterval struct {
	pid     int
	started string
	cpuSecs float64
	wall    time.Time
	valid   bool
}

func (c *cpuInterval) sample(pid int, started string, cpuSecs float64, now time.Time) (float64, bool) {
	if !c.valid || c.pid != pid || c.started != started {
		*c = cpuInterval{pid: pid, started: started, cpuSecs: cpuSecs, wall: now, valid: true}
		return 0, false
	}
	dCPU := cpuSecs - c.cpuSecs
	dWall := now.Sub(c.wall).Seconds()
	c.cpuSecs = cpuSecs
	c.wall = now
	if dWall <= 0 || dCPU < 0 {
		return 0, false
	}
	return dCPU / dWall * 100, true
}

// procCPUTime returns cumulative user+system CPU seconds across all threads
// of pid.
func procCPUTime(pid int) (float64, error) {
	if pid <= 0 {
		return 0, errors.New("invalid pid")
	}
	switch runtime.GOOS {
	case "windows":
		return 0, errors.New("process cpu sampling unsupported on windows")
	case "linux":
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return 0, err
		}
		return parseLinuxProcCPUTime(string(stat))
	default:
		cmd := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "time=")
		cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
		fsutil.ConfigureHiddenCmd(cmd)
		out, err := cmd.Output()
		if err != nil {
			return 0, err
		}
		return parseCPUTime(string(out))
	}
}

// Linux reports utime and stime in USER_HZ units, which is 100 on every
// architecture pvm supports.
const linuxClockTicks = 100

func parseLinuxProcCPUTime(stat string) (float64, error) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, fmt.Errorf("unparsable /proc stat")
	}
	// fields[0] is stat field 3 (state); utime is field 14 and stime field 15.
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 13 {
		return 0, fmt.Errorf("unparsable /proc stat")
	}
	utime, err := strconv.ParseUint(fields[11], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unparsable /proc stat utime: %w", err)
	}
	stime, err := strconv.ParseUint(fields[12], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unparsable /proc stat stime: %w", err)
	}
	return float64(utime+stime) / linuxClockTicks, nil
}

// parseCPUTime parses ps time= output: [[dd-]hh:]mm:ss[.cc] or mm:ss[.cc].
func parseCPUTime(out string) (float64, error) {
	s := strings.TrimSpace(out)
	if s == "" {
		return 0, errors.New("empty cpu time")
	}
	var total float64
	if days, rest, ok := strings.Cut(s, "-"); ok {
		v, err := strconv.ParseFloat(days, 64)
		if err != nil || v < 0 {
			return 0, fmt.Errorf("parse cpu time %q", out)
		}
		total = v * 86400
		s = rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("parse cpu time %q", out)
	}
	mult := 1.0
	for i := len(parts) - 1; i >= 0; i-- {
		v, err := strconv.ParseFloat(parts[i], 64)
		if err != nil || v < 0 {
			return 0, fmt.Errorf("parse cpu time %q", out)
		}
		total += v * mult
		mult *= 60
	}
	return total, nil
}
