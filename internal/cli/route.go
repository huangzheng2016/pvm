package cli

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"text/tabwriter"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/exit"
)

type ruleView struct {
	Type    string `json:"type"`
	Pattern string `json:"pattern"`
	Action  string `json:"action"`
	Exit    string `json:"exit,omitempty"`
	DNS     string `json:"dns,omitempty"`
}

type routeListView struct {
	Rules       []ruleView        `json:"rules"`
	VMExits     map[string]string `json:"vm_exits"`
	DefaultExit string            `json:"default_exit"`
	Paused      map[string]bool   `json:"paused"`
}

func CmdRoute(args []string) int {
	args = scanJSONFlag(args)
	if len(args) > 0 && args[0] == "explain" {
		return cmdRouteExplain(args[1:])
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	if len(args) < 1 {
		return routeUsage()
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	switch args[0] {
	case "ls":
		var v routeListView
		if err := c.Get("/v1/routes", &v); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": v}))
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "INDEX\tTYPE\tPATTERN\tACTION\tVIA")
		for i, r := range v.Rules {
			via := r.Exit
			if r.Action == "internal" {
				via = r.DNS
				if via == "" {
					via = "(host dns)"
				}
			}
			action := string(r.Action)
			if r.Action == "proxy" {
				action = routeAction(r.Exit)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", i, r.Type, r.Pattern, action, via)
		}
		for vm, via := range v.VMExits {
			fmt.Fprintf(tw, "\tvm\t%s\t%s\t%s\n", vm, routeAction(via), via)
		}
		def := v.DefaultExit
		if def == "" {
			def = exit.RouteDirect
		}
		fmt.Fprintf(tw, "\tcluster-default\t*\troute\t%s\n", def)
		for target := range v.Paused {
			fmt.Fprintf(tw, "\tpaused\t%s\tegress\tblocked\n", target)
		}
		tw.Flush()
		return 0
	case "pause", "resume":
		if len(args) > 2 {
			return fatalf("usage: pvm route %s [vm]", args[0])
		}
		body := map[string]string{}
		if len(args) == 2 {
			body["vm"] = args[1]
		}
		var out map[string]any
		if err := c.Post("/v1/routes/"+args[0], body, &out); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": out}))
		}
		fmt.Printf("%s external egress for %v (SSH, mounts and host port maps stay up)\n", map[string]string{"pause": "paused", "resume": "resumed"}[args[0]], out["target"])
		return 0
	case "require-check":
		fs := flag.NewFlagSet("route require-check", flag.ContinueOnError)
		off := fs.Bool("off", false, "disable the admission gate")
		if err := fs.Parse(partitionFlags(args[1:])); err != nil || fs.NArg() != 1 {
			return fatalf("usage: pvm route require-check <vm> [--off]")
		}
		path := "/v1/vms/" + fs.Arg(0) + "/require-check"
		if *off {
			path += "?off=1"
		}
		var out map[string]any
		if err := c.Post(path, nil, &out); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": out}))
		}
		fmt.Printf("require-check for %s: %v\n", fs.Arg(0), out["require_check"])
		return 0
	case "add":
		return routeAdd(c, args[1:])
	case "rm":
		if len(args) < 2 {
			return routeUsage()
		}
		if _, err := strconv.Atoi(args[1]); err != nil {
			return fatalf("index must be a number")
		}
		if err := c.Delete("/v1/routes/"+args[1], nil); err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("removed rule %s\n", args[1])
		return 0
	case "default":
		fs := flag.NewFlagSet("route default", flag.ContinueOnError)
		via := fs.String("via", "", "exit-node name, direct or noexit")
		if err := fs.Parse(args[1:]); err != nil {
			return fatalf("%v", err)
		}
		if *via == "" {
			return routeUsage()
		}
		var resp map[string]any
		if err := c.Post("/v1/routes/default", map[string]string{"via": *via}, &resp); err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("cluster default route -> %s\n", *via)
		fmt.Println("config pushed; the gateway converges within a few seconds.")
		return 0
	default:
		fs := flag.NewFlagSet("route", flag.ContinueOnError)
		via := fs.String("via", "", "exit-node name, direct, noexit, or default to follow the cluster default")
		if err := fs.Parse(args[1:]); err != nil {
			return fatalf("%v", err)
		}
		if *via == "" {
			return routeUsage()
		}
		var resp map[string]any
		if err := c.Post("/v1/vms/"+args[0]+"/route", map[string]string{"via": *via}, &resp); err != nil {
			return fatalf("%v", err)
		}
		switch *via {
		case exit.RouteDefault:
			fmt.Printf("%s: follows the cluster default route\n", args[0])
		case exit.RouteNoExit:
			fmt.Printf("%s: noexit, external egress blocked (SSH, mounts and host port maps stay up)\n", args[0])
		default:
			fmt.Printf("%s: default route -> %s\n", args[0], *via)
		}
		fmt.Println(vmRouteOutcome(args[0], resp))
		if note, _ := resp["note"].(string); note != "" {
			fmt.Println(note)
		}
		return 0
	}
}

