package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ChannelsSettings.tsx: a six-column TabsList (Telegram, Discord, 飞书,
// Lark, WeChat, Email) over each platform's settings. Telegram and
// Discord live here with the pieces they share (the default-model
// combobox, ID chips, ChannelWorkspaceBindings); Feishu/Lark and WeChat
// are in settings_channels_qr.go, Email in settings_channels_email.go.

func init() {
	settingsPages["channels"] = (*App).settingsChannels
}

var chBlue = ui.Hex("#728aaf")  // text-blue-500
var chGreen = ui.Hex("#87ae8d") // text-green-500

// chState is the Channels section's own state.
type chState struct {
	tab string

	showToken map[string]bool   // per section
	idInput   map[string]string // per list key

	// Telegram
	tgTesting       bool
	tgTestOK        bool
	tgTestMsg       string
	tgDetecting     bool
	tgDetectMsg     string
	tgDetected      []api.CHTelegramUser
	scanStatus      string // "", "scanning", "confirm", "clearing"
	scanCount       int
	cleanupMsg      string
	pattern         string
	patternDeleting bool

	// the default-model combobox
	modelsAsked bool
	models      []chModelOpt
	picks       map[string]*chModelPick

	// ChannelWorkspaceBindings
	wsAsked    bool
	workspaces []api.WSWorkspace
	binds      map[string]*chBindState

	fs map[string]*chFeishuState
	wx chWeixinState
	rf chRaftState
	dt chDingtalkState
	em chEmailState
	pc chPluginState
}

func (st *chState) pick(key string) *chModelPick {
	if st.picks == nil {
		st.picks = map[string]*chModelPick{}
	}
	if st.picks[key] == nil {
		st.picks[key] = &chModelPick{}
	}
	return st.picks[key]
}

func (st *chState) bind(key string) *chBindState {
	if st.binds == nil {
		st.binds = map[string]*chBindState{}
	}
	if st.binds[key] == nil {
		st.binds[key] = &chBindState{}
	}
	return st.binds[key]
}

// chDefaults is each section's fallback object (settings.x || {...}).
var chDefaults = map[string]map[string]any{
	"telegram": {"enabled": false, "botToken": "", "allowedUserIds": []any{}, "defaultModel": ""},
	"discord":  {"enabled": false, "botToken": "", "allowedGuildIds": []any{}, "allowedChannelIds": []any{}, "defaultModel": ""},
	"feishu":   {"enabled": false, "defaultModel": "", "replyInThread": false, "allowlistOnly": false, "allowedUserIds": []any{}, "allowedChatIds": []any{}, "noMentionChatIds": []any{}},
	"lark":     {"enabled": false, "defaultModel": "", "replyInThread": false, "allowlistOnly": false, "allowedUserIds": []any{}, "allowedChatIds": []any{}, "noMentionChatIds": []any{}},
	"weixin":   {"enabled": false, "defaultModel": ""},
	"raft":     {"enabled": false, "credential": "", "defaultModel": ""},
	"dingtalk": {"enabled": false, "clientId": "", "clientSecret": "", "defaultModel": "", "allowlistOnly": false, "allowedUserIds": []any{}, "allowedChatIds": []any{}},

	"pluginChannels": {"chats": []any{}},
}

// chStrList is an ID list as the TSX normalises it: an array, or a JSON
// string holding one, else empty.
func chStrList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			} else if e != nil {
				out = append(out, fmt.Sprint(e))
			}
		}
	case []string:
		out = append(out, x...)
	case string:
		var arr []any
		if json.Unmarshal([]byte(x), &arr) == nil {
			return chStrList(arr)
		}
	}
	return out
}

func chAnyList(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

// chUpdate is update<X>({key: v}): onUpdate({x: {...x, key: v}}), the
// section written whole.
func chUpdate(s *settingsWindow, section, key string, v any) {
	m := map[string]any{}
	if cur, ok := s.get(section).(map[string]any); ok {
		for k, e := range cur {
			m[k] = deepCopy(e)
		}
	} else {
		for k, e := range chDefaults[section] {
			m[k] = deepCopy(e)
		}
	}
	switch section {
	case "telegram":
		m["allowedUserIds"] = chAnyList(chStrList(m["allowedUserIds"]))
	case "discord":
		m["allowedGuildIds"] = chAnyList(chStrList(m["allowedGuildIds"]))
		m["allowedChannelIds"] = chAnyList(chStrList(m["allowedChannelIds"]))
	case "feishu", "lark":
		m["allowedUserIds"] = chAnyList(chStrList(m["allowedUserIds"]))
		m["allowedChatIds"] = chAnyList(chStrList(m["allowedChatIds"]))
		m["noMentionChatIds"] = chAnyList(chStrList(m["noMentionChatIds"]))
	case "dingtalk":
		m["allowedUserIds"] = chAnyList(chStrList(m["allowedUserIds"]))
		m["allowedChatIds"] = chAnyList(chStrList(m["allowedChatIds"]))
	}
	m[key] = v
	s.set(section, m)
}

func (a *App) settingsChannels(c *ui.Context, p *theme.Palette) {
	st := pageState[chState](&a.sw, "channels")
	if st.tab == "" {
		st.tab = "telegram"
	}
	a.chPluginPoll(c, st)
	a.w7ChFrame(st) // w7_reentry.go: a switched-to tab mounts afresh
	sgStack(c, func() {
		sgBlock(c, func() { chTabsList(c, p, st, chTabsNow(&a.sw, st)) })
		a.chShowInList(c, p)
		sgStack(c.Key("ch-"+st.tab), func() {
			switch st.tab {
			case "telegram":
				a.chTelegram(c, p, st)
			case "discord":
				a.chDiscord(c, p, st)
			case "feishu", "lark":
				a.chFeishu(c, p, st, st.tab)
			case "weixin":
				a.chWeixin(c, p, st)
			case "dingtalk":
				a.chDingtalk(c, p, st)
			case "raft":
				a.chRaft(c, p, st)
			case "email":
				a.chEmail(c, p, st)
			case chPluginTab:
				a.chPlugins(c, p, st)
			}
		})
	})
}

var chTabs = []chTab{
	{"telegram", "Telegram"}, {"discord", "Discord"}, {"feishu", "飞书"},
	{"lark", "Lark"}, {"dingtalk", "钉钉"}, {"weixin", "WeChat"}, {"raft", "Raft"}, {"email", "Email"},
}

type chTabBgKey struct{}

// chTabsList is TabsList className="grid w-full grid-cols-6": bg-muted,
// rounded-lg, p-[3px], h-9, its triggers rounded-md text-sm font-medium,
// the active one bg-background shadow-sm (transition-all 150ms).
func chTabsList(c *ui.Context, p *theme.Palette, st *chState, tabs []chTab) {
	if z6rChTabs(c, st, tabs) { // z6: the retro tab strip (z6r_chrome.go)
		return
	}
	ui.Row(c).Height(32.5).Padding(sgTextY).Radius(7.375).Background(p.Muted).Children(func() {
		for _, t := range tabs {
			active := st.tab == t.id
			b := ui.ButtonBase(c.Key("tab-" + t.id)).Grow(1).Basis(0).Height(26).Radius(radiusSm).
				Justify(ui.Center).AlignItems(ui.Center).Label(t.label).Role(ui.RoleTab)
			fg := p.MutedForeground
			v := float32(0)
			if active {
				v = 1
				fg = ui.RGBA(26, 26, 26, 1)
				if p.Dark {
					fg = p.Foreground
				}
			}
			v = fadeValue(b, chTabBgKey{}, v, hoverDuration)
			fg = fadeColor(b, fgKey{}, fg, hoverDuration)
			if v > 0 {
				b.Background(p.Background.Alpha(v)).
					Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1*v)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1*v))
			}
			b.Children(func() {
				ui.Text(c, t.label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).MaxLines(1)
			})
			if b.Clicked() {
				st.tab = t.id
			}
		}
	})
}

