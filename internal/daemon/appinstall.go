package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/agent"
	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// appInstallTimeout bounds one catalog install script. With the HTTP
// client's 20 minute limit on a whole response, a client sends one id per
// request and prepares a window app through apps/prepare first.
var appInstallTimeout = 15 * time.Minute

// catalogApp looks up a catalog app; tests replace it.
var catalogApp = apps.Get

// catalogAppFor returns the catalog app that prog starts.
func catalogAppFor(prog string) (string, bool) {
	for _, a := range apps.List() {
		if f := strings.Fields(a.Start); len(f) > 0 && f[0] == path.Base(prog) {
			return a.ID, true
		}
	}
	return "", false
}

// catalogProbe prints "HAVE <id>" for each catalog app whose start
// command the VM has, however it was installed: by `pvm app install`,
// with the image, or by hand. It runs as the VM user over plain ssh,
// whose PATH lacks ~/.local/bin, where vendor installers such as Claude
// Code's and Codex's put their command.
func catalogProbe(list []apps.App) string {
	var b strings.Builder
	b.WriteString(`PATH="$HOME/.local/bin:$PATH"; `)
	for _, a := range list {
		f := strings.Fields(a.Start)
		if len(f) == 0 {
			continue
		}
		fmt.Fprintf(&b, "command -v %s >/dev/null 2>&1 && echo HAVE %s; ", shellQuote(f[0]), shellQuote(a.ID))
	}
	b.WriteString("true")
	return b.String()
}

// catalogFound reads the output of catalogProbe, sorted by id.
func catalogFound(out string) []string {
	found := []string{}
	for _, l := range strings.Split(out, "\n") {
		if id, ok := strings.CutPrefix(strings.TrimSpace(l), "HAVE "); ok && apps.ValidID(id) && !slices.Contains(found, id) {
			found = append(found, id)
		}
	}
	slices.Sort(found)
	return found
}

func (s *Server) handleAppCatalog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, apps.List())
}

