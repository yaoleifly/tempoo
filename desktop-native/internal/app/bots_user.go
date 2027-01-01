package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Who a bot talks with: a USER.md of its own, for a bot that answers
// somebody else's chat (Discord: Grex). Blank, it reads the owner's profile
// like every other bot. Folded until it holds something.

// botUserState is the selected bot's own USER.md.
type botUserState struct {
	botID   string
	draft   string
	saved   string
	offered bool // read, and this server and this bot have the file
}

// botsUser is the state for bot, reading the file the first time.
func (a *App) botsUser(st *botsSettingsState, bot *api.BotProfile) *botUserState {
	if st.user != nil && st.user.botID == bot.ID {
		return st.user
	}
	u := &botUserState{botID: bot.ID}
	st.user = u
	if a.client == nil || bot.IsDefault {
		return u
	}
	go func() {
		own, err := a.client.BotUser(a.ctx, bot.ID)
		a.update(func() {
			if err != nil || own == nil {
				return // an older server, or unread: nothing to type over
			}
			u.draft, u.saved, u.offered = *own, *own, true
		})
	}()
	return u
}

func (a *App) botsUserSection(c *ui.Context, p *theme.Palette, st *botsSettingsState, bot *api.BotProfile) {
	u := a.botsUser(st, bot)
	if !u.offered {
		return
	}
	T := i18n.T
	title := T("settings.bots.userTitle", "Who it talks with (USER.md)")
	sFold(c, p, "bot-user-"+bot.ID, title, nil, u.saved != "", func() {
		sBlock(c, p, func() {
			ui.Column(c).Gap(sgFieldY).Children(func() {
				botsArea(c.Key("ed-user"), p, &u.draft, T("settings.bots.userPlaceholder", "Their name, how to address them… Empty: your own profile.")).
					MinHeight(66).Label("USER.md")
				if u.draft == u.saved {
					return
				}
				ui.Row(c).Justify(ui.End).Children(func() {
					if sButton(c.Key("ed-user-save"), p, btnPrimary, T("common.save", "Save"), st.busy).Clicked() {
						a.botsSaveUser(st, u)
					}
				})
			})
		})
	})
}

func (a *App) botsSaveUser(st *botsSettingsState, u *botUserState) {
	if a.client == nil {
		return
	}
	content := u.draft
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		err := a.client.UpdateBotUser(a.ctx, u.botID, content)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = d6ErrText(err)
				return
			}
			u.saved = content
			st.msg = i18n.T("settings.bots.msgSavedUser", "Saved USER.md")
		})
	}()
}
