package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// handleAutostartSet turns a user VM's autostart on or off.
func (s *Server) handleAutostartSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("bad request: %v", err))
		return
	}
	spec, err := s.getSpec(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	if spec.Role == "gateway" {
		writeErr(w, 400, fmt.Errorf("%s is a gateway: it starts with the VMs that need it", spec.Name))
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
	if spec.Autostart != req.On {
		spec.Autostart = req.On
		if err := spec.Save(s.P); err != nil {
			writeErr(w, 500, err)
			return
		}
		s.cacheSpec(spec)
	}
	writeJSON(w, 200, map[string]any{"vm": spec.Name, "autostart": spec.Autostart})
}

// handleAutostartRun starts the VMs set to start at login, as `pvm
// daemon start --at-login` asks once the daemon is up.
func (s *Server) handleAutostartRun(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"starting": s.autostartVMs()})
}

// autostartVMs starts every stopped VM with autostart in the background,
// in eco until it is ready so that it stays out of the way of a login,
// pre-warms stopped cluster gateways in eco when user VMs exist, and
// returns the user VM names being started.
func (s *Server) autostartVMs() []string {
	specs, err := vm.ListAll(s.P)
	if err != nil {
		log.Printf("autostart: %v", err)
	}
	names := []string{}
	clusters := map[int]bool{}
	for _, sp := range specs {
		if sp.Role == "gateway" {
			continue
		}
		if sp.ClusterID > 0 {
			clusters[sp.ClusterID] = true
		}
		if !sp.Autostart {
			continue
		}
		if st, err := s.instance(sp).Running(); err != nil || st != nil {
			continue
		}
		names = append(names, sp.Name)
		go s.autostartVM(sp.Name)
	}
	if s.Clusters != nil {
		for cid := range clusters {
			s.prewarmWG.Add(1)
			go func(id int) {
				defer s.prewarmWG.Done()
				s.prewarmClusterEco(id)
			}(cid)
		}
	}
	return names
}

func (s *Server) prewarmClusterEco(clusterID int) {
	if _, _, err := s.ensureClusterWithMode(clusterID, true); err != nil && !qemu.IsUnusable(err) {
		log.Printf("autostart: prewarm cluster %d gateway: %v", clusterID, err)
	}
}

func (s *Server) autostartVM(name string) {
	lock := qemu.LockVM(name)
	lock.Lock()
	defer lock.Unlock()
	spec, err := vm.Load(s.P, name)
	if err != nil || !spec.Autostart {
		return
	}
	if st, err := s.instance(spec).Running(); err != nil || st != nil {
		return
	}
	log.Printf("autostart: starting %s", name)
	s.powerEcoBoot(name)
	s.resetStages(name)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	inst, man, err := s.startVM(ctx, spec)
	if err != nil {
		log.Printf("autostart %s: %v", name, err)
		s.stage(name, "failed", fmt.Sprintf("autostart failed: %v; run `pvm start %s`", err, name))
		return
	}
	if man != nil {
		if err := s.finishRestore(spec, inst); err != nil {
			log.Printf("autostart %s: %v", name, err)
			s.stage(name, "failed", fmt.Sprintf("autostart failed: %v; run `pvm start %s`", err, name))
			return
		}
	}
	if spec.IdentityReset {
		s.maybeIdentityReset(spec)
	} else {
		s.ensureAgentAsync(spec)
	}
}
