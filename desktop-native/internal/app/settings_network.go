package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Network: the proxies and the roads to a remote computer. The timeouts
// and what a company network needs are under Advanced.

func init() {
	settingsPages["network"] = (*App).settingsNetwork
	for k, v := range map[string]any{
		"network.proxy.enabled":       false,
		"network.proxy.type":          "http",
		"network.proxy.host":          "",
		"network.proxy.port":          float64(8080),
		"network.proxy.bypass":        "",
		"network.timeout":             float64(30000),
		"network.retryAttempts":       float64(3),
		"network.llmTimeout":          float64(300000),
		"network.streamIdleTimeout":   float64(0),
		"network.toolModelTimeout":    float64(0),
		"network.requestLog":          false,
		"network.preferIpv4":          false,
		"network.browserProxy.custom": false,
		"network.browserProxy.type":   "direct",
		"network.browserProxy.host":   "",
		"network.browserProxy.port":   float64(8080),
	} {
		settingsDefaults[k] = v
	}
}

// netSPage is the section's own state: the proxy test in flight and its
// result.
type netSPage struct {
	proxy, browser netSTest
}

// netSTest is one proxy form's test: in flight, and its result.
type netSTest struct {
	testing bool
	result  *api.NetSProxyResult
}

// netAdvancedAnchors are the rows a search can jump to inside Advanced.
var netAdvancedAnchors = map[string]bool{"settings-network-parameters": true, "settings-network-llm": true}

func (a *App) settingsNetwork(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[netSPage](s, "network")
	T := i18n.T
	sgStack(c, func() {
		a2Mark(c, p, "settings-network-proxy", sGroup(c.Key("proxy"), p, T("settings.network.proxySettings", "Proxy"), func() {
			enabled := s.on("network.proxy.enabled")
			if sSwitchRow(c.Key("proxy-enabled"), p, T("settings.network.enableProxy", "Enable proxy"), "", enabled, false) {
				if enabled {
					st.proxy.result = nil
				}
				s.set("network.proxy.enabled", !enabled)
			}
			if enabled {
				a.netSProxyRows(c, p, &st.proxy, "network.proxy")
			}
			// The in-app browser's own proxy (fx_relayproxy.go).
			custom := s.on("network.browserProxy.custom")
			if sSwitchRow(c.Key("browser-proxy"), p, T("settings.network.browserProxy", "Separate proxy for the in-app browser"), "", custom, false) {
				st.browser.result = nil
				s.set("network.browserProxy.custom", !custom)
			}
			if custom {
				a.netSProxyRows(c, p, &st.browser, "network.browserProxy")
			}
		}))
		a.netSRoutes(c, p)
		if a.swClientOnly() { // the rest is the backend's
			return
		}
		sec := T("settings.network.seconds", "seconds")
		sAdvanced(c, p, "network", netAdvancedAnchors, func() {
			s.toggleRow(c, p, "", "network.preferIpv4", T("settings.network.preferIpv4", "Prefer IPv4"), T("settings.network.preferIpv4Desc", ""), false)
			s.numRow(c, p, "settings-network-parameters", "network.timeout", T("settings.network.requestTimeout", "Request timeout"), "", sec, 5, 120, 1000)
			s.numRow(c, p, "", "network.retryAttempts", T("settings.network.retryAttempts", "Retry attempts"), "", "", 0, 10, 1)
			// Seconds in the field, ms in the setting.
			s.numRow(c, p, "settings-network-llm", "network.llmTimeout", T("settings.network.llmTimeout", "Time to first response"),
				T("settings.network.llmTimeoutDesc", ""), sec, 0, 3600, 1000)
			s.numRow(c, p, "", "network.streamIdleTimeout", T("settings.network.streamIdleTimeout", "Stream idle timeout"),
				T("settings.network.streamIdleTimeoutDesc", ""), sec, 0, 3600, 1000)
			// server-go toolmodel.CallTimeout; a slow tool model was cut
			// off by the fixed limits (Discord: saber_er).
			s.numRow(c, p, "", "network.toolModelTimeout", T("settings.network.toolModelTimeout", "Tool model timeout"),
				T("settings.network.toolModelTimeoutDesc", ""), sec, 0, 3600, 1000)
			s.textRow(c, p, "", "network.userAgent", T("settings.network.customUserAgent", "Custom User-Agent"), "",
				T("settings.network.customUserAgentPlaceholder", ""), false, false)
			s.textRow(c, p, "", "network.caCertPath", T("settings.network.caCertPath", "CA certificates"),
				T("settings.network.caCertPathDesc", ""), T("settings.network.caCertPathPlaceholder", ""), false, false)
			s.toggleRow(c, p, "", "network.requestLog", T("settings.network.requestLog", "Log network requests"), T("settings.network.requestLogDesc", ""), false)
		})
	})
}

