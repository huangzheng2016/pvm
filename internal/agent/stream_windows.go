package agent

import (
	"fmt"
	"io"
)

const (
	xpraSocket        = "pvm/xpra.sock"
	xpraDesktopSocket = "pvm/xpra-desktop.sock"
)

func dialUserSocket(string, int, string) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("user sockets are only served in linux guests")
}

func clipboardSink(int, string, string) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("the clipboard is only served in linux guests")
}

func clipFilesSource(int, string) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("the clipboard is only served in linux guests")
}

func dropFilesSink(int) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("file drops are only served in linux guests")
}
