//go:build desktop && linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/desktop"
	"github.com/huangzheng2016/pvm/internal/fsutil"
)

// links writes freedesktop .desktop launchers.
type links struct{}

var _ desktop.LinkSystem = links{}

func (links) Folder(place string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch place {
	case desktop.PlaceDesktop:
		return xdgDesktopDir(home, os.Getenv), nil
	case desktop.PlaceStart:
		if data := os.Getenv("XDG_DATA_HOME"); data != "" {
			return filepath.Join(data, "applications", "pvm-apps"), nil
		}
		return filepath.Join(home, ".local", "share", "applications", "pvm-apps"), nil
	}
	return "", fmt.Errorf("invalid place %q", place)
}

func (links) FileName(place, base, key string) string {
	if place == desktop.PlaceStart {
		return desktopFileID(key) + ".desktop"
	}
	return base + ".desktop"
}

func (links) IconExt() string { return ".png" }

func (links) Executable() (string, error) { return os.Executable() }

func (links) Owns(_ string, l desktop.Link, args string) bool {
	return filepath.Base(l.Target) == "pvm-desktop" && l.Args == args
}

func (links) Remove(path string) error { return os.Remove(path) }

// xdgDesktopDir reads XDG_DESKTOP_DIR from user-dirs.dirs, defaulting to ~/Desktop.
func xdgDesktopDir(home string, getenv func(string) string) string {
	cfg := getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	raw, err := os.ReadFile(filepath.Join(cfg, "user-dirs.dirs"))
	if err != nil {
		return filepath.Join(home, "Desktop")
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		_, v, ok := strings.Cut(line, "XDG_DESKTOP_DIR=")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		v = strings.ReplaceAll(v, "${HOME}", home)
		v = strings.ReplaceAll(v, "$HOME", home)
		if filepath.IsAbs(v) {
			return v
		}
	}
	return filepath.Join(home, "Desktop")
}

// desktopFileID builds a stable, collision-free .desktop file name for key.
func desktopFileID(key string) string {
	sum := sha256.Sum256([]byte(key))
	slug := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '/', r == ':', r == ' ', r == '-', r == '_':
			return '-'
		default:
			return -1
		}
	}, key)
	slug = strings.Trim(slug, "-")
	if len(slug) > 48 {
		slug = slug[:48]
	}
	if slug == "" {
		slug = "app"
	}
	return "pvm-" + slug + "-" + hex.EncodeToString(sum[:4])
}

func desktopEntry(name, comment, icon, workDir, target, args string) ([]byte, error) {
	words, err := shellSplit(args)
	if err != nil {
		return nil, err
	}
	execParts := make([]string, 0, len(words)+1)
	execParts = append(execParts, desktopEntryQuote(target))
	for _, w := range words {
		execParts = append(execParts, desktopEntryQuote(w))
	}
	var b strings.Builder
	b.WriteString("[Desktop Entry]\n")
	b.WriteString("Type=Application\n")
	b.WriteString("Version=1.0\n")
	b.WriteString("Name=" + escapeDesktopValue(name) + "\n")
	if comment != "" {
		b.WriteString("Comment=" + escapeDesktopValue(comment) + "\n")
	}
	b.WriteString("Exec=" + strings.Join(execParts, " ") + "\n")
	if icon != "" {
		b.WriteString("Icon=" + icon + "\n")
	}
	if workDir != "" {
		b.WriteString("Path=" + workDir + "\n")
	}
	b.WriteString("Terminal=false\n")
	b.WriteString("Categories=Development;Utility;\n")
	b.WriteString("StartupWMClass=pvm-desktop\n")
	return []byte(b.String()), nil
}

func (links) Write(path string, l desktop.Link) error {
	name := l.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), ".desktop")
	}
	data, err := desktopEntry(name, l.Description, l.Icon, l.WorkDir, l.Target, l.Args)
	if err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(path, data, 0o755); err != nil {
		return err
	}
	// GNOME asks before running an untrusted desktop launcher; mark ours trusted.
	if gio, err := exec.LookPath("gio"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, gio, "set", path, "metadata::trusted", "true").Run()
	}
	return nil
}

func parseDesktopEntry(raw string) map[string]string {
	props := map[string]string{}
	inGroup := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inGroup = line == "[Desktop Entry]"
			continue
		}
		if !inGroup {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			props[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return props
}

func (links) Read(path string) (desktop.Link, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return desktop.Link{}, err
	}
	props := parseDesktopEntry(string(raw))
	if len(props) == 0 {
		return desktop.Link{}, nil
	}
	words, err := desktopEntrySplit(props["Exec"])
	if err != nil || len(words) == 0 {
		return desktop.Link{}, fmt.Errorf("%s: unreadable Exec", path)
	}
	return desktop.Link{
		Target:      words[0],
		Args:        formatLaunchArgs(words[1:]),
		Icon:        props["Icon"],
		WorkDir:     props["Path"],
		Description: unescapeDesktopValue(props["Comment"]),
	}, nil
}
