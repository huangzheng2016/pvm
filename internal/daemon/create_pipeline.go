package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/hostegress"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

const (
	CreateJobRunning     = "running"
	CreateJobInterrupted = "interrupted"
	CreateJobFailed      = "failed"

	maxCreateJobLogs = 512
)

// CreatePipelineRequest describes a full multi-step VM creation pipeline
// executed by the daemon independently of any CLI or PVM Desktop client.
type CreatePipelineRequest struct {
	Name        string          `json:"name"`
	Image       string          `json:"image"`
	User        string          `json:"user"`
	CPUs        int             `json:"cpus"`
	MemMB       int             `json:"mem_mb"`
	DiskGB      int             `json:"disk_gb"`
	Start       bool            `json:"start"`
	NoGolden    bool            `json:"no_golden,omitempty"`
	TZ          string          `json:"tz,omitempty"`
	Locale      string          `json:"locale,omitempty"`
	GitEmail    string          `json:"git_email,omitempty"`
	GitName     string          `json:"git_name,omitempty"`
	ShareMode   string          `json:"share_mode,omitempty"`
	SmbiosSpoof bool            `json:"smbios_spoof,omitempty"`
	QEMUBuild   string          `json:"qemu_build,omitempty"`
	Virgl       bool            `json:"virgl,omitempty"`
	Exit        string          `json:"exit,omitempty"`
	AppConfig   appConfigUpdate `json:"app_config,omitempty"`
	Apps        []string        `json:"apps,omitempty"`
}

// CreateJobLog is one retained log line from a create pipeline.
type CreateJobLog struct {
	StepID string `json:"step_id,omitempty"`
	Line   string `json:"line"`
}

// CreateJobRecord is the persisted checkpoint and live view of a VM creation
// pipeline under ~/.pvm/create-jobs/<name>.json.
type CreateJobRecord struct {
	Name           string                `json:"name"`
	JobID          string                `json:"job_id,omitempty"`
	Status         string                `json:"status"`
	CurrentStep    string                `json:"current_step,omitempty"`
	CompletedSteps []string              `json:"completed_steps,omitempty"`
	FailedStep     string                `json:"failed_step,omitempty"`
	Error          string                `json:"error,omitempty"`
	Recovery       string                `json:"recovery,omitempty"`
	VMCreated      bool                  `json:"vm_created"`
	Steps          []progress.Step       `json:"steps,omitempty"`
	Logs           []CreateJobLog        `json:"logs,omitempty"`
	Request        CreatePipelineRequest `json:"request"`
	CreatedAt      time.Time             `json:"created_at"`
	UpdatedAt      time.Time             `json:"updated_at"`
}

func (r *CreateJobRecord) clone() CreateJobRecord {
	cp := *r
	cp.CompletedSteps = append([]string(nil), r.CompletedSteps...)
	cp.Steps = progress.CloneSteps(r.Steps)
	cp.Logs = append([]CreateJobLog(nil), r.Logs...)
	cp.Request.Apps = append([]string(nil), r.Request.Apps...)
	return cp
}

type activeCreatePipeline struct {
	cancel         context.CancelFunc
	explicitCancel atomic.Bool
	done           chan struct{}
}

func (s *Server) baseContext() context.Context {
	if s.daemonCtx != nil {
		return s.daemonCtx
	}
	return context.Background()
}

// initCreatePipelines loads persisted create-job checkpoints from disk once.
// Any record left in "running" state from a prior daemon/host process is
// immediately marked "interrupted" without auto-starting downloads or bakes.
func (s *Server) initCreatePipelines() {
	s.createInitOnce.Do(func() {
		s.createMu.Lock()
		defer s.createMu.Unlock()
		if s.createRecords == nil {
			s.createRecords = map[string]*CreateJobRecord{}
		}
		if s.createActive == nil {
			s.createActive = map[string]*activeCreatePipeline{}
		}
		if s.P == nil {
			return
		}
		entries, err := os.ReadDir(s.P.CreateJobsDir())
		if err != nil {
			return
		}
		now := time.Now()
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			path := filepath.Join(s.P.CreateJobsDir(), e.Name())
			b, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var rec CreateJobRecord
			if err := json.Unmarshal(b, &rec); err != nil || rec.Name == "" {
				continue
			}
			if rec.Status == CreateJobRunning {
				rec.Status = CreateJobInterrupted
				rec.JobID = ""
				if rec.Error == "" {
					rec.Error = "interrupted by daemon or host restart; resume to continue"
				}
				rec.UpdatedAt = now
				_ = s.persistCreateRecordLocked(&rec)
			}
			s.createRecords[rec.Name] = &rec
		}
	})
}

