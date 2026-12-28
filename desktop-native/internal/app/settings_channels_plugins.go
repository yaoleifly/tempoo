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
	sStack(c, sgCardGap, func() {
		for i, ch := range list {
			var mine []map[string]any
			for _, m := range chats {
				if chStr(m, "channel") == ch.Key {
					mine = append(mine, m)
				}
			}
			a.chPluginCard(c.Key("pc-"+ch.Key), p, ch, i < live, mine)
		}
	})
}

func (a *App) chPluginCard(c *ui.Context, p *theme.Palette, ch api.PluginChannel, live bool, chats []map[string]any) {
	T := i18n.T
	s := &a.sw
	var waiting []api.PluginChannelChat
	for _, w := range ch.Waiting {
		if !slices.ContainsFunc(chats, func(m map[string]any) bool { return chStr(m, "chat") == w.Chat }) {
			waiting = append(waiting, w)
		}
	}
	chCard(c, p, sgStackY, func() {
		chHeader(c, p, snPuzzle, 20, sgInlineX, ch.Name, 0)
		switch {
		case !live:
			chPluginNote(c.Key("off"), p, chYellow, T("settings.channels.plugin.off", "The plugin that connects this isn't running"))
		case ch.Error != "":
			chPluginNote(c.Key("error"), p, chRed, ch.Error)
		case len(waiting) == 0 && len(chats) == 0:
			sDesc(c.Key("empty"), p, T("settings.channels.plugin.empty", "Send this account a message, and the chat shows up here to be allowed"), 0)
		}
		if len(waiting) > 0 {
			ui.Column(c.Key("waiting")).Gap(sgIconX).Children(func() {
				sLabel(c, p, T("settings.channels.plugin.waiting", "Waiting for your OK"))
				for _, w := range waiting {
					a.chPluginWaiting(c.Key("w-"+w.Chat), p, ch, w)
				}
			})
		}
		for _, m := range chats {
			chat := chStr(m, "chat")
			chInnerCard(c.Key("c-"+chat), p, func() { a.chPluginChat(c, p, s, ch.Key, m) }).Gap(sgStackY)
		}
	})
}

func chPluginNote(c *ui.Context, p *theme.Palette, col ui.Color, text string) {
	ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
		chDot(c, col)
		ui.Text(c, text).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(3).Shrink(1).MinWidth(0)
	})
}

// chPluginWho is a chat's name, and who wrote for a group.
func chPluginWho(c *ui.Context, p *theme.Palette, name, detail string) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
		ui.Text(c, name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		if detail != "" {
			ui.Text(c, detail).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
		}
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
	ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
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
		chPluginWho(c, p, w.Name, detail)
		if w.Kind != "group" && chSmallButton(c.Key("mine"), p, T("settings.channels.plugin.mine", "This is me"), false, false).Clicked() {
			allow(true)
		}
		if chSmallButton(c.Key("allow"), p, T("settings.channels.plugin.allow", "Allow"), false, false).Clicked() {
			allow(false)
		}
	})
}

// chPluginChat is one allowed chat: its bot, when a group is answered, and
// under Advanced what is seldom changed.
func (a *App) chPluginChat(c *ui.Context, p *theme.Palette, s *settingsWindow, channel string, m map[string]any) {
	T := i18n.T
	chat, group := chStr(m, "chat"), chStr(m, "kind") == "group"
	id := "pc-" + channel + "-" + chat
	set := func(key string, v any) {
		chPluginSet(s, channel, chat, func(m map[string]any) { m[key] = v })
	}
	ui.Row(c.Key("head")).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
		detail := ""
		switch {
		case group:
			detail = T("settings.channels.plugin.group", "Group")
		case m["mine"] == true:
			detail = T("settings.channels.plugin.mine", "This is me")
		default:
			detail = T("settings.channels.plugin.private", "Private chat")
		}
		name := chStr(m, "name")
		if name == "" {
			name = chat
		}
		chPluginWho(c, p, name, detail)
		if chDangerXs(c.Key("remove"), p, siChTrash2, T("common.remove", "Remove"), false).Clicked() {
			chPluginSet(s, channel, chat, nil)
		}
	})
	ui.Row(c.Key("picks")).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
		ui.Box(c.Key("bot")).Grow(1).Basis(0).MinWidth(0).Children(func() {
			opts, cur := a.chPluginBots(chStr(m, "bot"))
			if v, ok := s.sSelect(c, p, id+"-bot", cur, opts); ok && v != cur {
				set("bot", v)
			}
		})
		if group {
			ui.Box(c.Key("answer")).Grow(1).Basis(0).MinWidth(0).Children(func() {
				cur := "mention"
				if chStr(m, "answer") == "always" {
					cur = "always"
				}
				if v, ok := s.sSelect(c, p, id+"-answer", cur, []selOpt{
					{"mention", T("settings.channels.plugin.onMention", "Replies when mentioned")},
					{"always", T("settings.channels.plugin.always", "Replies to every message")},
				}); ok && v != cur {
					set("answer", v)
				}
			})
		}
	})
	sAdvanced(c, p, id, nil, func() {
		row := func(field, title, desc string) {
			on := m[field] == true
			sRow(c.Key(field), p, title, desc, func() {
				if sSwitch(c, p, title, on) {
					set(field, !on)
				}
			})
		}
		if !group {
			row("mine", T("settings.channels.plugin.mine", "This is me"),
				T("settings.channels.plugin.mineHint", "The bot uses its memory and workspace here. Leave it off for anyone else"))
		}
		row("tools", T("settings.channels.plugin.tools", "Let the bot use tools here"),
			T("settings.channels.plugin.toolsHint", "Whoever writes in this chat can then have it run commands and read files on this computer"))
	})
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
