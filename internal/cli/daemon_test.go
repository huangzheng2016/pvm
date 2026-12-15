package cli

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestDaemonHandoffStopsRunningDaemon(t *testing.T) {
	home, err := os.MkdirTemp("", "pvm-d-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("PVM_HOME", home)
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.DaemonStopMark(), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var ln net.Listener
	if runtime.GOOS == "windows" {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			err = os.WriteFile(p.DaemonAddr(), []byte(ln.Addr().String()), 0o600)
		}
	} else {
		ln, err = net.Listen("unix", p.DaemonSock())
	}
	if err != nil {
		t.Fatal(err)
	}
	up := true
	ignoreShutdown := false
	shutdownQuery := ""
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			if up {
				fmt.Fprint(w, `{"ready":true}`)
				return
			}
			http.Error(w, "down", http.StatusServiceUnavailable)
		case "/v1/shutdown":
			shutdownQuery = r.URL.RawQuery
			if !ignoreShutdown {
				up = false
			}
			fmt.Fprint(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	if err := handoffDaemon(p, 5*time.Second); err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if shutdownQuery != "restore=1" {
		t.Fatalf("shutdown query = %q, want restore=1", shutdownQuery)
	}

	// A daemon that never stops must fail the handoff explicitly.
	up = true
	ignoreShutdown = true
	if err := handoffDaemon(p, 300*time.Millisecond); err == nil {
		t.Fatal("expected timeout when old daemon stays up")
	}
}
