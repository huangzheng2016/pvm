package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/proxyimport"
)

// Split routing rules and the settings of one exit.

// RouteRule is one split rule. Rules match strictly top-to-bottom; the first
// match decides, and unmatched traffic hits the rule group's terminal noexit.
type RouteRule struct {
	Type    string `json:"type"` // domain-suffix, domain-prefix, domain-keyword, cidr or any
	Pattern string `json:"pattern"`
	Action  string `json:"action"` // direct, proxy or internal
	Exit    string `json:"exit"`   // proxy: an exit, exit group or noexit
	DNS     string `json:"dns"`    // internal: a resolver, or "" for the host's
}

// ExitGroup is a named ordered failover group of registered exits.
type ExitGroup struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	Active  string   `json:"active"` // live active member from gateway, or ""
	Default bool     `json:"default"`
	VMs     []string `json:"vms"`
	Rules   []string `json:"rules"`
}

// RouteGroup is a named ordered split-rule group usable as a --via target.
type RouteGroup struct {
	Name    string      `json:"name"`
	Rules   []RouteRule `json:"rules"`
	Default bool        `json:"default"`
	VMs     []string    `json:"vms"`
}

// RouteRules lists deprecated legacy global rules still active in the cluster
// until cleared with ClearLegacyRouteRules.
func (a *App) RouteRules() ([]RouteRule, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	var v struct {
		LegacyRules []RouteRule `json:"legacy_rules"`
	}
	if err := a.daemon.Get("/v1/routes", &v); err != nil {
		return nil, err
	}
	if v.LegacyRules == nil {
		v.LegacyRules = []RouteRule{}
	}
	return v.LegacyRules, nil
}

// ClearLegacyRouteRules removes all deprecated legacy global rules at once.
func (a *App) ClearLegacyRouteRules(confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, errors.New("clearing legacy routing rules was not confirmed")
	}
	return a.runTask("Clear legacy routing rules", one("route", "legacy", "clear", "-y")), nil
}

var ruleTypes = []string{"domain-suffix", "domain-prefix", "domain-keyword", "cidr", "any"}

func (a *App) checkRule(r RouteRule) error {
	if !slices.Contains(ruleTypes, r.Type) {
		return fmt.Errorf("unknown match type %q", r.Type)
	}
	if r.Type == "any" {
		if r.Pattern != "" && r.Pattern != "*" {
			return fmt.Errorf("any rule pattern must be * (got %q)", r.Pattern)
		}
	} else {
		if r.Pattern == "" || strings.ContainsAny(r.Pattern, " \t\n,") {
			return fmt.Errorf("%q is not a pattern", r.Pattern)
		}
		if r.Type == "cidr" {
			if _, _, err := net.ParseCIDR(r.Pattern); err != nil {
				return fmt.Errorf("%q is not a CIDR such as 10.0.0.0/8", r.Pattern)
			}
		}
	}
	switch r.Action {
	case "direct":
	case "proxy":
		if r.Exit != exit.RouteNoExit {
			if err := a.checkViaTarget(r.Exit, false, false); err != nil {
				return err
			}
			if r.Exit == exit.RouteDirect {
				return errors.New("a proxy rule goes through an exit, exit group or noexit; use a direct rule for direct")
			}
		}
	case "internal":
		if r.Type == "cidr" || r.Type == "any" {
			return errors.New("internal rules match domains, not addresses or wildcard")
		}
		if strings.ContainsAny(r.DNS, " \t\n") {
			return fmt.Errorf("%q is not a resolver", r.DNS)
		}
	default:
		return fmt.Errorf("unknown action %q", r.Action)
	}
	return nil
}

func groupRuleArgv(group string, r RouteRule) []string {
	argv := []string{"route", "group", "add", group, r.Action}
	if r.Type == "any" {
		argv = append(argv, "--any")
	} else {
		argv = append(argv, "--"+r.Type, r.Pattern)
	}
	switch r.Action {
	case "proxy":
		argv = append(argv, "--via", r.Exit)
	case "internal":
		if r.DNS != "" {
			argv = append(argv, "--dns", r.DNS)
		}
	}
	return argv
}

