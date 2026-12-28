package app

import (
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Cite in an agent's chat, as in Alma's own (ct_cite.go): Quote on a
// selection in the agent's reply, or Reply on a reply's hover actions,
// puts the passage over the composer as the same card, with the × that
// drops it. The agent reads only text, so the message carries it as a
// Markdown quote in front of what was typed ("> passage", a blank line,
// the text), which every agent understands.
//
// The chat reads the cite back from that text alone: a message you sent
// that opens with a quote shows it as the card, its context taken from
// the earlier reply the passage is found in, and a click scrolls there
// and lights the passage up. A quote found nowhere is the card without
// the jump. What this window sent remembers which showing of the passage
// was picked (citeRefs), for a passage the reply says twice.
//
// The composer holds several cites, as Antigravity's chat does: each
// Quote or Reply adds a card under the last (the same passage once), each
// with its own ×, so a reply can be answered point by point. They go out
// as consecutive quotes in the order they were added, and a sent message
// that opens with several shows a card for each.

// hdcCite is a pending cite: the card's text (MessageID is the reply's
// item id) and which showing of the passage in that reply it is.
type hdcCite struct {
	ct  msgCite
	occ int
	id  int // the card's key in the composer
}

var hdcCiteSeq int

// addCite puts cs under the composer's other cites, unless the same
// showing of the same passage is there already; the composer takes the
// focus either way.
func (d *hdcDraft) addCite(cs *hdcCite) {
	d.focus = true
	if cs == nil {
		return
	}
	for _, x := range d.cites {
		if x.ct.MessageID == cs.ct.MessageID && x.ct.Text == cs.ct.Text && x.occ == cs.occ {
			return
		}
	}
	hdcCiteSeq++
	cs.id = hdcCiteSeq
	d.cites = append(d.cites, cs)
}

// dropCite takes cs off the composer.
func (d *hdcDraft) dropCite(cs *hdcCite) {
	out := d.cites[:0:0]
	for _, x := range d.cites {
		if x != cs {
			out = append(out, x)
		}
	}
	d.cites = out
}

// hdcCiteRef is where a quote this window sent came from.
type hdcCiteRef struct {
	id  string
	occ int
}

// hdcCiteHit is a sent message's cite as found in the chat.
type hdcCiteHit struct {
	key    string
	ct     msgCite
	occ    int
	listed bool
}

// hdcCiteFlash is a jump's mark on its source.
type hdcCiteFlash struct {
	id       string
	ct       msgCite
	occ      int
	start    time.Time // when the mark began; zero until the view moved
	scrolled bool
	tries    int
	groupB   ui.Rect // the source's group, for a passage nothing marked
	focused  bool    // the focus moved to the source (ctFocusSource)
}

// hdcCiteNorm is s's letters and digits, as they are, with where each is
// in s (in runes): what a rendered paragraph and its Markdown agree on.
func hdcCiteNorm(s string) (norm []rune, at []int) {
	i := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			norm = append(norm, r)
			at = append(at, i)
		}
		i++
	}
	return norm, at
}

// hdcRunesIndexAll is every place n starts in h, overlaps apart.
func hdcRunesIndexAll(h, n []rune) []int {
	var out []int
	if len(n) == 0 {
		return nil
	}
	for i := 0; i+len(n) <= len(h); i++ {
		match := true
		for k := range n {
			if h[i+k] != n[k] {
				match = false
				break
			}
		}
		if match {
			out = append(out, i)
			i += len(n) - 1
		}
	}
	return out
}

var (
	hdcCiteFenceRe  = lazyre.New("(?m)^[ \t]*(```|~~~).*$")
	hdcCiteImageRe  = lazyre.New(`!\[[^\]]*\]\([^)]*\)`)
	hdcCiteLinkRe   = lazyre.New(`\[([^\]]+)\]\([^)]*\)`)
	hdcCiteLeadRe   = lazyre.New(`(?m)^[ \t]*(#{1,6}|>|[-*+]|\d+[.)])[ \t]+`)
	hdcCiteMarkRepl = strings.NewReplacer("**", "", "`", "", "~~", "")
)

