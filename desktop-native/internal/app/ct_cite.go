package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Cite: Quote on a selection in a message puts that passage in the
// composer and on the next turn (after T3Code's quote card, 1a8ecc64b).
//
// It rides a reply: metadata.replyTo points at the source message with the
// passage as its excerpt, so the model reads it in front of the turn
// (replyContextText) and clients that know nothing of cites show it as an
// ordinary reply quote. metadata.cite adds what the card needs: the
// passage as selected and a little of the text either side of it. The
// server keeps metadata it does not know as it came.
//
// The card is an inset block in the bubble (and in the composer while
// pending): "…context" muted, the passage at full contrast on a soft chip,
// "context…" muted, two lines at most. A click scrolls to the source and
// marks the passage in it for a moment.

// msgCite is metadata.cite.
type msgCite struct {
	MessageID string `json:"messageId"`
	ThreadID  string `json:"threadId,omitempty"`
	Role      string `json:"role,omitempty"`
	Text      string `json:"text"`
	// Prefix and Suffix are the text before and after the passage in its
	// paragraph, whitespace collapsed, with "…" where they were cut.
	Prefix string `json:"prefix,omitempty"`
	Suffix string `json:"suffix,omitempty"`
	// Note is the user's reply to this passage alone, as a comment in
	// Codex is: typed under its card in the composer once two or more
	// passages are quoted, sent with it in metadata.cites, and shown
	// under its card in the bubble (Discord: 一个喷嚏是思念).
	Note string `json:"note,omitempty"`
}

// ctNoteMax is the runes of a note kept.
const ctNoteMax = 4000

// ctHasNotes reports whether any of cites carries a note.
func ctHasNotes(cites []*msgCite) bool {
	for _, ct := range cites {
		if strings.TrimSpace(ct.Note) != "" {
			return true
		}
	}
	return false
}

// ctTrimNotes trims each note as it goes out and caps it at ctNoteMax
// runes: the input keeps what was typed, the turn carries the reply.
func ctTrimNotes(cites []*msgCite) {
	for _, ct := range cites {
		if ct == nil {
			continue
		}
		ct.Note = strings.TrimSpace(ct.Note)
		if r := []rune(ct.Note); len(r) > ctNoteMax {
			ct.Note = string(r[:ctNoteMax])
		}
	}
}

// ctNotesText is the turn's text when the notes are all there is to it:
// each note numbered as its passage is, so a client that shows no cites
// still reads which reply goes with which quote.
func ctNotesText(cites []*msgCite) string {
	var lines []string
	for i, ct := range cites {
		if n := strings.TrimSpace(ct.Note); n != "" {
			lines = append(lines, strconv.Itoa(i+1)+". "+n)
		}
	}
	return strings.Join(lines, "\n")
}

// ctSendCites reports whether a turn sends metadata.cites: more than one
// passage, or one with a note.
func ctSendCites(cites []*msgCite) bool {
	return len(cites) > 1 || ctHasNotes(cites)
}

const (
	ctContextRunes = 40   // context kept either side of the passage
	ctTextMax      = 2000 // runes of the passage kept
)

var ctSpace = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

// ctFlat is s on one line, runs of whitespace as one space, with any stray
// object replacement characters (U+FFFC) removed.
func ctFlat(s string) string {
	s = ctSpace.Replace(s)
	var b strings.Builder
	sp := false
	for _, r := range s {
		if r == '\uFFFC' {
			continue
		}
		if unicode.IsSpace(r) {
			if !sp {
				b.WriteByte(' ')
			}
			sp = true
			continue
		}
		sp = false
		b.WriteRune(r)
	}
	return b.String()
}

