package proxyimport

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckLink(t *testing.T) {
	host, err := CheckLink("https://sub.example.com/api/v1/client/subscribe?token=YOUR_TOKEN")
	if err != nil || host != "sub.example.com" {
		t.Fatalf("CheckLink = %q, %v", host, err)
	}
	for _, bad := range []string{"", "http://sub.example.com/x?token=YOUR_TOKEN", "https:///x", "https://sub.example.com/a b", "https://sub.example.com/\nx", "sub.example.com"} {
		_, err := CheckLink(bad)
		if err == nil {
			t.Errorf("CheckLink(%q) passed", bad)
		} else if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the error quotes the link: %v", err)
		}
	}
}

func useTestServer(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	old := subscriptionClient.Transport
	subscriptionClient.Transport = tr
	t.Cleanup(func() { subscriptionClient.Transport = old })
	return "https://example.com:" + strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
}

func TestDownload(t *testing.T) {
	var agent string
	base := useTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		agent = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/sub":
			w.Write([]byte("proxies: []\n"))
		case "/gone":
			w.WriteHeader(http.StatusForbidden)
		case "/plain":
			http.Redirect(w, r, "http://sub.example.com/sub?token=YOUR_TOKEN", http.StatusFound)
		case "/big":
			w.Write([]byte(strings.Repeat("x", maxConfig+1)))
		}
	})
	raw, err := Download(context.Background(), base+"/sub?token=YOUR_TOKEN")
	if err != nil || string(raw) != "proxies: []\n" {
		t.Fatalf("Download = %q, %v", raw, err)
	}
	if agent != userAgent || strings.Contains(strings.ToLower(agent), "pvm") {
		t.Errorf("User-Agent = %q", agent)
	}
	for _, path := range []string{"/gone", "/plain", "/big"} {
		_, err := Download(context.Background(), base+path+"?token=YOUR_TOKEN")
		if err == nil {
			t.Errorf("%s: no error", path)
		} else if strings.Contains(err.Error(), "YOUR_TOKEN") {
			t.Errorf("%s: the error quotes the link: %v", path, err)
		}
	}
	// an unreachable server: the transport's error quotes the link too
	_, err = Download(context.Background(), "https://127.0.0.1:1/sub?token=YOUR_TOKEN")
	if err == nil || strings.Contains(err.Error(), "YOUR_TOKEN") {
		t.Errorf("unreachable: %v", err)
	}
}

func TestDialPublicSubscriptionRefusesPrivateTargets(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:443", "169.254.169.254:443", "10.0.2.2:443", "192.168.1.1:443", "[::1]:443", "localhost:443"} {
		conn, err := dialPublicSubscription(context.Background(), "tcp", addr)
		if err == nil {
			conn.Close()
			t.Fatalf("dialed private target %s", addr)
		}
	}
}

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
}

// startConnectProxy runs a local HTTP CONNECT proxy that tunnels only to
// targetAddr, recording the authority of each CONNECT request.
func startConnectProxy(t *testing.T, targetAddr string, seen *[]string, dials *atomic.Int32) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != http.MethodConnect {
					return
				}
				*seen = append(*seen, req.Host)
				up, err := net.Dial("tcp", targetAddr)
				if err != nil {
					c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
					return
				}
				defer up.Close()
				if _, err := c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
					return
				}
				done := make(chan struct{})
				go func() {
					_, _ = io.Copy(up, br)
					close(done)
				}()
				_, _ = io.Copy(c, up)
				<-done
			}(c)
		}
	}()
	return ln.Addr().String()
}

