package app

// The file quote: FilePreview's QuotePopup over a selection in the code
// view or the rendered Markdown, the composer's QuoteDisplay card above
// the form, and formatQuoteForSubmission on send (src/atoms/quote.ts).

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// tkQuote is FileQuote; start 0 is "no line".
type tkQuote struct {
	filePath, content string
	start, end        int
	diff              bool // content is diff lines, each led by +, - or a space (dq_diffquote.go)

	// the card's highlighted lines, for the scheme they were made in
	spans   [][]ui.Span
	dark    bool
	entered bool
}

// tkQuotePopup is SelectionPopup: what a let-go selection in the preview
// offers to quote.
type tkQuotePopup struct {
	open       bool
	sig        string // the selection it is for
	dismissed  string // a selection a press outside or an action closed it for
	text       string
	start, end int
	x, y       float32 // the pointer stand-in: the selection's end, window DIPs
	below      bool
	w, h       float32 // measured
	path       string
	code       bool
	diff       bool // a git diff's lines, removed ones among them (dq_diffquote.go)
	codeScope  uint64
	kind       string // the view drawn this frame: "code", "md" or "" ("diff": dq_diffquote.go)
	lastKind   string
	lastPath   string
	entered    bool
}

const tkPopupReach = 48 // POPUP_ABOVE_REACH

// tkQuoteLine records code line n's paragraph, so a selection's parts map
// back to lines (FilePreview's data-line).
func (a *App) tkQuoteLine(e ui.Element, n int) ui.Element {
	if a.tk.qLines == nil {
		a.tk.qLines = map[uint64]int{}
	}
	a.tk.qLines[e.ID()] = n
	a.czTxLine(e, n) // a translated line reverts on click (cz_quote.go)
	return e
}

// tkQuoteArea records the view the preview draws this frame: its
// scroll area (window DIPs) and, for code, the Selectable scope.
func (a *App) tkQuoteArea(kind string, area ui.Rect, scope uint64) {
	q := &a.tk.qPop
	q.kind = kind
	a.tk.qArea = area
	if kind == "code" {
		q.codeScope = scope
	}
}

// tkFileQuote runs after the preview drew: it opens the popup when a
// selection inside it is let go and draws it.
func (a *App) tkFileQuote(c *ui.Context, p *theme.Palette, s *artState) {
	q := &a.tk.qPop
	v := &s.files.view
	kind := q.kind
	q.kind = ""
	if kind != q.lastKind || v.path != q.lastPath {
		// content or filePath changed: the popup goes, as do stale lines
		q.open, q.lastKind, q.lastPath = false, kind, v.path
		a.tk.qLines = nil
	}
	if kind == "" || v.content == nil {
		q.open = false
		return
	}
	a.czTxPrune() // translated lines out of view read original (cz_quote.go)
	sel, ok := c.TextSelection()
	if !ok {
		if q.open && (a.czQuoteBusy() || a.x1QuoteHeld(c)) {
			a.tkQuotePopupView(c, p, s) // translating: it stays, spinning (cz_quote.go); a new press in the view: until its mouseup (x1_quote.go)
			return
		}
		q.open, q.dismissed = false, ""
		return
	}
	sig := msgSelSig(sel)
	if q.open && sig != q.sig && !(sel.Dragging && a.x1QuoteHeld(c)) { // x1_quote.go: a new drag keeps it until its mouseup
		q.open = false
	}
	if !q.open && !sel.Dragging && sig != q.dismissed && sig != q.sig {
		own := kind == "code" && sel.Scope == q.codeScope || kind == "md" && x1RectOverlap(sel.Rect, a.tk.qArea) > 0
		if own && qsExpandClick(c, sel) { // qs_select.go: a triple click takes the line
			q.dismissed, q.sig = "", "" // a new gesture: the line opens it even if dismissed before
			return
		}
		q.sig = sig
		a.tkQuoteEvaluate(sel, kind, v.path, v.content.Content)
	}
	if q.open {
		a.tkQuotePopupView(c, p, s)
	}
}

