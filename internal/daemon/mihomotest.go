package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/gateway"
	"github.com/huangzheng2016/pvm/internal/mihomo"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/proxyimport"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// nodeCheckEvery is how often the daemon checks the reachability and
// latency of every node of the Mihomo exits while the gateway runs.
// Bandwidth costs traffic, so it is measured only when asked.
const nodeCheckEvery = 30 * time.Minute

// NodeHealth is the last test of one node, or of an exit's chain.
type NodeHealth struct {
	Reachable bool      `json:"reachable"`
	LatencyMS int       `json:"latency_ms,omitempty"`
	Error     string    `json:"error,omitempty"`
	TestedAt  time.Time `json:"tested_at"`
	// Mbps is the bandwidth measured at SpeedAt, which a later check of
	// latency alone keeps.
	Mbps    float64   `json:"mbps,omitempty"`
	SpeedAt time.Time `json:"speed_at,omitzero"`
}

// NodeReport is the last test of every node of a Mihomo exit.
type NodeReport struct {
	TestedAt time.Time             `json:"tested_at"`
	Nodes    map[string]NodeHealth `json:"nodes"`
	// Chain is the chain as a whole, for an exit of more than one hop.
	Chain *NodeHealth `json:"chain,omitempty"`
}

func mihomoHealthPath(home, name string) string {
	return filepath.Join(home, "exits", "sources", name+".health.json")
}

// loadNodeReport is the exit's last test, nil before the first.
func (s *Server) loadNodeReport(name string) *NodeReport {
	raw, err := os.ReadFile(mihomoHealthPath(s.P.Home, name))
	if err != nil {
		return nil
	}
	var r NodeReport
	if json.Unmarshal(raw, &r) != nil {
		return nil
	}
	return &r
}

func toHealth(t gateway.NodeTest, now time.Time, speed bool, prev *NodeHealth) NodeHealth {
	h := NodeHealth{Reachable: t.Reachable, LatencyMS: t.LatencyMS, Error: t.Error, TestedAt: now}
	switch {
	case speed && t.Reachable:
		h.Mbps, h.SpeedAt = t.Mbps, now
	case !speed && prev != nil:
		h.Mbps, h.SpeedAt = prev.Mbps, prev.SpeedAt
	}
	return h
}

