package gateway

import (
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
)

// RenderNFT renders the complete table; applyNetwork disables forwarding
// if installation fails. The br0 -> uplink forward policy is default-deny: only bypass
// destinations and registered MAC/IP pairs of direct VMs may pass, so
// exit-routed VMs fail closed and spoofed sources cannot escape. Private and
// reserved destinations are dropped unless listed in privateBypassIPs.
// bypassIPs and privateBypassIPs preserve learned bypasses across rebuilds.
func RenderNFT(c *Config, uplink, br string, bypassIPs, privateBypassIPs []string, admission ...[2][]string) string {
	var b strings.Builder
	b.WriteString("destroy table inet pvm\n")
	b.WriteString("table inet pvm {\n")
	// bypass set lives at table level (sets inside chains are a syntax
	// error and abort the whole render); full rebuilds re-include the
	// learned IPs via bypassIPs.
	b.WriteString("  set bypass4 {\n")
	b.WriteString("    type ipv4_addr; flags interval;\n")
	if elems := ipv4SetElements(bypassIPs); len(elems) > 0 {
		fmt.Fprintf(&b, "    elements = { %s }\n", strings.Join(elems, ", "))
	}
	b.WriteString("  }\n")
	b.WriteString("  set private_bypass4 {\n")
	b.WriteString("    type ipv4_addr; flags interval;\n")
	if elems := ipv4SetElements(privateBypassIPs); len(elems) > 0 {
		fmt.Fprintf(&b, "    elements = { %s }\n", strings.Join(elems, ", "))
	}
	b.WriteString("  }\n")
	// exit_servers4 holds the in-tunnel exit server addresses (filled at
	// runtime as tunnels come up); proxy_cidr4 the CIDRs a proxy rule
	// sends to an exit on purpose. Both are exempt from the exit-bound
	// private-range drop below.
	b.WriteString("  set exit_servers4 {\n    type ipv4_addr;\n  }\n")
	b.WriteString("  set proxy_cidr4 {\n    type ipv4_addr; flags interval; auto-merge;\n")
	if cidrs := ipv4SetElements(proxyRuleCIDRs(c)); len(cidrs) > 0 {
		fmt.Fprintf(&b, "    elements = { %s }\n", strings.Join(cidrs, ", "))
	}
	b.WriteString("  }\n")
	fmt.Fprintf(&b, "  set blocked_direct4 {\n    type ipv4_addr; flags interval;\n    elements = { %s }\n  }\n", strings.Join(exit.BlockedEgressCIDRs(), ", "))
	b.WriteString("  set paused4 {\n    type ipv4_addr; flags interval;\n")
	if paused := ipv4SetElements(pausedVMIPs(c)); len(paused) > 0 {
		fmt.Fprintf(&b, "    elements = { %s }\n", strings.Join(paused, ", "))
	}
	b.WriteString("  }\n")
	var verifiedIPs, unverifiedIPs []string
	if len(admission) > 0 {
		verifiedIPs, unverifiedIPs = admission[0][0], admission[0][1]
	} else {
		for _, v := range c.VMs {
			if c.RequireCheck[v.Name] {
				unverifiedIPs = append(unverifiedIPs, v.IP)
			} else {
				verifiedIPs = append(verifiedIPs, v.IP)
			}
		}
	}
	b.WriteString("  set verified_vms {\n    type ipv4_addr; flags interval;\n")
	if elems := ipv4SetElements(verifiedIPs); len(elems) > 0 {
		fmt.Fprintf(&b, "    elements = { %s }\n", strings.Join(elems, ", "))
	}
	b.WriteString("  }\n  set unverified4 {\n    type ipv4_addr; flags interval;\n")
	if elems := ipv4SetElements(unverifiedIPs); len(elems) > 0 {
		fmt.Fprintf(&b, "    elements = { %s }\n", strings.Join(elems, ", "))
	}
	b.WriteString("  }\n")
	// Rules reference these counters by name; nft requires the named counter
	// objects to be declared at table level first.
	for _, cname := range []string{"pvm_drop_dot_udp", "pvm_drop_dot_tcp", "pvm_drop_v6", "pvm_drop_meta", "pvm_drop_private"} {
		fmt.Fprintf(&b, "  counter %s { }\n", cname)
	}
	fmt.Fprintf(&b, "  chain postrouting {\n")
	fmt.Fprintf(&b, "    type nat hook postrouting priority 100; policy accept;\n")
	fmt.Fprintf(&b, "    oifname %q masquerade\n", uplink)
	if len(c.Exits) > 0 {
		fmt.Fprintf(&b, "    oifname { %s } masquerade\n", quotedTunnels(c.Exits))
	}
	fmt.Fprintf(&b, "  }\n")
	writePoolGuard(&b, c, uplink)
	b.WriteString("  chain prerouting {\n")
	b.WriteString("    type nat hook prerouting priority -100; policy accept;\n")
	for _, m := range c.Maps {
		proto := m.Proto
		if proto == "" {
			proto = "tcp"
		}
		fmt.Fprintf(&b, "    iifname %q %s dport %d dnat ip to %s:%d\n", uplink, proto, m.HostPort, m.VMIP, m.GuestPort)
	}
	// DNS hijack: whatever resolver a VM hard-codes, plain DNS terminates
	// on the gateway; DoT (853) is refused to force plain-DNS fallback.
	fmt.Fprintf(&b, "    iifname %q udp dport 53 dnat ip to %s\n", br, c.GwIP)
	fmt.Fprintf(&b, "    iifname %q tcp dport 53 dnat ip to %s\n", br, c.GwIP)
	fmt.Fprintf(&b, "    iifname %q udp dport 853 counter name pvm_drop_dot_udp reject\n", br)
	fmt.Fprintf(&b, "    iifname %q tcp dport 853 counter name pvm_drop_dot_tcp reject\n", br)
	// DoH/DoQ to the well-known public resolvers is refused as well:
	// domain rules only see DNS that passes the gateway, and their :53 is
	// already hijacked, so this only breaks the hard-coded-DoH bypass.
	fmt.Fprintf(&b, "    iifname %q ip daddr %s tcp dport 443 reject\n", br, dohResolverSet())
	fmt.Fprintf(&b, "    iifname %q ip daddr %s udp dport 443 reject\n", br, dohResolverSet())
	// fake-ip data plane: TCP is REDIRECTed to the local relay, which
	// applies the same domain policy; plain DNS :53 was already hijacked
	// above. UDP and ICMP cannot use REDIRECT either: it would make
	// IP_ORIGDSTADDR report the gateway address (UDP is tproxied instead,
	// preserving the fake-ip destination for the relay), and ICMP echo
	// has no ports to redirect on, so the fakeip chain below only marks
	// it and the fake-ip local route delivers it to the relay's wildcard
	// raw socket with the fake destination intact.
	fmt.Fprintf(&b, "    iifname %q ip daddr 198.18.0.0/16 tcp dport != 53 redirect to :%d\n", br, fakeProxyPort)
	b.WriteString("  }\n")
	b.WriteString("  chain fakeip {\n")
	b.WriteString("    type filter hook prerouting priority -150; policy accept;\n")
	fmt.Fprintf(&b, "    iifname %q ip daddr 198.18.0.0/16 udp dport != 53 tproxy ip to %s:%d meta mark set 0x%x\n", br, c.GwIP, fakeUDPPort, fakeIPMark)
	fmt.Fprintf(&b, "    iifname %q ip daddr 198.18.0.0/16 icmp type echo-request meta mark set 0x%x\n", br, fakeIPMark)
	b.WriteString("  }\n")
	b.WriteString("  chain output {\n")
	b.WriteString("    type filter hook output priority 0; policy accept;\n")
	// Marked relay and DNS sockets must never follow main-table routes
	// when a tunnel disappears or a higher-priority bypass rule matches.
	// Exit marks start at fwMarkBase; fake-IP local/reply marks are lower.
	fmt.Fprintf(&b, "    oifname %q meta mark >= 0x%x drop\n", uplink, fwMarkBase)
	// The fake-ip local route makes the kernel treat marked echo requests
	// as addressed to itself, so it would answer them with a fake-source
	// echo reply the VM reads as success. Only the relay's downstream
	// sockets (SO_MARK fakeICMPReplyMark) may emit those; the kernel's
	// own replies carry no mark and are dropped here.
	fmt.Fprintf(&b, "    ip saddr 198.18.0.0/16 ip daddr %s icmp type echo-reply meta mark != 0x%x drop\n", c.CIDR, fakeICMPReplyMark)
	b.WriteString("  }\n")
	b.WriteString("  chain forward {\n")
	b.WriteString("    type filter hook forward priority 0; policy accept;\n")
	names := make([]string, 0, len(c.Exits))
	for name := range c.Exits {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		ifn := tunnelIfName(exitIndex(names, name))
		mss := tunnelMSS(c.Exits[name])
		fmt.Fprintf(&b, "    oifname %q tcp flags syn tcp option maxseg size set %d\n", ifn, mss)
		fmt.Fprintf(&b, "    iifname %q tcp flags syn tcp option maxseg size set %d\n", ifn, mss)
	}
	// IPv6 must never reach the uplink: the cluster is v4-only and the
	// kill-switch below is v4-only. (The gateway also sets
	// net.ipv6.conf.all.disable_ipv6=1; this is the belt-and-suspenders.)
	fmt.Fprintf(&b, "    iifname %q oifname %q meta nfproto ipv6 counter name pvm_drop_v6 drop\n", br, uplink)
	// Cloud metadata endpoints (169.254.169.254 etc.) are an environment
	// probe target; link-local destinations must never be attempted via
	// the uplink (they are unroutable anyway).
	fmt.Fprintf(&b, "    iifname %q oifname %q ip daddr 169.254.0.0/16 counter name pvm_drop_meta drop\n", br, uplink)
	// Answers to host port-map (DNAT) connections go to the slirp
	// infrastructure subnet, never to the internet; they must pass even
	// for exit-routed VMs or every map breaks as soon as the VM is routed
	// through an exit.
	fmt.Fprintf(&b, "    iifname %q oifname %q ip daddr 10.0.2.0/24 ct direction reply ct status dnat accept\n", br, uplink)
	// Paused VMs keep cluster-local (br0) traffic and host port-map replies,
	// but lose all external egress (both uplink and tunnels) immediately.
	fmt.Fprintf(&b, "    iifname %q ip saddr @paused4 oifname != %q drop\n", br, br)
	fmt.Fprintf(&b, "    iifname %q ip saddr @unverified4 oifname != %q drop\n", br, br)
	// Exit-bound traffic gets the same metadata and private-range drop as
	// the uplink: an exit server drops these too, but a WARP exit has no
	// pvm agent behind it.
	exitBound := fmt.Sprintf("iifname %q oifname != { %q, %q }", br, br, uplink)
	fmt.Fprintf(&b, "    %s ip daddr @exit_servers4 accept\n", exitBound)
	fmt.Fprintf(&b, "    %s ip daddr @proxy_cidr4 accept\n", exitBound)
	fmt.Fprintf(&b, "    %s ip daddr 169.254.0.0/16 counter name pvm_drop_meta drop\n", exitBound)
	fmt.Fprintf(&b, "    %s ip daddr @blocked_direct4 counter name pvm_drop_private drop\n", exitBound)
	fmt.Fprintf(&b, "    iifname %q oifname %q ip daddr 10.0.2.0/24 drop\n", br, uplink)
	// Direct VMs and direct-domain bypasses reach the host uplink via slirp:
	// keep them off the host LAN, slirp loopback and link-local unless an
	// explicit internal-domain rule or direct CIDR opted into that range.
	fmt.Fprintf(&b, "    iifname %q oifname %q ip daddr @private_bypass4 accept\n", br, uplink)
	for _, v := range c.VMs {
		target, hasOwn := c.VMExits[v.Name]
		if !hasOwn {
			target = c.DefaultExit
		}
		if rg, isRG := c.RuleGroups[target]; isRG {
			for _, r := range rg {
				if r.Type == rules.Any {
					break
				}
				if r.Type == rules.CIDR && (r.Action == rules.Direct || r.Action == rules.Internal) && isBlockedDirectCIDR(r.Pattern) {
					fmt.Fprintf(&b, "    iifname %q ip saddr %s ip daddr %s oifname %q accept\n", br, v.IP, r.Pattern, uplink)
				}
			}
		}
	}
	fmt.Fprintf(&b, "    iifname %q oifname %q ip daddr @blocked_direct4 counter name pvm_drop_private drop\n", br, uplink)
	// br0 -> uplink is default-deny: bypass destinations (direct CIDRs and
	// learned direct-domain IPs) pass for every VM, then each direct VM's
	// registered DHCP MAC/IP pair. Exit-routed VMs match neither and fail
	// closed, and an unregistered/spoofed source gets nothing — a guest
	// can no longer escape the kill-switch by changing its address.
	fmt.Fprintf(&b, "    iifname %q oifname %q ip daddr @bypass4 accept\n", br, uplink)
	for _, v := range c.VMs {
		exitName, via := c.VMExits[v.Name]
		target := exitName
		if !via {
			target = c.DefaultExit
		}
		mac := ""
		if v.MAC != "" {
			mac = " ether saddr " + v.MAC
		}
		if rg, isRG := c.RuleGroups[target]; isRG {
			anyDirect := false
			for _, r := range rg {
				if r.Type == rules.Any {
					anyDirect = r.Action == rules.Direct
					break
				}
				if r.Type == rules.CIDR && (r.Action == rules.Direct || r.Action == rules.Internal) {
					fmt.Fprintf(&b, "    iifname %q%s ip saddr %s ip daddr %s oifname %q accept\n", br, mac, v.IP, r.Pattern, uplink)
				}
			}
			if anyDirect {
				fmt.Fprintf(&b, "    iifname %q%s ip saddr %s oifname %q accept\n", br, mac, v.IP, uplink)
			}
			continue
		}
		if c.DefaultExit != "" && !via {
			continue // unmatched VMs inherit the default exit
		}
		if via && exitName != "" && exitName != "direct" {
			continue // exit-routed VMs only get bypass + tunnel
		}
		fmt.Fprintf(&b, "    iifname %q%s ip saddr %s oifname %q accept\n", br, mac, v.IP, uplink)
	}
	fmt.Fprintf(&b, "    iifname %q oifname %q drop\n", br, uplink)
	b.WriteString("  }\n")
	b.WriteString("}\n")
	return b.String()
}

