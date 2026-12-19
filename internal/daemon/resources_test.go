package daemon

import (
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestDecideBalloonPressureAndIdlePolicy(t *testing.T) {
	const gib = uint64(1) << 30
	st := newBalloonState(4 * gib)
	now := time.Now()

	// Idle for less than 30s: no shrink yet.
	if got := decideBalloon(now, st, balloonSample{Available: 3 * gib, ProbeOK: true, BootID: "b1"}); got != 4*gib {
		t.Fatalf("initial = %d", got)
	}
	if got := decideBalloon(now.Add(10*time.Second), st, balloonSample{Available: 3 * gib, ProbeOK: true, BootID: "b1"}); got != 4*gib {
		t.Fatalf("early shrink = %d", got)
	}
	// Idle past 30s: reclaim at most 1/4 of excess (min 256 MiB).
	got := decideBalloon(now.Add(41*time.Second), st, balloonSample{Available: 3 * gib, ProbeOK: true, BootID: "b1"})
	if got >= 4*gib || got < 3*gib {
		t.Fatalf("idle reclaim out of bounds: %d", got)
	}
	// Pressure immediately returns toward the limit.
	st.current = 2 * gib
	if got := decideBalloon(now.Add(42*time.Second), st, balloonSample{Available: 100 << 20, PSISome: 2.5, ProbeOK: true, BootID: "b1"}); got != 3*gib {
		t.Fatalf("pressure grow = %d, want %d", got, 3*gib)
	}
	// OOM or probe failure restores the full limit immediately.
	st.current = 2 * gib
	if got := decideBalloon(now.Add(43*time.Second), st, balloonSample{Available: 3 * gib, OOMKills: 1, ProbeOK: true, BootID: "b1"}); got != 4*gib {
		t.Fatalf("oom restore = %d", got)
	}
	st.current = 2 * gib
	if got := decideBalloon(now.Add(44*time.Second), st, balloonSample{ProbeOK: false, BootID: "b1"}); got != 4*gib {
		t.Fatalf("probe failure restore = %d", got)
	}
}

func TestWatchBalloonSkippedOnWindows(t *testing.T) {
	cases := []struct {
		goos string
		spec *vm.Spec
		want bool
	}{
		{"windows", &vm.Spec{Balloon: true, Role: "user"}, false},
		{"linux", &vm.Spec{Balloon: true, Role: "user"}, true},
		{"darwin", &vm.Spec{Balloon: true, Role: "user"}, true},
		{"linux", &vm.Spec{Balloon: false, Role: "user"}, false},
		{"linux", &vm.Spec{Balloon: true, Role: "gateway"}, false},
		{"linux", nil, false},
	}
	for _, tc := range cases {
		if got := watchBalloonSupported(tc.goos, tc.spec); got != tc.want {
			t.Errorf("watchBalloonSupported(%q, %+v) = %v, want %v", tc.goos, tc.spec, got, tc.want)
		}
	}
}

func TestBalloonBackoffAndRecovery(t *testing.T) {
	const gib = uint64(1) << 30
	st := newBalloonState(4 * gib)
	st.bootID = "b1"
	applied := 4 * gib
	interval := balloonBaseInterval

	// Steady idle-but-not-shrinking guest backs off 5s -> 10s -> 20s -> 30s -> 30s.
	calmSample := balloonSample{Available: 2 * gib, PSISome: 0, OOMKills: 0, BootID: "b1", ProbeOK: true}
	wantBackoff := []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second}
	for i, want := range wantBackoff {
		target := decideBalloon(time.Now(), st, calmSample)
		calm := balloonCalm("b1", 0, st, calmSample, target != applied)
		interval = nextBalloonInterval(interval, false, calm)
		if interval != want {
			t.Fatalf("step %d: interval = %s, want %s", i, interval, want)
		}
	}

	// Each disturbance resets the next probe to 5s.
	disturbances := []struct {
		name         string
		sample       balloonSample
		prevBoot     string
		prevOOM      uint64
		changeTarget bool
	}{
		{"target changed", calmSample, "b1", 0, true},
		{"pressure psi", balloonSample{Available: 2 * gib, PSISome: 3.0, BootID: "b1", ProbeOK: true}, "b1", 0, false},
		{"low available", balloonSample{Available: 200 << 20, BootID: "b1", ProbeOK: true}, "b1", 0, false},
		{"new oom", balloonSample{Available: 2 * gib, OOMKills: 2, BootID: "b1", ProbeOK: true}, "b1", 1, false},
		{"reboot", balloonSample{Available: 2 * gib, OOMKills: 0, BootID: "b2", ProbeOK: true}, "b1", 0, false},
		{"probe failure", balloonSample{ProbeOK: false}, "b1", 0, false},
	}
	for _, d := range disturbances {
		if balloonCalm(d.prevBoot, d.prevOOM, st, d.sample, d.changeTarget) {
			t.Errorf("%s: expected not calm", d.name)
		}
		if got := nextBalloonInterval(30*time.Second, false, false); got != balloonBaseInterval {
			t.Errorf("%s: reset interval = %s, want 5s", d.name, got)
		}
	}

	// Eco mode stays at 30s even right after activity.
	for _, calm := range []bool{true, false} {
		if got := nextBalloonInterval(balloonBaseInterval, true, calm); got != balloonMaxInterval {
			t.Errorf("eco (calm=%v): interval = %s, want 30s", calm, got)
		}
	}
}
