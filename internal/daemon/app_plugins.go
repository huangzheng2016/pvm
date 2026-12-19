package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/agent"
	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/hostegress"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func (s *Server) appStoreWithVia(ctx context.Context, via string) (*apps.Store, func(), error) {
	store := s.appStore()
	via = strings.TrimSpace(via)
	if via == "" || s == nil || s.P == nil {
		return store, func() {}, nil
	}
	router, err := hostegress.Open(ctx, s.P, via)
	if err != nil {
		return nil, nil, fmt.Errorf("open exit %q: %w", via, err)
	}
	store.HTTP = router.HTTPClient(2 * time.Minute)
	return store, router.Close, nil
}

func (s *Server) handleAppSourceList(w http.ResponseWriter, r *http.Request) {
	list, err := s.appStore().Sources()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) handleAppSourceAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		URL       string `json:"url"`
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("bad request: %v", err))
		return
	}
	src, err := s.appStore().AddSource(req.Name, req.URL, req.PublicKey)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	s.notifyState("app_source")
	writeJSON(w, 201, src)
}

func (s *Server) handleAppSourceRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.appStore().RemoveSource(name); err != nil {
		code := 400
		if strings.Contains(err.Error(), "not found") {
			code = 404
		}
		writeErr(w, code, err)
		return
	}
	s.notifyState("app_source")
	writeJSON(w, 200, map[string]any{"removed": name})
}

func (s *Server) handleAppSourceSync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Via  string `json:"via"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	store, cleanup, err := s.appStoreWithVia(r.Context(), req.Via)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	defer cleanup()
	sources, err := store.SyncSource(r.Context(), strings.TrimSpace(req.Name))
	s.notifyState("app_source_sync")
	if err != nil {
		code := 502
		if strings.Contains(err.Error(), "not found") {
			code = 404
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sources": sources})
}

func (s *Server) handleAppPluginList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.appStore().Plugins())
}

func (s *Server) handleAppPluginInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target        string `json:"target"`
		PublicKey     string `json:"public_key"`
		AllowUnsigned bool   `json:"allow_unsigned"`
		Override      bool   `json:"override"`
		Via           string `json:"via"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("bad request: %v", err))
		return
	}
	store, cleanup, err := s.appStoreWithVia(r.Context(), req.Via)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	defer cleanup()
	info, err := store.InstallPlugin(r.Context(), req.Target, req.PublicKey, req.AllowUnsigned, req.Override)
	if err != nil {
		code := 400
		if strings.Contains(err.Error(), "pass --override") {
			code = 409
		}
		writeErr(w, code, err)
		return
	}
	s.notifyState("app_plugin_install")
	writeJSON(w, 200, info)
}

func (s *Server) handleAppPluginRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.appStore().RemovePlugin(id); err != nil {
		code := 400
		if strings.Contains(err.Error(), "not installed") {
			code = 404
		} else if strings.Contains(err.Error(), "built-in") {
			code = 409
		}
		writeErr(w, code, err)
		return
	}
	s.notifyState("app_plugin_remove")
	writeJSON(w, 200, map[string]any{"removed": id})
}

func (s *Server) handleVMInstalledApps(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	spec, err := vm.Load(s.P, name)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	_, installed, err := s.listApps(r.Context(), spec)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, s.appStore().VMInstalledStatus(spec.Name, installed))
}