// ---- shared pieces ----

// chCard is a settings card (sgCardBox) with the grid's padding, its
// pieces gap apart.
func chCard(c *ui.Context, p *theme.Palette, gap float32, fn func()) ui.Element {
	return sgCardBox(c, p).Padding(sgPadY(), sgCardPadX).Gap(gap).Children(fn)
}

// chHeader is the flex items-center gap-N header: a muted icon and the
// text-lg font-medium h3, mb below it.
func chHeader(c *ui.Context, p *theme.Palette, icon *ui.SVG, size, gap float32, title string, mb float32) {
	ui.Row(c).Gap(gap).AlignItems(ui.Center).Margin(0, 0, mb, 0).Children(func() {
		ui.Icon(c, icon).Size(size, size).Shrink(0).TextColor(p.MutedForeground)
		sH3(c, p, title, 0)
	})
}

// chIconLabel is flex items-center gap-2: a muted icon and a Label.
func chIconLabel(c *ui.Context, p *theme.Palette, icon *ui.SVG, size float32, label string) {
	ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon).Size(size, size).Shrink(0).TextColor(p.MutedForeground)
		sLabel(c, p, label)
	})
}

// chShowInList is the sidebar's Show External Chats where the channels
// are set up: a bot's chats (WeChat, Telegram…) stay out of the chat list
// until it is on, and its only other home was the sidebar's More menu
// (X: @iamforu_).
func (a *App) chShowInList(c *ui.Context, p *theme.Palette) {
	on := a.palExternal()
	label := i18n.T("settings.channels.showInChatList", "Show channel chats in the chat list")
	chCard(c.Key("ch-in-list"), p, sgStackY, func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgCardListGap).Children(func() {
			sLabel(c, p, label).Grow(1).MinWidth(0)
			if sSwitch(c, p, label, on) {
				a.palSetExternal(!on)
			}
		})
	})
}

// chSwitchRow is flex items-center justify-between: a Label with its
// text-xs mt-0.5 description, and the Switch. It reports a toggle.
func chSwitchRow(c *ui.Context, p *theme.Palette, label, desc string, on bool, icon *ui.SVG) bool {
	var clicked bool
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgCardListGap).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			if icon != nil {
				chIconLabel(c, p, icon, 14, label)
			} else {
				sLabel(c, p, label)
			}
			sDesc(c, p, desc, 0).Margin(sgChipPadY, 0, 0, 0)
		})
		clicked = sSwitch(c, p, label, on)
	})
	return clicked
}

// chMonoInput is Input className="font-mono text-sm".
func chMonoInput(c *ui.Context, p *theme.Palette, v *string, ph string) ui.Element {
	return g2Input(c, p, v, ph, 0).Font(theme.FontMono).Grow(1).MinWidth(0)
}

// chSmallButton is a small secondary button, a spinner leading it while
// spin (mgBtn).
func chSmallButton(c *ui.Context, p *theme.Palette, label string, disabled, spin bool) ui.Element {
	var icon *ui.SVG
	if spin {
		icon = siAbLoader2
	}
	return mgBtn(c, p, btnOpt{V: btnOutline, Sm: true, Icon: icon, Spin: spin, Label: label, Disabled: disabled}).Shrink(0)
}

// chDangerButton is the danger text button, h high (≤26.5 is the small
// size), with a leading icon or a spinner (mgBtn).
func chDangerButton(c *ui.Context, p *theme.Palette, label string, h float32, disabled, spin bool, icon *ui.SVG) ui.Element {
	if spin {
		icon = siAbLoader2
	}
	return mgBtn(c, p, btnOpt{V: btnDanger, Sm: h <= 26.5, Icon: icon, Spin: spin, Label: label, Disabled: disabled}).Shrink(0)
}

// chEyeButton is Button variant="ghost" size="icon" with Eye / EyeOff.
func chEyeButton(c *ui.Context, p *theme.Palette, shown bool) bool {
	icon := siChEye
	if shown {
		icon = siChEyeOff
	}
	b := ui.ButtonBase(c).Size(22.8, 22.8).Shrink(0).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Label("Toggle token")
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(p.Foreground) })
	return b.Clicked()
}

// chLinkText is an inline a.text-blue-500.hover:underline inside a
// RichText's Children.
func chLinkText(c *ui.Context, label, url string) {
	l := ui.Text(c, label).TextColor(chBlue).Cursor(ui.CursorPointer)
	if l.Hovered() {
		l.Underline()
	}
	if l.Clicked() {
		openExternal(url)
	}
}

// chIDChips is the flex-wrap gap-2 mt-2 list of span.px-2.py-1.rounded-md
// bg-muted text-sm font-mono chips with their × buttons; it returns the
// id removed, if any.
func chIDChips(c *ui.Context, p *theme.Palette, ids []string) string {
	removed := ""
	if len(ids) == 0 {
		return ""
	}
	ui.Row(c).Wrap().Gap(sgIconX).Margin(sgIconX, 0, 0, 0).Children(func() {
		for _, id := range ids {
			ui.Row(c.Key("chip-"+id)).Padding(sgTextY, sgIconX).Radius(radiusMd).Background(p.Muted).Gap(sgTextY).AlignItems(ui.Center).Children(func() {
				ui.Text(c, id).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
				x := ui.ButtonBase(c).Label("Remove "+id).Margin(0, 0, 0, sgTextY)
				fg := p.MutedForeground
				if x.Hovered() {
					fg = p.Destructive
				}
				fg = fadeColor(x, fgKey{}, fg, hoverDuration)
				x.Children(func() {
					ui.Text(c, "×").FontSize(textSm).LineHeight(lhSm).TextColor(fg)
				})
				if x.Clicked() {
					removed = id
				}
			})
		}
	})
	return removed
}

// chIDList is a label (+ icon), its hint, an input with Add (and extra
// buttons), and the chips, writing section.key.
func (a *App) chIDList(c *ui.Context, p *theme.Palette, st *chState, section, key string, icon *ui.SVG, label, hint, ph string, extra func()) {
	s := &a.sw
	if st.idInput == nil {
		st.idInput = map[string]string{}
	}
	ids := chStrList(s.get(section + "." + key))
	in := section + "." + key // each list's draft is its own
	add := func() {
		id := strings.TrimSpace(st.idInput[in])
		if id == "" {
			return
		}
		for _, e := range ids {
			if e == id {
				return
			}
		}
		chUpdate(s, section, key, chAnyList(append(append([]string{}, ids...), id)))
		st.idInput[in] = ""
	}
	ui.Column(c.Key("ids-" + key)).Gap(sgIconX).Children(func() {
		if icon != nil {
			chIconLabel(c, p, icon, 14, label)
		} else {
			sLabel(c, p, label)
		}
		if hint != "" {
			sDesc(c, p, hint, 0)
		}
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Start).Children(func() {
			v := st.idInput[in]
			field := chMonoInput(c, p, &v, ph)
			st.idInput[in] = v
			if field.Submitted() {
				add()
			}
			if sButton(c, p, btnOutlineSm, i18n.T("settings."+section+".add", i18n.T("settings.telegram.add", "Add")), false).Clicked() {
				add()
			}
			if extra != nil {
				extra()
			}
		})
		switch section {
		case "telegram":
			a.chTelegramDetected(c, p, st, ids)
		case "feishu", "lark":
			a.chFeishuBlocked(c, p, st, section, key, ids)
		case "dingtalk":
			a.chDingtalkBlocked(c, p, st, key, ids)
		}
		if r := chIDChips(c, p, ids); r != "" {
			var next []string
			for _, e := range ids {
				if e != r {
					next = append(next, e)
				}
			}
			chUpdate(s, section, key, chAnyList(next))
		}
	})
}

