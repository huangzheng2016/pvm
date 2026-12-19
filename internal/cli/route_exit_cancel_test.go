package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func captureOutput(t *testing.T, fn func() int) (code int, stdout, stderr string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = wOut, wErr
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()

	var outBuf, errBuf bytes.Buffer
	doneOut := make(chan struct{})
	doneErr := make(chan struct{})
	go func() { _, _ = io.Copy(&outBuf, rOut); close(doneOut) }()
	go func() { _, _ = io.Copy(&errBuf, rErr); close(doneErr) }()

	code = fn()
	_ = wOut.Close()
	_ = wErr.Close()
	<-doneOut
	<-doneErr
	_ = rOut.Close()
	_ = rErr.Close()
	return code, outBuf.String(), errBuf.String()
}

func TestExitRmRefusesExitGroupRuleGroupAndLegacyRule(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	exitsDir := filepath.Join(home, "exits")
	for _, name := range []string{"exit1", "exit2"} {
		if err := exit.SaveEntry(exitsDir, &exit.Entry{Name: name, Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := exit.SaveGroup(p.ExitGroupsFile(), exitsDir, exit.Group{Name: "us-pool", Members: []string{"exit1", "exit2"}}); err != nil {
		t.Fatal(err)
	}

	// 1. Refused when exit is in an exit group.
	code, _, stderr := captureOutput(t, func() int { return exitRm([]string{"exit1"}) })
	if code == 0 || !strings.Contains(stderr, "us-pool") || !strings.Contains(stderr, "pvm exit group set|rm") {
		t.Fatalf("exitRm in exit group: code=%d stderr=%q", code, stderr)
	}
	if _, err := exit.LoadEntry(exitsDir, "exit1"); err != nil {
		t.Fatalf("exit1 was deleted despite refusal: %v", err)
	}

	// Remove exit group, add rule-group reference.
	if err := exit.RemoveGroup(p.ExitGroupsFile(), "us-pool"); err != nil {
		t.Fatal(err)
	}
	cs, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Ensure(cluster.DefaultClusterID); err != nil {
		t.Fatal(err)
	}
	if err := cs.CreateRuleGroup(cluster.DefaultClusterID, "work-rules"); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.AddGroupRule(cluster.DefaultClusterID, "work-rules", rules.Rule{Type: rules.Any, Pattern: "*", Action: rules.Proxy, Exit: "exit1"}, -1); err != nil {
		t.Fatal(err)
	}

	// 2. Refused when exit is referenced by a rule group.
	code, _, stderr = captureOutput(t, func() int { return exitRm([]string{"exit1"}) })
	if code == 0 || !strings.Contains(stderr, "work-rules") || !strings.Contains(stderr, "pvm route group remove-rule|rm") {
		t.Fatalf("exitRm in rule group: code=%d stderr=%q", code, stderr)
	}
	if _, err := exit.LoadEntry(exitsDir, "exit1"); err != nil {
		t.Fatalf("exit1 was deleted despite rule-group refusal: %v", err)
	}

	// Remove rule group, add legacy global rule reference.
	if err := cs.RemoveRuleGroup(cluster.DefaultClusterID, "work-rules"); err != nil {
		t.Fatal(err)
	}
	if err := cs.SetRules(cluster.DefaultClusterID, []rules.Rule{{Type: rules.DomainSuffix, Pattern: "example.com", Action: rules.Proxy, Exit: "exit1"}}); err != nil {
		t.Fatal(err)
	}

	// 3. Refused when exit is referenced by legacy global rules.
	code, _, stderr = captureOutput(t, func() int { return exitRm([]string{"exit1"}) })
	if code == 0 || !strings.Contains(stderr, "pvm route legacy clear -y") {
		t.Fatalf("exitRm in legacy rule: code=%d stderr=%q", code, stderr)
	}
	if _, err := exit.LoadEntry(exitsDir, "exit1"); err != nil {
		t.Fatalf("exit1 was deleted despite legacy-rule refusal: %v", err)
	}
}

func TestRouteLegacyClearAndCreateCancelDeleteCLI(t *testing.T) {
	var home string
	if runtime.GOOS == "windows" {
		home = t.TempDir()
	} else {
		var err error
		home, err = os.MkdirTemp("/tmp", "pvmcli-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(home) })
	}
	t.Setenv("PVM_HOME", home)
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}

	var gotCancelPath string
	var gotCleared bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/health":
			_, _ = w.Write([]byte(`{"ready":true}`))
		case r.Method == "GET" && r.URL.Path == "/v1/routes":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"default_exit": "direct",
				"vm_exits":     map[string]string{},
				"rule_groups":  map[string][]rules.Rule{"work-rules": {{Type: rules.DomainSuffix, Pattern: "example.com", Action: rules.Direct}}},
				"legacy_rules": []rules.Rule{{Type: rules.DomainSuffix, Pattern: "blocked.example", Action: rules.Proxy, Exit: "noexit"}},
				"paused":       map[string]bool{},
			})
		case r.Method == "DELETE" && r.URL.Path == "/v1/routes":
			gotCleared = true
			_, _ = w.Write([]byte(`{"cleared":1}`))
		case r.Method == "POST" && r.URL.Path == "/v1/create-jobs/dev9/cancel":
			gotCancelPath = r.URL.RequestURI()
			del := r.URL.Query().Get("delete") == "1"
			_ = json.NewEncoder(w).Encode(map[string]any{"cancelled": "dev9", "deleted": del})
		default:
			http.Error(w, "not found", 404)
		}
	})
	var ts *httptest.Server
	if runtime.GOOS == "windows" {
		ts = httptest.NewServer(handler)
		if err := os.WriteFile(p.DaemonAddr(), []byte(strings.TrimPrefix(ts.URL, "http://")), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.DaemonAdminToken(), []byte("test-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		ln, err := net.Listen("unix", p.DaemonSock())
		if err != nil {
			t.Fatal(err)
		}
		ts = httptest.NewUnstartedServer(handler)
		ts.Listener = ln
		ts.Start()
	}
	defer ts.Close()

	// Test `pvm create --delete` without `--cancel` is refused before daemon contact.
	code, _, stderr := captureOutput(t, func() int { return CmdCreate([]string{"--delete", "--name", "dev9"}) })
	if code == 0 || !strings.Contains(stderr, "--delete is only valid with --cancel") {
		t.Fatalf("create --delete without --cancel: code=%d stderr=%q", code, stderr)
	}

	// Test `pvm route add` and `pvm route rm` point to rule groups and legacy clear.
	c := daemon.NewClient(p)
	if !c.Healthy() {
		t.Fatal("mock daemon not reachable")
	}
	code, _, stderr = captureOutput(t, func() int { return CmdRoute([]string{"add", "direct", "--domain-suffix", "example.com"}) })
	if code == 0 || !strings.Contains(stderr, "pvm route group create") || !strings.Contains(stderr, "pvm route legacy clear -y") {
		t.Fatalf("route add: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = captureOutput(t, func() int { return CmdRoute([]string{"rm", "0"}) })
	if code == 0 || !strings.Contains(stderr, "pvm route group remove-rule") || !strings.Contains(stderr, "pvm route legacy clear -y") {
		t.Fatalf("route rm: code=%d stderr=%q", code, stderr)
	}

	// Test `pvm route ls` separates rule groups and legacy global rules.
	code, stdout, stderr := captureOutput(t, func() int { return CmdRoute([]string{"ls"}) })
	if code != 0 || !strings.Contains(stdout, "work-rules") || !strings.Contains(stdout, "Legacy global rules") || !strings.Contains(stdout, "pvm route legacy clear -y") {
		t.Fatalf("route ls: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Test `pvm route legacy clear -y`.
	code, stdout, stderr = captureOutput(t, func() int { return CmdRoute([]string{"legacy", "clear", "-y"}) })
	if code != 0 || !gotCleared || !strings.Contains(stdout, "cleared 1 legacy global rule") {
		t.Fatalf("route legacy clear -y: code=%d cleared=%v stdout=%q stderr=%q", code, gotCleared, stdout, stderr)
	}

	// Test `pvm create --cancel dev9 --delete --json`.
	jsonOutput = false
	code, stdout, stderr = captureOutput(t, func() int { return CmdCreate([]string{"--cancel", "dev9", "--delete", "--json"}) })
	jsonOutput = false
	var cancelOut struct {
		Status string `json:"status"`
		Data   struct {
			Cancelled string `json:"cancelled"`
			Deleted   bool   `json:"deleted"`
		} `json:"data"`
	}
	if code != 0 || gotCancelPath != "/v1/create-jobs/dev9/cancel?delete=1" || json.Unmarshal([]byte(stdout), &cancelOut) != nil || cancelOut.Status != "completed" || cancelOut.Data.Cancelled != "dev9" || !cancelOut.Data.Deleted {
		t.Fatalf("create --cancel --delete --json: code=%d path=%q stdout=%q stderr=%q", code, gotCancelPath, stdout, stderr)
	}
}
