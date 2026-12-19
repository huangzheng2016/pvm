package cli

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/proxyimport"
)

const exitImportUsage = "<name> --file <config.yaml|-> | --subscription <https-link|-> | --subscription-file <file> [--select NODE] [--chain relay,exit] [--update-every off|6h|12h|24h|7d] [--list]"

type mihomoSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func exitImport(args []string) int {
	fs := newFlagSet("exit import", exitImportUsage)
	file := fs.String("file", "", "Clash/Mihomo/Surge YAML or share-link file (- for stdin)")
	link := fs.String("subscription", "", "subscription link to download the nodes from (- reads it from stdin); it holds a token, so prefer - or --subscription-file")
	linkFile := fs.String("subscription-file", "", "private file containing the subscription link")
	selectNode := fs.String("select", "", "exit node name (default: first node)")
	chain := fs.String("chain", "", "comma-separated proxy chain from first hop to exit")
	every := fs.String("update-every", "", "how often the daemon downloads the subscription again: off, 6h, 12h, 24h (default) or 7d")
	list := fs.Bool("list", false, "only list the nodes; nothing is saved")
	args = scanJSONFlag(args)
	// The name comes first, as documented; flag.Parse stops at the first
	// positional, so take it off before parsing.
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name = args[0]
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		if name != "" || fs.NArg() > 1 {
			name = ""
		} else {
			name = fs.Arg(0)
		}
	}
	sources := 0
	for _, v := range []string{*file, *link, *linkFile} {
		if v != "" {
			sources++
		}
	}
	if name == "" || sources != 1 {
		return fatalf("usage: pvm exit import %s", exitImportUsage)
	}
	if *every != "" && *file != "" {
		return fatalf("--update-every needs a subscription link")
	}
	body := map[string]any{"name": name, "select": *selectNode, "list": *list, "update_every": *every}
	if *chain != "" {
		body["chain"] = splitCSV(*chain)
	}
	if *file != "" {
		var raw []byte
		var err error
		if *file == "-" {
			raw, err = io.ReadAll(io.LimitReader(os.Stdin, (8<<20)+1))
		} else {
			raw, err = os.ReadFile(*file)
			if abs, aerr := filepath.Abs(*file); aerr == nil {
				body["file"] = abs
			}
		}
		if err != nil {
			return fatalf("read proxy config: %v", err)
		}
		body["content_b64"] = base64.StdEncoding.EncodeToString(raw)
	} else {
		value, err := readSubscriptionLink(*link, *linkFile)
		if err != nil {
			return fatalf("%v", err)
		}
		body["subscription"] = value
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := daemon.Ensure(p)
	if err != nil {
		return fatalf("%v", err)
	}
	if *list {
		var out struct {
			Name    string       `json:"name"`
			Host    string       `json:"host"`
			Nodes   []string     `json:"nodes"`
			Skipped []mihomoSkip `json:"skipped"`
		}
		if err := c.Post("/v1/exits/import", body, &out); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": out}))
		}
		for _, n := range out.Nodes {
			fmt.Println(sanitizeText(n))
		}
		printNodeSkips(out.Skipped)
		return 0
	}
	var out struct {
		Name     string       `json:"name"`
		Selected string       `json:"selected"`
		Nodes    int          `json:"nodes"`
		Skipped  []mihomoSkip `json:"skipped"`
		Host     string       `json:"host"`
		Every    string       `json:"every"`
	}
	if err := c.Post("/v1/exits/import", body, &out); err != nil {
		return fatalf("%v", err)
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": out}))
	}
	fmt.Printf("imported exit %q (%d usable nodes, selected %q)\n", out.Name, out.Nodes, sanitizeText(out.Selected))
	printNodeSkips(out.Skipped)
	if out.Host != "" {
		fmt.Printf("subscription from %s, updated %s (change: pvm exit set %s --update-every off|6h|12h|24h|7d; now: pvm exit update %s)\n", out.Host, everyText(out.Every), out.Name, out.Name)
	}
	fmt.Printf("route a VM with: pvm route dev1 --via %s\n", out.Name)
	return 0
}

// readSubscriptionLink reads the link from the flag, stdin (-) or a file:
// on the command line it would show in the process list and the history.
func readSubscriptionLink(link, file string) (string, error) {
	switch {
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read subscription file: %v", err)
		}
		link = string(b)
	case link == "-":
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("read the subscription link from stdin: %v", err)
		}
		link = line
	}
	link = strings.TrimSpace(link)
	if _, err := proxyimport.CheckLink(link); err != nil {
		return "", err
	}
	return link, nil
}

