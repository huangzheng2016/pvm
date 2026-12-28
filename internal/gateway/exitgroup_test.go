package gateway

import (
	"context"
	"net"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/device"
)

func TestExitGroupFailoverAnd60sFailback(t *testing.T) {
	m := newExitManager()
	t0 := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)

	// Two live tunnels (non-nil dev pointer stand-in for health checks).
	m.tuns["exit1"] = &exitTunnel{name: "exit1", idx: 0, dev: &device.Device{}}
	m.tuns["exit2"] = &exitTunnel{name: "exit2", idx: 1, dev: &device.Device{}}
	m.setExitHealth("exit1", true, t0)
	m.setExitHealth("exit2", true, t0)

	if changed := m.SetExitGroups(map[string][]string{"us-pool": {"exit1", "exit2"}}, t0); !changed {
		t.Fatal("expected initial group activation")
	}
	if got := m.ResolveExit("us-pool"); got != "exit1" {
		t.Fatalf("initial active = %q, want exit1", got)
	}

	// Primary drops -> immediate failover to exit2.
	m.setExitHealth("exit1", false, t0.Add(5*time.Second))
	if changed := m.ReconcileGroups(t0.Add(5 * time.Second)); !changed {
		t.Fatal("expected failover change")
	}
	if got := m.ResolveExit("us-pool"); got != "exit2" {
		t.Fatalf("after primary drop = %q, want exit2", got)
	}

	// Primary recovers at t+10s -> must NOT fail back before 60s continuous health.
	m.setExitHealth("exit1", true, t0.Add(10*time.Second))
	if changed := m.ReconcileGroups(t0.Add(69 * time.Second)); changed {
		t.Fatalf("failed back too early at 59s: active=%q", m.ResolveExit("us-pool"))
	}
	if got := m.ResolveExit("us-pool"); got != "exit2" {
		t.Fatalf("at 59s active = %q, want exit2", got)
	}

	// Primary flaps at t+50s -> continuous timer resets!
	m.setExitHealth("exit1", false, t0.Add(50*time.Second))
	m.setExitHealth("exit1", true, t0.Add(55*time.Second))
	if changed := m.ReconcileGroups(t0.Add(114 * time.Second)); changed {
		t.Fatalf("failed back too early after flap: active=%q", m.ResolveExit("us-pool"))
	}

	// At t+115s (60s continuous healthy since t+55s) -> automatic failback to exit1.
	if changed := m.ReconcileGroups(t0.Add(115 * time.Second)); !changed {
		t.Fatal("expected automatic failback at 60s continuous health")
	}
	if got := m.ResolveExit("us-pool"); got != "exit1" {
		t.Fatalf("after 60s continuous health = %q, want exit1", got)
	}

	// Both members drop -> fail-closed ("" / MarkForExit == -1).
	m.setExitHealth("exit1", false, t0.Add(120*time.Second))
	m.setExitHealth("exit2", false, t0.Add(120*time.Second))
	if changed := m.ReconcileGroups(t0.Add(120 * time.Second)); !changed {
		t.Fatal("expected all-down change")
	}
	if got := m.ResolveExit("us-pool"); got != "" {
		t.Fatalf("all down active = %q, want empty (fail-closed)", got)
	}
	if mark := m.MarkForExit("us-pool"); mark != -1 {
		t.Fatalf("all down MarkForExit = %d, want -1", mark)
	}
}

func TestTeardownLiveWatchingTunnelDoesNotDeadlock(t *testing.T) {
	stubIPRule(t)
	origList := ipRuleList
	ipRuleList = func() ([]ipRuleShowEntry, error) { return nil, nil }
	t.Cleanup(func() { ipRuleList = origList })

	m := newExitManager()
	defZ := ExitDef{Provider: "warp", WGPrivateKey: "x", ServerPubKey: "y", TunnelIP: "10.0.0.2", Endpoint: "127.0.0.1:2408", MTU: 1280}
	defA := ExitDef{Provider: "warp", WGPrivateKey: "x2", ServerPubKey: "y2", TunnelIP: "10.0.0.3", Endpoint: "127.0.0.1:2409", MTU: 1280}

	startWatching := func(name string, def ExitDef, idx int) *exitTunnel {
		tt := &exitTunnel{
			name: name,
			def:  def,
			idx:  idx,
			stop: make(chan struct{}),
			done: make(chan struct{}),
		}
		m.setExitHealth(name, true, time.Now())
		go func() {
			defer close(tt.done)
			_ = m.watch(tt)
			m.cleanupDevice(tt)
		}()
		return tt
	}

	// Case 1: Adding an alphabetically earlier exit ("a-exit" before "z-exit")
	// shifts "z-exit" from idx 0 to idx 1, triggering ensureLocked -> teardownLocked
	// under m.mu while the watch goroutine runs cleanupDevice -> setExitHealth.
	oldZ := startWatching("z-exit", defZ, 0)
	m.tuns["z-exit"] = oldZ

	doneDrift := make(chan struct{})
	go func() {
		defer close(doneDrift)
		m.SyncWithGroups(
			map[string]ExitDef{"a-exit": defA, "z-exit": defZ},
			nil, nil,
			map[string]string{"dev1": "a-exit"},
			map[string]string{"dev1": "100.99.1.2"},
			nil, nil, "100.99.1.0/24", "z-exit",
		)
	}()
	select {
	case <-doneDrift:
	case <-time.After(2 * time.Second):
		t.Fatal("SyncWithGroups deadlocked while re-indexing a live watching tunnel")
	}
	// Clean up background runTunnel goroutines spawned by ensureLocked (which fail fast on dummy keys).
	m.CloseAll()

	// Case 2: Switching default exit away from a live watching tunnel tears it down
	// via SyncWithGroups -> teardownLocked under m.mu.
	liveOld := startWatching("old-exit", defZ, 0)
	m.tuns["old-exit"] = liveOld

	doneRemove := make(chan struct{})
	go func() {
		defer close(doneRemove)
		m.SyncWithGroups(
			nil, nil, nil,
			nil, map[string]string{"dev1": "100.99.1.2"},
			nil, nil, "100.99.1.0/24", "",
		)
	}()
	select {
	case <-doneRemove:
	case <-time.After(2 * time.Second):
		t.Fatal("SyncWithGroups deadlocked while tearing down an unreferenced live watching tunnel")
	}
}

func TestProbeCancelsImmediatelyOnTunnelStop(t *testing.T) {
	stubIPRule(t)
	origDial := exitProbeDial
	dialStarted := make(chan struct{})
	exitProbeDial = func(ctx context.Context, _, _ string, _ int) (net.Conn, error) {
		close(dialStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t.Cleanup(func() { exitProbeDial = origDial })

	m := newExitManager()
	tt := &exitTunnel{
		name:        "my-exit",
		idx:         0,
		serverTunIP: "10.100.0.1",
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
	}

	probeDone := make(chan error, 1)
	go func() {
		probeDone <- m.probe(tt)
	}()
	<-dialStarted
	start := time.Now()
	close(tt.stop)
	select {
	case err := <-probeDone:
		if err == nil {
			t.Fatal("expected cancelled probe error")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("probe took %v to cancel after stop", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not cancel when tunnel stop closed")
	}
}
