package providers

import (
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/sysproxy"
)

// defaultNoProxyEntries are always bypassed for Alma's proxy routing and
// forwarded to child processes (MCP stdio servers) so local and LAN services
// (Ollama, vLLM, self-hosted OpenAI-compatible gateways on 192.168.x.x /
// 10.x.x.x / 172.16-31.x.x) never stall through an upstream proxy
// (Discord: yuancjun).
var defaultNoProxyEntries = []string{
	"localhost",
	"127.0.0.1",
	"::1",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"fc00::/7",
	"fe80::/10",
	".local",
	".internal",
}

func normalizeHostForBypass(host string) string {
	h := strings.TrimSpace(strings.ToLower(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i]
	}
	h = strings.TrimSuffix(h, ".")
	return h
}

// isPrivateOrLocalHost reports whether host is loopback, RFC1918 private LAN,
// link-local, unique-local IPv6, or a .local/.internal hostname.
func isPrivateOrLocalHost(host string) bool {
	h := normalizeHostForBypass(host)
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		switch {
		case ip4[0] == 127: // 127.0.0.0/8 loopback
			return true
		case ip4[0] == 0: // 0.0.0.0/8 unspecified
			return true
		case ip4[0] == 10: // 10.0.0.0/8 RFC1918
			return true
		case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31: // 172.16.0.0/12 RFC1918
			return true
		case ip4[0] == 192 && ip4[1] == 168: // 192.168.0.0/16 RFC1918
			return true
		case ip4[0] == 169 && ip4[1] == 254: // 169.254.0.0/16 link-local
			return true
		}
		return false
	}
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsPrivate()
}

func splitBypassEntries(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

func padShortIPv4CIDR(s string) string {
	ip, bits, ok := strings.Cut(s, "/")
	if !ok || strings.Contains(ip, ":") || strings.Count(ip, ".") >= 3 {
		return s
	}
	for strings.Count(ip, ".") < 3 {
		ip += ".0"
	}
	return ip + "/" + bits
}

func bypassDefaultPort(scheme string) int {
	switch strings.ToLower(scheme) {
	case "https", "wss":
		return 443
	default:
		return 80
	}
}

func matchGlob(pattern, s string) bool {
	for len(pattern) > 0 {
		switch pattern[0] {
		case '*':
			for len(pattern) > 0 && pattern[0] == '*' {
				pattern = pattern[1:]
			}
			if pattern == "" {
				return true
			}
			for i := 0; i <= len(s); i++ {
				if matchGlob(pattern, s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if s == "" {
				return false
			}
			pattern, s = pattern[1:], s[1:]
		default:
			if s == "" || s[0] != pattern[0] {
				return false
			}
			pattern, s = pattern[1:], s[1:]
		}
	}
	return s == ""
}

func matchesBypassRule(raw, scheme, host string, port int, ip net.IP) bool {
	entry := strings.ToLower(strings.TrimSpace(raw))
	if entry == "" || entry == "<-loopback>" {
		return false
	}
	if entry == "*" {
		return true
	}
	if entry == "<local>" {
		return ip == nil && !strings.Contains(host, ".")
	}
	if i := strings.Index(entry, "://"); i >= 0 {
		entryScheme := entry[:i]
		if entryScheme != scheme {
			return false
		}
		entry = entry[i+3:]
	}
	// Strip any path suffix.
	if i := strings.IndexByte(entry, '/'); i >= 0 {
		// Distinguish CIDR (ip/bits) from URL path.
		if _, _, err := net.ParseCIDR(padShortIPv4CIDR(entry)); err != nil {
			entry = entry[:i]
		}
	}
	if strings.Contains(entry, "/") {
		_, ipNet, err := net.ParseCIDR(padShortIPv4CIDR(entry))
		if err != nil {
			return false
		}
		return ip != nil && ipNet.Contains(ip)
	}
	entryPort := 0
	if strings.HasPrefix(entry, "[") {
		if end := strings.IndexByte(entry, ']'); end > 0 {
			rest := entry[end+1:]
			entry = entry[1:end]
			if strings.HasPrefix(rest, ":") {
				n, err := strconv.Atoi(rest[1:])
				if err != nil {
					return false
				}
				entryPort = n
			}
		}
	} else if strings.Count(entry, ":") == 1 {
		h, p, _ := strings.Cut(entry, ":")
		n, err := strconv.Atoi(p)
		if err != nil {
			return false
		}
		entry, entryPort = h, n
	}
	if entryPort != 0 && entryPort != port {
		return false
	}
	entry = strings.TrimSuffix(entry, ".")
	if entry == "" {
		return false
	}
	if entryIP := net.ParseIP(entry); entryIP != nil {
		return ip != nil && ip.Equal(entryIP)
	}
	if strings.HasPrefix(entry, "*.") {
		base := entry[2:]
		return base != "" && (host == base || strings.HasSuffix(host, "."+base))
	}
	if strings.ContainsAny(entry, "*?") {
		return matchGlob(entry, host)
	}
	base := strings.TrimPrefix(entry, ".")
	return base != "" && (host == base || strings.HasSuffix(host, "."+base))
}

func matchesBypassList(u *url.URL, list string) bool {
	if u == nil || strings.TrimSpace(list) == "" {
		return false
	}
	host := normalizeHostForBypass(u.Hostname())
	if host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "ws":
		scheme = "http"
	case "wss":
		scheme = "https"
	}
	port := bypassDefaultPort(scheme)
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			port = n
		}
	}
	ip := net.ParseIP(host)
	for _, entry := range splitBypassEntries(list) {
		if matchesBypassRule(entry, scheme, host, port, ip) {
			return true
		}
	}
	return false
}

