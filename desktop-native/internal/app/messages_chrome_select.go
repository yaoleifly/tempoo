package app

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	msgSelMin    = 1     // any selection that is not blank (MIN_SELECTION_CHARS was 3: a CJK word is one or two)
	msgSelMax    = 20000 // MAX_SELECTION_CHARS
	msgSelEdge   = 8     // EDGE_MARGIN (px, not rem)
	msgSelRaise  = 36    // the translating pill sits this far above the selection's top
	msgSelGap    = 6     // the pill's gap from the line the selection was let go on
	msgSelIcon   = 12    // lucide size={12}
	msgSelActMax = 3     // MAX_SELECTION_ACTIONS
)

var (
	msgIcLanguages          = lucide(`<path d="m5 8 6 6"></path><path d="m4 14 6-6 2-3"></path><path d="M2 5h12"></path><path d="M7 2h1"></path><path d="m22 22-5-10-5 10"></path><path d="M14 18h6"></path>`)
	msgIcMessageSquareQuote = lucide(`<path d="M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"></path><path d="M8 12a2 2 0 0 0 2-2V8H8"></path><path d="M14 12a2 2 0 0 0 2-2V8h-2"></path>`)
)

// msgSelToolbar is SelectionReferenceToolbar's state: the pill over a
// selection in a message, and the "Translating…" pill that takes its
// place while a translation is on its way.
type msgSelToolbar struct {
	open         bool
	sig          string // the selection the pill is for
	evaluated    string // the last selection looked at, and by which thread's pane
	dismissed    string // a selection a press outside closed the pill for
	text, msgID  string
	threadID     string
	rect         ui.Rect
	ax, ay       float32 // where it was let go: the pill's anchor, moved with rect
	translatable bool
	parts        []ui.SelectedText
	w, h         float32
	entered      bool
	free         bool                  // not in the message list (the dock's @ page)
	lists        map[string]msgSelList // each thread's message list, last frame

	busy         bool
	busyX, busyY float32
	busyW        float32
}

// msgSelList is a thread's message list: its box and its element.
type msgSelList struct {
	rect ui.Rect
	id   uint64
}

// msgTranslation is a passage translated in place: rune range start..end
// of paragraph para (as the paragraph renders it) reads as text.
type msgTranslation struct {
	msgID, para, norm string
	start, end        int
	text              string
}

// shown is the paragraph as it reads translated.
func (t *msgTranslation) shown() string {
	r := []rune(t.para)
	return string(r[:t.start]) + t.text + string(r[t.end:])
}

