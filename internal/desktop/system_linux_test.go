//go:build linux

package desktop

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAutostartEntryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pvm-desktop.desktop")
	if on, err := readAutostartEntry(path); err != nil || on {
		t.Fatalf("missing entry: %v, %v", on, err)
	}
	entry := autostartEntry("/opt/pvm $HOME/PVM Desktop")
	if !strings.Contains(entry, `Exec="/opt/pvm \$HOME/PVM Desktop"`) {
		t.Fatalf("Exec not escaped: %s", entry)
	}
	if err := os.WriteFile(path, []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}
	if on, err := readAutostartEntry(path); err != nil || !on {
		t.Fatalf("written entry: %v, %v", on, err)
	}
	for _, extra := range []string{"Hidden=true\n", "X-GNOME-Autostart-enabled=false\n"} {
		os.WriteFile(path, []byte(entry+extra), 0o644)
		if on, err := readAutostartEntry(path); err != nil || on {
			t.Fatalf("disabled entry (%s): %v, %v", extra, on, err)
		}
	}
}

func TestLinuxTerminalArgs(t *testing.T) {
	argv := []string{"/usr/local/bin/pvm", "ssh", "dev1"}
	for _, tc := range []struct {
		term string
		want []string
	}{
		{"xdg-terminal-exec", []string{"/usr/local/bin/pvm", "ssh", "dev1"}},
		{"ptyxis", []string{"--new-window", "--working-directory=/home/dev", "--", "/usr/local/bin/pvm", "ssh", "dev1"}},
		{"kgx", []string{"--working-directory=/home/dev", "--", "/usr/local/bin/pvm", "ssh", "dev1"}},
		{"gnome-terminal", []string{"--working-directory=/home/dev", "--", "/usr/local/bin/pvm", "ssh", "dev1"}},
		{"konsole", []string{"--workdir", "/home/dev", "-e", "/usr/local/bin/pvm", "ssh", "dev1"}},
		{"xfce4-terminal", []string{"--working-directory=/home/dev", "-x", "/usr/local/bin/pvm", "ssh", "dev1"}},
		{"xterm", []string{"-e", "/usr/local/bin/pvm", "ssh", "dev1"}},
		{"alacritty", []string{"-e", "/usr/local/bin/pvm", "ssh", "dev1"}},
	} {
		if got := terminalArgs(tc.term, "/home/dev", argv); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.term, got, tc.want)
		}
	}
}