// ---- Telegram ----

func (a *App) chTelegram(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	T := i18n.T
	on := s.on("telegram.enabled")
	sStack(c, sgCardGap, func() {
		chCard(c.Key("tg-bot"), p, sgStackY, func() {
			chBrandHeader(c, p, chBrandTelegram, 20, sgInlineX, T("settings.telegram.telegramBot", "Telegram Bot"))
			ui.Column(c).Gap(sgStackY).Children(func() {
				if chSwitchRow(c, p, T("settings.telegram.enableBot", "Enable Telegram Bot"), T("settings.telegram.enableBotDescription", ""), on, nil) {
					chUpdate(s, "telegram", "enabled", !on)
				}
				if !on {
					return
				}
				a.chTelegramToken(c.Key("tg-token"), p, st)
				a.chIDList(c, p, st, "telegram", "allowedUserIds", nil, T("settings.telegram.allowedUserIds", "Allowed User IDs"),
					T("settings.telegram.allowedUserIdsDescription", ""), T("settings.telegram.userIdPlaceholder", "Telegram user ID"), func() {
						token := s.str("telegram.botToken")
						label := T("settings.telegram.detect", "Detect")
						if st.tgDetecting {
							label = T("settings.telegram.detecting", "Detecting...")
						}
						if wsButton(c.Key("detect"), p, btnOutline, nil, sgTight, label, 26, token == "" || st.tgDetecting, st.tgDetecting).Clicked() {
							a.chDetectUsers(st, token)
						}
					})
				a.chModelField(c.Key("tg-model"), p, st, "telegram", T("settings.telegram.defaultModel", "Default Model"),
					T("settings.telegram.defaultModelDescription", ""), T("settings.telegram.selectModelPlaceholder", "Select a model..."))
			})
		})
		if !on {
			return
		}
		a.chBindings(c.Key("tg-bind"), p, st, "telegram", T("settings.telegram.chatId", "Chat ID"), T("settings.telegram.chatIdPlaceholder", "e.g. 123456789"))
		a.chCleanup(c.Key("tg-clean"), p, st)
	})
}

func (a *App) chTelegramToken(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	T := i18n.T
	if st.showToken == nil {
		st.showToken = map[string]bool{}
	}
	ui.Column(c).Children(func() {
		sLabel(c, p, T("settings.telegram.botToken", "Bot Token")).Margin(0, 0, sgListItemPad, 0)
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Start).Children(func() {
			tok := s.str("telegram.botToken")
			in := chMonoInput(c.Key("tok"), p, &tok, "123456:ABC-DEF...")
			if !st.showToken["telegram"] {
				in.Password()
			}
			if in.Changed() {
				chUpdate(s, "telegram", "botToken", tok)
			}
			if chEyeButton(c, p, st.showToken["telegram"]) {
				st.showToken["telegram"] = !st.showToken["telegram"]
			}
		})
		ui.Row(c).Height(26).Gap(sgIconX).AlignItems(ui.Center).Margin(sgIconX, 0, 0, 0).Children(func() {
			ui.RichText(c).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Children(func() {
				ui.Text(c, T("settings.telegram.getTokenFrom", "Get a token from")+" ")
				chLinkText(c, "@BotFather", "https://t.me/BotFather")
			})
			label := T("settings.telegram.sendTestMessage", "Send Test Message")
			if st.tgTesting {
				label = T("settings.telegram.testing", "Testing...")
			}
			token := s.str("telegram.botToken")
			if chSmallButton(c, p, label, token == "" || st.tgTesting, st.tgTesting).Clicked() {
				a.chTestTelegram(st, token, chStrList(s.get("telegram.allowedUserIds")))
			}
		})
		if st.tgTestMsg != "" {
			fg, icon := p.Destructive, siChCircleX
			if st.tgTestOK {
				fg, icon = chGreen, siChCircleCheck
			}
			ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Margin(sgListItemPad, 0, 0, 0).Children(func() {
				ui.Icon(c, icon).Size(12, 12).Shrink(0).TextColor(fg)
				ui.Text(c, st.tgTestMsg).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
			})
		}
	})
}

func (a *App) chTestTelegram(st *chState, token string, ids []string) {
	client := a.client
	if client == nil || token == "" {
		return
	}
	T := i18n.T
	st.tgTesting, st.tgTestMsg = true, ""
	first := ""
	if len(ids) > 0 {
		first = ids[0]
	}
	go func() {
		r, err := client.CHTestTelegram(a.ctx, token, first)
		a.update(func() {
			st.tgTesting = false
			switch {
			case err != nil:
				st.tgTestOK, st.tgTestMsg = false, err.Error()
			case r.OK:
				st.tgTestOK = true
				user, name := "", ""
				if r.Bot != nil {
					user, name = r.Bot.Username, r.Bot.FirstName
				}
				parts := []string{"@" + user + " (" + name + ")"}
				if r.MessageSent {
					parts = append(parts, T("settings.telegram.testMessageSent", "Test message sent"))
				} else if r.SendError != "" {
					parts = append(parts, T("settings.telegram.sendFailed", "Send failed: {{error}}", "error", r.SendError))
				}
				st.tgTestMsg = strings.Join(parts, " — ")
			default:
				st.tgTestOK = false
				st.tgTestMsg = r.Error
				if st.tgTestMsg == "" {
					st.tgTestMsg = T("settings.telegram.testFailed", "Test failed")
				}
			}
		})
	}()
}

func (a *App) chDetectUsers(st *chState, token string) {
	client := a.client
	if client == nil || token == "" {
		return
	}
	T := i18n.T
	st.tgDetecting, st.tgDetected, st.tgDetectMsg = true, nil, ""
	go func() {
		ok, users, err := client.CHDetectTelegramUsers(a.ctx, token)
		a.update(func() {
			st.tgDetecting = false
			switch {
			case err != nil:
				st.tgDetectMsg = T("settings.telegram.detectionFailed", "Detection failed")
			case ok && len(users) > 0:
				st.tgDetected = users
				st.tgDetectMsg = T("settings.telegram.foundUsers", "Found {{num}} users", "num", fmt.Sprint(len(users)))
			default:
				st.tgDetectMsg = T("settings.telegram.noUsersFound", "No users found")
			}
		})
	}()
}

// chTelegramDetected is the detect message and the detected-user chips.
func (a *App) chTelegramDetected(c *ui.Context, p *theme.Palette, st *chState, ids []string) {
	s := &a.sw
	if st.tgDetectMsg != "" && len(st.tgDetected) == 0 {
		sDesc(c.Key("detect-msg"), p, st.tgDetectMsg, 0).Margin(sgTextY, 0, 0, 0)
	}
	if len(st.tgDetected) == 0 {
		return
	}
	has := func(id string) bool {
		for _, e := range ids {
			if e == id {
				return true
			}
		}
		return false
	}
	ui.Column(c.Key("detected")).Gap(sgTextY).Margin(sgIconX, 0, 0, 0).Children(func() {
		sDesc(c, p, i18n.T("settings.telegram.detectedUsersHint", "Click a user to add them"), 0)
		ui.Row(c).Wrap().Gap(sgIconX).Children(func() {
			for _, u := range st.tgDetected {
				added := has(u.ID)
				label := u.FirstName
				if u.Username != "" {
					label += " (@" + u.Username + ")"
				}
				label += " — " + u.ID
				b := ui.ButtonBase(c.Key("u-"+u.ID)).Padding(sgTextY, sgIconX).Radius(radiusMd).Gap(sgTextY).AlignItems(ui.Center).Label(label)
				fg := p.Foreground
				switch {
				case added:
					b.Background(p.Primary.Alpha(0.2))
					fg = p.Primary
				case b.Hovered():
					b.Background(p.Muted.Alpha(0.8))
				default:
					b.Background(p.Muted)
				}
				b.Transition(colorFade(hoverDuration)).Children(func() {
					ui.Text(c, label).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
					if added {
						ui.Icon(c, siChCircleCheck).Size(9.75, 9.75).TextColor(fg).Margin(0, 0, 0, sgTextY)
					}
				})
				if b.Clicked() && !added {
					chUpdate(s, "telegram", "allowedUserIds", chAnyList(append(append([]string{}, ids...), u.ID)))
				}
			}
		})
	})
}

