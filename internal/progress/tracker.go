package progress

import (
	"strings"
	"sync"
	"time"
)

type byteSample struct {
	at   time.Time
	done int64
}

type rateEstimator struct {
	baseSet   bool
	baseBytes int64
	baseAt    time.Time
	samples   []byteSample
}

func (r *rateEstimator) reset() {
	r.baseSet = false
	r.baseBytes = 0
	r.baseAt = time.Time{}
	r.samples = nil
}

func (r *rateEstimator) setBase(done int64, now time.Time) {
	r.baseSet = true
	r.baseBytes = done
	r.baseAt = now
	r.samples = []byteSample{{at: now, done: done}}
}

// observe records a cumulative byte count and returns the measured rate (B/s).
// Returns 0 until enough time and newly transferred bytes exist.
func (r *rateEstimator) observe(done int64, now time.Time) int64 {
	if !r.baseSet || done < r.baseBytes {
		r.setBase(done, now)
		return 0
	}
	r.samples = append(r.samples, byteSample{at: now, done: done})
	const window = 3 * time.Second
	cutoff := now.Add(-window)
	keep := 0
	for keep < len(r.samples)-1 && r.samples[keep+1].at.Before(cutoff) {
		keep++
	}
	if keep > 0 {
		r.samples = append([]byteSample(nil), r.samples[keep:]...)
	}

	oldest := r.samples[0]
	dt := now.Sub(oldest.at)
	if dt < 300*time.Millisecond {
		dt = now.Sub(r.baseAt)
		if dt < 300*time.Millisecond {
			return 0
		}
		delta := done - r.baseBytes
		if delta <= 0 {
			return 0
		}
		return int64(float64(delta) / dt.Seconds())
	}
	delta := done - oldest.done
	if delta <= 0 {
		// Fall back to overall transfer since base if current window paused briefly.
		totalDT := now.Sub(r.baseAt)
		totalDelta := done - r.baseBytes
		if totalDT < 300*time.Millisecond || totalDelta <= 0 {
			return 0
		}
		return int64(float64(totalDelta) / totalDT.Seconds())
	}
	return int64(float64(delta) / dt.Seconds())
}

type stepNode struct {
	step       Step
	historyKey string
	startedAt  time.Time
	lastEmit   time.Time
	rate       rateEstimator
	children   []*stepNode
}

// Tracker maintains the ordered step tree of a long operation and emits
// progress Events on state changes and measurable progress updates.
type Tracker struct {
	mu      sync.Mutex
	op      string
	target  string
	jobID   string
	started time.Time
	now     func() time.Time
	history *History
	emit    func(Event)
	nodes   []*stepNode
	active  string
	ended   bool
}

// NewTracker initializes a Tracker with top-level step specs.
func NewTracker(op, target string, specs []StepSpec, history *History, emit func(Event)) *Tracker {
	t := &Tracker{
		op:      op,
		target:  target,
		started: time.Now(),
		now:     time.Now,
		history: history,
		emit:    emit,
		nodes:   buildNodes(specs),
	}
	t.refreshAllLocked(t.now())
	return t
}

func buildNodes(specs []StepSpec) []*stepNode {
	out := make([]*stepNode, 0, len(specs))
	for _, sp := range specs {
		out = append(out, &stepNode{
			step:       Step{ID: sp.ID, Label: sp.Label, State: StatePending},
			historyKey: sp.HistoryKey,
		})
	}
	return out
}

// SetJobID associates a daemon job ID with emitted events.
func (t *Tracker) SetJobID(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.jobID = id
	t.mu.Unlock()
}

// SetNested attaches child steps under parentPath (e.g. bake steps under "image").
func (t *Tracker) SetNested(parentPath string, specs []StepSpec) {
	if t == nil {
		return
	}
	t.mu.Lock()
	parent := t.findLocked(parentPath)
	if parent == nil {
		t.mu.Unlock()
		return
	}
	parent.children = buildNodes(specs)
	ev := t.snapshotLocked(EventProgress, t.active)
	t.mu.Unlock()
	t.send(ev)
}