// tkOwnsSelection: sel is in the file preview drawn last frame, whose
// quote popup (tkFileQuote) answers it, not the chat's pill.
func (a *App) tkOwnsSelection(sel ui.TextSelection) bool {
	q := &a.tk.qPop
	switch q.lastKind {
	case "code":
		return sel.Scope == q.codeScope
	case "md":
		return x1RectOverlap(sel.Rect, a.tk.qArea) > 0 && sel.Rect.X >= a.tk.qArea.X-1
	case "diff":
		return a.dqOwns(sel) // the git panel's diff (dq_diffquote.go)
	}
	return false
}

// tkQuoteEvaluate is handleMouseUp: the code view takes whole lines, the
// Markdown the selected text located in the source.
func (a *App) tkQuoteEvaluate(sel ui.TextSelection, kind, path, content string) {
	q := &a.tk.qPop
	area := a.tk.qArea
	r := sel.Rect
	if r.W <= 0 && r.H <= 0 {
		return
	}
	// The selection's end stands for the pointer that let it go.
	ex, ey := r.X+r.W, r.Y+r.H-artCodeRow/2
	// A long line's selection runs past the clipped view: the pointer that
	// let it go was inside it, so the end is clamped to the view's edge.
	ex = min(ex, area.X+area.W)
	if px, py, ok := czQuotePointer(sel, area); ok {
		ex, ey = px, py // the mouseup's clientX/Y (cz_quote.go)
	}
	if ex < area.X || ex > area.X+area.W+8 || ey < area.Y || ey > area.Y+area.H {
		return
	}
	var text string
	start, end := 0, 0
	switch kind {
	case "code":
		if sel.Scope != q.codeScope {
			return
		}
		for _, pt := range sel.Parts {
			n, ok := a.tk.qLines[pt.ID]
			if !ok {
				continue
			}
			if start == 0 || n < start {
				start = n
			}
			end = max(end, n)
		}
		if start == 0 {
			return
		}
		lines := strings.Split(content, "\n")
		var out []string
		for n := start; n <= end && n-1 < len(lines); n++ {
			out = append(out, strings.TrimRight(lines[n-1], "\r"))
		}
		text = strings.TrimSpace(strings.Join(out, "\n"))
		ey -= 8 // y: mouseY - 8
	case "md":
		var parts []string
		for _, pt := range sel.Parts {
			parts = append(parts, msgSelPartText(pt))
		}
		text = strings.Join(parts, "\n")
		if strings.TrimSpace(text) == "" {
			return
		}
		start, end = tkLocateMarkdown(content, text)
	}
	if text == "" {
		return
	}
	*q = tkQuotePopup{open: true, sig: q.sig, text: text, start: start, end: end,
		x: ex, y: ey, below: ey-area.Y < tkPopupReach, w: q.w, h: q.h,
		path: path, code: kind == "code", codeScope: q.codeScope, lastKind: q.lastKind, lastPath: q.lastPath}
	a.czQuoteEvaluated(sel, q.sig, kind, path, text) // 「翻译」 (cz_quote.go)
}

var (
	tkMdLead  = lazyre.New(`^\s{0,3}(?:#{1,6}\s+|>\s?|(?:[-*+]|\d+[.)])\s+(?:\[[ xX]\]\s+)?)`)
	tkMdLink  = lazyre.New(`!?\[([^\]]*)\]\([^)]*\)`)
	tkMdMarks = lazyre.New("[*_`~]")
	tkSpaces  = lazyre.New(`\s+`)
)

// tkPlainMarkdownLine is plainMarkdownLine.
func tkPlainMarkdownLine(line string) string {
	line = tkMdLead.ReplaceAllString(line, "")
	line = tkMdLink.ReplaceAllString(line, "$1")
	line = tkMdMarks.ReplaceAllString(line, "")
	return strings.TrimSpace(tkSpaces.ReplaceAllString(line, " "))
}

