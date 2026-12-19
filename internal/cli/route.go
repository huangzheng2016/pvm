package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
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
	LegacyRules []ruleView            `json:"legacy_rules"`
	RuleGroups  map[string][]ruleView `json:"rule_groups"`
	VMExits     map[string]string     `json:"vm_exits"`
	DefaultExit string                `json:"default_exit"`
	Paused      map[string]bool       `json:"paused"`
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
		fmt.Fprintln(tw, "GROUP/SCOPE\tINDEX\tTYPE\tPATTERN\tACTION\tVIA")
		groupNames := make([]string, 0, len(v.RuleGroups))
		for g := range v.RuleGroups {
			groupNames = append(groupNames, g)
		}
		sort.Strings(groupNames)
		for _, g := range groupNames {
			for i, r := range v.RuleGroups[g] {
				via := r.Exit
				if r.Action == "internal" {
					via = r.DNS
					if via == "" {
						via = "(host dns)"
					}
				}
				action := r.Action
				if r.Action == "proxy" {
					action = routeAction(r.Exit)
				}
				fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\n", g, i, r.Type, r.Pattern, action, via)
			}
			fmt.Fprintf(tw, "%s\t[terminal]\tany\t*\tblocked\t%s\n", g, exit.RouteNoExit)
		}
		for vm, via := range v.VMExits {
			fmt.Fprintf(tw, "vm\t\t%s\t\t%s\t%s\n", vm, routeAction(via), via)
		}
		def := v.DefaultExit
		if def == "" {
			def = exit.RouteDirect
		}
		fmt.Fprintf(tw, "cluster-default\t\t*\t\troute\t%s\n", def)
		for target := range v.Paused {
			fmt.Fprintf(tw, "paused\t\t%s\t\tegress\tblocked\n", target)
		}
		tw.Flush()
		if len(v.LegacyRules) > 0 {
			fmt.Println()
			fmt.Println("Legacy global rules (deprecated; still active until cleared with `pvm route legacy clear -y`, after which they stop applying):")
			ltw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(ltw, "INDEX\tTYPE\tPATTERN\tACTION\tVIA")
			for i, r := range v.LegacyRules {
				via := r.Exit
				if r.Action == "internal" {
					via = r.DNS
					if via == "" {
						via = "(host dns)"
					}
				}
				action := r.Action
				if r.Action == "proxy" {
					action = routeAction(r.Exit)
				}
				fmt.Fprintf(ltw, "%d\t%s\t%s\t%s\t%s\n", i, r.Type, r.Pattern, action, via)
			}
			ltw.Flush()
		}
		return 0
	case "group":
		return cmdRouteGroup(c, args[1:])
	case "legacy":
		return cmdRouteLegacy(c, args[1:])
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
		return fatalf("cluster-global `pvm route add` was retired; create a split-rule group with `pvm route group create <group>`, add rules with `pvm route group add <group> ...`, and attach it with `pvm route <vm> --via <group>` (or clear remaining legacy global rules with `pvm route legacy clear -y`)")
	case "rm":
		return fatalf("cluster-global `pvm route rm` was retired; use `pvm route group remove-rule <group> <index>` or `pvm route group rm <group>`, or clear remaining legacy global rules all at once with `pvm route legacy clear -y`")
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

