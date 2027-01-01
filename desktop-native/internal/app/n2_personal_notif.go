package app

import (
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// PersonalAgentSettings.tsx after origin 3c5d82f4: in the toggles card,
// between "Route new email" and "Let routed messages start work", the
// Telegram routing switch and (macOS & Linux) system notification routing
// with macOS's Full Disk Access notice, Linux's D-Bus status notice, the
// error line, and the per-app mute list.

// n2PersonalGOOS is runtime.GOOS for notification routing UI (overridden in tests).
var n2PersonalGOOS = runtime.GOOS

// n2PersonalNotifPlatform returns "darwin" or "linux" when desktop
// notification routing is supported on this platform (or by the connected
// server in webBuild), else "".
func n2PersonalNotifPlatform(notif *api.N2NotificationInfo) string {
	switch n2PersonalGOOS {
	case "darwin", "linux":
		return n2PersonalGOOS
	case "js":
		if notif != nil && (notif.Platform == "darwin" || notif.Platform == "linux") {
			return notif.Platform
		}
	}
	return ""
}

// n2Routing is { ...settings.routing, <patch> } as the TSX saves it.
func n2Routing(r api.D6Routing, patch func(m map[string]any)) map[string]any {
	muted := r.MutedApps
	if muted == nil {
		muted = []string{}
	}
	list := func(x []string) []string {
		if x == nil {
			return []string{}
		}
		return x
	}
	m := map[string]any{"email": r.Email, "autoHandle": r.AutoHandle, "telegram": r.Telegram,
		"notifications": r.Notifications, "mutedApps": muted, "ignoreFrom": list(r.IgnoreFrom), "onlyFrom": list(r.OnlyFrom),
		"mutedChats": list(r.MutedChats)}
	patch(m)
	return map[string]any{"routing": m}
}

// n2CheckNotifications is mutateOverview(await checkNotifications(), { revalidate: false }).
func (a *App) n2CheckNotifications(st *d6State) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		d, err := client.PersonalCheckNotifications(a.ctx)
		if err == nil && d != nil {
			a.update(func() { st.ov, st.ovErr = d, false })
		}
	}()
}

// n2SetRouteNotifications is setRouteNotifications: save, then (switching
// on) show at once whether Alma can read notifications.
func (a *App) n2SetRouteNotifications(st *d6State, r api.D6Routing, on bool) {
	client := a.client
	if client == nil {
		return
	}
	patch := n2Routing(r, func(m map[string]any) { m["notifications"] = on })
	go func() {
		d, err := client.UpdatePersonalSettings(a.ctx, patch)
		if err != nil {
			return
		}
		a.update(func() { st.ov, st.ovErr = d, false })
		if !on {
			return
		}
		if d2, err := client.PersonalCheckNotifications(a.ctx); err == nil && d2 != nil {
			a.update(func() { st.ov, st.ovErr = d2, false })
		}
	}()
}

// n2ToggleMuted is toggleMuted(bundleId, muted).
func (a *App) n2ToggleMuted(st *d6State, r api.D6Routing, bundleID string, muted bool) {
	rest := make([]string, 0, len(r.MutedApps)+1)
	for _, b := range r.MutedApps {
		if b != bundleID {
			rest = append(rest, b)
		}
	}
	if muted {
		rest = append(rest, bundleID)
	}
	a.d6Save(st, n2Routing(r, func(m map[string]any) { m["mutedApps"] = rest }))
}

// n2ChatKey is a chat as routing.mutedChats stores it (macnotify.ChatKey).
func n2ChatKey(bundleID, name string) string {
	return strings.ToLower(strings.TrimSpace(bundleID)) + ":" + strings.ToLower(strings.TrimSpace(name))
}

// n2ToggleChat switches one chat under its app on or off (Discord:
// tangcuyu: per-source switches, picked from the chats that came in).
func (a *App) n2ToggleChat(st *d6State, r api.D6Routing, key string, mute bool) {
	rest := make([]string, 0, len(r.MutedChats)+1)
	for _, k := range r.MutedChats {
		if k != key {
			rest = append(rest, k)
		}
	}
	if mute {
		rest = append(rest, key)
	}
	a.d6Save(st, n2Routing(r, func(m map[string]any) { m["mutedChats"] = rest }))
}

// n2AppChats is an app's chats seen since Alma started, plus the ones
// switched off that haven't shown up again (so they can be switched back).
func n2AppChats(x api.N2NotificationApp, mutedChats []string) []api.N2NotificationChat {
	out := append([]api.N2NotificationChat(nil), x.Chats...)
	prefix := n2ChatKey(x.BundleID, "")
	for _, k := range mutedChats {
		name, ok := strings.CutPrefix(k, prefix)
		if !ok || name == "" {
			continue
		}
		if slices.ContainsFunc(out, func(c api.N2NotificationChat) bool { return n2ChatKey(x.BundleID, c.Name) == k }) {
			continue
		}
		out = append(out, api.N2NotificationChat{Name: name})
	}
	return out
}