// hdcCitePlain is a reply's Markdown as it reads: no fences, markers,
// emphasis or link targets (whose letters would break a passage's run).
func hdcCitePlain(md string) string {
	s := strings.ReplaceAll(md, "\r\n", "\n")
	s = hdcCiteFenceRe.ReplaceAllString(s, "")
	s = hdcCiteImageRe.ReplaceAllString(s, "")
	s = hdcCiteLinkRe.ReplaceAllString(s, "$1")
	for range 2 { // "> - item"
		s = hdcCiteLeadRe.ReplaceAllString(s, "")
	}
	return hdcCiteMarkRepl.Replace(s)
}

// hdcCiteQuoteNorm is what a passage is looked for by: its letters and
// digits, a cut one's "…" aside.
func hdcCiteQuoteNorm(quote string) []rune {
	q, _ := hdcCiteNorm(strings.TrimSuffix(strings.TrimSpace(quote), "…"))
	return q
}

// hdcCiteSend is the message for text with quote cited: the passage as a
// Markdown quote, a blank line, then the text.
func hdcCiteSend(quote, text string) string {
	q := hdcQuoteInto("", quote)
	if t := strings.TrimSpace(text); t != "" {
		return q + t
	}
	return strings.TrimRight(q, "\n")
}

// hdcCitesSend is the message for text with every cite in cites, in
// order: each passage as its own Markdown quote, then the text.
func hdcCitesSend(cites []*hdcCite, text string) string {
	var b strings.Builder
	for _, cs := range cites {
		b.WriteString(hdcQuoteInto("", cs.ct.Text))
	}
	if t := strings.TrimSpace(text); t != "" {
		return b.String() + t
	}
	return strings.TrimRight(b.String(), "\n")
}

// hdcCiteSplitAll reads a sent message as hdcCitesSend wrote it: every
// quote it opens with (quotes apart by blank lines) and the text after.
func hdcCiteSplitAll(text string) (quotes []string, rest string, ok bool) {
	rest = text
	for {
		q, r, found := hdcCiteSplit(rest)
		if !found {
			break
		}
		quotes, rest = append(quotes, q), r
	}
	if len(quotes) == 0 {
		return nil, "", false
	}
	return quotes, rest, true
}

// hdcCiteSplit reads a sent message as hdcCiteSend wrote it: the quote it
// opens with and the text after; ok is false when it opens otherwise.
func hdcCiteSplit(text string) (quote, rest string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(strings.TrimLeft(text, " \t\r\n"), "\r\n", "\n"), "\n")
	var q []string
	i := 0
	for ; i < len(lines); i++ {
		l := strings.TrimLeft(lines[i], " ")
		if !strings.HasPrefix(l, ">") {
			break
		}
		q = append(q, strings.TrimPrefix(l[1:], " "))
	}
	quote = strings.TrimSpace(strings.Join(q, "\n"))
	if quote == "" {
		return "", "", false
	}
	return quote, strings.TrimSpace(strings.Join(lines[i:], "\n")), true
}

// hdcCiteRefKey is citeRefs' key for a quote.
func hdcCiteRefKey(quote string) string { return string(hdcCiteQuoteNorm(quote)) }

// hdcCiteItemText is the citable body of an assistant reply or user message
// (empty for other kinds). User bubbles strip board context and leading cites.
func hdcCiteItemText(it *herdr.ChatItem) string {
	switch it.Kind {
	case herdr.KindAssistant:
		return it.Text
	case herdr.KindUser:
		if it.Queued || relayNoteOf(it.Text) != nil {
			return ""
		}
		shown, _ := bdSplitContext(hdcDisplayQueued(hdcUserText(it.Text)))
		if _, rest, cited := hdcCiteSplitAll(shown); cited {
			return rest
		}
		return shown
	}
	return ""
}

