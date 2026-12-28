package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// botRoomCreate is the room's "Create Bot…" dialog: a bot made here joins
// the room it was made from. The members list had only bots that already
// were, so someone who wanted a new one in the room had to find Settings →
// Bots, make it there and come back (X: @Tom75921632).
type botRoomCreate struct {
	open     bool
	pres     presence
	threadID string

	name, desc string

	busy bool
	err  string
}

func (a *App) botRoomCreateOpen(threadID string) {
	rc := &a.bots.roomCreate
	*rc = botRoomCreate{pres: rc.pres, open: true, threadID: threadID}
}

// botRoomCreateRun makes the bot — from template, or the name typed — and
// adds it to the room. One that was made and could not join is offered by
// the members popover like any other bot.
func (a *App) botRoomCreateRun(template string) {
	rc, client := &a.bots.roomCreate, a.client
	name, tid := strings.TrimSpace(rc.name), rc.threadID
	if client == nil || rc.busy || (template == "" && name == "") {
		return
	}
	body := map[string]any{"name": name, "description": strings.TrimSpace(rc.desc)}
	rc.busy, rc.err = true, ""
	go func() {
		var b *api.BotProfile
		var err error
		if template != "" {
			b, err = client.CreateBotFromTemplate(a.ctx, template)
		} else {
			b, err = client.CreateBot(a.ctx, body)
		}
		if err != nil {
			a.update(func() {
				if rc.threadID == tid {
					rc.busy, rc.err = false, err.Error()
				}
			})
			return
		}
		room, err := client.AddRoomMember(a.ctx, tid, b.ID, "member")
		a.update(func() {
			a.botPut(b)
			if err != nil {
				a.showError(err.Error())
			}
			a.botRoomPut(tid, room)
			a.botsChanged()
			if rc.threadID == tid {
				rc.busy, rc.open = false, false
			}
		})
	}()
}

func (a *App) botRoomCreateDialog(c *ui.Context, p *theme.Palette, room *api.BotRoom) {
	rc, T := &a.bots.roomCreate, i18n.T
	if rc.threadID != room.ThreadID {
		return
	}
	cancel := func() {
		if !rc.busy {
			rc.open = false
		}
	}
	msgDialog(c, p, "bot-room-create", &rc.pres, rc.open, cancel, 400, func() {
		g4DlgHeader(c, p, T("settings.bots.createBot", "Create Bot"), "")
		ui.Column(c).Gap(9.75).Padding(6.5, 19.5).Children(func() {
			in := g3Input(c.Key("name"), p, &rc.name, T("settings.bots.namePlaceholder", "Bot name (e.g. Designer)"))
			if rc.pres.entering {
				in.Focus()
			}
			role := g3Input(c.Key("role"), p, &rc.desc, T("settings.bots.rolePlaceholder", "Role / specialty"))
			if in.Submitted() || role.Submitted() {
				a.botRoomCreateRun("")
			}
			if len(a.bots.templates) > 0 {
				ui.Column(c.Key("templates")).Gap(6.5).Margin(3.25, 0, 0, 0).Children(func() {
					g4Xs(c, T("settings.bots.quickCreateTemplate", "Quick create from template:"), p.MutedForeground).TextAlign(ui.Start)
					ui.Row(c).Gap(6).Wrap().Children(func() {
						for _, t := range a.bots.templates {
							av := t.Avatar
							if botChipButton(c.Key("tpl-"+t.ID), p, btnOutline, &av, t.Color, t.ID, "+ "+botTemplateLabel(t), rc.busy).Clicked() {
								a.botRoomCreateRun(t.ID)
							}
						}
					})
				})
			}
			if rc.err != "" {
				g4Xs(c, rc.err, p.Destructive).TextAlign(ui.Start)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c, p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: rc.busy}).Clicked() {
				cancel()
			}
			off := rc.busy || strings.TrimSpace(rc.name) == ""
			if g4Btn(c, p, g4B{v: g4Primary, label: T("settings.bots.createBot", "Create Bot"), disabled: off}).Clicked() {
				a.botRoomCreateRun("")
			}
		})
	})
}

// botRoomModelKey is the model a member's turns in the room run on, as the
// server picks it (Orchestrator.botTurnModel): the bot's own, else the
// room's, else the default. from says which of the three.
func (a *App) botRoomModelKey(room *api.BotRoom, botID string) (key, from string) {
	if b := a.botByID(botID); b != nil && b.Model != nil {
		key, from = strings.TrimSpace(*b.Model), "own"
	}
	if key == "" {
		from = "room"
		if ts := a.states[room.ThreadID]; ts != nil && ts.data != nil {
			key = ts.data.Model
		}
		if t := a.threadByID(room.ThreadID); key == "" && t != nil {
			key = t.Model
		}
	}
	if key == "" {
		key, from = a.defaultModel, "default"
	}
	if key == "" {
		return "", ""
	}
	return key, from
}

// botRoomModelLine is that model and its harness, with where it comes from.
func (a *App) botRoomModelLine(room *api.BotRoom, botID string) string {
	key, from := a.botRoomModelKey(room, botID)
	harness, name := a.botRunsOn(key)
	if l := botRanLabel("", harness, name); l != "" {
		name = l
	}
	switch {
	case name == "":
		return ""
	case from == "own":
		return i18n.T("bots.room.modelOwn", "{{model}} · set on this bot", "model", name)
	case from == "room":
		return i18n.T("bots.room.modelRoom", "{{model}} · the room's model", "model", name)
	}
	return i18n.T("bots.room.modelDefault", "{{model}} · default model", "model", name)
}

// botRoomMemberTip is what a member says under the pointer: its name when the
// row has only its face, who it is, and what it speaks with.
func (a *App) botRoomMemberTip(c *ui.Context, p *theme.Palette, chip ui.Element, room *api.BotRoom, m *api.BotRoomMember, name string) {
	model, desc := a.botRoomModelLine(room, m.BotID), strings.TrimSpace(m.Description)
	if name == "" && model == "" && desc == "" {
		return
	}
	ui.TooltipBase(c, chip, func(tip ui.Element) {
		tipShadow(tip.MaxWidth(280).Padding(8, 10).Gap(3.25).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		tip.Children(func() {
			if name != "" {
				ui.Text(c, name).FontSize(textXs).LineHeight(lhXs).FontWeight(600).TextColor(p.Foreground)
			}
			if desc != "" {
				ui.Text(c, desc).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(3).Ellipsis("…")
			}
			if model != "" {
				ui.Text(c, model).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
			}
		})
	})
}
