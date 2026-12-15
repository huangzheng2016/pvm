//go:build darwin

package netutil

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseScutilProxy(t *testing.T) {
	cfg := parseScutilProxy(`<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : 192.168.0.0/16
    3 : corp.example.com
  }
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}
`)
	if cfg.HTTP != "127.0.0.1:7890" || cfg.HTTPS != "127.0.0.1:7890" || cfg.SOCKS != "127.0.0.1:7891" || cfg.PAC {
		t.Fatalf("parsed proxy = %+v", cfg)
	}
	wantEx := []string{"*.local", "169.254/16", "192.168.0.0/16", "corp.example.com"}
	if !reflect.DeepEqual(cfg.Exceptions, wantEx) {
		t.Fatalf("exceptions = %v, want %v", cfg.Exceptions, wantEx)
	}

	pacOnly := parseScutilProxy(`<dictionary> {
  HTTPEnable : 0
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://example.com/proxy.pac
}
`)
	if pacOnly.HTTP != "" || pacOnly.HTTPS != "" || pacOnly.SOCKS != "" || !pacOnly.PAC {
		t.Fatalf("PAC-only proxy = %+v", pacOnly)
	}
	if _, err := pacOnly.proxyFunc(); err == nil || !strings.Contains(err.Error(), "HTTPS_PROXY") {
		t.Fatalf("PAC-only error = %v", err)
	}
}
