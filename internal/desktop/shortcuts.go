package desktop

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/fsutil"
)

// Shortcuts open one program of one VM from outside the window: a
// Windows shortcut runs pvm-desktop.exe --launch <key>, which hands the
// key to the running app, or starts it minimised. The app keeps a record
// of what it made, so it removes only its own files.

// Places a shortcut can go.
const (
	PlaceDesktop = "desktop"
	PlaceStart   = "start" // the Start menu, in a folder of its own
)

// LaunchFlag is the argument a shortcut passes before its key.
const LaunchFlag = "--launch"

// Link is a Windows shortcut file as the app writes and reads it.
type Link struct {
	Target      string
	Args        string
	Icon        string
	WorkDir     string
	Description string
}

// LinkSystem writes and reads shortcut files and finds where they go; on
// Windows through the shell, elsewhere not at all.
type LinkSystem interface {
	// Folder returns the folder of a place, PlaceDesktop or PlaceStart.
	Folder(place string) (string, error)
	Write(path string, l Link) error
	Read(path string) (Link, error)
	// Executable is the pvm-desktop.exe a shortcut runs.
	Executable() (string, error)
}

// Shortcut is one shortcut the app made.
type Shortcut struct {
	Key   string `json:"key"`
	Place string `json:"place"`
	// Missing is true when the file is gone, as when the user deleted it.
	Missing bool `json:"missing"`
}

type shortcutRecord struct {
	Key   string `json:"key"`
	Place string `json:"place"`
	Path  string `json:"path"`
	Icon  string `json:"icon"`
	Args  string `json:"args"`
}

// Launch is what a shortcut asked for, taken by the page once.
type Launch struct {
	Key   string `json:"key"`
	Error string `json:"error"`
}

// shortcutIconLimit bounds the PNG the page draws for a shortcut.
const shortcutIconLimit = 1 << 20

// startFolder is the Start menu folder the shortcuts go in.
const startFolder = "PVM apps"

// checkAppKey checks a key as the app menu makes it: <vm>/files,
// <vm>/<catalog id> or <vm>/cmd:<command>.
func checkAppKey(key string) error {
	vm, rest, ok := strings.Cut(key, "/")
	if !ok {
		return fmt.Errorf("invalid program %q", key)
	}
	if err := checkVM(vm); err != nil {
		return err
	}
	if command, ok := strings.CutPrefix(rest, "cmd:"); ok {
		if strings.TrimSpace(command) == "" || len(command) > 1024 || strings.ContainsFunc(command, unicode.IsControl) {
			return fmt.Errorf("invalid command in %q", key)
		}
		return nil
	}
	if rest != "files" && !apps.ValidID(rest) {
		return fmt.Errorf("invalid program %q", key)
	}
	return nil
}

