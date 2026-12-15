//go:build desktop && darwin

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/huangzheng2016/pvm/internal/desktop"
	"github.com/huangzheng2016/pvm/internal/fsutil"
)

// links writes .command launchers on the Desktop and lightweight wrapper
// .app bundles in ~/Applications/PVM apps.
type links struct{}

var _ desktop.LinkSystem = links{}

func (links) Folder(place string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch place {
	case desktop.PlaceDesktop:
		return filepath.Join(home, "Desktop"), nil
	case desktop.PlaceStart:
		return filepath.Join(home, "Applications", "PVM apps"), nil
	}
	return "", fmt.Errorf("invalid place %q", place)
}

func (links) FileName(place, base, _ string) string {
	if place == desktop.PlaceStart {
		return base + ".app"
	}
	return base + ".command"
}

func (links) IconExt() string { return ".icns" }

func (links) Executable() (string, error) { return os.Executable() }

func (links) Owns(_ string, l desktop.Link, args string) bool {
	base := filepath.Base(l.Target)
	return (base == "pvm-desktop" || strings.HasSuffix(l.Target, ".app")) && l.Args == args
}

func (links) Remove(path string) error {
	if strings.HasSuffix(path, ".app") {
		return os.RemoveAll(path)
	}
	return os.Remove(path)
}

// appBundle returns the .app enclosing exe, or "" in development builds.
func appBundle(exe string) string {
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		bundle := filepath.Dir(filepath.Dir(dir))
		if strings.HasSuffix(bundle, ".app") {
			return bundle
		}
	}
	return ""
}

func launcherScript(exe, args string) string {
	// Run the binary directly rather than `open -a --args`: LaunchServices
	// drops --args when the app is already running, whereas the binary's
	// single-instance lock forwards the launch request to the open window.
	return "#!/bin/sh\nexec " + shellQuote(exe) + " " + args + "\n"
}

func (links) Write(path string, l desktop.Link) error {
	if !strings.HasSuffix(path, ".app") {
		// Background the process so double-clicking a .command does not
		// leave a Terminal window open behind PVM Desktop.
		script := "#!/bin/sh\n" + shellQuote(l.Target) + " " + l.Args + " >/dev/null 2>&1 &\n"
		return fsutil.AtomicWrite(path, []byte(script), 0o755)
	}
	name := strings.TrimSuffix(filepath.Base(path), ".app")
	icon, err := os.ReadFile(l.Icon)
	if err != nil {
		return err
	}
	if bytes.HasPrefix(icon, []byte("\x89PNG\r\n\x1a\n")) && len(icon) >= 24 {
		icon = wrapPNGICNS(icon)
	}
	_ = os.RemoveAll(path)
	for _, dir := range []string{"Contents/MacOS", "Contents/Resources"} {
		if err := os.MkdirAll(filepath.Join(path, dir), 0o755); err != nil {
			return err
		}
	}
	sum := sha256.Sum256([]byte(l.Target + "\x00" + l.Args))
	plist := wrapperPlist(name, "com.huangzheng2016.pvm.shortcut."+hex.EncodeToString(sum[:8]))
	if err := fsutil.AtomicWrite(filepath.Join(path, "Contents", "Info.plist"), plist, 0o644); err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(filepath.Join(path, "Contents", "Resources", "icon.icns"), icon, 0o644); err != nil {
		return err
	}
	return fsutil.AtomicWrite(filepath.Join(path, "Contents", "MacOS", name), []byte(launcherScript(l.Target, l.Args)), 0o755)
}

func (links) Read(path string) (desktop.Link, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return desktop.Link{}, err
	}
	scriptPath := path
	if fi.IsDir() {
		entries, err := os.ReadDir(filepath.Join(path, "Contents", "MacOS"))
		if err != nil {
			return desktop.Link{}, err
		}
		if len(entries) != 1 {
			return desktop.Link{}, fmt.Errorf("%s: unexpected wrapper bundle", path)
		}
		scriptPath = filepath.Join(path, "Contents", "MacOS", entries[0].Name())
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		return desktop.Link{}, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSuffix(line, " >/dev/null 2>&1 &")
		line = strings.TrimPrefix(line, "exec ")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		words, err := shellSplit(line)
		if err != nil || len(words) == 0 {
			return desktop.Link{}, fmt.Errorf("%s: unreadable launcher", path)
		}
		return desktop.Link{Target: words[0], Args: formatLaunchArgs(words[1:])}, nil
	}
	return desktop.Link{}, fmt.Errorf("%s: no exec line", path)
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func wrapperPlist(name, bundleID string) []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>%s</string>
	<key>CFBundleDisplayName</key>
	<string>%s</string>
	<key>CFBundleExecutable</key>
	<string>%s</string>
	<key>CFBundleIdentifier</key>
	<string>%s</string>
	<key>CFBundleIconFile</key>
	<string>icon</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>1.0</string>
	<key>LSMinimumSystemVersion</key>
	<string>11.0</string>
</dict>
</plist>
`, xmlEscape(name), xmlEscape(name), xmlEscape(name), xmlEscape(bundleID)))
}

// wrapPNGICNS wraps PNG data in an icns chunk when an icon is a raw PNG.
func wrapPNGICNS(png []byte) []byte {
	w := binary.BigEndian.Uint32(png[16:20])
	kind := "ic08"
	switch w {
	case 16:
		kind = "icp4"
	case 32:
		kind = "icp5"
	case 64:
		kind = "icp6"
	case 128:
		kind = "ic07"
	}
	var b bytes.Buffer
	b.WriteString("icns")
	binary.Write(&b, binary.BigEndian, uint32(16+len(png)))
	b.WriteString(kind)
	binary.Write(&b, binary.BigEndian, uint32(8+len(png)))
	b.Write(png)
	return b.Bytes()
}
