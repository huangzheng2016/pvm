// Package hostnet selects the host's physical IPv4 egress interface (avoiding
// TUN/VPN/bridge loopbacks) and binds outbound sockets to it.
package hostnet

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Interface struct {
	Name  string
	Index int
	IPv4  string
}

var virtualIfaceRE = regexp.MustCompile(`^(?:utun|bridge|vmen|vmenet|vmnet|tap|tun|wg|pvm|lima|awdl|llw|p2p|gif|stf|anpi|ap|veth|docker|br-|tailscale)[0-9a-zA-Z_.-]*$`)

func IsVirtual(name string) bool {
	return name == "lo" || name == "lo0" || virtualIfaceRE.MatchString(name)
}

var (
	cacheMu  sync.Mutex
	cached   *Interface
	cachedAt time.Time
)

// SelectPhysical returns the preferred physical IPv4 interface, cached for
// 30s so per-dial checks stay cheap; a cached interface is still checked to
// be up with a usable IPv4 before it is returned. Returns nil when none is
// available or PVM_NO_BIND_IF=1 is set.
func SelectPhysical() *Interface {
	if os.Getenv("PVM_NO_BIND_IF") == "1" {
		return nil
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if time.Since(cachedAt) < 30*time.Second {
		if cached == nil {
			return nil
		}
		if ni, ip, ok := liveInterfaceIPv4(cached.Name); ok {
			cached.Index = ni.Index
			cached.IPv4 = ip
			return cached
		}
	}
	ifc, err := selectPhysical()
	if err != nil || ifc == nil {
		cached = nil
		cachedAt = time.Now()
		return nil
	}
	if ni, ip, ok := liveInterfaceIPv4(ifc.Name); ok {
		ifc.Index = ni.Index
		ifc.IPv4 = ip
	} else if ni, err := net.InterfaceByName(ifc.Name); err == nil {
		ifc.Index = ni.Index
	}
	cached = ifc
	cachedAt = time.Now()
	return cached
}

// BindDialer pins d to the selected physical interface when one is available.
func BindDialer(d *net.Dialer) {
	if d == nil {
		return
	}
	ifc := SelectPhysical()
	if ifc == nil || ifc.Index <= 0 {
		return
	}
	d.Control = bindControl(ifc.Name, ifc.Index)
}

// skipBindForAddress leaves loopback, private (VPN/LAN) and link-local
// traffic on the host's own routing table instead of forcing it out a
// physical NIC.
func skipBindForAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified())
}

func liveInterfaceIPv4(name string) (*net.Interface, string, bool) {
	ni, err := net.InterfaceByName(name)
	if err != nil || ni.Flags&net.FlagUp == 0 {
		return nil, "", false
	}
	addrs, err := ni.Addrs()
	if err != nil {
		return nil, "", false
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok {
			if ip := ipn.IP.To4(); ip != nil && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() && !ip.IsUnspecified() {
				return ni, ip.String(), true
			}
		}
	}
	return nil, "", false
}

func hasNonLinkLocalIPv6(name string) bool {
	ni, err := net.InterfaceByName(name)
	if err != nil {
		return false
	}
	addrs, err := ni.Addrs()
	return err == nil && anyNonLinkLocalIPv6(addrs)
}

func anyNonLinkLocalIPv6(addrs []net.Addr) bool {
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipn.IP
		if ip.To4() == nil && ip.To16() != nil && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() && !ip.IsUnspecified() {
			return true
		}
	}
	return false
}

type defaultRoute struct {
	dev    string
	metric int
}

// parseDefaultRoutes reads /proc/net/route and returns the up (RTF_UP)
// default routes ordered by metric, lowest first.
func parseDefaultRoutes(routes string) []defaultRoute {
	var out []defaultRoute
	for _, line := range strings.Split(routes, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[0] == "Iface" || f[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 32)
		if err != nil || flags&0x1 == 0 {
			continue
		}
		metric := 0
		if len(f) >= 7 {
			if m, err := strconv.Atoi(f[6]); err == nil {
				metric = m
			}
		}
		out = append(out, defaultRoute{dev: f[0], metric: metric})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].metric < out[j].metric })
	return out
}

func hasPhysicalDevice(sysClassNet, dev string, depth int) bool {
	if depth > 8 || IsVirtual(dev) {
		return false
	}
	base := filepath.Join(sysClassNet, dev)
	if _, err := os.Stat(filepath.Join(base, "device")); err == nil {
		return true
	}
	matches, _ := filepath.Glob(filepath.Join(base, "lower_*"))
	for _, m := range matches {
		if real, err := filepath.EvalSymlinks(m); err == nil {
			if hasPhysicalDevice(sysClassNet, filepath.Base(real), depth+1) {
				return true
			}
		}
	}
	return false
}

// selectLinuxPhysical prefers the lowest-metric up default route on a
// physical NIC; when a VPN/tunnel owns the default route, it falls back to
// another physical NIC with a default route or operstate up.
func selectLinuxPhysical(routes, sysClassNet string) (*Interface, error) {
	defaults := parseDefaultRoutes(routes)
	isPhysical := func(dev string) bool {
		return dev != "" && !IsVirtual(dev) && hasPhysicalDevice(sysClassNet, dev, 0)
	}
	for _, r := range defaults {
		if isPhysical(r.dev) {
			return &Interface{Name: r.dev}, nil
		}
	}
	entries, _ := os.ReadDir(sysClassNet)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		dev := e.Name()
		if !isPhysical(dev) {
			continue
		}
		state, _ := os.ReadFile(filepath.Join(sysClassNet, dev, "operstate"))
		if strings.TrimSpace(string(state)) == "up" {
			return &Interface{Name: dev}, nil
		}
	}
	if len(defaults) > 0 {
		return nil, fmt.Errorf("default route interface %q is not a physical device", defaults[0].dev)
	}
	return nil, fmt.Errorf("no physical interface with a default route or operstate up")
}
