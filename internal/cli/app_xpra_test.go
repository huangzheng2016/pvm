package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/image"
)

func TestAppXpraMissingClientHint(t *testing.T) {
	want := map[string][]string{
		"darwin":  {"Xpra " + image.XpraVersion + ".x", "https://xpra.org/dists/macos/", "/Applications/Xpra.app"},
		"linux":   {image.XpraVersion + ".x", "xpra.org repository", "pin"},
		"windows": {"pvm installer"},
	}
	for goos, parts := range want {
		hint := xpraInstallHint(goos)
		for _, part := range parts {
			if !strings.Contains(hint, part) {
				t.Errorf("%s missing hint %q lacks %q", goos, hint, part)
			}
		}
		if goos != "linux" && strings.Contains(hint, "/etc/apt/preferences.d") {
			t.Errorf("%s missing hint mentions apt pin: %q", goos, hint)
		}
	}
}

func TestAppXpraVersionGuidance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "xpra")
	writeVersion := func(out string) {
		t.Helper()
		body := "#!/bin/sh\nprintf '%s\\n' '" + out + "'\n"
		if err := os.WriteFile(bin, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	writeVersion("xpra v" + image.XpraVersion + ".3")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		if err := xpraClientVersionOK(bin, bin, goos); err != nil {
			t.Errorf("%s rejected matching Xpra: %v", goos, err)
		}
	}
	if err := xpraVersionOK(bin); err != nil {
		t.Errorf("host xpraVersionOK rejected matching Xpra: %v", err)
	}
	writeVersion("some warning\nxpra v" + image.XpraVersion + ".0")
	if err := xpraClientVersionOK(bin, bin, runtime.GOOS); err != nil {
		t.Errorf("multiline --version output rejected: %v", err)
	}

	writeVersion("xpra v6.6.1")
	want := map[string][]string{
		"darwin":  {"which is incompatible", "Xpra " + image.XpraVersion + ".x", "https://xpra.org/dists/macos/", "/Applications/Xpra.app"},
		"linux":   {"which is incompatible", "/etc/apt/preferences.d", image.XpraVersion + ".*"},
		"windows": {"which is incompatible", "pvm installer matching this pvm version"},
	}
	for goos, parts := range want {
		err := xpraClientVersionOK(bin, bin, goos)
		if err == nil {
			t.Fatalf("%s accepted Xpra 6.6.1", goos)
		}
		for _, part := range parts {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s mismatch error %q lacks %q", goos, err, part)
			}
		}
		if goos != "linux" && strings.Contains(err.Error(), "/etc/apt/preferences.d") {
			t.Errorf("%s mismatch error mentions apt pin: %q", goos, err)
		}
	}
}