// hdcCiteLocate finds quote in the replies or messages before items[upto]: the
// one ref names when it holds that showing, else the nearest that holds the
// passage (its first showing). A cut quote ("…") is looked for by its head.
func hdcCiteLocate(items []herdr.ChatItem, upto int, quote string, ref *hdcCiteRef) (idx, occ int, ok bool) {
	q := hdcCiteQuoteNorm(quote)
	if len(q) < 2 {
		return -1, 0, false
	}
	upto = min(max(upto, 0), len(items))
	count := func(i int, q []rune) int {
		src := hdcCiteItemText(&items[i])
		if src == "" {
			return 0
		}
		n, _ := hdcCiteNorm(hdcCitePlain(src))
		return len(hdcRunesIndexAll(n, q))
	}
	if ref != nil {
		for i := 0; i < upto; i++ {
			if items[i].ID == ref.id {
				if count(i, q) > ref.occ {
					return i, ref.occ, true
				}
				break
			}
		}
	}
	for i := upto - 1; i >= 0; i-- {
		if count(i, q) > 0 {
			return i, 0, true
		}
	}
	if strings.HasSuffix(strings.TrimSpace(quote), "…") && len(q) > 60 {
		head := q[:60]
		for i := upto - 1; i >= 0; i-- {
			if count(i, head) > 0 {
				return i, 0, true
			}
		}
	}
	return -1, 0, false
}

// hdcCiteContext is the card's context for showing occ of quote in a
// reply's Markdown src: the text before it in its line and after it.
func hdcCiteContext(src, quote string, occ int) (prefix, suffix string) {
	q := hdcCiteQuoteNorm(quote)
	plain := hdcCitePlain(src)
	n, at := hdcCiteNorm(plain)
	pos := hdcRunesIndexAll(n, q)
	if len(q) == 0 || occ < 0 || occ >= len(pos) {
		return "", ""
	}
	pr := []rune(plain)
	s, e := at[pos[occ]], at[pos[occ]+len(q)-1]+1
	// The passage's own punctuation either side ("(", "."): not context.
	qr := []rune(strings.TrimSpace(quote))
	for k := 0; k < len(qr) && !unicode.IsLetter(qr[k]) && !unicode.IsDigit(qr[k]) && s > 0 && pr[s-1] == qr[k]; k++ {
		s--
	}
	for k := len(qr) - 1; k >= 0 && !unicode.IsLetter(qr[k]) && !unicode.IsDigit(qr[k]) && e < len(pr) && pr[e] == qr[k]; k-- {
		e++
	}
	before, after := string(pr[:s]), string(pr[e:])
	if k := strings.LastIndex(before, "\n"); k >= 0 {
		before = before[k+1:]
	}
	if k := strings.Index(after, "\n"); k >= 0 {
		after = after[:k]
	}
	return ctPrefix(before, ctContextRunes), ctSuffix(after, ctContextRunes)
}

// hdcCiteOcc is which showing of q in the reply src a selection holds,
// from the text of its first paragraph before it (pre) and its last after
// it (post); where those fit more than one (a paragraph said twice), the
// one nearest frac, how far down the reply the selection is (0 to 1; <0
// unknown).
func hdcCiteOcc(src string, q []rune, pre, post string, frac float32) int {
	n, _ := hdcCiteNorm(hdcCitePlain(src))
	pos := hdcRunesIndexAll(n, q)
	if len(pos) < 2 {
		return 0
	}
	pn, _ := hdcCiteNorm(pre)
	sn, _ := hdcCiteNorm(post)
	ends := func(i int) bool { return len(pn) <= pos[i] && string(n[pos[i]-len(pn):pos[i]]) == string(pn) }
	starts := func(i int) bool {
		e := pos[i] + len(q)
		return e+len(sn) <= len(n) && string(n[e:e+len(sn)]) == string(sn)
	}
	var fit []int
	for _, test := range []func(int) bool{func(i int) bool { return ends(i) && starts(i) }, ends} {
		for i := range pos {
			if test(i) {
				fit = append(fit, i)
			}
		}
		if len(fit) > 0 {
			break
		}
	}
	if len(fit) == 0 {
		return 0
	}
	best := fit[0]
	if frac >= 0 {
		dist := func(i int) float32 {
			d := float32(pos[i]+len(q)/2)/float32(len(n)) - frac
			return max(d, -d)
		}
		for _, i := range fit[1:] {
			if dist(i) < dist(best) {
				best = i
			}
		}
	}
	return best
}