func routeAction(via string) string {
	switch via {
	case exit.RouteDirect:
		return "direct"
	case exit.RouteNoExit:
		return "blocked"
	}
	return "proxy"
}

// vmRouteOutcome says what the daemon did beyond saving the route.
func vmRouteOutcome(name string, resp map[string]any) string {
	if restarted, _ := resp["restarted"].(bool); restarted {
		return "vm was running; it was stopped and restarted to apply the route, and is ssh-ready again."
	}
	if pushed, _ := resp["pushed"].(bool); !pushed {
		return fmt.Sprintf("route saved; no gateway is running, so it is applied when %s next starts.", name)
	}
	return "config pushed; the gateway converges within a few seconds. Live connections whose route changed have been reset and will reconnect via the new route."
}

func routeAdd(c *daemon.Client, args []string) int {
	if len(args) < 1 || (args[0] != "direct" && args[0] != "proxy" && args[0] != "internal") {
		return routeUsage()
	}
	action := args[0]
	fs := flag.NewFlagSet("route add", flag.ContinueOnError)
	suffix := fs.String("domain-suffix", "", "match domain suffix (example.com covers a.example.com)")
	prefix := fs.String("domain-prefix", "", "match domain prefix")
	keyword := fs.String("domain-keyword", "", "match domain substring")
	cidr := fs.String("cidr", "", "match destination CIDR (10.0.0.0/8)")
	via := fs.String("via", "", "exit-node name, or noexit to block (required for proxy)")
	dns := fs.String("dns", "", "internal resolver host[:port] (required for internal)")
	if err := fs.Parse(args[1:]); err != nil {
		return fatalf("%v", err)
	}
	typ, pattern := "", ""
	for _, e := range []struct{ t, v string }{
		{"domain-suffix", *suffix}, {"domain-prefix", *prefix},
		{"domain-keyword", *keyword}, {"cidr", *cidr},
	} {
		if e.v != "" {
			if typ != "" {
				return fatalf("only one match type per rule")
			}
			typ, pattern = e.t, e.v
		}
	}
	if typ == "" {
		return routeUsage()
	}
	if action == "proxy" && *via == "" {
		return fatalf("proxy rules need --via <exit> or --via noexit")
	}
	body := map[string]string{"type": typ, "pattern": pattern, "action": action, "via": *via, "dns": *dns}
	var resp map[string]any
	if err := c.Post("/v1/routes", body, &resp); err != nil {
		return fatalf("%v", err)
	}
	target := *via
	if action == "internal" {
		target = *dns
		if target == "" {
			target = "(host dns)"
		}
	}
	if action == "proxy" && target == exit.RouteNoExit {
		action = "blocked"
	}
	fmt.Printf("rule %v: %s %s -> %s %s\n", resp["index"], typ, pattern, action, target)
	return 0
}

func routeUsage() int {
	fmt.Fprintln(os.Stderr, `usage:
  pvm route ls
  pvm route explain <vm> <domain-or-ip>
  pvm route add direct|proxy [--domain-suffix|--domain-prefix|--domain-keyword|--cidr] <value> [--via <exit|noexit>]
  pvm route add internal [--domain-suffix|--domain-prefix|--domain-keyword] <value> [--dns <host[:port]>]  (no --dns = resolve via host DNS)
  pvm route rm <index>
  pvm route <vm> --via <exit|direct|noexit|default>  (default: follow the cluster default again)
  pvm route default --via <exit|direct|noexit>  (cluster-wide fallback for unmatched traffic)
  noexit cuts off external egress through the host and every exit; SSH, mounts and host port maps stay up;
  as a proxy rule's --via it blocks just the matched domains or CIDR`)
	return 2
}
