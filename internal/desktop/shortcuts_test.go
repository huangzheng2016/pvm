package desktop

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// fakeLinks keeps shortcut files as text: the target, arguments and icon,
// one per line.
type fakeLinks struct{ dir string }

func testLinkExt() string {
	if runtime.GOOS == "windows" {
		return ".lnk"
	}
	return ".desktop"
}

func testExeName() string {
	if runtime.GOOS == "windows" {
		return "pvm-desktop.exe"
	}
	return "pvm-desktop"
}

func (l fakeLinks) Folder(place string) (string, error) {
	if place == PlaceStart {
		return filepath.Join(l.dir, place, "PVM apps"), nil
	}
	return filepath.Join(l.dir, place), nil
}

func (l fakeLinks) FileName(_, base, _ string) string { return base + testLinkExt() }

func (l fakeLinks) IconExt() string {
	if runtime.GOOS == "windows" {
		return ".ico"
	}
	return ".png"
}

func (l fakeLinks) Executable() (string, error) {
	return filepath.Join(l.dir, "app", testExeName()), nil
}

func (l fakeLinks) Owns(_ string, k Link, args string) bool {
	return strings.EqualFold(filepath.Base(k.Target), testExeName()) && k.Args == args
}

func (l fakeLinks) Remove(path string) error { return os.Remove(path) }

func (l fakeLinks) Write(path string, k Link) error {
	return os.WriteFile(path, []byte(k.Target+"\n"+k.Args+"\n"+k.Icon), 0o644)
}

func (l fakeLinks) Read(path string) (Link, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Link{}, err
	}
	f := strings.SplitN(string(raw), "\n", 3)
	return Link{Target: f[0], Args: f[1]}, nil
}

// testPNG is the head of a PNG of w by h pixels, enough for icon headers.
func testPNG(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	binary.Write(&b, binary.BigEndian, [2]uint32{w, h})
	b.WriteString("rest")
	return b.Bytes()
}

func shortcutFixture(t *testing.T) (*fixture, fakeLinks) {
	f := newFixture(t)
	links := fakeLinks{t.TempDir()}
	f.app.links = links
	return f, links
}

