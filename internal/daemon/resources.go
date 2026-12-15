package daemon

import (
	"context"
	"encoding/json"
	"log"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

const guestMemProbeScript = `import json
mem = {}
for line in open("/proc/meminfo"):
    k, v = line.split(":", 1)
    mem[k] = int(v.strip().split()[0]) * 1024
psi_some = 0.0
try:
    for line in open("/proc/pressure/memory"):
        if line.startswith("some "):
            for f in line.split():
                if f.startswith("avg10="):
                    psi_some = float(f.split("=")[1])
except FileNotFoundError:
    pass
oom = 0
for line in open("/proc/vmstat"):
    if line.startswith("oom_kill "):
        oom = int(line.split()[1])
print(json.dumps({
    "available": mem.get("MemAvailable", 0),
    "psi_some": psi_some,
    "oom_kills": oom,
    "boot_id": open("/proc/sys/kernel/random/boot_id").read().strip(),
}))
`

type balloonSample struct {
	Available uint64  `json:"available"`
	PSISome   float64 `json:"psi_some"`
	OOMKills  uint64  `json:"oom_kills"`
	BootID    string  `json:"boot_id"`
	ProbeOK   bool    `json:"-"`
}

const (
	balloonBaseInterval = 5 * time.Second
	balloonMaxInterval  = 30 * time.Second
)

type balloonState struct {
	current   uint64
	limit     uint64
	min       uint64
	bootID    string
	lastOOM   uint64
	idleSince time.Time
}

func newBalloonState(limit uint64) *balloonState {
	minBytes := uint64(512) << 20
	if limit/4 > minBytes {
		minBytes = limit / 4
	}
	return &balloonState{current: limit, limit: limit, min: minBytes}
}

// decideBalloon grows aggressively under guest memory pressure or probe
// failure, and reclaims idle memory slowly (1/4 per step, at most every 30s).
func decideBalloon(now time.Time, s *balloonState, in balloonSample) uint64 {
	if !in.ProbeOK {
		s.idleSince = time.Time{}
		s.current = s.limit
		return s.current
	}
	if in.BootID != "" && in.BootID != s.bootID {
		s.bootID = in.BootID
		s.lastOOM = in.OOMKills
		s.idleSince = time.Time{}
		s.current = s.limit
		return s.current
	}
	if in.OOMKills > s.lastOOM {
		s.lastOOM = in.OOMKills
		s.idleSince = time.Time{}
		s.current = s.limit
		return s.current
	}
	s.lastOOM = in.OOMKills
	const step = uint64(256) << 20
	pressured := in.PSISome >= 1.0 || in.Available < s.current*15/100
	if pressured {
		s.idleSince = time.Time{}
		grow := s.current / 2
		if grow < step {
			grow = step
		}
		next := s.current + grow
		if next > s.limit || next < s.current {
			next = s.limit
		}
		s.current = next
		return s.current
	}
	idle := in.PSISome == 0 && in.Available > s.current*60/100 && s.current > s.min
	if !idle {
		s.idleSince = time.Time{}
		return s.current
	}
	if s.idleSince.IsZero() {
		s.idleSince = now
		return s.current
	}
	if now.Sub(s.idleSince) < 30*time.Second {
		return s.current
	}
	s.idleSince = now
	excess := s.current - s.min
	shrink := excess / 4
	if shrink < step && excess >= step {
		shrink = step
	}
	if shrink > excess {
		shrink = excess
	}
	s.current -= shrink
	return s.current
}

// balloonCalm reports whether a probe saw nothing that needs fast
// follow-up: the target stayed where it was applied, the guest has no
// memory pressure and no new OOM kills, did not reboot, and answered.
func balloonCalm(prevBoot string, prevOOM uint64, s *balloonState, in balloonSample, targetChanged bool) bool {
	if !in.ProbeOK || targetChanged {
		return false
	}
	if in.BootID != "" && in.BootID != prevBoot {
		return false
	}
	if in.OOMKills > prevOOM {
		return false
	}
	return in.PSISome < 1.0 && in.Available >= s.current*15/100
}

// nextBalloonInterval backs off from 5s up to 30s while the guest stays
// calm, so idle VMs do not fork a probe in the guest every 5s. Any change
// or probe failure returns to 5s; eco mode stays at 30s.
func nextBalloonInterval(cur time.Duration, eco, calm bool) time.Duration {
	if eco {
		return balloonMaxInterval
	}
	if !calm {
		return balloonBaseInterval
	}
	if cur < balloonBaseInterval {
		return balloonBaseInterval
	}
	next := cur * 2
	if next > balloonMaxInterval {
		next = balloonMaxInterval
	}
	return next
}

func (s *Server) watchBalloon(spec *vm.Spec, seq uint64) {
	if !spec.Balloon || spec.Role != "user" {
		return
	}
	// QEMU on Windows gives guest pages back only on a build that declares
	// ram_discard, which is also the only one started with free page
	// reporting on (qemu.balloonDevice)
	if runtime.GOOS == "windows" && !s.balloonReturnsMemory(spec) {
		return
	}
	go func() {
		limit := uint64(spec.MemMB) << 20
		st := newBalloonState(limit)
		applied := limit
		interval := balloonBaseInterval
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for range timer.C {
			if s.currentWatchSeq(spec.Name) != seq {
				return
			}
			if running, err := s.instance(spec).Running(); err != nil || running == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			out, code, err := s.runGuestCapture(ctx, spec.Name, []string{"python3", "-c", guestMemProbeScript}, "", 8)
			cancel()
			sample := balloonSample{}
			if err == nil && code == 0 && json.Unmarshal([]byte(strings.TrimSpace(out)), &sample) == nil {
				sample.ProbeOK = true
			}
			prevBoot, prevOOM := st.bootID, st.lastOOM
			target := decideBalloon(time.Now(), st, sample)
			targetChanged := target != applied
			if targetChanged {
				// QEMU serves one QMP client at a time; share the VM lock with
				// power scheduling and lifecycle operations, skipping this tick
				// if the VM is busy.
				lock := qemu.LockVM(spec.Name)
				if lock.TryLock() {
					q, err := qemu.DialQMP(s.P.QMPSock(spec.Name))
					if err == nil {
						err = q.SetBalloonTarget(target)
						q.Close()
					}
					lock.Unlock()
					if err != nil {
						log.Printf("vm %s: balloon target %s MiB failed: %v", spec.Name, strconv.FormatUint(target>>20, 10), err)
					} else {
						applied = target
					}
				}
			}
			eco := false
			if p := s.powerInfo(spec.Name); p != nil && p.Mode == qemu.PowerEco {
				eco = true
			}
			interval = nextBalloonInterval(interval, eco, balloonCalm(prevBoot, prevOOM, st, sample, targetChanged))
			timer.Reset(interval)
		}
	}()
}

// balloonReturnsMemory reports whether spec's running QEMU was started with
// free page reporting, which it is only where it can discard the pages.
func (s *Server) balloonReturnsMemory(spec *vm.Spec) bool {
	st, err := s.instance(spec).Running()
	if err != nil || st == nil {
		return false
	}
	for _, a := range st.Args {
		if strings.HasPrefix(a, "virtio-balloon-pci,") && strings.Contains(a, "free-page-reporting=on") {
			return true
		}
	}
	return false
}
