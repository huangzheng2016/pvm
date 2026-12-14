package daemon

import (
	"net"
	"runtime"
	"strings"
	"testing"
)

// needsShell skips a test that stands in for ssh, scp or other commands
// with shell scripts, which Windows cannot run.
func needsShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stands in for commands with shell scripts")
	}
}

// shortTemp is where tests put unix sockets: /tmp keeps their paths under
// the length limit on macOS; Windows has no /tmp.
func shortTemp() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}

// listenEndpoint listens where the daemon dials an agent: a unix socket,
// or on Windows the loopback TCP endpoint paths.SocketEndpoint gives.
func listenEndpoint(endpoint string) (net.Listener, error) {
	if addr, ok := strings.CutPrefix(endpoint, "tcp:"); ok {
		return net.Listen("tcp", addr)
	}
	return net.Listen("unix", endpoint)
}