// hdcCiteFromSel is the cite a Quote of text (the selection's parts, over
// r on screen) makes, when it is in a reply or user message; nil when
// it is elsewhere (a tool's output).
func (a *App) hdcCiteFromSel(ps *hdcPaneSt, text string, parts []ui.SelectedText, r ui.Rect) *hdcCite {
	q := hdcCiteQuoteNorm(text)
	if len(q) == 0 {
		return nil
	}
	best, area := -1, float32(-1)
	for i := range ps.citeItems {
		it := &ps.citeItems[i]
		src := hdcCiteItemText(it)
		if src == "" {
			continue
		}
		n, _ := hdcCiteNorm(hdcCitePlain(src))
		if len(hdcRunesIndexAll(n, q)) == 0 {
			continue
		}
		ov := float32(0)
		if rr, ok := ps.citeRects[it.ID]; ok {
			ov = x1RectOverlap(rr, r)
		}
		if ov >= area { // the message under the selection; the latest of those that hold it
			best, area = i, ov
		}
	}
	if best < 0 {
		return nil
	}
	it := &ps.citeItems[best]
	src := hdcCiteItemText(it)
	pre, post := "", ""
	if len(parts) > 0 {
		first, last := parts[0], parts[len(parts)-1]
		fr, lr := []rune(first.Text), []rune(last.Text)
		pre = string(fr[:min(max(first.Start, 0), len(fr))])
		post = string(lr[min(max(last.End, 0), len(lr)):])
	}
	frac := float32(-1)
	if rr, ok := ps.citeRects[it.ID]; ok && rr.H > 0 && r.H > 0 {
		frac = min(max((r.Y+r.H/2-rr.Y)/rr.H, 0), 1)
	}
	occ := hdcCiteOcc(src, q, pre, post, frac)
	return hdcCiteMake(it, text, occ, parts)
}

// hdcCiteMake is the cite of showing occ of text in message it.
func hdcCiteMake(it *herdr.ChatItem, text string, occ int, parts []ui.SelectedText) *hdcCite {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > ctTextMax {
		text = string(r[:ctTextMax-1]) + "…"
	}
	pre, suf := hdcCiteContext(hdcCiteItemText(it), text, occ)
	if pre == "" && suf == "" && len(parts) > 0 {
		pre, suf = ctContext(parts)
	}
	return &hdcCite{ct: msgCite{MessageID: it.ID, Text: text, Prefix: pre, Suffix: suf}, occ: occ}
}

// hdcCiteReply is Reply on a reply or sent message: the composer cites it
// whole (as Alma's chat quotes a message: its excerpt).
func (a *App) hdcCiteReply(s *hdcState, ps *hdcPaneSt, it *herdr.ChatItem) {
	ex := n3aReplyExcerpt(hdcCitePlain(hdcCiteItemText(it)))
	if ex == "" {
		return
	}
	s.draft(ps.key).addCite(&hdcCite{ct: msgCite{MessageID: it.ID, Text: ex}})
}

// hdcCiteIndex is where id is in the chat's items, or -1.
func hdcCiteIndex(items []herdr.ChatItem, id string) int {
	for i := range items {
		if items[i].ID == id {
			return i
		}
	}
	return -1
}

