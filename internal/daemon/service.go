package daemon

import (
	"path/filepath"
	"strings"
)

// ServiceState is what the login service of this user looks like.
type ServiceState string

const (
	ServiceNone    ServiceState = "none"    // the daemon does not start at login
	ServiceOld     ServiceState = "old"     // it does, but starts no VMs (before autostart)
	ServiceCurrent ServiceState = "current" // it does, and starts the autostart VMs
)

// serviceState reads a service definition: one that passes --at-login
// starts the autostart VMs.
func serviceState(def string) ServiceState {
	if strings.Contains(def, "--at-login") {
		return ServiceCurrent
	}
	return ServiceOld
}

// servicePathEnv gives the login service a predictable PATH that includes
// user-installed tools even when the session manager has a minimal PATH.
func servicePathEnv(home string, extra ...string) string {
	parts := append([]string{filepath.Join(home, ".local", "bin")}, extra...)
	parts = append(parts, "/usr/local/bin", "/usr/bin", "/bin")
	return strings.Join(parts, ":")
}
