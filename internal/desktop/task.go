package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/progress"
)

const (
	eventTask   = "task"
	eventOutput = "task-output"

	stepPending = "pending"
	stepRunning = "running"
	stepDone    = "done"
	stepFailed  = "failed"
)

// step is one command of a task.
type step struct {
	// argv are the arguments to pvm. A step without argv only waits.
	argv []string
	// dir is the working directory, for commands that read the workspace
	// from it.
	dir string
	// display is the command line shown to the user and offered for
	// copying, with secrets left out. It may differ from argv where the
	// form a person would type differs.
	display string
	// secrets are cut from every output line.
	secrets []string
	// wait names a VM whose stages are followed until it is ready, after
	// argv succeeded.
	wait string
	// env is added to the environment of the command.
	env []string
	// json passes --json to pvm and decodes progress.Event NDJSON lines.
	json bool
	// cancellable allows StopTask to cancel this step's subprocess immediately.
	cancellable bool
}

type taskOpts struct {
	isCreate bool
	vmName   string
}

// ProgressStep is the frontend's view of one sub-step inside a command step.
type ProgressStep struct {
	ID        string         `json:"id"`
	Label     string         `json:"label"`
	State     string         `json:"state"` // pending, running, done, skipped or failed
	Detail    string         `json:"detail"`
	Done      int64          `json:"done"`
	Total     int64          `json:"total"`
	Unit      string         `json:"unit"` // "", "bytes", "packages" or "percent"
	RateBPS   int64          `json:"rate_bps"`
	ETASec    *int64         `json:"eta_sec"`
	ElapsedMS int64          `json:"elapsed_ms"`
	Steps     []ProgressStep `json:"steps"`
}

// Step is the frontend's view of a step.
type Step struct {
	Command    string         `json:"command"`
	State      string         `json:"state"` // pending, running, done or failed
	StepID     string         `json:"step_id"`
	FailedStep string         `json:"failed_step"`
	ETASec     *int64         `json:"eta_sec"`
	ElapsedMS  int64          `json:"elapsed_ms"`
	Substeps   []ProgressStep `json:"substeps"`
}

// Task is the frontend's view of a user action: sent as the "task" event
// on every change and returned when the action ends.
type Task struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	Steps          []Step `json:"steps"`
	Done           bool   `json:"done"`
	OK             bool   `json:"ok"`
	Error          string `json:"error"`
	FailedStep     string `json:"failed_step"`
	ETASec         *int64 `json:"eta_sec"`
	VMCreated      bool   `json:"vm_created"`
	CanRetryCreate bool   `json:"can_retry_create"`
	// Remaining are the commands after a failed step, to run by hand.
	Remaining []string `json:"remaining"`
}

// TaskOutput is the "task-output" event: one line a step printed.
type TaskOutput struct {
	ID   int64  `json:"id"`
	Step int    `json:"step"`
	Line string `json:"line"`
}

func (a *App) send(event string, data any) {
	if a.emit != nil {
		a.emit(event, data)
	}
}

func convertProgressSteps(in []progress.Step) []ProgressStep {
	if len(in) == 0 {
		return []ProgressStep{}
	}
	out := make([]ProgressStep, len(in))
	for i, s := range in {
		var eta *int64
		if s.ETASec != nil {
			v := *s.ETASec
			eta = &v
		}
		out[i] = ProgressStep{
			ID:        s.ID,
			Label:     s.Label,
			State:     s.State,
			Detail:    s.Detail,
			Done:      s.Done,
			Total:     s.Total,
			Unit:      s.Unit,
			RateBPS:   s.RateBPS,
			ETASec:    eta,
			ElapsedMS: s.ElapsedMS,
			Steps:     convertProgressSteps(s.Steps),
		}
	}
	return out
}

func cloneProgressSteps(in []ProgressStep) []ProgressStep {
	if len(in) == 0 {
		return []ProgressStep{}
	}
	out := make([]ProgressStep, len(in))
	for i, s := range in {
		cp := s
		if s.ETASec != nil {
			v := *s.ETASec
			cp.ETASec = &v
		}
		cp.Steps = cloneProgressSteps(s.Steps)
		out[i] = cp
	}
	return out
}

func cloneTask(t Task) Task {
	cp := t
	if t.ETASec != nil {
		v := *t.ETASec
		cp.ETASec = &v
	}
	cp.Steps = make([]Step, len(t.Steps))
	for i, s := range t.Steps {
		sc := s
		if s.ETASec != nil {
			v := *s.ETASec
			sc.ETASec = &v
		}
		sc.Substeps = cloneProgressSteps(s.Substeps)
		cp.Steps[i] = sc
	}
	cp.Remaining = append([]string{}, t.Remaining...)
	return cp
}

