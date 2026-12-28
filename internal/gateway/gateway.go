package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	gwpolicy "github.com/huangzheng2016/pvm/internal/gw/policy"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
)

// fakeProxyPort receives the fake-ip TCP flows REDIRECTed by nft.
const fakeProxyPort = 7893

type VMEntry struct {
	Name string `json:"name"`
	MAC  string `json:"mac"`
	IP   string `json:"ip"`
}

type MapEntry struct {
	HostPort  int    `json:"host_port"` // pool port on the gateway uplink
	VMIP      string `json:"vm_ip"`
	GuestPort int    `json:"guest_port"`
	Proto     string `json:"proto"` // tcp | udp
}

type Config struct {
	CIDR        string     `json:"cidr"`         // e.g. 100.99.1.0/24
	GwIP        string     `json:"gw_ip"`        // e.g. 100.99.1.1
	DNSUpstream string     `json:"dns_upstream"` // slirp address or tcp://resolver:port
	VMs         []VMEntry  `json:"vms"`
	Maps        []MapEntry `json:"maps"`
	// PoolBase and PoolSize give the cluster's map pool ports. Packets to a
	// pool port without a map are dropped before conntrack.
	PoolBase   int                     `json:"pool_base,omitempty"`
	PoolSize   int                     `json:"pool_size,omitempty"`
	Rules      []rules.Rule            `json:"rules,omitempty"`       // legacy routing rules
	RuleGroups map[string][]rules.Rule `json:"rule_groups,omitempty"` // named split-rule groups
	ExitGroups map[string][]string     `json:"exit_groups,omitempty"` // named ordered failover exit groups
	VMExits    map[string]string       `json:"vm_exits,omitempty"`    // vm name -> target; ""/absent = direct
	// DefaultExit is the cluster-wide fallback when neither a rule nor a
	// per-VM route matches ("" or absent = direct).
	DefaultExit string `json:"default_exit,omitempty"`
	// Exits carries the connection defs for every exit referenced by
	// Rules or VMExits (keyed by exit name).
	Exits        map[string]ExitDef `json:"exits,omitempty"`
	Paused       map[string]bool    `json:"paused,omitempty"`
	RequireCheck map[string]bool    `json:"require_check,omitempty"`
}

func routingConfigEqual(a, b *Config) bool {
	if a == nil || b == nil {
		return false
	}
	return a.CIDR == b.CIDR &&
		a.GwIP == b.GwIP &&
		a.DNSUpstream == b.DNSUpstream &&
		a.DefaultExit == b.DefaultExit &&
		slices.Equal(a.VMs, b.VMs) &&
		slices.Equal(a.Rules, b.Rules) &&
		maps.EqualFunc(a.RuleGroups, b.RuleGroups, slices.Equal[[]rules.Rule]) &&
		maps.EqualFunc(a.ExitGroups, b.ExitGroups, slices.Equal[[]string]) &&
		maps.Equal(a.VMExits, b.VMExits) &&
		maps.Equal(a.Paused, b.Paused) &&
		maps.EqualFunc(a.Exits, b.Exits, sameExitPeer)
}

type Agent struct {
	configPath string

	mu        sync.Mutex
	cfg       *Config
	upl       string // uplink interface name, e.g. enp0s1
	br        string
	exits     *exitManager
	admission admissionState
	stop      chan struct{}
}

