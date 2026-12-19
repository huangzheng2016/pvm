package gateway

import (
	"context"
	"fmt"
	"log"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	gwpolicy "github.com/huangzheng2016/pvm/internal/gw/policy"
)

// fakeProxy terminates TCP connections the nft rules REDIRECT from the
// fake-ip range: the original destination (a fake IP) is recovered with
// SO_ORIGINAL_DST, mapped back to its domain, routed by policy and
// dialed out. Direct flows use the uplink resolver. Proxied flows use
// either the exit server's domain-connect service or a resolver reached
// through the tunnel; the host resolver is never used for them.
const (
	fakeProxyMaxConnections  = 1024
	fakeProxyMaxPerVM        = 128
	fakeProxyMaxPending      = 128
	fakeProxyMaxPendingPerVM = 16
)

type proxyAdmission struct {
	vm      string
	pending bool
}

type fakeProxy struct {
	policy        *gwpolicy.Engine
	resolver      *net.Resolver
	vmByIP        func(ip net.IP) string               // config lookup, nil-safe
	markFor       func(exitName string) int            // SO_MARK selecting the exit's table; -1 = no tunnel
	dcAddrFor     func(exitName string) (string, bool) // in-tunnel domain-connect addr
	dnsAddrFor    func(exitName string) (string, bool) // in-tunnel resolver for exits without domain-connect
	mihomoPortFor func(exitName string) (int, bool)

	mu           sync.Mutex
	ln           *net.TCPListener
	closed       bool
	wg           sync.WaitGroup
	conns        map[*trackedConn]struct{} // live relay connections, for route-flip resets
	admissions   map[net.Conn]proxyAdmission
	perVM        map[string]int
	pendingPerVM map[string]int
	pending      int
}

// trackedConn is one live relayed flow. On a policy hot-swap, flows
// whose routing decision flipped (direct<->proxy, or proxy exit gone)
// are reset so they reconnect under the new route instead of leaking
// on the old path indefinitely.
type trackedConn struct {
	vm, domain string
	route      gwpolicy.Route
	exit       string
	mark       int
	src, up    net.Conn
}

func newFakeProxy(policy *gwpolicy.Engine, upstream string, vmByIP func(net.IP) string) *fakeProxy {
	return &fakeProxy{
		policy:       policy,
		resolver:     upstreamResolver(upstream),
		vmByIP:       vmByIP,
		markFor:      func(string) int { return -1 },
		dcAddrFor:    func(string) (string, bool) { return "", false },
		dnsAddrFor:   func(string) (string, bool) { return "", false },
		conns:        map[*trackedConn]struct{}{},
		admissions:   map[net.Conn]proxyAdmission{},
		perVM:        map[string]int{},
		pendingPerVM: map[string]int{},
	}
}

// SetPolicy swaps the flow policy on config reload, then resets every
// live flow whose decision flipped under the new policy, or whose VM lost
// egress: they must re-dial via the new route, not keep leaking on the
// old one.
func (p *fakeProxy) SetPolicy(eng *gwpolicy.Engine) {
	p.mu.Lock()
	p.policy = eng
	var kill []*trackedConn
	for tc := range p.conns {
		dec := eng.DecideFlow(tc.domain, nil, tc.vm)
		if dec.Route != tc.route || dec.Exit != tc.exit || eng.EgressBlocked(tc.vm) {
			kill = append(kill, tc)
		}
	}
	p.mu.Unlock()
	for _, tc := range kill {
		tc.src.Close()
		tc.up.Close()
	}
}

func (p *fakeProxy) curPolicy() *gwpolicy.Engine {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.policy
}

// SetExitHooks installs the tunnel lookup hooks on config reload, then
// resets proxied flows whose exit tunnel is now down: the flow is dead
// anyway, so the VM gets an immediate RST instead of a hanging relay.
func (p *fakeProxy) SetMihomoHook(fn func(string) (int, bool)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mihomoPortFor = fn
}

