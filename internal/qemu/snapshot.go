package qemu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/native"
)

// RAM snapshot layout inside the VM directory:
//
//	state.snapshot.zst  RAM + device state, zstd compressed
//	disk.snap.qcow2     flattened standalone base captured at snapshot time
//	disk.restore.qcow2  per-restore overlay backed by disk.snap.qcow2
//	snapshot.json       manifest
//
// Snapshot creation must resume a paused guest on failure and replace the
// old snap base only after the new conversion completes.
type SnapshotManifest struct {
	Name    string `json:"name"`
	Arch    string `json:"arch"`
	CPUs    int    `json:"cpus"`
	MemMB   int    `json:"mem_mb"`
	Accel   Accel  `json:"accel"`
	GPU     bool   `json:"gpu"`
	Balloon bool   `json:"balloon"`
	Stream  bool   `json:"stream,omitempty"` // the VM had the pvm.stream port
	// DiskQueues is the boot disk's virtio-blk num-queues; manifests written
	// before multi-queue boot disks omit it and had a single queue.
	DiskQueues int `json:"disk_queues,omitempty"`
	// QEMUBuild is the build that wrote the RAM stream, and QEMUArgs the
	// CPU-relevant arguments the VM ran with: a stream restores only into
	// the same binary and CPU model. Snapshots written before pvm v1.4 have
	// neither and are refused.
	QEMUBuild  *BuildIdentity `json:"qemu_build,omitempty"`
	QEMUArgs   []string       `json:"qemu_args,omitempty"`
	PVMVersion string         `json:"pvm_version"`
	CreatedAt  time.Time      `json:"created_at"`
	Consumed   bool           `json:"consumed"`
}

var ErrNoSnapshot = errors.New("no snapshot")

// ErrVirglSnapshot: QEMU cannot migrate a virgl GPU ("virgl is not yet
// migratable"), so a VM with one has no RAM snapshot.
var ErrVirglSnapshot = errors.New("a VM with a virgl GPU has no RAM snapshot (QEMU cannot save its GPU state); turn virgl off first: pvm qemu use --vm <vm> --no-virgl")

type SnapshotPaths struct {
	Dir      string
	RAM      string
	Snap     string
	Restore  string
	Manifest string
}

func SnapPaths(vmDir string) SnapshotPaths {
	return SnapshotPaths{
		Dir:      vmDir,
		RAM:      filepath.Join(vmDir, "state.snapshot.zst"),
		Snap:     filepath.Join(vmDir, "disk.snap.qcow2"),
		Restore:  filepath.Join(vmDir, "disk.restore.qcow2"),
		Manifest: filepath.Join(vmDir, "snapshot.json"),
	}
}

func LoadManifest(vmDir string) (*SnapshotManifest, error) {
	data, err := os.ReadFile(SnapPaths(vmDir).Manifest)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoSnapshot
	}
	if err != nil {
		return nil, err
	}
	var m SnapshotManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("snapshot manifest: %w", err)
	}
	return &m, nil
}

func (m *SnapshotManifest) diskQueues() int {
	if m.DiskQueues <= 0 {
		return 1
	}
	return m.DiskQueues
}

func (m *SnapshotManifest) save(vmDir string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(SnapPaths(vmDir).Manifest, data, 0o600)
}