// runTask runs the steps in order and stops at the first that fails. It
// never undoes a finished step: what exists after a failure is left for
// the user, with the commands that were not run.
func (a *App) runTask(title string, steps []step) Task {
	return a.runTaskOpts(title, steps, taskOpts{})
}

func (a *App) runTaskOpts(title string, steps []step, opts taskOpts) Task {
	t := Task{ID: a.taskID.Add(1), Title: title, Steps: make([]Step, len(steps)), Remaining: []string{}}
	a.runningMu.Lock()
	a.running[t.ID] = title
	a.runningMu.Unlock()
	defer func() {
		a.runningMu.Lock()
		delete(a.running, t.ID)
		delete(a.stopping, t.ID)
		a.runningMu.Unlock()
	}()
	for i, s := range steps {
		t.Steps[i] = Step{Command: s.display, State: stepPending, Substeps: []ProgressStep{}}
	}
	var taskMu sync.Mutex
	publish := func() {
		taskMu.Lock()
		snapshot := cloneTask(t)
		taskMu.Unlock()
		a.send(eventTask, snapshot)
	}
	var createVMCreated *bool
	for i, s := range steps {
		if a.stopAsked(t.ID) {
			taskMu.Lock()
			t.Done, t.Error = true, "stopped before this step; the steps from here on did not run"
			t.ETASec = nil
			if opts.isCreate && i > 0 {
				t.VMCreated = true
			}
			for _, rest := range steps[i:] {
				t.Remaining = append(t.Remaining, rest.display)
			}
			taskMu.Unlock()
			publish()
			return cloneTask(t)
		}
		taskMu.Lock()
		t.Steps[i].State = stepRunning
		taskMu.Unlock()
		publish()

		res := a.runStep(t.ID, i, s, func(ev progress.Event) {
			taskMu.Lock()
			st := &t.Steps[i]
			if ev.StepID != "" {
				st.StepID = ev.StepID
			}
			if len(ev.Steps) > 0 {
				st.Substeps = convertProgressSteps(ev.Steps)
			}
			if ev.ElapsedMS > 0 {
				st.ElapsedMS = ev.ElapsedMS
			}
			if ev.ETASec != nil {
				v := *ev.ETASec
				st.ETASec = &v
				t.ETASec = &v
			} else if ev.Type == progress.EventProgress || ev.Type == progress.EventResult || ev.Type == progress.EventError {
				st.ETASec = nil
				t.ETASec = nil
			}
			if ev.Type == progress.EventError && ev.Error != nil {
				if ev.Error.FailedStep != "" {
					st.FailedStep = ev.Error.FailedStep
					t.FailedStep = ev.Error.FailedStep
				}
			}
			taskMu.Unlock()
			publish()
		})
		if opts.isCreate && i == 0 && res.vmCreated != nil {
			v := *res.vmCreated
			createVMCreated = &v
		}
		if res.err != nil {
			taskMu.Lock()
			t.Steps[i].State = stepFailed
			t.Steps[i].ETASec = nil
			t.ETASec = nil
			t.Done, t.Error = true, res.err.Error()
			if res.failedStep != "" {
				t.Steps[i].FailedStep = res.failedStep
				t.FailedStep = res.failedStep
			}
			if opts.isCreate {
				switch {
				case i > 0:
					t.VMCreated = true
				case createVMCreated != nil:
					t.VMCreated = *createVMCreated
				default:
					_, ferr := a.findVM(opts.vmName)
					t.VMCreated = ferr == nil
				}
				t.CanRetryCreate = !t.VMCreated
			}
			for _, rest := range steps[i+1:] {
				t.Remaining = append(t.Remaining, rest.display)
			}
			taskMu.Unlock()
			publish()
			return cloneTask(t)
		}
		taskMu.Lock()
		t.Steps[i].State = stepDone
		t.Steps[i].ETASec = nil
		if opts.isCreate && i == 0 {
			t.VMCreated = true
		}
		taskMu.Unlock()
	}
	taskMu.Lock()
	t.Done, t.OK = true, true
	t.ETASec = nil
	taskMu.Unlock()
	publish()
	return cloneTask(t)
}

func (a *App) stopAsked(id int64) bool {
	a.runningMu.Lock()
	defer a.runningMu.Unlock()
	return a.stopping[id]
}

// StopTask stops a running task once the step at work ends, cancels the active
// subprocess immediately when the step is cancellable, or cancels a
// daemon-owned VM creation pipeline when id belongs to one.
func (a *App) StopTask(id int64) error {
	if err := a.native(); err != nil {
		return err
	}
	a.runningMu.Lock()
	vmName, isCreate := a.createTaskVM[id]
	_, ok := a.running[id]
	var cancelStep context.CancelFunc
	if ok {
		a.stopping[id] = true
		cancelStep = a.stepCancels[id]
	}
	a.runningMu.Unlock()
	if cancelStep != nil {
		cancelStep()
	}
	if isCreate {
		code, err := a.run.run(command{argv: []string{"create", "--cancel", vmName}}, func(string) {})
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("cancel create %s failed with exit status %d", vmName, code)
		}
		return nil
	}
	if !ok {
		return fmt.Errorf("task %d is not running", id)
	}
	return nil
}