// chCleanup is the Session Cleanup card.
func (a *App) chCleanup(c *ui.Context, p *theme.Palette, st *chState) {
	T := i18n.T
	chCard(c, p, sgStackY, func() {
		ui.Column(c).Gap(sgStackY).Children(func() {
			chIconLabel(c, p, siChTrash2, 16, T("settings.telegram.sessionCleanup", "Session Cleanup"))
			sDesc(c, p, T("settings.telegram.sessionCleanupDescription", ""), 0)
			ui.Row(c.Key("scan-" + st.scanStatus)).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				if st.scanStatus == "confirm" {
					ui.RichText(c,
						ui.Span{Text: T("settings.telegram.foundInactivePrefix", "Found") + " "},
						ui.Span{Text: fmt.Sprint(st.scanCount), Weight: 500},
						ui.Span{Text: i18n.Counted("", T("settings.telegram.foundInactiveSuffix", "inactive sessions"))},
					).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					if chDangerButton(c, p, T("settings.telegram.delete", "Delete"), 26, false, false, nil).Clicked() {
						a.chClearInactive(st, false)
					}
					if mgBtn(c, p, btnOpt{V: btnGhost, Sm: true, Label: T("settings.telegram.cancel", "Cancel")}).Clicked() {
						st.scanStatus, st.scanCount = "", 0
					}
					return
				}
				busy := st.scanStatus == "scanning" || st.scanStatus == "clearing"
				label := T("settings.telegram.clearInactiveSessions", "Clear Inactive Sessions")
				if st.scanStatus == "clearing" {
					label = T("settings.telegram.clearing", "Clearing...")
				}
				if wsButton(c, p, btnOutline, nil, sgTight, label, 26, busy, busy).Clicked() && !busy {
					a.chClearInactive(st, true)
				}
			})
			ui.Column(c).Gap(sgIconX).Children(func() {
				sLabel(c, p, T("settings.telegram.batchDeleteByTitle", "Batch Delete by Title"))
				sDesc(c, p, T("settings.telegram.batchDeleteDescription", ""), 0)
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					g2Input(c, p, &st.pattern, T("settings.telegram.patternPlaceholder", "e.g. Telegram:"), 0).Grow(1).MaxWidth(260)
					dis := strings.TrimSpace(st.pattern) == "" || st.patternDeleting
					if chDangerButton(c, p, T("settings.telegram.deleteMatching", "Delete Matching"), 26, dis, st.patternDeleting, nil).Clicked() && !dis {
						a.chDeleteByPattern(st)
					}
				})
			})
			if st.cleanupMsg != "" {
				sDesc(c.Key("cleanup-msg"), p, st.cleanupMsg, 0)
			}
		})
	})
}

func (a *App) chClearInactive(st *chState, dry bool) {
	client := a.client
	if client == nil {
		return
	}
	T := i18n.T
	if dry {
		st.cleanupMsg, st.scanStatus, st.scanCount = "", "scanning", 0
	} else {
		st.scanStatus = "clearing"
	}
	go func() {
		count, deleted, err := client.CHClearInactiveTelegram(a.ctx, dry)
		a.update(func() {
			switch {
			case err != nil:
				st.scanStatus, st.scanCount = "", 0
				st.cleanupMsg = err.Error()
			case dry && count == 0:
				st.scanStatus = ""
				st.cleanupMsg = T("settings.telegram.noInactiveSessions", "No inactive sessions found")
			case dry:
				st.scanStatus, st.scanCount = "confirm", count
			default:
				st.scanStatus, st.scanCount = "", 0
				st.cleanupMsg = T("settings.telegram.deletedInactiveSessions", "Deleted {{num}} inactive sessions", "num", fmt.Sprint(deleted))
			}
		})
	}()
}

func (a *App) chDeleteByPattern(st *chState) {
	pattern := strings.TrimSpace(st.pattern)
	if pattern == "" || a.client == nil {
		return
	}
	T := i18n.T
	a.wsConfirm(T("settings.telegram.deleteByPatternConfirm", "Delete all threads whose title contains \"{{pattern}}\"?", "pattern", pattern), func() {
		client := a.client
		st.patternDeleting, st.cleanupMsg = true, ""
		go func() {
			deleted, skipped, err := client.CHBatchDeleteByTitle(a.ctx, pattern)
			a.update(func() {
				st.patternDeleting = false
				switch {
				case err != nil:
					st.cleanupMsg = err.Error()
				case skipped > 0:
					st.cleanupMsg = T("settings.telegram.deletedThreadsWithSkipped", "Deleted {{num}} threads ({{skipped}} skipped)",
						"num", fmt.Sprint(deleted), "skipped", fmt.Sprint(skipped))
					st.pattern = ""
				default:
					st.cleanupMsg = T("settings.telegram.deletedThreads", "Deleted {{num}} threads", "num", fmt.Sprint(deleted))
					st.pattern = ""
				}
			})
		}()
	})
}

// ---- Discord ----

const chDiscordPortal = "https://discord.com/developers/applications"

