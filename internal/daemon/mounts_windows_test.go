//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/huangzheng2016/pvm/internal/vm"
)

// Without Developer Mode a Windows user cannot create symlinks, so the
// slots are junctions, which Go reports as irregular files. A VM whose
// slots are junctions must start again.
func TestPrepareMountSlotsAcceptsJunctions(t *testing.T) {
	s, spec, host := newMountTestServer(t)
	if err := s.prepareMountSlots(spec); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(s.P.MountDir(spec.Name), "empty")
	for slot := 1; slot <= 2; slot++ {
		path := s.P.MountSlot(spec.Name, slot)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", path, empty).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
	}
	if err := s.prepareMountSlots(spec); err != nil {
		t.Fatalf("a VM with junction slots does not start again: %v", err)
	}
	spec.Mounts = []vm.GuestMount{{Tag: "pvm0", Host: host, Guest: "/home/dev/proj"}}
	if err := s.prepareMountSlots(spec); err != nil {
		t.Fatalf("pointing a junction slot at a mount: %v", err)
	}
	if got, err := os.Readlink(s.P.MountSlot(spec.Name, 1)); err != nil || filepath.Clean(got) != filepath.Clean(host) {
		t.Fatalf("slot target = %q, %v; want %q", got, err, host)
	}
}
