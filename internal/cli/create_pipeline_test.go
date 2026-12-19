package cli

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
)

func newMockDaemonForCreateCLI(t *testing.T, handler http.HandlerFunc) *daemon.Client {
	t.Helper()
	var home string
	if runtime.GOOS == "windows" {
		home = t.TempDir()
	} else {
		// macOS limits Unix socket paths to 104 bytes; t.TempDir() includes the
		// full test name under /var/folders/... and can exceed that limit.
		dir, err := os.MkdirTemp("/tmp", "pvmc-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		home = dir
	}
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		addr := strings.TrimPrefix(srv.URL, "http://")
		if err := os.WriteFile(p.DaemonAddr(), []byte(addr+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return daemon.NewClient(p)
	}
	ln, err := net.Listen("unix", p.DaemonSock())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(ln)
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return daemon.NewClient(p)
}

func TestCreatePipelineInterruptCancelsDaemonJob(t *testing.T) {
	var cancelCalled atomic.Bool
	streamStarted := make(chan struct{})
	c := newMockDaemonForCreateCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/jobs/job-123/events":
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(200)
			_ = json.NewEncoder(w).Encode(progress.Event{
				Type:   progress.EventProgress,
				Op:     "create",
				Target: "dev1",
				JobID:  "job-123",
				StepID: "image",
				Steps:  []progress.Step{{ID: "image", Label: "Image", State: progress.StateRunning}},
			})
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(streamStarted)
			<-r.Context().Done()
		case r.Method == http.MethodPost && r.URL.Path == "/v1/create-jobs/dev1/cancel":
			cancelCalled.Store(true)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"cancelled":"dev1"}`))
		default:
			http.NotFound(w, r)
		}
	})

	sigCtx, sigCancel := context.WithCancel(context.Background())
	prevSig := createSignalContext
	createSignalContext = func() (context.Context, context.CancelFunc) { return sigCtx, sigCancel }
	t.Cleanup(func() { createSignalContext = prevSig })

	go func() {
		<-streamStarted
		sigCancel()
	}()

	prevJSON := jsonOutput
	jsonOutput = true
	t.Cleanup(func() { jsonOutput = prevJSON })

	code := followCreatePipeline(c, "dev1", "job-123", false, false, true, "pvm create --name dev1")
	if code != 130 {
		t.Fatalf("exit code = %d, want 130", code)
	}
	if !cancelCalled.Load() {
		t.Fatal("expected Ctrl+C to invoke POST /v1/create-jobs/dev1/cancel")
	}
}

func TestCreatePipelineAttachInterruptDoesNotCancelDaemonJob(t *testing.T) {
	var cancelCalled atomic.Bool
	streamStarted := make(chan struct{})
	c := newMockDaemonForCreateCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/jobs/job-456/events":
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(200)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(streamStarted)
			<-r.Context().Done()
		case r.Method == http.MethodPost && r.URL.Path == "/v1/create-jobs/dev1/cancel":
			cancelCalled.Store(true)
			w.WriteHeader(200)
		default:
			http.NotFound(w, r)
		}
	})

	sigCtx, sigCancel := context.WithCancel(context.Background())
	prevSig := createSignalContext
	createSignalContext = func() (context.Context, context.CancelFunc) { return sigCtx, sigCancel }
	t.Cleanup(func() { createSignalContext = prevSig })

	go func() {
		<-streamStarted
		sigCancel()
	}()

	code := followCreatePipeline(c, "dev1", "job-456", false, false, false, "pvm create --resume dev1")
	if code != 130 {
		t.Fatalf("exit code = %d, want 130", code)
	}
	if cancelCalled.Load() {
		t.Fatal("attach detach must not cancel the daemon create job")
	}
}

func TestCreatePipelineListAndResumeCommands(t *testing.T) {
	var resumed atomic.Bool
	c := newMockDaemonForCreateCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/create-jobs":
			_, _ = w.Write([]byte(`[{"name":"dev1","status":"interrupted","current_step":"route","request":{"image":"ubuntu:24.04","start":true}}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/create-jobs/dev1/resume":
			resumed.Store(true)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"name":"dev1","job_id":"job-789","status":"running","request":{"image":"ubuntu:24.04","start":true}}`))
		default:
			http.NotFound(w, r)
		}
	})

	prevJSON := jsonOutput
	jsonOutput = true
	t.Cleanup(func() { jsonOutput = prevJSON })

	if code := cmdCreateList(c); code != 0 {
		t.Fatalf("cmdCreateList = %d, want 0", code)
	}
	if code := cmdCreateResume(c, "dev1", true, false); code != 0 {
		t.Fatalf("cmdCreateResume(--detach) = %d, want 0", code)
	}
	if !resumed.Load() {
		t.Fatal("expected POST /v1/create-jobs/dev1/resume")
	}
}
