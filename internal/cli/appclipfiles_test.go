package cli

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClipFileName(t *testing.T) {
	ok := map[string]string{
		"a.txt":         "a.txt",
		"./dir/b c.txt": "dir/b c.txt",
		"dir/":          "dir",
		"dir/.":         "dir",
		"..hidden":      "..hidden",
		"中文/文件.md":      "中文/文件.md",
		"dir/./x":       "dir/x",
	}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for in, want := range ok {
			if got := clipFileNameFor(goos, in); got != want {
				t.Errorf("clipFileNameFor(%s, %q) = %q, want %q", goos, in, got, want)
			}
		}
		for _, bad := range []string{"", ".", "..", "../x", "a/../../x", "/etc/passwd", "dir/..", "file\x00no", "bad\x01name", "bad\x7fname", "bad\tname", "bad\nname"} {
			if got := clipFileNameFor(goos, bad); got != "" {
				t.Errorf("clipFileNameFor(%s, %q) = %q, want it refused", goos, bad, got)
			}
		}
	}
	unixOnly := map[string]string{
		`a\b`:       `a\b`,
		"c:x":       "c:x",
		"a:stream":  "a:stream",
		"CON":       "CON",
		"con.txt":   "con.txt",
		"dir/NUL":   "dir/NUL",
		"LPT1.log":  "LPT1.log",
		"x?":        "x?",
		"a|b":       "a|b",
		`a<b>"c*d`:  `a<b>"c*d`,
		"trailing.": "trailing.",
		"trailing ": "trailing ",
		".. ":       ".. ",
	}
	for _, goos := range []string{"linux", "darwin"} {
		for in, want := range unixOnly {
			if got := clipFileNameFor(goos, in); got != want {
				t.Errorf("clipFileNameFor(%s, %q) = %q, want %q", goos, in, got, want)
			}
		}
	}
	for in := range unixOnly {
		if got := clipFileNameFor("windows", in); got != "" {
			t.Errorf("clipFileNameFor(windows, %q) = %q, want it refused", in, got)
		}
	}
}

// Files copied in one direction come out the same in the other; links,
// bad names and paths leaving the folder do not.
func TestClipFilesRoundTrip(t *testing.T) {
	src := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(src, "proj", "sub", "empty"), 0o755))
	must(os.WriteFile(filepath.Join(src, "proj", "sub", "文件.txt"), []byte("hello"), 0o644))
	must(os.WriteFile(filepath.Join(src, "one.bin"), bytes.Repeat([]byte{7}, 70000), 0o644))
	var buf bytes.Buffer
	must(checkClipFiles([]string{filepath.Join(src, "proj"), filepath.Join(src, "one.bin")}))
	must(writeClipFiles(&buf, []string{filepath.Join(src, "proj"), filepath.Join(src, "one.bin")}))
	// what a hostile VM could add
	tw := tar.NewWriter(&buf)
	for _, h := range []*tar.Header{
		{Name: "../escape.txt", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "CON", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644},
	} {
		must(tw.WriteHeader(h))
		if h.Size > 0 {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	// the tar writer of the first part ends the archive; join the two
	data := buf.Bytes()
	first := bytes.Index(data, make([]byte, 1024))
	joined := append(append([]byte{}, data[:first]...), data[first+1024:]...)

	root := t.TempDir()
	dst := filepath.Join(root, "out")
	must(os.Mkdir(dst, 0o700))
	var skipped strings.Builder
	tops, err := extractClipFiles(bytes.NewReader(joined), dst, &skipped)
	must(err)
	want := []string{filepath.Join(dst, "proj"), filepath.Join(dst, "one.bin")}
	if runtime.GOOS != "windows" {
		want = append(want, filepath.Join(dst, "CON"))
	}
	if strings.Join(tops, "|") != strings.Join(want, "|") {
		t.Errorf("tops = %q, want %q", tops, want)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "proj", "sub", "文件.txt")); err != nil || string(b) != "hello" {
		t.Errorf("nested file: %q, %v", b, err)
	}
	if fi, err := os.Stat(filepath.Join(dst, "proj", "sub", "empty")); err != nil || !fi.IsDir() {
		t.Errorf("empty folder lost: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dst, "one.bin")); err != nil || fi.Size() != 70000 {
		t.Errorf("one.bin: %v", err)
	}
	for _, p := range []string{filepath.Join(root, "escape.txt"), filepath.Join(dst, "link")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was written", p)
		}
	}
	if !strings.Contains(skipped.String(), "escape.txt") {
		t.Errorf("skipped names not reported: %s", skipped.String())
	}
	_, conErr := os.Lstat(filepath.Join(dst, "CON"))
	if runtime.GOOS == "windows" {
		if conErr == nil || !strings.Contains(skipped.String(), `"CON"`) {
			t.Errorf("CON on Windows: err=%v skipped=%s", conErr, skipped.String())
		}
	} else if conErr != nil {
		t.Errorf("CON is a valid Unix name and should be extracted: %v", conErr)
	}
}

func TestExtractClipFilesLimit(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	tw.WriteHeader(&tar.Header{Name: "big", Typeflag: tar.TypeReg, Size: maxClipFiles + 1, Mode: 0o644})
	if _, err := extractClipFiles(io.MultiReader(&buf, zeroReader{}), t.TempDir(), io.Discard); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("oversized copy accepted: %v", err)
	}
}

func TestClipFilesMultipleFoldersAndCollisions(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "a", "shared"), 0o755))
	must(os.MkdirAll(filepath.Join(root, "b", "shared"), 0o755))
	must(os.WriteFile(filepath.Join(root, "a", "shared", "one.txt"), []byte("from-a"), 0o644))
	must(os.WriteFile(filepath.Join(root, "b", "shared", "two.txt"), []byte("from-b"), 0o644))
	must(os.WriteFile(filepath.Join(root, "a", "note.txt"), []byte("n1"), 0o644))
	must(os.WriteFile(filepath.Join(root, "b", "note.txt"), []byte("n2"), 0o644))

	paths := []string{
		filepath.Join(root, "a", "shared"),
		filepath.Join(root, "b", "shared"),
		filepath.Join(root, "a", "note.txt"),
		filepath.Join(root, "b", "note.txt"),
	}
	var buf bytes.Buffer
	must(checkClipFiles(paths))
	must(writeClipFiles(&buf, paths))

	dst := t.TempDir()
	tops, err := extractClipFiles(&buf, dst, io.Discard)
	must(err)
	if len(tops) != 4 {
		t.Fatalf("tops = %v, want 4 entries", tops)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "shared", "one.txt")); err != nil || string(b) != "from-a" {
		t.Errorf("first folder missing: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "shared (2)", "two.txt")); err != nil || string(b) != "from-b" {
		t.Errorf("second colliding folder missing: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "note.txt")); err != nil || string(b) != "n1" {
		t.Errorf("first file missing: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "note (2).txt")); err != nil || string(b) != "n2" {
		t.Errorf("second colliding file missing: %q, %v", b, err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
