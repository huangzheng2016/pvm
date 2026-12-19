package hostegress

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func setupTestPaths(t *testing.T) *paths.Paths {
	t.Helper()
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	exitsDir := ExitsDir(p)
	for _, name := range []string{"exit-a", "exit-b"} {
		e := &exit.Entry{
			Name:      name,
			Server:    "vps.example.com:18443",
			Transport: "udp",
			Endpoint:  "203.0.113.10:51820",
			TunnelIP:  "10.200.0.2",
			ServerIP:  "10.200.0.1",
		}
		if err := exit.SaveEntry(exitsDir, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := exit.SaveGroup(p.ExitGroupsFile(), exitsDir, exit.Group{
		Name:    "us-pool",
		Members: []string{"exit-a", "exit-b"},
	}); err != nil {
		t.Fatal(err)
	}
	cs, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Ensure(cluster.DefaultClusterID); err != nil {
		t.Fatal(err)
	}
	if err := cs.SetRuleGroup(cluster.DefaultClusterID, "work-split", []rules.Rule{
		{Type: rules.DomainSuffix, Pattern: "proxied.example.com", Action: rules.Proxy, Exit: "us-pool"},
		{Type: rules.DomainSuffix, Pattern: "direct.example.com", Action: rules.Direct},
	}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRouterNoExitFailClosed(t *testing.T) {
	p := setupTestPaths(t)
	r, err := Open(context.Background(), p, exit.RouteNoExit)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.DialContext(context.Background(), "tcp", "example.com:443"); err == nil {
		t.Fatal("expected noexit DialContext to fail closed")
	}
}

func TestRouterExitGroupFailoverAndFailClosed(t *testing.T) {
	p := setupTestPaths(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok-from-exit-b")
	}))
	defer srv.Close()

	r, err := Open(context.Background(), p, "us-pool")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	var tried []string
	failB := false
	r.openExit = func(_ context.Context, name string) (DialFunc, func(), error) {
		tried = append(tried, name)
		if name == "exit-a" {
			return nil, nil, errors.New("exit-a unreachable")
		}
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			if failB {
				return nil, errors.New("exit-b down")
			}
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}, func() {}, nil
	}

	resp, err := r.HTTPClient(5 * time.Second).Get("http://api.example.com/test")
	if err != nil {
		t.Fatalf("expected failover to exit-b, got %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "ok-from-exit-b" {
		t.Fatalf("body = %q, want ok-from-exit-b", body)
	}
	if strings.Join(tried, ",") != "exit-a,exit-b" {
		t.Fatalf("tried = %v, want [exit-a exit-b]", tried)
	}

	// When all members fail, must fail closed (never fall back to direct).
	failB = true
	if _, err := r.DialContext(context.Background(), "tcp", srv.Listener.Addr().String()); err == nil || !strings.Contains(err.Error(), "fail-closed") {
		t.Fatalf("expected fail-closed error when all group members fail, got %v", err)
	}
}

func TestRouterRuleGroupAndHTTPProxy(t *testing.T) {
	p := setupTestPaths(t)
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "via-proxy:"+r.URL.Path)
	}))
	defer backendSrv.Close()

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "via-connect:"+r.URL.Path)
	}))
	defer tlsSrv.Close()

	r, err := Open(context.Background(), p, "work-split")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	r.openExit = func(_ context.Context, name string) (DialFunc, func(), error) {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasSuffix(addr, ":443") {
				return (&net.Dialer{}).DialContext(ctx, network, tlsSrv.Listener.Addr().String())
			}
			return (&net.Dialer{}).DialContext(ctx, network, backendSrv.Listener.Addr().String())
		}, func() {}, nil
	}

	// Unmatched host must fail closed via terminal noexit.
	if _, err := r.DialContext(context.Background(), "tcp", "unmatched.example.org:443"); err == nil || !strings.Contains(err.Error(), "noexit") {
		t.Fatalf("expected terminal noexit error, got %v", err)
	}

	// Start loopback HTTP proxy and test both plain HTTP and HTTPS CONNECT through it.
	proxyAddr, closeProxy, err := r.StartHTTPProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer closeProxy()

	proxyURL, _ := url.Parse("http://" + proxyAddr)
	plainClient := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
	}
	resp, err := plainClient.Get("http://api.proxied.example.com/hello")
	if err != nil {
		t.Fatalf("plain HTTP via proxy: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "via-proxy:/hello" {
		t.Fatalf("plain HTTP body = %q, want via-proxy:/hello", body)
	}

	tlsClient := tlsSrv.Client()
	tlsTr := tlsClient.Transport.(*http.Transport).Clone()
	tlsTr.Proxy = http.ProxyURL(proxyURL)
	tlsTr.TLSClientConfig.ServerName = "127.0.0.1"
	tlsTr.TLSClientConfig.InsecureSkipVerify = true
	tlsClient.Transport = tlsTr
	resp2, err := tlsClient.Get("https://api.proxied.example.com/secure")
	if err != nil {
		t.Fatalf("HTTPS CONNECT via proxy: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if string(body2) != "via-connect:/secure" {
		t.Fatalf("HTTPS body = %q, want via-connect:/secure", body2)
	}

	// Blocked domain through proxy returns 502 Bad Gateway.
	resp3, err := plainClient.Get("http://unmatched.example.org/blocked")
	if err != nil {
		t.Fatalf("blocked request error: %v", err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusBadGateway {
		t.Fatalf("blocked status = %d, want 502", resp3.StatusCode)
	}
}
