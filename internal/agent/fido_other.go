//go:build !linux

package agent

import (
	"errors"
	"io"
)

func openFIDODevice(int) (io.ReadWriteCloser, error) {
	return nil, errors.New("virtual fido device is only supported on linux guests")
}
