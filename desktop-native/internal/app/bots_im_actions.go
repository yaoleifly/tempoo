package app

// What a bubble of the IM stream (bots_im.go) does: a small toolbar beside
// it on hover — React, Reply, Copy, Read aloud on a bot's, and the chat
// list's More menu — Reply and Copy on a right click, the quote a reply
// carries at the bubble's top, and the reactions under it. Before, a bubble
// did nothing at all: no way to reply to one message, or to copy a reply
// without dragging over it.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// botIMActionBtn is the toolbar's button: 26px ghost icons, as a chat
// toolbar's but a size quieter beside a bubble.
const botIMActionBtn = 26

// botIMActions is the hover toolbar beside a bubble, bottom-aligned with it:
// shown while the pointer is over the row, or while its emoji picker or its
// More menu is open. It keeps its width while hidden, so the bubble never
// moves. A reply with other versions has its pager there all the time.
func (a *App) botIMActions(c *ui.Context, p *theme.Palette, ts *threadState, r *botIMRow, hovered bool) {
	m := r.msg
	bar := ui.Row(c.Key("im-acts")).Height(botIMActionBtn).Gap(3.25).AlignItems(ui.Center).AlignSelf(ui.End).Shrink(0)
	bar.Children(func() {
		if a.botIMRegenerates(ts.id, m) {
			a.versionNav(c, p, ts, m)
		}
		row := ui.Row(c.Key("im-hover")).Height(botIMActionBtn).Gap(1).AlignItems(ui.Center).Shrink(0)
		toolbarFade(row, hovered || a.n3aPickerOpen(m.ID) || a.msgMenu == m.ID)
		row.Children(func() {
			btn := ghostIcon{w: botIMActionBtn, radius: radiusMd, icon: 9.8, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(.5)}
			a.n3aReactButton(c, p, m, btn)      // n3a_reactions.go
			a.ux24ReplyButton(c, p, ts, m, btn) // ux24_reply.go
			a.botIMCopy(c, p, btn, m)
			if !r.s.self {
				a.msgReadAloud(c, p, btn, m) // messages_speak.go
			}
			// The chat list's own menu: copy as Markdown or plain text, branch,
			// trace or rollback, delete (Discord: Taichi94).
			more := btn.build(c, p, luEllipsis, i18n.T("chat.messageMenu.more", "More"))
			if more.Clicked() {
				a.msgMenu = m.ID
			}
			a.messageMenu(c, p, ts, m, more) // msgmenu.go
		})
	})
}

// botIMRegenerates reports whether a message of the stream takes Regenerate:
// a bot's reply in its own DM. In a room the next reply is whoever takes the
// floor, not the bot that wrote this one.
func (a *App) botIMRegenerates(threadID string, m *api.Message) bool {
	return m.Role() == "assistant" && a.botDMFor(threadID) != nil && !a.botDMChatView() // the chat view's toolbar has its own
}

// botIMRegenItem is the message menu's Regenerate in a bot's DM, whose
// toolbar has no button for it.
func (a *App) botIMRegenItem(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, fg, hover ui.Color, close func()) {
	if !a.botIMRegenerates(ts.id, m) || a.pickModel() == "" {
		return
	}
	if a.msgMenuItem(c, p, "regenerate", luRotateCcw, a1RegenLabel(false), fg, hover, true, nil).Clicked() {
		a.regenerate(ts.id, m.ID)
		close()
	}
}

// botIMCopy is the toolbar's Copy (w4CopyButton), without the blank lines
// a reply may end in; no button when there is no text.
func (a *App) botIMCopy(c *ui.Context, p *theme.Palette, btn ghostIcon, m *api.Message) {
	if !n3aHasText(m) {
		return
	}
	copied := a.copiedMsg == m.ID && c.Now().Before(a.copiedUntil)
	if copied {
		c.After(a.copiedUntil.Sub(c.Now()))
	}
	cb, icon := btn, luCopy
	cb.dur = 200 * time.Millisecond
	if copied {
		cb.fg, cb.hoverFg, cb.scale, icon = ui.Hex("#709476"), ui.Hex("#709476"), 1.1, luCheck
		if p.Dark {
			cb.fg, cb.hoverFg = ui.Hex("#9ac3a4"), ui.Hex("#9ac3a4")
		}
	}
	if cb.build(c, p, icon, i18n.T("chat.messageMenu.copy", "Copy")).Clicked() {
		c.WriteClipboard(strings.TrimSpace(n3aPlainText(m)))
		a.copiedMsg, a.copiedUntil = m.ID, c.Now().Add(1500*time.Millisecond)
	}
}

