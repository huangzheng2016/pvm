//go:build unix

package shellenv

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func extractMarker(script string) string {
	for _, part := range strings.Split(script, "'") {
		if strings.HasPrefix(part, "PVM_ENV_") {
			return part
		}
	}
	return ""
}

func TestParseMarkedBannersAndFormats(t *testing.T) {
	const marker = "PVM_ENV_0123456789abcdef"
	nul := bytes.Join([][]byte{
		[]byte("Welcome to my fancy shell!\r\n"),
		[]byte(marker + "\n"),
		[]byte("PATH=/opt/homebrew/bin:/usr/bin\x00"),
		[]byte("SSH_AUTH_SOCK=/tmp/agent.sock\x00"),
		[]byte("MULTI=line1\nline2\x00"),
		[]byte("PWD=/Users/dev\x00SHLVL=2\x00_=/usr/bin/env\x00TERM=xterm\x00OLDPWD=/\x00COLUMNS=80\x00LINES=24\x00"),
		[]byte("PVM_RESOLVING_ENV=1\x00"),
		[]byte("1BAD=x\x00BAD-KEY=y\x00"),
		[]byte("\n" + marker + "\n"),
		[]byte("logout banner\n"),
	}, nil)
	got, err := ParseMarked(nul, marker)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"PATH":          "/opt/homebrew/bin:/usr/bin",
		"SSH_AUTH_SOCK": "/tmp/agent.sock",
		"MULTI":         "line1\nline2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("nul parse = %#v, want %#v", got, want)
	}

	lines := "banner before\n" + marker + "\nPATH=/usr/bin:/bin\nLANG=en_US.UTF-8\nPWD=/tmp\nnot a pair\n" + marker + "\nafter\n"
	got, err = ParseMarked([]byte(lines), marker)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"PATH": "/usr/bin:/bin", "LANG": "en_US.UTF-8"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("line parse = %#v, want %#v", got, want)
	}

	for _, bad := range []string{"", "no markers", marker + "\nPATH=/bin", marker + "\n" + marker + "\n"} {
		if _, err := ParseMarked([]byte(bad), marker); err == nil {
			t.Errorf("ParseMarked(%q) succeeded", bad)
		}
	}
}

func TestMergePATH(t *testing.T) {
	got := MergePATH("/opt/homebrew/bin:relative:/usr/bin", "/usr/bin::./bin:~/bin:/usr/local/bin", "/opt/homebrew/bin")
	want := "/opt/homebrew/bin:/usr/bin:/usr/local/bin"
	if got != want {
		t.Fatalf("MergePATH = %q, want %q", got, want)
	}
	if got := MergePATH("relative:~/bin:."); got != "" {
		t.Fatalf("MergePATH of relative entries = %q", got)
	}
}

