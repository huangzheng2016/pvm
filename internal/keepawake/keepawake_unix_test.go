//go:build !windows

package keepawake

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestHelperExitsWhenWatchedPIDDies(t *testing.T) {
	watched := exec.Command("sleep", "30")
	if err := watched.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { watched.Process.Kill(); watched.Wait() }()

	var rel func()
	var done <-chan struct{}
	var err error
	if runtime.GOOS == "darwin" {
		if _, statErr := os.Stat("/usr/bin/caffeinate"); statErr != nil {
			t.Skip("caffeinate unavailable")
		}
		rel, done, err = startHelper("/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(watched.Process.Pid))
	} else {
		if _, lookErr := exec.LookPath("tail"); lookErr != nil {
			t.Skip("tail unavailable")
		}
		rel, done, err = startHelper("tail", "--pid="+strconv.Itoa(watched.Process.Pid), "-f", "/dev/null")
	}
	if err != nil {
		t.Fatalf("startHelper: %v", err)
	}
	defer rel()

	watched.Process.Kill()
	watched.Wait()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("helper did not exit after watched pid died")
	}
}
