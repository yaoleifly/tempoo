package app

import (
	"strconv"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → Remote Access, origin/main's additions:
//   - 62685f9c DeviceNameField: the name phones list this computer under,
//     saved on its own (not through the window's Save) so the relay
//     re-registers at once; the placeholder is the automatic name.
//   - a1b65834 PairedPhones: one row per phone (keyed by its id), each
//     with a Remove button and a confirmation AlertDialog.
//   - e5602717 the Linux firewall hint under the paired phones.

// n1MaxDeviceNameLength matches MAX_DEVICE_NAME_LENGTH in
// electron/mobile-identity.ts.
const n1MaxDeviceNameLength = 60

type n1MRState struct {
	name       sDraft
	nameSaving bool
	nameErr    string

	// y1: 2846501e the Windows Firewall hint's Allow button.
	fwBusy bool
	fwErr  string

	remove     g4Dlg
	removeID   string
	removeName string
	removeRev  bool
	removeBusy bool
	removeErr  string
}

// n1DeviceNameField is what phones and other devices call this computer;
// empty leaves the system's name, which it shows. It is saved at once, not
// with the window's Save.
func (a *App) n1DeviceNameField(c *ui.Context, p *theme.Palette, autoName string) {
	T := i18n.T
	st := &a.n1.mr
	stored, _ := a.sw.saved["deviceName"].(string)
	if utf8.RuneCountInString(st.name.text) > n1MaxDeviceNameLength {
		st.name.text = string([]rune(st.name.text)[:n1MaxDeviceNameLength])
	}
	title := T("settings.mobileRelay.deviceName", "Device name")
	sRowOf(c.Key("n1-mr-devname-row"), p, sRowSpec{
		title: title,
		desc:  T("settings.mobileRelay.deviceNameHint", "What your phone calls this computer."),
		alert: st.nameErr,
		control: func() {
			if v, ok := sDraftField(c.Key("n1-mr-devname"), p, &st.name, stored, title, autoName); ok {
				a.n1SaveDeviceName(v)
			}
		},
	})
}

// n1SaveDeviceName keeps v as this computer's name.
func (a *App) n1SaveDeviceName(v string) {
	st := &a.n1.mr
	if st.nameSaving || a.client == nil {
		return
	}
	st.nameSaving, st.nameErr = true, ""
	client, s := a.client, &a.sw
	go func() {
		err := client.UpdateSettings(a.ctx, map[string]any{"deviceName": v})
		a.update(func() {
			st.nameSaving = false
			if err != nil {
				st.nameErr = err.Error()
				return
			}
			for _, m := range []map[string]any{s.saved, s.local, a.settingsTree} {
				if m != nil {
					m["deviceName"] = v
				}
			}
		})
	}()
}

// n1LanFirewallHint is a Linux firewall in a phone's way, and the command
// that lets it through (it copies on click).
func n1LanFirewallHint(c *ui.Context, p *theme.Palette, fw *api.N1MobileRelayLanFirewall) {
	if fw == nil {
		return
	}
	port := strconv.Itoa(fw.Port)
	cmd := "sudo firewall-cmd --permanent --add-port=" + port + "/tcp && sudo firewall-cmd --reload"
	if fw.Name == "ufw" {
		cmd = "sudo ufw allow " + port + "/tcp"
	}
	sRowOf(c.Key("n1-firewall"), p, sRowSpec{
		title: i18n.T("settings.mobileRelay.firewallTitle", "Phones on this Wi-Fi go through the relay"),
		desc:  i18n.T("settings.mobileRelay.firewallHint", "{{name}} blocks TCP {{port}}. To let them connect directly, run:", "name", fw.Name, "port", fw.Port),
		below: func() { ui.Row(c).Children(func() { provCode(c, p, cmd) }) },
	})
}

// n1PairedPhones is a row for each paired phone, with a trash can that asks
// first (a1b65834). refresh reloads the status afterwards.
func (a *App) n1PairedPhones(c *ui.Context, p *theme.Palette, phones *api.MobileRelayPhones, refresh func()) {
	T := i18n.T
	st := &a.n1.mr
	justNow := T("settings.mobileRelay.phones.justNow", "just now")
	unnamed := T("settings.mobileRelay.phones.unnamed", "Your phone")
	type row struct {
		id, name, detail string
		revocable        bool
		connected        bool
		lastSeenAt       *int64
	}
	var rows []row
	if len(phones.Devices) > 0 {
		best := 0
		for i, d := range phones.Devices {
			if i > 0 && mobileRelayI64(d.LastSeenAt) > mobileRelayI64(phones.Devices[best].LastSeenAt) {
				best = i
			}
		}
		for i, d := range phones.Devices {
			r := row{id: d.ID, revocable: d.Revocable, name: mobileRelayStr(d.Name), connected: phones.ConnectedNow && i == best, lastSeenAt: d.LastSeenAt}
			if r.name == "" {
				r.name = unnamed
			}
			if v := mobileRelayStr(d.AppVersion); v != "" {
				r.detail = "Alma " + v
			}
			if r.lastSeenAt == nil {
				r.lastSeenAt = phones.LastSeenAt
			}
			rows = append(rows, r)
		}
	} else {
		rows = []row{{name: unnamed, connected: phones.ConnectedNow, lastSeenAt: phones.LastSeenAt}}
	}
	for i, r := range rows {
		key := r.id
		if key == "" {
			key = "phone-" + strconv.Itoa(i)
		}
		it := sItem{name: r.name, sub: r.detail, tail: func() {
			switch {
			case r.connected:
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					g5Dot(c, g5Green500)
					sValue(c, p, T("settings.mobileRelay.phones.connectedNow", "Connected now"))
				})
			case r.lastSeenAt != nil:
				sValue(c, p, T("settings.mobileRelay.phones.lastSeen", "Last seen {{when}}", "when", mobileRelayLastSeen(*r.lastSeenAt, justNow)))
			}
		}}
		if r.id != "" {
			it.acts = func(op float32) {
				if sItemDel(c.Key("rm"), p, siWsTrash2, T("settings.mobileRelay.phones.remove", "Remove phone"), op) {
					st.removeErr = ""
					st.removeID, st.removeName, st.removeRev = r.id, r.name, r.revocable
					st.remove.open = true
				}
			}
		}
		sItemRow(c, p, key, it)
	}

	a.g4Modal(c, p, "n1-mr-remove", &st.remove, true, func(panel ui.Element) {
		desc := T("settings.mobileRelay.phones.removeDescriptionLegacy",
			"This phone stops getting notifications from this computer. It runs an older Alma that cannot be signed out one by one: update Alma on it, or regenerate the pairing link to cut off every paired phone.")
		if st.removeRev {
			desc = T("settings.mobileRelay.phones.removeDescription",
				"This phone loses access to this computer and stops getting notifications from it. To use it again, scan the pairing code on this page.")
		}
		g4AlertHeader(c, p, T("settings.mobileRelay.phones.removeTitle", "Remove “{{name}}”?", "name", st.removeName), func() {
			g4Sm(c, desc, p.MutedForeground)
		})
		if st.removeErr != "" {
			g4Xs(c, st.removeErr, p.Destructive).TextAlign(ui.Start)
		}
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("n1-mr-rm-cancel"), p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: st.removeBusy}).Clicked() && !st.removeBusy {
				st.remove.open = false
			}
			o := g4B{v: g4Danger, label: T("settings.mobileRelay.phones.removeConfirm", "Remove"), disabled: st.removeBusy}
			if st.removeBusy {
				o.icon, o.spin, o.iconSize = siMobileRelayLoaderCircle, true, 14
			}
			if g4Btn(c.Key("n1-mr-rm-ok"), p, o).Clicked() && !st.removeBusy {
				a.n1RemovePhone(refresh)
			}
		})
	})
	if !st.remove.open && st.removeBusy {
		st.remove.open = true // onOpenChange ignores a close while busy
	}
}

func (a *App) n1RemovePhone(refresh func()) {
	st := &a.n1.mr
	if st.removeID == "" || a.client == nil {
		return
	}
	st.removeBusy, st.removeErr = true, ""
	client, id := a.client, st.removeID
	go func() {
		err := client.N1RemovePairedPhone(a.ctx, id)
		a.update(func() {
			st.removeBusy = false
			if err != nil {
				st.removeErr = err.Error()
				return
			}
			st.remove.open = false
			if refresh != nil {
				refresh()
			}
		})
	}()
}

// n1MRRefresh is mutateStatus: reload the relay status now.
func (a *App) n1MRRefresh(st *mobileRelayState) func() {
	return func() {
		client := a.client
		if client == nil {
			return
		}
		go func() {
			r, err := client.MobileRelayStatus(a.ctx)
			if err != nil {
				return
			}
			a.update(func() { st.status = r })
		}()
	}
}
