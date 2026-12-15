//go:build windows

package netutil

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

func loadSystemProxy() SystemProxy {
	var cfg SystemProxy
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return cfg
	}
	defer k.Close()
	if v, _, err := k.GetStringValue("AutoConfigURL"); err == nil && v != "" {
		cfg.PAC = true
	}
	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return cfg
	}
	list, _, err := k.GetStringValue("ProxyServer")
	if err != nil || list == "" {
		return cfg
	}
	if !strings.Contains(list, "=") {
		cfg.HTTP, cfg.HTTPS = list, list
	} else {
		for _, part := range strings.Split(list, ";") {
			scheme, v, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok || v == "" {
				continue
			}
			switch strings.ToLower(scheme) {
			case "http":
				cfg.HTTP = v
			case "https":
				cfg.HTTPS = v
			case "socks":
				cfg.SOCKS = v
			}
		}
	}
	if v, _, err := k.GetStringValue("ProxyOverride"); err == nil {
		for _, ex := range strings.Split(v, ";") {
			if ex = strings.TrimSpace(ex); ex != "" {
				cfg.Exceptions = append(cfg.Exceptions, ex)
			}
		}
	}
	return cfg
}
