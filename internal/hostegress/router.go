// Package hostegress routes host-side HTTP and TCP connections (such as QEMU
// downloads, cloud image fetches, fail-closed golden image baking, and plugin
// syncing) through a selected PVM exit, exit group, or split-rule group.
package hostegress

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/mihomo"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/proxyimport"
	"github.com/huangzheng2016/pvm/internal/tunnel"
)

const DefaultProbeURL = "https://www.gstatic.com/generate_204"

// DialFunc dials a TCP address through an egress target.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// ResolveVia resolves "" and "default" to the configured cluster default exit
// (or "direct" when no cluster or default exit is set).
func ResolveVia(p *paths.Paths, via string) string {
	via = strings.TrimSpace(via)
	if via != "" && via != exit.RouteDefault {
		return via
	}
	if p == nil {
		return exit.RouteDirect
	}
	if cs, err := cluster.LoadStore(p.Clusters); err == nil {
		if cl := cs.Get(cluster.DefaultClusterID); cl != nil && cl.DefaultExit != "" {
			return cl.DefaultExit
		}
	}
	return exit.RouteDirect
}

// ExitsDir returns the exits directory under p.
func ExitsDir(p *paths.Paths) string {
	return filepath.Join(p.Home, "exits")
}

// LoadRouteGroups reads named split-rule groups from clusters.json.
func LoadRouteGroups(p *paths.Paths) (map[string][]rules.Rule, error) {
	if p == nil {
		return map[string][]rules.Rule{}, nil
	}
	cs, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		return nil, err
	}
	cl := cs.Get(cluster.DefaultClusterID)
	if cl == nil || cl.RuleGroups == nil {
		return map[string][]rules.Rule{}, nil
	}
	out := make(map[string][]rules.Rule, len(cl.RuleGroups))
	for k, v := range cl.RuleGroups {
		out[k] = append([]rules.Rule(nil), v...)
	}
	return out, nil
}

type closerDialer struct {
	dial  DialFunc
	close func()
}

// Router dials outbound TCP connections according to a PVM route target:
// "direct", "noexit", an Exit, an ExitGroup, or a named RouteGroup.
type Router struct {
	p      *paths.Paths
	target string
	kind   string // direct | noexit | exit | exit-group | rule-group

	members []string      // exit-group ordered members
	engine  *rules.Engine // rule-group compiled engine

	mu       sync.Mutex
	closed   bool
	dialers  map[string]*closerDialer // lazily opened per exit name
	children map[string]*Router       // lazily opened per exit-group in a rule-group

	// openExit overrides exit dialer creation in unit tests.
	openExit func(ctx context.Context, name string) (DialFunc, func(), error)
}

// Open validates via against p's exits, exit groups, and split-rule groups and
// returns a Router that dials strictly through via (fail-closed on errors).
func Open(ctx context.Context, p *paths.Paths, via string) (*Router, error) {
	target := ResolveVia(p, via)
	r := &Router{
		p:        p,
		target:   target,
		dialers:  map[string]*closerDialer{},
		children: map[string]*Router{},
	}
	switch target {
	case exit.RouteDirect:
		r.kind = "direct"
		return r, nil
	case exit.RouteNoExit:
		r.kind = "noexit"
		return r, nil
	}
	if p == nil {
		return nil, fmt.Errorf("unknown route target %q", target)
	}
	if _, err := exit.LoadEntry(ExitsDir(p), target); err == nil {
		r.kind = "exit"
		return r, nil
	}
	if g, err := exit.GetGroup(p.ExitGroupsFile(), target); err == nil {
		if len(g.Members) == 0 {
			return nil, fmt.Errorf("exit group %q has no members", target)
		}
		r.kind = "exit-group"
		r.members = append([]string(nil), g.Members...)
		return r, nil
	}
	if rgs, err := LoadRouteGroups(p); err == nil {
		if rs, ok := rgs[target]; ok {
			eng, err := rules.NewGroupEngine(rs, rules.DefaultInternal())
			if err != nil {
				return nil, fmt.Errorf("compile rule group %q: %w", target, err)
			}
			r.kind = "rule-group"
			r.engine = eng
			return r, nil
		}
	}
	return nil, fmt.Errorf("unknown route target %q", target)
}

// Target returns the resolved route target name.
func (r *Router) Target() string { return r.target }

// Kind returns "direct", "noexit", "exit", "exit-group", or "rule-group".
func (r *Router) Kind() string { return r.kind }

// IsDirect reports whether this router dials the host network directly.
func (r *Router) IsDirect() bool { return r == nil || r.kind == "direct" }

