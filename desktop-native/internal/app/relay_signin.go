package app

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The relay sign-in ran out, and the server could not renew it: phones
// away from home no longer reach this computer, and at home nothing shows
// it, because there they come in over the LAN. So the main window says it,
// with the sign-in one click away, and a notification says it once
// (postmortem 790). Until then only Settings > Remote access knew.

type relaySignInState struct {
	in     api.MobileRelaySignIn
	hidden bool // closed by hand, for this state of the sign-in
	busy   bool // the sign-in page is on its way
}

const (
	relaySignInHiddenKey   = "relay-sign-in-hidden"
	relaySignInNotifiedKey = "relay-sign-in-notified"
	// relaySignInAgain is when a key that names no end is news again.
	relaySignInAgain = 7 * 24 * time.Hour
)

// relaySignInFetch asks the server how the sign-in stands; its event
// ("relay_sign_in") says when that changes. Off the UI thread.
func (a *App) relaySignInFetch(client *api.Client) {
	if a.rc.parent != nil { // a remote computer's: its own window says it
		return
	}
	go func() {
		if in, err := client.MobileRelaySignIn(a.ctx); err == nil { // an older server has no route
			a.relaySignInTake(*in)
		}
	}()
}

func (a *App) relaySignInTake(in api.MobileRelaySignIn) {
	if a.rc.parent != nil {
		return
	}
	a.update(func() {
		s := &a.relayIn
		s.in = in
		if !in.NeedsSignIn {
			s.hidden = false
			return
		}
		now := time.Now()
		s.hidden = relaySignInSaid(relaySignInHiddenKey, in, now)
		if s.hidden || relaySignInSaid(relaySignInNotifiedKey, in, now) || !a.qwNtClaim() {
			return
		}
		relaySignInSay(relaySignInNotifiedKey, in, now)
		title, body := relaySignInWords(in)
		a.qwNtNotify(qwNtNotification{
			Title: title, Message: body, CTA: i18n.T("chat.openSettings", "Open Settings"),
			OnClick: func() { a.openSettingsTab("mobileRelay", "") },
		})
	})
}

// relaySignInMark is what was said, or closed, last.
type relaySignInMark struct {
	What string `json:"what"`
	At   int64  `json:"at"`
}

func relaySignInWhat(in api.MobileRelaySignIn) string {
	return in.State + ":" + in.Reason + ":" + strconv.FormatInt(in.ExpiresAt, 10)
}

// relaySignInSaid reports whether key already holds this state. The state
// names the token by its end, so one that ran out is said once for good;
// a key without an end is said again after a week.
func relaySignInSaid(key string, in api.MobileRelaySignIn, now time.Time) bool {
	v, _ := cvLocalGet(key)
	var m relaySignInMark
	if json.Unmarshal([]byte(v), &m) != nil || m.What != relaySignInWhat(in) {
		return false
	}
	return in.ExpiresAt != 0 || now.Sub(time.UnixMilli(m.At)) < relaySignInAgain
}

func relaySignInSay(key string, in api.MobileRelaySignIn, now time.Time) {
	b, _ := json.Marshal(relaySignInMark{What: relaySignInWhat(in), At: now.UnixMilli()})
	cvLocalSet(key, string(b))
}

// relaySignInWords is what happened, and what it means.
func relaySignInWords(in api.MobileRelaySignIn) (title, body string) {
	T := i18n.T
	body = T("settings.mobileRelay.signIn.away", "Your phone can't reach this computer when you're out.")
	switch {
	case in.Reason == "relay_key":
		title = T("settings.mobileRelay.signIn.key", "The relay refused its key")
	case in.State == "expiring":
		title = T("settings.mobileRelay.signIn.expiring", "Remote access sign-in ends {{date}}", "date",
			sxFormatDay(time.UnixMilli(in.ExpiresAt).Local(), false, false))
		body = T("settings.mobileRelay.signIn.soon", "After that your phone can't reach this computer when you're out.")
	case in.State == "expired":
		title = T("settings.mobileRelay.signIn.expired", "Remote access sign-in expired")
	default:
		title = T("settings.mobileRelay.signIn.refused", "The relay refused this computer's sign-in")
	}
	return title, body
}

// relaySignInBanner is the notice under the top bar, over the pane as
// Reconnecting… is, which has the place while the server is away.
func (a *App) relaySignInBanner(c *ui.Context, p *theme.Palette) {
	s := &a.relayIn
	if a.rc.parent != nil || a.qwQuickChat() || !s.in.NeedsSignIn || s.hidden || !a.connected {
		return
	}
	T := i18n.T
	title, body := relaySignInWords(s.in)
	ui.Row(c.Key("relaySignIn")).Absolute().Top(44).Left(0).Right(0).Padding(0, 16.25).Justify(ui.Center).PassThrough().Children(func() {
		pill := ui.Row(c).MinWidth(0).Shrink(1).MaxWidth(620).AlignItems(ui.Center).Gap(9.75).Padding(6.5, 6.5, 6.5, 11.375).
			Radius(radiusXl).Background(p.Popover).Border(1, p.Border).Shadow(0, 4, 16, -6, p.CardShadow)
		pill.Transition(ui.ElementTransition{Duration: 200 * time.Millisecond, Ease: hdcEaseOut,
			Enter: &ui.Motion{Y: -4, Scale: .97}, Exit: &ui.Motion{Scale: .97}})
		pill.Children(func() {
			ui.Icon(c, hdtIconSmartphone).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
			ui.Column(c).MinWidth(0).Shrink(1).Children(func() {
				ui.Text(c, title).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…")
				ui.Text(c, body).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
			})
			if s.in.Reason == "relay_key" { // a relay of the user's own: its key goes in Settings
				if cvBannerAction(c, p, "relay-in-settings", T("chat.openSettings", "Open Settings")) {
					a.openSettingsTab("mobileRelay", "")
				}
			} else if mgBtn(c.Key("relay-in-go"), p, btnOpt{V: btnOutline, Sm: true, Label: T("settings.mobileRelay.reSignIn", "Sign in again"),
				Disabled: s.busy}).Shrink(0).Clicked() {
				a.relaySignInGo()
			}
			if cvBannerClose(c, p, "relay-in-x", T("common.close", "Close")) {
				s.hidden = true
				relaySignInSay(relaySignInHiddenKey, s.in, time.Now())
			}
		})
	})
}

// relaySignInGo opens the sign-in in the browser; its answer comes back to
// the server, whose event takes the notice away.
func (a *App) relaySignInGo() {
	client, s := a.client, &a.relayIn
	if s.busy || client == nil {
		return
	}
	s.busy = true
	go func() {
		u, err := client.MobileRelayConnectAccount(a.ctx)
		if err == nil {
			openExternal(u)
		}
		a.update(func() {
			s.busy = false
			if err != nil {
				a.openSettingsTab("mobileRelay", "") // where the other ways to sign in are
			}
		})
	}()
}
