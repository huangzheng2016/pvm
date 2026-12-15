package daemon

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestDecideStall(t *testing.T) {
	cases := []struct {
		name string
		in   stallInput
		want stallAction
	}{
		{name: "high cpu no progress restarts once", in: stallInput{CPUPercent: 99.7, StallTicks: 2}, want: stallRestart},
		{name: "first quiet tick is not yet a stall", in: stallInput{CPUPercent: 99.7, StallTicks: 1}, want: stallContinue},
		{name: "ssh ready is healthy", in: stallInput{SSHReady: true, CPUPercent: 99.7, StallTicks: 2}, want: stallContinue},
		{name: "console progressing is not stalled", in: stallInput{ConsoleProgress: true, CPUPercent: 99.7, StallTicks: 2}, want: stallContinue},
		{name: "low cpu is not stalled", in: stallInput{CPUPercent: 20, StallTicks: 2}, want: stallContinue},
		{name: "second stall only warns", in: stallInput{CPUPercent: 99.7, Attempts: 1, StallTicks: 2}, want: stallWarn},
		{name: "second stall also needs two ticks", in: stallInput{CPUPercent: 99.7, Attempts: 1, StallTicks: 1}, want: stallContinue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decideStall(tc.in); got != tc.want {
				t.Fatalf("decideStall(%+v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestCPUIntervalSample(t *testing.T) {
	var c cpuInterval
	t0 := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	// Busy boot so far: lifetime average (ps %cpu) would sit near 100%.
	if _, ok := c.sample(100, "boot1", 80, t0); ok {
		t.Fatal("first sample has no interval yet")
	}
	// Now the guest blocks waiting: near-zero CPU over the 15s tick despite
	// the high lifetime average must not count as a stall.
	cpu, ok := c.sample(100, "boot1", 80.05, t0.Add(15*time.Second))
	if !ok || cpu >= 95 {
		t.Fatalf("idle interval after busy boot = %.2f%% (ok=%v), want <95%%", cpu, ok)
	}
	if got := decideStall(stallInput{CPUPercent: cpu, StallTicks: 2}); got != stallContinue {
		t.Fatalf("idle interval decided %v, want stallContinue", got)
	}

	// A genuinely spinning interval crosses the threshold.
	cpu, ok = c.sample(100, "boot1", 80.05+14.8, t0.Add(30*time.Second))
	if !ok || math.Abs(cpu-14.8/15*100) > 0.01 {
		t.Fatalf("spinning interval = %.2f%% (ok=%v), want %.2f%%", cpu, ok, 14.8/15*100)
	}
	if got := decideStall(stallInput{CPUPercent: cpu, StallTicks: 2}); got != stallRestart {
		t.Fatalf("spinning interval decided %v, want stallRestart", got)
	}

	// A restarted QEMU re-baselines instead of diffing across processes.
	if _, ok := c.sample(101, "boot2", 1.2, t0.Add(45*time.Second)); ok {
		t.Fatal("new process must re-baseline")
	}
	if _, ok := c.sample(101, "boot2", 0.5, t0.Add(60*time.Second)); ok {
		t.Fatal("decreasing cpu counter must not produce a percentage")
	}
	if _, ok := c.sample(101, "boot2", 1.5, t0.Add(60*time.Second)); ok {
		t.Fatal("zero wall delta must not divide by zero")
	}
}

func TestParseLinuxProcCPUTime(t *testing.T) {
	stat := "1234 (qemu system (aarch64)) S 1 1234 1234 0 -1 4194560 100 0 0 0 250 150 0 0 20 0 4 0 1000 1000000 5000 18446744073709551615\n"
	got, err := parseLinuxProcCPUTime(stat)
	if err != nil || got != 4.0 {
		t.Fatalf("parseLinuxProcCPUTime = %v, %v; want 4.0", got, err)
	}
	if _, err := parseLinuxProcCPUTime("1234 (broken"); err == nil {
		t.Fatal("missing paren should error")
	}
	if _, err := parseLinuxProcCPUTime("1234 (ok) S 1 2 3"); err == nil {
		t.Fatal("short stat should error")
	}
}

func TestParseCPUTime(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want float64
	}{
		{"  0:00.01\n", 0.01},
		{"192:35.48", 192*60 + 35.48},
		{"01:02:03.50", 3723.5},
		{"00:00:00", 0},
		{"2-03:04:05", 2*86400 + 3*3600 + 4*60 + 5},
		{"1-02:03:04.25", 86400 + 2*3600 + 3*60 + 4.25},
	} {
		got, err := parseCPUTime(tc.in)
		if err != nil || math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("parseCPUTime(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"", "-", "not-a-time", "1:2:3:4", "1:-5", "1:bad"} {
		if _, err := parseCPUTime(in); err == nil {
			t.Errorf("parseCPUTime(%q) should error", in)
		}
	}
}

func TestProcCPUTimeLiveAndMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		if _, err := procCPUTime(os.Getpid()); err == nil {
			t.Fatal("windows should report unsupported")
		}
		return
	}
	before, err := procCPUTime(os.Getpid())
	if err != nil {
		t.Fatalf("procCPUTime(self): %v", err)
	}
	deadline := time.Now().Add(30 * time.Millisecond)
	for time.Now().Before(deadline) {
	}
	after, err := procCPUTime(os.Getpid())
	if err != nil {
		t.Fatalf("procCPUTime(self) second read: %v", err)
	}
	var c cpuInterval
	c.sample(os.Getpid(), "self", before, time.Now().Add(-time.Second))
	pct, ok := c.sample(os.Getpid(), "self", after, time.Now())
	if !ok || pct <= 0 {
		t.Fatalf("busy loop interval = %.2f%% (ok=%v), want >0", pct, ok)
	}
	if _, err := procCPUTime(99999999); err == nil {
		t.Fatal("missing pid should error")
	}
}

func TestCheckUnixSocketPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	limit := 108
	if runtime.GOOS == "darwin" {
		limit = 104
	}
	if err := checkUnixSocketPath(filepath.Join(t.TempDir(), "daemon.sock")); err != nil {
		t.Fatalf("short path rejected: %v", err)
	}
	if err := checkUnixSocketPath("tcp:127.0.0.1:12345"); err != nil {
		t.Fatalf("tcp endpoint rejected: %v", err)
	}
	if err := checkUnixSocketPath(strings.Repeat("a", limit-1)); err != nil {
		t.Fatalf("path of %d bytes rejected: %v", limit-1, err)
	}
	for _, n := range []int{limit, limit + 40} {
		err := checkUnixSocketPath(strings.Repeat("a", n))
		if err == nil || !strings.Contains(err.Error(), "PVM_HOME is too long for Unix sockets") {
			t.Fatalf("path of %d bytes: got %v, want PVM_HOME length error", n, err)
		}
	}
}

func TestEnsureLinkRetryLongSocketFailsFast(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}
	t.Setenv("PVM_HOME", filepath.Join(t.TempDir(), strings.Repeat("h", 90)))
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	st, err := cluster.LoadStore(p.Home + "/clusters")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{P: p, Clusters: st, vms: map[string]*vm.Spec{}, mapMu: newMapGate()}
	cl, err := st.Ensure(1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err = s.ensureLinkRetry(ctx, cl, "dev1")
	if err == nil || !strings.Contains(err.Error(), "PVM_HOME is too long for Unix sockets") {
		t.Fatalf("ensureLinkRetry = %v, want PVM_HOME length error", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("ensureLinkRetry retried instead of failing fast (%v)", time.Since(start))
	}
}

func TestRaiseFileLimit(t *testing.T) {
	raiseFileLimit()
}