// testMihomoNodes tests every node of exit name, and its chain, through a
// test core on the gateway, records the result and returns it. Nodes the
// exit does not use are tested too, so that a better one can be picked.
func (s *Server) testMihomoNodes(ctx context.Context, name string, speed bool) (*NodeReport, error) {
	s.mihomoTestMu.Lock()
	defer s.mihomoTestMu.Unlock()
	s.mihomoMu.Lock()
	e, err := s.loadMihomoExit(name)
	var src *proxyimport.Source
	if err == nil {
		src, err = s.loadMihomoSource(name)
	}
	var cfg []byte
	var ports int
	var hops []string
	if err == nil {
		hops = e.Mihomo.Hops()
		cfg, ports, err = proxyimport.BuildMihomoTestConfig(src, hops)
	}
	s.mihomoMu.Unlock()
	if err != nil {
		return nil, err
	}
	run := s.mihomoNodeTest
	if run == nil {
		run = s.runNodeTestOnGateway
	}
	results, err := run(ctx, cfg, ports, speed)
	if err != nil {
		return nil, err
	}
	if len(results) != ports {
		return nil, fmt.Errorf("the node test returned %d results for %d listeners", len(results), ports)
	}
	now := time.Now().UTC()
	prev := s.loadNodeReport(name)
	rep := &NodeReport{TestedAt: now, Nodes: map[string]NodeHealth{}}
	for i, n := range src.Names() {
		var p *NodeHealth
		if prev != nil {
			if h, ok := prev.Nodes[n]; ok {
				p = &h
			}
		}
		rep.Nodes[n] = toHealth(results[i], now, speed, p)
	}
	if len(hops) > 1 {
		var p *NodeHealth
		if prev != nil {
			p = prev.Chain
		}
		h := toHealth(results[len(results)-1], now, speed, p)
		rep.Chain = &h
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := fsutil.AtomicWrite(mihomoHealthPath(s.P.Home, name), b, 0o600); err != nil {
		return nil, err
	}
	return rep, nil
}

// runNodeTestOnGateway hands the test config to pvm-gateway, which runs a
// short-lived core as nobody and measures each of its listeners.
func (s *Server) runNodeTestOnGateway(ctx context.Context, cfg []byte, ports int, speed bool) ([]gateway.NodeTest, error) {
	gw, clusterID, err := s.mihomoGateway()
	if err != nil {
		return nil, err
	}
	// an older pvm-gateway does not know the test
	if cl := s.Clusters.Get(clusterID); cl != nil {
		if err := s.deployGatewayAgentCtx(ctx, cl); err != nil {
			return nil, fmt.Errorf("update the gateway agent: %w", err)
		}
	}
	if out, err := s.sshRunCtx(ctx, gw, "test -x /usr/local/bin/pvm-mihomo && echo ok"); err != nil || strings.TrimSpace(out) != "ok" {
		if err := s.installMihomoBinary(gw); err != nil {
			return nil, err
		}
	}
	const remote = "/tmp/pvm-mihomo-test.yaml"
	// the config holds node credentials: written 0600 before its content
	write := "umask 077 && cat > " + remote
	if out, err := s.sshRunInputCtx(ctx, gw, write, string(cfg)); err != nil {
		return nil, fmt.Errorf("upload the test config: %v %s", err, strings.TrimSpace(out))
	}
	list := make([]string, ports)
	for i := range list {
		list[i] = strconv.Itoa(proxyimport.TestPortBase + i)
	}
	args := []string{"--config", remote, "--ports", strings.Join(list, ",")}
	if speed {
		args = append(args, "--speed")
	}
	out, err := s.sshRunCtx(ctx, gw, s.gatewayBinCmd("__mihomo-test", args...))
	if err != nil {
		_, _ = s.sshRun(gw, "rm -f "+remote)
		why := strings.TrimSpace(out)
		if i := strings.LastIndex(why, "\n"); i >= 0 {
			why = why[i+1:]
		}
		if why == "" {
			why = err.Error()
		}
		return nil, fmt.Errorf("node test on the gateway: %s", why)
	}
	var res []gateway.NodeTest
	if err := json.Unmarshal([]byte(lastLine(out)), &res); err != nil {
		return nil, fmt.Errorf("read the node test: %w", err)
	}
	return res, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// installMihomoBinary puts the pinned core on a gateway that has none,
// as after the gateway was made again.
func (s *Server) installMihomoBinary(gw *vm.Spec) error {
	bin, err := mihomo.EnsureBinary(s.P.Runtime, native.Arch, nil)
	if err != nil {
		return err
	}
	const tmp = "/tmp/pvm-mihomo.new"
	if err := s.scpTo(gw, bin, tmp); err != nil {
		return fmt.Errorf("upload mihomo binary: %w", err)
	}
	if out, err := s.sshRun(gw, "sudo install -m 0755 "+tmp+" /usr/local/bin/pvm-mihomo && rm -f "+tmp); err != nil {
		return fmt.Errorf("install mihomo binary: %v %s", err, strings.TrimSpace(out))
	}
	return nil
}

// nodeTestView is what `pvm exit test` and `pvm exit nodes` show of a
// report, in the order of the exit's nodes.
type nodeTestView struct {
	Name     string            `json:"name"`
	TestedAt time.Time         `json:"tested_at"`
	Chain    []string          `json:"chain"`
	Nodes    []nodeHealthEntry `json:"nodes"`
	// ChainHealth is the chain as a whole, for more than one hop.
	ChainHealth *NodeHealth `json:"chain_health,omitempty"`
}

type nodeHealthEntry struct {
	Name string `json:"name"`
	NodeHealth
}

func (s *Server) handleMihomoTest(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !exit.ValidName(name) {
		writeErr(w, 400, fmt.Errorf("invalid exit name"))
		return
	}
	var req struct {
		Speed bool `json:"speed"`
	}
	if r.ContentLength != 0 {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	rep, err := s.testMihomoNodes(ctx, name, req.Speed)
	if err != nil {
		writeCodeErr(w, err)
		return
	}
	e, err := s.loadMihomoExit(name)
	if err != nil {
		writeCodeErr(w, err)
		return
	}
	src, err := s.loadMihomoSource(name)
	if err != nil {
		writeCodeErr(w, err)
		return
	}
	writeJSON(w, 200, healthView(name, e.Mihomo.Hops(), src.Names(), rep))
}

func healthView(name string, hops, nodes []string, rep *NodeReport) nodeTestView {
	v := nodeTestView{Name: name, Chain: hops, TestedAt: rep.TestedAt, ChainHealth: rep.Chain}
	for _, n := range nodes {
		if h, ok := rep.Nodes[n]; ok {
			v.Nodes = append(v.Nodes, nodeHealthEntry{Name: n, NodeHealth: h})
		}
	}
	return v
}

// checkDueNodes checks the reachability and latency of the nodes of each
// Mihomo exit last tested before nodeCheckEvery.
func (s *Server) checkDueNodes(ctx context.Context, now time.Time) {
	entries, err := exit.ListEntries(s.exitsDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		if !e.IsMihomo() || e.Mihomo == nil {
			continue
		}
		if rep := s.loadNodeReport(e.Name); rep != nil && now.Sub(rep.TestedAt) < nodeCheckEvery {
			continue
		}
		if s.mihomoNodeTest == nil {
			if _, _, err := s.mihomoGateway(); err != nil {
				return
			}
		}
		tctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		rep, err := s.testMihomoNodes(tctx, e.Name, false)
		cancel()
		if err != nil {
			log.Printf("exit %s: node check failed: %v", e.Name, err)
			continue
		}
		up := 0
		for _, h := range rep.Nodes {
			if h.Reachable {
				up++
			}
		}
		log.Printf("exit %s: node check: %d of %d nodes reachable", e.Name, up, len(rep.Nodes))
	}
}
