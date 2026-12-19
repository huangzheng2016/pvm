package gateway

import (
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const slirpDefaultMAC = "52:54:00:12:34:56"

var (
	uplinkIfaceFn  = uplinkIface
	listIfacesFn   = listIfaces
	ifaceMasterFn  = ifaceMaster
	ifaceMACFn     = ifaceMAC
	ifaceHasIPv4Fn = ifaceHasIPv4
	isRootBusNICFn = isRootBusNIC
	runLinkCmd     = run
)

// fake-ip policy routing: the fakeip chain marks matching flows (UDP is
// tproxied to the gateway listener, ICMP echo requests only carry the
// mark) and the marked lookup delivers them locally so the original fake
// destination survives. fakeICMPReplyMark tags the relay's own fake-source
// echo replies so the output chain can drop the kernel's false ones.
const (
	fakeIPMark        = 0x50
	fakeIPRouteTable  = 80
	fakeIPRulePref    = 20
	fakeICMPReplyMark = 0x51
)

// applyNetwork creates br0, assigns the gateway address, enables
// forwarding and renders the nftables ruleset from the config.
func (a *Agent) applyNetwork(c *Config) error {
	upl, err := uplinkIfaceFn()
	if err != nil {
		return fmt.Errorf("uplink: %w", err)
	}
	if master, _ := ifaceMasterFn(upl); master == a.br {
		log.Printf("detach uplink %s from %s", upl, a.br)
		if err := runLinkCmd("ip", "link", "set", upl, "nomaster"); err != nil {
			return fmt.Errorf("detach uplink %s from %s: %w", upl, a.br, err)
		}
	}
	a.mu.Lock()
	a.upl = upl
	a.mu.Unlock()

	if err := run("ip", "link", "add", "name", a.br, "type", "bridge"); err != nil && !strings.Contains(err.Error(), "File exists") {
		return fmt.Errorf("create bridge: %w", err)
	}
	if out, err := exec.Command("ip", "addr", "replace", c.GwIP+"/"+maskBits(c.CIDR), "dev", a.br).CombinedOutput(); err != nil {
		return fmt.Errorf("bridge addr: %v\n%s", err, out)
	}
	if err := run("ip", "link", "set", a.br, "up"); err != nil {
		return err
	}
	if err := ensureFakeIPRoute(); err != nil {
		return err
	}
	if err := ApplyNFT(RenderNFT(c, upl, a.br, a.exits.BypassList(), a.exits.PrivateBypassList(), a.admission.sets(c))); err != nil {
		_ = run("sysctl", "-w", "net.ipv4.ip_forward=0")
		return err
	}
	// The rebuilt table starts with an empty exit_servers4.
	for _, ip := range a.exits.TunnelServerList() {
		addExitServer(ip)
	}
	return os_WriteSysctl()
}

var nftListTable = func() (string, error) {
	out, err := exec.Command("nft", "list", "table", "inet", "pvm").CombinedOutput()
	return string(out), err
}

func (a *Agent) checkNFT(c *Config) error {
	out, err := nftListTable()
	if err != nil {
		return fmt.Errorf("list pvm table: %w", err)
	}
	a.mu.Lock()
	cachedUpl := a.upl
	a.mu.Unlock()
	upl := cachedUpl
	if curUpl, err := uplinkIfaceFn(); err == nil {
		if cachedUpl != "" && curUpl != cachedUpl {
			return fmt.Errorf("uplink changed from %s to %s", cachedUpl, curUpl)
		}
		upl = curUpl
	} else if upl == "" {
		return fmt.Errorf("uplink: %w", err)
	}
	// nft pads marks to 8 hex digits and flattens single-element oifname
	// sets; each required rule lists the accepted spellings.
	tproxy := fmt.Sprintf(`iifname "br0" ip daddr 198.18.0.0/16 udp dport != 53 tproxy ip to %s:%d`, c.GwIP, fakeUDPPort)
	icmpMark := `iifname "br0" ip daddr 198.18.0.0/16 icmp type echo-request`
	echoReplyDrop := `ip saddr 198.18.0.0/16 ip daddr ` + c.CIDR + ` icmp type echo-reply`
	required := [][]string{
		{
			fmt.Sprintf(`oifname %q meta mark >= 0x%x drop`, upl, fwMarkBase),
			fmt.Sprintf(`oifname %q meta mark >= 0x%08x drop`, upl, fwMarkBase),
		},
		{
			tproxy + fmt.Sprintf(" meta mark set 0x%x", fakeIPMark),
			tproxy + fmt.Sprintf(" meta mark set 0x%08x", fakeIPMark),
		},
		{
			icmpMark + fmt.Sprintf(" meta mark set 0x%x", fakeIPMark),
			icmpMark + fmt.Sprintf(" meta mark set 0x%08x", fakeIPMark),
		},
		{
			echoReplyDrop + fmt.Sprintf(" meta mark != 0x%x drop", fakeICMPReplyMark),
			echoReplyDrop + fmt.Sprintf(" meta mark != 0x%08x drop", fakeICMPReplyMark),
		},
		{`iifname "br0" ip daddr 198.18.0.0/16 tcp dport != 53 redirect to :7893`},
		{`iifname "br0" oifname "` + upl + `" ip daddr @private_bypass4 accept`},
		{
			`iifname "br0" oifname "` + upl + `" ip daddr @blocked_direct4 counter name pvm_drop_private drop`,
			`iifname "br0" oifname "` + upl + `" ip daddr @blocked_direct4 counter name "pvm_drop_private" drop`,
		},
		{`iifname "br0" oifname "` + upl + `" drop`},
	}
	if len(c.Exits) > 0 {
		alts := []string{fmt.Sprintf(`oifname { %s } masquerade`, quotedTunnels(c.Exits))}
		if len(c.Exits) == 1 {
			alts = append(alts, fmt.Sprintf(`oifname %q masquerade`, tunnelIfName(0)))
		}
		required = append(required, alts)
	}
	names := make([]string, 0, len(c.Exits))
	for name := range c.Exits {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		ifn := tunnelIfName(exitIndex(names, name))
		mss := tunnelMSS(c.Exits[name])
		required = append(required,
			[]string{fmt.Sprintf(`oifname %q tcp flags syn tcp option maxseg size set %d`, ifn, mss)},
			[]string{fmt.Sprintf(`iifname %q tcp flags syn tcp option maxseg size set %d`, ifn, mss)},
		)
	}
	for _, alts := range required {
		found := false
		for _, want := range alts {
			if strings.Contains(out, want) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("missing rule %q", alts[0])
		}
	}
	// Repairing the rule/route here keeps their drift from forcing a full
	// tunnel rebuild.
	if err := ensureFakeIPRoute(); err != nil {
		return fmt.Errorf("repair fake-ip route: %w", err)
	}
	return nil
}

// ensureFakeIPRoute installs the policy rule and local route that deliver
// marked fake-ip flows (tproxyed UDP, marked ICMP echo requests) to the
// relays on the gateway. `ip rule` already tolerates "File exists"; the
// route replace is idempotent.
func ensureFakeIPRoute() error {
	if err := ipRuleCmd("add", "fwmark", strconv.Itoa(fakeIPMark), "lookup", strconv.Itoa(fakeIPRouteTable), "pref", strconv.Itoa(fakeIPRulePref)); err != nil {
		return fmt.Errorf("fake-ip fwmark rule: %w", err)
	}
	if err := ipRoute("replace", "local", "default", "dev", "lo", "table", strconv.Itoa(fakeIPRouteTable)); err != nil {
		return fmt.Errorf("fake-ip local route: %w", err)
	}
	return nil
}

func os_WriteSysctl() error {
	if err := run("sysctl", "-w", "net.ipv4.ip_forward=1"); err != nil {
		return err
	}
	// Real-IP tunnel replies must pass source validation; bridge forwarding
	// remains restricted by the nft kill-switch.
	for _, key := range []string{
		"net.ipv4.conf.all.rp_filter=2",
		"net.ipv4.conf.default.rp_filter=2",
		"net.ipv4.conf.br0.rp_filter=2",
	} {
		if err := run("sysctl", "-w", key); err != nil {
			return err
		}
	}
	// the cluster is IPv4-only; v6 egress has no kill-switch coverage and
	// must not exist. cloud-init writes the same values persistently.
	return run("sysctl", "-w", "net.ipv6.conf.all.disable_ipv6=1")
}

// uplinkIface returns the interface owning the default route.
func uplinkIface() (string, error) {
	out, err := exec.Command("ip", "route", "show", "default").Output()
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(out))
	for i, f := range fields {
		if f == "dev" && i+1 < len(fields) {
			return fields[i+1], nil
		}
	}
	return "", fmt.Errorf("no default route in %q", out)
}

