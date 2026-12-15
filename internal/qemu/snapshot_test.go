package qemu

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/native"
)

func TestManifestSaveLoad(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadManifest(dir); !errors.Is(err, ErrNoSnapshot) {
		t.Fatalf("empty dir: want ErrNoSnapshot, got %v", err)
	}
	m := &SnapshotManifest{
		Name: "dev1", Arch: "arm64", CPUs: 2, MemMB: 2048,
		Accel: AccelHVF, PVMVersion: "test", CreatedAt: time.Now().Truncate(time.Second),
	}
	if err := m.save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != m.Name || got.Arch != m.Arch || got.CPUs != m.CPUs || got.MemMB != m.MemMB ||
		got.Accel != m.Accel || !got.CreatedAt.Equal(m.CreatedAt) || got.Consumed {
		t.Fatalf("roundtrip mismatch: %+v vs %+v", got, m)
	}
	got.Consumed = true
	if err := got.save(dir); err != nil {
		t.Fatal(err)
	}
	again, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Consumed {
		t.Fatal("consumed flag lost")
	}
}

func TestCheckMatch(t *testing.T) {
	m := &SnapshotManifest{Arch: native.Arch, CPUs: 2, MemMB: 2048, Accel: AccelHVF, DiskQueues: DiskQueues, QEMUBuild: testBuild}
	ok := &VMConfig{CPUs: 2, MemMB: 2048, Accel: AccelHVF}
	if err := m.checkMatch(ok, testTC); err != nil {
		t.Fatalf("identical config should match: %v", err)
	}
	cases := []VMConfig{
		{CPUs: 4, MemMB: 2048, Accel: AccelHVF},
		{CPUs: 2, MemMB: 4096, Accel: AccelHVF},
	}
	for i := range cases {
		if err := m.checkMatch(&cases[i], testTC); err == nil {
			t.Fatalf("case %d: expected mismatch error", i)
		}
	}
	m.Arch = "incompatible"
	if err := m.checkMatch(ok, testTC); err == nil {
		t.Fatal("incompatible snapshot architecture must be rejected")
	}
}

func TestCheckMatchDiskQueues(t *testing.T) {
	c := &VMConfig{CPUs: 2, MemMB: 2048, Accel: AccelHVF}
	for _, q := range []int{0, 1, 2, 8} {
		m := &SnapshotManifest{Name: "dev1", Arch: native.Arch, CPUs: 2, MemMB: 2048, Accel: AccelHVF, DiskQueues: q, QEMUBuild: testBuild}
		err := m.checkMatch(c, testTC)
		if err == nil || !strings.Contains(err.Error(), "pvm snapshot rm dev1") {
			t.Fatalf("disk_queues=%d must refuse restore into %d-queue VM: %v", q, DiskQueues, err)
		}
	}
	m := &SnapshotManifest{Name: "dev1", Arch: native.Arch, CPUs: 2, MemMB: 2048, Accel: AccelHVF, DiskQueues: DiskQueues, QEMUBuild: testBuild}
	if err := m.checkMatch(c, testTC); err != nil {
		t.Fatalf("matching %d queues refused: %v", DiskQueues, err)
	}
}

func TestCheckMatchAccelFallback(t *testing.T) {
	m := &SnapshotManifest{Arch: native.Arch, CPUs: 2, MemMB: 2048, Accel: AccelHVF, DiskQueues: DiskQueues, QEMUBuild: testBuild}
	c := &VMConfig{CPUs: 2, MemMB: 2048, Accel: AccelTCG}
	if err := m.checkMatch(c, testTC); err != nil {
		t.Fatalf("hvf snapshot must be restorable on tcg host: %v", err)
	}
	if c.Accel != m.Accel {
		t.Fatalf("restore accel = %s, want snapshot accel %s", c.Accel, m.Accel)
	}
	m.Accel = AccelTCG
	c.Accel = AccelHVF
	if err := m.checkMatch(c, testTC); err == nil {
		t.Fatal("tcg snapshot on hvf host must remain incompatible")
	}
}

