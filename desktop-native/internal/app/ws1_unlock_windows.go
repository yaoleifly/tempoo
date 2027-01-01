//go:build windows

package app

// ws1: Settings → Remote Access → Unlock from phone (Windows). Winlogon's
// lock screen and UAC prompts are out of reach of any app running as the
// user, so the phone saw nothing and had to be told to unlock at the
// computer (X: @recih). The Alma Screen service (internal/secdesk) shows
// and drives them; this switch installs it, behind one UAC prompt, or
// removes it.

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/secdesk"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	ws1Off = iota
	ws1On
	ws1Old // installed, but an older service: installing again updates it
)

var ws1 struct {
	state   int
	known   bool
	checked time.Time
	busy    bool
	err     string
}

// ws1Check reads the service's state off the UI thread, at most every 3s
// while the page is drawn.
func (a *App) ws1Check(force bool) {
	if ws1.busy || (!force && time.Since(ws1.checked) < 3*time.Second) {
		return
	}
	ws1.checked = time.Now()
	go func() {
		state := ws1Off
		if secdesk.Installed() {
			state = ws1On
			if _, err := slwSecure.State(); errors.Is(err, secdesk.ErrOldService) {
				state = ws1Old
			}
		}
		a.update(func() { ws1.state, ws1.known = state, true })
	}()
}

func (a *App) ws1UnlockRow(c *ui.Context, p *theme.Palette) {
	a.ws1Check(false)
	T := i18n.T
	title := T("settings.mobileRelay.unlockTitle", "Unlock from phone")
	sRowOf(c.Key("ws1"), p, sRowSpec{
		title: title,
		desc:  T("settings.mobileRelay.unlockDescription", "Shows this computer's lock screen and administrator prompts on your phone."),
		alert: ws1.err,
		control: func() {
			if ws1.state == ws1Old && !ws1.busy {
				if sButton(c.Key("ws1-update"), p, btnOutlineSm, T("settings.mobileRelay.unlockUpdate", "Update"), false).Clicked() {
					a.ws1Run("install")
				}
			}
			on := ws1.state != ws1Off
			if w7DisabledSwitch(c.Key("ws1-switch"), p, title, on, ws1.busy || !ws1.known) {
				if on {
					a.ws1Run("uninstall")
				} else {
					a.ws1Run("install")
				}
			}
		},
	})
}

// ws1Run runs alma-screen.exe (next to Alma.exe) elevated: install or
// uninstall.
func (a *App) ws1Run(verb string) {
	exe, err := os.Executable()
	if err != nil {
		ws1.err = err.Error()
		return
	}
	helper := filepath.Join(filepath.Dir(exe), secdesk.ExeName)
	if _, err := os.Stat(helper); err != nil {
		ws1.err = i18n.T("settings.mobileRelay.unlockMissing", "This copy of Alma has no alma-screen.exe. Reinstall Alma from alma.now.")
		return
	}
	ws1.busy, ws1.err = true, ""
	go func() {
		err := secdesk.RunElevated(helper, verb)
		slwSecureForget()
		a.update(func() {
			ws1.busy = false
			if err != nil && !errors.Is(err, secdesk.ErrDeclined) {
				ws1.err = err.Error()
			}
			a.ws1Check(true)
		})
	}()
}
