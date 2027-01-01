package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The foot puts the route icon (Local network / Via relay) before a remote
// computer's name, and nothing before this one's.
func TestHdsFootRouteIcon(t *testing.T) {
	a, _ := liveApp()
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	left := func(h *herdr.Host) float32 { // from the button's edge to the name
		tt := ui.NewTester(func(c *ui.Context) {
			p := theme.Light()
			ui.Column(c).Width(280).Children(func() {
				hdsTestFoot(a, c, p, hdsSel{Reg: a.hds.reg, Host: h})
			})
		}, 280, 60)
		tt.Frame()
		// The button carries the name as its label too; the text is the
		// box inside it, the one furthest right.
		rs := tt.FindAll(hdsHostName(h))
		if len(rs) < 2 {
			t.Fatalf("no %q text in the head: %q", hdsHostName(h), tt.Texts())
		}
		lo, hi := rs[0].X, rs[0].X
		for _, r := range rs[1:] {
			lo, hi = min(lo, r.X), max(hi, r.X)
		}
		return hi - lo
	}
	local := left(&herdr.Host{ID: herdr.LocalHostID})
	for _, route := range []herdr.Route{"direct", "relay"} {
		remote := left(&herdr.Host{ID: "hq", Label: "hq", Remote: true, Status: &herdr.TunnelStatus{State: herdr.TunnelReady, Route: route}})
		if d := remote - local; d < 14 || d > 18 {
			t.Fatalf("%s: the name moved %.1f, want the 12pt icon + 4pt gap before it", route, d)
		}
	}
}

// A direct road to a computer's Tailscale address says so; it isn't the
// local network.
func TestHdsRouteLookTailnet(t *testing.T) {
	look := func(st herdr.TunnelStatus) *hdsRouteLook {
		return hdsLookOf(&herdr.Host{ID: "hq", Label: "hq", Remote: true, Status: &st})
	}
	if l := look(herdr.TunnelStatus{State: herdr.TunnelReady, Route: "direct"}); l.icon != hdsRWifi || l.text != "Local network" {
		t.Fatalf("LAN: %+v", l)
	}
	if l := look(herdr.TunnelStatus{State: herdr.TunnelReady, Route: "direct", Tailnet: true}); l.icon != hdsRNetwork || l.text != "Direct over Tailscale" {
		t.Fatalf("tailnet: %+v", l)
	}
	if l := look(herdr.TunnelStatus{State: herdr.TunnelReady, Route: "direct", Tailnet: true, VPN: true}); l.icon != hdsRNetwork || l.text != "Direct over VPN" {
		t.Fatalf("vpn: %+v", l)
	}
	if l := look(herdr.TunnelStatus{State: herdr.TunnelReady, Route: "relay", Tailnet: true}); l.icon != hdsRCloud {
		t.Fatalf("relay: %+v", l)
	}
}