func TestShortcutAddReplaceRemove(t *testing.T) {
	f, links := shortcutFixture(t)
	icon := base64.StdEncoding.EncodeToString(testPNG(256, 256))
	if err := f.app.AddShortcut("dev1/claude-desktop", "Claude Desktop (dev1)", PlaceStart, icon); err != nil {
		t.Fatal(err)
	}
	startDir, _ := links.Folder(PlaceStart)
	path := filepath.Join(startDir, "Claude Desktop (dev1)"+testLinkExt())
	l, err := links.Read(path)
	if err != nil || l.Args != launchArgs("dev1/claude-desktop") || !strings.HasSuffix(l.Target, testExeName()) {
		t.Fatalf("link = %+v, %v", l, err)
	}
	got, err := f.app.Shortcuts()
	if err != nil || !reflect.DeepEqual(got, []Shortcut{{Key: "dev1/claude-desktop", Place: PlaceStart}}) {
		t.Fatalf("shortcuts = %+v, %v", got, err)
	}

	// made again under another name: the old file goes
	if err := f.app.AddShortcut("dev1/claude-desktop", "Claude (dev1)", PlaceStart, icon); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the renamed shortcut's old file is still there: %v", err)
	}
	icons := func() []string {
		entries, _ := os.ReadDir(filepath.Join(f.app.p.Home, "desktop", "shortcut-icons"))
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	first := icons()
	if len(first) != 1 {
		t.Fatalf("icons after a rename = %v", first)
	}
	// a new icon gets a new file name, as desktops cache icons by name
	if err := f.app.AddShortcut("dev1/claude-desktop", "Claude (dev1)", PlaceStart, base64.StdEncoding.EncodeToString(testPNG(128, 128))); err != nil {
		t.Fatal(err)
	}
	if now := icons(); len(now) != 1 || now[0] == first[0] {
		t.Errorf("icons after a new icon = %v, before %v", now, first)
	}
	if err := f.app.RemoveShortcut("dev1/claude-desktop", PlaceStart); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(startDir); !os.IsNotExist(err) {
		t.Errorf("the empty Start menu folder is left: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.app.p.Home, "desktop", "shortcut-icons")); len(entries) != 0 {
		t.Errorf("icons left: %v", entries)
	}
	if got, _ := f.app.Shortcuts(); len(got) != 0 {
		t.Errorf("shortcuts after remove = %+v", got)
	}
	if err := f.app.RemoveShortcut("dev1/claude-desktop", PlaceStart); err == nil {
		t.Error("removing an unknown shortcut succeeded")
	}
}

func TestShortcutKeepsOtherFiles(t *testing.T) {
	f, links := shortcutFixture(t)
	icon := base64.StdEncoding.EncodeToString(testPNG(48, 48))
	desk := filepath.Join(links.dir, PlaceDesktop)
	if err := os.MkdirAll(desk, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(desk, "Files (dev1)"+testLinkExt())
	if err := os.WriteFile(mine, []byte("the user's own"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.app.AddShortcut("dev1/files", "Files (dev1)", PlaceDesktop, icon); err == nil {
		t.Fatal("a file the app did not make was replaced")
	}
	if raw, _ := os.ReadFile(mine); string(raw) != "the user's own" {
		t.Fatalf("the user's file changed: %q", raw)
	}

	// a shortcut the user pointed elsewhere is forgotten, not deleted
	if err := f.app.AddShortcut("dev1/files", "Files of dev1", PlaceDesktop, icon); err != nil {
		t.Fatal(err)
	}
	made := filepath.Join(desk, "Files of dev1"+testLinkExt())
	if err := links.Write(made, Link{Target: filepath.Join(links.dir, "other-app")}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.RemoveShortcut("dev1/files", PlaceDesktop); err == nil || !strings.Contains(err.Error(), "left in place") {
		t.Errorf("remove of a changed shortcut: %v", err)
	}
	if _, err := os.Stat(made); err != nil {
		t.Errorf("the changed shortcut was deleted: %v", err)
	}
	if got, _ := f.app.Shortcuts(); len(got) != 0 {
		t.Errorf("the changed shortcut is still recorded: %+v", got)
	}

	// a deleted shortcut shows as missing
	if err := f.app.AddShortcut("dev1/files", "Files (dev1) 2", PlaceDesktop, icon); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(desk, "Files (dev1) 2"+testLinkExt()))
	if got, _ := f.app.Shortcuts(); len(got) != 1 || !got[0].Missing {
		t.Errorf("shortcuts = %+v", got)
	}
}

func TestShortcutRefusals(t *testing.T) {
	f, _ := shortcutFixture(t)
	icon := base64.StdEncoding.EncodeToString(testPNG(64, 64))
	for _, c := range []struct{ key, name, place, icon string }{
		{"dev1", "x", PlaceDesktop, icon},
		{"bad name/files", "x", PlaceDesktop, icon},
		{"dev1/../x", "x", PlaceDesktop, icon},
		{"dev1/cmd:", "x", PlaceDesktop, icon},
		{"dev1/cmd:a\nb", "x", PlaceDesktop, icon},
		{"dev1/files", "x", "taskbar", icon},
		{"dev1/files", `\/:*?"<>|`, PlaceDesktop, icon},
		{"dev1/files", "CON", PlaceDesktop, icon},
		{"dev1/files", "nul.txt", PlaceDesktop, icon},
		{"dev1/files", "x", PlaceDesktop, base64.StdEncoding.EncodeToString([]byte("<svg/>"))},
		{"dev1/files", "x", PlaceDesktop, base64.StdEncoding.EncodeToString(testPNG(512, 512))},
	} {
		if err := f.app.AddShortcut(c.key, c.name, c.place, c.icon); err == nil {
			t.Errorf("AddShortcut(%q, %q, %q) was not refused", c.key, c.name, c.place)
		}
	}
	if err := f.app.AddShortcut("dev1/cmd:gedit --new-window", "gedit", PlaceDesktop, icon); err != nil {
		t.Errorf("a command shortcut was refused: %v", err)
	}
}

func TestLinkName(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "CON", "con", "PRN", "AUX", "NUL", "COM1", "com9", "LPT1", "lpt9.log", "NUL.", "/"} {
		if got := linkName(bad); got != "" {
			t.Errorf("linkName(%q) = %q, want empty", bad, got)
		}
	}
	for _, good := range []string{"COM10", "LPT0", "console", "Claude Desktop (dev1)"} {
		if got := linkName(good); got == "" {
			t.Errorf("linkName(%q) was refused", good)
		}
	}
	if got := linkName("a/b\x00c"); got != "abc" {
		t.Errorf("linkName stripped characters = %q, want abc", got)
	}
}

func TestPngICO(t *testing.T) {
	png := testPNG(256, 256)
	ico, err := shortcutIcon(".ico", png)
	if err != nil {
		t.Fatal(err)
	}
	// one image, 256 written as 0, PNG data after the 22-byte header
	if !bytes.Equal(ico[:6], []byte{0, 0, 1, 0, 1, 0}) || ico[6] != 0 || ico[7] != 0 || !bytes.Equal(ico[22:], png) {
		t.Errorf("ico header = % x", ico[:22])
	}
	if size := binary.LittleEndian.Uint32(ico[14:18]); size != uint32(len(png)) {
		t.Errorf("size = %d", size)
	}
}

func TestShortcutIconFormats(t *testing.T) {
	png := testPNG(256, 256)
	icns, err := shortcutIcon(".icns", png)
	if err != nil {
		t.Fatal(err)
	}
	if string(icns[:4]) != "icns" || string(icns[8:12]) != "ic08" || !bytes.Equal(icns[16:], png) {
		t.Errorf("icns header = % x", icns[:16])
	}
	if total := binary.BigEndian.Uint32(icns[4:8]); total != uint32(len(icns)) {
		t.Errorf("icns length = %d, want %d", total, len(icns))
	}
	raw, err := shortcutIcon(".png", png)
	if err != nil || !bytes.Equal(raw, png) {
		t.Errorf("png icon = %v, %v", raw, err)
	}
}

func TestLaunchQueue(t *testing.T) {
	f := newFixture(t)
	if key, ok := LaunchArg([]string{"--launch", "dev1/files"}); !ok || key != "dev1/files" {
		t.Errorf("LaunchArg = %q, %v", key, ok)
	}
	if _, ok := LaunchArg([]string{"--launch"}); ok {
		t.Error("--launch without a key was taken")
	}
	QueueLaunch(f.app, "dev1/files")
	QueueLaunch(f.app, "../../etc")
	got, err := f.app.TakeLaunches()
	if err != nil || len(got) != 2 || got[0] != (Launch{Key: "dev1/files"}) || got[1].Key != "" || got[1].Error == "" {
		t.Errorf("launches = %+v", got)
	}
	if again, _ := f.app.TakeLaunches(); len(again) != 0 {
		t.Errorf("taken twice: %+v", again)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) != 2 {
		t.Errorf("events = %v", f.events)
	}
}
