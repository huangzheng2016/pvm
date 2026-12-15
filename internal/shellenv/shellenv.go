// Package shellenv recovers the user's login-shell environment for GUI
// apps, which Finder, launchd and desktop sessions start with a minimal
// PATH that lacks Homebrew, ~/.local/bin and tools installed in rc files.
package shellenv

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// ResolvingEnv is set while probing so rc files can skip heavy setup.
const ResolvingEnv = "PVM_RESOLVING_ENV"

// excludedKeys are per-process or terminal values that must not overwrite
// the app's own environment.
var excludedKeys = map[string]bool{
	"_": true, "SHLVL": true, "PWD": true, "OLDPWD": true, "TERM": true,
	"COLUMNS": true, "LINES": true, ResolvingEnv: true,
}

var minimalPATH = map[string]bool{
	"/usr/bin": true, "/bin": true, "/usr/sbin": true, "/sbin": true,
	"/usr/local/bin": true, "/usr/local/sbin": true,
	"/snap/bin": true, "/usr/games": true, "/usr/local/games": true,
}

// Options configures a Resolver; zero values use the live process and OS.
type Options struct {
	GOOS     string
	Getenv   func(string) string
	Environ  func() []string
	HomeDir  func() (string, error)
	User     func() (username, uid string, err error)
	Passwd   string
	Timeout  time.Duration
	TTL      time.Duration
	Now      func() time.Time
	Disabled bool

	run func(ctx context.Context, shell string, args, env []string) ([]byte, error)
}

// Resolver resolves and caches the login shell's environment.
type Resolver struct {
	opts Options

	mu       sync.Mutex
	have     bool
	at       time.Time
	vars     map[string]string
	path     string
	shell    string
	inflight chan struct{}
}

// New returns a Resolver with defaults filled in.
func New(o Options) *Resolver {
	if o.GOOS == "" {
		o.GOOS = goos
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Environ == nil {
		o.Environ = os.Environ
	}
	if o.HomeDir == nil {
		o.HomeDir = os.UserHomeDir
	}
	if o.User == nil {
		o.User = currentUser
	}
	if o.Passwd == "" {
		o.Passwd = "/etc/passwd"
	}
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Second
	}
	if o.TTL <= 0 {
		o.TTL = 10 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.run == nil {
		o.run = runShell
	}
	return &Resolver{opts: o}
}

var (
	defaultMu       sync.Mutex
	defaultResolver *Resolver
)

// Default returns the process-wide resolver.
func Default() *Resolver {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultResolver == nil {
		defaultResolver = New(Options{})
	}
	return defaultResolver
}

// Env returns os.Environ() overlaid with the resolved shell environment.
func Env() []string { return Default().Merge(os.Environ()) }

// Warm starts resolving in the background so the first command need not wait.
func Warm() {
	r := Default()
	if r.opts.Disabled || r.opts.GOOS == "windows" {
		return
	}
	r.mu.Lock()
	fresh := r.have && r.opts.Now().Sub(r.at) < r.opts.TTL
	r.mu.Unlock()
	if !fresh {
		r.begin()
	}
}

// Merge overlays the resolved shell environment onto base, waiting for a
// resolution in flight if none is cached yet.
func (r *Resolver) Merge(base []string) []string {
	if r.opts.Disabled || r.opts.GOOS == "windows" {
		return slices.Clone(base)
	}
	r.mu.Lock()
	fresh := r.have && r.opts.Now().Sub(r.at) < r.opts.TTL
	r.mu.Unlock()
	if !fresh {
		<-r.begin()
	}
	r.mu.Lock()
	vars, path, shell := r.vars, r.path, r.shell
	r.mu.Unlock()
	home, _ := r.opts.HomeDir()
	return overlay(base, vars, path, shell, home)
}

// LookPath searches file in the resolved PATH.
func LookPath(file string) (string, error) {
	if goos == "windows" {
		return exec.LookPath(file)
	}
	return LookPathIn(file, Value(Env(), "PATH"))
}

// LookPathIn searches file in the colon-separated path list.
func LookPathIn(file, path string) (string, error) {
	if strings.ContainsRune(file, '/') {
		if executable(file) {
			return file, nil
		}
		return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
	}
	for _, dir := range strings.Split(path, ":") {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, file)
		if executable(cand) {
			return cand, nil
		}
	}
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

func executable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// Value returns the last value of key in env.
func Value(env []string, key string) string {
	v := ""
	for _, entry := range env {
		if k, val, ok := strings.Cut(entry, "="); ok && k == key {
			v = val
		}
	}
	return v
}

func (r *Resolver) begin() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inflight != nil {
		return r.inflight
	}
	done := make(chan struct{})
	r.inflight = done
	go func() {
		vars, path, shell := r.resolve()
		r.mu.Lock()
		r.vars, r.path, r.shell, r.have, r.at = vars, path, shell, true, r.opts.Now()
		r.inflight = nil
		r.mu.Unlock()
		close(done)
	}()
	return done
}

