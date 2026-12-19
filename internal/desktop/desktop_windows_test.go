//go:build windows

package desktop

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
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

func TestSetExplorerMenuPersistsChoice(t *testing.T) {
	base := fmt.Sprintf(`Software\pvm-test-%d`, time.Now().UnixNano())
	prevPrefs := pvmPrefsKey
	prevKeys := explorerMenuKeys
	pvmPrefsKey = base + `\prefs`
	explorerMenuKeys = []string{
		base + `\Directory\shell\pvm.workspace`,
		base + `\Background\shell\pvm.workspace`,
	}
	t.Cleanup(func() {
		for _, k := range explorerMenuKeys {
			_ = registry.DeleteKey(registry.CURRENT_USER, k+`\command`)
			_ = registry.DeleteKey(registry.CURRENT_USER, k)
		}
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Directory\shell`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Directory`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Background\shell`)
		_ = registry.DeleteKey(registry.CURRENT_USER, base+`\Background`)
		_ = registry.DeleteKey(registry.CURRENT_USER, pvmPrefsKey)
		_ = registry.DeleteKey(registry.CURRENT_USER, base)
		pvmPrefsKey = prevPrefs
		explorerMenuKeys = prevKeys
	})

	if err := setExplorerMenu(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if on, err := explorerMenu(); err != nil || !on {
		t.Fatalf("explorerMenu after enable = %v, %v", on, err)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, pvmPrefsKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open prefs key: %v", err)
	}
	got, _, err := k.GetStringValue(explorerMenuPrefValue)
	k.Close()
	if err != nil || got != "1" {
		t.Fatalf("pref after enable = %q, %v; want \"1\"", got, err)
	}

	if err := setExplorerMenu(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if on, err := explorerMenu(); err != nil || on {
		t.Fatalf("explorerMenu after disable = %v, %v", on, err)
	}
	k, err = registry.OpenKey(registry.CURRENT_USER, pvmPrefsKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open prefs key after disable: %v", err)
	}
	got, _, err = k.GetStringValue(explorerMenuPrefValue)
	k.Close()
	if err != nil || got != "0" {
		t.Fatalf("pref after disable = %q, %v; want \"0\"", got, err)
	}
}
