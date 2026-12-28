package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// vmQEMURequest changes the build a VM runs on and its virgl GPU. Build
// is a pvm-qemu tag, "official", or "default" to follow the default
// build; empty keeps the current pin. A nil Virgl keeps the setting.
type vmQEMURequest struct {
	Build string `json:"build,omitempty"`
	Virgl *bool  `json:"virgl,omitempty"`
}

// handleVMQEMU pins a stopped VM to a build, or back to the default, and
// sets its virgl GPU; the build decides whether it is a PerfVM. The new kernel args are applied at
// its next start.
// vm.json is written under qemu.lock, so pvm qemu rm never removes a build
// that a VM was just pinned to.
func (s *Server) handleVMQEMU(w http.ResponseWriter, r *http.Request) {
	spec, err := s.getSpec(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	var req vmQEMURequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.Build == "" && req.Virgl == nil {
		writeErr(w, 400, fmt.Errorf("nothing to change: give a build (a tag, official or default) or --virgl/--no-virgl"))
		return
	}
	if req.Build != "" && req.Build != "default" && !validBuildID(req.Build) {
		writeErr(w, 400, fmt.Errorf("invalid QEMU build %q (want a pvm-qemu tag, official or default)", req.Build))
		return
	}
	lock := qemu.LockVM(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	spec, err = vm.Load(s.P, spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	st, err := s.instance(spec).Running()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	running := st != nil
	// a running VM schedules a virgl change for its next cold start; a build
	// changes only while it is stopped
	if running && (req.Build != "" || req.Virgl == nil) {
		writeErr(w, 409, fmt.Errorf("vm %s is running; stop it first (`pvm stop %s`)", spec.Name, spec.Name))
		return
	}
	next := *spec
	switch req.Build {
	case "":
	case "default":
		next.QEMUBuild = ""
	default:
		next.QEMUBuild = req.Build
	}
	if req.Virgl != nil && !running {
		next.Virgl = *req.Virgl
		next.VirglNext = false
		next.VirglOffNext = false
	}
	if next.Virgl && next.Role == "gateway" {
		writeErr(w, 409, fmt.Errorf("gateway %s has no display; it only forwards traffic", spec.Name))
		return
	}
	if req.Virgl != nil && *req.Virgl && spec.Role == "gateway" {
		writeErr(w, 409, fmt.Errorf("gateway %s has no display; it only forwards traffic", spec.Name))
		return
	}
	tc, accel, err := s.qemuFor(&next)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	wantVirgl := next.Virgl
	if running && req.Virgl != nil {
		wantVirgl = *req.Virgl
	}
	if wantVirgl {
		if err := checkVirglRequest(true, tc); err != nil {
			if req.Virgl == nil {
				err = fmt.Errorf("%w; or add --no-virgl", err)
			}
			writeErr(w, 409, err)
			return
		}
		if req.Virgl != nil && *req.Virgl {
			if err := checkVirglImage(true, next.Image); err != nil {
				writeErr(w, 409, err)
				return
			}
		}
	}
	if !running {
		if err := s.checkSnapshotPin(spec, &next, tc); err != nil {
			writeErr(w, 409, err)
			return
		}
	}
	prof, err := s.cpuProfile(&next, tc, accel)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if running {
		want := *req.Virgl
		next.Virgl = spec.Virgl
		switch {
		case want == spec.Virgl:
			next.VirglNext, next.VirglOffNext = false, false
		case want:
			next.VirglNext, next.VirglOffNext = true, false
		default:
			next.VirglNext, next.VirglOffNext = false, true
		}
	}
	if err := qemu.LockState(s.P, func() error {
		if next.QEMUBuild != "" {
			st, err := qemu.LoadState(s.P)
			if err != nil {
				return err
			}
			if st.Find(next.QEMUBuild) == nil {
				return fmt.Errorf("QEMU build %s was removed meanwhile; see pvm qemu ls", next.QEMUBuild)
			}
		}
		return next.Save(s.P)
	}); err != nil {
		writeErr(w, 500, fmt.Errorf("save %s spec: %w", spec.Name, err))
		return
	}
	s.cacheSpec(&next)
	log.Printf("vm %s: QEMU build %s, PerfVM %v, virgl %v", spec.Name, buildLabel(next.QEMUBuild), prof.PerfVM, next.Virgl)
	// A gateway pinned to a failing build blocks its cluster; moving it
	// to a usable build unblocks it without waiting for qemu.json to change.
	if next.Role == "gateway" && s.hasBlockedClusters() {
		go s.recoverClusters()
	}
	writeJSON(w, 200, map[string]any{
		"vm":               next.Name,
		"qemu_build":       next.QEMUBuild,
		"build":            buildString(tc),
		"virgl":            next.Virgl,
		"virgl_next":       next.VirglNext,
		"virgl_off_next":   next.VirglOffNext,
		"running":          running,
		"perfvm":           prof.PerfVM,
		"no_perfvm":        noPerfVMReason(&next, tc, accel, prof),
		"kernel_args":      next.KernelArgs,
		"want_kernel_args": prof.KernelArgs(),
	})
}

// checkSnapshotPin refuses a change while an unconsumed RAM snapshot
// would no longer restore: it restores only into the build and CPU
// arguments that wrote it.
func (s *Server) checkSnapshotPin(cur, next *vm.Spec, tc *qemu.Toolchain) error {
	m, err := qemu.LoadManifest(s.P.VMDir(cur.Name))
	if errors.Is(err, qemu.ErrNoSnapshot) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.Consumed {
		return nil
	}
	if m.QEMUBuild != nil && tc.Build != nil && !m.QEMUBuild.Same(tc.Build) {
		return fmt.Errorf("vm %s has a RAM snapshot taken with %s, which restores only into that build; restore it first (pvm start %s) or drop it (pvm snapshot rm %s)", cur.Name, m.QEMUBuild, cur.Name, cur.Name)
	}
	if next.Virgl && !cur.Virgl {
		return fmt.Errorf("vm %s has a RAM snapshot, and a VM with a virgl GPU has none (QEMU cannot save its GPU state); restore it first (pvm start %s) or drop it (pvm snapshot rm %s)", cur.Name, cur.Name, cur.Name)
	}
	return nil
}

func buildString(tc *qemu.Toolchain) string {
	if tc.Build == nil {
		return tc.System
	}
	return tc.Build.String()
}

func buildLabel(id string) string {
	if id == "" {
		return "default"
	}
	return id
}

// noPerfVMReason says why a VM under WHPX runs the compatible CPU, or is
// empty for a PerfVM and on other accelerators, which have the host's CPU.
func noPerfVMReason(spec *vm.Spec, tc *qemu.Toolchain, accel qemu.Accel, prof qemu.CPUProfile) string {
	switch {
	case accel != qemu.AccelWHPX || prof.PerfVM:
		return ""
	case spec.Role == "gateway":
		return "gateways only forward traffic"
	case !tc.Declares[qemu.DeclareWHPXAVX]:
		return "its QEMU build is not validated for PerfVM (see pvm qemu ls)"
	default:
		return "config.yaml sets perfvm: off"
	}
}

// applyVirglNext applies a virgl toggle requested while the VM ran, at
// a cold start. A RAM snapshot taken since restores with its previous GPU
// layout, so the request waits for the cold start after it. The caller
// holds the VM's lock.
func (s *Server) applyVirglNext(spec *vm.Spec) error {
	if !spec.VirglNext && !spec.VirglOffNext {
		return nil
	}
	if m, err := qemu.LoadManifest(s.P.VMDir(spec.Name)); err == nil && !m.Consumed {
		log.Printf("vm %s: restoring its RAM snapshot; the virgl GPU change waits for the next cold start", spec.Name)
		return nil
	}
	if spec.VirglOffNext {
		spec.Virgl, spec.VirglNext, spec.VirglOffNext = false, false, false
		if err := spec.Save(s.P); err != nil {
			return err
		}
		s.cacheSpec(spec)
		log.Printf("vm %s: virgl GPU off from this start", spec.Name)
		return nil
	}
	tc, _, err := s.qemuFor(spec)
	if err != nil {
		return err
	}
	if err := checkVirglRequest(true, tc); err != nil {
		return fmt.Errorf("%s asked for the virgl GPU: %w", spec.Name, err)
	}
	spec.Virgl, spec.VirglNext, spec.VirglOffNext = true, false, false
	if err := spec.Save(s.P); err != nil {
		return err
	}
	s.cacheSpec(spec)
	log.Printf("vm %s: virgl GPU on from this start", spec.Name)
	return nil
}