// reconcileLinks enslaves hot-plugged VM NICs into br0, detaches any uplink
// interface that was previously enslaved by mistake, and reports whether the
// active default-route uplink changed name since applyNetwork last ran.
func (a *Agent) reconcileLinks() bool {
	a.mu.Lock()
	upl, br := a.upl, a.br
	a.mu.Unlock()
	if br == "" {
		return false
	}
	liveUpl, _ := uplinkIfaceFn()
	if upl == "" && liveUpl == "" {
		return false
	}
	entries, err := listIfacesFn()
	if err != nil {
		return liveUpl != "" && upl != "" && liveUpl != upl
	}
	sort.Strings(entries)
	for _, ifname := range entries {
		if ifname == "lo" || ifname == br || strings.HasPrefix(ifname, "veth") || strings.HasPrefix(ifname, "docker") || strings.HasPrefix(ifname, "pvmwg") {
			continue
		}
		master, _ := ifaceMasterFn(ifname)
		if isProtectedUplink(ifname, upl, liveUpl) {
			if master == br {
				log.Printf("detach uplink %s from %s", ifname, br)
				if err := runLinkCmd("ip", "link", "set", ifname, "nomaster"); err != nil {
					log.Printf("detach uplink %s: %v", ifname, err)
				}
			}
			continue
		}
		if master == br {
			continue
		}
		log.Printf("enslave %s into %s", ifname, br)
		if err := runLinkCmd("ip", "link", "set", ifname, "master", br); err != nil {
			log.Printf("enslave %s: %v", ifname, err)
			continue
		}
		if err := runLinkCmd("ip", "link", "set", ifname, "up"); err != nil {
			log.Printf("link up %s: %v", ifname, err)
		}
	}
	return liveUpl != "" && upl != "" && liveUpl != upl
}

