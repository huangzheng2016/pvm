package apps

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func makeTestPluginDir(t *testing.T, id, version, migrateBelow string) string {
	t.Helper()
	dir := t.TempDir()
	man := Manifest{
		Schema:       SchemaV1,
		ID:           id,
		Version:      version,
		Name:         "Test " + id,
		Description:  "A test plugin",
		Homepage:     "https://example.com/" + id,
		Source:       "official",
		Window:       false,
		Start:        id,
		Distros:      []string{"ubuntu", "debian"},
		Arches:       []string{"amd64", "arm64"},
		MigrateBelow: migrateBelow,
		Steps:        []StepDef{{ID: "install", Label: "Install"}},
	}
	b, _ := json.MarshalIndent(man, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "install.sh"), []byte("echo '[pvm:step] install'\necho installed\n"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "uninstall.sh"), []byte("echo uninstalled\n"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "upgrade.sh"), []byte("echo upgraded\n"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "files"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "files", "hello.txt"), []byte("hi\n"), 0o644)
	return dir
}

func TestStoreSyncInstallOverrideAndMigration(t *testing.T) {
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	priv, pub, _, err := GenerateSigningKey("test-repo")
	if err != nil {
		t.Fatal(err)
	}

	pkgDirV1 := makeTestPluginDir(t, "demo-cli", "1.0.0", "")
	pkgPathV1 := filepath.Join(t.TempDir(), "demo-cli_1.0.0.pvmapp")
	manV1, shaV1, err := PackDir(pkgDirV1, pkgPathV1)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytesV1, _ := os.ReadFile(pkgPathV1)

	pkgDirV2 := makeTestPluginDir(t, "demo-cli", "2.0.0", "2.0.0")
	pkgPathV2 := filepath.Join(t.TempDir(), "demo-cli_2.0.0.pvmapp")
	manV2, shaV2, err := PackDir(pkgDirV2, pkgPathV2)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytesV2, _ := os.ReadFile(pkgPathV2)

	serveV2 := false
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json", "/index.json.sig":
			pkg := IndexPackage{Manifest: manV1, URL: srvURL + "/demo-v1.pvmapp", SHA256: shaV1, Size: int64(len(pkgBytesV1))}
			if serveV2 {
				pkg = IndexPackage{Manifest: manV2, URL: srvURL + "/demo-v2.pvmapp", SHA256: shaV2, Size: int64(len(pkgBytesV2))}
			}
			idxBytes, _ := json.Marshal(Index{Schema: SchemaV1, Packages: []IndexPackage{pkg}})
			if r.URL.Path == "/index.json" {
				_, _ = w.Write(idxBytes)
				return
			}
			sig, _ := SignSSHSIG(priv, NamespaceIndex, idxBytes)
			_, _ = w.Write(sig)
		case "/demo-v1.pvmapp":
			_, _ = w.Write(pkgBytesV1)
		case "/demo-v2.pvmapp":
			_, _ = w.Write(pkgBytesV2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	st := NewStore(p)
	if _, err := st.AddSource("community", srvURL+"/index.json", string(pub)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SyncSource(context.Background(), "community"); err != nil {
		t.Fatal(err)
	}
	// Available in catalog before local install.
	if a, ok := st.Get("demo-cli"); !ok || a.Installed || a.Origin != "source:community" {
		t.Fatalf("Get(demo-cli) = %+v, %v", a, ok)
	}
	// EnsureInstalled downloads, verifies SHA256, and unpacks.
	appV1, err := st.EnsureInstalled(context.Background(), "demo-cli")
	if err != nil {
		t.Fatal(err)
	}
	if !appV1.Installed || appV1.Version != "1.0.0" || appV1.FilesDir == "" {
		t.Fatalf("appV1 = %+v", appV1)
	}
	if err := st.SaveVMReceipt("dev1", appV1, "0.9.1"); err != nil {
		t.Fatal(err)
	}
	// Syncing v2 silently updates host recipe and flags dev1 for migration (1.0.0 < 2.0.0).
	serveV2 = true
	if _, err := st.SyncSource(context.Background(), "community"); err != nil {
		t.Fatal(err)
	}
	appV2, ok := st.Get("demo-cli")
	if !ok || appV2.Version != "2.0.0" {
		t.Fatalf("expected silent host upgrade to 2.0.0, got %+v", appV2)
	}
	vmApps := st.VMInstalledStatus("dev1", []string{"demo-cli"})
	if len(vmApps) != 1 || !vmApps[0].NeedsMigration || vmApps[0].PluginVersion != "1.0.0" || vmApps[0].AppVersion != "0.9.1" {
		t.Fatalf("vmApps = %+v", vmApps)
	}

	// Collision with builtin firefox requires --override.
	ffDir := makeTestPluginDir(t, "firefox", "1.0.0", "")
	ffPkg := filepath.Join(t.TempDir(), "firefox_1.0.0.pvmapp")
	if _, _, err := PackDir(ffDir, ffPkg); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InstallPlugin(context.Background(), ffPkg, "", true, false); err == nil || !strings.Contains(err.Error(), "--override") {
		t.Fatalf("expected --override error for builtin firefox, got %v", err)
	}
	info, err := st.InstallPlugin(context.Background(), ffPkg, "", true, true)
	if err != nil || info.Overridden != OriginBuiltin {
		t.Fatalf("override install = %+v, err=%v", info, err)
	}
	if err := st.RemovePlugin("firefox"); err != nil {
		t.Fatal(err)
	}
	if a, ok := st.Get("firefox"); !ok || a.Origin != OriginBuiltin {
		t.Fatalf("expected builtin firefox restored after RemovePlugin, got %+v", a)
	}
}
