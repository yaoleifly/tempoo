package app

import (
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	monkGatewayBaseURL = "https://monk.party/v1"
	monkAccountURL     = "https://monk.party/me/"
	provMonkIconID     = "monk"
)

// provMonkIcon is a minimal geometric emblem for Monk / Tempoo (temple arch + halo dot).
var provMonkIcon = ui.MustParseSVG([]byte(
	`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor">` +
		`<circle cx="12" cy="5.5" r="2.25"/>` +
		`<path fill-rule="evenodd" d="M12 9c-4.4 0-7.5 2.9-7.5 7.2V19a1.5 1.5 0 0 0 1.5 1.5h12a1.5 1.5 0 0 0 1.5-1.5v-2.8C19.5 11.9 16.4 9 12 9zm0 3.2c-1.8 0-3.2 1.4-3.2 3.3V18h6.4v-2.5c0-1.9-1.4-3.3-3.2-3.3z"/>` +
		`</svg>`,
))

// provAtMonkGateway reports whether baseURL points to monk.party.
func provAtMonkGateway(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "monk.party" || strings.HasSuffix(host, ".monk.party")
}
