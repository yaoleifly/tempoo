package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// 95ca25c0 Telegram-style replies: useMessageReplyMenu.tsx (the
// right-click menu and the jump flash) and MessageReply.tsx (the quote
// and the composer strip).

const (
	n3aMenuW    = 180 // MENU_WIDTH
	n3aMenuH    = 84  // MENU_HEIGHT
	n3aMenuEdge = 12  // EDGE
	n3aMenuRowH = 29.25
)

// n3aMenu is the open right-click menu: where (window DIPs), which way it
// pops, and what closes it (the row moved: a scroll; the window resized).
type n3aMenu struct {
	thread, id string
	left, top  float32
	up         bool
	entering   bool
	rowY       float32
	ww, wh     float32
}

// n3aFlash is flashMessageRow: waiting for the row to settle on screen,
// then reply-target-flash from start.
type n3aFlash struct {
	thread, id string
	deadline   time.Time
	lastY      float32
	haveY      bool
	start      time.Time
	cite       *msgCite // a cite's jump (ct_cite.go): a short pulse, the passage marked
	impactOnly bool     // turn-rail / turn-nav landing: crisp 2-frame monochrome impact rim only
}

type n3aMenuKey struct{}

// n3aRow is the per-row hook in chatList: the flash, the right-click menu
// (onContextMenu on the card's root) and the menu itself.
func (a *App) n3aRow(c *ui.Context, p *theme.Palette, ts *threadState, row ui.Element, msgs []api.Message, i int, streaming bool) {
	m := &msgs[i]
	s := a.n3aS()
	ctKeepFocus(row) // ct_cite.go: a cite's jump may have focused the row
	a.n3aFlashRow(c, p, ts, row, m.ID)
	if msgMetaBool(m, "isCompactionSummary") || msgMetaBool(m, "isCompactionIndicator") || recoveryInjected(m) {
		return
	}
	id, threadID := m.ID, ts.id
	// The handler runs between frames: what it needs of this one, now.
	rb := row.Bounds()
	ww, wh := c.Size()
	row.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputPointerDown || ev.Button != 1 {
			return false
		}
		return a.n3aOpenMenu(c, ts, rb, ww, wh, id, streaming, ev)
	})
	if mn := s.menu; mn != nil && mn.thread == threadID && mn.id == id {
		a.n3aMenuDraw(c, p, ts, row, m)
	}
}

// n3aOpenMenu opens the menu at the pointer unless the press keeps the
// platform's (a link, a text input, a selection) or the row can't be
// replied to (streaming, being edited or deleted, optimistic).
func (a *App) n3aOpenMenu(c *ui.Context, ts *threadState, rb ui.Rect, ww, wh float32, id string, streaming bool, ev ui.InputEvent) bool {
	if streaming || ts.data == nil || a.msgEditing(ts.id) == id || a.mp.smoke[id] != nil {
		return false
	}
	idx := indexOf(ts.data.Messages, id)
	if idx < 0 {
		return false
	}
	m := &ts.data.Messages[idx]
	if n3aBuildReplyTo(ts.id, m, "") == nil {
		return false
	}
	if link, own := c.PointerMenu(); link != "" || own {
		return false
	}
	if sel, ok := c.TextSelection(); ok {
		var b strings.Builder
		for _, pt := range sel.Parts {
			r := []rune(pt.Text)
			b.WriteString(string(r[min(pt.Start, len(r)):min(pt.End, len(r))]))
		}
		if strings.TrimSpace(b.String()) != "" {
			return false
		}
	}
	x, y := rb.X+ev.X, rb.Y+ev.Y
	left := max(n3aMenuEdge, min(x, ww-n3aMenuW-n3aMenuEdge))
	below := y + 6
	up := below+n3aMenuH+n3aMenuEdge > wh
	top := below
	if up {
		top = max(n3aMenuEdge, y-n3aMenuH-6)
	}
	a.n3aS().menu = &n3aMenu{thread: ts.id, id: id, left: left, top: top, up: up, entering: true, rowY: rb.Y, ww: ww, wh: wh}
	a.msgMenu = "" // one menu at a time
	return true
}