// msgSelNorm keeps the letters and digits of s, lower-cased: rendered
// paragraphs and the message's markdown agree on those.
func msgSelNorm(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func msgSelSig(s ui.TextSelection) string {
	var b strings.Builder
	fmt.Fprint(&b, s.Scope)
	for _, p := range s.Parts {
		fmt.Fprintf(&b, "|%d:%d-%d:%q", p.ID, p.Start, p.End, msgSelPartText(p))
	}
	return b.String()
}

// msgSelPartText is the selected runes of p, with the emoji and math a
// message draws as objects as their text (markdown.PartText), not U+FFFC.
func msgSelPartText(p ui.SelectedText) string {
	r := []rune(p.Text)
	a, b := min(max(p.Start, 0), len(r)), min(max(p.End, 0), len(r))
	if strings.ContainsRune(p.Text, '\uFFFC') {
		q := p
		q.Start, q.End = a, b
		return markdown.PartText(q)
	}
	return string(r[a:b])
}

// msgSelLines are the selected parts as a quote gives them: msgSelPartText,
// and the numbers and bullets of the list items the selection runs over,
// which stand outside their text (markdown.PartsText).
func msgSelLines(parts []ui.SelectedText) []string {
	ps := append([]ui.SelectedText(nil), parts...)
	for i := range ps {
		n := utf8.RuneCountInString(ps[i].Text)
		ps[i].Start, ps[i].End = min(max(ps[i].Start, 0), n), min(max(ps[i].End, 0), n)
	}
	return markdown.PartsText(ps)
}

// msgSelectionToolbar is SelectionReferenceToolbar over the chat: when a
// selection in a message is let go, a pill where it was let go offers to
// quote it, mention it, add it as a reference, translate it and the quick
// actions of chat.selectionActions. A triple click takes the line.
//
// Each pane of a split calls it with its own thread: a pane evaluates a
// selection for its own thread, and only the pane of the thread the pill
// is for draws it. The pill follows its selection as the list scrolls (a
// streaming reply's stick-to-bottom scrolls it every token), hidden while
// the selection is out of the list.
func (a *App) msgSelectionToolbar(c *ui.Context, p *theme.Palette, ts *threadState) {
	cs := a.msgChrome()
	st := &cs.sel
	sel, ok := c.TextSelection()
	sig := ""
	if ok {
		sig = msgSelSig(sel)
	}
	if st.open && sig != st.sig {
		st.open = false // the selection changed or went
	}
	if st.open && ts != nil && st.threadID == ts.id && msgSelMoved(sel.Rect, st.rect) {
		st.ax += sel.Rect.X - st.rect.X // scrolled: the pill goes with it
		st.ay += sel.Rect.Y - st.rect.Y
		st.rect = sel.Rect
	}
	if !ok {
		st.evaluated, st.dismissed = "", ""
	}
	tsID := ""
	if ts != nil {
		tsID = ts.id
	}
	if !st.open && ok && sel.Visible && !sel.Dragging && tsID != "" && st.evaluated != sig+"@"+tsID && sig != st.dismissed {
		switch {
		case a.tkOwnsSelection(sel):
			st.evaluated = sig + "@" + tsID // the file preview's own popup has it (tk_quote.go)
		case qsExpandClick(c, sel):
			st.dismissed = "" // a triple click: the line it is on, looked at next frame, even one dismissed before
		default:
			st.evaluated = sig + "@" + tsID
			l := st.lists[tsID].id
			a.msgSelEvaluate(st, sel, sig, ts, l == 0 || c.SelectionWithin(l))
		}
	}
	if st.open && st.threadID == tsID && ok && !sel.Visible && !sel.Dragging {
		// A press elsewhere (the list's empty space, the composer) took
		// the focus from the selection's text, which shows it no more:
		// the pill goes with it, and stays gone when the focus comes back.
		st.open, st.dismissed = false, sig
	}
	ww, wh := c.Size()
	if st.open && st.threadID == tsID && sel.Visible && (st.free || msgSelInList(st.rect, st.lists[tsID].rect)) {
		a.msgSelPill(c, p, st, ts, ww, wh)
	}
	if st.busy {
		ui.Overlay(c, func() {
			pill := tipShadow(ui.Row(c.Key("msg-sel-busy")).Absolute().Top(max(msgSelEdge, st.busyY-msgSelRaise)).Left(msgPillLeft(st.busyX, st.busyW, ww)).
				Gap(4.875).AlignItems(ui.Center).Padding(3.25, 6.5).Radius(radiusMd).Border(1, p.Border).Background(p.Popover), p).Role(ui.RoleStatus)
			if b := pill.LayoutBounds(); b.W > 0 {
				st.busyW = b.W
			} else {
				pill.Opacity(0)
				c.Invalidate()
			}
			pill.Children(func() {
				g5Spin(ui.Icon(c, luLoaderCircle).Size(msgSelIcon, msgSelIcon).TextColor(p.MutedForeground).Shrink(0))
				ui.Text(c, i18n.T("translate.busy", "Translating…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
			})
		})
	}
}

// msgSelInList: the selection is (partly) inside the message list's box,
// or no box was noted.
func msgSelInList(sel, list ui.Rect) bool {
	if list.W <= 0 || list.H <= 0 {
		return true
	}
	return sel.Y+max(sel.H, 1) > list.Y && sel.Y < list.Y+list.H
}

// msgSelNoteList records thread id's message list (mainpane.go).
func (a *App) msgSelNoteList(id string, list ui.Element) {
	st := &a.msgChrome().sel
	if st.lists == nil {
		st.lists = map[string]msgSelList{}
	}
	st.lists[id] = msgSelList{list.Bounds(), list.ID()}
}

// msgSelMoved: the selection's box moved, as the list scrolled.
func msgSelMoved(a, b ui.Rect) bool {
	d := func(x, y float32) bool { return x-y > .5 || y-x > .5 }
	return d(a.X, b.X) || d(a.Y, b.Y)
}

// msgPillLeft is pillLeft: the left edge centring a pill of width w over
// x, whole inside the window.
func msgPillLeft(x, w, ww float32) float32 {
	return max(msgSelEdge, min(x-w/2, ww-msgSelEdge-w))
}

// msgSelEvaluate is the toolbar's evaluate: the selection must be long
// enough and come from a message of the thread in view. inList is whether
// it is in the thread's list: text selected in a dialog over the chat (the
// update's notes) lies on a row, and is not of it.
func (a *App) msgSelEvaluate(st *msgSelToolbar, sel ui.TextSelection, sig string, ts *threadState, inList bool) {
	if ts == nil || ts.data == nil || sel.Rect.W <= 0 && sel.Rect.H <= 0 {
		return
	}
	if a.w5SelEvaluate(st, sel, sig, ts) { // w5_select.go: the dock's @ page
		return
	}
	if !inList {
		return
	}
	text := strings.TrimSpace(strings.Join(msgSelLines(sel.Parts), "\n"))
	if n := len([]rune(text)); n < msgSelMin || n > msgSelMax {
		return
	}
	msgID, inTranslation := "", false
	for _, p := range sel.Parts {
		for _, t := range a.msgChrome().trans {
			if p.Text == t.shown() {
				msgID, inTranslation = t.msgID, true
			}
		}
	}
	if msgID == "" {
		want := msgSelNorm(text)
		if want == "" {
			return
		}
		msgID = a.x1TxSelMessage(ts, sel, want) // x1_translate.go: the row the selection is in
		for i := range ts.data.Messages {
			if msgID != "" || want == "" {
				break
			}
			m := &ts.data.Messages[i]
			if strings.Contains(msgSelNorm(messageText(m)), want) {
				msgID = m.ID
				break
			}
		}
		if msgID == "" {
			// A link's text, a tool's output, reasoning, a formula: what a
			// row renders is not always in its text parts (messageText),
			// nor only letters, so the row it is in says.
			msgID = a.x1TxSelRow(ts, sel)
		}
	}
	if msgID == "" {
		return // findSelectionSource: not inside a message
	}
	ax, ay := msgSelAnchor(sel)
	*st = msgSelToolbar{open: true, sig: sig, evaluated: sig + "@" + ts.id, text: text, msgID: msgID, threadID: ts.id, rect: sel.Rect,
		ax: ax, ay: ay, parts: append([]ui.SelectedText(nil), sel.Parts...), w: st.w, h: st.h, lists: st.lists,
		translatable: !inTranslation && msgOffersTranslation(text, a.msgTranslateTarget()),
		busy:         st.busy, busyX: st.busyX, busyY: st.busyY, busyW: st.busyW}
}

// msgSelAnchor is where the selection was let go: the release pointer
// when it is by the selection, else the selection's end (a keyboard or
// double click's selection).
func msgSelAnchor(sel ui.TextSelection) (float32, float32) {
	r := sel.Rect
	x, y := sel.PointerX, sel.PointerY
	if (x != 0 || y != 0) && x >= r.X-24 && x <= r.X+r.W+24 && y >= r.Y-24 && y <= r.Y+r.H+24 {
		return x, y
	}
	return r.X + r.W, r.Y + r.H - 9
}

// msgSelQuote is the Quote button: the selection as a reply's quote, or,
// where the message cannot carry one (a bubble not yet saved, a tool's
// row), as a Markdown quote at the end of the draft. Either way the
// composer takes the caret.
func (a *App) msgSelQuote(ts *threadState, threadID, msgID, text string, parts []ui.SelectedText) {
	s := a.n3aS()
	if rt := ctBuild(ts, msgID, text, parts); rt != nil {
		a.n3aAddCite(threadID, rt)
	} else {
		a.draft[threadID] = hdcQuoteInto(a.draft[threadID], text)
	}
	s.focus[threadID] = true
}

// msgSelAction is a chat.selectionActions row.
type msgSelAction struct{ label, prompt string }

// msgSelectionActions is normalizeSelectionActions: well-formed rows,
// trimmed and capped, unique by label, three at most.
func (a *App) msgSelectionActions() []msgSelAction {
	raw, _ := a.settingAt("chat.selectionActions").([]any)
	if a.rc.parent != nil && a.rc.hostSelKnown {
		raw = a.rc.hostSelActions // a remote chat: its host's, as its Settings edits them (rc_settings.go)
	}
	var out []msgSelAction
	for _, it := range raw {
		m, _ := it.(map[string]any)
		label, ok1 := m["label"].(string)
		prompt, ok2 := m["prompt"].(string)
		if !ok1 || !ok2 {
			continue
		}
		label, prompt = msgTrimCut(label, 24), msgTrimCut(prompt, 500)
		dup := false
		for _, o := range out {
			dup = dup || o.label == label
		}
		if label == "" || prompt == "" || dup {
			continue
		}
		out = append(out, msgSelAction{label, prompt})
		if len(out) >= msgSelActMax {
			break
		}
	}
	return out
}

func msgTrimCut(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		r = r[:n]
	}
	return strings.TrimSpace(string(r))
}

// msgQuickAsk is quickAskMessage: the prompt, then the selection quoted.
func msgQuickAsk(prompt, sel string) string {
	lines := strings.Split(strings.TrimSpace(sel), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.TrimSpace(prompt) + "\n\n" + strings.Join(lines, "\n")
}

// msgSelPillPlace is where the pill of size w×h goes for a selection let
// go at (ax, ay): over the line it was let go on, centred on the pointer,
// below the line where the list's top (or the window's) leaves no room;
// whole inside the window. below says which.
func msgSelPillPlace(ax, ay, w, h, ww, wh float32, list ui.Rect) (left, top float32, below bool) {
	const half = 10 // half a line
	minTop := float32(msgSelEdge)
	if list.H > 0 {
		minTop = max(minTop, list.Y+msgSelEdge)
	}
	top = ay - half - msgSelGap - h
	if top < minTop {
		top, below = ay+half+msgSelGap, true
	}
	top = min(top, wh-msgSelEdge-h)
	return msgPillLeft(ax, w, ww), top, below
}

// msgSelPill is the toolbar: a rounded-md bordered popover pill of
// text-xs font-medium buttons, divide-x, by where the selection was let
// go. It grows in from that point; Escape or a press elsewhere dismisses it.
func (a *App) msgSelPill(c *ui.Context, p *theme.Palette, st *msgSelToolbar, ts *threadState, ww, wh float32) {
	actions := a.msgSelectionActions()
	list := st.lists[ts.id].rect
	if st.free {
		list = ui.Rect{}
	}
	left, top, below := msgSelPillPlace(st.ax, st.ay, st.w, st.h, ww, wh, list)
	done := func() {
		st.open, st.dismissed = false, st.sig
		c.ClearTextSelection()
	}
	ui.Overlay(c, func() {
		pill := tipShadow(ui.Row(c.Key("msg-sel-toolbar")).Absolute().Top(top).Left(left).AlignItems(ui.Stretch).
			Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Role(ui.RoleToolbar).KeepFocus(), p)
		pill.Wrap().MaxWidth(ww - 2*msgSelEdge) // flex-wrap, max-w calc(100vw - 2·EDGE)
		b := pill.LayoutBounds()
		if b.W > 0 {
			st.w, st.h = b.W, b.H // measured first, as useLayoutEffect measures
		}
		ox, oy := float32(.5), float32(1)
		if st.w > 0 {
			ox = min(max((st.ax-left)/st.w, 0), 1)
		}
		if below {
			oy = 0
		}
		qsGrowIn(c, pill, &st.entered, ox, oy, b.W > 0) // qs_select.go
		first := true
		button := func(key string, icon *ui.SVG, label string) bool {
			b := ui.ButtonBase(c.Key(key)).Padding(3.25, 6.5).Gap(4.875).AlignItems(ui.Center).Label(label).Transition(colorFade(hoverDuration))
			if !first {
				b.BorderWidth(0, 0, 0, 1).BorderColor(p.Border)
			}
			first = false
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				ui.Icon(c, icon).Size(msgSelIcon, msgSelIcon).Shrink(0).TextColor(p.PopoverForeground)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground).MaxLines(1)
			})
			return b.Clicked()
		}
		pill.Children(func() {
			// Copy, as the pill's first action (Discord: Sloan): Cmd+C and
			// the context menu copy too, but nothing on screen said so. The
			// selection stays, as after Cmd+C.
			if button("copy", luCopy, i18n.T("chat.messageMenu.copy", "Copy")) {
				c.WriteClipboard(st.text)
				st.open, st.dismissed = false, st.sig
			}
			if button("cite", tkQuoteIcon, i18n.T("chat.reply.quote", "Quote")) { // ct_cite.go
				threadID, msgID, text, parts := st.threadID, st.msgID, st.text, st.parts
				done()
				a.msgSelQuote(ts, threadID, msgID, text, parts)
			}
			if button("ref", luAtSign, i18n.T("references.actions.referenceSelection", "Mention selection")) {
				text, threadID, msgID := st.text, st.threadID, st.msgID
				done()
				if msgOpenSnippet != nil {
					msgOpenSnippet(a, text, threadID, msgID)
				} else {
					a.msgChrome().snip = msgSnippetDialog{open: true, pres: a.msgChrome().snip.pres, text: text, threadID: threadID, msgID: msgID, focus: true}
				}
			}
			if button("scratch", luPaperclip, i18n.T("references.scratch.add", "Add as reference")) {
				text, threadID := st.text, st.threadID
				done()
				a.msgScratchText(text, threadID)
			}
			if st.translatable && button("translate", msgIcLanguages, i18n.T("translate.action", "Translate")) {
				parts, msgID := st.parts, st.msgID
				st.busyX, st.busyY = st.rect.X+st.rect.W/2, r3SelTop(st.rect)
				done()
				a.msgTranslate(parts, msgID)
			}
			// ux34_side_chat.go: ask about the selection beside the thread
			// (Discord: Lifesign), not from inside a side chat.
			if st.threadID != "" && ux34Of(st.threadID) == nil && button("side-chat", piMessagesSquare, i18n.T("chat.sideChat.askSelection", "Ask in side chat")) {
				text, threadID, msgID, parts := st.text, st.threadID, st.msgID, st.parts
				done()
				a.ux34AskSelectionCite(ts, threadID, msgID, text, parts)
			}
			for i, act := range actions {
				if button(fmt.Sprintf("act-%d", i), msgIcMessageSquareQuote, act.label) {
					text, threadID := st.text, st.threadID
					done()
					a.msgQuickSend(threadID, msgQuickAsk(act.prompt, text))
				}
			}
		})
		if pill.PressedOutside() || pill.OverlayShortcut(0, ui.KeyEscape) {
			st.open, st.dismissed = false, st.sig
		}
	})
}

