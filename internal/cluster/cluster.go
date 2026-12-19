package cluster

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/native"
	"github.com/huangzheng2016/pvm/internal/paths"
)

// rootPorts is a variable for tests.
var rootPorts = native.PCIRootPorts

const (
	GatewayVMNamePrefix = "pvm-gw"
	DefaultClusterID    = 1
	poolBasePerCluster  = 30000
	poolStride          = 1000
	PoolSize            = 100
	vmIPBase            = 10 // first VM is .10
)

type VMNet struct {
	Name string `json:"name"`
	MAC  string `json:"mac"`
	IP   string `json:"ip"`
}

type PortMap struct {
	VM        string `json:"vm"`
	VMIP      string `json:"vm_ip"`
	HostPort  int    `json:"host_port"` // user-facing, daemon host relay
	PoolPort  int    `json:"pool_port"` // gateway slirp hostfwd + DNAT
	GuestPort int    `json:"guest_port"`
	Proto     string `json:"proto"`
	// Transport is "stream" when carried over pvm.stream (no gateway PoolPort).
	Transport string `json:"transport,omitempty"`
}

type Cluster struct {
	ID       int               `json:"id"`
	CIDR     string            `json:"cidr"`
	GwIP     string            `json:"gw_ip"`
	Gateway  string            `json:"gateway"` // gateway VM name
	PoolBase int               `json:"pool_base"`
	PoolSize int               `json:"pool_size"`
	VMs      map[string]*VMNet `json:"vms"`
	Maps     []*PortMap        `json:"maps"`
	// Rules is the legacy flat routing rule set; RuleGroups holds named
	// ordered split-rule groups usable as --via targets. VMExits pins a
	// VM's default route to an exit, exit group, rule group, direct, or noexit.
	Rules      []rules.Rule            `json:"rules,omitempty"`
	RuleGroups map[string][]rules.Rule `json:"rule_groups,omitempty"`
	VMExits    map[string]string       `json:"vm_exits,omitempty"`
	// DefaultExit is the cluster-wide fallback route used when neither a
	// rule nor a per-VM exit matches ("" = direct).
	DefaultExit string `json:"default_exit,omitempty"`
	// Paused blocks external egress for a VM name, or "*" for the cluster,
	// while keeping SSH, mounts, cluster-local links and host port maps alive.
	Paused map[string]bool `json:"paused,omitempty"`
	// RequireCheck keeps a VM offline until the host daemon renews a 90s
	// verification lease from a passing `pvm check` report.
	RequireCheck map[string]bool `json:"require_check,omitempty"`
}

type Store struct {
	mu   sync.Mutex
	path string
	data *storeData
}

type storeData struct {
	Clusters map[int]*Cluster `json:"clusters"`
}

func LoadStore(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "clusters.json")}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		s.data = &storeData{Clusters: map[int]*Cluster{}}
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var d storeData
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	if d.Clusters == nil {
		d.Clusters = map[int]*Cluster{}
	}
	s.data = &d
	return s, nil
}

func (s *Store) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(s.path, data, 0o600)
}

func (s *Store) Ensure(id int) (*Cluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.data.Clusters[id]; ok {
		return c.deepCopy(), nil
	}
	if id < 1 || id > 254 {
		return nil, fmt.Errorf("cluster id %d out of range", id)
	}
	poolBase, err := freePoolWindow(poolBasePerCluster+(id-1)*poolStride, PoolSize)
	if err != nil {
		return nil, err
	}
	c := &Cluster{
		ID:       id,
		CIDR:     fmt.Sprintf("100.99.%d.0/24", id),
		GwIP:     fmt.Sprintf("100.99.%d.1", id),
		Gateway:  fmt.Sprintf("%s%d", GatewayVMNamePrefix, id),
		PoolBase: poolBase,
		PoolSize: PoolSize,
		VMs:      map[string]*VMNet{},
	}
	s.data.Clusters[id] = c
	return c.deepCopy(), s.saveCluster(id, nil)
}