func New(configPath string) *Agent {
	a := &Agent{configPath: configPath, br: "br0", exits: newExitManager(), stop: make(chan struct{})}
	// learned bypass IPs are inserted into the nft set immediately;
	// evicted ones (rule flip or TTL) are removed the same way; full
	// table rebuilds re-include the survivors via BypassList.
	a.exits.onBypass = func(cidr string) {
		if out, err := exec.Command("nft", "add", "element", "inet", "pvm", "bypass4", "{", cidr, "}").CombinedOutput(); err != nil {
			log.Printf("nft bypass4 add %s: %v (%s)", cidr, err, strings.TrimSpace(string(out)))
		}
	}
	a.exits.onEvict = func(cidr string) {
		if out, err := exec.Command("nft", "delete", "element", "inet", "pvm", "bypass4", "{", cidr, "}").CombinedOutput(); err != nil {
			log.Printf("nft bypass4 del %s: %v (%s)", cidr, err, strings.TrimSpace(string(out)))
		}
	}
	a.exits.onPrivateBypass = func(cidr string) {
		if out, err := exec.Command("nft", "add", "element", "inet", "pvm", "private_bypass4", "{", cidr, "}").CombinedOutput(); err != nil {
			log.Printf("nft private_bypass4 add %s: %v (%s)", cidr, err, strings.TrimSpace(string(out)))
		}
	}
	a.exits.onTunnelServer = addExitServer
	a.exits.onPrivateEvict = func(cidr string) {
		if out, err := exec.Command("nft", "delete", "element", "inet", "pvm", "private_bypass4", "{", cidr, "}").CombinedOutput(); err != nil {
			log.Printf("nft private_bypass4 del %s: %v (%s)", cidr, err, strings.TrimSpace(string(out)))
		}
	}
	return a
}

