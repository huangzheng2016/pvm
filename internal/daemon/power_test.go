package daemon

import (
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/qemu"
)

// step runs one controller tick on v at now with load, as powerStep does.
func step(v *powerVM, now time.Time, load float64, auto, ready bool) qemu.PowerMode {
	v.load = load
	mode, why := decidePower(v, now, auto, ready)
	if mode != v.mode {
		v.mode, v.since = mode, now
	}
	v.reason = why
	return mode
}

func TestDecidePower(t *testing.T) {
	t0 := time.Now()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

	t.Run("off", func(t *testing.T) {
		v := &powerVM{cpus: 4}
		if m := step(v, at(0), 3, false, true); m != qemu.PowerFull || v.reason != reasonOff {
			t.Fatalf("mode %s %s", m, v.reason)
		}
	})

	t.Run("busy then idle", func(t *testing.T) {
		v := &powerVM{cpus: 8}
		if m := step(v, at(0), 0.05, true, true); m != qemu.PowerEco {
			t.Fatalf("idle start: %s", m)
		}
		if m := step(v, at(1), 0.9, true, true); m != qemu.PowerEco {
			t.Fatal("one busy sample must not leave eco")
		}
		if m := step(v, at(2), 0.9, true, true); m != qemu.PowerPerf || v.reason != reasonBusy {
			t.Fatalf("two busy samples: %s %s", m, v.reason)
		}
		// a dip under the busy line but over half of it is not idle
		step(v, at(3), 0.3, true, true)
		for s := 4; s < 64; s++ {
			if m := step(v, at(s), 0.1, true, true); m != qemu.PowerPerf {
				t.Fatalf("left perf after %d s of idle", s-4)
			}
		}
		if m := step(v, at(64), 0.1, true, true); m != qemu.PowerEco || v.reason != reasonIdle {
			t.Fatalf("a minute idle: %s %s", m, v.reason)
		}
	})

	t.Run("one vCPU gateway", func(t *testing.T) {
		v := &powerVM{cpus: 1}
		step(v, at(0), 0.45, true, true)
		if m := step(v, at(1), 0.45, true, true); m != qemu.PowerPerf {
			t.Fatalf("0.45 of one vCPU is busy: %s", m)
		}
	})

	t.Run("hold", func(t *testing.T) {
		v := &powerVM{cpus: 4, holdUntil: at(30), holdWhy: reasonApp}
		if m := step(v, at(0), 0, true, true); m != qemu.PowerPerf || v.reason != reasonApp {
			t.Fatalf("hold: %s %s", m, v.reason)
		}
		// idle all along: eco a minute after the idle began, not after
		// the hold ended
		for s := 1; s < 60; s++ {
			if m := step(v, at(s), 0, true, true); m != qemu.PowerPerf {
				t.Fatalf("left perf at %d s", s)
			}
		}
		if m := step(v, at(61), 0, true, true); m != qemu.PowerEco {
			t.Fatalf("after hold and a minute idle: %s", m)
		}
	})

	t.Run("start by hand", func(t *testing.T) {
		v := &powerVM{cpus: 4, startHold: true}
		if m := step(v, at(0), 0, true, false); m != qemu.PowerPerf || v.reason != reasonStart {
			t.Fatalf("booting: %s %s", m, v.reason)
		}
		step(v, at(40), 0, true, true)
		if v.holdUntil != at(40).Add(holdStart) {
			t.Fatalf("hold after ready: %v", v.holdUntil.Sub(at(40)))
		}
	})

	t.Run("start at login", func(t *testing.T) {
		v := &powerVM{cpus: 4, ecoBoot: true, ecoBootEnd: at(600)}
		for s := 0; s < 5; s++ {
			if m := step(v, at(s), 3, true, false); m != qemu.PowerEco || v.reason != reasonLogin {
				t.Fatalf("a booting login VM stays in eco: %s %s", m, v.reason)
			}
		}
		step(v, at(5), 3, true, true)
		if m := step(v, at(6), 3, true, true); m != qemu.PowerPerf {
			t.Fatalf("ready and busy: %s", m)
		}
		v = &powerVM{cpus: 4, ecoBoot: true, ecoBootEnd: at(600)}
		step(v, at(601), 3, true, false)
		if m := step(v, at(602), 3, true, false); m != qemu.PowerPerf {
			t.Fatalf("eco boot ends after ecoBootMax: %s", m)
		}
	})

	t.Run("gateway eco prewarm stays eco until ready then idle", func(t *testing.T) {
		v := &powerVM{cpus: 1, ecoBoot: true, ecoBootEnd: at(600)}
		for s := 0; s < 5; s++ {
			if m := step(v, at(s), 0.95, true, false); m != qemu.PowerEco || v.reason != reasonLogin {
				t.Fatalf("booting eco gateway left eco at %ds: %s %s", s, m, v.reason)
			}
		}
		if m := step(v, at(5), 0.02, true, true); m != qemu.PowerEco || v.reason != reasonIdle {
			t.Fatalf("ready idle gateway should remain eco: %s %s", m, v.reason)
		}
	})

	t.Run("gateway eco prewarm promotes to perf on manual start", func(t *testing.T) {
		v := &powerVM{cpus: 1, ecoBoot: true, ecoBootEnd: at(600)}
		if m := step(v, at(0), 0.95, true, false); m != qemu.PowerEco || v.reason != reasonLogin {
			t.Fatalf("initial eco prewarm: %s %s", m, v.reason)
		}
		// powerStartHold flips startHold=true, ecoBoot=false.
		v.startHold, v.ecoBoot = true, false
		if m := step(v, at(1), 0.95, true, false); m != qemu.PowerPerf || v.reason != reasonStart {
			t.Fatalf("promoted gateway must enter perf(start): %s %s", m, v.reason)
		}
	})
}
