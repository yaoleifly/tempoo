package app

import (
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Find in thread, after T3Code's ThreadFindBar: Cmd+F in an open thread
// shows a small bar over the top right of the messages. It counts the
// matches in the thread's messages, marks every one in the text, the
// current one stronger, and Enter / Shift+Enter (or the chevrons) step
// through them, scrolling each into view. Cmd+F again, with the bar's
// field focused, goes on to the search of every chat with the same words.
// The marks are bright yellow under dark text, the current one orange, and
// the current one pops once when find moves to another match (X: @JonahFu,
// who couldn't tell the matches apart in a dark theme).

var luChevronUp = lucide(`<path d="m18 15-6-6-6 6"></path>`)

// findHit is a match: the message's row in the list, its id, and which
// of the message's matches it is.
type findHit struct {
	row int
	id  string
	occ int
}

type findState struct {
	open     bool
	query    string
	thread   string
	idx      int
	focusReq bool
	focused  bool // the field had the focus last frame
	dark     bool
	lastQ    string
	hits     []findHit
	sig      string
	// bases numbers the matches as the text shows them: the first match
	// of each paragraph (message, part, block) as it is first built, in
	// order, from next.
	bases map[string]int
	next  map[string]int
	// cur is the message (and part) whose markdown is being built.
	cur, part string
	// reveal scrolls the current match into view when its paragraph
	// builds; revealKey is that paragraph's key once Highlight saw it.
	reveal    bool
	revealKey string
	// fromTop starts the next query at the thread's first match, not the
	// first one in view (ux48: a palette pick of a message match).
	fromTop bool

	// The message a search result showed (palGoTo): find starts at it, once
	// the pages before the held messages are in.
	seek    string
	seekEnd time.Time
	// hdcNow is the agent chat built this frame, hdcLast the one built
	// last frame, which ⌘F finds in (hdc_find.go).
	hdcNow, hdcLast *hdcPaneSt
	// popKey is the current match (message and which of its matches), and
	// popRun, at popAt, counts the times it changed: the mark pops once
	// each time (findPop).
	popKey string
	popRun uint64
	popAt  time.Time
}

// findFold is r as find compares it: lower case, and a curly quote as the
// straight one typed for it, so "don't" finds a reply's "don’t" (after
// T3Code #29802). One rune for one, so ranges stay put.
func findFold(r rune) rune {
	switch r {
	case '‘', '’', '‚', '‛', '′':
		return '\''
	case '“', '”', '„', '‟', '″':
		return '"'
	}
	return unicode.ToLower(r)
}

// findRanges is where q is in text, ignoring case and quote style, as rune
// ranges.
func findRanges(text, q string) [][2]int {
	qs := []rune(q)
	if len(qs) == 0 {
		return nil
	}
	for i, r := range qs {
		qs[i] = findFold(r)
	}
	ts := []rune(text)
	var out [][2]int
	for i := 0; i+len(qs) <= len(ts); {
		ok := true
		for j, r := range qs {
			if findFold(ts[i+j]) != r {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, [2]int{i, i + len(qs)})
			i += len(qs)
			continue
		}
		i++
	}
	return out
}

// findText is the text of m the bar searches: what its bubble shows.
func findText(m *api.Message) string { return n3aPlainText(m) }

// findSig changes when the matches might: another query, thread, or text.
func findSig(thread, q string, msgs []api.Message) string {
	var b strings.Builder
	b.WriteString(thread)
	b.WriteByte(0)
	b.WriteString(q)
	for i := range msgs {
		n := 0
		for k := range msgs[i].Message.Parts {
			n += len(msgs[i].Message.Parts[k].Text) + len(msgs[i].Message.Parts[k].Input)
		}
		b.WriteByte(0)
		b.WriteString(msgs[i].ID)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(n))
	}
	return b.String()
}