type stepResult struct {
	err        error
	failedStep string
	vmCreated  *bool
}

func (a *App) runStep(id int64, index int, s step, onEvent func(progress.Event)) stepResult {
	var mu sync.Mutex
	last := ""
	var (
		jsonErrMsg    string
		jsonFailStep  string
		jsonVMCreated *bool
	)
	mask := func(text string) string {
		for _, secret := range s.secrets {
			text = strings.ReplaceAll(text, secret, "***")
		}
		return text
	}
	emitLine := func(text string) {
		text = mask(text)
		mu.Lock()
		if strings.TrimSpace(text) != "" {
			last = strings.TrimSpace(text)
		}
		mu.Unlock()
		a.send(eventOutput, TaskOutput{ID: id, Step: index, Line: text})
	}
	line := func(text string) {
		if s.json && strings.HasPrefix(strings.TrimSpace(text), "{") {
			var ev progress.Event
			if json.Unmarshal([]byte(text), &ev) == nil && ev.Type != "" {
				switch ev.Type {
				case progress.EventLog:
					if ev.Line != "" {
						emitLine(ev.Line)
					}
				case progress.EventProgress:
					if onEvent != nil {
						onEvent(ev)
					}
				case progress.EventError:
					if onEvent != nil {
						onEvent(ev)
					}
					if ev.Error != nil {
						mu.Lock()
						if ev.Error.Message != "" {
							jsonErrMsg = mask(ev.Error.Message)
						}
						if ev.Error.FailedStep != "" {
							jsonFailStep = ev.Error.FailedStep
						}
						if ev.Error.VMCreated != nil {
							v := *ev.Error.VMCreated
							jsonVMCreated = &v
						}
						mu.Unlock()
					}
				case progress.EventResult:
					if onEvent != nil {
						onEvent(ev)
					}
					if ev.Status == "completed" {
						if m, ok := ev.Data.(map[string]any); ok {
							if v, ok := m["vm_created"].(bool); ok {
								mu.Lock()
								jsonVMCreated = &v
								mu.Unlock()
							}
						}
					}
				}
				return
			}
		}
		emitLine(text)
	}
	if len(s.argv) > 0 {
		var stepCtx context.Context
		if s.cancellable {
			var cancel context.CancelFunc
			stepCtx, cancel = context.WithCancel(context.Background())
			a.runningMu.Lock()
			if a.stepCancels == nil {
				a.stepCancels = map[int64]context.CancelFunc{}
			}
			a.stepCancels[id] = cancel
			alreadyStopping := a.stopping[id]
			a.runningMu.Unlock()
			if alreadyStopping {
				cancel()
			}
			defer func() {
				cancel()
				a.runningMu.Lock()
				delete(a.stepCancels, id)
				a.runningMu.Unlock()
			}()
		}
		code, err := a.run.run(command{ctx: stepCtx, argv: s.argv, dir: s.dir, env: s.env, json: s.json}, line)
		if err != nil {
			return stepResult{err: err, failedStep: jsonFailStep, vmCreated: jsonVMCreated}
		}
		if stepCtx != nil && stepCtx.Err() != nil {
			return stepResult{err: errors.New("cancelled"), failedStep: jsonFailStep, vmCreated: jsonVMCreated}
		}
		if code != 0 {
			mu.Lock()
			defer mu.Unlock()
			if jsonErrMsg != "" {
				return stepResult{err: errors.New(jsonErrMsg), failedStep: jsonFailStep, vmCreated: jsonVMCreated}
			}
			if last != "" {
				return stepResult{err: fmt.Errorf("%s (exit status %d)", last, code), failedStep: jsonFailStep, vmCreated: jsonVMCreated}
			}
			return stepResult{err: fmt.Errorf("%s failed with exit status %d", s.display, code), failedStep: jsonFailStep, vmCreated: jsonVMCreated}
		}
	}
	if s.wait != "" {
		err, failedStep := a.follow(s.wait, emitLine, onEvent)
		return stepResult{err: err, failedStep: failedStep, vmCreated: jsonVMCreated}
	}
	return stepResult{vmCreated: jsonVMCreated}
}

