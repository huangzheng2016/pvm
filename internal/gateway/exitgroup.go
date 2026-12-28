package gateway

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

const (
	// exitGroupFailbackHold is the continuous healthy duration a higher-priority
	// member must maintain before an exit group automatically fails back to it.
	exitGroupFailbackHold = 60 * time.Second
	// ExitGroupStatusPath records each group's currently active member exit so
	// the host daemon/CLI/Desktop can display live failover state.
	ExitGroupStatusPath = "/run/pvm/exit-groups.json"
)

// setExitHealth updates the continuous-health timestamp for an individual exit.
// It uses the leaf healthMu lock so runTunnel/cleanupDevice never acquire m.mu
// while teardownLocked waits on <-t.done under m.mu.
func (m *exitManager) setExitHealth(name string, healthy bool, now time.Time) {
	m.healthMu.Lock()
	if m.healthySince == nil {
		m.healthySince = map[string]time.Time{}
	}
	if !healthy {
		delete(m.healthySince, name)
	} else if _, ok := m.healthySince[name]; !ok {
		m.healthySince[name] = now
	}
	m.healthMu.Unlock()
}

func (m *exitManager) exitHealthySinceLocked(name string) (time.Time, bool) {
	m.healthMu.Lock()
	since, ok := m.healthySince[name]
	m.healthMu.Unlock()
	if !ok || since.IsZero() {
		return time.Time{}, false
	}
	if port := m.mihomoPorts[name]; port > 0 {
		if !m.mihomoUp[name] {
			return time.Time{}, false
		}
		return since, true
	}
	t, ok := m.tuns[name]
	if !ok {
		return time.Time{}, false
	}
	t.mu.RLock()
	up := t.dev != nil && !t.policyBlocked
	t.mu.RUnlock()
	if !up {
		return time.Time{}, false
	}
	return since, true
}

func (m *exitManager) isExitHealthyLocked(name string) bool {
	_, ok := m.exitHealthySinceLocked(name)
	return ok
}

// SetExitGroups updates the configured named exit groups and immediately
// evaluates active members.
func (m *exitManager) SetExitGroups(groups map[string][]string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.groups = make(map[string][]string, len(groups))
	for name, members := range groups {
		m.groups[name] = append([]string(nil), members...)
	}
	if m.groupActive == nil {
		m.groupActive = map[string]string{}
	}
	for name := range m.groupActive {
		if _, ok := m.groups[name]; !ok {
			delete(m.groupActive, name)
		}
	}
	return m.evaluateGroupsLocked(now)
}

// ReconcileGroups evaluates ordered failover and 60s continuous-health
// failback across all configured exit groups, returning true if any group's
// active member changed.
func (m *exitManager) ReconcileGroups(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.evaluateGroupsLocked(now)
}

func (m *exitManager) evaluateGroupsLocked(now time.Time) bool {
	if len(m.groups) == 0 {
		return false
	}
	if m.groupActive == nil {
		m.groupActive = map[string]string{}
	}
	hold := m.failbackHold
	if hold <= 0 {
		hold = exitGroupFailbackHold
	}
	changed := false
	for gName, members := range m.groups {
		cur := m.groupActive[gName]
		next := cur
		curIdx := slices.Index(members, cur)
		if cur == "" || curIdx < 0 || !m.isExitHealthyLocked(cur) {
			// Initial selection or immediate failover to the first healthy member.
			next = ""
			for _, member := range members {
				if m.isExitHealthyLocked(member) {
					next = member
					break
				}
			}
		} else if curIdx > 0 {
			// Currently on a fallback member: fail back automatically once a
			// higher-priority member has been continuously healthy for hold.
			for i := 0; i < curIdx; i++ {
				cand := members[i]
				if since, ok := m.exitHealthySinceLocked(cand); ok && now.Sub(since) >= hold {
					next = cand
					break
				}
			}
		}
		if next != cur {
			m.groupActive[gName] = next
			changed = true
			if next == "" {
				log.Printf("exit group %s: all members unhealthy; failing closed (noexit)", gName)
			} else if cur == "" {
				log.Printf("exit group %s: active -> %s", gName, next)
			} else {
				log.Printf("exit group %s: switched %s -> %s", gName, cur, next)
			}
		}
	}
	return changed
}

// resolveTargetLocked maps an exit group name to its currently active healthy
// member (or "" when all members are down), and returns individual exit names
// unchanged. Callers hold m.mu.
func (m *exitManager) resolveTargetLocked(target string) string {
	if _, isGroup := m.groups[target]; isGroup {
		return m.groupActive[target]
	}
	return target
}

// ResolveExit maps an exit group name to its active member exit, or returns
// target unchanged for individual exits. Returns "" when a group is fail-closed.
func (m *exitManager) ResolveExit(target string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolveTargetLocked(target)
}

// GroupActiveSnapshot returns a copy of groupName -> activeMember.
func (m *exitManager) GroupActiveSnapshot() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.groupActive))
	for k, v := range m.groupActive {
		out[k] = v
	}
	return out
}

func writeExitGroupStatus(active map[string]string) {
	if err := os.MkdirAll(filepath.Dir(ExitGroupStatusPath), 0o700); err != nil {
		return
	}
	data, err := json.Marshal(active)
	if err != nil {
		return
	}
	_ = fsutil.AtomicWrite(ExitGroupStatusPath, data, 0o600)
}
