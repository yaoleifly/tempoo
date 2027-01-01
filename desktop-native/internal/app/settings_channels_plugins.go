package app

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The chats of networks a plugin connects (#382). The plugin carries the
// messages; who may write, which bot answers and when are settled here.
// Settings: pluginChannels.chats = [{channel, channelName, chat, name, kind,
// bot, answer, tools, mine}] (server-go/internal/pluginchannels).

const chPluginTab = "plugins"

type chPluginState struct {
	list []api.PluginChannel
	poll chPoll
}

type chTab struct{ id, label string }

// chTabsNow is chTabs, and Plugins once a plugin connects a network or chats
// of one were allowed.
func chTabsNow(s *settingsWindow, st *chState) []chTab {
	out := slices.Clone(chTabs)
	for i, t := range out { // the names that differ by language
		switch t.id {
		case "feishu":
			out[i].label = i18n.T("settings.feishuQr.brandFeishu", t.label)
		case "dingtalk":
			out[i].label = i18n.T("settings.dingtalk.brand", t.label)
		case "weixin":
			out[i].label = i18n.T("settings.weixin.brand", t.label)
		case "email":
			out[i].label = i18n.T("settings.channels.email", t.label)
		}
	}
	if st.tab == chPluginTab || len(st.pc.list) > 0 || len(chPluginChats(s)) > 0 {
		out = append(out, chTab{chPluginTab, i18n.T("settings.plugins.title", "Plugins")})
	}
	return out
}

// chPluginPoll keeps the list fresh: a new chat shows up while its tab is
// open.
func (a *App) chPluginPoll(c *ui.Context, st *chState) {
	every := 30 * time.Second
	if st.tab == chPluginTab {
		every = 3 * time.Second
	}
	client := a.client
	if client == nil || !st.pc.poll.due(c, every) {
		return
	}
	st.pc.poll.busy = true
	go func() {
		list, err := client.PluginChannels(a.ctx)
		a.update(func() {
			st.pc.poll.busy, st.pc.poll.at = false, time.Now()
			if err == nil {
				st.pc.list = list
			}
		})
	}()
}

func chPluginChats(s *settingsWindow) []map[string]any {
	sec, _ := s.get("pluginChannels").(map[string]any)
	rows, _ := sec["chats"].([]any)
	var out []map[string]any
	for _, r := range rows {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func chStr(m map[string]any, key string) string { s, _ := m[key].(string); return s }

func chSameChat(m map[string]any, channel, chat string) bool {
	return chStr(m, "channel") == channel && chStr(m, "chat") == chat
}

// chPluginSet changes one allowed chat; set nil takes it off the list.
func chPluginSet(s *settingsWindow, channel, chat string, set func(m map[string]any)) {
	out, found := []any{}, false
	for _, m := range chPluginChats(s) {
		m = deepCopy(m).(map[string]any)
		if chSameChat(m, channel, chat) {
			found = true
			if set == nil {
				continue
			}
			set(m)
		}
		out = append(out, m)
	}
	if !found && set != nil {
		m := map[string]any{"channel": channel, "chat": chat}
		set(m)
		out = append(out, m)
	}
	chUpdate(s, "pluginChannels", "chats", out)
}

func (a *App) chPlugins(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	if !a.bots.loaded {
		a.botsRefresh()
	}
	chats := chPluginChats(s)
	list := slices.Clone(st.pc.list)
	live := len(list)
	for _, m := range chats {
		key := chStr(m, "channel")
		known := slices.ContainsFunc(list, func(ch api.PluginChannel) bool { return ch.Key == key })
		if !known && key != "" {
			name := chStr(m, "channelName")
			if name == "" {
				name = strings.TrimPrefix(key, "plugin:")
			}
			list = append(list, api.PluginChannel{Key: key, Name: name})
		}
	}
	for i, ch := range list {
		var mine []map[string]any
		for _, m := range chats {
			if chStr(m, "channel") == ch.Key {
				mine = append(mine, m)
			}
		}
		a.chPluginCard(c.Key("pc-"+ch.Key), p, ch, i < live, mine)
	}
	sGroup(c.Key("pc-list"), p, "", func() { a.chShowInList(c, p) })
}

// chPluginCard is one network a plugin connects: what is wrong with it, the
// chats that wait to be allowed, and those that are.
func (a *App) chPluginCard(c *ui.Context, p *theme.Palette, ch api.PluginChannel, live bool, chats []map[string]any) {
	T := i18n.T
	var waiting []api.PluginChannelChat
	for _, w := range ch.Waiting {
		if !slices.ContainsFunc(chats, func(m map[string]any) bool { return chStr(m, "chat") == w.Chat }) {
			waiting = append(waiting, w)
		}
	}
	sGroup(c, p, ch.Name, func() {
		switch {
		case !live:
			chPluginNote(c.Key("off"), p, g5Amber500, T("settings.channels.plugin.off", "The plugin that connects this isn't running"))
		case ch.Error != "":
			chPluginNote(c.Key("error"), p, chRed, ch.Error)
		case len(waiting) == 0 && len(chats) == 0:
			sEmptyRow(c.Key("empty"), p, T("settings.channels.plugin.none", "No chats yet"),
				T("settings.channels.plugin.empty", "Send this account a message, and the chat shows up here to be allowed"))
		}
		for _, w := range waiting {
			a.chPluginWaiting(c, p, ch, w)
		}
		for _, m := range chats {
			a.chPluginChat(c, p, ch.Key, m)
		}
	})
}

func chPluginNote(c *ui.Context, p *theme.Palette, col ui.Color, text string) {
	sBlock(c, p, func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			g5Dot(c, col)
			ui.Text(c, text).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(3).Shrink(1).MinWidth(0)
		})
	})
}

