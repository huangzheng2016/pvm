package desktop

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/progress"
)

func TestCreateJobsReadsPersistedCheckpointsWhenDaemonStopped(t *testing.T) {
	f := newFixture(t)
	f.daemon.healthy = false

	if err := os.MkdirAll(f.app.p.CreateJobsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"name":"dev9","job_id":"stale","status":"running","current_step":"image/download","completed_steps":[],"vm_created":false,"steps":[{"id":"image","label":"Image","state":"failed","detail":"download timeout","steps":[{"id":"download","label":"Base image download","state":"failed","done":330973184,"total":607870464,"unit":"bytes"}]}],"logs":[{"step_id":"image","line":"downloading base image"}],"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}`
	if err := os.WriteFile(filepath.Join(f.app.p.CreateJobsDir(), "dev9.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	jobs, err := f.app.CreateJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Name != "dev9" || jobs[0].Status != "interrupted" {
		t.Fatalf("CreateJobs = %+v, want dev9 interrupted", jobs)
	}
	if len(jobs[0].Steps) == 0 || len(jobs[0].Steps[0].Substeps) == 0 || len(jobs[0].Steps[0].Substeps[0].Steps) == 0 {
		t.Fatalf("expected hydrated substeps on CreateJob, got %+v", jobs[0].Steps)
	}
	dl := jobs[0].Steps[0].Substeps[0].Steps[0]
	if dl.Done != 330973184 || dl.Total != 607870464 || dl.Unit != "bytes" {
		t.Fatalf("download substep = %+v, want 330973184/607870464 bytes", dl)
	}
	if len(jobs[0].Logs) != 1 || jobs[0].Logs[0].Line != "downloading base image" {
		t.Fatalf("Logs = %+v, want 1 hydrated log line", jobs[0].Logs)
	}
}

func TestCreateWatcherDoesNotBlockCloseAndReattaches(t *testing.T) {
	f := newFixture(t)
	f.daemon.jobEvents = map[string][]progress.Event{}
	f.daemon.set("/v1/create-jobs", `[{"name":"dev9","job_id":"job-9","status":"running","current_step":"image","completed_steps":[],"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}]`)
	f.daemon.set("/v1/create-jobs/dev9", `{"name":"dev9","job_id":"job-9","status":"running","current_step":"image","completed_steps":[],"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}`)
	f.daemon.jobEvents["job-9"] = []progress.Event{
		{Type: progress.EventProgress, Op: "create", Target: "dev9", StepID: "image", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateRunning},
			{ID: "disk", Label: "Disk", State: progress.StatePending},
		}},
		{Type: progress.EventResult, Op: "create", Target: "dev9", Status: "completed", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateDone},
			{ID: "disk", Label: "Disk", State: progress.StateDone},
		}},
	}

	// Detached create watchers must never appear in RunningTasks (window close must not prompt).
	tk, err := f.app.WatchCreateVM("dev9")
	if err != nil || !tk.OK || !tk.Done || !tk.VMCreated {
		t.Fatalf("WatchCreateVM = %+v, err=%v", tk, err)
	}
	if running := RunningTasks(f.app); len(running) != 0 {
		t.Fatalf("RunningTasks = %v, want empty", running)
	}

	// Simulate reopening PVM Desktop: autoAttachCreateJobs streams the active daemon job.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f.app.autoAttachCreateJobs(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := len(f.events)
		f.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	eventCount := len(f.events)
	f.mu.Unlock()
	if eventCount < 2 {
		t.Fatalf("expected autoAttachCreateJobs to emit task events, got %d", eventCount)
	}
}