func cmdRouteGroup(c *daemon.Client, args []string) int {
	if len(args) == 0 {
		return routeUsage()
	}
	switch args[0] {
	case "ls", "list":
		var v routeListView
		if err := c.Get("/v1/routes", &v); err != nil {
			return fatalf("%v", err)
		}
		filter := ""
		if len(args) == 2 {
			filter = args[1]
		} else if len(args) > 2 {
			return routeUsage()
		}
		if filter != "" {
			rs, ok := v.RuleGroups[filter]
			if !ok {
				return fatalf("rule group %q not found", filter)
			}
			if jsonOutput {
				return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"name": filter, "rules": rs}}))
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "INDEX\tTYPE\tPATTERN\tACTION\tVIA")
			for i, r := range rs {
				via := r.Exit
				if r.Action == "internal" {
					via = r.DNS
					if via == "" {
						via = "(host dns)"
					}
				}
				action := r.Action
				if r.Action == "proxy" {
					action = routeAction(r.Exit)
				}
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", i, r.Type, r.Pattern, action, via)
			}
			fmt.Fprintf(tw, "[terminal]\tany\t*\tblocked\t%s\n", exit.RouteNoExit)
			tw.Flush()
			return 0
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": v.RuleGroups}))
		}
		if len(v.RuleGroups) == 0 {
			fmt.Println("no split-rule groups configured")
			return 0
		}
		names := make([]string, 0, len(v.RuleGroups))
		for g := range v.RuleGroups {
			names = append(names, g)
		}
		sort.Strings(names)
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "GROUP\tRULES")
		for _, g := range names {
			fmt.Fprintf(tw, "%s\t%d (+ terminal noexit)\n", g, len(v.RuleGroups[g]))
		}
		tw.Flush()
		return 0
	case "create":
		if len(args) != 2 {
			return routeUsage()
		}
		var resp map[string]any
		if err := c.Post("/v1/route-groups", map[string]string{"name": args[1]}, &resp); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": resp}))
		}
		fmt.Printf("created rule group %s (terminal fallback: noexit)\n", args[1])
		return 0
	case "rm", "del":
		if len(args) != 2 {
			return routeUsage()
		}
		if err := c.Delete("/v1/route-groups/"+args[1], nil); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]string{"removed": args[1]}}))
		}
		fmt.Printf("removed rule group %s\n", args[1])
		return 0
	case "clear":
		if len(args) != 2 {
			return routeUsage()
		}
		var resp map[string]any
		if err := c.Put("/v1/route-groups/"+args[1], map[string]any{"rules": []any{}}, &resp); err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("cleared rule group %s (terminal fallback: noexit)\n", args[1])
		return 0
	case "add":
		if len(args) < 3 {
			return routeUsage()
		}
		group := args[1]
		action := args[2]
		if action != "direct" && action != "proxy" && action != "internal" {
			return routeUsage()
		}
		fs := flag.NewFlagSet("route group add", flag.ContinueOnError)
		suffix := fs.String("domain-suffix", "", "match domain suffix")
		prefix := fs.String("domain-prefix", "", "match domain prefix")
		keyword := fs.String("domain-keyword", "", "match domain substring")
		cidr := fs.String("cidr", "", "match destination CIDR (10.0.0.0/8)")
		anyMatch := fs.Bool("any", false, "match any remaining destination (*)")
		via := fs.String("via", "", "exit, exit group, or noexit (required for proxy)")
		dns := fs.String("dns", "", "internal resolver host[:port] (for internal)")
		at := fs.Int("at", -1, "insert at 0-based index (default: append)")
		if err := fs.Parse(args[3:]); err != nil {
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
		if *anyMatch {
			if typ != "" {
				return fatalf("only one match type per rule")
			}
			typ, pattern = "any", "*"
		}
		if typ == "" {
			return routeUsage()
		}
		if action == "proxy" && *via == "" {
			return fatalf("proxy rules need --via <exit|exit-group|noexit>")
		}
		body := map[string]any{"type": typ, "pattern": pattern, "action": action, "via": *via, "dns": *dns}
		if *at >= 0 {
			body["at"] = *at
		}
		var resp map[string]any
		if err := c.Post("/v1/route-groups/"+group+"/rules", body, &resp); err != nil {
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
		fmt.Printf("%s[%v]: %s %s -> %s %s\n", group, resp["index"], typ, pattern, action, target)
		return 0
	case "move":
		if len(args) != 4 {
			return routeUsage()
		}
		from, err1 := strconv.Atoi(args[2])
		to, err2 := strconv.Atoi(args[3])
		if err1 != nil || err2 != nil {
			return fatalf("from and to indices must be numbers")
		}
		var resp map[string]any
		if err := c.Post("/v1/route-groups/"+args[1]+"/move", map[string]int{"from": from, "to": to}, &resp); err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("%s: moved rule %d -> %d\n", args[1], from, to)
		return 0
	case "remove-rule", "rule-rm":
		if len(args) != 3 {
			return routeUsage()
		}
		if _, err := strconv.Atoi(args[2]); err != nil {
			return fatalf("index must be a number")
		}
		if err := c.Delete("/v1/route-groups/"+args[1]+"/rules/"+args[2], nil); err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("%s: removed rule %s\n", args[1], args[2])
		return 0
	default:
		return routeUsage()
	}
}

func cmdRouteLegacy(c *daemon.Client, args []string) int {
	if len(args) < 1 || args[0] != "clear" {
		return fatalf("usage: pvm route legacy clear [-y]")
	}
	fs := flag.NewFlagSet("route legacy clear", flag.ContinueOnError)
	yes := fs.Bool("y", false, "skip confirmation prompt")
	yesLong := fs.Bool("yes", false, "skip confirmation prompt")
	if err := fs.Parse(partitionFlags(args[1:])); err != nil || fs.NArg() != 0 {
		return fatalf("usage: pvm route legacy clear [-y]")
	}
	confirmed := *yes || *yesLong
	if !confirmed {
		if !stdinIsTTY() {
			return fatalf("refusing to clear legacy global rules without confirmation; pass -y (`pvm route legacy clear -y`)")
		}
		if !confirmAction(os.Stdin, os.Stderr, "Clear all deprecated legacy global rules? Once cleared, they stop applying.") {
			return fatalf("aborted; pass -y to skip confirmation")
		}
	}
	var out struct {
		Cleared int `json:"cleared"`
	}
	if err := c.Delete("/v1/routes", &out); err != nil {
		return fatalf("%v", err)
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"cleared": out.Cleared}}))
	}
	fmt.Printf("cleared %d legacy global rule(s)\n", out.Cleared)
	return 0
}

func routeUsage() int {
	fmt.Fprintln(os.Stderr, `usage:
  pvm route ls
  pvm route explain <vm> <domain-or-ip>
  pvm route group ls [group] [--json]
  pvm route group create <group>
  pvm route group rm <group>
  pvm route group clear <group>
  pvm route group add <group> direct|proxy [--domain-suffix|--domain-prefix|--domain-keyword|--cidr] <value> | --any [--via <exit|exit-group|noexit>] [--at N]
  pvm route group add <group> internal [--domain-suffix|--domain-prefix|--domain-keyword] <value> [--dns <host[:port]>] [--at N]
  pvm route group move <group> <from> <to>
  pvm route group remove-rule <group> <index>
  pvm route legacy clear [-y]
  pvm route <vm> --via <exit|exit-group|rule-group|direct|noexit|default>
  pvm route default --via <exit|exit-group|rule-group|direct|noexit>
  every rule group ends in an immutable terminal noexit fallback; rule groups cannot nest other rule groups`)
	return 2
}
