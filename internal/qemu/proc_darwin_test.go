//go:build darwin

package qemu

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestIdentityOfIgnoresTimeZone(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()

	var first *ProcIdentity
	for _, tz := range []string{"UTC", "Asia/Shanghai", "America/New_York", "Pacific/Kiritimati"} {
		t.Setenv("TZ", tz)
		id, err := IdentityOf(cmd.Process.Pid)
		if err != nil {
			t.Fatalf("TZ=%s: IdentityOf: %v", tz, err)
		}
		if first == nil {
			first = id
		} else if *id != *first {
			t.Fatalf("TZ=%s changed identity: got %+v, want %+v", tz, id, first)
		}
		if !first.Alive() {
			t.Fatalf("TZ=%s: live process reported dead", tz)
		}
	}

	ps := exec.Command("/bin/ps", "-p", strconv.Itoa(cmd.Process.Pid), "-o", "lstart=")
	ps.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := ps.Output()
	if err != nil {
		t.Fatalf("ps lstart: %v", err)
	}
	if want := strings.TrimSpace(string(out)); first.Started != want {
		t.Fatalf("Started = %q, want UTC ps lstart %q", first.Started, want)
	}

	cmd.Process.Kill()
	cmd.Wait()
	if first.Alive() {
		t.Fatal("reaped process reported alive")
	}
	if _, err := IdentityOf(cmd.Process.Pid); err != errNoProc {
		t.Fatalf("IdentityOf(dead) = %v, want errNoProc", err)
	}
}

func TestIdentityOfWithoutPS(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	id, err := IdentityOf(os.Getpid())
	if err != nil {
		t.Fatalf("IdentityOf without ps in PATH: %v", err)
	}
	if !id.Alive() {
		t.Fatal("self not alive without ps in PATH")
	}
}

func TestKillVerifiedChecksIdentity(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	id, err := IdentityOf(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}

	otherTime := *id
	otherTime.Started = "Thu Jan  1 00:00:00 1970"
	if err := killVerified(&RunState{PID: id.PID, Ident: &otherTime}, syscall.SIGTERM); err != nil {
		t.Fatalf("mismatched start time: %v", err)
	}
	otherComm := *id
	otherComm.Comm = "not-qemu"
	if err := killVerified(&RunState{PID: id.PID, Ident: &otherComm}, syscall.SIGTERM); err != nil {
		t.Fatalf("mismatched comm: %v", err)
	}
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("process signalled despite identity mismatch: %v", err)
	}

	if err := killVerified(&RunState{PID: id.PID, Ident: id}, syscall.SIGTERM); err != nil {
		t.Fatalf("killVerified: %v", err)
	}
	if !waitDead(id, 5*time.Second) {
		t.Fatal("process did not exit after verified SIGTERM")
	}
}

func TestInstanceRunningAcrossTimeZones(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()

	t.Setenv("TZ", "Asia/Shanghai")
	ident, err := IdentityOf(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(RunState{PID: cmd.Process.Pid, Ident: ident, Started: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	inst := &Instance{StatePath: filepath.Join(t.TempDir(), "run.json")}
	if err := os.WriteFile(inst.StatePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tz := range []string{"UTC", "America/Los_Angeles", "Pacific/Auckland"} {
		t.Setenv("TZ", tz)
		if got, err := inst.Running(); err != nil || got == nil {
			t.Fatalf("TZ=%s: Running() = %+v, %v; want running VM", tz, got, err)
		}
	}
}
