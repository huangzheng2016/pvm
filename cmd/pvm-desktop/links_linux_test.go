//go:build desktop && linux

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/huangzheng2016/pvm/internal/desktop"
)

func TestLinuxDesktopEntry(t *testing.T) {
	dir := t.TempDir()
	icon := filepath.Join(dir, "icon.png")
	os.WriteFile(icon, testPNGBytes(64), 0o600)
	path := filepath.Join(dir, "pvm-dev1-files.desktop")
	args := formatLaunchArgs([]string{"--launch", "dev1/files"})
	l := desktop.Link{Name: "Files (dev1)", Target: "/usr/local/bin/pvm-desktop", Args: args, Icon: icon, WorkDir: "/usr/local/bin", Description: "Open Files"}
	if err := (links{}).Write(path, l); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("stat = %v, %v", fi, err)
	}
	got, err := (links{}).Read(path)
	if err != nil || got.Icon != icon || got.Description != "Open Files" || !(links{}).Owns(path, got, args) {
		t.Fatalf("read = %+v, %v", got, err)
	}
	if a, b := desktopFileID("dev1/cmd:a/b"), desktopFileID("dev1/cmd:a:b"); a == b {
		t.Errorf("desktopFileID collided: %q", a)
	}
}

func TestXDGDesktopDir(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".config")
	os.MkdirAll(cfg, 0o755)
	noEnv := func(string) string { return "" }
	if got := xdgDesktopDir(home, noEnv); got != filepath.Join(home, "Desktop") {
		t.Errorf("default = %q", got)
	}
	os.WriteFile(filepath.Join(cfg, "user-dirs.dirs"), []byte("XDG_DESKTOP_DIR=\"$HOME/Work/Desktop\"\n"), 0o644)
	if got := xdgDesktopDir(home, noEnv); got != filepath.Join(home, "Work", "Desktop") {
		t.Errorf("user-dirs = %q", got)
	}
}
