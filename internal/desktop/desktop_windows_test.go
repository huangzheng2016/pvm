//go:build windows

package desktop

import (
	"slices"
	"testing"
)

func TestExplorerLine(t *testing.T) {
	if got, want := explorerLine(`C:\Windows\explorer.exe`, `C:\work\a,b`), `"C:\Windows\explorer.exe" "C:\work\a,b"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestTerminalArgv(t *testing.T) {
	got := terminalArgv(`C:\wt.exe`, `C:\src\a;calc`, []string{`C:\pvm\pvm.exe`, "ssh", "dev1", "echo a;b"})
	want := []string{`C:\wt.exe`, "-d", `C:\src\a\;calc`, `C:\pvm\pvm.exe`, "ssh", "dev1", `echo a\;b`}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := terminalArgv("wt.exe", "", []string{"pvm", "ssh"}); !slices.Equal(got, []string{"wt.exe", "pvm", "ssh"}) {
		t.Fatalf("got %q", got)
	}
}

func TestCommandLine(t *testing.T) {
	if got, want := commandLine("app", "dev1", "--", "say", `a "b" c`, ""), `pvm app dev1 -- say "a \"b\" c" ""`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("app", "dev1", "https://example.com/?a=1&b=2"), `pvm app dev1 "https://example.com/?a=1&b=2"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("workspace", "create", "proj", "dev1", "--path", `C:\R&D\proj`), `pvm workspace create proj dev1 --path "C:\R&D\proj"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	// a backslash before the closing quote would make it a literal one
	if got, want := commandLine("workspace", "create", "w", "dev1", "--path", `C:\my dir\`, "-y"), `pvm workspace create w dev1 --path "C:\my dir\\" -y`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("x", `a\\"b c\`, `C:\dir\`), `pvm x "a\\\\\"b c\\" C:\dir\`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