func stageToProgressSteps(stage, state, detail string) []progress.Step {
	order := []struct{ id, label string }{
		{"gateway", "Gateway and route"},
		{"boot", "Boot and cloud-init"},
		{"agent", "Guest agent"},
		{"ready", "Ready"},
	}
	idx := -1
	switch stage {
	case "cluster", "disk+seed":
		idx = 0
	case "boot", "provision", "ssh":
		idx = 1
	case "agent":
		idx = 2
	case "ready":
		idx = 3
	}
	out := make([]progress.Step, len(order))
	for i, o := range order {
		st := progress.StatePending
		switch {
		case state == stateReady:
			st = progress.StateDone
		case state == stateFailed:
			if idx < 0 {
				idx = 1
			}
			if i < idx {
				st = progress.StateDone
			} else if i == idx {
				st = progress.StateFailed
			}
		case idx >= 0:
			if i < idx {
				st = progress.StateDone
			} else if i == idx {
				st = progress.StateRunning
			}
		}
		step := progress.Step{ID: o.id, Label: o.label, State: st}
		if i == idx && detail != "" {
			step.Detail = detail
		}
		out[i] = step
	}
	return out
}

// follow watches the VM's live job event stream when available, or polls the
// VM list until ready or failed. The wait is bounded like the CLI's own, and
// ends early when the list stays unreadable: the app has no ctrl-c.
func (a *App) follow(name string, line func(string), onEvent func(progress.Event)) (error, string) {
	deadline := time.Now().Add(a.followTimeout)
	shown := ""
	var lostAt time.Time
	triedJob := ""
	for {
		in, err := a.findVM(name)
		if errors.As(err, &errNoVM{}) {
			return err, ""
		}
		if err != nil {
			if lostAt.IsZero() {
				lostAt = time.Now()
				line("cannot read the vm list, trying again: " + err.Error())
			}
			if time.Since(lostAt) >= a.lostTimeout {
				return fmt.Errorf("stopped waiting for %s, the vm list cannot be read: %w; once the daemon runs, `pvm start %s` waits for it again", name, err, name), ""
			}
		} else {
			lostAt = time.Time{}
			state, stage, hint := vmState(in)
			if state == stateStarting && in.JobID != "" && in.JobID != triedJob {
				triedJob = in.JobID
				ctx, cancel := context.WithDeadline(context.Background(), deadline)
				var streamErr error
				var failedStep string
				var completed bool
				jerr := a.daemon.JobEvents(ctx, in.JobID, func(ev progress.Event) {
					if ev.Type == progress.EventLog && ev.Line != "" {
						line(ev.Line)
						return
					}
					if onEvent != nil {
						onEvent(ev)
					}
					if ev.Type == progress.EventError && ev.Error != nil {
						streamErr = fmt.Errorf("%s failed: %s", name, ev.Error.Message)
						failedStep = ev.Error.FailedStep
					}
					if ev.Type == progress.EventResult && ev.Status == "completed" {
						completed = true
					}
				})
				cancel()
				if jerr == nil {
					if streamErr != nil {
						return streamErr, failedStep
					}
					if completed {
						line(name + ": ready")
						return nil, ""
					}
				}
			}
			switch state {
			case stateReady:
				if onEvent != nil {
					onEvent(progress.Event{Type: progress.EventResult, Op: "start", Target: name, Status: "completed", Steps: stageToProgressSteps("ready", stateReady, "")})
				}
				line(name + ": ready")
				return nil, ""
			case stateFailed:
				if onEvent != nil {
					onEvent(progress.Event{
						Type: progress.EventError, Op: "start", Target: name, Status: "error",
						Steps: stageToProgressSteps(stage, stateFailed, hint),
						Error: &progress.ErrInfo{Code: "provision_failed", Message: hint, FailedStep: "boot"},
					})
				}
				return fmt.Errorf("%s failed: %s", name, hint), "boot"
			case stateStopped:
				return fmt.Errorf("%s stopped before it was ready; see `pvm logs %s`", name, name), "boot"
			}
			if text := stateStarting + " (" + stage + ")"; stage != "" && text != shown {
				shown = text
				line(name + ": " + text)
				if onEvent != nil {
					onEvent(progress.Event{Type: progress.EventProgress, Op: "start", Target: name, StepID: stage, Steps: stageToProgressSteps(stage, stateStarting, in.Stage.Detail)})
				}
			}
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%s was not ready after %s; watch it with `pvm logs %s --follow`", name, a.followTimeout, name), "boot"
		}
		time.Sleep(a.pollInterval)
	}
}

// errNoVM stops a wait at once: polling cannot make a VM appear.
type errNoVM struct{ name string }

func (e errNoVM) Error() string { return "vm " + e.name + " does not exist" }

func (a *App) findVM(name string) (vmInfo, error) {
	infos, err := a.readVMs()
	if err != nil {
		return vmInfo{}, err
	}
	for _, in := range infos {
		if in.Spec.Name == name && in.Spec.Role != "gateway" && in.Spec.Role != "bake" {
			return in, nil
		}
	}
	return vmInfo{}, errNoVM{name}
}