// checkMatch refuses a heterogeneous restore: a migration stream restores
// only into the QEMU build and CPU arguments that wrote it.
func (m *SnapshotManifest) checkMatch(c *VMConfig, tc *Toolchain) error {
	if m.Arch != native.Arch || m.CPUs != c.CPUs || m.MemMB != c.MemMB {
		return fmt.Errorf("snapshot mismatch: snap %s/%dc/%dMB vs vm %s/%dc/%dMB; delete the snapshot or recreate the vm identically",
			m.Arch, m.CPUs, m.MemMB, native.Arch, c.CPUs, c.MemMB)
	}
	if m.Accel != c.Accel {
		fallback, ok := m.Accel.Fallback()
		if !ok || fallback != c.Accel {
			return fmt.Errorf("snapshot accel %s is incompatible with current %s; refusing heterogeneous restore", m.Accel, c.Accel)
		}
		// Restore with the accelerator recorded in the snapshot; Start may
		// still perform its normal early-failure fallback to that same
		// value, so an hvf snapshot on a tcg host is a valid restore.
		c.Accel = m.Accel
	}
	if m.GPU != c.GPU {
		return fmt.Errorf("snapshot gpu layout (%v) differs from the vm (%v); heterogeneous restore refused, delete the snapshot", m.GPU, c.GPU)
	}
	if m.Balloon != c.Balloon {
		return fmt.Errorf("snapshot balloon layout (%v) differs from the vm (%v); heterogeneous restore refused, delete the snapshot", m.Balloon, c.Balloon)
	}
	if m.diskQueues() != DiskQueues {
		return fmt.Errorf("snapshot disk queue count (%d) differs from the vm (%d); heterogeneous restore refused, drop it: pvm snapshot rm %s", m.diskQueues(), DiskQueues, m.Name)
	}
	// no snapshot has a virgl GPU (ErrVirglSnapshot)
	if c.Virgl {
		return fmt.Errorf("%s has a virgl GPU now, and its RAM snapshot was taken without one; turn virgl off to restore it (pvm qemu use --vm %s --no-virgl), or drop it: pvm snapshot rm %s", m.Name, m.Name, m.Name)
	}
	// a VM snapshotted without the port restores without it; it gets the
	// port at its next cold boot
	if !m.Stream {
		c.StreamSock = ""
	} else if c.StreamSock == "" {
		return fmt.Errorf("snapshot has the pvm.stream port but the vm config does not; heterogeneous restore refused, delete the snapshot")
	}
	if m.QEMUBuild == nil {
		return fmt.Errorf("the snapshot of %s was written before pvm v2.0.0 and cannot be bound to a QEMU build; only pvm v1.3.x restores it: drop it with pvm snapshot rm %s", m.Name, m.Name)
	}
	if tc != nil && tc.Build != nil && !m.QEMUBuild.Same(tc.Build) {
		return fmt.Errorf("%s has a RAM snapshot taken with %s; the VM's QEMU is %s, and a snapshot restores only into the build that wrote it: pvm qemu use %s --vm %s, or drop it: pvm snapshot rm %s", m.Name, m.QEMUBuild, tc.Build, m.QEMUBuild.ID, m.Name, m.Name)
	}
	if m.QEMUArgs != nil && tc != nil {
		cfg := *c
		args, err := BuildArgs(tc, &cfg)
		if err != nil {
			return err
		}
		if now := CPUArgs(args); !slices.Equal(now, m.QEMUArgs) {
			return fmt.Errorf("%s has a RAM snapshot taken with %s; it restores only into those CPU arguments, not %s: drop it with pvm snapshot rm %s", m.Name, strings.Join(m.QEMUArgs, " "), strings.Join(now, " "), m.Name)
		}
	}
	return nil
}

// CPUArgs is the part of an argv that a migration stream depends on: the
// accelerator, machine and CPU model, and -no-reboot.
func CPUArgs(argv []string) []string {
	var out []string
	for i, a := range argv {
		switch a {
		case "-accel", "-machine", "-cpu":
			if i+1 < len(argv) {
				out = append(out, a, argv[i+1])
			}
		case "-no-reboot":
			out = append(out, a)
		}
	}
	return out
}

