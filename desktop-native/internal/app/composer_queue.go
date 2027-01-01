package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// cmpQueueDrag is the value a queued row drags (its id).
type cmpQueueDrag string

type cmpGripKey struct{}

// cmpQueuePanel is Chat.tsx's queued-messages indicator over the
// composer: the count with send-now, then the rows (drag to reorder,
// click to edit, Steer while generating, delete).
func (a *App) cmpQueuePanel(c *ui.Context, p *theme.Palette, key string) {
	q := a.cmp.queue[key]
	if len(q) == 0 {
		return
	}
	generating := a.generating[key]
	ui.Column(c).Margin(0, 0, 6.5, 0).Radius(cmpRadiusLg).Border(1, p.Border.Alpha(0.5)).Background(p.Muted.Alpha(0.3)).Clip().Children(func() {
		ui.Row(c).Padding(6.5, 9.75).Justify(ui.SpaceBetween).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.3)).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, cmpClock).Size(13, 13).TextColor(p.MutedForeground)
				n := len(q)
				s := i18n.T("chat.queuedMessages.count_other", "{{count}} queued messages", "count", strconv.Itoa(n))
				if n == 1 {
					s = i18n.T("chat.queuedMessages.count_one", "{{count}} queued message", "count", "1")
				}
				ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
			if generating || !a.cmpCompacting(key) {
				b := ghostIcon{w: iconBtn, radius: iconBtn / 2, icon: 13, fg: p.Foreground, hoverBg: p.Muted.Alpha(0.5)}.
					build(c, p, cmpArrowUp, i18n.T("chat.queuedMessages.sendNow", "Send queued messages now"))
				if b.Clicked() {
					a.cmpSendNow(key)
				}
			}
		})
		ui.Scroll(c).MaxHeight(130).Children(func() {
			for i, m := range q {
				a.cmpQueueRow(c.Key(m.id), p, key, m, i == len(q)-1, generating)
			}
		})
	})
}

// cmpQueueRow is one queued message. Everything in it is centred on one
// line, whatever its own height (Steer grows with ui.density), and its
// columns are the header's: the grip is as wide as the clock, the delete
// as wide as send-now.
func (a *App) cmpQueueRow(c *ui.Context, p *theme.Palette, key string, m *cmpQueued, last, generating bool) {
	editing := a.cmp.editID == m.id
	row := ui.Row(c).Padding(4.875, 9.75).Gap(6.5).AlignItems(ui.Center)
	if !last {
		row.BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.2))
	}
	if a.cmp.dragID == m.id {
		row.Radius(radiusMd).Border(1, p.Primary.Alpha(0.4)).Background(p.Primary.Alpha(0.05)).Opacity(0.5)
	}
	if !editing {
		row.Drag(cmpQueueDrag(m.id)).Cursor(ui.CursorGrab)
		if row.Dragging() {
			a.cmp.dragID = m.id
		} else if a.cmp.dragID == m.id {
			a.cmp.dragID = ""
		}
	}
	// Live reorder: over another row, land before or after it by the half
	// the pointer is in.
	if v, ok := ui.DragOver[cmpQueueDrag](row); ok && string(v) != m.id {
		if _, y, in := row.PointerPosition(); in {
			a.cmpQueueMove(key, string(v), m.id, y > row.Bounds().H/2)
		}
	}
	if _, ok := ui.Drop[cmpQueueDrag](row); ok {
		a.cmp.dragID = ""
	}
	hovered := row.Hovered()
	row.Children(func() {
		// As tall as Steer, which comes and goes with the turn, so the row
		// keeps its height.
		drag := i18n.T("common.dragToReorder", "Drag to reorder")
		gr := ui.Row(c).Size(13, polDenSmH()).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Label(drag).Tooltip(drag)
		o := float32(0)
		if hovered && !editing { // an edited row doesn't drag
			o = 1
		}
		gr.Opacity(fadeValue(gr, cmpGripKey{}, o, hoverDuration)).Children(func() {
			ui.Icon(c, luGripVertical).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(0.5))
		})
		if editing {
			text := a.cmp.editText
			ui.TextAreaBase(c, &text).Lines(1, 6).AutoFocus().Grow(1).Shrink(1).
				Radius(radiusXs).Border(1, p.Border.Alpha(0.5)).Background(p.Background).Padding(3.25, 6.5).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
				OnTextKey(func(k ui.TextKey) bool {
					switch {
					case k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0:
						a.cmpCommitEdit(key, m.id, k.Text())
						// ⌘↩ steers the edited message into the running
						// response, as the row's Steer does (after T3Code).
						if k.Mods&ui.Cmd != 0 && generating {
							a.cmpSteer(key, m.id)
						}
						return true
					case k.Key == ui.KeyEscape:
						a.cmp.editID, a.cmp.editText = "", ""
						return true
					}
					return false
				})
			if a.cmp.editID == m.id {
				a.cmp.editText = text
			}
			return
		}
		label := ux25QueueLabel(m) // ux25_queuepics.go
		a.ux25QueueThumbs(c, p, key, m)
		eb := ui.ButtonBase(c).Grow(1).Shrink(1).MinWidth(0).MinHeight(iconBtn).Padding(1.625, 0).Cursor(ui.CursorText).Label(ux25Or(label, i18n.T("chat.queuedMessages.clickToEdit", "Click to edit"))).Tooltip(i18n.T("chat.queuedMessages.clickToEdit", "Click to edit")).Children(func() {
			if label != "" {
				ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start).MaxLines(2).Ellipsis("…").Grow(1)
			}
		})
		if eb.Clicked() {
			a.cmp.editID, a.cmp.editText = m.id, m.content
		}
		if generating {
			sb := mgBtn(c, p, btnOpt{V: btnGhost, Sm: true, Icon: cmpCornerDownRight, Label: i18n.T("chat.steer", "Steer")}).Shrink(0).
				Tooltip(i18n.T("chat.queuedMessages.steerHint", "Steer — inject this message into the running response now"))
			if sb.Clicked() {
				a.cmpSteer(key, m.id)
			}
		}
		// No tooltip: it would cover send-now, right above.
		tb := ghostIcon{w: iconBtn, radius: iconBtn / 2, icon: 13, fg: p.MutedForeground, hoverFg: p.Destructive, hoverBg: p.Destructive.Alpha(0.1), noTip: true}.
			build(c, p, luTrash2, i18n.T("common.delete", "Delete"))
		if tb.Clicked() {
			a.cmpQueueRemove(key, m.id)
		}
	})
	// onBlur commits the edit.
	if editing && row.PressedOutside() {
		a.cmpCommitEdit(key, m.id, a.cmp.editText)
	}
}

// cmpCommitEdit is updateQueuedMessageContent with the trimmed text. An
// edit into "/side …" leaves the queue and asks a side chat, as typing it
// does, rather than going to the thread as text (after T3Code #37228).
func (a *App) cmpCommitEdit(key, id, text string) {
	if q, ok := ux34SideCommand(text); ok && key != "" {
		a.cmp.editID, a.cmp.editText = "", ""
		a.cmpQueueRemove(key, id)
		a.ux34Open(key, q)
		return
	}
	for _, m := range a.cmp.queue[key] {
		if m.id == id {
			m.content = strings.TrimSpace(text)
		}
	}
	a.cmp.editID, a.cmp.editText = "", ""
}
