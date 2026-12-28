package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/progress"
)

// CreateJob is an active, interrupted, or failed daemon VM creation pipeline.
type CreateJob struct {
	Name           string        `json:"name"`
	JobID          string        `json:"job_id"`
	Status         string        `json:"status"` // running, interrupted or failed
	CurrentStep    string        `json:"current_step"`
	CompletedSteps []string      `json:"completed_steps"`
	FailedStep     string        `json:"failed_step"`
	Error          string        `json:"error"`
	VMCreated      bool          `json:"vm_created"`
	UpdatedAt      string        `json:"updated_at"` // RFC 3339
	Steps          []Step        `json:"steps"`
	Logs           []TaskOutput  `json:"logs"`
	Request        CreateRequest `json:"request"`
}

type daemonCreateJobLog struct {
	StepID string `json:"step_id"`
	Line   string `json:"line"`
}

type daemonCreateJobRecord struct {
	Name           string               `json:"name"`
	JobID          string               `json:"job_id"`
	Status         string               `json:"status"`
	CurrentStep    string               `json:"current_step"`
	CompletedSteps []string             `json:"completed_steps"`
	FailedStep     string               `json:"failed_step"`
	Error          string               `json:"error"`
	VMCreated      bool                 `json:"vm_created"`
	UpdatedAt      time.Time            `json:"updated_at"`
	Steps          []progress.Step      `json:"steps"`
	Logs           []daemonCreateJobLog `json:"logs"`
	Request        struct {
		Name      string `json:"name"`
		Image     string `json:"image"`
		User      string `json:"user"`
		CPUs      int    `json:"cpus"`
		MemMB     int    `json:"mem_mb"`
		DiskGB    int    `json:"disk_gb"`
		Exit      string `json:"exit"`
		QEMUBuild string `json:"qemu_build"`
		Virgl     bool   `json:"virgl"`
		Apps      []string `json:"apps"`
		AppConfig struct {
			Clipboard     string   `json:"clipboard"`
			Drop          *bool    `json:"drop"`
			Notifications *bool    `json:"notifications"`
			Audio         string   `json:"audio"`
			AudioSilence  string   `json:"audio_silence"`
			RenderCPUs    *int     `json:"render_cpus"`
			Scale         *float64 `json:"scale"`
			Keyring       string   `json:"keyring"`
			Passkeys      string   `json:"passkeys"`
			GPU           string   `json:"gpu"`
			Motion        string   `json:"motion"`
			Touch         string   `json:"touch"`
		} `json:"app_config"`
	} `json:"request"`
}

func (r daemonCreateJobRecord) toCreateRequest() CreateRequest {
	ac := AppConfig{
		Clipboard:    r.Request.AppConfig.Clipboard,
		Audio:        r.Request.AppConfig.Audio,
		AudioSilence: r.Request.AppConfig.AudioSilence,
		Keyring:      r.Request.AppConfig.Keyring,
		Passkeys:     r.Request.AppConfig.Passkeys,
		GPU:          r.Request.AppConfig.GPU,
		Motion:       r.Request.AppConfig.Motion,
		Touch:        r.Request.AppConfig.Touch,
	}
	if r.Request.AppConfig.Drop != nil {
		if *r.Request.AppConfig.Drop {
			ac.Drop = "on"
		} else {
			ac.Drop = "off"
		}
	}
	if r.Request.AppConfig.Notifications != nil {
		if *r.Request.AppConfig.Notifications {
			ac.Notifications = "on"
		} else {
			ac.Notifications = "off"
		}
	}
	if r.Request.AppConfig.RenderCPUs != nil {
		ac.RenderCPUs = strconv.Itoa(*r.Request.AppConfig.RenderCPUs)
	}
	if r.Request.AppConfig.Scale != nil {
		ac.Scale = strconv.FormatFloat(*r.Request.AppConfig.Scale, 'f', -1, 64)
	}
	apps := r.Request.Apps
	if apps == nil {
		apps = []string{}
	}
	exitVia := r.Request.Exit
	if exitVia == "" {
		exitVia = exit.RouteDefault
	}
	name := r.Request.Name
	if name == "" {
		name = r.Name
	}
	return CreateRequest{
		Name:      name,
		Image:     r.Request.Image,
		User:      r.Request.User,
		CPUs:      r.Request.CPUs,
		MemMB:     r.Request.MemMB,
		DiskGB:    r.Request.DiskGB,
		Exit:      exitVia,
		AppConfig: ac,
		Apps:      apps,
		QEMU:      r.Request.QEMUBuild,
		Virgl:     r.Request.Virgl,
	}
}