// netSRoutes is Remote computers: the roads a remote computer's tunnel
// may take (fx_remoteroutes.go). The last road left on can't be switched
// off.
func (a *App) netSRoutes(c *ui.Context, p *theme.Palette) {
	s, T := &a.sw, i18n.T
	a2Mark(c, p, "settings-network-remote-routes", sGroup(c.Key("routes"), p, T("settings.network.remoteRoutes", "Remote computers"), func() {
		keys := []string{"lan", "tailnet", "relay"}
		on := map[string]bool{}
		n := 0
		for _, k := range keys {
			v, ok := s.get(fxRoutesPath + k).(bool)
			on[k] = !ok || v
			if on[k] {
				n++
			}
		}
		labels := map[string]string{
			"lan":     T("settings.network.remoteRoutesLan", "Local network"),
			"tailnet": T("settings.network.remoteRoutesTailnet", "Tailscale / VPN"),
			"relay":   T("settings.network.remoteRoutesRelay", "Encrypted relay"),
		}
		for _, k := range keys {
			if sSwitchRow(c.Key("route-"+k), p, labels[k], "", on[k], on[k] && n == 1) {
				s.set(fxRoutesPath+k, !on[k])
			}
		}
	}))
}

// netSProxyRows is a proxy's form, rows under its switch.
// prefix is the settings path of the proxy it edits: network.proxy, or
// network.browserProxy, whose types add "direct" (no proxy).
func (a *App) netSProxyRows(c *ui.Context, p *theme.Palette, st *netSTest, prefix string) {
	s := &a.sw
	T := i18n.T
	browser := prefix == "network.browserProxy"
	typ := s.str(prefix + ".type")
	system := typ == "system"
	direct := browser && typ == "direct"
	optional := T("settings.speechProviders.optional", "Optional")
	spec := sRowSpec{title: T("settings.network.proxyType", "Proxy type"), control: func() {
		var opts []selOpt
		if browser {
			opts = append(opts, selOpt{"direct", T("settings.network.proxyTypeDirect", "No proxy")})
		}
		opts = append(opts, []selOpt{
			{"http", "HTTP"}, {"https", "HTTPS"}, {"socks5", "SOCKS5"},
			{"system", T("settings.network.proxyTypeSystem", "Follow system proxy")},
		}...)
		ui.Column(c).MinWidth(160).AlignItems(ui.Stretch).Children(func() {
			if v, ok := netSNativeSelect(c, p, prefix+"-type", typ, opts); ok {
				st.result = nil
				s.set(prefix+".type", v)
			}
		})
	}}
	if system {
		spec.desc = T("settings.network.proxyTypeSystemHint", "")
	}
	sRowOf(c.Key(prefix+"-type-row"), p, spec)
	if direct {
		return
	}
	if !system {
		// Host and port are one address, so they share a row.
		sRowOf(c.Key(prefix+"-server"), p, sRowSpec{title: T("settings.network.proxyServer", "Proxy server"), control: func() {
			s.netSInput(c, p, prefix+".host", T("settings.networkUi.hostPlaceholder", "e.g. 127.0.0.1"), false, false).Width(sTextW - 64 - sgIconX)
			s.netSNumber(c, p, prefix+".port", T("settings.network.port", "Port"), T("settings.networkUi.portPlaceholder", "e.g. 8080"), 1, 65535, 1).Width(64)
		}})
		s.textRow(c, p, "", prefix+".username", T("settings.network.username", "Username"), "", optional, false, true)
		s.textRow(c, p, "", prefix+".password", T("settings.network.password", "Password"), "", optional, true, true)
	}
	if !browser {
		sRowOf(c.Key(prefix+"-bypass"), p, sRowSpec{title: T("settings.network.proxyBypass", "Bypass proxy"), desc: T("settings.network.proxyBypassHint", ""), below: func() {
			s.netSInput(c, p, prefix+".bypass", T("settings.network.proxyBypassPlaceholder", "e.g. *.corp.example, 100.64.0.0/10"), false, true).FillWidth()
		}})
	}
	if a.swClientOnly() {
		return // the backend makes the test
	}
	title := T("settings.network.testProxy", "Test proxy")
	sgRowFree(c.Key(prefix+"-test"), p, func() {
		sLabel(c, p, title)
		if r := st.result; r != nil {
			netSResult(c, p, r)
		}
	}, func() {
		label := T("settings.speechProviders.test", "Test")
		if st.testing {
			label = T("settings.network.testingProxy", "Testing…")
		}
		off := st.testing || (!system && (s.str(prefix+".host") == "" || s.num(prefix+".port") == 0))
		if sButton(c.Key("test-"+prefix), p, btnOutlineSm, label, off).Clicked() && !off {
			a.netSTestProxy(st, prefix)
		}
	})
}