func printNodeSkips(skipped []mihomoSkip) {
	for _, sk := range skipped {
		fmt.Fprintf(os.Stderr, "  skipped %s: %s\n", sanitizeText(sk.Name), sk.Reason)
	}
}

func everyText(every string) string {
	if every == "off" {
		return "only by hand"
	}
	return "every " + every
}

func exitNodes(args []string) int {
	args = scanJSONFlag(args)
	if len(args) != 1 {
		return fatalf("usage: pvm exit nodes <name>")
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := daemon.Ensure(p)
	if err != nil {
		return fatalf("%v", err)
	}
	var out struct {
		Name         string                   `json:"name"`
		Nodes        []string                 `json:"nodes"`
		Skipped      []mihomoSkip             `json:"skipped"`
		Selected     string                   `json:"selected"`
		Chain        []string                 `json:"chain"`
		File         string                   `json:"file"`
		Subscription *exit.MihomoSubscription `json:"subscription"`
		NextUpdate   *time.Time               `json:"next_update"`
		Health       *nodeTestView            `json:"health"`
	}
	if err := c.Get("/v1/exits/"+url.PathEscape(args[0])+"/nodes", &out); err != nil {
		return fatalf("%v", err)
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": out}))
	}
	var kept []string
	if sub := out.Subscription; sub != nil {
		kept = sub.Kept
		last := "never"
		if !sub.UpdatedAt.IsZero() {
			last = sub.UpdatedAt.Local().Format("2006-01-02 15:04")
			if sub.Error != "" {
				last += " (failed: " + sanitizeText(sub.Error) + ")"
			}
		}
		fmt.Printf("source: subscription from %s, updated %s; last update %s\n", sub.Host, everyText(sub.Every), last)
		fmt.Printf("next update: %s\n", nextUpdateText(out.NextUpdate))
	} else if out.File != "" {
		fmt.Printf("source: %s\n", sanitizeText(out.File))
	}
	fmt.Printf("chain: %s\n", sanitizeText(strings.Join(out.Chain, " -> ")))
	if out.Health == nil {
		for _, n := range out.Nodes {
			role := nodeRole(n, out.Chain, kept)
			if role != "" {
				role = "  (" + role + ")"
			}
			fmt.Printf("  %s%s\n", sanitizeText(n), role)
		}
		fmt.Printf("not tested yet: pvm exit test %s\n", out.Name)
	} else {
		fmt.Printf("last test: %s\n", out.Health.TestedAt.Local().Format("2006-01-02 15:04"))
		printNodeHealth(out.Health, kept)
	}
	warnKept(out.Name, kept)
	return 0
}

// nextUpdateText is when the daemon next downloads a subscription: it
// looks every 10 minutes and only while the gateway runs.
func nextUpdateText(next *time.Time) string {
	if next == nil {
		return "only by hand (pvm exit update NAME)"
	}
	if !next.After(time.Now()) {
		return "due; within 10 minutes while the gateway runs"
	}
	return "about " + next.Local().Format("2006-01-02 15:04") + " (while the gateway runs)"
}

// nodeRole is a node's place in the chain, and whether the subscription
// dropped it.
func nodeRole(n string, chain, kept []string) string {
	role := ""
	for i, h := range chain {
		if h != n {
			continue
		}
		role = "exit"
		if i < len(chain)-1 {
			role = fmt.Sprintf("relay %d", i+1)
		}
	}
	if slices.Contains(kept, n) {
		if role != "" {
			role += ", "
		}
		role += "no longer in the subscription"
	}
	return role
}

// nodeHealth is the daemon's last test of one node.
type nodeHealth struct {
	Name      string    `json:"name,omitempty"`
	Reachable bool      `json:"reachable"`
	LatencyMS int       `json:"latency_ms,omitempty"`
	UDP       bool      `json:"udp"`
	UDPError  string    `json:"udp_error,omitempty"`
	Error     string    `json:"error,omitempty"`
	TestedAt  time.Time `json:"tested_at"`
	Mbps      float64   `json:"mbps,omitempty"`
	SpeedAt   time.Time `json:"speed_at,omitzero"`
}

type nodeTestView struct {
	Name          string       `json:"name"`
	TestedAt      time.Time    `json:"tested_at"`
	Chain         []string     `json:"chain"`
	ICMPSupported bool         `json:"icmp_supported"`
	Nodes         []nodeHealth `json:"nodes"`
	ChainHealth   *nodeHealth  `json:"chain_health,omitempty"`
}

func (h nodeHealth) cells(testedAt time.Time) (state, latency, udp, speed, note string) {
	state, latency, udp, speed = "unreachable", "-", "-", "-"
	if h.Reachable {
		state, latency = "ok", fmt.Sprintf("%d ms", h.LatencyMS)
		if h.UDP {
			udp = "ok"
		} else if h.UDPError != "" {
			udp = "no"
		}
	}
	if !h.SpeedAt.IsZero() && h.Mbps > 0 {
		speed = fmt.Sprintf("%.1f Mbit/s", h.Mbps)
		if h.SpeedAt.Before(testedAt) {
			speed += " (" + h.SpeedAt.Local().Format("01-02 15:04") + ")"
		}
	}
	note = sanitizeText(h.Error)
	if note == "" && h.Reachable && !h.UDP && h.UDPError != "" {
		note = "udp: " + sanitizeText(h.UDPError)
	}
	return state, latency, udp, speed, note
}

// printNodeHealth lists each node with its reachability, latency, UDP support
// and bandwidth, and the chain as a whole after them.
func printNodeHealth(v *nodeTestView, kept []string) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "  NODE\tROLE\tTCP\tLATENCY\tUDP\tBANDWIDTH\tNOTE")
	for _, h := range v.Nodes {
		state, latency, udp, speed, note := h.cells(v.TestedAt)
		role := nodeRole(h.Name, v.Chain, kept)
		if role == "" {
			role = "-"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\n", sanitizeText(h.Name), role, state, latency, udp, speed, note)
	}
	if c := v.ChainHealth; c != nil {
		state, latency, udp, speed, note := c.cells(v.TestedAt)
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\n", sanitizeText(strings.Join(v.Chain, " -> ")), "whole chain", state, latency, udp, speed, note)
	}
	tw.Flush()
}