// findUpdate counts the matches in msgs when they may have changed.
func (a *App) findUpdate(ts *threadState, msgs []api.Message) {
	f := &a.find
	q := strings.TrimSpace(f.query)
	sig := findSig(ts.id, q, msgs)
	if sig == f.sig {
		return
	}
	queryChanged := q != f.lastQ
	if queryChanged && f.lastQ != "\x00" && f.seek != "" {
		f.seek, f.fromTop = "", false // other words were typed
	}
	f.sig, f.lastQ = sig, q
	f.bases, f.next = map[string]int{}, map[string]int{}
	var prev findHit
	if f.idx >= 0 && f.idx < len(f.hits) {
		prev = f.hits[f.idx]
	}
	f.hits = f.hits[:0]
	if q == "" {
		f.idx = 0
		return
	}
	if f.seek != "" && indexOf(msgs, f.seek) < 0 {
		f.idx = 0
		return // findSeek is fetching it
	}
	for i := range msgs {
		for k := range findRanges(findText(&msgs[i]), q) {
			f.hits = append(f.hits, findHit{row: i, id: msgs[i].ID, occ: k})
		}
	}
	if !queryChanged && !f.fromTop {
		// The text grew (a reply streams): stay on the same match.
		for i, h := range f.hits {
			if h.id == prev.id && h.occ == prev.occ {
				f.idx = i
				return
			}
		}
	}
	// A new query starts at the first match from the top of the view, as
	// a browser's find does.
	f.idx = 0
	first, last := ts.list.Visible()
	if f.fromTop {
		if len(f.hits) > 0 {
			f.fromTop = false
		}
		for i, h := range f.hits {
			if h.id == f.seek {
				f.idx = i
				break
			}
		}
		f.seek = ""
	} else if last >= first {
		for i, h := range f.hits {
			if h.row >= first {
				f.idx = i
				break
			}
		}
	}
	if len(f.hits) > 0 {
		f.reveal = true
		a.findBring(ts)
	}
}

// findBring centres the current match's message, as a browser's find
// does, unless it is whole in view (an edge would leave it under the
// bar); in a message taller than the view its paragraph then scrolls into
// view as it builds.
func (a *App) findBring(ts *threadState) {
	f := &a.find
	if f.idx < 0 || f.idx >= len(f.hits) {
		return
	}
	row := f.hits[f.idx].row
	first, last := ts.list.Visible()
	if last < first || row <= first || row >= last {
		ts.list.ScrollTo(row, ui.Center)
	}
}

func (a *App) findStep(ts *threadState, d int) {
	f := &a.find
	n := len(f.hits)
	if n == 0 {
		return
	}
	f.idx = ((f.idx+d)%n + n) % n
	f.reveal = true
	a.findBring(ts)
}

func (a *App) findOpen() {
	f := &a.find
	if !f.open {
		f.open, f.sig, f.lastQ = true, "", "\x00"
	}
	f.focusReq = true
}

func (a *App) findClose() {
	f := &a.find
	f.open, f.reveal, f.sig, f.fromTop, f.seek = false, false, "", false, ""
	f.hits, f.popKey = f.hits[:0], ""
	f.bases, f.next = nil, nil
}

// findKey is the search binding: in a thread it opens the bar, and with
// the bar's field focused it goes on to search every chat. It reports
// whether it took the key.
func (a *App) findKey(focused bool) bool {
	hdc := a.find.hdcLast != nil // hdc_find.go: an agent's chat is showing
	if (a.current == "" && !hdc) || a.pal.open {
		return false
	}
	if a.find.open && focused && !hdc {
		q := strings.TrimSpace(a.find.query)
		a.findClose()
		a.openPalette()
		a.pal.query = q
		return true
	}
	a.findOpen()
	return true
}

// findMD sets o to mark the matches of the message id's part while its
// markdown builds; the returned func undoes it.
func (a *App) findMD(o *markdown.Options, id, part string) func() {
	f := &a.find
	if !f.open || strings.TrimSpace(f.query) == "" || len(f.hits) == 0 {
		return func() {}
	}
	f.cur, f.part = id, part
	o.Highlight, o.Highlighted, o.HighlightCurrent = a.findHighlight, a.findHighlighted, a.findPop
	return func() {
		f.cur, f.part = "", ""
		o.Highlight, o.Highlighted, o.HighlightCurrent = nil, nil, nil
	}
}

// findColors are the marks and their text: every match, and the current
// one, as iOS's and Android's AgentFind. In a dark theme the marks are
// bright, a clear yellow and an orange, so every match shows at a glance;
// in a light one a softer yellow. The text on them is dark in both, so a
// match in a user's bubble (white text) or a dark theme's reply reads.
func findColors(dark bool) (all, current, fg ui.Color) {
	if dark {
		return ui.Hex("#facc15"), ui.Hex("#fb923c"), ui.Hex("#1c1917")
	}
	return ui.Hex("#fef08a"), ui.Hex("#fdba74"), ui.Hex("#1c1917")
}