// Close tears down all lazily opened WireGuard tunnels and Mihomo subprocesses.
func (r *Router) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	ds := r.dialers
	r.dialers = nil
	cs := r.children
	r.children = nil
	r.mu.Unlock()

	for _, d := range ds {
		if d != nil && d.close != nil {
			d.close()
		}
	}
	for _, ch := range cs {
		if ch != nil {
			ch.Close()
		}
	}
}

// DialContext opens a TCP connection to addr strictly according to r's target.
func (r *Router) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if r == nil || r.kind == "direct" {
		return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, addr)
	}
	switch r.kind {
	case "noexit":
		return nil, errors.New("network access disabled by noexit")
	case "exit":
		return r.dialSingleExit(ctx, r.target, network, addr)
	case "exit-group":
		var errs []string
		for _, m := range r.members {
			conn, err := r.dialSingleExit(ctx, m, network, addr)
			if err == nil {
				return conn, nil
			}
			errs = append(errs, fmt.Sprintf("%s: %v", m, err))
		}
		return nil, fmt.Errorf("all members of exit group %q failed (fail-closed): %s", r.target, strings.Join(errs, "; "))
	case "rule-group":
		return r.dialRuleGroup(ctx, network, addr)
	default:
		return nil, fmt.Errorf("unsupported route target kind %q", r.kind)
	}
}

func (r *Router) dialRuleGroup(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	var dec rules.Decision
	var matched bool
	if ip != nil {
		dec, matched = r.engine.Match("", ip)
	} else {
		dec, matched = r.engine.Match(host, nil)
	}
	if !matched {
		return nil, fmt.Errorf("host %q blocked by split-rule group %q terminal noexit", host, r.target)
	}
	switch dec.Action {
	case rules.Direct:
		return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, addr)
	case rules.Internal:
		targetAddr := addr
		if ip == nil && dec.DNS != "" {
			if resolved, rerr := resolveViaDNS(ctx, dec.DNS, host); rerr == nil && resolved != "" {
				targetAddr = net.JoinHostPort(resolved, port)
			}
		}
		return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, targetAddr)
	case rules.Proxy:
		if dec.Exit == "" || dec.Exit == exit.RouteNoExit {
			return nil, fmt.Errorf("host %q blocked by noexit in rule group %q", host, r.target)
		}
		ch, err := r.getChildRouter(ctx, dec.Exit)
		if err != nil {
			return nil, err
		}
		return ch.DialContext(ctx, network, addr)
	default:
		return nil, fmt.Errorf("host %q blocked by rule group %q", host, r.target)
	}
}

func resolveViaDNS(ctx context.Context, server, host string) (string, error) {
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(server, "53")
	}
	res := &net.Resolver{
		PreferGo: true,
		Dial: func(dctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dctx, network, server)
		},
	}
	ips, err := res.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return "", err
	}
	return ips[0].IP.String(), nil
}

func (r *Router) getChildRouter(ctx context.Context, name string) (*Router, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("router closed")
	}
	if ch, ok := r.children[name]; ok {
		r.mu.Unlock()
		return ch, nil
	}
	openHook := r.openExit
	r.mu.Unlock()

	ch, err := Open(ctx, r.p, name)
	if err != nil {
		return nil, err
	}
	if openHook != nil {
		ch.openExit = openHook
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		ch.Close()
		return nil, errors.New("router closed")
	}
	if existing, ok := r.children[name]; ok {
		r.mu.Unlock()
		ch.Close()
		return existing, nil
	}
	r.children[name] = ch
	r.mu.Unlock()
	return ch, nil
}

func (r *Router) dialSingleExit(ctx context.Context, name, network, addr string) (net.Conn, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("router closed")
	}
	cd, ok := r.dialers[name]
	openHook := r.openExit
	r.mu.Unlock()

	if !ok {
		var (
			dialFn  DialFunc
			closeFn func()
			err     error
		)
		if openHook != nil {
			dialFn, closeFn, err = openHook(ctx, name)
		} else {
			dialFn, closeFn, err = openExitDialer(ctx, r.p, name)
		}
		if err != nil {
			return nil, err
		}
		cd = &closerDialer{dial: dialFn, close: closeFn}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			if closeFn != nil {
				closeFn()
			}
			return nil, errors.New("router closed")
		}
		if existing, exists := r.dialers[name]; exists {
			r.mu.Unlock()
			if closeFn != nil {
				closeFn()
			}
			cd = existing
		} else {
			r.dialers[name] = cd
			r.mu.Unlock()
		}
	}
	return cd.dial(ctx, network, addr)
}