func (a *App) chDiscord(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	T := i18n.T
	on := s.on("discord.enabled")
	if st.showToken == nil {
		st.showToken = map[string]bool{}
	}
	sStack(c, sgCardGap, func() {
		chCard(c.Key("dc-bot"), p, sgStackY, func() {
			chBrandHeader(c, p, chBrandDiscord, 20, sgInlineX, T("settings.discord.discordBot", "Discord Bot"))
			ui.Column(c).Gap(sgStackY).Children(func() {
				if chSwitchRow(c, p, T("settings.discord.enableBot", "Enable Discord Bot"), T("settings.discord.enableBotDescription", ""), on, nil) {
					chUpdate(s, "discord", "enabled", !on)
				}
				if !on {
					return
				}
				ui.Column(c.Key("dc-token")).Children(func() {
					sLabel(c, p, T("settings.discord.botToken", "Bot Token")).Margin(0, 0, sgListItemPad, 0)
					ui.Row(c).Gap(sgIconX).AlignItems(ui.Start).Children(func() {
						tok := s.str("discord.botToken")
						in := chMonoInput(c.Key("tok"), p, &tok, "MTIz...")
						if !st.showToken["discord"] {
							in.Password()
						}
						if in.Changed() {
							chUpdate(s, "discord", "botToken", tok)
						}
						if chEyeButton(c, p, st.showToken["discord"]) {
							st.showToken["discord"] = !st.showToken["discord"]
						}
					})
					ui.RichText(c).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(sgIconX, 0, 0, 0).Children(func() {
						ui.Text(c, T("settings.discord.createBotAt", "Create a bot at")+" ")
						chLinkText(c, "Discord Developer Portal", chDiscordPortal)
						ui.Text(c, ". "+T("settings.discord.enableIntentBefore", "Enable the")+" ")
						ui.Text(c, "MESSAGE CONTENT").FontWeight(700)
						ui.Text(c, " "+T("settings.discord.enableIntentAfter", "intent."))
					})
				})
				a.chModelField(c.Key("dc-model"), p, st, "discord", T("settings.discord.defaultModel", "Default Model"),
					T("settings.discord.defaultModelDescription", ""), T("settings.discord.selectModelPlaceholder", "Select a model..."))
			})
		})
		if !on {
			return
		}
		chCard(c.Key("dc-access"), p, sgStackY, func() {
			chHeader(c, p, siChShield, 20, sgInlineX, T("settings.discord.accessControl", "Access Control"), 0)
			sDesc(c, p, T("settings.discord.accessControlDescription", ""), 0)
			ui.Column(c).Gap(sgStackY).Children(func() {
				a.chIDList(c, p, st, "discord", "allowedGuildIds", siChShield, T("settings.discord.allowedServerIds", "Allowed Server IDs"),
					T("settings.discord.allowedServerIdsDescription", ""), T("settings.discord.serverIdPlaceholder", "Server ID"), nil)
				a.chIDList(c, p, st, "discord", "allowedChannelIds", siChHash, T("settings.discord.allowedChannelIds", "Allowed Channel IDs"),
					T("settings.discord.allowedChannelIdsDescription", ""), T("settings.discord.channelIdPlaceholder", "Channel ID"), nil)
				ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(sgIconX, 0, 0, 0).Children(func() {
					m := s.on("discord.ignoreNonMentionMessages")
					if chSwitchRow(c, p, T("settings.discord.mentionOnlyMode", "Mention-only mode"), T("settings.discord.mentionOnlyDescription", ""), m, siChAtSign) {
						chUpdate(s, "discord", "ignoreNonMentionMessages", !m)
					}
				})
			})
		})
		chCard(c.Key("dc-guide"), p, sgStackY, func() {
			chHeader(c, p, siChBot, 20, sgInlineX, T("settings.discord.setupGuide", "Setup Guide"), 0)
			ui.Column(c).Gap(sgIconX).Children(func() {
				item := func(n int, fn func()) {
					ui.RichText(c.Key(fmt.Sprint("step", n))).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Children(func() {
						ui.Text(c, fmt.Sprintf("%d. ", n))
						fn()
					})
				}
				k := func(key string) string { return T("settings.discord."+key, "") }
				item(1, func() {
					ui.Text(c, k("setupStep1Before")+" ")
					chLinkText(c, "Discord Developer Portal", chDiscordPortal)
					ui.Text(c, " "+k("setupStep1After"))
				})
				item(2, func() { ui.Text(c, k("setupStep2")) })
				item(3, func() {
					ui.Text(c, k("setupStep3Before")+" ")
					ui.Text(c, "MESSAGE CONTENT Intent").FontWeight(700)
					ui.Text(c, " "+k("setupStep3After"))
				})
				item(4, func() {
					ui.Text(c, k("setupStep4Before")+" ")
					ui.Text(c, "bot").FontWeight(700)
					ui.Text(c, " "+k("setupStep4After"))
				})
				item(5, func() { ui.Text(c, k("setupStep5")) })
				item(6, func() { ui.Text(c, k("setupStep6")) })
			})
		})
		a.chBindings(c.Key("dc-bind"), p, st, "discord", T("settings.discord.channelId", "Channel ID"), T("settings.discord.bindingChannelPlaceholder", ""))
	})
}

// ---- default model (SafePromptInputModelCombobox) ----

type chModelOpt struct {
	value, label, modelID, providerID, providerName string
	reasoning                                       bool
	levels                                          []string
}

type chModelPick struct {
	open    bool
	pres    presence
	search  string
	hi      int
	h       float32
	focused bool
}

// chLoadModels builds modelOptions: every enabled, ready provider's
// GET /api/providers/:id/models, or its availableModels on error.
func (a *App) chLoadModels(st *chState) {
	if st.modelsAsked || a.client == nil {
		return
	}
	st.modelsAsked = true
	a.chFetchModels(func(opts []chModelOpt) { st.models = opts })
}

// chFetchModels loads the ready providers' models off the UI thread and
// hands them to done on it.
func (a *App) chFetchModels(done func([]chModelOpt)) { a.chFetchModelsFor(false, done) }

// chFetchAgentModels is chFetchModels with the enabled ACP providers' models
// too: an agent whose preferred model is one runs as that ACP agent
// (agentExecutor's resolveExplicitACPModel; Discord: tangcuyu).
func (a *App) chFetchAgentModels(done func([]chModelOpt)) { a.chFetchModelsFor(true, done) }

func (a *App) chFetchModelsFor(withACP bool, done func([]chModelOpt)) {
	client := a.client
	go func() {
		provs, err := client.CHProviders(a.ctx)
		if err != nil {
			a.update(func() { done(nil) })
			return
		}
		var opts []chModelOpt
		for _, pr := range provs {
			if !pr.Enabled || !(pr.Ready() || withACP && pr.Type == "acp") {
				continue
			}
			models, err := client.CHProviderModels(a.ctx, pr.ID)
			if err != nil {
				models = pr.CHAvailableModels()
			}
			for _, m := range models {
				label := m.Name
				if label == "" {
					label = m.ID
				}
				opts = append(opts, chModelOpt{value: pr.ID + ":" + m.ID, label: label, modelID: m.ID, providerID: pr.ID, providerName: pr.Name,
					reasoning: m.Capabilities.Reasoning, levels: m.Capabilities.ReasoningLevels})
			}
		}
		a.update(func() { done(opts) })
	}()
}

// chModelField is the Cpu-labelled Default Model block.
func (a *App) chModelField(c *ui.Context, p *theme.Palette, st *chState, section, label, desc, ph string) {
	ui.Column(c).Gap(sgIconX).Children(func() {
		chIconLabel(c, p, siChCpu, 16, label)
		sDesc(c, p, desc, 0)
		ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Children(func() {
			a.chModelCombo(c, p, st, section, ph, "Search models...", "No model found.")
			a.chEffortSelect(c, p, section)
		})
	})
}

// chEffortSelect is the channel's thinking effort, beside its model as the
// composer's effort chip sits beside the model: empty keeps each thread's
// own (Discord: SleepyJoe). The server reads it (channel-effort.ts).
func (a *App) chEffortSelect(c *ui.Context, p *theme.Palette, section string) {
	s := &a.sw
	opts := []selOpt{{"", i18n.T("settings.channelEffort.default", "Default effort")}}
	for _, e := range cmpEffortOrder {
		opts = append(opts, selOpt{e, cmpEffortLabel[e]})
	}
	if v, ok := a.provFitSelect(c, p, "ch-effort-"+section, s.str(section+".reasoningEffort"), opts); ok {
		chUpdate(s, section, "reasoningEffort", v)
	}
}

// chModelCombo is PromptInputModelCombobox with showLabel: a ghost
// trigger (the className's border loses to the ghost variant) holding
// the label and a ChevronDown, opening a 300-wide Command popover.
func (a *App) chModelCombo(c *ui.Context, p *theme.Palette, st *chState, section, ph, searchPh, empty string) {
	s := &a.sw
	a.chLoadModels(st)
	pk := st.pick(section)
	value := s.str(section + ".defaultModel")
	if value == "" {
		value = s.str("chat.defaultModel")
	}
	display := ph
	for _, m := range st.models {
		if m.value == value {
			display = m.label
		}
	}
	trig := ui.ButtonBase(c.Key("model-trigger")).Height(swControlH).Padding(0, sgListItemPad).Gap(sgTight).Radius(swCardRadius).
		AlignItems(ui.Center).AlignSelf(ui.Start).Label(display)
	fg := p.Foreground.Alpha(0.8)
	if trig.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(trig, fgKey{}, fg, hoverDuration)
	trig.Children(func() {
		ui.Text(c, display).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(fg).MaxLines(1).Ellipsis("…").MaxWidth(200)
		ui.Icon(c, siChevronDown).Size(13, 13).Shrink(0).TextColor(fg).Opacity(0.4)
	})
	if trig.Clicked() {
		pk.open = !pk.open
		if pk.open {
			pk.search, pk.hi, pk.focused = "", 0, false
		}
	}
	for i := range st.models {
		if st.models[i].value == value {
			a.modelTip(c, p, trig, "channel", &st.models[i], pk.open) // model_tip.go
		}
	}
	a.chModelPopover(c, p, pk, trig, st.models, value, searchPh, empty, func(v string) {
		chUpdate(s, section, "defaultModel", v)
	})
}

