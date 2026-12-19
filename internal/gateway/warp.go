package gateway

import "net"

func (m *exitManager) TunnelDNSAddr(name string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name = m.resolveTargetLocked(name)
	if name == "" {
		return "", false
	}
	t, ok := m.tuns[name]
	if !ok {
		return "", false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.dev == nil || t.def.DNS == "" {
		return "", false
	}
	return net.JoinHostPort(t.def.DNS, "53"), true
}
