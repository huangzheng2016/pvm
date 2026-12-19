package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/huangzheng2016/pvm/internal/progress"
)

const (
	JobRunning   = "running"
	JobCompleted = "completed"
	JobFailed    = "failed"

	maxRetainedJobs   = 256
	maxRetainedEvents = 256
)

// Job tracks a long-running daemon operation so agents, the CLI, and PVM
// Desktop can wait, poll, or stream progress events by ID.
type Job struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	VM         string          `json:"vm"`
	Status     string          `json:"status"`
	Stage      string          `json:"stage,omitempty"`
	Detail     string          `json:"detail,omitempty"`
	StepID     string          `json:"step_id,omitempty"`
	Steps      []progress.Step `json:"steps,omitempty"`
	ETASec     *int64          `json:"eta_sec,omitempty"`
	FailedStep string          `json:"failed_step,omitempty"`
	Recovery   string          `json:"recovery,omitempty"`
	Error      *APIError       `json:"error,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`

	done   chan struct{}
	events []progress.Event
	subs   map[chan progress.Event]struct{}
}

func (j *Job) snapshot() Job {
	cp := *j
	cp.done = nil
	cp.events = nil
	cp.subs = nil
	cp.Steps = progress.CloneSteps(j.Steps)
	if j.ETASec != nil {
		v := *j.ETASec
		cp.ETASec = &v
	}
	return cp
}

func (s *Server) stepHistory() *progress.History {
	s.stepHistOnce.Do(func() {
		if s.P != nil {
			s.stepHist = progress.NewHistory(s.P.StepTimes(), s.P.StepTimesLock())
		} else {
			s.stepHist = progress.NewHistory("", "")
		}
	})
	return s.stepHist
}

func (s *Server) startJob(kind, vmName string) *Job {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	j := &Job{
		ID:        hex.EncodeToString(b),
		Kind:      kind,
		VM:        vmName,
		Status:    JobRunning,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		done:      make(chan struct{}),
		subs:      map[chan progress.Event]struct{}{},
	}
	s.jobsMu.Lock()
	if s.jobs == nil {
		s.jobs = map[string]*Job{}
		s.vmJob = map[string]string{}
	}
	s.jobs[j.ID] = j
	if vmName != "" {
		s.vmJob[vmName] = j.ID
	}
	s.jobOrder = append(s.jobOrder, j.ID)
	for len(s.jobOrder) > maxRetainedJobs {
		old := s.jobOrder[0]
		s.jobOrder = s.jobOrder[1:]
		if s.jobs[old] != nil && s.jobs[old].Status != JobRunning {
			delete(s.jobs, old)
		}
	}
	s.jobsMu.Unlock()

	if vmName != "" {
		s.progMu.Lock()
		st := s.vmStatusLocked(vmName)
		st.CurrentJob = j.ID
		s.persistVMStatusLocked(vmName, false)
		s.progMu.Unlock()
	}
	return j
}

func (s *Server) publishJobEvent(id string, ev progress.Event) {
	if id == "" {
		return
	}
	ev.JobID = id
	cp := ev.Clone()
	s.jobsMu.Lock()
	j := s.jobs[id]
	if j == nil {
		s.jobsMu.Unlock()
		return
	}
	j.UpdatedAt = time.Now()
	if cp.StepID != "" {
		j.StepID = cp.StepID
	}
	if len(cp.Steps) > 0 {
		j.Steps = progress.CloneSteps(cp.Steps)
	}
	if cp.Type == progress.EventProgress || cp.Type == progress.EventResult || cp.Type == progress.EventError {
		if cp.ETASec != nil {
			v := *cp.ETASec
			j.ETASec = &v
		} else {
			j.ETASec = nil
		}
	}
	if cp.Error != nil {
		j.FailedStep = cp.Error.FailedStep
		if cp.Error.Recovery != "" {
			j.Recovery = cp.Error.Recovery
		}
	}
	j.events = append(j.events, cp)
	if len(j.events) > maxRetainedEvents {
		j.events = append([]progress.Event(nil), j.events[len(j.events)-maxRetainedEvents:]...)
	}
	for ch := range j.subs {
		select {
		case ch <- cp.Clone():
		default:
			// Slow subscriber: drop oldest non-terminal event if full.
		}
	}
	s.jobsMu.Unlock()
}

func (s *Server) updateJob(vmName, stage, detail string) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	if j := s.jobs[s.vmJob[vmName]]; j != nil && j.Status == JobRunning {
		j.Stage = stage
		j.Detail = detail
		j.UpdatedAt = time.Now()
	}
}

func (s *Server) finishJob(id string, err error) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	j := s.jobs[id]
	if j == nil || j.Status != JobRunning {
		return
	}
	j.UpdatedAt = time.Now()
	if err != nil {
		j.Status = JobFailed
		j.Error = classifyError(http.StatusInternalServerError, err)
		if j.FailedStep != "" && j.Error.FailedStep == "" {
			j.Error.FailedStep = j.FailedStep
		}
		if j.Recovery != "" && j.Error.Recovery == "" {
			j.Error.Recovery = j.Recovery
		}
	} else {
		j.Status = JobCompleted
		j.Stage = "ready"
		j.ETASec = nil
	}
	for ch := range j.subs {
		close(ch)
		delete(j.subs, ch)
	}
	close(j.done)
}

