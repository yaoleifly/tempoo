package app

// ---- ux58: a herdr chat turn's footer & message card actions ----
//
// Aligns herdr chat's user and assistant message cards with Alma's own
// ChatMessageCard:
//   - Finished turn footer: the centred "Worked for" divider right under
//     the reply it belongs to, then "+N −M" changes (persistent) and the
//     hover actions (Reply, Copy, Read Aloud, Live Translate, Retry, More
//     menu, Time).
//   - A turn is one message, however many replies its tool calls split it
//     into: the actions show once, under its last reply, whichever part of
//     the turn the pointer is over (ux58TurnHover), and Copy takes all of it.
//     Its replies between tool calls have no actions of their own: with them
//     each one read as a message apart.
//   - User bubbles: hover actions (Time, Reply, Copy, Retry, Edit,
//     Rewind to here, More menu).

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ux58End is a finished turn, at its last reply.
type ux58End struct {
	text   string           // the turn's replies, in order
	worked time.Duration    // from the message that started it to its last item
	at     time.Time        // the last reply's time
	files  []hdcChangedFile // what the turn changed (hdc_changed.go)
	user   *herdr.ChatItem  // the sent message that started this turn (nil if none)
}

func ux58TurnUserItem(it *herdr.ChatItem) *herdr.ChatItem {
	if it == nil || it.Kind != herdr.KindUser || it.Queued || strings.HasPrefix(it.ID, "sending:") || it.ID == "" {
		return nil
	}
	cp := *it
	return &cp
}

// ux58Ends maps the last reply of each finished turn to the turn. The turn
// still going (working) has none yet.
func ux58Ends(items []herdr.ChatItem, working bool) map[string]ux58End {
	ends := map[string]ux58End{}
	var start, last time.Time
	var texts []string
	lastID := ""
	var lastAt time.Time
	var chg hdcChanges
	var turnUser *herdr.ChatItem
	flush := func() {
		if lastID != "" {
			e := ux58End{text: strings.Join(texts, "\n\n"), at: lastAt, files: chg.files, user: turnUser}
			if !start.IsZero() && last.After(start) {
				e.worked = last.Sub(start)
			}
			ends[lastID] = e
		}
		texts, lastID, chg = nil, "", hdcChanges{}
	}
	for i := range items {
		it := &items[i]
		if it.Kind == herdr.KindUser && !it.Queued {
			flush()
			start, last = it.Time, time.Time{}
			turnUser = ux58TurnUserItem(it)
			continue
		}
		if it.Kind != herdr.KindRecap && !it.Time.IsZero() {
			last = it.Time
		}
		if it.Kind == herdr.KindTool {
			chg.add(it.Tool)
		}
		if it.Kind == herdr.KindAssistant && strings.TrimSpace(it.Text) != "" {
			texts = append(texts, it.Text)
			lastID, lastAt = it.ID, it.Time
		}
	}
	if !working {
		flush()
	}
	return ends
}

// ux58Copy is the copy button: a check and green for a moment once it has.
func (a *App) ux58Copy(c *ui.Context, p *theme.Palette, key, text string) {
	btn := ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5), dur: 200 * time.Millisecond}
	icon := luCopy
	if a.ux21Copied(c, key) {
		btn.fg, btn.scale, icon = ui.Hex("#709476"), 1.1, luCheck
		if p.Dark {
			btn.fg = ui.Hex("#9ac3a4")
		}
	}
	if btn.build(c.Key(key), p, icon, i18n.T("chat.messageMenu.copy", "Copy")).Clicked() {
		a.ux21Copy(c, key, text)
	}
}