func TestDownloadThroughLocalHTTPConnectProxy(t *testing.T) {
	clearProxyEnv(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sub":
			w.Write([]byte("proxies: []\n"))
		case "/redir-local":
			http.Redirect(w, r, "https://127.0.0.1:1/sub?token=YOUR_TOKEN", http.StatusFound)
		}
	}))
	t.Cleanup(srv.Close)

	var seen []string
	var proxyDials atomic.Int32
	proxyAddr := startConnectProxy(t, srv.Listener.Addr().String(), &seen, &proxyDials)
	t.Setenv("HTTPS_PROXY", "http://"+proxyAddr)

	oldLookup := lookupSubscriptionIP
	lookupSubscriptionIP = func(_ context.Context, host string) ([]net.IP, error) {
		if host == "intranet.example.com" {
			return []net.IP{net.ParseIP("10.0.0.5")}, nil
		}
		return []net.IP{net.ParseIP("203.0.113.10")}, nil
	}
	t.Cleanup(func() { lookupSubscriptionIP = oldLookup })

	tlsCfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsCfg.ServerName = "example.com"
	old := subscriptionClient.Transport
	subscriptionClient.Transport = newSubscriptionTransport(nil, tlsCfg)
	t.Cleanup(func() { subscriptionClient.Transport = old })

	port := strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
	base := "https://example.com:" + port
	raw, err := Download(context.Background(), base+"/sub?token=YOUR_TOKEN")
	if err != nil || string(raw) != "proxies: []\n" {
		t.Fatalf("Download via local proxy = %q, %v", raw, err)
	}
	if len(seen) != 1 || !strings.HasPrefix(seen[0], "example.com:") {
		t.Fatalf("proxy CONNECT targets = %v", seen)
	}

	for _, link := range []string{
		"https://intranet.example.com/sub?token=YOUR_TOKEN",
		base + "/redir-local?token=YOUR_TOKEN",
		"https://127.0.0.1:" + port + "/sub?token=YOUR_TOKEN",
	} {
		before := proxyDials.Load()
		if _, err := Download(context.Background(), link); err == nil {
			t.Errorf("Download(%s) succeeded, want blocked", link)
		} else if strings.Contains(err.Error(), "YOUR_TOKEN") {
			t.Errorf("error quotes the token: %v", err)
		}
		if proxyDials.Load() != before {
			t.Errorf("blocked target %s still dialed the proxy", link)
		}
	}
}

func TestDownloadDirectStillBlocksLocalTargets(t *testing.T) {
	noProxy := func(*http.Request) (*url.URL, error) { return nil, nil }
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(srv.Close)

	oldLookup := lookupSubscriptionIP
	lookupSubscriptionIP = func(_ context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	}
	t.Cleanup(func() { lookupSubscriptionIP = oldLookup })

	old := subscriptionClient.Transport
	subscriptionClient.Transport = newSubscriptionTransport(noProxy, srv.Client().Transport.(*http.Transport).TLSClientConfig)
	t.Cleanup(func() { subscriptionClient.Transport = old })

	for _, link := range []string{
		srv.URL + "/sub?token=YOUR_TOKEN",
		"https://rebind.example.com/sub?token=YOUR_TOKEN",
	} {
		_, err := Download(context.Background(), link)
		if err == nil {
			t.Fatalf("direct Download(%s) succeeded, want blocked", link)
		}
		if strings.Contains(err.Error(), "YOUR_TOKEN") {
			t.Errorf("error quotes the token: %v", err)
		}
	}
}

func nodes(names ...string) *Source {
	src := &Source{Name: "sub"}
	for _, n := range names {
		src.Proxies = append(src.Proxies, map[string]any{"name": n, "type": "ss", "server": "203.0.113.10", "port": 8388})
	}
	return src
}

func TestRefresh(t *testing.T) {
	old := nodes("HK 01", "JP 01", "US 01")
	old.Proxies[0]["password"] = "old"
	merged, added, removed, kept := Refresh(old, nil, nodes("JP 01", "TW 01"), []string{"HK 01", "JP 01"})
	if !reflect.DeepEqual(merged.Names(), []string{"JP 01", "TW 01", "HK 01"}) {
		t.Errorf("merged = %v", merged.Names())
	}
	// the kept node keeps its old settings
	if merged.Proxies[2]["password"] != "old" {
		t.Errorf("kept node = %v", merged.Proxies[2])
	}
	if !reflect.DeepEqual(added, []string{"TW 01"}) || !reflect.DeepEqual(removed, []string{"HK 01", "US 01"}) || !reflect.DeepEqual(kept, []string{"HK 01"}) {
		t.Errorf("added %v removed %v kept %v", added, removed, kept)
	}

	// next time the kept node is not counted as removed again
	_, added, removed, kept = Refresh(merged, kept, nodes("JP 01", "TW 01"), []string{"HK 01", "JP 01"})
	if added != nil || removed != nil || !reflect.DeepEqual(kept, []string{"HK 01"}) {
		t.Errorf("again: added %v removed %v kept %v", added, removed, kept)
	}
	// and when it comes back it is the subscription's again
	merged, added, _, kept = Refresh(merged, kept, nodes("HK 01", "JP 01"), []string{"HK 01", "JP 01"})
	if !reflect.DeepEqual(added, []string{"HK 01"}) || kept != nil || len(merged.Proxies) != 2 || merged.Proxies[0]["password"] != nil {
		t.Errorf("back: added %v kept %v merged %v", added, kept, merged.Proxies)
	}

	merged.Drop([]string{"HK 01"})
	if !reflect.DeepEqual(merged.Names(), []string{"JP 01"}) {
		t.Errorf("after Drop: %v", merged.Names())
	}
}
