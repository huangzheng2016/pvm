package gateway

import (
	"context"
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
	// Mbps is the download rate through the node, when measured.
	Mbps  float64 `json:"mbps,omitempty"`
	Error string  `json:"error,omitempty"`
}

// The test URLs; variables so that tests can point them elsewhere.
var (
	nodeLatencyURL = "https://www.gstatic.com/generate_204"
	nodeSpeedURL   = "https://speed.cloudflare.com/__down?bytes=26214400"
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
	}
	return res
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
	out := make([]NodeTest, len(ports))
	var wg sync.WaitGroup
	sem := make(chan struct{}, latencyParallel)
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