// msgQuickSend is the composer's pendingComposerSend: sent as is into an
// empty composer, else put under the draft.
func (a *App) msgQuickSend(threadID, text string) {
	if hd := a.hdQuoteDraft(); threadID == "" && hd != nil {
		a.hdQuoteAsk(hd, text) // a herdr chat: its pane's agent (hd_quote.go)
		return
	}
	if d := a.draft[threadID]; strings.TrimSpace(d) != "" {
		a.draft[threadID] = strings.TrimRight(d, " \t\r\n") + "\n" + text
		return
	}
	a.send(text)
}

// msgScratchText is 「加入参考」 for selected text.
func (a *App) msgScratchText(text, threadID string) {
	if hd := a.hdQuoteDraft(); threadID == "" && hd != nil {
		a.hdQuoteFile(hd, &tkQuote{content: text}) // herdr has no scratch references: it is a quote
		return
	}
	a.mxAddScratch("text", "", api.PjScratchPayload{Text: text}, threadID)
}

// msgInsertRef is makeReferenceInsert into thread threadID's composer.
func (a *App) msgInsertRef(threadID, label, uri string) {
	a.cmpRefInsertExternal(threadID, label, uri, true) // composer_refs.go
}

// msgTranslateTarget is translationTargetLanguage: general.translateTo,
// unless auto, else the UI language.
func (a *App) msgTranslateTarget() string {
	if s, _ := a.settingAt("general.translateTo").(string); s != "" && s != "auto" {
		return s
	}
	return i18n.Catalog()
}

