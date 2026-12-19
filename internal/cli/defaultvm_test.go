package cli

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/vm"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

func TestRelInside(t *testing.T) {
	sep := string(filepath.Separator)
	root := filepath.Join(sep+"src", "web")
	for _, tc := range []struct {
		p    string
		want string
		ok   bool
	}{
		{root, "", true},
		{root + sep, "", true},
		{filepath.Join(root, "a", "b"), "a/b", true},
		{filepath.Join(root, "..", "web2"), "", false},
		{root + "2", "", false},
		{filepath.Join(sep + "src"), "", false},
		{sep, "", false},
	} {
		got, ok := relInside(root, tc.p, true)
		if ok != tc.ok || got != tc.want {
			t.Errorf("relInside(%q, %q) = %q, %v; want %q, %v", root, tc.p, got, ok, tc.want, tc.ok)
		}
	}
	if runtime.GOOS == "windows" {
		// drive letters and folder names compare case-insensitively, and
		// the result keeps the cwd's spelling
		got, ok := relInside(`C:\Src\Web`, `c:\src\web\Api\v1`, true)
		if !ok || got != "Api/v1" {
			t.Errorf("windows case: %q, %v", got, ok)
		}
	} else {
		upper := filepath.Join(sep+"src", "Web", "api")
		if _, ok := relInside(root, upper, false); ok {
			t.Error("case-sensitive match must not confuse Web with web")
		}
	}
}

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
				role := "user"
				if strings.HasPrefix(n, "bake-") {
					role = ""
				}
				items = append(items, view(n, role))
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

func saveWorkspace(t *testing.T, p *paths.Paths, id, vm, host string) {
	t.Helper()
	ws := &workspace.Workspace{ID: id, VM: vm, Mode: workspace.ModeMount, HostPath: host, GuestPath: workspace.GuestPathFor(id)}
	if err := workspace.NewStore(p).Save(ws); err != nil {
		t.Fatal(err)
	}
}

func setDefaultVM(t *testing.T, p *paths.Paths, name string) {
	t.Helper()
	if err := config.SetDefaultVM(p.ConfigFile(), name); err != nil {
		t.Fatal(err)
	}
}

func defaultVM(t *testing.T, p *paths.Paths) string {
	t.Helper()
	def, err := effectiveDefaultVM(p)
	if err != nil {
		t.Fatal(err)
	}
	return def
}

