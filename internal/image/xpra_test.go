package image

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGPGCurlScriptInstallsMissingTools runs the script with stub tools:
// Debian's cloud images lack gpg, which the Xpra repository script
// needs right after it.
func TestGPGCurlScriptInstallsMissingTools(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is required")
	}
	for _, tc := range []struct {
		name    string
		present []string
		apt     bool
	}{
		{"both present", []string{"gpg", "curl"}, false},
		{"no gpg", []string{"curl"}, true},
		{"no curl", []string{"gpg"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// stubs are shell functions, which command -v finds too; an
			// empty PATH hides the real tools
			log := filepath.ToSlash(filepath.Join(t.TempDir(), "apt.log"))
			stubs := `apt-get() { echo "$*" >> "` + log + `"; }` + "\n"
			for _, p := range tc.present {
				stubs += p + "() { :; }\n"
			}
			cmd := exec.Command(bash, "-euo", "pipefail", "-c", stubs+gpgCurlScript)
			cmd.Env = []string{"PATH=" + t.TempDir()}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("script failed: %v %s", err, out)
			}
			calls, _ := os.ReadFile(log)
			if !tc.apt {
				if len(calls) != 0 {
					t.Fatalf("apt-get ran although gpg and curl are there: %s", calls)
				}
				return
			}
			if !strings.Contains(string(calls), " update") || !strings.Contains(string(calls), "install -y --no-install-recommends gpg curl ca-certificates") {
				t.Fatalf("apt-get calls = %q", calls)
			}
		})
	}
	if !strings.HasPrefix(XpraRepoScript, gpgCurlScript) {
		t.Error("XpraRepoScript does not install gpg and curl first")
	}
}