func (r *Resolver) resolve() (map[string]string, string, string) {
	base := r.opts.Environ()
	procPath := Value(base, "PATH")
	if !pathMinimal(procPath) {
		// Started from a shell already: its PATH and SSH_AUTH_SOCK are ours.
		return nil, MergePATH(procPath), r.loginShell()
	}
	shell := r.loginShell()
	var attempts [][]string
	switch filepath.Base(shell) {
	case "sh", "dash":
		attempts = [][]string{{"-l", "-c"}, {"-c"}}
	default:
		attempts = [][]string{{"-l", "-i", "-c"}, {"-l", "-c"}}
	}
	for _, flags := range attempts {
		vars, path, err := r.probe(shell, flags, base)
		if err == nil {
			return vars, path, shell
		}
	}
	return nil, MergePATH(procPath), shell
}

func (r *Resolver) probe(shell string, flags, base []string) (map[string]string, string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, "", err
	}
	marker := "PVM_ENV_" + hex.EncodeToString(raw[:])
	script := "printf '%s\\n' '" + marker + "'; env -0 2>/dev/null || env; printf '\\n%s\\n' '" + marker + "'"
	env := setKey(base, "TERM", "dumb")
	env = setKey(env, ResolvingEnv, "1")
	env = setKey(env, "SHELL", shell)
	ctx, cancel := context.WithTimeout(context.Background(), r.opts.Timeout)
	defer cancel()
	out, runErr := r.opts.run(ctx, shell, append(slices.Clone(flags), script), env)
	vars, err := ParseMarked(out, marker)
	if err != nil {
		if runErr != nil {
			return nil, "", fmt.Errorf("%w (%v)", err, runErr)
		}
		return nil, "", err
	}
	path := MergePATH(vars["PATH"])
	if path == "" {
		return nil, "", errors.New("shell PATH has no absolute entry")
	}
	return vars, path, nil
}

// loginShell prefers $SHELL and falls back to the account database, then /bin/sh.
func (r *Resolver) loginShell() string {
	if s := strings.TrimSpace(r.opts.Getenv("SHELL")); usableShell(s) {
		return s
	}
	if s := strings.TrimSpace(r.accountShell()); usableShell(s) {
		return s
	}
	return "/bin/sh"
}

func (r *Resolver) accountShell() string {
	username, uid, err := r.opts.User()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if r.opts.GOOS == "darwin" && username != "" {
		if out, err := runOutput(ctx, "/usr/bin/dscl", ".", "-read", "/Users/"+username, "UserShell"); err == nil {
			_, v, ok := strings.Cut(strings.TrimSpace(string(out)), "UserShell:")
			if ok {
				return strings.TrimSpace(v)
			}
		}
	}
	if data, err := os.ReadFile(r.opts.Passwd); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			f := strings.Split(line, ":")
			if len(f) >= 7 && ((username != "" && f[0] == username) || (uid != "" && f[2] == uid)) {
				return f[6]
			}
		}
	}
	if r.opts.GOOS == "linux" && uid != "" {
		if out, err := runOutput(ctx, "getent", "passwd", uid); err == nil {
			if f := strings.Split(strings.TrimSpace(string(out)), ":"); len(f) >= 7 {
				return f[6]
			}
		}
	}
	return ""
}

