package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/netcheck"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/tunnel"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// CmdExitAgent reports that the command is gone. A VPS whose systemd unit
// still runs `pvm exit-agent` after `pvm upgrade` logs this, so journalctl
// shows the way out.
func CmdExitAgent(args []string) int {
	return fatalf("pvm exit-agent was removed in v1.5.0; move this VPS to pvm-exit, keeping its token, certificate and peers: install pvm-exit and run pvm-exit init --migrate (or from a client: pvm exit deploy <exit> --ssh root@vps.example.com --migrate); or go back: pvm upgrade --rollback")
}

func CmdExit(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: pvm exit <add|add-warp|import|update|nodes|deploy|invite|set|ls|rm|test|client-config> [args]")
		return 2
	}
	switch args[0] {
	case "import":
		return exitImport(args[1:])
	case "nodes":
		return exitNodes(args[1:])
	case "update":
		return exitUpdate(args[1:])
	case "add":
		return exitAdd(args[1:])
	case "add-warp":
		return exitAddWARP(args[1:])
	case "deploy":
		return exitDeploy(args[1:])
	case "set":
		return exitSet(args[1:])
	case "ls", "list":
		args = scanJSONFlag(args[1:])
		if len(args) != 0 {
			return 2
		}
		return exitLs()
	case "rm", "del":
		return exitRm(args[1:])
	case "test":
		return exitTest(args[1:])
	case "invite":
		return exitInvite(args[1:])
	case "client-config":
		return exitClientConfig(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown exit subcommand %q\n", args[0])
		return 2
	}
}

func exitsDir() (string, error) {
	p, err := mustPaths()
	if err != nil {
		return "", err
	}
	return filepath.Join(p.Home, "exits"), nil
}