func (s *Server) persistCreateRecordLocked(rec *CreateJobRecord) error {
	if s.P == nil || rec == nil || rec.Name == "" {
		return nil
	}
	if err := os.MkdirAll(s.P.CreateJobsDir(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(s.P.CreateJobFile(rec.Name), data, 0o600)
}

func (s *Server) removeCreateRecordLocked(name string) {
	delete(s.createRecords, name)
	if s.P != nil && name != "" {
		_ = os.Remove(s.P.CreateJobFile(name))
	}
}

func (s *Server) waitCreatePipelines(timeout time.Duration) {
	s.createMu.Lock()
	dones := make([]chan struct{}, 0, len(s.createActive))
	for _, a := range s.createActive {
		dones = append(dones, a.done)
	}
	s.createMu.Unlock()
	if len(dones) == 0 {
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for _, ch := range dones {
		select {
		case <-ch:
		case <-deadline.C:
			return
		}
	}
}

func createPipelineStepSpecs(req CreatePipelineRequest) []progress.StepSpec {
	specs := []progress.StepSpec{
		{ID: "image", Label: "Image"},
		{ID: "disk", Label: "Disk", HistoryKey: "create:disk"},
	}
	if req.Exit != "" && req.Exit != exit.RouteDefault {
		specs = append(specs, progress.StepSpec{ID: "route", Label: "Exit route"})
	}
	if !req.AppConfig.empty() {
		specs = append(specs, progress.StepSpec{ID: "app_config", Label: "App settings"})
	}
	if req.Start {
		specs = append(specs,
			progress.StepSpec{ID: "gateway", Label: "Gateway and route", HistoryKey: "create:gateway"},
			progress.StepSpec{ID: "boot", Label: "Boot and cloud-init", HistoryKey: "create:boot"},
			progress.StepSpec{ID: "agent", Label: "Guest agent", HistoryKey: "create:agent"},
			progress.StepSpec{ID: "ready", Label: "Ready"},
		)
		if len(req.Apps) > 0 {
			specs = append(specs, progress.StepSpec{ID: "apps", Label: "Install apps"})
		}
	}
	return specs
}

func (s *Server) validateCreatePipeline(req *CreatePipelineRequest, isResume bool) (int, *APIError) {
	if err := vm.ValidateName(req.Name); err != nil {
		return 400, classifyError(400, err)
	}
	if req.ShareMode == "" {
		req.ShareMode = vm.SharePrivate
	}
	if req.ShareMode != vm.SharePrivate && req.ShareMode != vm.ShareGlobal && req.ShareMode != vm.ShareNone {
		return 400, classifyError(400, fmt.Errorf("share_mode must be private, global or none"))
	}
	if req.CPUs == 0 && s.Cfg != nil {
		req.CPUs = s.Cfg.Defaults.CPUs
	}
	if req.MemMB == 0 && s.Cfg != nil {
		req.MemMB = s.Cfg.Defaults.MemMB
	}
	if req.DiskGB == 0 && s.Cfg != nil {
		req.DiskGB = s.Cfg.Defaults.DiskGB
	}
	if req.CPUs == 0 {
		req.CPUs = 2
	}
	if req.MemMB == 0 {
		req.MemMB = 2048
	}
	if req.DiskGB == 0 {
		req.DiskGB = 20
	}
	if req.User == "" {
		req.User = "pvm"
	}
	if maxCPUs := qemu.MaxCPUs(runtime.GOOS); req.CPUs < 1 || req.CPUs > maxCPUs {
		return 400, classifyError(400, fmt.Errorf("cpus %d out of range [1,%d]", req.CPUs, maxCPUs))
	}
	if err := checkMemMB(req.MemMB, hostMemMB()); err != nil {
		return 400, classifyError(400, err)
	}
	if req.DiskGB < 1 || req.DiskGB > 4096 {
		return 400, classifyError(400, fmt.Errorf("disk_gb %d out of range [1,4096]", req.DiskGB))
	}
	if req.TZ != "" {
		if err := vm.ValidateTZ(req.TZ); err != nil {
			return 400, classifyError(400, err)
		}
	}
	if req.Locale != "" {
		l, err := vm.NormalizeLocale(req.Locale)
		if err != nil {
			return 400, classifyError(400, err)
		}
		req.Locale = l
	}
	if err := vm.ValidateSpec(&vm.Spec{User: req.User, GitEmail: req.GitEmail, GitName: req.GitName}, nil); err != nil {
		return 400, classifyError(400, err)
	}
	if _, err := image.Resolve(req.Image); err != nil {
		return 400, classifyError(400, err)
	}
	if req.QEMUBuild != "" && !validBuildID(req.QEMUBuild) {
		return 400, classifyError(400, fmt.Errorf("invalid QEMU build %q (want a pvm-qemu tag or official)", req.QEMUBuild))
	}
	pin := &vm.Spec{Name: req.Name, QEMUBuild: req.QEMUBuild}
	tc, accel, err := s.qemuFor(pin)
	if err != nil {
		return 409, classifyError(409, err)
	}
	if _, err := s.cpuProfile(pin, tc, accel); err != nil {
		return 500, classifyError(500, err)
	}
	if err := checkVirglRequest(req.Virgl, tc); err != nil {
		return 409, classifyError(409, err)
	}
	if err := checkVirglImage(req.Virgl, req.Image); err != nil {
		return 409, classifyError(409, err)
	}
	if req.Exit != "" && req.Exit != exit.RouteDefault {
		if err := s.checkRouteTarget(req.Exit); err != nil {
			return 400, classifyError(400, err)
		}
	}
	if err := req.AppConfig.validate(); err != nil {
		return 400, classifyError(400, err)
	}
	if len(req.Apps) > 0 {
		if !req.Start {
			return 400, classifyError(400, fmt.Errorf("installing apps requires starting the VM (cannot combine --apps with --no-start)"))
		}
		seen := map[string]bool{}
		dedup := make([]string, 0, len(req.Apps))
		for _, id := range req.Apps {
			if _, ok := s.lookupCatalogApp(id); !ok {
				return 400, classifyError(400, fmt.Errorf("unknown app %q; see `pvm app catalog`", id))
			}
			if !seen[id] {
				seen[id] = true
				dedup = append(dedup, id)
			}
		}
		req.Apps = dedup
	}

	if !isResume {
		if _, err := os.Lstat(s.P.VMDir(req.Name)); err == nil {
			ae := classifyError(409, fmt.Errorf("vm %q already exists", req.Name))
			ae.Code = "already_exists"
			s.createMu.Lock()
			if existing := s.createRecords[req.Name]; existing != nil && existing.Status != CreateJobRunning {
				ae.Message = fmt.Sprintf("vm %q has an unfinished creation (%s); resume it with `pvm create --resume %s` or remove it first", req.Name, existing.Status, req.Name)
				ae.NextAction = "pvm create --resume " + req.Name
			}
			s.createMu.Unlock()
			return 409, ae
		} else if !errors.Is(err, os.ErrNotExist) {
			return 500, classifyError(500, fmt.Errorf("inspect target VM directory: %w", err))
		}
	}
	return 0, nil
}

func (s *Server) handleCreateJobList(w http.ResponseWriter, r *http.Request) {
	s.initCreatePipelines()
	s.createMu.Lock()
	out := make([]CreateJobRecord, 0, len(s.createRecords))
	for _, rec := range s.createRecords {
		out = append(out, rec.clone())
	}
	s.createMu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, 200, out)
}

func (s *Server) handleCreateJobGet(w http.ResponseWriter, r *http.Request) {
	s.initCreatePipelines()
	name := r.PathValue("name")
	s.createMu.Lock()
	rec := s.createRecords[name]
	var cp CreateJobRecord
	ok := rec != nil
	if ok {
		cp = rec.clone()
	}
	s.createMu.Unlock()
	if !ok {
		writeErr(w, 404, fmt.Errorf("create job %q not found", name))
		return
	}
	writeJSON(w, 200, cp)
}

func (s *Server) handleCreateJobStart(w http.ResponseWriter, r *http.Request) {
	s.initCreatePipelines()
	var req CreatePipelineRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if code, ae := s.validateCreatePipeline(&req, false); ae != nil {
		created := false
		if req.Name != "" && s.P != nil {
			if _, err := os.Lstat(s.P.VMDir(req.Name)); err == nil {
				created = true
			}
		}
		ae.VMCreated = &created
		writeJSON(w, code, ae)
		return
	}

	s.createMu.Lock()
	if active := s.createActive[req.Name]; active != nil {
		s.createMu.Unlock()
		ae := &APIError{
			Message:    fmt.Sprintf("creation of %q is already running", req.Name),
			Code:       "state_conflict",
			NextAction: "pvm create --attach " + req.Name,
			HTTPStatus: 409,
		}
		writeJSON(w, 409, ae)
		return
	}
	now := time.Now()
	job := s.startJob("create", req.Name)
	rec := &CreateJobRecord{
		Name:           req.Name,
		JobID:          job.ID,
		Status:         CreateJobRunning,
		CurrentStep:    "image",
		CompletedSteps: []string{},
		Request:        req,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.persistCreateRecordLocked(rec); err != nil {
		s.createMu.Unlock()
		s.finishJob(job.ID, err)
		writeErr(w, 500, fmt.Errorf("persist create job: %w", err))
		return
	}
	s.createRecords[req.Name] = rec
	ctx, cancel := context.WithCancel(s.baseContext())
	active := &activeCreatePipeline{cancel: cancel, done: make(chan struct{})}
	s.createActive[req.Name] = active
	snap := rec.clone()
	s.createMu.Unlock()

	s.notifyState("create_job_start:" + req.Name)
	go s.runCreatePipeline(ctx, active, rec, job, false)
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleCreateJobResume(w http.ResponseWriter, r *http.Request) {
	s.initCreatePipelines()
	name := r.PathValue("name")
	s.createMu.Lock()
	rec := s.createRecords[name]
	if rec == nil {
		s.createMu.Unlock()
		writeErr(w, 404, fmt.Errorf("no interrupted or failed create job for %q", name))
		return
	}
	if s.createActive[name] != nil || rec.Status == CreateJobRunning {
		s.createMu.Unlock()
		ae := &APIError{
			Message:    fmt.Sprintf("creation of %q is already running", name),
			Code:       "state_conflict",
			NextAction: "pvm create --attach " + name,
			HTTPStatus: 409,
		}
		writeJSON(w, 409, ae)
		return
	}
	reqCopy := rec.Request
	s.createMu.Unlock()

	if code, ae := s.validateCreatePipeline(&reqCopy, true); ae != nil {
		writeJSON(w, code, ae)
		return
	}

	s.createMu.Lock()
	rec = s.createRecords[name]
	if rec == nil || s.createActive[name] != nil {
		s.createMu.Unlock()
		writeErr(w, 409, fmt.Errorf("create job %q state changed concurrently", name))
		return
	}
	job := s.startJob("create", name)
	rec.Request = reqCopy
	rec.JobID = job.ID
	rec.Status = CreateJobRunning
	rec.Error = ""
	rec.FailedStep = ""
	rec.Recovery = ""
	rec.UpdatedAt = time.Now()
	if err := s.persistCreateRecordLocked(rec); err != nil {
		s.createMu.Unlock()
		s.finishJob(job.ID, err)
		writeErr(w, 500, fmt.Errorf("persist create job: %w", err))
		return
	}
	ctx, cancel := context.WithCancel(s.baseContext())
	active := &activeCreatePipeline{cancel: cancel, done: make(chan struct{})}
	s.createActive[name] = active
	snap := rec.clone()
	s.createMu.Unlock()

	s.notifyState("create_job_resume:" + name)
	go s.runCreatePipeline(ctx, active, rec, job, true)
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) hasCreateJob(name string) bool {
	s.initCreatePipelines()
	s.createMu.Lock()
	defer s.createMu.Unlock()
	return s.createRecords[name] != nil || s.createActive[name] != nil
}

func (s *Server) isCreatePipelineActive(name string) bool {
	s.initCreatePipelines()
	s.createMu.Lock()
	defer s.createMu.Unlock()
	return s.createActive[name] != nil
}

func (s *Server) discardStoppedCreateRecord(name string) {
	s.initCreatePipelines()
	s.createMu.Lock()
	if s.createActive[name] != nil || s.createRecords[name] == nil {
		s.createMu.Unlock()
		return
	}
	s.removeCreateRecordLocked(name)
	s.createMu.Unlock()
	s.notifyState("create_job_cancelled:" + name)
}

func (s *Server) handleCreateJobCancel(w http.ResponseWriter, r *http.Request) {
	s.initCreatePipelines()
	name := r.PathValue("name")
	deleteVM := r.URL.Query().Get("delete") == "1" || r.URL.Query().Get("delete") == "true"
	if !deleteVM && r.ContentLength > 0 {
		var body struct {
			Delete bool `json:"delete"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			deleteVM = body.Delete
		}
	}
	s.createMu.Lock()
	rec := s.createRecords[name]
	active := s.createActive[name]
	if rec == nil && active == nil {
		s.createMu.Unlock()
		writeErr(w, 404, fmt.Errorf("create job %q not found", name))
		return
	}
	if active != nil {
		active.explicitCancel.Store(true)
		active.cancel()
		done := active.done
		s.createMu.Unlock()
		s.cancelAgentInstall(name)
		// Wait until the pipeline goroutine actually exits so the caller is
		// never told creation stopped while it is still mutating state or disk.
		select {
		case <-done:
		case <-r.Context().Done():
			writeErr(w, 499, fmt.Errorf("create job %q is still stopping; cancellation continues in background", name))
			return
		}
		s.createMu.Lock()
		s.removeCreateRecordLocked(name)
		s.createMu.Unlock()
	} else {
		s.removeCreateRecordLocked(name)
		s.createMu.Unlock()
		s.notifyState("create_job_cancelled:" + name)
	}
	if !deleteVM {
		writeJSON(w, 200, map[string]any{"cancelled": name, "deleted": false})
		return
	}
	// Premise: validateCreatePipeline refuses to start when VMDir(name) already
	// exists, and handleCreate refuses while a create job/checkpoint exists for
	// name, so any VM files or cluster membership present for name were created
	// by this create job.
	deleted, err := s.deleteVMForCancel(name)
	if err != nil {
		writeErr(w, 500, fmt.Errorf("create job %q was cancelled, but deleting VM %q failed (%v); remove it with `pvm rm %s -y`", name, name, err, name))
		return
	}
	if deleted {
		s.notifyState("vm_deleted:" + name)
	}
	writeJSON(w, 200, map[string]any{"cancelled": name, "deleted": deleted})
}

func (s *Server) runCreatePipeline(ctx context.Context, active *activeCreatePipeline, rec *CreateJobRecord, job *Job, isResume bool) {
	defer func() {
		active.cancel()
		s.createMu.Lock()
		if s.createActive[rec.Name] == active {
			delete(s.createActive, rec.Name)
		}
		s.createMu.Unlock()
		close(active.done)
	}()

	req := rec.Request
	specs := createPipelineStepSpecs(req)

	// Replay retained log lines into the new job on resume so re-attaching
	// clients see prior output.
	if isResume {
		s.createMu.Lock()
		priorLogs := append([]CreateJobLog(nil), rec.Logs...)
		s.createMu.Unlock()
		for _, lg := range priorLogs {
			s.publishJobEvent(job.ID, progress.Event{
				Type:   progress.EventLog,
				Op:     "create",
				Target: req.Name,
				JobID:  job.ID,
				StepID: lg.StepID,
				Line:   lg.Line,
				At:     time.Now(),
			})
		}
	}

	var logMu sync.Mutex
	tr := progress.NewTracker("create", req.Name, specs, s.stepHistory(), func(ev progress.Event) {
		s.publishJobEvent(job.ID, ev)
		logMu.Lock()
		s.createMu.Lock()
		if ev.Type == progress.EventLog && ev.Line != "" {
			rec.Logs = append(rec.Logs, CreateJobLog{StepID: ev.StepID, Line: ev.Line})
			if len(rec.Logs) > maxCreateJobLogs {
				rec.Logs = append([]CreateJobLog(nil), rec.Logs[len(rec.Logs)-maxCreateJobLogs:]...)
			}
		}
		if len(ev.Steps) > 0 {
			rec.Steps = progress.CloneSteps(ev.Steps)
		}
		if ev.StepID != "" {
			rec.CurrentStep = ev.StepID
		}
		rec.UpdatedAt = time.Now()
		s.createMu.Unlock()
		logMu.Unlock()
	})
	tr.SetJobID(job.ID)

	hasCompleted := func(stepID string) bool {
		s.createMu.Lock()
		defer s.createMu.Unlock()
		return slices.Contains(rec.CompletedSteps, stepID)
	}
	markCompleted := func(stepID string) {
		s.createMu.Lock()
		if !slices.Contains(rec.CompletedSteps, stepID) {
			rec.CompletedSteps = append(rec.CompletedSteps, stepID)
		}
		rec.UpdatedAt = time.Now()
		_ = s.persistCreateRecordLocked(rec)
		s.createMu.Unlock()
		s.notifyState("create_job_step:" + req.Name + ":" + stepID)
	}
	setVMCreated := func(v bool) {
		s.createMu.Lock()
		rec.VMCreated = v
		rec.UpdatedAt = time.Now()
		_ = s.persistCreateRecordLocked(rec)
		s.createMu.Unlock()
	}

	finishErr := func(stepID, code, recovery string, err error) {
		if stepID == "" {
			stepID = tr.ActiveStep()
		}
		if stepID == "" {
			stepID = "image"
		}
		s.createMu.Lock()
		vmCreated := rec.VMCreated
		if !vmCreated && s.P != nil {
			if _, statErr := os.Lstat(s.P.VMDir(req.Name)); statErr == nil {
				vmCreated = true
				rec.VMCreated = true
			}
		}
		explicit := active.explicitCancel.Load()
		daemonStopping := !explicit && s.baseContext().Err() != nil
		switch {
		case explicit:
			s.removeCreateRecordLocked(req.Name)
			s.createMu.Unlock()
			tr.Fail(stepID, progress.ErrInfo{
				Code:       "cancelled",
				Message:    "creation cancelled",
				FailedStep: stepID,
				VMCreated:  progress.BoolPtr(vmCreated),
			})
			s.finishJob(job.ID, errors.New("creation cancelled"))
			s.notifyState("create_job_cancelled:" + req.Name)
		case daemonStopping:
			rec.Status = CreateJobInterrupted
			rec.JobID = ""
			rec.Error = "interrupted by daemon shutdown; resume to continue"
			rec.UpdatedAt = time.Now()
			_ = s.persistCreateRecordLocked(rec)
			s.createMu.Unlock()
			tr.Fail(stepID, progress.ErrInfo{
				Code:       "interrupted",
				Message:    rec.Error,
				FailedStep: stepID,
				VMCreated:  progress.BoolPtr(vmCreated),
				NextAction: "pvm create --resume " + req.Name,
				Retryable:  true,
			})
			s.finishJob(job.ID, errors.New(rec.Error))
		default:
			rec.Status = CreateJobFailed
			rec.FailedStep = stepID
			rec.Error = err.Error()
			rec.Recovery = recovery
			rec.UpdatedAt = time.Now()
			_ = s.persistCreateRecordLocked(rec)
			s.createMu.Unlock()
			if code == "" {
				code = "create_failed"
			}
			tr.Fail(stepID, progress.ErrInfo{
				Code:       code,
				Message:    err.Error(),
				FailedStep: stepID,
				VMCreated:  progress.BoolPtr(vmCreated),
				Recovery:   recovery,
				NextAction: "pvm create --resume " + req.Name,
				Retryable:  true,
			})
			s.finishJob(job.ID, err)
			s.notifyState("create_job_failed:" + req.Name)
		}
	}

	// Step 1: image (fetch base or bake golden)
	basePath, goldenVer, argsPending, kernelArgs, tc, err := s.pipelineEnsureImage(ctx, req, tr, isResume && hasCompleted("image"))
	if err != nil {
		failedStep := tr.ActiveStep()
		if failedStep == "" {
			failedStep = "image"
		}
		code := "image_error"
		if strings.HasPrefix(failedStep, "image/") {
			code = "bake_failed"
		}
		finishErr(failedStep, code, "", err)
		return
	}
	markCompleted("image")

	// Step 2: disk (cluster allocation + overlay disk + cloud-init seed)
	var spec *vm.Spec
	if isResume && hasCompleted("disk") {
		if existing, lerr := vm.Load(s.P, req.Name); lerr == nil {
			spec = existing
			s.cacheSpec(spec)
			setVMCreated(true)
			tr.Done("disk", "already created", false)
		}
	}
	if spec == nil {
		if err := ctx.Err(); err != nil {
			finishErr("disk", "cancelled", "", err)
			return
		}
		tr.Start("disk", filepath.Base(basePath))
		var derr error
		spec, derr = s.pipelineCreateDisk(req, basePath, goldenVer, argsPending, kernelArgs, tc)
		if derr != nil {
			finishErr("disk", "disk_failed", "", derr)
			return
		}
		setVMCreated(true)
		tr.Done("disk", fmt.Sprintf("overlay + cloud-init (ip=%s)", spec.IP), true)
		markCompleted("disk")
	}

	// Step 3: route (before first boot so the VM never sends traffic via another exit)
	if req.Exit != "" && req.Exit != exit.RouteDefault {
		if isResume && hasCompleted("route") {
			tr.Done("route", "already configured", false)
		} else {
			if err := ctx.Err(); err != nil {
				finishErr("route", "cancelled", "", err)
				return
			}
			tr.Start("route", req.Exit)
			if _, updated, _, _, rerr := s.setVMRoute(req.Name, req.Exit); rerr != nil {
				finishErr("route", "route_failed", "start", rerr)
				return
			} else if updated != nil {
				spec = updated
			}
			tr.Done("route", req.Exit, false)
			markCompleted("route")
		}
	}

	// Step 4: app_config
	if !req.AppConfig.empty() {
		if isResume && hasCompleted("app_config") {
			tr.Done("app_config", "already configured", false)
		} else {
			if err := ctx.Err(); err != nil {
				finishErr("app_config", "cancelled", "", err)
				return
			}
			tr.Start("app_config", "applying app settings")
			if _, _, aerr := s.applyAppConfig(ctx, req.Name, req.AppConfig); aerr != nil {
				finishErr("app_config", "app_config_failed", "start", aerr)
				return
			}
			tr.Done("app_config", "configured", false)
			markCompleted("app_config")
		}
	}

	// Step 5: start & readiness (gateway -> boot -> agent -> ready)
	if req.Start {
		alreadyReady := false
		if isResume && hasCompleted("ready") {
			if st, rerr := s.instance(spec).Running(); rerr == nil && st != nil && s.vmReady(spec.Name) {
				alreadyReady = true
				for _, id := range []string{"gateway", "boot", "agent", "ready"} {
					tr.Done(id, "already ready", false)
				}
			}
		}
		if !alreadyReady {
			if err := ctx.Err(); err != nil {
				finishErr("gateway", "cancelled", "start", err)
				return
			}
			if err := s.pipelineEnsureGatewayBaseImage(ctx, req); err != nil {
				finishErr("gateway", "image_error", "start", err)
				return
			}
			if serr := s.pipelineStartAndWait(ctx, spec, tr); serr != nil {
				failedStep := tr.ActiveStep()
				if failedStep == "" {
					failedStep = "boot"
				}
				recovery := "restart"
				code := "provision_failed"
				var ciErr *cloudInitError
				if errors.As(serr, &ciErr) {
					recovery = "recreate"
					code = "cloud_init_failed"
				}
				finishErr(failedStep, code, recovery, serr)
				return
			}
			markCompleted("ready")
		}
	}

	// Step 6: install catalog apps
	if req.Start && len(req.Apps) > 0 {
		if isResume && hasCompleted("apps") {
			tr.Done("apps", "already installed", false)
		} else {
			if err := ctx.Err(); err != nil {
				finishErr("apps", "cancelled", "start", err)
				return
			}
			if aerr := s.pipelineInstallApps(ctx, spec, req.Apps, req.Exit, tr); aerr != nil {
				failedStep := tr.ActiveStep()
				if failedStep == "" {
					failedStep = "apps"
				}
				finishErr(failedStep, "app_install_failed", "start", aerr)
				return
			}
			markCompleted("apps")
		}
	}

	s.createMu.Lock()
	s.removeCreateRecordLocked(req.Name)
	s.createMu.Unlock()

	tr.Complete("completed", map[string]any{
		"vm":         req.Name,
		"ip":         spec.IP,
		"ready":      req.Start,
		"vm_created": true,
	})
	s.finishJob(job.ID, nil)
	s.notifyState("create_job_done:" + req.Name)
}

func (s *Server) pipelineEnsureImage(ctx context.Context, req CreatePipelineRequest, tr *progress.Tracker, skipIfReady bool) (basePath string, goldenVer int, argsPending bool, kernelArgs string, tc *qemu.Toolchain, err error) {
	ref, err := image.Resolve(req.Image)
	if err != nil {
		return "", 0, false, "", nil, err
	}
	pin := &vm.Spec{Name: req.Name, QEMUBuild: req.QEMUBuild}
	tc, accel, err := s.qemuFor(pin)
	if err != nil {
		return "", 0, false, "", nil, err
	}
	prof, err := s.cpuProfile(pin, tc, accel)
	if err != nil {
		return "", 0, false, "", nil, err
	}
	kernelArgs = prof.KernelArgs()
	argsPending = kernelArgs != ""

	var router *hostegress.Router
	openRouter := func() (*hostegress.Router, error) {
		if router != nil {
			return router, nil
		}
		if s.P == nil {
			return nil, nil
		}
		r, rerr := hostegress.Open(ctx, s.P, req.Exit)
		if rerr != nil {
			return nil, fmt.Errorf("open create egress %q: %w", req.Exit, rerr)
		}
		router = r
		return router, nil
	}
	defer func() {
		if router != nil {
			router.Close()
		}
	}()

	base := filepath.Join(s.P.Images, fmt.Sprintf("%s-%s.qcow2", imageFileStem(req.Image), native.Arch))
	if req.NoGolden {
		if fi, statErr := os.Stat(base); statErr == nil {
			if skipIfReady {
				tr.Done("image", fmt.Sprintf("cached base (%d MiB)", fi.Size()>>20), false)
			} else {
				tr.Start("image", req.Image)
				tr.Done("image", fmt.Sprintf("cached base (%d MiB)", fi.Size()>>20), false)
			}
			return base, 0, argsPending, kernelArgs, tc, nil
		}
		tr.Start("image", ref.FileName())
		var baseTotal int64 = -1
		var lastDone int64 = -1
		onBytes := func(done, total int64, cached bool) {
			if cached {
				tr.Done("image", fmt.Sprintf("cached base (%d MiB)", total>>20), false)
				return
			}
			if baseTotal < 0 || (baseTotal == 0 && total > 0) || done < lastDone {
				baseTotal = total
				lastDone = done
				tr.SetByteBase("image", done, total, ref.FileName())
				return
			}
			lastDone = done
			tr.UpdateBytes("image", done, total, ref.FileName())
		}
		var fetched string
		if s.fetchBaseImage != nil {
			fetched, err = s.fetchBaseImage(ctx, ref, s.P.Images, onBytes)
		} else {
			r, rerr := openRouter()
			if rerr != nil {
				return "", 0, false, "", nil, rerr
			}
			var client *http.Client
			if r != nil {
				client = r.HTTPClient(30 * time.Second)
			}
			fetched, err = image.FetchWithClientContext(ctx, client, ref, s.P.Images, io.Discard, onBytes)
		}
		if err != nil {
			return "", 0, false, "", nil, fmt.Errorf("fetch base image: %w", err)
		}
		tr.Done("image", "downloaded "+ref.FileName(), false)
		return fetched, 0, argsPending, kernelArgs, tc, nil
	}

	distro, version, _ := strings.Cut(req.Image, ":")
	if distro != "" {
		g, gerr := image.LatestGolden(s.P.Images, distro, version)
		if gerr != nil {
			return "", 0, false, "", nil, fmt.Errorf("read golden image catalog: %w", gerr)
		}
		if g != nil {
			gPath := filepath.Join(image.GoldenDir(s.P.Images), g.File)
			if fi, statErr := os.Stat(gPath); statErr == nil {
				detail := fmt.Sprintf("cached %s golden v%d (%.1f GB)", req.Image, g.Version, float64(fi.Size())/1e9)
				if !skipIfReady {
					tr.Start("image", req.Image)
				}
				tr.Done("image", detail, false)
				return gPath, g.Version, !g.BootsWith(kernelArgs), kernelArgs, tc, nil
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return "", 0, false, "", nil, err
	}
	tr.Start("image", "baking "+req.Image+" (one-time)")
	tr.SetNested("image", image.BakeStepSpecs(ref.Distro))
	bakeOpts := &image.BakeOptions{
		Ctx:        ctx,
		Spec:       req.Image,
		P:          s.P,
		TC:         tc,
		Accel:      accel,
		Out:        io.Discard,
		FetchBase:  true,
		Tracker:    tr,
		StepPrefix: "image",
		BuildCPUs:  4,
		BuildMem:   6144,
		BuildDisk:  25,
		Proxy:      image.ProxyConfigFromEnv(),
	}
	if s.bakeImage == nil {
		r, rerr := openRouter()
		if rerr != nil {
			return "", 0, false, "", nil, rerr
		}
		if r != nil {
			bakeOpts.HTTPClient = r.HTTPClient(30 * time.Second)
			if !r.IsDirect() {
				proxyAddr, closeProxy, perr := r.StartHTTPProxy()
				if perr != nil {
					return "", 0, false, "", nil, fmt.Errorf("start host egress proxy for golden bake: %w", perr)
				}
				defer closeProxy()
				bakeOpts.RestrictNetwork = true
				bakeOpts.ReverseProxyAddr = proxyAddr
				bakeOpts.Proxy = image.ProxyConfig{
					HTTPProxy:    "http://127.0.0.1:18080",
					HTTPSProxy:   "http://127.0.0.1:18080",
					AllProxy:     "http://127.0.0.1:18080",
					NoProxy:      "127.0.0.1,localhost",
					KeepLoopback: true,
				}
			}
		}
	}
	var entry *image.GoldenEntry
	if s.bakeImage != nil {
		entry, err = s.bakeImage(bakeOpts)
	} else {
		entry, err = image.Bake(bakeOpts)
	}
	if err != nil {
		return "", 0, false, "", nil, fmt.Errorf("golden bake failed: %w", err)
	}
	tr.Done("image", fmt.Sprintf("baked %s golden v%d", req.Image, entry.Version), false)
	gPath := filepath.Join(image.GoldenDir(s.P.Images), entry.File)
	return gPath, entry.Version, !entry.BootsWith(kernelArgs), kernelArgs, tc, nil
}

func (s *Server) pipelineCreateDisk(req CreatePipelineRequest, basePath string, goldenVer int, argsPending bool, kernelArgs string, tc *qemu.Toolchain) (*vm.Spec, error) {
	lock := qemu.LockVM(req.Name)
	lock.Lock()
	defer lock.Unlock()

	if _, err := os.Lstat(s.P.VMDir(req.Name)); err == nil {
		if existing, lerr := vm.Load(s.P, req.Name); lerr == nil {
			s.cacheSpec(existing)
			return existing, nil
		}
		// Partial/corrupt VM directory from a crash mid-disk; clean up before recreating.
		_ = vm.Delete(s.P, req.Name)
	}
	s.resetStages(req.Name)
	cl, err := s.Clusters.Ensure(cluster.DefaultClusterID)
	if err != nil {
		return nil, err
	}
	vnet, err := s.Clusters.AddVM(cl.ID, req.Name)
	if err != nil {
		return nil, err
	}
	s.stage(req.Name, "cluster", cl.Gateway)

	spec := &vm.Spec{
		Name: req.Name, Image: req.Image, Role: "user", User: req.User,
		GuestUID: vm.HostUID(),
		CPUs:     req.CPUs, MemMB: req.MemMB, DiskGB: req.DiskGB,
		BaseDisk: basePath, Mounts: []vm.GuestMount{}, Golden: goldenVer, GPU: true, Balloon: true,
		KernelArgs: kernelArgs, KernelArgsPending: argsPending,
		ClusterID: cl.ID, IP: vnet.IP, MAC: vnet.MAC,
		TZ: req.TZ, Locale: req.Locale,
		GitEmail: req.GitEmail, GitName: req.GitName,
		SmbiosSpoof: req.SmbiosSpoof, ShareMode: req.ShareMode,
		QEMUBuild: req.QEMUBuild, Virgl: req.Virgl,
	}
	createStart := time.Now()
	if err := vm.Create(s.P, tc, spec); err != nil {
		if lerr := s.removeVMMember(cl.ID, req.Name); lerr != nil {
			return nil, fmt.Errorf("create failed (%v) and membership cleanup is incomplete (%v)", err, lerr)
		}
		return nil, err
	}
	s.stage(req.Name, "disk+seed", fmt.Sprintf("%s (%.1fs)", filepath.Base(basePath), time.Since(createStart).Seconds()))
	s.cacheSpec(spec)
	return spec, nil
}

func (s *Server) pipelineStartAndWait(ctx context.Context, spec *vm.Spec, tr *progress.Tracker) error {
	lock := qemu.LockVM(spec.Name)
	lock.Lock()
	fresh, err := vm.Load(s.P, spec.Name)
	if err == nil {
		spec = fresh
	}
	running, rerr := s.instance(spec).Running()
	if rerr != nil {
		lock.Unlock()
		return rerr
	}
	if running == nil {
		bootStart := time.Now()
		_, man, serr := s.startVMWithProgress(ctx, spec, tr)
		if serr != nil {
			lock.Unlock()
			return serr
		}
		if man != nil {
			if ferr := s.finishRestore(spec, s.instance(spec)); ferr != nil {
				lock.Unlock()
				return ferr
			}
		}
		s.stage(spec.Name, "boot", fmt.Sprintf("qemu pid up (%.1fs)", time.Since(bootStart).Seconds()))
	} else {
		tr.Done("gateway", "route active", false)
		tr.Start("boot", "VM running; waiting for guest readiness")
	}
	lock.Unlock()

	if s.vmReady(spec.Name) {
		tr.Done("boot", "ready", false)
		tr.Done("agent", "ready", false)
		tr.Done("ready", "SSH, provisioning and guest agent ready", false)
		return nil
	}

	bin := s.P.AgentBin()
	if _, err := os.Stat(bin); err != nil {
		s.setVMRecovery(spec.Name, "restart")
		return fmt.Errorf("guest agent asset unavailable: %w", err)
	}

	task := s.beginAgentInstall(spec.Name)
	stopWatch := context.AfterFunc(ctx, task.cancel)
	defer func() {
		stopWatch()
		s.finishAgentInstall(spec.Name, task)
	}()

	if err := s.installAgentGenerationWithProgress(task.ctx, spec, bin, task.seq, tr); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("create pipeline: agent install into %s failed: %v", spec.Name, err)
		return err
	}
	tr.Done("ready", "SSH, provisioning and guest agent ready", false)
	return nil
}

// pipelineEnsureGatewayBaseImage ensures a gateway-compatible Ubuntu base image
// is present when the first VM created is a non-Ubuntu image (e.g. Debian),
// fetching ubuntu:26.04 through the selected create egress.
func (s *Server) pipelineEnsureGatewayBaseImage(ctx context.Context, req CreatePipelineRequest) error {
	if s.P == nil || s.fetchBaseImage != nil || s.bakeImage != nil {
		return nil
	}
	for _, spec := range []string{"ubuntu-26.04", "ubuntu-24.04", "ubuntu-22.04"} {
		cand := filepath.Join(s.P.Images, fmt.Sprintf("%s-%s.qcow2", spec, native.Arch))
		if _, err := os.Stat(cand); err == nil {
			return nil
		}
	}
	ref, err := image.Resolve("ubuntu:26.04")
	if err != nil {
		return err
	}
	router, err := hostegress.Open(ctx, s.P, req.Exit)
	if err != nil {
		return fmt.Errorf("open create egress %q for gateway base image: %w", req.Exit, err)
	}
	defer router.Close()
	if _, err := image.FetchWithClientContext(ctx, router.HTTPClient(30*time.Second), ref, s.P.Images, io.Discard, nil); err != nil {
		return fmt.Errorf("fetch gateway base image ubuntu:26.04: %w", err)
	}
	return nil
}

func (s *Server) pipelineInstallApps(ctx context.Context, spec *vm.Spec, ids []string, via string, tr *progress.Tracker) error {
	var list []apps.App
	for _, id := range ids {
		a, ok := s.lookupCatalogApp(id)
		if !ok && s.P != nil && catalogApp == nil {
			store, cleanup, serr := s.appStoreWithVia(ctx, via)
			if serr != nil {
				return serr
			}
			_, ierr := store.InstallPlugin(ctx, id, "", false, false)
			cleanup()
			if ierr == nil {
				a, ok = s.lookupCatalogApp(id)
			}
		}
		if !ok {
			return fmt.Errorf("unknown app %q", id)
		}
		list = append(list, a)
	}
	v, _ := s.apps.installs.LoadOrStore(spec.Name, &sync.Mutex{})
	installs := v.(*sync.Mutex)
	installs.Lock()
	defer installs.Unlock()

	ac, err := s.agentClientContext(ctx, spec.Name)
	if err != nil {
		return fmt.Errorf("agent of %s: %w", spec.Name, err)
	}
	needXpra := false
	for _, a := range list {
		if a.Window {
			needXpra = true
			break
		}
	}
	var subSpecs []progress.StepSpec
	if needXpra {
		subSpecs = append(subSpecs, progress.StepSpec{ID: "xpra", Label: "Xpra app support", HistoryKey: "app_install:xpra"})
	}
	for _, a := range list {
		label := a.Name
		if label == "" {
			label = a.ID
		}
		subSpecs = append(subSpecs, progress.StepSpec{ID: a.ID, Label: label})
	}
	tr.Start("apps", "")
	tr.SetNested("apps", subSpecs)
	for _, a := range list {
		tr.SetNested("apps/"+a.ID, a.ProgressSteps())
	}

	if needXpra {
		tr.Start("apps/xpra", "checking app support")
		pctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		lock := s.appLock(spec.Name)
		lock.Lock()
		installedXpra, err := s.prepareAppSupport(pctx, spec, func(l string) {
			if !strings.HasPrefix(l, "[pvm:") {
				tr.Log("apps/xpra", l)
			}
		})
		lock.Unlock()
		cancel()
		if err != nil {
			return err
		}
		if installedXpra {
			tr.Done("apps/xpra", "installed", true)
		} else {
			tr.Done("apps/xpra", "already installed", false)
		}
	}

	already := map[string]bool{}
	if st, err := s.loadAppState(spec.Name); err == nil {
		for _, id := range st.Installed {
			already[id] = true
		}
	}

	for _, a := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		if already[a.ID] {
			tr.Done("apps/"+a.ID, "already installed", false)
			continue
		}
		tr.Start("apps/"+a.ID, "")
		appSteps := a.ProgressSteps()
		curSub := ""
		if len(appSteps) > 0 {
			curSub = appSteps[0].ID
			tr.Start("apps/"+a.ID+"/"+curSub, "")
		}
		outFn := func(l string) {
			if sub, ok := strings.CutPrefix(l, "[pvm:step] "); ok {
				sub = strings.TrimSpace(sub)
				if curSub != "" && curSub != sub {
					tr.Done("apps/"+a.ID+"/"+curSub, "", true)
				}
				curSub = sub
				tr.Start("apps/"+a.ID+"/"+sub, "")
				return
			}
			if sub, ok := strings.CutPrefix(l, "[pvm:skip] "); ok {
				sub = strings.TrimSpace(sub)
				tr.Skip("apps/"+a.ID+"/"+sub, "already installed")
				if curSub == sub {
					curSub = ""
				}
				return
			}
			stepPath := "apps/" + a.ID
			if curSub != "" {
				stepPath = "apps/" + a.ID + "/" + curSub
			}
			tr.Log(stepPath, l)
		}
		if err := s.installCatalogAppScript(ctx, spec, ac, a, outFn); err != nil {
			return fmt.Errorf("install %s in %s: %w", a.ID, spec.Name, err)
		}
		if curSub != "" {
			tr.Done("apps/"+a.ID+"/"+curSub, "", true)
		}
		tr.Done("apps/"+a.ID, "installed", false)
	}
	tr.Done("apps", "installed", false)
	return nil
}
