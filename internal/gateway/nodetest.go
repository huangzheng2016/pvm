package gateway

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
)

// NodeTest is what the test of one Mihomo node, behind one SOCKS listener
// of a test core, found.
type NodeTest struct {
	Port      int  `json:"port"`
	Reachable bool `json:"reachable"`
	// LatencyMS is the median time of the successful requests, each on a
	// new connection through the node: the handshake with the node, TLS
	// with the target and one HTTP round trip.
	LatencyMS int `json:"latency_ms,omitempty"`
	// UDP reports whether SOCKS5 UDP ASSOCIATE relayed a DNS datagram.
	UDP      bool   `json:"udp"`
	UDPError string `json:"udp_error,omitempty"`
	// Mbps is the download rate through the node, when measured.
	Mbps  float64 `json:"mbps,omitempty"`
	Error string  `json:"error,omitempty"`
}

// The test URLs and UDP target; variables so that tests can point them elsewhere.
var (
	nodeLatencyURL = "https://www.gstatic.com/generate_204"
	nodeSpeedURL   = "https://speed.cloudflare.com/__down?bytes=26214400"
	nodeUDPTarget  = "1.1.1.1:53"
)

const (
	// latencySamples requests per node; the first that fails stops it.
	latencySamples = 3
	// latencyParallel nodes are measured at once; bandwidth one at a time,
	// so that nodes do not share the gateway's link.
	latencyParallel = 8
	speedFor        = 6 * time.Second
)

// socksClient sends requests through the SOCKS listener on port, a new
// connection each, letting the node resolve the names.
func socksClient(port int, timeout time.Duration) *http.Client {
	socks := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DisableKeepAlives:   true,
			TLSHandshakeTimeout: timeout,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				host, p, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(p)
				if err != nil {
					return nil, err
				}
				return socks5Dial(ctx, socks, host, n)
			},
		},
	}
}

func measureLatency(ctx context.Context, port int) NodeTest {
	res := NodeTest{Port: port}
	c := socksClient(port, 6*time.Second)
	var ms []int
	for range latencySamples {
		start := time.Now()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, nodeLatencyURL, nil)
		resp, err := c.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode/100 != 2 {
				err = fmt.Errorf("the test URL answered %s", resp.Status)
			}
		}
		if err != nil {
			res.Error = shortErr(err)
			break
		}
		ms = append(ms, int(time.Since(start).Milliseconds()))
	}
	if len(ms) > 0 {
		slices.Sort(ms)
		res.Reachable, res.LatencyMS = true, ms[len(ms)/2]
		if len(ms) < latencySamples {
			res.Error = fmt.Sprintf("%d of %d requests failed: %s", latencySamples-len(ms), latencySamples, res.Error)
		}
		if err := probeSocks5UDP(ctx, port); err != nil {
			res.UDPError = shortErr(err)
		} else {
			res.UDP = true
		}
	}
	return res
}

