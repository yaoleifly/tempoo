package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func renderN2Routing(t *testing.T, ov *api.D6PersonalOverview) *ui.Tester {
	t.Helper()
	a := New()
	st := &d6State{ov: ov}
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(640).Padding(sgListItemPad).Gap(sgStackY).Children(func() {
			a.n2PersonalRouting(c, p, st, ov)
			a.n2PersonalNotifApps(c, p, st, ov)
		})
	}, 680, 560)
	tt.Frame()
	return tt
}

func TestN2PersonalNotifLinux(t *testing.T) {
	prevLang := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prevLang) })

	prevGOOS := n2PersonalGOOS
	n2PersonalGOOS = "linux"
	t.Cleanup(func() { n2PersonalGOOS = prevGOOS })

	// Linux shows system notification toggle + D-Bus hint, never Mac copy or Full Disk Access.
	ov := &api.D6PersonalOverview{
		Settings: api.D6PersonalSettings{
			Routing: api.D6Routing{
				Telegram:      true,
				Notifications: true,
				MutedApps:     []string{"com.discordapp.discord"},
			},
		},
		Notifications: &api.N2NotificationInfo{
			Status:   "ok",
			Platform: "linux",
			Apps: []api.N2NotificationApp{
				{BundleID: "slack", App: "Slack", Count: 4},
				{BundleID: "org.telegram.desktop", App: "Telegram", Count: 2},
			},
		},
	}
	tt := renderN2Routing(t, ov)
	wantLabel := i18n.T("settings.personal.routeLinuxNotifications", "")
	wantHint := i18n.T("settings.personal.routeLinuxNotificationsHint", "")
	macLabel := i18n.T("settings.personal.routeNotifications", "")
	for _, want := range []string{wantLabel, wantHint, "Slack", "Telegram", "com.discordapp.discord", "4", "2"} {
		if !tt.HasText(want) {
			t.Fatalf("Linux view missing %q; texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText(macLabel) || tt.HasText(i18n.T("settings.personal.openSettings", "")) {
		t.Fatalf("Linux view showed macOS-only copy: %q", tt.Texts())
	}

	// Even if status were needs_access, Linux must never show Full Disk Access prompt.
	ov.Notifications.Status = "needs_access"
	tt = renderN2Routing(t, ov)
	if tt.HasText(i18n.T("settings.personal.notificationsAccess", "")) || tt.HasText(i18n.T("settings.personal.openSettings", "")) {
		t.Fatalf("Linux view rendered Full Disk Access prompt: %q", tt.Texts())
	}

	// dbus_unavailable shows D-Bus notice + Check again (and no Open System Settings).
	ov.Notifications.Status = "dbus_unavailable"
	tt = renderN2Routing(t, ov)
	if !tt.HasText(i18n.T("settings.personal.notificationsDBusUnavailable", "")) || !tt.HasText(i18n.T("settings.personal.checkAgain", "")) {
		t.Fatalf("Linux dbus_unavailable missing notice/check-again: %q", tt.Texts())
	}
	if tt.HasText(i18n.T("settings.personal.openSettings", "")) {
		t.Fatalf("Linux dbus_unavailable should not show Open System Settings: %q", tt.Texts())
	}

	// error status renders error text cleanly.
	ov.Notifications.Status = "error"
	tt = renderN2Routing(t, ov)
	if !tt.HasText(i18n.T("settings.personal.notificationsError", "")) {
		t.Fatalf("Linux error status missing error line: %q", tt.Texts())
	}
}

func TestN2PersonalNotifDarwinWindowsAndWeb(t *testing.T) {
	prevLang := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prevLang) })

	prevGOOS := n2PersonalGOOS
	t.Cleanup(func() { n2PersonalGOOS = prevGOOS })

	ov := &api.D6PersonalOverview{
		Settings: api.D6PersonalSettings{
			Routing: api.D6Routing{Notifications: true},
		},
		Notifications: &api.N2NotificationInfo{Status: "needs_access", Platform: "darwin"},
	}

	// macOS keeps Mac copy + Full Disk Access notice.
	n2PersonalGOOS = "darwin"
	tt := renderN2Routing(t, ov)
	if !tt.HasText(i18n.T("settings.personal.routeNotifications", "")) ||
		!tt.HasText(i18n.T("settings.personal.openSettings", "")) ||
		!tt.HasText(i18n.T("settings.personal.checkAgain", "")) {
		t.Fatalf("macOS view missing Mac copy / FDA notice: %q", tt.Texts())
	}
	if tt.HasText(i18n.T("settings.personal.notificationsDBusUnavailable", "")) {
		t.Fatalf("macOS view showed Linux D-Bus notice: %q", tt.Texts())
	}

	// Windows hides the desktop notifications section completely.
	n2PersonalGOOS = "windows"
	tt = renderN2Routing(t, ov)
	if tt.HasText(i18n.T("settings.personal.routeNotifications", "")) ||
		tt.HasText(i18n.T("settings.personal.routeLinuxNotifications", "")) {
		t.Fatalf("Windows view should hide desktop notifications: %q", tt.Texts())
	}

	// Web UI (js) follows server-reported platform.
	n2PersonalGOOS = "js"
	ov.Notifications = &api.N2NotificationInfo{Status: "ok", Platform: "linux"}
	tt = renderN2Routing(t, ov)
	if !tt.HasText(i18n.T("settings.personal.routeLinuxNotifications", "")) {
		t.Fatalf("Web UI connected to Linux server should show Linux toggle: %q", tt.Texts())
	}
	ov.Notifications = &api.N2NotificationInfo{Status: "off", Platform: ""}
	tt = renderN2Routing(t, ov)
	if tt.HasText(i18n.T("settings.personal.routeLinuxNotifications", "")) ||
		tt.HasText(i18n.T("settings.personal.routeNotifications", "")) {
		t.Fatalf("Web UI without platform should hide desktop notifications: %q", tt.Texts())
	}
}

func TestN2PersonalNotifLocalesComplete(t *testing.T) {
	prevLang := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(prevLang) })

	keys := []string{
		"settings.personal.routeLinuxNotifications",
		"settings.personal.routeLinuxNotificationsHint",
		"settings.personal.notificationsDBusUnavailable",
	}
	for _, lang := range []string{"en", "zh", "ja", "ru", "ko"} {
		i18n.SetLanguage(lang)
		for _, k := range keys {
			if got := i18n.T(k, ""); got == "" || got == k {
				t.Errorf("locale %s missing key %s (got %q)", lang, k, got)
			}
		}
	}
}