// freePoolWindow finds a PoolSize-wide window of loopback ports that is
// currently bindable (tcp+udp), starting at preferred and striding by
// PoolSize. The gateway's slirp hostfwd binds the whole window, so
// colliding with another pvm environment's gateway must be detected
// here rather than at qemu start.
func freePoolWindow(preferred, size int) (int, error) {
	for base := preferred; base+size <= 65535; base += size {
		if poolWindowFree(base, size) {
			return base, nil
		}
	}
	return 0, fmt.Errorf("no free %d-wide host port window from %d", size, preferred)
}

func poolWindowFree(base, size int) bool {
	for p := base; p < base+size; p++ {
		addr := fmt.Sprintf("127.0.0.1:%d", p)
		tc, err := net.Listen("tcp", addr)
		if err != nil {
			return false
		}
		tc.Close()
		uc, err := net.ListenPacket("udp", addr)
		if err != nil {
			return false
		}
		uc.Close()
	}
	return true
}

// deepCopy returns an independent copy safe to read outside the store
// lock; mutations must go through Store methods.
func (c *Cluster) deepCopy() *Cluster {
	if c == nil {
		return nil
	}
	out := *c
	out.VMs = make(map[string]*VMNet, len(c.VMs))
	for k, v := range c.VMs {
		vv := *v
		out.VMs[k] = &vv
	}
	out.Maps = make([]*PortMap, len(c.Maps))
	for i, m := range c.Maps {
		mm := *m
		out.Maps[i] = &mm
	}
	out.Rules = append([]rules.Rule(nil), c.Rules...)
	if c.RuleGroups != nil {
		out.RuleGroups = make(map[string][]rules.Rule, len(c.RuleGroups))
		for k, v := range c.RuleGroups {
			out.RuleGroups[k] = append([]rules.Rule(nil), v...)
		}
	}
	out.VMExits = make(map[string]string, len(c.VMExits))
	for k, v := range c.VMExits {
		out.VMExits[k] = v
	}
	if c.Paused != nil {
		out.Paused = make(map[string]bool, len(c.Paused))
		for k, v := range c.Paused {
			out.Paused[k] = v
		}
	}
	if c.RequireCheck != nil {
		out.RequireCheck = make(map[string]bool, len(c.RequireCheck))
		for k, v := range c.RequireCheck {
			out.RequireCheck[k] = v
		}
	}
	return &out
}

func (s *Store) Get(id int) *Cluster {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Clusters[id].deepCopy()
}

func (s *Store) List() []*Cluster {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Cluster
	for _, c := range s.data.Clusters {
		out = append(out, c.deepCopy())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) LinksDir(id int) string {
	return filepath.Join(filepath.Dir(s.path), fmt.Sprint(id), "links")
}

func (s *Store) LinkSock(id int, vmName string) string {
	return paths.SocketEndpoint(filepath.Join(s.LinksDir(id), vmName+".sock"))
}

// RefreshLinkSock picks a new port for a VM's link when the stored one
// can no longer be bound; see paths.RefreshSocketEndpoint. The gateway
// listens on it, so call it only before the gateway starts.
func (s *Store) RefreshLinkSock(id int, vmName string) (bool, error) {
	return paths.RefreshSocketEndpoint(filepath.Join(s.LinksDir(id), vmName+".sock"))
}

// Dell's OUI hides QEMU's hypervisor vendor tell from guests reading
// their own NIC address.
func (s *Store) AddVM(id int, name string) (*VMNet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return nil, fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	if v, ok := c.VMs[name]; ok {
		out := *v
		return &out, nil
	}
	used := map[int]bool{}
	for _, v := range c.VMs {
		ip := net.ParseIP(v.IP).To4()
		if ip != nil {
			used[int(ip[3])] = true
		}
	}
	var last int
	// one slot per gateway hotplug root port
	slots := rootPorts()
	ipMax := vmIPBase + slots - 1
	for last = vmIPBase; last <= ipMax; last++ {
		if !used[last] {
			break
		}
	}
	if last > ipMax {
		if slots < 64 {
			return nil, fmt.Errorf("cluster %d is full: its gateway has %d root ports, as many as this host's hypervisor allows a VM", id, slots)
		}
		return nil, fmt.Errorf("cluster %d out of IPs", id)
	}
	vn := &VMNet{
		Name: name,
		IP:   fmt.Sprintf("100.99.%d.%d", c.ID, last),
		MAC:  fmt.Sprintf("10:65:30:%02x:%02x:%02x", c.ID, last>>8, last&0xff),
	}
	c.VMs[name] = vn
	out := *vn
	return &out, s.saveCluster(id, previous)
}

func (s *Store) RemoveVM(id int, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return nil
	}
	previous := c.deepCopy()
	delete(c.VMs, name)
	delete(c.VMExits, name)
	var maps []*PortMap
	for _, m := range c.Maps {
		if m.VM != name {
			maps = append(maps, m)
		}
	}
	c.Maps = maps
	return s.saveCluster(id, previous)
}