// findPopFor is how long after its mark was first built the current match
// may still pop: built again later (scrolled back into view), it stays
// still.
const findPopFor = 400 * time.Millisecond

// findPopFrames is the pop: up 8% fast, back to rest, both on the strong
// ease-out, 230ms in all.
var findPopFrames = []ui.Keyframe{
	{At: 0, Value: 1},
	{At: 80 * time.Millisecond, Value: 1.08, Ease: ui.CubicBezier(.23, 1, .32, 1)},
	{At: 230 * time.Millisecond, Value: 1, Ease: ui.CubicBezier(.23, 1, .32, 1)},
}

// notePop counts a change of the current match, which pops its mark once;
// more letters typed on the same match don't.
func (f *findState) notePop() {
	key := ""
	if strings.TrimSpace(f.query) != "" && f.idx >= 0 && f.idx < len(f.hits) {
		h := f.hits[f.idx]
		key = h.id + "\x00" + strconv.Itoa(h.occ)
	}
	if key == f.popKey {
		return
	}
	f.popKey = key
	if key != "" {
		f.popRun++
		f.popAt = time.Time{} // when its mark is first built
	}
}

// findPop poses the current match's mark (markdown's HighlightCurrent):
// it grows a little and settles, once, when find moved onto it. Reduced
// motion leaves it still (Keyframes ends at once).
func (a *App) findPop(c *ui.Context, el ui.Element) {
	f := &a.find
	f.notePop()
	if f.popRun == 0 {
		return
	}
	now := c.Now()
	if f.popAt.IsZero() {
		f.popAt = now
	}
	if now.Sub(f.popAt) > findPopFor {
		return
	}
	if s := el.Keyframes("find-pop", findPopFrames, ui.KeyframeOptions{Run: f.popRun}); s != 1 {
		el.Scale(s, s)
	}
}

func (a *App) findHighlight(d *parser.Document, i int, text string) []markdown.Highlight {
	f := &a.find
	if f.cur == "" {
		return nil
	}
	rs := findRanges(text, strings.TrimSpace(f.query))
	if len(rs) == 0 {
		return nil
	}
	key := f.cur + "\x00" + f.part + "\x00" + strconv.Itoa(i)
	base, ok := f.bases[key]
	if !ok {
		base = f.next[f.cur]
		f.bases[key] = base
		f.next[f.cur] = base + len(rs)
	}
	var want findHit
	if f.idx >= 0 && f.idx < len(f.hits) {
		want = f.hits[f.idx]
	}
	all, current, fg := findColors(f.dark)
	out := make([]markdown.Highlight, len(rs))
	for j, r := range rs {
		bg, cur := all, false
		if want.id == f.cur && want.occ == base+j {
			bg, cur = current, true
			f.revealKey = key
		}
		out[j] = markdown.Highlight{Start: r[0], End: r[1], Background: bg, Color: fg, Current: cur}
	}
	return out
}

func (a *App) findHighlighted(c *ui.Context, i int, el ui.Element) {
	f := &a.find
	if f.reveal && f.revealKey == f.cur+"\x00"+f.part+"\x00"+strconv.Itoa(i) {
		el.ScrollIntoView()
		f.reveal = false
	}
}

// findBar is the bar over the thread's messages.
func (a *App) findBar(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message) {
	f := &a.find
	if f.open && f.thread != ts.id {
		if f.thread != "" {
			a.findClose()
		}
		f.thread = ts.id
	}
	if !f.open {
		return
	}
	f.dark = p.Dark
	a.findUpdate(ts, msgs)
	a.findSeek(c, ts, msgs)
	f.notePop()
	a.findBarView(c, p, 52 /* clear of the artifacts rail */, i18n.T("chat.find.placeholder", "Find in chat"), func(d int) { a.findStep(ts, d) })
}