func (p *fakeProxy) SetExitHooks(markFor func(string) int, dcAddrFor, dnsAddrFor func(string) (string, bool)) {
	p.mu.Lock()
	p.markFor, p.dcAddrFor, p.dnsAddrFor = markFor, dcAddrFor, dnsAddrFor
	var kill []*trackedConn
	for tc := range p.conns {
		if tc.route == gwpolicy.Proxy {
			cur := markFor(tc.exit)
			if cur < 0 || (tc.mark > 0 && cur != tc.mark) {
				kill = append(kill, tc)
			}
		}
	}
	p.mu.Unlock()
	for _, tc := range kill {
		tc.src.Close()
		tc.up.Close()
	}
}

func (p *fakeProxy) exitHooks() (func(string) int, func(string) (string, bool), func(string) (string, bool)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.markFor, p.dcAddrFor, p.dnsAddrFor
}

func (p *fakeProxy) Start(bindIP string, port int) error {
	ip := net.ParseIP(bindIP)
	if ip == nil {
		return fmt.Errorf("invalid fake proxy bind address %q", bindIP)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: port})
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.ln = ln
	p.mu.Unlock()
	p.wg.Add(1)
	go p.serve(ln)
	return nil
}

func (p *fakeProxy) serve(ln *net.TCPListener) {
	defer p.wg.Done()
	for {
		conn, err := ln.AcceptTCP()
		if err != nil {
			p.mu.Lock()
			closed := p.closed
			p.mu.Unlock()
			if closed {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		vm := conn.RemoteAddr().(*net.TCPAddr).IP.String()
		if p.vmByIP != nil {
			if name := p.vmByIP(conn.RemoteAddr().(*net.TCPAddr).IP); name != "" {
				vm = name
			}
		}
		if !p.admit(conn, vm) {
			conn.Close()
			continue
		}
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			defer p.release(conn)
			p.handle(conn)
		}()
	}
}

// Admission precedes spawning and DNS/dial work, so slow endpoints cannot
// exhaust descriptors or goroutines before a flow reaches track.
func (p *fakeProxy) admit(src net.Conn, vm string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || len(p.admissions) >= fakeProxyMaxConnections || p.perVM[vm] >= fakeProxyMaxPerVM || p.pending >= fakeProxyMaxPending || p.pendingPerVM[vm] >= fakeProxyMaxPendingPerVM {
		return false
	}
	p.admissions[src] = proxyAdmission{vm: vm, pending: true}
	p.perVM[vm]++
	p.pendingPerVM[vm]++
	p.pending++
	return true
}

func (p *fakeProxy) connectedLocked(src net.Conn) {
	a, ok := p.admissions[src]
	if !ok || !a.pending {
		return
	}
	a.pending = false
	p.admissions[src] = a
	p.pending--
	p.pendingPerVM[a.vm]--
	if p.pendingPerVM[a.vm] == 0 {
		delete(p.pendingPerVM, a.vm)
	}
}

func (p *fakeProxy) release(src net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.admissions[src]
	if !ok {
		return
	}
	p.connectedLocked(src)
	delete(p.admissions, src)
	p.perVM[a.vm]--
	if p.perVM[a.vm] == 0 {
		delete(p.perVM, a.vm)
	}
}

func (p *fakeProxy) handle(src *net.TCPConn) {
	defer src.Close()
	dst, err := originalDst(src)
	if err != nil {
		log.Printf("fakeproxy: SO_ORIGINAL_DST: %v", err)
		return
	}
	pol := p.curPolicy()
	if pol == nil {
		log.Printf("fakeproxy: %s arrived before policy was set, refusing", src.RemoteAddr())
		return
	}
	domain, ok := pol.LookupByFakeIP(dst.IP)
	if !ok {
		log.Printf("fakeproxy: %s not in fake-ip pool (expired?), dropping", dst.IP)
		return
	}
	vmName := ""
	if p.vmByIP != nil {
		vmName = p.vmByIP(src.RemoteAddr().(*net.TCPAddr).IP)
	}
	dec := pol.DecideFlow(domain, dst.IP, vmName)
	switch dec.Route {
	case gwpolicy.Direct:
		p.dialDirect(src, domain, dst.Port, vmName, dec.DNS)
	default:
		p.dialProxy(src, domain, dst.Port, dec.Exit, vmName)
	}
}

func (p *fakeProxy) track(tc *trackedConn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.policy == nil {
		return false
	}
	dec := p.policy.DecideFlow(tc.domain, nil, tc.vm)
	if dec.Route != tc.route || dec.Exit != tc.exit || p.policy.EgressBlocked(tc.vm) {
		return false
	}
	if tc.route == gwpolicy.Proxy {
		cur := p.markFor(tc.exit)
		if cur < 0 || (tc.mark > 0 && cur != tc.mark) {
			return false
		}
		if tc.mark == 0 {
			tc.mark = cur
		}
	}
	p.connectedLocked(tc.src)
	p.conns[tc] = struct{}{}
	return true
}

func (p *fakeProxy) untrack(tc *trackedConn) {
	p.mu.Lock()
	delete(p.conns, tc)
	p.mu.Unlock()
}

func (p *fakeProxy) dialDirect(src *net.TCPConn, domain string, port int, vmName, dnsAddr string) {
	if domain == probeDomain {
		log.Printf("fakeproxy: reserved probe has no direct target")
		return
	}
	if p.curPolicy().EgressBlocked(vmName) {
		log.Printf("fakeproxy: %s egress is blocked (paused or unverified); refusing %s", vmName, domain)
		return
	}
	res := p.resolver
	if dnsAddr != "" {
		addr := dnsAddr
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(addr, "53")
		}
		res = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "udp", addr)
		}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	ips, err := res.LookupIP(ctx, "ip4", domain)
	cancel()
	if err != nil || len(ips) == 0 {
		log.Printf("fakeproxy: resolve %s: %v", domain, err)
		return
	}
	if err := checkDirectTargetForVM(p.curPolicy(), vmName, domain, ips[0]); err != nil {
		log.Printf("fakeproxy: %v", err)
		return
	}
	up, err := net.DialTimeout("tcp4", net.JoinHostPort(ips[0].String(), fmt.Sprint(port)), 10*time.Second)
	if err != nil {
		log.Printf("fakeproxy: dial %s (%s:%d): %v", domain, ips[0], port, err)
		return
	}
	defer up.Close()
	tc := &trackedConn{vm: vmName, domain: domain, route: gwpolicy.Direct, src: src, up: up}
	if !p.track(tc) {
		return
	}
	defer p.untrack(tc)
	relay(src, up)
}