func TestResumeAndCancelCreateVMCommands(t *testing.T) {
	f := newFixture(t)
	f.daemon.jobEvents = map[string][]progress.Event{}
	f.daemon.set("/v1/create-jobs/dev9", `{"name":"dev9","status":"interrupted","current_step":"route","completed_steps":["image","disk"],"vm_created":true,"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20,"exit":"my-exit"}}`)
	f.runner.during = func(c command, line func(string)) {
		if slices.Equal(c.argv, []string{"create", "--resume", "dev9", "--detach"}) {
			line(`{"type":"result","op":"create","target":"dev9","job_id":"job-resumed","status":"accepted"}`)
		}
	}
	f.daemon.jobEvents["job-resumed"] = []progress.Event{
		{Type: progress.EventResult, Op: "create", Target: "dev9", Status: "completed"},
	}

	tk, err := f.app.ResumeCreateVM("dev9")
	if err != nil || !tk.OK {
		t.Fatalf("ResumeCreateVM = %+v, err=%v", tk, err)
	}
	ctk, err := f.app.CancelCreateVM("dev9", false)
	if err != nil || !ctk.OK {
		t.Fatalf("CancelCreateVM(false) = %+v, err=%v", ctk, err)
	}
	dtk, err := f.app.CancelCreateVM("dev9", true)
	if err != nil || !dtk.OK {
		t.Fatalf("CancelCreateVM(true) = %+v, err=%v", dtk, err)
	}
	want := []string{"create --resume dev9 --detach", "create --cancel dev9", "create --cancel dev9 --delete"}
	if got := f.runner.argvs(); !slices.Equal(got, want) {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

func TestStopTaskCancelsWatchedCreateJob(t *testing.T) {
	f := newFixture(t)
	f.app.runningMu.Lock()
	f.app.createTaskVM[77] = "dev9"
	f.app.runningMu.Unlock()

	if err := f.app.StopTask(77); err != nil {
		t.Fatalf("StopTask(77): %v", err)
	}
	if got, want := f.runner.argvs(), []string{"create --cancel dev9"}; !slices.Equal(got, want) {
		t.Fatalf("StopTask ran %q, want %q", got, want)
	}
}

func TestResumeCreateVMNoDuplicateTaskWhenAutoAttachRaces(t *testing.T) {
	f := newFixture(t)
	f.daemon.jobEvents = map[string][]progress.Event{}
	f.daemon.set("/v1/create-jobs/dev9", `{"name":"dev9","status":"failed","current_step":"image/download","failed_step":"image/download","error":"timeout","completed_steps":[],"vm_created":false,"steps":[{"id":"image","label":"Image","state":"failed","detail":"timeout","steps":[{"id":"download","label":"Base image download","state":"failed","done":300,"total":600,"unit":"bytes"}]}],"logs":[{"step_id":"image","line":"resuming download"}],"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}`)
	f.daemon.jobEvents["job-resumed"] = []progress.Event{
		{Type: progress.EventProgress, Op: "create", Target: "dev9", StepID: "image/download", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateRunning, Steps: []progress.Step{
				{ID: "download", Label: "Base image download", State: progress.StateRunning, Done: 450, Total: 600, Unit: progress.UnitBytes},
			}},
		}},
		{Type: progress.EventResult, Op: "create", Target: "dev9", Status: "completed", Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateDone},
			{ID: "disk", Label: "Disk", State: progress.StateDone},
		}},
	}

	watchDone := make(chan Task, 1)
	f.runner.during = func(c command, line func(string)) {
		if slices.Equal(c.argv, []string{"create", "--resume", "dev9", "--detach"}) {
			// Simulate the daemon notifying /v1/events before the CLI exits.
			f.daemon.set("/v1/create-jobs", `[{"name":"dev9","job_id":"job-resumed","status":"running","current_step":"image/download","completed_steps":[],"request":{"name":"dev9","image":"ubuntu:24.04","user":"dev","cpus":2,"mem_mb":2048,"disk_gb":20}}]`)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			f.app.autoAttachCreateJobs(ctx)
			go func() {
				wtk, _ := f.app.WatchCreateVM("dev9")
				watchDone <- wtk
			}()
			time.Sleep(30 * time.Millisecond)
			line(`{"type":"result","op":"create","target":"dev9","job_id":"job-resumed","status":"accepted"}`)
		}
	}

	tk, err := f.app.ResumeCreateVM("dev9")
	if err != nil || !tk.OK || !tk.Done {
		t.Fatalf("ResumeCreateVM = %+v, err=%v", tk, err)
	}
	wtk := <-watchDone
	if wtk.ID != tk.ID || !wtk.OK || !wtk.Done {
		t.Fatalf("WatchCreateVM joined task = %+v, want same ID %d", wtk, tk.ID)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	taskIDs := map[int64]bool{}
	sawSeededBytes := false
	sawLiveBytes := false
	sawDone := false
	for _, ev := range f.events {
		m, ok := ev.(map[string]any)
		if !ok || m["event"] != eventTask {
			continue
		}
		snap, ok := m["data"].(Task)
		if !ok || snap.Title != "Create dev9" {
			continue
		}
		taskIDs[snap.ID] = true
		if len(snap.Steps) > 0 && len(snap.Steps[0].Substeps) > 0 && len(snap.Steps[0].Substeps[0].Steps) > 0 {
			dl := snap.Steps[0].Substeps[0].Steps[0]
			if dl.Done == 300 && dl.Total == 600 && dl.State == progress.StateRunning {
				sawSeededBytes = true
			}
			if dl.Done == 450 && dl.Total == 600 {
				sawLiveBytes = true
			}
		}
		if snap.Done && snap.OK {
			sawDone = true
		}
	}
	if len(taskIDs) != 1 {
		t.Fatalf("expected exactly 1 Create dev9 task ID, got %v", taskIDs)
	}
	if !sawSeededBytes {
		t.Fatal("expected initial resumed snapshot to preserve 300/600 byte progress in running state")
	}
	if !sawLiveBytes {
		t.Fatal("expected single task to receive live 450/600 byte progress event")
	}
	if !sawDone {
		t.Fatal("expected single task to receive terminal Done/OK event")
	}
}