// findBarView is the bar itself, right inset from its box's edge; step
// moves to the next (1) or previous (-1) match.
func (a *App) findBarView(c *ui.Context, p *theme.Palette, right float32, placeholder string, step func(int)) {
	f := &a.find
	bar := popShadow(ui.Row(c.Key("find-bar")).Absolute().Top(6.5).Right(right).Width(300).Padding(3.25, 3.25, 3.25, 9.75).Gap(1.625).
		AlignItems(ui.Center).Radius(radiusXl).Background(p.Popover).Border(1, p.Border), p)
	// Cmd+F is pressed many times a day: the bar shows at once.
	bar.Children(func() {
		ui.Icon(c, luSearch).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
		in := ui.TextInputBase(c.Key("find-input"), &f.query).PlainSelection().
			Placeholder(placeholder).PlaceholderColor(p.MutedForeground).
			TextColor(p.PopoverForeground).FontSize(textSm).LineHeight(1.5).Grow(1).MinWidth(0).Height(26).
			Padding(0, 3.25).Background(ui.Transparent).BorderWidth(0).Label(placeholder)
		if f.focusReq {
			in.Focus()
			f.focusReq = false
		}
		f.focused = in.Focused()
		in.OnTextKey(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyEscape && k.Mods == 0:
				a.findClose()
			case k.Key == ui.KeyEnter && k.Mods == 0, k.Key == ui.KeyDown && k.Mods == 0:
				step(1)
			case k.Key == ui.KeyEnter && k.Mods == ui.Shift, k.Key == ui.KeyUp && k.Mods == 0:
				step(-1)
			default:
				return false
			}
			a.update(func() {})
			return true
		})
		q := strings.TrimSpace(f.query)
		if q != "" && f.seek == "" { // while it looks further back, ltSpinner turns
			n := len(f.hits)
			label, fg := "0/0", p.Destructive
			if n > 0 {
				label, fg = strconv.Itoa(f.idx+1)+"/"+strconv.Itoa(n), p.MutedForeground
			}
			ui.Text(c, label).Shrink(0).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(fg).Padding(0, 3.25)
		}
		btn := ghostIcon{w: 22.75, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverBg: p.Muted.Alpha(.6), disabled: len(f.hits) == 0}
		if btn.build(c, p, luChevronUp, i18n.T("chat.find.previous", "Previous match")).Clicked() {
			step(-1)
		}
		if btn.build(c, p, luChevronDown, i18n.T("chat.find.next", "Next match")).Clicked() {
			step(1)
		}
		btn.disabled = false
		if btn.build(c, p, luX, i18n.T("chat.find.close", "Close")).Clicked() {
			a.findClose()
		}
	})
}

// ---- ux48: a palette message match opens find on it ----
//
// T3Code's command palette, picking a thread found by its messages, opens
// the thread with find on the query at the match. Alma's palette showed
// the matching snippet but opened the thread at its end, and the words
// had to be looked for again. Now the find bar opens on the query and the
// thread scrolls to its first match.

func (a *App) ux48FindOn(id, q string) {
	f := &a.find
	if f.open {
		a.findClose()
	}
	f.thread, f.query, f.idx, f.fromTop = id, q, 0, true
	a.findOpen()
}

// palGoTo brings the message a search result showed into view. Its words
// as typed open find on them; words that stand apart in it are nothing find
// could mark, so the thread scrolls to the message itself. A title match
// only opens the thread.
func (a *App) palGoTo(id, q string, r *palThreadResult) {
	if r.msg == "" || q == "" || strings.HasPrefix(q, ">") {
		return
	}
	if a.tdShowing(id) {
		a.td.on = false // Today covers Alma's conversation
	}
	until := time.Now().Add(20 * time.Second)
	if !r.said {
		a.td.jump = &tdJump{thread: id, msg: r.msg, deadline: until}
		return
	}
	a.ux48FindOn(id, q)
	a.find.seek, a.find.seekEnd = r.msg, until
}

// findSeek fetches earlier pages until the message a search result showed
// is held: a long thread opens with its last ltTail messages. When it
// cannot be had, find goes on with the held messages.
func (a *App) findSeek(c *ui.Context, ts *threadState, msgs []api.Message) {
	f := &a.find
	if f.seek == "" || indexOf(msgs, f.seek) >= 0 {
		return
	}
	switch {
	case ts.lt.loading && time.Now().Before(f.seekEnd):
	case a.ltMayPage(ts) && len(ts.data.Messages) > 0 && time.Now().Before(f.seekEnd):
		if wait := time.Until(ts.lt.retryAt); wait > 0 {
			c.After(wait)
			return
		}
		a.ltFetchEarlier(ts, ts.data.Messages[0].ID)
	default:
		f.seek, f.sig = "", ""
		a.findUpdate(ts, msgs)
		return
	}
	c.After(50 * time.Millisecond)
}
