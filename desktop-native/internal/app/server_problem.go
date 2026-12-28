package app

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ServerProblem tells the user that an update didn't replace Alma's server,
// or that it is gone from the install, and what to do about it: the app looks
// updated and works, but for what the older server doesn't know
// (postmortem 562).
func (a *App) ServerProblem(p sidecar.Problem) {
	if p == (sidecar.Problem{}) {
		return
	}
	T := i18n.T
	a.update(func() {
		title := T("serverProblem.staleTitle", "The update didn't finish")
		desc := T("serverProblem.stale", "Alma's server is still {{version}}. Quit Alma and install the latest version over it.", "version", p.Stale)
		if p.Missing {
			title = T("serverProblem.missingTitle", "Alma's server is missing")
			desc = T("serverProblem.missing", "An antivirus may have removed it. Quit Alma and install the latest version over it.")
		}
		it := a.pushToast(toastError, title, desc)
		it.action = T("serverProblem.download", "Download")
		it.onAction = func() { openExternal(almaHome()) }
		it.mxStacked = true
		it.left = 30 * time.Second // long enough to be read after the window opened
	})
}

// almaHome is the website, in the user's language.
func almaHome() string {
	if strings.HasPrefix(i18n.Language(), "zh") {
		return "https://alma.now/zh/"
	}
	return "https://alma.now/"
}

// botsFailure is why the bots or the rooms couldn't be read, "" when both
// were. A server without the route is one that never listed them: Node on its
// own, or an Alma from before there were bots.
func botsFailure(errs ...error) string {
	for _, err := range errs {
		if err == nil {
			continue
		}
		var ae *api.Error
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return i18n.T("settings.bots.unanswered", "Alma's server doesn't answer for bots and rooms right now. Restart Alma; if that doesn't help, install the latest version again.")
		}
		return d6ErrText(err)
	}
	return ""
}

// botsFailureCard says why the page is empty, instead of a page that looks
// as if the bots were gone.
func (a *App) botsFailureCard(c *ui.Context, p *theme.Palette) {
	if a.bots.failure == "" {
		return
	}
	sCard(c.Key("bots-failure"), p, func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(12).Children(func() {
			ui.Text(c, a.bots.failure).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Grow(1).Shrink(1).MinWidth(0)
			if d6SmButton(c.Key("bots-again"), p, btnOutline, i18n.T("settings.bots.tryAgain", "Try again"), a.bots.loading).Clicked() {
				a.botsRefresh()
			}
		})
	})
}
