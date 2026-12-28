package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// mzOccScheme tags one occurrence of an alma:// link in a text the
// markdown view shows: mz-occ:<base>.<n>.<state>|alma://…. Each chip then
// has its own hover, anchor and hover card (React keeps one per element),
// and a scratch reference that runs out changes the text, so its chip is
// laid out again with the "reference expired" suffix. The state is
// mzRefState's letter, then the sides that touch text (src_chipgap.go).
const mzOccScheme = "mz-occ:"

// mzOccSplit is a link destination's key (the whole tagged destination)
// and the alma:// URI it carries.
func mzOccSplit(dest string) (key, uri string) {
	if !strings.HasPrefix(dest, mzOccScheme) {
		return dest, dest
	}
	if i := strings.IndexByte(dest, '|'); i >= 0 {
		return dest, dest[i+1:]
	}
	return dest, dest
}

// mzOccTouch is the sides of a tagged link's chip that touch text.
func mzOccTouch(dest string) string {
	if !strings.HasPrefix(dest, mzOccScheme) {
		return ""
	}
	tag, _, ok := strings.Cut(dest, "|")
	if i := strings.LastIndexByte(tag, '.'); ok && i >= 0 && i+2 <= len(tag) {
		return tag[i+2:]
	}
	return ""
}

// mzOccStrip is a link's text without its tag (an autolink's text is its
// destination).
func mzOccStrip(text string) string {
	if strings.HasPrefix(text, mzOccScheme) {
		_, u := mzOccSplit(text)
		return u
	}
	return text
}

// mzTagAlma tags each [label](alma://…) and <alma://…> in text with its
// occurrence under base.
func (a *App) mzTagAlma(text, base string) string {
	if !strings.Contains(text, "alma://") {
		return text
	}
	var b strings.Builder
	last, n, prev := 0, 0, -1 // prev: where the chip before ends
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], "alma://")
		if j < 0 {
			break
		}
		at := i + j
		i = at + 7
		if at == 0 || (text[at-1] != '(' && text[at-1] != '<') {
			continue
		}
		if text[at-1] == '(' && (at < 2 || text[at-2] != ']') {
			continue
		}
		end := at
		for end < len(text) && !strings.ContainsRune(" \t\n()<>[]\"'`", rune(text[end])) {
			end++
		}
		start, stop := at-1, end
		if text[at-1] == '(' {
			start = srcLinkStart(text, at-2)
		}
		if stop < len(text) && (text[stop] == ')' || text[stop] == '>') {
			stop++
		}
		touch := srcChipTouch(text, start, stop)
		if start == prev { // the chip right before made the room
			touch = strings.TrimPrefix(touch, srcTouchLeft)
		}
		prev = stop
		n++
		b.WriteString(text[last:at])
		b.WriteString(mzOccScheme)
		b.WriteString(base)
		b.WriteByte('.')
		b.WriteString(strconv.Itoa(n))
		b.WriteByte('.')
		b.WriteString(a.mzRefState(text[at:end]))
		b.WriteString(touch)
		b.WriteByte('|')
		last = at
	}
	if n == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// mzRefState is what of a reference's resolve its chip's layout depends
// on: e(xpired), m(issing) or o(k).
func (a *App) mzRefState(uri string) string {
	res := a.srcS().resolved[uri]
	if res == nil || res.r == nil || res.r.Exists {
		return "o"
	}
	var pl struct {
		Expired bool `json:"expired"`
	}
	_ = json.Unmarshal(res.r.Payload, &pl)
	if pl.Expired {
		return "e"
	}
	return "m"
}

// mzThinkText is the thinking body's text with its alma:// links titled
// and tagged, as Response renders them (AlmaLink) in Reasoning.
func (a *App) mzThinkText(m *api.Message, phase int, text string) string {
	if !strings.Contains(text, "alma://") {
		return text
	}
	s := a.mzS()
	k := m.ID + ":" + strconv.Itoa(phase)
	if e := s.think[k]; e != nil && e.in == text && e.gen == a.srcS().gen {
		return e.out
	}
	out := a.mzTagAlma(a.srcRewriteAlma(text), "t."+k)
	s.think[k] = &mzText{in: text, out: out, gen: a.srcS().gen}
	return out
}

// mzThinkLinks gives the thinking body alma:// chips and cards (no
// citations: Reasoning's Response has none).
func (a *App) mzThinkLinks(s *msgUIState) {
	s.think.LinkObject = func(dest, text string, size float32) (markdown.InlineObject, bool) {
		if strings.HasPrefix(dest, mzOccScheme) || strings.HasPrefix(strings.ToLower(dest), "alma://") {
			return a.srcAlmaObject(dest, text, size)
		}
		return markdown.InlineObject{}, false
	}
	s.think.LinkElement = func(dest string, l ui.Element) {
		if strings.HasPrefix(dest, mzOccScheme) || strings.HasPrefix(strings.ToLower(dest), "alma://") {
			a.srcAlmaElement(dest, l)
		}
	}
}

type mzText struct {
	in, out string
	gen     int
}

type mzState struct {
	think    map[string]*mzText
	user     mzUserMD
	imgs     map[string]*mzImgEntry
	tasks    map[string]*mzTaskScroll
	result   *markdown.Options
	resultOf *markdown.Theme
}

var (
	mzStatesMu sync.Mutex
	mzStates   = map[*App]*mzState{}
)

func (a *App) mzS() *mzState {
	mzStatesMu.Lock()
	defer mzStatesMu.Unlock()
	s := mzStates[a]
	if s == nil {
		s = &mzState{think: map[string]*mzText{}}
		mzStates[a] = s
	}
	return s
}

func (a *App) mzSPeek() *mzState {
	mzStatesMu.Lock()
	defer mzStatesMu.Unlock()
	return mzStates[a]
}

// mzT is a label of the src area through i18n (Electron hardcodes them
// in English: ThreadResourcesButton, Sources' "Used {count} sources").
func mzT(key, fallback string) string { return i18n.T("mz."+key, fallback) }

func mzUsedSources(n int) string {
	return i18n.T("mz.usedSources", "Used {{count}} sources", "count", n)
}

func mzShowMore(n int) string {
	return i18n.T("mz.showMore", "Show {{count}} more", "count", n)
}
