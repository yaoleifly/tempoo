package app

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The herdr chat's selection pill, after T3Code's AssistantSelectionToolbar:
// text selected in the conversation and let go offers Quote. A passage of
// the agent's reply goes over the composer as a cite card (hdc_cite.go);
// anything else goes in the composer as a Markdown quote, with the caret
// under it for the question about it. The pill is Alma's own chat's
// (msgSelPill).

// hdcQuoteSel is the pill's state.
type hdcQuoteSel struct {
	open                      bool
	sig, evaluated, dismissed string
	text                      string
	rect                      ui.Rect
	parts                     []ui.SelectedText
	w                         float32
}

// hdcQuoteInto is draft with sel quoted after it, and a blank line to type on.
func hdcQuoteInto(draft, sel string) string {
	lines := strings.Split(strings.TrimSpace(sel), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight("> "+l, " ")
	}
	q := strings.Join(lines, "\n") + "\n\n"
	if d := strings.TrimRight(draft, " \t\r\n"); d != "" {
		return d + "\n\n" + q
	}
	return q
}

// hdcQuoteBar watches the selection in the conversation, conv.
func (a *App) hdcQuoteBar(c *ui.Context, p *theme.Palette, s *hdcState, ps *hdcPaneSt, conv ui.Element) {
	st := &s.quote
	sel, ok := c.TextSelection()
	sig := ""
	if ok {
		sig = msgSelSig(sel)
	}
	if st.open && sig != st.sig {
		st.open = false
	}
	if st.open && msgSelMoved(sel.Rect, st.rect) {
		st.open, st.dismissed = false, sig // scrolled
	}
	if !ok {
		st.evaluated, st.dismissed = "", ""
	}
	if !st.open && ok && sel.Visible && !sel.Dragging && sig != st.evaluated && sig != st.dismissed {
		st.evaluated = sig
		var lines []string
		for _, pt := range sel.Parts {
			lines = append(lines, msgSelPartText(pt))
		}
		text := strings.TrimSpace(strings.Join(lines, "\n"))
		r, area := sel.Rect, conv.Bounds()
		in := c.SelectionWithin(conv.ID()) && r.X < area.X+area.W && r.X+r.W > area.X && r.Y < area.Y+area.H && r.Y+r.H > area.Y
		if n := utf8.RuneCountInString(text); in && n >= msgSelMin && n <= msgSelMax {
			*st = hdcQuoteSel{open: true, sig: sig, evaluated: sig, text: text, rect: r, w: st.w,
				parts: append([]ui.SelectedText(nil), sel.Parts...)}
		}
	}
	if !st.open {
		return
	}
	ww, _ := c.Size()
	top := max(msgSelEdge, r3SelTop(st.rect)-msgSelRaise)
	left := msgPillLeft(st.rect.X+st.rect.W/2, st.w, ww)
	ui.Overlay(c, func() {
		pill := tipShadow(ui.Row(c.Key("hdc-quote")).Absolute().Top(top).Left(left).AlignItems(ui.Stretch).
			Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Role(ui.RoleToolbar), p)
		if b := pill.LayoutBounds(); b.W > 0 {
			st.w = b.W
		} else {
			pill.Opacity(0) // measured first
			c.Invalidate()
		}
		label := i18n.T("herdr.chat.quote", "Quote")
		pill.Children(func() {
			b := ui.ButtonBase(c.Key("quote")).Padding(3.25, 6.5).Gap(4.875).AlignItems(ui.Center).Label(label).Transition(colorFade(hoverDuration))
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				ui.Icon(c, msgIcMessageSquareQuote).Size(msgSelIcon, msgSelIcon).Shrink(0).TextColor(p.PopoverForeground)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground).MaxLines(1)
			})
			if b.Clicked() {
				d := s.draft(ps.key)
				if cs := a.hdcCiteFromSel(ps, st.text, st.parts, st.rect); cs != nil {
					d.addCite(cs) // hdc_cite.go: a reply's passage, as a card under any before it
				} else {
					d.text = hdcQuoteInto(d.text, st.text)
					d.caret, d.focus = utf8.RuneCountInString(d.text), true
				}
				st.open, st.dismissed = false, st.sig
				c.ClearTextSelection()
			}
			// Beside the session, without a word to its agent
			// (ux34_side_agent.go).
			if parent := a.ux34ParentOf(ps.sel); parent != "" {
				ask := i18n.T("chat.sideChat.askSelection", "Ask in side chat")
				b := ui.ButtonBase(c.Key("side-chat")).Padding(3.25, 6.5).Gap(4.875).AlignItems(ui.Center).Label(ask).
					BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Transition(colorFade(hoverDuration))
				if b.Hovered() {
					b.Background(p.Muted)
				}
				b.Children(func() {
					ui.Icon(c, piMessagesSquare).Size(msgSelIcon, msgSelIcon).Shrink(0).TextColor(p.PopoverForeground)
					ui.Text(c, ask).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground).MaxLines(1)
				})
				if b.Clicked() {
					a.ux34AskSelectionCite(nil, parent, "", st.text, st.parts)
					st.open, st.dismissed = false, st.sig
					c.ClearTextSelection()
				}
			}
		})
		if pill.PressedOutside() {
			st.open, st.dismissed = false, st.sig
		}
	})
}
