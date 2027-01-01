package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ---- the user row (ChatMessageCard, isUser) ----

// msgUser is a user message: the attachments, the bubble, and the hover
// toolbar `mt-3 px-2 flex items-end justify-end` > `flex items-center
// gap-1`: the send time, Copy, Regenerate (when a reply follows, or the
// message ends the thread), Edit, the version pager and More.
func (a *App) msgUser(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message, i int, hovered bool) {
	m := &msgs[i]
	ui.Column(c).AlignItems(ui.End).Children(func() {
		// mz_user.go: one bubble, its parts in order (text as markdown
		// with chips, quote and notes; attachments below it).
		txt := a.mzUserBubble(c, p, ts, m)
		a.n3aReactionChips(c, p, m, true) // n3a_reactions.go
		// turnfold.go: the fold-all button after the toolbar, shown without
		// hover; the toolbar holds its place while the turn below folds.
		// Its last button's own padding hangs over, so that what it shows
		// ends where the bubble does.
		bar := a.w5ActRoot(c, turnFoldKey(m), ui.Row(c).Height(chatToolbar).Margin(chatTight, -6.5, 0, 0).Gap(3.25).AlignItems(ui.Center))
		bar.Children(func() {
			row := ui.Row(c).Height(iconBtn).Gap(3.25).AlignItems(ui.Center)
			toolbarFade(row, hovered || a.msgMenu == m.ID || a.mxMemOpen(m) || a.n3aPickerOpen(m.ID))
			row.Children(func() {
				at := m.CreatedAt
				if at == "" {
					at = m.Timestamp
				}
				if s := clockTime(at); s != "" {
					ui.Row(c).Height(iconBtn).Padding(0, 3.25).AlignItems(ui.Center).Tooltip(fxSentAtFull(at)).Children(func() { // fx_locale.go
						ui.MarkBlock(ui.Text(c, s).FontSize(11).LineHeight(1.4).FontFeatures("tnum").TextColor(p.MutedForeground).Unselectable(), true) // z6: a <span>, no capture candidate
					})
				}
				btn := ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5)}
				a.msgMemoryButton(c, p, m, btn) // after the time, as in Electron
				// n3a_reactions.go
				a.n3aReactButton(c, p, m, btn)
				a.ux24ReplyButton(c, p, ts, m, btn) // ux24_reply.go
				// mx_memory.go: reminder bubbles keep Copy
				txt := mxCopyText(m, txt)
				if strings.TrimSpace(txt) != "" {
					copied := a.copiedMsg == m.ID && c.Now().Before(a.copiedUntil)
					if copied {
						c.After(a.copiedUntil.Sub(c.Now()))
					}
					cb, icon := btn, luCopy
					cb.dur = 200 * time.Millisecond
					if copied {
						cb.fg, cb.scale, icon = ui.Hex("#709476"), 1.1, luCheck
						if p.Dark {
							cb.fg = ui.Hex("#9ac3a4")
						}
					}
					if cb.build(c, p, icon, i18n.T("chat.messageMenu.copy", "Copy")).Clicked() {
						c.WriteClipboard(txt)
						a.copiedMsg, a.copiedUntil = m.ID, c.Now().Add(1500*time.Millisecond)
					}
				}
				var next *api.Message
				if i+1 < len(msgs) && msgs[i+1].Role() == "assistant" {
					next = &msgs[i+1]
				}
				if next != nil || i == len(msgs)-1 {
					rb := btn
					rb.disabled = a.pickModel() == ""
					if rb.build(c, p, luRotateCcw, a1RegenLabel(rb.disabled)).Clicked() && !rb.disabled {
						if next != nil {
							a.regenerate(ts.id, next.ID)
						} else {
							a.msgRegenerateEnd(ts.id)
						}
					}
				}
				if btn.build(c, p, msgIcPencil, i18n.T("common.edit", "Edit")).Clicked() {
					a.msgStartEdit(ts.id, m)
				}
				more := btn.build(c, p, luEllipsis, i18n.T("chat.messageMenu.more", "More"))
				if more.Clicked() {
					a.msgMenu = m.ID
				}
				a.messageMenu(c, p, ts, m, more)
			})
			a.versionNav(c, p, ts, m) // outside the hover row, as under a reply (msgFooter)
			a.n1SteerStatusBadge(c, p, n1SteerDeliveryState(msgs, i, a.generating[ts.id]))
			a.turnFoldButton(c, p, ts, msgs, i, ghostIcon{w: iconBtn, radius: radiusXl, icon: 9.8, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.5)})
		})
	})
}

