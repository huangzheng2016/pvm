package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	pvmBuildinfo "github.com/huangzheng2016/pvm/internal/buildinfo"
)

func TestUpgradeDesktopToTagProceedsWhenCLIMatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub for gh attestation verify")
	}
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)

	binDir := t.TempDir()
	ghStub := filepath.Join(binDir, "gh")
	if err := os.WriteFile(ghStub, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	assetBody := []byte("fake-desktop-installer-payload")
	assetSum := sha256.Sum256(assetBody)
	sumsBody := []byte(hex.EncodeToString(assetSum[:]) + "  pvm_windows_amd64_setup.exe\n")

	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2.0.0/pvm_windows_amd64_setup.exe":
			_, _ = w.Write(assetBody)
		case "/v2.0.0/SHA256SUMS":
			_, _ = w.Write(sumsBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer dlSrv.Close()

	attSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"attestations":[{"bundle":{"mediaType":"fake"}}]}`)
	}))
	defer attSrv.Close()

	prevBase := releaseDownloadBase
	prevAtt := attestationAPI
	prevVer := pvmBuildinfo.Version
	t.Cleanup(func() {
		releaseDownloadBase = prevBase
		attestationAPI = prevAtt
		pvmBuildinfo.Version = prevVer
	})
	releaseDownloadBase = dlSrv.URL
	attestationAPI = attSrv.URL
	pvmBuildinfo.Version = "v2.0.0"

	code, out := captureStdout(t, func() int {
		return cmdUpgradeDesktop(false, "v2.0.0", "exe", "", true)
	})
	if code != 0 {
		t.Fatalf("cmdUpgradeDesktop exit %d, stdout=%q", code, out)
	}
	saved := filepath.Join(home, "downloads", "v2.0.0", "pvm_windows_amd64_setup.exe")
	got, err := os.ReadFile(saved)
	if err != nil {
		t.Fatalf("expected downloaded installer at %s: %v", saved, err)
	}
	if string(got) != string(assetBody) {
		t.Fatalf("downloaded content mismatch: got %q", got)
	}
}

func TestUpgradeDesktopCheckUpToDateMentionsToFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	prevVer := pvmBuildinfo.Version
	t.Cleanup(func() { pvmBuildinfo.Version = prevVer })
	pvmBuildinfo.Version = "v2.0.0"

	code, out := captureStdout(t, func() int {
		return cmdUpgradeDesktop(true, "v2.0.0", "exe", "", true)
	})
	if code != 0 {
		t.Fatalf("exit %d, out=%q", code, out)
	}
	if !strings.Contains(out, "--to v2.0.0") {
		t.Fatalf("expected --to hint in output, got %q", out)
	}
}