type chRow struct {
	header string
	opt    *chModelOpt
}

func (a *App) chModelPopover(c *ui.Context, p *theme.Palette, pk *chModelPick, trig ui.Element, models []chModelOpt, value, searchPh, empty string, choose func(string)) {
	open := pk.open
	shown := pk.pres.shown(open)
	if !shown {
		return
	}
	q := strings.ToLower(strings.TrimSpace(pk.search))
	selProv := ""
	for _, m := range models {
		if m.value == value {
			selProv = m.providerName
		}
	}
	var order []string
	groups := map[string][]chModelOpt{}
	for _, m := range models {
		if !modelMatch(q, m.label, m.providerName, m.modelID) {
			continue
		}
		if _, ok := groups[m.providerName]; !ok {
			order = append(order, m.providerName)
		}
		groups[m.providerName] = append(groups[m.providerName], m)
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i] == selProv && order[j] != selProv })
	var rows []chRow
	for _, name := range order {
		g := groups[name]
		sort.SliceStable(g, func(i, j int) bool { return g[i].value == value && g[j].value != value })
		rows = append(rows, chRow{header: name})
		for i := range g {
			m := g[i]
			rows = append(rows, chRow{opt: &m})
		}
	}
	var selectable []int
	for i, r := range rows {
		if r.opt != nil {
			selectable = append(selectable, i)
		}
	}
	if pk.hi >= len(selectable) {
		pk.hi = max(len(selectable)-1, 0)
	}
	pickRow := func(r chRow) {
		if r.opt != nil {
			choose(r.opt.value)
		}
		pk.open = false
	}
	// As wide as a wide field or as the longest name, up to 440: a name cut
	// off in the field isn't cut off here too. The id goes where it fits
	// (the field's bubble says it, model_tip.go).
	const rowChrome float32 = 13 + sgIconX + 2*sgMenuItemPadX + 2*sgTextY + 2
	nameW, wide := map[*chModelOpt]float32{}, max(300, trig.Bounds().W)
	for _, r := range rows {
		if r.opt != nil {
			w, _ := c.MeasureText(0, ui.Span{Text: r.opt.label, Size: textSm})
			nameW[r.opt] = w
			wide = max(wide, w+rowChrome+4)
		}
	}
	wide = min(wide, 440)
	sPopUp(pk.open)
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuGap, 0, 0, 0)
		popShadow(panel.Width(wide).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		_, wh := c.Size()
		ab := trig.Bounds()
		if h := panel.Bounds().H; h > 0 {
			pk.h = h
		}
		if pk.h > 0 && ab.Y+ab.H+4+pk.h > wh {
			pk.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			pk.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Row(c).Padding(0, sgListItemPad).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("model-search"), &pk.search).PlainSelection().Placeholder(searchPh).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
					Grow(1).Height(32.5).Padding(0, sgIconX).Background(ui.Transparent).BorderWidth(0)
				if !pk.focused {
					in.Focus()
					pk.focused = true
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyDown:
						pk.hi = min(pk.hi+1, len(selectable)-1)
					case ui.KeyUp:
						pk.hi = max(pk.hi-1, 0)
					case ui.KeyEnter:
						if pk.hi < len(selectable) {
							pickRow(rows[selectable[pk.hi]])
						}
					case ui.KeyEscape:
						pk.open = false
					default:
						return false
					}
					return true
				})
			})
			if len(rows) == 0 {
				ui.Text(c, empty).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				return
			}
			ui.Scroll(c.Key("model-list")).MaxHeight(300).Padding(sgTextY).Children(func() {
				si := 0
				for i, r := range rows {
					if r.opt == nil {
						ui.Text(c.Key(fmt.Sprint("h", i)), r.header).Padding(sgMenuItemPadY, sgMenuItemPadX).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
							TextColor(p.MutedForeground)
						continue
					}
					idx := si
					si++
					it := ui.ButtonBase(c.Key(fmt.Sprint("r", i))).Padding(sgMenuItemPadY, sgMenuItemPadX).Gap(sgIconX).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Start).Label(r.opt.label)
					if idx == pk.hi {
						it.Background(hoverFill(p))
					}
					if it.Hovered() && pk.hi != idx {
						pk.hi = idx
					}
					it.Children(func() {
						op := float32(0)
						if r.opt.value == value {
							op = 1
						}
						ui.Icon(c, siChCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
						ui.Text(c, r.opt.label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
						if r.opt.modelID == r.opt.label || nameW[r.opt]+rowChrome+sgIconX+60 > wide {
							return
						}
						ui.Text(c, r.opt.modelID).Font(theme.FontMono).FontSize(8.125).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(0.5)).
							MaxLines(1).Ellipsis("…").Grow(1).TextAlign(ui.End)
					})
					if it.Clicked() && open {
						pickRow(r)
					}
				}
			})
		})
	})
	if open && !shown {
		pk.open = false
	}
}

// ---- ChannelWorkspaceBindings ----

type chBindState struct {
	input     string
	workspace string
	prompt    string
	editKey   string
	editDraft string
	known     []api.CHKnownChannel
	asked     bool
	at        time.Time

	chanOpen    bool
	chanPres    presence
	chanSearch  string
	chanFocused bool

	selOpen bool
	selPres presence
	selH    float32
	selHi   int
}

func (a *App) chLoadWorkspaces(st *chState) {
	if st.wsAsked || a.client == nil {
		return
	}
	st.wsAsked = true
	client := a.client
	go func() {
		list, err := client.WSWorkspaces(a.ctx, false)
		if err != nil {
			return
		}
		a.update(func() { st.workspaces = list })
	}()
}

func (a *App) chLoadKnown(b *chBindState, platform string) {
	// useSWR with a 10s dedupe: refetched on a later visit.
	if a.client == nil || (b.asked && time.Since(b.at) < 10*time.Second) {
		return
	}
	b.asked, b.at = true, time.Now()
	client := a.client
	go func() {
		list, err := client.CHKnownChannels(a.ctx, platform)
		if err != nil {
			return
		}
		a.update(func() { b.known = list })
	}()
}