// selfExe resolves the running pvm binary for migration helpers.
func selfExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// CreateSnapshot captures RAM + disk state of a running VM and leaves it
// stopped. Failures before QEMU exits resume the guest; later failures
// retain its current disk for a cold restart.
func (in *Instance) CreateSnapshot(vmDir, pvmVersion string) (retErr error) {
	in.mu.Lock()
	defer in.mu.Unlock()

	st, err := in.Running()
	if err != nil {
		return fmt.Errorf("cannot snapshot vm safely: %w", err)
	}
	if st == nil {
		return fmt.Errorf("vm %s is not running", in.Cfg.Name)
	}
	if slices.Contains(st.Args, VirglDevice) {
		return ErrVirglSnapshot
	}
	if err := CheckSnapshotCreate(vmDir); err != nil {
		return err
	}
	if err := in.needToolchain(); err != nil {
		return err
	}
	if st.Accel == AccelWHPX {
		return fmt.Errorf("native Windows has no RAM snapshots: QEMU blocks migration of WHPX VMs (missing dirty memory tracking support); use the WSL2 backend for snapshots")
	}
	if st.QEMUBuild == nil {
		return fmt.Errorf("%s was started by a pvm older than v2.0.0; restart it first (pvm stop %s && pvm start %s), then snapshot", in.Cfg.Name, in.Cfg.Name, in.Cfg.Name)
	}
	if in.Toolchain != nil && in.Toolchain.Build != nil && !st.QEMUBuild.Same(in.Toolchain.Build) {
		return fmt.Errorf("%s runs on %s, not on the QEMU build it would snapshot with (%s), because its QEMU changed since it started; restart %s first, then snapshot", in.Cfg.Name, st.QEMUBuild, in.Toolchain.Build, in.Cfg.Name)
	}
	sp := SnapPaths(vmDir)

	q, err := DialQMP(in.Cfg.QMPSock)
	if err != nil {
		return fmt.Errorf("qmp: %w", err)
	}
	defer q.Close()
	if status, err := q.Status(); err != nil || status != "running" {
		return fmt.Errorf("guest not running (status %q, err %v)", status, err)
	}

	// From here the guest may be paused: resume on any failure.
	completed := false
	removedTags := []string{}
	migrationStarted := false
	processStopped := false
	defer func() {
		if completed {
			return
		}
		if processStopped {
			retErr = fmt.Errorf("snapshot failed after VM stopped; current disk retained for restart: %w", retErr)
			return
		}
		if migrationStarted {
			if _, err := q.Execute("migrate_cancel", nil); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("cancel migration: %w", err))
			}
		}
		if err := q.Cont(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("resume after failed snapshot: %w", err))
		}
		for _, tag := range removedTags {
			slot, _ := VirtFSSlot(tag)
			if err := q.DeviceAddVirtFS(slot, tag); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("reattach share %s after failed snapshot: %w", tag, err))
			}
		}
	}()

	// 9p/VirtFS blocks migration; hot-unplug the shares while the guest
	// is still running so it can complete the PCI hot-unplug. The guest
	// already lazily unmounted them via ssh (daemon side).
	var slots []int
	if !in.Cfg.NoShare {
		slots = append(slots, 0)
	}
	for _, m := range in.Cfg.ExtraMounts {
		slot, err := VirtFSSlot(m.Tag)
		if err != nil {
			return err
		}
		slots = append(slots, slot)
	}
	for _, slot := range slots {
		if err := q.DeviceDel(VirtFSID(slot), 60*time.Second); err != nil {
			return err
		}
		tag := "pvmshare"
		if slot > 0 {
			tag = fmt.Sprintf("pvm%d", slot-1)
		}
		removedTags = append(removedTags, tag)
	}

	if err := q.Stop(); err != nil {
		return fmt.Errorf("qmp stop: %w", err)
	}
	// No QEMU-level compression: QEMU 11 dropped the "compress"
	// capability, and the migration helper already zstd-compresses.

	ramTmp := sp.RAM + ".tmp"
	os.Remove(ramTmp)
	uri, helperDone, finishHelper, cancelHelper, err := migrationOutgoing(ramTmp, in.Cfg.MemMB)
	if err != nil {
		return err
	}
	defer cancelHelper()
	if err := q.Migrate(uri); err != nil {
		return fmt.Errorf("qmp migrate: %w", err)
	}
	migrationStarted = true
	if err := waitMigrate(q, in.Cfg.MemMB); err != nil {
		return err
	}
	if finishHelper != nil {
		finishHelper()
	}
	if helperDone != nil {
		if err := <-helperDone; err != nil {
			return fmt.Errorf("migration helper: %w", err)
		}
	}

	// RAM is fully saved; the old process must go away (its replacement
	// boots from the snapshot).
	if err := q.Quit(); err != nil {
		return fmt.Errorf("quit after migration: %w", err)
	}
	waitDead(st.Ident, 10*time.Second)
	if st.Ident.Alive() {
		return fmt.Errorf("qemu still alive after migrate+quit")
	}

	processStopped = true

	// Capture the stopped disk before publishing the snapshot manifest.
	snapTmp := sp.Snap + ".tmp"
	os.Remove(snapTmp)
	if err := captureSnapshotDisk(in.Toolchain, in.Cfg.DiskPath, snapTmp); err != nil {
		return err
	}
	if err := os.Rename(snapTmp, sp.Snap); err != nil {
		return err
	}
	if err := os.Rename(ramTmp, sp.RAM); err != nil {
		return err
	}

	m := &SnapshotManifest{
		Name:       in.Cfg.Name,
		Arch:       native.Arch,
		CPUs:       in.Cfg.CPUs,
		MemMB:      in.Cfg.MemMB,
		Accel:      st.Accel,
		GPU:        in.Cfg.GPU,
		Balloon:    in.Cfg.Balloon,
		Stream:     slices.Contains(st.Args, StreamPortDevice),
		DiskQueues: DiskQueues,
		QEMUBuild:  st.QEMUBuild,
		QEMUArgs:   CPUArgs(st.Args),
		PVMVersion: pvmVersion,
		CreatedAt:  time.Now(),
	}
	if err := m.save(vmDir); err != nil {
		return err
	}
	completed = true
	return nil
}