// Snapshot returns the current progress Event without emitting it.
func (t *Tracker) Snapshot() Event {
	if t == nil {
		return Event{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotLocked(EventProgress, t.active)
}

// Start marks stepPath running and emits a progress event.
func (t *Tracker) Start(stepPath, detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	now := t.now()
	n, parent := t.findWithParentLocked(stepPath)
	if n == nil {
		t.mu.Unlock()
		return
	}
	if parent != nil && parent.step.State == StatePending {
		parent.step.State = StateRunning
		parent.startedAt = now
	}
	if n.step.State != StateRunning {
		n.step.State = StateRunning
		n.startedAt = now
		n.step.ElapsedMS = 0
		n.step.RateBPS = 0
		n.rate.reset()
	}
	if detail != "" {
		n.step.Detail = detail
	}
	t.active = stepPath
	ev := t.snapshotLocked(EventProgress, stepPath)
	t.mu.Unlock()
	t.send(ev)
}

// SetByteBase sets the initial already-on-disk byte offset (for resumed downloads).
func (t *Tracker) SetByteBase(stepPath string, baseBytes, total int64, detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	now := t.now()
	n := t.findLocked(stepPath)
	if n == nil {
		t.mu.Unlock()
		return
	}
	n.step.Unit = UnitBytes
	n.step.Done = baseBytes
	n.step.Total = total
	if detail != "" {
		n.step.Detail = detail
	}
	n.rate.setBase(baseBytes, now)
	ev := t.snapshotLocked(EventProgress, stepPath)
	t.mu.Unlock()
	t.send(ev)
}

// UpdateBytes updates a byte-counted step's progress and measured-rate ETA.
// Updates are throttled to ~200ms unless the transfer finishes.
func (t *Tracker) UpdateBytes(stepPath string, done, total int64, detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	now := t.now()
	n := t.findLocked(stepPath)
	if n == nil {
		t.mu.Unlock()
		return
	}
	if n.step.State == StatePending {
		n.step.State = StateRunning
		n.startedAt = now
	}
	n.step.Unit = UnitBytes
	n.step.Done = done
	if total > 0 {
		n.step.Total = total
	}
	if detail != "" {
		n.step.Detail = detail
	}
	rate := n.rate.observe(done, now)
	n.step.RateBPS = rate
	atEnd := n.step.Total > 0 && done >= n.step.Total
	if !atEnd && !n.lastEmit.IsZero() && now.Sub(n.lastEmit) < 200*time.Millisecond {
		t.mu.Unlock()
		return
	}
	n.lastEmit = now
	t.active = stepPath
	ev := t.snapshotLocked(EventProgress, stepPath)
	t.mu.Unlock()
	t.send(ev)
}

// UpdateCount updates a package- or percent-counted step's intra-step progress.
// ETA still comes strictly from host history, never guessed from counts.
func (t *Tracker) UpdateCount(stepPath, unit string, done, total int64, detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	now := t.now()
	n := t.findLocked(stepPath)
	if n == nil {
		t.mu.Unlock()
		return
	}
	if n.step.State == StatePending {
		n.step.State = StateRunning
		n.startedAt = now
	}
	n.step.Unit = unit
	n.step.Done = done
	if total > 0 {
		n.step.Total = total
	}
	if detail != "" {
		n.step.Detail = detail
	}
	atEnd := n.step.Total > 0 && done >= n.step.Total
	if !atEnd && !n.lastEmit.IsZero() && now.Sub(n.lastEmit) < 200*time.Millisecond {
		t.mu.Unlock()
		return
	}
	n.lastEmit = now
	t.active = stepPath
	ev := t.snapshotLocked(EventProgress, stepPath)
	t.mu.Unlock()
	t.send(ev)
}

// Detail updates the descriptive detail of a step and emits a progress event.
func (t *Tracker) Detail(stepPath, detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	n := t.findLocked(stepPath)
	if n == nil || n.step.Detail == detail {
		t.mu.Unlock()
		return
	}
	n.step.Detail = detail
	ev := t.snapshotLocked(EventProgress, t.active)
	t.mu.Unlock()
	t.send(ev)
}

// Done marks stepPath finished. If recordHistory is true and the step ran,
// its duration is saved in ~/.pvm/step-times.json.
func (t *Tracker) Done(stepPath, detail string, recordHistory bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	now := t.now()
	n := t.findLocked(stepPath)
	if n == nil {
		t.mu.Unlock()
		return
	}
	var elapsed time.Duration
	if !n.startedAt.IsZero() {
		elapsed = now.Sub(n.startedAt)
		if elapsed < 0 {
			elapsed = 0
		}
		n.step.ElapsedMS = elapsed.Milliseconds()
	}
	n.step.State = StateDone
	n.step.ETASec = nil
	if detail != "" {
		n.step.Detail = detail
	}
	if n.step.Total > 0 && n.step.Done < n.step.Total && n.step.Unit == UnitPercent {
		n.step.Done = n.step.Total
	}
	key := n.historyKey
	hist := t.history
	ev := t.snapshotLocked(EventProgress, stepPath)
	t.mu.Unlock()

	if recordHistory && key != "" && elapsed > 0 {
		hist.Record(key, elapsed)
	}
	t.send(ev)
}

// Skip marks stepPath skipped (never recorded in history).
func (t *Tracker) Skip(stepPath, detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	n := t.findLocked(stepPath)
	if n == nil {
		t.mu.Unlock()
		return
	}
	n.step.State = StateSkipped
	n.step.ETASec = nil
	if detail != "" {
		n.step.Detail = detail
	}
	ev := t.snapshotLocked(EventProgress, stepPath)
	t.mu.Unlock()
	t.send(ev)
}

// Log emits a diagnostic output line associated with stepPath.
func (t *Tracker) Log(stepPath, line string) {
	if t == nil || line == "" {
		return
	}
	t.mu.Lock()
	if stepPath == "" {
		stepPath = t.active
	}
	ev := Event{
		Type:      EventLog,
		Op:        t.op,
		Target:    t.target,
		JobID:     t.jobID,
		StepID:    stepPath,
		Line:      line,
		ElapsedMS: t.now().Sub(t.started).Milliseconds(),
		At:        t.now(),
	}
	t.mu.Unlock()
	t.send(ev)
}

// MergeStep replaces a top-level step's state and children from an incoming
// event (used by CLI to merge daemon steps into a combined Create tracker).
func (t *Tracker) MergeSteps(steps []Step, activeStepID string) {
	if t == nil || len(steps) == 0 {
		return
	}
	t.mu.Lock()
	for _, incoming := range steps {
		n := t.findLocked(incoming.ID)
		if n == nil {
			continue
		}
		n.step = incoming.Clone()
		n.children = nil
		if len(incoming.Steps) > 0 {
			for _, child := range incoming.Steps {
				c := &stepNode{step: child.Clone()}
				n.children = append(n.children, c)
			}
		}
	}
	if activeStepID != "" {
		t.active = activeStepID
	}
	ev := t.snapshotLocked(EventProgress, t.active)
	t.mu.Unlock()
	t.send(ev)
}

// ActiveStep returns the currently active step path.
func (t *Tracker) ActiveStep() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active
}

// Fail marks stepPath (or the active step if empty) as failed, preserves all
// completed steps, and emits a terminal error event.
func (t *Tracker) Fail(stepPath string, info ErrInfo) Event {
	if t == nil {
		return Event{Type: EventError, Status: "error", Error: &info, At: time.Now()}
	}
	t.mu.Lock()
	now := t.now()
	if stepPath == "" {
		stepPath = t.active
	}
	n, parent := t.findWithParentLocked(stepPath)
	if n != nil {
		if !n.startedAt.IsZero() {
			n.step.ElapsedMS = max(int64(0), now.Sub(n.startedAt).Milliseconds())
		}
		n.step.State = StateFailed
		n.step.ETASec = nil
		if info.Message != "" {
			n.step.Detail = info.Message
		}
		if info.FailedStep == "" {
			info.FailedStep = stepPath
		}
		if info.StepLabel == "" {
			info.StepLabel = n.step.Label
		}
	}
	if parent != nil {
		if !parent.startedAt.IsZero() {
			parent.step.ElapsedMS = max(int64(0), now.Sub(parent.startedAt).Milliseconds())
		}
		parent.step.State = StateFailed
		parent.step.ETASec = nil
	}
	if info.Code == "" {
		info.Code = "operation_failed"
	}
	t.ended = true
	ev := t.snapshotLocked(EventError, stepPath)
	ev.Status = "error"
	ev.ETASec = nil
	ec := info
	ev.Error = &ec
	t.mu.Unlock()
	t.send(ev)
	return ev
}

// Complete emits a terminal result event ("completed" or "accepted").
func (t *Tracker) Complete(status string, data any) Event {
	if t == nil {
		return Event{Type: EventResult, Status: status, Data: data, At: time.Now()}
	}
	if status == "" {
		status = "completed"
	}
	t.mu.Lock()
	t.ended = true
	ev := t.snapshotLocked(EventResult, t.active)
	ev.Status = status
	ev.Data = data
	if status == "completed" {
		ev.ETASec = nil
	}
	t.mu.Unlock()
	t.send(ev)
	return ev
}

func (t *Tracker) send(ev Event) {
	if t.emit != nil {
		t.emit(ev)
	}
}

func (t *Tracker) findLocked(path string) *stepNode {
	n, _ := t.findWithParentLocked(path)
	return n
}

func (t *Tracker) findWithParentLocked(path string) (*stepNode, *stepNode) {
	if path == "" {
		return nil, nil
	}
	top, sub, hasSub := strings.Cut(path, "/")
	for _, n := range t.nodes {
		if n.step.ID == top {
			if !hasSub {
				return n, nil
			}
			for _, c := range n.children {
				if c.step.ID == sub {
					return c, n
				}
			}
			return nil, n
		}
	}
	return nil, nil
}

func (t *Tracker) snapshotLocked(typ, stepID string) Event {
	now := t.now()
	totalETA := t.refreshAllLocked(now)
	steps := make([]Step, len(t.nodes))
	for i, n := range t.nodes {
		steps[i] = t.materializeNodeLocked(n)
	}
	return Event{
		Type:      typ,
		Op:        t.op,
		Target:    t.target,
		JobID:     t.jobID,
		StepID:    stepID,
		Steps:     steps,
		ETASec:    totalETA,
		ElapsedMS: max(int64(0), now.Sub(t.started).Milliseconds()),
		At:        now,
	}
}

func (t *Tracker) materializeNodeLocked(n *stepNode) Step {
	s := n.step.Clone()
	if len(n.children) > 0 {
		s.Steps = make([]Step, len(n.children))
		for i, c := range n.children {
			s.Steps[i] = t.materializeNodeLocked(c)
		}
	}
	return s
}

func (t *Tracker) refreshAllLocked(now time.Time) *int64 {
	var total int64
	known := true
	hasRemaining := false
	for _, n := range t.nodes {
		eta, rem := t.refreshNodeLocked(n, now)
		if rem {
			hasRemaining = true
			if eta == nil {
				known = false
			} else {
				total += *eta
			}
		}
	}
	if !hasRemaining || !known {
		return nil
	}
	return Int64Ptr(total)
}

func (t *Tracker) refreshNodeLocked(n *stepNode, now time.Time) (*int64, bool) {
	if len(n.children) > 0 {
		if n.step.State == StateRunning && !n.startedAt.IsZero() {
			n.step.ElapsedMS = max(int64(0), now.Sub(n.startedAt).Milliseconds())
		}
		var sum int64
		known := true
		hasRem := false
		for _, c := range n.children {
			cETA, cRem := t.refreshNodeLocked(c, now)
			if cRem {
				hasRem = true
				if cETA == nil {
					known = false
				} else {
					sum += *cETA
				}
			}
		}
		if hasRem && known {
			n.step.ETASec = Int64Ptr(sum)
			return Int64Ptr(sum), true
		}
		n.step.ETASec = nil
		return nil, hasRem
	}

	switch n.step.State {
	case StateDone, StateSkipped, StateFailed:
		n.step.ETASec = nil
		return nil, false
	case StateRunning:
		if !n.startedAt.IsZero() {
			n.step.ElapsedMS = max(int64(0), now.Sub(n.startedAt).Milliseconds())
		}
		if n.step.Unit == UnitBytes && n.step.Total > 0 {
			if n.step.RateBPS > 0 {
				rem := n.step.Total - n.step.Done
				if rem <= 0 {
					n.step.ETASec = Int64Ptr(0)
				} else {
					eta := (rem + n.step.RateBPS - 1) / n.step.RateBPS
					n.step.ETASec = Int64Ptr(eta)
				}
				return n.step.ETASec, true
			}
			// No measured byte rate yet: unknown.
			n.step.ETASec = nil
			return nil, true
		}
		if prev, ok := t.history.Lookup(n.historyKey); ok {
			remMS := max(int64(0), prev.Milliseconds()-n.step.ElapsedMS)
			eta := (remMS + 999) / 1000
			n.step.ETASec = Int64Ptr(eta)
			return n.step.ETASec, true
		}
		// Never guess when neither byte rate nor host history exists.
		// Preserve an externally supplied ETA (e.g. merged from daemon).
		if n.step.ETASec != nil {
			return n.step.ETASec, true
		}
		return nil, true
	default: // StatePending
		if prev, ok := t.history.Lookup(n.historyKey); ok {
			eta := (prev.Milliseconds() + 999) / 1000
			n.step.ETASec = Int64Ptr(eta)
			return n.step.ETASec, true
		}
		if n.step.ETASec != nil {
			return n.step.ETASec, true
		}
		return nil, true
	}
}
