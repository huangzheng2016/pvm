//go:build !unix

package shellenv

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
)

const goos = runtime.GOOS

func runShell(context.Context, string, []string, []string) ([]byte, error) {
	return nil, errors.New("login shell probing is only available on Unix")
}

func runOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.Output()
}