// n1SteerStatusBadge renders the restrained delivery indicator for a steering
// message (queued / delivered / dropped) without requiring hover.
func (a *App) n1SteerStatusBadge(c *ui.Context, p *theme.Palette, state string) {
	if state == "" {
		return
	}
	switch state {
	case "queued":
		ui.Row(c).Height(iconBtn).Padding(0, 3.25).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(5, 5).Radius(999).Background(p.MutedForeground.Alpha(.55))
			ui.MarkBlock(ui.Text(c, i18n.T("chat.steeringStatus.queued", "Received · waiting for model")).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.82)).Unselectable(), true)
		})
	case "delivered":
		ui.Row(c).Height(iconBtn).Padding(0, 3.25).Gap(3).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, luCheck).Size(9.5, 9.5).TextColor(p.MutedForeground.Alpha(.62))
			ui.MarkBlock(ui.Text(c, i18n.T("chat.steeringStatus.delivered", "Sent to model")).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.68)).Unselectable(), true)
		})
	case "dropped":
		col := ui.Hex("#b88a5a")
		if p.Dark {
			col = ui.Hex("#cba887")
		}
		ui.Row(c).Height(iconBtn).Padding(0, 3.25).Gap(3).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, luCircleAlert).Size(9.5, 9.5).TextColor(col.Alpha(.9))
			ui.MarkBlock(ui.Text(c, i18n.T("chat.steeringStatus.dropped", "Stopped · not sent to model")).FontSize(11).LineHeight(1.4).TextColor(col).Unselectable(), true)
		})
	}
}

// n1NotifyStoppedUnprocessedSteers alerts the user when Stop cut a turn that
// still had steering messages waiting in the queue, with a one-click action to
// send them to the model right away.
func (a *App) n1NotifyStoppedUnprocessedSteers(threadID string, count int) {
	if count <= 0 || threadID == "" {
		return
	}
	title := i18n.T("chat.steeringStatus.stoppedTitle", "Generation stopped")
	desc := msgPlural("chat.steeringStatus.stoppedUnprocessed",
		"1 steering message had not reached the model",
		"{{count}} steering messages had not reached the model",
		count)
	it := a.c2PushKeyedToast("steer-stopped:"+threadID, toastPlain, title, desc)
	it.left = 8 * time.Second
	it.c2Close = true
	it.action = i18n.T("chat.steeringStatus.sendNow", "Send to model")
	it.onAction = func() {
		a.w4Regenerate(threadID, "")
	}
}

// msgRegenerateEnd answers the thread's last user message again
// (retryFromConversationEnd: regenerate with no user message).
func (a *App) msgRegenerateEnd(threadID string) {
	sock := a.socket
	if sock == nil {
		return
	}
	if true { // w4_regen.go: composer selections + stop-then-retry
		a.w4Regenerate(threadID, "")
		return
	}
	payload := map[string]any{
		"threadId":            threadID,
		"tools":               []string{"__auto__"},
		"enabledMCPServerIds": []string{},
		"model":               a.pickModel(),
		"userMessage":         nil,
		"regenerate":          true,
		"fromQuickChat":       false,
	}
	go func() {
		if err := sock.Send(a.ctx, "generate_response", payload); err != nil {
			a.update(func() { a.showToast("Couldn't regenerate: " + err.Error()) })
		}
	}()
}

// ---- edit and resend (Chat.tsx handleEditRequest / editingTargetId) ----

// msgStartEdit moves a user message's text into the composer and marks it
// as the one the next send replaces.
func (a *App) msgStartEdit(threadID string, m *api.Message) {
	s := a.msgState()
	s.editThread, s.editID = threadID, m.ID
	a.draft[threadID] = messageText(m)
	a.w4EditStart(threadID, m)                 // w4_edit.go: the message's attachments too
	a.sxEditStart(threadID, a.draft[threadID]) // focus, caret at end, height (sx_composer.go)
}

// msgCancelEdit leaves edit mode and empties the composer.
func (a *App) msgCancelEdit() {
	s := a.msgState()
	if s.editThread != "" {
		a.draft[s.editThread] = ""
		a.w4EditCancel(s.editThread) // w4_edit.go: setAttachedFiles([])
		a.sxEditEnd(s.editThread)    // resetHeight (sx_composer.go)
	}
	s.editThread, s.editID = "", ""
}

