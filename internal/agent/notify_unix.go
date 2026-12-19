//go:build !windows

package agent

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

//go:embed notify_dbus.py
var notifyDBusPy string

// notifySource serves org.freedesktop.Notifications as uid on display and
// streams one JSON line per notification back to the host.
func notifySource(uid int, display string) (io.ReadWriteCloser, error) {
	u, err := clipUser(uid)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := asUser(ctx, u, display, nil, "python3", "-c", notifyDBusPy, display)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start notification bridge: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return &notifyConn{
		r:      stdout,
		w:      stdin,
		cmd:    cmd,
		cancel: cancel,
		done:   done,
	}, nil
}

type notifyConn struct {
	r      io.ReadCloser
	w      io.WriteCloser
	cmd    *exec.Cmd
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (c *notifyConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *notifyConn) Write(p []byte) (int, error) { return len(p), nil }

func (c *notifyConn) CloseWrite() error {
	c.once.Do(c.stop)
	return nil
}

func (c *notifyConn) Close() error {
	c.once.Do(c.stop)
	<-c.done
	return nil
}

func (c *notifyConn) stop() {
	_ = c.w.Close()
	c.cancel()
	_ = c.r.Close()
}