func sameRule(x, y RouteRule) bool {
	if x.Type == "any" && x.Pattern == "" {
		x.Pattern = "*"
	}
	if y.Type == "any" && y.Pattern == "" {
		y.Pattern = "*"
	}
	if x.Action != "proxy" {
		x.Exit, y.Exit = "", ""
	}
	if x.Action != "internal" {
		x.DNS, y.DNS = "", ""
	}
	return x == y
}

// ExitGroups lists all named exit groups with live active member and usage.
func (a *App) ExitGroups() ([]ExitGroup, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	var resp struct {
		Groups []struct {
			Name    string   `json:"name"`
			Members []string `json:"members"`
			Active  string   `json:"active"`
		} `json:"groups"`
	}
	if err := a.daemon.Get("/v1/exit-groups", &resp); err != nil {
		// Fall back to local file when older/stopped daemon has no route.
		gs, lerr := exit.LoadGroups(a.p.ExitGroupsFile())
		if lerr != nil {
			return nil, err
		}
		for _, g := range gs {
			resp.Groups = append(resp.Groups, struct {
				Name    string   `json:"name"`
				Members []string `json:"members"`
				Active  string   `json:"active"`
			}{Name: g.Name, Members: g.Members})
		}
	}
	infos, err := a.readVMs()
	if err != nil {
		return nil, err
	}
	rt, err := a.readRoutes()
	if err != nil {
		return nil, err
	}
	out := make([]ExitGroup, 0, len(resp.Groups))
	for _, g := range resp.Groups {
		eg := ExitGroup{
			Name:    g.Name,
			Members: nonNil(g.Members),
			Active:  g.Active,
			Default: rt.DefaultExit == g.Name,
			VMs:     []string{},
			Rules:   []string{},
		}
		for _, in := range infos {
			if in.Spec.Role == "gateway" {
				continue
			}
			if via, _ := rt.exitOf(in.Spec.Name); via == g.Name {
				eg.VMs = append(eg.VMs, in.Spec.Name)
			}
		}
		for vmName, via := range rt.VMExits {
			if via == g.Name && !slices.Contains(eg.VMs, vmName) {
				eg.VMs = append(eg.VMs, vmName)
			}
		}
		slices.Sort(eg.VMs)
		var rgNames []string
		for rg := range rt.RuleGroups {
			rgNames = append(rgNames, rg)
		}
		slices.Sort(rgNames)
		for _, rg := range rgNames {
			for _, r := range rt.RuleGroups[rg] {
				if r.Action == "proxy" && r.Exit == g.Name {
					eg.Rules = append(eg.Rules, rg+": "+r.Type+" "+r.Pattern)
				}
			}
		}
		out = append(out, eg)
	}
	return out, nil
}

// SetExitGroup creates or updates a named ordered failover exit group.
func (a *App) SetExitGroup(name string, members []string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if exit.Reserved(name) {
		return Task{}, fmt.Errorf("exit group name %q is reserved for routes", name)
	}
	if len(members) == 0 {
		return Task{}, errors.New("choose at least one member exit")
	}
	seen := map[string]bool{}
	for _, m := range members {
		if err := checkExit(m); err != nil {
			return Task{}, err
		}
		if seen[m] {
			return Task{}, fmt.Errorf("duplicate member exit %q", m)
		}
		seen[m] = true
		if _, err := exit.LoadEntry(a.exitsDir(), m); err != nil {
			return Task{}, fmt.Errorf("exit %q is not registered", m)
		}
	}
	argv := append([]string{"exit", "group", "set", name}, members...)
	return a.runTask("Save exit group "+name, one(argv...)), nil
}