// netSResult is the test's verdict, the country's flag after it.
func netSResult(c *ui.Context, p *theme.Palette, r *api.NetSProxyResult) {
	T := i18n.T
	if r.OK {
		lat := "-"
		if r.LatencyMs != nil {
			lat = strconv.FormatInt(*r.LatencyMs, 10)
		}
		col := ui.Hex("#709476")
		ui.Row(c).AlignItems(ui.Center).Gap(sgTextY).Children(func() {
			ui.Text(c, T("settings.network.testProxySuccess", "Proxy OK · {{latency}} ms {{ip}}", "latency", lat, "ip", r.IP)).
				FontSize(textXs).LineHeight(lhXs).TextColor(col)
			if r.CountryFlag != "" {
				ui.Box(c).Size(13, 13).Justify(ui.Center).AlignItems(ui.Center).Children(func() { polTwemoji(c, r.CountryFlag, textSm) }) // Twemoji (pol_twemoji.go)
			}
		})
		return
	}
	msg := T("settings.network.testProxyUnknownError", "Unknown proxy test error")
	if r.Error != nil && *r.Error != "" {
		msg = *r.Error
	}
	ui.Text(c, T("settings.network.testProxyFailed", "Proxy failed: {{message}}", "message", msg)).
		FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).MaxLines(3).Shrink(1)
}

// netSTestProxy is handleTestProxy: the proxy as it is edited goes to
// /api/settings/test-proxy.
func (a *App) netSTestProxy(st *netSTest, prefix string) {
	s := &a.sw
	enabled := s.on(prefix + ".enabled")
	if prefix == "network.browserProxy" {
		enabled = true // its block shows only with a proxy type
	}
	proxy := map[string]any{
		"enabled": enabled,
		"type":    s.str(prefix + ".type"),
		"host":    s.str(prefix + ".host"),
		"port":    s.num(prefix + ".port"),
	}
	for _, k := range []string{"username", "password"} {
		if v := s.str(prefix + "." + k); v != "" {
			proxy[k] = v
		}
	}
	st.testing, st.result = true, nil
	client := a.client
	go func() {
		var r api.NetSProxyResult
		var err error
		if client == nil {
			err = context.Canceled
		} else {
			ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
			r, err = client.NetSTestProxy(ctx, proxy)
			cancel()
		}
		if err != nil {
			msg := strings.TrimSpace(d6ErrText(err))
			r = api.NetSProxyResult{OK: false, Error: &msg}
		}
		a.update(func() {
			st.testing = false
			st.result = &r
		})
	}()
}
