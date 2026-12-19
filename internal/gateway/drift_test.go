package gateway

import (
	"errors"
	"strings"
	"testing"
)

func stubIPRoute(t *testing.T) *ipRuleLog {
	t.Helper()
	orig := ipRoute
	log := &ipRuleLog{}
	ipRoute = log.record
	origUpl := uplinkIfaceFn
	uplinkIfaceFn = func() (string, error) { return "enp0s1", nil }
	t.Cleanup(func() {
		ipRoute = orig
		uplinkIfaceFn = origUpl
	})
	return log
}

func TestEnsureTunnelRoute(t *testing.T) {
	log := stubIPRule(t)
	routeLog := stubIPRoute(t)
	m := newExitManager()
	if err := m.ensureTunnelRoute(&exitTunnel{idx: 0, server: "203.0.113.1"}); err != nil {
		t.Fatal(err)
	}
	if !routeLog.has("replace", "default", "dev", "pvmwg0", "table", "100") {
		t.Fatalf("missing default route repair: %v", routeLog.calls)
	}
	if !log.has("add", "fwmark", "153", "lookup", "100", "pref", "100") {
		t.Fatalf("missing fwmark repair: %v", log.calls)
	}
	if !log.has("add", "to", "203.0.113.1/32", "iif lo", "fwmark 0", "lookup", "main", "pref", "40") {
		t.Fatalf("missing endpoint bypass repair: %v", log.calls)
	}
}

func TestEnsureFakeIPRoute(t *testing.T) {
	ruleLog := stubIPRule(t)
	routeLog := stubIPRoute(t)
	if err := ensureFakeIPRoute(); err != nil {
		t.Fatal(err)
	}
	if !ruleLog.has("add", "fwmark", "80", "lookup", "80", "pref", "20") {
		t.Fatalf("missing fwmark rule: %v", ruleLog.calls)
	}
	if !routeLog.has("replace", "local", "default", "dev", "lo", "table", "80") {
		t.Fatalf("missing local route: %v", routeLog.calls)
	}
}

func TestCheckNFT(t *testing.T) {
	cfg := &Config{
		CIDR: "192.168.1.0/24", GwIP: "192.168.1.1",
		Exits: map[string]ExitDef{"my-exit": {Server: "127.0.0.1:1"}},
	}
	expected := RenderNFT(cfg, "enp0s1", "br0", nil, nil)
	orig := nftListTable
	t.Cleanup(func() { nftListTable = orig })
	stubIPRule(t)
	stubIPRoute(t)
	a := &Agent{upl: "enp0s1"}
	nftListTable = func() (string, error) { return expected, nil }
	if err := a.checkNFT(cfg); err != nil {
		t.Fatal(err)
	}
	// nft normalizes output: single-element oifname sets are flattened and
	// marks are zero-padded. Neither may read as drift.
	nftListTable = func() (string, error) {
		out := strings.Replace(expected, `oifname { "pvmwg0" } masquerade`, `oifname "pvmwg0" masquerade`, 1)
		out = strings.ReplaceAll(out, "meta mark set 0x50", "meta mark set 0x00000050")
		out = strings.ReplaceAll(out, "meta mark != 0x51", "meta mark != 0x00000051")
		return out, nil
	}
	if err := a.checkNFT(cfg); err != nil {
		t.Fatalf("normalized nft output read as drift: %v", err)
	}
	// nft quotes named counter identifiers in `nft list` output; that must
	// not read as drift and reset packet counters every 10s.
	nftListTable = func() (string, error) {
		return strings.ReplaceAll(expected, `counter name pvm_drop_private`, `counter name "pvm_drop_private"`), nil
	}
	if err := a.checkNFT(cfg); err != nil {
		t.Fatalf("quoted named counter read as drift: %v", err)
	}
	nftListTable = func() (string, error) {
		return strings.Replace(expected, "tproxy ip to 192.168.1.1:7894", "tproxy ip to 192.168.1.1:9999", 1), nil
	}
	if err := a.checkNFT(cfg); err == nil || !strings.Contains(err.Error(), "missing rule") {
		t.Fatalf("changed UDP tproxy rule was not detected: %v", err)
	}
	nftListTable = func() (string, error) {
		return strings.Replace(expected, " meta mark set 0x50", "", 1), nil
	}
	if err := a.checkNFT(cfg); err == nil || !strings.Contains(err.Error(), "missing rule") {
		t.Fatalf("missing tproxy mark was not detected: %v", err)
	}
	nftListTable = func() (string, error) {
		return strings.Replace(expected, "icmp type echo-request meta mark set 0x50", "icmp type echo-request", 1), nil
	}
	if err := a.checkNFT(cfg); err == nil || !strings.Contains(err.Error(), "missing rule") {
		t.Fatalf("missing ICMP mark was not detected: %v", err)
	}
	nftListTable = func() (string, error) {
		return strings.Replace(expected, "icmp type echo-reply meta mark != 0x51 drop", "icmp type echo-reply drop", 1), nil
	}
	if err := a.checkNFT(cfg); err == nil || !strings.Contains(err.Error(), "missing rule") {
		t.Fatalf("changed echo-reply drop was not detected: %v", err)
	}
	nftListTable = func() (string, error) {
		return strings.Replace(expected, `oifname { "pvmwg0" } masquerade`, "", 1), nil
	}
	if err := a.checkNFT(cfg); err == nil {
		t.Fatal("missing tunnel NAT rule was not detected")
	}
}