// RemoveExitGroup moves any routes referencing the exit group to moveTo, then removes it.
func (a *App) RemoveExitGroup(name, moveTo string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if _, err := exit.GetGroup(a.p.ExitGroupsFile(), name); err != nil {
		return Task{}, fmt.Errorf("exit group %q does not exist", name)
	}
	rt, err := a.readRoutes()
	if err != nil {
		return Task{}, err
	}
	var legacy []string
	for _, r := range rt.Rules {
		if (r.Action == "" || r.Action == "proxy") && r.Exit == name {
			legacy = append(legacy, r.Type+" "+r.Pattern)
		}
	}
	if len(legacy) > 0 {
		return Task{}, fmt.Errorf("exit group %s is still referenced by legacy global rules (%s); clear legacy global rules first with `pvm route legacy clear -y`", name, strings.Join(legacy, ", "))
	}
	var users []string
	var steps []step
	if rt.DefaultExit == name {
		users = append(users, "the default exit")
		steps = append(steps, one("route", "default", "--via", moveTo)...)
	}
	var vms []string
	for vmName, via := range rt.VMExits {
		if via == name {
			vms = append(vms, vmName)
		}
	}
	slices.Sort(vms)
	for _, vmName := range vms {
		users = append(users, "vm "+vmName)
		steps = append(steps, one("route", vmName, "--via", moveTo)...)
	}
	var rgNames []string
	for rg := range rt.RuleGroups {
		rgNames = append(rgNames, rg)
	}
	slices.Sort(rgNames)
	hasRuleRef := false
	for _, rg := range rgNames {
		was := rt.RuleGroups[rg]
		moved := slices.Clone(was)
		changed := false
		for i, r := range moved {
			if r.Action == "proxy" && r.Exit == name {
				if !changed {
					users = append(users, "rule group "+rg)
				}
				hasRuleRef = true
				changed = true
				if moveTo == exit.RouteDirect {
					moved[i].Action, moved[i].Exit = "direct", ""
				} else {
					moved[i].Exit = moveTo
				}
			}
		}
		if changed {
			steps = append(steps, groupRuleSteps(rg, was, moved)...)
		}
	}
	if len(users) > 0 {
		if moveTo == "" {
			return Task{}, fmt.Errorf("exit group %s is still used by: %s; choose where they go", name, strings.Join(users, ", "))
		}
		if moveTo == name {
			return Task{}, fmt.Errorf("the users of %s cannot move to %s itself", name, name)
		}
		if err := a.checkViaTarget(moveTo, false, !hasRuleRef); err != nil {
			return Task{}, err
		}
	}
	if !confirmed {
		if len(users) > 0 {
			return Task{}, fmt.Errorf("removing exit group %s was not confirmed; it is still used by: %s", name, strings.Join(users, ", "))
		}
		return Task{}, fmt.Errorf("removing exit group %s was not confirmed", name)
	}
	steps = append(steps, one("exit", "group", "rm", name)...)
	return a.runTask("Remove exit group "+name, steps), nil
}

// RouteGroups lists all named split-rule groups with their rules and usage.
func (a *App) RouteGroups() ([]RouteGroup, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	infos, err := a.readVMs()
	if err != nil {
		return nil, err
	}
	rt, err := a.readRoutes()
	if err != nil {
		return nil, err
	}
	var names []string
	for g := range rt.RuleGroups {
		names = append(names, g)
	}
	slices.Sort(names)
	out := make([]RouteGroup, 0, len(names))
	for _, g := range names {
		rs := rt.RuleGroups[g]
		if rs == nil {
			rs = []RouteRule{}
		}
		rg := RouteGroup{
			Name:    g,
			Rules:   rs,
			Default: rt.DefaultExit == g,
			VMs:     []string{},
		}
		for _, in := range infos {
			if in.Spec.Role == "gateway" {
				continue
			}
			if via, _ := rt.exitOf(in.Spec.Name); via == g {
				rg.VMs = append(rg.VMs, in.Spec.Name)
			}
		}
		for vmName, via := range rt.VMExits {
			if via == g && !slices.Contains(rg.VMs, vmName) {
				rg.VMs = append(rg.VMs, vmName)
			}
		}
		slices.Sort(rg.VMs)
		out = append(out, rg)
	}
	return out, nil
}

// CreateRouteGroup creates a new empty named split-rule group (terminal noexit).
func (a *App) CreateRouteGroup(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if exit.Reserved(name) {
		return Task{}, fmt.Errorf("rule group name %q is reserved for routes", name)
	}
	return a.runTask("Create rule group "+name, one("route", "group", "create", name)), nil
}

