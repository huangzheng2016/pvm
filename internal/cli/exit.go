package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/hostegress"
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
		fmt.Fprintln(os.Stderr, "usage: pvm exit <add|add-warp|import|update|nodes|deploy|invite|set|group|ls|rm|test|client-config> [args]")
		return 2
	}
	switch args[0] {
	case "group":
		return cmdExitGroup(args[1:])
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
	if p, err := mustPaths(); err == nil {
		if err := checkExitNameFree(p, name); err != nil {
			return fatalf("%v", err)
		}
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
	fs := newFlagSet("exit set", "<name> [--transport auto|udp|tcp] [--tz TZ] [--locale L] [--ip-mode static|dynamic|off] [--ip-scope city|region|country|any] [--rebind] [--chain relay,exit] [--update-every off|6h|12h|24h|7d]")
	transport := fs.String("transport", "", "pvm-exit only: switch WireGuard outer transport: auto | udp | tcp")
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
		if *tz == "" && *locale == "" && *ipMode == "" && *transport == "" {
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
	needPush := false
	transportChanged := false
	if *transport != "" {
		if *transport != "auto" && *transport != "udp" && *transport != "tcp" {
			return fatalf("transport must be auto, udp or tcp")
		}
		if e.IsWARP() || e.IsMihomo() {
			return fatalf("--transport is only supported for pvm-exit nodes")
		}
		if err := switchExitTransport(e, *transport); err != nil {
			return fatalf("switch transport: %v", err)
		}
		transportChanged = true
		needPush = true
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
		if transportChanged {
			fresh.Transport = e.Transport
			fresh.ServerPubKey = e.ServerPubKey
			fresh.TunnelIP = e.TunnelIP
			fresh.ServerIP = e.ServerIP
			fresh.MTU = e.MTU
			fresh.Endpoint = e.Endpoint
		}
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
	if transportChanged {
		fmt.Printf("exit %q transport: %s (endpoint=%s tunnel_ip=%s mtu=%d)\n", name, e.Transport, e.Endpoint, e.TunnelIP, e.MTU)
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
	if p, err := paths.Default(); err == nil {
		if refs, err := exit.GroupsReferencing(p.ExitGroupsFile(), args[0]); err == nil && len(refs) > 0 {
			return fatalf("exit %q is a member of exit group %s; update or remove that group first (`pvm exit group set|rm`)", args[0], strings.Join(refs, ", "))
		}
		cs, err := cluster.LoadStore(p.Clusters)
		if err != nil {
			return fatalf("inspect cluster routes: %v", err)
		}
		var rgRefs []string
		hasLegacy := false
		for _, cl := range cs.List() {
			for gName, rs := range cl.RuleGroups {
				for _, r := range rs {
					if r.Action == rules.Proxy && r.Exit == args[0] {
						rgRefs = append(rgRefs, gName)
						break
					}
				}
			}
			for _, r := range cl.Rules {
				if r.Action == rules.Proxy && r.Exit == args[0] {
					hasLegacy = true
					break
				}
			}
		}
		if len(rgRefs) > 0 {
			sort.Strings(rgRefs)
			return fatalf("exit %q is still referenced by rule group(s) %s; update or remove those rules first (`pvm route group remove-rule|rm`)", args[0], strings.Join(rgRefs, ", "))
		}
		if hasLegacy {
			return fatalf("exit %q is still referenced by legacy global rules; clear legacy global rules first (`pvm route legacy clear -y`)", args[0])
		}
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

// WARP inner-tunnel test targets; variables so tests can point them elsewhere.
var (
	warpTCPURL     = "https://cp.cloudflare.com/generate_204"
	warpUDPTarget  = "1.1.1.1:53"
	warpICMPTarget = "1.1.1.1"
	warpSpeedURL   = "https://speed.cloudflare.com/__down?bytes=16777216"
)

type protoProbeResult struct {
	OK    bool   `json:"ok"`
	RTTMS int    `json:"rtt_ms,omitempty"`
	Error string `json:"error,omitempty"`
}

type transportTestResult struct {
	Transport     string           `json:"transport"`
	Endpoint      string           `json:"endpoint,omitempty"`
	HandshakeOK   bool             `json:"handshake_ok"`
	HandshakeMS   int              `json:"handshake_ms,omitempty"`
	TCP           protoProbeResult `json:"tcp"`
	UDP           protoProbeResult `json:"udp"`
	ICMP          protoProbeResult `json:"icmp"`
	ICMPSupported bool             `json:"icmp_supported"`
	SpeedMBps     float64          `json:"speed_mbps,omitempty"`
	SpeedRTTMS    int              `json:"speed_rtt_ms,omitempty"`
	Error         string           `json:"error,omitempty"`
}

type exitEgressProbe struct {
	Status  string `json:"status"` // ok, skipped, fail
	IP      string `json:"ip,omitempty"`
	Service string `json:"service,omitempty"`
	Country string `json:"country,omitempty"`
	TZ      string `json:"tz,omitempty"`
	Error   string `json:"error,omitempty"`
}

type exitTestReport struct {
	Name          string                `json:"name"`
	Kind          string                `json:"kind"`
	ICMPSupported bool                  `json:"icmp_supported"`
	Transports    []transportTestResult `json:"transports"`
	Egress        *exitEgressProbe      `json:"egress,omitempty"`
}

func switchExitTransport(e *exit.Entry, want string) error {
	host, err := os.Hostname()
	if err != nil {
		host = "pvm"
	}
	chosen := want
	if want == "auto" {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		fmt.Println("probing transports in parallel (udp and tcp)...")
		probes := exit.ProbeAll(ctx, e.Server, e.Token, e.Fingerprint, host, []string{"udp", "tcp"}, exit.ProbeSpeedBytes, 3)
		for _, pr := range probes {
			if pr.Err != nil {
				fmt.Printf("  %-4s failed: %v\n", pr.Transport, pr.Err)
			} else {
				fmt.Printf("  %-4s avg %.1f MB/s  rtt %s\n", pr.Transport, pr.Mbps(), pr.RTT.Round(time.Millisecond))
			}
		}
		winner, err := exit.ChooseTransport(probes)
		for _, pr := range probes {
			if rerr := exit.RevokeProbe(e.Server, e.Token, e.Fingerprint, pr); rerr != nil {
				fmt.Fprintf(os.Stderr, "warning: %v\n", rerr)
			}
		}
		if err != nil {
			return err
		}
		chosen = winner.Transport
		fmt.Printf("selected transport: %s\n", chosen)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := exit.NewClient(e.Server, e.Token, e.Fingerprint).Enroll(ctx, e.WGPublicKey, host, chosen)
	if err != nil {
		return fmt.Errorf("enroll (%s): %w", chosen, err)
	}
	e.Transport = chosen
	e.ServerPubKey = resp.ServerPubKey
	e.TunnelIP = resp.TunnelIP
	e.ServerIP = resp.ServerIP
	e.MTU = resp.MTU
	e.Endpoint = resp.Endpoint
	return nil
}

func probeAgentInnerProtocols(t *exit.Tunnel, sip netip.Addr) (tcpRes, udpRes, icmpRes protoProbeResult) {
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := t.Ping(ctx, sip); err != nil {
			tcpRes.Error = err.Error()
			return
		}
		tcpRes.OK = true
		tcpRes.RTTMS = int(time.Since(t0).Milliseconds())
	}()
	go func() {
		defer wg.Done()
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := t.ProbeUDP(ctx, sip); err != nil {
			udpRes.Error = err.Error()
			return
		}
		udpRes.OK = true
		udpRes.RTTMS = int(time.Since(t0).Milliseconds())
	}()
	go func() {
		defer wg.Done()
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := t.ProbeICMP(ctx, sip); err != nil {
			icmpRes.Error = err.Error()
			return
		}
		icmpRes.OK = true
		icmpRes.RTTMS = int(time.Since(t0).Milliseconds())
	}()
	wg.Wait()
	return tcpRes, udpRes, icmpRes
}

func probeWARPInnerProtocols(t *exit.Tunnel, localIP string) (tcpRes, udpRes, icmpRes protoProbeResult) {
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		client := &http.Client{
			Timeout: 15 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext:       t.Net.DialContext,
			},
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, warpTCPURL, nil)
		if err != nil {
			tcpRes.Error = err.Error()
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			tcpRes.Error = err.Error()
			return
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			tcpRes.Error = fmt.Sprintf("http %s", resp.Status)
			return
		}
		tcpRes.OK = true
		tcpRes.RTTMS = int(time.Since(t0).Milliseconds())
	}()
	go func() {
		defer wg.Done()
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := probeTunnelDNSUDP(ctx, t, localIP, warpUDPTarget); err != nil {
			udpRes.Error = err.Error()
			return
		}
		udpRes.OK = true
		udpRes.RTTMS = int(time.Since(t0).Milliseconds())
	}()
	go func() {
		defer wg.Done()
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		addr, err := netip.ParseAddr(warpICMPTarget)
		if err != nil {
			icmpRes.Error = err.Error()
			return
		}
		if err := t.ProbeICMP(ctx, addr); err != nil {
			icmpRes.Error = err.Error()
			return
		}
		icmpRes.OK = true
		icmpRes.RTTMS = int(time.Since(t0).Milliseconds())
	}()
	wg.Wait()
	return tcpRes, udpRes, icmpRes
}

func probeTunnelDNSUDP(ctx context.Context, t *exit.Tunnel, localIP, target string) error {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	dstIP, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	dstPort, err := net.LookupPort("udp", portStr)
	if err != nil {
		return err
	}
	lip, err := netip.ParseAddr(strings.Split(localIP, "/")[0])
	if err != nil {
		return err
	}
	pc, err := t.Net.ListenUDPAddrPort(netip.AddrPortFrom(lip, 0))
	if err != nil {
		return err
	}
	defer pc.Close()
	stop := context.AfterFunc(ctx, func() { pc.Close() })
	defer stop()

	var txid [2]byte
	_, _ = rand.Read(txid[:])
	query := []byte{
		txid[0], txid[1],
		0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		7, 'e', 'x', 'a', 'm', 'p', 'l', 'e',
		3, 'c', 'o', 'm', 0,
		0x00, 0x01, 0x00, 0x01,
	}
	dstAddr := &net.UDPAddr{IP: net.IP(dstIP.AsSlice()), Port: dstPort}
	deadline := time.Now().Add(8 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = pc.SetDeadline(deadline)
	if _, err := pc.WriteTo(query, dstAddr); err != nil {
		return err
	}
	buf := make([]byte, 1500)
	n, _, err := pc.ReadFrom(buf)
	if err != nil {
		return err
	}
	if n < 12 || buf[0] != txid[0] || buf[1] != txid[1] || buf[2]&0x80 == 0 {
		return errors.New("unexpected dns response")
	}
	return nil
}

func measureWARPSpeed(ctx context.Context, t *exit.Tunnel) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client := &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext:       t.Net.DialContext,
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, warpSpeedURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("http %s", resp.Status)
	}
	start := time.Now()
	var total int64
	buf := make([]byte, 64<<10)
	for time.Since(start) < 6*time.Second {
		n, err := resp.Body.Read(buf)
		total += int64(n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if total < 1<<20 {
				return 0, err
			}
			break
		}
	}
	secs := time.Since(start).Seconds()
	if secs <= 0 || total == 0 {
		return 0, errors.New("no data")
	}
	return float64(total) / secs / 1e6, nil
}

func probeAgentTransportEphemeral(e *exit.Entry, tr string, speed bool, samples int) transportTestResult {
	res := transportTestResult{Transport: tr, ICMPSupported: true}
	priv, err := tunnel.GenerateKey()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	pub, err := tunnel.PublicKey(priv)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	host, err := os.Hostname()
	if err != nil {
		host = "pvm"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	resp, err := exit.NewClient(e.Server, e.Token, e.Fingerprint).Enroll(ctx, pub, host, tr)
	cancel()
	if err != nil {
		res.Error = fmt.Sprintf("enroll: %v", err)
		return res
	}
	defer func() {
		rctx, rcancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer rcancel()
		_ = exit.NewClient(e.Server, e.Token, e.Fingerprint).DeletePeer(rctx, resp.TunnelIP)
	}()
	res.Endpoint = resp.Endpoint
	tmpEntry := &exit.Entry{
		Name:         e.Name,
		Server:       e.Server,
		Token:        e.Token,
		Transport:    tr,
		Fingerprint:  e.Fingerprint,
		WGPrivateKey: priv,
		WGPublicKey:  pub,
		ServerPubKey: resp.ServerPubKey,
		TunnelIP:     resp.TunnelIP,
		ServerIP:     resp.ServerIP,
		MTU:          resp.MTU,
		Endpoint:     resp.Endpoint,
	}
	t, err := exit.DialEntry(tmpEntry)
	if err != nil {
		res.Error = fmt.Sprintf("dial: %v", err)
		return res
	}
	defer t.Close()
	t0 := time.Now()
	hctx, hcancel := context.WithTimeout(context.Background(), 30*time.Second)
	err = t.WaitHandshake(hctx, resp.ServerIP)
	hcancel()
	if err != nil {
		res.Error = fmt.Sprintf("handshake: %v", err)
		return res
	}
	res.HandshakeOK = true
	res.HandshakeMS = int(time.Since(t0).Milliseconds())
	sip := netip.MustParseAddr(resp.ServerIP)
	res.TCP, res.UDP, res.ICMP = probeAgentInnerProtocols(t, sip)
	if !res.TCP.OK {
		res.Error = "tcp /ping: " + res.TCP.Error
		return res
	}
	if !res.UDP.OK {
		res.Error = "udp probe: " + res.UDP.Error
		return res
	}
	if !res.ICMP.OK {
		res.Error = "icmp probe: " + res.ICMP.Error
		return res
	}
	if speed {
		sctx, scancel := context.WithTimeout(context.Background(), time.Duration(max(samples, 1))*45*time.Second)
		sres := t.SampleSpeed(sctx, sip, exit.ProbeSpeedBytes, samples)
		scancel()
		rtt, mbps, err := exit.AggregateSamples(sres)
		if err != nil {
			res.Error = fmt.Sprintf("speed: %v", err)
			return res
		}
		res.SpeedMBps = float64(int(mbps*10+0.5)) / 10
		res.SpeedRTTMS = int(rtt.Milliseconds())
	}
	return res
}

func exitTest(args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("exit test", "<name> [--speed] [--samples N] [--transport configured|udp|tcp|both] [--node NODE,...] [--chain-only] [--concurrency N]")
	speed := fs.Bool("speed", false, "also measure tunneled download throughput (reachability only by default)")
	samples := fs.Int("samples", 3, "speed samples (averaged)")
	transport := fs.String("transport", "configured", "pvm-exit only: configured | udp | tcp | both")
	node := fs.String("node", "", "Mihomo only: comma-separated node name(s) to test")
	chainOnly := fs.Bool("chain-only", false, "Mihomo only: test only the active chain")
	concurrency := fs.Int("concurrency", 0, "Mihomo only: parallel reachability workers (default 8, max 32)")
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
	switch *transport {
	case "configured", "udp", "tcp", "both":
	default:
		return fatalf("invalid --transport %q (want configured, udp, tcp or both)", *transport)
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	if name == exit.RouteDefault {
		name = hostegress.ResolveVia(p, name)
	}
	if name == exit.RouteNoExit {
		return fatalf("noexit blocks all network access and cannot be tested for internet reachability")
	}
	if name == exit.RouteDirect {
		if *transport != "configured" || *node != "" || *chainOnly || *concurrency != 0 {
			return fatalf("direct test does not accept --transport, --node, --chain-only or --concurrency")
		}
		return exitTestDirect(p)
	}
	dir := hostegress.ExitsDir(p)
	e, err := exit.LoadEntry(dir, name)
	if err != nil {
		if g, gerr := exit.GetGroup(p.ExitGroupsFile(), name); gerr == nil && g != nil {
			if *transport != "configured" || *node != "" || *chainOnly || *concurrency != 0 {
				return fatalf("exit group test does not accept --transport, --node, --chain-only or --concurrency")
			}
			return exitTestGroup(p, g)
		}
		if rgs, rerr := hostegress.LoadRouteGroups(p); rerr == nil {
			if rg, ok := rgs[name]; ok {
				if *transport != "configured" || *node != "" || *chainOnly || *concurrency != 0 {
					return fatalf("split-rule group test does not accept --transport, --node, --chain-only or --concurrency")
				}
				return exitTestRuleGroup(p, name, rg)
			}
		}
		return fatalf("exit, exit group, or split-rule group %q not found", name)
	}
	if e.IsMihomo() {
		if *transport != "configured" {
			return fatalf("--transport is only supported for pvm-exit nodes")
		}
		return exitTestMihomo(name, *speed, splitCSV(*node), *chainOnly, *concurrency)
	}
	if *node != "" || *chainOnly || *concurrency != 0 {
		return fatalf("--node, --chain-only and --concurrency are only supported for Mihomo exits")
	}
	if e.IsWARP() && *transport != "configured" {
		return fatalf("--transport is only supported for pvm-exit nodes")
	}

	probePublicEgress := func() *exitEgressProbe {
		p, err := paths.Default()
		if err != nil {
			return nil
		}
		c := daemon.NewClient(p)
		if !c.Healthy() {
			if !jsonOutput {
				fmt.Println("egress probe: skipped (daemon not running; start a cluster gateway for real internet egress verification)")
			}
			return &exitEgressProbe{Status: "skipped", Error: "daemon not running"}
		}
		var res struct {
			IP      string            `json:"ip"`
			Service string            `json:"service"`
			Geo     *netcheck.GeoInfo `json:"geo"`
		}
		if err := c.Post("/v1/exits/"+url.PathEscape(name)+"/probe", nil, &res); err != nil {
			if errors.Is(err, daemon.ErrDaemonOutdated) {
				if !jsonOutput {
					fmt.Printf("egress probe: skipped (%v)\n", err)
				}
				return &exitEgressProbe{Status: "skipped", Error: err.Error()}
			}
			var ae *daemon.APIError
			if errors.As(err, &ae) && ae.Code == "exit_not_routed" {
				if !jsonOutput {
					fmt.Printf("egress probe: skipped (%s; to probe it: %s)\n", ae.Message, ae.NextAction)
				}
				return &exitEgressProbe{Status: "skipped", Error: ae.Message}
			}
			if !jsonOutput {
				fmt.Printf("egress=fail: real internet egress through %s failed: %v (check VPS firewall forwarding, e.g. ufw route allow)\n", name, err)
			}
			return &exitEgressProbe{Status: "fail", Error: err.Error()}
		}
		out := &exitEgressProbe{Status: "ok", IP: res.IP, Service: res.Service}
		loc := ""
		if res.Geo != nil {
			out.Country, out.TZ = res.Geo.CountryCode, res.Geo.Timezone
			loc = fmt.Sprintf(" country=%s tz=%s", res.Geo.CountryCode, res.Geo.Timezone)
		}
		if !jsonOutput {
			fmt.Printf("egress=ok: public exit ip=%s via %s%s\n", res.IP, res.Service, loc)
		}
		return out
	}

	// Parallel transport comparison for agent exits (--transport both or non-configured transport)
	if !e.IsWARP() && (*transport == "both" || (*transport != "configured" && *transport != e.Transport)) {
		transports := []string{*transport}
		if *transport == "both" {
			transports = []string{"udp", "tcp"}
		}
		if !jsonOutput {
			fmt.Printf("testing %s over %s in parallel...\n", e.Name, strings.Join(transports, " and "))
		}
		results := make([]transportTestResult, len(transports))
		var wg sync.WaitGroup
		for i, tr := range transports {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i] = probeAgentTransportEphemeral(e, tr, *speed, *samples)
			}()
		}
		wg.Wait()
		report := exitTestReport{
			Name:          e.Name,
			Kind:          "agent",
			ICMPSupported: true,
			Transports:    results,
			Egress:        probePublicEgress(),
		}
		anyOK := false
		for _, r := range results {
			if r.Error == "" {
				anyOK = true
			}
		}
		if jsonOutput {
			_ = writeJSONOut(map[string]any{"status": "completed", "data": report})
		} else {
			for _, r := range results {
				if r.Error != "" {
					fmt.Printf("  %-4s failed: %s\n", r.Transport, r.Error)
					continue
				}
				line := fmt.Sprintf("  %-4s handshake=%dms  tcp=%dms  udp=%dms  icmp=%dms",
					r.Transport, r.HandshakeMS, r.TCP.RTTMS, r.UDP.RTTMS, r.ICMP.RTTMS)
				if *speed {
					line += fmt.Sprintf("  speed=%.1f MB/s (rtt %dms)", r.SpeedMBps, r.SpeedRTTMS)
				}
				fmt.Println(line)
			}
		}
		if !anyOK {
			return fatalf("all requested transports failed for %s", e.Name)
		}
		return 0
	}

	if !jsonOutput {
		fmt.Printf("dialing %s (%s %s)...\n", e.Name, e.Transport, e.Endpoint)
	}
	if e.ServerIP == "" && !e.IsWARP() {
		if err := reEnrollExit(dir, e); err != nil {
			return fatalf("re-enroll: %v", err)
		}
	}
	dial := func() (*exit.Tunnel, int, error) {
		t, err := exit.DialEntry(e)
		if err != nil {
			return nil, 0, err
		}
		target := e.ServerIP
		if e.IsWARP() {
			// Any packet forces the handshake; TEST-NET-3 keeps the
			// trigger off real third-party infrastructure.
			target = "203.0.113.1"
		}
		t0 := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := t.WaitHandshake(ctx, target); err != nil {
			t.Close()
			return nil, 0, err
		}
		return t, int(time.Since(t0).Milliseconds()), nil
	}
	t, hsMS, err := dial()
	if err != nil {
		if e.IsWARP() {
			return fatalf("handshake: %v", err)
		}
		if !jsonOutput {
			fmt.Println("handshake failed; re-enrolling peer...")
		}
		if rerr := reEnrollExit(dir, e); rerr != nil {
			return fatalf("handshake: %v (re-enroll: %v)", err, rerr)
		}
		if t, hsMS, err = dial(); err != nil {
			return fatalf("handshake after re-enroll: %v", err)
		}
	}
	defer func() { t.Close() }()
	if !jsonOutput {
		fmt.Println("wireguard handshake: ok")
	}

	trRes := transportTestResult{
		Transport:     e.Transport,
		Endpoint:      e.Endpoint,
		HandshakeOK:   true,
		HandshakeMS:   hsMS,
		ICMPSupported: true,
	}

	if e.IsWARP() {
		trRes.TCP, trRes.UDP, trRes.ICMP = probeWARPInnerProtocols(t, e.TunnelIP)
		if !jsonOutput {
			if trRes.TCP.OK {
				fmt.Printf("tcp probe: ok (%d ms)\n", trRes.TCP.RTTMS)
			} else {
				fmt.Printf("tcp probe: failed (%s)\n", trRes.TCP.Error)
			}
			if trRes.UDP.OK {
				fmt.Printf("udp probe: ok (%d ms)\n", trRes.UDP.RTTMS)
			} else {
				fmt.Printf("udp probe: failed (%s)\n", trRes.UDP.Error)
			}
			if trRes.ICMP.OK {
				fmt.Printf("icmp probe: ok (%d ms)\n", trRes.ICMP.RTTMS)
			} else {
				fmt.Printf("icmp probe: unavailable (%s)\n", trRes.ICMP.Error)
			}
		}
		if *speed && trRes.TCP.OK {
			mbps, serr := measureWARPSpeed(context.Background(), t)
			if serr != nil {
				if !jsonOutput {
					fmt.Printf("speed: failed (%v)\n", serr)
				}
				trRes.Error = "speed: " + serr.Error()
			} else {
				trRes.SpeedMBps = float64(int(mbps*10+0.5)) / 10
				if !jsonOutput {
					fmt.Printf("speed: %.1f MB/s\n", trRes.SpeedMBps)
				}
			}
		}
		egress := probePublicEgress()
		if jsonOutput {
			_ = writeJSONOut(map[string]any{
				"status": "completed",
				"data": exitTestReport{
					Name:          e.Name,
					Kind:          "warp",
					ICMPSupported: true,
					Transports:    []transportTestResult{trRes},
					Egress:        egress,
				},
			})
		}
		if !trRes.TCP.OK && !trRes.UDP.OK {
			return fatalf("warp tunnel probes failed: tcp=%s udp=%s", trRes.TCP.Error, trRes.UDP.Error)
		}
		return 0
	}

	sip := netip.MustParseAddr(e.ServerIP)
	trRes.TCP, trRes.UDP, trRes.ICMP = probeAgentInnerProtocols(t, sip)
	if !trRes.TCP.OK {
		// A handshake without data means the agent knows this key under
		// another tunnel ip (it was reaped and re-enrolled from a copy of
		// this entry) and drops our source address. Enroll is idempotent
		// per key, so it only reads that ip back.
		oldIP := e.TunnelIP
		if rerr := reEnrollExit(dir, e); rerr != nil {
			return fatalf("tcp /ping: %s (re-enroll: %v)", trRes.TCP.Error, rerr)
		}
		if e.TunnelIP == oldIP {
			return fatalf("tcp /ping: %s", trRes.TCP.Error)
		}
		if !jsonOutput {
			fmt.Println("tcp /ping failed: the exit holds this key under another tunnel ip; entry updated, retrying...")
		}
		t.Close()
		if t, hsMS, err = dial(); err != nil {
			return fatalf("handshake after re-enroll: %v", err)
		}
		trRes.HandshakeMS = hsMS
		sip = netip.MustParseAddr(e.ServerIP)
		trRes.TCP, trRes.UDP, trRes.ICMP = probeAgentInnerProtocols(t, sip)
		if !trRes.TCP.OK {
			return fatalf("tcp /ping after re-enroll: %s", trRes.TCP.Error)
		}
	}
	if !jsonOutput {
		fmt.Println("tcp /ping: ok")
	}
	if !trRes.UDP.OK {
		return fatalf("udp probe: %s", trRes.UDP.Error)
	}
	if !jsonOutput {
		fmt.Println("udp probe: ok")
	}
	if !trRes.ICMP.OK {
		return fatalf("icmp probe: %s", trRes.ICMP.Error)
	}
	if !jsonOutput {
		fmt.Println("icmp probe: ok")
		fmt.Printf("rtt: handshake=%dms tcp=%dms udp=%dms icmp=%dms\n", trRes.HandshakeMS, trRes.TCP.RTTMS, trRes.UDP.RTTMS, trRes.ICMP.RTTMS)
	}
	if *speed {
		speedCtx, speedCancel := context.WithTimeout(context.Background(), time.Duration(max(*samples, 1))*45*time.Second)
		results := t.SampleSpeed(speedCtx, sip, exit.ProbeSpeedBytes, *samples)
		speedCancel()
		if !jsonOutput {
			for i, s := range results {
				if s.Err != nil {
					fmt.Printf("sample%d failed: %v\n", i+1, s.Err)
				} else {
					fmt.Printf("sample%d %.1f MB/s  rtt %s\n", i+1, s.Mbps, s.RTT.Round(time.Millisecond))
				}
			}
		}
		rtt, mbps, err := exit.AggregateSamples(results)
		if err != nil {
			return fatalf("speed: %v", err)
		}
		trRes.SpeedMBps = float64(int(mbps*10+0.5)) / 10
		trRes.SpeedRTTMS = int(rtt.Milliseconds())
		if !jsonOutput {
			fmt.Printf("avg: %.1f MB/s, rtt %s\n", mbps, rtt.Round(time.Millisecond))
		}
	}
	egress := probePublicEgress()
	if jsonOutput {
		_ = writeJSONOut(map[string]any{
			"status": "completed",
			"data": exitTestReport{
				Name:          e.Name,
				Kind:          "agent",
				ICMPSupported: true,
				Transports:    []transportTestResult{trRes},
				Egress:        egress,
			},
		})
	}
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

type groupMemberProbe struct {
	Target    string `json:"target"`
	Reachable bool   `json:"reachable"`
	RTTMS     int    `json:"rtt_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}

func probeViaTarget(ctx context.Context, p *paths.Paths, target string) groupMemberProbe {
	res := groupMemberProbe{Target: target}
	r, err := hostegress.Open(ctx, p, target)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer r.Close()
	rtt, err := hostegress.ProbeHTTP(ctx, r, warpTCPURL)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Reachable = true
	res.RTTMS = rtt
	return res
}

func exitTestDirect(p *paths.Paths) int {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pr := probeViaTarget(ctx, p, exit.RouteDirect)
	if jsonOutput {
		_ = writeJSONOut(map[string]any{
			"status": "completed",
			"data": map[string]any{
				"name":      exit.RouteDirect,
				"kind":      "direct",
				"reachable": pr.Reachable,
				"rtt_ms":    pr.RTTMS,
				"error":     pr.Error,
			},
		})
	} else if pr.Reachable {
		fmt.Printf("direct internet reachability: ok (%dms)\n", pr.RTTMS)
	} else {
		fmt.Printf("direct internet reachability: failed (%s)\n", pr.Error)
	}
	if !pr.Reachable {
		return fatalf("direct internet test failed: %s", pr.Error)
	}
	return 0
}

func exitTestGroup(p *paths.Paths, g *exit.Group) int {
	if len(g.Members) == 0 {
		return fatalf("exit group %q has no members", g.Name)
	}
	if !jsonOutput {
		fmt.Printf("testing exit group %s (%s)...\n", g.Name, strings.Join(g.Members, ", "))
	}
	results := make([]groupMemberProbe, 0, len(g.Members))
	reachable := 0
	for _, m := range g.Members {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		pr := probeViaTarget(ctx, p, m)
		cancel()
		results = append(results, pr)
		if pr.Reachable {
			reachable++
			if !jsonOutput {
				fmt.Printf("  %s: ok (%dms)\n", m, pr.RTTMS)
			}
		} else if !jsonOutput {
			fmt.Printf("  %s: failed (%s)\n", m, pr.Error)
		}
	}
	if jsonOutput {
		_ = writeJSONOut(map[string]any{
			"status": "completed",
			"data": map[string]any{
				"name":      g.Name,
				"kind":      "exit_group",
				"reachable": reachable > 0,
				"members":   results,
			},
		})
	}
	if reachable == 0 {
		return fatalf("exit group %q has no reachable members", g.Name)
	}
	if !jsonOutput {
		fmt.Printf("exit group %s: %d of %d member(s) reachable\n", g.Name, reachable, len(results))
	}
	return 0
}

func exitTestRuleGroup(p *paths.Paths, name string, rgRules []rules.Rule) int {
	if len(rgRules) == 0 {
		return fatalf("split-rule group %q has no rules", name)
	}
	seen := map[string]bool{}
	var targets []string
	hasDirect := false
	for _, r := range rgRules {
		switch r.Action {
		case rules.Direct:
			hasDirect = true
		case rules.Proxy:
			t := strings.TrimSpace(r.Exit)
			if t == "" || t == exit.RouteNoExit {
				continue
			}
			if !seen[t] {
				seen[t] = true
				targets = append(targets, t)
			}
		}
	}
	if len(targets) == 0 && !hasDirect {
		return fatalf("split-rule group %q has no reachable internet target (only noexit/internal rules)", name)
	}
	if len(targets) == 0 {
		targets = []string{exit.RouteDirect}
	}
	if !jsonOutput {
		fmt.Printf("testing split-rule group %s (%s)...\n", name, strings.Join(targets, ", "))
	}
	results := make([]groupMemberProbe, 0, len(targets))
	reachable := 0
	for _, t := range targets {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		pr := probeViaTarget(ctx, p, t)
		cancel()
		results = append(results, pr)
		if pr.Reachable {
			reachable++
			if !jsonOutput {
				fmt.Printf("  %s: ok (%dms)\n", t, pr.RTTMS)
			}
		} else if !jsonOutput {
			fmt.Printf("  %s: failed (%s)\n", t, pr.Error)
		}
	}
	if jsonOutput {
		_ = writeJSONOut(map[string]any{
			"status": "completed",
			"data": map[string]any{
				"name":      name,
				"kind":      "rule_group",
				"reachable": reachable > 0,
				"targets":   results,
			},
		})
	}
	if reachable == 0 {
		return fatalf("split-rule group %q has no reachable targets", name)
	}
	if !jsonOutput {
		fmt.Printf("split-rule group %s: %d of %d target(s) reachable\n", name, reachable, len(results))
	}
	return 0
}