// ux58Time is a message's time, the full date on hover.
func ux58Time(c *ui.Context, p *theme.Palette, t time.Time) {
	if t.IsZero() {
		return
	}
	at := t.UTC().Format(time.RFC3339Nano)
	ui.MarkBlock(ui.Text(c, clockTime(at)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Tooltip(fxSentAtFull(at)), true)
}

// ux58ReplyActions builds the shared assistant-reply hover action cluster
// (Reply, Copy, Read Aloud, Live Translate, Retry, More, Time).
func (a *App) ux58ReplyActions(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, id, text string, at time.Time, turnUser *herdr.ChatItem, hovered bool, reply func()) {
	copyKey := "ux58:" + id
	ttsKey := "hdc:" + id
	menuKey := "ux58:" + id
	ltKey := menuKey
	if ps != nil {
		ltKey = ps.key + ":" + id
	}
	mm := &a.hdcSt().msgMenu
	acts := ui.Row(c.Key("acts")).Gap(3.25).AlignItems(ui.Center)
	if ps != nil && ps.readOnly {
		toolbarFade(acts, hovered || a.ux21Copied(c, copyKey) || a.hdcTTSActive(ttsKey) || a.ltMenuOpen(ltKey))
		acts.Children(func() {
			btn := ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5)}
			a.ux58Copy(c, p, copyKey, text)
			a.hdcReadAloud(c, p, btn, ttsKey, text)
			a.ltButton(c, p, btn, ltKey) // lt_menu.go
			if !at.IsZero() {
				ui.Row(c).MarginStart(3.25).AlignItems(ui.Center).Children(func() {
					ux58Time(c, p, at)
				})
			}
		})
		return
	}
	toolbarFade(acts, hovered || a.ux21Copied(c, copyKey) || a.hdcTTSActive(ttsKey) || mm.open == menuKey || a.ltMenuOpen(ltKey))
	acts.Children(func() {
		btn := ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5)}
		if reply != nil {
			if btn.build(c.Key("ux58-reply"), p, n3aIcReply, i18n.T("chat.reply.action", "Reply")).Clicked() {
				reply()
			}
		}
		a.ux58Copy(c, p, copyKey, text)
		a.hdcReadAloud(c, p, btn, ttsKey, text)
		a.ltButton(c, p, btn, ltKey) // lt_menu.go
		canRewind := ps != nil && hdcRewindable(ps.sel) && turnUser != nil
		if canRewind {
			busy := a.hdcSt().draft(ps.key).sending
			rb := btn
			rb.disabled = busy
			if rb.build(c.Key("ux58-retry"), p, hdciRotateCw, i18n.T("common.retry", "Retry")).Clicked() && !busy {
				a.hdcRetry(ps, turnUser)
			}
		}
		more := btn.build(c.Key("ux58-more"), p, luEllipsis, i18n.T("chat.messageMenu.more", "More"))
		if more.Clicked() {
			mm.open = menuKey
		}
		rewindID := ""
		branchID := id
		if turnUser != nil {
			rewindID = turnUser.ID
		}
		a.hdcMessageMenu(c, p, ps, more, hdcMsgMenuOpts{
			key:        menuKey,
			text:       text,
			at:         at,
			isUser:     false,
			ttsKey:     ttsKey,
			reply:      reply,
			retryUser:  turnUser,
			rewindID:   rewindID,
			branchID:   branchID,
			branchMode: "after",
		})
		if !at.IsZero() {
			ui.Row(c).MarginStart(3.25).AlignItems(ui.Center).Children(func() {
				ux58Time(c, p, at)
			})
		}
	})
}

// ux58Footer is what closes a finished turn, under its last reply: Worked
// for as a centred divider, hairlines either side, as far from the reply as
// any block of it (chat_rhythm.go), then the reply's actions on hover, with
// the turn's "+N −M" (hdc_changed.go) when it changed files. The actions'
// row, empty unless the pointer is here, is the space before the next turn:
// with the divider under it, the divider stood nearer to the next turn than
// to its own.
func (a *App) ux58Footer(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, id string, e ux58End, hovered bool, reply, changes func()) {
	worked := e.worked >= 10*time.Second
	end := ui.Column(c.Key("ux58-end")).FillWidth().Gap(chatTight)
	if !worked {
		end.Margin(chatTight-chatBlock, 0, 0, 0) // the toolbar goes with the reply right above it
	}
	end.Children(func() {
		if worked {
			ux58WorkedDivider(c, p, e.worked)
		}
		// The changes stat lasts; actions fade in after it on hover, so nothing moves.
		ui.Row(c.Key("ux58-foot")).Height(chatToolbar).Gap(3.25).AlignItems(ui.Center).Children(func() {
			if changes != nil {
				changes()
			}
			wrap := ui.Row(c.Key("acts-wrap")).AlignItems(ui.Center)
			if len(e.files) > 0 {
				wrap.MarginStart(6.5)
			}
			wrap.Children(func() {
				a.ux58ReplyActions(c, p, ps, id, e.text, e.at, e.user, hovered, reply)
			})
		})
	})
}

// ux58GroupGap is the gap between a chat's groups (hdc-rows, hdc-arch-rows).
const ux58GroupGap = chatBlock

// ux58HoverZone holds a group of a turn's replies and steps, its hover
// reaching down over the gap to the next group so the turn's actions don't
// blink out as the pointer crosses it. Its layout stays the group's own.
func ux58HoverZone(c *ui.Context) ui.Element {
	return ui.Column(c.Key("ux58-hz")).FillWidth().Padding(0, 0, ux58GroupGap, 0).Margin(0, 0, -ux58GroupGap, 0)
}

