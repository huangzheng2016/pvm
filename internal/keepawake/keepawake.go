// Package keepawake prevents idle system sleep while VMs or interactive
// sessions are active. It never blocks screen locking or explicit user sleep
// (such as closing a laptop lid).
package keepawake

import (
	"sync"
)

// Manager holds at most one platform sleep assertion, keyed by active state.
type Manager struct {
	mu      sync.Mutex
	active  bool
	release func()
	exited  <-chan struct{} // closed when the helper process exits
}

var acquireAssertion = acquire

func NewManager() *Manager { return &Manager{} }

// SetActive acquires the sleep assertion when active becomes true and
// releases it when active becomes false. Acquisition is best-effort.
func (m *Manager) SetActive(active bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reapExitedLocked()
	if active == m.active {
		return
	}
	if !active {
		if m.release != nil {
			m.release()
			m.release = nil
		}
		m.exited = nil
		m.active = false
		return
	}
	rel, exited, err := acquireAssertion()
	if err != nil {
		return
	}
	m.release = rel
	m.exited = exited
	m.active = true
	if exited != nil {
		go m.watchHelper(exited)
	}
}

// reapExitedLocked notices a helper that already died so SetActive(true)
// re-acquires immediately instead of waiting for watchHelper to be scheduled.
func (m *Manager) reapExitedLocked() {
	if !m.active || m.exited == nil {
		return
	}
	select {
	case <-m.exited:
		m.active = false
		m.release = nil
		m.exited = nil
	default:
	}
}

func (m *Manager) watchHelper(exited <-chan struct{}) {
	<-exited
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.exited == exited {
		m.active = false
		m.release = nil
		m.exited = nil
	}
}

func (m *Manager) Close() { m.SetActive(false) }