// tkLocateMarkdown is locateMarkdownSelection: 1-based lines, 0 when the
// passage is not found.
func tkLocateMarkdown(source, selected string) (int, int) {
	var pieces []string
	for _, l := range strings.Split(selected, "\n") {
		if l = strings.TrimSpace(tkSpaces.ReplaceAllString(l, " ")); l != "" {
			pieces = append(pieces, l)
		}
	}
	if len(pieces) == 0 {
		return 0, 0
	}
	src := strings.Split(source, "\n")
	lines := make([]string, len(src))
	for i, l := range src {
		lines[i] = tkPlainMarkdownLine(l)
	}
	find := func(needle string, from int) int {
		for i := from; i < len(lines); i++ {
			if strings.Contains(lines[i], needle) {
				return i
			}
		}
		return -1
	}
	start := find(pieces[0], 0)
	if start == -1 {
		return 0, 0
	}
	end := start
	if len(pieces) > 1 {
		if e := find(pieces[len(pieces)-1], start); e != -1 {
			end = e
		}
	}
	return start + 1, end + 1
}

// tkQuotePopupView is QuotePopup: a rounded-md bordered popover row of
// text-xs font-medium buttons, divide-x, wrapping at the pane's width.
func (a *App) tkQuotePopupView(c *ui.Context, p *theme.Palette, s *artState) {
	q := &a.tk.qPop
	area := a.tk.qArea
	actions := a.msgSelectionActions()
	threadID := a.current
	done := func() {
		q.open, q.dismissed = false, q.sig
		c.ClearTextSelection()
	}
	capW := area.W - 16
	x := q.x - area.X
	shift := float32(0)
	if over := x + 8 + min(q.w, capW) - (area.W - 8); over > 0 {
		shift = -over
	}
	left := area.X + max(8, x+8+shift)
	// Over the line, by the row's height (cz_quote.go) or, wrapped in a
	// narrow pane, by all of it, so that its second row does not cover
	// the line it quotes.
	top := q.y - 8 - max(q.h, a.czQuoteHeight(q.h))
	below := q.below || top < area.Y
	if below {
		top = q.y + 20
	}
	ui.Overlay(c, func() {
		pop := tipShadow(ui.Row(c.Key("tk-quote-popup")).Absolute().Top(top).Left(left).Wrap().AlignItems(ui.Stretch).
			Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Role(ui.RoleToolbar), p)
		if capW > 0 {
			pop.MaxWidth(capW)
		}
		// fade-in zoom-in-95, grown from the pointer that let the
		// selection go (qs_select.go)
		b := pop.LayoutBounds()
		if b.W > 0 {
			q.w, q.h = b.W, b.H // measured first, as useLayoutEffect measures
		}
		ox, oy := float32(0), float32(1)
		if q.w > 0 {
			ox = min(max((q.x-left)/q.w, 0), 1)
		}
		if below {
			oy = 0
		}
		qsGrowIn(c, pop, &q.entered, ox, oy, b.W > 0)
		first := true
		button := func(key string, icon *ui.SVG, label string) bool {
			b := ui.ButtonBase(c.Key(key)).Padding(3.25, 6.5).Gap(4.875).AlignItems(ui.Center).Label(label).Transition(colorFade(hoverDuration))
			if !first {
				b.BorderWidth(0, 0, 0, 1).BorderColor(p.Border)
			} else {
				a.czQuoteRow(b)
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
		pop.Children(func() {
			// A herdr chat's dock: no Alma thread (threadID is ""), so
			// each lands in the pane's own composer (hd_quote.go); with
			// neither, there is nowhere to put them and they are not shown.
			hd := a.hdQuoteDraft()
			composer := threadID != "" || hd != nil
			if composer && button("quote", tkQuoteIcon, i18n.T("references.actions.quoteSelection", "Quote selection")) {
				fq := &tkQuote{filePath: q.path, content: q.text, start: q.start, end: q.end, diff: q.diff}
				done()
				if hd != nil {
					a.hdQuoteFile(hd, fq)
				} else {
					a.tkSetQuote(fq)
				}
			}
			if composer && button("scratch", luPaperclip, i18n.T("references.scratch.add", "Add as reference")) {
				text, path, start, end := q.text, q.path, q.start, q.end
				done()
				if hd != nil {
					a.hdQuoteRef(hd, path, start, end)
				} else {
					a.msgScratchText(text, threadID)
				}
			}
			a.czQuoteTranslateButton(c, p, q) // 「翻译」 (cz_quote.go)
			for i, act := range actions {
				if composer && button(fmt.Sprintf("act-%d", i), msgIcMessageSquareQuote, act.label) {
					msg := msgQuickAsk(act.prompt, q.text)
					if where := tkQuoteWhere(q.path, q.start, q.end); where != "" {
						msg += "\n\n— " + where
					}
					done()
					if hd != nil {
						a.hdQuoteAsk(hd, msg)
					} else {
						a.msgQuickSend(threadID, msg)
					}
				}
			}
			if q.start > 0 {
				l := "L" + strconv.Itoa(q.start)
				if q.end > 0 && q.end != q.start {
					l += "-" + strconv.Itoa(q.end)
				}
				ui.Row(c).Padding(0, 6.5).AlignItems(ui.Center).BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
					ui.Text(c, l).Font(theme.FontMono).FontSize(10 * .8125).LineHeight(1.4).TextColor(p.MutedForeground).NoWrap()
				})
			}
		})
		if pop.PressedOutside() && !a.x1QuotePressIn(pop, left, top, area) || pop.OverlayShortcut(0, ui.KeyEscape) { // x1_quote.go: only outside the scroll container
			q.open, q.dismissed = false, q.sig
		}
	})
}