// ipv4SetElements drops anything that nft cannot load into an ipv4_addr set
// (one bad element aborts the whole `nft -f` transaction).
func ipv4SetElements(items []string) []string {
	var out []string
	for _, s := range items {
		if s = strings.TrimSpace(s); isIPv4Element(s) {
			out = append(out, s)
		}
	}
	return out
}

func isIPv4Element(s string) bool {
	if a, b, ok := strings.Cut(s, "-"); ok {
		ipA, ipB := net.ParseIP(strings.TrimSpace(a)), net.ParseIP(strings.TrimSpace(b))
		return ipA != nil && ipA.To4() != nil && ipB != nil && ipB.To4() != nil
	}
	if strings.Contains(s, "/") {
		ip, _, err := net.ParseCIDR(s)
		return err == nil && ip.To4() != nil
	}
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil
}

func pausedVMIPs(c *Config) []string {
	if len(c.Paused) == 0 {
		return nil
	}
	var out []string
	for _, v := range c.VMs {
		if c.Paused["*"] || c.Paused[v.Name] {
			out = append(out, v.IP)
		}
	}
	sort.Strings(out)
	return out
}

// quotedTunnels renders the tunnel interface set for every configured
// exit, named by the same sorted-index rule exitManager uses.
func quotedTunnels(exits map[string]ExitDef) string {
	names := make([]string, 0, len(exits))
	for n := range exits {
		names = append(names, n)
	}
	quoted := make([]string, len(names))
	for i := range names {
		quoted[i] = fmt.Sprintf("%q", tunnelIfName(i))
	}
	// sort the quoted names for stable output
	sort.Strings(quoted)
	return strings.Join(quoted, ", ")
}