func waitMigrate(q *QMP, memMB int) error {
	timeout := 60 + memMB/32 // 4GB -> ~3min ceiling
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for time.Now().Before(deadline) {
		status, err := q.MigrateStatus()
		if err != nil {
			return fmt.Errorf("query-migrate: %w", err)
		}
		switch status {
		case "completed":
			return nil
		case "failed", "cancelled":
			return fmt.Errorf("migration %s", status)
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("migration timed out after %ds", timeout)
}

// PrepareRestore rewires the instance to boot from the snapshot: fresh
// overlay on the snap base and -incoming on the RAM stream. Returns nil
// (no restore needed) when there is no unconsumed snapshot.
func (in *Instance) PrepareRestore(vmDir string) (*SnapshotManifest, error) {
	m, err := LoadManifest(vmDir)
	if errors.Is(err, ErrNoSnapshot) || (err == nil && m.Consumed) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := in.needToolchain(); err != nil {
		return nil, err
	}
	if err := m.checkMatch(&in.Cfg, in.Toolchain); err != nil {
		return nil, err
	}
	sp := SnapPaths(vmDir)
	if _, err := os.Stat(sp.RAM); err != nil {
		return nil, fmt.Errorf("snapshot ram file missing: %w", err)
	}
	if _, err := os.Stat(sp.Snap); err != nil {
		return nil, fmt.Errorf("snapshot base disk missing: %w", err)
	}

	uri, restoreStream, err := migrationRestore(sp.RAM)
	if err != nil {
		return nil, err
	}
	// A leftover restore overlay may hold real writes from a previous
	// restore that failed after the migration (cont/reattach/save error);
	// keep it as .bak instead of silently discarding that work.
	if _, err := os.Stat(sp.Restore); err == nil {
		bak := sp.Restore + ".bak"
		if _, err := os.Lstat(bak); err == nil {
			return nil, fmt.Errorf("restore backup already exists; inspect and move %s aside before retrying, or cold-start the VM from its current restore disk", bak)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect restore backup: %w", err)
		}
		if err := os.Rename(sp.Restore, bak); err != nil {
			return nil, fmt.Errorf("preserve restore overlay: %w", err)
		}
	}
	createCmd := exec.Command(in.Toolchain.Img, "create", "-f", "qcow2", "-b", BackingPath(sp.Snap), "-F", "qcow2", sp.Restore)
	fsutil.ConfigureHiddenCmd(createCmd)
	out, err := createCmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("qemu-img create restore overlay: %v\n%s", err, out)
	}
	in.Cfg.DiskPath = sp.Restore
	in.Cfg.Incoming = uri
	in.restoreStream = restoreStream
	in.Cfg.NoVirtFSDevices = true
	return m, nil
}

func captureSnapshotDisk(tc *Toolchain, src, dst string) error {
	args := []string{"convert", "-f", "qcow2", "-O", "qcow2"}
	if info, err := readDiskImageInfo(tc, src); err == nil {
		if backing := canonicalBacking(src, info); backing != "" && info.BackingFilenameFormat != "" {
			if _, statErr := os.Stat(backing); statErr == nil {
				args = append(args, convertBackingFlag(tc.Version), BackingPath(backing), "-F", info.BackingFilenameFormat)
			}
		}
	}
	args = append(args, src, dst)
	cmd := exec.Command(tc.Img, args...)
	fsutil.ConfigureHiddenCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-img convert: %v\n%s", err, out)
	}
	return nil
}

