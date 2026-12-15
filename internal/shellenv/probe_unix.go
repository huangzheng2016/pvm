//go:build unix

package shellenv

import (
	"context"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

const goos = runtime.GOOS

// runShell runs shell in its own session so a hanging rc file can be
// killed with its whole process group when ctx expires.
func runShell(ctx context.Context, shell string, args, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, shell, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func runOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
