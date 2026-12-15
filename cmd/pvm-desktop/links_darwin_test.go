//go:build desktop && darwin

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/desktop"
)

func TestDarwinDesktopCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Files (dev1).command")
	exe := "/Applications/PVM Desktop.app/Contents/MacOS/pvm-desktop"
	args := formatLaunchArgs([]string{"--launch", "dev1/files"})
	l := desktop.Link{Name: "Files (dev1)", Target: exe, Args: args}
	if err := (links{}).Write(path, l); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "#!/bin/sh\n'/Applications/PVM Desktop.app/Contents/MacOS/pvm-desktop' --launch 'dev1/files' >/dev/null 2>&1 &\n"
	if string(raw) != want {
		t.Fatalf(".command = %q, want %q", raw, want)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v", fi.Mode())
	}
	got, err := (links{}).Read(path)
	if err != nil || !(links{}).Owns(path, got, args) {
		t.Fatalf("read/owns = %+v, %v", got, err)
	}
	if err := (links{}).Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinWrapperApp(t *testing.T) {
	dir := t.TempDir()
	icon := filepath.Join(dir, "icon.icns")
	if err := os.WriteFile(icon, wrapPNGICNS(testPNGBytes(256)), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "Claude Desktop (dev1).app")
	args := formatLaunchArgs([]string{"--launch", "dev1/claude-desktop"})
	l := desktop.Link{Name: "Claude Desktop (dev1)", Target: "/usr/local/bin/pvm-desktop", Args: args, Icon: icon}
	if err := (links{}).Write(bundle, l); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"Contents/Info.plist", "Contents/MacOS/Claude Desktop (dev1)", "Contents/Resources/icon.icns"} {
		if _, err := os.Stat(filepath.Join(bundle, rel)); err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
	}
	icns, _ := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", "icon.icns"))
	if !bytes.HasPrefix(icns, []byte("icns")) {
		t.Errorf("icon is not icns: % x", icns[:8])
	}
	script, _ := os.ReadFile(filepath.Join(bundle, "Contents", "MacOS", "Claude Desktop (dev1)"))
	if !strings.Contains(string(script), "exec '/usr/local/bin/pvm-desktop' --launch 'dev1/claude-desktop'") {
		t.Errorf("wrapper script = %s", script)
	}
	got, err := (links{}).Read(bundle)
	if err != nil || !(links{}).Owns(bundle, got, args) {
		t.Fatalf("read/owns = %+v, %v", got, err)
	}
	if (links{}).Owns(bundle, desktop.Link{Target: "/usr/bin/other", Args: args}, args) {
		t.Error("another binary was treated as ours")
	}
	if err := (links{}).Remove(bundle); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bundle); !os.IsNotExist(err) {
		t.Errorf("bundle left: %v", err)
	}
}

func TestAppBundle(t *testing.T) {
	if got := appBundle("/Applications/PVM Desktop.app/Contents/MacOS/pvm-desktop"); got != "/Applications/PVM Desktop.app" {
		t.Errorf("appBundle = %q", got)
	}
	if got := appBundle("/usr/local/bin/pvm-desktop"); got != "" {
		t.Errorf("dev appBundle = %q, want empty", got)
	}
}
