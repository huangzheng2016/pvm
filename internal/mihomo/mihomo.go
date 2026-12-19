// Package mihomo downloads and verifies the pinned Mihomo proxy core as a
// standalone GPL-3.0 executable. It is never linked into pvm binaries.
package mihomo

import (
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

const Version = "v1.19.34"

type Asset struct {
	URL    string
	SHA256 string // of the .gz or .zip archive
	Format string // "gz" (default when empty) or "zip"
}

// pinned is keyed by Linux guest asset name. On amd64 only the compatible
// build is used: Mihomo runs in the gateway VM, whose CPU may lack AVX
// (WHPX guests run without XSAVE), and the default amd64 build needs x86-64-v3.
var pinned = map[string]Asset{
	"amd64-compatible": {
		URL:    "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.34/mihomo-linux-amd64-compatible-v1.19.34.gz",
		SHA256: "2763f5b414527f7baf6dc57e3f82f3ab561eedf34bfd7c2f2cde1f7e592efe06",
		Format: "gz",
	},
	"arm64": {
		URL:    "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.34/mihomo-linux-arm64-v1.19.34.gz",
		SHA256: "daaf78a6240a282cdfd75bcbf98fe321f6bd52765cc29e79f344191198f0b50f",
		Format: "gz",
	},
}

// pinnedHost is keyed by "<goos>/<goarch>" for running a short-lived Mihomo
// core directly on the host (e.g. before any gateway VM exists).
var pinnedHost = map[string]Asset{
	"linux/amd64": pinned["amd64-compatible"],
	"linux/arm64": pinned["arm64"],
	"darwin/arm64": {
		URL:    "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.34/mihomo-darwin-arm64-v1.19.34.gz",
		SHA256: "1a7a20eca63fbbaec90137717465bfde488d0db2a3a79b8fadebf9b2545b6e4c",
		Format: "gz",
	},
	"windows/amd64": {
		URL:    "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.34/mihomo-windows-amd64-compatible-v1.19.34.zip",
		SHA256: "cd6738d4648cc1a5f48049a1343b697ab510889d648f045c5c780fc1ab443a79",
		Format: "zip",
	},
}

const licenseNotice = "Mihomo is free software licensed under the GNU General Public License v3.0 (GPL-3.0).\nSource code and license: https://github.com/MetaCubeX/mihomo\nDistributed by pvm as an independent executable; it is not linked into pvm.\n"

var httpClient = &http.Client{Timeout: 5 * time.Minute}

func BinaryName(arch string) string { return "mihomo-linux-" + assetName(arch) }

func HostBinaryName(goos, goarch string) string {
	name := "mihomo-" + goos + "-" + assetName(goarch)
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

func assetName(arch string) string {
	if arch == "amd64" {
		return "amd64-compatible"
	}
	return arch
}

// EnsureBinary returns a verified local Mihomo binary for the target Linux arch.
func EnsureBinary(runtimeDir, arch string, progress io.Writer) (string, error) {
	return EnsureBinaryWithClient(runtimeDir, arch, nil, progress)
}

// EnsureBinaryWithClient returns a verified local Linux Mihomo binary, using
// client when non-nil.
func EnsureBinaryWithClient(runtimeDir, arch string, client *http.Client, progress io.Writer) (string, error) {
	asset, ok := pinned[assetName(arch)]
	if !ok {
		return "", fmt.Errorf("unsupported Mihomo arch %q", arch)
	}
	return ensureAsset(runtimeDir, BinaryName(arch), asset, client, progress)
}

// EnsureHostBinary returns a verified local Mihomo binary for the host OS/arch.
func EnsureHostBinary(runtimeDir string, client *http.Client, progress io.Writer) (string, error) {
	key := runtime.GOOS + "/" + runtime.GOARCH
	asset, ok := pinnedHost[key]
	if !ok {
		return "", fmt.Errorf("unsupported host platform %q for Mihomo", key)
	}
	return ensureAsset(runtimeDir, HostBinaryName(runtime.GOOS, runtime.GOARCH), asset, client, progress)
}

func ensureAsset(runtimeDir, binName string, asset Asset, client *http.Client, progress io.Writer) (string, error) {
	if client == nil {
		client = httpClient
	}
	dir := filepath.Join(runtimeDir, "mihomo", Version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	final := filepath.Join(dir, binName)
	if fi, err := os.Stat(final); err == nil && fi.Size() > 0 && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
		return final, nil
	}
	lock, err := fsutil.TryLock(final + ".lock")
	if err != nil {
		return "", fmt.Errorf("mihomo download in progress elsewhere: %w", err)
	}
	defer lock.Unlock()

	ext := ".gz"
	if asset.Format == "zip" {
		ext = ".zip"
	}
	archivePath := final + ext
	if !fileMatchesSHA256(archivePath, asset.SHA256) {
		if progress != nil {
			fmt.Fprintf(progress, "downloading Mihomo %s (%s)...\n", Version, binName)
		}
		req, err := http.NewRequest(http.MethodGet, asset.URL, nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("download Mihomo: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("download Mihomo: %s", resp.Status)
		}
		tmp, err := os.CreateTemp(dir, ".mihomo-*.part")
		if err != nil {
			return "", err
		}
		tmpName := tmp.Name()
		defer os.Remove(tmpName)
		h := sha256.New()
		if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
			tmp.Close()
			return "", err
		}
		if err := tmp.Close(); err != nil {
			return "", err
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != asset.SHA256 {
			return "", fmt.Errorf("Mihomo archive checksum mismatch: got %s, want %s", got, asset.SHA256)
		}
		if err := os.Rename(tmpName, archivePath); err != nil {
			return "", err
		}
	}

	tmpBin, err := os.CreateTemp(dir, ".mihomo-bin-*")
	if err != nil {
		return "", err
	}
	tmpBinName := tmpBin.Name()
	defer os.Remove(tmpBinName)

	if asset.Format == "zip" {
		err = extractZipExe(archivePath, tmpBin)
	} else {
		err = extractGz(archivePath, tmpBin)
	}
	if err != nil {
		tmpBin.Close()
		return "", err
	}
	if err := tmpBin.Sync(); err != nil {
		tmpBin.Close()
		return "", err
	}
	if err := tmpBin.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmpBinName, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmpBinName, final); err != nil {
		return "", err
	}
	_ = fsutil.AtomicWrite(filepath.Join(dir, "LICENSE.txt"), []byte(licenseNotice), 0o644)
	return final, nil
}

func extractGz(gzPath string, dst io.Writer) error {
	f, err := os.Open(gzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer zr.Close()
	_, err = io.Copy(dst, io.LimitReader(zr, 256<<20))
	return err
}

func extractZipExe(zipPath string, dst io.Writer) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(f.Name), ".exe") {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			_, err = io.Copy(dst, io.LimitReader(rc, 256<<20))
			rc.Close()
			return err
		}
	}
	return fmt.Errorf("no .exe binary found in %s", zipPath)
}

func fileMatchesSHA256(path, want string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == want
}
