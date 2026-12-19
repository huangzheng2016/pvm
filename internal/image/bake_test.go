package image

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
)

// The base image boots without noxsave, so under WHPX the first boot must
// use qemu64; the cold boot after cloud-init uses the full config.
func TestFirstBootConfigWithoutGuestKernelArgs(t *testing.T) {
	prof := qemu.CPUProfile{Accel: qemu.AccelWHPX}
	cfg := qemu.VMConfig{Accel: qemu.AccelWHPX, GuestKernelArgs: prof.KernelArgs()}
	first := firstBootConfig(cfg)
	if !first.KernelArgsPending {
		t.Fatal("first boot is not marked pending")
	}
	if args := prof.Args(first.GuestKernelArgs, first.KernelArgsPending); !slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "qemu64") }) {
		t.Errorf("first WHPX boot cpu args = %v, want qemu64", args)
	}
	if args := prof.Args(cfg.GuestKernelArgs, cfg.KernelArgsPending); !slices.Contains(args, "host,-xsave") {
		t.Errorf("cold boot cpu args = %v, want host,-xsave", args)
	}
	if cfg.KernelArgsPending {
		t.Error("firstBootConfig modified its input")
	}
}

func TestGuestPanic(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "console.log")
	if got := guestPanic(log); got != "" {
		t.Errorf("missing log: %q", got)
	}
	os.WriteFile(log, []byte("[ 1.0] booting\r\n[ 2.0] cloud-init: ok\r\n"), 0o600)
	if got := guestPanic(log); got != "" {
		t.Errorf("clean log: %q", got)
	}
	os.WriteFile(log, []byte("[ 70.5] key\r\nP+q6E616D65\\[ 1545.18] Kernel panic - not syncing: Attempted to kill init! exitcode=0x0000008b\r\n[ 1545.19] CPU: 2\r\n"), 0o600)
	want := "Kernel panic - not syncing: Attempted to kill init! exitcode=0x0000008b"
	if got := guestPanic(log); got != want {
		t.Errorf("guestPanic = %q, want %q", got, want)
	}
	if note := guestPanicNote(log); !strings.Contains(note, want) || !strings.Contains(note, "--keep-vm") {
		t.Errorf("guestPanicNote = %q", note)
	}
}

func TestSSHRunnerKeepalive(t *testing.T) {
	args := strings.Join((&sshRunner{key: "k", port: 10022, user: "baker"}).args("true"), " ")
	if !strings.Contains(args, "ServerAliveInterval=") || !strings.Contains(args, "ServerAliveCountMax=") {
		t.Errorf("bake ssh has no keepalive: %s", args)
	}
}

// The cold boot reuses the build VM's ssh forward port, so it must wait
// until the old listener is gone and give up on one that stays.
func TestWaitTCPPortFree(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := waitTCPPortFree(port, 300*time.Millisecond); err == nil {
		t.Fatal("a held port was reported free")
	}
	time.AfterFunc(300*time.Millisecond, func() { l.Close() })
	if err := waitTCPPortFree(port, 5*time.Second); err != nil {
		t.Fatalf("released port: %v", err)
	}
}

func TestBakeStepSpecs(t *testing.T) {
	ubuntu := BakeStepSpecs("ubuntu")
	if len(ubuntu) != 9 || ubuntu[3].ID != "firefox_snap" {
		t.Fatalf("ubuntu bake steps = %+v", ubuntu)
	}
	debian := BakeStepSpecs("debian")
	if len(debian) != 8 {
		t.Fatalf("debian bake steps = %+v", debian)
	}
	for _, sp := range debian {
		if sp.ID == "firefox_snap" {
			t.Fatal("debian bake must not include firefox_snap")
		}
	}
}

func TestBakeProgressParserAndQemuImgPercent(t *testing.T) {
	tr := progress.NewTracker("bake", "ubuntu:26.04", BakeStepSpecs("ubuntu"), nil, nil)
	tr.Start("boot", "starting")
	p := newBakeProgressParser(tr, func(id string) string { return id }, io.Discard)
	input := strings.Join([]string{
		"[pvm:step] prefetch",
		"[pvm:prefetch-plan] 2 2097152 0 0",
		"[pvm:prefetch-done] 1048576",
		"[pvm:prefetch-done] 1048576",
		"[pvm:step] firefox_snap",
		"[pvm:snap] 1024 4096 Download snap \"firefox\"",
		"[pvm:snap] 4096 4096 Download snap \"firefox\"",
		"[pvm:step] apt",
		"[pvm:apt-total] 3",
		"Setting up pkg-a (1.0) ...",
		"Setting up pkg-b (1.0) ...",
		"[pvm:step] config",
		"[provision] starting docker service...",
		"[pvm:sealed]",
	}, "\n") + "\n"
	if _, err := io.WriteString(p, input); err != nil {
		t.Fatal(err)
	}
	p.Close()
	if !p.sealed {
		t.Fatal("expected sealed marker to be observed")
	}
	snap := tr.Snapshot()
	byID := map[string]progress.Step{}
	for _, s := range snap.Steps {
		byID[s.ID] = s
	}
	if byID["prefetch"].State != progress.StateDone || byID["prefetch"].Done != 2097152 || byID["prefetch"].Total != 2097152 || byID["prefetch"].Detail != "2 / 2 packages" {
		t.Errorf("prefetch = %+v", byID["prefetch"])
	}
	if byID["firefox_snap"].State != progress.StateDone || byID["firefox_snap"].Total != 4096 {
		t.Errorf("firefox_snap = %+v", byID["firefox_snap"])
	}
	if byID["apt"].State != progress.StateDone || byID["apt"].Done != 2 || byID["apt"].Total != 3 || byID["apt"].Unit != progress.UnitPackages {
		t.Errorf("apt = %+v", byID["apt"])
	}
	if byID["config"].State != progress.StateRunning || byID["config"].Detail != "starting docker service" {
		t.Errorf("config = %+v", byID["config"])
	}

	tr.Start("flatten", "")
	qw := newQemuImgProgressWriter(tr, "flatten")
	_, _ = io.WriteString(qw, "    (42.50/100%)\r    (100.00/100%)\r")
	snap = tr.Snapshot()
	for _, s := range snap.Steps {
		if s.ID == "flatten" {
			if s.Unit != progress.UnitPercent || s.Done != 100 || s.Total != 100 {
				t.Errorf("flatten = %+v", s)
			}
		}
	}
}