// msgEditing reports the message being edited in thread, if any.
func (a *App) msgEditing(threadID string) string {
	s := a.msgState()
	if s.editID == "" || s.editThread != threadID {
		return ""
	}
	if ts := a.states[threadID]; ts == nil || ts.data == nil || indexOf(ts.data.Messages, s.editID) < 0 {
		s.editThread, s.editID = "", ""
		return ""
	}
	return s.editID
}

// msgResendEdit sends text as the edited message when the current thread
// is in edit mode: the bubble takes the new text at once (a live write),
// and generate_response replaces the message on the server
// (replaceMessageId), which branches the conversation from there. A failed
// send puts the old message back. It reports whether it handled the send.
func (a *App) msgResendEdit(text string) bool {
	threadID := a.current
	id := a.msgEditing(threadID)
	if id == "" || a.socket == nil {
		return false
	}
	s := a.msgState()
	s.editThread, s.editID = "", ""
	a.sxEditEnd(threadID) // resetHeight (sx_composer.go)
	ts := a.state(threadID)
	idx := indexOf(ts.data.Messages, id)
	orig := ts.data.Messages[idx].Clone()
	edited := orig.Clone()
	delete(edited.Metadata.Extra, "voice") // vc_voice.go: an edit sends the words alone
	parts := a.w4EditParts(threadID, text) // w4_edit.go: the composer's text + attachments
	edited.Message.Parts = parts
	now := time.Now().UTC().Format(time.RFC3339Nano)
	edited.Timestamp, edited.UpdatedAt = now, now
	rt := a.n3aReplyEdit(threadID, &orig, &edited) // n3a_state.go: the edit keeps or takes a reply
	a.writeLive(ts, edited)
	ts.lastError = ""
	redo := a.redoStart(threadID, id, true) // y2_retry.go: what followed it goes at once

	send := make([]api.Part, len(parts))
	copy(send, parts)
	// fa1_edit.go: the composer's selections
	payload := a.fa1EditPayload(threadID, id, text, send)
	n3aReplyPut(payload, rt) // n3a_state.go
	resend := a.ux34Sender(threadID, a.socket, "generate_response", payload) // ux34_side_agent.go
	go func() {
		err := resend()
		if err == nil {
			a.update(func() { a.redoSent(threadID, redo) })
		} else {
			a.update(func() {
				a.redoFailed(threadID, redo)
				if ts := a.states[threadID]; ts != nil && ts.data != nil && indexOf(ts.data.Messages, id) >= 0 {
					a.writeLive(ts, orig)
				}
				a.sendFailedToast(err)
			})
		}
	}()
	return true
}

// msgEditBanner is the edit mode indicator over the composer: `mb-2 flex
// items-center justify-between rounded-lg border border-border/50
// bg-muted/30 px-3 py-2`, a pencil and "Edit", and an X that leaves.
func (a *App) msgEditBanner(c *ui.Context, p *theme.Palette, ts *threadState) {
	if a.msgEditing(ts.id) == "" {
		return
	}
	ui.Row(c).Margin(0, 0, 6.5, 0).Padding(6.5, 9.75).Radius(8.125).Border(1, p.Border.Alpha(.5)).Background(p.Muted.Alpha(.3)).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, msgIcPencil).Size(13, 13).TextColor(p.Foreground)
			ui.Text(c, i18n.T("chat.editMode", "Edit")).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
		})
		x := ghostIcon{w: 19.5, radius: 9.75, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted}
		if x.build(c, p, luX, i18n.T("common.cancel", "Cancel")).Clicked() {
			a.msgCancelEdit()
		}
	})
}

// ---- quick reply suggestions (Chat.tsx quickReplySuggestions) ----

// msgSuggestionList is the last assistant message's metadata.suggestions,
// none while the thread generates.
func (a *App) msgSuggestionList(ts *threadState) []string {
	if ts.data == nil || a.generating[ts.id] {
		return nil
	}
	msgs := a.shownMsgs(ts)
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role() == "assistant" {
			var out []string
			msgMeta(&msgs[i], "suggestions", &out)
			return out
		}
	}
	return nil
}

// msgSuggestions is the chip row over the composer (`mb-2` > Suggestions
// `py-1`, chips gap-2) without the one the box shows, hidden in edit mode or when
// chat.autoSuggestions.enabled is off. A chip sends its text.
func (a *App) msgSuggestions(c *ui.Context, p *theme.Palette, ts *threadState) {
	if a.msgEditing(ts.id) != "" {
		return
	}
	if v, ok := a.settingAt("chat.autoSuggestions.enabled").(bool); ok && !v {
		return
	}
	list := a.msgSuggestionList(ts)
	if a.sgFirst(ts.id) != "" {
		list = list[1:] // the empty box shows it (ux_sg_ghost.go)
	}
	if len(list) == 0 {
		return
	}
	ui.ScrollHorizontal(c).Margin(0, 0, 6.5, 0).Children(func() {
		ui.Row(c).Padding(3.25, 0).Gap(6.5).AlignItems(ui.Center).Children(func() {
			for i, sg := range list {
				c.Key(i)
				a.msgSuggestionChip(c, p, sg)
			}
		})
	})
}