// shouldBypassProxyURL reports whether requests to u must skip the proxy
// (while still keeping custom CA and IPv4 preferences). Loopback, RFC1918
// LAN / link-local / .local / .internal hosts, process NO_PROXY / no_proxy,
// and Settings → Network's network.proxy.bypass all bypass the proxy.
func shouldBypassProxyURL(u *url.URL, customBypass string) bool {
	if u == nil {
		return false
	}
	if isPrivateOrLocalHost(u.Hostname()) {
		return true
	}
	if matchesBypassList(u, os.Getenv("NO_PROXY")) || matchesBypassList(u, os.Getenv("no_proxy")) {
		return true
	}
	if customBypass != "" && matchesBypassList(u, customBypass) {
		return true
	}
	return false
}

// bypassProxy applies the proxy bypass to s for a request to u. A host
// bypassed only for being on the LAN (no bypass rule of the user's or
// NO_PROXY names it) keeps the proxy as LANFallback: tried when the
// direct connection fails. When network.proxy.enabled is not explicitly
// configured and the host is not bypassed, falls back to environment
// proxies via sysproxy.FromEnv (matching type:"system").
func (s *netSettings) bypassProxy(u *url.URL) {
	if shouldBypassProxyURL(u, s.Proxy.Bypass) {
		p := s.Proxy
		s.Proxy = proxySettings{}
		if !p.Enabled || p.Type == "system" || isLoopbackHost(u.Hostname()) || !isPrivateOrLocalHost(u.Hostname()) {
			return
		}
		if matchesBypassList(u, os.Getenv("NO_PROXY")) || matchesBypassList(u, os.Getenv("no_proxy")) || (p.Bypass != "" && matchesBypassList(u, p.Bypass)) {
			return
		}
		s.LANFallback = p
		return
	}
	if !s.Proxy.Enabled && !s.Proxy.Explicit {
		s.applyEnvProxyFallback(u)
	}
}

// applyEnvProxyFallback resolves HTTP_PROXY/HTTPS_PROXY/ALL_PROXY/SOCKS_SERVER
// via sysproxy.FromEnv without caching so env changes take effect immediately.
// Callers must have already checked shouldBypassProxyURL. A name without a
// dot (http://ollama:11434 beside Alma in Docker, http://nas) is on the
// user's own network: direct.
func (s *netSettings) applyEnvProxyFallback(u *url.URL) {
	if u == nil {
		return
	}
	if h := normalizeHostForBypass(u.Hostname()); net.ParseIP(h) == nil && !strings.Contains(h, ".") {
		return
	}
	uri := sysproxy.FromEnv(os.Getenv).For(u.String())
	if uri == "" {
		return
	}
	if p, ok := proxySettingsFromURI(uri); ok {
		p.Username, p.Password = envProxyLogin(u, p)
		s.Proxy = p
	}
}

// envProxyLogin is the user:password of the variable sysproxy.FromEnv took p
// from for u (its Proxy has none).
func envProxyLogin(u *url.URL, p proxySettings) (user, password string) {
	own := "http_proxy"
	if scheme := strings.ToLower(u.Scheme); scheme == "https" || scheme == "wss" {
		own = "https_proxy"
	}
	for _, k := range []string{"all_proxy", own, "socks_server"} {
		v := os.Getenv(k)
		if v == "" {
			v = os.Getenv(strings.ToUpper(k))
		}
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if !strings.Contains(v, "://") {
			v = "http://" + v
		}
		e, err := url.Parse(v)
		if err != nil || e.User == nil {
			continue
		}
		if from := sysproxy.ParseProxy(v, "http"); from != nil && from.Host == p.Host && from.Port == p.Port {
			password, _ = e.User.Password()
			return e.User.Username(), password
		}
	}
	return "", ""
}

// shouldBypassProxyHost checks proxy bypass given only a host (e.g. SystemProxy).
func shouldBypassProxyHost(host, customBypass string) bool {
	if isPrivateOrLocalHost(host) {
		return true
	}
	h := host
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		h = "[" + h + "]"
	}
	u := &url.URL{Scheme: "https", Host: h}
	return shouldBypassProxyURL(u, customBypass)
}

// buildChildNoProxy combines default local/private entries, process NO_PROXY,
// and the user's configured network.proxy.bypass into a deduplicated list.
func buildChildNoProxy(customBypass string) string {
	seen := map[string]bool{}
	out := make([]string, 0, len(defaultNoProxyEntries)+4)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		k := strings.ToLower(s)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, s)
	}
	for _, e := range defaultNoProxyEntries {
		add(e)
	}
	for _, raw := range []string{os.Getenv("NO_PROXY"), os.Getenv("no_proxy"), customBypass} {
		for _, e := range splitBypassEntries(raw) {
			add(e)
		}
	}
	return strings.Join(out, ",")
}

// describeProxyServer returns "scheme://host:port" with credentials stripped,
// or "" when no manual/resolved proxy is active.
func describeProxyServer(p proxySettings) string {
	if !p.Enabled || p.Host == "" || p.Port <= 0 || p.Type == "system" {
		return ""
	}
	return p.Type + "://" + proxyHostPort(p)
}