func (a *App) chBindings(c *ui.Context, p *theme.Palette, st *chState, platform, chanLabel, chanPh string) {
	s := &a.sw
	T := i18n.T
	a.chLoadWorkspaces(st)
	b := st.bind(platform)
	if !b.asked {
		a.chLoadKnown(b, platform)
	}
	bindings := map[string]string{}
	var keys []string
	if m, ok := s.get(platform + ".channelWorkspaceMap").(map[string]any); ok {
		for k, v := range m {
			if vs, ok := v.(string); ok {
				bindings[k] = vs
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	prompts := map[string]string{}
	if m, ok := s.get(platform + ".channelPromptMap").(map[string]any); ok {
		for k, v := range m {
			if vs, ok := v.(string); ok && strings.TrimSpace(vs) != "" {
				prompts[k] = vs
			}
		}
	}
	var avail []api.CHKnownChannel
	for _, ch := range b.known {
		if _, ok := bindings[ch.ExternalChatID]; !ok {
			avail = append(avail, ch)
		}
	}
	chanLabelOf := func(id string) string {
		for _, ch := range b.known {
			if ch.ExternalChatID == id && ch.Label != id {
				return ch.Label + " (" + id + ")"
			}
		}
		return id
	}
	wsName := func(id string) string {
		for _, w := range st.workspaces {
			if w.ID == id {
				return w.Name
			}
		}
		return id
	}
	writeBindings := func(m map[string]string, removed string, pm map[string]string, removedPrompt string, writePrompts bool) {
		chUpdate(s, platform, "channelWorkspaceMap", chBindingsMap(m, removed))
		if writePrompts {
			chUpdate(s, platform, "channelPromptMap", chBindingsMap(pm, removedPrompt))
		}
	}
	writePromptOnly := func(pm map[string]string, removedPrompt string) {
		chUpdate(s, platform, "channelPromptMap", chBindingsMap(pm, removedPrompt))
	}
	chCard(c, p, sgStackY, func() {
		chHeader(c, p, siChFolderGit2, 20, sgInlineX, T("settings.channelBindings.title", "Channel Workspace Bindings"), 0)
		sDesc(c, p, T("settings.channelBindings.desc", ""), 0)
		ui.Row(c).Gap(sgIconX).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				ui.Text(c, chanLabel).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).Margin(0, 0, sgListItemPad, 0)
				if len(avail) > 0 {
					a.chChannelCombo(c.Key("chan-combo"), p, b, avail, chanLabel, chanPh, chanLabelOf)
				} else {
					chMonoInput(c.Key("chan-input"), p, &b.input, chanPh)
				}
			})
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				ui.Text(c, T("settings.channelBindings.workspace", "Workspace")).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
					TextColor(p.Foreground).Margin(0, 0, sgListItemPad, 0)
				var opts []selOpt
				for _, w := range st.workspaces {
					if !w.IsTemporary {
						opts = append(opts, selOpt{w.ID, w.Name})
					}
				}
				if v, ok := chSelect(c.Key("ws-select"), p, b, b.workspace, opts, T("settings.channelBindings.selectWorkspace", "Select workspace...")); ok {
					b.workspace = v
				}
			})
			id := strings.TrimSpace(b.input)
			if wsButton(c.Key("bind-add"), p, btnOutline, siChPlus, sgTight, T("common.add", "Add"), swControlH, id == "" || b.workspace == "", false).Clicked() {
				if _, dup := bindings[id]; id != "" && b.workspace != "" && !dup {
					next := map[string]string{}
					for k, v := range bindings {
						next[k] = v
					}
					next[id] = b.workspace
					trimmedPrompt := strings.TrimSpace(b.prompt)
					var nextPrompts map[string]string
					if trimmedPrompt != "" {
						nextPrompts = map[string]string{}
						for k, v := range prompts {
							nextPrompts[k] = v
						}
						nextPrompts[id] = trimmedPrompt
					}
					writeBindings(next, "", nextPrompts, "", trimmedPrompt != "")
					b.input, b.workspace, b.prompt = "", "", ""
				}
			}
		})
		ui.Column(c.Key("bind-prompt-box")).FillWidth().Children(func() {
			ui.Text(c, T("settings.channelBindings.prompt", "Custom Prompt (optional)")).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
				TextColor(p.MutedForeground).Margin(0, 0, sgListItemPad, 0)
			g3Textarea(c.Key("bind-prompt"), p, &b.prompt,
				T("settings.channelBindings.promptPlaceholder", "Optional custom prompt for this workspace binding (empty by default)..."), 4)
		})
		if len(keys) > 0 {
			ui.Column(c.Key("bind-rows")).Gap(sgIconX).Children(func() {
				for _, k := range keys {
					k := k
					curPrompt := strings.TrimSpace(prompts[k])
					editing := b.editKey == k
					ui.Column(c.Key("b-"+k)).Gap(sgIconX).Padding(sgIconX, sgListItemPad).Radius(radiusMd).Border(1, p.Border).Children(func() {
						ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
							ui.Text(c, chanLabelOf(k)).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Grow(1).Basis(0).MinWidth(0).
								MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
							ui.Text(c, "→").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, sgTextY)
							ui.Text(c, wsName(bindings[k])).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Grow(1).Basis(0).MinWidth(0).
								MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
							promptLabel := T("settings.channelBindings.promptButton", "Prompt")
							if curPrompt != "" {
								promptLabel = T("settings.channelBindings.editPromptButton", "Edit prompt")
							}
							pb := ui.ButtonBase(c.Key("prompt-btn")).Height(20).Padding(0, 6).Shrink(0).Radius(swCardRadius).
								AlignItems(ui.Center).Justify(ui.Center).Label(promptLabel)
							pFg := p.MutedForeground
							if editing || curPrompt != "" {
								pFg = p.Foreground
								pb.Border(1, p.Border)
							}
							if pb.Hovered() {
								pb.Background(rowHover(p))
								pFg = p.Foreground
							}
							pFg = fadeColor(pb, fgKey{}, pFg, hoverDuration)
							pb.Transition(colorFade(hoverDuration)).Children(func() {
								ui.Text(c, promptLabel).FontSize(textXs).LineHeight(lhXs).TextColor(pFg).NoWrap()
							})
							if pb.Clicked() {
								if editing {
									b.editKey, b.editDraft = "", ""
								} else {
									b.editKey, b.editDraft = k, prompts[k]
								}
							}
							del := ui.ButtonBase(c).Size(19.5, 19.5).Shrink(0).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Label("Remove binding")
							fg := p.MutedForeground
							if del.Hovered() {
								del.Background(rowHover(p))
								fg = p.Destructive
							}
							fg = fadeColor(del, fgKey{}, fg, hoverDuration)
							del.Transition(colorFade(hoverDuration)).Children(func() {
								ui.Icon(c, siChTrash2).Size(11.375, 11.375).TextColor(fg)
							})
							if del.Clicked() {
								next := map[string]string{}
								for kk, v := range bindings {
									if kk != k {
										next[kk] = v
									}
								}
								_, hadPrompt := prompts[k]
								var nextPrompts map[string]string
								if hadPrompt {
									nextPrompts = map[string]string{}
									for kk, v := range prompts {
										if kk != k {
											nextPrompts[kk] = v
										}
									}
								}
								if b.editKey == k {
									b.editKey, b.editDraft = "", ""
								}
								writeBindings(next, k, nextPrompts, k, hadPrompt)
							}
						})
						if editing {
							ui.Column(c.Key("prompt-edit")).FillWidth().Gap(sgIconX).Children(func() {
								g3Textarea(c.Key("edit-prompt-ta"), p, &b.editDraft,
									T("settings.channelBindings.promptPlaceholder", "Optional custom prompt for this workspace binding (empty by default)..."), 6)
								ui.Row(c).Justify(ui.End).Gap(sgIconX).Children(func() {
									if sButton(c.Key("prompt-cancel"), p, btnGhost, T("common.cancel", "Cancel"), false).Clicked() {
										b.editKey, b.editDraft = "", ""
									}
									if sButton(c.Key("prompt-save"), p, btnOutlineSm, T("common.save", "Save"), false).Clicked() {
										trimmed := strings.TrimSpace(b.editDraft)
										nextPrompts := map[string]string{}
										for kk, v := range prompts {
											if kk != k {
												nextPrompts[kk] = v
											}
										}
										if trimmed != "" {
											nextPrompts[k] = trimmed
											writePromptOnly(nextPrompts, "")
										} else {
											writePromptOnly(nextPrompts, k)
										}
										b.editKey, b.editDraft = "", ""
									}
								})
							})
						} else if curPrompt != "" {
							ui.Text(c, curPrompt).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
								MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
						}
					})
				}
			})
		}
	})
}