// SaveRouteGroup turns the rules of a named split-rule group from was into want.
// A single-item drag-and-drop reorder emits one atomic `pvm route group move`.
func (a *App) SaveRouteGroup(name string, was, want []RouteRule) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	for _, r := range want {
		if err := a.checkRule(r); err != nil {
			return Task{}, err
		}
	}
	rt, err := a.readRoutes()
	if err != nil {
		return Task{}, err
	}
	now, exists := rt.RuleGroups[name]
	if !exists {
		return Task{}, fmt.Errorf("rule group %q does not exist", name)
	}
	if !slices.EqualFunc(now, was, sameRule) {
		return Task{}, errors.New("the rule group changed since this page read it; look at it again before saving")
	}
	steps := groupRuleSteps(name, was, want)
	if len(steps) == 0 {
		return Task{}, errors.New("the rules are unchanged")
	}
	return a.runTask("Save rule group "+name, steps), nil
}

// detectSingleMove checks whether want is obtained from was by moving one
// element from index from to index to.
func detectSingleMove(was, want []RouteRule) (from, to int, ok bool) {
	if len(was) != len(want) || len(was) < 2 {
		return 0, 0, false
	}
	for i := range was {
		rest := append(append([]RouteRule(nil), was[:i]...), was[i+1:]...)
		for j := range want {
			if i == j {
				continue
			}
			cand := make([]RouteRule, 0, len(was))
			cand = append(cand, rest[:j]...)
			cand = append(cand, was[i])
			cand = append(cand, rest[j:]...)
			if slices.EqualFunc(cand, want, sameRule) {
				return i, j, true
			}
		}
	}
	return 0, 0, false
}

func groupRuleSteps(group string, was, want []RouteRule) []step {
	if slices.EqualFunc(was, want, sameRule) {
		return nil
	}
	if from, to, ok := detectSingleMove(was, want); ok {
		return one("route", "group", "move", group, strconv.Itoa(from), strconv.Itoa(to))
	}
	first := 0
	for first < len(was) && first < len(want) && sameRule(was[first], want[first]) {
		first++
	}
	var steps []step
	for i := len(was) - 1; i >= first; i-- {
		steps = append(steps, one("route", "group", "remove-rule", group, strconv.Itoa(i))...)
	}
	for _, r := range want[first:] {
		steps = append(steps, one(groupRuleArgv(group, r)...)...)
	}
	return steps
}

// RemoveRouteGroup moves any VM/default routes referencing the rule group to moveTo, then removes it.
func (a *App) RemoveRouteGroup(name, moveTo string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, errors.New("removing rule group was not confirmed")
	}
	rt, err := a.readRoutes()
	if err != nil {
		return Task{}, err
	}
	if _, exists := rt.RuleGroups[name]; !exists {
		return Task{}, fmt.Errorf("rule group %q does not exist", name)
	}
	var users []string
	var steps []step
	if rt.DefaultExit == name {
		users = append(users, "the default route")
		steps = append(steps, one("route", "default", "--via", moveTo)...)
	}
	var vms []string
	for vmName, via := range rt.VMExits {
		if via == name {
			vms = append(vms, vmName)
		}
	}
	slices.Sort(vms)
	for _, vmName := range vms {
		users = append(users, "vm "+vmName)
		steps = append(steps, one("route", vmName, "--via", moveTo)...)
	}
	if len(users) > 0 {
		if moveTo == "" {
			return Task{}, fmt.Errorf("rule group %s is still used by: %s; choose where they go", name, strings.Join(users, ", "))
		}
		if moveTo == name {
			return Task{}, fmt.Errorf("the users of %s cannot move to %s itself", name, name)
		}
		if err := a.checkVia(moveTo, false); err != nil {
			return Task{}, err
		}
	}
	steps = append(steps, one("route", "group", "rm", name)...)
	return a.runTask("Remove rule group "+name, steps), nil
}

// ExplainRoute prints which rule or route a VM's traffic to target takes.
func (a *App) ExplainRoute(name, target string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if target == "" || strings.ContainsAny(target, " \t\n/") || strings.HasPrefix(target, "-") {
		return Task{}, fmt.Errorf("%q is not a domain or an address", target)
	}
	return a.runTask("Where "+name+" sends "+target, one("route", "explain", name, target)), nil
}

// ExitOptions are the settings `pvm exit set` changes. An empty field is
// left as it is.
type ExitOptions struct {
	TZ     string `json:"tz"`
	Locale string `json:"locale"`
	// IPMode is static, dynamic or off: whether pvm cuts the exit when its
	// address moves away from where it was first seen.
	IPMode  string `json:"ip_mode"`
	IPScope string `json:"ip_scope"` // city, region, country or any
	// Rebind takes the address the exit has now as the new anchor.
	Rebind bool `json:"rebind"`
}

