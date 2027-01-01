package app

// settings_channels_rows.go is what every channel's page is made of: the
// bot's row (its mark, how it is connected, its switch), a secret's row,
// the model's, and the lists of ids it answers.

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// chBot is a channel's first row. While it is on and state says how it is
// connected, that is the line under its name; else what it is for is.
type chBot struct {
	mark       *ui.SVG // its own coloured mark
	icon       *ui.SVG // or a line icon
	name, desc string
	state      chConn
	extra      func() // before the switch
	on         bool
}

// chConn is how a connection is: a dot and a few words, or what is wrong
// with it.
type chConn struct {
	dot   ui.Color
	text  string
	alert string
}

// chBotName is a channel's bot by the channel's name.
func chBotName(brand string) string {
	return chCloseUp(i18n.T("settings.channels.bot", "{{name}} bot", "name", brand), brand)
}

func chBotDesc(brand string) string {
	return chCloseUp(i18n.T("settings.channels.botDesc", "Chat with Alma from {{name}}", "name", brand), brand)
}

// chCloseUp takes out the spaces that set a Latin name apart when the name
// is in Chinese characters (飞书机器人, but Lark 机器人).
func chCloseUp(s, brand string) string {
	for _, r := range brand {
		if !unicode.Is(unicode.Han, r) {
			return s
		}
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, brand+" ", brand), " "+brand, brand)
}

// chBotRow draws b and reports a flip of its switch.
func chBotRow(c *ui.Context, p *theme.Palette, b chBot) (flipped bool) {
	spec := sRowSpec{title: b.name, desc: b.desc, lead: func() {
		if b.mark != nil {
			ui.Image(c, b.mark).Size(16, 16).Shrink(0).Fit(ui.Contain)
		} else if b.icon != nil {
			ui.Icon(c, b.icon).Size(16, 16).Shrink(0).TextColor(p.MutedForeground)
		}
	}}
	if b.on {
		if b.state.text != "" {
			spec.desc, spec.mark = b.state.text, func() { g5Dot(c, b.state.dot) }
		}
		spec.alert = b.state.alert
	}
	spec.control = func() {
		if b.on && b.extra != nil {
			b.extra()
		}
		flipped = sSwitch(c, p, b.name, b.on)
	}
	sRowOf(c.Key("bot"), p, spec)
	return flipped
}

// chShowInList is the sidebar's Show External Chats where the channels
// are set up: a bot's chats (WeChat, Telegram…) stay out of the chat list
// until it is on, and its only other home was the sidebar's More menu
// (X: @iamforu_).
func (a *App) chShowInList(c *ui.Context, p *theme.Palette) {
	on := a.palExternal()
	if sSwitchRow(c.Key("ch-in-list"), p, i18n.T("settings.channels.showInChatList", "Show channel chats in the chat list"), "", on, false) {
		a.palSetExternal(!on)
	}
}

// chSecretRow is a row whose value is a secret: hidden until its eye is
// clicked. more draws after the eye.
func (a *App) chSecretRow(c *ui.Context, p *theme.Palette, st *chState, section, key, placeholder string, spec sRowSpec, more func()) {
	s := &a.sw
	if st.showToken == nil {
		st.showToken = map[string]bool{}
	}
	spec.control = func() {
		v, show := s.str(section+"."+key), st.showToken[section]
		if ux23Mask(chField(c.Key("tok"), p, &v, placeholder), show).Label(spec.title).Changed() {
			chUpdate(s, section, key, v)
		}
		ux23Reveal(c, p, &show, swControlH)
		st.showToken[section] = show
		if more != nil {
			more()
		}
	}
	sRowOf(c.Key("row-"+key), p, spec)
}

// chField is a row's field for a token or an id.
func chField(c *ui.Context, p *theme.Palette, v *string, placeholder string) ui.Element {
	return g2Input(c, p, v, placeholder, 0).Font(theme.FontMono).FontSize(textXs).Width(sTextW)
}