func openExitDialer(ctx context.Context, p *paths.Paths, name string) (DialFunc, func(), error) {
	e, err := exit.LoadEntry(ExitsDir(p), name)
	if err != nil {
		return nil, nil, fmt.Errorf("load exit %q: %w", name, err)
	}
	if e.IsMihomo() {
		return openMihomoDialer(ctx, p, e)
	}
	if e.IsWARP() {
		tun, err := exit.DialEntry(e)
		if err != nil {
			return nil, nil, fmt.Errorf("dial warp exit %q: %w", name, err)
		}
		hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = tun.WaitHandshake(hctx, "203.0.113.1")
		cancel()
		if err != nil {
			tun.Close()
			return nil, nil, fmt.Errorf("warp handshake %q: %w", name, err)
		}
		return tun.Net.DialContext, tun.Close, nil
	}
	return openAgentDialer(ctx, e)
}

func openAgentDialer(ctx context.Context, e *exit.Entry) (DialFunc, func(), error) {
	// Enroll an ephemeral peer when a token is available so host downloads do not
	// contend with a running gateway VM's peer endpoint.
	if e.Token != "" && e.Server != "" {
		priv, err := tunnel.GenerateKey()
		if err == nil {
			if pub, perr := tunnel.PublicKey(priv); perr == nil {
				host, _ := os.Hostname()
				if host == "" {
					host = "pvm"
				}
				ectx, ecancel := context.WithTimeout(ctx, 25*time.Second)
				resp, eerr := exit.NewClient(e.Server, e.Token, e.Fingerprint).Enroll(ectx, pub, host+"-host", e.Transport)
				ecancel()
				if eerr == nil {
					tmpEntry := *e
					tmpEntry.WGPrivateKey = priv
					tmpEntry.WGPublicKey = pub
					tmpEntry.ServerPubKey = resp.ServerPubKey
					tmpEntry.TunnelIP = resp.TunnelIP
					tmpEntry.ServerIP = resp.ServerIP
					tmpEntry.MTU = resp.MTU
					tmpEntry.Endpoint = resp.Endpoint
					tun, derr := exit.DialEntry(&tmpEntry)
					if derr == nil {
						hctx, hcancel := context.WithTimeout(ctx, 30*time.Second)
						herr := tun.WaitHandshake(hctx, resp.ServerIP)
						hcancel()
						if herr == nil {
							cleanup := func() {
								tun.Close()
								dctx, dcancel := context.WithTimeout(context.Background(), 10*time.Second)
								defer dcancel()
								_ = exit.NewClient(e.Server, e.Token, e.Fingerprint).DeletePeer(dctx, resp.TunnelIP)
							}
							return tun.Net.DialContext, cleanup, nil
						}
						tun.Close()
					}
					dctx, dcancel := context.WithTimeout(context.Background(), 10*time.Second)
					_ = exit.NewClient(e.Server, e.Token, e.Fingerprint).DeletePeer(dctx, resp.TunnelIP)
					dcancel()
				}
			}
		}
	}
	tun, err := exit.DialEntry(e)
	if err != nil {
		return nil, nil, fmt.Errorf("dial exit %q: %w", e.Name, err)
	}
	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = tun.WaitHandshake(hctx, e.ServerIP)
	cancel()
	if err != nil {
		tun.Close()
		return nil, nil, fmt.Errorf("handshake %q: %w", e.Name, err)
	}
	return tun.Net.DialContext, tun.Close, nil
}