// probeSocks5UDP verifies that the SOCKS5 listener on port supports UDP
// ASSOCIATE and can relay a DNS query/response to nodeUDPTarget.
func probeSocks5UDP(ctx context.Context, port int) error {
	targetHost, targetPortStr, err := net.SplitHostPort(nodeUDPTarget)
	if err != nil {
		return fmt.Errorf("invalid udp target: %w", err)
	}
	targetPort, err := strconv.Atoi(targetPortStr)
	if err != nil || targetPort < 1 || targetPort > 65535 {
		return fmt.Errorf("invalid udp target port %q", targetPortStr)
	}
	timeout := 4 * time.Second
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	socksAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	d := net.Dialer{Deadline: deadline}
	ctrl, err := d.DialContext(ctx, "tcp4", socksAddr)
	if err != nil {
		return err
	}
	defer ctrl.Close()
	_ = ctrl.SetDeadline(deadline)

	if _, err := ctrl.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	var method [2]byte
	if _, err := io.ReadFull(ctrl, method[:]); err != nil {
		return err
	}
	if method[0] != 5 || method[1] != 0 {
		return fmt.Errorf("socks5 auth rejected (0x%x)", method[1])
	}
	// CMD=3 (UDP ASSOCIATE), ATYP=1, 0.0.0.0:0
	if _, err := ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return err
	}
	var hdr [4]byte
	if _, err := io.ReadFull(ctrl, hdr[:]); err != nil {
		return err
	}
	if hdr[0] != 5 || hdr[1] != 0 {
		return fmt.Errorf("udp associate rejected (rep=0x%x)", hdr[1])
	}
	var relayIP net.IP
	switch hdr[3] {
	case 1:
		var ip [4]byte
		if _, err := io.ReadFull(ctrl, ip[:]); err != nil {
			return err
		}
		relayIP = net.IP(ip[:])
	case 4:
		var ip [16]byte
		if _, err := io.ReadFull(ctrl, ip[:]); err != nil {
			return err
		}
		relayIP = net.IP(ip[:])
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(ctrl, l[:]); err != nil {
			return err
		}
		buf := make([]byte, l[0])
		if _, err := io.ReadFull(ctrl, buf); err != nil {
			return err
		}
		relayIP = net.ParseIP(string(buf))
	default:
		return fmt.Errorf("invalid socks5 atyp 0x%x", hdr[3])
	}
	var portBuf [2]byte
	if _, err := io.ReadFull(ctrl, portBuf[:]); err != nil {
		return err
	}
	relayPort := int(binary.BigEndian.Uint16(portBuf[:]))
	if relayPort == 0 {
		return errors.New("udp associate returned port 0")
	}
	if relayIP == nil || relayIP.IsUnspecified() {
		relayIP = net.IPv4(127, 0, 0, 1)
	}
	udpConn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: relayIP, Port: relayPort})
	if err != nil {
		return err
	}
	defer udpConn.Close()
	_ = udpConn.SetDeadline(deadline)

	var txid [2]byte
	_, _ = rand.Read(txid[:])
	// Minimal DNS A query for example.com
	dnsQuery := []byte{
		txid[0], txid[1],
		0x01, 0x00, // RD=1
		0x00, 0x01, // QDCOUNT=1
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		7, 'e', 'x', 'a', 'm', 'p', 'l', 'e',
		3, 'c', 'o', 'm',
		0,
		0x00, 0x01, // QTYPE=A
		0x00, 0x01, // QCLASS=IN
	}
	var pkt []byte
	if ip4 := net.ParseIP(targetHost).To4(); ip4 != nil {
		pkt = append([]byte{0, 0, 0, 1}, ip4...)
	} else {
		pkt = append([]byte{0, 0, 0, 3, byte(len(targetHost))}, targetHost...)
	}
	pkt = append(pkt, byte(targetPort>>8), byte(targetPort))
	pkt = append(pkt, dnsQuery...)
	if _, err := udpConn.Write(pkt); err != nil {
		return err
	}
	buf := make([]byte, 1500)
	n, err := udpConn.Read(buf)
	if err != nil {
		return err
	}
	if n < 10 || buf[0] != 0 || buf[1] != 0 || buf[2] != 0 {
		return errors.New("invalid socks5 udp reply")
	}
	off := 4
	switch buf[3] {
	case 1:
		off += 4 + 2
	case 4:
		off += 16 + 2
	case 3:
		if n < 5 {
			return errors.New("short socks5 udp reply")
		}
		off += 1 + int(buf[4]) + 2
	default:
		return fmt.Errorf("invalid socks5 udp atyp 0x%x", buf[3])
	}
	if n < off+12 {
		return errors.New("short dns udp reply")
	}
	resp := buf[off:n]
	if resp[0] != txid[0] || resp[1] != txid[1] || resp[2]&0x80 == 0 {
		return errors.New("unexpected dns udp reply")
	}
	return nil
}

// measureSpeed downloads through the node for up to speedFor and returns
// the rate from the first byte on.
func measureSpeed(ctx context.Context, port int) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, speedFor+10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, nodeSpeedURL, nil)
	resp, err := socksClient(port, 0).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("the speed test answered %s", resp.Status)
	}
	start := time.Now()
	var n int64
	buf := make([]byte, 64<<10)
	for time.Since(start) < speedFor {
		k, err := resp.Body.Read(buf)
		n += int64(k)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if n < 1<<20 {
				return 0, err
			}
			break
		}
	}
	secs := time.Since(start).Seconds()
	if secs <= 0 || n == 0 {
		return 0, errors.New("no data")
	}
	return float64(n) * 8 / 1e6 / secs, nil
}

// TestNodes measures the node behind each SOCKS listener: reachability
// and latency for all, then bandwidth for those reachable when speed is
// set.
func TestNodes(ctx context.Context, ports []int, speed bool) []NodeTest {
	return TestNodesWithConcurrency(ctx, ports, speed, latencyParallel)
}

// TestNodesWithConcurrency measures each node with up to concurrency parallel
// reachability workers (clamped to [1, 32]), then bandwidth serially when speed
// is set.
func TestNodesWithConcurrency(ctx context.Context, ports []int, speed bool, concurrency int) []NodeTest {
	if concurrency <= 0 {
		concurrency = latencyParallel
	}
	if concurrency > 32 {
		concurrency = 32
	}
	out := make([]NodeTest, len(ports))
	var wg sync.WaitGroup
	sem := make(chan struct{}, concurrency)
	for i, port := range ports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = measureLatency(ctx, port)
		}()
	}
	wg.Wait()
	if !speed {
		return out
	}
	for i := range out {
		if !out[i].Reachable || ctx.Err() != nil {
			continue
		}
		mbps, err := measureSpeed(ctx, out[i].Port)
		if err != nil {
			out[i].Error = "bandwidth: " + shortErr(err)
			continue
		}
		out[i].Mbps = float64(int(mbps*10+0.5)) / 10
	}
	return out
}

// shortErr keeps the cause of a request error without the URL it names.
func shortErr(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timed out"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}
