//go:build windows

package agent

import (
	"fmt"
	"io"
)

func notifySource(int, string) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("guest notifications are not supported on windows")
}