// n3aMenuDraw is the menu portal: `message-menu fixed min-w-[180px]
// rounded-xl border bg-popover/95 p-1 backdrop-blur-xl shadow-md`, Reply
// then Copy (when there is text), h-9 rows.
func (a *App) n3aMenuDraw(c *ui.Context, p *theme.Palette, ts *threadState, row ui.Element, m *api.Message) {
	s := a.n3aS()
	mn := s.menu
	ww, wh := c.Size()
	if rb := row.Bounds(); rb.H > 0 && math.Abs(float64(rb.Y-mn.rowY)) >= .5 || ww != mn.ww || wh != mn.wh {
		s.menu = nil // window.scroll (capture) / resize close it
		return
	}
	closeMenu := func() { s.menu = nil }
	text := n3aPlainText(m)
	entering := mn.entering
	mn.entering = false
	dpr := c.DeviceScale()
	top := float32(math.Round(float64(mn.top*dpr))) / dpr
	left := float32(math.Round(float64(mn.left*dpr))) / dpr
	offset, oy := float32(msgMenuOffset), float32(0)
	if mn.up {
		offset, oy = -msgMenuOffset, 1
	}
	ui.Overlay(c, func() {
		panel := popShadow(ui.Column(c.Key("n3a-reply-menu")).Absolute().Left(left).Top(top).MinWidth(n3aMenuW).Padding(3.25).
			Radius(radiusXl).Border(1, p.Border).Background(p.Popover.Alpha(.95)).Clip(), p)
		if entering {
			panel.Jump(n3aMenuKey{}, 0)
		}
		u := panel.AnimateWith(n3aMenuKey{}, 1, msgMenuPop, func(t float32) float32 { return t })
		op, y, sc, blur := messageMenuReveal(u, offset)
		panel.TransformOrigin(.5, oy).Opacity(op).Scale(sc, sc).Translate(0, y)
		if blur > 0.05 {
			panel.Blur(blur)
		}
		panel.BackdropBlur(24)
		panel.Children(func() {
			fg := p.PopoverForeground
			if a.n3aMenuItem(c, p, "reply", n3aIcReply, i18n.T("chat.reply.action", "Reply"), fg).Margin(0, 0, 1.625, 0).Clicked() {
				closeMenu()
				if cur := indexOf(ts.data.Messages, m.ID); cur >= 0 {
					if rt := n3aBuildReplyTo(ts.id, &ts.data.Messages[cur], text); rt != nil {
						s.pending[ts.id] = rt
						s.focus[ts.id] = true
					}
				}
			}
			if strings.TrimSpace(text) != "" && a.n3aMenuItem(c, p, "copy", luCopy, i18n.T("common.copy", "Copy"), fg).Clicked() {
				closeMenu()
				c.WriteClipboard(text)
			}
		})
		if panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape) {
			closeMenu()
		}
	})
}

// n3aMenuItem is one `flex h-9 w-full items-center gap-2 rounded-md px-3`
// row, hover:bg-muted/50 with transition-colors.
func (a *App) n3aMenuItem(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string, fg ui.Color) ui.Element {
	b := ui.ButtonBase(c.Key(key)).FillWidth().Height(n3aMenuRowH).Radius(radiusMd).PaddingStart(9.75).PaddingEnd(9.75).
		Gap(6.5).AlignItems(ui.Center).Justify(ui.Start).Label(label)
	b.Transition(colorFade(hoverDuration))
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	return b.Children(func() {
		ui.Icon(c, icon).Size(11.375, 11.375).Shrink(0).TextColor(fg)
		ui.Text(c, label).FontSize(msgMenuFont).LineHeight(n3aMenuRowH / msgMenuFont).TextColor(fg).MaxLines(1).Grow(1).TextAlign(ui.Start)
	})
}

// ---- the jump flash ----

// n3aJump is the quote's click: scroll to the original and flash it.
func (a *App) n3aJump(c *ui.Context, ts *threadState, msgs []api.Message, id string) {
	idx := indexOf(msgs, id)
	if idx < 0 {
		return
	}
	a.czScrollToRow(ts, idx) // cz_jump.go: scrollToMessage
	a.n3aS().flash = &n3aFlash{thread: ts.id, id: id, deadline: c.Now().Add(2 * time.Second)}
}

// n3aFlashImpact arms a quiet monochrome 2-frame impact rim when a turn-rail
// or keyboard turn-nav jump settles on row id.
func (a *App) n3aFlashImpact(threadID, id string) {
	if threadID == "" || id == "" {
		return
	}
	a.n3aS().flash = &n3aFlash{
		thread:     threadID,
		id:         id,
		deadline:   time.Now().Add(2500 * time.Millisecond),
		impactOnly: true,
	}
}