func (a *App) chPluginWaiting(c *ui.Context, p *theme.Palette, ch api.PluginChannel, w api.PluginChannelChat) {
	T := i18n.T
	allow := func(mine bool) {
		chPluginSet(&a.sw, ch.Key, w.Chat, func(m map[string]any) {
			m["channelName"], m["name"], m["kind"], m["answer"] = ch.Name, w.Name, w.Kind, "mention"
			m["mine"], m["tools"] = mine, mine
		})
	}
	detail := T("settings.channels.plugin.private", "Private chat")
	if w.Kind == "group" {
		detail = T("settings.channels.plugin.group", "Group")
		if w.Sender != "" {
			detail += " · " + w.Sender
		}
	}
	if w.Name != w.Chat { // a name can be anybody's, the id can't
		detail += " · " + w.Chat
	}
	sItemRow(c, p, "w-"+w.Chat, sItem{name: w.Name, sub: detail,
		badges: func() { mgBadge(c, p, T("settings.channels.plugin.waiting", "Waiting for your OK"), false) },
		tail: func() {
			if w.Kind != "group" && sButton(c.Key("mine"), p, btnGhost, T("settings.channels.plugin.mine", "This is me"), false).Clicked() {
				allow(true)
			}
			if sButton(c.Key("allow"), p, btnOutline, T("settings.channels.plugin.allow", "Allow"), false).Clicked() {
				allow(false)
			}
		}})
}

// chPluginChat is one allowed chat: its bot, when a group is answered, and
// under Advanced what is seldom changed.
func (a *App) chPluginChat(c *ui.Context, p *theme.Palette, channel string, m map[string]any) {
	T := i18n.T
	s := &a.sw
	chat, group := chStr(m, "chat"), chStr(m, "kind") == "group"
	id := "pc-" + channel + "-" + chat
	set := func(key string, v any) {
		chPluginSet(s, channel, chat, func(m map[string]any) { m[key] = v })
	}
	name, detail := chStr(m, "name"), T("settings.channels.plugin.private", "Private chat")
	switch {
	case group:
		detail = T("settings.channels.plugin.group", "Group")
	case m["mine"] == true:
		detail = T("settings.channels.plugin.mine", "This is me")
	}
	if name == "" {
		name = chat
	}
	sItemRow(c, p, "c-"+chat, sItem{name: name, sub: detail,
		acts: func(op float32) {
			if sItemDel(c, p, siChTrash2, T("common.remove", "Remove"), op) {
				chPluginSet(s, channel, chat, nil)
			}
		},
		tail: func() {
			if group {
				cur := "mention"
				if chStr(m, "answer") == "always" {
					cur = "always"
				}
				if v, ok := s.rowSelect(c, p, id+"-answer", cur, []selOpt{
					{"mention", T("settings.channels.plugin.onMention", "Replies when mentioned")},
					{"always", T("settings.channels.plugin.always", "Replies to every message")},
				}); ok && v != cur {
					set("answer", v)
				}
			}
			opts, cur := a.chPluginBots(chStr(m, "bot"))
			if v, ok := s.rowSelect(c, p, id+"-bot", cur, opts); ok && v != cur {
				set("bot", v)
			}
		},
		below: func() {
			open := sAdvOpen[id]
			if sFoldLabel(c.Key("more"), p, T("settings.advanced.title", "Advanced"), open, 0) {
				sAdvOpen[id] = !open
			}
			if !open {
				return
			}
			row := func(field, title, desc string) {
				if on := m[field] == true; sSwitchRow(c.Key(field), p, title, desc, on, false) {
					set(field, !on)
				}
			}
			if !group {
				row("mine", T("settings.channels.plugin.mine", "This is me"),
					T("settings.channels.plugin.mineHint", "The bot uses its memory and workspace here. Leave it off for anyone else"))
			}
			row("tools", T("settings.channels.plugin.tools", "Let the bot use tools here"),
				T("settings.channels.plugin.toolsHint", "Whoever writes in this chat can then have it run commands and read files on this computer"))
		}})
}

// chPluginBots are the bots to pick from; none picked is the default one.
func (a *App) chPluginBots(picked string) ([]selOpt, string) {
	var opts []selOpt
	def, known := "", false
	for _, b := range a.bots.bots {
		if b.IsDefault {
			def = b.ID
		}
		if !b.Enabled && b.ID != picked {
			continue
		}
		known = known || b.ID == picked
		opts = append(opts, selOpt{b.ID, b.Name})
	}
	if picked == "" {
		picked, known = def, def != ""
	}
	if !known && picked != "" {
		opts = append(opts, selOpt{picked, i18n.T("settings.channels.plugin.noBot", "This bot was deleted. Pick another")})
	}
	return opts, picked
}
