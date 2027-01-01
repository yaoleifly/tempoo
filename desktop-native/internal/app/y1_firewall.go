package app

// y1: origin 2846501e (MobileRelaySettings WindowsFirewallHint): Windows
// Defender Firewall blocks the phone's LAN probe; one click adds the rule
// behind a UAC prompt. Linux keeps n1LanFirewallHint's command.

import (
	"errors"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// y1LanFirewallHint is a firewall in a phone's way: on Windows one click
// lets it through, on Linux it is a command to run.
func (a *App) y1LanFirewallHint(c *ui.Context, p *theme.Palette, fw *api.N1MobileRelayLanFirewall, refresh func()) {
	if fw == nil {
		return
	}
	if fw.Name != "windows" {
		n1LanFirewallHint(c, p, fw)
		return
	}
	st := &a.n1.mr
	sRowOf(c.Key("y1-winfw"), p, sRowSpec{
		title: i18n.T("settings.mobileRelay.firewallTitle", "Phones on this Wi-Fi go through the relay"),
		desc: i18n.T("settings.mobileRelay.windowsFirewallHint",
			"Windows Firewall blocks TCP {{port}}. Allowing it needs administrator approval.", "port", strconv.Itoa(fw.Port)),
		alert: st.fwErr,
		control: func() {
			var icon *ui.SVG
			if st.fwBusy {
				icon = siMobileRelayLoaderCircle
			}
			if sButtonIcon(c.Key("y1-winfw-allow"), p, btnOutlineSm, icon, st.fwBusy,
				i18n.T("settings.mobileRelay.windowsFirewallAllow", "Allow in Windows Firewall"), st.fwBusy).Clicked() && !st.fwBusy {
				a.y1AllowFirewall(refresh)
			}
		},
	})
}

func (a *App) y1AllowFirewall(refresh func()) {
	st := &a.n1.mr
	if a.client == nil {
		return
	}
	st.fwBusy, st.fwErr = true, ""
	client := a.client
	go func() {
		blocked, err := client.Y1AllowLanThroughFirewall(a.ctx)
		a.update(func() {
			st.fwBusy = false
			switch {
			case err != nil:
				msg := err.Error()
				var ae *api.Error
				if errors.As(err, &ae) && ae.Message != "" {
					msg = ae.Message
				}
				if msg != "cancelled" {
					st.fwErr = msg
				}
				return
			case blocked:
				st.fwErr = i18n.T("settings.mobileRelay.windowsFirewallStillBlocked",
					"The rule was added, but Windows still blocks the port. Check other firewall software.")
			}
			if refresh != nil {
				refresh()
			}
		})
	}()
}
