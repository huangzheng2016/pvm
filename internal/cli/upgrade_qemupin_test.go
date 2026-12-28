package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestRollbackRefusesQEMUPins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v2.0.0", "v2.0.1"} {
		if err := checkRollbackQEMUPins(v); err != nil {
			t.Fatalf("a %s rollback point knows pins: %v", v, err)
		}
	}
	if err := checkRollbackQEMUPins("v1.3.2"); err != nil {
		t.Fatalf("a host without VMs must allow the rollback: %v", err)
	}
	save := func(s *vm.Spec) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(p.VMs, s.Name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := s.Save(p); err != nil {
			t.Fatal(err)
		}
	}
	save(&vm.Spec{Name: "dev1", Image: "ubuntu:26.04", User: "dev", KernelArgs: qemu.KernelArgsSafe})
	if err := checkRollbackQEMUPins("v1.3.2"); err != nil {
		t.Fatalf("no pin must allow the rollback: %v", err)
	}
	save(&vm.Spec{Name: "dev2", Image: "ubuntu:26.04", User: "dev", KernelArgs: qemu.KernelArgsAVX})
	if err := checkRollbackQEMUPins("v1.3.2"); err == nil || !strings.Contains(err.Error(), "still booting with them: dev2.") {
		t.Fatalf("PerfVM kernel args must refuse the rollback: %v", err)
	}
	save(&vm.Spec{Name: "dev2", Image: "ubuntu:26.04", User: "dev", KernelArgs: qemu.KernelArgsAVX, QEMUBuild: "official"})
	for _, v := range []string{"v1.3.2", "v1.6.0"} {
		if err := checkRollbackQEMUPins(v); err == nil || !strings.Contains(err.Error(), "pinned to a build: dev2.") {
			t.Fatalf("a pin must refuse the rollback to %s: %v", v, err)
		}
	}
	for _, v := range []string{"v2.0.0", "v2.0.1"} {
		if err := checkRollbackQEMUPins(v); err != nil {
			t.Fatalf("%s knows pins: %v", v, err)
		}
	}
	save(&vm.Spec{Name: "dev2", Image: "ubuntu:26.04", User: "dev", KernelArgs: qemu.KernelArgsSafe})
	if err := os.WriteFile(p.ConfigFile(), []byte("perfvm: off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v1.3.2", "v1.6.0"} {
		if err := checkRollbackQEMUPins(v); err == nil || !strings.Contains(err.Error(), "perfvm") {
			t.Fatalf("perfvm in config.yaml must refuse a rollback to %s: %v", v, err)
		}
	}
	if err := checkRollbackQEMUPins("v2.0.0"); err != nil {
		t.Fatalf("v2.0.0 knows perfvm: %v", err)
	}
	if err := os.WriteFile(p.ConfigFile(), []byte("power: off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v1.3.2", "v1.6.0"} {
		if err := checkRollbackQEMUPins(v); err == nil || !strings.Contains(err.Error(), "power in config.yaml") {
			t.Fatalf("power in config.yaml must refuse a rollback to %s: %v", v, err)
		}
	}
	if err := checkRollbackQEMUPins("v2.0.0"); err != nil {
		t.Fatalf("v2.0.0 knows power: %v", err)
	}
	if err := os.WriteFile(p.ConfigFile(), []byte("host_gpu: dgpu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v1.3.2", "v2.0.0", "v2.0.1-rc1"} {
		if err := checkRollbackQEMUPins(v); err == nil || !strings.Contains(err.Error(), "host_gpu in config.yaml") {
			t.Fatalf("host_gpu in config.yaml must refuse a rollback to %s: %v", v, err)
		}
	}
	for _, v := range []string{"v2.0.1-rc2", "v2.0.1", "v2.1.0"} {
		if err := checkRollbackQEMUPins(v); err != nil {
			t.Fatalf("%s knows host_gpu: %v", v, err)
		}
	}
}
