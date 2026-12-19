package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func buildTestPluginArchive(t *testing.T, id, version, migrateBelow string) (string, apps.Manifest, string) {
	t.Helper()
	src := t.TempDir()
	man := apps.Manifest{
		Schema:       apps.SchemaV1,
		ID:           id,
		Version:      version,
		Name:         "Demo " + id,
		Description:  "Demo plugin",
		Homepage:     "https://example.com/" + id,
		Source:       "community",
		Window:       false,
		Start:        id,
		MigrateBelow: migrateBelow,
	}
	b, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "manifest.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "install.sh"), []byte("echo install\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "uninstall.sh"), []byte("echo uninstall\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "upgrade.sh"), []byte("echo upgrade\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(t.TempDir(), id+"_"+version+".pvmapp")
	gotMan, sum, err := apps.PackDir(src, outPath)
	if err != nil {
		t.Fatal(err)
	}
	return outPath, gotMan, sum
}

func TestAppPluginEndpointsAndMigration(t *testing.T) {
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	s := &Server{P: p, vms: map[string]*vm.Spec{}}
	spec := &vm.Spec{Name: "dev1", Image: "ubuntu:24.04", Role: "user", User: "pvm"}
	if err := os.MkdirAll(p.VMDir("dev1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := spec.Save(p); err != nil {
		t.Fatal(err)
	}

	priv, pub, _, err := apps.GenerateSigningKey("test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	pkgPath, man, sum := buildTestPluginArchive(t, "demo-cli", "1.2.0", "1.2.0")
	pkgBytes, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Fatal(err)
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			idx := apps.Index{
				Schema: apps.SchemaV1,
				Packages: []apps.IndexPackage{{
					Manifest: man,
					URL:      srv.URL + "/demo-cli_1.2.0.pvmapp",
					SHA256:   sum,
				}},
			}
			b, _ := json.Marshal(idx)
			w.Write(b)
		case "/index.json.sig":
			idx := apps.Index{
				Schema: apps.SchemaV1,
				Packages: []apps.IndexPackage{{
					Manifest: man,
					URL:      srv.URL + "/demo-cli_1.2.0.pvmapp",
					SHA256:   sum,
				}},
			}
			b, _ := json.Marshal(idx)
			sig, err := apps.SignSSHSIG(priv, apps.NamespaceIndex, b)
			if err != nil {
				t.Fatal(err)
			}
			w.Write(sig)
		case "/demo-cli_1.2.0.pvmapp":
			w.Write(pkgBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	h := s.handler()

	// Add source
	addBody, _ := json.Marshal(map[string]string{
		"name":       "custom",
		"url":        srv.URL + "/index.json",
		"public_key": string(pub),
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/apps/sources", bytes.NewReader(addBody)))
	if rec.Code != 201 {
		t.Fatalf("POST /v1/apps/sources = %d: %s", rec.Code, rec.Body)
	}

	// Sync custom source
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/apps/sources/sync", bytes.NewBufferString(`{"name":"custom"}`)))
	if rec.Code != 200 {
		t.Fatalf("POST /v1/apps/sources/sync = %d: %s", rec.Code, rec.Body)
	}

	// GET /v1/apps/plugins includes demo-cli
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/apps/plugins", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /v1/apps/plugins = %d: %s", rec.Code, rec.Body)
	}
	var plugins []apps.PluginInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &plugins); err != nil {
		t.Fatal(err)
	}
	foundDemo := false
	for _, pl := range plugins {
		if pl.ID == "demo-cli" {
			foundDemo = true
			if pl.Origin != "source:custom" || pl.Installed {
				t.Fatalf("unexpected demo-cli plugin info: %+v", pl)
			}
		}
	}
	if !foundDemo {
		t.Fatalf("demo-cli missing from /v1/apps/plugins: %+v", plugins)
	}

	// Install plugin from synced source
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/apps/plugins/install", bytes.NewBufferString(`{"target":"demo-cli"}`)))
	if rec.Code != 200 {
		t.Fatalf("POST /v1/apps/plugins/install = %d: %s", rec.Code, rec.Body)
	}

	// Override collision on built-in firefox without override returns 409
	ffPkg, _, _ := buildTestPluginArchive(t, "firefox", "2.0.0", "")
	ovBody, _ := json.Marshal(map[string]any{"target": ffPkg, "allow_unsigned": true})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/apps/plugins/install", bytes.NewReader(ovBody)))
	if rec.Code != 409 {
		t.Fatalf("expected 409 for built-in override without flag, got %d: %s", rec.Code, rec.Body)
	}

	// Save an older receipt (1.0.0) in dev1 and verify GET /v1/vms/dev1/apps/installed reports needs_migration=true
	oldApp := apps.App{ID: "demo-cli", Name: "Demo demo-cli", Origin: "source:custom", Version: "1.0.0", Start: "demo-cli", UpgradeScript: "echo up\n"}
	if err := s.appStore().SaveVMReceipt("dev1", oldApp, "0.9.0"); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/vms/dev1/apps/installed", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /v1/vms/dev1/apps/installed = %d: %s", rec.Code, rec.Body)
	}
	var statuses []apps.VMAppInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &statuses); err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || statuses[0].ID != "demo-cli" || !statuses[0].NeedsMigration || !statuses[0].CanUpgrade {
		t.Fatalf("unexpected VM installed statuses: %+v", statuses)
	}

	// Remove plugin & source
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/v1/apps/plugins/demo-cli", nil))
	if rec.Code != 200 {
		t.Fatalf("DELETE /v1/apps/plugins/demo-cli = %d: %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/v1/apps/sources/custom", nil))
	if rec.Code != 200 {
		t.Fatalf("DELETE /v1/apps/sources/custom = %d: %s", rec.Code, rec.Body)
	}
}
