package app

// ---- Retry and Edit on a sent message (herdr/resend.go) ----
//
// Alma's own chat answers a message again (Regenerate) or changes it
// (Edit); a herdr chat's sent messages had only Copy and Rewind. Retry
// takes the conversation back to before the message and sends it again;
// Edit puts it in the box under an Edit strip, and sending puts the
// changed one in its place. Only the conversation goes back, the code
// stays, as in Alma's chat; Rewind to here is still there for the code.

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcRetry sends a sent message again, in its own place.
func (a *App) hdcRetry(ps *hdcPaneSt, it *herdr.ChatItem) {
	d := a.hdcSt().draft(ps.key)
	if d.sending {
		a.showToast(i18n.T("herdr.dock.stillSending", "The last message is still being sent. Send this one when it's through."))
		return
	}
	a.hdcResend(ps, d, it.ID, "", hdcDisplayQueued(it.Text), func(sent string, rewound bool, err error) {
		if err == nil {
			ps.following, ps.wheelLeft = true, false
			return
		}
		if rewound && d.text == "" && len(d.atts) == 0 && d.edit == "" {
			// The conversation went back but the message didn't go: it
			// waits in the box, as a rewind leaves it.
			d.text, d.caret, d.focus = sent, utf8.RuneCountInString(sent), true
		}
		a.showToast(err.Error())
	})
}

// hdcStartEdit puts a sent message in the box to change; what was typed
// there waits until the edit is sent or left.
func (a *App) hdcStartEdit(ps *hdcPaneSt, it *herdr.ChatItem) {
	d := a.hdcSt().draft(ps.key)
	if d.sending {
		return
	}
	if d.edit == "" {
		d.editSaved, d.editAtts = d.text, d.atts
		d.editCites, d.editQuote = d.cites, d.quote
	}
	d.edit = it.ID
	d.text, d.atts, d.cites, d.quote, d.err = hdcDisplayQueued(it.Text), nil, nil, nil, ""
	d.caret, d.focus = utf8.RuneCountInString(d.text), true
}

// hdcCancelEdit leaves the edit: the box is as it was before.
func hdcCancelEdit(d *hdcDraft) {
	if d.edit == "" {
		return
	}
	d.text, d.atts, d.cites, d.quote = d.editSaved, d.editAtts, d.editCites, d.editQuote
	hdcEditDone(d)
	d.caret, d.focus, d.err = utf8.RuneCountInString(d.text), true, ""
}

// hdcEditEscape leaves the edit in the herdr composer that has the keyboard.
// The window's Esc shortcut takes the key ahead of its OnTextKey.
func (a *App) hdcEditEscape() bool {
	d := a.cmp.hdcEdit
	if d == nil || d.edit == "" || d.sending {
		return false
	}
	hdcCancelEdit(d)
	return true
}

// hdcMessageGone: the host no longer has the message to go back to (an
// earlier try went back but its answer was lost, or the agent is in another
// session). Asking again can only fail again, so the edit ends.
func hdcMessageGone(err error) bool {
	var re *herdr.RewindError
	return errors.As(err, &re) && re.Code == "message_not_found"
}

func hdcEditDone(d *hdcDraft) {
	d.edit, d.editSaved, d.editAtts, d.editCites, d.editQuote = "", "", nil, nil, nil
}

