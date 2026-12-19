package daemon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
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
var catalogApp func(string) (apps.App, bool)

func (s *Server) appStore() *apps.Store {
	if s == nil {
		return apps.NewStore(nil)
	}
	return apps.NewStore(s.P)
}

func (s *Server) lookupCatalogApp(id string) (apps.App, bool) {
	if catalogApp != nil {
		return catalogApp(id)
	}
	if s != nil && s.P != nil {
		return s.appStore().Get(id)
	}
	return apps.Get(id)
}

func (s *Server) listCatalogApps() []apps.App {
	if s != nil && s.P != nil {
		return s.appStore().Catalog()
	}
	return apps.List()
}

// catalogAppFor returns the built-in catalog app that prog starts.
func catalogAppFor(prog string) (string, bool) {
	for _, a := range apps.List() {
		if f := strings.Fields(a.Start); len(f) > 0 && f[0] == path.Base(prog) {
			return a.ID, true
		}
	}
	return "", false
}

// catalogAppFor returns the catalog or plugin app that prog starts.
func (s *Server) catalogAppFor(prog string) (string, bool) {
	for _, a := range s.listCatalogApps() {
		if f := strings.Fields(a.Start); len(f) > 0 && f[0] == path.Base(prog) {
			return a.ID, true
		}
	}
	return "", false
}