func (p *fakeProxy) dialProxy(src *net.TCPConn, domain string, port int, exitName string, vmName string) {
	if p.curPolicy().EgressBlocked(vmName) {
		log.Printf("fakeproxy: %s egress is blocked (paused or unverified); refusing %s", vmName, domain)
		return
	}
	p.mu.Lock()
	mihomoFor := p.mihomoPortFor
	p.mu.Unlock()
	if mihomoFor != nil {
		if mihomoPort, ok := mihomoFor(exitName); ok {
			up, err := socks5Dial(context.Background(), net.JoinHostPort("127.0.0.1", strconv.Itoa(mihomoPort)), domain, port)
			if err != nil {
				log.Printf("fakeproxy: mihomo %s dial %s: %v", exitName, domain, err)
				return
			}
			defer up.Close()
			tc := &trackedConn{vm: vmName, domain: domain, route: gwpolicy.Proxy, exit: exitName, mark: mihomoMark, src: src, up: up}
			if !p.track(tc) {
				return
			}
			defer p.untrack(tc)
			relay(src, up)
			return
		}
	}
	markFor, dcAddrFor, dnsAddrFor := p.exitHooks()
	mark := markFor(exitName)
	if mark < 0 {
		log.Printf("fakeproxy: %s wants exit %q but tunnel is down; refusing fast", domain, exitName)
		return
	}
	if dcAddr, ok := dcAddrFor(exitName); ok {
		d := net.Dialer{Timeout: 10 * time.Second, Control: soMark(mark)}
		up, err := d.DialContext(context.Background(), "tcp4", dcAddr)
		if err != nil {
			log.Printf("fakeproxy: domain-connect %s via %s (%s): %v", domain, exitName, dcAddr, err)
			return
		}
		if err := exit.WriteDomainConnect(up, domain, port); err != nil {
			log.Printf("fakeproxy: domain-egress %s:%d via %s: %v", domain, port, exitName, err)
			up.Close()
			return
		}
		p.relayProxy(src, up, domain, exitName, vmName, mark)
		return
	}
	dnsAddr, ok := dnsAddrFor(exitName)
	if !ok {
		log.Printf("fakeproxy: %s wants exit %q but neither domain-connect nor tunnel DNS is available; refusing fast", domain, exitName)
		return
	}
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		d := net.Dialer{Timeout: 5 * time.Second, Control: soMark(mark)}
		return d.DialContext(ctx, "udp", dnsAddr)
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	ips, err := resolver.LookupIP(ctx, "ip4", domain)
	cancel()
	if err != nil || len(ips) == 0 {
		log.Printf("fakeproxy: resolve %s via %s (%s): %v", domain, exitName, dnsAddr, err)
		return
	}
	d := net.Dialer{Timeout: 10 * time.Second, Control: soMark(mark)}
	up, err := d.DialContext(context.Background(), "tcp4", net.JoinHostPort(ips[0].String(), fmt.Sprint(port)))
	if err != nil {
		log.Printf("fakeproxy: dial %s (%s:%d) via %s: %v", domain, ips[0], port, exitName, err)
		return
	}
	p.relayProxy(src, up, domain, exitName, vmName, mark)
}

