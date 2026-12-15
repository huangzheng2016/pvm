package proxyimport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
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
	old := subscriptionClient.Transport
	subscriptionClient.Transport = srv.Client().Transport
	t.Cleanup(func() { subscriptionClient.Transport = old })
	return srv.URL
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
