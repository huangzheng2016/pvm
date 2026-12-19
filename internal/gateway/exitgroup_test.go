package gateway

import (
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
