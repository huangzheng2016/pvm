package cli

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

func TestGuestDir(t *testing.T) {
	ws := &workspace.Workspace{GuestPath: testGP}
	if d, ok := guestDir(ws, ""); !ok || d != testGP {
		t.Errorf("root: %q %v", d, ok)
	}
	if d, ok := guestDir(ws, "src/app"); !ok || d != testGP+"/src/app" {
		t.Errorf("subdir: %q %v", d, ok)
	}
	if _, ok := guestDir(nil, "x"); ok {
		t.Error("no workspace must not give a dir")
	}
}

// fakeVMDaemon serves /v1/vms for the given user VMs plus one gateway, and
// a ready /v1/health so ensureDaemon does not spawn a real daemon.
func fakeVMDaemon(t *testing.T, vms ...string) (*paths.Paths, *daemon.Client) {
	t.Helper()
	return fakeVMDaemonWith(t, nil, vms...)
}

// fakeVMDaemonWith lets extra answer a request first; it reports whether
// it did.
func fakeVMDaemonWith(t *testing.T, extra func(http.ResponseWriter, *http.Request) bool, vms ...string) (*paths.Paths, *daemon.Client) {
	t.Helper()
	home, err := os.MkdirTemp("", "pvm-defvm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("PVM_HOME", home)
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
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
	view := func(name, role string) string {
		return fmt.Sprintf(`{"running":true,"spec":{"name":%q,"role":%q}}`, name, role)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			fmt.Fprint(w, `{"ready":true}`)
			return
		}
		if extra != nil && extra(w, r) {
			return
		}
		if r.URL.Path == "/v1/vms/pvm-gw1" {
			fmt.Fprint(w, view("pvm-gw1", "gateway"))
			return
		}
		if r.URL.Path == "/v1/vms" {
			items := []string{view("pvm-gw1", "gateway")}
			for _, n := range vms {
				items = append(items, view(n, "user"))
			}
			fmt.Fprintf(w, "[%s]", strings.Join(items, ","))
			return
		}
		for _, n := range vms {
			if r.URL.Path == "/v1/vms/"+n {
				fmt.Fprint(w, view(n, "user"))
				return
			}
		}
		http.Error(w, `{"error":"no such vm"}`, http.StatusNotFound)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return p, daemon.NewClient(p)
}

func setDefaultVM(t *testing.T, p *paths.Paths, name string) {
	t.Helper()
	if err := saveDefaults(p, defaultsState{DefaultVM: name}); err != nil {
		t.Fatal(err)
	}
}

func defaultVM(t *testing.T, p *paths.Paths) string {
	t.Helper()
	return loadDefaults(p).DefaultVM
}

func TestRmClearsDefaultVM(t *testing.T) {
	p, _ := fakeVMDaemon(t, "dev1", "dev2")
	setDefaultVM(t, p, "dev1")
	if code, out := captureStdout(t, func() int { return CmdRm([]string{"dev2", "-y"}) }); code != 0 || out != "removed dev2\n" {
		t.Fatalf("rm of another vm: %d %q", code, out)
	}
	if got := defaultVM(t, p); got != "dev1" {
		t.Fatalf("default vm = %q", got)
	}
	code, out := captureStdout(t, func() int { return CmdRm([]string{"dev1", "-y"}) })
	if code != 0 || out != "removed dev1\n" {
		t.Fatalf("rm of the default vm: %d %q", code, out)
	}
	if got := defaultVM(t, p); got != "" {
		t.Fatalf("default vm = %q", got)
	}
	// a failed delete keeps the setting
	setDefaultVM(t, p, "dev1")
	if code := CmdRm([]string{"gone", "-y"}); code != 1 || defaultVM(t, p) != "dev1" {
		t.Fatalf("failed rm: %d, default vm %q", code, defaultVM(t, p))
	}
}

func TestSplitVMArg(t *testing.T) {
	_, c := fakeVMDaemon(t, "dev1")
	for _, tc := range []struct {
		args    []string
		vm      string
		command []string
	}{
		{nil, "", nil},
		{[]string{"dev1"}, "dev1", []string{}},
		{[]string{"dev1", "ls", "-l"}, "dev1", []string{"ls", "-l"}},
		{[]string{"ls", "-l"}, "", []string{"ls", "-l"}},
		{[]string{"--", "dev1"}, "", []string{"dev1"}},
	} {
		vm, cmd, err := splitVMArg(c, tc.args)
		if err != nil || vm != tc.vm || strings.Join(cmd, " ") != strings.Join(tc.command, " ") || len(cmd) != len(tc.command) {
			t.Errorf("splitVMArg(%q) = %q, %q, %v", tc.args, vm, cmd, err)
		}
	}
}

func TestConfirmYes(t *testing.T) {
	for in, want := range map[string]bool{"\n": true, "": true, "y\n": true, "yes\n": true, "n\n": false, "No\n": false} {
		if got := confirmYes(strings.NewReader(in), new(strings.Builder), "start?"); got != want {
			t.Errorf("confirmYes(%q) = %v", in, got)
		}
	}
}