func TestCheckMatchGPUOverride(t *testing.T) {
	m := &SnapshotManifest{Arch: native.Arch, CPUs: 2, MemMB: 2048, Accel: AccelHVF, GPU: true, DiskQueues: DiskQueues, QEMUBuild: testBuild}
	c := &VMConfig{CPUs: 2, MemMB: 2048, Accel: AccelHVF, GPU: true}
	if err := m.checkMatch(c, testTC); err != nil {
		t.Fatal(err)
	}
	m.GPU = false
	if err := m.checkMatch(c, testTC); err == nil {
		t.Fatal("gpu layout mismatch must refuse the heterogeneous restore")
	}
	m.GPU, m.Balloon = true, true
	if err := m.checkMatch(c, testTC); err == nil {
		t.Fatal("balloon layout mismatch must refuse the heterogeneous restore")
	}
	m.Balloon = false
	other := &Toolchain{Build: &BuildIdentity{ID: "11.1.3-pvm2", SystemSHA256: "bb"}}
	if err := m.checkMatch(c, other); err == nil || !strings.Contains(err.Error(), "restores only into the build") {
		t.Fatalf("another build must refuse the restore: %v", err)
	}
	m.QEMUBuild = nil
	if err := m.checkMatch(c, testTC); err == nil || !strings.Contains(err.Error(), "before pvm v2.0.0") {
		t.Fatalf("a pre-2.0 snapshot must be refused: %v", err)
	}
}

var (
	testBuild = &BuildIdentity{ID: "11.1.3-pvm1", Source: SourceProject, Version: "11.1.3", SystemSHA256: "aa"}
	testTC    = &Toolchain{Build: testBuild}
)

func TestCPUArgs(t *testing.T) {
	argv := []string{"qemu", "-machine", "q35", "-accel", "whpx,kernel-irqchip=off", "-machine", "vmport=off", "-cpu", "host,-xsave", "-no-reboot", "-m", "512"}
	want := []string{"-machine", "q35", "-accel", "whpx,kernel-irqchip=off", "-machine", "vmport=off", "-cpu", "host,-xsave", "-no-reboot"}
	if got := CPUArgs(argv); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("CPUArgs = %v, want %v", got, want)
	}
}

func TestActiveDisk(t *testing.T) {
	dir := t.TempDir()
	def := filepath.Join(dir, "disk.qcow2")
	if got := ActiveDisk(dir, def); got != def {
		t.Fatalf("no overlay: want default, got %s", got)
	}
	if err := os.WriteFile(SnapPaths(dir).Restore, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ActiveDisk(dir, def); got != SnapPaths(dir).Restore {
		t.Fatalf("overlay present: want restore overlay, got %s", got)
	}
}

func TestZstdPipeRoundtrip(t *testing.T) {
	data := make([]byte, 2<<20)
	rand.Read(data[:1<<20]) // half random, half zeros — like RAM
	var buf bytes.Buffer
	if err := snapCompress(&buf, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if buf.Len() >= len(data) {
		t.Fatalf("expected compression to shrink half-zero input (%d >= %d)", buf.Len(), len(data))
	}
	var out bytes.Buffer
	if err := snapDecompress(&out, bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), data) {
		t.Fatal("roundtrip data mismatch")
	}
}

func TestRemoveSnapshot(t *testing.T) {
	dir := t.TempDir()
	sp := SnapPaths(dir)
	for _, f := range []string{sp.RAM, sp.Snap, sp.Manifest} {
		os.WriteFile(f, []byte("x"), 0o600)
	}
	if err := RemoveSnapshot(dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{sp.RAM, sp.Snap, sp.Manifest} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should be gone", f)
		}
	}
	if err := RemoveSnapshot(dir); err != nil {
		t.Fatalf("removing twice should be a no-op: %v", err)
	}
}

func TestDetectProbesHVF(t *testing.T) {
	// No build is trusted for HVF by where it lives: a binary that cannot
	// start falls back to tcg.
	tc := &Toolchain{System: "/nonexistent/qemu-system-aarch64"}
	if got := Detect(tc, "darwin"); got != AccelTCG {
		t.Fatalf("dead binary: want tcg fallback, got %s", got)
	}
}