// n2NotifApps: apps seen since Alma started, plus muted ones that haven't
// shown up yet (so they can be unmuted).
func n2NotifApps(notif *api.N2NotificationInfo, muted []string) []api.N2NotificationApp {
	var out []api.N2NotificationApp
	if notif != nil {
		for _, x := range notif.Apps {
			out = append(out, api.N2NotificationApp{BundleID: x.BundleID, App: x.App, Count: x.Count, Chats: x.Chats})
		}
	}
	for _, b := range muted {
		if notif != nil && slices.ContainsFunc(notif.Apps, func(x api.N2NotificationApp) bool { return x.BundleID == b }) {
			continue
		}
		out = append(out, api.N2NotificationApp{BundleID: b, App: b})
	}
	return out
}

func (a *App) n2PersonalRouting(c *ui.Context, p *theme.Palette, st *d6State, ov *api.D6PersonalOverview) {
	T := i18n.T
	r := ov.Settings.Routing
	if sSwitchRow(c.Key("n2-telegram"), p, T("settings.personal.routeTelegram", "Telegram messages"),
		T("settings.personal.routeTelegramHint", "Only those the Alma bot won’t answer itself"), r.Telegram, false) {
		a.d6Save(st, n2Routing(r, func(m map[string]any) { m["telegram"] = !r.Telegram }))
	}
	plat, status := n2NotifState(ov)
	if plat == "" {
		return
	}
	label := T("settings.personal.routeNotifications", "Mac notifications")
	hint := T("settings.personal.routeNotificationsHint", "Most are only noted; you hear about those that need you")
	if plat == "linux" {
		label = T("settings.personal.routeLinuxNotifications", "System notifications")
		hint = T("settings.personal.routeLinuxNotificationsHint", "Most are only noted; you hear about those that need you")
	}
	spec := sRowSpec{title: label, desc: hint, control: func() {
		if sSwitch(c.Key("switch"), p, label, r.Notifications) {
			a.n2SetRouteNotifications(st, r, !r.Notifications)
		}
	}}
	access := plat == "darwin" && status == "needs_access"
	if r.Notifications {
		switch {
		case access:
			spec.alert = T("settings.personal.notificationsAccess", "Alma needs Full Disk Access to read notifications. Turn it on for Alma in System Settings, then check again.")
		case plat == "linux" && status == "dbus_unavailable":
			spec.alert = T("settings.personal.notificationsDBusUnavailable", "Alma couldn’t connect to the desktop D-Bus session bus. Make sure a desktop notification session is running, then check again.")
		case status == "error":
			spec.alert = T("settings.personal.notificationsError", "Alma couldn’t read notifications. It will keep trying.")
		}
		if spec.alert != "" && status != "error" {
			spec.below = func() {
				ui.Row(c).Gap(sgInlineX).Children(func() {
					// The server's open-access route uses Electron's shell; the
					// native app opens the pane itself.
					if access && sButton(c.Key("n2-open-settings"), p, btnOutlineSm, T("settings.personal.openSettings", "Open System Settings"), false).Clicked() {
						go openExternal(api.N2PersonalNotificationAccessURL)
					}
					if sButton(c.Key("n2-check-again"), p, btnOutlineSm, T("settings.personal.checkAgain", "Check again"), false).Clicked() {
						a.n2CheckNotifications(st)
					}
				})
			}
		}
	}
	sRowOf(c.Key("n2-notif"), p, spec)
}

// n2ChatRows lists an open app's chats, each with its own switch, indented
// under the app's row.
func (a *App) n2ChatRows(c *ui.Context, p *theme.Palette, st *d6State, r api.D6Routing, x api.N2NotificationApp, chats []api.N2NotificationChat) {
	ui.Column(c.Key("n2-chats-"+x.BundleID)).Gap(sgFieldY).Padding(0, 0, 0, sgStep16).Children(func() {
		for _, ch := range chats {
			key := n2ChatKey(x.BundleID, ch.Name)
			on := !slices.Contains(r.MutedChats, key)
			ui.Row(c.Key("n2-chat-" + key)).AlignItems(ui.Center).Gap(sgRowGapX).Children(func() {
				toggled := false
				ui.Row(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					n2NameLine(c, p, ch.Name, ch.Count, nil, func() { toggled = true })
				})
				if sSwitch(c.Key("switch"), p, ch.Name, on) {
					toggled = true
				}
				if toggled {
					a.n2ToggleChat(st, r, key, on)
				}
			})
		}
	})
}

// n2NameDraft is one name filter's text while it is edited: it follows the
// saved list until focused, and saves when focus leaves (or on Enter).
type n2NameDraft struct {
	text, synced string
	seen, focus  bool
	bind         int
}