// msgTranslate is translateRange: each selected paragraph part goes as a
// segment; the replies replace the parts where they stand.
func (a *App) msgTranslate(parts []ui.SelectedText, msgID string) {
	client, ctx := a.client, a.ctx
	if client == nil {
		return
	}
	var segs []string
	var keep []ui.SelectedText
	for _, p := range parts {
		if s := msgSelPartText(p); strings.TrimSpace(s) != "" {
			segs, keep = append(segs, s), append(keep, p)
		}
	}
	if len(segs) == 0 {
		return
	}
	st := &a.msgChrome().sel
	st.busy, st.busyW = true, 0
	target := msgTargetLanguageName(a.msgTranslateTarget())
	go func() {
		out, err := client.MsgTranslateSegments(ctx, segs, target)
		a.update(func() {
			st.busy = false
			if err == nil && len(out) != len(segs) {
				err = fmt.Errorf("%s", i18n.T("translate.failed", "Could not translate — try again."))
			}
			if err != nil {
				msg := msgErrText(err)
				if msg == "" {
					msg = i18n.T("translate.failed", "Could not translate — try again.")
				}
				a.showError(msg)
				return
			}
			for i, p := range keep {
				a.msgAddTranslation(msgID, p.Text, p.Start, p.End, out[i])
			}
		})
	}()
}

