package app

// settings_channels_dingtalk.go is Settings → Channels → 钉钉
// (yetone/alma-releases#960): a DingTalk robot in Stream mode, so no
// public address is needed; its Client ID and secret, a test, its model,
// the allowlist with who it turned away, and its chats' workspaces.

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// chBrandDingtalk is Ant Design's DingTalk mark (MIT) in DingTalk blue.
var chBrandDingtalk = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="64 64 896 896"><path fill="#0089FF" d="M512 64C264.6 64 64 264.6 64 512s200.6 448 448 448 448-200.6 448-448S759.4 64 512 64zm227 385.3c-1 4.2-3.5 10.4-7 17.8h.1l-.4.7c-20.3 43.1-73.1 127.7-73.1 127.7s-.1-.2-.3-.5l-15.5 26.8h74.5L575.1 810l32.3-128h-58.6l20.4-84.7c-16.5 3.9-35.9 9.4-59 16.8 0 0-31.2 18.2-89.9-35 0 0-39.6-34.7-16.6-43.4 9.8-3.7 47.4-8.4 77-12.3 40-5.4 64.6-8.2 64.6-8.2S422 517 392.7 512.5c-29.3-4.6-66.4-53.1-74.3-95.8 0 0-12.2-23.4 26.3-12.3 38.5 11.1 197.9 43.2 197.9 43.2s-207.4-63.3-221.2-78.7c-13.8-15.4-40.6-84.2-37.1-126.5 0 0 1.5-10.5 12.4-7.7 0 0 153.3 69.7 258.1 107.9 104.8 37.9 195.9 57.3 184.2 106.7z"/></svg>`)

type chDingtalkState struct {
	status     *api.CHDingtalkStatus
	poll       chPoll
	testing    bool
	testOK     bool
	testMsg    string
	restarting bool
}

func (a *App) chDingtalkFetch(dt *chDingtalkState) {
	client := a.client
	if client == nil {
		return
	}
	dt.poll.busy = true
	go func() {
		r, err := client.CHDingtalkStatusGet(a.ctx)
		a.update(func() {
			dt.poll.busy, dt.poll.at = false, time.Now()
			dt.status = r
			if err != nil {
				dt.status = nil
			}
		})
	}()
}

func (a *App) chDingtalkTest(dt *chDingtalkState, id, secret string) {
	client := a.client
	if client == nil {
		return
	}
	dt.testing, dt.testMsg = true, ""
	go func() {
		why, err := client.CHTestDingtalk(a.ctx, id, secret)
		a.update(func() {
			dt.testing = false
			switch {
			case err != nil:
				dt.testOK, dt.testMsg = false, d6ErrText(err)
			case why != "":
				dt.testOK, dt.testMsg = false, why
			default:
				dt.testOK, dt.testMsg = true, i18n.T("settings.dingtalk.testOK", "Connected to DingTalk")
			}
		})
	}()
}

func (a *App) chDingtalkRestart(dt *chDingtalkState) {
	client := a.client
	if client == nil {
		return
	}
	dt.restarting = true
	go func() {
		_ = client.CHDingtalkRestart(a.ctx)
		a.update(func() {
			dt.restarting = false
			dt.poll.at = time.Time{}
		})
	}()
}

func (a *App) chDingtalk(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	dt := &st.dt
	q := func(key, fallback string, args ...any) string {
		return i18n.T("settings.dingtalk."+key, fallback, args...)
	}
	on := s.on("dingtalk.enabled")
	id, secret := s.str("dingtalk.clientId"), s.str("dingtalk.clientSecret")
	if on && a.client != nil && dt.poll.due(c, 5*time.Second) {
		a.chDingtalkFetch(dt)
	}
	if !on {
		dt.status, dt.poll.at = nil, time.Time{}
	}
	name := q("brand", "DingTalk")
	bot := chBot{mark: chBrandDingtalk, name: chBotName(name), desc: chBotDesc(name), on: on}
	if id != "" && secret != "" {
		bot.state = chDingtalkConn(dt.status)
		if dt.status != nil && !dt.status.Connected {
			bot.extra = func() {
				if wsButton(c.Key("restart"), p, btnOutline, nil, sgTight, q("reconnect", "Reconnect"), swControlH, dt.restarting, dt.restarting).Clicked() {
					a.chDingtalkRestart(dt)
				}
			}
		}
	}
	sGroup(c.Key("dt-bot"), p, "", func() {
		if chBotRow(c, p, bot) {
			chUpdate(s, "dingtalk", "enabled", !on)
		}
		if on {
			sRowOf(c.Key("row-id"), p, sRowSpec{title: q("clientId", "Client ID (AppKey)"), desc: q("getKeysFrom", "Create an app with a robot in stream mode at"),
				link: "https://open-dev.dingtalk.com/fe/app", linkText: q("devConsole", "DingTalk Developer Console"), control: func() {
					v := id
					if chField(c.Key("id"), p, &v, "dingxxxxxxxxxxxx").Label(q("clientId", "Client ID (AppKey)")).Changed() {
						chUpdate(s, "dingtalk", "clientId", v)
					}
				}})
			spec := sRowSpec{title: q("clientSecret", "Client Secret (AppSecret)")}
			chTested(c, &spec, dt.testMsg, dt.testOK)
			a.chSecretRow(c, p, st, "dingtalk", "clientSecret", "", spec, func() {
				if wsButton(c.Key("test"), p, btnOutline, nil, sgTight, q("test", "Test"), swControlH, id == "" || secret == "" || dt.testing, dt.testing).Clicked() {
					a.chDingtalkTest(dt, id, secret)
				}
			})
			a.chModelRow(c, p, st, "dingtalk")
		}
		a.chShowInList(c, p)
	})
	if !on {
		return
	}
	chAccess(c, p, func() {
		wl := s.on("dingtalk.allowlistOnly")
		if sSwitchRow(c.Key("listed"), p, q("allowlistOnly", "Only answer the allowlist"),
			q("allowlistOnlyDescription", "Allowlisted users, and allowlisted groups"), wl, false) {
			chUpdate(s, "dingtalk", "allowlistOnly", !wl)
		}
		if wl {
			a.chIDList(c, p, st, "dingtalk", "allowedUserIds", q("userAllowlist", "User allowlist"), "", q("userIdPlaceholder", "User ID (staffId)"), nil)
			a.chIDList(c, p, st, "dingtalk", "allowedChatIds", q("chatAllowlist", "Group allowlist"), "", q("chatIdPlaceholder", "Group ID, e.g. cidxxxxx"), nil)
		}
	})
	a.chBindings(c.Key("dt-bind"), p, st, "dingtalk", i18n.T("settings.telegram.chatId", "Chat ID"), "cidxxxxx")
}

// chDingtalkConn is the Stream connection's state, and the last error while
// it is down.
func chDingtalkConn(s *api.CHDingtalkStatus) chConn {
	q := func(key, fallback string, args ...any) string {
		return i18n.T("settings.dingtalk."+key, fallback, args...)
	}
	switch {
	case s == nil:
		return chConn{dot: g5Amber500, text: q("connecting", "Connecting…")}
	case s.Connected:
		text := q("connected", "Connected")
		if s.LastEventTime != nil && *s.LastEventTime != 0 {
			text += " · " + q("lastMessage", "Last message {{ago}}", "ago", chAgo(*s.LastEventTime, true))
		}
		return chConn{dot: g5Green500, text: text}
	case !s.Running:
		return chConn{dot: chRed, text: q("notRunning", "Not running"), alert: s.LastError}
	}
	return chConn{dot: g5Amber500, text: q("connecting", "Connecting…"), alert: s.LastError}
}
