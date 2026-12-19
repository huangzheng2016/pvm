package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/apps"
)

func TestAppPluginAuthoringCLI(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "signing-key")
	code, out := captureStdout(t, func() int {
		return CmdApp([]string{"plugin", "keygen", "--out", keyPath, "--comment", "test@example.com"})
	})
	if code != 0 || !strings.Contains(out, "SHA256:") {
		t.Fatalf("keygen failed (%d): %s", code, out)
	}

	srcDir := filepath.Join(dir, "demo")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	man := apps.Manifest{
		Schema:      apps.SchemaV1,
		ID:          "demo-app",
		Version:     "1.0.0",
		Name:        "Demo App",
		Description: "Demo plugin",
		Homepage:    "https://example.com/demo",
		Source:      "community",
		Start:       "demo-app",
	}
	mb, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(srcDir, "manifest.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "install.sh"), []byte("echo hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "uninstall.sh"), []byte("echo bye\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	archive := filepath.Join(dir, "demo-app_1.0.0.pvmapp")
	code, out = captureStdout(t, func() int {
		return CmdApp([]string{"plugin", "pack", srcDir, "--out", archive})
	})
	if code != 0 || !strings.Contains(out, "sha256:") {
		t.Fatalf("pack failed (%d): %s", code, out)
	}

	code, out = captureStdout(t, func() int {
		return CmdApp([]string{"plugin", "sign", archive, "--key", keyPath})
	})
	if code != 0 || !strings.Contains(out, "signed ") {
		t.Fatalf("sign failed (%d): %s", code, out)
	}

	code, out = captureStdout(t, func() int {
		return CmdApp([]string{"plugin", "verify", archive, "--key", keyPath + ".pub"})
	})
	if code != 0 || !strings.Contains(out, "verified ") {
		t.Fatalf("verify failed (%d): %s", code, out)
	}
}

func TestAppSourcePluginAndUpgradeCLI(t *testing.T) {
	var calls []string
	fakeVMDaemonWith(t, func(w http.ResponseWriter, r *http.Request) bool {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/sources":
			fmt.Fprint(w, `[{"name":"official","url":"https://example.com/index.json","fingerprint":"SHA256:abc","builtin":true,"app_count":3}]`)
		case "POST /v1/apps/sources":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"name":"custom","url":"https://example.com/custom.json","fingerprint":"SHA256:xyz"}`)
		case "POST /v1/apps/sources/sync":
			fmt.Fprint(w, `{"sources":[{"name":"official","app_count":3}]}`)
		case "DELETE /v1/apps/sources/custom":
			fmt.Fprint(w, `{"removed":"custom"}`)
		case "GET /v1/apps/plugins":
			fmt.Fprint(w, `[{"id":"firefox","name":"Firefox","version":"builtin","origin":"builtin","installed":true,"window":true}]`)
		case "POST /v1/apps/plugins/install":
			fmt.Fprint(w, `{"id":"codex","name":"Codex CLI","version":"1.0.0","origin":"source:official","installed":true}`)
		case "DELETE /v1/apps/plugins/codex":
			fmt.Fprint(w, `{"removed":"codex"}`)
		case "GET /v1/vms/dev1/apps/installed":
			fmt.Fprint(w, `[{"id":"codex","name":"Codex CLI","origin":"source:official","plugin_version":"1.0.0","can_upgrade":true}]`)
		case "POST /v1/vms/dev1/apps/upgrade":
			fmt.Fprintln(w, `{"app":"codex","state":"upgrading"}`)
			fmt.Fprintln(w, `{"app":"codex","state":"upgraded"}`)
			fmt.Fprintln(w, `{"done":true,"installed":["codex"]}`)
		default:
			return false
		}
		return true
	}, "dev1")

	for _, argv := range [][]string{
		{"source", "ls"},
		{"source", "add", "custom", "https://example.com/custom.json", "--key", "ecdsa-sha2-nistp384 AAAA"},
		{"source", "sync"},
		{"source", "rm", "custom"},
		{"plugin", "ls"},
		{"plugin", "install", "codex"},
		{"plugin", "rm", "codex"},
		{"upgrade", "dev1", "--all", "-y"},
	} {
		code, out := captureStdout(t, func() int { return CmdApp(argv) })
		if code != 0 {
			t.Fatalf("pvm app %v failed (%d): %s", argv, code, out)
		}
	}
}