func sanitizeCreateJobSteps(steps []progress.Step, errText string, forResume bool) []progress.Step {
	if len(steps) == 0 {
		return nil
	}
	out := progress.CloneSteps(steps)
	var walk func(list []progress.Step)
	walk = func(list []progress.Step) {
		for i := range list {
			list[i].RateBPS = 0
			list[i].ETASec = nil
			if forResume && list[i].State == progress.StateFailed {
				list[i].State = progress.StateRunning
				if errText != "" && list[i].Detail == errText {
					list[i].Detail = ""
				}
			}
			if len(list[i].Steps) > 0 {
				walk(list[i].Steps)
			}
		}
	}
	walk(out)
	return out
}

func (r daemonCreateJobRecord) completedPhaseFlags() (createDone, routeDone, configDone, startDone, appsDone bool) {
	has := func(id string) bool { return slices.Contains(r.CompletedSteps, id) }
	createDone = has("image") && has("disk")
	routeDone = has("route")
	configDone = has("app_config")
	startDone = has("ready") || (has("gateway") && has("boot") && has("agent"))
	appsDone = has("apps")
	return
}

func (r daemonCreateJobRecord) buildTaskSnapshot(status string, forResume bool) (Task, createPhasePlan, []TaskOutput) {
	req := r.toCreateRequest()
	plan := buildCreatePhasePlan(req)
	t := Task{
		Title:     "Create " + r.Name,
		Steps:     plan.steps,
		VMCreated: r.VMCreated,
		Remaining: []string{},
	}
	applyCompleted := func() {
		createDone, routeDone, configDone, startDone, appsDone := r.completedPhaseFlags()
		if createDone && plan.createIdx >= 0 {
			t.Steps[plan.createIdx].State = stepDone
			t.VMCreated = true
		}
		if routeDone && plan.routeIdx >= 0 {
			t.Steps[plan.routeIdx].State = stepDone
		}
		if configDone && plan.configIdx >= 0 {
			t.Steps[plan.configIdx].State = stepDone
		}
		if startDone && plan.startIdx >= 0 {
			t.Steps[plan.startIdx].State = stepDone
		}
		if appsDone && plan.installIdx >= 0 {
			t.Steps[plan.installIdx].State = stepDone
		}
	}
	applyCompleted()

	if len(r.Steps) > 0 {
		stepsCopy := progress.CloneSteps(r.Steps)
		if status != "running" || forResume {
			stepsCopy = sanitizeCreateJobSteps(stepsCopy, r.Error, forResume)
		}
		applyCreateEvent(&t, plan, progress.Event{
			Type:   progress.EventProgress,
			StepID: r.CurrentStep,
			Steps:  stepsCopy,
		})
		applyCompleted()
	}

	firstUndone := func() int {
		for i := range t.Steps {
			if t.Steps[i].State != stepDone {
				return i
			}
		}
		return 0
	}

	stopStep := r.FailedStep
	if stopStep == "" {
		stopStep = r.CurrentStep
	}
	if forResume || status == "running" {
		idx := firstUndone()
		if r.CurrentStep != "" {
			if cand := plan.stepIndexFor(r.CurrentStep); cand >= 0 && cand < len(t.Steps) && t.Steps[cand].State != stepDone {
				idx = cand
			}
		}
		if idx >= 0 && idx < len(t.Steps) {
			t.Steps[idx].State = stepRunning
			t.Steps[idx].FailedStep = ""
		}
	} else if status == "failed" || status == "interrupted" {
		idx := firstUndone()
		if stopStep != "" {
			if cand := plan.stepIndexFor(stopStep); cand >= 0 && cand < len(t.Steps) {
				idx = cand
			}
		}
		if idx >= 0 && idx < len(t.Steps) {
			t.Steps[idx].State = stepFailed
			t.Steps[idx].FailedStep = stopStep
		}
		t.Done = true
		t.OK = false
		t.Error = r.Error
		t.FailedStep = stopStep
		t.CanRetryCreate = !t.VMCreated
		t.Remaining = remainingFromTask(&t)
	}

	logs := make([]TaskOutput, 0, len(r.Logs))
	for _, l := range r.Logs {
		if l.Line == "" {
			continue
		}
		logs = append(logs, TaskOutput{Step: plan.stepIndexFor(l.StepID), Line: l.Line})
	}
	return t, plan, logs
}

