//go:build darwin || linux

package keepawake

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

func acquire() (func(), <-chan struct{}, error) {
	// Both helpers watch the daemon pid and exit when it dies, so a SIGKILLed
	// daemon cannot leave an assertion keeping the host awake forever.
	pid := strconv.Itoa(os.Getpid())
	var attempts [][]string
	if isDarwin() {
		// -i prevents idle system sleep only; display sleep and lid sleep still work.
		attempts = [][]string{{"/usr/bin/caffeinate", "-i", "-w", pid}}
	} else {
		if _, err := exec.LookPath("systemd-inhibit"); err != nil {
			return nil, nil, err
		}
		base := []string{"--what=sleep", "--mode=block", "--no-ask-password", "--why=pvm virtual machines running"}
		if _, err := exec.LookPath("tail"); err == nil {
			attempts = append(attempts, append(append([]string{}, base...), "tail", "--pid="+pid, "-f", "/dev/null"))
		}
		attempts = append(attempts, append(append([]string{}, base...), "sleep", "infinity"))
	}
	var lastErr error
	for _, args := range attempts {
		rel, done, err := startHelper(args[0], args[1:]...)
		if err == nil {
			return rel, done, nil
		}
		lastErr = err
	}
	return nil, nil, lastErr
}

func startHelper(name string, args ...string) (func(), <-chan struct{}, error) {
	cmd := exec.Command(name, args...)
	fsutil.ConfigureHiddenCmd(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil, nil, fmt.Errorf("keepawake helper exited early: %v: %s", waitErr, bytes.TrimSpace(stderr.Bytes()))
	case <-time.After(100 * time.Millisecond):
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			<-done
		})
	}, done, nil
}