func (a *Agent) loadConfig() (*Config, error) {
	return LoadConfig(a.configPath)
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (a *Agent) Run() error {
	var (
		dhcpSrv       *DHCPServer
		fdns          *fakeDNS
		fproxy        *fakeProxy
		fudp          *fakeUDP
		ficmp         *fakeICMP
		lastCfg       []byte
		lastReconcile time.Time
		pol           *gwpolicy.Engine
	)
	defer func() {
		if dhcpSrv != nil {
			dhcpSrv.Close()
		}
		if fdns != nil {
			fdns.Close()
		}
		if fproxy != nil {
			fproxy.Close()
		}
		if fudp != nil {
			fudp.Close()
		}
		if ficmp != nil {
			ficmp.Close()
		}
		a.exits.CloseAll()
	}()
	for {
		select {
		case <-a.stop:
			return nil
		default:
		}
		raw, err := os.ReadFile(a.configPath)
		if err != nil {
			log.Printf("config: %v (retrying)", err)
			if a.waitStopped(3 * time.Second) {
				return nil
			}
			continue
		}
		if string(raw) != string(lastCfg) {
			var c Config
			if err := json.Unmarshal(raw, &c); err != nil {
				log.Printf("config invalid: %v", err)
				if a.waitStopped(3 * time.Second) {
					return nil
				}
				continue
			}
			a.mu.Lock()
			a.cfg = &c
			a.mu.Unlock()

			var prevCfg Config
			hasPrev := len(lastCfg) > 0 && json.Unmarshal(lastCfg, &prevCfg) == nil
			routingUnchanged := hasPrev && routingConfigEqual(&prevCfg, &c)

			// Only a fully applied generation is marked: any failed step
			// keeps lastCfg stale so the next tick retries instead of
			// running a partially applied config forever.
			applyErr := false
			firstErr := ""
			fail := func(step string, err error) {
				if err != nil {
					log.Printf("%s: %v", step, err)
					if !applyErr {
						firstErr = fmt.Sprintf("%s: %v", step, err)
					}
					applyErr = true
				}
			}
			fail("apply network", a.applyNetwork(&c))
			if dhcpSrv == nil {
				dhcpSrv = NewDHCPServer(a.macIPMap(), a.br)
				if err := dhcpSrv.Start(); err != nil {
					fail("dhcp", err)
					dhcpSrv = nil
				}
			} else if !routingUnchanged {
				dhcpSrv.UpdateMap(a.macIPMap())
			}
			if fdns == nil && c.DNSUpstream != "" {
				f, err := newFakeDNS(c.DNSUpstream, func(domain string, ips []string, allowPrivate bool) {
					for _, ip := range ips {
						a.exits.AddBypassIP(domain, ip, allowPrivate)
					}
				})
				if err != nil {
					fail("fake dns init", err)
				} else if err := f.Start(c.GwIP); err != nil {
					fail("fake dns listen", err)
					f.Close()
				} else {
					fdns = f
					fdns.RunDumpLoop("/run/pvm/fakeip.json", 3*time.Second)
					routingUnchanged = false
				}
			}
			if fdns != nil && fproxy == nil {
				p := newFakeProxy(nil, c.DNSUpstream, a.vmNameByIP)
				if err := p.Start(c.GwIP, fakeProxyPort); err != nil {
					fail("fake proxy listen", err)
				} else {
					fproxy = p
					routingUnchanged = false
				}
			}
			if fdns != nil && fudp == nil {
				p := newFakeUDP(nil, c.DNSUpstream, a.vmNameByIP)
				if err := p.Start(c.GwIP, fakeUDPPort); err != nil {
					fail("fake udp listen", err)
				} else {
					fudp = p
					routingUnchanged = false
				}
			}
			if fdns != nil && ficmp == nil {
				p := newFakeICMP(nil, c.DNSUpstream, a.vmNameByIP)
				if err := p.Start(c.GwIP); err != nil {
					fail("fake icmp listen", err)
				} else {
					ficmp = p
					routingUnchanged = false
				}
			}
			if fdns != nil && !routingUnchanged {
				fail("rules", fdns.SetRules(c.Rules))
				// a rule that flipped direct -> proxy must not keep its
				// previously learned bypass IPs.
				a.exits.ReconcileLearned(fdns.Rules())
				pol = gwpolicy.New(fdns.Rules(), fdns.Pool())
				if len(c.RuleGroups) > 0 {
					compiled := make(map[string]*rules.Engine, len(c.RuleGroups))
					for gName, rs := range c.RuleGroups {
						eng, err := rules.NewGroupEngine(rs, rules.DefaultInternal())
						if err != nil {
							fail("rule group "+gName, err)
							continue
						}
						compiled[gName] = eng
					}
					pol.SetRuleGroups(compiled)
				}
				for name, exit := range c.VMExits {
					pol.SetVMExit(name, exit)
				}
				pol.SetDefaultExit(c.DefaultExit)
				pol.SetPaused(c.Paused)
				pol.SetUnverified(a.admission.unverifiedVMs(&c))
				// DNS follows the same policy as the relays: unmatched
				// names resolve through the source VM's effective exit.
				fdns.SetExitHooks(pol, a.vmNameByIP, a.exits.MarkForExit, a.exits.DomainConnectAddr, a.exits.TunnelDNSAddr)
				if fproxy != nil {
					fproxy.SetPolicy(pol)
					fproxy.SetExitHooks(a.exits.MarkForExit, a.exits.DomainConnectAddr, a.exits.TunnelDNSAddr)
					fproxy.SetMihomoHook(a.exits.MihomoPortFor)
				}
				if fudp != nil {
					fudp.SetPolicy(pol)
					fudp.SetExitHooks(a.exits.MarkForExit, a.exits.DomainConnectAddr, a.exits.TunnelDNSAddr)
				}
				if ficmp != nil {
					ficmp.SetPolicy(pol)
					ficmp.SetExitHooks(a.exits.MarkForExit, a.exits.DomainConnectAddr, a.exits.TunnelDNSAddr)
				}
			}
			if !routingUnchanged {
				a.syncExits(&c)
				writeExitGroupStatus(a.exits.GroupActiveSnapshot())
			}
			if !applyErr {
				lastCfg = raw
				lastReconcile = time.Now()
			}
			if err := writeApplied(raw, firstErr); err != nil {
				log.Printf("config applied receipt: %v", err)
			}
		}
		if len(lastCfg) > 0 && time.Since(lastReconcile) >= watchdogPeriod {
			var c Config
			if err := json.Unmarshal(lastCfg, &c); err != nil {
				log.Printf("config drift decode: %v", err)
				lastReconcile = time.Now()
			} else {
				a.syncExits(&c)
				mihomoChanged := a.exits.probeMihomo()
				policyChanged := a.exits.checkExitPolicies(&c, a.stop, func() bool {
					cur, rerr := os.ReadFile(a.configPath)
					return rerr == nil && string(cur) != string(lastCfg)
				})
				groupChanged := a.exits.ReconcileGroups(time.Now())
				if groupChanged {
					a.syncExits(&c)
				}
				writeExitGroupStatus(a.exits.GroupActiveSnapshot())
				if policyChanged || mihomoChanged || groupChanged {
					if fproxy != nil {
						fproxy.SetExitHooks(a.exits.MarkForExit, a.exits.DomainConnectAddr, a.exits.TunnelDNSAddr)
					}
					if fudp != nil {
						fudp.SetExitHooks(a.exits.MarkForExit, a.exits.DomainConnectAddr, a.exits.TunnelDNSAddr)
					}
					if ficmp != nil {
						ficmp.SetExitHooks(a.exits.MarkForExit, a.exits.DomainConnectAddr, a.exits.TunnelDNSAddr)
					}
				}
				if err := a.checkNFT(&c); err != nil {
					log.Printf("network drift: %v; reapplying", err)
					if err := a.applyNetwork(&c); err != nil {
						log.Printf("apply network after drift: %v", err)
					} else {
						lastReconcile = time.Now()
					}
				} else {
					lastReconcile = time.Now()
				}
			}
		}
		if len(lastCfg) > 0 {
			var c Config
			if json.Unmarshal(lastCfg, &c) == nil && a.admission.reconcile(&c) && pol != nil {
				// A lease expired or was granted: nft covers forwarded
				// traffic, the relays must drop a blocked VM's live flows.
				pol.SetUnverified(a.admission.unverifiedVMs(&c))
				if fproxy != nil {
					fproxy.SetPolicy(pol)
				}
				if fudp != nil {
					fudp.SetPolicy(pol)
				}
				if ficmp != nil {
					ficmp.SetPolicy(pol)
				}
			}
		}
		if a.reconcileLinks() && len(lastCfg) > 0 {
			var c Config
			if err := json.Unmarshal(lastCfg, &c); err == nil {
				log.Printf("uplink interface changed; reapplying network")
				if err := a.applyNetwork(&c); err != nil {
					log.Printf("apply network after uplink change: %v", err)
				} else {
					lastReconcile = time.Now()
				}
			}
		}
		a.exits.SweepLearned(time.Now())
		select {
		case <-a.stop:
			return nil
		case <-time.After(2 * time.Second):
		}
	}
}

// AppliedPath is where the agent records the digest of the last config it
// processed and, when a step failed, the first error. The daemon waits for
// it so a pushed change counts as done only once the gateway enforces it.
const AppliedPath = "/run/pvm/gateway.applied"

// Applied is the receipt in AppliedPath.
type Applied struct {
	SHA256 string `json:"sha256"`
	Error  string `json:"error,omitempty"`
}

func writeApplied(raw []byte, applyErr string) error {
	sum := sha256.Sum256(raw)
	data, err := json.Marshal(Applied{SHA256: hex.EncodeToString(sum[:]), Error: applyErr})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(AppliedPath), 0o700); err != nil {
		return err
	}
	return fsutil.AtomicWrite(AppliedPath, data, 0o600)
}

