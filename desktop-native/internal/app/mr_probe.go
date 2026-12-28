package app

// Remote Access → Advanced → Relay connection → Check connection (Discord:
// EC): each hop of the remote link timed on its own, so a slow self-hosted
// relay shows where it is slow — the relay server (DNS, connect, TLS, its
// answer, its version), this computer's tunnel to it (a ping's round trip)
// and the phone's side (connected now, or when it last was). A hint line
// names the likely cause when one number stands out.

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Thresholds for the hint line, in ms.
const (
	mrProbeFarConnect = 150 // TCP connect: the relay is far from this computer
	mrProbeSlowAnswer = 250 // first byte beyond a round trip: the relay itself
	mrProbeSlowRTT    = 300 // tunnel ping
)

func (a *App) mobileRelayRunProbe(st *mobileRelayState) {
	if a.client == nil || st.probing {
		return
	}
	st.probing, st.probeErr = true, ""
	client := a.client
	go func() {
		r, err := client.MobileRelayProbe(a.ctx)
		a.update(func() {
			st.probing = false
			if err != nil {
				st.probe, st.probeErr = nil, err.Error()
				return
			}
			st.probe = r
		})
	}()
}

func mrMs(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(int(*v+0.5)) + " ms"
}

// mrVersionBefore reports whether version (1.4.0) is below major.minor.
func mrVersionBefore(version string, major, minor int) bool {
	parts := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 3)
	if len(parts) < 2 {
		return false
	}
	ma, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return ma < major || (ma == major && mi < minor)
}

// mobileRelayProbeHints is the hint lines for a probe, most telling first.
func mobileRelayProbeHints(r *api.MobileRelayProbe) []string {
	T := i18n.T
	var out []string
	allFast := true
	if rl := r.Relay; rl != nil && rl.OK {
		if rl.ConnectMs != nil && *rl.ConnectMs > mrProbeFarConnect {
			allFast = false
			out = append(out, T("settings.mobileRelay.probe.hintFar",
				"Connecting to the relay takes {{ms}}: it is far from this computer. A region close to both this computer and your phone helps the most.",
				"ms", mrMs(rl.ConnectMs)))
		}
		if rl.FirstByteMs != nil {
			rtt := 0.0
			if rl.ConnectMs != nil {
				rtt = *rl.ConnectMs
			}
			if *rl.FirstByteMs-rtt > mrProbeSlowAnswer {
				allFast = false
				out = append(out, T("settings.mobileRelay.probe.hintSlowAnswer",
					"The relay takes {{ms}} to answer: check the server's CPU and memory, or a proxy in front of it.",
					"ms", mrMs(rl.FirstByteMs)))
			}
		}
		if rl.Version != "" && mrVersionBefore(rl.Version, 1, 5) {
			out = append(out, T("settings.mobileRelay.probe.hintOld",
				"The relay is {{version}}. From 1.5 on, phones stay connected when this computer's network drops for a moment; update the relay.",
				"version", rl.Version))
		}
	} else {
		allFast = false
	}
	if t := r.Tunnel; t != nil && t.RTTMs != nil && *t.RTTMs > mrProbeSlowRTT {
		allFast = false
		out = append(out, T("settings.mobileRelay.probe.hintSlowTunnel",
			"A message from this computer takes {{ms}} to reach the relay and come back. If that is much more than the connect time above, the relay's link is saturated, usually by its bandwidth.",
			"ms", mrMs(t.RTTMs)))
	} else if t == nil || t.RTTMs == nil {
		allFast = false
	}
	if allFast {
		out = append(out, T("settings.mobileRelay.probe.hintBandwidth",
			"Every hop answers quickly. If pictures and Remote Desktop are still slow, the relay's bandwidth is the likely limit; a server billed by traffic with a higher peak helps."))
	}
	return out
}

