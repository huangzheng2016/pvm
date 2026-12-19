package cluster

import (
	"fmt"

	"github.com/huangzheng2016/pvm/internal/gw/rules"
)

func (s *Store) SetRules(id int, rs []rules.Rule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	if len(rs) == 0 {
		c.Rules = nil
	} else {
		c.Rules = append([]rules.Rule(nil), rs...)
	}
	return s.saveCluster(id, previous)
}

// SetVMExit pins a VM's default route. An explicit "direct" is kept so
// the VM does not inherit a later cluster default; "" removes the override.
func (s *Store) SetVMExit(id int, vmName, exit string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	if c.VMExits == nil {
		c.VMExits = map[string]string{}
	}
	if exit == "" {
		delete(c.VMExits, vmName)
	} else {
		c.VMExits[vmName] = exit
	}
	return s.saveCluster(id, previous)
}

// SetPaused pauses or resumes external egress for vmName, or the whole
// cluster when vmName is empty.
func (s *Store) SetPaused(id int, vmName string, paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	if vmName != "" && c.VMs[vmName] == nil {
		return fmt.Errorf("vm %q is not in cluster %d", vmName, id)
	}
	key := vmName
	if key == "" {
		key = "*"
	}
	previous := c.deepCopy()
	if c.Paused == nil {
		c.Paused = map[string]bool{}
	}
	if paused {
		c.Paused[key] = true
	} else {
		delete(c.Paused, key)
	}
	return s.saveCluster(id, previous)
}

func (s *Store) SetRequireCheck(id int, vmName string, required bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	if c.VMs[vmName] == nil {
		return fmt.Errorf("vm %q is not in cluster %d", vmName, id)
	}
	previous := c.deepCopy()
	if c.RequireCheck == nil {
		c.RequireCheck = map[string]bool{}
	}
	if required {
		c.RequireCheck[vmName] = true
	} else {
		delete(c.RequireCheck, vmName)
	}
	return s.saveCluster(id, previous)
}

// SetDefaultExit sets the cluster-wide fallback route; "" or "direct"
// restores direct egress for unmatched traffic.
func (s *Store) SetDefaultExit(id int, exit string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	if exit == "direct" {
		exit = ""
	}
	c.DefaultExit = exit
	return s.saveCluster(id, previous)
}

func (s *Store) CreateRuleGroup(id int, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	if c.RuleGroups != nil {
		if _, exists := c.RuleGroups[name]; exists {
			return fmt.Errorf("rule group %q already exists", name)
		}
	}
	previous := c.deepCopy()
	if c.RuleGroups == nil {
		c.RuleGroups = map[string][]rules.Rule{}
	}
	c.RuleGroups[name] = []rules.Rule{}
	return s.saveCluster(id, previous)
}

func (s *Store) SetRuleGroup(id int, name string, rs []rules.Rule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	if c.RuleGroups == nil {
		c.RuleGroups = map[string][]rules.Rule{}
	}
	cp := make([]rules.Rule, len(rs))
	copy(cp, rs)
	c.RuleGroups[name] = cp
	return s.saveCluster(id, previous)
}

func (s *Store) RemoveRuleGroup(id int, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	if _, exists := c.RuleGroups[name]; !exists {
		return fmt.Errorf("rule group %q not found", name)
	}
	previous := c.deepCopy()
	delete(c.RuleGroups, name)
	return s.saveCluster(id, previous)
}

// AddGroupRule appends r to group (when at < 0 or at >= len) or inserts it at at.
func (s *Store) AddGroupRule(id int, group string, r rules.Rule, at int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return 0, fmt.Errorf("cluster %d does not exist", id)
	}
	list, exists := c.RuleGroups[group]
	if !exists {
		return 0, fmt.Errorf("rule group %q not found", group)
	}
	previous := c.deepCopy()
	if at < 0 || at >= len(list) {
		list = append(list, r)
		c.RuleGroups[group] = list
		return len(list) - 1, s.saveCluster(id, previous)
	}
	next := make([]rules.Rule, 0, len(list)+1)
	next = append(next, list[:at]...)
	next = append(next, r)
	next = append(next, list[at:]...)
	c.RuleGroups[group] = next
	return at, s.saveCluster(id, previous)
}

func (s *Store) MoveGroupRule(id int, group string, from, to int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	list, exists := c.RuleGroups[group]
	if !exists {
		return fmt.Errorf("rule group %q not found", group)
	}
	if from < 0 || from >= len(list) {
		return fmt.Errorf("from index %d out of range", from)
	}
	if to < 0 || to >= len(list) {
		return fmt.Errorf("to index %d out of range", to)
	}
	if from == to {
		return nil
	}
	previous := c.deepCopy()
	item := list[from]
	rest := append(append([]rules.Rule(nil), list[:from]...), list[from+1:]...)
	next := make([]rules.Rule, 0, len(list))
	next = append(next, rest[:to]...)
	next = append(next, item)
	next = append(next, rest[to:]...)
	c.RuleGroups[group] = next
	return s.saveCluster(id, previous)
}

func (s *Store) RemoveGroupRule(id int, group string, index int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	list, exists := c.RuleGroups[group]
	if !exists {
		return fmt.Errorf("rule group %q not found", group)
	}
	if index < 0 || index >= len(list) {
		return fmt.Errorf("rule index %d out of range", index)
	}
	previous := c.deepCopy()
	c.RuleGroups[group] = append(append([]rules.Rule(nil), list[:index]...), list[index+1:]...)
	return s.saveCluster(id, previous)
}
