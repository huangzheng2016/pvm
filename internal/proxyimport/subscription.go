package proxyimport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/huangzheng2016/pvm/internal/netutil"
)

// A subscription link carries the provider's token, so it appears in no
// error, log or output: they name its host at most.

const maxConfig = 8 << 20

// userAgent asks providers for the Clash format, which keeps every node
// type, without naming pvm.
const userAgent = "clash.meta"

var subscriptionClient = &http.Client{
	Timeout:   time.Minute,
	Transport: &http.Transport{DialContext: dialPublicSubscription, Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("redirected away from https")
		}
		return nil
	},
}

// dialPublicSubscription resolves the subscription host itself and dials a
// verified public IP, so neither a crafted link, a redirect nor DNS
// rebinding can make the host query loopback, LAN or metadata endpoints.
func dialPublicSubscription(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if isLocalServer(host) {
		return nil, errors.New("subscription host is a private or reserved address")
	}
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var public []net.IP
	for _, ip := range ips {
		if ip.To4() != nil {
			if netutil.IsBlockedEgressIP(ip) {
				continue
			}
		} else if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsPrivate() {
			continue
		}
		public = append(public, ip)
	}
	if len(public) == 0 {
		return nil, errors.New("subscription host resolves only to private or reserved addresses")
	}
	var lastErr error
	for _, ip := range public {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// CheckLink refuses what is not one https link and returns its host, the
// one part of it pvm shows.
func CheckLink(link string) (string, error) {
	bad := errors.New("the subscription link must be one https:// link")
	if link == "" || len(link) > 4096 || strings.ContainsFunc(link, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", bad
	}
	// the parse error quotes the link
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", bad
	}
	return u.Hostname(), nil
}

// Download fetches a subscription from this host, so the provider sees
// the host's address.
func Download(ctx context.Context, link string) ([]byte, error) {
	host, err := CheckLink(link)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error {
		// url.Error quotes the link
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("download the subscription from %s: %v", host, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, fail(err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := subscriptionClient.Do(req)
	if err != nil {
		return nil, fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download the subscription from %s: the server answered %s", host, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxConfig+1))
	if err != nil {
		return nil, fail(err)
	}
	if len(raw) > maxConfig {
		return nil, fmt.Errorf("the subscription from %s exceeds 8 MiB", host)
	}
	return raw, nil
}

// Names lists the nodes of src in order.
func (src *Source) Names() []string {
	names := make([]string, 0, len(src.Proxies))
	for _, p := range src.Proxies {
		names = append(names, p["name"].(string))
	}
	return names
}

// Refresh merges a new download of a subscription into the nodes an exit
// has. oldKept are the nodes old holds that had already left the
// subscription. The nodes of hops (the exit's chain) that left it stay
// with their old settings, so the exit keeps its identity until the user
// picks others; kept names them. added and removed compare the
// subscription's own nodes.
func Refresh(old *Source, oldKept []string, fresh *Source, hops []string) (merged *Source, added, removed, kept []string) {
	was := map[string]bool{}
	for _, n := range old.Names() {
		was[n] = true
	}
	for _, n := range oldKept {
		delete(was, n)
	}
	now := map[string]bool{}
	for _, n := range fresh.Names() {
		now[n] = true
		if !was[n] {
			added = append(added, n)
		}
	}
	for _, n := range old.Names() {
		if was[n] && !now[n] {
			removed = append(removed, n)
		}
	}
	merged = &Source{Name: fresh.Name, Proxies: append([]map[string]any{}, fresh.Proxies...), Skipped: fresh.Skipped}
	for _, p := range old.Proxies {
		n := p["name"].(string)
		if !now[n] && slices.Contains(hops, n) && !slices.Contains(kept, n) {
			merged.Proxies = append(merged.Proxies, p)
			kept = append(kept, n)
		}
	}
	return merged, added, removed, kept
}

// Drop takes the named nodes out of src.
func (src *Source) Drop(names []string) {
	var keep []map[string]any
	for _, p := range src.Proxies {
		if !slices.Contains(names, p["name"].(string)) {
			keep = append(keep, p)
		}
	}
	src.Proxies = keep
}
