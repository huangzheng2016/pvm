//go:build !windows

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only local files count, and files that came from the host are not sent
// back.
func TestClipFilePaths(t *testing.T) {
	sel := "copy\nfile:///home/u/a%20b.txt\r\nfile:///home/u/%E4%B8%AD\nfile://otherhost/x\nhttps://example.com/y\nfile:///\nfile:///home/u/.cache/pvm/clipboard/abc/z\nfile:///home/u/../u/c\n"
	got := clipFilePaths(sel, "/home/u/.cache/pvm/clipboard")
	want := []string{"/home/u/a b.txt", "/home/u/中", "/home/u/c"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("paths = %q, want %q", got, want)
	}
}

func TestClipFilesFingerprintChangesOnNestedEdit(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "proj", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(sub, "a.txt")
	if err := os.WriteFile(f, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	k1 := clipFilesFingerprint([]string{filepath.Join(dir, "proj")})
	if err := os.WriteFile(f, []byte("v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	k2 := clipFilesFingerprint([]string{filepath.Join(dir, "proj")})
	if k1 == k2 {
		t.Fatalf("fingerprint did not change when nested file changed: %s", k1)
	}
}