// appInstallFrame is one line of the install stream. App names the app a
// line of output or a state change belongs to. The last frame has Done,
// the apps this call installed, and Error when one failed.
type appInstallFrame struct {
	App       string   `json:"app,omitempty"`
	Out       string   `json:"out,omitempty"`
	State     string   `json:"state,omitempty"` // installing or installed
	Done      bool     `json:"done,omitempty"`
	Installed []string `json:"installed,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// handleAppInstall installs catalog apps in the VM one after another and
// records each in the VM's app state as it succeeds. The first failure
// ends the run; apps installed before it stay recorded.
func (s *Server) handleAppInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("bad request: %v", err))
		return
	}
	if len(req.IDs) == 0 {
		writeErr(w, 400, fmt.Errorf("give at least one app id"))
		return
	}
	var list []apps.App
	for _, id := range req.IDs {
		a, ok := catalogApp(id)
		if !ok {
			writeErr(w, 400, fmt.Errorf("unknown app %q; see `pvm app catalog`", id))
			return
		}
		if !slices.ContainsFunc(list, func(b apps.App) bool { return b.ID == id }) {
			list = append(list, a)
		}
	}
	spec, ok := s.appVM(w, r.PathValue("name"))
	if !ok {
		return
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
		skipPrepare := r.URL.Query().Get("skip_prepare") == "1"
		s.handleAppInstallEvents(r.Context(), spec, ac, list, skipPrepare, func(ev progress.Event) {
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
			rc.Flush()
		}
	}
	var installed []string
	for i, a := range list {
		send(appInstallFrame{App: a.ID, State: "installing"})
		err := s.installCatalogApp(r.Context(), spec, ac, a, func(l string) {
			if strings.HasPrefix(l, "[pvm:") {
				return
			}
			send(appInstallFrame{App: a.ID, Out: l})
		})
		if err != nil {
			msg := fmt.Sprintf("install %s in %s: %v", a.ID, spec.Name, err)
			if rest := list[i+1:]; len(rest) > 0 {
				var ids []string
				for _, b := range rest {
					ids = append(ids, b.ID)
				}
				msg += "; not attempted: " + strings.Join(ids, ", ")
			}
			send(appInstallFrame{Done: true, Installed: installed, Error: msg})
			return
		}
		installed = append(installed, a.ID)
		send(appInstallFrame{App: a.ID, State: "installed"})
	}
	send(appInstallFrame{Done: true, Installed: installed})
}

func (s *Server) handleAppInstallEvents(ctx context.Context, spec *vm.Spec, ac *agent.Client, list []apps.App, skipPrepare bool, emit func(progress.Event)) {
	job := s.startJob("app_install", spec.Name)
	needXpra := false
	if !skipPrepare {
		for _, a := range list {
			if a.Window {
				needXpra = true
				break
			}
		}
	}
	var specs []progress.StepSpec
	if needXpra {
		specs = append(specs, progress.StepSpec{ID: "xpra", Label: "Xpra app support", HistoryKey: "app_install:xpra"})
	}
	for _, a := range list {
		label := a.Name
		if label == "" {
			label = a.ID
		}
		specs = append(specs, progress.StepSpec{ID: a.ID, Label: label})
	}
	tr := progress.NewTracker("app_install", spec.Name, specs, s.stepHistory(), func(ev progress.Event) {
		s.publishJobEvent(job.ID, ev)
		emit(ev)
	})
	tr.SetJobID(job.ID)
	for _, a := range list {
		tr.SetNested(a.ID, apps.Steps(a.ID))
	}

	if needXpra {
		tr.Start("xpra", "checking app support")
		pctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		lock := s.appLock(spec.Name)
		lock.Lock()
		installedXpra, err := s.prepareAppSupport(pctx, spec, func(l string) {
			if !strings.HasPrefix(l, "[pvm:") {
				tr.Log("xpra", l)
			}
		})
		lock.Unlock()
		cancel()
		if err != nil {
			tr.Fail("xpra", progress.ErrInfo{Code: "app_prepare_failed", Message: err.Error(), FailedStep: "xpra"})
			s.finishJob(job.ID, err)
			return
		}
		if installedXpra {
			tr.Done("xpra", "installed", true)
		} else {
			tr.Done("xpra", "already installed", false)
		}
	}

	var installed []string
	for i, a := range list {
		tr.Start(a.ID, "")
		appSteps := apps.Steps(a.ID)
		curSub := ""
		if len(appSteps) > 0 {
			curSub = appSteps[0].ID
			tr.Start(a.ID+"/"+curSub, "")
		}
		outFn := func(l string) {
			if sub, ok := strings.CutPrefix(l, "[pvm:step] "); ok {
				sub = strings.TrimSpace(sub)
				if curSub != "" && curSub != sub {
					tr.Done(a.ID+"/"+curSub, "", true)
				}
				curSub = sub
				tr.Start(a.ID+"/"+sub, "")
				return
			}
			if sub, ok := strings.CutPrefix(l, "[pvm:skip] "); ok {
				sub = strings.TrimSpace(sub)
				tr.Skip(a.ID+"/"+sub, "already installed")
				if curSub == sub {
					curSub = ""
				}
				return
			}
			stepPath := a.ID
			if curSub != "" {
				stepPath = a.ID + "/" + curSub
			}
			tr.Log(stepPath, l)
		}
		err := s.installCatalogAppScript(ctx, spec, ac, a, outFn)
		if err != nil {
			msg := fmt.Sprintf("install %s in %s: %v", a.ID, spec.Name, err)
			if rest := list[i+1:]; len(rest) > 0 {
				var ids []string
				for _, b := range rest {
					ids = append(ids, b.ID)
				}
				msg += "; not attempted: " + strings.Join(ids, ", ")
			}
			failPath := a.ID
			if curSub != "" {
				failPath = a.ID + "/" + curSub
			}
			tr.Fail(failPath, progress.ErrInfo{Code: "app_install_failed", Message: msg, FailedStep: failPath})
			s.finishJob(job.ID, errors.New(msg))
			return
		}
		if curSub != "" {
			tr.Done(a.ID+"/"+curSub, "", true)
		}
		tr.Done(a.ID, "installed", false)
		installed = append(installed, a.ID)
	}
	tr.Complete("completed", map[string]any{"vm": spec.Name, "installed": installed})
	s.finishJob(job.ID, nil)
}

// installCatalogApp runs a's script as root through the guest agent and
// records the app. A window app gets Xpra first. The VM's app lock is
// held for the Xpra step and the record only, not while the script runs.
func (s *Server) installCatalogApp(ctx context.Context, spec *vm.Spec, ac *agent.Client, a apps.App, out func(string)) error {
	lock := s.appLock(spec.Name)
	if a.Window {
		pctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		lock.Lock()
		_, err := s.prepareAppSupport(pctx, spec, out)
		lock.Unlock()
		cancel()
		if err != nil {
			return err
		}
	}
	return s.installCatalogAppScript(ctx, spec, ac, a, out)
}

func (s *Server) installCatalogAppScript(ctx context.Context, spec *vm.Spec, ac *agent.Client, a apps.App, out func(string)) error {
	lock := s.appLock(spec.Name)
	sctx, cancel := context.WithTimeout(ctx, appInstallTimeout)
	defer cancel()
	stdout, stderr := lineWriter(out), lineWriter(out)
	// The guest's own limit only backs up the daemon's, which reports the
	// timeout. spec.User is a validated name and travels as one argument.
	res, err := ac.ExecStreamContext(sctx, []string{"env", "PVM_USER=" + spec.User, "bash", "-s"}, strings.NewReader(image.SnapContentFunc+a.Script), int(appInstallTimeout/time.Second)+60, func(f *agent.Frame) {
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
		// Once dispatched, the script may have run even when no frame
		// arrives. Never replay it after a transport failure.
		return fmt.Errorf("result unknown; the script was not run again: %w", err)
	case res.ExitCode != 0:
		return fmt.Errorf("the install script failed with exit status %d", res.ExitCode)
	}
	lock.Lock()
	defer lock.Unlock()
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		return err
	}
	if slices.Contains(st.Installed, a.ID) {
		return nil
	}
	st.Installed = append(st.Installed, a.ID)
	slices.Sort(st.Installed)
	return s.saveAppState(spec.Name, st)
}
