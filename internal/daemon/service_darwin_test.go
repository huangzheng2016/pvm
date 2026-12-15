//go:build darwin

package daemon

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestServiceDarwinPlistEscapesAndSetsPath(t *testing.T) {
	exe := `/Applications/pvm & co/bin/"pvm"`
	logPath := `/Users/a & b/.pvm/<daemon>.log`
	pathEnv := servicePathEnv("/Users/a & b", "/opt/homebrew/bin")
	def := launchdPlist(exe, logPath, logPath, pathEnv, "")
	var v any
	if err := xml.Unmarshal([]byte(def), &v); err != nil {
		t.Fatalf("plist is not valid XML: %v\n%s", err, def)
	}
	gotExe, gotOut, gotErr, gotPath := parseLaunchdPlist(def)
	if gotExe != exe || gotOut != logPath || gotErr != logPath || gotPath != pathEnv {
		t.Fatalf("roundtrip = %q %q %q %q", gotExe, gotOut, gotErr, gotPath)
	}
	if !strings.Contains(pathEnv, "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin") {
		t.Fatalf("PATH missing homebrew and system dirs: %q", pathEnv)
	}
	if serviceState(def) != ServiceCurrent {
		t.Fatal("plist with --at-login must be ServiceCurrent")
	}
}

func TestServiceDarwinPlistIncludesPVMHome(t *testing.T) {
	plistEnv := func(def string) map[string]string {
		out := map[string]string{}
		dec := xml.NewDecoder(strings.NewReader(def))
		for {
			tok, err := dec.Token()
			if err != nil {
				return out
			}
			if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "dict" {
				for k, v := range readPlistValue(dec, se).dict["EnvironmentVariables"].dict {
					out[k] = v.str
				}
				return out
			}
		}
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PVM_HOME", "")
	if got, err := servicePVMHomeEnv(); err != nil || got != "" {
		t.Fatalf("unset PVM_HOME = %q, %v", got, err)
	}
	if env := plistEnv(launchdPlist("/bin/pvm", "/tmp/o", "/tmp/e", "/usr/bin", "")); env["PVM_HOME"] != "" {
		t.Fatalf("unset PVM_HOME leaked into plist: %v", env)
	}

	t.Setenv("PVM_HOME", "~/pvm & state <dev>")
	want := filepath.Join(home, "pvm & state <dev>")
	pvmHome, err := servicePVMHomeEnv()
	if err != nil || pvmHome != want {
		t.Fatalf("servicePVMHomeEnv = %q, %v; want %q", pvmHome, err, want)
	}
	def := launchdPlist("/bin/pvm", "/tmp/o", "/tmp/e", "/usr/bin", pvmHome)
	if env := plistEnv(def); env["PVM_HOME"] != want || env["PATH"] != "/usr/bin" {
		t.Fatalf("plist env = %v, want PVM_HOME=%q", env, want)
	}
}

func TestServiceDarwinRefreshLoginService(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PVM_HOME", "")
	p := paths.New(t.TempDir())
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	plistPath := filepath.Join(dir, launchdLabel+".plist")

	if done, err := RefreshLoginService(p); err != nil || done {
		t.Fatalf("missing plist: done=%v err=%v", done, err)
	}
	if st, err := ServiceAtLogin(p); err != nil || st != ServiceNone {
		t.Fatalf("missing plist state=%s err=%v", st, err)
	}

	oldExe := "/opt/pvm old/bin/pvm"
	old := strings.Replace(launchdPlist(oldExe, "/tmp/old.log", "/tmp/old.log", "", ""), `<string>--at-login</string>`, "", 1)
	if err := os.WriteFile(plistPath, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err := ServiceAtLogin(p); err != nil || st != ServiceOld {
		t.Fatalf("old plist state=%s err=%v", st, err)
	}
	done, err := RefreshLoginService(p)
	if err != nil || !done {
		t.Fatalf("refresh old plist: done=%v err=%v", done, err)
	}
	b, _ := os.ReadFile(plistPath)
	if st := serviceState(string(b)); st != ServiceCurrent {
		t.Fatalf("after refresh state=%s\n%s", st, b)
	}
	exe, outPath, _, pathEnv := parseLaunchdPlist(string(b))
	if exe != oldExe || outPath != "/tmp/old.log" || !strings.Contains(pathEnv, "/opt/homebrew/bin") {
		t.Fatalf("refreshed exe=%q out=%q PATH=%q", exe, outPath, pathEnv)
	}
	if done, err := RefreshLoginService(p); err != nil || done {
		t.Fatalf("current plist must not be rewritten again: done=%v err=%v", done, err)
	}

	// A daemon of a custom PVM_HOME leaves the login agent alone.
	os.WriteFile(plistPath, []byte(old), 0o644)
	t.Setenv("PVM_HOME", t.TempDir())
	if done, err := RefreshLoginService(p); err != nil || done {
		t.Fatalf("custom PVM_HOME: done=%v err=%v", done, err)
	}
	after, _ := os.ReadFile(plistPath)
	if string(after) != old {
		t.Fatal("custom PVM_HOME refresh rewrote the login agent")
	}
}
