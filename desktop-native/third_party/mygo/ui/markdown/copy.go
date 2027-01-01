package markdown

import (
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"weak"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// Copying: as text, a view joins its paragraphs with blank lines, a code
// block's lines and a tight list's items with newlines and a table's
// cells with tabs; as Markdown, it copies the source between the
// selection's ends, with the syntax of emphasis, code and links cut by
// them completed.

func (st *viewState) elem(id uint64) (elemInfo, bool) {
	for _, e := range st.elems {
		if e.id == id {
			return e, true
		}
	}
	return elemInfo{}, false
}

// objectViews holds, by element ID, the view of each paragraph built
// with objects, for PartText; weakly, so that a view gone is let go
// (alma patch).
var objectViews struct {
	sync.Mutex
	m     map[uint64]weak.Pointer[viewState]
	added int
}

// noteObjects notes that the paragraph element id of st has objects.
func noteObjects(id uint64, st *viewState) {
	v := &objectViews
	v.Lock()
	defer v.Unlock()
	if v.m == nil {
		v.m = map[uint64]weak.Pointer[viewState]{}
	}
	if w, ok := v.m[id]; ok && w.Value() == st {
		return
	}
	v.m[id] = weak.Make(st)
	if v.added++; v.added > 4096 && v.added > 2*len(v.m) {
		v.added = 0
		for k, w := range v.m {
			if w.Value() == nil {
				delete(v.m, k)
			}
		}
	}
}

// PartText returns the selected runes of a paragraph as copying them
// gives them: the objects a View draws in place of text, as its emoji
// and math (InlineEmoji, InlineMath), as their source, 😀 and $x$, not
// U+FFFC. A part of other text is its runes (alma patch).
func PartText(p ui.SelectedText) string {
	if strings.ContainsRune(p.Text, '\uFFFC') {
		v := &objectViews
		v.Lock()
		w, ok := v.m[p.ID]
		v.Unlock()
		if st := w.Value(); ok && st != nil {
			if inf, ok := st.elem(p.ID); ok {
				var b strings.Builder
				st.writeText(&b, inf, p)
				return b.String()
			}
		}
	}
	return strings.ReplaceAll(runeSlice(p.Text, p.Start, p.End), "\uFFFC", "")
}

// PartsText returns PartText of each of parts, those that open a list's
// items with their markers, "3. " and "\u2022 ", which stand outside the
// text (alma patch).
func PartsText(parts []ui.SelectedText) []string {
	out := make([]string, len(parts))
	several := severalParts(parts)
	for k, p := range parts {
		out[k] = PartText(p)
		if !several || p.Start != 0 || p.End <= 0 {
			continue
		}
		v := &objectViews
		v.Lock()
		w := v.m[p.ID]
		v.Unlock()
		if st := w.Value(); st != nil {
			if inf, ok := st.elem(p.ID); ok {
				out[k] = inf.mark + out[k]
			}
		}
	}
	return out
}

// severalParts reports whether the selection takes in text of more than
// one element. Only then do the outside markers of a list's items come
// with them: a word of an item, or the item alone, is what is selected.
func severalParts(parts []ui.SelectedText) bool {
	n := 0
	for _, p := range parts {
		if p.End > p.Start {
			n++
		}
	}
	return n > 1
}

// copyText returns the text of the selected parts.
func (st *viewState) copyText(parts []ui.SelectedText) string {
	var b strings.Builder
	var prev elemInfo
	several := severalParts(parts)
	for k, p := range parts {
		inf, ok := st.elem(p.ID)
		if k > 0 {
			if ok {
				b.WriteString(st.separator(prev, inf))
			} else {
				b.WriteString("\n")
			}
		}
		if ok {
			if several && p.Start == 0 && p.End > 0 {
				b.WriteString(inf.mark)
			}
			st.writeText(&b, inf, p)
		} else {
			b.WriteString(runeSlice(p.Text, p.Start, p.End))
		}
		prev = inf
	}
	return b.String()
}

// writeText writes the text of a selected part, with the source of the
// math drawn as objects, as $x_i$, in place of their characters.
func (st *viewState) writeText(b *strings.Builder, inf elemInfo, p ui.SelectedText) {
	text := runeSlice(p.Text, p.Start, p.End)
	r := p.Start
	if inf.disc {
		// A list item's disc is an object: it copies as "• ", and the
		// paragraph's own runes count from after it.
		if p.Start == 0 && strings.HasPrefix(text, "\uFFFC") {
			b.WriteString("\u2022 ")
			text = text[len("\uFFFC"):]
			r++
		}
		r--
	}
	if inf.line > -1 && st.doc.Block(inf.block).Kind == parser.CodeBlock {
		b.WriteString(st.codeText(inf, p.Start, p.End))
		return
	}
	if inf.line != -1 || inf.block >= len(st.paras) || !st.paras[inf.block].ok || len(st.paras[inf.block].p.objects) == 0 {
		b.WriteString(strings.ReplaceAll(text, "\uFFFC", ""))
		return
	}
	objects := st.paras[inf.block].p.objects
	src := st.doc.Source()
	for _, c := range text {
		k, found := slices.BinarySearchFunc(objects, r, func(o mathObject, r int) int { return o.rune - r })
		if found && c == '\uFFFC' && objects[k].end <= len(src) {
			b.WriteString(src[objects[k].src:objects[k].end])
		} else if c != '\uFFFC' {
			b.WriteRune(c)
		}
		r++
	}
}

// copyData returns the selection as Copy puts it on the clipboard: as
// text, as HTML and as Markdown.
func (st *viewState) copyData(parts []ui.SelectedText) transfer.Data {
	md := st.copyMarkdown(parts)
	d := parser.New(st.doc.Extensions())
	d.Set(md)
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(st.copyText(parts))),
		transfer.Bytes(transfer.HTML, []byte(`<meta charset="utf-8">`+d.HTML())),
		transfer.Bytes(transfer.Markdown, []byte(md)),
	))
}