func (s *Server) handleAppUpgrade(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("bad request: %v", err))
		return
	}
	spec, ok := s.appVM(w, r.PathValue("name"))
	if !ok {
		return
	}
	ids := req.IDs
	if req.All {
		st, err := s.loadAppState(spec.Name)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		seen := map[string]bool{}
		for _, id := range st.Installed {
			seen[id] = true
		}
		for id := range s.appStore().LoadVMReceipts(spec.Name) {
			seen[id] = true
		}
		ids = ids[:0]
		for id := range seen {
			ids = append(ids, id)
		}
		slices.Sort(ids)
	}
	if len(ids) == 0 {
		writeErr(w, 400, fmt.Errorf("no installed apps to upgrade in %s", spec.Name))
		return
	}
	var list []apps.App
	for _, id := range ids {
		a, found := s.lookupCatalogApp(id)
		if !found && s.P != nil {
			if upscript, ok := s.appStore().LoadVMReceiptScript(spec.Name, id, "upgrade.sh"); ok {
				a = apps.App{ID: id, Name: id, UpgradeScript: upscript}
				if rec, rerr := s.appStore().LoadVMReceipt(spec.Name, id); rerr == nil {
					a.Name = rec.Name
					a.Origin = rec.Origin
					a.Version = rec.PluginVersion
					a.Window = rec.Window
					a.Start = rec.Start
					a.CheckCmd = rec.CheckCmd
					a.VersionCmd = rec.VersionCmd
				}
				found = true
			}
		}
		if !found {
			writeErr(w, 400, fmt.Errorf("unknown app %q; see `pvm app catalog`", id))
			return
		}
		if !slices.ContainsFunc(list, func(b apps.App) bool { return b.ID == id }) {
			list = append(list, a)
		}
	}

	v, _ := s.apps.installs.LoadOrStore(spec.Name, &sync.Mutex{})
	installs := v.(*sync.Mutex)
	installs.Lock()
	defer installs.Unlock()

	ac, err := s.agentClientContext(r.Context(), spec.Name)
	if err != nil {
		writeErr(w, 502, fmt.Errorf("agent of %s: %w", spec.Name, err))
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	var mu sync.Mutex

	if r.URL.Query().Get("events") == "1" {
		s.handleAppUpgradeEvents(r.Context(), spec, ac, list, func(ev progress.Event) {
			mu.Lock()
			defer mu.Unlock()
			if enc.Encode(ev) == nil {
				_ = rc.Flush()
			}
		})
		return
	}

	send := func(f appInstallFrame) {
		mu.Lock()
		defer mu.Unlock()
		if enc.Encode(f) == nil {
			_ = rc.Flush()
		}
	}
	var upgraded []string
	for i, a := range list {
		send(appInstallFrame{App: a.ID, State: "upgrading"})
		err := s.upgradeCatalogAppScript(r.Context(), spec, ac, a, func(l string) {
			if strings.HasPrefix(l, "[pvm:") {
				return
			}
			send(appInstallFrame{App: a.ID, Out: l})
		})
		if err != nil {
			msg := fmt.Sprintf("upgrade %s in %s: %v", a.ID, spec.Name, err)
			if rest := list[i+1:]; len(rest) > 0 {
				var restIDs []string
				for _, b := range rest {
					restIDs = append(restIDs, b.ID)
				}
				msg += "; not attempted: " + strings.Join(restIDs, ", ")
			}
			send(appInstallFrame{Done: true, Installed: upgraded, Error: msg})
			return
		}
		upgraded = append(upgraded, a.ID)
		send(appInstallFrame{App: a.ID, State: "upgraded"})
	}
	send(appInstallFrame{Done: true, Installed: upgraded})
}

