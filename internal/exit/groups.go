package exit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

// Group is a named ordered failover list of registered individual exits.
type Group struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

type groupsDoc struct {
	Groups []Group `json:"groups"`
}

// LoadGroups reads all named exit groups from file, sorted by Name.
// A missing file returns an empty slice and nil error.
func LoadGroups(file string) ([]Group, error) {
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc groupsDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("parse exit groups %s: %w", file, err)
	}
	sort.Slice(doc.Groups, func(i, j int) bool { return doc.Groups[i].Name < doc.Groups[j].Name })
	return doc.Groups, nil
}

// GetGroup returns the named exit group, or os.ErrNotExist if absent.
func GetGroup(file, name string) (*Group, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("invalid exit group name %q", name)
	}
	groups, err := LoadGroups(file)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		if groups[i].Name == name {
			g := groups[i]
			g.Members = append([]string(nil), g.Members...)
			return &g, nil
		}
	}
	return nil, os.ErrNotExist
}

// ValidateGroup checks group naming, non-empty unique members, and that each
// member is a registered individual exit (never nested groups or reserved names).
func ValidateGroup(exitsDir string, g Group) error {
	if !ValidName(g.Name) {
		return fmt.Errorf("invalid exit group name %q", g.Name)
	}
	if Reserved(g.Name) {
		return fmt.Errorf("exit group name %q is reserved for routes; choose another name", g.Name)
	}
	if _, err := LoadEntry(exitsDir, g.Name); err == nil {
		return fmt.Errorf("name %q is already used by an exit", g.Name)
	}
	if len(g.Members) == 0 {
		return fmt.Errorf("exit group %q needs at least one member exit", g.Name)
	}
	seen := make(map[string]bool, len(g.Members))
	for _, m := range g.Members {
		if !ValidName(m) || Reserved(m) {
			return fmt.Errorf("invalid member exit name %q", m)
		}
		if seen[m] {
			return fmt.Errorf("duplicate member %q in exit group %q", m, g.Name)
		}
		seen[m] = true
		if _, err := LoadEntry(exitsDir, m); err != nil {
			return fmt.Errorf("member exit %q is not registered (see `pvm exit ls`)", m)
		}
	}
	return nil
}

// SaveGroup creates or replaces an exit group atomically.
func SaveGroup(file, exitsDir string, g Group) error {
	if err := ValidateGroup(exitsDir, g); err != nil {
		return err
	}
	groups, err := LoadGroups(file)
	if err != nil {
		return err
	}
	g.Members = append([]string(nil), g.Members...)
	replaced := false
	for i := range groups {
		if groups[i].Name == g.Name {
			groups[i] = g
			replaced = true
			break
		}
	}
	if !replaced {
		groups = append(groups, g)
	}
	return writeGroups(file, groups)
}

// RemoveGroup deletes the named exit group atomically.
func RemoveGroup(file, name string) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid exit group name %q", name)
	}
	groups, err := LoadGroups(file)
	if err != nil {
		return err
	}
	idx := -1
	for i := range groups {
		if groups[i].Name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("exit group %q not found", name)
	}
	groups = append(groups[:idx], groups[idx+1:]...)
	return writeGroups(file, groups)
}

// GroupsReferencing returns the sorted names of exit groups containing member.
func GroupsReferencing(file, member string) ([]string, error) {
	groups, err := LoadGroups(file)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, g := range groups {
		for _, m := range g.Members {
			if m == member {
				out = append(out, g.Name)
				break
			}
		}
	}
	return out, nil
}

func writeGroups(file string, groups []Group) error {
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(groupsDoc{Groups: groups}, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(file, b, 0o600)
}
