package turns

import (
	"net/url"
	"strings"
)

// withMonkDefaultHeaders injects Tempoo's default Monk headers for monk.party
// custom providers unless the user already configured them (case-insensitive).
func withMonkDefaultHeaders(headers []headerEntry, baseURL string) []headerEntry {
	if !isMonkGatewayBaseURL(baseURL) {
		return headers
	}
	has := func(target string) bool {
		for _, e := range headers {
			if asciiLower(e.name) == target {
				return true
			}
		}
		return false
	}
	out := make([]headerEntry, 0, len(headers)+2)
	out = append(out, headers...)
	if !has("x-monk-web-search") {
		out = append(out, headerEntry{name: "X-Monk-Web-Search", value: "off"})
	}
	if !has("x-monk-agent") {
		out = append(out, headerEntry{name: "X-Monk-Agent", value: "tempoo"})
	}
	return out
}

func isMonkGatewayBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "monk.party" || strings.HasSuffix(host, ".monk.party")
}