// ux58TurnHover tells whether the turn of group g, built in order, is
// hovered: a user message starts a turn, any group of it under the pointer
// lights its footer. turnHov carries the turn's state from group to group.
func ux58TurnHover(g []herdr.ChatItem, hovered bool, turnHov *bool) bool {
	if len(g) > 0 && g[0].Kind == herdr.KindUser && !g[0].Queued {
		*turnHov = false
		return hovered
	}
	if hovered {
		*turnHov = true
	}
	return *turnHov
}

// ux58WorkedDivider is "—— Worked for 1m 00s ——": the words centred, a
// hairline either side.
func ux58WorkedDivider(c *ui.Context, p *theme.Palette, d time.Duration) {
	line := func(k string) {
		ui.Box(c.Key(k)).Grow(1).MinWidth(0).Height(1).Background(p.Border.Alpha(.6))
	}
	ui.Row(c.Key("ux58-worked")).FillWidth().AlignItems(ui.Center).Gap(9.75).Unselectable().Children(func() {
		line("l")
		ui.Text(c, i18n.T("chat.workedFor", "Worked for {{duration}}", "duration", fmtElapsed(int64(d.Round(time.Second)/time.Second)))).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap().Shrink(0)
		line("r")
	})
}

// ux58UserActs is a sent message's time, Reply, Copy, Retry, Edit, Rewind
// and More menu, on hover, under it — aligned with Alma's own msgUser.
func (a *App) ux58UserActs(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem, hovered bool) {
	key := "ux58u:" + it.ID
	mm := &a.hdcSt().msgMenu
	row := ui.Row(c.Key("ux58-user")).Height(chatToolbar).Gap(3.25).AlignItems(ui.Center).Margin(0, -3.25, 0, 0)
	if ps != nil && ps.readOnly {
		toolbarFade(row, hovered || a.ux21Copied(c, key))
		row.Children(func() {
			ux58Time(c, p, it.Time)
			a.ux58Copy(c, p, key, hdcUserText(it.Text))
		})
		return
	}
	toolbarFade(row, hovered || a.ux21Copied(c, key) || mm.open == key)
	row.Children(func() {
		ux58Time(c, p, it.Time)
		btn := ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5)}
		var reply func()
		if ps != nil && hdcCiteItemText(it) != "" {
			reply = func() { a.hdcCiteReply(a.hdcSt(), ps, it) }
			if btn.build(c.Key("ux58-reply"), p, n3aIcReply, i18n.T("chat.reply.action", "Reply")).Clicked() {
				reply()
			}
		}
		text := hdcUserText(it.Text)
		a.ux58Copy(c, p, key, text)
		sent := !strings.HasPrefix(it.ID, "sending:") && !it.Queued
		canRewind := ps != nil && hdcRewindable(ps.sel) && sent
		if canRewind {
			busy := a.hdcSt().draft(ps.key).sending
			rb := btn
			rb.disabled = busy
			if rb.build(c.Key("ux58-retry"), p, hdciRotateCw, i18n.T("common.retry", "Retry")).Clicked() && !busy {
				a.hdcRetry(ps, it)
			}
			if btn.build(c.Key("ux58-edit"), p, msgIcPencil, i18n.T("common.edit", "Edit")).Clicked() {
				a.hdcStartEdit(ps, it)
			}
			if btn.build(c.Key("ux58-rewind"), p, luRotateCcw, i18n.T("herdr.rewind.toHere", "Rewind to here")).Clicked() {
				a.hdcOpenRewind(a.hdcSt(), ps, it.ID)
			}
		}
		more := btn.build(c.Key("ux58-more"), p, luEllipsis, i18n.T("chat.messageMenu.more", "More"))
		if more.Clicked() {
			mm.open = key
		}
		var retryItem, editItem *herdr.ChatItem
		rewindID, branchID := "", ""
		if sent {
			retryItem, editItem, rewindID, branchID = it, it, it.ID, it.ID
		}
		a.hdcMessageMenu(c, p, ps, more, hdcMsgMenuOpts{
			key:        key,
			text:       text,
			at:         it.Time,
			isUser:     true,
			reply:      reply,
			retryUser:  retryItem,
			editUser:   editItem,
			rewindID:   rewindID,
			branchID:   branchID,
			branchMode: "before",
		})
	})
}
