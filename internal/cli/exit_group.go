package cli

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func checkExitNameFree(p *paths.Paths, name string) error {
	if p == nil {
		return nil
	}
	if _, err := exit.GetGroup(p.ExitGroupsFile(), name); err == nil {
		return fmt.Errorf("name %q is already used by an exit group", name)
	}
	if store, err := cluster.LoadStore(p.Clusters); err == nil {
		if cl := store.Get(cluster.DefaultClusterID); cl != nil && cl.RuleGroups != nil {
			if _, ok := cl.RuleGroups[name]; ok {
				return fmt.Errorf("name %q is already used by a split-rule group", name)
			}
		}
	}
	return nil
}

func cmdExitGroup(args []string) int {
	args = scanJSONFlag(args)
	if len(args) == 0 {
		return exitGroupUsage()
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	switch args[0] {
	case "ls", "list":
		if len(args) != 1 {
			return exitGroupUsage()
		}
		type groupRow struct {
			Name    string   `json:"name"`
			Members []string `json:"members"`
			Active  string   `json:"active,omitempty"`
		}
		var rows []groupRow
		if c, err := ensureDaemon(p); err == nil {
			var resp struct {
				Groups []groupRow `json:"groups"`
			}
			if err := c.Get("/v1/exit-groups", &resp); err == nil {
				rows = resp.Groups
			}
		}
		if rows == nil {
			gs, err := exit.LoadGroups(p.ExitGroupsFile())
			if err != nil {
				return fatalf("%v", err)
			}
			for _, g := range gs {
				rows = append(rows, groupRow{Name: g.Name, Members: g.Members})
			}
		}
		if jsonOutput {
			if rows == nil {
				rows = []groupRow{}
			}
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": rows}))
		}
		if len(rows) == 0 {
			fmt.Println("no exit groups configured")
			return 0
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tACTIVE\tMEMBERS")
		for _, r := range rows {
			act := r.Active
			if act == "" {
				act = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, act, strings.Join(r.Members, ", "))
		}
		tw.Flush()
		return 0
	case "set":
		if len(args) < 3 {
			return exitGroupUsage()
		}
		name := args[1]
		members := args[2:]
		c, err := ensureDaemon(p)
		if err != nil {
			return fatalf("%v", err)
		}
		var resp map[string]any
		if err := c.Put("/v1/exit-groups/"+name, map[string]any{"members": members}, &resp); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": resp}))
		}
		fmt.Printf("exit group %s -> %s\n", name, strings.Join(members, " -> "))
		return 0
	case "rm", "del":
		if len(args) != 2 {
			return exitGroupUsage()
		}
		name := args[1]
		c, err := ensureDaemon(p)
		if err != nil {
			return fatalf("%v", err)
		}
		if err := c.Delete("/v1/exit-groups/"+name, nil); err != nil {
			return fatalf("%v", err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]string{"removed": name}}))
		}
		fmt.Printf("removed exit group %s\n", name)
		return 0
	default:
		return exitGroupUsage()
	}
}

func exitGroupUsage() int {
	fmt.Fprintln(os.Stderr, `usage:
  pvm exit group ls [--json]
  pvm exit group set <name> <exit1> [exit2...]
  pvm exit group rm <name>`)
	return 2
}