// ctWordRune is a rune a cut must not split: letters and digits of the
// scripts that space their words (CJK text breaks anywhere).
func ctWordRune(r rune) bool {
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// ctPrefix is the last n runes or so of before, from a word's start.
func ctPrefix(before string, n int) string {
	r := []rune(ctFlat(before))
	if len(r) <= n {
		return strings.TrimLeft(string(r), " ")
	}
	cut := len(r) - n
	if ctWordRune(r[cut-1]) && ctWordRune(r[cut]) {
		for i := cut; i < len(r); i++ {
			if r[i] == ' ' {
				cut = i + 1
				break
			}
		}
	}
	s := strings.TrimLeft(string(r[cut:]), " ")
	if s == "" { // one long word (a path, a URL): cut it after all
		s = strings.TrimLeft(string(r[len(r)-n:]), " ")
	}
	if s == "" {
		return ""
	}
	return "…" + s
}

// ctSuffix is the first n runes or so of after, to a word's end.
func ctSuffix(after string, n int) string {
	r := []rune(ctFlat(after))
	if len(r) <= n {
		return strings.TrimRight(string(r), " ")
	}
	cut := n
	if ctWordRune(r[cut-1]) && ctWordRune(r[cut]) {
		for i := cut - 1; i > 0; i-- {
			if r[i] == ' ' {
				cut = i
				break
			}
		}
	}
	s := strings.TrimRight(string(r[:cut]), " ")
	if s == "" { // one long word: cut it after all
		s = strings.TrimRight(string(r[:n]), " ")
	}
	if s == "" {
		return ""
	}
	return s + "…"
}

// ctContext is the context of a selection: the text before it in its
// first paragraph and after it in its last.
func ctContext(parts []ui.SelectedText) (prefix, suffix string) {
	for len(parts) > 1 && parts[0].Start >= parts[0].End {
		parts = parts[1:]
	}
	for len(parts) > 1 && parts[len(parts)-1].Start >= parts[len(parts)-1].End {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 {
		return "", ""
	}
	first, last := parts[0], parts[len(parts)-1]
	fr, lr := []rune(first.Text), []rune(last.Text)
	s := min(max(first.Start, 0), len(fr))
	e := min(max(last.End, 0), len(lr))
	before := msgSelPartText(ui.SelectedText{ID: first.ID, Text: first.Text, Start: 0, End: s})
	after := msgSelPartText(ui.SelectedText{ID: last.ID, Text: last.Text, Start: e, End: len(lr)})
	return ctPrefix(before, ctContextRunes), ctSuffix(after, ctContextRunes)
}
// ctBuild is the reply a Quote of text (the selection's parts) in message
// id of thread ts makes, its cite on it; nil when the message can't be
// replied to.
func ctBuild(ts *threadState, id, text string, parts []ui.SelectedText) *n3aReplyTo {
	if ts == nil || ts.data == nil {
		return nil
	}
	idx := indexOf(ts.data.Messages, id)
	if idx < 0 {
		return nil
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\uFFFC", ""))
	if text == "" {
		return nil
	}
	rt := n3aBuildReplyTo(ts.id, &ts.data.Messages[idx], text)
	if rt == nil {
		return nil
	}
	if r := []rune(text); len(r) > ctTextMax {
		text = string(r[:ctTextMax-1]) + "…"
	}
	pre, suf := ctContext(parts)
	ct := &msgCite{MessageID: rt.MessageID, ThreadID: ts.id, Role: rt.Role, Text: text, Prefix: pre, Suffix: suf}
	rt.cite = ct
	rt.cites = []*msgCite{ct}
	return rt
}

func ctCleanCite(ct *msgCite) *msgCite {
	if ct == nil {
		return nil
	}
	ct.MessageID = strings.TrimSpace(ct.MessageID)
	ct.ThreadID = strings.TrimSpace(ct.ThreadID)
	ct.Text = strings.ReplaceAll(ct.Text, "\uFFFC", "")
	ct.Prefix = strings.ReplaceAll(ct.Prefix, "\uFFFC", "")
	ct.Suffix = strings.ReplaceAll(ct.Suffix, "\uFFFC", "")
	if ct.Role != "user" && ct.Role != "assistant" {
		ct.Role = ""
	}
	if ct.MessageID == "" || len(ct.MessageID) > 200 || strings.TrimSpace(ct.Text) == "" {
		return nil
	}
	ct.Note = strings.TrimSpace(ct.Note)
	if r := []rune(ct.Note); len(r) > ctNoteMax {
		ct.Note = string(r[:ctNoteMax])
	}
	return ct
}

// msgCiteOf is a row's metadata.cite, or nil (none, or not well formed).
func msgCiteOf(m *api.Message) *msgCite {
	raw, ok := m.Metadata.Extra["cite"]
	if !ok {
		return nil
	}
	var ct msgCite
	if json.Unmarshal(raw, &ct) != nil {
		return nil
	}
	return ctCleanCite(&ct)
}

// msgCitesOf is a row's metadata.cites (when present and non-empty), else a
// single-element slice from metadata.cite, or nil.
func msgCitesOf(m *api.Message) []*msgCite {
	if raw, ok := m.Metadata.Extra["cites"]; ok {
		var list []msgCite
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
			out := make([]*msgCite, 0, len(list))
			for i := range list {
				ct := list[i]
				if cleaned := ctCleanCite(&ct); cleaned != nil {
					out = append(out, cleaned)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	if ct := msgCiteOf(m); ct != nil {
		return []*msgCite{ct}
	}
	return nil
}

// ctUserCites are the cites a user row shows in its bubble.
func ctUserCites(m *api.Message) []*msgCite {
	if m.Role() != "user" {
		return nil
	}
	cites := msgCitesOf(m)
	if len(cites) == 0 {
		return nil
	}
	if len(cites) == 1 {
		if rt := n3aMsgReplyTo(m); rt != nil && rt.MessageID != cites[0].MessageID {
			return nil
		}
	}
	return cites
}

// ctUserCite is the first cite a user row shows in its bubble, or nil.
func ctUserCite(m *api.Message) *msgCite {
	if cites := ctUserCites(m); len(cites) > 0 {
		return cites[0]
	}
	return nil
}

// ctSpans is the card's text: context muted, the passage at full
// contrast on a chip.
func ctSpans(ct *msgCite, fg ui.Color, dark bool) []ui.Span {
	muted := fg.Alpha(.5)
	chip := fg.Alpha(.09)
	if dark {
		muted, chip = fg.Alpha(.5), fg.Alpha(.13)
	}
	var out []ui.Span
	if ct.Prefix != "" {
		out = append(out, ui.Span{Text: ct.Prefix, Color: muted})
	}
	out = append(out, ui.Span{Text: ctFlat(strings.TrimSpace(ct.Text)), Color: fg, Background: chip, Radius: 3.25, BackgroundPadding: 1})
	if ct.Suffix != "" {
		out = append(out, ui.Span{Text: ct.Suffix, Color: muted})
	}
	return out
}

// ctCardBg is the card's inset: a shade darker than what it sits on.
func ctCardBg(p *theme.Palette, hovered bool) ui.Color {
	a := float32(.055)
	if p.Dark {
		a = .22
	}
	if hovered {
		a *= 1.6
	}
	return ui.RGBA(0, 0, 0, a)
}

// ctCard draws a cite: an inset rounded block, the passage in its
// context, two lines at most. A click jumps to the source when it is
// listed; the element is returned for its caller's margins.
func (a *App) ctCard(c *ui.Context, p *theme.Palette, ts *threadState, key string, ct *msgCite, fg ui.Color) ui.Element {
	target := ts
	listed := target != nil && target.data != nil && indexOf(target.data.Messages, ct.MessageID) >= 0
	if !listed && ct.ThreadID != "" && (target == nil || ct.ThreadID != target.id) {
		if src := a.states[ct.ThreadID]; src != nil && src.data != nil && indexOf(src.data.Messages, ct.MessageID) >= 0 {
			target, listed = src, true
		}
	}
	card := ctCardView(c, p, key, ct, fg, listed, i18n.T("chat.reply.unavailable", "The original message is no longer in this conversation"))
	if listed && card.Clicked() {
		a.ctJump(c, target, ct)
	}
	return card
}

// ctCardView is the card itself, for Alma's chat and an agent's
// (hdc_cite.go): a button when listed (its Clicked jumps), else a block
// with tip, when there is one, as its tooltip.
func ctCardView(c *ui.Context, p *theme.Palette, key string, ct *msgCite, fg ui.Color, listed bool, tip string) ui.Element {
	var card ui.Element
	if listed {
		card = ui.ButtonBase(c.Key(key)).Label(i18n.T("chat.reply.quote", "Quote") + ": " + ctFlat(ct.Text)).
			Tooltip(i18n.T("chat.reply.jump", "Jump to the original message"))
	} else {
		card = ui.Column(c.Key(key))
		if tip != "" {
			card.Tooltip(tip)
		}
	}
	card.Column().FillWidth().AlignItems(ui.Start).Radius(8.125).Padding(4.875, 8.125).
		Background(ctCardBg(p, listed && card.Hovered())).Transition(colorFade(hoverDuration))
	card.Children(func() {
		ui.RichText(c, ctSpans(ct, fg, p.Dark)...).FontSize(textSm).LineHeight(lhSm).MaxLines(2).
			FillWidth().TextAlign(ui.Start)
	})
	return card
}

// ctComposerBar is the pending cite(s) above the composer's text: each card
// as it will read in the bubble, and a button that drops it individually.
func (a *App) ctComposerBar(c *ui.Context, p *theme.Palette, key string, rt *n3aReplyTo) {
	s := a.n3aS()
	var ts *threadState
	if key != "" {
		ts = a.states[key]
	}
	cites := rt.allCites()
	for i, ct := range cites {
		idx, item := i, ct
		rowKey := "ct-cite-item"
		cardKey := "ct-cite-pending"
		if idx > 0 {
			rowKey += "-" + strconv.Itoa(idx)
			cardKey += "-" + strconv.Itoa(idx)
		}
		ui.Column(c.Key(rowKey)).FillWidth().Children(func() {
			ctPendingBar(c, p, func() {
				a.ctCard(c, p, ts, cardKey, item, p.Foreground)
				if len(cites) > 1 {
					a.ctNoteInput(c, p, key, idx, item, len(cites))
				}
			}, func() {
				a.n3aDropCite(key, idx)
				s.focus[key] = true
			})
		})
	}
}

// ctNoteFocus is the note input of a composer to take the caret next, by
// composer key: Return in one note moves on to the next.
var ctNoteFocus = map[*App]map[string]int{}

// ctNoteInput is the reply to one quoted passage, under its card: once two
// or more passages are quoted each can be answered on its own, and the
// turn carries every passage with its reply. Return goes on to the next
// passage's, then to the composer.
func (a *App) ctNoteInput(c *ui.Context, p *theme.Palette, key string, idx int, ct *msgCite, n int) {
	ph := i18n.T("chat.reply.notePlaceholder", "Reply to this passage…")
	in := ui.TextInputBase(c.Key("ct-cite-note"), &ct.Note).FillWidth().Height(26).Margin(3.25, 0, 0, 0).
		Padding(0, 8.125).Radius(radiusMd).Border(1, p.Border.Alpha(.7)).
		FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
		Placeholder(ph).PlaceholderColor(p.MutedForeground.Alpha(.7)).Label(ph)
	if in.Focused() {
		in.BorderColor(p.Ring)
	}
	if m := ctNoteFocus[a]; m != nil {
		if want, ok := m[key]; ok && want == idx {
			delete(m, key)
			in.Focus()
		}
	}
	if in.Submitted() {
		if idx+1 < n {
			if ctNoteFocus[a] == nil {
				ctNoteFocus[a] = map[string]int{}
			}
			ctNoteFocus[a][key] = idx + 1
		} else {
			a.n3aS().focus[key] = true
		}
	}
}
// ctPendingBar lays a pending cite's card out beside the button that
// drops it (cancel).
func ctPendingBar(c *ui.Context, p *theme.Palette, card func(), cancel func()) {
	ui.Row(c.Key("ct-cite-bar")).Margin(6.5, 6.5, 0, 6.5).Gap(3.25).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(card)
		label := i18n.T("chat.reply.cancelQuote", "Remove quote")
		btn := ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: p.Muted.Alpha(.5)}
		if btn.build(c.Key("ct-cite-cancel"), p, luX, label).Margin(3.25, 0, 0, 0).Clicked() {
			cancel()
		}
	})
}

// ctJump scrolls to the cite's source and marks it: the row pulses and
// the passage lights up in it.
func (a *App) ctJump(c *ui.Context, ts *threadState, ct *msgCite) {
	msgs := a.y2VisibleMsgs(ts, ts.data.Messages)
	if indexOf(msgs, ct.MessageID) < 0 {
		return
	}
	a.n3aJump(c, ts, msgs, ct.MessageID)
	if f := a.n3aS().flash; f != nil {
		f.cite = ct
	}
}

// ctFocusSource moves the keyboard focus to the cited response once its
// jump lands (T3Code #37813): screen readers follow the focus, not the
// scroll. Someone already typing keeps the focus where it is.
func ctFocusSource(c *ui.Context, row ui.Element) {
	if !c.Typing() {
		row.Focusable().FocusRing(false).Focus()
	}
}

// ctKeepFocus keeps a response the focus was moved to able to hold it,
// with no ring: the jump's mark already shows where it is. Until then it
// is no stop of Tab's. FocusWithin, as Focused, would let it go while
// the window is behind another.
func ctKeepFocus(row ui.Element) {
	if row.FocusWithin() {
		row.Focusable().FocusRing(false)
	}
}

// The cite jump's mark: in fast (ease-out), held to be read, out fast.
const (
	ctMarkIn   = 160 * time.Millisecond
	ctMarkHold = 900 * time.Millisecond
	ctMarkOut  = 280 * time.Millisecond
)

// ctMarkLevel is the mark's strength at t into it, 0 to 1; done once it
// is over.
func ctMarkLevel(t time.Duration) (k float32, done bool) {
	switch {
	case t < 0:
		return 0, false
	case t < ctMarkIn:
		return a2PulseEase(float32(t) / float32(ctMarkIn)), false
	case t < ctMarkIn+ctMarkHold:
		return 1, false
	case t < ctMarkIn+ctMarkHold+ctMarkOut:
		return 1 - a2PulseEase(float32(t-ctMarkIn-ctMarkHold)/float32(ctMarkOut)), false
	}
	return 0, true
}

// ctMarkMD lights the cited passage up in message id's markdown while its
// jump's mark plays (unless find in thread holds the highlights).
func (a *App) ctMarkMD(c *ui.Context, p *theme.Palette, o *markdown.Options, id string) func() {
	f := a.n3aS().flash
	if f == nil || f.cite == nil || f.id != id || f.start.IsZero() || o.Highlight != nil {
		return func() {}
	}
	k, done := ctMarkLevel(c.Now().Sub(f.start))
	if done || k <= 0 {
		return func() {}
	}
	bg := ctMarkBg(p, k)
	lines := ctMarkLines(f.cite)
	pre := strings.TrimPrefix(f.cite.Prefix, "…")
	o.Highlight = func(_ *parser.Document, _ int, text string) []markdown.Highlight {
		return ctMarkRanges(text, lines, pre, bg)
	}
	return func() { o.Highlight = nil }
}

// ctMarkBg is the mark's colour at strength k.
func ctMarkBg(p *theme.Palette, k float32) ui.Color {
	if p.Dark {
		return p.Primary.Alpha(.3 * k)
	}
	return p.Primary.Alpha(.22 * k)
}

// ctItemMark is a list item's marker, which a passage over several items
// keeps and their paragraphs don't have.
var ctItemMark = lazyre.New(`^(?:\x{2022}|\d{1,9}[.)]) +`)

// ctMarkLines are the passage's lines, as the paragraphs it spans read.
func ctMarkLines(ct *msgCite) []string {
	var out []string
	for _, l := range strings.Split(ct.Text, "\n") {
		if l = strings.TrimSpace(ctFlat(l)); l != "" && l != "…" {
			l = strings.TrimSpace(ctItemMark.ReplaceAllString(l, ""))
			if l != "" && l != "…" {
				out = append(out, strings.TrimSuffix(l, "…"))
			}
		}
	}
	return out
}

// ctMarkRanges marks in text (one paragraph) the first of lines found in
// it, preferring the place after pre (the passage's context) when the
// line shows more than once.
func ctMarkRanges(text string, lines []string, pre string, bg ui.Color) []markdown.Highlight {
	flat := []rune(text)
	for _, l := range lines {
		lr := []rune(l)
		at := -1
		for i := 0; i+len(lr) <= len(flat); i++ {
			if string(flat[i:i+len(lr)]) != l {
				continue
			}
			if at < 0 {
				at = i
			}
			if pre != "" && strings.HasSuffix(ctFlat(string(flat[:i])), pre) {
				at = i
				break
			}
		}
		if at >= 0 {
			return []markdown.Highlight{{Start: at, End: at + len(lr), Background: bg}}
		}
	}
	return nil
}
