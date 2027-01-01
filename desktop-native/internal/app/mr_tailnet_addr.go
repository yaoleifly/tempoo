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

// mrTailnetAddrField is Remote access → Advanced → Virtual network address.
func (a *App) mrTailnetAddrField(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	a.sw.textRow(c, p, "mr-tailnet-addr", mrTailnetAddrPath, T("settings.mobileRelay.tailnetAddress", "Virtual network address"),
		T("settings.mobileRelay.tailnetAddressHint", "Tailscale, EasyTier, ZeroTier or WireGuard. Fill it in only when Alma can't find it, for example when Tailscale runs inside Loon or Surge."),
		T("settings.mobileRelay.tailnetAddressPlaceholder", "e.g. 100.101.7.3"), false, true)
}
