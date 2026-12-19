package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/diaglog"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

const ensureHealthyTimeout = 60 * time.Second

type Client struct {
	P    *paths.Paths
	http *http.Client
}

func NewClient(p *paths.Paths) *Client {
	return &Client{
		P: p,
		http: &http.Client{
			Timeout: 20 * time.Minute, // first gateway provisioning can exceed 10min on slow TCG hosts
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialDaemon(ctx, p)
				},
			},
		},
	}
}

// dialDaemon connects the daemon's API socket.
func dialDaemon(ctx context.Context, p *paths.Paths) (net.Conn, error) {
	if runtime.GOOS == "windows" {
		b, err := os.ReadFile(p.DaemonAddr())
		if err != nil {
			return nil, err
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimSpace(string(b)))
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", p.DaemonSock())
}

func (c *Client) dial(ctx context.Context) (net.Conn, error) { return dialDaemon(ctx, c.P) }

func ensureAdminToken(p *paths.Paths) (string, error) {
	path := p.DaemonAdminToken()
	if data, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(data)); token != "" {
			return token, nil
		}
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf[:])
	if err := fsutil.AtomicWrite(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	return token, nil
}

func daemonAuthMiddleware(token string, next http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			next.ServeHTTP(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("missing or invalid daemon admin token"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (c *Client) setAuthHeader(req *http.Request) {
	if runtime.GOOS != "windows" || req.URL.Path == "/v1/health" {
		return
	}
	if data, err := os.ReadFile(c.P.DaemonAdminToken()); err == nil {
		if token := strings.TrimSpace(string(data)); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
}

func (c *Client) Healthy() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "http://d/v1/health", nil)
	if err != nil {
		return false
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func (c *Client) Ready() bool {
	var status struct {
		Ready bool `json:"ready"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.getCtx(ctx, "/v1/health", &status); err != nil {
		return false
	}
	return status.Ready
}

func ensureReady(c *Client) error {
	if waitReady(c, ensureHealthyTimeout) {
		return nil
	}
	return fmt.Errorf("daemon is running but not ready; see %s", c.P.DaemonLog())
}

// The stop marker prevents an explicit daemon stop from being undone by autospawn.
func Ensure(p *paths.Paths) (*Client, error) {
	return ensureDaemon(p, false)
}

// EnsureAtLogin starts the daemon with --at-login when it is not already
// running, so login tasks (such as Windows Task Scheduler) keep background
// gateway pre-warming and autostart VMs in eco mode.
func EnsureAtLogin(p *paths.Paths) (*Client, error) {
	return ensureDaemon(p, true)
}

func ensureDaemon(p *paths.Paths, atLogin bool) (*Client, error) {
	c := NewClient(p)
	if c.Healthy() {
		return c, ensureReady(c)
	}
	if _, err := os.Stat(p.DaemonStopMark()); err == nil {
		return nil, fmt.Errorf("daemon is stopped; run `pvm daemon start`")
	}
	lock, err := fsutil.TryLock(p.DaemonLock())
	if err != nil {
		if waitHealthy(c, ensureHealthyTimeout) {
			return c, ensureReady(c)
		}
		return nil, fmt.Errorf("daemon not reachable and start in progress elsewhere")
	}
	defer lock.Unlock()

	if c.Healthy() { // double-check after acquiring the lock
		return c, ensureReady(c)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	_ = diaglog.RotateFile(p.DaemonLog(), diaglog.DefaultDaemonMaxBytes, 2)
	logf, err := os.OpenFile(p.DaemonLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	args := []string{"daemon", "run"}
	if atLogin {
		args = append(args, "--at-login")
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdout = logf
	cmd.Stderr = logf
	fsutil.ConfigureDaemonCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spawn daemon: %w", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	deadline := time.Now().Add(ensureHealthyTimeout)
	for !c.Healthy() {
		select {
		case <-exited:
			return nil, fmt.Errorf("the daemon exited while starting: %s; full log: %s", lastLogLine(p.DaemonLog()), p.DaemonLog())
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("daemon spawned (pid %d) but did not become healthy; see %s", cmd.Process.Pid, p.DaemonLog())
		}
	}
	return c, ensureReady(c)
}

// lastLogLine is the last non-empty line of the daemon log.
func lastLogLine(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return "(no log)"
	}
	if len(data) > 64<<10 {
		data = data[len(data)-64<<10:]
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func waitReady(c *Client, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if c.Ready() {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func waitHealthy(c *Client, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if c.Healthy() {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func (c *Client) Get(path string, out any) error {
	return c.getCtx(context.Background(), path, out)
}

// GetContext is Get bounded by ctx, for callers that cannot wait out the
// client's own long timeout.
func (c *Client) GetContext(ctx context.Context, path string, out any) error {
	return c.getCtx(ctx, path, out)
}

// GetStreamContext issues a streaming GET request (such as /v1/jobs/{id}/events).
func (c *Client) GetStreamContext(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://d"+path, nil)
	if err != nil {
		return nil, err
	}
	c.setAuthHeader(req)
	streamClient := &http.Client{Transport: c.http.Transport}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		return nil, decodeResp(resp, nil)
	}
	return resp, nil
}

// Events subscribes to GET /v1/events until ctx is cancelled or the stream
// closes, calling onEvent for each state-change event.
func (c *Client) Events(ctx context.Context, onEvent func()) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://d/v1/events", nil)
	if err != nil {
		return err
	}
	c.setAuthHeader(req)
	streamClient := &http.Client{Transport: c.http.Transport}
	resp, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return decodeResp(resp, nil)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var ev stateEvent
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == "state" && onEvent != nil {
			onEvent()
		}
	}
	return sc.Err()
}

func (c *Client) getCtx(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://d"+path, nil)
	if err != nil {
		return err
	}
	c.setAuthHeader(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeResp(resp, out)
}

func (c *Client) Post(path string, body, out any) error {
	return c.sendContext(context.Background(), "POST", path, body, out)
}

func (c *Client) PostContext(ctx context.Context, path string, body, out any) error {
	return c.sendContext(ctx, "POST", path, body, out)
}

func (c *Client) Put(path string, body, out any) error {
	return c.sendContext(context.Background(), "PUT", path, body, out)
}

func (c *Client) sendContext(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://d"+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c.setAuthHeader(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeResp(resp, out)
}

func (c *Client) Delete(path string, out any) error {
	req, err := http.NewRequest("DELETE", "http://d"+path, nil)
	if err != nil {
		return err
	}
	c.setAuthHeader(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeResp(resp, out)
}

// The caller must close the returned body.
func (c *Client) PostStream(path string, body any) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(data)
	}
	return c.postStream(path, rdr)
}

// PostStreamWith sends body as one JSON line followed by tail until it
// ends, and returns once the response starts, while tail may still be
// sending; the daemon reads both at the same time.
func (c *Client) PostStreamWith(path string, body any, tail io.Reader) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return c.postStream(path, io.MultiReader(bytes.NewReader(append(data, '\n')), tail))
}

func (c *Client) postStream(path string, rdr io.Reader) (*http.Response, error) {
	req, err := http.NewRequest("POST", "http://d"+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.setAuthHeader(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		return nil, decodeResp(resp, nil)
	}
	return resp, nil
}

// Upgrade opens a raw byte stream on path, such as a pvm.stream target.
// It dials its own connection, so the stream has no request timeout and
// supports CloseWrite.
func (c *Client) Upgrade(path string) (io.ReadWriteCloser, error) {
	conn, err := c.dial(context.Background())
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest("GET", "http://d"+path, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "pvm-stream")
	c.setAuthHeader(req)
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer conn.Close()
		defer resp.Body.Close()
		if err := decodeResp(resp, nil); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("upgrade %s: unexpected status %s", path, resp.Status)
	}
	conn.SetDeadline(time.Time{})
	return &upgradedConn{Conn: conn, r: br}, nil
}

// upgradedConn reads through the buffer that parsed the response.
type upgradedConn struct {
	net.Conn
	r *bufio.Reader
}

func (u *upgradedConn) Read(p []byte) (int, error) { return u.r.Read(p) }

func (u *upgradedConn) CloseWrite() error {
	if cw, ok := u.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return u.Conn.Close()
}

// ErrDaemonOutdated marks a request the running daemon has no route for:
// an older pvm started it. Handler errors, 404s included, are JSON.
var ErrDaemonOutdated = errors.New("the running daemon is older than this pvm and lacks this request; restart it: pvm daemon restart")

func decodeResp(resp *http.Response, out any) error {
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound && strings.TrimSpace(string(data)) == "404 page not found" {
		if resp.Request != nil && resp.Request.URL != nil {
			return fmt.Errorf("%s %s: %w", resp.Request.Method, resp.Request.URL.Path, ErrDaemonOutdated)
		}
		return ErrDaemonOutdated
	}
	if resp.StatusCode >= 400 {
		var e APIError
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			e.HTTPStatus = resp.StatusCode
			if e.Code == "" {
				e.Code = "daemon_error"
			}
			return &e
		}
		return fmt.Errorf("daemon http %d: %s", resp.StatusCode, data)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}
