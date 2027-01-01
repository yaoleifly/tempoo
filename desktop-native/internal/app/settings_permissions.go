package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Permissions page: a group with a row per permission, kept live by
// asking the OS every 1.5s. The first launch shows the same group
// (pj_permissions.go).

func init() { settingsPages["permissions"] = (*App).settingsPermissions }

// permItem and permPlatform are PermissionItem and PlatformPermissions;
// every item Alma knows is actionable while not granted.
type permItem struct {
	key      string
	granted  bool
	required bool
}

type permPlatform struct {
	platform  string
	supported bool
	items     []permItem
}

// permProbe reads the OS state and permRequest runs the request flow;
// the e2e test swaps them for fixed states.
var (
	permProbe   = permProbeOS
	permRequest = permRequestOS
)

// permPrivacyPaneURL is the deeplink to the privacy page anchor
// (Privacy_Accessibility, ...): the PrivacySecurity.extension pane of
// System Settings is macOS 13+; macOS 12's System Preferences has the
// older security pane.
func permPrivacyPaneURL(anchor string) string {
	if v := n1MacMajorVersion(); v > 0 && v < 13 {
		return "x-apple.systempreferences:com.apple.preference.security?" + anchor
	}
	return "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?" + anchor
}

// permPollEvery is watchPlatformPermissions' interval.
const permPollEvery = 1500 * time.Millisecond

type permState struct {
	data   *permPlatform
	probed time.Time
}

// permMount is what the mounted checklist keeps, dropped when the tab is
// left as React's ref is. The toast is for the moment the last required
// permission is granted: a checklist that has seen one missing (sawMissing)
// and then sees them all. Opening the page with everything already granted
// shows no toast (Discord: Lifesign).
type permMount struct{ toastFired, sawMissing bool }

func (a *App) settingsPermissions(c *ui.Context, p *theme.Palette) {
	st := pageState[permState](&a.sw, "permissions")
	now := c.Now()
	if st.data == nil || now.Sub(st.probed) >= permPollEvery {
		d := permProbe()
		st.data, st.probed = &d, now
	}
	c.After(permPollEvery - now.Sub(st.probed))

	root := ui.Column(c.Key("permissions-page"))
	mount := ui.Local(root, permMount{}, func() permMount { return permMount{} })
	root.Children(func() { a.permChecklist(c, p, st, mount) })
}

// permChecklist is a group with a row for each permission: what it is
// for, and Grant while it is missing.
func (a *App) permChecklist(c *ui.Context, p *theme.Palette, st *permState, mount *permMount) {
	T := i18n.T
	sGroup(c.Key("permissions"), p, "", func() {
		d := st.data
		if d == nil {
			sLoadingRow(c, p)
			return
		}
		if len(d.items) == 0 {
			sEmptyRow(c, p, T("settings.permissions.noneRequired", "No permissions are needed on {{platform}}.", "platform", permDisplayPlatform(d.platform)), "")
			return
		}
		all := true
		for _, it := range d.items {
			all = all && (!it.required || it.granted)
		}
		if !all {
			mount.sawMissing = true
		}
		if all && mount.sawMissing && !mount.toastFired {
			mount.toastFired = true
			// toast(title, {description, duration: 6000}). The Settings window
			// has no Toaster natively; the main window's shows it.
			a.pushToast(toastPlain, T("settings.permissions.toastTitle", "Permissions granted"),
				T("settings.permissions.toastDesc", "Alma can now read your focused window and capture screen context."))
		}
		for _, it := range d.items {
			a.permRow(c.Key(it.key), p, st, it)
		}
	})
}

// permRow is one permission. Granted is said in words, as Computer Use
// says it.
func (a *App) permRow(c *ui.Context, p *theme.Palette, st *permState, it permItem) {
	T := i18n.T
	sRow(c, p, T("settings.permissions.items."+it.key+".label", it.key), T("settings.permissions.items."+it.key+".description", ""), func() {
		if it.granted {
			ui.Icon(c, siCheck).Size(12, 12).Shrink(0).TextColor(g5Green500)
			sValue(c, p, T("settings.computerUse.allowed", "Allowed"))
			return
		}
		if sButton(c.Key("grant"), p, btnOutlineSm, T("settings.permissions.grant", "Grant"), false).Clicked() {
			key := it.key
			go func() {
				permRequest(key)
				d := permProbe()
				a.update(func() { st.data, st.probed = &d, time.Time{} })
			}()
		}
	})
}

// permDisplayPlatform is displayPlatform.
func permDisplayPlatform(p string) string {
	switch p {
	case "darwin":
		return "macOS"
	case "win32":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return p
}