// ApplyNFT feeds the ruleset to `nft -f`.
// writePoolGuard drops packets from slirp's host address (10.0.2.2, where
// host forwards arrive) to a pool port that has no map, before conntrack
// sees them. Otherwise a packet that arrives between the host forward and
// the map's DNAT leaves an un-NATed conntrack entry, and a UDP client that
// keeps sending from the same port stays on it and never reaches the VM;
// after a map is removed, the same rule ends its live flows.
func writePoolGuard(b *strings.Builder, c *Config, uplink string) {
	if c.PoolSize <= 0 {
		return
	}
	mapped := map[string][]string{}
	for _, m := range c.Maps {
		proto := m.Proto
		if proto == "" {
			proto = "tcp"
		}
		mapped[proto] = append(mapped[proto], strconv.Itoa(m.HostPort))
	}
	b.WriteString("  chain pool_guard {\n")
	b.WriteString("    type filter hook prerouting priority raw; policy accept;\n")
	for _, proto := range []string{"tcp", "udp"} {
		if ports := mapped[proto]; len(ports) > 0 {
			fmt.Fprintf(b, "    iifname %q ip saddr 10.0.2.2 %s dport { %s } accept\n", uplink, proto, strings.Join(ports, ", "))
		}
	}
	fmt.Fprintf(b, "    iifname %q ip saddr 10.0.2.2 meta l4proto { tcp, udp } th dport %d-%d drop\n", uplink, c.PoolBase, c.PoolBase+c.PoolSize-1)
	b.WriteString("  }\n")
}

