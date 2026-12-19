package daemon

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestExitAndRuleGroupsNamespaceAndNesting(t *testing.T) {
	home := t.TempDir()
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cs, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Ensure(cluster.DefaultClusterID); err != nil {
		t.Fatal(err)
	}
	exitsDir := filepath.Join(home, "exits")
	for _, name := range []string{"exit1", "exit2"} {
		if err := exit.SaveEntry(exitsDir, &exit.Entry{Name: name, Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(p, nil, nil, "", cs)
	mux := srv.handler()

	do := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Create exit group us-pool.
	if rec := do("PUT", "/v1/exit-groups/us-pool", map[string]any{"members": []string{"exit1", "exit2"}}); rec.Code != 200 {
		t.Fatalf("PUT exit-group us-pool = %d: %s", rec.Code, rec.Body.String())
	}
	// Namespace collision: cannot create rule group with same name as exit or exit group.
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "us-pool"}); rec.Code == 201 {
		t.Fatalf("rule group collided with exit group: %s", rec.Body.String())
	}
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "exit1"}); rec.Code == 201 {
		t.Fatalf("rule group collided with exit: %s", rec.Body.String())
	}
	// Create two rule groups.
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "work-rules"}); rec.Code != 201 {
		t.Fatalf("POST route-groups work-rules = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do("POST", "/v1/route-groups", map[string]string{"name": "other-rules"}); rec.Code != 201 {
		t.Fatalf("POST route-groups other-rules = %d: %s", rec.Code, rec.Body.String())
	}
	// Cannot create exit group colliding with rule group.
	if rec := do("PUT", "/v1/exit-groups/work-rules", map[string]any{"members": []string{"exit1"}}); rec.Code == 200 {
		t.Fatalf("exit group collided with rule group: %s", rec.Body.String())
	}
	// Rule group can route to exit group us-pool, and cannot nest other-rules.
	if err := srv.checkRuleExit("us-pool"); err != nil {
		t.Fatalf("checkRuleExit(us-pool): %v", err)
	}
	if err := srv.checkRuleExit("other-rules"); err == nil {
		t.Fatal("nested rule group should be rejected")
	}
	// regionExit returns primary member for exit group and "" for rule group.
	if got := srv.regionExit("us-pool"); got != "exit1" {
		t.Fatalf("regionExit(us-pool) = %q, want exit1", got)
	}
	if got := srv.regionExit("work-rules"); got != "" {
		t.Fatalf("regionExit(work-rules) = %q, want empty", got)
	}
	// gatewayConfigFromCluster expands us-pool members into Exits and ExitGroups.
	cl := cs.Get(cluster.DefaultClusterID)
	cl.DefaultExit = "us-pool"
	raw := gatewayConfigFromCluster(srv, cl)
	var doc struct {
		Exits      map[string]any      `json:"exits"`
		ExitGroups map[string][]string `json:"exit_groups"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Exits) != 2 || len(doc.ExitGroups["us-pool"]) != 2 {
		t.Fatalf("gateway config did not expand exit group: %s", string(raw))
	}
}

func TestLegacyGlobalRulesStayActiveUntilCleared(t *testing.T) {
	home := t.TempDir()
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cs, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Ensure(cluster.DefaultClusterID); err != nil {
		t.Fatal(err)
	}
	exitsDir := filepath.Join(home, "exits")
	if err := exit.SaveEntry(exitsDir, &exit.Entry{Name: "exit1", Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
		t.Fatal(err)
	}
	if err := exit.SaveGroup(p.ExitGroupsFile(), exitsDir, exit.Group{Name: "us-pool", Members: []string{"exit1"}}); err != nil {
		t.Fatal(err)
	}
	legacy := []rules.Rule{
		{Type: rules.DomainSuffix, Pattern: "blocked.example", Action: rules.Proxy, Exit: "noexit"},
		{Type: rules.DomainSuffix, Pattern: "corp.example", Action: rules.Proxy, Exit: "us-pool"},
	}
	if err := cs.SetRules(cluster.DefaultClusterID, legacy); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(p, nil, nil, "", cs)
	mux := srv.handler()

	// POST /v1/routes must no longer exist.
	reqPost := httptest.NewRequest("POST", "/v1/routes", strings.NewReader(`{"type":"domain-suffix","pattern":"example.com","action":"direct"}`))
	recPost := httptest.NewRecorder()
	mux.ServeHTTP(recPost, reqPost)
	if recPost.Code != 405 && recPost.Code != 404 {
		t.Fatalf("POST /v1/routes = %d: %s", recPost.Code, recPost.Body.String())
	}

	// GET /v1/routes returns legacy rules in legacy_rules (and omits rules).
	recGet := httptest.NewRecorder()
	mux.ServeHTTP(recGet, httptest.NewRequest("GET", "/v1/routes", nil))
	if recGet.Code != 200 {
		t.Fatalf("GET /v1/routes = %d: %s", recGet.Code, recGet.Body.String())
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(recGet.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, hasOld := got["rules"]; hasOld {
		t.Fatalf("GET /v1/routes still returned 'rules': %s", recGet.Body.String())
	}
	var gotLegacy []rules.Rule
	if err := json.Unmarshal(got["legacy_rules"], &gotLegacy); err != nil || len(gotLegacy) != 2 {
		t.Fatalf("legacy_rules = %+v (err=%v)", gotLegacy, err)
	}

	// Gateway config still enforces legacy rules before clear.
	var gwDoc struct {
		Rules []rules.Rule `json:"rules"`
	}
	if err := json.Unmarshal(gatewayConfigFromCluster(srv, cs.Get(cluster.DefaultClusterID)), &gwDoc); err != nil {
		t.Fatal(err)
	}
	if len(gwDoc.Rules) != 2 {
		t.Fatalf("gateway config rules before clear = %+v, want 2", gwDoc.Rules)
	}

	// Removing exit group referenced by legacy rule is refused with clear hint.
	recRm := httptest.NewRecorder()
	mux.ServeHTTP(recRm, httptest.NewRequest("DELETE", "/v1/exit-groups/us-pool", nil))
	if recRm.Code != 409 || !strings.Contains(recRm.Body.String(), "pvm route legacy clear -y") {
		t.Fatalf("DELETE /v1/exit-groups/us-pool = %d: %s", recRm.Code, recRm.Body.String())
	}

	// DELETE /v1/routes clears all legacy global rules.
	recClr := httptest.NewRecorder()
	mux.ServeHTTP(recClr, httptest.NewRequest("DELETE", "/v1/routes", nil))
	if recClr.Code != 200 {
		t.Fatalf("DELETE /v1/routes = %d: %s", recClr.Code, recClr.Body.String())
	}
	if len(cs.Get(cluster.DefaultClusterID).Rules) != 0 {
		t.Fatalf("clusters.json still has legacy rules after clear: %+v", cs.Get(cluster.DefaultClusterID).Rules)
	}
	gwDoc.Rules = nil
	if err := json.Unmarshal(gatewayConfigFromCluster(srv, cs.Get(cluster.DefaultClusterID)), &gwDoc); err != nil {
		t.Fatal(err)
	}
	if len(gwDoc.Rules) != 0 {
		t.Fatalf("gateway config still has rules after clear: %+v", gwDoc.Rules)
	}
}