// msgAddTranslation records a translated range, replacing any of the same
// paragraph.
func (a *App) msgAddTranslation(msgID, para string, start, end int, text string) {
	cs := a.msgChrome()
	n := len([]rune(para))
	start, end = min(max(start, 0), n), min(max(end, 0), n)
	text = x1TxEdges(string([]rune(para)[start:end]), text) // x1_translate.go
	t := &msgTranslation{msgID: msgID, para: para, norm: msgSelNorm(para), start: start, end: end, text: text}
	out := cs.trans[:0]
	for _, o := range cs.trans {
		if o.norm != t.norm || o.msgID != t.msgID {
			out = append(out, o)
		}
	}
	cs.trans = append(out, t)
}

// ---- script detection (lib/inlineTranslation/language.ts) ----

type msgScriptRange struct {
	family string
	lo, hi rune
}

var msgScriptRanges = []msgScriptRange{
	{"kana", 0x3040, 0x30ff}, {"kana", 0x31f0, 0x31ff}, {"kana", 0xff66, 0xff9f},
	{"han", 0x3400, 0x4dbf}, {"han", 0x4e00, 0x9fff}, {"han", 0xf900, 0xfaff},
	{"ko", 0x1100, 0x11ff}, {"ko", 0x3130, 0x318f}, {"ko", 0xac00, 0xd7af},
	{"latin", 'A', 'Z'}, {"latin", 'a', 'z'}, {"latin", 0xc0, 0x24f},
	{"cyrillic", 0x400, 0x4ff},
	{"arabic", 0x600, 0x6ff}, {"arabic", 0x750, 0x77f},
	{"thai", 0xe00, 0xe7f},
	{"hebrew", 0x590, 0x5ff},
	{"greek", 0x370, 0x3ff},
	{"devanagari", 0x900, 0x97f},
}