func TestCheckNFTMultipleExits(t *testing.T) {
	cfg := &Config{
		CIDR: "192.168.1.0/24", GwIP: "192.168.1.1",
		Exits: map[string]ExitDef{
			"exit-a": {Server: "127.0.0.1:1"},
			"exit-b": {Server: "127.0.0.1:2"},
		},
	}
	expected := RenderNFT(cfg, "enp0s1", "br0", nil, nil)
	orig := nftListTable
	t.Cleanup(func() { nftListTable = orig })
	stubIPRule(t)
	stubIPRoute(t)
	a := &Agent{upl: "enp0s1"}
	nftListTable = func() (string, error) { return expected, nil }
	if err := a.checkNFT(cfg); err != nil {
		t.Fatal(err)
	}
	nftListTable = func() (string, error) {
		return strings.Replace(expected, `"pvmwg0", `, "", 1), nil
	}
	if err := a.checkNFT(cfg); err == nil {
		t.Fatal("missing tunnel in a multi-exit NAT rule was not detected")
	}
}

func TestMarkedRelayCannotFallBackToUplink(t *testing.T) {
	cfg := &Config{CIDR: "203.0.113.0/24", GwIP: "203.0.113.1"}
	rendered := RenderNFT(cfg, "enp0s1", "br0", nil, nil)
	want := `oifname "enp0s1" meta mark >= 0x99 drop`
	if !strings.Contains(rendered, want) {
		t.Fatal("missing marked-output kill-switch with no configured exits")
	}
	orig := nftListTable
	t.Cleanup(func() { nftListTable = orig })
	stubIPRule(t)
	stubIPRoute(t)
	a := &Agent{upl: "enp0s1"}
	nftListTable = func() (string, error) { return strings.Replace(rendered, want, "", 1), nil }
	if err := a.checkNFT(cfg); err == nil {
		t.Fatal("missing output kill-switch was not detected")
	}
	nftListTable = func() (string, error) {
		return strings.Replace(rendered, "meta mark >= 0x99", "meta mark >= 0x00000099", 1), nil
	}
	if err := a.checkNFT(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestCheckNFTDetectsUplinkRename(t *testing.T) {
	cfg := &Config{CIDR: "203.0.113.0/24", GwIP: "203.0.113.1"}
	rendered := RenderNFT(cfg, "enp0s5", "br0", nil, nil)
	origNFT := nftListTable
	t.Cleanup(func() { nftListTable = origNFT })
	stubIPRule(t)
	stubIPRoute(t)
	uplinkIfaceFn = func() (string, error) { return "enp0s4", nil }
	nftListTable = func() (string, error) { return rendered, nil }
	a := &Agent{upl: "enp0s5"}
	err := a.checkNFT(cfg)
	if err == nil || !strings.Contains(err.Error(), "uplink changed from enp0s5 to enp0s4") {
		t.Fatalf("expected uplink rename drift error, got %v", err)
	}
	// When no default route exists (e.g. isolated netns test or transient
	// DHCP renewal), checkNFT falls back to the cached uplink name.
	uplinkIfaceFn = func() (string, error) { return "", errors.New("no default route") }
	if err := a.checkNFT(cfg); err != nil {
		t.Fatalf("expected cached uplink fallback when no default route exists, got %v", err)
	}
}

func TestIsRootBusPCIDevicePath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/sys/devices/pci0000:00/0000:00:05.0/virtio3", true},
		{"/sys/devices/pci0000:00/0000:00:04.0/virtio2", true},
		{"/sys/devices/pci0000:00/0000:00:08.0/0000:01:00.0/virtio5", false},
		{"/sys/devices/pci0000:00/0000:00:09.1/0000:0a:00.0/virtio8", false},
		{"/sys/devices/virtual/net/veth0", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := isRootBusPCIDevicePath(tc.path); got != tc.want {
			t.Errorf("isRootBusPCIDevicePath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestReconcileLinksProtectsAndDetachesRenamedUplink(t *testing.T) {
	origUpl := uplinkIfaceFn
	origList := listIfacesFn
	origMaster := ifaceMasterFn
	origMAC := ifaceMACFn
	origIPv4 := ifaceHasIPv4Fn
	origRoot := isRootBusNICFn
	origRun := runLinkCmd
	t.Cleanup(func() {
		uplinkIfaceFn = origUpl
		listIfacesFn = origList
		ifaceMasterFn = origMaster
		ifaceMACFn = origMAC
		ifaceHasIPv4Fn = origIPv4
		isRootBusNICFn = origRoot
		runLinkCmd = origRun
	})

	cases := []struct {
		name       string
		liveUpl    string
		mac        string
		rootBus    bool
		hasIPv4    bool
		enp0s4Mast string
		wantChange bool
		wantDetach bool
	}{
		{
			name:       "live default route renamed enp0s5 to enp0s4",
			liveUpl:    "enp0s4",
			wantChange: true,
		},
		{
			name:       "transient route loss protected by slirp MAC",
			liveUpl:    "",
			mac:        slirpDefaultMAC,
			wantChange: false,
		},
		{
			name:       "transient route loss protected by root bus PCI",
			liveUpl:    "",
			rootBus:    true,
			wantChange: false,
		},
		{
			name:       "transient route loss protected by IPv4 address",
			liveUpl:    "",
			hasIPv4:    true,
			wantChange: false,
		},
		{
			name:       "detaches uplink previously enslaved in br0",
			liveUpl:    "enp0s4",
			enp0s4Mast: "br0",
			wantChange: true,
			wantDetach: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cmds []string
			uplinkIfaceFn = func() (string, error) { return tc.liveUpl, nil }
			listIfacesFn = func() ([]string, error) { return []string{"lo", "br0", "enp0s4", "enp1s0"}, nil }
			ifaceMasterFn = func(ifname string) (string, error) {
				if ifname == "enp0s4" {
					return tc.enp0s4Mast, nil
				}
				return "", nil
			}
			ifaceMACFn = func(ifname string) string {
				if ifname == "enp0s4" {
					return tc.mac
				}
				return "52:54:00:12:34:57"
			}
			isRootBusNICFn = func(ifname string) bool {
				return ifname == "enp0s4" && tc.rootBus
			}
			ifaceHasIPv4Fn = func(ifname string) bool {
				return ifname == "enp0s4" && tc.hasIPv4
			}
			runLinkCmd = func(name string, args ...string) error {
				cmds = append(cmds, name+" "+strings.Join(args, " "))
				return nil
			}

			a := &Agent{upl: "enp0s5", br: "br0"}
			changed := a.reconcileLinks()
			if changed != tc.wantChange {
				t.Fatalf("reconcileLinks() = %v, want %v", changed, tc.wantChange)
			}
			joined := strings.Join(cmds, "\n")
			if strings.Contains(joined, "enp0s4 master br0") {
				t.Fatalf("uplink enp0s4 was enslaved into br0:\n%s", joined)
			}
			if !strings.Contains(joined, "ip link set enp1s0 master br0") {
				t.Fatalf("cluster link enp1s0 was not enslaved:\n%s", joined)
			}
			if tc.wantDetach && !strings.Contains(joined, "ip link set enp0s4 nomaster") {
				t.Fatalf("enslaved uplink enp0s4 was not detached:\n%s", joined)
			}
		})
	}
}