// hdcSendEdit sends the box's changed message in place of the one Edit
// took: the conversation goes back to before it first.
func (a *App) hdcSendEdit(ps *hdcPaneSt, d *hdcDraft, msg string, onSent func(string)) {
	if d.sending {
		a.showToast(i18n.T("herdr.dock.stillSending", "The last message is still being sent. Send this one when it's through."))
		return
	}
	d.interrupt = false
	text, atts := d.text, d.atts
	d.text, d.atts, d.caret = "", nil, 0
	a.hdcResend(ps, d, d.edit, msg, "", func(_ string, rewound bool, err error) {
		if err != nil {
			gone := hdcMessageGone(err)
			if d.text == "" && len(d.atts) == 0 {
				d.text, d.atts, d.caret = text, atts, utf8.RuneCountInString(text)
				if gone && strings.TrimSpace(d.editSaved) != "" {
					d.text = strings.TrimRight(text, "\n") + "\n\n" + d.editSaved
				}
			}
			d.err = err.Error()
			if gone {
				d.err = i18n.T("herdr.rewind.editGone", "The message you were changing isn't in the chat any more. Send again to send this as a new message.")
			}
			if rewound || gone {
				// The old message is gone; this one is only in the box now.
				hdcEditDone(d)
			}
			return
		}
		saved, savedAtts, cites, quote := d.editSaved, d.editAtts, d.editCites, d.editQuote
		hdcEditDone(d)
		onSent(msg)
		// What was being typed before the edit comes back.
		if d.text == "" && len(d.atts) == 0 {
			d.text, d.atts, d.caret = saved, savedAtts, utf8.RuneCountInString(saved)
			if len(d.cites) == 0 && d.quote == nil {
				d.cites, d.quote = cites, quote
			}
		}
	})
}

// hdcResend rewinds the conversation to before msgID (stopping the agent
// first if it works) and sends text, or the message as the host has it
// (fallback, when it has none), to the agent once it is back. done gets
// what it sent, whether the conversation went back, and the error. The
// message shows as sent, and what followed it is gone, from the press on
// (herdr/chat_redo.go); all of it is back when the conversation didn't go.
func (a *App) hdcResend(ps *hdcPaneSt, d *hdcDraft, msgID, text, fallback string, done func(sent string, rewound bool, err error)) {
	if ps.sel == nil || ps.sel.Backend == nil || msgID == "" {
		return
	}
	d.sending, d.err = true, ""
	b, pane := ps.sel.Backend, ps.sel.Pane.ID
	stop := ps.sel.Pane.AgentStatus == "working"
	store, pending := a.hdcStoreOf(ps), ""
	if store != nil {
		shown := text
		if shown == "" {
			shown = fallback
		}
		pending = store.Redo(msgID, shown)
		ps.following, ps.wheelLeft = true, false
	}
	go func() {
		// Reopening the agent on the cut session can take a while.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute+herdr.ResendWait)
		res, err := b.RewindForResend(ctx, pane, msgID, stop)
		cancel()
		a.update(func() {
			msg := text
			if msg == "" {
				msg = res.Text
			}
			if msg == "" {
				msg = fallback
			}
			if err != nil {
				d.sending = false
				if store != nil {
					store.Unsend(pending)
				}
				done(msg, false, err)
				return
			}
			if store != nil {
				store.RedoBack(pending, msg)
			}
			if strings.TrimSpace(msg) == "" {
				d.sending = false
				if store != nil {
					store.Unsend(pending)
				}
				done(msg, true, nil)
				return
			}
			a.hdcPromptShown(ps, store, pending, msg, false, (*herdr.ChatBackend).PromptWhenReady, func(err error) {
				d.sending = false
				done(msg, true, err)
			})
		})
	}()
}

// hdcEditBanner is Alma's Edit strip over the box while a sent message is
// being changed: × (or Esc) leaves it.
func (a *App) hdcEditBanner(c *ui.Context, p *theme.Palette, d *hdcDraft) {
	if d.edit == "" {
		return
	}
	ui.Row(c.Key("hdc-edit")).FillWidth().Padding(6.5, 9.75).Radius(8.125).Border(1, p.Border.Alpha(.5)).Background(p.Muted.Alpha(.3)).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, msgIcPencil).Size(13, 13).TextColor(p.Foreground)
			ui.Text(c, i18n.T("chat.editMode", "Edit")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
		})
		x := ghostIcon{w: 19.5, radius: 9.75, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted, disabled: d.sending}
		if x.build(c.Key("hdc-edit-x"), p, luX, i18n.T("common.cancel", "Cancel")).Clicked() && !d.sending {
			hdcCancelEdit(d)
		}
	})
}