func exitAdd(args []string) int {
	fs := newFlagSet("exit add", "<name> --invite <pvmx1:...|-> | --invite-file <file> | --server host:port --token-file <file> [--fingerprint <sha256>] [--transport auto|udp|tcp] [--tz TZ] [--locale L]")
	invite := fs.String("invite", "", "one-time invite from `pvm-exit invite` (- reads it from stdin); replaces --server, --token and --fingerprint")
	inviteFile := fs.String("invite-file", "", "private file containing the invite")
	server := fs.String("server", "", "control plane host:port")
	token := fs.String("token", "", "control plane token (prefer --token-file)")
	tokenFile := fs.String("token-file", "", "private file containing the control token")
	transport := fs.String("transport", "auto", "auto | udp | tcp (auto probes both and picks the fastest)")
	samples := fs.Int("samples", 3, "speed samples per transport when probing (averaged)")
	fpExpect := fs.String("fingerprint", "", "expected server cert fingerprint (out-of-band; aborts on mismatch instead of blind TOFU)")
	tz := fs.String("tz", "", "IANA timezone of this exit's region (e.g. America/Los_Angeles)")
	locale := fs.String("locale", "", "locale matching this exit's region (e.g. en_US.UTF-8)")
	// accept "add <name> --flags" even though flag stops at the first
	// positional argument
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name = args[0]
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		if name != "" {
			fs.Usage()
			return 2
		}
		name = fs.Arg(0)
	}
	if *inviteFile != "" {
		if *invite != "" {
			return fatalf("pass --invite or --invite-file, not both")
		}
		b, err := os.ReadFile(*inviteFile)
		if err != nil {
			return fatalf("read invite file: %v", err)
		}
		*invite = strings.TrimSpace(string(b))
		if *invite == "" {
			return fatalf("invite file %s is empty", *inviteFile)
		}
	}
	var inv *exit.Invite
	if *invite != "" {
		if *server != "" || *token != "" || *tokenFile != "" || *fpExpect != "" {
			return fatalf("--invite already carries the server, token and fingerprint; drop --server, --token, --token-file and --fingerprint")
		}
		raw := *invite
		if raw == "-" {
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && line == "" {
				return fatalf("read invite from stdin: %v", err)
			}
			raw = line
		}
		parsed, err := exit.ParseInvite(raw)
		if err != nil {
			return fatalf("%v", err)
		}
		inv = &parsed
		*server = inv.Server
	}
	value, err := loadToken(*token, *tokenFile)
	if err != nil {
		return fatalf("%v", err)
	}
	*token = value
	if name == "" || *server == "" || (*token == "" && inv == nil) {
		fs.Usage()
		return 2
	}
	if !exit.ValidName(name) || exit.Reserved(name) {
		return fatalf("invalid or reserved exit name %q (letters, digits, '_' or '-', starting with a letter; not direct, noexit or default)", name)
	}
	if *transport != "auto" && *transport != "udp" && *transport != "tcp" {
		return fatalf("transport must be auto, udp or tcp")
	}
	if *tz != "" {
		if err := vm.ValidateTZ(*tz); err != nil {
			return fatalf("%v", err)
		}
	}
	if *locale != "" {
		l, err := vm.NormalizeLocale(*locale)
		if err != nil {
			return fatalf("%v", err)
		}
		*locale = l
	}
	dir, err := exitsDir()
	if err != nil {
		return fatalf("%v", err)
	}
	if _, err := exit.LoadEntry(dir, name); err == nil {
		return fatalf("exit %q already exists", name)
	}
	// Redeeming pins the invite's fingerprint, so the secret only reaches
	// the server the invite was created on.
	redeemed := ""
	if inv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		red, err := exit.NewClient(inv.Server, "", inv.Fingerprint).Redeem(ctx, inv.Secret)
		cancel()
		if err != nil {
			return fatalf("redeem invite: %v", err)
		}
		*token, *fpExpect = red.Token, inv.Fingerprint
		redeemed = red.ID
		fmt.Printf("invite redeemed: token %s (%s, role %s)\n", red.ID, red.Name, red.Role)
	}
	fail := func(format string, a ...any) int {
		if redeemed != "" {
			// The invite is spent; say which token to revoke.
			format += "; the invite is used up and token " + redeemed + " holds no exit here: get a new invite and revoke it with `pvm-exit token rm " + redeemed + "`"
		}
		return fatalf(format, a...)
	}

	// Without an invite or --fingerprint this is trust on first use: the
	// fingerprint seen now is pinned.
	fp, err := exit.ProbeFingerprint(*server)
	if err != nil {
		return fail("probe %s: %v", *server, err)
	}
	if *fpExpect != "" && !strings.EqualFold(*fpExpect, fp) {
		return fail("fingerprint mismatch: got %s, want %s (possible MITM; aborting before sending the token)", fp, *fpExpect)
	}
	switch {
	case inv != nil:
		fmt.Printf("server cert fingerprint: %s (matches the invite; pinned)\n", fp)
	case *fpExpect != "":
		fmt.Printf("server cert fingerprint: %s (matches --fingerprint; pinned)\n", fp)
	default:
		fmt.Printf("server cert fingerprint: %s (trusted on first use; pinned)\n", fp)
	}

	var e *exit.Entry
	var suggestedTZ string
	host, err := os.Hostname()
	if err != nil {
		host = "pvm"
	}
	if *transport == "auto" {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		fmt.Printf("probing transports in parallel (%d x 8MB download each)...\n", *samples)
		probes := exit.ProbeAll(ctx, *server, *token, fp, host, []string{"udp", "tcp"}, exit.ProbeSpeedBytes, *samples)
		for _, pr := range probes {
			if pr.Err != nil {
				fmt.Printf("  %-4s failed: %v\n", pr.Transport, pr.Err)
				continue
			}
			for i, s := range pr.Samples {
				if s.Err != nil {
					fmt.Printf("  %-4s sample%d failed: %v\n", pr.Transport, i+1, s.Err)
				} else {
					fmt.Printf("  %-4s sample%d %.1f MB/s  rtt %s\n", pr.Transport, i+1, s.Mbps, s.RTT.Round(time.Millisecond))
				}
			}
			fmt.Printf("  %-4s avg %.1f MB/s  rtt %s\n", pr.Transport, pr.Mbps(), pr.RTT.Round(time.Millisecond))
		}
		revoke := func(pr *exit.TransportProbe) {
			if err := exit.RevokeProbe(*server, *token, fp, pr); err != nil {
				fmt.Fprintf(os.Stderr, "warning: %v; it stays registered on the server: remove it there with `sudo pvm-exit peers` and `sudo pvm-exit token rm <id>`\n", err)
			}
		}
		winner, err := exit.ChooseTransport(probes)
		if err != nil {
			for _, pr := range probes {
				revoke(pr)
			}
			return fail("%v", err)
		}
		for _, pr := range probes {
			if pr != winner {
				revoke(pr)
			}
		}
		fmt.Printf("selected transport: %s\n", winner.Transport)
		e = winner.Entry(name, *server, *token, fp)
		suggestedTZ = winner.Resp.SuggestedTZ
	} else {
		priv, err := tunnel.GenerateKey()
		if err != nil {
			return fail("%v", err)
		}
		pub, err := tunnel.PublicKey(priv)
		if err != nil {
			return fail("%v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		client := exit.NewClient(*server, *token, fp)
		resp, err := client.Enroll(ctx, pub, host, *transport)
		if err != nil {
			return fail("enroll: %v", err)
		}
		e = &exit.Entry{
			Name:         name,
			Server:       *server,
			Token:        *token,
			Transport:    *transport,
			Fingerprint:  fp,
			WGPrivateKey: priv,
			WGPublicKey:  pub,
			ServerPubKey: resp.ServerPubKey,
			TunnelIP:     resp.TunnelIP,
			ServerIP:     resp.ServerIP,
			MTU:          resp.MTU,
			Endpoint:     resp.Endpoint,
			CreatedAt:    time.Now(),
		}
		suggestedTZ = resp.SuggestedTZ
	}
	e.TZ = *tz
	e.Locale = *locale
	if *tz == "" {
		e.AutoTZ = suggestedTZ
	}
	if err := exit.SaveEntry(dir, e); err != nil {
		return fail("save entry: %v", err)
	}
	fmt.Printf("exit %q added: transport=%s tunnel_ip=%s endpoint=%s mtu=%d\n",
		name, e.Transport, e.TunnelIP, e.Endpoint, e.MTU)
	if e.AutoTZ != "" {
		fmt.Printf("timezone of the exit server: %s (auto; once a VM routes through %s it takes the zone of the exit's public IP; override with `pvm exit set %s --tz ...`)\n", e.AutoTZ, name, name)
	}
	return 0
}

func exitSet(args []string) int {
	fs := newFlagSet("exit set", "<name> [--tz TZ] [--locale L] [--ip-mode static|dynamic|off] [--ip-scope city|region|country|any] [--rebind] [--chain relay,exit] [--update-every off|6h|12h|24h|7d]")
	tz := fs.String("tz", "", "IANA timezone of this exit's region; auto: the zone of the exit's address")
	locale := fs.String("locale", "", "locale matching this exit's region; auto: en_US.UTF-8")
	ipMode := fs.String("ip-mode", "", "exit drift protection: static | dynamic | off")
	ipScope := fs.String("ip-scope", "", "dynamic scope: city | region | country | any")
	rebind := fs.Bool("rebind", false, "explicitly re-anchor an existing exit baseline")
	chain := fs.String("chain", "", "Mihomo exit: comma-separated nodes from first hop to exit; one node is used alone")
	every := fs.String("update-every", "", "Mihomo subscription: how often the daemon downloads it again: off, 6h, 12h, 24h or 7d")
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name = args[0]
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		if name != "" {
			fs.Usage()
			return 2
		}
		name = fs.Arg(0)
	}
	if name == "" {
		fs.Usage()
		return 2
	}
	if *tz != "" && *tz != "auto" {
		if err := vm.ValidateTZ(*tz); err != nil {
			return fatalf("%v", err)
		}
	}
	if *locale != "" && *locale != "auto" {
		l, err := vm.NormalizeLocale(*locale)
		if err != nil {
			return fatalf("%v", err)
		}
		*locale = l
	}
	if *chain != "" || *every != "" {
		if err := setMihomo(name, *chain, *every); err != nil {
			return fatalf("%v", err)
		}
		if *tz == "" && *locale == "" && *ipMode == "" {
			return 0
		}
	}
	// loaded after the daemon's change, which writes the entry too
	dir, err := exitsDir()
	if err != nil {
		return fatalf("%v", err)
	}
	e, err := exit.LoadEntry(dir, name)
	if err != nil {
		return fatalf("exit %q not found", name)
	}
	// auto drops the choice: pvm picks again
	switch *tz {
	case "":
	case "auto":
		e.TZ = ""
	default:
		e.TZ = *tz
	}
	switch *locale {
	case "":
	case "auto":
		e.Locale = ""
	default:
		e.Locale = *locale
	}
	needPush := false
	if *ipMode != "" {
		switch *ipMode {
		case "off":
			e.Policy = nil
		case "static", "dynamic":
			pol := &netcheck.ExitPolicy{Mode: *ipMode, Scope: *ipScope}
			if pol.Scope == "" {
				pol.Scope = "country"
			}
			if *ipMode == "dynamic" {
				switch pol.Scope {
				case "city", "region", "country", "any":
				default:
					return fatalf("invalid --ip-scope %q (want city, region, country, or any)", pol.Scope)
				}
			}
			if e.Policy != nil && !*rebind {
				pol.AnchorIP, pol.Country, pol.Region, pol.City = e.Policy.AnchorIP, e.Policy.Country, e.Policy.Region, e.Policy.City
			}
			if pol.AnchorIP == "" && pol.Country == "" {
				p, err := mustPaths()
				if err != nil {
					return fatalf("%v", err)
				}
				c, err := daemon.Ensure(p)
				if err != nil {
					return fatalf("%v", err)
				}
				var res struct {
					IP  string            `json:"ip"`
					Geo *netcheck.GeoInfo `json:"geo"`
				}
				if err := c.Post("/v1/exits/"+url.PathEscape(name)+"/probe", nil, &res); err != nil {
					return fatalf("cannot anchor exit baseline: %v", err)
				}
				pol.AnchorIP, pol.Country = res.IP, res.Geo.CountryCode
				pol.Region, pol.City = res.Geo.Region, res.Geo.City
			}
			e.Policy = pol
		default:
			return fatalf("invalid --ip-mode %q (want static, dynamic, or off)", *ipMode)
		}
		needPush = true
	}
	// the daemon may have changed the entry meanwhile, as a subscription
	// update does; keep its part
	if fresh, err := exit.LoadEntry(dir, name); err == nil {
		fresh.TZ, fresh.Locale, fresh.Policy = e.TZ, e.Locale, e.Policy
		e = fresh
	}
	if err := exit.SaveEntry(dir, e); err != nil {
		return fatalf("save entry: %v", err)
	}
	if needPush {
		if p, err := paths.Default(); err == nil {
			c := daemon.NewClient(p)
			if c.Healthy() {
				_ = c.Post("/v1/clusters/1/push", nil, nil)
			}
		}
	}
	if e.Policy != nil {
		fmt.Printf("exit %q policy: mode=%s scope=%s anchor_ip=%s country=%s region=%s city=%s\n", name, e.Policy.Mode, e.Policy.Scope, e.Policy.AnchorIP, e.Policy.Country, e.Policy.Region, e.Policy.City)
	}
	shown := func(v string) string {
		if v == "" {
			return "auto"
		}
		return v
	}
	fmt.Printf("exit %q updated: tz=%s locale=%s (region applies on next `pvm route <vm> --via %s`)\n", name, shown(e.TZ), shown(e.Locale), name)
	return 0
}

