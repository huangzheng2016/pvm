package progress

import (
	"path/filepath"
	"testing"
	"time"
)

func TestByteRateETAAndResumeOffset(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	var events []Event
	tr := NewTracker("image_fetch", "ubuntu:26.04", []StepSpec{
		{ID: "download", Label: "Base image download"},
	}, nil, func(ev Event) { events = append(events, ev) })
	tr.now = func() time.Time { return now }

	tr.Start("download", "")
	// Resumed from 50 MiB already on disk out of 100 MiB total.
	tr.SetByteBase("download", 50<<20, 100<<20, "")
	if snap := tr.Snapshot(); snap.Steps[0].ETASec != nil || snap.ETASec != nil {
		t.Fatalf("expected unknown ETA before transfer moves, got step=%v total=%v", snap.Steps[0].ETASec, snap.ETASec)
	}

	// 1 second later, 10 MiB newly downloaded (60 MiB total, 40 MiB left => 4s ETA).
	now = now.Add(time.Second)
	tr.UpdateBytes("download", 60<<20, 100<<20, "")
	snap := tr.Snapshot()
	if snap.Steps[0].RateBPS != 10<<20 {
		t.Fatalf("rate = %d, want %d", snap.Steps[0].RateBPS, 10<<20)
	}
	if snap.Steps[0].ETASec == nil || *snap.Steps[0].ETASec != 4 {
		t.Fatalf("step eta = %v, want 4", snap.Steps[0].ETASec)
	}
	if snap.ETASec == nil || *snap.ETASec != 4 {
		t.Fatalf("total eta = %v, want 4", snap.ETASec)
	}
}

func TestHistoryETAAndUnknownUntilRecorded(t *testing.T) {
	dir := t.TempDir()
	h := NewHistory(filepath.Join(dir, "step-times.json"), filepath.Join(dir, "step-times.lock"))

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	specs := []StepSpec{
		{ID: "boot", Label: "Boot", HistoryKey: "test:boot"},
		{ID: "apt", Label: "APT", HistoryKey: "test:apt"},
	}

	// First run: no history, so ETA must stay unknown even when counts advance.
	tr1 := NewTracker("bake", "ubuntu:26.04", specs, h, nil)
	tr1.now = func() time.Time { return now }
	tr1.Start("boot", "")
	if snap := tr1.Snapshot(); snap.Steps[0].ETASec != nil || snap.ETASec != nil {
		t.Fatalf("first run must have unknown ETA, got %+v", snap)
	}
	now = now.Add(10 * time.Second)
	tr1.Done("boot", "", true)
	tr1.Start("apt", "")
	now = now.Add(5 * time.Second)
	tr1.UpdateCount("apt", UnitPackages, 50, 100, "50 / 100 packages")
	if snap := tr1.Snapshot(); snap.Steps[1].ETASec != nil {
		t.Fatalf("count progress without history must not guess ETA, got %v", *snap.Steps[1].ETASec)
	}
	now = now.Add(15 * time.Second)
	tr1.Done("apt", "", true)

	// Reload history from disk in a fresh History instance.
	h2 := NewHistory(filepath.Join(dir, "step-times.json"), filepath.Join(dir, "step-times.lock"))
	tr2 := NewTracker("bake", "ubuntu:26.04", specs, h2, nil)
	tr2.now = func() time.Time { return now }
	tr2.Start("boot", "")
	now = now.Add(3 * time.Second)
	snap := tr2.Snapshot()
	// boot took 10s, 3s elapsed => 7s left; apt took 20s pending => 27s total.
	if snap.Steps[0].ETASec == nil || *snap.Steps[0].ETASec != 7 {
		t.Fatalf("boot eta = %v, want 7", snap.Steps[0].ETASec)
	}
	if snap.Steps[1].ETASec == nil || *snap.Steps[1].ETASec != 20 {
		t.Fatalf("apt pending eta = %v, want 20", snap.Steps[1].ETASec)
	}
	if snap.ETASec == nil || *snap.ETASec != 27 {
		t.Fatalf("total eta = %v, want 27", snap.ETASec)
	}
}

func TestNestedStepsAndFailurePreservesCompletedSteps(t *testing.T) {
	var last Event
	tr := NewTracker("create", "dev1", []StepSpec{
		{ID: "image", Label: "Image"},
		{ID: "disk", Label: "Disk"},
	}, nil, func(ev Event) { last = ev })

	tr.Start("image", "baking ubuntu:26.04")
	tr.SetNested("image", []StepSpec{
		{ID: "download", Label: "Base image download"},
		{ID: "prefetch", Label: "Package prefetch"},
		{ID: "apt", Label: "APT upgrade and install"},
	})
	tr.Start("image/download", "")
	tr.Done("image/download", "cached", false)
	tr.Start("image/prefetch", "")
	ev := tr.Fail("image/prefetch", ErrInfo{
		Code:      "bake_failed",
		Message:   "network reset",
		VMCreated: BoolPtr(false),
	})

	if ev.Type != EventError || ev.Status != "error" || ev.Error == nil {
		t.Fatalf("unexpected error event: %+v", ev)
	}
	if ev.Error.FailedStep != "image/prefetch" || ev.Error.StepLabel != "Package prefetch" {
		t.Fatalf("failed step attribution = %+v", ev.Error)
	}
	if ev.Error.VMCreated == nil || *ev.Error.VMCreated {
		t.Fatalf("vm_created = %v, want false", ev.Error.VMCreated)
	}
	if last.Steps[0].State != StateFailed || last.Steps[1].State != StatePending {
		t.Fatalf("top-level states = %s, %s", last.Steps[0].State, last.Steps[1].State)
	}
	children := last.Steps[0].Steps
	if len(children) != 3 || children[0].State != StateDone || children[1].State != StateFailed || children[2].State != StatePending {
		t.Fatalf("nested states = %+v", children)
	}
}