// tkQuoteWhere is useFileSelectionActions' "path:start[-end]".
func tkQuoteWhere(path string, start, end int) string {
	if path == "" || start == 0 {
		return path
	}
	w := path + ":" + strconv.Itoa(start)
	if end > 0 && end != start {
		w += "-" + strconv.Itoa(end)
	}
	return w
}

// tkSetQuote sets the quote and focuses the composer (Chat's effect on
// fileQuote).
func (a *App) tkSetQuote(q *tkQuote) {
	if d := a.hdQuoteDraft(); d != nil && q != nil {
		a.hdQuoteFile(d, q) // a herdr chat: its pane's composer (hd_quote.go)
		return
	}
	a.tk.quote = q
	a.tk.quoteFocus = q != nil
}

// tkQuoteFocus reports, once, that the composer should take focus.
func (a *App) tkQuoteFocus() bool {
	f := a.tk.quoteFocus
	a.tk.quoteFocus = false
	return f
}

// tkFormatQuote is formatQuoteForSubmission.
func tkFormatQuote(q *tkQuote, userText string) string {
	start := q.start
	if start == 0 {
		start = 1
	}
	end := q.end
	if end == 0 {
		end = start
	}
	return "<quote><file_path>" + q.filePath + "</file_path><start_line>" + strconv.Itoa(start) +
		"</start_line><end_line>" + strconv.Itoa(end) + "</end_line><content>" + q.content + "</content></quote>" + userText
}

// tkQuoteSubmit applies the quote to a message about to be sent and
// clears it; text is the raw draft.
func (a *App) tkQuoteSubmit(text string) string {
	q := a.tk.quote
	if q == nil {
		return text
	}
	a.tk.quote = nil
	return tkFormatQuote(q, strings.TrimSpace(text))
}