// chBindingsMap is the channelWorkspaceMap written for bindings, with
// removed (when set) as null. The server deep-merges settings, so a key
// only left out of the map keeps its old workspace and the binding comes
// back; null is the documented unbind (`alma config set
// <platform>.channelWorkspaceMap.<id> null`), and every reader takes it as
// unbound.
func chBindingsMap(bindings map[string]string, removed string) map[string]any {
	out := make(map[string]any, len(bindings)+1)
	for k, v := range bindings {
		out[k] = v
	}
	if removed != "" {
		out[removed] = nil
	}
	return out
}

// chSelect is SelectTrigger className="h-9 text-sm" (w-fit) with a
// SelectValue placeholder, and its popper list.
func chSelect(c *ui.Context, p *theme.Palette, b *chBindState, value string, opts []selOpt, ph string) (string, bool) {
	cur, has := ph, false
	for _, o := range opts {
		if o.value == value {
			cur, has = o.label, true
		}
	}
	trig := ui.ButtonBase(c).Height(swControlH).Padding(sgIconX, sgListItemPad).Radius(swCardRadius).AlignSelf(ui.Start).
		Border(1, p.Input).AlignItems(ui.Center).Gap(sgIconX).MaxWidthPercent(100).Label(cur)
	if p.Dark {
		bg := p.Input.Alpha(0.3)
		if trig.Hovered() {
			bg = p.Input.Alpha(0.5)
		}
		trig.Background(bg)
	}
	trig.Children(func() {
		fg := p.Foreground
		if !has {
			fg = p.MutedForeground
		}
		ui.Text(c, cur).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		ui.Icon(c, siChevronDown).Size(13, 13).TextColor(p.MutedForeground).Opacity(0.5)
	})
	if trig.Clicked() {
		b.selOpen = !b.selOpen
		// Radix focuses the checked item on open, else the first.
		b.selHi = 0
		for i, o := range opts {
			if o.value == value {
				b.selHi = i
			}
		}
	}
	picked, ok := "", false
	shown := mpSelectShown(&b.selPres, b.selOpen) // mp_settings.go
	if !shown {
		return picked, ok
	}
	open := b.selOpen
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuGap+sgTextY, 0, 0, 0)
		popShadow(panel.MinWidth(trig.Bounds().W).MaxHeight(300).Padding(sgTextY).Radius(radiusMd).Clip().
			Background(p.Popover).Border(1, p.Border), p)
		_, wh := c.Size()
		ab := trig.Bounds()
		if h := panel.Bounds().H; h > 0 {
			b.selH = h
		}
		if b.selH > 0 && ab.Y+ab.H+7.25+b.selH > wh {
			b.selPres.radix(panel, open, 0, slide, 0, 1)
		} else {
			b.selPres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Scroll(c).Children(func() {
				for i, o := range opts {
					checked := o.value == value
					it := ui.ButtonBase(c.Key(o.value)).Height(26).Padding(0, sgMenuCheckX, 0, sgMenuItemPadX).Radius(radiusSm).AlignItems(ui.Center).Label(o.label)
					if i < len(opts)-1 {
						it.Margin(0, 0, sgChipPadY, 0)
					}
					hi, ch := float32(0.15), float32(0.2)
					if p.Dark {
						hi, ch = 0.25, 0.3
					}
					if it.Hovered() && b.selHi != i {
						b.selHi = i
					}
					switch {
					case i == b.selHi:
						it.Background(p.Primary.Alpha(hi))
					case checked:
						it.Background(p.Primary.Alpha(ch))
					}
					it.Transition(colorFade(hoverDuration)).Children(func() {
						ui.Text(c, o.label).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
						if checked {
							ui.Icon(c, siCheck).Size(13, 13).TextColor(p.MutedForeground).Absolute().Right(6.5).Top(6.5)
						}
					})
					if it.Clicked() && open {
						picked, ok = o.value, true
						b.selOpen = false
					}
				}
			})
		})
	})
	if open && !shown {
		b.selOpen = false
	}
	return picked, ok
}

// chChannelCombo is the known-channels Popover + Command: an outline
// font-mono trigger with ChevronsUpDown, a trigger-wide list with a
// search, and a footer input for a typed ID.
func (a *App) chChannelCombo(c *ui.Context, p *theme.Palette, b *chBindState, avail []api.CHKnownChannel, chanLabel, ph string, labelOf func(string) string) {
	T := i18n.T
	cur := ph
	if b.input != "" {
		cur = labelOf(b.input)
	}
	trig := ui.ButtonBase(c.Key("chan-trigger")).Height(swControlH).Padding(0, sgListItemPad).Radius(swCardRadius).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).MinWidth(0).Label(cur)
	outlineSurface(trig, p)
	trig.Children(func() {
		fg := p.Foreground
		if b.input == "" {
			fg = p.MutedForeground
		}
		ui.Text(c, cur).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").
			Grow(1).Basis(0).MinWidth(0).TextAlign(ui.Start)
		ui.Icon(c, siChChevronsUpDown).Size(13, 13).Shrink(0).Margin(0, 0, 0, sgIconX).TextColor(p.Foreground).Opacity(0.5)
	})
	if trig.Clicked() {
		b.chanOpen = !b.chanOpen
		if b.chanOpen {
			b.chanSearch, b.chanFocused = "", false
		}
	}
	open := b.chanOpen
	shown := b.chanPres.shown(open)
	if !shown {
		return
	}
	q := strings.ToLower(strings.TrimSpace(b.chanSearch))
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuGap, 0, 0, 0)
		popShadow(panel.Width(trig.Bounds().W).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		b.chanPres.radix(panel, open, 0, -slide, 0, 0)
		panel.Children(func() {
			ui.Row(c).Padding(0, sgListItemPad).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("chan-search"), &b.chanSearch).PlainSelection().
					Placeholder(T("settings.channelBindings.searchChannel", "Search {{label}}...", "label", strings.ToLower(chanLabel))).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
					Grow(1).Height(32.5).Padding(0, sgIconX).Background(ui.Transparent).BorderWidth(0)
				if !b.chanFocused {
					in.Focus()
					b.chanFocused = true
				}
				if in.Submitted() {
					b.chanOpen = false
				}
			})
			ui.Scroll(c.Key("chan-list")).MaxHeight(300).Padding(sgTextY).Children(func() {
				n := 0
				for _, ch := range avail {
					if q != "" && !strings.Contains(strings.ToLower(ch.Label+" "+ch.ExternalChatID), q) {
						continue
					}
					n++
					it := ui.ButtonBase(c.Key("k-"+ch.ExternalChatID)).Padding(sgMenuItemPadY, sgMenuItemPadX).Gap(sgIconX).Radius(radiusSm).AlignItems(ui.Center).Label(ch.Label)
					if it.Hovered() {
						it.Background(hoverFill(p))
					}
					it.Children(func() {
						op := float32(0)
						if b.input == ch.ExternalChatID {
							op = 1
						}
						ui.Icon(c, siChCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
						ui.Text(c, ch.Label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
						if ch.Label != ch.ExternalChatID {
							ui.Text(c, ch.ExternalChatID).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
								MaxLines(1).Grow(1).TextAlign(ui.End)
						}
					})
					if it.Clicked() && open {
						b.input = ch.ExternalChatID
						b.chanOpen = false
					}
				}
				if n == 0 {
					ui.Text(c, T("settings.channelBindings.noChannelsFound", "No channels found.")).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				}
			})
			ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(sgIconX).Children(func() {
				g2Input(c.Key("chan-manual"), p, &b.input, T("settings.channelBindings.typeIdManually", "Or type ID manually..."), 0).
					Font(theme.FontMono).Height(26)
			})
		})
	})
	if open && !shown {
		b.chanOpen = false
	}
}