// LaunchArg finds --launch <key> among a process's arguments.
func LaunchArg(args []string) (string, bool) {
	for i, a := range args {
		if a == LaunchFlag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

// QueueLaunch keeps what a shortcut asked for and tells the page. It is a
// function, not a method, so the page cannot call it.
func QueueLaunch(a *App, key string) {
	l := Launch{Key: key}
	if err := checkAppKey(key); err != nil {
		l = Launch{Error: err.Error()}
	}
	a.launchMu.Lock()
	a.launches = append(a.launches, l)
	a.launchMu.Unlock()
	if a.emit != nil {
		a.emit("launch", nil)
	}
}

// TakeLaunches returns what shortcuts asked for since the last call.
func (a *App) TakeLaunches() ([]Launch, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	out := a.launches
	a.launches = nil
	if out == nil {
		out = []Launch{}
	}
	return out, nil
}

func (a *App) shortcutsFile() string { return filepath.Join(a.p.Home, "desktop", "shortcuts.json") }

func (a *App) loadShortcuts() ([]shortcutRecord, error) {
	raw, err := os.ReadFile(a.shortcutsFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []shortcutRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", a.shortcutsFile(), err)
	}
	return list, nil
}

func (a *App) saveShortcuts(list []shortcutRecord) error {
	if err := os.MkdirAll(filepath.Dir(a.shortcutsFile()), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(a.shortcutsFile(), raw, 0o600)
}

// Shortcuts lists the shortcuts the app made.
func (a *App) Shortcuts() ([]Shortcut, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	a.shortcutMu.Lock()
	defer a.shortcutMu.Unlock()
	list, err := a.loadShortcuts()
	if err != nil {
		return nil, err
	}
	out := []Shortcut{}
	for _, r := range list {
		_, err := os.Stat(r.Path)
		out = append(out, Shortcut{Key: r.Key, Place: r.Place, Missing: errors.Is(err, os.ErrNotExist)})
	}
	return out, nil
}

// AddShortcut makes a shortcut named name that opens the program key, on
// the desktop or in the Start menu, with icon, a PNG of at most 256 by 256
// pixels in base64, which the page draws from the tile. A file of the same
// name that the app did not make is never replaced.
func (a *App) AddShortcut(key, name, place, icon string) error {
	if err := a.native(); err != nil {
		return err
	}
	if err := checkAppKey(key); err != nil {
		return err
	}
	if place != PlaceDesktop && place != PlaceStart {
		return fmt.Errorf("invalid place %q", place)
	}
	file := linkName(name)
	if file == "" {
		return fmt.Errorf("invalid shortcut name %q", name)
	}
	png, err := base64.StdEncoding.DecodeString(icon)
	if err != nil {
		return fmt.Errorf("shortcut icon: %w", err)
	}
	ico, err := pngICO(png)
	if err != nil {
		return err
	}
	if a.links == nil {
		return errors.New("shortcuts are made only on Windows")
	}
	folder, err := a.links.Folder(place)
	if err != nil {
		return err
	}
	if place == PlaceStart {
		folder = filepath.Join(folder, startFolder)
	}
	exe, err := a.links.Executable()
	if err != nil {
		return err
	}

	a.shortcutMu.Lock()
	defer a.shortcutMu.Unlock()
	list, err := a.loadShortcuts()
	if err != nil {
		return err
	}
	path := filepath.Join(folder, file)
	for _, r := range list {
		if r.Path == path && (r.Key != key || r.Place != place) {
			return fmt.Errorf("a shortcut named %q already opens another program; give this one another name", file)
		}
	}
	mine := -1
	for i, r := range list {
		if r.Key == key && r.Place == place {
			mine = i
		}
	}
	if _, err := os.Stat(path); err == nil && (mine < 0 || list[mine].Path != path) {
		return fmt.Errorf("%s already exists and PVM Desktop did not make it; it is left as it is", path)
	}

	// Explorer caches icons by file name, so a changed icon gets a new name
	sum := sha256.Sum256([]byte(place + "\x00" + key))
	art := sha256.Sum256(ico)
	iconPath := filepath.Join(a.p.Home, "desktop", "shortcut-icons", hex.EncodeToString(sum[:8])+"-"+hex.EncodeToString(art[:6])+".ico")
	if err := os.MkdirAll(filepath.Dir(iconPath), 0o700); err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(iconPath, ico, 0o600); err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	args := LaunchFlag + " " + quoteArg(key)
	link := Link{Target: exe, Args: args, Icon: iconPath, WorkDir: filepath.Dir(exe), Description: "Open " + name + " with PVM Desktop"}
	if err := a.links.Write(path, link); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	rec := shortcutRecord{Key: key, Place: place, Path: path, Icon: iconPath, Args: args}
	if mine >= 0 {
		old := list[mine]
		list[mine] = rec
		if old.Icon == iconPath {
			old.Icon = "" // the new shortcut uses it
		}
		switch {
		case old.Path != path:
			// a rename leaves the old file, which is still the app's own
			a.removeLink(old)
		case old.Icon != "":
			os.Remove(old.Icon)
		}
	} else {
		list = append(list, rec)
	}
	return a.saveShortcuts(list)
}

// RemoveShortcut removes the shortcut the app made for key at place. A
// file the user changed since, so that it opens something else, is left
// in place and only forgotten.
func (a *App) RemoveShortcut(key, place string) error {
	if err := a.native(); err != nil {
		return err
	}
	a.shortcutMu.Lock()
	defer a.shortcutMu.Unlock()
	list, err := a.loadShortcuts()
	if err != nil {
		return err
	}
	kept := list[:0:0]
	found := false
	var problem error
	for _, r := range list {
		if r.Key != key || r.Place != place {
			kept = append(kept, r)
			continue
		}
		found = true
		problem = a.removeLink(r)
	}
	if !found {
		return fmt.Errorf("PVM Desktop made no such shortcut")
	}
	if err := a.saveShortcuts(kept); err != nil {
		return err
	}
	return problem
}

// removeLink deletes a recorded shortcut file if it still runs this app
// with the recorded key, its icon, and the Start menu folder once empty.
func (a *App) removeLink(r shortcutRecord) error {
	defer os.Remove(r.Icon)
	if a.links == nil {
		return nil
	}
	l, err := a.links.Read(r.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", r.Path, err)
	}
	if !strings.EqualFold(filepath.Base(l.Target), "pvm-desktop.exe") || l.Args != r.Args {
		return fmt.Errorf("%s was changed since PVM Desktop made it, so it is left in place", r.Path)
	}
	if err := os.Remove(r.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if r.Place == PlaceStart {
		// only removes an empty folder
		_ = os.Remove(filepath.Dir(r.Path))
	}
	return nil
}

// linkName is the file name of a shortcut: the name without the
// characters Windows refuses in file names, and .lnk.
func linkName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`\/:*?"<>|`, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ".")
	if name == "" || len(name) > 120 {
		return ""
	}
	return name + ".lnk"
}

// pngICO wraps a PNG in an icon file: Windows reads a PNG entry for any
// size up to 256 pixels.
func pngICO(png []byte) ([]byte, error) {
	if len(png) > shortcutIconLimit || len(png) < 24 || !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) || string(png[12:16]) != "IHDR" {
		return nil, errors.New("the shortcut icon is not a PNG")
	}
	w, h := binary.BigEndian.Uint32(png[16:20]), binary.BigEndian.Uint32(png[20:24])
	if w == 0 || h == 0 || w > 256 || h > 256 {
		return nil, fmt.Errorf("the shortcut icon is %dx%d; at most 256x256", w, h)
	}
	var b bytes.Buffer
	// ICONDIR: reserved, type 1 (icon), one image
	binary.Write(&b, binary.LittleEndian, [3]uint16{0, 1, 1})
	// ICONDIRENTRY: 256 is written as 0
	b.Write([]byte{byte(w), byte(h), 0, 0})
	binary.Write(&b, binary.LittleEndian, [2]uint16{1, 32})
	binary.Write(&b, binary.LittleEndian, [2]uint32{uint32(len(png)), 6 + 16})
	b.Write(png)
	return b.Bytes(), nil
}