// msgSuggestionChip is Suggestion: `rounded-full px-4 py-1.5 text-sm
// font-medium bg-muted/50 text-foreground/80 border border-border/40`,
// hover:bg-muted text-foreground border-border/60 shadow-sm, over 200ms
// ease-out; its text is Markdown limited to strong, em and code.
func (a *App) msgSuggestionChip(c *ui.Context, p *theme.Palette, text string) {
	b := ui.ButtonBase(c).Label(msgPlainInline(text)).Padding(4.875, 13).Radius(999).AlignItems(ui.Center).Justify(ui.Center)
	hov := b.Hovered()
	d := 200 * time.Millisecond
	bg, border, fg := p.Muted.Alpha(.5), p.Border.Alpha(.4), p.Foreground.Alpha(.8)
	if hov {
		bg, border, fg = p.Muted, p.Border.Alpha(.6), p.Foreground
		b.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, .1))
	}
	b.Transition(colorFade(d))
	fg = fadeColor(b, fgKey{}, fg, d)
	b.Background(bg).Border(1, border)
	if b.Clicked() && !a.generating[a.current] {
		a.send(text) // w4: the raw suggestion, Markdown included (suggestion.tsx)
	}
	b.Children(func() {
		var spans []ui.Span
		for _, r := range msgInlineRuns(text) {
			sp := ui.Span{Text: r.text, Size: textSm, Weight: 500, Color: fg}
			// code's px-1: room either side that its background fills.
			pad := ui.Span{Text: "\uFFFC", ObjectWidth: 3.25, ObjectHeight: 1}
			switch {
			case r.code:
				sp.Font, sp.Size, sp.Weight, sp.Background, sp.Radius = a.uiCodeFont(), textXs, 400, p.Muted, 3.25
				spans = append(spans, pad, sp, pad)
				continue
			case r.strong:
				sp.Weight = 600
			}
			sp.Italic = r.em
			spans = append(spans, sp)
		}
		ui.RichText(c, spans...).FontSize(textSm).LineHeight(lhSm).NoWrap()
	})
}

type msgInlineRun struct {
	text             string
	strong, em, code bool
}

// msgInlineRuns splits **strong**, *em* / _em_ and `code` out of text,
// leaving any other Markdown as written.
func msgInlineRuns(s string) []msgInlineRun {
	var out []msgInlineRun
	var cur strings.Builder
	var strong, em bool
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, msgInlineRun{text: cur.String(), strong: strong, em: em})
			cur.Reset()
		}
	}
	for i := 0; i < len(s); {
		switch {
		case s[i] == '`':
			if j := strings.IndexByte(s[i+1:], '`'); j >= 0 {
				flush()
				out = append(out, msgInlineRun{text: s[i+1 : i+1+j], code: true})
				i += j + 2
				continue
			}
		case strings.HasPrefix(s[i:], "**"):
			if strong || strings.Contains(s[i+2:], "**") {
				flush()
				strong = !strong
				i += 2
				continue
			}
		case s[i] == '*' || s[i] == '_':
			if em || strings.IndexByte(s[i+1:], s[i]) >= 0 {
				flush()
				em = !em
				i++
				continue
			}
		}
		cur.WriteByte(s[i])
		i++
	}
	flush()
	return out
}

// msgPlainInline is the chip's text without its Markdown marks.
func msgPlainInline(s string) string {
	var b strings.Builder
	for _, r := range msgInlineRuns(s) {
		b.WriteString(r.text)
	}
	return b.String()
}

// msgAboveComposer is what Chat.tsx stacks over the composer, in its
// order: the edit mode banner, the quick reply suggestions, the pending
// AskUserQuestion cards.
func (a *App) msgAboveComposer(c *ui.Context, p *theme.Palette, ts *threadState) {
	a.msgEditBanner(c, p, ts)
	a.msgSuggestions(c, p, ts)
	a.msgQuestionCards(c, p, ts)
	a.msgMediaOverlay(c, p)
	a.msgDialogs(c, p)
	a.msgChromeOverlay(c, p, ts) // messages_chrome_ext.go
}
