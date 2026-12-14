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

// RouteRule is one split rule. Rules match in order; the first match
// decides, and unmatched traffic takes the VM's route.
type RouteRule struct {
	Type    string `json:"type"` // domain-suffix, domain-prefix, domain-keyword or cidr
	Pattern string `json:"pattern"`
	Action  string `json:"action"` // direct, proxy or internal
	Exit    string `json:"exit"`   // proxy: an exit or noexit
	DNS     string `json:"dns"`    // internal: a resolver, or "" for the host's
}

func (a *App) RouteRules() ([]RouteRule, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	var v struct {
		Rules []RouteRule `json:"rules"`
	}
	if err := a.daemon.Get("/v1/routes", &v); err != nil {
		return nil, err
	}
	if v.Rules == nil {
		v.Rules = []RouteRule{}
	}
	return v.Rules, nil
}

var ruleTypes = []string{"domain-suffix", "domain-prefix", "domain-keyword", "cidr"}

func (a *App) checkRule(r RouteRule) error {
	if !slices.Contains(ruleTypes, r.Type) {
		return fmt.Errorf("unknown match type %q", r.Type)
	}
	if r.Pattern == "" || strings.ContainsAny(r.Pattern, " \t\n,") {
		return fmt.Errorf("%q is not a pattern", r.Pattern)
	}
	if r.Type == "cidr" {
		if _, _, err := net.ParseCIDR(r.Pattern); err != nil {
			return fmt.Errorf("%q is not a CIDR such as 10.0.0.0/8", r.Pattern)
		}
	}
	switch r.Action {
	case "direct":
	case "proxy":
		if r.Exit != exit.RouteNoExit {
			if err := a.checkVia(r.Exit, false); err != nil {
				return err
			}
			if r.Exit == exit.RouteDirect {
				return errors.New("a proxy rule goes through an exit or noexit; use a direct rule for direct")
			}
		}
	case "internal":
		if r.Type == "cidr" {
			return errors.New("internal rules match domains, not addresses")
		}
		if strings.ContainsAny(r.DNS, " \t\n") {
			return fmt.Errorf("%q is not a resolver", r.DNS)
		}
	default:
		return fmt.Errorf("unknown action %q", r.Action)
	}
	return nil
}

func ruleArgv(r RouteRule) []string {
	argv := []string{"route", "add", r.Action, "--" + r.Type, r.Pattern}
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
	if x.Action != "proxy" {
		x.Exit, y.Exit = "", ""
	}
	if x.Action != "internal" {
		x.DNS, y.DNS = "", ""
	}
	return x == y
}

// SaveRouteRules turns the rules the page read (was) into want. A list
// that changed since the page read it is refused rather than overwritten.
func (a *App) SaveRouteRules(was, want []RouteRule) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	for _, r := range want {
		if err := a.checkRule(r); err != nil {
			return Task{}, err
		}
	}
	now, err := a.RouteRules()
	if err != nil {
		return Task{}, err
	}
	if !slices.EqualFunc(now, was, sameRule) {
		return Task{}, errors.New("the rules changed since this page read them; look at them again before saving")
	}
	steps := ruleSteps(was, want)
	if len(steps) == 0 {
		return Task{}, errors.New("the rules are unchanged")
	}
	return a.runTask("Save the routing rules", steps), nil
}

// ruleSteps turns rules was into want: `pvm route add` only appends, so
// the rules from the first difference on are removed, last first, and
// the rest of want added in order.
func ruleSteps(was, want []RouteRule) []step {
	first := 0
	for first < len(was) && first < len(want) && sameRule(was[first], want[first]) {
		first++
	}
	var steps []step
	for i := len(was) - 1; i >= first; i-- {
		steps = append(steps, one("route", "rm", strconv.Itoa(i))...)
	}
	for _, r := range want[first:] {
		steps = append(steps, one(ruleArgv(r)...)...)
	}
	return steps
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
		v := NodeHealth{Reachable: h.Reachable, LatencyMS: h.LatencyMS, Error: h.Error, Mbps: h.Mbps}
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
