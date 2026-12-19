package mihomo

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Every host arch resolves to a pinned asset, and amd64 never to the
// x86-64-v3 build, which a gateway without AVX cannot run.
func TestAssetForEveryArch(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		if _, ok := pinned[assetName(arch)]; !ok {
			t.Errorf("no pinned Mihomo asset for %s", arch)
		}
	}
	for _, key := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64"} {
		if a, ok := pinnedHost[key]; !ok || len(a.SHA256) != 64 {
			t.Errorf("no valid pinned host Mihomo asset for %s", key)
		}
	}
	if got := BinaryName("amd64"); got != "mihomo-linux-amd64-compatible" {
		t.Errorf("BinaryName(amd64) = %q", got)
	}
	if got := HostBinaryName("windows", "amd64"); got != "mihomo-windows-amd64-compatible.exe" {
		t.Errorf("HostBinaryName(windows, amd64) = %q", got)
	}
}

func TestEnsureAssetGzAndZipAndChecksum(t *testing.T) {
	payload := []byte("fake-mihomo-binary-payload")

	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(payload)
	_ = gw.Close()
	gzSum := sha256.Sum256(gzBuf.Bytes())

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f, _ := zw.Create("mihomo-windows-amd64-compatible.exe")
	_, _ = f.Write(payload)
	_ = zw.Close()
	zipSum := sha256.Sum256(zipBuf.Bytes())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mihomo.gz":
			_, _ = w.Write(gzBuf.Bytes())
		case "/mihomo.zip":
			_, _ = w.Write(zipBuf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rt := t.TempDir()
	gzBin, err := ensureAsset(rt, "mihomo-test", Asset{
		URL:    srv.URL + "/mihomo.gz",
		SHA256: hex.EncodeToString(gzSum[:]),
		Format: "gz",
	}, srv.Client(), nil)
	if err != nil {
		t.Fatalf("ensureAsset gz: %v", err)
	}
	if got, _ := os.ReadFile(gzBin); !bytes.Equal(got, payload) {
		t.Fatalf("gz payload mismatch: %q", got)
	}

	zipBin, err := ensureAsset(rt, "mihomo-test.exe", Asset{
		URL:    srv.URL + "/mihomo.zip",
		SHA256: hex.EncodeToString(zipSum[:]),
		Format: "zip",
	}, srv.Client(), nil)
	if err != nil {
		t.Fatalf("ensureAsset zip: %v", err)
	}
	if got, _ := os.ReadFile(zipBin); !bytes.Equal(got, payload) {
		t.Fatalf("zip payload mismatch: %q", got)
	}

	_, err = ensureAsset(rt, "mihomo-bad", Asset{
		URL:    srv.URL + "/mihomo.gz",
		SHA256: strings.Repeat("0", 64),
		Format: "gz",
	}, srv.Client(), nil)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
}
