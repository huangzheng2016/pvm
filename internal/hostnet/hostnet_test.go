package hostnet

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestVirtualIfaceFilter(t *testing.T) {
	for _, v := range []string{"utun0", "utun8", "bridge0", "vmnet1", "tap0", "tun0", "wg0", "awdl0", "llw0", "docker0", "veth123", "tailscale0", "lo0"} {
		if !IsVirtual(v) {
			t.Errorf("%s should be virtual", v)
		}
	}
	for _, p := range []string{"en0", "en3", "eth0", "enp0s3", "wlan0"} {
		if IsVirtual(p) {
			t.Errorf("%s should not be virtual", p)
		}
	}
}

func TestSkipBindForAddress(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1:22", "[::1]:22",
		"10.0.0.8:443", "172.16.5.4:22", "192.168.1.20:8443", "[fd12::1]:443",
		"169.254.1.1:80", "[fe80::1]:80", "0.0.0.0:80",
	} {
		if !skipBindForAddress(addr) {
			t.Errorf("%s should skip physical binding", addr)
		}
	}
	for _, addr := range []string{
		"1.1.1.1:443", "203.0.113.10:22", "[2606:4700:4700::1111]:443", "vps.example.com:22",
	} {
		if skipBindForAddress(addr) {
			t.Errorf("%s should bind to physical interface", addr)
		}
	}
}

func TestAnyNonLinkLocalIPv6(t *testing.T) {
	ipnet := func(s string) *net.IPNet {
		ip, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		n.IP = ip
		return n
	}
	for _, s := range []string{"fe80::1/64", "::1/128", "::ffff:192.0.2.1/128", "192.0.2.1/24"} {
		if anyNonLinkLocalIPv6([]net.Addr{ipnet(s)}) {
			t.Errorf("%s must not count as usable interface IPv6", s)
		}
	}
	for _, s := range []string{"2001:db8::1/64", "2606:4700::1/64", "fd00::5/64"} {
		if !anyNonLinkLocalIPv6([]net.Addr{ipnet("fe80::1/64"), ipnet(s)}) {
			t.Errorf("%s should count as non-link-local IPv6", s)
		}
	}
}

func TestParseDefaultRoutes(t *testing.T) {
	routes := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
wg0	00000000	00000000	0003	0	0	10	00000000	0	0	0
eth0	00000000	0101A8C0	0003	0	0	600	00000000	0	0	0
eth0	0101A8C0	00000000	0001	0	0	600	00FFFFFF	0	0	0
tun0	00000000	00000000	0002	0	0	0	00000000	0	0	0
wlan0	00000000	0101A8C0	0001	0	0	100	00000000	0	0	0
`
	got := parseDefaultRoutes(routes)
	want := []defaultRoute{{dev: "wg0", metric: 10}, {dev: "wlan0", metric: 100}, {dev: "eth0", metric: 600}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseDefaultRoutes = %+v, want %+v", got, want)
	}
}

func TestSelectLinuxPhysical(t *testing.T) {
	sys := t.TempDir()
	mk := func(dev, state string, physical bool) {
		base := filepath.Join(sys, dev)
		if err := os.MkdirAll(base, 0o755); err != nil {
			t.Fatal(err)
		}
		if physical {
			if err := os.MkdirAll(filepath.Join(base, "device"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(base, "operstate"), []byte(state+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("eth0", "up", true)
	mk("wlan0", "down", true)
	mk("wg0", "up", false)
	mk("tun0", "up", false)

	routes := "Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT\n" +
		"eth0 00000000 00000000 0003 0 0 600 00000000 0 0 0\n" +
		"tun0 00000000 00000000 0002 0 0 0 00000000 0 0 0\n"
	if ifc, err := selectLinuxPhysical(routes, sys); err != nil || ifc == nil || ifc.Name != "eth0" {
		t.Fatalf("down default route must be ignored: %+v %v", ifc, err)
	}

	routes += "wlan0 00000000 00000000 0003 0 0 100 00000000 0 0 0\n"
	if ifc, err := selectLinuxPhysical(routes, sys); err != nil || ifc == nil || ifc.Name != "wlan0" {
		t.Fatalf("lowest metric physical default route should win: %+v %v", ifc, err)
	}

	vpnDefault := "Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT\n" +
		"wg0 00000000 00000000 0003 0 0 0 00000000 0 0 0\n"
	if ifc, err := selectLinuxPhysical(vpnDefault, sys); err != nil || ifc == nil || ifc.Name != "eth0" {
		t.Fatalf("VPN default route must fall back to operstate=up physical NIC: %+v %v", ifc, err)
	}

	os.WriteFile(filepath.Join(sys, "eth0", "operstate"), []byte("down\n"), 0o644)
	if ifc, err := selectLinuxPhysical(vpnDefault, sys); err == nil || ifc != nil {
		t.Fatalf("no usable physical NIC must fail: %+v %v", ifc, err)
	}
}

func TestSelectPhysicalCacheValidation(t *testing.T) {
	cacheMu.Lock()
	oldCached, oldAt := cached, cachedAt
	cacheMu.Unlock()
	t.Cleanup(func() {
		cacheMu.Lock()
		cached, cachedAt = oldCached, oldAt
		cacheMu.Unlock()
	})

	cacheMu.Lock()
	cached, cachedAt = &Interface{Name: "pvm-missing-iface0", Index: 99}, time.Now()
	cacheMu.Unlock()
	got := SelectPhysical()
	if got != nil && got.Name == "pvm-missing-iface0" {
		t.Fatal("stale missing interface returned from cache")
	}

	t.Setenv("PVM_NO_BIND_IF", "1")
	if got := SelectPhysical(); got != nil {
		t.Fatalf("PVM_NO_BIND_IF=1 returned %+v", got)
	}
}

func TestSelectPhysicalOnHost(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("container/CI linux hosts may only have virtual NICs")
	}
	ifc := SelectPhysical()
	if ifc == nil {
		t.Skip("no physical interface on this host")
	}
	if IsVirtual(ifc.Name) || ifc.Index <= 0 {
		t.Fatalf("unexpected physical interface: %+v", ifc)
	}
}
