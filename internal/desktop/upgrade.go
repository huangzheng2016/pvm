package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/cli"
)

// DesktopUpgradeInfo describes the local PVM Desktop self-update state without
// performing any network requests.
type DesktopUpgradeInfo struct {
	Current        string `json:"current"`
	Latest         string `json:"latest"`
	Available      bool   `json:"available"`
	InstallerKind  string `json:"installer_kind"`
	AssetName      string `json:"asset_name"`
	DownloadedPath string `json:"downloaded_path"`
	CanAutoApply   bool   `json:"can_auto_apply"`
}

func desktopAssetForKind(kind string) string {
	switch kind {
	case "exe":
		return "pvm_windows_amd64_setup.exe"
	case "msi":
		return "pvm_windows_amd64_setup.msi"
	case "dmg":
		return "pvm_desktop_darwin_arm64.dmg"
	case "deb":
		return "pvm_desktop_linux_amd64.deb"
	default:
		return "pvm_desktop_linux_amd64.tar.gz"
	}
}

func verifyFileAgainstSums(filePath, sumsPath, assetName string) error {
	raw, err := os.ReadFile(sumsPath)
	if err != nil {
		return fmt.Errorf("read SHA256SUMS: %w", err)
	}
	want := ""
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName {
			want = strings.ToLower(fields[0])
			break
		}
	}
	if want == "" {
		return fmt.Errorf("%s not listed in SHA256SUMS", assetName)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return fmt.Errorf("SHA256 mismatch for %s", assetName)
	}
	return nil
}

// DesktopUpgrade reports the cached upgrade status and verified local installer
// path, if already downloaded by DownloadDesktopUpgrade.
func (a *App) DesktopUpgrade() (DesktopUpgradeInfo, error) {
	if err := a.native(); err != nil {
		return DesktopUpgradeInfo{}, err
	}
	kind := detectInstallerKind()
	asset := desktopAssetForKind(kind)
	latest := cli.CachedUpgrade(a.p)
	info := DesktopUpgradeInfo{
		Current:       buildinfo.Version,
		Latest:        latest,
		Available:     latest != "",
		InstallerKind: kind,
		AssetName:     asset,
		CanAutoApply:  runtime.GOOS == "windows" && (kind == "exe" || kind == "msi"),
	}
	if latest != "" {
		dir := filepath.Join(a.p.Home, "downloads", latest)
		candidate := filepath.Join(dir, asset)
		sums := filepath.Join(dir, "SHA256SUMS")
		if verifyFileAgainstSums(candidate, sums, asset) == nil {
			info.DownloadedPath = candidate
		}
	}
	return info, nil
}

// UpgradeCLI runs `pvm upgrade -y` to upgrade the CLI/daemon binary.
func (a *App) UpgradeCLI() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	return a.runTask("Upgrade pvm CLI", one("upgrade", "-y")), nil
}

var desktopReleaseTagRe = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

// DownloadDesktopUpgrade downloads and verifies the platform PVM Desktop
// installer into ~/.pvm/downloads/<tag>/.
func (a *App) DownloadDesktopUpgrade() (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	info, err := a.DesktopUpgrade()
	if err != nil {
		return Task{}, err
	}
	if info.Latest == "" {
		return Task{}, errors.New("no newer PVM Desktop release is known; check for updates first")
	}
	if !desktopReleaseTagRe.MatchString(info.Latest) {
		return Task{}, fmt.Errorf("invalid release tag %q", info.Latest)
	}
	return a.runTask("Download PVM Desktop update", one("upgrade", "--desktop", "--to", info.Latest, "-y")), nil
}

// ApplyDesktopUpgrade verifies the downloaded installer against SHA256SUMS and
// launches it (Windows) or reveals it in the file manager (macOS/Linux).
func (a *App) ApplyDesktopUpgrade() error {
	if err := a.native(); err != nil {
		return err
	}
	info, err := a.DesktopUpgrade()
	if err != nil {
		return err
	}
	if info.DownloadedPath == "" {
		return errors.New("no verified Desktop update is downloaded yet; download it first")
	}
	if a.sys.launchInstaller == nil {
		return errors.New("launching the installer is not supported on this platform")
	}
	if err := a.sys.launchInstaller(info.InstallerKind, info.DownloadedPath); err != nil {
		return err
	}
	if info.CanAutoApply && a.quit != nil && len(RunningTasks(a)) == 0 {
		a.quit()
	}
	return nil
}
