package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/qemu"
)

func TestStatePlatformFields(t *testing.T) {
	f := newFixture(t)
	f.app.locateCLI = func() (string, bool, error) { return filepath.Join("/opt", "pvm", "pvm"), true, nil }
	f.app.xpraAvailable = func() bool { return true }
	for _, backend := range []string{"native", "wsl"} {
		f.app.backend = func() (string, error) { return backend, nil }
		f.app.backendName = ""
		st, err := f.app.State()
		if err != nil {
			t.Fatalf("%s: %v", backend, err)
		}
		if st.Platform != runtime.GOOS {
			t.Errorf("Platform = %q, want %q", st.Platform, runtime.GOOS)
		}
		if st.NativeTitlebar != nativeTitlebar(runtime.GOOS) {
			t.Errorf("NativeTitlebar = %q", st.NativeTitlebar)
		}
		if st.PowerScheduling != qemu.PowerSupported() {
			t.Errorf("PowerScheduling = %v", st.PowerScheduling)
		}
		if st.AppMenuLabel != appMenuLabel(runtime.GOOS) {
			t.Errorf("AppMenuLabel = %q", st.AppMenuLabel)
		}
		if st.CLIPath != filepath.Join("/opt", "pvm", "pvm") || !st.BundledCLI || !st.XpraAvailable {
			t.Errorf("CLI state = %+v", st)
		}
	}
	f.app.locateCLI = func() (string, bool, error) { return "", false, errors.New("not found") }
	st, err := f.app.State()
	if err != nil || st.CLIPath != "" || st.BundledCLI {
		t.Fatalf("missing CLI state = %+v, %v", st, err)
	}
}

func TestCLILocatorOrder(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "app", "pvm-desktop")
	home := filepath.Join(dir, "home")
	files := map[string]bool{}
	env := map[string]string{"PVM_BINARY": filepath.Join(dir, "env", "pvm")}
	lookErr := false
	newLoc := func(goos string) cliLocator {
		return cliLocator{
			goos:       goos,
			getenv:     func(k string) string { return env[k] },
			executable: func() (string, error) { return exe, nil },
			homeDir:    func() (string, error) { return home, nil },
			isExec:     func(p string) bool { return files[p] },
			lookPath: func(name string) (string, error) {
				if lookErr {
					return "", errors.New("not found")
				}
				return filepath.Join(dir, "shell-bin", name), nil
			},
		}
	}

	sibling := filepath.Join(dir, "app", "pvm")
	localBin := filepath.Join(home, ".local", "bin", "pvm")
	files[env["PVM_BINARY"]], files[sibling], files[localBin], files["/opt/homebrew/bin/pvm"] = true, true, true, true
	loc := newLoc("darwin")

	if p, bundled, err := loc.find(); err != nil || p != env["PVM_BINARY"] || bundled {
		t.Fatalf("PVM_BINARY: %q %v %v", p, bundled, err)
	}
	delete(files, env["PVM_BINARY"])
	if p, bundled, err := loc.find(); err != nil || p != sibling || !bundled {
		t.Fatalf("bundled: %q %v %v", p, bundled, err)
	}
	delete(files, sibling)
	if p, bundled, err := loc.find(); err != nil || p != localBin || bundled {
		t.Fatalf("~/.local/bin: %q %v %v", p, bundled, err)
	}
	delete(files, localBin)
	wantBrew, _ := filepath.Abs("/opt/homebrew/bin/pvm")
	if p, bundled, err := loc.find(); err != nil || p != wantBrew || bundled {
		t.Fatalf("homebrew: %q %v %v", p, bundled, err)
	}
	delete(files, "/opt/homebrew/bin/pvm")
	if p, bundled, err := loc.find(); err != nil || p != filepath.Join(dir, "shell-bin", "pvm") || bundled {
		t.Fatalf("shell PATH: %q %v %v", p, bundled, err)
	}
	lookErr = true
	if _, _, err := loc.find(); err == nil || !strings.Contains(err.Error(), "install.sh") {
		t.Fatalf("missing CLI error = %v", err)
	}
	if _, _, err := newLoc("windows").find(); err == nil || !strings.Contains(err.Error(), "pvm.exe") {
		t.Fatalf("missing Windows CLI error = %v", err)
	}

	// Linux prefers /usr/local/bin then /usr/bin before PATH.
	files["/usr/bin/pvm"] = true
	wantUsrBin, _ := filepath.Abs("/usr/bin/pvm")
	if p, _, err := newLoc("linux").find(); err != nil || p != wantUsrBin {
		t.Fatalf("linux /usr/bin: %q %v", p, err)
	}
}

func TestXpraAvailable(t *testing.T) {
	present := map[string]bool{"/Applications/Xpra.app": true}
	stat := func(p string) (os.FileInfo, error) {
		if present[p] {
			return nil, nil
		}
		return nil, os.ErrNotExist
	}
	noEnv := func(string) string { return "" }
	noLook := func(string) (string, error) { return "", errors.New("no") }
	if !xpraAvailable("darwin", "/Applications/PVM.app/Contents/MacOS", noEnv, stat, noLook) {
		t.Error("Xpra.app not detected on darwin")
	}
	delete(present, "/Applications/Xpra.app")
	if xpraAvailable("darwin", "", noEnv, stat, noLook) {
		t.Error("missing Xpra.app detected")
	}
	winDir := `C:\Program Files\pvm`
	present[filepath.Join(winDir, "xpra", "Xpra.exe")] = true
	if !xpraAvailable("windows", winDir, noEnv, stat, noLook) {
		t.Error("bundled Xpra not detected on windows")
	}
	if !xpraAvailable("linux", "", noEnv, stat, func(name string) (string, error) { return "/usr/bin/" + name, nil }) {
		t.Error("xpra on PATH not detected on linux")
	}
}

func TestCleanupTokenFilesSkipsRunningTasks(t *testing.T) {
	f := newFixture(t)
	left := filepath.Join(f.app.p.Run, "exit-token-abc")
	if err := os.WriteFile(left, []byte("YOUR_TOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.app.runningMu.Lock()
	f.app.running[42] = "Add exit"
	f.app.runningMu.Unlock()
	if err := CleanupTokenFiles(f.app); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); err != nil {
		t.Fatalf("token file removed while a task was running: %v", err)
	}
	f.app.runningMu.Lock()
	delete(f.app.running, 42)
	f.app.runningMu.Unlock()
	if err := CleanupTokenFiles(f.app); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("token file left once idle: %v", err)
	}
}
