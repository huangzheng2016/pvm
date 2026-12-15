//go:build linux

package cli

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func writeFakeBin(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestClipLinuxSession(t *testing.T) {
	for _, tc := range []struct {
		env          map[string]string
		x11, wayland bool
	}{
		{map[string]string{"DISPLAY": ":0"}, true, false},
		{map[string]string{"DISPLAY": ":0", "XDG_SESSION_TYPE": "wayland", "WAYLAND_DISPLAY": "wayland-0"}, true, true},
		{map[string]string{"XDG_SESSION_TYPE": "wayland", "WAYLAND_DISPLAY": "wayland-0"}, false, true},
		{map[string]string{"XDG_SESSION_TYPE": "x11"}, false, false},
		{map[string]string{}, false, false},
	} {
		x11, wayland := linuxSession(func(k string) string { return tc.env[k] })
		if x11 != tc.x11 || wayland != tc.wayland {
			t.Errorf("linuxSession(%v) = (%v, %v), want (%v, %v)", tc.env, x11, wayland, tc.x11, tc.wayland)
		}
	}
}

func TestClipLinuxTargets(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []string
		want []string
	}{
		{"plain text", []string{"TARGETS", "TIMESTAMP", "UTF8_STRING", "text/plain;charset=utf-8"}, []string{""}},
		{"legacy string", []string{"TARGETS", "STRING"}, []string{""}},
		{"screenshot", []string{"TARGETS", "image/png", "image/bmp", "UTF8_STRING"}, []string{"image/png", ""}},
		{"browser image", []string{"TARGETS", "text/uri-list", "image/png", "text/html", "UTF8_STRING"}, []string{"text/uri-list", "image/png", ""}},
		{"copied png file with thumbnail", []string{"TARGETS", "x-special/gnome-copied-files", "text/uri-list", "image/png", "UTF8_STRING"},
			[]string{"x-special/gnome-copied-files", "text/uri-list", "image/png", ""}},
		{"uri list only", []string{"TARGETS", "text/uri-list\r"}, []string{"text/uri-list"}},
		{"nothing usable", []string{"TARGETS", "application/octet-stream"}, nil},
	} {
		if got := x11ClipTargets(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("%s: x11ClipTargets(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestClipLinuxURIList(t *testing.T) {
	in := "# comment\r\n\r\nfile:///tmp/a%20b.txt\r\nfile://localhost/home/user/%E4%B8%AD%E6%96%87.md\nfile:///tmp/dir/\n"
	want := []string{"/tmp/a b.txt", "/home/user/中文.md", "/tmp/dir"}
	got, err := parseURIList(in)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("parseURIList = %q, %v; want %q", got, err, want)
	}
	for _, bad := range []string{
		"",
		"# only a comment\n",
		"https://example.com/file.txt\n",
		"file://203.0.113.10/tmp/a.txt\n",
		"file:///tmp/a.txt\nhttps://example.com/\n",
		"file:///\n",
		"file://\n",
		"relative/path.txt\n",
		"file:///tmp/a%00b\n",
	} {
		if got, err := parseURIList(bad); err == nil {
			t.Errorf("parseURIList(%q) = %q, want error", bad, got)
		}
	}
	roundTrip, err := parseURIList(formatURIList([]string{"/tmp/a b#c?d%", "/tmp/中文.md"}))
	if err != nil || !reflect.DeepEqual(roundTrip, []string{"/tmp/a b#c?d%", "/tmp/中文.md"}) {
		t.Errorf("formatURIList round trip = %q, %v", roundTrip, err)
	}
}

func TestClipLinuxGnomeCopiedFiles(t *testing.T) {
	for _, op := range []string{"copy", "cut"} {
		got, err := parseGnomeCopiedFiles(op + "\nfile:///tmp/one%20two\nfile:///tmp/three\n")
		want := []string{"/tmp/one two", "/tmp/three"}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("parseGnomeCopiedFiles(%s) = %q, %v; want %q", op, got, err, want)
		}
	}
	for _, bad := range []string{"", "file:///tmp/one\n", "delete\nfile:///tmp/one\n", "copy\nhttps://example.com/a\n"} {
		if got, err := parseGnomeCopiedFiles(bad); err == nil {
			t.Errorf("parseGnomeCopiedFiles(%q) = %q, want error", bad, got)
		}
	}
}

func TestClipLinuxReadClipboard(t *testing.T) {
	bin := t.TempDir()
	sel := filepath.Join(bin, "selection")
	selFile := func(k string) string { return filepath.Join(sel, strings.ReplaceAll(k, "/", "_")) }
	writeFakeBin(t, bin, "xclip", `target=UTF8_STRING
next=0
for a in "$@"; do
  case "$a" in
    -t) next=1 ;;
    *) if [ "$next" = 1 ]; then target="$a"; next=0; fi ;;
  esac
done
cat "`+sel+`/$(printf '%s' "$target" | tr '/' '_')"`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	put := func(files map[string]string) {
		for _, f := range []string{"TARGETS", "UTF8_STRING", "image/png", "text/uri-list", "x-special/gnome-copied-files"} {
			os.Remove(selFile(f))
		}
		if err := os.MkdirAll(sel, 0o700); err != nil {
			t.Fatal(err)
		}
		var targets []string
		for k, v := range files {
			if err := os.WriteFile(selFile(k), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
			if k != "TARGETS" {
				targets = append(targets, k)
			}
		}
		slices.Sort(targets)
		if err := os.WriteFile(selFile("TARGETS"), []byte(strings.Join(targets, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	put(map[string]string{"UTF8_STRING": "line\n\n"})
	if c, ok := x11ReadClipboard(); !ok || c.kind != "text" || string(c.data) != "line\n\n" {
		t.Errorf("text with trailing newlines = %+v, %v", c, ok)
	}

	png := "\x89PNG\r\n\x1a\nfakepng"
	put(map[string]string{"text/uri-list": "https://example.com/pic.png\r\n", "image/png": png, "UTF8_STRING": "https://example.com"})
	if c, ok := x11ReadClipboard(); !ok || c.kind != "png" || string(c.data) != png {
		t.Errorf("browser image should fall through remote uri-list to png: %+v, %v", c, ok)
	}

	put(map[string]string{"x-special/gnome-copied-files": "copy\nfile:///tmp/report.pdf\n", "text/uri-list": "file:///tmp/report.pdf\r\n", "UTF8_STRING": "report.pdf"})
	if c, ok := x11ReadClipboard(); !ok || c.kind != "files" || !reflect.DeepEqual(c.paths, []string{"/tmp/report.pdf"}) {
		t.Errorf("copied file = %+v, %v", c, ok)
	}
}

type fakeClipStream struct {
	io.Reader
	writes bytes.Buffer
}

func (f *fakeClipStream) Write(p []byte) (int, error) { return f.writes.Write(p) }
func (f *fakeClipStream) Close() error                { return nil }

func TestClipLinuxFetchVMFiles(t *testing.T) {
	bin := t.TempDir()
	argsFile := filepath.Join(bin, "xclip-args")
	inFile := filepath.Join(bin, "xclip-in")
	writeFakeBin(t, bin, "xclip", `printf '%s\n' "$@" > "`+argsFile+`"
cat > "`+inFile+`"`)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	tw.WriteHeader(&tar.Header{Name: "my report.txt", Mode: 0o644, Size: 5, Typeflag: tar.TypeReg})
	tw.Write([]byte("hello"))
	tw.Close()

	stream := &fakeClipStream{Reader: io.MultiReader(strings.NewReader("key1\n"), &tarBuf)}
	stage := filepath.Join(t.TempDir(), "stage")
	oldDir := filepath.Join(stage, "old")
	os.MkdirAll(oldDir, 0o700)
	os.WriteFile(filepath.Join(oldDir, "stale"), []byte("x"), 0o600)
	b := clipBridge{
		toHost:    true,
		openFiles: func() (io.ReadWriteCloser, error) { return stream, nil },
		stage:     stage,
	}
	c, key, err := linuxFetchVMFiles(b, "")
	if err != nil {
		t.Fatalf("linuxFetchVMFiles: %v", err)
	}
	if key != "key1" || stream.writes.String() != "y" {
		t.Errorf("key=%q wrote %q", key, stream.writes.String())
	}
	if c.kind != "files" || len(c.paths) != 1 || filepath.Base(c.paths[0]) != "my report.txt" {
		t.Fatalf("content = %+v", c)
	}
	if data, err := os.ReadFile(c.paths[0]); err != nil || string(data) != "hello" {
		t.Errorf("staged file: %q, %v", data, err)
	}
	if _, err := os.Stat(oldDir); err == nil {
		t.Error("old staged folder was not cleaned up")
	}
	gotArgs, _ := os.ReadFile(argsFile)
	if string(gotArgs) != "-selection\nclipboard\n-t\ntext/uri-list\n-i\n-silent\n" {
		t.Errorf("xclip args = %q", gotArgs)
	}
	gotURIs, _ := os.ReadFile(inFile)
	paths, err := parseURIList(string(gotURIs))
	if err != nil || !reflect.DeepEqual(paths, c.paths) {
		t.Errorf("xclip stdin %q parses to %q (%v), want %q", gotURIs, paths, err, c.paths)
	}

	skip := &fakeClipStream{Reader: strings.NewReader("key1\n")}
	b.openFiles = func() (io.ReadWriteCloser, error) { return skip, nil }
	if _, key, err := linuxFetchVMFiles(b, "key1"); err != nil || key != "" || skip.writes.String() != "n" {
		t.Errorf("unchanged files: key=%q err=%v wrote=%q", key, err, skip.writes.String())
	}
}

func TestClipLinuxBridgeChecksToolsAndFocus(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	t.Setenv("XDG_SESSION_TYPE", "x11")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := runClipboardBridge("dev1", os.Getpid(), "", clipBridge{}); err == nil || !strings.Contains(err.Error(), "xdotool") || !strings.Contains(err.Error(), "xclip") {
		t.Errorf("missing tools error = %v", err)
	}
	writeFakeBin(t, bin, "xclip", "exit 0")
	if err := runClipboardBridge("dev1", os.Getpid(), "", clipBridge{}); err == nil || !strings.Contains(err.Error(), "install xdotool") {
		t.Errorf("missing xdotool error = %v", err)
	}

	pidFile := filepath.Join(bin, "active-pid")
	writeFakeBin(t, bin, "xdotool", `while IFS= read -r line; do printf '%s\n' "$line"; done < "`+pidFile+`"`)
	if err := os.WriteFile(pidFile, []byte("4242\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !x11ClientFocused(4242) || x11ClientFocused(1111) {
		t.Error("x11ClientFocused did not match the active window PID")
	}
	if err := os.WriteFile(pidFile, []byte("no active window\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if x11ClientFocused(4242) {
		t.Error("non-numeric xdotool output matched")
	}
}
