package gateway

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mdns "github.com/miekg/dns"
)

func TestTCPUpstream(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &mdns.Server{Listener: ln, Handler: mdns.HandlerFunc(func(w mdns.ResponseWriter, req *mdns.Msg) {
		resp := new(mdns.Msg)
		resp.SetReply(req)
		resp.Answer = []mdns.RR{&mdns.A{Hdr: mdns.RR_Header{Name: req.Question[0].Name, Rrtype: mdns.TypeA, Class: mdns.ClassINET}, A: net.ParseIP("192.0.2.1")}}
		_ = w.WriteMsg(resp)
	})}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	up, err := dnsUpstream("tcp://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := new(mdns.Msg)
	req.SetQuestion("example.com.", mdns.TypeA)
	resp, err := up.Exchange(ctx, req)
	if err != nil || len(resp.Answer) != 1 {
		t.Fatalf("TCP DNS exchange: %v, response=%v", err, resp)
	}
	resolver := upstreamResolver("tcp://" + ln.Addr().String())
	ips, err := resolver.LookupIP(ctx, "ip4", "example.com")
	if err != nil || len(ips) != 1 || !ips[0].Equal(net.ParseIP("192.0.2.1")) {
		t.Fatalf("resolver did not use TCP: %v, ips=%v", err, ips)
	}
	if _, err := dnsUpstream("tls://1.1.1.1:853"); err == nil {
		t.Fatal("unsupported DNS scheme was silently accepted")
	}
}

func TestDoHUpstreamResolver(t *testing.T) {
	var queries atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		req := new(mdns.Msg)
		if err := req.Unpack(body); err != nil || len(req.Question) == 0 {
			http.Error(w, "bad dns message", http.StatusBadRequest)
			return
		}
		resp := new(mdns.Msg)
		resp.SetReply(req)
		q := req.Question[0]
		switch {
		case q.Name == "example.com." && q.Qtype == mdns.TypeA:
			resp.Answer = []mdns.RR{&mdns.A{
				Hdr: mdns.RR_Header{Name: q.Name, Rrtype: mdns.TypeA, Class: mdns.ClassINET, Ttl: 60},
				A:   net.ParseIP("192.0.2.55"),
			}}
		case q.Name == "big.example.com." && q.Qtype == mdns.TypeTXT:
			for i := 0; i < 40; i++ {
				resp.Answer = append(resp.Answer, &mdns.TXT{
					Hdr: mdns.RR_Header{Name: q.Name, Rrtype: mdns.TypeTXT, Class: mdns.ClassINET, Ttl: 60},
					Txt: []string{strings.Repeat("x", 100)},
				})
			}
		default:
			resp.Rcode = mdns.RcodeNameError
		}
		packed, err := resp.Pack()
		if err != nil {
			http.Error(w, "pack failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(packed)
	}))
	t.Cleanup(srv.Close)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	certPath := filepath.Join(t.TempDir(), "doh-ca.pem")
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", certPath)

	resolver := upstreamResolver(srv.URL + "/dns-query")
	if resolver == nil {
		t.Fatal("upstreamResolver returned nil for DoH endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := resolver.LookupIP(ctx, "ip4", "example.com")
	if err != nil || len(ips) != 1 || !ips[0].Equal(net.ParseIP("192.0.2.55")) {
		t.Fatalf("DoH LookupIP: %v, ips=%v", err, ips)
	}
	// An answer larger than Go's 1232-byte UDP buffer must set TC and
	// complete via the TCP path on the same DoH upstream.
	txts, err := resolver.LookupTXT(ctx, "big.example.com")
	if err != nil || len(txts) != 40 {
		t.Fatalf("DoH LookupTXT (UDP -> TCP fallback): %v, answers=%d", err, len(txts))
	}
	if queries.Load() < 3 {
		t.Fatalf("expected UDP + TCP DoH queries, got %d", queries.Load())
	}
}

func TestUDPFrameConnFraming(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	c := &udpFrameConn{Conn: client}

	payload := []byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01}
	go func() {
		var hdr [2]byte
		if _, err := io.ReadFull(server, hdr[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(hdr[:]))
		buf := make([]byte, n)
		if _, err := io.ReadFull(server, buf); err != nil {
			return
		}
		frame := append([]byte{byte(len(buf) >> 8), byte(len(buf))}, buf...)
		_, _ = server.Write(frame)
	}()
	if n, err := c.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	got := make([]byte, 64)
	n, err := c.Read(got)
	if err != nil || !bytes.Equal(got[:n], payload) {
		t.Fatalf("Read = %x, %v", got[:n], err)
	}
}

func TestRenderNFTSkipsNonIPv4SetElements(t *testing.T) {
	cfg := &Config{
		CIDR: "192.168.1.0/24", GwIP: "192.168.1.1",
		VMs:    []VMEntry{{Name: "dev1", IP: "192.168.1.10"}},
		Paused: map[string]bool{"dev1": true},
	}
	out := RenderNFT(cfg, "enp0s1", "br0",
		[]string{"203.0.113.0/24", "2001:db8::/32", "not-an-ip"},
		[]string{"192.168.50.0/24", "fd00::/8"},
		[2][]string{{"192.168.1.10", "2001:db8::1"}, {"fe80::1"}})
	for _, bad := range []string{"2001:db8", "fd00:", "fe80:", "not-an-ip"} {
		if strings.Contains(out, bad) {
			t.Errorf("ruleset contains non-IPv4 element %q:\n%s", bad, out)
		}
	}
	for _, want := range []string{
		"elements = { 203.0.113.0/24 }",
		"elements = { 192.168.50.0/24 }",
		"elements = { 192.168.1.10 }",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ruleset missing %q:\n%s", want, out)
		}
	}
}