// hdcCiteHitFor is the cite the message it opens with quote shows, found
// again only when the chat changed.
func (a *App) hdcCiteHitFor(ps *hdcPaneSt, it *herdr.ChatItem, quote string) *hdcCiteHit {
	items := ps.citeItems
	first := ""
	if len(items) > 0 {
		first = items[0].ID
	}
	key := it.ID + "\x00" + quote + "\x00" + first + "\x00" + strconv.Itoa(len(items))
	at := it.ID + "\x00" + quote // a message can open with several
	if h := ps.citeHits[at]; h != nil && h.key == key {
		return h
	}
	upto := hdcCiteIndex(items, it.ID)
	if upto < 0 {
		upto = len(items)
	}
	var ref *hdcCiteRef
	if r, ok := ps.citeRefs[hdcCiteRefKey(quote)]; ok {
		ref = &r
	}
	h := &hdcCiteHit{key: key, ct: msgCite{Text: quote}}
	if idx, occ, ok := hdcCiteLocate(items, upto, quote, ref); ok {
		h.ct.MessageID, h.occ, h.listed = items[idx].ID, occ, true
		h.ct.Prefix, h.ct.Suffix = hdcCiteContext(hdcCiteItemText(&items[idx]), quote, occ)
	}
	if ps.citeHits == nil {
		ps.citeHits = map[string]*hdcCiteHit{}
	}
	ps.citeHits[at] = h
	return h
}

// hdcCiteCard is cite i at the top of a sent message's bubble.
func (a *App) hdcCiteCard(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem, quote string, i int) ui.Element {
	h := a.hdcCiteHitFor(ps, it, quote)
	key := "hdc-cite"
	if i > 0 {
		key += "-" + strconv.Itoa(i)
	}
	card := ctCardView(c, p, key, &h.ct, p.Foreground, h.listed, "")
	if h.listed && card.Clicked() {
		a.hdcCiteJump(ps, h.ct, h.occ)
	}
	return card
}

// hdcCitePending is one of the composer's cites, over its text.
func (a *App) hdcCitePending(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, d *hdcDraft, cs *hdcCite) {
	ctPendingBar(c, p, func() {
		listed := hdcCiteIndex(ps.citeItems, cs.ct.MessageID) >= 0
		if ctCardView(c, p, "hdc-cite-pending", &cs.ct, p.Foreground, listed, "").Clicked() && listed {
			a.hdcCiteJump(ps, cs.ct, cs.occ)
		}
	}, func() {
		d.dropCite(cs)
		d.focus = true
	})
}

// hdcCiteSent notes where a sent quote came from, for its card.
func hdcCiteSent(ps *hdcPaneSt, cs *hdcCite) {
	if ps.citeRefs == nil {
		ps.citeRefs = map[string]hdcCiteRef{}
	}
	ps.citeRefs[hdcCiteRefKey(cs.ct.Text)] = hdcCiteRef{id: cs.ct.MessageID, occ: cs.occ}
}

// hdcCiteJump starts the jump to a cite's source: the passage's paragraph
// (or the reply) scrolls into view and the passage lights up.
func (a *App) hdcCiteJump(ps *hdcPaneSt, ct msgCite, occ int) {
	ps.citeFlash = &hdcCiteFlash{id: ct.MessageID, ct: ct, occ: occ}
	ps.following = false
}

// hdcCiteScroll brings b (on screen) into the chat's view, a third of the
// way down, unless it is in view already; the mark starts with the move.
func hdcCiteScroll(c *ui.Context, ps *hdcPaneSt, b ui.Rect, room float32) {
	f := ps.citeFlash
	if f == nil || f.scrolled || b.H <= 0 {
		return
	}
	f.scrolled, f.start = true, c.Now()
	sc := &ps.scroll
	view := sc.Bounds(c)
	if b.Y >= view.Y+room && b.Y+min(b.H, view.H/2) <= view.Y+view.H-room {
		return
	}
	y := min(sc.Y, sc.MaxY)
	to := min(max(0, y+b.Y-view.Y-view.H/3), sc.MaxY)
	if b.H > view.H*2/3 {
		to = min(max(0, y+b.Y-view.Y-room), sc.MaxY)
	}
	ps.following = false
	sc.ScrollTo(0, to, ui.Animation{Duration: 280 * time.Millisecond, Ease: hdcEaseInOut})
}