func TestCreateStartPhaseStaysPendingUntilGatewayStarts(t *testing.T) {
	req := CreateRequest{
		Name: "dev3", Image: "ubuntu:24.04", User: "dev3", CPUs: 2, MemMB: 2048, DiskGB: 20,
		Exit: "my-exit", AppConfig: AppConfig{Notifications: "on"},
	}
	plan := buildCreatePhasePlan(req)
	task := Task{Title: "Create dev3", Steps: plan.steps}
	applyCreateEvent(&task, plan, progress.Event{
		Type:   progress.EventProgress,
		StepID: "image",
		Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateRunning},
			{ID: "disk", Label: "Disk", State: progress.StatePending},
			{ID: "route", Label: "Route", State: progress.StatePending},
			{ID: "app_config", Label: "App settings", State: progress.StatePending},
			{ID: "gateway", Label: "Gateway", State: progress.StatePending},
			{ID: "boot", Label: "Boot", State: progress.StatePending},
			{ID: "agent", Label: "Agent", State: progress.StatePending},
			{ID: "ready", Label: "Ready", State: progress.StatePending},
		},
	})
	if task.Steps[plan.createIdx].State != stepRunning {
		t.Fatalf("create state = %q, want running", task.Steps[plan.createIdx].State)
	}
	if task.Steps[plan.routeIdx].State != stepPending {
		t.Fatalf("route state = %q, want pending", task.Steps[plan.routeIdx].State)
	}
	if task.Steps[plan.configIdx].State != stepPending {
		t.Fatalf("app_config state = %q, want pending", task.Steps[plan.configIdx].State)
	}
	if task.Steps[plan.startIdx].State != stepPending || len(task.Steps[plan.startIdx].Substeps) != 0 {
		t.Fatalf("start step while image runs = %+v, want pending with empty substeps", task.Steps[plan.startIdx])
	}

	applyCreateEvent(&task, plan, progress.Event{
		Type:   progress.EventProgress,
		StepID: "gateway",
		Steps: []progress.Step{
			{ID: "image", Label: "Image", State: progress.StateDone},
			{ID: "disk", Label: "Disk", State: progress.StateDone},
			{ID: "route", Label: "Route", State: progress.StateDone},
			{ID: "app_config", Label: "App settings", State: progress.StateDone},
			{ID: "gateway", Label: "Gateway", State: progress.StateRunning},
			{ID: "boot", Label: "Boot", State: progress.StatePending},
			{ID: "agent", Label: "Agent", State: progress.StatePending},
			{ID: "ready", Label: "Ready", State: progress.StatePending},
		},
	})
	if task.Steps[plan.startIdx].State != stepRunning || len(task.Steps[plan.startIdx].Substeps) != 4 {
		t.Fatalf("start step once gateway runs = %+v, want running with 4 substeps", task.Steps[plan.startIdx])
	}
}