func (a *App) SetExitOptions(name string, o ExitOptions) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := a.checkVia(name, false); err != nil || name == exit.RouteDirect || name == exit.RouteNoExit {
		return Task{}, fmt.Errorf("exit %q is not registered", name)
	}
	argv := []string{"exit", "set", name}
	for _, f := range []struct{ flag, value string }{{"tz", o.TZ}, {"locale", o.Locale}, {"ip-mode", o.IPMode}, {"ip-scope", o.IPScope}} {
		if strings.ContainsAny(f.value, " \t\n") || strings.HasPrefix(f.value, "-") {
			return Task{}, fmt.Errorf("%q is not a value for --%s", f.value, f.flag)
		}
		if f.value != "" {
			argv = append(argv, "--"+f.flag, f.value)
		}
	}
	if o.Rebind {
		argv = append(argv, "--rebind")
	}
	if len(argv) == 3 {
		return Task{}, errors.New("nothing to change")
	}
	return a.runTask("Change exit "+name, one(argv...)), nil
}

// ExportClientConfig writes a standard WireGuard config for another
// device to path, from PickSaveFile; the CLI never overwrites a file.
func (a *App) ExportClientConfig(name, path string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if !filepath.IsAbs(path) {
		return Task{}, fmt.Errorf("%q is not a full path", path)
	}
	return a.runTask("Export a WireGuard config of "+name, one("exit", "client-config", name, "--output", path)), nil
}

// PickMihomoFile shows a file dialog for a Clash, Mihomo or Surge config
// and returns "" when cancelled.
func (a *App) PickMihomoFile() (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	if a.pickFile == nil {
		return "", errors.New("this window cannot open files")
	}
	return a.pickFile("Choose a Clash, Mihomo or Surge config", "*.yaml;*.yml;*.txt;*.conf")
}

// ImportMihomoExit adds an exit from the file at path, from
// PickMihomoFile. node picks the exit node, "" the first.
func (a *App) ImportMihomoExit(name, path, node string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if exit.Reserved(name) {
		return Task{}, fmt.Errorf("exit name %q is reserved for routes; choose another name", name)
	}
	if !filepath.IsAbs(path) {
		return Task{}, fmt.Errorf("%q is not a full path", path)
	}
	if strings.HasPrefix(node, "-") || strings.ContainsAny(node, "\n") {
		return Task{}, fmt.Errorf("%q is not a node name", node)
	}
	argv := []string{"exit", "import", name, "--file", path}
	if node != "" {
		argv = append(argv, "--select", node)
	}
	return a.runTask("Import exit "+name+" from "+filepath.Base(path), one(argv...)), nil
}

// checkNode refuses what cannot be one node in a --chain list.
func checkNode(node string) error {
	if strings.TrimSpace(node) == "" || strings.ContainsAny(node, ",\n\r") {
		return fmt.Errorf("%q cannot be a node of a chain", node)
	}
	return nil
}

// NodeHealth is the last test of a Mihomo node, or of an exit's chain.
type NodeHealth struct {
	Reachable bool   `json:"reachable"`
	LatencyMS int    `json:"latency_ms"`
	UDP       bool   `json:"udp"`
	UDPError  string `json:"udp_error"`
	Error     string `json:"error"`
	// Mbps is the bandwidth measured at SpeedAt (RFC 3339), "" when it
	// never was.
	Mbps    float64 `json:"mbps"`
	SpeedAt string  `json:"speed_at"`
}

// MihomoHealth is the last test of the nodes of a Mihomo exit: TestedAt
// (RFC 3339) is "" before the first, which the daemon makes within half
// an hour of the gateway running.
type MihomoHealth struct {
	TestedAt string                `json:"tested_at"`
	Nodes    map[string]NodeHealth `json:"nodes"`
	// Chain is the chain as a whole, for more than one hop.
	Chain *NodeHealth `json:"chain"`
}