func (s *Store) AddMap(id int, vmName, vmIP string, hostPort, guestPort int, proto string) (*PortMap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return nil, fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	if proto == "" {
		proto = "tcp"
	}
	if proto != "tcp" && proto != "udp" {
		return nil, fmt.Errorf("proto must be tcp|udp")
	}
	poolUsed := map[int]bool{}
	for _, m := range c.Maps {
		poolUsed[m.PoolPort] = true
		if m.HostPort == hostPort && m.Proto == proto {
			return nil, fmt.Errorf("host port %d/%s already mapped", hostPort, proto)
		}
	}
	var pool int
	for pool = c.PoolBase; pool < c.PoolBase+c.PoolSize; pool++ {
		if !poolUsed[pool] {
			break
		}
	}
	if pool >= c.PoolBase+c.PoolSize {
		return nil, fmt.Errorf("cluster %d port pool exhausted", id)
	}
	m := &PortMap{VM: vmName, VMIP: vmIP, HostPort: hostPort, PoolPort: pool, GuestPort: guestPort, Proto: proto}
	c.Maps = append(c.Maps, m)
	out := *m
	return &out, s.saveCluster(id, previous)
}

// AddStreamMap records a TCP port map carried over pvm.stream, which uses no
// gateway PoolPort or slirp socket.
func (s *Store) AddStreamMap(id int, vmName, vmIP string, hostPort, guestPort int) (*PortMap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return nil, fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	for _, m := range c.Maps {
		if m.HostPort == hostPort && m.Proto == "tcp" {
			return nil, fmt.Errorf("host port %d/tcp already mapped", hostPort)
		}
	}
	m := &PortMap{VM: vmName, VMIP: vmIP, HostPort: hostPort, GuestPort: guestPort, Proto: "tcp", Transport: "stream"}
	c.Maps = append(c.Maps, m)
	out := *m
	return &out, s.saveCluster(id, previous)
}

func (s *Store) SetMaps(id int, maps []*PortMap) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return fmt.Errorf("cluster %d does not exist", id)
	}
	previous := c.deepCopy()
	c.Maps = make([]*PortMap, len(maps))
	for i, m := range maps {
		mm := *m
		c.Maps[i] = &mm
	}
	return s.saveCluster(id, previous)
}

func (s *Store) RemoveMap(id int, hostPort int, proto string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.Clusters[id]
	if c == nil {
		return false, nil
	}
	previous := c.deepCopy()
	removed := false
	var maps []*PortMap
	for _, m := range c.Maps {
		if m.HostPort == hostPort && m.Proto == proto {
			removed = true
			continue
		}
		maps = append(maps, m)
	}
	c.Maps = maps
	return removed, s.saveCluster(id, previous)
}

func (s *Store) saveCluster(id int, previous *Cluster) error {
	if err := s.save(); err != nil {
		if previous == nil {
			delete(s.data.Clusters, id)
		} else {
			s.data.Clusters[id] = previous
		}
		return err
	}
	return nil
}
