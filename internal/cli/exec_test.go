package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/workspace"
)

func TestExecWorkspaceDir(t *testing.T) {
	var gotCmd []string
	p, _ := fakeVMDaemonWith(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v1/vms/dev1/exec", "/v1/vms/dev1/exec/stdin":
			gotCmd = nil
			var body struct {
				Cmd []string `json:"cmd"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			gotCmd = body.Cmd
			fmt.Fprintln(w, `{"done":true,"exit_code":0}`)
			return true
		}
		return false
	}, "dev1")

	host := t.TempDir()
	sub := filepath.Join(host, "sub", "it's")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		mode      workspace.Mode
		transport string
		wantCD    bool
	}{
		{"9p mount", workspace.ModeMount, workspace.Transport9p, true},
		{"mount default", workspace.ModeMount, "", true},
		{"sync", workspace.ModeSync, "", true},
		{"copy", workspace.ModeCopy, "", true},
		{"sftp mount", workspace.ModeMount, workspace.TransportSFTP, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := &workspace.Workspace{
				ID: "web", VM: "dev1", Mode: tc.mode, Transport: tc.transport,
				HostPath: host, GuestPath: "/workspace/web",
			}
			if err := workspace.NewStore(p).Save(ws); err != nil {
				t.Fatal(err)
			}
			t.Chdir(sub)
			code, _ := captureStdout(t, func() int { return CmdExec([]string{"dev1", "printf", "%s %s", "a b", "c"}) })
			if code != 0 {
				t.Fatalf("exec: exit %d", code)
			}
			if tc.wantCD {
				want := []string{"sh", "-c", `cd '/workspace/web/sub/it'"'"'s' && exec "$@"`, "sh", "printf", "%s %s", "a b", "c"}
				if !slices.Equal(gotCmd, want) {
					t.Errorf("cmd = %q, want %q", gotCmd, want)
				}
			} else {
				want := []string{"printf", "%s %s", "a b", "c"}
				if !slices.Equal(gotCmd, want) {
					t.Errorf("cmd = %q, want %q", gotCmd, want)
				}
			}
		})
	}

	t.Chdir(t.TempDir())
	if code, _ := captureStdout(t, func() int { return CmdExec([]string{"dev1", "true"}) }); code != 0 {
		t.Fatalf("exec outside workspace: exit %d", code)
	}
	if !slices.Equal(gotCmd, []string{"true"}) {
		t.Errorf("outside workspace: cmd = %q, want [true]", gotCmd)
	}
}

func TestExecInDirShellSemantics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := filepath.Join(t.TempDir(), "my dir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	argv := execInDir(dir, []string{"sh", "-c", `pwd; printf '<%s>' "$1"`, "sh", "a b"})
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("execInDir: %v: %s", err, out)
	}
	if string(out) != dir+"\n<a b>" {
		t.Errorf("output = %q, want %q", out, dir+"\n<a b>")
	}
	missing := filepath.Join(dir, "missing")
	marker := filepath.Join(dir, "ran")
	missingArgv := execInDir(missing, []string{"touch", marker})
	if out, err := exec.Command(missingArgv[0], missingArgv[1:]...).CombinedOutput(); err == nil {
		t.Fatalf("missing dir succeeded: %s", out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("command ran despite missing workspace dir")
	}
}

func TestSSHAgentFallbackWorkspaceDir(t *testing.T) {
	var gotCmd []string
	p, _ := fakeVMDaemonWith(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v1/vms/dev1/exec", "/v1/vms/dev1/exec/stdin":
			gotCmd = nil
			var body struct {
				Cmd []string `json:"cmd"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			gotCmd = body.Cmd
			fmt.Fprintln(w, `{"done":true,"exit_code":0}`)
			return true
		}
		return false
	}, "dev1")
	if runtime.GOOS == "windows" {
		t.Skip("needs a fake ssh shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\necho 'ssh: connect to host: Connection refused' >&2\nexit 255\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	host := t.TempDir()
	sub := filepath.Join(host, "src")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	ws := &workspace.Workspace{ID: "web", VM: "dev1", Mode: workspace.ModeMount, Transport: workspace.Transport9p, HostPath: host, GuestPath: "/workspace/web"}
	if err := workspace.NewStore(p).Save(ws); err != nil {
		t.Fatal(err)
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	oldStderr, oldStdin := os.Stderr, os.Stdin
	os.Stderr, os.Stdin = devNull, devNull
	defer func() { os.Stderr, os.Stdin = oldStderr, oldStdin }()

	t.Chdir(sub)
	if code, _ := captureStdout(t, func() int { return CmdSSH([]string{"-T", "dev1", "pwd"}) }); code != 0 {
		t.Fatalf("ssh fallback command: exit %d", code)
	}
	if want := []string{"sh", "-c", "cd '/workspace/web/src' && pwd"}; !slices.Equal(gotCmd, want) {
		t.Errorf("9p command: cmd = %q, want %q", gotCmd, want)
	}
	t.Chdir(host)
	if code, _ := captureStdout(t, func() int { return CmdSSH([]string{"-T", "dev1"}) }); code != 0 {
		t.Fatalf("ssh fallback login: exit %d", code)
	}
	if want := []string{"sh", "-c", "cd '/workspace/web' && exec bash -l"}; !slices.Equal(gotCmd, want) {
		t.Errorf("9p login: cmd = %q, want %q", gotCmd, want)
	}

	ws.Transport = workspace.TransportSFTP
	if err := workspace.NewStore(p).Save(ws); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if code, _ := captureStdout(t, func() int { return CmdSSH([]string{"-T", "dev1", "pwd"}) }); code != 0 {
		t.Fatalf("ssh fallback sftp: exit %d", code)
	}
	if want := []string{"sh", "-c", "pwd"}; !slices.Equal(gotCmd, want) {
		t.Errorf("sftp command: cmd = %q, want %q", gotCmd, want)
	}
	if !strings.Contains(strings.Join(gotCmd, " "), "pwd") {
		t.Errorf("command lost: %q", gotCmd)
	}
}
