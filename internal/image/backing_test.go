package image

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFakeQCOW2(t *testing.T, path, backing string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 128+len(backing))
	copy(buf[0:4], qcow2Magic)
	binary.BigEndian.PutUint32(buf[4:8], 3)
	if backing != "" {
		binary.BigEndian.PutUint64(buf[8:16], 104)
		binary.BigEndian.PutUint32(buf[16:20], uint32(len(backing)))
		copy(buf[104:], backing)
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadQCOW2BackingFileAndFindImageUsers(t *testing.T) {
	root := t.TempDir()
	imagesDir := filepath.Join(root, "images")
	vmsDir := filepath.Join(root, "vms")
	golden := filepath.Join(GoldenDir(imagesDir), "ubuntu-24.04-v1.qcow2")
	writeFakeQCOW2(t, golden, "")

	// Direct overlay VM
	writeFakeQCOW2(t, filepath.Join(vmsDir, "dev1", "root.qcow2"), golden)
	// Multi-hop overlay (snapshot -> overlay -> golden)
	mid := filepath.Join(vmsDir, "dev2", "base-snap.qcow2")
	writeFakeQCOW2(t, mid, golden)
	writeFakeQCOW2(t, filepath.Join(vmsDir, "dev2", "root.qcow2"), "base-snap.qcow2")
	// Gateway VM
	writeFakeQCOW2(t, filepath.Join(vmsDir, "gateway-1", "root.qcow2"), golden)

	got, err := ReadQCOW2BackingFile(filepath.Join(vmsDir, "dev1", "root.qcow2"))
	if err != nil || got != golden {
		t.Fatalf("ReadQCOW2BackingFile = %q, %v; want %q", got, err, golden)
	}
	users, err := FindImageUsers(vmsDir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"dev1", "dev2", "gateway-1"}
	if gotUsers := ImageUsersForPath(users, golden); !slices.Equal(gotUsers, want) {
		t.Fatalf("ImageUsersForPath = %v, want %v", gotUsers, want)
	}
}

func TestRemoveGoldenAndPruneOrphans(t *testing.T) {
	root := t.TempDir()
	imagesDir := filepath.Join(root, "images")
	gdir := GoldenDir(imagesDir)
	v1 := filepath.Join(gdir, "ubuntu-24.04-v1.qcow2")
	v2 := filepath.Join(gdir, "ubuntu-24.04-v2.qcow2")
	orphan := filepath.Join(gdir, "ubuntu-24.04-v99.qcow2")
	tmpFile := filepath.Join(gdir, "ubuntu-24.04-v3.qcow2.tmp")
	writeFakeQCOW2(t, v1, "")
	writeFakeQCOW2(t, v2, "")
	writeFakeQCOW2(t, orphan, "")
	if err := os.WriteFile(tmpFile, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	cat := &goldenCatalog{
		Entries: []GoldenEntry{
			{Version: 1, Distro: "ubuntu", ImageVersion: "24.04", File: "ubuntu-24.04-v1.qcow2", RecipeVersion: 0},
			{Version: 2, Distro: "ubuntu", ImageVersion: "24.04", File: "ubuntu-24.04-v2.qcow2", RecipeVersion: CurrentRecipeVersion},
		},
	}
	if err := cat.save(imagesDir); err != nil {
		t.Fatal(err)
	}
	if !cat.Entries[0].Outdated() || cat.Entries[1].Outdated() {
		t.Fatalf("Outdated() mismatch: v1=%v v2=%v", cat.Entries[0].Outdated(), cat.Entries[1].Outdated())
	}

	removed, bytes, err := RemoveGolden(imagesDir, "ubuntu", "24.04", 1)
	if err != nil || len(removed) != 1 || bytes == 0 {
		t.Fatalf("RemoveGolden = %v, %d, %v", removed, bytes, err)
	}
	if _, err := os.Stat(v1); !os.IsNotExist(err) {
		t.Fatalf("v1 still exists after RemoveGolden")
	}

	orphans, obytes, err := PruneOrphans(imagesDir, nil, false)
	if err != nil || len(orphans) != 2 || obytes == 0 {
		t.Fatalf("PruneOrphans = %v, %d, %v", orphans, obytes, err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan still exists")
	}
	if _, err := os.Stat(v2); err != nil {
		t.Fatalf("v2 was removed unexpectedly: %v", err)
	}
}