// exitTestMihomo tests the nodes of a Mihomo exit through a test core on
// the gateway: reachability (TCP latency + UDP associate) in parallel, then
// bandwidth one node at a time when speed is set.
func exitTestMihomo(name string, speed bool, filterNodes []string, chainOnly bool, concurrency int) int {
	p, err := paths.Default()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := daemon.Ensure(p)
	if err != nil {
		return fatalf("%v", err)
	}
	var nodes struct {
		Nodes []string `json:"nodes"`
		Chain []string `json:"chain"`
	}
	if err := c.Get("/v1/exits/"+url.PathEscape(name)+"/nodes", &nodes); err != nil {
		return fatalf("%v", err)
	}
	what := "reachability (TCP + UDP) and latency"
	if speed {
		what += ", then bandwidth one node at a time (up to about 15 s each)"
	}
	targetDesc := fmt.Sprintf("the %d nodes of %s", len(nodes.Nodes), name)
	if chainOnly {
		targetDesc = fmt.Sprintf("the active chain of %s", name)
	} else if len(filterNodes) > 0 {
		targetDesc = fmt.Sprintf("%d selected node(s) of %s", len(filterNodes), name)
	}
	if !jsonOutput {
		fmt.Printf("testing %s through a test core on the gateway: %s...\n", targetDesc, what)
	}
	reqBody := map[string]any{"speed": speed}
	if len(filterNodes) > 0 {
		reqBody["nodes"] = filterNodes
	}
	if chainOnly {
		reqBody["chain_only"] = true
	}
	if concurrency > 0 {
		reqBody["concurrency"] = concurrency
	}
	var v nodeTestView
	if err := c.Post("/v1/exits/"+url.PathEscape(name)+"/nodes/test", reqBody, &v); err != nil {
		return fatalf("%v", err)
	}
	// the exit's own path: the chain as a whole, or its one node
	own := v.ChainHealth
	for i := range v.Nodes {
		if own == nil && len(v.Chain) == 1 && v.Nodes[i].Name == v.Chain[0] {
			own = &v.Nodes[i]
		}
	}
	if jsonOutput {
		_ = writeJSONOut(map[string]any{"status": "completed", "data": v})
	} else {
		printNodeHealth(&v, nil)
		up, udpUp, best := 0, 0, -1
		for i, h := range v.Nodes {
			if !h.Reachable {
				continue
			}
			up++
			if h.UDP {
				udpUp++
			}
			if best < 0 || h.LatencyMS < v.Nodes[best].LatencyMS {
				best = i
			}
		}
		fmt.Printf("%d of %d nodes reachable (UDP: %d/%d)", up, len(v.Nodes), udpUp, len(v.Nodes))
		if best >= 0 {
			fmt.Printf("; lowest latency: %s (%d ms)", sanitizeText(v.Nodes[best].Name), v.Nodes[best].LatencyMS)
		}
		fmt.Println()
		fmt.Println("icmp: not supported by proxy protocol")
	}
	if len(filterNodes) > 0 && !chainOnly {
		for _, fn := range filterNodes {
			found := false
			for _, h := range v.Nodes {
				if h.Name == fn && h.Reachable {
					found = true
					break
				}
			}
			if !found {
				return fatalf("node %q of exit %s is unreachable", fn, name)
			}
		}
		return 0
	}
	if own == nil || !own.Reachable {
		return fatalf("exit %s is unreachable through %s; pick another node: pvm exit set %s --chain NODE", name, sanitizeText(strings.Join(v.Chain, " -> ")), name)
	}
	return 0
}

