package vm

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	diskfs "github.com/diskfs/go-diskfs"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
)

func TestSeedImage(t *testing.T) {
	dir := t.TempDir()
	seed := filepath.Join(dir, "seed.img")
	ud := []byte("#cloud-config\nhostname: t1\n")
	md := []byte("instance-id: pvm-t1\nlocal-hostname: t1\n")
	if err := WriteSeed(seed, ud, md); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(seed)
	if err != nil || fi.Size() == 0 {
		t.Fatalf("seed image missing or empty: %v", err)
	}

	d, err := diskfs.Open(seed)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fs, err := d.GetFilesystem(0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fs.ReadFile("/user-data")
	if err != nil {
		t.Fatalf("read user-data back: %v", err)
	}
	if string(got) != string(ud) {
		t.Errorf("user-data round trip mismatch: %q", got)
	}
	if _, err := fs.ReadFile("/meta-data"); err != nil {
		t.Errorf("read meta-data back: %v", err)
	}
}

func TestUserDataContainsKeyAndShare(t *testing.T) {
	spec := &Spec{Name: "dev1", User: "alice"}
	ud, err := userData(spec, "ssh-ed25519 AAAA test", []GuestMount{{Tag: "pvm0", Host: "/h", Guest: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	s := string(ud)
	for _, want := range []string{
		"ssh-ed25519 AAAA test", "alice", "pvmshare /share 9p",
		"pvm0 /work 9p", "lock_passwd: true", "ssh_pwauth: false",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("user-data missing %q", want)
		}
	}
}

func TestAllocSSHPortSkipsUsed(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	occupied := l.Addr().(*net.TCPAddr).Port

	base := occupied - 1
	if base < 1024 {
		base = 1024
	}
	got, err := AllocSSHPort(map[int]bool{base: true}, base)
	if err != nil {
		t.Fatal(err)
	}
	if got == base {
		t.Errorf("returned used port %d", got)
	}
	if got == occupied {
		t.Errorf("returned host-bound port %d", got)
	}
}

func TestListAllRejectsCorruptSpec(t *testing.T) {
	p := paths.New(t.TempDir())
	if err := os.MkdirAll(p.VMDir("dev1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.VMDir("dev1"), "vm.json"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.VMDir("dev2"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (&Spec{Name: "dev2"}).Save(p); err != nil {
		t.Fatal(err)
	}
	specs, err := ListAll(p)
	if err == nil {
		t.Fatal("corrupt spec silently omitted")
	}
	if len(specs) != 1 || specs[0].Name != "dev2" {
		t.Fatalf("valid specs lost: %+v", specs)
	}
	if _, err := UsedSSHPorts(p); err == nil {
		t.Fatal("corrupt spec omitted during port allocation")
	}
}

func TestListAllSkipsDotStagingDir(t *testing.T) {
	p := paths.New(t.TempDir())
	if err := os.MkdirAll(filepath.Join(p.VMs, ".creating-bake-ubuntu-2404"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.VMs, ".creating-dev1.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.VMDir("dev1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (&Spec{Name: "dev1"}).Save(p); err != nil {
		t.Fatal(err)
	}
	specs, err := ListAll(p)
	if err != nil {
		t.Fatalf("ListAll should skip dot-prefixed staging dirs, got error: %v", err)
	}
	if len(specs) != 1 || specs[0].Name != "dev1" {
		t.Fatalf("ListAll = %+v, want [dev1]", specs)
	}
	// A non-dot VM directory missing vm.json must still fail loudly.
	if err := os.MkdirAll(p.VMDir("dev-broken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ListAll(p); err == nil {
		t.Fatal("expected ListAll to reject non-dot directory missing vm.json")
	}
}

// A VM whose disk has not booted with its kernel args yet must start on
// the CPU model that is safe without them.
func TestQEMUConfigKernelArgsPending(t *testing.T) {
	p := paths.New(t.TempDir())
	spec := &Spec{Name: "dev1", KernelArgs: "noxsave", KernelArgsPending: true}
	cpu := func() string {
		cfg := spec.QEMUConfig(p, qemu.AccelWHPX, "")
		args := qemu.CPUProfile{Accel: cfg.Accel}.Args(cfg.GuestKernelArgs, cfg.KernelArgsPending)
		for i, a := range args {
			if a == "-cpu" {
				return args[i+1]
			}
		}
		return ""
	}
	if got := cpu(); !strings.HasPrefix(got, "qemu64") {
		t.Errorf("pending: -cpu %q, want qemu64", got)
	}
	spec.KernelArgsPending = false
	if got := cpu(); got != "host,-xsave" {
		t.Errorf("applied: -cpu %q, want host,-xsave", got)
	}
}
