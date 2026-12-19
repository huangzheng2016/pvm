package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func newCreatePipelineTestServer(t *testing.T) (*Server, *paths.Paths) {
	t.Helper()
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	clusters, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		t.Fatal(err)
	}
	tc := &qemu.Toolchain{
		System: "qemu-system-x86_64",
		Img:    "qemu-img",
		Build:  &qemu.BuildIdentity{ID: "official", Source: "official", Version: "9.2.0"},
	}
	srv := NewServer(p, config.Default(), tc, qemu.AccelTCG, clusters)
	return srv, p
}

func TestCreatePipelineRestartMarksInterruptedWithoutAutoResume(t *testing.T) {
	srv, p := newCreatePipelineTestServer(t)
	if err := os.MkdirAll(p.CreateJobsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	rec := CreateJobRecord{
		Name:           "dev1",
		JobID:          "old-job",
		Status:         CreateJobRunning,
		CurrentStep:    "image",
		CompletedSteps: []string{},
		Request: CreatePipelineRequest{
			Name: "dev1", Image: "ubuntu:24.04", User: "dev",
			CPUs: 2, MemMB: 2048, DiskGB: 20, Start: false, NoGolden: true,
		},
		CreatedAt: time.Now().Add(-time.Minute),
		UpdatedAt: time.Now().Add(-time.Minute),
	}
	data, _ := json.Marshal(rec)
	if err := fsutil.AtomicWrite(p.CreateJobFile("dev1"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	fetched := false
	srv.fetchBaseImage = func(ctx context.Context, ref *image.Ref, dir string, onBytes func(done, total int64, cached bool)) (string, error) {
		fetched = true
		return "", nil
	}

	h := srv.handler()
	req := httptest.NewRequest(http.MethodGet, "/v1/create-jobs", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("GET /v1/create-jobs: status=%d body=%s", rr.Code, rr.Body.String())
	}
	var list []CreateJobRecord
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "dev1" || list[0].Status != CreateJobInterrupted || list[0].JobID != "" {
		t.Fatalf("unexpected jobs after restart: %+v", list)
	}
	if fetched {
		t.Fatal("daemon auto-started image fetch on boot for interrupted create job")
	}
}

func TestCreatePipelineCancelAbortsInFlightImageFetch(t *testing.T) {
	srv, _ := newCreatePipelineTestServer(t)
	started := make(chan struct{})
	cancelled := make(chan struct{})
	srv.fetchBaseImage = func(ctx context.Context, ref *image.Ref, dir string, onBytes func(done, total int64, cached bool)) (string, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return "", ctx.Err()
	}

	h := srv.handler()
	body, _ := json.Marshal(CreatePipelineRequest{
		Name: "dev2", Image: "ubuntu:24.04", User: "dev",
		CPUs: 2, MemMB: 2048, DiskGB: 20, Start: false, NoGolden: true,
	})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/create-jobs", bytes.NewReader(body)))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/create-jobs: status=%d body=%s", rr.Code, rr.Body.String())
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("fetch did not start")
	}

	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, httptest.NewRequest(http.MethodPost, "/v1/create-jobs/dev2/cancel", nil))
	if rr2.Code != 200 {
		t.Fatalf("POST cancel: status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("fetch context was not cancelled")
	}

	// Checkpoint file must be removed on explicit cancel.
	if _, err := os.Stat(srv.P.CreateJobFile("dev2")); !os.IsNotExist(err) {
		t.Fatalf("expected checkpoint removed after cancel, err=%v", err)
	}
}

func TestCreatePipelineResumeSkipsCompletedStepsAndAppliesRouteAndAppConfig(t *testing.T) {
	srv, p := newCreatePipelineTestServer(t)
	exitsDir := filepath.Join(p.Home, "exits")
	if err := os.MkdirAll(exitsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := exit.SaveEntry(exitsDir, &exit.Entry{Name: "my-exit"}); err != nil {
		t.Fatal(err)
	}

	// Simulate an interrupted create job where image and disk already completed
	// before daemon restart, leaving route and app_config to resume.
	baseFile := filepath.Join(p.Images, "ubuntu-24.04-"+native.Arch+".qcow2")
	if err := os.WriteFile(baseFile, []byte("fake-qcow2"), 0o600); err != nil {
		t.Fatal(err)
	}
	cl, err := srv.Clusters.Ensure(cluster.DefaultClusterID)
	if err != nil {
		t.Fatal(err)
	}
	vnet, err := srv.Clusters.AddVM(cl.ID, "dev3")
	if err != nil {
		t.Fatal(err)
	}
	spec := &vm.Spec{
		Name: "dev3", Image: "ubuntu:24.04", Role: "user", User: "dev",
		CPUs: 2, MemMB: 2048, DiskGB: 20, BaseDisk: baseFile,
		ClusterID: cl.ID, IP: vnet.IP, MAC: vnet.MAC, ShareMode: vm.SharePrivate,
	}
	if err := os.MkdirAll(p.VMDir("dev3"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := spec.Save(p); err != nil {
		t.Fatal(err)
	}

	dropOn := true
	rec := CreateJobRecord{
		Name:           "dev3",
		Status:         CreateJobInterrupted,
		CurrentStep:    "route",
		CompletedSteps: []string{"image", "disk"},
		VMCreated:      true,
		Request: CreatePipelineRequest{
			Name: "dev3", Image: "ubuntu:24.04", User: "dev",
			CPUs: 2, MemMB: 2048, DiskGB: 20, Start: false, NoGolden: true,
			Exit:      "my-exit",
			AppConfig: appConfigUpdate{Clipboard: "both", Drop: &dropOn},
		},
		CreatedAt: time.Now().Add(-time.Minute),
		UpdatedAt: time.Now().Add(-time.Minute),
	}
	if err := os.MkdirAll(p.CreateJobsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(rec)
	if err := fsutil.AtomicWrite(p.CreateJobFile("dev3"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	fetchCalled := false
	srv.fetchBaseImage = func(ctx context.Context, ref *image.Ref, dir string, onBytes func(done, total int64, cached bool)) (string, error) {
		fetchCalled = true
		return baseFile, nil
	}

	h := srv.handler()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/create-jobs/dev3/resume", nil))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST resume: status=%d body=%s", rr.Code, rr.Body.String())
	}
	var accepted CreateJobRecord
	if err := json.Unmarshal(rr.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	job, err := srv.waitJob(accepted.JobID, 5*time.Second)
	if err != nil {
		t.Fatalf("waitJob: %v", err)
	}
	if job.Status != JobCompleted {
		t.Fatalf("job status=%s err=%+v", job.Status, job.Error)
	}
	if fetchCalled {
		t.Fatal("resume re-fetched image even though image was already cached/completed")
	}

	// Verify route and app_config were applied and checkpoint was cleaned up.
	clNow := srv.Clusters.Get(cl.ID)
	if clNow.VMExits["dev3"] != "my-exit" {
		t.Fatalf("vm exit = %q, want my-exit", clNow.VMExits["dev3"])
	}
	st, err := srv.loadAppState("dev3")
	if err != nil {
		t.Fatal(err)
	}
	if st.Clipboard != "both" || !st.Drop {
		t.Fatalf("app state = %+v, want clipboard=both drop=true", st)
	}
	if _, err := os.Stat(p.CreateJobFile("dev3")); !os.IsNotExist(err) {
		t.Fatalf("expected checkpoint removed after completion, err=%v", err)
	}
}

func TestCreatePipelineRejectsAppsWithNoStart(t *testing.T) {
	srv, _ := newCreatePipelineTestServer(t)
	h := srv.handler()
	body, _ := json.Marshal(CreatePipelineRequest{
		Name: "dev4", Image: "ubuntu:24.04", User: "dev",
		CPUs: 2, MemMB: 2048, DiskGB: 20, Start: false, Apps: []string{"firefox"},
	})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/create-jobs", bytes.NewReader(body)))
	if rr.Code != 400 {
		t.Fatalf("expected 400 for apps with start=false, got %d: %s", rr.Code, rr.Body.String())
	}
	specs := createPipelineStepSpecs(CreatePipelineRequest{Start: true, Exit: "my-exit", Apps: []string{"firefox"}})
	ids := make([]string, len(specs))
	for i, sp := range specs {
		ids[i] = sp.ID
	}
	want := []string{"image", "disk", "route", "gateway", "boot", "agent", "ready", "apps"}
	if !slices.Equal(ids, want) {
		t.Fatalf("step specs = %v, want %v", ids, want)
	}
}

func TestCreatePipelineCancelWithDelete(t *testing.T) {
	t.Run("running_with_vm_created", func(t *testing.T) {
		srv, p := newCreatePipelineTestServer(t)
		cl, err := srv.Clusters.Ensure(cluster.DefaultClusterID)
		if err != nil {
			t.Fatal(err)
		}
		vnet, err := srv.Clusters.AddVM(cl.ID, "dev-run")
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.Clusters.SetVMExit(cl.ID, "dev-run", "direct"); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(p.VMDir("dev-run"), 0o700); err != nil {
			t.Fatal(err)
		}
		spec := &vm.Spec{
			Name: "dev-run", Image: "ubuntu:24.04", Role: "user", User: "dev",
			CPUs: 2, MemMB: 2048, DiskGB: 20, ClusterID: cl.ID, IP: vnet.IP, MAC: vnet.MAC, ShareMode: vm.SharePrivate,
		}
		if err := spec.Save(p); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		active := &activeCreatePipeline{cancel: cancel, done: done}
		srv.initCreatePipelines()
		srv.createMu.Lock()
		srv.createActive["dev-run"] = active
		srv.createRecords["dev-run"] = &CreateJobRecord{Name: "dev-run", Status: CreateJobRunning, VMCreated: true}
		srv.createMu.Unlock()

		exited := false
		go func() {
			<-ctx.Done()
			time.Sleep(40 * time.Millisecond)
			exited = true
			close(done)
		}()

		rr := httptest.NewRecorder()
		srv.handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/create-jobs/dev-run/cancel?delete=1", nil))
		if rr.Code != 200 {
			t.Fatalf("cancel?delete=1 status=%d body=%s", rr.Code, rr.Body.String())
		}
		if !exited {
			t.Fatal("cancel returned before running pipeline goroutine exited")
		}
		var resp struct {
			Cancelled string `json:"cancelled"`
			Deleted   bool   `json:"deleted"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || !resp.Deleted || resp.Cancelled != "dev-run" {
			t.Fatalf("unexpected cancel resp: %+v (err=%v)", resp, err)
		}
		if _, err := os.Stat(p.VMDir("dev-run")); !os.IsNotExist(err) {
			t.Fatalf("VM dir still exists after cancel?delete=1: %v", err)
		}
		clNow := srv.Clusters.Get(cl.ID)
		if clNow.VMs["dev-run"] != nil || clNow.VMExits["dev-run"] != "" {
			t.Fatalf("cluster still has dev-run after cancel?delete=1: %+v", clNow)
		}
	})

	t.Run("interrupted_vm_exists", func(t *testing.T) {
		srv, p := newCreatePipelineTestServer(t)
		cl, err := srv.Clusters.Ensure(cluster.DefaultClusterID)
		if err != nil {
			t.Fatal(err)
		}
		vnet, err := srv.Clusters.AddVM(cl.ID, "dev-int")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(p.VMDir("dev-int"), 0o700); err != nil {
			t.Fatal(err)
		}
		spec := &vm.Spec{
			Name: "dev-int", Image: "ubuntu:24.04", Role: "user", User: "dev",
			CPUs: 2, MemMB: 2048, DiskGB: 20, ClusterID: cl.ID, IP: vnet.IP, MAC: vnet.MAC, ShareMode: vm.SharePrivate,
		}
		if err := spec.Save(p); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(p.CreateJobsDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		rec := CreateJobRecord{Name: "dev-int", Status: CreateJobInterrupted, VMCreated: true}
		data, _ := json.Marshal(rec)
		if err := fsutil.AtomicWrite(p.CreateJobFile("dev-int"), data, 0o600); err != nil {
			t.Fatal(err)
		}

		rr := httptest.NewRecorder()
		srv.handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/create-jobs/dev-int/cancel?delete=1", nil))
		if rr.Code != 200 {
			t.Fatalf("cancel?delete=1 status=%d body=%s", rr.Code, rr.Body.String())
		}
		var resp struct {
			Deleted bool `json:"deleted"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || !resp.Deleted {
			t.Fatalf("expected deleted=true, got %s", rr.Body.String())
		}
		if _, err := os.Stat(p.VMDir("dev-int")); !os.IsNotExist(err) {
			t.Fatalf("VM dir still exists: %v", err)
		}
		if _, err := os.Stat(p.CreateJobFile("dev-int")); !os.IsNotExist(err) {
			t.Fatalf("checkpoint still exists: %v", err)
		}
		if srv.Clusters.Get(cl.ID).VMs["dev-int"] != nil {
			t.Fatal("cluster membership still exists")
		}
	})

	t.Run("failed_vm_absent", func(t *testing.T) {
		srv, p := newCreatePipelineTestServer(t)
		if err := os.MkdirAll(p.CreateJobsDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		rec := CreateJobRecord{Name: "dev-fail", Status: CreateJobFailed, VMCreated: false}
		data, _ := json.Marshal(rec)
		if err := fsutil.AtomicWrite(p.CreateJobFile("dev-fail"), data, 0o600); err != nil {
			t.Fatal(err)
		}

		rr := httptest.NewRecorder()
		srv.handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/create-jobs/dev-fail/cancel?delete=1", nil))
		if rr.Code != 200 {
			t.Fatalf("cancel?delete=1 status=%d body=%s", rr.Code, rr.Body.String())
		}
		var resp struct {
			Deleted bool `json:"deleted"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || resp.Deleted {
			t.Fatalf("expected deleted=false, got %s", rr.Body.String())
		}
		if _, err := os.Stat(p.CreateJobFile("dev-fail")); !os.IsNotExist(err) {
			t.Fatalf("checkpoint still exists: %v", err)
		}
	})

	t.Run("delete_vm_clears_stopped_checkpoint_and_rejects_active", func(t *testing.T) {
		srv, p := newCreatePipelineTestServer(t)
		cl, err := srv.Clusters.Ensure(cluster.DefaultClusterID)
		if err != nil {
			t.Fatal(err)
		}
		vnet, err := srv.Clusters.AddVM(cl.ID, "dev-rm")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(p.VMDir("dev-rm"), 0o700); err != nil {
			t.Fatal(err)
		}
		spec := &vm.Spec{
			Name: "dev-rm", Image: "ubuntu:24.04", Role: "user", User: "dev",
			CPUs: 2, MemMB: 2048, DiskGB: 20, ClusterID: cl.ID, IP: vnet.IP, MAC: vnet.MAC, ShareMode: vm.SharePrivate,
		}
		if err := spec.Save(p); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(p.CreateJobsDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		rec := CreateJobRecord{Name: "dev-rm", Status: CreateJobFailed, VMCreated: true}
		data, _ := json.Marshal(rec)
		if err := fsutil.AtomicWrite(p.CreateJobFile("dev-rm"), data, 0o600); err != nil {
			t.Fatal(err)
		}

		// Simulate active pipeline: DELETE /v1/vms/{name} must reject with 409.
		srv.initCreatePipelines()
		srv.createMu.Lock()
		srv.createActive["dev-rm"] = &activeCreatePipeline{cancel: func() {}, done: make(chan struct{})}
		srv.createMu.Unlock()
		rrActive := httptest.NewRecorder()
		srv.handler().ServeHTTP(rrActive, httptest.NewRequest(http.MethodDelete, "/v1/vms/dev-rm", nil))
		if rrActive.Code != 409 {
			t.Fatalf("DELETE while active status=%d body=%s, want 409", rrActive.Code, rrActive.Body.String())
		}

		// Stop active pipeline, leaving the failed checkpoint: DELETE must remove both VM and checkpoint.
		srv.createMu.Lock()
		delete(srv.createActive, "dev-rm")
		srv.createMu.Unlock()
		rr := httptest.NewRecorder()
		srv.handler().ServeHTTP(rr, httptest.NewRequest(http.MethodDelete, "/v1/vms/dev-rm", nil))
		if rr.Code != 200 {
			t.Fatalf("DELETE stopped checkpoint status=%d body=%s, want 200", rr.Code, rr.Body.String())
		}
		if _, err := os.Stat(p.CreateJobFile("dev-rm")); !os.IsNotExist(err) {
			t.Fatalf("stopped checkpoint still exists after DELETE /v1/vms/dev-rm: %v", err)
		}
	})
}