func (a *Agent) syncExits(c *Config) {
	vmIPs := map[string]string{}
	for _, v := range c.VMs {
		vmIPs[v.Name] = v.IP
	}
	var proxiedCIDRs, directCIDRs []string
	for _, r := range c.Rules {
		if r.Type != rules.CIDR {
			continue
		}
		if r.Action == rules.Proxy && r.Exit != "" {
			proxiedCIDRs = append(proxiedCIDRs, r.Pattern+"@"+r.Exit)
		} else {
			directCIDRs = append(directCIDRs, r.Pattern)
		}
	}
	a.exits.SyncWithGroups(c.Exits, c.ExitGroups, c.RuleGroups, c.VMExits, vmIPs, proxiedCIDRs, directCIDRs, c.CIDR, c.DefaultExit)
}

// vmNameByIP maps a cluster source IP back to the VM name from config.
func (a *Agent) vmNameByIP(ip net.IP) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil {
		return ""
	}
	want := ip.String()
	for _, v := range a.cfg.VMs {
		if v.IP == want {
			return v.Name
		}
	}
	return ""
}

func (a *Agent) macIPMap() map[string]VMEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]VMEntry{}
	if a.cfg != nil {
		for _, v := range a.cfg.VMs {
			out[v.MAC] = v
		}
	}
	return out
}

func (a *Agent) waitStopped(delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-a.stop:
		return true
	case <-timer.C:
		return false
	}
}
