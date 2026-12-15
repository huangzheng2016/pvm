package gateway

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	gwdns "github.com/huangzheng2016/pvm/internal/gw/dns"
)

func dnsUpstreamAddress(raw string) (network, addr string, err error) {
	network = "udp"
	if after, ok := strings.CutPrefix(raw, "tcp://"); ok {
		network, raw = "tcp", after
	} else if strings.Contains(raw, "://") {
		return "", "", fmt.Errorf("unsupported DNS upstream scheme in %q", raw)
	}
	if raw == "" {
		return "", "", fmt.Errorf("DNS upstream is empty")
	}
	if _, _, err := net.SplitHostPort(raw); err != nil {
		if net.ParseIP(raw) == nil && strings.Contains(raw, ":") {
			return "", "", fmt.Errorf("invalid DNS upstream %q", raw)
		}
		raw = net.JoinHostPort(raw, "53")
	}
	return network, raw, nil
}

func dnsUpstream(raw string) (gwdns.Upstream, error) {
	if strings.HasPrefix(raw, "https://") {
		var endpoints []string
		for _, ep := range strings.Split(raw, ",") {
			if ep = strings.TrimSpace(ep); ep != "" {
				endpoints = append(endpoints, ep)
			}
		}
		d := &net.Dialer{Timeout: 5 * time.Second}
		return gwdns.NewDoHUpstream(endpoints, d.DialContext)
	}
	network, addr, err := dnsUpstreamAddress(raw)
	if err != nil {
		return nil, err
	}
	if network == "tcp" {
		return gwdns.TCPUpstream{Addr: addr}, nil
	}
	return gwdns.UDPUpstream{Addr: addr}, nil
}

func upstreamResolver(upstream string) *net.Resolver {
	if strings.HasPrefix(upstream, "https://") {
		up, err := dnsUpstream(upstream)
		if err != nil {
			return nil
		}
		return &net.Resolver{PreferGo: true, Dial: func(_ context.Context, network, _ string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				_ = gwdns.ServeSingleConn(context.Background(), server, up)
			}()
			if strings.HasPrefix(network, "udp") {
				return &udpFrameConn{Conn: client}, nil
			}
			return client, nil
		}}
	}
	network, addr, err := dnsUpstreamAddress(upstream)
	if err != nil {
		return nil
	}
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 5 * time.Second}
		return d.DialContext(ctx, network, addr)
	}}
}

// udpFrameConn bridges net.Resolver's UDP datagrams (it speaks RFC 1035 UDP
// to any PacketConn) to the TCP length-prefixed stream ServeSingleConn reads.
type udpFrameConn struct {
	net.Conn
}

func (c *udpFrameConn) Write(p []byte) (int, error) {
	if len(p) > 65535 {
		return 0, fmt.Errorf("DNS query exceeds 65535 bytes")
	}
	frame := make([]byte, 2+len(p))
	binary.BigEndian.PutUint16(frame, uint16(len(p)))
	copy(frame[2:], p)
	if _, err := c.Conn.Write(frame); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *udpFrameConn) Read(p []byte) (int, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.Conn, hdr[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n <= len(p) {
		return io.ReadFull(c.Conn, p[:n])
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(c.Conn, buf); err != nil {
		return 0, err
	}
	copy(p, buf)
	if len(p) >= 3 {
		p[2] |= 0x02 // TC: ask net.Resolver to retry over TCP
	}
	return len(p), nil
}

func (c *udpFrameConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, err := c.Read(p)
	return n, c.RemoteAddr(), err
}

func (c *udpFrameConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	return c.Write(p)
}