func (in *Instance) WaitRestored(vmDir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var helperDone chan error
	if in.restoreStream != nil {
		helperDone = make(chan error, 1)
		go func() { helperDone <- in.restoreStream(ctx) }()
		defer func() { in.restoreStream = nil }()
	}
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		q, err := DialQMP(in.Cfg.QMPSock)
		if err != nil {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		defer q.Close()
		for time.Now().Before(deadline) {
			if helperDone != nil {
				select {
				case err := <-helperDone:
					if err != nil {
						return fmt.Errorf("restore helper: %w", err)
					}
					helperDone = nil
				default:
				}
			}
			status, err := q.MigrateStatus()
			if err != nil {
				return fmt.Errorf("query-migrate: %w", err)
			}
			switch status {
			case "completed":
				// Mark consumed before anything else: the overlay now
				// holds the migrated disk state, so even a cont/reattach
				// failure must fall back to a plain boot from it rather
				// than re-restoring stale RAM over newer writes.
				m, err := LoadManifest(vmDir)
				if err != nil {
					return err
				}
				m.Consumed = true
				if err := m.save(vmDir); err != nil {
					return err
				}
				// Incoming migration can leave the guest paused;
				// an explicit cont is required (same as aq).
				if err := q.Cont(); err != nil {
					st, _ := q.Status()
					if st != "running" {
						return fmt.Errorf("cont after restore: %w", err)
					}
				}
				if err := in.reattachShares(q); err != nil {
					return err
				}
				return nil
			case "failed", "cancelled":
				return fmt.Errorf("restore migration %s", status)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	return fmt.Errorf("restore timed out")
}

// reattachShares hot-adds the 9p front-end devices omitted from the
// restore argv; the fresh hotplug event lets the guest enumerate them
// naturally (a pci rescan does not).
func (in *Instance) reattachShares(q *QMP) error {
	var tags []string
	if !in.Cfg.NoShare {
		tags = append(tags, "pvmshare")
	}
	for _, m := range in.Cfg.ExtraMounts {
		tags = append(tags, m.Tag)
	}
	for _, tag := range tags {
		slot, err := VirtFSSlot(tag)
		if err != nil {
			return err
		}
		if err := q.DeviceAddVirtFS(slot, tag); err != nil {
			return fmt.Errorf("reattach share %s: %w", tag, err)
		}
	}
	return nil
}

// RemoveSnapshot deletes all snapshot artefacts. The caller must ensure
// the VM is stopped.
func RemoveSnapshot(vmDir string) error {
	sp := SnapPaths(vmDir)
	for _, path := range []string{sp.Restore, sp.Restore + ".bak"} {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("cannot remove snapshot: restore overlay or backup holds VM data; clone the VM or preserve and flatten the restore disk before removing its backing snapshot")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, f := range []string{sp.RAM, sp.Snap, sp.Restore, sp.Manifest} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// shellQuote quotes s for qemu exec: URIs (/bin/sh -c on Unix, cmd.exe /c on Windows).
func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		if !strings.ContainsAny(s, " \t\n\r\"\\") {
			return s
		}
		var b strings.Builder
		b.WriteByte('"')
		for _, r := range s {
			if r == '\\' || r == '"' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
		return b.String()
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ActiveDisk returns the disk a stopped VM should boot from: the restore
// overlay when present (it holds post-snapshot writes), else def.
func ActiveDisk(vmDir, def string) string {
	if _, err := os.Stat(SnapPaths(vmDir).Restore); err == nil {
		return SnapPaths(vmDir).Restore
	}
	return def
}

func CheckSnapshotCreate(vmDir string) error {
	sp := SnapPaths(vmDir)
	for _, path := range []string{sp.Restore, sp.Manifest, sp.RAM, sp.Snap} {
		if _, err := os.Lstat(path); err == nil {
			if path == sp.Restore {
				return fmt.Errorf("cannot snapshot an active restore overlay; clone the VM into a new VM before creating another snapshot")
			}
			return fmt.Errorf("snapshot artifacts already exist; remove the existing snapshot explicitly before creating another")
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect snapshot artifacts: %w", err)
		}
	}
	return nil
}