func TestCmdDefaultVM(t *testing.T) {
	p, _ := fakeVMDaemon(t, "dev1", "dev2")
	saveSpec := func(name, role string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(p.VMs, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := (&vm.Spec{Name: name, Role: role, Image: "ubuntu:26.04", User: "dev"}).Save(p); err != nil {
			t.Fatal(err)
		}
	}
	saveSpec("dev1", "user")
	saveSpec("dev2", "user")
	saveSpec("pvm-gw1", "gateway")
	if err := os.WriteFile(p.ConfigFile(), []byte("# mine\nupdate_check: true\ndefault_vm: dev1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Legacy config.yaml default_vm is read until defaults.json is written.
	if code, out := captureStdout(t, func() int { return CmdDefault(nil) }); code != 0 || !strings.Contains(out, "default_vm: dev1") {
		t.Fatalf("legacy config fallback: %d %q", code, out)
	}
	// Setting via CmdDefault writes defaults.json and removes legacy default_vm from config.yaml.
	if code, out := captureStdout(t, func() int { return CmdDefault([]string{"dev2"}) }); code != 0 || out != "default vm set to dev2\n" {
		t.Fatalf("set: %d %q", code, out)
	}
	if code, out := captureStdout(t, func() int { return CmdDefault(nil) }); code != 0 || !strings.Contains(out, "default_vm: dev2") {
		t.Fatalf("print: %d %q", code, out)
	}
	if data, _ := os.ReadFile(p.ConfigFile()); strings.Contains(string(data), "default_vm") {
		t.Fatalf("legacy default_vm should be migrated out of config.yaml: %q", data)
	}
	for _, bad := range [][]string{{"gone"}, {"pvm-gw1"}, {"a/b"}, {"dev1", "dev2"}, {"--clear", "dev1"}} {
		if code := CmdDefault(bad); code == 0 {
			t.Errorf("CmdDefault(%q) = 0, want non-zero", bad)
		}
	}
	if got := defaultVM(t, p); got != "dev2" {
		t.Fatalf("a rejected call changed the default vm to %q", got)
	}
	if code, out := captureStdout(t, func() int { return CmdDefault([]string{"--clear"}) }); code != 0 || out != "cleared default vm\n" {
		t.Fatalf("clear: %d %q", code, out)
	}
	if data, _ := os.ReadFile(p.ConfigFile()); string(data) != "# mine\nupdate_check: true\n" {
		t.Fatalf("config = %q", data)
	}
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
	if code != 0 || !strings.Contains(out, "dev1 was the default vm; the setting is cleared") {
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

func TestResolveVM(t *testing.T) {
	t.Run("explicit name wins", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		name, ws, _, err := resolveVM(c, p, "dev2")
		if err != nil || name != "dev2" || ws != nil {
			t.Fatalf("got %q %v %v", name, ws, err)
		}
	})
	t.Run("workspace of the cwd", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		outer := t.TempDir()
		inner := filepath.Join(outer, "api")
		if err := os.MkdirAll(filepath.Join(inner, "src"), 0o700); err != nil {
			t.Fatal(err)
		}
		saveWorkspace(t, p, "outer", "dev1", outer)
		saveWorkspace(t, p, "inner", "dev2", inner)
		t.Chdir(filepath.Join(inner, "src"))
		name, ws, rel, err := resolveVM(c, p, "")
		if err != nil || name != "dev2" || ws == nil || ws.ID != "inner" || rel != "src" {
			t.Fatalf("got %q %v %q %v", name, ws, rel, err)
		}
		// an explicit name for the workspace's own vm keeps the directory
		if _, ws, rel, _ := resolveVM(c, p, "dev2"); ws == nil || rel != "src" {
			t.Fatalf("explicit same vm lost the workspace: %v %q", ws, rel)
		}
		// another vm does not start in a folder it does not have
		if _, ws, _, _ := resolveVM(c, p, "dev1"); ws != nil {
			t.Fatalf("explicit other vm kept workspace %s", ws.ID)
		}
	})
	t.Run("workspace vm deleted", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1")
		dir := t.TempDir()
		saveWorkspace(t, p, "web", "gone", dir)
		t.Chdir(dir)
		if _, _, _, err := resolveVM(c, p, ""); err == nil || !strings.Contains(err.Error(), "workspace web belongs to vm gone") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("only user vm", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "bake-ubuntu")
		t.Chdir(t.TempDir())
		name, ws, _, err := resolveVM(c, p, "")
		if err != nil || name != "dev1" || ws != nil {
			t.Fatalf("leftover bake VM must be ignored: got %q %v %v", name, ws, err)
		}
	})
	t.Run("exact case workspace wins over folded", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("NTFS is case-insensitive")
		}
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		base := t.TempDir()
		lower := filepath.Join(base, "web")
		upper := filepath.Join(base, "Web")
		if err := os.MkdirAll(lower, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(upper, 0o700); err != nil {
			t.Fatal(err)
		}
		saveWorkspace(t, p, "a-lower", "dev1", lower)
		saveWorkspace(t, p, "b-upper", "dev2", upper)
		t.Chdir(upper)
		if name, _, _, err := resolveVM(c, p, ""); err != nil || name != "dev2" {
			t.Fatalf("exact-case workspace: got %q, %v", name, err)
		}
	})
	t.Run("default vm", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		setDefaultVM(t, p, "dev2")
		t.Chdir(t.TempDir())
		name, ws, _, err := resolveVM(c, p, "")
		if err != nil || name != "dev2" || ws != nil {
			t.Fatalf("got %q %v %v", name, ws, err)
		}
		if name, _, _, _ := resolveVM(c, p, "dev1"); name != "dev1" {
			t.Fatalf("explicit name lost to the default vm: %q", name)
		}
	})
	t.Run("workspace before default vm", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		setDefaultVM(t, p, "dev2")
		dir := t.TempDir()
		saveWorkspace(t, p, "web", "dev1", dir)
		t.Chdir(dir)
		name, ws, _, err := resolveVM(c, p, "")
		if err != nil || name != "dev1" || ws == nil || ws.ID != "web" {
			t.Fatalf("got %q %v %v", name, ws, err)
		}
	})
	t.Run("default vm in a workspace without a vm", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		setDefaultVM(t, p, "dev2")
		dir := t.TempDir()
		saveWorkspace(t, p, "web", "", dir)
		t.Chdir(dir)
		name, ws, _, err := resolveVM(c, p, "")
		if err != nil || name != "dev2" || ws == nil || ws.ID != "web" {
			t.Fatalf("got %q %v %v", name, ws, err)
		}
	})
	t.Run("default vm deleted", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1")
		setDefaultVM(t, p, "gone")
		t.Chdir(t.TempDir())
		_, _, _, err := resolveVM(c, p, "")
		if err == nil || !strings.Contains(err.Error(), "default vm gone does not exist") || !strings.Contains(err.Error(), "pvm default --clear") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("default vm is a gateway", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1")
		setDefaultVM(t, p, "pvm-gw1")
		t.Chdir(t.TempDir())
		if _, _, _, err := resolveVM(c, p, ""); err == nil || !strings.Contains(err.Error(), "default vm pvm-gw1 does not exist") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("several vms", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev2", "dev1")
		t.Chdir(t.TempDir())
		_, _, _, err := resolveVM(c, p, "")
		if err == nil || !strings.Contains(err.Error(), "name one: dev1, dev2") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("no vm", func(t *testing.T) {
		p, c := fakeVMDaemon(t)
		t.Chdir(t.TempDir())
		if _, _, _, err := resolveVM(c, p, ""); err == nil || !strings.Contains(err.Error(), "pvm create") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestResolveVMSymlinkWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs privileges on Windows")
	}
	base := t.TempDir()
	realRoot := filepath.Join(base, "real-proj")
	if err := os.MkdirAll(filepath.Join(realRoot, "src", "api"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(base, "linked-proj")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Fatal(err)
	}

	t.Run("workspace on real path, cwd through symlink", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		saveWorkspace(t, p, "proj", "dev1", realRoot)
		t.Chdir(filepath.Join(linkRoot, "src", "api"))
		name, ws, rel, err := resolveVM(c, p, "")
		if err != nil || name != "dev1" || ws == nil || ws.ID != "proj" || rel != "src/api" {
			t.Fatalf("got %q %v %q %v", name, ws, rel, err)
		}
	})
	t.Run("workspace on symlink, cwd on real path", func(t *testing.T) {
		p, c := fakeVMDaemon(t, "dev1", "dev2")
		saveWorkspace(t, p, "proj", "dev2", linkRoot)
		t.Chdir(filepath.Join(realRoot, "src"))
		name, ws, rel, err := resolveVM(c, p, "")
		if err != nil || name != "dev2" || ws == nil || ws.ID != "proj" || rel != "src" {
			t.Fatalf("got %q %v %q %v", name, ws, rel, err)
		}
	})
	t.Run("macOS /tmp vs /private/tmp", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("macOS /tmp symlink")
		}
		dir, err := os.MkdirTemp("/tmp", "pvm-ws-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		p, c := fakeVMDaemon(t, "dev1")
		saveWorkspace(t, p, "tmpws", "dev1", dir)
		t.Chdir(filepath.Join("/private"+dir, "sub"))
		name, ws, rel, err := resolveVM(c, p, "")
		if err != nil || name != "dev1" || ws == nil || ws.ID != "tmpws" || rel != "sub" {
			t.Fatalf("got %q %v %q %v", name, ws, rel, err)
		}
	})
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
