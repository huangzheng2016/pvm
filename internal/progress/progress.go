// Package progress defines the machine-readable step progress stream shared by
// the daemon, CLI, image/QEMU installers, and PVM Desktop.
package progress

import "time"

const (
	StatePending = "pending"
	StateRunning = "running"
	StateDone    = "done"
	StateSkipped = "skipped"
	StateFailed  = "failed"

	UnitNone     = ""
	UnitBytes    = "bytes"
	UnitPackages = "packages"
	UnitPercent  = "percent"

	EventProgress = "progress"
	EventLog      = "log"
	EventResult   = "result"
	EventError    = "error"
)

// StepSpec declares one named step of an operation.
type StepSpec struct {
	ID         string
	Label      string
	HistoryKey string // key in ~/.pvm/step-times.json; empty for byte-counted steps
}

// Step is the snapshot of one step (and any nested child steps).
type Step struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	State     string `json:"state"`
	Detail    string `json:"detail,omitempty"`
	Done      int64  `json:"done,omitempty"`
	Total     int64  `json:"total,omitempty"`
	Unit      string `json:"unit,omitempty"`
	RateBPS   int64  `json:"rate_bps,omitempty"`
	ETASec    *int64 `json:"eta_sec,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms,omitempty"`
	Steps     []Step `json:"steps,omitempty"`
}

// Clone returns a deep copy of s so published events never alias live state.
func (s Step) Clone() Step {
	cp := s
	if s.ETASec != nil {
		v := *s.ETASec
		cp.ETASec = &v
	}
	if len(s.Steps) > 0 {
		cp.Steps = CloneSteps(s.Steps)
	}
	return cp
}

// CloneSteps returns a deep copy of steps.
func CloneSteps(steps []Step) []Step {
	if len(steps) == 0 {
		return nil
	}
	out := make([]Step, len(steps))
	for i, s := range steps {
		out[i] = s.Clone()
	}
	return out
}

// ErrInfo is the structured error payload of a terminal error event.
type ErrInfo struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	FailedStep string `json:"failed_step,omitempty"`
	StepLabel  string `json:"step_label,omitempty"`
	VMCreated  *bool  `json:"vm_created,omitempty"`
	Recovery   string `json:"recovery,omitempty"` // "", "start", "restart", "recreate"
	NextAction string `json:"next_action,omitempty"`
	Retryable  bool   `json:"retryable,omitempty"`
}

// Event is one NDJSON frame in the machine-readable progress stream.
type Event struct {
	Type      string    `json:"type"`
	Op        string    `json:"op"`
	Target    string    `json:"target,omitempty"`
	JobID     string    `json:"job_id,omitempty"`
	StepID    string    `json:"step_id,omitempty"`
	Steps     []Step    `json:"steps,omitempty"`
	ETASec    *int64    `json:"eta_sec,omitempty"`
	ElapsedMS int64     `json:"elapsed_ms,omitempty"`
	Line      string    `json:"line,omitempty"`
	Status    string    `json:"status,omitempty"` // "completed", "accepted", "error"
	Data      any       `json:"data,omitempty"`
	Error     *ErrInfo  `json:"error,omitempty"`
	At        time.Time `json:"at"`
}

// Clone returns a deep copy of e.
func (e Event) Clone() Event {
	cp := e
	if e.ETASec != nil {
		v := *e.ETASec
		cp.ETASec = &v
	}
	if len(e.Steps) > 0 {
		cp.Steps = CloneSteps(e.Steps)
	}
	if e.Error != nil {
		ec := *e.Error
		if e.Error.VMCreated != nil {
			v := *e.Error.VMCreated
			ec.VMCreated = &v
		}
		cp.Error = &ec
	}
	return cp
}

// BoolPtr allocates a bool pointer for optional JSON fields.
func BoolPtr(v bool) *bool { return &v }

// Int64Ptr allocates an int64 pointer for optional ETA fields.
func Int64Ptr(v int64) *int64 { return &v }
