package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/fsutil"
)

// exitInvite makes a one-time invite on an exit's VPS over ssh, for
// another host to join the exit with `pvm exit add --invite`. This host
// holds only an enroll token, which cannot make invites, so the VPS's own
// pvm-exit does it; ssh authenticates the VPS, and no admin token is kept
// here.
func exitInvite(args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("exit invite", "<exit> <client-name> [--ssh [user@]host] [--ssh-opt OPT]... [--ttl 15m] [--raw] [--json]")
	target := fs.String("ssh", "", "ssh destination of the VPS (default: the one pvm exit deploy used)")
	var sshOpts stringList
	fs.Var(&sshOpts, "ssh-opt", "extra ssh argument, repeatable")
	ttl := fs.Duration("ttl", exit.DefaultInviteTTL, "how long the invite stays valid (at most 24h)")
	raw := fs.Bool("raw", false, "print only the invite string")
	var pos []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") && len(pos) < 2 {
		pos, args = append(pos, args[0]), args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	pos = append(pos, fs.Args()...)
	if len(pos) != 2 {
		fs.Usage()
		return 2
	}
	name, client := pos[0], pos[1]
	if !exit.ValidTokenName(client) {
		return fatalf("invalid client name %q (1-64 letters, digits, '.', '_' or '-')", client)
	}
	if *ttl <= 0 || *ttl > exit.MaxInviteTTL {
		return fatalf("--ttl must be more than 0 and at most %s", exit.MaxInviteTTL)
	}
	dir, err := exitsDir()
	if err != nil {
		return fatalf("%v", err)
	}
	e, err := exit.LoadEntry(dir, name)
	if err != nil {
		return fatalf("exit %s: %v", name, err)
	}
	if e.IsWARP() || e.IsMihomo() {
		return fatalf("%s is not a pvm-exit server; only those make invites", name)
	}
	dest, opts := e.SSH, e.SSHOpts
	if *target != "" {
		dest, opts = *target, []string(sshOpts)
	} else if len(sshOpts) > 0 {
		return fatalf("--ssh-opt needs --ssh")
	}
	if dest == "" {
		return fatalf("pvm does not know how to reach %s over ssh; pass it once: pvm exit invite %s %s --ssh root@vps.example.com", name, name, client)
	}
	inv, err := remoteInvite(dest, opts, inviteScript(client, *ttl, e.Server, name))
	if err != nil {
		return fatalf("%v", err)
	}
	if dest != e.SSH || !slices.Equal(opts, e.SSHOpts) {
		e.SSH, e.SSHOpts = dest, opts
		if err := exit.SaveEntry(dir, e); err != nil {
			fmt.Fprintf(os.Stderr, "pvm: the invite was made, but the ssh destination was not saved: %v\n", err)
		}
	}
	expires := time.Now().Add(*ttl)
	switch {
	case jsonOutput:
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"invite": inv, "client": client, "expires_at": expires.UTC().Format(time.RFC3339)}}))
	case *raw:
		fmt.Println(inv)
	default:
		fmt.Fprintf(os.Stderr, "invite for %q on %s, usable once until %s\n", client, name, expires.Local().Format("2006-01-02 15:04"))
		fmt.Fprintln(os.Stderr, "it carries a secret: pass it only over a channel you trust; on the other host run:")
		fmt.Printf("pvm exit add %s --invite %s\n", name, inv)
	}
	return 0
}

// inviteScript runs on the VPS: the pvm-exit of a user-mode install as
// the ssh user, a system one as root (sudo -n when the ssh user is not
// root). The invite names server, the address this host already uses for
// the exit, so a VPS without public_endpoint makes a usable invite too.
func inviteScript(client string, ttl time.Duration, server, exitName string) string {
	args := fmt.Sprintf("invite %s --raw --ttl %s --server %s --exit %s", shellQuoteArg(client), ttl, shellQuoteArg(server), shellQuoteArg(exitName))
	return `u="$HOME/.local/bin/pvm-exit"
if ! command -v pvm-exit >/dev/null 2>&1 && [ -x "$u" ]; then
  exec "$u" ` + args + `
fi
p=$(command -v pvm-exit) || { echo "pvm-exit is not installed on this host" >&2; exit 3; }
if [ "$(id -u)" = 0 ]; then
  exec "$p" ` + args + `
fi
exec sudo -n "$p" ` + args + `
`
}

// remoteInvite runs script over ssh and returns the invite it prints.
// ssh may ask for a password or a host key at a terminal; without one it
// runs in batch mode.
func remoteInvite(dest string, opts []string, script string) (string, error) {
	argv := append([]string{}, opts...)
	if !isTTY(os.Stdin) {
		argv = append(argv, "-o", "BatchMode=yes")
	}
	argv = append(argv, "--", dest, "sh -c "+shellQuoteArg(script))
	cmd := exec.Command("ssh", argv...)
	if isTTY(os.Stdin) {
		cmd.Stdin = os.Stdin
	} else {
		fsutil.ConfigureHiddenCmd(cmd)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	msg := strings.TrimSpace(errb.String())
	if strings.Contains(msg, "a password is required") || strings.Contains(msg, "a terminal is required") {
		return "", fmt.Errorf("sudo on %s needs a password, which pvm cannot give it; run there: sudo pvm-exit invite <name>", dest)
	}
	if err != nil {
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("make the invite on %s: %s", dest, msg)
	}
	for _, l := range strings.Split(out.String(), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "pvmx1:") {
			if _, perr := exit.ParseInvite(l); perr != nil {
				return "", fmt.Errorf("the invite from %s does not parse: %v", dest, perr)
			}
			return l, nil
		}
	}
	return "", errors.New("the VPS printed no invite; check it with `pvm-exit info` there")
}