// msgDetectScript is detectScriptFamily: the script most of the letters
// are in (CJK weighted 2.5), "ja" for kana with han, "none" when unclear.
func msgDetectScript(s string) string {
	counts := map[string]float64{}
	var order []string
	letters := 0.0
	for _, r := range s {
		for _, sr := range msgScriptRanges {
			if r < sr.lo || r > sr.hi {
				continue
			}
			w := 1.0
			if sr.family == "han" || sr.family == "kana" || sr.family == "ko" {
				w = 2.5
			}
			if _, ok := counts[sr.family]; !ok {
				order = append(order, sr.family)
			}
			counts[sr.family] += w
			letters += w
			break
		}
	}
	if letters < 2 {
		return "none"
	}
	if kana := counts["kana"]; kana > 0 && kana+counts["han"] >= letters/2 {
		return "ja"
	}
	best, bestN := "none", 0.0
	for _, f := range order {
		if f != "kana" && counts[f] > bestN {
			best, bestN = f, counts[f]
		}
	}
	if bestN*2 >= letters {
		return best
	}
	return "none"
}

// msgLangIs reports whether language tag l is one of codes, as the
// /^(a|b)\b/ tests read it.
func msgLangIs(l string, codes ...string) bool {
	for _, c := range codes {
		if strings.HasPrefix(l, c) {
			rest := l[len(c):]
			if rest == "" || !(unicode.IsLetter(rune(rest[0])) || unicode.IsDigit(rune(rest[0])) || rest[0] == '_') {
				return true
			}
		}
	}
	return false
}