// n3aFlashRow plays an impact frame followed by reply-target-flash on the row.
func (a *App) n3aFlashRow(c *ui.Context, p *theme.Palette, ts *threadState, row ui.Element, id string) {
	s := a.n3aS()
	f := s.flash
	if f == nil || f.thread != ts.id || f.id != id {
		return
	}
	now := c.Now()
	if f.start.IsZero() {
		if now.After(f.deadline) {
			s.flash = nil // the row never settled: give up quietly
			return
		}
		b := row.Bounds()
		_, wh := c.Size()
		on := b.H > 0 && b.Y+b.H > 0 && b.Y < wh
		if on && f.haveY && math.Abs(float64(b.Y-f.lastY)) < 1 {
			f.start = now
			a.uxCommitHaptic()
			if f.cite != nil {
				ctFocusSource(c, row) // ct_cite.go: screen readers follow the focus there
			}
		} else {
			f.lastY, f.haveY = b.Y, b.H > 0
			c.AnimationFrame()
			return
		}
	}
	t := now.Sub(f.start)
	if f.impactOnly {
		if !uxApplyImpactRim(c, p, row, t, 9.75) {
			s.flash = nil
		}
		return
	}
	if f.cite != nil {
		k, done := ctMarkLevel(t)
		if done {
			s.flash = nil
			return
		}
		if k > 0 {
			row.Background(p.Primary.Alpha(.08 * k)).Radius(9.75)
			if rim, _, ok := uxImpactCurve(t); ok {
				row.Border(1, p.Foreground.Alpha(rim))
			}
		}
		c.AnimationFrame()
		return
	}
	const total = 1600 * time.Millisecond
	if t >= 1700*time.Millisecond {
		s.flash = nil
		return
	}
	alpha := float32(.14)
	if hold := total * 35 / 100; t > hold {
		u := min(float32(t-hold)/float32(total-hold), 1)
		alpha = .14 * (1 - mpCSSEaseOut(u))
	}
	if alpha > 0 {
		row.Background(p.Primary.Alpha(alpha)).Radius(9.75)
	}
	// Impact frame: crisp 2-frame monochrome hairline border at landing.
	if rim, _, ok := uxImpactCurve(t); ok {
		row.Border(1, p.Foreground.Alpha(rim))
	}
	c.AnimationFrame()
}

// ---- the quote ----

// n3aReplyQuote is MessageReplyQuote above a reply's content: `mb-1 flex
// px-2`, end-aligned for the user's, start for the assistant's.
func (a *App) n3aReplyQuote(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message, m *api.Message) {
	rt := n3aMsgReplyTo(m)
	if rt == nil || len(ctUserCites(m)) > 0 { // cites show in the bubble (ct_cite.go)
		return
	}
	listed := indexOf(msgs, rt.MessageID) >= 0
	label := i18n.T("chat.reply.assistant", "Assistant")
	if rt.Role == "user" {
		label = i18n.T("chat.reply.you", "You")
	}
	body := rt.Excerpt
	if body == "" {
		body = i18n.T("chat.reply.noText", "Attachment or tool output")
	}
	wrap := ui.Row(c.Key("n3a-quote-"+m.ID)).Margin(0, 0, chatTight, 0).Padding(0, 0, 0, 6.5)
	if m.Role() == "user" {
		wrap.Justify(ui.End)
	} else {
		wrap.Justify(ui.Start)
	}
	// max-w-[min(80%,28rem)] of the row's content box.
	maxW := float32(364)
	if w := wrap.Bounds().W - 13; w > 0 {
		maxW = min(maxW, .8*w)
	}
	wrap.Children(func() {
		var frame ui.Element
		if listed {
			frame = ui.ButtonBase(c.Key("frame")).Label(label + ": " + body).Tooltip(i18n.T("chat.reply.jump", "Jump to original message"))
			frame.Transition(colorFade(hoverDuration))
		} else {
			frame = ui.Column(c.Key("frame")).Opacity(.8).Tooltip(i18n.T("chat.reply.unavailable", "Original message is no longer in this chat"))
		}
		frame.Row().AlignItems(ui.Stretch).Justify(ui.Start).Gap(6.5).Shrink(1).MinWidth(0).MaxWidth(maxW).
			Radius(radiusMd).Padding(4, 9.75, 4, 4)
		bg := p.Muted.Alpha(.4)
		if listed && frame.Hovered() {
			bg = p.Muted.Alpha(.7)
		}
		frame.Background(bg)
		frame.Children(func() {
			n3aAccentBar(c, p)
			ui.Column(c).AlignItems(ui.Start).Shrink(1).MinWidth(0).Children(func() {
				// Your own words need no name over them: the bar marks the
				// quote, and a lone 「你」 above it read oddly (Discord: Wakkana).
				if rt.Role != "user" {
					ui.Text(c, label).FontSize(11).LineHeight(1.5).FontWeight(500).TextColor(p.Primary).MaxLines(1).TextAlign(ui.Start)
				}
				ui.Text(c, body).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).TextAlign(ui.Start)
			})
		})
		if listed && frame.Clicked() {
			a.n3aJump(c, ts, msgs, rt.MessageID)
		}
	})
}