func currentUser() (string, string, error) {
	u, err := user.Current()
	if err != nil {
		return "", "", err
	}
	return u.Username, u.Uid, nil
}

func usableShell(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\n\r\x00") {
		return false
	}
	switch filepath.Base(path) {
	case "nologin", "false":
		return false
	}
	return executable(path)
}

// pathMinimal reports whether path holds only system directories, as when
// the app was started by a desktop session rather than a terminal.
func pathMinimal(path string) bool {
	for _, entry := range strings.Split(path, ":") {
		if entry == "" {
			continue
		}
		if !strings.HasPrefix(entry, "/") || !minimalPATH[entry] {
			return false
		}
	}
	return true
}

// ParseMarked extracts KEY=VALUE pairs between two occurrences of marker,
// ignoring banners that rc files print before or after them. Entries may
// be separated by NUL (env -0) or newline (env).
func ParseMarked(output []byte, marker string) (map[string]string, error) {
	open := []byte(marker + "\n")
	start := bytes.Index(output, open)
	if start < 0 {
		return nil, errors.New("start marker not found in shell output")
	}
	rest := output[start+len(open):]
	end := bytes.Index(rest, []byte(marker))
	if end < 0 {
		return nil, errors.New("end marker not found in shell output")
	}
	section := rest[:end]
	sep := []byte{'\n'}
	if bytes.IndexByte(section, 0) >= 0 {
		sep = []byte{0}
	}
	vars := map[string]string{}
	for _, entry := range bytes.Split(section, sep) {
		key, value, ok := strings.Cut(string(entry), "=")
		if !ok || !validKey(key) || excludedKeys[key] || strings.ContainsRune(value, 0) {
			continue
		}
		vars[key] = value
	}
	if len(vars) == 0 {
		return nil, errors.New("no environment between markers")
	}
	return vars, nil
}

func validKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		switch {
		case r == '_', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// MergePATH joins path lists, keeping only absolute entries and dropping
// duplicates while preserving order.
func MergePATH(lists ...string) string {
	seen := map[string]bool{}
	var merged []string
	for _, list := range lists {
		for _, entry := range strings.Split(list, ":") {
			if !strings.HasPrefix(entry, "/") || strings.ContainsAny(entry, "\n\r\x00") || seen[entry] {
				continue
			}
			seen[entry] = true
			merged = append(merged, entry)
		}
	}
	return strings.Join(merged, ":")
}

func fallbackPATH(home string) string {
	paths := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if home != "" {
		paths = append(paths, filepath.Join(home, ".local", "bin"))
	}
	return strings.Join(paths, ":")
}

func overlay(base []string, vars map[string]string, path, shell, home string) []string {
	out := make([]string, 0, len(base)+len(vars))
	index := map[string]int{}
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if i, dup := index[key]; dup {
			out[i] = entry
			continue
		}
		index[key] = len(out)
		out = append(out, entry)
	}
	set := func(key, value string) {
		entry := key + "=" + value
		if i, ok := index[key]; ok {
			out[i] = entry
			return
		}
		index[key] = len(out)
		out = append(out, entry)
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if excludedKeys[k] || k == "PATH" || strings.ContainsRune(vars[k], 0) {
			continue
		}
		set(k, vars[k])
	}
	set("PATH", MergePATH(path, Value(out, "PATH"), fallbackPATH(home)))
	if _, ok := index["SHELL"]; !ok && shell != "" {
		set("SHELL", shell)
	}
	return out
}

func setKey(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if k, _, _ := strings.Cut(entry, "="); k != key {
			out = append(out, entry)
		}
	}
	return append(out, key+"="+value)
}
