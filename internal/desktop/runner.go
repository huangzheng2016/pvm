package desktop

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/shellenv"
)

// command is one pvm invocation.
type command struct {
	ctx  context.Context
	argv []string
	dir  string
	env  []string // added to the app's environment
	json bool     // pass --json to receive structured progress.Event lines
}

// runner runs pvm and reports each output line. The error is for a
// command that could not run at all; a command that ran reports its exit
// code.
type runner interface {
	run(c command, line func(string)) (int, error)
}

// cliLocator finds the pvm binary; the fields are replaceable in tests.
type cliLocator struct {
	goos       string
	getenv     func(string) string
	executable func() (string, error)
	homeDir    func() (string, error)
	isExec     func(string) bool
	lookPath   func(string) (string, error)
}

func defaultCLILocator() cliLocator {
	return cliLocator{
		goos:       runtime.GOOS,
		getenv:     os.Getenv,
		executable: os.Executable,
		homeDir:    os.UserHomeDir,
		isExec:     executableFile,
		lookPath:   shellenv.LookPath,
	}
}

// pvmPath returns the absolute path of the pvm CLI.
func pvmPath() (string, error) {
	path, _, err := defaultCLILocator().find()
	return path, err
}

// find looks for the pvm binary in order: PVM_BINARY, next to the desktop
// executable (bundled), ~/.local/bin, the platform's install directories,
// and the login shell's PATH.
func (l cliLocator) find() (path string, bundled bool, err error) {
	name := "pvm"
	if l.goos == "windows" {
		name = "pvm.exe"
	}
	if env := strings.TrimSpace(l.getenv("PVM_BINARY")); env != "" && l.isExec(env) {
		full, err := filepath.Abs(env)
		return full, false, err
	}
	if exe, err := l.executable(); err == nil && exe != "" {
		sibling := filepath.Join(filepath.Dir(exe), name)
		if l.isExec(sibling) {
			full, err := filepath.Abs(sibling)
			return full, true, err
		}
	}
	var candidates []string
	if home, err := l.homeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", name))
	}
	switch l.goos {
	case "darwin":
		candidates = append(candidates, "/opt/homebrew/bin/pvm", "/usr/local/bin/pvm")
	case "linux":
		candidates = append(candidates, "/usr/local/bin/pvm", "/usr/bin/pvm")
	}
	for _, c := range candidates {
		if l.isExec(c) {
			full, err := filepath.Abs(c)
			return full, false, err
		}
	}
	if p, err := l.lookPath(name); err == nil && p != "" {
		full, err := filepath.Abs(p)
		return full, false, err
	}
	return "", false, cliNotFoundError(l.goos, name)
}

func cliNotFoundError(goos, name string) error {
	if goos == "windows" {
		return fmt.Errorf("%s was not found next to PVM Desktop or on PATH; run the pvm installer again, or set PVM_BINARY to its path", name)
	}
	return fmt.Errorf("%s was not found; install pvm with `curl -fsSL https://raw.githubusercontent.com/huangzheng2016/pvm/master/scripts/install.sh | sh`, or set PVM_BINARY to its path", name)
}

type pvmRunner struct {
	home string
	env  func() []string
	find func() (string, error)
}

// run passes argv as an array, never through a shell, and gives the
// child no console and no stdin, so the CLI asks nothing.
func (r pvmRunner) run(c command, line func(string)) (int, error) {
	path, err := r.find()
	if err != nil {
		return 0, err
	}
	argv := c.argv
	if c.json {
		argv = append(append([]string(nil), c.argv...), "--json")
	}
	var cmd *exec.Cmd
	if c.ctx != nil {
		cmd = exec.CommandContext(c.ctx, path, argv...)
	} else {
		cmd = exec.Command(path, argv...)
	}
	cmd.Dir = c.dir
	base := os.Environ()
	if r.env != nil {
		base = r.env()
	}
	env := append([]string(nil), base...)
	if r.home != "" {
		env = append(env, "PVM_HOME="+r.home)
	}
	cmd.Env = append(env, c.env...)
	fsutil.ConfigureHiddenCmd(cmd)
	stdout, stderr := &lineWriter{line: line}, &lineWriter{line: line}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// a helper the CLI leaves running must not hold the step open through
	// an inherited pipe
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	stdout.flush()
	stderr.flush()
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode(), nil
	}
	return 0, err
}

// lineWriter splits output at newlines and at the carriage returns that
// progress output uses to redraw a line.
type lineWriter struct {
	line func(string)
	buf  []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	for _, c := range p {
		if c == '\n' || c == '\r' {
			w.flush()
			continue
		}
		w.buf = append(w.buf, c)
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		w.line(string(w.buf))
		w.buf = w.buf[:0]
	}
}

// commandLine renders pvm arguments for display and copying, quoted for
// the host's shell.
func commandLine(argv ...string) string {
	parts := make([]string, 0, len(argv)+1)
	parts = append(parts, "pvm")
	for _, arg := range argv {
		parts = append(parts, quoteCommandArg(arg))
	}
	return strings.Join(parts, " ")
}
