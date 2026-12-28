package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// mrTailnetAddrPath is the tailnet addresses typed by hand, which the server
// offers the phone and other computers ahead of the ones it finds
// (server-go mobilerelay.ManualTailnetHosts). Tailscale run in user space by
// a proxy app (Loon, Surge) has no adapter the server can find (Discord:
// Wakkana). Any virtual network will do: the phone dials it through its VPN
// (X: databottle).
const mrTailnetAddrPath = "network.tailnetAddress"

// mrTailnetAddrField is Remote Access → Advanced → Virtual network address.
func (a *App) mrTailnetAddrField(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	s := &a.sw
	ui.Column(c.Key("mr-tailnet-addr")).Gap(sgFieldY).Children(func() {
		sLabel(c, p, T("settings.mobileRelay.tailnetAddress", "Virtual network address"))
		s.netSInput(c, p, mrTailnetAddrPath, T("settings.mobileRelay.tailnetAddressPlaceholder", "e.g. 100.101.7.3"), false, true).
			Radius(radiusMd) // as the other fields of the page
		ui.Text(c, T("settings.mobileRelay.tailnetAddressHint", "This computer's address on Tailscale, EasyTier, ZeroTier or WireGuard. Alma finds most of them by itself. Fill it in only when it can't, for example when Tailscale runs inside Loon or Surge.")).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Start)
	})
}