func isProtectedUplink(ifname, cachedUpl, liveUpl string) bool {
	if ifname == cachedUpl || (liveUpl != "" && ifname == liveUpl) {
		return true
	}
	if strings.EqualFold(ifaceMACFn(ifname), slirpDefaultMAC) {
		return true
	}
	if isRootBusNICFn(ifname) {
		return true
	}
	return ifaceHasIPv4Fn(ifname)
}

func ifaceMAC(ifname string) string {
	b, err := os.ReadFile("/sys/class/net/" + ifname + "/address")
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(string(b)))
}

func ifaceHasIPv4(ifname string) bool {
	ifi, err := net.InterfaceByName(ifname)
	if err != nil {
		return false
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		switch v := addr.(type) {
		case *net.IPNet:
			if v.IP != nil && v.IP.To4() != nil {
				return true
			}
		case *net.IPAddr:
			if v.IP != nil && v.IP.To4() != nil {
				return true
			}
		}
	}
	return false
}

// isRootBusNIC reports whether ifname sits directly on PCI root bus 0000:00
// (where QEMU places the boot SLIRP NIC) rather than behind a hotplug
// pcie-root-port bridge (0000:00:XX.Y/0000:BB:00.0).
func isRootBusNIC(ifname string) bool {
	target, err := filepath.EvalSymlinks("/sys/class/net/" + ifname + "/device")
	if err != nil {
		return false
	}
	return isRootBusPCIDevicePath(target)
}

func isRootBusPCIDevicePath(sysPath string) bool {
	var bdfs []string
	for _, seg := range strings.Split(filepath.ToSlash(sysPath), "/") {
		if isPCIBDF(seg) {
			bdfs = append(bdfs, seg)
		}
	}
	if len(bdfs) != 1 {
		return false
	}
	bdf := bdfs[0]
	bus := bdf[len(bdf)-7 : len(bdf)-5]
	return bus == "00"
}

func isPCIBDF(seg string) bool {
	n := len(seg)
	if n < 12 {
		return false
	}
	if seg[n-2] != '.' || seg[n-5] != ':' || seg[n-8] != ':' {
		return false
	}
	return isHex(seg[:n-8]) && isHex(seg[n-7:n-5]) && isHex(seg[n-4:n-2]) && isHex(seg[n-1:])
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func listIfaces() ([]string, error) {
	out, err := exec.Command("ls", "/sys/class/net").Output()
	if err != nil {
		return nil, err
	}
	var ifs []string
	for _, f := range strings.Fields(string(out)) {
		ifs = append(ifs, f)
	}
	return ifs, nil
}

func ifaceMaster(ifname string) (string, error) {
	out, err := exec.Command("readlink", "/sys/class/net/"+ifname+"/master").Output()
	if err != nil {
		return "", err
	}
	// readlink yields the full /sys/devices/... path; keep the basename
	parts := strings.Split(strings.TrimSpace(string(out)), "/")
	return parts[len(parts)-1], nil
}

func maskBits(cidr string) string {
	_, after, ok := strings.Cut(cidr, "/")
	if !ok {
		return "24"
	}
	return after
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return nil
}
