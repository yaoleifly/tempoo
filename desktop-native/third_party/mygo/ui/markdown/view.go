package markdown

import (
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/egoist/mygo/internal/l10n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// Options are how views show Markdown: their theme, what links and images
// do, how blocks render, and how text being written comes in. Keep one in
// the app's state and give it to every view of a kind, as the messages of
// a chat.
type Options struct {
	// Theme is the look: DefaultTheme of the window's theme when nil,
	// whose values those the theme leaves zero take.
	Theme *Theme
	// Extensions is the syntax read beyond CommonMark: Default when zero.
	Extensions parser.Extensions

	// OnLink, when set, handles a click on a link, given its destination.
	// Without it, links to http, https and mailto addresses open as a
	// ui.Link opens them, a path without a scheme goes there in the
	// router around the view, a link to #a-heading scrolls to that
	// heading, and links of other schemes do nothing.
	OnLink func(url string)
	// OnLinkClick, when set, handles a click on a link before OnLink,
	// given its destination and the modifiers held, as Cmd or Ctrl to
	// open a link elsewhere. It reports whether it took the click; one it
	// leaves goes to OnLink, or, without it, scrolls to the heading of a
	// #a-heading link and does nothing for others.
	OnLinkClick func(url string, mods ui.Modifiers) bool
	// CodeClick, when set, is asked at every build for what takes the
	// clicks of inline code, nil for nothing (alma patch), so that a
	// setting can turn it on and off under options kept over builds. It is
	// given the code, the destination of the link the code is (its
	// CodeLink, or a link around it alone; "" for plain code) and the
	// modifiers held, before the link has the click, and reports whether it
	// took it; a click it leaves goes on to the link, with the modifiers it
	// returns. The code looks as it does without it, and a selection still
	// starts on it (ui.Element.SelectThrough).
	CodeClick func() func(c *ui.Context, code, dest string, mods ui.Modifiers) (ui.Modifiers, bool)
	// Anchor scrolls to the heading of this slug, with or without its "#",
	// when the document first shows, when another document replaces it,
	// and when Anchor changes: a docs reader opens guide.md#install at
	// its heading. An OnLink that takes #a-heading links sets it.
	Anchor string
	// AnchorVersion scrolls to Anchor again when it changes, for the same
	// heading asked for twice.
	AnchorVersion uint64
	// LoadImage loads the image at url, on a goroutine of its own, for the
	// views to show; until it has, they show its description. Without
	// it, images show as their descriptions. FileImages loads files.
	LoadImage func(url string) (ui.ImageSource, error)

	// CodeBlock, when set, builds code blocks in place of DefaultCodeBlock,
	// which it can call to wrap it; Code builds the code blocks of the
	// languages it lists, as "mermaid", in place of either.
	CodeBlock func(c *ui.Context, b *CodeBlockView)
	Code      map[string]func(c *ui.Context, b *CodeBlockView)
	// WrapCode wraps the lines of code blocks rather than scrolling them
	// sideways.
	WrapCode bool
	// HardBreaks makes every newline within a paragraph a line break, as
	// text written for a terminal reads (a soft break is otherwise a space).
	HardBreaks bool
	// Math, when set, builds blocks of display math from their TeX, which
	// show as their TeX without it; math within text shows as its TeX.
	Math func(c *ui.Context, tex string)
	// InlineMath, when set, makes math within text an object of the
	// text, from its TeX and the size of the text around it in DIPs: one
	// on the baseline, which wraps with the words and copies as its
	// source, as $x_i$. When it returns false, the math shows as its
	// TeX. It is asked again whenever the paragraph changes, as every
	// frame of a paragraph streaming in: keep what it makes.
	InlineMath func(tex string, size float32) (InlineObject, bool)
	// LinkIcon, when set, makes an object to show before the text of a
	// link to dest, within text of size DIPs, as the site's icon: it
	// copies as nothing. When it returns false, the link has none. It is
	// asked as often as InlineMath: keep what it makes.
	LinkIcon func(dest string, size float32) (InlineObject, bool)
	// LinkLabel, when set, may give a link to dest whose text is text the
	// text to show in its place, as a short label for a bare address; ""
	// keeps the link's own.
	LinkLabel func(dest, text string) string
	// LinkObject, when set, may make an object to show in place of the
	// text of a link to dest whose text is text, within text of size
	// DIPs, as a chip: it copies as the link's [text]. When it returns
	// false, the link shows its text. It is asked as often as
	// InlineMath: keep what it makes.
	LinkObject func(dest, text string, size float32) (InlineObject, bool)
	// LinkElement, when set, is told of each link's element as it is
	// built, with its destination: to anchor a popover to it, or to
	// read whether it is hovered.
	LinkElement func(dest string, l ui.Element)
	// CodeLink, when set, may make code within text, outside a link, a
	// link to dest, titled title, given the code's text: one clicks and
	// LinkElement see as any other, its text still code, or LinkObject's
	// object in its place when that makes one. "" leaves it code. Code
	// whose dest is its text keeps its address to copy (ui.LinkMenu). It
	// is asked as often as InlineMath, and its answer kept while the
	// paragraph is unchanged.
	CodeLink func(code string) (dest, title string)
	// CodeLinkRev, when set, is a number that changes when CodeLink may
	// answer otherwise than before for the same code: its answers are
	// asked for again (alma patch).
	CodeLinkRev func() uint64
	// InlineImage, when set, may make an object to show in place of the
	// description of an image within text (not a paragraph of images
	// alone), within text of size DIPs: it copies as its source. When it
	// returns false, the image shows its [description]. It is asked as
	// often as InlineMath: keep what it makes, and set Unsettled while its
	// size may still change.
	InlineImage func(dest, alt string, size float32) (InlineObject, bool)
	// Revision, when it changes, builds the text again, asking
	// InlineMath, InlineImage and the like again: for objects whose size
	// depends on something other than the text, as the view's width
	// (alma patch).
	Revision int
	// InlineEmoji, when set, may draw the emoji of text, outside code,
	// as objects, as Twemoji: asked of each run of text, within text of
	// size DIPs, it returns its first emoji, the bytes [start, end) of
	// text, and the object to draw in its place, which copies as the
	// emoji and fades in with its text; ok false when text has none. It
	// is asked as often as InlineMath, of all text: answer text without
	// emoji at once, and keep what it makes (alma patch).
	InlineEmoji func(text string, size float32) (start, end int, o InlineObject, ok bool)
	// ImageElement, when set, is told of the element of each image
	// InlineImage made an object of outside a link, with its
	// destination: to click, hover or give it a menu.
	ImageElement func(c *ui.Context, dest string, el ui.Element)
	// HTML, when set, builds HTML blocks from their HTML, which show as
	// their HTML without it; within text, the tags of formatting (<b>,
	// <i>, <code>, <br>, <mark>, <sub>, …) apply, and other tags show as
	// text.
	HTML func(c *ui.Context, html string)
	// Block, when set, is asked first for each block, and builds it in
	// its place when it returns true.
	Block func(c *ui.Context, d *parser.Document, i int) bool
	// Overlay, when set, is called after each block the view builds
	// itself (Block did not), inside the column holding it, box: what it
	// adds Absolute floats over the block and takes no room of its own —
	// a table's toolbar shown on hover (alma patch).
	Overlay func(c *ui.Context, d *parser.Document, i int, box ui.Element)
	// Around, when set, builds each top-level block of a View or Stream
	// (not of a nested one) in a column of its own: it calls build to
	// make the block as the view would, and may add before or after it,
	// or show something else in its place (alma patch: live translation,
	// a translation under or in place of each paragraph).
	Around func(c *ui.Context, d *parser.Document, i int, build func())
	// Replace, when set, is asked of each paragraph, heading and cell
	// (block i, whose text reads text) as it is built: when it returns ok,
	// the runes [Start, End) of text show as Build makes them, in place,
	// keeping the formatting of the rest (an inline translation).
	Replace func(d *parser.Document, i int, text string) (Replacement, bool)
	// Highlight, when set, is asked of each paragraph, heading and cell
	// (block i, whose text reads text) as it is built: the runs it returns,
	// in order and not overlapping, draw on their backgrounds (find in
	// page). It comes before Replace.
	Highlight func(d *parser.Document, i int, text string) []Highlight
	// Highlighted, when set, is told of the element of each paragraph
	// Highlight marked, once built: to scroll a match into view.
	Highlighted func(c *ui.Context, i int, el ui.Element)
	// HighlightCurrent, when set, is given the inline element that holds
	// the Current highlight of a paragraph, built as its own run of the
	// text, for the app to pose it: find's current match pops (alma
	// patch). A current match across a link's edge, or in a paragraph
	// Replace changed, stays in the text.
	HighlightCurrent func(c *ui.Context, el ui.Element)

	// Visible, when set, is the part of the window the view shows in, as
	// last drawn: the Bounds of the scroll around it. A long document then
	// builds only the top-level blocks near it, the rest as room of their
	// last height, so that a file's preview of thousands of blocks scrolls
	// as fast as a short one (alma patch, lazy.go).
	Visible func() ui.Rect

	// Reveal is how Stream shows text as it comes: DefaultReveal when nil.
	Reveal *Reveal
	// Appear, when set, takes over how blocks come in while text streams
	// or reveals: it is asked about each top-level block (see Appear),
	// blocks no longer fade by themselves, and words fade only in
	// paragraphs outside tight lists' items.
	Appear func(c *ui.Context, a Appear)
	// ShareSelection leaves the selection to a Selectable container around
	// the view, as one across a chat's messages, rather than giving the
	// view one of its own.
	ShareSelection bool

	images imageCache // url → *imageEntry (bounded LRU; alma patch)
}

// InlineObject is math within text, as Options.InlineMath makes it: a
// box Width wide, Height above the baseline and Depth below it, in DIPs,
// which Draw paints in r, its box in the window. Draw only paints: it
// may run more than once a frame.
type InlineObject struct {
	Width, Height, Depth float32
	Draw                 func(p *ui.Painter, r ui.Rect)
	// Unsettled tells an object whose size may still change, as an
	// image loading: its paragraph is built anew next frame.
	Unsettled bool
}

// View shows src, finished Markdown, as it reads: CommonMark and what
// Options.Extensions add, parsed again only where src changed since the
// last frame. Its text is selectable, copied as text, as HTML, which
// keeps its formatting where it is pasted (a rich text editor, mail, a
// word processor), and as Markdown (transfer.Markdown), or, with the
// context menu's Copy as Markdown (Shift+Cmd+C, Shift+Ctrl+C on Linux and
// Windows), as Markdown's text. o may be nil.
//
//	markdown.View(c, app.readme, &app.md)
func View(c *ui.Context, src string, o *Options) ui.Element {
	return build(c, src, o, false)
}

// Stream shows src, Markdown still being written, as a language model's
// reply: text appended to src since the last frame is parsed alone, the
// end shows what its half-written syntax will most likely become (see
// Document.SetStreaming), and text comes in as Options.Reveal says,
// smoothly, fading in. Show the message with View once it is complete,
// in the same place, so that its parse carries on; what is still being
// revealed then still comes in.
//
//	if msg.done {
//		markdown.View(c, msg.text, &app.md)
//	} else {
//		markdown.Stream(c, msg.text, &app.md)
//	}
func Stream(c *ui.Context, src string, o *Options) ui.Element {
	return build(c, src, o, true)
}

// stateKey keys a view's state among its root's.
type stateKey struct{}

// viewState is what a view keeps from frame to frame.
type viewState struct {
	o     *Options
	doc   *parser.Document
	ext   parser.Extensions
	uiTh  ui.Theme
	def   *Theme
	th    Theme
	paras []paraCache
	rev   int // Options.Revision the paragraphs were built at
	// elems notes, for copying, the block each paragraph's element shows,
	// and, for a code block's, its first line.
	elems  []elemInfo
	reveal revealState
	ap     appearState
	codes  map[int]*codeState
	tables map[int]*tableState
	// details are the <details> open, by their first block's offset.
	details map[int]bool
	// scrollTo is a block to scroll into view, -1 for none.
	scrollTo      int
	anchor        string
	anchorVersion uint64
	notes         map[string]int
	sb            spanBuilder
	fade          func(src int) float32
	// prefix, when set, is the inside list marker the next paragraph
	// begins with.
	prefix *ui.Span
	// mark is the outside marker of the list item being built, until its
	// first element takes it (elemInfo.mark).
	mark string
	// linkObj tells the link being built shows as an object.
	linkObj bool
	// linkCode tells the link being built is code (Options.CodeLink)
	// other than its own address.
	linkCode bool
	// codeClick is what Options.CodeClick gave this build; tapCode is the
	// code the link being built is, for it.
	codeClick func(c *ui.Context, code, dest string, mods ui.Modifiers) (ui.Modifiers, bool)
	tapCode   string
	// nest is set on a view inside an HTML block's (htmlblock.go).
	nest *nestInfo
	// align is how the blocks being built align, inside an HTML
	// container's align: images by it, text by an inherited TextAlign.
	align ui.Align
	// html is the HTML block blockRange read for block to build.
	html *htmlBlock
	// lazy is what Options.Visible's windowing keeps (lazy.go).
	lazy lazyState
}

// reread counts Reread's calls.
var reread atomic.Uint64

// Reread has every paragraph made again the next time it shows, for when
// Options.InlineEmoji came to know more, as pictures that a page has
// fetched (alma patch).
func Reread() { reread.Add(1) }

type paraCache struct {
	start, end int
	kind       parser.Kind
	rev        uint32
	base       spanStyle
	linkRev    uint64 // Options.CodeLinkRev and reread when made (alma patch)
	ok         bool
	p          para
	// prefixed is the list marker and the first spans of the paragraph,
	// as withPrefix made them last.
	prefixed []ui.Span
}

// withPrefix is pre followed by spans: the slice of the frame before
// when they are the same, so that a list item's text allocates nothing a
// frame. A changed one is a new slice, as the element built with the old
// one may still hold it.
func (pc *paraCache) withPrefix(pre ui.Span, spans []ui.Span) []ui.Span {
	if w := pc.prefixed; len(w) == len(spans)+1 && w[0] == pre && slices.Equal(w[1:], spans) {
		return w
	}
	w := make([]ui.Span, 0, len(spans)+1)
	w = append(append(w, pre), spans...)
	pc.prefixed = w
	return w
}

type elemInfo struct {
	id    uint64
	block int
	line  int
	disc  bool   // a paragraph opening with a list item's disc (discMarker)
	mark  string // the outside marker of the list item it opens, "3. ", for copying (alma patch)
}

func newState() *viewState { return &viewState{scrollTo: -1} }

func build(c *ui.Context, src string, o *Options, streaming bool) ui.Element {
	return buildIn(c, src, o, streaming, nil)
}

// nestInfo is what a view inside another's HTML block takes from it
// (htmlblock.go): its text's alignment and its images' widths.
type nestInfo struct {
	align  ui.Align
	widths map[string]float32
	depth  int // HTML blocks' views this one is inside
}

// nestDepth is how many HTML blocks' views st's is inside.
func (st *viewState) nestDepth() int {
	if st.nest == nil {
		return 0
	}
	return st.nest.depth
}

// buildNested builds src, Markdown made of an HTML block, inside the view
// whose block it is: its selection, copying and reveal are that view's.
func buildNested(c *ui.Context, src string, o *Options, align ui.Align, widths map[string]float32, depth int) ui.Element {
	return buildIn(c, src, o, false, &nestInfo{align: align, widths: widths, depth: depth})
}

func buildIn(c *ui.Context, src string, o *Options, streaming bool, nest *nestInfo) ui.Element {
	if o == nil {
		o = &defaultOptions
	}
	root := ui.Column(c)
	st := *ui.Local(root, stateKey{}, newState)
	st.o = o
	st.codeClick = nil
	if o.CodeClick != nil {
		st.codeClick = o.CodeClick()
	}
	st.nest, st.align = nest, ui.Start
	if nest != nil {
		st.align = nest.align
	}
	ext := o.Extensions
	if ext == 0 {
		ext = parser.Default
	}
	documentChanged := st.doc == nil || st.ext != ext
	if documentChanged {
		st.doc, st.ext = parser.New(ext), ext
		st.paras = st.paras[:0]
	}
	st.theme(c)
	if st.rev != o.Revision {
		st.rev = o.Revision
		clear(st.paras)
	}
	th := &st.th

	shown, revealing := len(src), false
	if nest == nil {
		shown, revealing = st.reveal.step(c, src, streaming, o.Reveal)
	}
	if r := o.Reveal; nest == nil && r != nil && r.Observe != nil && (streaming || revealing || st.reveal.observed) {
		r.Observe(src, shown, streaming)
		st.reveal.observed = streaming || revealing
	}
	st.doc.SetStreaming(streaming || revealing)
	if !strings.HasPrefix(src[:shown], st.doc.Source()) {
		// Another text, not more of it: blocks where blocks were may
		// show other text.
		st.forget()
		documentChanged = true
	}
	st.doc.Set(src[:shown])
	if nest == nil && o.Anchor != "" && (documentChanged || st.anchor != o.Anchor || st.anchorVersion != o.AnchorVersion) {
		st.scrollTo = st.headingNamed(strings.TrimPrefix(o.Anchor, "#"))
	}
	st.anchor, st.anchorVersion = o.Anchor, o.AnchorVersion
	st.fade = st.reveal.fader(c, o.Reveal)
	st.ap.begin(st, streaming || revealing, documentChanged)

	root.FontSize(th.FontSize).LineHeight(th.LineHeight).TextColor(th.Text)
	if th.Font != "" {
		root.Font(th.Font)
	}
	if nest != nil {
		// The text of the view around it: its size, color and font.
		root.AlignSelf(ui.Stretch)
	} else if !o.ShareSelection {
		root.Selectable()
		root.CopyData(st.copyData)
		root.ContextMenu(func(m *ui.Menu) {
			m.EditItems()
			if m.Item(l10n.In(c.Locale()).CopyAsMarkdown()).Chosen() {
				c.Services().WriteClipboardData(markdownData(st.copyMarkdown(root.SelectedTexts())))
			}
		})
		if root.FocusWithin() && root.Shortcut(ui.Cmd|ui.Shift, ui.KeyC) {
			c.Services().WriteClipboardData(markdownData(st.copyMarkdown(root.SelectedTexts())))
		}
	}
	st.elems = st.elems[:0]
	st.numberNotes()
	if nest == nil {
		st.lazy.begin(c, st, src[:shown], root.Bounds())
	}
	root.Children(func() {
		st.blocks(c, 0, false, spanStyle{})
		st.footnotes(c)
	})
	if revealing || st.reveal.fading() {
		if r := o.Reveal; r != nil && r.FrameRate > 0 {
			c.AnimationFrameRate(r.FrameRate)
		} else {
			c.AnimationFrame()
		}
	}
	return root
}

var defaultOptions Options

// theme resolves the theme of the frame.
func (st *viewState) theme(c *ui.Context) {
	t := c.Theme()
	if st.def == nil || st.uiTh != *t {
		st.uiTh = *t
		st.def = DefaultTheme(t)
	}
	th := resolve(st.o.Theme, st.def)
	if th != st.th {
		st.th = th
		clear(st.paras)
		for _, cs := range st.codes {
			cs.chunks = cs.chunks[:0]
		}
	}
	st.sb.d, st.sb.th = st.doc, &st.th
}

// forget drops what the view made of its blocks.
func (st *viewState) forget() {
	clear(st.paras)
	clear(st.codes)
	clear(st.tables)
}

func (st *viewState) note(id uint64, block, line int) {
	st.elems = append(st.elems, elemInfo{id: id, block: block, line: line, mark: st.mark})
	if st.mark != "" {
		noteObjects(id, st) // for PartsText
		st.mark = ""
	}
}

// blocks builds the children of block parent, spaced; tight tells the
// items of a tight list.
func (st *viewState) blocks(c *ui.Context, parent int, tight bool, base spanStyle) {
	st.blockRange(c, parent+1, st.doc.Block(parent).Next, parent == 0, tight, base)
}

// blockRange builds the sibling blocks from index from to index to,
// spaced; top tells the document's own.
func (st *viewState) blockRange(c *ui.Context, from, to int, top0 bool, tight bool, base spanStyle) {
	d := st.doc
	th := &st.th
	first := true
	prevHeading := 0
	prevRule, prevFigure := false, false
	// The alignments of the HTML containers open, which blocks between
	// an HTML block opening one and one closing it take (alma patch).
	var aligns []ui.Align
	var lz *lazyState
	if top0 && st.nest == nil && st.lazy.on {
		lz = &st.lazy
	}
	for j := from; j < to; j = d.Block(j).Next {
		b := d.Block(j)
		if b.Kind == parser.FootnoteDefinition {
			continue
		}
		last := -1
		if b.Kind == parser.HTMLBlock && st.o.HTML == nil && detailsStart(d.Lines(j)) {
			last = st.detailsEnd(j, to)
		}
		var hb *htmlBlock
		if b.Kind == parser.HTMLBlock && st.o.HTML == nil && last < 0 && !svgStart(d.Lines(j)) {
			h := parseHTMLBlock(d.Lines(j), aligns)
			aligns = h.after
			if len(h.segs) == 0 {
				// Tags alone, as a container's own lines: nothing shows.
				continue
			}
			hb = &h
		}
		align := htmlStackAlign(aligns)
		if hb != nil {
			align = ui.Start // its runs align themselves
		}
		top := float32(0)
		if !first {
			top = th.em(th.BlockSpacing)
			if tight {
				top = th.em(th.ItemSpacing)
			}
			if prevHeading > 0 {
				top = th.em(th.Headings[prevHeading-1].Bottom)
			}
			if b.Kind == parser.Heading {
				top = max(top, th.em(th.Headings[b.Level-1].Top))
			}
			if th.RuleSpacing > 0 && (prevRule || b.Kind == parser.ThematicBreak) {
				top = th.em(th.RuleSpacing)
			}
			if th.FigureSpacing > 0 && !tight && prevHeading == 0 && (prevFigure || isFigure(b.Kind)) {
				top = max(top, th.em(th.FigureSpacing))
			}
		}
		skip := false
		var lbox ui.Element
		if lz != nil {
			if skip = lz.skips(st, j, max(j, last), top); skip && st.scrollTo == j {
				skip = false
			}
			if !skip {
				lbox = lz.box(c, j)
			}
		}
		var el ui.Element
		if !skip {
			if lbox.Valid() {
				lbox.Children(func() {
					el = st.placeBlockOne(c, j, last, to, top0, tight, base, align, hb, b)
				})
				el = lbox
			} else {
				el = st.placeBlockOne(c, j, last, to, top0, tight, base, align, hb, b)
			}
			if top > 0 {
				el.Margin(top, 0, 0, 0)
			}
			if st.scrollTo == j {
				el.ScrollIntoView()
				st.scrollTo = -1
			}
		}
		prevHeading = 0
		if b.Kind == parser.Heading {
			prevHeading = b.Level
		}
		prevRule = b.Kind == parser.ThematicBreak
		prevFigure = isFigure(b.Kind)
		first = false
		if last >= 0 {
			j = last
		}
	}
	if lz != nil {
		lz.flush(c, -1)
	}
}

// buildBlockOne builds block j (or a <details> range ending at last) without
// allocating per-block closures in the common path.
func (st *viewState) buildBlockOne(c *ui.Context, j, last, to int, tight bool, base spanStyle, hb *htmlBlock, b *parser.Block) ui.Element {
	if last >= 0 {
		return st.detailsBlock(c, j, last, to, base)
	}
	st.html = hb
	el := st.block(c, j, tight, base)
	st.html = nil
	st.fadeIn(el, b)
	return el
}

// placeBlockOne wraps buildBlockOne with Around / alignment / BiDi direction
// only when active, avoiding 2–3 heap-escaping closures per block per frame.
func (st *viewState) placeBlockOne(c *ui.Context, j, last, to int, top0, tight bool, base spanStyle, align ui.Align, hb *htmlBlock, b *parser.Block) ui.Element {
	around := st.o.Around
	hasAround := around != nil && top0 && st.nest == nil
	dir, hasDir := ui.Direction(0), false
	if align == ui.Start {
		dir, hasDir = st.blockDir(c, j, max(j, last), last >= 0)
	}
	var el ui.Element
	if !hasAround && align == ui.Start && !hasDir {
		el = st.buildBlockOne(c, j, last, to, tight, base, hb, b)
	} else {
		run := func() {
			if hasAround {
				box := ui.Column(c).AlignSelf(ui.Stretch)
				box.Children(func() {
					around(c, st.doc, j, func() {
						el = st.buildBlockOne(c, j, last, to, tight, base, hb, b)
					})
				})
				el = box
				return
			}
			el = st.buildBlockOne(c, j, last, to, tight, base, hb, b)
		}
		if align != ui.Start {
			outer := st.align
			st.align = align
			box := ui.Column(c).AlignSelf(ui.Stretch).TextAlign(align)
			box.Children(run)
			st.align = outer
			el = box
		} else if hasDir {
			box := ui.Column(c).Direction(dir).AlignSelf(ui.Stretch)
			box.Children(run)
			el = box
		} else {
			run()
		}
	}
	if top0 {
		st.ap.block(c, st, el, j)
	}
	return el
}

// isFigure tells the blocks FigureSpacing sets apart.
func isFigure(k parser.Kind) bool {
	return k == parser.CodeBlock || k == parser.Table || k == parser.MathBlock
}

// block builds block i.
func (st *viewState) block(c *ui.Context, i int, tight bool, base spanStyle) ui.Element {
	d := st.doc
	o := st.o
	th := &st.th
	b := d.Block(i)
	if o.Block != nil || o.Overlay != nil {
		box := ui.Column(c)
		done := false
		if o.Block != nil {
			box.Children(func() { done = o.Block(c, d, i) })
		}
		if done {
			return box
		}
		return box.Children(func() {
			st.defaultBlock(c, i, tight, base)
			// A table takes its overlay over its own grid (table.go),
			// which may be narrower than its column.
			if o.Overlay != nil && b.Kind != parser.Table {
				o.Overlay(c, d, i, box)
			}
		})
	}
	_ = th
	return st.defaultBlock(c, i, tight, base)
}

func (st *viewState) defaultBlock(c *ui.Context, i int, tight bool, base spanStyle) ui.Element {
	d := st.doc
	th := &st.th
	b := d.Block(i)
	switch b.Kind {
	case parser.Paragraph:
		if imagesOnly(d.Inlines(i)) {
			return st.images(c, i)
		}
		return st.paragraph(c, i, base)
	case parser.Heading:
		h := th.Headings[b.Level-1]
		s := base
		s.weight, s.size, s.color = h.Weight, th.em(h.Size), h.Color
		el := st.paragraph(c, i, s).Role(ui.RoleHeading).Level(b.Level)
		if h.LineHeight > 0 {
			el.FontSize(s.size).LineHeight(h.LineHeight)
		}
		if h.Rule {
			el.BorderWidth(0, 0, 1, 0).BorderColor(th.Rule).Padding(0, 0, th.em(0.3), 0)
		}
		return el
	case parser.ThematicBreak:
		if th.RuleSpacing > 0 {
			// blocks spaces it, wrapped by Options.Block or not.
			return ui.Box(c).Height(1).Background(th.Rule).AlignSelf(ui.Stretch)
		}
		return ui.Box(c).Height(1).Background(th.Rule).AlignSelf(ui.Stretch).Margin(th.em(0.25), 0)
	case parser.CodeBlock:
		return st.codeBlock(c, i)
	case parser.HTMLBlock:
		html := strings.TrimRight(d.Lines(i), "\n")
		if st.o.HTML != nil {
			box := ui.Column(c)
			return box.Children(func() { st.o.HTML(c, html) })
		}
		if el, ok := st.inlineSVG(c, html); ok {
			return el
		}
		// As a browser shows it (htmlblock.go): read by blockRange, or
		// here for a block built alone.
		hb := st.html
		if hb == nil && !svgStart(html) {
			h := parseHTMLBlock(html, nil)
			hb = &h
		}
		if hb != nil {
			return st.htmlView(c, hb)
		}
		el := ui.Text(c, html).Font(th.CodeFont).FontSize(th.em(th.CodeSize)).TextColor(th.Muted)
		st.note(el.ID(), i, 0)
		return el
	case parser.MathBlock:
		tex := strings.TrimRight(d.Lines(i), "\n")
		if st.o.Math != nil {
			box := ui.Column(c)
			return box.Children(func() { st.o.Math(c, tex) })
		}
		box := ui.ScrollHorizontal(c).AlignSelf(ui.Stretch)
		return box.Children(func() {
			el := ui.Text(c, tex).Font(th.CodeFont).FontSize(th.em(th.CodeSize)).TextColor(th.Muted).NoWrap().Margin(0, ui.Auto)
			st.note(el.ID(), i, 0)
		})
	case parser.Quote:
		if b.Alert != "" {
			return st.alert(c, i, b, base)
		}
		s := base
		s.color = th.QuoteText
		if th.QuoteItalic {
			s.italic = true
		}
		// The bar on the side lines start: the right right to left.
		q := ui.Column(c).BorderStartWidth(th.QuoteBarWidth).BorderColor(th.QuoteBar).PaddingStart(th.em(th.QuotePadding)).TextColor(th.QuoteText)
		ui.MarkBlock(q, false) // blockquote (alma patch)
		return q.Children(func() { st.blocks(c, i, false, s) })
	case parser.List:
		return st.list(c, i, base)
	case parser.Table:
		return st.table(c, i, base)
	}
	return ui.Box(c)
}

// fadeIn fades in a block revealed a moment ago: text fades by its
// spans, and the rest of blocks, as a code block's box or a table's
// lines, by their opacity.
func (st *viewState) fadeIn(el ui.Element, b *parser.Block) {
	if st.fade == nil {
		return
	}
	switch b.Kind {
	case parser.Paragraph, parser.Heading, parser.List:
		return
	}
	if a := st.fade(b.Start); a < 1 {
		el.Opacity(a)
	}
}

// para returns the paragraph of block i in style base, built anew only
// when it changed.
func (st *viewState) para(i int, base spanStyle) *para {
	for len(st.paras) < st.doc.Len() {
		st.paras = append(st.paras, paraCache{})
	}
	b := st.doc.Block(i)
	st.doc.Inlines(i) // their revision
	pc := &st.paras[i]
	fade := st.paraFade(b)
	fading := fade != nil && fade(max(b.End-1, b.Start)) < 1
	linkRev := reread.Load() << 32
	if st.o.CodeLinkRev != nil {
		linkRev += st.o.CodeLinkRev()
	}
	if st.codeClick != nil {
		linkRev ^= 1 << 63 // code is a piece of its own
	}
	if pc.ok && pc.linkRev == linkRev && pc.start == b.Start && pc.end == b.End && pc.kind == b.Kind && pc.rev == b.Revision() && pc.base == base && !pc.p.fading && !fading && !b.Healed() {
		return &pc.p
	}
	pc.start, pc.end, pc.kind, pc.rev, pc.base, pc.ok = b.Start, b.End, b.Kind, b.Revision(), base, true
	pc.linkRev = linkRev
	sb := &st.sb
	sb.block = i
	sb.fade = fade
	sb.notes = st.noteNumber
	sb.math = st.o.InlineMath
	sb.hardBreaks = st.o.HardBreaks
	sb.icon, sb.label = st.o.LinkIcon, st.o.LinkLabel
	sb.object = st.o.LinkObject
	sb.codeLink = st.o.CodeLink
	sb.codeTap = st.codeClick != nil
	sb.image = st.o.InlineImage
	sb.emoji = st.o.InlineEmoji
	sb.build(&pc.p, base)
	return &pc.p
}

// paragraph builds the text of block i: a paragraph, a heading or a cell.
func (st *viewState) paragraph(c *ui.Context, i int, base spanStyle) ui.Element {
	p := st.para(i, base)
	ps := p.pieces
	pre := st.prefix
	st.prefix = nil
	// rep is made only for a paragraph replaced: the closure below keeps
	// it, which would put it on the heap for every paragraph every frame.
	var rep *Replacement
	replaced := false
	var hs []Highlight
	if st.o.Highlight != nil {
		hs = st.o.Highlight(st.doc, i, p.textOf())
		ps = highlightPieces(ps, hs)
	}
	if st.o.Replace != nil {
		if r, ok := st.o.Replace(st.doc, i, p.textOf()); ok {
			rep = &r
			ps, replaced = replacePieces(ps, rep)
		}
	}
	if st.o.HighlightCurrent != nil && !replaced {
		ps = isolateCurrent(ps, hs)
	}
	var el ui.Element
	switch {
	case pre != nil && len(ps) > 0 && ps[0].link == -1 && ps[0].repl == nil && !ps[0].cur:
		el = ui.RichText(c, st.paras[i].withPrefix(*pre, ps[0].spans)...)
		ps = ps[1:]
	case pre != nil:
		el = markerText(c, *pre)
	case len(ps) == 0:
		el = ui.Text(c, "")
	case ps[0].link == -1 && ps[0].repl == nil && !ps[0].cur:
		el = ui.RichText(c, ps[0].spans...)
		ps = ps[1:]
	default:
		el = ui.RichText(c)
	}
	if len(ps) > 0 {
		el.Children(func() {
			for k := range ps {
				st.piece(c, i, &ps[k])
			}
		})
	}
	disc := pre != nil && isDisc(pre)
	if len(p.objects) > 0 || disc {
		noteObjects(el.ID(), st)
	}
	if objects := p.objects; len(objects) > 0 || disc {
		// A list marker's runes come before the paragraph's own.
		shift := 0
		if pre != nil {
			shift = utf8.RuneCountInString(pre.Text)
		}
		var marker ui.Span
		if disc {
			marker = *pre
		}
		el.DrawObjects(func(pa *ui.Painter, at int, r ui.Rect) {
			if disc && at == 0 {
				drawDisc(pa, r, &marker)
				return
			}
			at -= shift
			if replaced {
				var ok bool
				if at, ok = rep.original(at); !ok {
					return
				}
			}
			if k, ok := slices.BinarySearchFunc(objects, at, func(o mathObject, at int) int { return o.rune - at }); ok && objects[k].draw != nil {
				if o := &objects[k]; o.alpha > 0 && o.alpha < 1 {
					pa.Alpha(o.alpha, func() { o.draw(pa, r) })
				} else {
					o.draw(pa, r)
				}
			}
		})
		if p.emoji && !replaced && len(hs) == 0 {
			// Assistive technology reads the emoji, not U+FFFC (alma patch).
			lead := ""
			if pre != nil && !disc {
				lead = pre.Text
			}
			el.Label(lead + p.labelOf(st.doc.Source()))
		}
	}
	st.note(el.ID(), i, -1)
	if disc {
		st.elems[len(st.elems)-1].disc = true
	}
	if len(hs) > 0 && st.o.Highlighted != nil {
		st.o.Highlighted(c, i, el)
	}
	return el
}

// piece builds a link, or text after one, within a paragraph.
func (st *viewState) piece(c *ui.Context, block int, pc *piece) {
	switch {
	case pc.cur:
		st.o.HighlightCurrent(c, ui.RichText(c, pc.spans...))
	case pc.repl != nil:
		pc.repl.Build(c, pc.spans[0])
	case pc.link == -1:
		ui.RichText(c, pc.spans...)
	case pc.link < -1:
		// A footnote reference: it scrolls to the footnote.
		in := st.doc.Inlines(block)[-2-pc.link]
		l := ui.Link(c, "", "")
		l.Children(func() { ui.RichText(c, pc.spans...) })
		if l.Clicked() {
			if i, ok := st.doc.Footnote(in.Text); ok {
				st.scrollTo = i
			}
		}
	default:
		in := st.doc.Inlines(block)[pc.link]
		if in.Kind == parser.Image {
			// An image Options.InlineImage made an object of.
			el := ui.RichText(c, pc.spans...)
			if st.o.ImageElement != nil {
				st.o.ImageElement(c, in.Dest, el)
			}
			return
		}
		code := in.Kind == parser.Code
		name := ""
		st.tapCode = ""
		if st.codeClick != nil {
			st.tapCode = codeOf(st.doc.Inlines(block), pc.link)
		}
		if code {
			// Code that Options.CodeLink made a link: no address to copy
			// (ui.LinkMenu) unless the code is its address, its title its
			// tooltip.
			text := in.Text
			in = codeLinkInline(st.o.CodeLink, &in)
			code = in.Dest != strings.TrimSpace(text)
			if in.Dest == "" {
				// Plain code, which CodeClick takes the clicks of.
				el := ui.RichText(c, pc.spans...).Cursor(ui.CursorPointer).SelectThrough()
				if el.Clicked() {
					st.codeClick(c, text, "", el.ClickModifiers())
				}
				return
			}
			name = text
		}
		st.linkObj, st.linkCode = pc.obj, code
		l := st.link(c, &in, func() { ui.RichText(c, pc.spans...) })
		if name != "" && !pc.obj {
			l.Label(name) // the code alone, without the objects of its padding
		}
		st.linkObj, st.linkCode = false, false
	}
}

// codeOf is the code inline k is: its text, or that of the code alone in
// the link k; "" for others.
func codeOf(ins []parser.Inline, k int) string {
	n := &ins[k]
	if n.Kind == parser.Link && k+1 < len(ins) && ins[k+1].Kind == parser.Code && ins[k+1].Next == n.Next {
		n = &ins[k+1]
	}
	if n.Kind != parser.Code {
		return ""
	}
	return n.Text
}

// codeLinkInline is code n as the link Options.CodeLink makes it.
func codeLinkInline(f func(string) (string, string), n *parser.Inline) parser.Inline {
	l := parser.Inline{Kind: parser.Link, Start: n.Start, End: n.End, Next: n.Next, Auto: true}
	if f != nil {
		l.Dest, l.Title = f(n.Text)
	}
	return l
}

// link builds a link to in.Dest whose text children builds.
func (st *viewState) link(c *ui.Context, in *parser.Inline, children func()) ui.Element {
	dest := in.Dest
	var l ui.Element
	switch {
	case in.Pending:
		l = ui.Link(c, "", "")
	case st.o.OnLink != nil || st.o.OnLinkClick != nil:
		l = ui.Link(c, "", "")
		mods, taken := l.ClickModifiers(), false
		if st.tapCode != "" {
			if l.SelectThrough(); l.Clicked() {
				if mods, taken = st.codeClick(c, st.tapCode, dest, mods); taken {
					l.DropClick() // LinkElement's too
				}
			}
		}
		if l.Clicked() {
			switch {
			case st.o.OnLinkClick != nil && st.o.OnLinkClick(dest, mods):
			case st.o.OnLink != nil:
				st.o.OnLink(dest)
			case strings.HasPrefix(dest, "#"):
				st.scrollTo = st.headingNamed(dest[1:])
			}
		}
		if dest != "" && !strings.HasPrefix(dest, "#") && !st.linkCode {
			l.LinkTarget(dest) // for ui.LinkMenu
		}
	case strings.HasPrefix(dest, "#"):
		l = ui.Link(c, "", "")
		if l.Clicked() {
			st.scrollTo = st.headingNamed(dest[1:])
		}
	case linkAllowed(dest, c.Router() != nil):
		l = ui.Link(c, "", dest)
	default:
		l = ui.Link(c, "", "")
	}
	l.TextColor(st.th.Link)
	l.Children(children)
	switch {
	case st.linkObj:
		// An object link (Options.LinkObject) shows what it is itself.
	case in.Title != "":
		l.Tooltip(in.Title)
	case !in.Auto && !in.Pending && dest != "" && !strings.HasPrefix(dest, "#"):
		l.Tooltip(dest)
	}
	if st.o.LinkElement != nil && !in.Pending {
		st.o.LinkElement(dest, l)
	}
	return l
}

// linkAllowed reports whether a link's destination opens without
// OnLink: one ui.SafeToOpen allows, or, in a router, a path without a
// scheme, which goes there. Outside a router, a path would open as a file
// or a program, so it does nothing.
func linkAllowed(dest string, router bool) bool {
	if strings.ContainsAny(dest, "\\\x00") || strings.HasPrefix(dest, "//") {
		return false
	}
	if i := strings.IndexAny(dest, ":/?#"); i < 0 || dest[i] != ':' {
		return router
	}
	return ui.SafeToOpen(dest)
}

// headingNamed returns the heading whose slug, as GitHub makes it, is
// name, or -1. A repeated heading's slug is numbered as GitHub numbers
// it, setup, setup-1, setup-2, so #setup-1 reaches the second Setup,
// as soon as it has streamed in.
func (st *viewState) headingNamed(name string) int {
	d := st.doc
	if u, err := url.PathUnescape(name); err == nil {
		name = u // a link written #%E5%AE%89%E8%A3%85 names the heading 安装
	}
	name = strings.ToLower(name)
	seen := map[string]int{}
	for i := 1; i < d.Len(); i++ {
		if d.Block(i).Kind != parser.Heading {
			continue
		}
		if uniqueSlug(seen, Slug(parser.PlainText(d.Inlines(i)))) == name {
			return i
		}
	}
	return -1
}

// uniqueSlug returns slug, or, when seen has it, slug-1, slug-2 and on,
// the first seen has not, noting it in seen, as github-slugger does.
func uniqueSlug(seen map[string]int, slug string) string {
	out := slug
	_, taken := seen[out]
	for taken {
		seen[slug]++
		out = slug + "-" + strconv.Itoa(seen[slug])
		_, taken = seen[out]
	}
	seen[out] = 0
	return out
}

// Slug returns the anchor of a heading of text, as GitHub makes it: in
// lower case, spaces as hyphens, without punctuation.
func Slug(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_' || isAlnum(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// list builds a list.
func (st *viewState) list(c *ui.Context, i int, base spanStyle) ui.Element {
	d := st.doc
	th := &st.th
	b := d.Block(i)
	depth := 0
	for p := b.Parent; p > 0; p = d.Block(p).Parent {
		if d.Block(p).Kind == parser.List {
			depth++
		}
	}
	if th.InsideMarkers {
		return st.insideList(c, i, depth, base)
	}
	width := th.em(th.ListIndent)
	if b.Ordered {
		last := b.Number + max(0, st.countChildren(i)-1)
		if th.WrittenNumbers {
			for j := i + 1; j < b.Next; j = d.Block(j).Next {
				last = max(last, d.Block(j).Number)
			}
		}
		w, _ := c.MeasureText(0, ui.Span{Text: itoa(last) + string(b.Marker), Font: th.Font, Size: th.FontSize, Features: "tnum"})
		width = max(width, w+th.em(0.5))
	}
	col := ui.Column(c).Role(ui.RoleList)
	return col.Children(func() {
		n := b.Number
		first := true
		for j := i + 1; j < d.Block(i).Next; j = d.Block(j).Next {
			item := d.Block(j)
			row := ui.Row(c).AlignItems(ui.Start).Role(ui.RoleListItem)
			if !first {
				gap := th.BlockSpacing
				if b.Tight {
					gap = th.ItemSpacing
				}
				row.Margin(th.em(gap), 0, 0, 0)
			}
			num := n
			if th.WrittenNumbers {
				num = item.Number
			}
			row.Children(func() {
				st.marker(c, b, item, num, depth, width)
				body := ui.Column(c).Grow(1).Shrink(1).MinWidth(0)
				// li (alma patch): an outside marker stands in the list's
				// padding, outside the li's box, as Chrome lays it out.
				ui.MarkBlock(body, false)
				if item.Task == parser.NoTask {
					st.mark += markText(b, num)
				}
				body.Children(func() { st.blocks(c, j, b.Tight, base) })
				st.mark = "" // an empty item's
			})
			n++
			first = false
		}
	})
}

// insideList builds list i with its markers inside its items, as
// list-style-position: inside lays a list out.
func (st *viewState) insideList(c *ui.Context, i, depth int, base spanStyle) ui.Element {
	d := st.doc
	th := &st.th
	b := d.Block(i)
	col := ui.Column(c).Role(ui.RoleList).PaddingStart(th.em(th.ListPadding))
	if depth > 0 {
		col.MarginStart(th.em(th.NestedListIndent))
	}
	// Chrome's inside disc: the text starts 1em plus the disc's width
	// (ascent*2/3+1)/2 plus 1 after the item's start, at least where "• "
	// would end; the marker is an inline object that wide, and the disc
	// is painted in it (drawDisc), as Chrome paints it, not the "•" glyph.
	var discW float32
	if !b.Ordered {
		fs := th.FontSize
		ref, _ := c.MeasureText(0, ui.Span{Text: "x", Font: th.Font, Size: fs})
		adv, _ := c.MeasureText(0, ui.Span{Text: "\u2022 x", Font: th.Font, Size: fs})
		discW = max(fs+(fs*.952*2/3+1)/2+1, adv-ref)
	}
	return col.Children(func() {
		n := b.Number
		for j := i + 1; j < d.Block(i).Next; j = d.Block(j).Next {
			item := d.Block(j)
			num := n
			n++
			if th.WrittenNumbers {
				num = item.Number
			}
			if item.Task != parser.NoTask {
				// A task's check box stands before its text, as before.
				li := ui.Row(c).AlignItems(ui.Start).Role(ui.RoleListItem).PaddingY(th.em(th.ListItemPadding))
				ui.MarkBlock(li, false) // li (alma patch)
				li.Children(func() {
					st.marker(c, b, item, num, depth, th.em(th.ListIndent))
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() { st.itemBlocks(c, j, nil, base) })
				})
				continue
			}
			text := markText(b, num)
			color := th.Marker
			if st.fade != nil {
				if a := st.fade(item.Start); a < 1 {
					color = color.Alpha(a)
				}
			}
			pre := ui.Span{Text: text, Font: th.Font, Size: th.FontSize, Color: color, Features: "tnum"}
			if !b.Ordered {
				pre = discMarker(th.Font, th.FontSize, color, discW)
			}
			li := ui.Column(c).Role(ui.RoleListItem).PaddingY(th.em(th.ListItemPadding))
			ui.MarkBlock(li, false) // li (alma patch)
			li.Children(func() {
				st.itemBlocks(c, j, &pre, base)
			})
		}
	})
}

// discMarker is the marker of an item of an unordered inside list: an
// inline object w wide, where drawDisc paints the disc.
func discMarker(font string, size float32, color ui.Color, w float32) ui.Span {
	return ui.Span{Text: "\uFFFC", Font: font, Size: size, Color: color, ObjectWidth: w, ObjectHeight: size / 2}
}

// isDisc reports whether sp is a discMarker.
func isDisc(sp *ui.Span) bool { return sp.Text == "\uFFFC" && sp.ObjectWidth > 0 }

// markerText builds a marker standing on a line of its own.
func markerText(c *ui.Context, sp ui.Span) ui.Element {
	el := ui.RichText(c, sp)
	if isDisc(&sp) {
		el.DrawObjects(func(pa *ui.Painter, at int, r ui.Rect) { drawDisc(pa, r, &sp) })
	}
	return el
}

// drawDisc paints the disc of discMarker sp in its object box r, as
// Chrome's ListMarker::RelativeSymbolMarkerRect places it: with the
// font's ascent a in device pixels, rounded, a disc (a*2/3+1)/2 device
// pixels across, 1 device pixel after the marker's start, its top a/2
// above the baseline.
func drawDisc(pa *ui.Painter, r ui.Rect, sp *ui.Span) {
	s := pa.Scale()
	if s <= 0 {
		s = 1
	}
	a := float32(math.Round(float64(sp.Size * .952 * s)))
	w := (a*2/3 + 1) / 2 / s
	base := r.Y + sp.ObjectHeight
	pa.Fill(ui.Rect{X: r.X + 1/s, Y: base - a/2/s, W: w, H: w}, sp.Color, w/2)
}

// drawOutsideDisc paints the disc of an outside marker sp, an object as
// wide as the marker's box, r: sized and lifted as drawDisc does, and as
// Chrome places an outside disc, its left the disc's ascent*2/3 device
// pixels, floored, and 6 more before the item's text.
func drawOutsideDisc(pa *ui.Painter, r ui.Rect, sp *ui.Span) {
	s := pa.Scale()
	if s <= 0 {
		s = 1
	}
	a := float32(math.Round(float64(sp.Size * .952 * s)))
	w := (a*2/3 + 1) / 2 / s
	base := r.Y + sp.ObjectHeight
	x := r.X + sp.ObjectWidth - (float32(math.Floor(float64(a*2/3)))+6)/s
	pa.Fill(ui.Rect{X: x, Y: base - a/2/s, W: w, H: w}, sp.Color, w/2)
}

// itemBlocks builds the blocks of list item item, the first paragraph
// beginning with marker pre; a marker before any other block stands on a
// line of its own, as an inside marker does.
func (st *viewState) itemBlocks(c *ui.Context, item int, pre *ui.Span, base spanStyle) {
	d := st.doc
	th := &st.th
	first := true
	for j := item + 1; j < d.Block(item).Next; j = d.Block(j).Next {
		b := d.Block(j)
		if b.Kind == parser.FootnoteDefinition {
			continue
		}
		if first && pre != nil {
			if b.Kind == parser.Paragraph && !imagesOnly(d.Inlines(j)) {
				st.prefix = pre
			} else {
				markerText(c, *pre)
			}
		}
		top, bottom := float32(0), float32(0)
		switch {
		case b.Kind == parser.List:
			top, bottom = th.em(th.NestedListSpacing), th.em(th.NestedListSpacing)
		case !first && b.Kind != parser.Paragraph:
			top = th.em(th.BlockSpacing)
		}
		el := st.block(c, j, true, base)
		st.prefix = nil
		st.fadeIn(el, b)
		if top > 0 || bottom > 0 {
			el.Margin(top, 0, bottom, 0)
		}
		if st.scrollTo == j {
			el.ScrollIntoView()
			st.scrollTo = -1
		}
		first = false
	}
	if first && pre != nil {
		markerText(c, *pre)
	}
}

func (st *viewState) countChildren(i int) int {
	n := 0
	for j := i + 1; j < st.doc.Block(i).Next; j = st.doc.Block(j).Next {
		n++
	}
	return n
}

// tickColor is the check mark's color in a box of color box: white, and
// near black in a light one, where white is lost (alma patch).
func tickColor(box Color) Color {
	if .299*float32(box.R)+.587*float32(box.G)+.114*float32(box.B) > 160 {
		return ui.RGB(24, 24, 27)
	}
	return ui.RGB(255, 255, 255)
}

// markText is the marker of item n of list as text: "3. " or "\u2022 ".
func markText(list *parser.Block, n int) string {
	if list.Ordered {
		return itoa(n) + string(list.Marker) + " "
	}
	return "\u2022 "
}

// marker builds an item's marker: a bullet, its number, or its check box.
func (st *viewState) marker(c *ui.Context, list, item *parser.Block, n, depth int, width float32) {
	th := &st.th
	box := ui.Row(c).Width(width).Shrink(0).Unselectable()
	if st.fade != nil {
		if a := st.fade(item.Start); a < 1 {
			box.Opacity(a)
		}
	}
	box.Children(func() {
		switch {
		case item.Task != parser.NoTask:
			size := th.em(0.95)
			lineH := th.FontSize * th.LineHeight * 1.2
			checked := item.Task == parser.Checked
			cb := ui.Box(c).Size(size, size).Radius(max(3, size/5)).Margin(max(0, (lineH-size)/2-1), 0, 0, 0).Role(ui.RoleCheckBox).Checked(checked)
			if checked {
				cb.Background(th.Checkbox).Draw(func(p *ui.Painter, r ui.Rect) {
					path := &ui.Path{}
					path.MoveTo(r.X+r.W*0.25, r.Y+r.H*0.52)
					path.LineTo(r.X+r.W*0.43, r.Y+r.H*0.7)
					path.LineTo(r.X+r.W*0.76, r.Y+r.H*0.32)
					p.StrokePath(path, max(1.5, r.W/9), tickColor(th.Checkbox))
				})
			} else {
				cb.Border(1, th.Muted)
			}
		case list.Ordered:
			ui.Text(c, itoa(n)+string(list.Marker)).TextColor(th.Marker).Width(width - th.em(0.4)).TextAlign(ui.End).FontFeatures("tnum").NoWrap()
		case th.DiscBullets:
			sp := discMarker(th.Font, th.FontSize, th.Marker, width)
			ui.RichText(c, sp).Width(width).DrawObjects(func(pa *ui.Painter, _ int, r ui.Rect) { drawOutsideDisc(pa, r, &sp) })
		default:
			bullets := [...]string{"•", "◦", "▪"}
			ui.Text(c, bullets[min(depth, 2)]).TextColor(th.Marker).Width(width - th.em(0.5)).TextAlign(ui.Center)
		}
	})
}

// numberNotes numbers the footnotes by the order of their first
// references, as GitHub does, then those no text refers to by the order
// of their definitions.
func (st *viewState) numberNotes() {
	clear(st.notes)
	d := st.doc
	var defined map[string]bool
	for i := 1; i < d.Len(); i++ {
		if b := d.Block(i); b.Kind == parser.FootnoteDefinition {
			if defined == nil {
				defined = map[string]bool{}
			}
			defined[parser.NormalizeLabel(b.Label())] = true
		}
	}
	if defined == nil {
		return
	}
	if st.notes == nil {
		st.notes = map[string]int{}
	}
	n := 0
	number := func(key string) {
		if _, ok := st.notes[key]; !ok && defined[key] {
			n++
			st.notes[key] = n
		}
	}
	for i := 1; i < d.Len(); i++ {
		for _, in := range d.Inlines(i) {
			if in.Kind == parser.FootnoteRef {
				number(parser.NormalizeLabel(in.Text))
			}
		}
	}
	for i := 1; i < d.Len(); i++ {
		if b := d.Block(i); b.Kind == parser.FootnoteDefinition {
			number(parser.NormalizeLabel(b.Label()))
		}
	}
}

func (st *viewState) noteNumber(label string) int { return st.notes[parser.NormalizeLabel(label)] }

// footnotes builds the footnotes, below a rule, in order.
func (st *viewState) footnotes(c *ui.Context) {
	if len(st.notes) == 0 {
		return
	}
	d := st.doc
	th := &st.th
	ui.Box(c).Height(1).Background(th.Rule).AlignSelf(ui.Stretch).Margin(th.em(1.2), 0, th.em(0.6), 0)
	base := spanStyle{color: th.Muted, size: th.em(0.875)}
	// By their numbers; a label defined twice shows its first.
	defs := make([]int, len(st.notes)+1)
	for i := d.Len() - 1; i >= 1; i-- {
		if b := d.Block(i); b.Kind == parser.FootnoteDefinition {
			defs[st.notes[parser.NormalizeLabel(b.Label())]] = i
		}
	}
	for num, i := range defs {
		if num == 0 || i == 0 {
			continue
		}
		row := ui.Row(c).AlignItems(ui.Start).Margin(th.em(0.25), 0, 0, 0)
		if st.scrollTo == i {
			row.ScrollIntoView()
			st.scrollTo = -1
		}
		row.Children(func() {
			ui.Text(c, itoa(num)+".").TextColor(th.Muted).FontSize(th.em(0.875)).Width(th.em(1.6)).Shrink(0).Unselectable()
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).TextColor(th.Muted).Children(func() { st.blocks(c, i, false, base) })
		})
	}
}
