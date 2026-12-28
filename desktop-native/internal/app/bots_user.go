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
	sFold(c, p, "bot-user-"+bot.ID, T("settings.bots.userTitle", "Who it talks with (USER.md)"), nil, u.saved != "", func() {
		ui.Column(c).Gap(6.5).Padding(sgCardPadX).Children(func() {
			ui.Box(c).FillWidth().Radius(radiusMd).Border(1, p.Border).Background(p.Background).Padding(6, 8).Children(func() {
				ui.TextAreaBase(c.Key("ed-user-"+bot.ID), &u.draft).Lines(3, 10).MinHeight(66).FillWidth().
					FontSize(textXs).TextColor(p.Foreground).
					Placeholder(T("settings.bots.userPlaceholder", "Their name, how to address them… Empty: your own profile."))
			})
			ui.Row(c).Justify(ui.End).Children(func() {
				if d6SmButton(c.Key("ed-user-save"), p, btnPrimary, T("common.save", "Save"), st.busy || u.draft == u.saved).Clicked() {
					a.botsSaveUser(st, u)
				}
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
				st.err = err.Error()
				return
			}
			u.saved = content
			st.msg = i18n.T("settings.bots.msgSavedUser", "Saved USER.md")
		})
	}()
}