func TestOverlayMerge(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"TERM=xterm-256color",
		"PWD=/Users/dev/project",
		"LANG=C",
		"SHLVL=1",
	}
	vars := map[string]string{
		"PATH":          "/opt/homebrew/bin:/Users/dev/.cargo/bin:/usr/bin",
		"SSH_AUTH_SOCK": "/private/tmp/ssh-agent",
		"LANG":          "en_US.UTF-8",
		"TERM":          "dumb",
		"PWD":           "/Users/dev",
		"SHLVL":         "3",
	}
	out := overlay(base, vars, MergePATH(vars["PATH"]), "/bin/zsh", "/Users/dev")
	if got, want := Value(out, "PATH"), "/opt/homebrew/bin:/Users/dev/.cargo/bin:/usr/bin:/bin:/usr/local/bin:/Users/dev/.local/bin"; got != want {
		t.Errorf("PATH = %q, want %q", got, want)
	}
	for k, want := range map[string]string{
		"TERM": "xterm-256color", "PWD": "/Users/dev/project", "SHLVL": "1",
		"LANG": "en_US.UTF-8", "SSH_AUTH_SOCK": "/private/tmp/ssh-agent", "SHELL": "/bin/zsh",
	} {
		if got := Value(out, k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestResolverProbeFallbackAndCache(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	var flagsSeen [][]string
	r := New(Options{
		GOOS:    "darwin",
		Getenv:  func(k string) string { return map[string]string{"SHELL": "/bin/sh"}[k] },
		Environ: func() []string { return []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TERM=xterm"} },
		HomeDir: func() (string, error) { return "/Users/dev", nil },
		Now:     func() time.Time { return now },
	})
	r.opts.run = func(_ context.Context, shell string, args, env []string) ([]byte, error) {
		calls.Add(1)
		flagsSeen = append(flagsSeen, args[:len(args)-1])
		if Value(env, "TERM") != "dumb" || Value(env, ResolvingEnv) != "1" {
			t.Errorf("probe env = %v", env)
		}
		if calls.Load() == 1 {
			return nil, errors.New("no tty")
		}
		marker := extractMarker(args[len(args)-1])
		out := marker + "\nPATH=/opt/homebrew/bin:/usr/bin\nSSH_AUTH_SOCK=/tmp/sock\n" + marker + "\n"
		return []byte(out), nil
	}
	// /bin/sh uses login (-l -c) first, then (-c) when that fails.
	env := r.Merge([]string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TERM=xterm"})
	if got := Value(env, "PATH"); !strings.HasPrefix(got, "/opt/homebrew/bin:/usr/bin:") {
		t.Fatalf("resolved PATH = %q", got)
	}
	if got := Value(env, "SSH_AUTH_SOCK"); got != "/tmp/sock" {
		t.Fatalf("SSH_AUTH_SOCK = %q", got)
	}
	if !slices.Equal(flagsSeen[0], []string{"-l", "-c"}) || !slices.Equal(flagsSeen[1], []string{"-c"}) {
		t.Fatalf("attempts = %q", flagsSeen)
	}
	now = now.Add(5 * time.Minute)
	r.Merge(nil)
	if calls.Load() != 2 {
		t.Fatalf("calls within TTL = %d, want 2", calls.Load())
	}
	now = now.Add(6 * time.Minute)
	r.Merge(nil)
	if calls.Load() != 3 {
		t.Fatalf("calls after TTL = %d, want 3", calls.Load())
	}
}

func TestResolverInteractiveFirstForLoginShells(t *testing.T) {
	var attempts [][]string
	r := New(Options{
		GOOS:    "darwin",
		Getenv:  func(k string) string { return map[string]string{"SHELL": "/bin/zsh"}[k] },
		Environ: func() []string { return []string{"PATH=/usr/bin:/bin"} },
	})
	r.opts.run = func(_ context.Context, shell string, args, _ []string) ([]byte, error) {
		attempts = append(attempts, args[:len(args)-1])
		if len(attempts) == 1 {
			return nil, errors.New("interactive failed")
		}
		marker := extractMarker(args[len(args)-1])
		return []byte(marker + "\nPATH=/opt/homebrew/bin:/usr/bin\n" + marker + "\n"), nil
	}
	r.Merge(nil)
	want := [][]string{{"-l", "-i", "-c"}, {"-l", "-c"}}
	if !reflect.DeepEqual(attempts, want) {
		t.Fatalf("attempts = %v, want %v", attempts, want)
	}
}

func TestResolverSkipsProbeWhenPATHIsRich(t *testing.T) {
	r := New(Options{
		Getenv:  func(string) string { return "/bin/zsh" },
		Environ: func() []string { return []string{"PATH=/Users/dev/.local/bin:/usr/bin:/bin"} },
		HomeDir: func() (string, error) { return "/Users/dev", nil },
	})
	r.opts.run = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Fatal("probe ran for a terminal PATH")
		return nil, nil
	}
	env := r.Merge([]string{"PATH=/Users/dev/.local/bin:/usr/bin:/bin"})
	if got, want := Value(env, "PATH"), "/Users/dev/.local/bin:/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin"; got != want {
		t.Fatalf("PATH = %q, want %q", got, want)
	}
}

func TestAccountShellFromPasswd(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("unix only")
	}
	dir := t.TempDir()
	shell := filepath.Join(dir, "myshell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	passwd := filepath.Join(dir, "passwd")
	data := "root:x:0:0:root:/root:/bin/sh\ndev:x:1000:1000:Dev:/home/dev:" + shell + "\noff:x:1001:1001::/home/off:/usr/sbin/nologin\n"
	if err := os.WriteFile(passwd, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		envShell, user, uid, want string
	}{
		{"/bin/false", "dev", "1000", shell},
		{"relative/sh", "dev", "1000", shell},
		{"/usr/sbin/nologin", "off", "1001", "/bin/sh"},
		{shell, "off", "1001", shell},
	} {
		r := New(Options{
			GOOS:    "linux",
			Getenv:  func(k string) string { return map[string]string{"SHELL": tc.envShell}[k] },
			User:    func() (string, string, error) { return tc.user, tc.uid, nil },
			Passwd:  passwd,
			Environ: func() []string { return []string{"PATH=/usr/bin:/bin"} },
		})
		// Avoid getent on the host so the passwd fixture is what answers.
		if got := r.loginShell(); got != tc.want {
			t.Errorf("loginShell(SHELL=%q, user=%s) = %q, want %q", tc.envShell, tc.user, got, tc.want)
		}
	}
}

func TestProbeTimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	out, err := runShell(ctx, "/bin/sh", []string{"-c", "sleep 30 & echo $! > '" + pidFile + "'; wait"}, []string{"PATH=/usr/bin:/bin"})
	_ = out
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("runShell err = %v, elapsed = %s", err, time.Since(start))
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	// A killed process may still be a zombie briefly; give the reaper a moment.
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("background child %d survived the probe timeout", pid)
}
