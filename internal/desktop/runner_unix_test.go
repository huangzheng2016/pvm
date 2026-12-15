//go:build !windows

package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCommandLinePOSIX(t *testing.T) {
	if got, want := commandLine("app", "dev1", "--", "say", `a 'b' c`, ""), `pvm app dev1 -- say 'a '\''b'\'' c' ''`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("app", "dev1", "https://example.com/?a=1&b=2"), `pvm app dev1 'https://example.com/?a=1&b=2'`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("start", "dev1"), `pvm start dev1`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := commandLine("app", "dev1", "--", "echo", "$(id)", "`id`", "$HOME", `a\b`), `pvm app dev1 -- echo '$(id)' '`+"`id`"+`' '$HOME' 'a\b'`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}

	// Every rendered argument must reach a POSIX shell verbatim.
	argv := []string{"app", "dev1", "--", "a b", "it's", "$(id)", "$HOME", "", "https://example.com/?a=1&b=2", `back\slash`}
	line := strings.TrimPrefix(commandLine(argv...), "pvm ")
	words, err := shellSplit(line)
	if err != nil || !reflect.DeepEqual(words, argv) {
		t.Fatalf("shellSplit(%s) = %q, %v; want %q", line, words, err, argv)
	}
	out, err := exec.Command("/bin/sh", "-c", "printf '%s\\n' "+line).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if !reflect.DeepEqual(got, argv) {
		t.Fatalf("/bin/sh received %q, want %q", got, argv)
	}
}

func TestPvmRunnerEnvironment(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "pvm")
	body := "#!/bin/sh\nprintf 'HOME=%s\\nPATH=%s\\nSOCK=%s\\nBACKEND=%s\\n' \"$PVM_HOME\" \"$PATH\" \"$SSH_AUTH_SOCK\" \"$PVM_BACKEND\"\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "pvm-home")
	r := pvmRunner{
		home: home,
		env: func() []string {
			return []string{"PATH=/opt/homebrew/bin:/usr/bin", "SSH_AUTH_SOCK=/tmp/ssh-agent.sock", "PVM_HOME=/wrong"}
		},
		find: func() (string, error) { return script, nil },
	}
	var lines []string
	code, err := r.run(command{argv: []string{"ls"}, env: []string{"PVM_BACKEND=native"}}, func(s string) {
		lines = append(lines, s)
	})
	if err != nil || code != 0 {
		t.Fatalf("code %d, err %v", code, err)
	}
	want := []string{
		"HOME=" + home,
		"PATH=/opt/homebrew/bin:/usr/bin",
		"SOCK=/tmp/ssh-agent.sock",
		"BACKEND=native",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
}
