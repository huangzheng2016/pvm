package desktop

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeLinks keeps shortcut files as JSON-free text: the target and the
// arguments, one per line.
type fakeLinks struct{ dir string }

func (l fakeLinks) Folder(place string) (string, error) {
	return filepath.Join(l.dir, place), nil
}

func (l fakeLinks) Executable() (string, error) {
	return filepath.Join(l.dir, "app", "pvm-desktop.exe"), nil
}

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

// testPNG is the head of a PNG of w by h pixels, enough for pngICO.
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
	path := filepath.Join(links.dir, PlaceStart, startFolder, "Claude Desktop (dev1).lnk")
	l, err := links.Read(path)
	if err != nil || l.Args != `--launch "dev1/claude-desktop"` || !strings.HasSuffix(l.Target, "pvm-desktop.exe") {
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
	// a new icon gets a new file name, as Explorer caches icons by name
	if err := f.app.AddShortcut("dev1/claude-desktop", "Claude (dev1)", PlaceStart, base64.StdEncoding.EncodeToString(testPNG(128, 128))); err != nil {
		t.Fatal(err)
	}
	if now := icons(); len(now) != 1 || now[0] == first[0] {
		t.Errorf("icons after a new icon = %v, before %v", now, first)
	}
	if err := f.app.RemoveShortcut("dev1/claude-desktop", PlaceStart); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(links.dir, PlaceStart, startFolder)); !os.IsNotExist(err) {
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
	mine := filepath.Join(desk, "Files (dev1).lnk")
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
	made := filepath.Join(desk, "Files of dev1.lnk")
	if err := links.Write(made, Link{Target: `C:\Windows\notepad.exe`}); err != nil {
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
	os.Remove(filepath.Join(desk, "Files (dev1) 2.lnk"))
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

func TestPngICO(t *testing.T) {
	png := testPNG(256, 256)
	ico, err := pngICO(png)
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