// n2SplitNames is the typed text as names: split on commas (either width),
// semicolons and new lines, trimmed, blanks dropped.
func n2SplitNames(s string) []string {
	out := []string{}
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(",，;；、\n", r) }) {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// n2NameField is a label and a field of names (part of a group's or a
// person's name, comma separated) that notification routing filters by
// (Discord: tangcuyu: Feishu groups that should not start work).
func (a *App) n2NameField(c *ui.Context, p *theme.Palette, st *d6State, r api.D6Routing, key string, saved []string, label string) {
	if st.nameFields == nil {
		st.nameFields = map[string]*n2NameDraft{}
	}
	d := st.nameFields[key]
	if d == nil {
		d = &n2NameDraft{}
		st.nameFields[key] = d
	}
	joined := strings.Join(saved, ", ")
	if !d.focus && (!d.seen || joined != d.synced) {
		d.text, d.synced, d.seen = joined, joined, true
	}
	sRow(c.Key("n2-names-"+key), p, label, "", func() {
		in := g3ShellInput(c.Key("in"), p, &d.text, i18n.T("settings.personal.notificationNamesPlaceholder", "Names, comma separated")).
			Label(label).Width(sTextW).FocusBind(&d.bind, 1)
		focused := in.Focused()
		if in.Submitted() {
			d.bind = 0
		}
		if d.focus && !focused {
			names := n2SplitNames(d.text)
			if strings.Join(names, ", ") != joined {
				a.d6Save(st, n2Routing(r, func(m map[string]any) { m[key] = names }))
			}
			d.text = strings.Join(names, ", ")
		}
		d.focus = focused
	})
}

// n2NotifState is whose notifications the server can read ("" none) and
// how reading them goes.
func n2NotifState(ov *api.D6PersonalOverview) (plat, status string) {
	if ov.Notifications != nil {
		status = ov.Notifications.Status
	}
	return n2PersonalNotifPlatform(ov.Notifications), status
}

// n2PersonalNotifApps is whose notifications are passed on: each app that
// has sent one, on or off, and the groups and people to leave out.
func (a *App) n2PersonalNotifApps(c *ui.Context, p *theme.Palette, st *d6State, ov *api.D6PersonalOverview) {
	T := i18n.T
	r := ov.Settings.Routing
	plat, status := n2NotifState(ov)
	if plat == "" || !r.Notifications {
		return
	}
	sGroup(c.Key("n2-notif-apps"), p, T("settings.personal.notificationApps", "Notifications from"), func() {
		apps := n2NotifApps(ov.Notifications, r.MutedApps)
		for _, x := range apps {
			a.n2AppRow(c, p, st, r, x)
		}
		// An empty list reads as broken (Discord: tangcuyu): say when
		// apps appear.
		if len(apps) == 0 && status == "ok" {
			sEmptyRow(c, p, T("settings.personal.notificationAppsEmpty", "Apps show up here after their first notification."), "")
		}
		a.n2NameField(c, p, st, r, "ignoreFrom", r.IgnoreFrom, T("settings.personal.notificationIgnoreFrom", "Ignore groups or people"))
		a.n2NameField(c, p, st, r, "onlyFrom", r.OnlyFrom, T("settings.personal.notificationOnlyFrom", "Only these groups or people"))
	})
}

// n2AppRow is an app and its switch. A click on the name opens its chats
// when it has some, else flips the switch too.
func (a *App) n2AppRow(c *ui.Context, p *theme.Palette, st *d6State, r api.D6Routing, x api.N2NotificationApp) {
	on := !slices.Contains(r.MutedApps, x.BundleID)
	var chats []api.N2NotificationChat
	if on {
		chats = n2AppChats(x, r.MutedChats)
	}
	open := len(chats) > 0 && st.openChats[x.BundleID]
	toggled := false
	it := sItem{body: func() {
		n2NameLine(c, p, x.App, x.Count, func() {
			if len(chats) > 0 {
				icon := apIChevronRight
				if open {
					icon = apIChevronDown
				}
				ui.Icon(c, icon).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
			}
		}, func() {
			if len(chats) == 0 {
				toggled = true
				return
			}
			if st.openChats == nil {
				st.openChats = map[string]bool{}
			}
			st.openChats[x.BundleID] = !open
		})
	}, tail: func() {
		if sSwitch(c.Key("switch"), p, x.App, on) {
			toggled = true
		}
	}}
	if open {
		it.below = func() { a.n2ChatRows(c, p, st, r, x, chats) }
	}
	sItemRow(c, p, "n2-app-"+x.BundleID, it)
	if toggled {
		a.n2ToggleMuted(st, r, x.BundleID, on)
	}
}

// n2NameLine is a name that can be clicked, how many notifications it has
// sent after it.
func n2NameLine(c *ui.Context, p *theme.Palette, name string, count int, mark, click func()) {
	b := ui.ButtonBase(c.Key("label")).AlignItems(ui.Center).Gap(sgBadgeX).Label(name)
	b.Children(func() {
		d6Sm(c, p, name).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		if count > 0 {
			d6Xs(c, p, strconv.Itoa(count)).FontFeatures("tnum").Shrink(0)
		}
		if mark != nil {
			mark()
		}
	})
	if b.Clicked() {
		click()
	}
}
