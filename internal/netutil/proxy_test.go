package netutil

import (
	"net/http"
	"testing"
)

func TestProxyFuncFromSystemAndEnv(t *testing.T) {
	noEnv := func(string) string { return "" }
	sys := func() SystemProxy {
		return SystemProxy{HTTPS: "127.0.0.1:7890", Exceptions: []string{"*.local", "corp.example.com", "10.0.0.0/8", "<local>"}}
	}
	fn, err := proxyFuncFrom(noEnv, sys)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://sub.example.com/sub", nil)
	u, err := fn(req)
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("system proxy for https = %v, %v", u, err)
	}
	for _, raw := range []string{"https://printer.local/", "https://git.corp.example.com/", "https://10.1.2.3/", "https://intranet/"} {
		req, _ := http.NewRequest(http.MethodGet, raw, nil)
		if u, err := fn(req); err != nil || u != nil {
			t.Fatalf("%s should bypass proxy, got %v, %v", raw, u, err)
		}
	}

	env := map[string]string{"ALL_PROXY": "socks5://127.0.0.1:1080"}
	fn, err = proxyFuncFrom(func(k string) string { return env[k] }, sys)
	if err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest(http.MethodGet, "https://sub.example.com/sub", nil)
	u, err = fn(req)
	if err != nil || u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("ALL_PROXY = %v, %v", u, err)
	}
}

func TestSystemProxySOCKSAndPAC(t *testing.T) {
	fn, err := (SystemProxy{SOCKS: "127.0.0.1:7891"}).proxyFunc()
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://sub.example.com/sub", nil)
	u, err := fn(req)
	if err != nil || u == nil || u.String() != "socks5://127.0.0.1:7891" {
		t.Fatalf("SOCKS system proxy = %v, %v", u, err)
	}

	if _, err := (SystemProxy{PAC: true}).proxyFunc(); err == nil {
		t.Fatal("PAC-only system proxy must return an explicit error")
	}
}