// warnKept says that nodes of the chain left the subscription: the exit
// keeps them, and they may stop working.
func warnKept(name string, kept []string) {
	for _, k := range kept {
		fmt.Fprintf(os.Stderr, "warning: node %s left the subscription; exit %s keeps using it and it may stop working; pick another with pvm exit set %s --chain NODE\n", sanitizeText(k), name, name)
	}
}

func exitUpdate(args []string) int {
	args = scanJSONFlag(args)
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fatalf("usage: pvm exit update <name>")
	}
	name := args[0]
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := daemon.Ensure(p)
	if err != nil {
		return fatalf("%v", err)
	}
	var out struct {
		Name    string   `json:"name"`
		Host    string   `json:"host"`
		Nodes   int      `json:"nodes"`
		Changed bool     `json:"changed"`
		Added   []string `json:"added"`
		Removed []string `json:"removed"`
		Kept    []string `json:"kept"`
	}
	if err := c.Post("/v1/exits/"+url.PathEscape(name)+"/update", nil, &out); err != nil {
		return fatalf("%v", err)
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": out}))
	}
	fmt.Printf("updated exit %q from %s: %d nodes\n", name, out.Host, out.Nodes)
	if len(out.Added) == 0 && len(out.Removed) == 0 {
		fmt.Println("no node changes")
	}
	for _, n := range out.Added {
		fmt.Printf("  + %s\n", sanitizeText(n))
	}
	for _, n := range out.Removed {
		fmt.Printf("  - %s\n", sanitizeText(n))
	}
	warnKept(name, out.Kept)
	return 0
}

// setMihomo changes the chain of a Mihomo exit or how often its
// subscription is updated; the daemon applies it on the gateway.
func setMihomo(name, chain, every string) error {
	body := map[string]any{"update_every": every}
	if chain != "" {
		hops := splitCSV(chain)
		if len(hops) == 0 {
			return fmt.Errorf("--chain names no node")
		}
		body["chain"] = hops
	}
	p, err := mustPaths()
	if err != nil {
		return err
	}
	c, err := daemon.Ensure(p)
	if err != nil {
		return err
	}
	var out struct {
		Chain        []string                 `json:"chain"`
		Subscription *exit.MihomoSubscription `json:"subscription"`
	}
	if err := c.Post("/v1/exits/"+url.PathEscape(name)+"/mihomo", body, &out); err != nil {
		return err
	}
	if chain != "" {
		fmt.Printf("exit %q chain: %s\n", name, sanitizeText(strings.Join(out.Chain, " -> ")))
	}
	if every != "" && out.Subscription != nil {
		fmt.Printf("exit %q subscription is updated %s\n", name, everyText(out.Subscription.Every))
	}
	if out.Subscription != nil {
		warnKept(name, out.Subscription.Kept)
	}
	return nil
}

func removeMihomoExitIfNeeded(c *daemon.Client, e *exit.Entry) error {
	if e == nil || !e.IsMihomo() {
		return nil
	}
	return c.Delete("/v1/exits/"+url.PathEscape(e.Name)+"/mihomo", nil)
}
