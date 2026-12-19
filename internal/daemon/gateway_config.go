package daemon

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/netcheck"
)

func gatewayDNSUpstream(goos string) string {
	if upstream := strings.TrimSpace(os.Getenv("PVM_DNS_UPSTREAM")); upstream != "" {
		return upstream
	}
	if goos == "windows" {
		return "tcp://1.1.1.1:53"
	}
	return "10.0.2.3"
}

func gatewayConfigFromCluster(s *Server, cl *cluster.Cluster) []byte {
	type vmEntry struct {
		Name string `json:"name"`
		MAC  string `json:"mac"`
		IP   string `json:"ip"`
	}
	type mapEntry struct {
		HostPort  int    `json:"host_port"`
		VMIP      string `json:"vm_ip"`
		GuestPort int    `json:"guest_port"`
		Proto     string `json:"proto"`
	}
	type exitDef struct {
		Provider     string               `json:"provider,omitempty"`
		Server       string               `json:"server"`
		Token        string               `json:"token"`
		Transport    string               `json:"transport"`
		Fingerprint  string               `json:"fingerprint"`
		WGPrivateKey string               `json:"wg_private_key,omitempty"`
		ServerPubKey string               `json:"server_pubkey,omitempty"`
		TunnelIP     string               `json:"tunnel_ip,omitempty"`
		MTU          int                  `json:"mtu,omitempty"`
		Endpoint     string               `json:"endpoint,omitempty"`
		DNS          string               `json:"dns,omitempty"`
		MihomoPort   int                  `json:"mihomo_port,omitempty"`
		Policy       *netcheck.ExitPolicy `json:"policy,omitempty"`
	}
	doc := struct {
		CIDR         string                  `json:"cidr"`
		GwIP         string                  `json:"gw_ip"`
		DNSUpstream  string                  `json:"dns_upstream"`
		VMs          []vmEntry               `json:"vms"`
		Maps         []mapEntry              `json:"maps"`
		Rules        []rules.Rule            `json:"rules,omitempty"`
		RuleGroups   map[string][]rules.Rule `json:"rule_groups,omitempty"`
		ExitGroups   map[string][]string     `json:"exit_groups,omitempty"`
		VMExits      map[string]string       `json:"vm_exits,omitempty"`
		DefaultExit  string                  `json:"default_exit,omitempty"`
		Paused       map[string]bool         `json:"paused,omitempty"`
		RequireCheck map[string]bool         `json:"require_check,omitempty"`
		Exits        map[string]exitDef      `json:"exits,omitempty"`
		PoolBase     int                     `json:"pool_base,omitempty"`
		PoolSize     int                     `json:"pool_size,omitempty"`
	}{
		CIDR: cl.CIDR, GwIP: cl.GwIP, DNSUpstream: gatewayDNSUpstream(runtime.GOOS),
		Rules: cl.Rules, RuleGroups: cl.RuleGroups, VMExits: cl.VMExits, DefaultExit: cl.DefaultExit, Paused: cl.Paused, RequireCheck: cl.RequireCheck,
		PoolBase: cl.PoolBase, PoolSize: cl.PoolSize,
	}
	allGroups := map[string][]string{}
	if gs, err := exit.LoadGroups(s.P.ExitGroupsFile()); err == nil {
		for _, g := range gs {
			allGroups[g.Name] = append([]string(nil), g.Members...)
		}
	}
	for _, v := range cl.VMs {
		doc.VMs = append(doc.VMs, vmEntry{Name: v.Name, MAC: v.MAC, IP: v.IP})
	}
	for _, m := range cl.Maps {
		if m.Transport == "stream" {
			continue
		}
		doc.Maps = append(doc.Maps, mapEntry{HostPort: m.PoolPort, VMIP: m.VMIP, GuestPort: m.GuestPort, Proto: m.Proto})
	}
	refExits, refGroups := referencedExitsAndGroups(cl, allGroups)
	if len(refGroups) > 0 {
		doc.ExitGroups = refGroups
	}
	for name := range refExits {
		e, err := exit.LoadEntry(filepath.Join(s.P.Home, "exits"), name)
		if err != nil {
			continue // Unregistered exits stay absent so their flows fail closed.
		}
		if doc.Exits == nil {
			doc.Exits = map[string]exitDef{}
		}
		def := exitDef{Server: e.Server, Token: e.Token, Transport: e.Transport, Fingerprint: e.Fingerprint, Policy: e.Policy}
		if e.IsWARP() {
			def.Provider = e.Provider
			def.WGPrivateKey = e.WGPrivateKey
			def.ServerPubKey = e.ServerPubKey
			def.TunnelIP = e.TunnelIP
			def.MTU = e.MTU
			def.Endpoint = e.Endpoint
			def.DNS = "1.1.1.1"
		} else if e.IsMihomo() && e.Mihomo != nil {
			def.Provider = e.Provider
			def.MihomoPort = e.Mihomo.Port
		}
		doc.Exits[name] = def
	}
	doc.Paused = egressPausedWithGroups(cl, doc.Exits, doc.ExitGroups, doc.RuleGroups)
	data, _ := json.MarshalIndent(doc, "", "  ")
	return data
}

