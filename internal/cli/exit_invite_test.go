package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/exit"
)

var testInvite = exit.Invite{Server: "vps.example.com:18443", Fingerprint: strings.Repeat("ab", 32), Secret: "c2VjcmV0LXNlY3JldC1zZWNyZXQ"}.String()

// fakeSSH puts an ssh on PATH that runs the remote command here, and a
// pvm-exit that records its arguments and prints an invite. sudo is a
// stub that fails as sudo -n does without a password when nopass is
// false.
func fakeSSH(t *testing.T, nopass bool) (logPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	bin := t.TempDir()
	logPath = filepath.Join(bin, "log")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// ssh [opts] -- dest 'sh -c ...': log the destination and options,
	// then run the command
	write("ssh", `echo "ssh $*" | cut -c1-80 >> `+logPath+`
while [ "$1" != "--" ]; do shift; done
shift 2
exec sh -c "$1"
`)
	write("pvm-exit", `echo "pvm-exit $*" >> `+logPath+`
echo `+testInvite+`
`)
	if nopass {
		write("sudo", `shift; exec "$@"`)
	} else {
		write("sudo", `echo "sudo: a password is required" >&2; exit 1`)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	return logPath
}

func TestExitInvite(t *testing.T) {
	log := fakeSSH(t, true)
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	dir := filepath.Join(home, "exits")
	if err := exit.SaveEntry(dir, &exit.Entry{Name: "my-exit", Server: "vps.example.com:18443"}); err != nil {
		t.Fatal(err)
	}
	if code := exitInvite([]string{"my-exit", "laptop"}); code == 0 {
		t.Fatal("an exit with no ssh destination must ask for --ssh")
	}
	code, out := captureStdout(t, func() int {
		return exitInvite([]string{"my-exit", "laptop", "--ssh", "root@vps.example.com", "--ssh-opt=-p", "--ssh-opt=2222", "--ttl", "2h", "--raw"})
	})
	if code != 0 || strings.TrimSpace(out) != testInvite {
		t.Fatalf("code %d, output %q", code, out)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "ssh -p 2222 -o BatchMode=yes -- root@vps.example.com") ||
		!strings.Contains(string(b), "pvm-exit invite laptop --raw --ttl 2h0m0s --server vps.example.com:18443 --exit my-exit") {
		t.Fatalf("calls:\n%s", b)
	}
	e, err := exit.LoadEntry(dir, "my-exit")
	if err != nil || e.SSH != "root@vps.example.com" || strings.Join(e.SSHOpts, " ") != "-p 2222" {
		t.Fatalf("saved destination: %+v, %v", e, err)
	}
	// the saved destination is used next time
	if code, out := captureStdout(t, func() int { return exitInvite([]string{"my-exit", "desktop"}) }); code != 0 || !strings.Contains(out, "pvm exit add my-exit --invite "+testInvite) {
		t.Fatalf("code %d, output %q", code, out)
	}
	if code := exitInvite([]string{"my-exit", "bad name"}); code == 0 {
		t.Fatal("a bad client name must be refused")
	}
	if code := exitInvite([]string{"my-exit", "laptop", "--ttl", "25h"}); code == 0 {
		t.Fatal("a ttl over 24h must be refused")
	}
}

func TestExitInviteSudoNeedsPassword(t *testing.T) {
	fakeSSH(t, false)
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	if err := exit.SaveEntry(filepath.Join(home, "exits"), &exit.Entry{Name: "my-exit", Server: "vps.example.com:18443", SSH: "dev@vps.example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("id"); err != nil {
		t.Skip("no id")
	}
	_, err := remoteInvite("dev@vps.example.com", nil, inviteScript("laptop", exit.DefaultInviteTTL, "vps.example.com:18443", "my-exit"))
	if os.Getuid() == 0 {
		// root runs pvm-exit without sudo
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), "needs a password") {
		t.Fatalf("err = %v", err)
	}
}

func TestInviteScriptParses(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	s := inviteScript("o'brien", exit.DefaultInviteTTL, "vps.example.com:18443", "my-exit")
	if out, err := exec.Command(sh, "-n", "-c", s).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.Contains(s, `'o'\''brien'`) {
		t.Fatalf("client name not quoted:\n%s", s)
	}
}
