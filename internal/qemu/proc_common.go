package qemu

import (
	"runtime"
	"strings"
	"time"
)

// ProcIdentity prevents a recycled PID from being signalled by mistake.
type ProcIdentity struct {
	PID     int    `json:"pid"`
	Started string `json:"started"` // ps lstart or creation timestamp, opaque but stable per boot+pid
	Comm    string `json:"comm"`
	State   string `json:"state"`
}

// Only a definitive not-found means dead; probe failures read as alive so
// callers never kill or double-start on uncertainty.
func (id *ProcIdentity) Alive() bool {
	cur, err := IdentityOf(id.PID)
	if err != nil {
		return err != errNoProc
	}
	if exitedZombie(cur.State) {
		return false
	}
	return sameProcess(cur, id)
}

// linuxStartPrefix marks a Linux start time read from /proc (boot id and
// clock ticks); other hosts record ps's wall-clock lstart.
const linuxStartPrefix = "linux:"

// sameProcess reports whether cur is the process rec was recorded from.
func sameProcess(cur, rec *ProcIdentity) bool {
	if cur.Comm != rec.Comm {
		return false
	}
	got, want := startedWithoutState(cur.Started), startedWithoutState(rec.Started)
	if got == want {
		return true
	}
	// macOS run.json files written before v2.0.0 recorded ps lstart in the
	// local timezone; IdentityOf now uses UTC via sysctl. Accept a legacy
	// timestamp that names the same instant in the current local timezone.
	if runtime.GOOS == "darwin" && strings.HasPrefix(cur.Comm, "qemu-system-") {
		const layout = "Mon Jan _2 15:04:05 2006"
		utcTime, err1 := time.Parse(layout, got)
		localTime, err2 := time.ParseInLocation(layout, want, time.Local)
		return err1 == nil && err2 == nil && utcTime.Equal(localTime)
	}
	return false
}

// exitedZombie reports a zombie that has fully exited. When QEMU exits with
// threads still blocked in disk io, Linux shows its main thread as a zombie
// ("Zl", l = multi-threaded) while those threads keep the disk image open
// and locked, so that process is still alive.
func exitedZombie(state string) bool {
	return strings.HasPrefix(state, "Z") && !strings.Contains(state, "l")
}

func startedWithoutState(started string) string {
	fields := strings.Fields(started)
	if len(fields) > 1 && len(fields[len(fields)-1]) <= 3 {
		return strings.Join(fields[:len(fields)-1], " ")
	}
	return started
}

type errT string

func (e errT) Error() string { return string(e) }

const errNoProc = errT("process not found")