func openMihomoDialer(ctx context.Context, p *paths.Paths, e *exit.Entry) (DialFunc, func(), error) {
	srcPath := filepath.Join(p.Home, "exits", "sources", e.Name+".yaml")
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read Mihomo source for %q: %w", e.Name, err)
	}
	var src *proxyimport.Source
	var parsed proxyimport.Source
	if jerr := json.Unmarshal(raw, &parsed); jerr == nil && len(parsed.Names()) > 0 {
		src = &parsed
	} else {
		src, err = proxyimport.Parse(e.Name, raw)
		if err != nil {
			return nil, nil, fmt.Errorf("parse Mihomo source for %q: %w", e.Name, err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfg, err := proxyimport.BuildMihomoConfig(src, e.Mihomo.Selected, e.Mihomo.Chain, port)
	if err != nil {
		return nil, nil, fmt.Errorf("build Mihomo config for %q: %w", e.Name, err)
	}
	bin, err := mihomo.EnsureHostBinary(p.Runtime, nil, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("ensure host Mihomo binary: %w", err)
	}
	dir, err := os.MkdirTemp("", "pvm-host-mihomo-*")
	if err != nil {
		return nil, nil, err
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	cmd := exec.Command(bin, "-d", dir, "-f", cfgPath)
	fsutil.ConfigureHiddenCmd(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, fmt.Errorf("start host Mihomo core: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	cleanup := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
		}
		_ = os.RemoveAll(dir)
	}

	socksAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(15 * time.Second)
	for {
		c, derr := net.DialTimeout("tcp4", socksAddr, 250*time.Millisecond)
		if derr == nil {
			_ = c.Close()
			break
		}
		select {
		case <-exited:
			cleanup()
			return nil, nil, fmt.Errorf("host Mihomo core for %q exited early", e.Name)
		case <-ctx.Done():
			cleanup()
			return nil, nil, ctx.Err()
		default:
		}
		if time.Now().After(deadline) {
			cleanup()
			return nil, nil, fmt.Errorf("host Mihomo core for %q did not listen on %s", e.Name, socksAddr)
		}
		time.Sleep(100 * time.Millisecond)
	}

	dialFn := func(dctx context.Context, _, addr string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		portNum, err := strconv.Atoi(portStr)
		if err != nil {
			return nil, err
		}
		return socks5Dial(dctx, socksAddr, host, portNum)
	}
	return dialFn, cleanup, nil
}

func socks5Dial(ctx context.Context, serverAddr, domain string, port int) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp4", serverAddr)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(15 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	if err := socks5Handshake(conn, domain, port); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func socks5Handshake(conn net.Conn, domain string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid target port %d", port)
	}
	var req []byte
	if ip := net.ParseIP(domain); ip != nil && ip.To4() != nil {
		req = append([]byte{5, 1, 0, 1}, ip.To4()...)
	} else {
		if len(domain) == 0 || len(domain) > 255 {
			return fmt.Errorf("invalid target domain length %d", len(domain))
		}
		req = append([]byte{5, 1, 0, 3, byte(len(domain))}, domain...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	var method [2]byte
	if _, err := io.ReadFull(conn, method[:]); err != nil {
		return err
	}
	if method[0] != 5 || method[1] != 0 {
		return fmt.Errorf("socks5 auth method rejected (0x%x)", method[1])
	}
	if _, err := conn.Write(req); err != nil {
		return err
	}
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	if hdr[0] != 5 || hdr[1] != 0 {
		return fmt.Errorf("socks5 connect failed (rep=0x%x)", hdr[1])
	}
	var skip int
	switch hdr[3] {
	case 1:
		skip = 4 + 2
	case 4:
		skip = 16 + 2
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return err
		}
		skip = int(l[0]) + 2
	default:
		return fmt.Errorf("invalid socks5 atyp 0x%x", hdr[3])
	}
	_, err := io.CopyN(io.Discard, conn, int64(skip))
	return err
}

// HTTPClient returns an *http.Client that routes all requests through r.
func (r *Router) HTTPClient(headerTimeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext:           r.DialContext,
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
	}
	if r.IsDirect() {
		tr.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{Transport: tr}
}

// StartHTTPProxy starts an ephemeral loopback HTTP proxy (supporting CONNECT
// and plain HTTP requests) that forwards all traffic strictly through r.
func (r *Router) StartHTTPProxy() (listenAddr string, closeFn func() error, err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	transport := &http.Transport{
		DialContext:           r.DialContext,
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	if r.IsDirect() {
		transport.Proxy = http.ProxyFromEnvironment
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodConnect {
				r.handleProxyConnect(w, req)
				return
			}
			r.handleProxyHTTP(w, req, transport)
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	closeFn = func() error {
		transport.CloseIdleConnections()
		return srv.Close()
	}
	return ln.Addr().String(), closeFn, nil
}

func (r *Router) handleProxyConnect(w http.ResponseWriter, req *http.Request) {
	up, err := r.DialContext(req.Context(), "tcp", req.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, buf, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n")
	go func() {
		defer up.Close()
		defer clientConn.Close()
		if buf != nil && buf.Reader.Buffered() > 0 {
			_, _ = io.CopyN(up, buf.Reader, int64(buf.Reader.Buffered()))
		}
		_, _ = io.Copy(up, clientConn)
	}()
	go func() {
		defer up.Close()
		defer clientConn.Close()
		_, _ = io.Copy(clientConn, up)
	}()
}

func (r *Router) handleProxyHTTP(w http.ResponseWriter, req *http.Request, tr *http.Transport) {
	outReq := req.Clone(req.Context())
	outReq.RequestURI = ""
	removeHopHeaders(outReq.Header)
	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	removeHopHeaders(resp.Header)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func removeHopHeaders(h http.Header) {
	for _, k := range []string{
		"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
		"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		h.Del(k)
	}
}

// ProbeHTTP performs a single HTTP reachability check through r.
func ProbeHTTP(ctx context.Context, r *Router, probeURL string) (int, error) {
	if probeURL == "" {
		probeURL = DefaultProbeURL
	}
	client := r.HTTPClient(15 * time.Second)
	defer client.CloseIdleConnections()
	t0 := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 && resp.StatusCode/100 != 3 {
		return 0, fmt.Errorf("probe %s returned %s", probeURL, resp.Status)
	}
	return int(time.Since(t0).Milliseconds()), nil
}

// Unused import guard for bufio if needed by future proxy helpers.
var _ = bufio.NewReader