// MihomoNodeHealth reads the last test of the nodes of a Mihomo exit.
func (a *App) MihomoNodeHealth(name string) (MihomoHealth, error) {
	res := MihomoHealth{Nodes: map[string]NodeHealth{}}
	if err := a.native(); err != nil {
		return res, err
	}
	if err := checkExit(name); err != nil {
		return res, err
	}
	type health struct {
		Name      string    `json:"name"`
		Reachable bool      `json:"reachable"`
		LatencyMS int       `json:"latency_ms"`
		UDP       bool      `json:"udp"`
		UDPError  string    `json:"udp_error"`
		Error     string    `json:"error"`
		Mbps      float64   `json:"mbps"`
		SpeedAt   time.Time `json:"speed_at"`
	}
	var out struct {
		Health *struct {
			TestedAt    time.Time `json:"tested_at"`
			Nodes       []health  `json:"nodes"`
			ChainHealth *health   `json:"chain_health"`
		} `json:"health"`
	}
	if err := a.daemon.Get("/v1/exits/"+url.PathEscape(name)+"/nodes", &out); err != nil {
		return res, err
	}
	if out.Health == nil {
		return res, nil
	}
	view := func(h health) NodeHealth {
		v := NodeHealth{Reachable: h.Reachable, LatencyMS: h.LatencyMS, UDP: h.UDP, UDPError: h.UDPError, Error: h.Error, Mbps: h.Mbps}
		if !h.SpeedAt.IsZero() {
			v.SpeedAt = h.SpeedAt.UTC().Format(time.RFC3339)
		}
		return v
	}
	res.TestedAt = out.Health.TestedAt.UTC().Format(time.RFC3339)
	for _, h := range out.Health.Nodes {
		res.Nodes[h.Name] = view(h)
	}
	if c := out.Health.ChainHealth; c != nil {
		v := view(*c)
		res.Chain = &v
	}
	return res, nil
}

// MihomoNodes lists the nodes of a Mihomo exit.
func (a *App) MihomoNodes(name string) ([]string, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	if err := checkExit(name); err != nil {
		return nil, err
	}
	var out struct {
		Nodes []string `json:"nodes"`
	}
	if err := a.daemon.Get("/v1/exits/"+url.PathEscape(name)+"/nodes", &out); err != nil {
		return nil, err
	}
	if out.Nodes == nil {
		out.Nodes = []string{}
	}
	return out.Nodes, nil
}

// MihomoSource is where a new Mihomo exit takes its nodes from: a config
// file or a subscription link.
type MihomoSource struct {
	Name string `json:"name"`
	File string `json:"file"`
	Link string `json:"link"`
}

// mihomoImport is the `pvm exit import` of a source, with the link in a
// private file that done removes: on the command line it would show in
// the process list.
func (a *App) mihomoImport(r MihomoSource) (argv []string, display []string, secrets []string, done func(), err error) {
	done = func() {}
	if err := checkNewExit(r.Name); err != nil {
		return nil, nil, nil, done, err
	}
	if exit.Reserved(r.Name) {
		return nil, nil, nil, done, fmt.Errorf("exit name %q is reserved for routes; choose another name", r.Name)
	}
	switch {
	case r.File != "" && r.Link == "":
		if !filepath.IsAbs(r.File) {
			return nil, nil, nil, done, fmt.Errorf("%q is not a full path", r.File)
		}
		argv = []string{"exit", "import", r.Name, "--file", r.File}
		return argv, argv, nil, done, nil
	case r.Link != "" && r.File == "":
		if _, err := proxyimport.CheckLink(r.Link); err != nil {
			return nil, nil, nil, done, err
		}
		f, err := a.secretFile(r.Link)
		if err != nil {
			return nil, nil, nil, done, errors.New("cannot write the subscription file")
		}
		return []string{"exit", "import", r.Name, "--subscription-file", f},
			[]string{"exit", "import", r.Name, "--subscription", "-"},
			[]string{r.Link}, func() { os.Remove(f) }, nil
	}
	return nil, nil, nil, done, errors.New("give a config file or a subscription link")
}

// ReadMihomoNodes lists the nodes of a source before the exit is made;
// nothing is saved. A link is downloaded by this host.
func (a *App) ReadMihomoNodes(r MihomoSource) ([]string, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	argv, _, _, done, err := a.mihomoImport(r)
	defer done()
	if err != nil {
		return nil, err
	}
	var out struct {
		Nodes []string `json:"nodes"`
	}
	if err := a.runJSON(append(argv, "--list", "--json"), &out); err != nil {
		return nil, err
	}
	if out.Nodes == nil {
		out.Nodes = []string{}
	}
	return out.Nodes, nil
}

