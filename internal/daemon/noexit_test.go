package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func postRoute(s *Server, path, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("POST", path, strings.NewReader(body)))
	return rr
}

func TestVMRouteTargets(t *testing.T) {
	s := newPushTestServer(t)
	if _, err := s.Clusters.Ensure(1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clusters.AddVM(1, "dev1"); err != nil {
		t.Fatal(err)
	}
	exits := filepath.Join(s.P.Home, "exits")
	if err := exit.SaveEntry(exits, &exit.Entry{Name: "my-exit", Server: "vps.example.com:443", Token: "YOUR_TOKEN", Transport: "udp"}); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []*vm.Spec{
		{Name: "dev1", Role: "user", User: "pvm", ClusterID: 1},
		{Name: s.Clusters.Get(1).Gateway, Role: "gateway", User: "pvmgw"},
	} {
		if err := os.MkdirAll(s.P.VMDir(spec.Name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := spec.Save(s.P); err != nil {
			t.Fatal(err)
		}
	}
	// stopped VM, no gateway running: the route is only saved
	for _, c := range []struct {
		via, stored string
		own         bool
	}{
		{"my-exit", "my-exit", true},
		{"noexit", "noexit", true},
		{"default", "", false},
		{"direct", "direct", true},
	} {
		if rr := postRoute(s, "/v1/vms/dev1/route", `{"via":"`+c.via+`"}`); rr.Code != 200 {
			t.Fatalf("via %s: %d %s", c.via, rr.Code, rr.Body.String())
		}
		got, own := s.Clusters.Get(1).VMExits["dev1"]
		if got != c.stored || own != c.own {
			t.Fatalf("via %s stored %q (own %v), want %q (own %v)", c.via, got, own, c.stored, c.own)
		}
	}
	for _, via := range []string{"", "gone-exit"} {
		if rr := postRoute(s, "/v1/vms/dev1/route", `{"via":"`+via+`"}`); rr.Code != 400 {
			t.Fatalf("via %q must be refused: %d %s", via, rr.Code, rr.Body.String())
		}
	}
	if rr := postRoute(s, "/v1/vms/dev1/route", `{}`); rr.Code != 400 {
		t.Fatalf("a missing via must be refused: %d", rr.Code)
	}
	for _, via := range []string{"", "default"} {
		if rr := postRoute(s, "/v1/routes/default", `{"via":"`+via+`"}`); rr.Code != 400 {
			t.Fatalf("default route via %q must be refused: %d %s", via, rr.Code, rr.Body.String())
		}
	}
	// an exit saved as noexit before the name was reserved
	if err := os.WriteFile(filepath.Join(exits, "noexit.json"), []byte(`{"name":"noexit","server":"vps.example.com:443"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if rr := postRoute(s, "/v1/vms/dev1/route", `{"via":"noexit"}`); rr.Code != 400 || !strings.Contains(rr.Body.String(), "reserves for routes") {
		t.Fatalf("an exit named noexit must refuse the route: %d %s", rr.Code, rr.Body.String())
	}
}

func TestReservedExitNamesRefused(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"direct", "noexit", "default"} {
		if err := exit.SaveEntry(dir, &exit.Entry{Name: name}); err == nil {
			t.Fatalf("exit name %s must be refused", name)
		}
	}
}

func TestGatewayConfigPausesVMsWithoutExit(t *testing.T) {
	s := newPushTestServer(t)
	if _, err := s.Clusters.Ensure(1); err != nil {
		t.Fatal(err)
	}
	if err := exit.SaveEntry(filepath.Join(s.P.Home, "exits"), &exit.Entry{Name: "my-exit", Server: "vps.example.com:443", Token: "YOUR_TOKEN", Transport: "udp"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dev1", "dev2", "dev3", "dev4"} {
		if _, err := s.Clusters.AddVM(1, name); err != nil {
			t.Fatal(err)
		}
	}
	for name, via := range map[string]string{"dev1": "noexit", "dev2": "gone-exit", "dev3": "direct"} {
		if err := s.Clusters.SetVMExit(1, name, via); err != nil {
			t.Fatal(err)
		}
	}
	paused := func() []string {
		var doc struct {
			Paused  map[string]bool   `json:"paused"`
			VMExits map[string]string `json:"vm_exits"`
			Exits   map[string]any    `json:"exits"`
		}
		if err := json.Unmarshal(gatewayConfigFromCluster(s, s.Clusters.Get(1)), &doc); err != nil {
			t.Fatal(err)
		}
		if _, ok := doc.Exits["noexit"]; ok {
			t.Fatal("noexit must never reach the gateway as an exit")
		}
		var out []string
		for name, on := range doc.Paused {
			if on {
				out = append(out, name)
			}
		}
		slices.Sort(out)
		return out
	}
	if err := s.Clusters.SetDefaultExit(1, "my-exit"); err != nil {
		t.Fatal(err)
	}
	if got := paused(); !slices.Equal(got, []string{"dev1", "dev2"}) {
		t.Fatalf("paused %v, want the noexit VM and the VM on an unregistered exit", got)
	}
	if err := s.Clusters.SetDefaultExit(1, "noexit"); err != nil {
		t.Fatal(err)
	}
	if got := paused(); !slices.Equal(got, []string{"dev1", "dev2", "dev4"}) {
		t.Fatalf("paused %v, want the VMs following a noexit default too", got)
	}
	if len(s.Clusters.Get(1).Paused) != 0 {
		t.Fatal("the stored pause state must not change")
	}
}

// A proxy rule takes a registered exit or noexit, which blocks the matched
// destinations; noexit never reaches the gateway as an exit.
func TestRouteRuleTargets(t *testing.T) {
	s := newPushTestServer(t)
	if _, err := s.Clusters.Ensure(1); err != nil {
		t.Fatal(err)
	}
	exits := filepath.Join(s.P.Home, "exits")
	if err := exit.SaveEntry(exits, &exit.Entry{Name: "my-exit", Server: "vps.example.com:443", Token: "YOUR_TOKEN", Transport: "udp"}); err != nil {
		t.Fatal(err)
	}
	for _, via := range []string{"noexit", "my-exit"} {
		if err := s.checkRuleExit(via); err != nil {
			t.Fatalf("via %s: %v", via, err)
		}
	}
	// POST /v1/routes is retired; rules are added via named rule groups.
	if rr := postRoute(s, "/v1/routes", `{"type":"domain-suffix","pattern":"example.com","action":"direct"}`); rr.Code != 405 && rr.Code != 404 {
		t.Fatalf("POST /v1/routes must be retired: %d %s", rr.Code, rr.Body.String())
	}
	if err := s.Clusters.CreateRuleGroup(1, "g1"); err != nil {
		t.Fatal(err)
	}
	// refused before anything is saved or pushed
	for _, via := range []string{"", "direct", "default", "gone-exit"} {
		rr := postRoute(s, "/v1/route-groups/g1/rules", `{"type":"domain-suffix","pattern":"example.com","action":"proxy","via":"`+via+`"}`)
		if rr.Code != 400 {
			t.Fatalf("via %q must be refused: %d %s", via, rr.Code, rr.Body.String())
		}
	}
	if err := s.Clusters.SetRules(1, []rules.Rule{
		{Type: rules.DomainSuffix, Pattern: "example.com", Action: rules.Proxy, Exit: "noexit"},
		{Type: rules.CIDR, Pattern: "198.51.100.0/24", Action: rules.Proxy, Exit: "my-exit"},
	}); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Exits map[string]any `json:"exits"`
	}
	if err := json.Unmarshal(gatewayConfigFromCluster(s, s.Clusters.Get(1)), &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.Exits["noexit"]; ok || len(doc.Exits) != 1 {
		t.Fatalf("gateway exits = %v, want my-exit only", doc.Exits)
	}
	// an exit saved as noexit before the name was reserved
	if err := os.WriteFile(filepath.Join(exits, "noexit.json"), []byte(`{"name":"noexit","server":"vps.example.com:443"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.checkRuleExit("noexit"); err == nil || !strings.Contains(err.Error(), "reserves for routes") {
		t.Fatalf("an exit named noexit must refuse the rule: %v", err)
	}
}
