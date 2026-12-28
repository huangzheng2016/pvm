package daemon

import (
	"fmt"
	"log"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// qemuSelect caches resolved builds. The daemon never resolves QEMU at
// startup and never exits for want of it: it resolves at each use, so
// `pvm qemu use|install` takes effect at the next start. A result is
// reused for two seconds unless qemu.json changes; detecting the
// accelerator happens once per binary.
type qemuSelect struct {
	mu     sync.Mutex
	stamp  string
	byID   map[string]qemuResolved
	accels map[string]qemu.Accel
}

type qemuResolved struct {
	at    time.Time
	tc    *qemu.Toolchain
	accel qemu.Accel
	err   error
}

func (s *Server) stateStamp() string {
	fi, err := os.Stat(s.P.QEMUState())
	if err != nil {
		return "none"
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

// qemu returns the default build and its accelerator, or why there is none.
// A server built with a fixed toolchain (tests) always returns that one.
func (s *Server) qemu() (*qemu.Toolchain, qemu.Accel, error) { return s.qemuBuild("") }

// qemuFor returns the build a VM runs on: the one it is pinned to, or the
// default. A pinned build that is missing or failing is an error naming
// the ways out; pvm never falls back to another build.
func (s *Server) qemuFor(spec *vm.Spec) (*qemu.Toolchain, qemu.Accel, error) {
	tc, accel, err := s.qemuBuild(spec.QEMUBuild)
	if err != nil && spec.QEMUBuild != "" {
		return nil, "", &qemu.UnusableError{Msg: fmt.Sprintf("%s is pinned to QEMU %s: %v; fix that build, or follow the default: pvm qemu use default --vm %s", spec.Name, spec.QEMUBuild, err, spec.Name)}
	}
	return tc, accel, err
}

// qemuBuild resolves a registered build by id, or the default for "".
func (s *Server) qemuBuild(id string) (*qemu.Toolchain, qemu.Accel, error) {
	if s.TC != nil {
		return s.TC, s.Accel, nil
	}
	q := &s.qsel
	q.mu.Lock()
	defer q.mu.Unlock()
	stamp := s.stateStamp()
	if stamp != q.stamp || q.byID == nil {
		q.stamp, q.byID = stamp, map[string]qemuResolved{}
	}
	if r, ok := q.byID[id]; ok && time.Since(r.at) < 2*time.Second {
		return r.tc, r.accel, r.err
	}
	tc, err := s.resolveBuild(id)
	r := qemuResolved{at: time.Now(), tc: tc, err: err}
	if err == nil {
		if q.accels == nil {
			q.accels = map[string]qemu.Accel{}
		}
		key := tc.System + "@" + tc.Build.SystemSHA256
		accel, ok := q.accels[key]
		if !ok {
			accel = qemu.Detect(tc, runtime.GOOS)
			q.accels[key] = accel
			log.Printf("qemu: using %s (%s), accel %s", tc.Build.Label(), tc.System, accel)
		}
		r.accel = accel
	}
	q.byID[id] = r
	return r.tc, r.accel, r.err
}

func (s *Server) resolveBuild(id string) (*qemu.Toolchain, error) {
	if id == "" {
		return qemu.Resolve(s.P)
	}
	st, err := qemu.LoadState(s.P)
	if err != nil {
		return nil, &qemu.UnusableError{Msg: err.Error()}
	}
	return qemu.ResolveBuild(s.P, st, id)
}

// cpuProfile is the CPU profile a VM gets on tc: PerfVM under WHPX on a
// build validated for it, except for gateways, which only forward
// traffic. It reads config.yaml at each start, so perfvm: off takes
// effect at the next start of every VM.
func (s *Server) cpuProfile(spec *vm.Spec, tc *qemu.Toolchain, accel qemu.Accel) (qemu.CPUProfile, error) {
	allowed := spec.Role != "gateway"
	if allowed && accel == qemu.AccelWHPX && tc.Declares[qemu.DeclareWHPXAVX] {
		cfg, err := config.Load(s.P.ConfigFile())
		if err != nil {
			return qemu.CPUProfile{}, fmt.Errorf("read %s for perfvm: %w", s.P.ConfigFile(), err)
		}
		allowed = cfg.PerfVMAllowed()
	}
	return qemu.Profile(accel, tc, allowed), nil
}

// validBuildID reports whether id can name a registered build.
func validBuildID(id string) bool { return id == qemu.OfficialID || qemu.ValidTag(id) }

// checkVirglRequest refuses a virgl GPU on a build that does not declare
// virgl or was not probed to have it on this host; pvm never starts
// the VM without the GPU it asked for.
func checkVirglRequest(want bool, tc *qemu.Toolchain) error {
	if !want || tc.HasVirgl() {
		return nil
	}
	label := "this QEMU"
	if tc.Build != nil {
		label = tc.Build.Label()
	}
	return fmt.Errorf("%s has no virgl GPU validated by this pvm; use a build that has one (pvm qemu ls), or turn virgl off: pvm qemu use --vm <vm> --no-virgl", label)
}

// checkVirglImage refuses enabling virgl on an image whose TigerVNC is
// older than 1.14 and lacks DRI3 -rendernode support.
func checkVirglImage(want bool, imageSpec string) error {
	if !want || imageSpec == "" || image.SupportsVirgl(imageSpec) {
		return nil
	}
	return fmt.Errorf("image %s does not support the virgl GPU (its TigerVNC is older than 1.14 and lacks DRI3 -rendernode; Ubuntu 26.04 and Debian 13 have it); omit --virgl or create the VM from ubuntu:26.04 or debian:13", imageSpec)
}

// qemuProblem is why VMs cannot start now, or "".
func (s *Server) qemuProblem() string {
	if _, _, err := s.qemu(); err != nil {
		return err.Error()
	}
	return ""
}

// qemuInUse reports whether a running VM executes QEMU from dir. Builds
// and older runtime folders are never moved or removed under a VM.
func (s *Server) qemuInUse(dir string) bool { return qemu.InUse(s.P, dir) }

// watchQEMU notices a changed qemu.json and retries the clusters blocked
// for want of QEMU.
func (s *Server) watchQEMU(stop <-chan struct{}) {
	last := s.qemuWatchStamp()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		cur := s.qemuWatchStamp()
		if cur == last {
			continue
		}
		last = cur
		if s.hasBlockedClusters() {
			log.Printf("qemu: selection changed; recovering blocked clusters")
			s.recoverClusters()
		}
	}
}

func (s *Server) qemuWatchStamp() string { return s.stateStamp() }

// resetGatewayVars gives an arm64 gateway blank UEFI variables before it
// cold-boots. A gateway that once failed to boot (on an M1 Mac its 64 root
// ports used to exceed the 16 PCI buses QEMU's virt machine has there)
// keeps only the UEFI shell as its boot entry and drops into the shell on
// every later boot. Its variables hold nothing else worth keeping: the
// firmware boots the disk's default loader from blank variables.
func (s *Server) resetGatewayVars(spec *vm.Spec) {
	if spec.Role != "gateway" || native.Arch != "arm64" {
		return
	}
	path := spec.Vars(s.P)
	if _, err := os.Stat(path); err != nil {
		return
	}
	if err := fsutil.AtomicWrite(path, make([]byte, 64<<20), 0o600); err != nil {
		log.Printf("gateway %s: reset UEFI variables: %v", spec.Name, err)
	}
}
