package app

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The pieces of a draft drawn as one thing, beside the <skill> and @
// reference chips of tk_chips.go (Discord: lxcontract, ɴᴇᴋᴏ): a web link,
// a link icon in the place of its "https://" and the rest in the link
// colour, as the sent bubble has a favicon there; and, in an agent's
// composer, the command a message starts with ("/compact") and the names
// its "$" and "@" lists put in ("$pdf", "@agent-reviewer").
//
// The draft keeps every character: only how it is drawn changes. A caret
// has no place under the icon, so one that lands there goes on to the side
// it was heading for; Backspace right after the icon takes the "/" and so
// shows the scheme again.

var cmpLinkRe = lazyre.New(`https?://[^\s<>"'` + "`" + `，。；：！？、（）【】「」『』《》]+`)

const cmpLinkMax = 40 // links drawn as such in one draft

// cmpLink is a link in a text, in bytes: its scheme with "://" is
// start..host, the rest host..end.
type cmpLink struct{ start, host, end int }

// cmpLinks finds the web links of a draft. One in the middle of a word, in
// code or in a Markdown link's parentheses is left as it was typed, and so
// is one whose host is still being typed.
func cmpLinks(text string) []cmpLink {
	if !strings.Contains(text, "://") {
		return nil
	}
	var out []cmpLink
	fences, seen := 0, 0
	for _, m := range cmpLinkRe.FindAllStringIndex(text, -1) {
		st, en := m[0], m[0]+len(cmpLinkTrim(text[m[0]:m[1]]))
		fences += strings.Count(text[seen:st], "```")
		seen = st
		if fences%2 == 1 {
			continue
		}
		if prev, _ := utf8.DecodeLastRuneInString(text[:st]); st > 0 && prev < utf8.RuneSelf && !unicode.IsSpace(prev) {
			if prev != '(' || strings.HasSuffix(text[:st], "](") {
				continue
			}
		}
		host := st + strings.Index(text[st:en], "://") + 3
		if host > en || !cmpHostOK(text[host:en]) {
			continue
		}
		if out = append(out, cmpLink{st, host, en}); len(out) == cmpLinkMax {
			break
		}
	}
	return out
}

// cmpLinkTrim is a link without the punctuation of the sentence it ends.
func cmpLinkTrim(u string) string {
	for {
		t := strings.TrimRight(u, ".,;:!?*_~")
		if strings.HasSuffix(t, ")") && strings.Count(t, "(") < strings.Count(t, ")") {
			t = t[:len(t)-1]
		}
		if t == u {
			return u
		}
		u = t
	}
}

// cmpHostOK reports whether a link's rest starts with a whole host.
func cmpHostOK(rest string) bool {
	host := rest
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	host = host[strings.LastIndexByte(host, '@')+1:]
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	if host == "localhost" || strings.HasPrefix(host, "[") {
		return true
	}
	i := strings.LastIndexByte(host, '.')
	return i > 0 && (len(host)-i > 2 || host[i+1:] != "" && host[len(host)-1] >= '0' && host[len(host)-1] <= '9')
}

// cmpMarks is one field's: what its text was last found to hold.
type cmpMarks struct {
	text, names string
	pal         *theme.Palette
	size, lead  float32

	ranges []ui.TextRange
	boxes  []ui.TextBox
	slots  [][2]int // runes under a link's icon
	caret  int
}

// apply draws the marks of text, ta's, in this frame. size is the field's
// font size. names is what tokens reads from, as a key: the byte ranges of
// the commands and names in the text; tokens may be nil.
func (m *cmpMarks) apply(c *ui.Context, ta ui.Element, text string, p *theme.Palette, size float32, names string, tokens func(string) [][2]int) {
	links := strings.Contains(text, "://")
	if !links && tokens == nil || text == "" {
		m.text, m.slots, m.ranges, m.boxes = "", m.slots[:0], m.ranges[:0], m.boxes[:0]
		return
	}
	lead := float32(0) // tells a font change
	if links {
		lead, _ = c.MeasureText(0, ui.Span{Text: "https://", Size: size})
	}
	fresh := text != m.text
	if fresh || names != m.names || p != m.pal || size != m.size || lead != m.lead {
		m.text, m.names, m.pal, m.size, m.lead = text, names, p, size, lead
		m.build(c, tokens)
	}
	if len(m.ranges) > 0 {
		ta.TextRanges(m.ranges...)
	}
	if len(m.boxes) > 0 {
		ta.TextBoxes(m.boxes...)
	}
	// With new text the caret is still on its way to its place in it.
	if st, en := ta.TextSelection(); st == en && !fresh {
		for _, s := range m.slots {
			if st > s[0] && st < s[1] {
				// The runes there have no width, so an arrow from
				// further on lands among them too: that is not over yet.
				if m.caret == s[1] {
					st = s[0]
				} else {
					st = s[1]
				}
				ta.SetTextSelection(st, st)
				break
			}
		}
		m.caret = st
	}
}

