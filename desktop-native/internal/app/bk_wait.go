package app

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The backend gets a deadline (X: DgdOahd58462): a server that never came
// up, or never gave the chats, left the sidebar spinning and the model
// picker empty with nothing to say so, until a reboot. Past bkWaitFor
// without a connection and the chat list, the main pane says the server is
// not answering, with Retry (the app starts again, and with it the server:
// sidecar/fa6_claim.go replaces one left over) and the log folder.

const bkWaitFor = 30 * time.Second

// BackendDeadline starts the backend's clock, as the app starts its server.
func (a *App) BackendDeadline() {
	time.AfterFunc(bkWaitFor, func() {
		a.bkOverdue.Store(true)
		a.update(func() {})
	})
}

// bkStuck reports whether the backend is overdue: no connection, or no chat
// list from it yet.
func (a *App) bkStuck() bool {
	return a.backendErr == "" && a.bkOverdue.Load() && (a.client == nil || !a.threadsReady)
}

// bkPanel is the main pane when the server did not start or does not answer.
func (a *App) bkPanel(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Grow(1).Gap(8).Padding(32).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if a.backendErr != "" {
			ui.Text(c, i18n.T("chat.serverDidNotStart", "The Alma server didn't start")).FontWeight(600).FontSize(textBody)
			ui.Text(c, a.backendErr).Selectable().FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxWidth(560)
		} else {
			ui.Text(c, i18n.T("chat.serverNotAnswering", "The Alma server isn't answering")).FontWeight(600).FontSize(textBody)
		}
		ui.Row(c.Key("bk-actions")).Gap(8).Margin(8, 0, 0, 0).AlignItems(ui.Center).Children(func() {
			if sButton(c.Key("bk-retry"), p, btnPrimary, i18n.T("chat.loadRetry", "Retry"), false).Shrink(0).Clicked() {
				mygo.App.Relaunch()
			}
			if sButton(c.Key("bk-logs"), p, btnOutline, i18n.T("settings.general.openLogFolder", "Open log folder"), false).Shrink(0).Clicked() {
				fa6OpenLogs() // fa6_logs.go
			}
		})
	})
}