func TestRemoveSnapshotPreservesActiveDisk(t *testing.T) {
	dir := t.TempDir()
	sp := SnapPaths(dir)
	for _, path := range []string{sp.RAM, sp.Snap, sp.Restore, sp.Manifest} {
		if err := os.WriteFile(path, []byte("VM data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveSnapshot(dir); err == nil {
		t.Fatal("must refuse removal of active restore disk")
	}
	for _, path := range []string{sp.RAM, sp.Snap, sp.Restore, sp.Manifest} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "VM data" {
			t.Fatalf("snapshot artifact lost: %v", err)
		}
	}
}

func TestSnapshotReattachesSharesAfterPartialDetach(t *testing.T) {
	dir, err := os.MkdirTemp(shortTemp(), "psnap")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "q.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	commands := make(chan map[string]any, 20)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"QMP":{}}`)
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var cmd map[string]any
			if json.Unmarshal(line, &cmd) != nil {
				return
			}
			commands <- cmd
			switch cmd["execute"] {
			case "query-status":
				fmt.Fprintln(conn, `{"return":{"status":"running"}}`)
			case "device_del":
				id := cmd["arguments"].(map[string]any)["id"].(string)
				if id == "fs0" {
					fmt.Fprintln(conn, `{"return":{}}`)
					fmt.Fprintln(conn, `{"event":"DEVICE_DELETED","data":{"device":"fs0"}}`)
				} else {
					fmt.Fprintln(conn, `{"error":{"class":"DeviceNotFound","desc":"missing share"}}`)
				}
			default:
				fmt.Fprintln(conn, `{"return":{}}`)
			}
		}
	}()
	id, err := IdentityOf(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(RunState{PID: id.PID, Ident: id, QEMUBuild: testBuild})
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "run.json")
	if err := os.WriteFile(statePath, state, 0o600); err != nil {
		t.Fatal(err)
	}
	in := &Instance{StatePath: statePath, Toolchain: testTC, Cfg: VMConfig{QMPSock: sock, ExtraMounts: []Mount{{Tag: "pvm0"}}}}
	if err := in.CreateSnapshot(dir, "test"); err == nil {
		t.Fatal("expected partial detach failure")
	}
	<-done
	close(commands)
	reattached := []string{}
	resumed := false
	for cmd := range commands {
		if cmd["execute"] == "cont" {
			resumed = true
		}
		if cmd["execute"] == "device_add" {
			reattached = append(reattached, cmd["arguments"].(map[string]any)["id"].(string))
		}
	}
	if !resumed {
		t.Fatal("failed snapshot did not resume guest")
	}
	if len(reattached) != 1 || reattached[0] != "fs0" {
		t.Fatalf("reattached devices = %v, want only fs0", reattached)
	}
}