func (m *cmpMarks) build(c *ui.Context, tokens func(string) [][2]int) {
	m.ranges, m.boxes, m.slots = m.ranges[:0], m.boxes[:0], m.slots[:0]
	text, p, size := m.text, m.pal, m.size
	at, runes := 0, 0 // bytes counted so far, and their runes
	rune := func(b int) int {
		runes += utf8.RuneCountInString(text[at:b])
		at = b
		return runes
	}
	if tokens != nil {
		for _, t := range tokens(text) {
			st := rune(t[0])
			en := rune(t[1])
			m.ranges = append(m.ranges, ui.TextRange{Start: st, End: en, Color: p.Primary, Weight: 500})
			// The spaces next to it make up for what its box takes.
			if t[0] > 0 && text[t[0]-1] == ' ' {
				m.ranges = append(m.ranges, ui.TextRange{Start: st - 1, End: st, Spacing: 3})
			}
			if t[1] < len(text) && text[t[1]] == ' ' {
				m.ranges = append(m.ranges, ui.TextRange{Start: en, End: en + 1, Spacing: 3})
			}
			m.boxes = append(m.boxes, ui.TextBox{Start: st, End: en, Background: p.Primary.Alpha(0.10), Ring: p.Primary.Alpha(0.25), Radius: 3, Outset: 2})
		}
		at, runes = 0, 0
	}
	links := cmpLinks(text)
	if len(links) == 0 {
		return
	}
	adv := map[byte]float32{}
	for _, l := range links {
		st := rune(l.start)
		host := rune(l.host)
		en := rune(l.end)
		// The scheme's letters are clear and take the icon's room, all of
		// it the first one's: the icon is centred on that.
		for i := l.start; i < l.host; i++ {
			b := text[i]
			w, ok := adv[b]
			if !ok {
				w, _ = c.MeasureText(0, ui.Span{Text: text[i : i+1], Size: size})
				adv[b] = w
			}
			sp := -w
			if i == l.start {
				sp += 1.2 * size
			}
			m.ranges = append(m.ranges, ui.TextRange{Start: st + i - l.start, End: st + i - l.start + 1, Color: tkClear, Spacing: sp})
		}
		m.ranges = append(m.ranges, ui.TextRange{Start: host, End: en, Color: p.Primary})
		m.boxes = append(m.boxes, ui.TextBox{Start: st, End: en, Icon: luLink2, IconColor: p.Primary.Alpha(0.85), IconSize: 0.92 * size, IconAt: 0.44})
		m.slots = append(m.slots, [2]int{st, host})
	}
}

// hdcMarks draws the marks of an agent composer's draft.
func (d *hdcDraft) hdcMarks(c *ui.Context, ta ui.Element, p *theme.Palette, builtins []herdr.SlashCommand, sigil string) {
	var tokens func(string) [][2]int
	if d.text != "" && (d.text[0] == '/' || sigil != "" && strings.Contains(d.text, sigil)) {
		tokens = func(text string) [][2]int { return hdcTokens(text, builtins, d.own, sigil, d.mentions) }
	}
	key := d.ownFor + "\x00" + d.mentionsFor + "\x00" + itoa(len(d.own)) + "\x00" + itoa(len(d.mentions))
	d.marks.apply(c, ta, d.text, p, textBody, key, tokens)
}

// hdcTokens is the command an agent's message starts with and the names of
// its mention list, in bytes and in order: only ones the agent has, so a
// path or a price stays text.
func hdcTokens(text string, builtins, own []herdr.SlashCommand, sigil string, mentions []herdr.SlashCommand) (out [][2]int) {
	word := func(from int) int {
		if i := strings.IndexFunc(text[from:], unicode.IsSpace); i >= 0 {
			return from + i
		}
		return len(text)
	}
	has := func(list []herdr.SlashCommand, name string) bool {
		for i := range list {
			if list[i].Name == name {
				return true
			}
		}
		return false
	}
	if text[0] == '/' {
		if en := word(0); en > 1 && (has(builtins, text[1:en]) || has(own, text[1:en])) {
			out = append(out, [2]int{0, en})
		}
	}
	if sigil == "" || len(mentions) == 0 {
		return out
	}
	lead := herdr.MentionText(sigil, "")
	for at := 0; at < len(text); {
		i := strings.Index(text[at:], lead)
		if i < 0 {
			break
		}
		st := at + i
		en := word(st)
		at = st + len(lead)
		if prev, _ := utf8.DecodeLastRuneInString(text[:st]); st > 0 && !unicode.IsSpace(prev) {
			continue
		}
		name := strings.TrimRight(text[st+len(lead):en], ".,;:!?)，。；：！？、）")
		if name != "" && has(mentions, name) {
			out = append(out, [2]int{st, st + len(lead) + len(name)})
			at = st + len(lead) + len(name)
		}
	}
	return out
}

// tkSlashToken finds the ACP agent's or plugin's command a message starts
// with, for composer key.
func (a *App) tkSlashToken(key string) func(string) [][2]int {
	var cmds []herdr.SlashCommand
	if l := a.tkACPList(key); l != nil {
		for _, c := range l.cmds {
			cmds = append(cmds, herdr.SlashCommand{Name: c.Name})
		}
	}
	for _, c := range a.tk.plugins {
		cmds = append(cmds, herdr.SlashCommand{Name: c.ID})
	}
	return func(text string) [][2]int { return hdcTokens(text, cmds, nil, "", nil) }
}
