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

// NetworkSettings.tsx: Proxy Settings, Prefer IPv4, Network Parameters
// and LLM Timeouts, one Card each, space-y-6 apart.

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
	timeout        float64 // the slider's value, ms, read from the setting each frame
}

// netSTest is one proxy form's test: in flight, and its result.
type netSTest struct {
	testing bool
	result  *api.NetSProxyResult
}

// netSLabelLH is the line box of a text-sm span inside a block whose
// strut is the 13px root at line-height 1.4.
const netSLabelLH = 18.2

func (a *App) settingsNetwork(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[netSPage](s, "network")
	T := i18n.T
	sec := T("settings.network.seconds", "seconds")
	sgStack(c, func() {
		// Proxy Settings
		a2Card("settings-network-proxy", c.Key("proxy"), p, func() { // a2_anchor.go
			sH3(c, p, T("settings.network.proxySettings", "Proxy Settings"), 0)
			sStack(c, sgStackY, func() {
				enabled := s.on("network.proxy.enabled")
				if sCheckbox(c.Key("proxy-enabled"), p, T("settings.network.enableProxy", "Enable Proxy"), enabled, false) {
					if enabled {
						st.proxy.result = nil
					}
					s.set("network.proxy.enabled", !enabled)
				}
				if enabled {
					a.netSProxyBlock(c, p, &st.proxy, "network.proxy")
				}
				// The in-app browser's own proxy (fx_relayproxy.go).
				custom := s.on("network.browserProxy.custom")
				if sCheckbox(c.Key("browser-proxy"), p, T("settings.network.browserProxy", "Separate proxy for the in-app browser"), custom, false) {
					st.browser.result = nil
					s.set("network.browserProxy.custom", !custom)
				}
				if custom {
					a.netSProxyBlock(c, p, &st.browser, "network.browserProxy")
				}
			})
		})

		if a.swClientOnly() { // the rest is the backend's
			a.netSRoutesCard(c, p)
			return
		}

		// Prefer IPv4
		sCard(c.Key("ipv4"), p, func() {
			sH3(c, p, T("settings.network.preferIpv4", "Prefer IPv4"), 0)
			s.netSCheckRow(c, p, "network.preferIpv4", T("settings.network.preferIpv4", "Prefer IPv4"),
				T("settings.network.preferIpv4Desc", ""), ui.Center)
		})

		// Network Parameters
		a2Card("settings-network-parameters", c.Key("params"), p, func() { // a2_anchor.go
			sH3(c, p, T("settings.network.networkParameters", "Network Parameters"), 0)
			sStack(c, sgStackY, func() {
				ui.Column(c).Children(func() {
					st.timeout = s.num("network.timeout")
					label := T("settings.network.requestTimeout", "Request Timeout") + ": " +
						strconv.FormatFloat(st.timeout/1000, 'f', -1, 64) + " " + sec
					sLabel(c, p, label).Margin(0, 0, sgFieldY, 0)
					if netSSlider(c, p, "timeout", T("settings.network.requestTimeout", "Request Timeout"), &st.timeout, 5000, 120000, 5000) {
						s.set("network.timeout", st.timeout)
					}
					netSScale(c, p, "5 "+sec, "60 "+sec, "120 "+sec)
				})
				ui.Column(c).Children(func() {
					sFieldLabel(c, p, T("settings.network.retryAttempts", "Retry Attempts"))
					s.netSNumber(c, p, "network.retryAttempts", T("settings.network.retryAttempts", "Retry Attempts"), "", 0, 10, 1)
					sDesc(c, p, T("settings.network.retryAttemptsDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
				})
				ui.Column(c).Children(func() {
					sFieldLabel(c, p, T("settings.network.customUserAgent", "Custom User Agent"))
					s.netSInput(c, p, "network.userAgent", T("settings.network.customUserAgentPlaceholder", ""), false, false)
					sDesc(c, p, T("settings.network.customUserAgentDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
				})
				ui.Column(c).Children(func() {
					sFieldLabel(c, p, T("settings.network.caCertPath", "CA Certificate Path"))
					s.netSInput(c, p, "network.caCertPath", T("settings.network.caCertPathPlaceholder", ""), false, false)
					sDesc(c, p, T("settings.network.caCertPathDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
				})
			})
		})

		// LLM Timeouts: seconds in the field, ms in the setting.
		a2Card("settings-network-llm", c.Key("llm"), p, func() { // a2_anchor.go
			sH3(c, p, T("settings.network.llmTimeouts", "LLM Timeouts"), 0)
			sStack(c, sgStackY, func() {
				ui.Column(c).Children(func() {
					sFieldLabel(c, p, T("settings.network.llmTimeout", "LLM Timeout"))
					s.netSNumber(c, p, "network.llmTimeout", T("settings.network.llmTimeout", "LLM Timeout"), "", 0, 3600, 1000)
					sDesc(c, p, T("settings.network.llmTimeoutDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
				})
				ui.Column(c).Children(func() {
					sFieldLabel(c, p, T("settings.network.streamIdleTimeout", "Stream Idle Timeout"))
					s.netSNumber(c, p, "network.streamIdleTimeout", T("settings.network.streamIdleTimeout", "Stream Idle Timeout"), "", 0, 3600, 1000)
					sDesc(c, p, T("settings.network.streamIdleTimeoutDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
				})
				// server-go toolmodel.CallTimeout; a slow tool model was cut
				// off by the fixed limits (Discord: saber_er).
				ui.Column(c).Children(func() {
					sFieldLabel(c, p, T("settings.network.toolModelTimeout", "Tool model timeout (seconds)"))
					s.netSNumber(c, p, "network.toolModelTimeout", T("settings.network.toolModelTimeout", "Tool model timeout (seconds)"), "", 0, 3600, 1000)
					sDesc(c, p, T("settings.network.toolModelTimeoutDesc", ""), 0).Margin(sgTextY, 0, 0, 0)
				})
				s.netSCheckRow(c, p, "network.requestLog", T("settings.network.requestLog", "Request Log"),
					T("settings.network.requestLogDesc", ""), ui.Start)
			})
		})

		a.netSRoutesCard(c, p)
	})
}

// netSRoutesCard is Remote computers: the roads a remote computer's tunnel
// may take (fx_remoteroutes.go). The last road left on can't be switched
// off.
func (a *App) netSRoutesCard(c *ui.Context, p *theme.Palette) {
	s, T := &a.sw, i18n.T
	a2Card("settings-network-remote-routes", c.Key("routes"), p, func() { // a2_anchor.go
		sH3(c, p, T("settings.network.remoteRoutes", "Remote computers"), 0)
		sStack(c, sgFieldY, func() {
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
				locked := on[k] && n == 1
				if sCheckbox(c.Key("route-"+k), p, labels[k], on[k], locked) && !locked {
					s.set(fxRoutesPath+k, !on[k])
				}
			}
		})
	})
}

// netSProxyBlock is the indented proxy form: space-y-4 border-l-2
// border-blue-200 pl-4 ml-2.
// prefix is the settings path of the proxy it edits: network.proxy, or
// network.browserProxy, whose types add "direct" (no proxy).
func (a *App) netSProxyBlock(c *ui.Context, p *theme.Palette, st *netSTest, prefix string) {
	s := &a.sw
	T := i18n.T
	edge := ui.Hex("#bfdbfe")
	if p.Dark {
		edge = ui.Hex("#bfdbfe").Alpha(0.35)
	}
	browser := prefix == "network.browserProxy"
	typ := s.str(prefix + ".type")
	system := typ == "system"
	direct := browser && typ == "direct"
	ui.Column(c.Key(prefix+"-block")).Gap(sgStackY).Margin(0, 0, 0, sgSubformX).Padding(0, 0, 0, sgSubformPadX).
		BorderWidth(0, 0, 0, sgSubformRule).BorderColor(edge).Children(func() {
		ui.Column(c).Children(func() {
			sFieldLabel(c, p, T("settings.network.proxyType", "Proxy Type"))
			var opts []selOpt
			if browser {
				opts = append(opts, selOpt{"direct", T("settings.network.proxyTypeDirect", "No proxy")})
			}
			opts = append(opts, []selOpt{
				{"http", "HTTP"}, {"https", "HTTPS"}, {"socks5", "SOCKS5"},
				{"system", T("settings.network.proxyTypeSystem", "Follow system proxy")},
			}...)
			if v, ok := netSNativeSelect(c, p, prefix+"-type", typ, opts); ok {
				st.result = nil
				s.set(prefix+".type", v)
			}
			if system {
				sDesc(c, p, T("settings.network.proxyTypeSystemHint", ""), 0).Margin(sgFieldY, 0, 0, 0)
			}
		})
		if direct {
			return
		}
		if !system {
			netSGrid2(c, func() {
				sFieldLabel(c, p, T("settings.network.proxyServer", "Proxy Server"))
				s.netSInput(c, p, prefix+".host", T("settings.networkUi.hostPlaceholder", "e.g. 127.0.0.1"), false, false)
			}, func() {
				sFieldLabel(c, p, T("settings.network.port", "Port"))
				s.netSNumber(c, p, prefix+".port", T("settings.network.port", "Port"), T("settings.networkUi.portPlaceholder", "e.g. 8080"), 1, 65535, 1)
			})
			user, pass := T("settings.network.username", "Username"), T("settings.network.password", "Password")
			netSGrid2(c, func() {
				sFieldLabel(c, p, user)
				s.netSInput(c, p, prefix+".username", user, false, true)
			}, func() {
				sFieldLabel(c, p, pass)
				s.netSInput(c, p, prefix+".password", pass, true, true)
			})
		}
		if !browser {
			ui.Column(c).Children(func() {
				sFieldLabel(c, p, T("settings.network.proxyBypass", "Bypass Proxy (Optional)"))
				s.netSInput(c, p, prefix+".bypass", T("settings.network.proxyBypassPlaceholder", "e.g. *.corp.internal, 100.64.0.0/10"), false, true)
				sDesc(c, p, T("settings.network.proxyBypassHint", "Private LAN addresses (10/8, 172.16/12, 192.168/16, .local/.internal) try a direct connection first and use the proxy if that fails; loopback and NO_PROXY always connect directly."), 0).Margin(sgTextY, 0, 0, 0)
			})
		}
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
			label := T("settings.network.testProxy", "Test Proxy")
			if st.testing {
				label = T("settings.network.testingProxy", "Testing...")
			}
			off := st.testing || (!system && (s.str(prefix+".host") == "" || s.num(prefix+".port") == 0))
			if a.swClientOnly() {
				return // the backend makes the test
			}
			if sButton(c.Key("test-"+prefix), p, btnOutlineSm, label, off).Clicked() && !off {
				a.netSTestProxy(st, prefix)
			}
			if r := st.result; r != nil {
				netSResult(c, p, r)
			}
		})
	})
}

// netSGrid2 is grid grid-cols-2 gap-4 of two columns.
func netSGrid2(c *ui.Context, left, right func()) {
	ui.Row(c).Gap(sgStackY).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(left)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(right)
	})
}

// netSResult is the test's text-sm green-600 / red-600 verdict, the
// country's flag after it.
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
				FontSize(textSm).LineHeight(lhSm).TextColor(col)
			if r.CountryFlag != "" {
				ui.Box(c).Size(13, 13).Justify(ui.Center).AlignItems(ui.Center).Children(func() { polTwemoji(c, r.CountryFlag, textSm) }) // Twemoji (pol_twemoji.go)
			}
		})
		return
	}
	msg := T("settings.network.testProxyUnknownError", "Unknown error")
	if r.Error != nil && *r.Error != "" {
		msg = *r.Error
	}
	ui.Text(c, T("settings.network.testProxyFailed", "Proxy failed: {{message}}", "message", msg)).
		FontSize(textSm).LineHeight(lhSm).TextColor(ui.Hex("#a16e67")).MaxLines(2).Shrink(1)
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
			msg := strings.TrimSpace(err.Error())
			r = api.NetSProxyResult{OK: false, Error: &msg}
		}
		a.update(func() {
			st.testing = false
			st.result = &r
		})
	}()
}

// netSCheckRow is label.flex.gap-3 around a Checkbox and a div of its
// text-sm caption (in the root font's 18.2 line box) over a text-xs hint,
// the checkbox aligned to align.
func (s *settingsWindow) netSCheckRow(c *ui.Context, p *theme.Palette, path, label, desc string, align ui.Align) {
	on := s.on(path)
	row := ui.ButtonBase(c.Key("check-" + path)).Gap(sgCheckX).AlignItems(align).Label(label)
	row.Children(func() {
		box := ui.Box(c).Size(13, 13).Radius(4).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
		if on {
			box.Background(p.Primary).Border(1, p.Primary)
		} else {
			box.Border(1, p.Foreground.Alpha(0.5))
			if p.Dark {
				box.Background(p.Input.Alpha(0.3))
			}
		}
		box.Children(func() {
			if on {
				ui.Icon(c, siCheck).Size(11.375, 11.375).TextColor(p.PrimaryForeground)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(netSLabelLH / textSm).TextColor(p.Foreground).TextAlign(ui.Start)
			sDesc(c, p, desc, 0).TextAlign(ui.Start)
		})
	})
	if row.Clicked() {
		s.set(path, !on)
	}
}