// catalogProbe prints "HAVE <id>" for each catalog app whose check or start
// command the VM has, however it was installed: by `pvm app install`,
// with the image, or by hand. It runs as the VM user over plain ssh,
// whose PATH lacks ~/.local/bin, where vendor installers such as Claude
// Code's and Codex's put their command.
func catalogProbe(list []apps.App) string {
	var b strings.Builder
	b.WriteString(`PATH="$HOME/.local/bin:$PATH"; `)
	for _, a := range list {
		if strings.TrimSpace(a.CheckCmd) != "" {
			fmt.Fprintf(&b, "(%s) >/dev/null 2>&1 && echo HAVE %s; ", a.CheckCmd, shellQuote(a.ID))
			continue
		}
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
	list := s.listCatalogApps()
	out := make([]apps.CatalogEntry, len(list))
	for i, a := range list {
		out[i] = a.CatalogEntry()
	}
	writeJSON(w, 200, out)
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
		a, ok := s.lookupCatalogApp(id)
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
		tr.SetNested(a.ID, a.ProgressSteps())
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
		appSteps := a.ProgressSteps()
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

func checkPluginCompat(spec *vm.Spec, a apps.App) error {
	if len(a.Distros) > 0 && spec.Image != "" {
		distro := spec.Image
		if d, _, ok := strings.Cut(distro, ":"); ok {
			distro = d
		}
		if !slices.Contains(a.Distros, distro) {
			return fmt.Errorf("app %s does not support distro %q (supports: %s)", a.ID, distro, strings.Join(a.Distros, ", "))
		}
	}
	if len(a.Arches) > 0 {
		if !slices.Contains(a.Arches, runtime.GOARCH) {
			return fmt.Errorf("app %s does not support architecture %q (supports: %s)", a.ID, runtime.GOARCH, strings.Join(a.Arches, ", "))
		}
	}
	return nil
}

func uploadPluginFiles(ctx context.Context, ac *agent.Client, filesDir string) (string, func(), error) {
	if filesDir == "" {
		return "", func() {}, nil
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	err := filepath.WalkDir(filesDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || p == filesDir {
			return werr
		}
		rel, err := filepath.Rel(filesDir, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return tw.WriteHeader(&tar.Header{
				Name:     filepath.ToSlash(rel) + "/",
				Mode:     0o755,
				Typeflag: tar.TypeDir,
			})
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:     filepath.ToSlash(rel),
			Mode:     int64(info.Mode().Perm()),
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		return "", func() {}, err
	}
	if err := tw.Close(); err != nil {
		return "", func() {}, err
	}
	if err := gz.Close(); err != nil {
		return "", func() {}, err
	}
	var outBuf bytes.Buffer
	res, err := ac.ExecStreamContext(ctx, []string{"bash", "-c", `d=$(mktemp -d /tmp/pvm-plugin-files.XXXXXX) && chmod 700 "$d" && tar -xzf - -C "$d" && printf '%s\n' "$d"`}, bytes.NewReader(buf.Bytes()), 60, func(f *agent.Frame) {
		if f.Stream == agent.StreamStdout {
			if data, derr := base64.StdEncoding.DecodeString(f.DataB64); derr == nil {
				outBuf.Write(data)
			}
		}
	})
	if err != nil || res.ExitCode != 0 {
		return "", func() {}, fmt.Errorf("upload plugin files: %v (exit %d)", err, res.ExitCode)
	}
	guestDir := strings.TrimSpace(outBuf.String())
	if !strings.HasPrefix(guestDir, "/tmp/pvm-plugin-files.") {
		return "", func() {}, fmt.Errorf("unexpected plugin files dir %q", guestDir)
	}
	cleanup := func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = ac.ExecStreamContext(cctx, []string{"rm", "-rf", "--", guestDir}, nil, 30, nil)
	}
	return guestDir, cleanup, nil
}

func probeGuestAppVersion(ctx context.Context, spec *vm.Spec, ac *agent.Client, versionCmd string) string {
	if strings.TrimSpace(versionCmd) == "" {
		return ""
	}
	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var outBuf bytes.Buffer
	res, err := ac.ExecStreamContext(vctx, []string{"env", "PVM_USER=" + spec.User, "bash", "-c", versionCmd}, nil, 15, func(f *agent.Frame) {
		if f.Stream == agent.StreamStdout {
			if data, derr := base64.StdEncoding.DecodeString(f.DataB64); derr == nil {
				outBuf.Write(data)
			}
		}
	})
	if err != nil || res == nil || res.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(outBuf.String())
}

func (s *Server) installCatalogAppScript(ctx context.Context, spec *vm.Spec, ac *agent.Client, a apps.App, out func(string)) error {
	if catalogApp == nil && s.P != nil && !a.Installed {
		resolved, err := s.appStore().EnsureInstalled(ctx, a.ID)
		if err != nil {
			return err
		}
		a = resolved
	}
	if err := checkPluginCompat(spec, a); err != nil {
		return err
	}
	lock := s.appLock(spec.Name)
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
	// The guest's own limit only backs up the daemon's, which reports the
	// timeout. spec.User is a validated name and travels as one argument.
	res, err := ac.ExecStreamContext(sctx, argv, strings.NewReader(image.SnapContentFunc+a.Script), int(appInstallTimeout/time.Second)+60, func(f *agent.Frame) {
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
	appVer := ""
	if catalogApp == nil && s.P != nil {
		appVer = probeGuestAppVersion(ctx, spec, ac, a.VersionCmd)
	}
	lock.Lock()
	defer lock.Unlock()
	if catalogApp == nil && s.P != nil {
		_ = s.appStore().SaveVMReceipt(spec.Name, a, appVer)
	}
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		return err
	}
	if slices.Contains(st.Installed, a.ID) {
		return nil
	}
	st.Installed = append(st.Installed, a.ID)
	slices.Sort(st.Installed)
	if err := s.saveAppState(spec.Name, st); err != nil {
		return err
	}
	s.notifyState("app_install")
	return nil
}

// handleAppUninstall removes catalog apps in the VM one after another and
// clears each from the VM's recorded installed list.
func (s *Server) handleAppUninstall(w http.ResponseWriter, r *http.Request) {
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
	spec, ok := s.appVM(w, r.PathValue("name"))
	if !ok {
		return
	}
	var list []apps.App
	for _, id := range req.IDs {
		a, found := s.lookupCatalogApp(id)
		if !found && s.P != nil {
			if unscript, ok := s.appStore().LoadVMReceiptScript(spec.Name, id, "uninstall.sh"); ok {
				a = apps.App{ID: id, UninstallScript: unscript}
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
	send := func(f appInstallFrame) {
		mu.Lock()
		defer mu.Unlock()
		if enc.Encode(f) == nil {
			_ = rc.Flush()
		}
	}
	var removed []string
	for i, a := range list {
		send(appInstallFrame{App: a.ID, State: "uninstalling"})
		err := s.uninstallCatalogAppScript(r.Context(), spec, ac, a, func(l string) {
			if strings.HasPrefix(l, "[pvm:") {
				return
			}
			send(appInstallFrame{App: a.ID, Out: l})
		})
		if err != nil {
			msg := fmt.Sprintf("uninstall %s in %s: %v", a.ID, spec.Name, err)
			if rest := list[i+1:]; len(rest) > 0 {
				var ids []string
				for _, b := range rest {
					ids = append(ids, b.ID)
				}
				msg += "; not attempted: " + strings.Join(ids, ", ")
			}
			send(appInstallFrame{Done: true, Installed: removed, Error: msg})
			return
		}
		removed = append(removed, a.ID)
		send(appInstallFrame{App: a.ID, State: "uninstalled"})
	}
	send(appInstallFrame{Done: true, Installed: removed})
}

func (s *Server) uninstallCatalogAppScript(ctx context.Context, spec *vm.Spec, ac *agent.Client, a apps.App, out func(string)) error {
	if catalogApp == nil && s.P != nil && a.UninstallScript == "" {
		if unscript, ok := s.appStore().LoadVMReceiptScript(spec.Name, a.ID, "uninstall.sh"); ok {
			a.UninstallScript = unscript
		} else if resolved, err := s.appStore().EnsureInstalled(ctx, a.ID); err == nil {
			a.UninstallScript = resolved.UninstallScript
		}
	}
	lock := s.appLock(spec.Name)
	sctx, cancel := context.WithTimeout(ctx, appInstallTimeout)
	defer cancel()
	stdout, stderr := lineWriter(out), lineWriter(out)
	res, err := ac.ExecStreamContext(sctx, []string{"env", "PVM_USER=" + spec.User, "bash", "-s"}, strings.NewReader(a.UninstallScript), int(appInstallTimeout/time.Second)+60, func(f *agent.Frame) {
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
		return fmt.Errorf("result unknown; the uninstall script was not run again: %w", err)
	case res.ExitCode != 0:
		return fmt.Errorf("the uninstall script failed with exit status %d", res.ExitCode)
	}
	lock.Lock()
	defer lock.Unlock()
	if s.P != nil {
		_ = s.appStore().RemoveVMReceipt(spec.Name, a.ID)
	}
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		return err
	}
	st.Installed = slices.DeleteFunc(st.Installed, func(id string) bool { return id == a.ID })
	if err := s.saveAppState(spec.Name, st); err != nil {
		return err
	}
	s.notifyState("app_uninstall")
	return nil
}
