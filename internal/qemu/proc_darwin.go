//go:build darwin

package qemu

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// p_stat values from <sys/proc.h>.
const (
	procSIDL   = 1
	procSRUN   = 2
	procSSLEEP = 3
	procSSTOP  = 4
	procSZOMB  = 5
)

// IdentityOf reads the kernel process table rather than ps: ps formats lstart
// in the caller's time zone, so a CLI and a LaunchAgent in different zones (or
// a system zone change) stop matching a live QEMU's run.json and orphan it.
// P_starttime never changes for a process; formatting it in UTC keeps the
// lstart layout that ps produces under LC_ALL=C TZ=UTC.
func IdentityOf(pid int) (*ProcIdentity, error) {
	if pid <= 0 {
		return nil, errNoProc
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	// XNU's KERN_PROC_PID handler returns EIO (not ESRCH) when proc_find misses.
	if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.EIO) {
		return nil, errNoProc
	}
	if err != nil {
		return nil, err
	}
	comm := kp.Proc.P_comm[:]
	if i := bytes.IndexByte(comm, 0); i >= 0 {
		comm = comm[:i]
	}
	started := time.Unix(kp.Proc.P_starttime.Sec, int64(kp.Proc.P_starttime.Usec)*1000).UTC().Format("Mon Jan _2 15:04:05 2006")
	return &ProcIdentity{
		PID:     pid,
		Started: started,
		Comm:    string(comm),
		State:   darwinProcState(kp.Proc.P_stat),
	}, nil
}

func darwinProcState(stat int8) string {
	switch stat {
	case procSIDL:
		return "I"
	case procSRUN:
		return "R"
	case procSSLEEP:
		return "S"
	case procSSTOP:
		return "T"
	case procSZOMB:
		return "Z"
	default:
		return fmt.Sprintf("%d", stat)
	}
}