func (s *Server) getJob(id string) (*Job, bool) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return nil, false
	}
	cp := j.snapshot()
	return &cp, true
}

func (s *Server) waitJob(id string, d time.Duration) (*Job, error) {
	s.jobsMu.Lock()
	j := s.jobs[id]
	s.jobsMu.Unlock()
	if j == nil {
		return nil, &APIError{Message: "job " + id + " not found", Code: "job_not_found", NextAction: "pvm job ls", HTTPStatus: http.StatusNotFound}
	}
	if d <= 0 || j.Status != JobRunning {
		cp := j.snapshot()
		return &cp, nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-j.done:
		cp := j.snapshot()
		return &cp, nil
	case <-timer.C:
		return nil, &APIError{
			Message:    "job " + id + " still running after " + d.String(),
			Code:       "wait_timeout",
			NextAction: "pvm job " + id + " --wait",
			Retryable:  true,
			HTTPStatus: http.StatusGatewayTimeout,
		}
	}
}

func (s *Server) subscribeJob(id string) (backlog []progress.Event, ch <-chan progress.Event, unsub func(), err error) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return nil, nil, nil, &APIError{Message: "job " + id + " not found", Code: "job_not_found", NextAction: "pvm job ls", HTTPStatus: http.StatusNotFound}
	}
	backlog = make([]progress.Event, 0, len(j.events)+1)
	for _, ev := range j.events {
		backlog = append(backlog, ev.Clone())
	}
	if len(backlog) == 0 && len(j.Steps) > 0 {
		backlog = append(backlog, progress.Event{
			Type:   progress.EventProgress,
			Op:     j.Kind,
			Target: j.VM,
			JobID:  j.ID,
			StepID: j.StepID,
			Steps:  progress.CloneSteps(j.Steps),
			ETASec: j.ETASec,
			At:     j.UpdatedAt,
		})
	}
	if j.Status != JobRunning {
		if len(backlog) == 0 || (backlog[len(backlog)-1].Type != progress.EventResult && backlog[len(backlog)-1].Type != progress.EventError) {
			if j.Status == JobFailed {
				msg := "job failed"
				code := "operation_failed"
				if j.Error != nil {
					msg, code = j.Error.Message, j.Error.Code
				}
				backlog = append(backlog, progress.Event{
					Type:   progress.EventError,
					Op:     j.Kind,
					Target: j.VM,
					JobID:  j.ID,
					StepID: j.FailedStep,
					Steps:  progress.CloneSteps(j.Steps),
					Status: "error",
					Error:  &progress.ErrInfo{Code: code, Message: msg, FailedStep: j.FailedStep, Recovery: j.Recovery},
					At:     j.UpdatedAt,
				})
			} else {
				backlog = append(backlog, progress.Event{
					Type:   progress.EventResult,
					Op:     j.Kind,
					Target: j.VM,
					JobID:  j.ID,
					Steps:  progress.CloneSteps(j.Steps),
					Status: "completed",
					At:     j.UpdatedAt,
				})
			}
		}
		return backlog, nil, func() {}, nil
	}
	sub := make(chan progress.Event, 64)
	if j.subs == nil {
		j.subs = map[chan progress.Event]struct{}{}
	}
	j.subs[sub] = struct{}{}
	unsub = func() {
		s.jobsMu.Lock()
		if _, ok := j.subs[sub]; ok {
			delete(j.subs, sub)
			close(sub)
		}
		s.jobsMu.Unlock()
	}
	return backlog, sub, unsub, nil
}

func (s *Server) handleJobList(w http.ResponseWriter, r *http.Request) {
	vmFilter := r.URL.Query().Get("vm")
	s.jobsMu.Lock()
	out := []Job{}
	for i := len(s.jobOrder) - 1; i >= 0; i-- {
		if j := s.jobs[s.jobOrder[i]]; j != nil && (vmFilter == "" || j.VM == vmFilter) {
			out = append(out, j.snapshot())
		}
	}
	s.jobsMu.Unlock()
	writeJSON(w, 200, out)
}

func (s *Server) handleJobGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var wait time.Duration
	if v := r.URL.Query().Get("wait"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 600 {
				n = 600
			}
			wait = time.Duration(n) * time.Second
		}
	}
	j, err := s.waitJob(id, wait)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			writeErr(w, ae.HTTPStatus, ae)
			return
		}
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, j)
}

func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	backlog, ch, unsub, err := s.subscribeJob(id)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			writeErr(w, ae.HTTPStatus, ae)
			return
		}
		writeErr(w, 500, err)
		return
	}
	defer unsub()

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	for _, ev := range backlog {
		if enc.Encode(ev) != nil {
			return
		}
		_ = rc.Flush()
	}
	if ch == nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if enc.Encode(ev) != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}