// ImportMihomoSubscription adds an exit from a subscription link; the
// daemon downloads it again every 24 hours. node picks the exit node, ""
// the first.
func (a *App) ImportMihomoSubscription(name, link, node string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if node != "" {
		if err := checkNode(node); err != nil {
			return Task{}, err
		}
	}
	argv, display, secrets, done, err := a.mihomoImport(MihomoSource{Name: name, Link: link})
	defer done()
	if err != nil {
		return Task{}, err
	}
	if node != "" {
		argv = append(argv, "--select", node)
		display = append(display, "--select", node)
	}
	return a.runTask("Import exit "+name, []step{{argv: argv, display: commandLine(display...), secrets: secrets}}), nil
}

func (a *App) UpdateMihomoExit(name string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	return a.runTask("Update the subscription of "+name, one("exit", "update", name)), nil
}

// SetMihomoChain sets the nodes traffic passes, the exit node last; a
// single node is used alone.
func (a *App) SetMihomoChain(name string, chain []string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if len(chain) == 0 {
		return Task{}, errors.New("the chain names no node")
	}
	for i, n := range chain {
		if err := checkNode(n); err != nil {
			return Task{}, err
		}
		if slices.Contains(chain[:i], n) {
			return Task{}, fmt.Errorf("the chain names %s twice", n)
		}
	}
	return a.runTask("Set the chain of "+name, one("exit", "set", name, "--chain", strings.Join(chain, ","))), nil
}

// SetMihomoUpdateEvery sets how often the daemon downloads the
// subscription again: off, 6h, 12h, 24h or 7d.
func (a *App) SetMihomoUpdateEvery(name, every string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkExit(name); err != nil {
		return Task{}, err
	}
	if _, ok := exit.UpdateIntervals[every]; !ok {
		return Task{}, fmt.Errorf("invalid update interval %q", every)
	}
	title := "Update the subscription of " + name + " every " + every
	if every == "off" {
		title = "Stop updating the subscription of " + name
	}
	return a.runTask(title, one("exit", "set", name, "--update-every", every)), nil
}

// runJSON runs pvm with --json and decodes the data it prints, for reads
// the daemon API does not offer.
func (a *App) runJSON(argv []string, out any) error {
	var mu sync.Mutex
	var lines []string
	code, err := a.run.run(command{argv: argv}, func(l string) {
		mu.Lock()
		lines = append(lines, l)
		mu.Unlock()
	})
	if err != nil {
		return err
	}
	// the document runs from a line "{" to a line "}"; other lines are
	// notes on stderr
	var doc []string
	for _, l := range lines {
		if l == "{" || len(doc) > 0 {
			doc = append(doc, l)
		}
		if l == "}" && len(doc) > 0 {
			break
		}
	}
	var res struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
		Error  struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(strings.Join(doc, "\n")), &res) != nil {
		return fmt.Errorf("pvm %s ended with exit code %d and no result", argv[0]+" "+argv[1], code)
	}
	if res.Status != "completed" {
		return errors.New(res.Error.Message)
	}
	return json.Unmarshal(res.Data, out)
}

// CreateExitInvite makes a one-time invite on an agent exit's VPS for
// client, another host, over ssh: pvm exit invite. ssh is the VPS's ssh
// destination, needed once when pvm does not know it; it runs in batch
// mode, so the key must be loaded or need no passphrase.
func (a *App) CreateExitInvite(name, client, ssh string) (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	if err := checkExit(name); err != nil {
		return "", err
	}
	if !exit.ValidTokenName(client) {
		return "", fmt.Errorf("invalid computer name %q (1-64 letters, digits, '.', '_' or '-')", client)
	}
	argv := []string{"exit", "invite", name, client, "--json"}
	if ssh != "" {
		if strings.HasPrefix(ssh, "-") || strings.ContainsAny(ssh, " \t") {
			return "", fmt.Errorf("invalid ssh destination %q", ssh)
		}
		argv = append(argv, "--ssh", ssh)
	}
	var out struct {
		Invite string `json:"invite"`
	}
	if err := a.runJSON(argv, &out); err != nil {
		return "", err
	}
	return out.Invite, nil
}
