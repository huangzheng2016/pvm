//go:build desktop && windows

package main

import (
	"path/filepath"
	"testing"

	"github.com/huangzheng2016/pvm/internal/desktop"
)

func TestSetLinkAppID(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pvm-desktop.exe")
	path := filepath.Join(dir, "pvm Desktop.lnk")
	if err := (links{}).Write(path, desktop.Link{Target: exe, Icon: exe, WorkDir: dir}); err != nil {
		t.Fatal(err)
	}
	if id, err := linkAppID(path); err != nil || id != "" {
		t.Fatalf("new shortcut id = %q, %v", id, err)
	}
	for i := 0; i < 2; i++ {
		if err := setLinkAppID(path); err != nil {
			t.Fatal(err)
		}
		if id, err := linkAppID(path); err != nil || id != appID {
			t.Fatalf("id = %q, %v; want %q", id, err, appID)
		}
	}
	// the shortcut still opens the same program
	if l, err := (links{}).Read(path); err != nil || !samePath(l.Target, exe) {
		t.Fatalf("target = %q, %v", l.Target, err)
	}
}

func samePath(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }
