package app

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A bot's new chat (Discord: stir98): /new in its chat, or New chat in its
// menu, puts a fresh one in the place of the current one. The bot stays
// who it is, with its model, workspace and memory; the old chat goes to
// Archived and is listed under the bot's Past chats.

// botPastMenuMax is how many past chats the menu lists; the rest are in
// Archived and in search.
const botPastMenuMax = 20

// cmpNewCommand reads "/new", or "/new" and what to start the new chat
// with.
func cmpNewCommand(text string) (rest string, ok bool) {
	text = strings.TrimSpace(text)
	if len(text) < len("/new") || !strings.EqualFold(text[:len("/new")], "/new") {
		return "", false
	}
	rest = text[len("/new"):]
	if t := strings.TrimSpace(rest); t == "" || t != rest {
		return t, true
	}
	return "", false // "/news", "/new-page"
}

// botNewChat starts the bot's new chat and opens it, with draft in its
// composer.
func (a *App) botNewChat(botID, draft string) {
	client := a.client
	if client == nil || botID == "" || a.bots.newChat {
		return
	}
	a.bots.newChat = true
	go func() {
		tid, err := client.NewBotDM(a.ctx, botID)
		a.update(func() {
			a.bots.newChat = false
			if err != nil {
				a.showError(i18n.T("bots.newChat.failed", "Couldn't start a new chat: {{error}}", "error", d6ErrText(err)))
				return
			}
			if b := a.botByID(botID); b != nil {
				b.DmThreadID = &tid // /new works in it before the list is read again
				if b.IsDefault {
					a.persMainSet(tid, nil) // d6_persona.go
				}
			}
			if draft != "" {
				a.draft[tid] = draft
			}
			a.fetchThreads()
			a.botsChanged() // a list asked for before this still has the old chat
			a.navigate(tid)
			a.menusShowWindow()
		})
	}()
}

// botPastChats is the bot's chats before the current one, newest first.
// The default bot's are Alma's past conversations.
func (a *App) botPastChats(bot *api.BotProfile) []api.D6PastThread {
	if bot.IsDefault {
		a.persPastFetch(false) // d6_persona.go
		return a.sb.pers.past
	}
	var out []api.D6PastThread
	for i := range a.threads {
		t := &a.threads[i]
		if sbThreadMeta(t).BotDm != bot.ID || bot.DmThreadID != nil && *bot.DmThreadID == t.ID {
			continue
		}
		out = append(out, api.D6PastThread{ThreadID: t.ID, Until: t.UpdatedAt, Title: t.Title})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Until > out[j].Until })
	return out
}

// botChatsMenu is New chat and Past chats in the bot's menu.
func (a *App) botChatsMenu(m *ui.Menu, bot *api.BotProfile) {
	if m.Item(i18n.T("settings.personal.newMain", "New chat")).Chosen() {
		a.botNewChat(bot.ID, "")
	}
	past := a.botPastChats(bot)
	if len(past) == 0 {
		return
	}
	if len(past) > botPastMenuMax {
		past = past[:botPastMenuMax]
	}
	m.Submenu(i18n.T("settings.personal.past", "Past chats"), func(m *ui.Menu) {
		for _, pt := range past {
			title := strings.TrimPrefix(pt.Title, bot.Name+" · ")
			if title == "" {
				title = api.NewThreadTitle
			}
			if m.Item(title).Chosen() {
				a.navigate(pt.ThreadID)
			}
		}
	})
}
