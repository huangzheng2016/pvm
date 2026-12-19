package cli

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/image"
)

func writeTestQCOW2(t *testing.T, path, backing string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 128+len(backing))
	copy(buf[0:4], "QFI\xfb")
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

func TestImageListRmAndPrune(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	prevJSON := jsonOutput
	defer func() { jsonOutput = prevJSON }()

	imagesDir := filepath.Join(home, "images")
	gdir := image.GoldenDir(imagesDir)
	v1 := filepath.Join(gdir, "ubuntu-24.04-v1.qcow2")
	v2 := filepath.Join(gdir, "ubuntu-24.04-v2.qcow2")
	v3 := filepath.Join(gdir, "ubuntu-24.04-v3.qcow2")
	writeTestQCOW2(t, v1, "")
	writeTestQCOW2(t, v2, "")
	writeTestQCOW2(t, v3, "")
	// dev1 depends on v1; v2 is unreferenced non-latest; v3 is latest
	writeTestQCOW2(t, filepath.Join(home, "vms", "dev1", "root.qcow2"), v1)

	cat := struct {
		Entries []image.GoldenEntry `json:"entries"`
	}{
		Entries: []image.GoldenEntry{
			{Version: 1, Distro: "ubuntu", ImageVersion: "24.04", File: "ubuntu-24.04-v1.qcow2", BuiltAt: time.Now(), RecipeVersion: 0},
			{Version: 2, Distro: "ubuntu", ImageVersion: "24.04", File: "ubuntu-24.04-v2.qcow2", BuiltAt: time.Now(), RecipeVersion: image.CurrentRecipeVersion},
			{Version: 3, Distro: "ubuntu", ImageVersion: "24.04", File: "ubuntu-24.04-v3.qcow2", BuiltAt: time.Now(), RecipeVersion: image.CurrentRecipeVersion},
		},
	}
	b, _ := json.Marshal(cat)
	if err := os.WriteFile(filepath.Join(gdir, "golden.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	// List JSON shows used_by and outdated
	jsonOutput = false
	code, out := captureStdout(t, func() int { return CmdImage([]string{"list", "--json"}) })
	if code != 0 {
		t.Fatalf("image list --json code=%d out=%s", code, out)
	}
	if !strings.Contains(out, `"dev1"`) || !strings.Contains(out, `"outdated": true`) {
		t.Fatalf("unexpected image list json:\n%s", out)
	}

	// Removing v1 must be refused because dev1 depends on it
	jsonOutput = false
	if code := CmdImage([]string{"rm", "ubuntu:24.04", "v1", "-y"}); code == 0 {
		t.Fatal("removing v1 backed by dev1 must fail")
	}

	// Dry-run prune must identify v2 without deleting it
	jsonOutput = false
	code, out = captureStdout(t, func() int { return CmdImage([]string{"prune", "--dry-run"}) })
	if code != 0 || !strings.Contains(out, "ubuntu-24.04-v2.qcow2") {
		t.Fatalf("prune --dry-run code=%d out=%s", code, out)
	}
	if _, err := os.Stat(v2); err != nil {
		t.Fatalf("dry-run deleted v2")
	}

	// Actual prune removes v2 but keeps v1 (used) and v3 (latest)
	jsonOutput = false
	code, out = captureStdout(t, func() int { return CmdImage([]string{"prune", "-y"}) })
	if code != 0 || !strings.Contains(out, "pruned 1 file(s)") {
		t.Fatalf("prune -y code=%d out=%s", code, out)
	}
	if _, err := os.Stat(v2); !os.IsNotExist(err) {
		t.Fatalf("v2 still exists after prune")
	}
	if _, err := os.Stat(v1); err != nil {
		t.Fatalf("v1 was pruned despite dev1 dependency")
	}
	if _, err := os.Stat(v3); err != nil {
		t.Fatalf("v3 (latest) was pruned")
	}
}