func (p *fakeProxy) relayProxy(src *net.TCPConn, up net.Conn, domain, exitName, vmName string, mark int) {
	defer up.Close()
	tc := &trackedConn{vm: vmName, domain: domain, route: gwpolicy.Proxy, exit: exitName, mark: mark, src: src, up: up}
	if !p.track(tc) {
		return
	}
	defer p.untrack(tc)
	relay(src, up)
}

func relay(a, b net.Conn) {
	if tc, ok := a.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
	}
	if tc, ok := b.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
	}
	done := make(chan struct{}, 2)
	cp := func(to, from net.Conn) {
		copyWithIdleTimeout(to, from, relayIdleTimeout)
		if tc, ok := from.(*net.TCPConn); ok {
			tc.CloseRead()
		}
		if tc, ok := to.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
}

// soMarkOpt is SO_MARK on linux (x/sys/unix does not export it on
// darwin; this code runs in the linux gateway guest but compiles on the
// host too).
const soMarkOpt = 36

// soMark returns a net.Dialer Control hook setting SO_MARK, which the
// gateway's policy routing (ip rule fwmark) sends into the exit tunnel.
func soMark(mark int) func(network, address string, c syscall.RawConn) error {
	if mark == 0 {
		return nil
	}
	return func(network, address string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = setsockoptMark(fd, mark)
		})
		if err != nil {
			return err
		}
		return serr
	}
}

func (p *fakeProxy) Close() {
	p.mu.Lock()
	p.closed = true
	ln := p.ln
	for src := range p.admissions {
		src.Close()
	}
	for tc := range p.conns {
		tc.src.Close()
		tc.up.Close()
	}
	p.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	p.wg.Wait()
}

const soOriginalDst = 80 // SO_ORIGINAL_DST, linux netfilter

// originalDst recovers the NAT destination of a REDIRECTed connection:
// the fake IP the client actually dialed.
func originalDst(conn *net.TCPConn) (*net.TCPAddr, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var addr *net.TCPAddr
	var serr error
	if err := raw.Control(func(fd uintptr) {
		addr, serr = getsockoptOriginalDst(fd)
	}); err != nil {
		return nil, err
	}
	if serr != nil {
		return nil, serr
	}
	return addr, nil
}
