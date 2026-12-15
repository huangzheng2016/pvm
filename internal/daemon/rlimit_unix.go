//go:build !windows

package daemon

import (
	"log"

	"golang.org/x/sys/unix"
)

// raiseFileLimit lifts the soft descriptor ceiling: macOS LaunchAgents start
// with a soft limit of 256, which many VM port forwards exhaust with EMFILE.
func raiseFileLimit() {
	var rl unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &rl); err != nil {
		log.Printf("getrlimit(RLIMIT_NOFILE): %v", err)
		return
	}
	target := uint64(4096)
	if rl.Max != unix.RLIM_INFINITY && rl.Max < target {
		target = rl.Max
	}
	if rl.Cur >= target {
		return
	}
	rl.Cur = target
	if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &rl); err != nil {
		log.Printf("setrlimit(RLIMIT_NOFILE, %d): %v", target, err)
	}
}