// botIMMenu is the bubble's right-click menu: Reply, then Copy — the
// selection's editing commands instead when words in the bubble are
// selected, so Copy copies what was picked.
func (a *App) botIMMenu(c *ui.Context, bubble ui.Element, ts *threadState, m *api.Message) {
	id := m.ID
	bubble.ContextMenu(func(mn *ui.Menu) {
		cur := indexOf(ts.data.Messages, id)
		if cur < 0 {
			mn.EditItems()
			return
		}
		msg := &ts.data.Messages[cur]
		if n3aBuildReplyTo(ts.id, msg, "") != nil && mn.Item(i18n.T("chat.reply.action", "Reply")).Chosen() {
			a.ux24Reply(ts, id)
		}
		if botIMSelected(c) {
			mn.Separator()
			mn.EditItems()
			return
		}
		if txt := strings.TrimSpace(n3aPlainText(msg)); txt != "" {
			if mn.Item(i18n.T("chat.messageMenu.copy", "Copy")).Chosen() {
				c.WriteClipboard(txt)
				a.copiedMsg, a.copiedUntil = id, c.Now().Add(1500*time.Millisecond)
			}
		}
	})
}

// botIMSelected reports whether the window holds a text selection with
// words in it.
func botIMSelected(c *ui.Context) bool {
	sel, ok := c.TextSelection()
	if !ok {
		return false
	}
	for _, pt := range sel.Parts {
		r := []rune(pt.Text)
		if strings.TrimSpace(string(r[min(pt.Start, len(r)):min(pt.End, len(r))])) != "" {
			return true
		}
	}
	return false
}

// botIMQuote is the message a reply points at, at the top of the reply's
// bubble: a bar, who wrote it and two lines of it. A click scrolls to it
// and flashes it, while it is still in the stream.
func (a *App) botIMQuote(c *ui.Context, p *theme.Palette, ts *threadState, r *botIMRow) {
	rt := n3aMsgReplyTo(r.msg)
	if rt == nil {
		return
	}
	name := i18n.T("chat.reply.you", "You")
	if rt.Role != "user" {
		name = a.botIMQuoteName(ts, rt.MessageID)
	}
	body := rt.Excerpt
	if body == "" {
		body = i18n.T("chat.reply.noText", "Attachment or tool output")
	}
	bar, who, txt, bg, hov := p.Primary.Alpha(.7), p.Primary, p.MutedForeground, p.Foreground.Alpha(.05), p.Foreground.Alpha(.09)
	listed := indexOf(ts.data.Messages, rt.MessageID) >= 0
	var frame ui.Element
	if listed {
		frame = ui.ButtonBase(c.Key("im-quote")).Label(name + ": " + body).Tooltip(i18n.T("chat.reply.jump", "Jump to original message"))
		frame.Transition(colorFade(hoverDuration))
	} else {
		frame = ui.Row(c.Key("im-quote")).Opacity(.8).Tooltip(i18n.T("chat.reply.unavailable", "Original message is no longer in this chat"))
	}
	// Part of the text it answers: closer to it than two blocks are.
	frame.Margin(0, 0, chatStep-chatBlock, 0)
	frame.Row().AlignItems(ui.Stretch).Justify(ui.Start).Gap(6.5).MinWidth(0).Radius(radiusMd).Padding(4, 9.75, 4, 4)
	if listed && frame.Hovered() {
		bg = hov
	}
	frame.Background(bg)
	frame.Children(func() {
		ui.Column(c).Width(2).Shrink(0).AlignSelf(ui.Stretch).Radius(1).Background(bar)
		ui.Column(c).AlignItems(ui.Start).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, name).FontSize(11).LineHeight(1.5).FontWeight(500).TextColor(who).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
			ui.Text(c, body).FontSize(textXs).LineHeight(lhXs).TextColor(txt).MaxLines(2).Ellipsis("…").TextAlign(ui.Start)
		})
	})
	if listed && frame.Clicked() {
		a.botIMJump(c, ts, rt.MessageID)
	}
}

// botIMQuoteName is who wrote the quoted message: a bot's name when the
// stream knows it, else "Assistant".
func (a *App) botIMQuoteName(ts *threadState, id string) string {
	if i := indexOf(ts.data.Messages, id); i >= 0 {
		if s := a.botIMSenderOf(ts, &ts.data.Messages[i]); s.name != "" {
			return s.name
		}
	}
	return i18n.T("chat.reply.assistant", "Assistant")
}

// botIMJump scrolls the stream to message id and flashes it, as a quote's
// click does in the chat list (n3aJump).
func (a *App) botIMJump(c *ui.Context, ts *threadState, id string) {
	rows := a.botIMRows(ts, a.y2VisibleMsgs(ts, ts.data.Messages))
	for i := range rows {
		if rows[i].msg.ID == id {
			a.botIMListState(ts.id).ScrollTo(i, ui.Center)
			a.n3aS().flash = &n3aFlash{thread: ts.id, id: id, deadline: c.Now().Add(2 * time.Second)}
			return
		}
	}
}