func exitLs() int {
	dir, err := exitsDir()
	if err != nil {
		return fatalf("%v", err)
	}
	entries, err := exit.ListEntries(dir)
	if err != nil {
		return fatalf("%v", err)
	}
	if jsonOutput {
		type exitSafeView struct {
			Name      string `json:"name"`
			Provider  string `json:"provider"`
			Server    string `json:"server"`
			Transport string `json:"transport"`
			TunnelIP  string `json:"tunnel_ip"`
			Endpoint  string `json:"endpoint"`
			TZ        string `json:"tz"`
		}
		views := []exitSafeView{}
		for _, e := range entries {
			provider := e.Provider
			if provider == "" {
				provider = "agent"
			}
			tz := e.TZ
			if tz == "" {
				tz = e.AutoTZ
			}
			views = append(views, exitSafeView{Name: e.Name, Provider: provider, Server: e.Server, Transport: e.Transport, TunnelIP: e.TunnelIP, Endpoint: e.Endpoint, TZ: tz})
		}
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": views}))
	}
	if len(entries) == 0 {
		fmt.Println("no exit nodes")
		return 0
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tTYPE\tSERVER\tTRANSPORT\tTUNNEL IP\tENDPOINT\tTZ")
	for _, e := range entries {
		tz := "-"
		if e.TZ != "" {
			tz = e.TZ
		} else if e.AutoTZ != "" {
			tz = e.AutoTZ + "(auto)"
		}
		provider := e.Provider
		if provider == "" {
			provider = "agent"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, provider, e.Server, e.Transport, e.TunnelIP, e.Endpoint, tz)
	}
	tw.Flush()
	for _, e := range entries {
		if exit.Reserved(e.Name) {
			fmt.Fprintln(os.Stderr, "note: "+exit.ReservedNameNote(e.Name))
		}
	}
	return 0
}

func exitRm(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: pvm exit rm <name>")
		return 2
	}
	dir, err := exitsDir()
	if err != nil {
		return fatalf("%v", err)
	}
	e, err := exit.LoadEntry(dir, args[0])
	if err != nil {
		return fatalf("exit %q not found", args[0])
	}
	if e.IsWARP() {
		if err := deleteWARPRegistration(e); err != nil {
			fmt.Fprintf(os.Stderr, "warning: delete Cloudflare device failed (continuing): %v\n", err)
		}
	} else if e.IsMihomo() {
		if p, err := paths.Default(); err == nil {
			if err := removeMihomoExitIfNeeded(daemon.NewClient(p), e); err != nil {
				fmt.Fprintf(os.Stderr, "warning: gateway mihomo cleanup incomplete (continuing): %v\n", err)
			}
		}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		c := exit.NewClient(e.Server, e.Token, e.Fingerprint)
		if err := c.DeletePeer(ctx, e.TunnelIP); err != nil {
			fmt.Fprintf(os.Stderr, "warning: revoke on server failed (continuing): %v\n", err)
		} else if revoked, reason, err := c.RevokeSelf(ctx); err != nil && !strings.Contains(err.Error(), "404 Not Found") {
			// a server without the route predates per-host tokens
			fmt.Fprintf(os.Stderr, "warning: the peer was removed but this host's token was not revoked (%v); revoke it on the VPS with `sudo pvm-exit token rm <id>`\n", err)
		} else if revoked {
			fmt.Println("revoked this host's token on the server")
		} else if err == nil {
			fmt.Fprintf(os.Stderr, "warning: this host's peer was removed, but its token was not revoked on the server (%s; the gateway or another peer may still use it). Check with `sudo pvm-exit token ls` and revoke with `sudo pvm-exit token rm <id>` when no longer needed\n", reason)
		}
	}
	if err := exit.RemoveEntry(dir, args[0]); err != nil {
		return fatalf("%v", err)
	}
	fmt.Printf("exit %q removed\n", args[0])
	return 0
}

