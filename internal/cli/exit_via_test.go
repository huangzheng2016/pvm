package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestExitTestDirectAndNoExit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	origURL := warpTCPURL
	warpTCPURL = srv.URL
	defer func() { warpTCPURL = origURL }()

	if code := exitTest([]string{"direct"}); code != 0 {
		t.Fatalf("exitTest(direct) = %d, want 0", code)
	}
	if code := exitTest([]string{"default"}); code != 0 {
		t.Fatalf("exitTest(default -> direct) = %d, want 0", code)
	}
	if code := exitTest([]string{"noexit"}); code == 0 {
		t.Fatalf("exitTest(noexit) = 0, want non-zero")
	}
}

func TestExitTestRuleGroup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	origURL := warpTCPURL
	warpTCPURL = srv.URL
	defer func() { warpTCPURL = origURL }()

	cs, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := cs.Ensure(cluster.DefaultClusterID)
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.SetRuleGroup(cl.ID, "direct-only", []rules.Rule{
		{Type: rules.DomainSuffix, Pattern: "example.com", Action: rules.Direct},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cs.SetRuleGroup(cl.ID, "blocked-only", []rules.Rule{
		{Type: rules.DomainSuffix, Pattern: "example.com", Action: rules.Proxy, Exit: exit.RouteNoExit},
	}); err != nil {
		t.Fatal(err)
	}

	if code := exitTest([]string{"direct-only"}); code != 0 {
		t.Fatalf("exitTest(direct-only rule group) = %d, want 0", code)
	}
	if code := exitTest([]string{"blocked-only"}); code == 0 {
		t.Fatalf("exitTest(blocked-only rule group) = 0, want non-zero")
	}
}
