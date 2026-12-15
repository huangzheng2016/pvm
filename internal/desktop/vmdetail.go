package desktop

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/qemu"
)

// The parts of a VM's page beyond its row: its snapshot, port maps and
// mounts.

var (
	mapWords   = []string{"ls", "rm"}
	mountWords = []string{"ls", "rm"}
)

// Disk is how much of its disk a VM's guest uses, in MiB.
type Disk struct {
	UsedMB  int64 `json:"used_mb"`
	TotalMB int64 `json:"total_mb"`
}

// Disk reads the use of a running VM's root file system in the guest.
func (a *App) Disk(name string) (Disk, error) {
	if err := a.native(); err != nil {
		return Disk{}, err
	}
	if err := checkVM(name); err != nil {
		return Disk{}, err
	}
	out, err := a.daemon.Exec(name, []string{"df", "-B1M", "--output=used,size", "/"})
	if err != nil {
		return Disk{}, err
	}
	// a header line, then the numbers
	lines := strings.Split(strings.TrimSpace(out), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(lines) != 2 || len(f) != 2 {
		return Disk{}, fmt.Errorf("unexpected df output %q", out)
	}
	used, err1 := strconv.ParseInt(f[0], 10, 64)
	total, err2 := strconv.ParseInt(f[1], 10, 64)
	if err1 != nil || err2 != nil {
		return Disk{}, fmt.Errorf("unexpected df output %q", out)
	}
	return Disk{UsedMB: used, TotalMB: total}, nil
}

// Snapshot is the VM's RAM snapshot. A VM has at most one; `pvm start`
// restores it.
type Snapshot struct {
	Exists bool `json:"exists"`
	CPUs   int  `json:"cpus"`
	MemMB  int  `json:"mem_mb"`
	// CreatedAt is RFC 3339.
	CreatedAt string `json:"created_at"`
	// Consumed: the VM was started from it since; the next start boots.
	Consumed bool `json:"consumed"`
	// Build is the QEMU build that wrote it, which alone can restore it.
	Build string `json:"build"`
}

func (a *App) Snapshot(name string) (Snapshot, error) {
	if err := a.native(); err != nil {
		return Snapshot{}, err
	}
	if err := checkVM(name); err != nil {
		return Snapshot{}, err
	}
	m, err := qemu.LoadManifest(a.p.VMDir(name))
	if errors.Is(err, qemu.ErrNoSnapshot) {
		return Snapshot{}, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Exists: true, CPUs: m.CPUs, MemMB: m.MemMB, CreatedAt: m.CreatedAt.UTC().Format(time.RFC3339), Consumed: m.Consumed}
	if m.QEMUBuild != nil {
		s.Build = m.QEMUBuild.ID
	}
	return s, nil
}

// SaveSnapshot runs `pvm snapshot create`, which stops the VM once its
// RAM is written; the page says so before it asks.
func (a *App) SaveSnapshot(name string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, fmt.Errorf("a snapshot of %s stops it; that was not confirmed", name)
	}
	return a.runTask("Save a snapshot of "+name, one("snapshot", "create", name)), nil
}

func (a *App) RemoveSnapshot(name string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVM(name); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, fmt.Errorf("removing the snapshot of %s was not confirmed", name)
	}
	return a.runTask("Remove the snapshot of "+name, one("snapshot", "rm", name)), nil
}

// PortMap forwards a port of the host's loopback to a port of the VM.
type PortMap struct {
	HostPort  int    `json:"host_port"`
	GuestPort int    `json:"guest_port"`
	Proto     string `json:"proto"` // tcp or udp
}

func (a *App) Ports(name string) ([]PortMap, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	var maps []struct {
		VM        string `json:"vm"`
		HostPort  int    `json:"host_port"`
		GuestPort int    `json:"guest_port"`
		Proto     string `json:"proto"`
	}
	if err := a.daemon.Get("/v1/maps", &maps); err != nil {
		return nil, err
	}
	list := []PortMap{}
	for _, m := range maps {
		if m.VM == name {
			list = append(list, PortMap{HostPort: m.HostPort, GuestPort: m.GuestPort, Proto: m.Proto})
		}
	}
	return list, nil
}

func checkPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d is not between 1 and 65535", port)
	}
	return nil
}

func protoFlag(udp bool) []string {
	if udp {
		return []string{"--udp"}
	}
	return nil
}

func (a *App) MapPort(name string, hostPort, guestPort int, udp bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(name, "map", mapWords); err != nil {
		return Task{}, err
	}
	if err := errors.Join(checkPort(hostPort), checkPort(guestPort)); err != nil {
		return Task{}, err
	}
	argv := append([]string{"map", name, strconv.Itoa(hostPort) + ":" + strconv.Itoa(guestPort)}, protoFlag(udp)...)
	return a.runTask(fmt.Sprintf("Map port %d to %s", hostPort, name), one(argv...)), nil
}

// UnmapPort takes the host port: it is unique on the host, whatever VM
// it reaches.
func (a *App) UnmapPort(hostPort int, udp bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkPort(hostPort); err != nil {
		return Task{}, err
	}
	argv := append([]string{"map", "rm", strconv.Itoa(hostPort)}, protoFlag(udp)...)
	return a.runTask(fmt.Sprintf("Remove the map of port %d", hostPort), one(argv...)), nil
}

// Mount is a host folder shared into a running VM.
type Mount struct {
	Host     string `json:"host"`
	Guest    string `json:"guest"`
	ReadOnly bool   `json:"read_only"`
}

func (a *App) Mounts(name string) ([]Mount, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	if err := checkVM(name); err != nil {
		return nil, err
	}
	var mounts []Mount
	if err := a.daemon.Get("/v1/vms/"+url.PathEscape(name)+"/mounts", &mounts); err != nil {
		return nil, err
	}
	if mounts == nil {
		mounts = []Mount{}
	}
	return mounts, nil
}

func checkGuestPath(p string) error {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, ":\n") {
		return fmt.Errorf("%q is not an absolute path in the vm", p)
	}
	return nil
}

// AddMount shares a host folder into a running VM. The CLI refuses
// folders that hold keys or credentials; the app never overrides that.
func (a *App) AddMount(name, host, guest string, readOnly bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(name, "mount", mountWords); err != nil {
		return Task{}, err
	}
	if host == "" {
		return Task{}, errors.New("no host folder given")
	}
	if err := checkGuestPath(guest); err != nil {
		return Task{}, err
	}
	argv := []string{"mount", name}
	if readOnly {
		argv = append(argv, "--read-only")
	}
	argv = append(argv, host+":"+guest)
	return a.runTask("Mount a folder in "+name, one(argv...)), nil
}

func (a *App) RemoveMount(name, guest string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(name, "mount", mountWords); err != nil {
		return Task{}, err
	}
	if err := checkGuestPath(guest); err != nil {
		return Task{}, err
	}
	return a.runTask("Unmount "+guest+" in "+name, one("mount", "rm", name, guest)), nil
}