func (r daemonCreateJobRecord) toCreateJob(daemonHealthy bool) CreateJob {
	status := r.Status
	if !daemonHealthy && status == "running" {
		status = "interrupted"
	}
	completed := r.CompletedSteps
	if completed == nil {
		completed = []string{}
	}
	updated := ""
	if !r.UpdatedAt.IsZero() {
		updated = r.UpdatedAt.UTC().Format(time.RFC3339)
	}
	snapTask, _, logs := r.buildTaskSnapshot(status, false)
	return CreateJob{
		Name:           r.Name,
		JobID:          r.JobID,
		Status:         status,
		CurrentStep:    r.CurrentStep,
		CompletedSteps: completed,
		FailedStep:     r.FailedStep,
		Error:          r.Error,
		VMCreated:      r.VMCreated,
		UpdatedAt:      updated,
		Steps:          snapTask.Steps,
		Logs:           logs,
		Request:        r.toCreateRequest(),
	}
}

func (a *App) loadCreateJobRecord(name string) (daemonCreateJobRecord, bool) {
	var rec daemonCreateJobRecord
	if a.daemon != nil && a.daemon.Healthy() {
		if err := a.daemon.Get("/v1/create-jobs/"+url.PathEscape(name), &rec); err == nil && rec.Name != "" {
			return rec, true
		}
	}
	b, err := os.ReadFile(filepath.Join(a.p.CreateJobsDir(), name+".json"))
	if err != nil {
		return daemonCreateJobRecord{}, false
	}
	if json.Unmarshal(b, &rec) == nil && rec.Name != "" {
		return rec, true
	}
	return daemonCreateJobRecord{}, false
}

type createWatcher struct {
	id     int64
	vm     string
	done   chan struct{}
	result Task
}

