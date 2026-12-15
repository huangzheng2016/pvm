package netutil

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

// SystemProxy holds the static proxy settings reported by the OS.
type SystemProxy struct {
	HTTP       string
	HTTPS      string
	SOCKS      string
	Exceptions []string
	PAC        bool
}

// PrimarySystemProxy returns the system's static HTTP/HTTPS proxy as host:port
// and whether a proxy auto-config (PAC) script is enabled.
func PrimarySystemProxy() (server string, pac bool) {
	cfg := loadSystemProxy()
	if s := firstNonEmpty(cfg.HTTPS, cfg.HTTP); s != "" {
		return s, cfg.PAC
	}
	return "", cfg.PAC
}

// ProxyFunc returns a request proxy selector using HTTPS_PROXY, HTTP_PROXY or
// ALL_PROXY (honoring NO_PROXY), falling back to the OS static proxy when none
// of those environment variables is set.
func ProxyFunc() (func(*http.Request) (*url.URL, error), error) {
	return proxyFuncFrom(os.Getenv, loadSystemProxy)
}

func hasEnvProxy(getenv func(string) string) bool {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if getenv(k) != "" {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func proxyFuncFrom(getenv func(string) string, loadSys func() SystemProxy) (func(*http.Request) (*url.URL, error), error) {
	if hasEnvProxy(getenv) {
		cfg := &httpproxy.Config{
			HTTPProxy:  firstNonEmpty(getenv("HTTP_PROXY"), getenv("http_proxy")),
			HTTPSProxy: firstNonEmpty(getenv("HTTPS_PROXY"), getenv("https_proxy")),
			NoProxy:    firstNonEmpty(getenv("NO_PROXY"), getenv("no_proxy")),
			CGI:        getenv("REQUEST_METHOD") != "",
		}
		if cfg.HTTPProxy == "" && cfg.HTTPSProxy == "" {
			all := firstNonEmpty(getenv("ALL_PROXY"), getenv("all_proxy"))
			cfg.HTTPProxy, cfg.HTTPSProxy = all, all
		}
		return requestProxyFunc(cfg.ProxyFunc()), nil
	}
	fn, err := loadSys().proxyFunc()
	if err != nil || fn != nil {
		return fn, err
	}
	return requestProxyFunc(httpproxy.FromEnvironment().ProxyFunc()), nil
}

func requestProxyFunc(fn func(*url.URL) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) { return fn(req.URL) }
}

func (s SystemProxy) proxyFunc() (func(*http.Request) (*url.URL, error), error) {
	httpURL, err := parseStaticProxy(s.HTTP, "http")
	if err != nil {
		return nil, err
	}
	httpsURL, err := parseStaticProxy(s.HTTPS, "http")
	if err != nil {
		return nil, err
	}
	socksURL, err := parseStaticProxy(s.SOCKS, "socks5")
	if err != nil {
		return nil, err
	}
	if httpURL == nil && httpsURL == nil && socksURL == nil {
		if s.PAC {
			return nil, errors.New("the system uses a proxy script (PAC) that pvm cannot read; set HTTPS_PROXY explicitly")
		}
		return nil, nil
	}
	return func(req *http.Request) (*url.URL, error) {
		if matchProxyException(req.URL.Hostname(), s.Exceptions) {
			return nil, nil
		}
		if req.URL.Scheme == "https" {
			if u := firstProxyURL(httpsURL, httpURL, socksURL); u != nil {
				return u, nil
			}
		}
		return firstProxyURL(httpURL, httpsURL, socksURL), nil
	}, nil
}

func firstProxyURL(urls ...*url.URL) *url.URL {
	for _, u := range urls {
		if u != nil {
			return u
		}
	}
	return nil
}

func parseStaticProxy(server, scheme string) (*url.URL, error) {
	if server == "" {
		return nil, nil
	}
	raw := server
	if !strings.Contains(raw, "://") {
		raw = scheme + "://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("the system proxy %q is not host:port; set HTTPS_PROXY", server)
	}
	return u, nil
}

// matchProxyException matches host against simple hostnames, domain suffixes
// ("*.example.com" or "example.com"), IPv4/IPv6 CIDRs and "<local>".
func matchProxyException(host string, exceptions []string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	for _, raw := range exceptions {
		ex := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		if ex == "" {
			continue
		}
		if ex == "<local>" {
			if !strings.Contains(h, ".") {
				return true
			}
			continue
		}
		if ip != nil && strings.Contains(ex, "/") {
			if _, n, err := net.ParseCIDR(ex); err == nil && n.Contains(ip) {
				return true
			}
			continue
		}
		if ip != nil && ip.Equal(net.ParseIP(strings.Trim(ex, "[]"))) {
			return true
		}
		ex = strings.TrimPrefix(ex, "*.")
		ex = strings.TrimPrefix(ex, ".")
		if ex != "" && (h == ex || strings.HasSuffix(h, "."+ex)) {
			return true
		}
	}
	return false
}