func exitTest(args []string) int {
	fs := newFlagSet("exit test", "<name> [--speed]")
	speed := fs.Bool("speed", false, "also measure tunneled download throughput and RTT (a Mihomo exit's test always measures each node's bandwidth)")
	samples := fs.Int("samples", 3, "speed samples (averaged)")
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name = args[0]
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	if name == "" {
		fs.Usage()
		return 2
	}
	dir, err := exitsDir()
	if err != nil {
		return fatalf("%v", err)
	}
	e, err := exit.LoadEntry(dir, name)
	if err != nil {
		return fatalf("exit %q not found", name)
	}
	if e.IsWARP() && *speed {
		return fatalf("--speed is available only for pvm-exit nodes and Mihomo exits")
	}
	// a Mihomo exit's test always measures the bandwidth of its nodes
	if e.IsMihomo() {
		return exitTestMihomo(name, true)
	}
	fmt.Printf("dialing %s (%s %s)...\n", e.Name, e.Transport, e.Endpoint)
	if e.ServerIP == "" && !e.IsWARP() {
		if err := reEnrollExit(dir, e); err != nil {
			return fatalf("re-enroll: %v", err)
		}
	}
	probePublicEgress := func() {
		p, err := paths.Default()
		if err != nil {
			return
		}
		c := daemon.NewClient(p)
		if !c.Healthy() {
			fmt.Println("egress probe: skipped (daemon not running; start a cluster gateway for real internet egress verification)")
			return
		}
		var res struct {
			IP      string            `json:"ip"`
			Service string            `json:"service"`
			Geo     *netcheck.GeoInfo `json:"geo"`
		}
		if err := c.Post("/v1/exits/"+url.PathEscape(name)+"/probe", nil, &res); err != nil {
			if errors.Is(err, daemon.ErrDaemonOutdated) {
				fmt.Printf("egress probe: skipped (%v)\n", err)
				return
			}
			var ae *daemon.APIError
			if errors.As(err, &ae) && ae.Code == "exit_not_routed" {
				fmt.Printf("egress probe: skipped (%s; to probe it: %s)\n", ae.Message, ae.NextAction)
				return
			}
			fmt.Printf("egress=fail: real internet egress through %s failed: %v (check VPS firewall forwarding, e.g. ufw route allow)\n", name, err)
			return
		}
		loc := ""
		if res.Geo != nil {
			loc = fmt.Sprintf(" country=%s tz=%s", res.Geo.CountryCode, res.Geo.Timezone)
		}
		fmt.Printf("egress=ok: public exit ip=%s via %s%s\n", res.IP, res.Service, loc)
	}
	dial := func() (*exit.Tunnel, error) {
		t, err := exit.DialEntry(e)
		if err != nil {
			return nil, err
		}
		target := e.ServerIP
		if e.IsWARP() {
			// Any packet forces the handshake; TEST-NET-3 keeps the
			// trigger off real third-party infrastructure.
			target = "203.0.113.1"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := t.WaitHandshake(ctx, target); err != nil {
			t.Close()
			return nil, err
		}
		return t, nil
	}
	t, err := dial()
	if err != nil {
		if e.IsWARP() {
			return fatalf("handshake: %v", err)
		}
		fmt.Println("handshake failed; re-enrolling peer...")
		if rerr := reEnrollExit(dir, e); rerr != nil {
			return fatalf("handshake: %v (re-enroll: %v)", err, rerr)
		}
		if t, err = dial(); err != nil {
			return fatalf("handshake after re-enroll: %v", err)
		}
	}
	defer func() { t.Close() }()
	fmt.Println("wireguard handshake: ok")
	if e.IsWARP() {
		fmt.Println("own-agent probes: skipped (WARP exits have no exit server of their own to probe)")
		probePublicEgress()
		return 0
	}
	ping := func(sip netip.Addr) error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := t.Ping(ctx, sip)
		return err
	}
	sip := netip.MustParseAddr(e.ServerIP)
	if err := ping(sip); err != nil {
		// A handshake without data means the agent knows this key under
		// another tunnel ip (it was reaped and re-enrolled from a copy of
		// this entry) and drops our source address. Enroll is idempotent
		// per key, so it only reads that ip back.
		oldIP := e.TunnelIP
		if rerr := reEnrollExit(dir, e); rerr != nil {
			return fatalf("tcp /ping: %v (re-enroll: %v)", err, rerr)
		}
		if e.TunnelIP == oldIP {
			return fatalf("tcp /ping: %v", err)
		}
		fmt.Println("tcp /ping failed: the exit holds this key under another tunnel ip; entry updated, retrying...")
		t.Close()
		if t, err = dial(); err != nil {
			return fatalf("handshake after re-enroll: %v", err)
		}
		sip = netip.MustParseAddr(e.ServerIP)
		if err := ping(sip); err != nil {
			return fatalf("tcp /ping after re-enroll: %v", err)
		}
	}
	fmt.Println("tcp /ping: ok")
	if err := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return t.ProbeUDP(ctx, sip)
	}(); err != nil {
		return fatalf("udp probe: %v", err)
	}
	fmt.Println("udp probe: ok")
	if err := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return t.ProbeICMP(ctx, sip)
	}(); err != nil {
		return fatalf("icmp probe: %v", err)
	}
	fmt.Println("icmp probe: ok")
	if *speed {
		speedCtx, speedCancel := context.WithTimeout(context.Background(), time.Duration(max(*samples, 1))*45*time.Second)
		results := t.SampleSpeed(speedCtx, sip, exit.ProbeSpeedBytes, *samples)
		speedCancel()
		for i, s := range results {
			if s.Err != nil {
				fmt.Printf("sample%d failed: %v\n", i+1, s.Err)
			} else {
				fmt.Printf("sample%d %.1f MB/s  rtt %s\n", i+1, s.Mbps, s.RTT.Round(time.Millisecond))
			}
		}
		rtt, mbps, err := exit.AggregateSamples(results)
		if err != nil {
			return fatalf("speed: %v", err)
		}
		fmt.Printf("avg: %.1f MB/s, rtt %s\n", mbps, rtt.Round(time.Millisecond))
	}
	probePublicEgress()
	return 0
}

type hostIPResolver func(string) ([]net.IP, error)

func reEnrollExit(dir string, e *exit.Entry) error {
	host, err := os.Hostname()
	if err != nil {
		host = "pvm"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := exit.NewClient(e.Server, e.Token, e.Fingerprint)
	resp, err := client.Enroll(ctx, e.WGPublicKey, host, e.Transport)
	if err != nil {
		return err
	}
	e.ServerPubKey = resp.ServerPubKey
	e.TunnelIP = resp.TunnelIP
	e.ServerIP = resp.ServerIP
	e.MTU = resp.MTU
	e.Endpoint = resp.Endpoint
	return exit.SaveEntry(dir, e)
}

func observedIPMatchesHost(host, observed string, resolve hostIPResolver) (bool, error) {
	observedIP := net.ParseIP(observed)
	if observedIP == nil {
		return false, fmt.Errorf("invalid observed ip %q", observed)
	}
	if hostIP := net.ParseIP(host); hostIP != nil {
		return hostIP.Equal(observedIP), nil
	}
	ips, err := resolve(host)
	if err != nil {
		return false, err
	}
	for _, ip := range ips {
		if ip.Equal(observedIP) {
			return true, nil
		}
	}
	return false, nil
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
