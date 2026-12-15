//go:build darwin

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchAgentPlistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, launchAgentLabel+".plist")
	if on, err := readLaunchAgent(path); err != nil || on {
		t.Fatalf("missing plist: %v, %v", on, err)
	}
	exe := `/Applications/PVM & "Co"/PVM Desktop.app/Contents/MacOS/pvm-desktop`
	data := launchAgentPlist(exe)
	if !strings.Contains(string(data), "&amp;") {
		t.Fatalf("plist did not escape XML: %s", data)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if on, err := readLaunchAgent(path); err != nil || !on {
		t.Fatalf("written plist: %v, %v", on, err)
	}
	props, err := parsePlistDict(data)
	if err != nil || props["ProgramArguments"] != exe || props["Label"] != launchAgentLabel || props["RunAtLoad"] != "true" {
		t.Fatalf("props = %+v, %v", props, err)
	}
	// RunAtLoad=false or another app's plist is not ours.
	off := strings.ReplaceAll(string(data), "<true/>", "<false/>")
	os.WriteFile(path, []byte(off), 0o644)
	if on, err := readLaunchAgent(path); err != nil || on {
		t.Fatalf("disabled plist: %v, %v", on, err)
	}
	os.WriteFile(path, []byte(strings.ReplaceAll(string(data), launchAgentLabel, "com.example.other")), 0o644)
	if on, err := readLaunchAgent(path); err != nil || on {
		t.Fatalf("other label: %v, %v", on, err)
	}
}

func TestDarwinTerminalScript(t *testing.T) {
	script := terminalScript("/Users/dev/my dir", []string{"/usr/local/bin/pvm", "ssh", "dev1"})
	want := "tell application \"Terminal\"\nactivate\ndo script \"cd '/Users/dev/my dir' && '/usr/local/bin/pvm' 'ssh' 'dev1'\"\nend tell"
	if script != want {
		t.Fatalf("script = %q, want %q", script, want)
	}
	quoted := terminalScript("/tmp/a\"b", []string{"/bin/pvm", "app", "dev1", "--", "echo \"hi\""})
	if !strings.Contains(quoted, `'/tmp/a\"b'`) && !strings.Contains(quoted, `\"`) {
		t.Fatalf("double quote not escaped for AppleScript: %s", quoted)
	}
}
