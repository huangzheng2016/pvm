package cli

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	pvmBuildinfo "github.com/huangzheng2016/pvm/internal/buildinfo"
)

var releaseDownloadBase = "https://github.com/" + upgradeRepo + "/releases/download"

func desktopReleaseAsset(kind string) (string, error) {
	switch kind {
	case "exe":
		return "pvm_windows_amd64_setup.exe", nil
	case "msi":
		return "pvm_windows_amd64_setup.msi", nil
	case "dmg":
		return "pvm_desktop_darwin_arm64.dmg", nil
	case "deb":
		return "pvm_desktop_linux_amd64.deb", nil
	case "tar.gz":
		return "pvm_desktop_linux_amd64.tar.gz", nil
	default:
		return "", fmt.Errorf("invalid --installer %q (want exe, msi, dmg, deb or tar.gz)", kind)
	}
}

func cmdUpgradeDesktop(check bool, to, installer, outPath string, yes bool) int {
	kind := installer
	if kind == "" {
		kind = detectDesktopInstaller()
	}
	asset, err := desktopReleaseAsset(kind)
	if err != nil {
		return fatalf("%v", err)
	}
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second}}
	tag := to
	if tag == "" {
		tag, err = latestReleaseTag(client)
		if err != nil {
			return fatalf("query latest release: %v", err)
		}
	}
	if !releaseTagPattern.MatchString(tag) {
		return fatalf("invalid release tag")
	}
	cur := pvmBuildinfo.Version
	available := cur != tag
	canAutoApply := runtime.GOOS == "windows" && (kind == "exe" || kind == "msi")

	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	if to == "" {
		saveUpgradeCheckCache(p, tag)
	}
	dlDir := filepath.Join(p.Home, "downloads", tag)
	dst := outPath
	if dst == "" {
		dst = filepath.Join(dlDir, asset)
	}
	downloaded := ""
	if _, err := os.Stat(dst); err == nil {
		downloaded = dst
	}

	if check {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data": map[string]any{
					"current":         cur,
					"latest":          tag,
					"available":       available,
					"installer_kind":  kind,
					"asset_name":      asset,
					"downloaded_path": downloaded,
					"can_auto_apply":  canAutoApply,
				},
			}))
		}
		fmt.Printf("current: %s, latest: %s (%s: %s)\n", cur, tag, kind, asset)
		if !available {
			fmt.Printf("already up to date with pvm (%s); if PVM Desktop is older, run: pvm upgrade --desktop --to %s\n", cur, tag)
		} else if downloaded != "" {
			fmt.Printf("already downloaded: %s\n", downloaded)
		}
		return 0
	}

	if !available && to == "" {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data":   map[string]any{"current": cur, "latest": tag, "available": false, "downloaded_path": downloaded},
			}))
		}
		fmt.Printf("current pvm: %s, target: %s\nalready up to date with pvm; if PVM Desktop is older, run: pvm upgrade --desktop --to %s\n", cur, tag, tag)
		return 0
	}
	if !yes && !jsonOutput && !confirmAction(os.Stdin, os.Stdout, fmt.Sprintf("download verified PVM Desktop %s (%s) to %s?", tag, asset, dst)) {
		return fatalf("aborted")
	}

	url := fmt.Sprintf("%s/%s/%s", releaseDownloadBase, tag, asset)
	if !jsonOutput {
		fmt.Printf("downloading %s...\n", url)
	}
	tmp, err := os.MkdirTemp("", "pvm-desktop-upgrade-*")
	if err != nil {
		return fatalf("%v", err)
	}
	defer os.RemoveAll(tmp)
	staged := filepath.Join(tmp, asset)
	if err := downloadFile(client, url, staged); err != nil {
		return fatalf("download: %v", err)
	}
	sumsURL := fmt.Sprintf("%s/%s/SHA256SUMS", releaseDownloadBase, tag)
	sums := filepath.Join(tmp, "SHA256SUMS")
	if err := downloadFile(client, sumsURL, sums); err != nil {
		return fatalf("download sums: %v", err)
	}
	if err := verifyReleaseAttestation(sums, tag); err != nil {
		return fatalf("release provenance: %v", err)
	}
	if err := verifyReleaseAttestation(staged, tag); err != nil {
		return fatalf("release provenance: %v", err)
	}
	if err := verifyArchiveSum(staged, sums, asset); err != nil {
		return fatalf("checksum: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fatalf("%v", err)
	}
	if err := copyFileAtomic(staged, dst); err != nil {
		return fatalf("save installer: %v", err)
	}
	_ = copyFileAtomic(sums, filepath.Join(filepath.Dir(dst), "SHA256SUMS"))

	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{
			"status": "completed",
			"data": map[string]any{
				"current":         cur,
				"latest":          tag,
				"installer_kind":  kind,
				"asset_name":      asset,
				"downloaded_path": dst,
				"can_auto_apply":  canAutoApply,
			},
		}))
	}
	fmt.Printf("verified and saved %s\n", dst)
	return 0
}

func copyFileAtomic(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
