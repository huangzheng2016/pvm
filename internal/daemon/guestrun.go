package daemon

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/agent"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// guestUserPrelude runs as root through the agent and starts the script
// in $1 as user $2, as ssh would: in the user's home, with the user's
// systemd manager and its bus. Without a manager, which an ssh login
// started, the user gets lingering, which the app server's script set
// over ssh, and the manager starts here; its bus socket can outlive it.
const guestUserPrelude = `u=$2
uid=$(id -u "$u")
if ! systemctl is-active --quiet "user@$uid.service"; then
  loginctl enable-linger "$u"
  systemctl start "user@$uid.service"
fi
cd "$(getent passwd "$u" | cut -d: -f6)" 2>/dev/null || cd /
exec runuser -u "$u" -- env XDG_RUNTIME_DIR="/run/user/$uid" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$uid/bus" bash -c "$1"
`

// guestRunCtx runs cmd as the VM's user through the guest agent. It
// stands in for sshRunCtx where the guest agent is already needed, such
// as for apps, whose windows reach the host through it: an ssh session
// through the gateway took most of a second to set up, the agent's a few
// milliseconds. Like sshRunCtx, it returns stdout, and on failure the
// error carries stderr.
func (s *Server) guestRunCtx(ctx context.Context, spec *vm.Spec, cmd string) (string, error) {
	return s.guestRunInputCtx(ctx, spec, cmd, "")
}

// guestRunInputCtx is guestRunCtx with stdin as the script's input.
func (s *Server) guestRunInputCtx(ctx context.Context, spec *vm.Spec, cmd, stdin string) (string, error) {
	ac, err := s.agentClientContext(ctx, spec.Name)
	if err != nil {
		return "", fmt.Errorf("guest agent of %s: %w", spec.Name, err)
	}
	timeout := 600
	if d, ok := ctx.Deadline(); ok {
		timeout = max(1, int(time.Until(d)/time.Second)+1)
	}
	var stdout, stderr strings.Builder
	var in io.Reader
	if stdin != "" {
		in = strings.NewReader(stdin)
	}
	argv := []string{"sh", "-c", guestUserPrelude, "sh", cmd, spec.User}
	res, err := ac.ExecStreamContext(ctx, argv, in, timeout, collectFrames(&stdout, &stderr))
	if err != nil {
		return stdout.String(), fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	if res.ExitCode != 0 {
		return stdout.String(), fmt.Errorf("exit status %d: %s", res.ExitCode, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func collectFrames(stdout, stderr *strings.Builder) func(*agent.Frame) {
	return func(f *agent.Frame) {
		w := stdout
		switch f.Stream {
		case agent.StreamStdout:
		case agent.StreamStderr:
			w = stderr
		default:
			return
		}
		if b, err := base64.StdEncoding.DecodeString(f.DataB64); err == nil {
			w.Write(b)
		}
	}
}