// chModelRow is the model a channel's new chats start with, and how hard it
// thinks; without one of its own it is the Chat page's.
func (a *App) chModelRow(c *ui.Context, p *theme.Palette, st *chState, section string) {
	T := i18n.T
	spec := sRowSpec{title: T("settings.channels.model", "Model"), control: func() {
		a.chModelCombo(c, p, st, section, T("settings.channels.selectModel", "Select a model…"),
			T("chat.searchModels", "Search models…"), T("chat.noModelFound", "No model found."))
		a.chEffortSelect(c, p, section)
	}}
	if a.sw.str(section+".defaultModel") != "" {
		spec.reset = func() { chUpdate(&a.sw, section, "defaultModel", "") }
	}
	sRowOf(c.Key("model"), p, spec)
}

// chAccess is the group of whom a channel answers.
func chAccess(c *ui.Context, p *theme.Palette, fn func()) {
	sGroup(c.Key("access"), p, i18n.T("settings.channels.access", "Who it answers"), fn)
}

// chIDList is a list of ids a channel answers (section.key): a field to add
// one, and the ones there are.
func (a *App) chIDList(c *ui.Context, p *theme.Palette, st *chState, section, key, label, hint, ph string, extra func()) {
	s := &a.sw
	if st.idInput == nil {
		st.idInput = map[string]string{}
	}
	ids := chStrList(s.get(section + "." + key))
	in := section + "." + key // each list's draft is its own
	put := func(id string) {
		if id = strings.TrimSpace(id); id == "" || chHasID(ids, id) {
			return
		}
		chUpdate(s, section, key, chAnyList(append(append([]string{}, ids...), id)))
		st.idInput[in] = ""
	}
	spec := sRowSpec{title: label, desc: hint, control: func() {
		v := st.idInput[in]
		field := chField(c.Key("id"), p, &v, ph).Label(label)
		st.idInput[in] = v
		if field.Submitted() {
			put(v)
		}
		if sButton(c.Key("add"), p, btnOutlineSm, i18n.T("common.add", "Add"), strings.TrimSpace(v) == "").Clicked() {
			put(v)
		}
		if extra != nil {
			extra()
		}
	}}
	var more []chFound
	note := ""
	switch section {
	case "telegram":
		more, note = chTelegramFound(st, ids)
	case "feishu", "lark":
		if fs := st.feishu(section); fs.status != nil {
			more, note = chBlockedFound(key, ids, fs.status.Blocked)
		}
	case "dingtalk":
		if st.dt.status != nil {
			more, note = chBlockedFound(key, ids, st.dt.status.Blocked)
		}
	}
	if len(ids) > 0 || len(more) > 0 || note != "" {
		spec.below = func() {
			if r := chIDChips(c, p, ids); r != "" {
				next := []string{}
				for _, e := range ids {
					if e != r {
						next = append(next, e)
					}
				}
				chUpdate(s, section, key, chAnyList(next))
			}
			if id := chFoundChips(c.Key("found"), p, note, more); id != "" {
				put(id)
			}
		}
	}
	sRowOf(c.Key("ids-"+key), p, spec)
}

func chHasID(ids []string, id string) bool {
	for _, e := range ids {
		if e == id {
			return true
		}
	}
	return false
}

// chIDChips are the ids of a list, each with an × that takes it out: which
// one was, if any.
func chIDChips(c *ui.Context, p *theme.Palette, ids []string) (removed string) {
	if len(ids) == 0 {
		return ""
	}
	ui.Row(c.Key("ids")).Wrap().Gap(sgChipGap).Children(func() {
		for _, id := range ids {
			ui.Row(c.Key("chip-"+id)).Height(sgChipH).Padding(0, sgStep4, 0, sgStep8).Radius(mgBadgeRadius).Background(p.Muted).Gap(sgStep2).AlignItems(ui.Center).Children(func() {
				ui.Text(c, id).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1)
				x := ui.ButtonBase(c).Size(16, 16).Radius(sgTagRadius).Justify(ui.Center).AlignItems(ui.Center).
					Label(i18n.T("common.remove", "Remove") + " " + id)
				fg := p.MutedForeground
				if x.Hovered() {
					fg = p.Foreground
				}
				fg = fadeColor(x, fgKey{}, fg, hoverDuration)
				x.Children(func() { ui.Icon(c, siChX).Size(10, 10).TextColor(fg) })
				if x.Clicked() {
					removed = id
				}
			})
		}
	})
	return removed
}

// chFound is an id that could go on a list: who has written to the bot, or
// was turned away lately.
type chFound struct{ id, label string }