func TestPrepareRestorePreservesExistingBackup(t *testing.T) {
	dir := t.TempDir()
	sp := SnapPaths(dir)
	tc := &Toolchain{Version: [3]int{11, 1, 2}, Build: testBuild}
	cfg := VMConfig{CPUs: 2, MemMB: 2048, Accel: AccelTCG}
	m := &SnapshotManifest{Arch: native.Arch, CPUs: 2, MemMB: 2048, Accel: AccelTCG, DiskQueues: DiskQueues, QEMUBuild: testBuild}
	if err := m.save(dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{sp.RAM, sp.Snap, sp.Restore} {
		if err := os.WriteFile(path, []byte("current"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bak := sp.Restore + ".bak"
	if err := os.WriteFile(bak, []byte("saved writes"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := &Instance{Cfg: cfg, Toolchain: tc}
	if _, err := in.PrepareRestore(dir); err == nil {
		t.Fatal("must refuse overwriting existing backup")
	}
	if data, err := os.ReadFile(bak); err != nil || string(data) != "saved writes" {
		t.Fatalf("backup lost: %q, %v", data, err)
	}
	if data, err := os.ReadFile(sp.Restore); err != nil || string(data) != "current" {
		t.Fatalf("current restore lost: %q, %v", data, err)
	}
}

func TestSnapshotRefusesExistingArtifacts(t *testing.T) {
	for _, artifact := range []string{"state.snapshot.zst", "disk.snap.qcow2", "disk.restore.qcow2", "snapshot.json"} {
		t.Run(artifact, func(t *testing.T) {
			dir := t.TempDir()
			id, err := IdentityOf(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(RunState{PID: id.PID, Ident: id})
			if err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(dir, "run.json")
			if err := os.WriteFile(state, data, 0o600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, artifact)
			if err := os.WriteFile(path, []byte("saved state"), 0o600); err != nil {
				t.Fatal(err)
			}
			in := &Instance{StatePath: state}
			if err := in.CreateSnapshot(dir, "test"); err == nil || !strings.Contains(err.Error(), "snapshot") {
				t.Fatalf("existing snapshot accepted: %v", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "saved state" {
				t.Fatalf("saved state changed: %q, %v", got, err)
			}
		})
	}
}

func TestCaptureSnapshotDiskPreservesBacking(t *testing.T) {
	img, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img not installed")
	}
	dir := t.TempDir()
	base := filepath.Join(dir, "golden.qcow2")
	overlay := filepath.Join(dir, "disk.qcow2")
	snap := filepath.Join(dir, "disk.snap.qcow2")
	if out, err := exec.Command(img, "create", "-f", "qcow2", base, "32M").CombinedOutput(); err != nil {
		t.Fatalf("create base: %v: %s", err, out)
	}
	if out, err := exec.Command(img, "create", "-f", "qcow2", "-b", BackingPath(base), "-F", "qcow2", overlay).CombinedOutput(); err != nil {
		t.Fatalf("create overlay: %v: %s", err, out)
	}
	tc := &Toolchain{Img: img}
	if err := captureSnapshotDisk(tc, overlay, snap); err != nil {
		t.Fatal(err)
	}
	info, err := readDiskImageInfo(tc, snap)
	if err != nil {
		t.Fatal(err)
	}
	if got := canonicalBacking(snap, info); got != filepath.Clean(base) {
		t.Fatalf("snapshot backing = %q, want %q", got, filepath.Clean(base))
	}
}

// A snapshot taken before the pvm.stream port existed restores without
// it: migration needs the same device set.
func TestManifestStreamPortMatch(t *testing.T) {
	base := func() *VMConfig { return &VMConfig{CPUs: 1, MemMB: 128, StreamSock: "tcp:127.0.0.1:45004"} }
	m := &SnapshotManifest{Arch: native.Arch, CPUs: 1, MemMB: 128, DiskQueues: DiskQueues, QEMUBuild: testBuild}
	c := base()
	if err := m.checkMatch(c, testTC); err != nil {
		t.Fatal(err)
	}
	if c.StreamSock != "" {
		t.Error("restore of a snapshot without the port keeps it")
	}
	m.Stream = true
	c = base()
	if err := m.checkMatch(c, testTC); err != nil || c.StreamSock == "" {
		t.Errorf("snapshot with the port: %v, stream %q", err, c.StreamSock)
	}
	c = base()
	c.StreamSock = ""
	if err := m.checkMatch(c, testTC); err == nil {
		t.Error("snapshot with the port restored into a config without it")
	}
}

func TestCheckMatchRefusesVirgl(t *testing.T) {
	m := &SnapshotManifest{Arch: native.Arch, CPUs: 2, MemMB: 2048, Accel: AccelHVF, GPU: true, DiskQueues: DiskQueues, QEMUBuild: testBuild}
	c := &VMConfig{CPUs: 2, MemMB: 2048, Accel: AccelHVF, GPU: true, Virgl: true}
	if err := m.checkMatch(c, testTC); err == nil || !strings.Contains(err.Error(), "virgl") {
		t.Fatalf("a snapshot must not restore into a VM with a virgl GPU: %v", err)
	}
}