// mobileRelayProbeBlock is the results under the Check connection link.
func (a *App) mobileRelayProbeBlock(c *ui.Context, p *theme.Palette, st *mobileRelayState, selfHosted bool) {
	T := i18n.T
	if st.probe == nil && st.probeErr == "" {
		return
	}
	xs := func(s string, fg ui.Color) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	}
	row := func(key, label string, ok bool, value string, detail string) {
		ui.Row(c.Key(key)).Gap(sgInlineX).AlignItems(ui.Start).Children(func() {
			dot := g5Green500
			if !ok {
				dot = p.Destructive
			}
			ui.Box(c).Padding(5, 0, 0, 0).Shrink(0).Children(func() { g5Dot(c, dot) })
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Justify(ui.SpaceBetween).Gap(sgInlineX).Children(func() {
					ui.Text(c, label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground)
					xs(value, p.MutedForeground).Font(theme.FontMono).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
				})
				if detail != "" {
					fg := p.MutedForeground
					if !ok {
						fg = p.Destructive
					}
					xs(detail, fg).Selectable()
				}
			})
		})
	}
	ui.Column(c.Key("mr-probe")).Gap(sgFieldY).Padding(sgListItemPad).Radius(swCardRadius).Border(1, p.Border).Margin(sgTextY, 0, 0, 0).Children(func() {
		if st.probeErr != "" {
			xs(st.probeErr, p.Destructive).Selectable()
			return
		}
		r := st.probe
		if rl := r.Relay; rl != nil {
			value := rl.Host
			if rl.Version != "" {
				value += " · " + rl.Version
			}
			var stages []string
			add := func(label string, v *float64) {
				if v != nil {
					stages = append(stages, label+" "+mrMs(v))
				}
			}
			add("DNS", rl.DNSMs)
			add(T("settings.mobileRelay.probe.connect", "connect"), rl.ConnectMs)
			add("TLS", rl.TLSMs)
			add(T("settings.mobileRelay.probe.answer", "answer"), rl.FirstByteMs)
			detail := strings.Join(stages, " · ")
			if !rl.OK && rl.Error != "" {
				detail = rl.Error
			}
			row("relay", T("settings.mobileRelay.probe.relay", "Relay server"), rl.OK, value, detail)
		}
		if t := r.Tunnel; t != nil {
			ok := t.State == "connected" && t.Error == ""
			value := mrMs(t.RTTMs)
			if t.State != "connected" {
				value = T("settings.mobileRelay.state."+t.State, t.State)
			}
			detail := ""
			if t.Error != "" {
				detail = t.Error
			}
			row("tunnel", mobileRelayThisMacT("settings.mobileRelay.probe.tunnel", "This Mac ↔ relay",
				"settings.mobileRelay.probe.tunnelComputer", "This computer ↔ relay"), ok, value, detail)
		}
		if ph := r.Phone; ph != nil {
			now := (ph.ConnectedNow != nil && *ph.ConnectedNow) || (ph.ActiveTunnels != nil && *ph.ActiveTunnels > 0)
			value := T("settings.mobileRelay.probe.phoneNever", "Not connected yet")
			switch {
			case now:
				value = T("settings.mobileRelay.state.connected", "Connected")
			case ph.LastActivityAt != nil:
				value = T("settings.mobileRelay.probe.phoneLast", "Last active {{when}}",
					"when", mobileRelayLastSeen(int64(*ph.LastActivityAt), T("settings.mobileRelay.phones.justNow", "just now")))
			}
			row("phone", T("settings.mobileRelay.probe.phone", "Phone ↔ relay"), now, value, "")
		}
		// What the relay can do. The Alma relay has both, so there it is only
		// worth a line when one of them fails.
		ability := func(key, label string, ab *api.MobileRelayAbility, missing string) {
			if ab == nil || (ab.OK && !selfHosted) {
				return
			}
			value, detail := T("settings.mobileRelay.probe.ready", "Available"), ""
			if !ab.OK {
				value, detail = T("settings.mobileRelay.probe.notSetUp", "Not set up"), missing
				if ab.Error != "" {
					value, detail = T("settings.mobileRelay.probe.failed", "Failed"), ab.Error
				}
			}
			row(key, label, ab.OK, value, detail)
		}
		ability("push", T("settings.mobileRelay.probe.push", "Phone notifications"), r.Push,
			T("settings.mobileRelay.probe.pushMissing", "This relay has no push keys, so it can't notify your phone. Notifications reach the official Alma apps only through the Alma relay."))
		ability("turn", T("settings.mobileRelay.probe.turn", "TURN (remote screen)"), r.Turn,
			T("settings.mobileRelay.probe.turnMissing", "This relay hands out no TURN servers. On networks where the phone can't reach this computer directly, the remote screen may not connect."))
		for _, h := range mobileRelayProbeHints(r) {
			xs(h, p.MutedForeground)
		}
	})
}