func (s *Server) handleAppUpgradeEvents(ctx context.Context, spec *vm.Spec, ac *agent.Client, list []apps.App, emit func(progress.Event)) {
	job := s.startJob("app_upgrade", spec.Name)
	var specs []progress.StepSpec
	for _, a := range list {
		label := a.Name
		if label == "" {
			label = a.ID
		}
		specs = append(specs, progress.StepSpec{ID: a.ID, Label: label})
	}
	tr := progress.NewTracker("app_upgrade", spec.Name, specs, s.stepHistory(), func(ev progress.Event) {
		s.publishJobEvent(job.ID, ev)
		emit(ev)
	})
	tr.SetJobID(job.ID)

	var upgraded []string
	for i, a := range list {
		tr.Start(a.ID, "upgrading")
		err := s.upgradeCatalogAppScript(ctx, spec, ac, a, func(l string) {
			if strings.HasPrefix(l, "[pvm:") {
				return
			}
			tr.Log(a.ID, l)
		})
		if err != nil {
			msg := fmt.Sprintf("upgrade %s in %s: %v", a.ID, spec.Name, err)
			if rest := list[i+1:]; len(rest) > 0 {
				var restIDs []string
				for _, b := range rest {
					restIDs = append(restIDs, b.ID)
				}
				msg += "; not attempted: " + strings.Join(restIDs, ", ")
			}
			tr.Fail(a.ID, progress.ErrInfo{Code: "app_upgrade_failed", Message: msg, FailedStep: a.ID})
			s.finishJob(job.ID, errors.New(msg))
			return
		}
		tr.Done(a.ID, "upgraded", false)
		upgraded = append(upgraded, a.ID)
	}
	tr.Complete("completed", map[string]any{"vm": spec.Name, "upgraded": upgraded})
	s.finishJob(job.ID, nil)
}

func (s *Server) upgradeCatalogAppScript(ctx context.Context, spec *vm.Spec, ac *agent.Client, a apps.App, out func(string)) error {
	if catalogApp == nil && s.P != nil && !a.Installed && a.UpgradeScript == "" {
		if resolved, err := s.appStore().EnsureInstalled(ctx, a.ID); err == nil {
			a = resolved
		}
	}
	if err := checkPluginCompat(spec, a); err != nil {
		return err
	}
	script := a.UpgradeScript
	if script == "" && s.P != nil {
		if cached, ok := s.appStore().LoadVMReceiptScript(spec.Name, a.ID, "upgrade.sh"); ok {
			script = cached
		}
	}
	if script == "" {
		script = a.Script
	}
	if strings.TrimSpace(script) == "" {
		return fmt.Errorf("app %s has no upgrade or install script", a.ID)
	}

	sctx, cancel := context.WithTimeout(ctx, appInstallTimeout)
	defer cancel()
	guestFiles, cleanupFiles, err := uploadPluginFiles(sctx, ac, a.FilesDir)
	if err != nil {
		return err
	}
	defer cleanupFiles()

	argv := []string{"env", "PVM_USER=" + spec.User}
	if guestFiles != "" {
		argv = append(argv, "PVM_PLUGIN_FILES="+guestFiles)
	}
	argv = append(argv, "bash", "-s")

	stdout, stderr := lineWriter(out), lineWriter(out)
	res, err := ac.ExecStreamContext(sctx, argv, strings.NewReader(image.SnapContentFunc+script), int(appInstallTimeout/time.Second)+60, func(f *agent.Frame) {
		data, derr := base64.StdEncoding.DecodeString(f.DataB64)
		if derr != nil {
			return
		}
		switch f.Stream {
		case agent.StreamStdout:
			stdout.Write(data)
		case agent.StreamStderr:
			stderr.Write(data)
		}
	})
	stdout.Close()
	stderr.Close()
	switch {
	case err != nil && ctx.Err() == nil && errors.Is(sctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("timed out after %s", appInstallTimeout)
	case err != nil:
		return fmt.Errorf("result unknown; the upgrade script was not run again: %w", err)
	case res.ExitCode != 0:
		return fmt.Errorf("the upgrade script failed with exit status %d", res.ExitCode)
	}

	appVer := ""
	if catalogApp == nil && s.P != nil {
		appVer = probeGuestAppVersion(ctx, spec, ac, a.VersionCmd)
	}
	lock := s.appLock(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	if catalogApp == nil && s.P != nil {
		_ = s.appStore().SaveVMReceipt(spec.Name, a, appVer)
	}
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		return err
	}
	if !slices.Contains(st.Installed, a.ID) {
		st.Installed = append(st.Installed, a.ID)
		slices.Sort(st.Installed)
		if err := s.saveAppState(spec.Name, st); err != nil {
			return err
		}
	}
	s.notifyState("app_upgrade")
	return nil
}