// chBlockedFound are who a bridge turned away lately that could go on the
// list key: groups for the groups' list, people for the people's.
func chBlockedFound(key string, ids []string, blocked []api.CHBlocked) (found []chFound, note string) {
	kind := map[string]string{"allowedUserIds": "user", "allowedChatIds": "group"}[key]
	for _, b := range blocked {
		if b.Kind != kind || b.ID == "" || chHasID(ids, b.ID) {
			continue
		}
		label := b.ID
		if b.Preview != "" {
			label = "“" + b.Preview + "” · " + b.ID
		}
		found = append(found, chFound{b.ID, label})
	}
	if len(found) == 0 {
		return nil, ""
	}
	return found, i18n.T("settings.feishuQr.blockedHint", "Blocked recently. Click one to add it to the allowlist")
}

// chFoundChips are the found ids under the words that say where they come
// from; a click on one picks it.
func chFoundChips(c *ui.Context, p *theme.Palette, note string, found []chFound) (picked string) {
	if note == "" && len(found) == 0 {
		return ""
	}
	ui.Column(c).Gap(sgIconX).Children(func() {
		if note != "" {
			sDesc(c, p, note, 0)
		}
		if len(found) == 0 {
			return
		}
		ui.Row(c).Wrap().Gap(sgChipGap).Children(func() {
			for _, f := range found {
				b := ui.ButtonBase(c.Key("f-"+f.id)).Height(sgChipH).Padding(0, sgStep8, 0, sgStep6).Gap(sgStep4).Radius(mgBadgeRadius).
					Border(sgRule, p.Border).AlignItems(ui.Center).MaxWidthPercent(100).Label(f.label)
				fg, bg := p.MutedForeground, ui.Transparent
				if b.Hovered() {
					fg, bg = p.Foreground, rowHover(p)
				}
				fg = fadeColor(b, fgKey{}, fg, hoverDuration)
				b.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
					ui.Icon(c, siChPlus).Size(11, 11).Shrink(0).TextColor(fg)
					ui.Text(c, f.label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				})
				if b.Clicked() {
					picked = f.id
				}
			}
		})
	})
	return picked
}

// chStatusRows are what is rarely looked at of a bridge that runs here:
// since when, its last event and its logs.
func chStatusRows(c *ui.Context, p *theme.Palette, s *api.CHBridgeStatus) {
	T := func(key, fb string) string { return i18n.T("settings.weixin."+key, fb) }
	if s.StartedAt != nil && *s.StartedAt != 0 {
		sRow(c.Key("started"), p, T("started", "Started"), "", func() { sValue(c, p, chLocale(*s.StartedAt, false)) })
	}
	sRow(c.Key("last"), p, T("lastEvent", "Last event"), "", func() {
		text := T("noEventsYet", "None yet")
		if s.LastEventTime != nil && *s.LastEventTime != 0 {
			text = chAgo(*s.LastEventTime, true)
		}
		sValue(c, p, text)
	})
	sRow(c.Key("logs"), p, T("debugLogs", "Logs"), "", func() {
		if sButton(c.Key("botlog"), p, btnOutlineSm, T("botLog", "Bot"), s.LogFile == "").Clicked() {
			chShowInFolder(s.LogFile)
		}
		if sButton(c.Key("bridgelog"), p, btnOutlineSm, T("bridgeLog", "Bridge"), s.BridgeLogFile == "").Clicked() {
			chShowInFolder(s.BridgeLogFile)
		}
	})
}

// chScanBlock is a code to scan, on white in both modes, over what to scan
// it with and a wait for the phone's answer.
func chScanBlock(c *ui.Context, p *theme.Palette, img ui.ImageSource, label, hint, waiting string, cancel func()) {
	sBlock(c.Key("scan"), p, func() {
		ui.Column(c).Gap(sgInlineX).AlignItems(ui.Center).Padding(sgStep8, 0, sgStep4, 0).Children(func() {
			ui.Box(c).Size(172, 172).Padding(sgStep6).Radius(sgNestRadius).Border(sgRule, p.Border).Background(ui.Hex("#ffffff")).Clip().Children(func() {
				if img != nil {
					ui.Image(c, img).Size(158, 158).Label(label)
				}
			})
			ui.Text(c, hint).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Center)
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				g5Spinner(c, 11, p.MutedForeground)
				ui.Text(c, waiting).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
			if cancel != nil {
				cancel()
			}
		})
	})
}
