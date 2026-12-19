package gateway

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// nobody runs the test core: its config holds node credentials, and it
// needs no rights beyond its own directory.
const nobody = 65534

// lockedBuffer keeps the core's output for the error a failed start
// reports.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.b.Len() > 64<<10 {
		return len(p), nil
	}
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

var coreError = regexp.MustCompile(`(?i)(fatal|error)[^\n]*`)

// RunNodeTest starts a Mihomo test core with the config at cfgPath, which
// it moves out of the way first, waits for its SOCKS listeners on ports
// and measures the node behind each. The core and its files are gone when
// it returns.
func RunNodeTest(ctx context.Context, binary, cfgPath string, ports []int, speed bool, concurrency int) ([]NodeTest, error) {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, err
	}
	_ = os.Remove(cfgPath)
	dir, err := os.MkdirTemp("", "pvm-mihomo-test-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, data, 0o400); err != nil {
		return nil, err
	}
	for _, p := range []string{dir, cfg} {
		if err := os.Chown(p, nobody, nobody); err != nil {
			return nil, err
		}
	}
	var logs lockedBuffer
	cmd := exec.Command(binary, "-d", dir, "-f", cfg)
	cmd.Stdout, cmd.Stderr = &logs, &logs
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: nobody, Gid: nobody}, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the test core: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	defer func() {
		_ = cmd.Process.Kill()
		<-exited
	}()
	why := func() string {
		if m := coreError.FindAllString(logs.String(), -1); len(m) > 0 {
			return m[len(m)-1]
		}
		return "no output"
	}
	deadline := time.Now().Add(15 * time.Second)
	for _, port := range ports {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		for {
			c, err := net.DialTimeout("tcp4", addr, 300*time.Millisecond)
			if err == nil {
				c.Close()
				break
			}
			select {
			case <-exited:
				return nil, fmt.Errorf("the test core stopped: %s", why())
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("the test core did not listen on %d: %s", port, why())
			}
		}
	}
	return TestNodesWithConcurrency(ctx, ports, speed, concurrency), nil
}