// CreateJobs lists active, interrupted, and failed daemon VM creation
// pipelines. When the daemon is not running, persisted checkpoints are read
// from disk and any leftover "running" record is reported as "interrupted".
func (a *App) CreateJobs() ([]CreateJob, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	if a.daemon.Healthy() {
		var recs []daemonCreateJobRecord
		if err := a.daemon.Get("/v1/create-jobs", &recs); err == nil {
			out := make([]CreateJob, 0, len(recs))
			for _, rec := range recs {
				out = append(out, rec.toCreateJob(true))
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
			return out, nil
		}
	}
	entries, err := os.ReadDir(a.p.CreateJobsDir())
	if errors.Is(err, os.ErrNotExist) {
		return []CreateJob{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []CreateJob{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(a.p.CreateJobsDir(), e.Name()))
		if err != nil {
			continue
		}
		var rec daemonCreateJobRecord
		if json.Unmarshal(b, &rec) == nil && rec.Name != "" {
			out = append(out, rec.toCreateJob(false))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// createPhasePlan maps the daemon's flat pipeline steps onto the 1..5 phase
// Steps that the Create screen renders (create, route, app config, start, app install).
type createPhasePlan struct {
	steps      []Step
	createIdx  int
	routeIdx   int
	configIdx  int
	startIdx   int
	installIdx int
}

func buildCreatePhasePlan(r CreateRequest) createPhasePlan {
	createArgv := []string{"create", "--name", r.Name, "--image", r.Image, "--user", r.User,
		"--cpus", strconv.Itoa(r.CPUs), "--mem", strconv.Itoa(r.MemMB), "--disk", strconv.Itoa(r.DiskGB), "--no-start"}
	if r.QEMU != "" {
		createArgv = append(createArgv, "--qemu", r.QEMU)
	}
	if r.Virgl {
		createArgv = append(createArgv, "--virgl")
	}
	plan := createPhasePlan{
		createIdx:  0,
		routeIdx:   -1,
		configIdx:  -1,
		startIdx:   -1,
		installIdx: -1,
		steps: []Step{
			{Command: commandLine(createArgv...), State: stepPending, Substeps: []ProgressStep{}},
		},
	}
	if r.Exit != "" && r.Exit != exit.RouteDefault {
		plan.routeIdx = len(plan.steps)
		plan.steps = append(plan.steps, Step{Command: commandLine("route", r.Name, "--via", r.Exit), State: stepPending, Substeps: []ProgressStep{}})
	}
	if cfgArgs, err := r.AppConfig.args(); err == nil && len(cfgArgs) > 0 {
		plan.configIdx = len(plan.steps)
		plan.steps = append(plan.steps, Step{Command: commandLine(append([]string{"app", "config", r.Name}, cfgArgs...)...), State: stepPending, Substeps: []ProgressStep{}})
	}
	plan.startIdx = len(plan.steps)
	plan.steps = append(plan.steps, Step{Command: commandLine("start", r.Name), State: stepPending, Substeps: []ProgressStep{}})
	if len(r.Apps) > 0 {
		plan.installIdx = len(plan.steps)
		plan.steps = append(plan.steps, Step{Command: commandLine(append([]string{"app", "install", r.Name}, r.Apps...)...), State: stepPending, Substeps: []ProgressStep{}})
	}
	return plan
}

func (p createPhasePlan) stepIndexFor(stepID string) int {
	root, _, _ := strings.Cut(stepID, "/")
	switch root {
	case "image", "disk", "bake":
		return p.createIdx
	case "route":
		if p.routeIdx >= 0 {
			return p.routeIdx
		}
	case "app_config":
		if p.configIdx >= 0 {
			return p.configIdx
		}
	case "gateway", "boot", "agent", "ready":
		if p.startIdx >= 0 {
			return p.startIdx
		}
	case "apps":
		if p.installIdx >= 0 {
			return p.installIdx
		}
	}
	return p.createIdx
}

func aggregateProgressState(substeps []ProgressStep) string {
	if len(substeps) == 0 {
		return stepPending
	}
	allDone := true
	anyRunning := false
	anyDone := false
	for _, s := range substeps {
		switch s.State {
		case progress.StateFailed:
			return stepFailed
		case progress.StateRunning:
			anyRunning = true
			allDone = false
		case progress.StateDone, progress.StateSkipped:
			anyDone = true
		case progress.StatePending:
			allDone = false
		}
	}
	if anyRunning {
		return stepRunning
	}
	if allDone {
		return stepDone
	}
	if anyDone {
		return stepRunning
	}
	return stepPending
}

func applyCreateEvent(t *Task, plan createPhasePlan, ev progress.Event) {
	if len(ev.Steps) > 0 {
		var createSubs, startSubs, installSubs []ProgressStep
		for _, s := range ev.Steps {
			ps := convertProgressSteps([]progress.Step{s})[0]
			switch s.ID {
			case "image", "disk":
				createSubs = append(createSubs, ps)
			case "route":
				if plan.routeIdx >= 0 {
					t.Steps[plan.routeIdx].State = mapStepState(s.State)
					t.Steps[plan.routeIdx].ElapsedMS = s.ElapsedMS
				}
			case "app_config":
				if plan.configIdx >= 0 {
					t.Steps[plan.configIdx].State = mapStepState(s.State)
					t.Steps[plan.configIdx].ElapsedMS = s.ElapsedMS
				}
			case "gateway", "boot", "agent", "ready":
				startSubs = append(startSubs, ps)
			case "apps":
				if plan.installIdx >= 0 {
					t.Steps[plan.installIdx].State = mapStepState(s.State)
					t.Steps[plan.installIdx].ElapsedMS = s.ElapsedMS
					installSubs = ps.Steps
				}
			default:
				createSubs = append(createSubs, ps)
			}
		}
		if len(createSubs) > 0 {
			t.Steps[plan.createIdx].Substeps = createSubs
			t.Steps[plan.createIdx].State = aggregateProgressState(createSubs)
			for _, s := range createSubs {
				if s.ID == "disk" && s.State == progress.StateDone {
					t.VMCreated = true
				}
			}
		}
		if plan.startIdx >= 0 && len(startSubs) > 0 {
			st := aggregateProgressState(startSubs)
			t.Steps[plan.startIdx].State = st
			if st == stepPending {
				t.Steps[plan.startIdx].Substeps = []ProgressStep{}
			} else {
				t.Steps[plan.startIdx].Substeps = startSubs
			}
		}
		if plan.installIdx >= 0 && len(installSubs) > 0 {
			if t.Steps[plan.installIdx].State == stepPending {
				t.Steps[plan.installIdx].Substeps = []ProgressStep{}
			} else {
				t.Steps[plan.installIdx].Substeps = installSubs
			}
		}
	}
	idx := plan.stepIndexFor(ev.StepID)
	if ev.StepID != "" && idx >= 0 && idx < len(t.Steps) {
		t.Steps[idx].StepID = ev.StepID
	}
	if ev.ETASec != nil {
		v := *ev.ETASec
		t.ETASec = &v
		if idx >= 0 && idx < len(t.Steps) {
			t.Steps[idx].ETASec = &v
		}
	} else if ev.Type == progress.EventProgress || ev.Type == progress.EventResult || ev.Type == progress.EventError {
		t.ETASec = nil
		for i := range t.Steps {
			t.Steps[i].ETASec = nil
		}
	}
	if ev.Type == progress.EventError && ev.Error != nil {
		t.Done = true
		t.OK = false
		t.Error = ev.Error.Message
		if ev.Error.FailedStep != "" {
			t.FailedStep = ev.Error.FailedStep
			fidx := plan.stepIndexFor(ev.Error.FailedStep)
			if fidx >= 0 && fidx < len(t.Steps) {
				t.Steps[fidx].FailedStep = ev.Error.FailedStep
				t.Steps[fidx].State = stepFailed
			}
		}
		if ev.Error.VMCreated != nil {
			t.VMCreated = *ev.Error.VMCreated
		}
		t.CanRetryCreate = !t.VMCreated
		t.Remaining = remainingFromTask(t)
	}
	if ev.Type == progress.EventResult && ev.Status == "completed" {
		t.Done = true
		t.OK = true
		t.VMCreated = true
		t.ETASec = nil
		for i := range t.Steps {
			if t.Steps[i].State != stepDone {
				t.Steps[i].State = stepDone
			}
			t.Steps[i].ETASec = nil
		}
	}
}

func mapStepState(s string) string {
	switch s {
	case progress.StateRunning:
		return stepRunning
	case progress.StateDone, progress.StateSkipped:
		return stepDone
	case progress.StateFailed:
		return stepFailed
	default:
		return stepPending
	}
}

func remainingFromTask(t *Task) []string {
	rem := []string{}
	failedIdx := -1
	for i, s := range t.Steps {
		if s.State == stepFailed {
			failedIdx = i
			break
		}
	}
	if failedIdx >= 0 && failedIdx+1 < len(t.Steps) {
		for _, s := range t.Steps[failedIdx+1:] {
			rem = append(rem, s.Command)
		}
	}
	return rem
}

// CreateVM submits a multi-step VM creation pipeline to the daemon via
// `pvm create ... --detach` and attaches to its live progress stream.
// Closing PVM Desktop leaves the creation pipeline running in the daemon;
// reopening PVM Desktop re-attaches automatically.
func (a *App) CreateVM(r CreateRequest) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := r.check(); err != nil {
		return Task{}, err
	}
	cfgArgs, err := r.AppConfig.args()
	if err != nil {
		return Task{}, err
	}
	route := r.Exit != "" && r.Exit != exit.RouteDefault
	if route {
		if err := a.checkVia(r.Exit, true); err != nil {
			return Task{}, err
		}
		if err := checkVMNot(r.Name, "route", routeWords); err != nil {
			return Task{}, err
		}
	}
	if len(r.Apps) > 0 {
		if _, err := a.installStep(r.Name, r.Apps); err != nil {
			return Task{}, err
		}
	}

	argv := []string{"create", "--name", r.Name, "--image", r.Image, "--user", r.User,
		"--cpus", strconv.Itoa(r.CPUs), "--mem", strconv.Itoa(r.MemMB), "--disk", strconv.Itoa(r.DiskGB)}
	if r.QEMU != "" {
		argv = append(argv, "--qemu", r.QEMU)
	}
	if r.Virgl {
		argv = append(argv, "--virgl")
	}
	if route {
		argv = append(argv, "--exit", r.Exit)
	}
	if len(cfgArgs) > 0 {
		argv = append(argv, cfgArgs...)
	}
	for _, id := range r.Apps {
		argv = append(argv, "--app", id)
	}
	argv = append(argv, "--detach")

	a.createAppsMu.Lock()
	if a.createApps == nil {
		a.createApps = map[string][]string{}
	}
	a.createApps[r.Name] = slices.Clone(r.Apps)
	a.createAppsMu.Unlock()

	return a.startAndWatchCreate(r.Name, r, nil, argv)
}

// ResumeCreateVM resumes an interrupted or failed daemon creation pipeline for
// name from its unfinished step and streams live progress.
func (a *App) ResumeCreateVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	req := CreateRequest{Name: name}
	var prevRec *daemonCreateJobRecord
	if rec, ok := a.loadCreateJobRecord(name); ok {
		req = rec.toCreateRequest()
		prevRec = &rec
	}
	return a.startAndWatchCreate(name, req, prevRec, []string{"create", "--resume", name, "--detach"})
}

// WatchCreateVM attaches to an already-running daemon creation pipeline for
// name (or joins the active watcher if PVM Desktop already attached to it).
func (a *App) WatchCreateVM(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if existing := a.findCreateWatcher(name); existing != nil {
		<-existing.done
		return cloneTask(existing.result), nil
	}
	var rec daemonCreateJobRecord
	if err := a.daemon.Get("/v1/create-jobs/"+url.PathEscape(name), &rec); err != nil {
		return Task{}, err
	}
	if rec.Status != "running" || rec.JobID == "" {
		return Task{}, fmt.Errorf("create job %q is %s, not running", name, rec.Status)
	}
	return a.watchCreatePipeline(a.watcherContext(), rec), nil
}

// CancelCreateVM cancels a running daemon creation pipeline or discards an
// interrupted/failed checkpoint for name, optionally deleting any VM created
// by that pipeline.
func (a *App) CancelCreateVM(name string, deleteVM bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	argv := []string{"create", "--cancel", name}
	if deleteVM {
		argv = append(argv, "--delete")
	}
	return a.runTask("Cancel create "+name, one(argv...)), nil
}

func (a *App) claimCreateWatcher(name string, t *Task) (*createWatcher, *createWatcher) {
	a.runningMu.Lock()
	if a.createWatchers == nil {
		a.createWatchers = map[string]*createWatcher{}
	}
	if a.createTaskVM == nil {
		a.createTaskVM = map[int64]string{}
	}
	if existing := a.createWatchers[name]; existing != nil {
		a.runningMu.Unlock()
		return nil, existing
	}
	t.ID = a.taskID.Add(1)
	w := &createWatcher{id: t.ID, vm: name, done: make(chan struct{})}
	a.createWatchers[name] = w
	a.createTaskVM[t.ID] = name
	a.runningMu.Unlock()
	return w, nil
}

func (a *App) releaseCreateWatcher(name string, w *createWatcher, result Task) {
	a.runningMu.Lock()
	w.result = cloneTask(result)
	if a.createWatchers[name] == w {
		delete(a.createWatchers, name)
	}
	delete(a.createTaskVM, w.id)
	a.runningMu.Unlock()
	close(w.done)
}

func (a *App) startAndWatchCreate(name string, r CreateRequest, prevRec *daemonCreateJobRecord, argv []string) (Task, error) {
	var (
		t        Task
		plan     createPhasePlan
		prevLogs []TaskOutput
	)
	if prevRec != nil {
		t, plan, prevLogs = prevRec.buildTaskSnapshot("running", true)
	} else {
		plan = buildCreatePhasePlan(r)
		t = Task{
			Title:     "Create " + name,
			Steps:     plan.steps,
			Remaining: []string{},
		}
		t.Steps[0].State = stepRunning
	}

	w, existing := a.claimCreateWatcher(name, &t)
	if existing != nil {
		<-existing.done
		return cloneTask(existing.result), nil
	}
	var finalTask Task
	defer func() {
		a.releaseCreateWatcher(name, w, finalTask)
	}()

	a.send(eventTask, cloneTask(t))
	for _, l := range prevLogs {
		a.send(eventOutput, TaskOutput{ID: t.ID, Step: l.Step, Line: l.Line})
	}

	var (
		mu       sync.Mutex
		jobID    string
		lastLine string
		jsonErr  *progress.ErrInfo
	)
	line := func(text string) {
		if strings.HasPrefix(strings.TrimSpace(text), "{") {
			var ev progress.Event
			if json.Unmarshal([]byte(text), &ev) == nil && ev.Type != "" {
				mu.Lock()
				if ev.JobID != "" {
					jobID = ev.JobID
				}
				switch ev.Type {
				case progress.EventLog:
					if ev.Line != "" {
						lastLine = strings.TrimSpace(ev.Line)
						a.send(eventOutput, TaskOutput{ID: t.ID, Step: plan.stepIndexFor(ev.StepID), Line: ev.Line})
					}
				case progress.EventProgress:
					applyCreateEvent(&t, plan, ev)
					a.send(eventTask, cloneTask(t))
				case progress.EventError:
					applyCreateEvent(&t, plan, ev)
					if ev.Error != nil {
						ec := *ev.Error
						jsonErr = &ec
					}
					a.send(eventTask, cloneTask(t))
				case progress.EventResult:
					if ev.Status == "accepted" && ev.JobID != "" {
						jobID = ev.JobID
					}
				}
				mu.Unlock()
				return
			}
		}
		mu.Lock()
		if s := strings.TrimSpace(text); s != "" {
			lastLine = s
		}
		mu.Unlock()
		a.send(eventOutput, TaskOutput{ID: t.ID, Step: 0, Line: text})
	}

	code, err := a.run.run(command{argv: argv, json: true}, line)
	if err != nil || code != 0 {
		mu.Lock()
		t.Done = true
		t.OK = false
		t.ETASec = nil
		if t.Steps[0].State == stepRunning {
			t.Steps[0].State = stepFailed
		}
		switch {
		case err != nil:
			t.Error = err.Error()
		case jsonErr != nil && jsonErr.Message != "":
			t.Error = jsonErr.Message
			if jsonErr.FailedStep != "" {
				t.FailedStep = jsonErr.FailedStep
				t.Steps[0].FailedStep = jsonErr.FailedStep
			}
			if jsonErr.VMCreated != nil {
				t.VMCreated = *jsonErr.VMCreated
			}
		case lastLine != "":
			t.Error = fmt.Sprintf("%s (exit status %d)", lastLine, code)
		default:
			t.Error = fmt.Sprintf("pvm create failed with exit status %d", code)
		}
		if jsonErr == nil || jsonErr.VMCreated == nil {
			_, ferr := a.findVM(name)
			t.VMCreated = ferr == nil
		}
		t.CanRetryCreate = !t.VMCreated
		t.Remaining = remainingFromTask(&t)
		finalTask = cloneTask(t)
		mu.Unlock()
		a.send(eventTask, finalTask)
		return finalTask, nil
	}

	mu.Lock()
	jid := jobID
	mu.Unlock()
	if jid == "" {
		var rec daemonCreateJobRecord
		if err := a.daemon.Get("/v1/create-jobs/"+url.PathEscape(name), &rec); err == nil && rec.JobID != "" {
			jid = rec.JobID
		}
	}
	if jid == "" {
		// No live daemon create job (e.g. stubbed runner in unit tests): complete cleanly.
		t.Done = true
		t.OK = true
		t.VMCreated = true
		t.ETASec = nil
		for i := range t.Steps {
			t.Steps[i].State = stepDone
		}
		finalTask = cloneTask(t)
		a.send(eventTask, finalTask)
		return finalTask, nil
	}

	finalTask = a.streamCreateJobEvents(a.watcherContext(), t, plan, name, jid)
	return finalTask, nil
}

func (a *App) watcherContext() context.Context {
	a.runningMu.Lock()
	ctx := a.watchCtx
	a.runningMu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (a *App) findCreateWatcher(name string) *createWatcher {
	a.runningMu.Lock()
	defer a.runningMu.Unlock()
	return a.createWatchers[name]
}

func (a *App) watchCreatePipeline(ctx context.Context, rec daemonCreateJobRecord) Task {
	t, plan, _ := rec.buildTaskSnapshot("running", false)
	w, existing := a.claimCreateWatcher(rec.Name, &t)
	if existing != nil {
		<-existing.done
		return cloneTask(existing.result)
	}
	var finalTask Task
	defer func() {
		a.releaseCreateWatcher(rec.Name, w, finalTask)
	}()
	finalTask = a.streamCreateJobEvents(ctx, t, plan, rec.Name, rec.JobID)
	return finalTask
}

func (a *App) streamCreateJobEvents(ctx context.Context, t Task, plan createPhasePlan, name, jobID string) Task {
	var taskMu sync.Mutex
	publish := func() {
		taskMu.Lock()
		snap := cloneTask(t)
		taskMu.Unlock()
		a.send(eventTask, snap)
	}
	publish()

	err := a.daemon.JobEvents(ctx, jobID, func(ev progress.Event) {
		if ev.Type == progress.EventLog && ev.Line != "" {
			a.send(eventOutput, TaskOutput{ID: t.ID, Step: plan.stepIndexFor(ev.StepID), Line: ev.Line})
			return
		}
		taskMu.Lock()
		applyCreateEvent(&t, plan, ev)
		taskMu.Unlock()
		publish()
	})

	taskMu.Lock()
	if !t.Done {
		if ctx.Err() != nil {
			// PVM Desktop window is closing: detach cleanly without failing the daemon pipeline.
			res := cloneTask(t)
			taskMu.Unlock()
			return res
		}
		// Stream ended before a terminal frame; inspect daemon state once.
		var rec daemonCreateJobRecord
		if gerr := a.daemon.Get("/v1/create-jobs/"+url.PathEscape(name), &rec); gerr == nil {
			if rec.Status == "failed" || rec.Status == "interrupted" {
				t.Done = true
				t.OK = false
				t.Error = rec.Error
				t.FailedStep = rec.FailedStep
				t.VMCreated = rec.VMCreated
				t.CanRetryCreate = !rec.VMCreated
				t.Remaining = remainingFromTask(&t)
			}
		} else if err != nil {
			t.Done = true
			t.OK = false
			t.Error = err.Error()
			t.Remaining = remainingFromTask(&t)
		} else {
			t.Done = true
			t.OK = true
			t.VMCreated = true
			for i := range t.Steps {
				t.Steps[i].State = stepDone
			}
		}
	}
	res := cloneTask(t)
	taskMu.Unlock()
	publish()
	return res
}

// autoAttachCreateJobs checks the daemon for any active "running" VM creation
// pipelines and attaches background watchers bound to ctx so reopening PVM
// Desktop automatically streams live creation progress into the UI.
func (a *App) autoAttachCreateJobs(ctx context.Context) {
	if a == nil || a.daemon == nil || !a.daemon.Healthy() {
		return
	}
	var recs []daemonCreateJobRecord
	if err := a.daemon.Get("/v1/create-jobs", &recs); err != nil {
		return
	}
	for _, rec := range recs {
		if rec.Status != "running" || rec.JobID == "" || rec.Name == "" {
			continue
		}
		if a.findCreateWatcher(rec.Name) != nil {
			continue
		}
		r := rec
		go a.watchCreatePipeline(ctx, r)
	}
}
