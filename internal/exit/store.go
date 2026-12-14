package exit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/netcheck"
)

var nameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,31}$`)

// ValidName reports whether name is safe to use as an exit identifier
// (it becomes a filename under the exits dir).
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Route targets that name no exit. RouteDirect sends a VM's traffic out
// through the host; RouteNoExit cuts off its external egress, through the
// host and every exit alike; RouteDefault (pvm route <vm> --via default)
// drops the VM's own route so it follows the cluster default.
const (
	RouteDirect  = "direct"
	RouteNoExit  = "noexit"
	RouteDefault = "default"
)

// Reserved reports whether name is a route target, which no exit may use.
func Reserved(name string) bool {
	return name == RouteDirect || name == RouteNoExit || name == RouteDefault
}

// ReservedNameNote says what an exit saved before its name became a route
// target means now, and the way out. Such an exit is never renamed for
// the user: its routes, files and server peer all carry the name.
func ReservedNameNote(name string) string {
	return fmt.Sprintf("exit %s has a name pvm reserves for routes: --via %s no longer selects it, and VMs routed to it have no external network; add it again under another name, move the VMs to it, then remove this one (pvm exit rm %s)", name, name, name)
}

func entryPath(dir, name string) string {
	return filepath.Join(dir, name+".json")
}

const (
	ProviderWARP   = "warp"
	ProviderMihomo = "mihomo"
)

type MihomoSpec struct {
	Selected string   `json:"selected"`
	Chain    []string `json:"chain,omitempty"`
	Port     int      `json:"port"`
	// File is the config file the nodes came from, when they came from one.
	File         string              `json:"file,omitempty"`
	Subscription *MihomoSubscription `json:"subscription,omitempty"`
}

// Hops are the nodes traffic passes, the exit node last.
func (m *MihomoSpec) Hops() []string {
	if len(m.Chain) > 0 {
		return m.Chain
	}
	return []string{m.Selected}
}

// MihomoSubscription is what pvm keeps of a subscription besides its
// link, which holds the provider's token and is stored on its own.
type MihomoSubscription struct {
	Host string `json:"host"`
	// Every is how often the daemon downloads it again; a key of
	// UpdateIntervals.
	Every string `json:"every"`
	// UpdatedAt is the last download, Error why it failed, "" when it
	// worked.
	UpdatedAt time.Time `json:"updated_at"`
	Error     string    `json:"error,omitempty"`
	// Added and Removed are the nodes the last update brought and took.
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
	// Kept are hops that left the subscription: the exit keeps using
	// them, with their old settings, until the user picks others.
	Kept []string `json:"kept,omitempty"`
}

// UpdateIntervals are the choices of `pvm exit set --update-every`.
var UpdateIntervals = map[string]time.Duration{
	"off": 0,
	"6h":  6 * time.Hour,
	"12h": 12 * time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
}

// DefaultUpdateInterval is how often a new subscription is updated.
const DefaultUpdateInterval = "24h"

// UpdateDue reports whether the daemon downloads the subscription again
// at now. A failed download is retried within the hour.
func (s *MihomoSubscription) UpdateDue(now time.Time) bool {
	next := s.NextUpdate()
	return !next.IsZero() && !now.Before(next)
}

// NextUpdate is when the daemon next downloads the subscription, zero when
// it is updated only by hand. The daemon looks every 10 minutes and only
// while the gateway runs, so the download comes at that time or a little
// after it.
func (s *MihomoSubscription) NextUpdate() time.Time {
	every := UpdateIntervals[s.Every]
	if every == 0 {
		return time.Time{}
	}
	if s.Error != "" {
		every = min(every, time.Hour)
	}
	return s.UpdatedAt.Add(every)
}

type WARPAccount struct {
	DeviceID string `json:"device_id"`
	Token    string `json:"token"`
	License  string `json:"license,omitempty"`
	IPv6     string `json:"ipv6,omitempty"`
}

type Entry struct {
	Name         string       `json:"name"`
	Provider     string       `json:"provider,omitempty"`
	Server       string       `json:"server"` // control plane host:port
	Token        string       `json:"token"`
	Transport    string       `json:"transport"` // udp | tcp
	Fingerprint  string       `json:"fingerprint"`
	WGPrivateKey string       `json:"wg_private_key"`
	WGPublicKey  string       `json:"wg_public_key"`
	ServerPubKey string       `json:"server_pubkey"`
	TunnelIP     string       `json:"tunnel_ip"`
	ServerIP     string       `json:"server_ip,omitempty"` // tunnel-side .1 (speed/ping target)
	MTU          int          `json:"mtu"`
	Endpoint     string       `json:"endpoint"` // wireguard data-plane host:port
	WARP         *WARPAccount `json:"warp,omitempty"`
	Mihomo       *MihomoSpec  `json:"mihomo,omitempty"`
	// Region profile: applied to VMs routed via this exit so their
	// environment matches the exit's geography. TZ is the manual
	// override (exit set --tz); AutoTZ, used when TZ is empty, is the
	// zone of the exit's public IP once a VM routed through it, and the
	// exit server's own zone before that.
	TZ     string               `json:"tz,omitempty"`
	AutoTZ string               `json:"auto_tz,omitempty"`
	Locale string               `json:"locale,omitempty"`
	Policy *netcheck.ExitPolicy `json:"policy,omitempty"`
	// SSH and SSHOpts reach the exit's VPS, as pvm exit deploy or
	// pvm exit invite --ssh last did, so that invites can be made there.
	SSH       string    `json:"ssh,omitempty"`
	SSHOpts   []string  `json:"ssh_opts,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func (e *Entry) IsWARP() bool   { return e.Provider == ProviderWARP }
func (e *Entry) IsMihomo() bool { return e.Provider == ProviderMihomo }

// SaveEntry persists an entry (0600).
func SaveEntry(dir string, e *Entry) error {
	if !ValidName(e.Name) {
		return fmt.Errorf("invalid exit name %q", e.Name)
	}
	if Reserved(e.Name) {
		return fmt.Errorf("exit name %q is reserved for routes; choose another name", e.Name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(entryPath(dir, e.Name), b, 0o600)
}

func LoadEntry(dir, name string) (*Entry, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("invalid exit name %q", name)
	}
	b, err := os.ReadFile(entryPath(dir, name))
	if err != nil {
		return nil, err
	}
	var e Entry
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, fmt.Errorf("parse entry %s: %w", name, err)
	}
	return &e, nil
}

func ListEntries(dir string) ([]*Entry, error) {
	fis, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Entry
	for _, fi := range fis {
		if filepath.Ext(fi.Name()) != ".json" {
			continue
		}
		e, err := LoadEntry(dir, fi.Name()[:len(fi.Name())-5])
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func RemoveEntry(dir, name string) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid exit name %q", name)
	}
	err := os.Remove(entryPath(dir, name))
	if os.IsNotExist(err) {
		return fmt.Errorf("exit %q not found", name)
	}
	return err
}