// markdownData returns Markdown as Copy as Markdown puts it on the
// clipboard: as text, and as Markdown.
func markdownData(md string) transfer.Data {
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(md)),
		transfer.Bytes(transfer.Markdown, []byte(md)),
	))
}

func runeSlice(s string, from, to int) string {
	i, n := 0, 0
	a, z := len(s), len(s)
	for i < len(s) {
		if n == from {
			a = i
		}
		if n == to {
			z = i
			break
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
		n++
	}
	if from >= n && a == len(s) {
		a = len(s)
	}
	return s[a:max(a, z)]
}

// separator returns what goes between the text of two blocks copied.
func (st *viewState) separator(a, b elemInfo) string {
	d := st.doc
	if a.block == b.block {
		return "\n"
	}
	ab, bb := d.Block(a.block), d.Block(b.block)
	if ab.Kind == parser.TableCell && bb.Kind == parser.TableCell {
		if ab.Parent == bb.Parent {
			return "\t"
		}
		return "\n"
	}
	// Items of the same tight list.
	if l := st.listOf(b.block); l > 0 && d.Block(l).Tight && st.listOf(a.block) == l || st.listOf(a.block) > 0 && d.Block(st.listOf(a.block)).Tight && st.within(b.block, st.listOf(a.block)) {
		return "\n"
	}
	return "\n\n"
}

// listOf returns the nearest list around block i, or 0.
func (st *viewState) listOf(i int) int {
	for p := st.doc.Block(i).Parent; p > 0; p = st.doc.Block(p).Parent {
		if st.doc.Block(p).Kind == parser.List {
			return p
		}
	}
	return 0
}

func (st *viewState) within(i, anc int) bool {
	for p := st.doc.Block(i).Parent; p >= 0; p = st.doc.Block(p).Parent {
		if p == anc {
			return true
		}
	}
	return false
}

// codeText returns the source of shown runes from to to of a chunk of
// code lines: its tabs, not the spaces they show as.
func (st *viewState) codeText(inf elemInfo, from, to int) string {
	d := st.doc
	n := min(inf.line+chunkLines, d.LineCount(inf.block))
	var b strings.Builder
	r := 0 // the shown rune line k starts at
	for k := inf.line; k < n; k++ {
		line, _ := d.Line(inf.block, k)
		w := codeWidth(line)
		if k > inf.line && from < r && to >= r {
			b.WriteString("\n") // the newline before line k
		}
		if from <= r+w && to >= r {
			a := codeRune(line, max(from-r, 0), false)
			z := codeRune(line, min(to-r, w), true)
			b.WriteString(runeSlice(line, a, max(a, z)))
		}
		r += w + 1
	}
	return b.String()
}

// srcAt returns the source offset of rune r of an element's text, for
// the end of a selection when end.
func (st *viewState) srcAt(inf elemInfo, r int, end bool) int {
	d := st.doc
	b := d.Block(inf.block)
	switch b.Kind {
	case parser.CodeBlock, parser.HTMLBlock, parser.MathBlock:
		// Lines from inf.line on, each followed by a newline.
		n := d.LineCount(inf.block)
		for k := max(inf.line, 0); k < n; k++ {
			line, at := d.Line(inf.block, k)
			c := utf8.RuneCountInString(line)
			if b.Kind == parser.CodeBlock {
				// Shown with its tabs as spaces.
				if w := codeWidth(line); r <= w || k == n-1 {
					r = codeRune(line, r, end)
				} else {
					r -= w + 1
					continue
				}
			}
			if r <= c || k == n-1 {
				// Spaces standing for a tab partly taken by indentation
				// are not the source's.
				pad := linePad(d.Source(), line, at)
				off := at
				for j := pad; j < r && off < len(d.Source()); j++ {
					_, w := utf8.DecodeRuneInString(d.Source()[off:])
					off += w
				}
				return off
			}
			r -= c + 1
		}
		return b.Start
	}
	if inf.block < len(st.paras) && st.paras[inf.block].ok {
		return st.paras[inf.block].p.sourceAt(d.Source(), r, end)
	}
	return b.Start
}

// copyMarkdown returns the Markdown of the selected parts, or of the
// whole document when none is selected.
func (st *viewState) copyMarkdown(parts []ui.SelectedText) string {
	d := st.doc
	if len(parts) == 0 {
		return d.Source()
	}
	// Text no block shows — an alert's title — is no source: a selection
	// that takes it in starts or ends at the block beside it, and at its
	// edge, so the alert's marker line comes along.
	titled := false
	for len(parts) > 1 {
		if _, ok := st.elem(parts[0].ID); ok {
			break
		}
		parts, titled = parts[1:], true
	}
	for len(parts) > 1 {
		if _, ok := st.elem(parts[len(parts)-1].ID); ok {
			break
		}
		parts = parts[:len(parts)-1]
	}
	first, last := parts[0], parts[len(parts)-1]
	fi, ok1 := st.elem(first.ID)
	li, ok2 := st.elem(last.ID)
	if !ok1 || !ok2 {
		return st.copyText(parts)
	}
	fb, lb := d.Block(fi.block), d.Block(li.block)
	a := st.srcAt(fi, first.Start, false)
	b := st.srcAt(li, last.End, true)
	atStart := titled || first.Start == 0 && fi.line <= 0
	atEnd := last.End >= utf8.RuneCountInString(last.Text)
	if lb.Kind == parser.CodeBlock && atEnd {
		// Only the last chunk of lines ends the block.
		atEnd = li.line+chunkLines >= d.LineCount(li.block)
	}
	// From a block's start, or to its end, its syntax too: a heading's #,
	// a list's marker, a quote's >, a table row's pipes, a code block's
	// fences when it is selected whole.
	switch {
	case !atStart:
	case fb.Kind == parser.TableCell:
		// A row's pipes go with it when cells after it are selected too.
		if fi.block == fb.Parent+1 && li.block != fi.block {
			a = lineStartOf(d.Source(), fb.Start)
		}
	case fb.Kind == parser.CodeBlock:
		if fb.Fenced && atEnd && fi.block == li.block {
			a = lineStartOf(d.Source(), fb.Start)
		}
	default:
		a = lineStartOf(d.Source(), st.alertStart(fi.block))
	}
	switch {
	case !atEnd:
	case lb.Kind == parser.TableCell:
		if lb.Next == d.Block(lb.Parent).Next && li.block != fi.block {
			b = lineEndOf(d.Source(), lb.End)
		}
	case lb.Kind == parser.CodeBlock:
		if lb.Fenced && !lb.Open && atStart && fi.block == li.block {
			b = lb.End
		}
	default:
		b = lineEndOf(d.Source(), lb.End)
	}
	if b < a {
		a, b = b, a
	}
	prefix := st.openAt(fi.block, a)
	suffix := st.closeAt(li.block, b)
	return prefix + d.Source()[a:b] + suffix
}

// alertStart returns where block i starts, or, when it opens a GitHub
// alert (its first block, or the first of that one's), the alert's start:
// copying an alert from its first word keeps its > [!WARNING] line, as
// copying it whole does (after T3Code #35932).
func (st *viewState) alertStart(i int) int {
	d := st.doc
	for j := i; ; {
		p := d.Block(j).Parent
		if p < 0 || j != p+1 {
			return d.Block(i).Start
		}
		if d.Block(p).Kind == parser.Quote && d.Block(p).Alert != "" {
			return d.Block(p).Start
		}
		j = p
	}
}

func lineEndOf(src string, off int) int {
	for off < len(src) && src[off] != '\n' && src[off] != '\r' {
		off++
	}
	return off
}

// openAt returns the opening syntax of the inline spans of block i that
// offset at falls inside, outermost first.
func (st *viewState) openAt(i, at int) string {
	in := st.doc.Inlines(i)
	var b strings.Builder
	for k := range in {
		n := &in[k]
		if n.Start < at && at < n.End {
			if open := st.openSyntax(in, k); open != "" {
				b.WriteString(open)
			}
		}
	}
	return b.String()
}

// closeAt returns the closing syntax of the inline spans of block i that
// offset at falls inside, innermost first.
func (st *viewState) closeAt(i, at int) string {
	in := st.doc.Inlines(i)
	var closes []string
	for k := range in {
		n := &in[k]
		if n.Start < at && at < n.End {
			if c := st.closeSyntax(in, k); c != "" {
				closes = append(closes, c)
			}
		}
	}
	slices.Reverse(closes)
	return strings.Join(closes, "")
}

func (st *viewState) openSyntax(in []parser.Inline, k int) string {
	n := &in[k]
	src := st.doc.Source()
	switch n.Kind {
	case parser.Emphasis, parser.Strong, parser.Strikethrough, parser.Link:
		if k+1 < n.Next {
			return src[n.Start:in[k+1].Start]
		}
	case parser.Code:
		return src[n.Start:codeStart(src, n)]
	}
	return ""
}

func (st *viewState) closeSyntax(in []parser.Inline, k int) string {
	n := &in[k]
	src := st.doc.Source()
	switch n.Kind {
	case parser.Emphasis, parser.Strong, parser.Strikethrough, parser.Link:
		if k+1 < n.Next {
			// The end of its last child.
			end := in[k+1].End
			for j := k + 1; j < n.Next; j = in[j].Next {
				end = in[j].End
			}
			return src[end:n.End]
		}
	case parser.Code:
		ticks := codeStart(src, n) - n.Start
		return src[n.End-ticks : n.End]
	}
	return ""
}

// linePad returns how many spaces a code line starts with that are not
// the source's at, standing for a tab partly taken by indentation.
func linePad(src, line string, at int) int {
	pad := 0
	for pad < len(line) && line[pad] == ' ' && !strings.HasPrefix(src[at:], line[pad:]) {
		pad++
	}
	return pad
}

func lineStartOf(src string, off int) int {
	for off > 0 && src[off-1] != '\n' && src[off-1] != '\r' {
		off--
	}
	return off
}

// isEscapable reports whether a backslash escapes c: ASCII punctuation.
func isEscapable(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

func isAlnum(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