// egressPaused adds to the paused VMs every VM whose route has no exit to
// carry it: noexit, or an exit that is not registered. The gateway would
// otherwise route such a VM by the cluster default, through another
// exit; paused, it loses external egress through the host and every
// exit, and its names do not resolve.
func egressPaused[T any](cl *cluster.Cluster, exits map[string]T) map[string]bool {
	return egressPausedWithGroups(cl, exits, nil, cl.RuleGroups)
}

func egressPausedWithGroups[T any](cl *cluster.Cluster, exits map[string]T, exitGroups map[string][]string, ruleGroups map[string][]rules.Rule) map[string]bool {
	var out map[string]bool
	pause := func(name string) {
		if out == nil {
			out = maps.Clone(cl.Paused)
			if out == nil {
				out = map[string]bool{}
			}
		}
		out[name] = true
	}
	hasLiveMember := func(members []string) bool {
		for _, m := range members {
			if _, ok := exits[m]; ok {
				return true
			}
		}
		return false
	}
	for _, v := range cl.VMs {
		via, own := cl.VMExits[v.Name]
		if !own {
			via = cl.DefaultExit
		}
		if via == "" || via == exit.RouteDirect {
			continue
		}
		if via == exit.RouteNoExit {
			pause(v.Name)
			continue
		}
		if _, isRG := ruleGroups[via]; isRG {
			continue
		}
		if members, isEG := exitGroups[via]; isEG {
			if !hasLiveMember(members) {
				pause(v.Name)
			}
			continue
		}
		if _, ok := exits[via]; !ok {
			pause(v.Name)
		}
	}
	if out == nil {
		return cl.Paused
	}
	return out
}

// referencedExits are the exits a VM route, the cluster default or a proxy
// rule uses. Only these reach the gateway, so unrelated credentials stay
// off it.
func referencedExits(cl *cluster.Cluster) map[string]bool {
	want, _ := referencedExitsAndGroups(cl, nil)
	return want
}

func referencedExitsAndGroups(cl *cluster.Cluster, allGroups map[string][]string) (map[string]bool, map[string][]string) {
	want := map[string]bool{}
	wantGroups := map[string][]string{}
	addTarget := func(target string) {
		if target == "" || exit.Reserved(target) {
			return
		}
		if _, isRG := cl.RuleGroups[target]; isRG {
			return
		}
		if members, isEG := allGroups[target]; isEG {
			wantGroups[target] = append([]string(nil), members...)
			for _, m := range members {
				if m != "" && !exit.Reserved(m) {
					want[m] = true
				}
			}
			return
		}
		want[target] = true
	}
	for _, target := range cl.VMExits {
		addTarget(target)
	}
	addTarget(cl.DefaultExit)
	for _, r := range cl.Rules {
		if r.Action == rules.Proxy {
			addTarget(r.Exit)
		}
	}
	for _, rs := range cl.RuleGroups {
		for _, r := range rs {
			if r.Action == rules.Proxy {
				addTarget(r.Exit)
			}
		}
	}
	return want, wantGroups
}
