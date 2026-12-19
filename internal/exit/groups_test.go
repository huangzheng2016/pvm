package exit

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestExitGroupsCRUDAndValidation(t *testing.T) {
	home := t.TempDir()
	exitsDir := filepath.Join(home, "exits")
	groupsFile := filepath.Join(home, "exit-groups.json")

	for _, name := range []string{"exit1", "exit2"} {
		if err := SaveEntry(exitsDir, &Entry{Name: name, Server: "vps.example.com:8443", Token: "YOUR_TOKEN"}); err != nil {
			t.Fatal(err)
		}
	}

	if err := SaveGroup(groupsFile, exitsDir, Group{Name: "us-pool", Members: []string{"exit1", "exit2"}}); err != nil {
		t.Fatalf("SaveGroup: %v", err)
	}
	g, err := GetGroup(groupsFile, "us-pool")
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}
	if !reflect.DeepEqual(g.Members, []string{"exit1", "exit2"}) {
		t.Fatalf("members = %v", g.Members)
	}

	// Collisions and invalid cases must be rejected.
	for _, bad := range []Group{
		{Name: "direct", Members: []string{"exit1"}},
		{Name: "noexit", Members: []string{"exit1"}},
		{Name: "default", Members: []string{"exit1"}},
		{Name: "exit1", Members: []string{"exit2"}},
		{Name: "empty-pool", Members: nil},
		{Name: "dup-pool", Members: []string{"exit1", "exit1"}},
		{Name: "missing-pool", Members: []string{"exit1", "no-such-exit"}},
		{Name: "nested-pool", Members: []string{"us-pool"}},
	} {
		if err := SaveGroup(groupsFile, exitsDir, bad); err == nil {
			t.Errorf("SaveGroup(%+v) unexpectedly succeeded", bad)
		}
	}

	// Update order.
	if err := SaveGroup(groupsFile, exitsDir, Group{Name: "us-pool", Members: []string{"exit2", "exit1"}}); err != nil {
		t.Fatalf("SaveGroup update: %v", err)
	}
	refs, err := GroupsReferencing(groupsFile, "exit2")
	if err != nil || !reflect.DeepEqual(refs, []string{"us-pool"}) {
		t.Fatalf("GroupsReferencing = %v, %v", refs, err)
	}

	// Exit ListEntries must ignore exit-groups.json (stored outside exits/).
	entries, err := ListEntries(exitsDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("ListEntries = %d, %v", len(entries), err)
	}

	if err := RemoveGroup(groupsFile, "us-pool"); err != nil {
		t.Fatalf("RemoveGroup: %v", err)
	}
	if _, err := GetGroup(groupsFile, "us-pool"); !os.IsNotExist(err) {
		t.Fatalf("expected not exist after remove, got %v", err)
	}
}
