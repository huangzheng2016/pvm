package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func setupParallelBootServer(t *testing.T, accel qemu.Accel) (*Server, *cluster.Cluster, *vm.Spec, *vm.Spec) {
	t.Helper()
	s := newPushTestServer(t)
	s.TC = &qemu.Toolchain{Build: &qemu.BuildIdentity{ID: "official", Source: "official", Version: "11.1.3"}}
	s.Accel = accel
	cl, err := s.Clusters.Ensure(1)
	if err != nil {
		t.Fatal(err)
	}
	vn, err := s.Clusters.AddVM(1, "dev1")
	if err != nil {
		t.Fatal(err)
	}
	gwSpec := &vm.Spec{Name: cl.Gateway, Role: "gateway", User: "pvmgw", CPUs: 1, MemMB: 1024, SSHPort: 10022, ClusterID: cl.ID}
	userSpec := &vm.Spec{Name: "dev1", Role: "user", User: "dev", CPUs: 4, MemMB: 2048, ClusterID: cl.ID, IP: vn.IP, MAC: vn.MAC}
	for _, sp := range []*vm.Spec{gwSpec, userSpec} {
		if err := os.MkdirAll(s.P.VMDir(sp.Name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := sp.Save(s.P); err != nil {
			t.Fatal(err)
		}
		s.cacheSpec(sp)
	}
	// Mark the gateway as running using our own live test process PID so
	// ensureClusterWithMode does not try to spawn a real QEMU binary.
	ident, err := qemu.IdentityOf(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(qemu.RunState{PID: os.Getpid(), Ident: ident, Accel: accel, Started: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.P.VMDir(gwSpec.Name), "run.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	return s, cl, gwSpec, userSpec
}

func TestParallelColdBootGatesCarrierUntilRouteReady(t *testing.T) {
	s, _, _, userSpec := setupParallelBootServer(t, qemu.AccelWHPX)
	var events []string
	s.ensureLinkFn = func(ctx context.Context, cl *cluster.Cluster, vmName string) error {
		events = append(events, "ensure_link:"+vmName)
		return nil
	}
	s.startInstFn = func(inst *qemu.Instance) error {
		events = append(events, "start_vm:"+inst.Cfg.Name)
		return nil
	}
	s.stopInstFn = func(inst *qemu.Instance) error {
		events = append(events, "stop_vm:"+inst.Cfg.Name)
		return nil
	}
	s.setNICLinkFn = func(spec *vm.Spec, inst *qemu.Instance, up bool) error {
		if up {
			events = append(events, "set_link:up")
		} else {
			events = append(events, "set_link:down")
		}
		return nil
	}
	s.finishClusterFn = func(ctx context.Context, cl *cluster.Cluster) error {
		events = append(events, "finish_cluster")
		return nil
	}

	if _, _, err := s.startVMWithProgress(context.Background(), userSpec, nil); err != nil {
		t.Fatalf("startVMWithProgress: %v", err)
	}
	want := []string{"ensure_link:dev1", "start_vm:dev1", "set_link:down", "finish_cluster", "set_link:up"}
	if !slices.Equal(events, want) {
		t.Fatalf("event order = %v, want %v", events, want)
	}
}

func TestParallelColdBootStopsVMOnGatewayFailure(t *testing.T) {
	s, _, _, userSpec := setupParallelBootServer(t, qemu.AccelWHPX)
	var events []string
	s.ensureLinkFn = func(ctx context.Context, cl *cluster.Cluster, vmName string) error { return nil }
	s.startInstFn = func(inst *qemu.Instance) error {
		events = append(events, "start_vm")
		return nil
	}
	s.stopInstFn = func(inst *qemu.Instance) error {
		events = append(events, "stop_vm")
		return nil
	}
	s.setNICLinkFn = func(spec *vm.Spec, inst *qemu.Instance, up bool) error {
		if up {
			events = append(events, "set_link:up")
		} else {
			events = append(events, "set_link:down")
		}
		return nil
	}
	s.finishClusterFn = func(ctx context.Context, cl *cluster.Cluster) error {
		events = append(events, "finish_cluster_fail")
		return errors.New("gateway agent failed")
	}

	if _, _, err := s.startVMWithProgress(context.Background(), userSpec, nil); err == nil {
		t.Fatal("expected startVMWithProgress to fail when gateway setup fails")
	}
	want := []string{"start_vm", "set_link:down", "finish_cluster_fail", "stop_vm"}
	if !slices.Equal(events, want) {
		t.Fatalf("rollback order = %v, want %v", events, want)
	}
}

func TestParallelColdBootStopsVMIfLinkGateFails(t *testing.T) {
	s, _, _, userSpec := setupParallelBootServer(t, qemu.AccelWHPX)
	var events []string
	s.ensureLinkFn = func(ctx context.Context, cl *cluster.Cluster, vmName string) error { return nil }
	s.startInstFn = func(inst *qemu.Instance) error {
		events = append(events, "start_vm")
		return nil
	}
	s.stopInstFn = func(inst *qemu.Instance) error {
		events = append(events, "stop_vm")
		return nil
	}
	s.setNICLinkFn = func(spec *vm.Spec, inst *qemu.Instance, up bool) error {
		events = append(events, "set_link:fail")
		return errors.New("qmp unreachable")
	}
	s.finishClusterFn = func(ctx context.Context, cl *cluster.Cluster) error {
		events = append(events, "finish_cluster")
		return nil
	}

	if _, _, err := s.startVMWithProgress(context.Background(), userSpec, nil); err == nil {
		t.Fatal("expected fail-closed error when nic0 link gating fails")
	}
	want := []string{"start_vm", "set_link:fail", "stop_vm"}
	if !slices.Equal(events, want) {
		t.Fatalf("fail-closed order = %v, want %v", events, want)
	}
}

func TestGatewayEcoPrewarmPromotesOnForegroundStart(t *testing.T) {
	s, cl, gwSpec, _ := setupParallelBootServer(t, qemu.AccelWHPX)
	// Simulate gateway booting in eco mode at login (agent not ready yet).
	s.powerEcoBoot(gwSpec.Name)
	s.updateClusterStatus(cl.ID, func(cs *ClusterStatus) { cs.GatewayRunning = true; cs.GatewayAgentReady = false })
	if !s.isPowerEcoBoot(gwSpec.Name) {
		t.Fatal("gateway must be marked ecoBoot during login prewarm")
	}
	if s.vmPowerReady(gwSpec) {
		t.Fatal("gateway must not report power-ready before GatewayAgentReady is true")
	}

	// A foreground user VM start calls ensureClusterWithMode(cl.ID, false),
	// which must promote the booting gateway out of eco into perf(start).
	if _, _, err := s.ensureClusterWithMode(cl.ID, false); err != nil {
		t.Fatalf("ensureClusterWithMode(false): %v", err)
	}
	if s.isPowerEcoBoot(gwSpec.Name) {
		t.Fatal("foreground start must clear gateway ecoBoot")
	}
	s.power.mu.Lock()
	startHold := s.power.vm(gwSpec.Name).startHold
	s.power.mu.Unlock()
	if !startHold {
		t.Fatal("foreground start must set startHold on booting gateway")
	}
}
