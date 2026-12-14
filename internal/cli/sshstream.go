package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// sshProxy is the ProxyCommand that reaches a user VM's sshd: pvm's own
// __ssh-stream, which carries the connection over the VM's pvm.stream
// channel. That bypasses the gateway VM and its second ssh hop: measured
// on WHPX, keystrokes echoed in about 6.5 ms instead of 23 (p99 20-29 ms
// instead of 66), and the gateway's load no longer delays them.
func sshProxy(vmName string) string {
	exe, err := os.Executable()
	if err != nil {
		exe = "pvm"
	} else if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return vm.ProxyCommandQuote(exe) + " __ssh-stream " + vmName
}

// gatewayProxyArgs is the ssh command that reaches a user VM through its
// cluster gateway, the path before pvm.stream and the fallback for a VM
// started without the channel. -J would start the hop without these
// flags (default known_hosts, no key).
func gatewayProxyArgs(p *paths.Paths, info *vmInfoView) []string {
	return []string{"-F", os.DevNull, "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "ForwardAgent=no",
		"-i", (&vm.Spec{SSHKeyName: info.GatewaySSHKeyName}).SSHKeyPath(p),
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=" + os.DevNull, "-o", "LogLevel=ERROR",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ConnectionAttempts=1",
		"-W", info.Spec.IP + ":22", "-p", strconv.Itoa(info.GatewaySSH), info.GatewayUser + "@127.0.0.1"}
}

// CmdSSHStream is ssh's ProxyCommand for a user VM: it joins stdin and
// stdout to the VM's sshd over pvm.stream, through the daemon. When the
// daemon cannot open the stream (a VM restored from a snapshot taken
// without the channel), it runs the gateway hop instead.
func CmdSSHStream(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: pvm __ssh-stream <vm>")
		return 2
	}
	name := args[0]
	if err := vm.ValidateName(name); err != nil {
		fmt.Fprintln(os.Stderr, "pvm:", err)
		return 2
	}
	p, err := mustPaths()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pvm:", err)
		return 255
	}
	c := daemon.NewClient(p)
	conn, err := c.Upgrade("/v1/vms/" + name + "/stream?target=tcp:22")
	if err != nil {
		var info vmInfoView
		if gerr := c.Get("/v1/vms/"+name, &info); gerr != nil || info.GatewaySSH == 0 || info.Spec.IP == "" {
			fmt.Fprintf(os.Stderr, "pvm: reach %s: %v\n", name, err)
			return 255
		}
		cmd := exec.Command("ssh", gatewayProxyArgs(p, &info)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return ee.ExitCode()
			}
			fmt.Fprintf(os.Stderr, "pvm: reach %s through its gateway: %v\n", name, err)
			return 255
		}
		return 0
	}
	defer conn.Close()
	go func() {
		io.Copy(conn, os.Stdin)
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		}
	}()
	io.Copy(os.Stdout, conn)
	return 0
}
