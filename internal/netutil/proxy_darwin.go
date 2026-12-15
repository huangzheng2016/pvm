//go:build darwin

package netutil

import (
	"context"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func loadSystemProxy() SystemProxy {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return SystemProxy{}
	}
	return parseScutilProxy(string(out))
}

func parseScutilProxy(out string) SystemProxy {
	var cfg SystemProxy
	vals := map[string]string{}
	inExceptions := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if _, v, ok := strings.Cut(line, ":"); ok {
				if v = strings.TrimSpace(v); v != "" {
					cfg.Exceptions = append(cfg.Exceptions, v)
				}
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "ExceptionsList" {
			inExceptions = true
			continue
		}
		vals[k] = v
	}
	enabled := func(k string) bool {
		n, err := strconv.Atoi(vals[k])
		return err == nil && n != 0
	}
	endpoint := func(prefix string) string {
		host, port := vals[prefix+"Proxy"], vals[prefix+"Port"]
		if !enabled(prefix+"Enable") || host == "" || port == "" {
			return ""
		}
		return net.JoinHostPort(host, port)
	}
	cfg.HTTP = endpoint("HTTP")
	cfg.HTTPS = endpoint("HTTPS")
	cfg.SOCKS = endpoint("SOCKS")
	cfg.PAC = enabled("ProxyAutoConfigEnable")
	return cfg
}
