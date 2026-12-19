package image

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

// Loopback proxy addresses must be rewritten for the build VM's slirp network.
type ProxyConfig struct {
	HTTPProxy    string
	HTTPSProxy   string
	AllProxy     string
	NoProxy      string
	KeepLoopback bool // when true, keep 127.0.0.1 untouched (used with SSH -R reverse proxy)
}

func (p ProxyConfig) enabled() bool {
	return p.HTTPProxy != "" || p.HTTPSProxy != "" || p.AllProxy != ""
}

func (p ProxyConfig) normalized() ProxyConfig {
	if p.KeepLoopback {
		return p
	}
	p.HTTPProxy = rewriteProxyURL(p.HTTPProxy)
	p.HTTPSProxy = rewriteProxyURL(p.HTTPSProxy)
	p.AllProxy = rewriteProxyURL(p.AllProxy)
	return p
}

func ProxyConfigFromEnv() ProxyConfig {
	return ProxyConfig{
		HTTPProxy:  rewriteProxyURL(os.Getenv("HTTP_PROXY")),
		HTTPSProxy: rewriteProxyURL(os.Getenv("HTTPS_PROXY")),
		AllProxy:   rewriteProxyURL(os.Getenv("ALL_PROXY")),
		NoProxy:    os.Getenv("NO_PROXY"),
	}
}

// rewriteProxyURL preserves scheme, credentials, port and path, changing
// only loopback proxy hosts to the address visible from the build VM.
func rewriteProxyURL(raw string) string {
	if raw == "" {
		return ""
	}
	normalized := raw
	if !strings.Contains(normalized, "://") {
		normalized = "http://" + normalized
	}
	u, err := url.Parse(normalized)
	if err != nil || u.Host == "" {
		return raw
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		host := "10.0.2.2"
		if u.Port() != "" {
			host += ":" + u.Port()
		}
		u.Host = host
	}
	return u.String()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func systemdEnv(s string) string {
	return strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%").Replace(s)
}

func (p ProxyConfig) writeProvisionEnv(b *strings.Builder) {
	p = p.normalized()
	if !p.enabled() {
		return
	}
	b.WriteString("pvm_build_umask=$(umask)\numask 077\ncat > /run/pvm-build-proxy.env <<'EOF'\n")
	for _, item := range [][2]string{
		{"HTTP_PROXY", p.HTTPProxy},
		{"HTTPS_PROXY", p.HTTPSProxy},
		{"ALL_PROXY", p.AllProxy},
		{"NO_PROXY", p.NoProxy},
		{"http_proxy", p.HTTPProxy},
		{"https_proxy", p.HTTPSProxy},
		{"all_proxy", p.AllProxy},
		{"no_proxy", p.NoProxy},
	} {
		fmt.Fprintf(b, "export %s=%s\n", item[0], shellQuote(item[1]))
	}
	b.WriteString("EOF\nsource /run/pvm-build-proxy.env\n")
	b.WriteString("mkdir -p /etc/systemd/system/docker.service.d\n")
	b.WriteString("cat > /etc/systemd/system/docker.service.d/pvm-proxy.conf <<'EOF'\n")
	b.WriteString("[Service]\n")
	fmt.Fprintf(b, "Environment=\"HTTP_PROXY=%s\" \"HTTPS_PROXY=%s\" \"ALL_PROXY=%s\" \"NO_PROXY=%s\"\n",
		systemdEnv(p.HTTPProxy), systemdEnv(p.HTTPSProxy), systemdEnv(p.AllProxy), systemdEnv(p.NoProxy))
	fmt.Fprintf(b, "Environment=\"http_proxy=%s\" \"https_proxy=%s\" \"all_proxy=%s\" \"no_proxy=%s\"\n",
		systemdEnv(p.HTTPProxy), systemdEnv(p.HTTPSProxy), systemdEnv(p.AllProxy), systemdEnv(p.NoProxy))
	b.WriteString("EOF\numask \"$pvm_build_umask\"\nunset pvm_build_umask\n")
}

// writeSnapProxy points snapd at the build proxy; writeCleanup unsets it.
func (p ProxyConfig) writeSnapProxy(b *strings.Builder) {
	p = p.normalized()
	if !p.enabled() {
		return
	}
	fmt.Fprintf(b, "snap set system proxy.http=%s proxy.https=%s\n", shellQuote(p.HTTPProxy), shellQuote(p.HTTPSProxy))
}

func (p ProxyConfig) writeCleanup(b *strings.Builder) {
	if !p.enabled() {
		return
	}
	b.WriteString("if command -v snap >/dev/null; then snap unset system proxy.http proxy.https; fi\n")
	b.WriteString("rm -f /run/pvm-build-proxy.env /etc/systemd/system/docker.service.d/pvm-proxy.conf\n")
	b.WriteString("systemctl daemon-reload || true\n")
}

func (p ProxyConfig) validate() error {
	for _, value := range []string{p.HTTPProxy, p.HTTPSProxy, p.AllProxy, p.NoProxy} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("build proxy values must not contain line breaks or NUL")
		}
	}
	return nil
}