func ApplyNFT(ruleset string) error {
	f, err := os.CreateTemp("", "pvm-*.nft")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(ruleset); err != nil {
		f.Close()
		return err
	}
	f.Close()
	out, err := exec.Command("nft", "-f", f.Name()).CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft -f: %v\n%s\nruleset:\n%s", err, out, ruleset)
	}
	return nil
}

// proxyRuleCIDRs lists the CIDRs of proxy rules that name an exit.
func proxyRuleCIDRs(c *Config) []string {
	var out []string
	for _, r := range c.Rules {
		if r.Type == rules.CIDR && r.Action == rules.Proxy && r.Exit != "" && r.Exit != exit.RouteNoExit {
			out = append(out, r.Pattern)
		}
	}
	for _, rg := range c.RuleGroups {
		for _, r := range rg {
			if r.Type == rules.CIDR && r.Action == rules.Proxy && r.Exit != "" && r.Exit != exit.RouteNoExit {
				out = append(out, r.Pattern)
			}
		}
	}
	sort.Strings(out)
	return out
}

// addExitServer exempts one in-tunnel exit server address from the
// exit-bound private-range drop.
func addExitServer(ip string) {
	if out, err := exec.Command("nft", "add", "element", "inet", "pvm", "exit_servers4", "{", ip, "}").CombinedOutput(); err != nil {
		log.Printf("nft exit_servers4 add %s: %v (%s)", ip, err, strings.TrimSpace(string(out)))
	}
}
