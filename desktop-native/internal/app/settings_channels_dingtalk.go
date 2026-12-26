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
				dt.testOK, dt.testMsg = false, err.Error()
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
	sStack(c, sgCardGap, func() {
		chCard(c.Key("dt-bot"), p, sgStackY, func() {
			chBrandHeader(c, p, chBrandDingtalk, 20, sgInlineX, q("bot", "DingTalk Bot"))
			ui.Column(c).Gap(sgStackY).Children(func() {
				if chSwitchRow(c, p, q("enableBot", "Enable DingTalk Bot"), q("enableBotDescription", "Chat with Alma from DingTalk, one-to-one or by @-mentioning the bot in a group"), on, nil) {
					chUpdate(s, "dingtalk", "enabled", !on)
				}
				if !on {
					return
				}
				a.chDingtalkCreds(c.Key("dt-creds"), p, st, id, secret)
				if id != "" && secret != "" {
					chDingtalkConn(c.Key("dt-conn"), p, dt, q, func() { a.chDingtalkRestart(dt) })
				}
				a.chModelField(c.Key("dt-model"), p, st, "dingtalk", i18n.T("settings.weixin.defaultModel", "Default Model"),
					q("defaultModelDescription", "AI model for DingTalk conversations. Falls back to the global default if not set."), i18n.T("settings.weixin.selectModelPlaceholder", "Select model..."))
				if wl := s.on("dingtalk.allowlistOnly"); chSwitchRow(c, p, q("allowlistOnly", "Only Answer the Allowlist"), q("allowlistOnlyDescription", "Only allowlisted users and allowlisted groups get a reply"), wl, nil) {
					chUpdate(s, "dingtalk", "allowlistOnly", !wl)
				}
				if s.on("dingtalk.allowlistOnly") {
					a.chIDList(c, p, st, "dingtalk", "allowedUserIds", nil, q("userAllowlist", "User Allowlist"), "", q("userIdPlaceholder", "User ID (staffId)"), nil)
					a.chIDList(c, p, st, "dingtalk", "allowedChatIds", nil, q("chatAllowlist", "Group Allowlist"), "", q("chatIdPlaceholder", "Group ID, e.g. cidxxxxx"), nil)
				}
			})
		})
		if !on {
			return
		}
		a.chBindings(c.Key("dt-bind"), p, st, "dingtalk", "Chat ID", "e.g. cidxxxxx")
	})
}

// chDingtalkCreds is the robot's Client ID (AppKey) and Client Secret
// (AppSecret), where to get them, and the test.
func (a *App) chDingtalkCreds(c *ui.Context, p *theme.Palette, st *chState, id, secret string) {
	s := &a.sw
	dt := &st.dt
	q := func(key, fallback string, args ...any) string {
		return i18n.T("settings.dingtalk."+key, fallback, args...)
	}
	if st.showToken == nil {
		st.showToken = map[string]bool{}
	}
	ui.Column(c).Gap(sgCardListGap).Children(func() {
		ui.Column(c).Children(func() {
			sLabel(c, p, q("clientId", "Client ID (AppKey)")).Margin(0, 0, sgListItemPad, 0)
			v := id
			if chMonoInput(c.Key("id"), p, &v, "dingxxxxxxxxxxxx").Changed() {
				chUpdate(s, "dingtalk", "clientId", v)
			}
		})
		ui.Column(c).Children(func() {
			sLabel(c, p, q("clientSecret", "Client Secret (AppSecret)")).Margin(0, 0, sgListItemPad, 0)
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Start).Children(func() {
				v := secret
				in := chMonoInput(c.Key("secret"), p, &v, "")
				if !st.showToken["dingtalk"] {
					in.Password()
				}
				if in.Changed() {
					chUpdate(s, "dingtalk", "clientSecret", v)
				}
				if chEyeButton(c, p, st.showToken["dingtalk"]) {
					st.showToken["dingtalk"] = !st.showToken["dingtalk"]
				}
			})
			ui.Row(c).Height(26).Gap(sgIconX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Margin(sgIconX, 0, 0, 0).Children(func() {
				ui.RichText(c).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, q("getKeysFrom", "Create an app with a robot in Stream mode at")+" ")
					chLinkText(c, q("devConsole", "DingTalk Developer Console"), "https://open-dev.dingtalk.com/fe/app")
				})
				label := q("test", "Test")
				if dt.testing {
					label = i18n.T("settings.telegram.testing", "Testing...")
				}
				if chSmallButton(c, p, label, id == "" || secret == "" || dt.testing, dt.testing).Clicked() {
					a.chDingtalkTest(dt, id, secret)
				}
			})
			if dt.testMsg != "" {
				fg, icon := p.Destructive, siChCircleX
				if dt.testOK {
					fg, icon = chGreen, siChCircleCheck
				}
				ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Margin(sgListItemPad, 0, 0, 0).Children(func() {
					ui.Icon(c, icon).Size(12, 12).Shrink(0).TextColor(fg)
					ui.Text(c, dt.testMsg).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Grow(1).MinWidth(0)
				})
			}
		})
	})
}

// chDingtalkConn is one line: the Stream connection's state, the last
// error while it is down, and Reconnect.
func chDingtalkConn(c *ui.Context, p *theme.Palette, dt *chDingtalkState, q func(string, string, ...any) string, restart func()) {
	col, label := chYellow, q("connecting", "Connecting…")
	errText := ""
	if s := dt.status; s != nil {
		switch {
		case s.Connected:
			col, label = chGreen, q("connected", "Connected")
		case !s.Running:
			col, label = chRed, q("notRunning", "Not running")
		}
		if !s.Connected {
			errText = s.LastError
		}
	}
	ui.Column(c).Gap(sgTextY).Children(func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
				chDot(c, col)
				ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if s := dt.status; s != nil && s.Connected && s.LastEventTime != nil && *s.LastEventTime != 0 {
					ui.Text(c, q("lastMessage", "Last message {{ago}}", "ago", chAgo(*s.LastEventTime, true))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
				}
			})
			if dt.status != nil && !dt.status.Connected {
				if chXsButton(c.Key("restart"), p, siChRefreshCw, q("reconnect", "Reconnect"), dt.restarting).Clicked() {
					restart()
				}
			}
		})
		if errText != "" {
			ui.Text(c, errText).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
		}
	})
}

// chDingtalkBlocked is chFeishuBlocked for the DingTalk lists.
func (a *App) chDingtalkBlocked(c *ui.Context, p *theme.Palette, st *chState, key string, ids []string) {
	if st.dt.status == nil {
		return
	}
	a.chBlockedChips(c, p, "dingtalk", key, ids, st.dt.status.Blocked)
}