// n3aAccentBar is the quote's accent: a straight bar with round ends set
// inside the rounded frame. A border-left on the rounded box curved into a
// crescent at both corners.
func n3aAccentBar(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Width(2).Shrink(0).AlignSelf(ui.Stretch).Radius(1).Background(p.Primary.Alpha(.7))
}

// ---- the composer strip ----

// n3aReplyBar is ComposerReplyBar: `mx-2 mt-2 flex items-center gap-2
// rounded-md border-l-2 border-primary/70 bg-muted/40 py-1 pl-2 pr-1`.
func (a *App) n3aReplyBar(c *ui.Context, p *theme.Palette, key string) {
	s := a.n3aS()
	rt := s.pending[key]
	if rt == nil {
		return
	}
	if len(rt.allCites()) > 0 {
		if a.ux34DockBuilding() || ux34IsDraftKey(key) || ux34Of(key) != nil {
			a.ux34CiteBar(c, p, key, rt) // ux34_side_chat.go
			return
		}
		a.ctComposerBar(c, p, key, rt) // ct_cite.go
		return
	}
	name := i18n.T("chat.reply.assistant", "Assistant")
	if rt.Role == "user" {
		name = i18n.T("chat.reply.you", "You")
	}
	body := rt.Excerpt
	if body == "" {
		body = i18n.T("chat.reply.noText", "Attachment or tool output")
	}
	ui.Row(c.Key("n3a-reply-bar")).Margin(6.5, 6.5, 0, 6.5).Gap(6.5).AlignItems(ui.Center).Radius(radiusMd).
		Background(p.Muted.Alpha(.4)).Padding(4, 3.25, 4, 4).
		Children(func() {
			n3aAccentBar(c, p)
			ui.Icon(c, n3aIcReply).Size(11.375, 11.375).Shrink(0).TextColor(p.Primary)
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, i18n.T("chat.reply.replyingTo", "Replying to {{name}}", "name", name)).
					FontSize(11).LineHeight(1.5).FontWeight(500).TextColor(p.Primary).MaxLines(1).TextAlign(ui.Start)
				ui.Text(c, body).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).TextAlign(ui.Start)
			})
			cancel := i18n.T("chat.reply.cancel", "Cancel reply")
			btn := ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(.5)}
			if btn.build(c.Key("n3a-reply-cancel"), p, luX, cancel).Clicked() {
				delete(s.pending, key)
			}
		})
}

// n3aReplyEsc is the composer's Escape: it cancels the reply (the
// pickers, earlier in OnTextKey, take theirs first).
func (a *App) n3aReplyEsc(key string, k ui.TextKey) bool {
	s := a.n3aS()
	if k.Key != ui.KeyEscape || s.pending[key] == nil {
		return false
	}
	delete(s.pending, key)
	return true
}

// n3aComposerFocus records which composer has the keyboard focus.
func (a *App) n3aComposerFocus(key string, focused bool) {
	s := a.n3aS()
	if focused {
		s.focusKey = key
	} else if s.focusKey == key {
		s.focusKey = ""
	}
}

// n3aReplyEscape is the composer's onKeyDown Escape, which runs before
// the window's: with the focus in a composer making a reply, it cancels
// the reply. The window's Escape shortcut takes the key ahead of
// OnTextKey (n3aReplyEsc), so it asks here first.
func (a *App) n3aReplyEscape() bool {
	s := a.n3aS()
	if s.focusKey == "" || s.pending[s.focusKey] == nil {
		return false
	}
	delete(s.pending, s.focusKey)
	return true
}
