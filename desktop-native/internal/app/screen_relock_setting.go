package app

// Settings → Remote Access → Advanced → "Lock the computer again when the
// phone leaves". A computer the phone unlocked is locked again once the
// phone has gone (electron/screen-live.ts scheduleRelock); turned off, it
// stays unlocked, so the agents working on it can keep using the screen
// (X: @JasonLeeForOnly). Read by the server when the re-lock is due
// (electron/screen-relock.ts).

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const screenRelockPath = "screen.relockWhenPhoneLeaves"

// screenRelockRow is the switch, under Advanced.
func (a *App) screenRelockRow(c *ui.Context, p *theme.Palette) {
	a.sw.toggleRow(c, p, "screen-relock", screenRelockPath,
		i18n.T("settings.mobileRelay.relockTitle", "Lock the computer again when the phone leaves"), "", false)
}

// keepAwakeForPhonesRow is Advanced's "Keep this computer awake for the
// phone" switch (ux22_awake.go).
func (a *App) keepAwakeForPhonesRow(c *ui.Context, p *theme.Palette) {
	a.sw.toggleRow(c, p, "mr-keep-awake", ux22KeepAwakeForPhonesPath,
		i18n.T("settings.mobileRelay.keepAwakeTitle", "Keep this computer awake for the phone"), "", false)
}
