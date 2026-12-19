package desktop

import (
	"reflect"
	"testing"

	"github.com/huangzheng2016/pvm/internal/exit"
)

func TestDesktopExitAndRuleGroups(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"exit1", "exit2"} {
		if err := exit.SaveEntry(f.app.exitsDir(), &exit.Entry{Name: name, Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := exit.SaveGroup(f.app.p.ExitGroupsFile(), f.app.exitsDir(), exit.Group{Name: "us-pool", Members: []string{"exit1", "exit2"}}); err != nil {
		t.Fatal(err)
	}
	f.daemon.set("/v1/exit-groups", `{"groups":[{"name":"us-pool","members":["exit1","exit2"],"active":"exit1"}]}`)
	f.daemon.set("/v1/clusters", `[{"id":1,"vm_exits":{"dev1":"work-rules"},"default_exit":"us-pool","rule_groups":{"work-rules":[{"type":"domain-suffix","pattern":"example.com","action":"direct"},{"type":"any","pattern":"*","action":"proxy","exit":"us-pool"}]}}]`)

	egs, err := f.app.ExitGroups()
	if err != nil || len(egs) != 1 || egs[0].Name != "us-pool" || egs[0].Active != "exit1" || !egs[0].Default {
		t.Fatalf("ExitGroups = %+v, %v", egs, err)
	}
	rgs, err := f.app.RouteGroups()
	if err != nil || len(rgs) != 1 || rgs[0].Name != "work-rules" || len(rgs[0].Rules) != 2 {
		t.Fatalf("RouteGroups = %+v, %v", rgs, err)
	}

	// Single drag-and-drop move emits one atomic `pvm route group move`.
	was := rgs[0].Rules
	swapped := []RouteRule{was[1], was[0]}
	tk, err := f.app.SaveRouteGroup("work-rules", was, swapped)
	if err != nil || !tk.OK {
		t.Fatalf("SaveRouteGroup move = %+v, %v", tk, err)
	}
	if got := f.runner.argvs(); !reflect.DeepEqual(got[len(got)-1], "route group move work-rules 0 1") {
		t.Fatalf("expected single atomic move, got %v", got)
	}

	// Nested rule group inside a rule must be rejected.
	if _, err := f.app.SaveRouteGroup("work-rules", was, []RouteRule{{Type: "any", Pattern: "*", Action: "proxy", Exit: "work-rules"}}); err == nil {
		t.Fatal("nested rule group should be refused")
	}

	// SetExitGroup runs `pvm exit group set`.
	if tk, err := f.app.SetExitGroup("us-pool", []string{"exit2", "exit1"}); err != nil || !tk.OK {
		t.Fatalf("SetExitGroup = %+v, %v", tk, err)
	}
}

func TestRemoveExitAndGroupUpfrontRefusals(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"exit1", "exit2"} {
		if err := exit.SaveEntry(f.app.exitsDir(), &exit.Entry{Name: name, Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := exit.SaveGroup(f.app.p.ExitGroupsFile(), f.app.exitsDir(), exit.Group{Name: "us-pool", Members: []string{"exit1", "exit2"}}); err != nil {
		t.Fatal(err)
	}
	f.daemon.set("/v1/clusters", `[{"id":1,"default_exit":"exit1","vm_exits":{"dev1":"us-pool"},"rule_groups":{"work-rules":[{"type":"any","pattern":"*","action":"proxy","exit":"us-pool"}],"other-rules":[]},"rules":[{"type":"domain-suffix","pattern":"example.com","action":"proxy","exit":"us-pool"}]}]`)

	// RemoveExit refused upfront when still a member of an exit group: zero commands run.
	if _, err := f.app.RemoveExit("exit1", "noexit", true); err == nil {
		t.Fatal("RemoveExit should refuse when exit is in an exit group")
	}
	if got := f.runner.argvs(); len(got) != 0 {
		t.Fatalf("RemoveExit ran commands despite exit-group membership: %v", got)
	}

	// RemoveExitGroup refused upfront when referenced by legacy global rules: zero commands run.
	if _, err := f.app.RemoveExitGroup("us-pool", "noexit", true); err == nil {
		t.Fatal("RemoveExitGroup should refuse when referenced by legacy global rules")
	}
	if got := f.runner.argvs(); len(got) != 0 {
		t.Fatalf("RemoveExitGroup ran commands despite legacy rule ref: %v", got)
	}

	// Clear legacy rules from cluster state; now test rule-group moveTo rejection.
	f.daemon.set("/v1/clusters", `[{"id":1,"default_exit":"us-pool","vm_exits":{"dev1":"us-pool"},"rule_groups":{"work-rules":[{"type":"any","pattern":"*","action":"proxy","exit":"us-pool"}],"other-rules":[]}}]`)
	if _, err := f.app.RemoveExitGroup("us-pool", "other-rules", true); err == nil {
		t.Fatal("RemoveExitGroup should refuse moving rule-group references to another rule group")
	}
	if got := f.runner.argvs(); len(got) != 0 {
		t.Fatalf("RemoveExitGroup ran commands despite invalid rule-group target: %v", got)
	}

	// Valid moveTo succeeds and rewrites rule-group rules before removing the group.
	tk, err := f.app.RemoveExitGroup("us-pool", "direct", true)
	if err != nil || !tk.OK {
		t.Fatalf("RemoveExitGroup(direct) = %+v, %v", tk, err)
	}
	want := []string{
		"route default --via direct",
		"route dev1 --via direct",
		"route group remove-rule work-rules 0",
		"route group add work-rules direct --any",
		"exit group rm us-pool",
	}
	if got := f.runner.argvs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("RemoveExitGroup argvs = %q\nwant %q", got, want)
	}

	// RemoveExit refused upfront when referenced by legacy global rules (after removing group).
	if err := exit.RemoveGroup(f.app.p.ExitGroupsFile(), "us-pool"); err != nil {
		t.Fatal(err)
	}
	f.runner.calls = nil
	f.daemon.set("/v1/clusters", `[{"id":1,"default_exit":"exit1","rules":[{"type":"cidr","pattern":"203.0.113.0/24","action":"proxy","exit":"exit1"}]}]`)
	if _, err := f.app.RemoveExit("exit1", "noexit", true); err == nil {
		t.Fatal("RemoveExit should refuse when referenced by legacy global rules")
	}
	if got := f.runner.argvs(); len(got) != 0 {
		t.Fatalf("RemoveExit ran commands despite legacy rule ref: %v", got)
	}
}
