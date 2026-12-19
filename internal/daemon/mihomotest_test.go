package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/gateway"
	"gopkg.in/yaml.v3"
)

func TestMihomoNodeTest(t *testing.T) {
	f := newMihomoFixture(t)
	if code, out := f.call("POST", "/v1/exits/import", map[string]any{"name": "my-sub", "subscription": f.link, "chain": []string{"HK 01", "JP 01"}}); code != 201 {
		t.Fatalf("import = %d %v", code, out)
	}
	var gotCfg string
	var gotSpeed bool
	f.s.mihomoNodeTest = func(_ context.Context, cfg []byte, ports int, speed bool) ([]gateway.NodeTest, error) {
		gotCfg, gotSpeed = string(cfg), speed
		res := make([]gateway.NodeTest, ports)
		for i := range res {
			res[i] = gateway.NodeTest{Port: 26000 + i, Reachable: i != 1, LatencyMS: 100 + i}
			if speed && res[i].Reachable {
				res[i].Mbps = 50
			}
			if !res[i].Reachable {
				res[i].Error = "timed out"
			}
		}
		return res, nil
	}

	// never tested: the nodes view has no health, but the next update
	if code, out := f.call("GET", "/v1/exits/my-sub/nodes", nil); code != 200 || out["health"] != nil || out["next_update"] == nil {
		t.Fatalf("nodes before a test = %d %v", code, out)
	}

	code, out := f.call("POST", "/v1/exits/my-sub/nodes/test", map[string]any{"speed": true})
	if code != 200 {
		t.Fatalf("test = %d %v", code, out)
	}
	if !gotSpeed {
		t.Fatal("speed was not asked for")
	}
	// one listener per node and one for the chain; nothing leaves
	// through the core otherwise, and the nodes are tested alone
	var cfg struct {
		Proxies   []map[string]any `yaml:"proxies"`
		Listeners []map[string]any `yaml:"listeners"`
		Rules     []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(gotCfg), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Listeners) != 4 || cfg.Listeners[3]["proxy"] != "pvm-test-hop-1" || cfg.Rules[0] != "MATCH,REJECT" {
		t.Fatalf("test config: %+v", cfg)
	}
	for _, p := range cfg.Proxies {
		name := p["name"].(string)
		if !strings.HasPrefix(name, "pvm-test-hop-") && p["dialer-proxy"] != nil {
			t.Errorf("node %s is tested through another: %v", name, p)
		}
	}
	if strings.Contains(gotCfg, "socks-port") || strings.Contains(gotCfg, "10553") {
		t.Errorf("the test core would take the exit core's ports:\n%s", gotCfg)
	}
	nodes := out["nodes"].([]any)
	if len(nodes) != 3 || nodes[1].(map[string]any)["reachable"] != false || nodes[0].(map[string]any)["mbps"] != 50.0 {
		t.Fatalf("result nodes = %v", nodes)
	}
	if ch := out["chain_health"].(map[string]any); ch["reachable"] != true {
		t.Fatalf("chain = %v", ch)
	}

	// a check of latency alone keeps the bandwidth measured before
	time.Sleep(10 * time.Millisecond)
	f.s.checkDueNodes(context.Background(), time.Now().Add(nodeCheckEvery))
	if gotSpeed {
		t.Fatal("the periodic check measured bandwidth")
	}
	rep := f.s.loadNodeReport("my-sub")
	if h := rep.Nodes["HK 01"]; h.Mbps != 50 || h.SpeedAt.IsZero() || !h.TestedAt.After(h.SpeedAt) {
		t.Fatalf("after a latency check: %+v", h)
	}
	// and a check before it is due does nothing
	gotCfg = ""
	f.s.checkDueNodes(context.Background(), time.Now())
	if gotCfg != "" {
		t.Fatal("checked the nodes again before nodeCheckEvery")
	}

	code, out = f.call("GET", "/v1/exits/my-sub/nodes", nil)
	if code != 200 || out["health"] == nil {
		t.Fatalf("nodes after a test = %d %v", code, out)
	}

	// subset test (--node) updates only the requested node and preserves other nodes
	code, out = f.call("POST", "/v1/exits/my-sub/nodes/test", map[string]any{"nodes": []string{"JP 01"}, "speed": false})
	if code != 200 {
		t.Fatalf("subset test = %d %v", code, out)
	}
	if out["icmp_supported"] != false {
		t.Fatalf("expected icmp_supported=false, got %v", out["icmp_supported"])
	}
	rep = f.s.loadNodeReport("my-sub")
	if rep.Nodes["HK 01"].Mbps != 50 {
		t.Fatalf("subset test lost untouched node HK 01: %+v", rep.Nodes["HK 01"])
	}
	if !rep.Nodes["JP 01"].Reachable {
		t.Fatalf("subset test did not update JP 01: %+v", rep.Nodes["JP 01"])
	}

	// removing the exit removes its test
	f.call("DELETE", "/v1/exits/my-sub/mihomo", nil)
	if f.s.loadNodeReport("my-sub") != nil {
		t.Fatal("the test of a removed exit stayed")
	}
}