// tkHasQuote: an empty draft still sends with a quote.
func (a *App) tkHasQuote() bool { return a.tk.quote != nil }

const tkQuoteMaxLines = 4

// tkQuoteCard is QuoteDisplay above the composer.
func (a *App) tkQuoteCard(c *ui.Context, p *theme.Palette) {
	if q := a.tk.quote; q != nil {
		a.tkQuoteCardOf(c, p, q, 6.5, func() { a.tk.quote = nil })
	}
}

// tkQuoteCardOf is q's card, gap over what comes under it; × calls remove.
// A herdr chat's composer shows its file quotes with it too (hd_quote.go).
func (a *App) tkQuoteCardOf(c *ui.Context, p *theme.Palette, q *tkQuote, gap float32, remove func()) {
	bg := p.Muted.Mix(p.Background, .2) // color-mix(muted 80%, background)
	if p.Dark {
		bg = p.Muted.Mix(p.Background, .7) // color-mix(muted 30%, background)
	}
	lines := strings.Split(q.content, "\n")
	var signs []string
	if q.diff { // a diff's lines: the sign in the gutter, the code highlighted without it
		signs = make([]string, len(lines))
		for i, l := range lines {
			if l != "" {
				signs[i], lines[i] = l[:1], l[1:]
			}
		}
	}
	if q.spans == nil || q.dark != p.Dark {
		q.spans, q.dark = tkQuoteSpans(q.filePath, strings.Join(lines, "\n"), p.Dark), p.Dark
	}
	startN := max(q.start, 1)
	shown := min(len(lines), tkQuoteMaxLines)
	numW := max(3, len(strconv.Itoa(startN+shown-1))+1)
	adv := tkMonoAdvance(9.75)
	// min-width in ch is border-box: pl-3 pr-3 sit inside it, and only a
	// number too wide for it grows the gutter.
	gutter := max((float32(numW)+1.5)*adv, float32(len(strconv.Itoa(startN+shown-1)))*adv+19.5)

	card := ui.Column(c.Key("tk-quote-card")).FillWidth().Margin(0, 0, gap, 0).Radius(8.125).
		Border(1, p.Border.Alpha(.6)).Background(bg).Clip()
	// animate-in slide-in-from-bottom-2 fade-in duration-200
	if !q.entered {
		q.entered = true
		card.Jump("in", 0)
	}
	in := card.AnimateWith("in", 1, 200*time.Millisecond, qsEaseOut) // qs_select.go
	card.Opacity(in)
	if !c.Preferences().ReduceMotion {
		card.Translate(0, 6.5*(1-in))
	}
	card.Children(func() {
		ui.Row(c).FillWidth().Padding(4.875, 9.75).Gap(6.5).AlignItems(ui.Center).
			Background(p.Muted.Alpha(.2)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.4)).Children(func() {
			ui.Icon(c, tkQuoteIcon).Size(11.375, 11.375).TextColor(p.Primary.Alpha(.7)).Shrink(0)
			ui.Text(c, i18n.T("common.quote", "Quote")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).
				TextColor(p.Foreground.Alpha(.8)).NoWrap()
			ui.Row(c).Margin(0, 0, 0, 0).Grow(1).Shrink(1).MinWidth(0).Justify(ui.End).Gap(4.875).AlignItems(ui.Center).Children(func() {
				if q.filePath == "" {
					return // a passage from no file (a herdr chat's browser or chat): no source
				}
				ui.Icon(c, tkFileCode).Size(9.75, 9.75).TextColor(p.MutedForeground).Shrink(0)
				ui.Text(c, q.filePath).Font(theme.FontMono).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground). // text-[11px]: px, not rem
																	MaxLines(1).MaxWidth(300).Shrink(1).MinWidth(0).Tooltip(q.filePath)
				if q.start > 0 {
					l := "L" + strconv.Itoa(q.start)
					if q.end > 0 {
						l += "-" + strconv.Itoa(q.end)
					}
					ui.Text(c, l).Font(theme.FontMono).FontSize(10).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.6)).
						Background(p.Muted.Alpha(.5)).Padding(1.625, 4.875).Radius(radiusXs).NoWrap().Shrink(0)
				}
			})
			x := ui.ButtonBase(c.Key("tk-quote-x")).Margin(0, 0, 0, 6.5).Padding(1.625).Radius(radiusXs).
				Label(i18n.T("common.removeQuote", "Remove quote")).Transition(colorFade(hoverDuration))
			fg := p.MutedForeground
			if x.Hovered() {
				x.Background(p.Destructive.Alpha(.1))
				fg = p.Destructive
			}
			x.Children(func() { ui.Icon(c, tkX).Size(11.375, 11.375).TextColor(fg) })
			if x.Clicked() {
				remove()
			}
		})
		ui.Column(c).FillWidth().Padding(3.25, 0).Children(func() {
			numFg := p.MutedForeground.Alpha(.4)
			row := func(num string, body func()) {
				ui.Row(c).FillWidth().AlignItems(ui.Start).Children(func() {
					ui.Text(c, num).Font(theme.FontMono).FontSize(9.75).LineHeight(1.6).TextColor(numFg).
						TextAlign(ui.End).Width(gutter).Padding(0, 9.75).Shrink(0).Unselectable()
					body()
				})
			}
			for i := 0; i < shown; i++ {
				num := strconv.Itoa(startN + i)
				if signs != nil {
					num, numFg = signs[i], p.MutedForeground.Alpha(.4)
					switch num {
					case "+":
						numFg = artGGreen500
					case "-":
						numFg = artGRed500
					}
				}
				row(num, func() {
					var t ui.Element
					if i < len(q.spans) && len(q.spans[i]) > 0 {
						t = ui.RichText(c, q.spans[i]...)
					} else {
						t = ui.Text(c, lines[i]).TextColor(p.Foreground.Alpha(.7))
					}
					t.Font(theme.FontMono).FontSize(9.75).LineHeight(1.6).NoWrap().MaxLines(1).Grow(1).Shrink(1).MinWidth(0).
						Padding(0, 9.75, 0, 0)
				})
			}
			if len(lines) > tkQuoteMaxLines {
				numFg = p.MutedForeground.Alpha(.4)
				row("", func() {
					ui.Text(c, fmt.Sprintf("... +%d more lines", len(lines)-tkQuoteMaxLines)).Font(theme.FontMono).FontSize(9.75).
						LineHeight(1.6).Italic().TextColor(p.MutedForeground.Alpha(.5)).Padding(0, 9.75, 0, 0)
				})
			}
		})
	})
}

// tkQuoteSpans highlights the quote as the Files view does (shiki's
// one-light / one-dark-pro).
func tkQuoteSpans(path, content string, dark bool) [][]ui.Span {
	colors := x2CodePal(dark) // x2_codetheme.go: the base46 scheme's colours
	lines := artTokenize(editor.LanguageFor(path), content)
	if len(lines) > tkQuoteMaxLines {
		lines = lines[:tkQuoteMaxLines]
	}
	out := make([][]ui.Span, len(lines))
	for i, runs := range lines {
		for _, r := range runs {
			out[i] = append(out[i], ui.Span{Text: r.text, Color: colors[r.role], Italic: r.role == artRComment})
		}
	}
	return out
}

var tkMonoW = map[float32]float32{}

// tkMonoAdvance is 1ch of the mono font at size.
func tkMonoAdvance(size float32) float32 {
	if w, ok := tkMonoW[size]; ok {
		return w
	}
	l := ui.ShapeText(strings.Repeat("0", 100), ui.Font{Family: theme.FontMono, Size: size, LineHeight: 1.6}, 0)
	w, _ := l.Size()
	tkMonoW[size] = w / 100
	return w / 100
}