// msgUIScript is uiScriptFamily.
func msgUIScript(lang string) string {
	l := strings.ToLower(lang)
	switch {
	case strings.HasPrefix(l, "zh"):
		return "han"
	case strings.HasPrefix(l, "ja"):
		return "ja"
	case strings.HasPrefix(l, "ko"):
		return "ko"
	case msgLangIs(l, "ru", "uk", "bg", "sr", "be", "mk", "kk"):
		return "cyrillic"
	case msgLangIs(l, "ar", "fa", "ur"):
		return "arabic"
	case strings.HasPrefix(l, "th"):
		return "thai"
	case strings.HasPrefix(l, "he"):
		return "hebrew"
	case strings.HasPrefix(l, "el"):
		return "greek"
	case msgLangIs(l, "hi", "mr", "ne"):
		return "devanagari"
	}
	return "latin"
}

// msgOffersTranslation is shouldOfferTranslation.
func msgOffersTranslation(text, lang string) bool {
	f := msgDetectScript(text)
	return f != "none" && f != msgUIScript(lang)
}

// msgTargetLanguageName is targetLanguageName.
func msgTargetLanguageName(lang string) string {
	l := strings.ToLower(lang)
	if l == "" {
		l = "en"
	}
	switch {
	case strings.HasPrefix(l, "zh-hant"), strings.HasPrefix(l, "zh-tw"), strings.HasPrefix(l, "zh-hk"), strings.HasPrefix(l, "zh-mo"):
		return "Traditional Chinese"
	case strings.HasPrefix(l, "zh"):
		return "Simplified Chinese"
	case strings.HasPrefix(l, "ja"):
		return "Japanese"
	case strings.HasPrefix(l, "ko"):
		return "Korean"
	}
	names := map[string]string{
		"en": "English", "fr": "French", "de": "German", "es": "Spanish", "pt": "Portuguese", "it": "Italian",
		"ru": "Russian", "ar": "Arabic", "th": "Thai", "vi": "Vietnamese", "id": "Indonesian", "tr": "Turkish",
		"pl": "Polish", "nl": "Dutch", "hi": "Hindi", "he": "Hebrew", "el": "Greek", "uk": "Ukrainian",
	}
	if n, ok := names[strings.SplitN(l, "-", 2)[0]]; ok {
		return n
	}
	return "English"
}

// msgErrText is err.message as the renderer shows it: the server's own
// message, without the client's status prefix.
func msgErrText(err error) string {
	var e *api.Error
	if errors.As(err, &e) && e.Message != "" {
		return e.Message
	}
	return err.Error()
}