// hdcCiteMarkMD lights the cited passage up in reply id's Markdown while
// its jump's mark plays (unless find in chat holds the highlights): the
// showing the cite picked, counted through the reply's paragraphs.
func (a *App) hdcCiteMarkMD(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, o *markdown.Options, id string) func() {
	f := ps.citeFlash
	if f == nil || f.id != id || id == "" || o.Highlight != nil {
		return func() {}
	}
	var k float32
	if !f.start.IsZero() {
		var done bool
		if k, done = ctMarkLevel(c.Now().Sub(f.start)); done {
			return func() {}
		}
	}
	bg := ctMarkBg(p, k)
	q := hdcCiteQuoteNorm(f.ct.Text)
	multi := strings.Contains(strings.TrimSpace(f.ct.Text), "\n")
	lines := ctMarkLines(&f.ct)
	pre := strings.TrimPrefix(f.ct.Prefix, "…")
	seen := 0
	o.Highlight = func(_ *parser.Document, _ int, text string) []markdown.Highlight {
		if multi {
			return ctMarkRanges(text, lines, pre, bg)
		}
		if s, e, ok := hdcCiteMarkAt(text, q, f.occ, &seen); ok {
			return []markdown.Highlight{{Start: s, End: e, Background: bg}}
		}
		return nil
	}
	o.Highlighted = func(c *ui.Context, _ int, el ui.Element) {
		hdcCiteScroll(c, ps, el.Bounds(), 13+a.hdcFindRoom(ps))
	}
	return func() { o.Highlight, o.Highlighted = nil, nil }
}

// hdcCiteMarkAt is the runes of paragraph text the mark takes: showing
// occ of q in the reply, seen being the showings of the paragraphs
// before it (and then this one's too).
func hdcCiteMarkAt(text string, q []rune, occ int, seen *int) (start, end int, ok bool) {
	n, at := hdcCiteNorm(text)
	pos := hdcRunesIndexAll(n, q)
	i := occ - *seen
	*seen += len(pos)
	if i < 0 || i >= len(pos) {
		return 0, 0, false
	}
	return at[pos[i]], at[pos[i]+len(q)-1] + 1, true
}

// hdcCiteRow is the source's group while the jump plays: a soft pulse
// behind it, as Alma's chat's row; it notes where the group is, for a
// passage no paragraph marked (in a code block).
func hdcCiteRow(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, id string, row ui.Element) {
	ctKeepFocus(row) // ct_cite.go
	if ps.jumpFlashID == id {
		if !uxApplyImpactRim(c, p, row, time.Since(ps.jumpFlashAt), 9.75) {
			ps.jumpFlashID = ""
		}
	}
	f := ps.citeFlash
	if f == nil || f.id != id {
		return
	}
	f.groupB = row.Bounds()
	if f.start.IsZero() {
		return
	}
	if !f.focused {
		f.focused = true
		ctFocusSource(c, row) // ct_cite.go: screen readers follow the focus there
	}
	uxApplyImpactRim(c, p, row, c.Now().Sub(f.start), 9.75)
}

// hdcCiteTick runs the jump after the chat built: the reply itself when
// no paragraph took the mark, the frames while it plays, its end.
func (a *App) hdcCiteTick(c *ui.Context, ps *hdcPaneSt) {
	f := ps.citeFlash
	if f == nil {
		return
	}
	if !f.scrolled {
		f.tries++
		if f.tries > 2 && f.groupB.H > 0 {
			hdcCiteScroll(c, ps, ui.Rect{X: f.groupB.X, Y: f.groupB.Y, W: f.groupB.W, H: 1}, 13+a.hdcFindRoom(ps))
		} else if f.tries > 60 {
			ps.citeFlash = nil // the source left the chat
			return
		}
		c.AnimationFrame()
		return
	}
	if _, done := ctMarkLevel(c.Now().Sub(f.start)); done {
		ps.citeFlash = nil
		return
	}
	c.AnimationFrame()
}
