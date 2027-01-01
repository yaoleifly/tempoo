package app

// Port of origin herdr/ChatItems.tsx: one pane's conversation, item by item
// (what the user sent, the agent's replies and thinking, its tool calls),
// the folded step runs and the queued stack.

import (
	"context"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var hdcPastedRe = lazyre.New(`</?pasted_content[^>]*>`)

// hdcDisplayQueued is displayQueued: text sent with <pasted_content> around
// it, shown without the tags.
func hdcDisplayQueued(text string) string {
	if !strings.Contains(text, "pasted_content") {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(hdcPastedRe.ReplaceAllString(text, ""))
}

// ---- Markdown looks ----

// hdcMd holds the pane's Markdown options: the reply (14.5px at 1.72), the
// recap and teammate bodies (13px, relaxed), the user's typed text (14px
// at 1.55, links behind favicons). Options keep an image cache, so they
// live here and are never copied.
type hdcMd struct {
	ready     bool
	dark      bool
	retro     string
	gen       int
	base      *markdown.Theme
	reply     markdown.Options
	note      markdown.Options
	user      markdown.Options
	dialogRes markdown.Options
	think     markdown.Options
	relayOp   markdown.Options // relay_note.go
	// codeURLs are the addresses code links to (codeurl.go).
	codeURLs sync.Map
}

var hdcMds = map[*App]*hdcMd{}

func (a *App) hdcMarkdown(p *theme.Palette) *hdcMd {
	s := a.msgMarkdown(p)
	m := hdcMds[a]
	if m == nil {
		m = &hdcMd{}
		hdcMds[a] = m
	}
	// Keyed as Alma's own: a retro theme or a base46 swap restyles it too.
	gen := a.x2ThemeGen(p)
	defer func() { // lt_live.go: live translation, of the thinking too (Discord: jujuxia)
		m.reply.Around, m.think.Around = a.ltAround(&m.reply, p), a.ltAround(&m.think, p)
	}()
	if m.ready && m.dark == p.Dark && m.retro == w3Cur.name && m.gen == gen && m.base == s.prose.Theme {
		return m
	}
	m.ready, m.dark, m.retro, m.gen, m.base = true, p.Dark, w3Cur.name, gen, s.prose.Theme
	// A link opens in the system browser, as WebLink does, in a
	// conversation on another computer too: its right-click menu opens
	// it in that computer's browser (brLinkMenu, hdtRemoteLinkItem).
	click := func(url string, mods ui.Modifiers) bool {
		if a.hdcOpenFileLink(url, mods) { // hdc_filelinks.go: a picture or a note previews in the dock, code opens in the editor
			return true
		}
		openCodeURL(url)
		return true
	}
	// codeurl.go: code that is wholly an address (`http://10.0.0.111:8788/`,
	// `my.local:8788`) is a link, still code, underlined under the pointer.
	codeLink := func(code string) (string, string) {
		u := codeURL(code)
		if u != "" {
			m.codeURLs.Store(u, true)
		}
		return u, ""
	}
	derive := func(o *markdown.Options, size, lh float32, fg ui.Color) {
		msgCopyOptions(o, &s.prose)
		o.LinkIcon, o.LinkLabel = s.prose.LinkIcon, s.prose.LinkLabel
		o.OnLinkClick = click
		o.CodeLink = codeLink
		// Emoji draw as Twemoji, as Alma's messages do (pol_twemoji.go),
		// not the system's color font.
		o.InlineEmoji = msgInlineEmoji
		th := *s.prose.Theme
		// The prose's list room is in rems (ems at the 13px body): keep it
		// in pixels at this size.
		k := th.FontSize / size
		th.BlockSpacing *= k
		th.ListPadding *= k
		th.ListItemPadding *= k
		th.NestedListIndent *= k
		th.NestedListSpacing *= k
		th.FontSize = size
		th.LineHeight = lh
		th.Text, th.Strong, th.Marker, th.QuoteText = fg, fg, fg, fg
		o.Theme = &th
		// The link keeps code's color, not a link's.
		code := th.Code
		if code.A == 0 {
			code = th.Text
		}
		o.LinkElement = func(dest string, l ui.Element) {
			if _, ok := m.codeURLs.Load(dest); ok {
				l.TextColor(code).DecorationColor(code.Alpha(.6))
				return
			}
			a.hdcFileLinkTarget(dest, l) // hdc_linkmenu.go: a file's own right-click menu
		}
	}
	// .alma-prose sets line-height 1.6 over the wrappers' leading.
	// Alma's message size (13px; Font Size zooms the window), not a size
	// of its own: pseudoyu saw herdr a size larger than Alma.
	body := s.prose.Theme.FontSize
	derive(&m.reply, body, s.prose.Theme.LineHeight, s.prose.Theme.Text)
	m.reply.Theme.Strong = s.prose.Theme.Strong // the reply's ink is the prose's (messages_markdown.go)
	// origin b1cc02bd: an agent's reply was written for a terminal, where
	// every newline is a new line (Response hardBreaks).
	m.reply.HardBreaks = true
	// An agent's reply lands whole, not token by token: one that arrives
	// while the pane is open flows in a word at a time, as Alma's own
	// replies do, over a catch-up long enough to read as writing.
	if r := m.reply.Reveal; r != nil {
		rv := *r
		rv.CatchUp, rv.Observe = hdcRevealCatchUp, nil
		m.reply.Reveal = &rv
	}
	derive(&m.note, body, 1.6, p.Foreground.Alpha(.9))
	derive(&m.dialogRes, body, 1.6, p.Foreground)
	// The thinking reads as Alma's does (s.think): Markdown, muted, its
	// bold a shade up ("Reasoning 内容没有Markdown渲染": its **headings**
	// showed their asterisks). Written for a terminal, as a reply is.
	for _, o := range []*markdown.Options{&m.think, &m.relayOp} {
		derive(o, 12.5, 1.625, p.MutedForeground)
		o.Theme.BlockSpacing = 6.5 / 12.5
		o.Theme.Strong = p.Foreground.Alpha(.78)
		o.HardBreaks = true
	}
	m.relayOp.Extensions = parser.GFM // typed text: no math, as in user
	ufg := p.Foreground
	if w3On() {
		ufg = w3UserFg(p) // the retro bubble is a light field
	}
	derive(&m.user, textBody, 1.55, ufg)
	m.user.Block, m.user.Code = nil, nil
	// What a person typed is escaped line for line, and Default's math
	// reads the escaped \( … \) as TeX: no math in a user's text.
	m.user.Extensions = parser.GFM
	prevUserObj := m.user.LinkObject
	m.user.LinkObject = func(dest, text string, size float32) (markdown.InlineObject, bool) {
		if name, ok := strings.CutPrefix(dest, hdcSkillScheme); ok && name != "" {
			return a.hdcUserSkillBadge(p, name), true
		}
		if prevUserObj != nil {
			return prevUserObj(dest, text, size)
		}
		return markdown.InlineObject{}, false
	}
	prevUserClick := m.user.OnLinkClick
	m.user.OnLinkClick = func(dest string, mods ui.Modifiers) bool {
		if strings.HasPrefix(dest, hdcSkillScheme) {
			return true
		}
		if prevUserClick != nil {
			return prevUserClick(dest, mods)
		}
		return false
	}
	prevUserEl := m.user.LinkElement
	m.user.LinkElement = func(dest string, l ui.Element) {
		if strings.HasPrefix(dest, hdcSkillScheme) {
			return
		}
		if prevUserEl != nil {
			prevUserEl(dest, l)
		}
	}
	return m
}

var hdcURLRe = lazyre.New(`https?://[^\s<>"'` + "`" + `]+`)

// hdcMdPunctTable marks the ASCII punctuation characters escaped by
// hdcLinkedMarkdown (equivalent to `[\`*_{}\[\]()#+\-.!|<>~&$=:"']`).
var hdcMdPunctTable = func() [128]bool {
	var t [128]bool
	for _, c := range "\\`*_{}[]()#+-.!|<>~&$=:\"'" {
		t[c] = true
	}
	return t
}()

func hdcWriteEscapedMd(b *strings.Builder, s string) {
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 128 && hdcMdPunctTable[c] {
			if i > start {
				b.WriteString(s[start:i])
			}
			b.WriteByte('\\')
			b.WriteByte(c)
			start = i + 1
		}
	}
	if start < len(s) {
		b.WriteString(s[start:])
	}
}

// hdcTwoGenCache is a bounded two-generation cache: when cur reaches cap,
// prev is replaced by cur and a fresh cur starts, promoting hits from prev so
// recently visible messages never suffer whole-cache eviction cliffs while
// scrolling.
type hdcTwoGenCache[K comparable, V any] struct {
	mu   sync.Mutex
	cap  int
	cur  map[K]V
	prev map[K]V
}

func (c *hdcTwoGenCache[K, V]) get(k K) (V, bool) {
	c.mu.Lock()
	if v, ok := c.cur[k]; ok {
		c.mu.Unlock()
		return v, true
	}
	if v, ok := c.prev[k]; ok {
		if c.cur == nil {
			c.cur = make(map[K]V, 64)
		}
		if len(c.cur) >= c.cap {
			c.prev = c.cur
			c.cur = make(map[K]V, 64)
		}
		c.cur[k] = v
		c.mu.Unlock()
		return v, true
	}
	c.mu.Unlock()
	var zero V
	return zero, false
}

func (c *hdcTwoGenCache[K, V]) put(k K, v V) {
	c.mu.Lock()
	if c.cur == nil {
		c.cur = make(map[K]V, 64)
	}
	if len(c.cur) >= c.cap {
		c.prev = c.cur
		c.cur = make(map[K]V, 64)
	}
	c.cur[k] = v
	c.mu.Unlock()
}

type hdcUserScan struct {
	ups      []string
	text     string
	imgPaths []string
}

var (
	hdcLinkedMdCache     hdcTwoGenCache[string, string]      = hdcTwoGenCache[string, string]{cap: 512}
	hdcUserLinkedMdCache hdcTwoGenCache[string, string]      = hdcTwoGenCache[string, string]{cap: 512}
	hdcUserScanCache     hdcTwoGenCache[string, hdcUserScan] = hdcTwoGenCache[string, hdcUserScan]{cap: 512}
	hdcImgPathsCache     hdcTwoGenCache[string, []string]    = hdcTwoGenCache[string, []string]{cap: 512}
)

func hdcUserScanFor(raw string) hdcUserScan {
	if v, ok := hdcUserScanCache.get(raw); ok {
		return v
	}
	ups, text := herdr.UploadImagesIn(raw)
	imgs := herdr.ImagePathsIn(text)
	res := hdcUserScan{ups: ups, text: text, imgPaths: imgs}
	hdcUserScanCache.put(raw, res)
	return res
}

func hdcImagePathsCached(text string) []string {
	if v, ok := hdcImgPathsCache.get(text); ok {
		return v
	}
	imgs := herdr.ImagePathsIn(text)
	hdcImgPathsCache.put(text, imgs)
	return imgs
}

// hdcLinkedMarkdown is LinkedText as Markdown: the typed text escaped
// line for line, with each link an autolink (behind its favicon).
func hdcLinkedMarkdown(text string) string {
	if v, ok := hdcLinkedMdCache.get(text); ok {
		return v
	}
	out := hdcLinkedMarkdownBuild(text)
	hdcLinkedMdCache.put(text, out)
	return out
}

const hdcSkillScheme = "hdc-skill:"

var hdcLeadSkillRe = lazyre.New(`^([/$])([A-Za-z][A-Za-z0-9_.:-]{0,63})(?:(\s+)|$)`)

// hdcUserSkillBadge draws a leading /skill or $skill token inside a sent Herdr
// user bubble as a clean baseline-aligned inline pill (matching w4SkillBadge).
func (a *App) hdcUserSkillBadge(p *theme.Palette, name string) markdown.InlineObject {
	const lh = 13
	f := float32(textXs)
	w, hn := a.srcMeasure(name, f, 500)
	ascent := 2 + (lh-hn)/2 + (hn-1.19*f)/2 + .95*f
	h := float32(lh + 4)
	width := 2 + 4*2 + 10 + 3 + w
	fg := p.Primary
	return markdown.InlineObject{Width: width, Height: ascent, Depth: h - ascent, Draw: func(pa *ui.Painter, r ui.Rect) {
		pa.Fill(r, fg.Alpha(.12), 4)
		pa.Stroke(r, fg.Alpha(.28), 4, 1)
		x := r.X + 1 + 4
		pa.Icon(cmpWand2, ui.Rect{X: x, Y: r.Y + (r.H-10)/2, W: 10, H: 10}, fg)
		x += 10 + 3
		pa.RichText(x, r.Y+(r.H-hn)/2, 0, ui.Span{Text: name, Size: f, Weight: 500, Color: fg})
	}}
}

// hdcUserWithSkillChips rewrites a leading /skill or $skill command (excluding
// filesystem paths like /Users/...) into an inline badge link before Markdown rendering.
func hdcUserWithSkillChips(text string) string {
	trimmed := strings.TrimLeft(text, " \t")
	m := hdcLeadSkillRe.FindStringSubmatchIndex(trimmed)
	if m == nil {
		return hdcUserLinkedMarkdown(text)
	}
	// Make sure a leading /foo isn't actually a filesystem path like /foo/bar.
	afterName := trimmed[m[5]:]
	if trimmed[m[2]:m[3]] == "/" && strings.HasPrefix(afterName, "/") {
		return hdcUserLinkedMarkdown(text)
	}
	name := trimmed[m[4]:m[5]]
	rest := trimmed[m[1]:]
	badge := "[" + name + "](<" + hdcSkillScheme + name + ">)"
	if rest == "" {
		return badge
	}
	return badge + " " + hdcUserLinkedMarkdown(rest)
}
// quoted and bare absolute file paths so clicking them previews in the dock.
func hdcUserLinkedMarkdown(text string) string {
	if !strings.ContainsAny(text, "/\\") {
		return hdcLinkedMarkdown(text)
	}
	if v, ok := hdcUserLinkedMdCache.get(text); ok {
		return v
	}
	out := hdcUserLinkedMarkdownBuild(text)
	hdcUserLinkedMdCache.put(text, out)
	return out
}

func hdcUserLinkedMarkdownBuild(text string) string {
	var b strings.Builder
	b.Grow(len(text) + len(text)/8 + 8)
	rem := text
	for {
		var line string
		nl := strings.IndexByte(rem, '\n')
		if nl >= 0 {
			line = rem[:nl]
			rem = rem[nl+1:]
		} else {
			line = rem
		}
		n := 0
		for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
			n++
		}
		for k := 0; k < n; k++ {
			b.WriteString(" ")
		}
		line = line[n:]
		if line == "" && n == 0 {
			b.WriteString(" ")
		}
		cur := 0
		if strings.Contains(line, "http") {
			for _, m := range hdcURLRe.FindAllStringIndex(line, -1) {
				u := strings.TrimRight(line[m[0]:m[1]], ".,;:!?*_~")
				for strings.HasSuffix(u, ")") && strings.Count(u, "(") < strings.Count(u, ")") {
					u = u[:len(u)-1]
				}
				hdcWriteUserPlain(&b, line[cur:m[0]])
				b.WriteByte('<')
				b.WriteString(u)
				b.WriteByte('>')
				cur = m[0] + len(u)
			}
		}
		hdcWriteUserPlain(&b, line[cur:])
		if nl < 0 {
			break
		}
		b.WriteString("\\\n")
	}
	return b.String()
}

func hdcWriteUserPlain(b *strings.Builder, seg string) {
	if !strings.ContainsAny(seg, "/\\") {
		hdcWriteEscapedMd(b, seg)
		return
	}
	writeLink := func(p string) {
		b.WriteByte('[')
		hdcWriteEscapedMd(b, p)
		b.WriteString("](<")
		b.WriteString(hdcFileScheme)
		b.WriteString(url.PathEscape(p))
		b.WriteString(">)")
	}
	unquoted := func(s string) {
		locs := hdcBarePathRe.FindAllStringSubmatchIndex(s, -1)
		at := 0
		for _, l := range locs {
			p := strings.TrimRight(s[l[2]:l[3]], ".,:;!?")
			if !hdcRemoteLooksLikeAbsFile(p) {
				continue
			}
			hdcWriteEscapedMd(b, s[at:l[2]])
			writeLink(p)
			at = l[2] + len(p)
		}
		hdcWriteEscapedMd(b, s[at:])
	}
	if !strings.Contains(seg, `"`) {
		unquoted(seg)
		return
	}
	qlocs := hdcQuotedPathRe.FindAllStringSubmatchIndex(seg, -1)
	at := 0
	for _, l := range qlocs {
		p := seg[l[2]:l[3]]
		if !hdcRemoteLooksLikeAbsFile(p) {
			continue
		}
		unquoted(seg[at:l[2]])
		writeLink(p)
		at = l[3]
	}
	unquoted(seg[at:])
}

func hdcLinkedMarkdownBuild(text string) string {
	var b strings.Builder
	b.Grow(len(text) + len(text)/8 + 8)
	rem := text
	for {
		var line string
		nl := strings.IndexByte(rem, '\n')
		if nl >= 0 {
			line = rem[:nl]
			rem = rem[nl+1:]
		} else {
			line = rem
		}
		// Leading spaces would make a code block: keep them as NBSPs.
		n := 0
		for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
			n++
		}
		for k := 0; k < n; k++ {
			b.WriteString(" ")
		}
		line = line[n:]
		if line == "" && n == 0 {
			b.WriteString(" ")
		}
		cur := 0
		if strings.Contains(line, "http") {
			for _, m := range hdcURLRe.FindAllStringIndex(line, -1) {
				url := strings.TrimRight(line[m[0]:m[1]], ".,;:!?*_~")
				for strings.HasSuffix(url, ")") && strings.Count(url, "(") < strings.Count(url, ")") {
					url = url[:len(url)-1]
				}
				hdcWriteEscapedMd(&b, line[cur:m[0]])
				b.WriteByte('<')
				b.WriteString(url)
				b.WriteByte('>')
				cur = m[0] + len(url)
			}
		}
		hdcWriteEscapedMd(&b, line[cur:])
		if nl < 0 {
			break
		}
		b.WriteString("\\\n")
	}
	return b.String()
}

// ---- images ----

// hdcImageURL is backend.url(mediaPath(src)).
func hdcImageURL(b *herdr.ChatBackend, src string) string {
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "data:") {
		return src
	}
	return b.URL(herdr.MediaPath(src))
}

// hdcImageURLFor resolves an image path for sel: on an hc machine pane, POSIX
// paths live on that machine and are served through /api/herdr/machine/read.
func hdcImageURLFor(sel *hdcSel, src string) string {
	if sel == nil || sel.Backend == nil {
		return src
	}
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "data:") {
		return src
	}
	if sel.Machine != "" && strings.HasPrefix(src, "/") {
		q := url.Values{"machine": {sel.Machine}, "path": {src}}
		return sel.Backend.URL("/api/herdr/machine/read?" + q.Encode())
	}
	return hdcImageURL(sel.Backend, src)
}

// hdcImageVersioned is url marked with the time the file at src was last
// written, on this computer: an agent that makes a picture again under the
// same name shows the new one, not the one it showed before (Discord: edc).
func hdcImageVersioned(url, src, home string) string {
	p := src
	if strings.HasPrefix(p, "~/") && home != "" {
		p = home + p[1:]
	}
	if !filepath.IsAbs(p) || strings.Contains(url, "://") && !strings.Contains(url, "/api/herdr/file?") && !strings.Contains(url, "/api/herdr/sent?") {
		return url
	}
	if v := hdcFileVer(p); v != 0 {
		return url + "&v=" + strconv.FormatInt(v, 36)
	}
	return url
}

type hdcVerE struct {
	v      int64
	size   int64 // -1: a folder
	at     time.Time
	asking bool
}

var (
	hdcVerMu sync.Mutex
	hdcVerM  = map[string]hdcVerE{}
)

// hdcFileVer is the file's modification time and size folded together,
// looked at again every two seconds; 0 when it isn't there, and what it was
// while its disk has not answered (slow_paths.go).
var hdcFileVer = func(p string) int64 {
	if pathForeign(p) {
		return 0
	}
	hdcVerMu.Lock()
	e := hdcVerM[p]
	if e.asking || time.Since(e.at) < 2*time.Second {
		hdcVerMu.Unlock()
		return e.v
	}
	if len(hdcVerM) > 400 {
		hdcVerM = map[string]hdcVerE{}
	}
	e.asking = true
	hdcVerM[p] = e
	hdcVerMu.Unlock()
	pathAsk(p, func() {
		var v, size int64
		if st, err := os.Stat(p); err == nil {
			v, size = st.ModTime().UnixNano()/1e6^st.Size()<<40, st.Size()
			if v < 0 {
				v = -v
			}
			if st.IsDir() {
				size = -1
			}
		}
		hdcVerMu.Lock()
		hdcVerM[p] = hdcVerE{v: v, size: size, at: time.Now()}
		hdcVerMu.Unlock()
	})
	hdcVerMu.Lock()
	defer hdcVerMu.Unlock()
	return hdcVerM[p].v
}

// hdcFileSize is the size of a file on this computer, asked with its
// version; false for a folder, and while the file isn't there or its disk
// has not answered.
func hdcFileSize(p string) (int64, bool) {
	if hdcFileVer(p) == 0 {
		return 0, false
	}
	hdcVerMu.Lock()
	defer hdcVerMu.Unlock()
	e, ok := hdcVerM[p]
	return e.size, ok && e.v != 0 && e.size >= 0
}

// hdcImgMaxPx bounds a chat picture's width in pixels (a wide chat column
// at 2x).
const hdcImgMaxPx = 2400

// hdcImage is RemoteImage: a picture the chat refers to, opening in the
// lightbox with every image of the chat beside it. vp is the strip it
// scrolls in, if any (zero: none): a picture wider than the strip keeps
// its Annotate pill in the part that shows.
func (a *App) hdcImage(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, src string, maxH float32, vp ui.Rect) {
	a.hdcImageIn(c, p, ps, src, maxH, vp, false)
}

// hdcImageCol is hdcImage for a picture stacked in a column (a message,
// a reply, a sent file): never wider than the column, scaled down whole —
// a wide screenshot 220 tall would otherwise run out past the chat's left
// edge.
func (a *App) hdcImageCol(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, src string, maxH float32) bool {
	return a.hdcImageIn(c, p, ps, src, maxH, ui.Rect{}, true)
}

// hdcSentImage is hdcImageCol for a picture the agent sent. The pictures'
// route serves only what is under the home folder or a temporary one, links
// followed, so one on an external drive was refused; the sent files' route
// serves whatever the pane's transcript says was sent.
func (a *App) hdcSentImage(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, abs string, maxH float32) bool {
	return a.hdcImageIn(c, p, ps, abs, maxH, ui.Rect{}, true, hdcSentURL(ps.sel, abs))
}

// hdcImageIn reports whether there is a picture: one that couldn't be read,
// at its own address or at any of others, draws nothing.
func (a *App) hdcImageIn(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, src string, maxH float32, vp ui.Rect, fit bool, others ...string) bool {
	versioned := func(url string) string {
		if ps.sel.Remote || ps.sel.Machine != "" {
			return url
		}
		return hdcImageVersioned(url, src, hdcHome())
	}
	url := versioned(hdcImageURLFor(ps.sel, src))
	// Sized for where it's drawn, at 2x: up to maxH DIPs tall and as wide as
	// a chat column gets. The gallery's 480 px tile came out blurred here.
	pic := a.gwThumbFit(url, hdcImgMaxPx, int(maxH*2))
	for _, o := range others {
		if !pic.failed {
			break
		}
		if o == "" {
			continue // a pane this chat no longer has
		}
		if o = versioned(o); o != url {
			url, pic = o, a.gwThumbFit(o, hdcImgMaxPx, int(maxH*2))
		}
	}
	if pic.failed {
		return false
	}
	ps.imgNow = append(ps.imgNow, url)
	box := ui.Box(c.Key("img:"+src)).Shrink(1).MinWidth(0).Radius(radiusMd+2).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.4)).Clip()
	h := maxH
	w := maxH * 4 / 3
	if pic.src != nil && pic.h > 0 {
		h = min(maxH, pic.h)
		w = h * pic.w / pic.h
	}
	box.Width(w).Cursor(ui.CursorZoomIn)
	if pic.src != nil {
		box.AspectRatio(w / h)
	}
	if fit && pic.src != nil {
		// The height follows the capped width through the aspect ratio.
		box.MaxWidthPercent(100)
	} else {
		box.Height(h)
	}
	hovered := box.Hovered()
	box.Children(func() {
		if pic.src != nil {
			ui.Image(c, pic.src).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Contain)
		}
		if ps.readOnly {
			return
		}
		// The hover "Annotate" pill, top-2 right-2 of what shows of the picture.
		pill := ui.ButtonBase(c.Key("anno")).Absolute().Top(6.5).Right(hdcPillRight(box.Bounds(), vp, 6.5)).Radius(100).Padding(3.25, 8.125).Gap(3.25).AlignItems(ui.Center).
			BackdropBlur(4).Label(i18n.T("herdr.annotate.action", "Annotate"))
		bg := ui.RGBA(0, 0, 0, .6)
		if pill.Hovered() {
			bg = ui.RGBA(0, 0, 0, .75)
		}
		op := pill.AnimateWith(dimKey{}, boolf(hovered), hoverDuration, twDefault)
		pill.Background(bg).Opacity(op)
		if op <= 0 {
			pill.PassThrough()
		}
		pill.Children(func() {
			ui.Icon(c, hdciPenLine).Size(9.75, 9.75).TextColor(ui.RGB(255, 255, 255))
			ui.Text(c, i18n.T("herdr.annotate.action", "Annotate")).FontSize(11.5).TextColor(ui.RGB(255, 255, 255))
		})
		if pill.Clicked() {
			a.e1AnnoOpen(ps, url, "") // e1_annotate.go: AnnotateDialog
		}
	})
	if box.Clicked() {
		a.hdcOpenImages(ps, url, false)
	}
	return true
}

// hdcPillRight is the right inset that puts a corner control inset from
// the right edge of the part of the box the viewport shows: a picture
// running past the strip's right edge would carry it out of sight.
func hdcPillRight(box, vp ui.Rect, inset float32) float32 {
	if vp.W <= 0 || box.W <= 0 {
		return inset
	}
	over := (box.X + box.W) - (vp.X + vp.W)
	if over <= 0 {
		return inset
	}
	// Never past the picture's left edge, scrolled far right of it.
	return min(over, max(0, box.W-inset*2)) + inset
}

// hdcOpenImages is openInLightbox: every image of the chat, in its order,
// so ← → page through them.
func (a *App) hdcOpenImages(ps *hdcPaneSt, targetURL string, annotate bool) {
	seen := map[string]bool{}
	var urls []string
	for _, u := range append(append([]string(nil), ps.imgList...), ps.imgNow...) {
		if !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	if !seen[targetURL] {
		urls = []string{targetURL}
	}
	idx := 0
	imgs := make([]api.GwImage, len(urls))
	for i, u := range urls {
		fn := ""
		if parsed, err := url.Parse(u); err == nil {
			if p := parsed.Query().Get("path"); p != "" {
				fn = filepath.Base(p)
			} else if p := parsed.Path; p != "" && p != "/" {
				fn = filepath.Base(p)
			}
		}
		imgs[i] = api.GwImage{ID: u, MediaType: "image/png", URL: u, Filename: fn}
		if u == targetURL {
			idx = i
		}
	}
	hdcLbChats[targetURL] = ps.key
	for _, u := range urls {
		hdcLbChats[u] = ps.key
		delete(hdcLbReplace, u)
	}
	if annotate {
		a.gwOpenLightboxAnnotate(imgs, idx)
	} else {
		a.gwOpenLightbox(imgs, idx)
	}
}

// ---- the items ----

func (a *App) hdcItemView(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem, showScreen func()) {
	switch it.Kind {
	case herdr.KindUser:
		a.hdcUserBubble(c, p, ps, it)
	case herdr.KindAssistant:
		// The last item while the agent works may still grow (lt_live.go).
		growing, _ := hdcThinkLive(ps, it)
		a.ltHolding(growing, func() { a.hdcAssistant(c, p, ps, it.ID, it.Text, hdcStreaming(ps, it) || hdcRevealing(ps, it.ID)) })
	case herdr.KindThinking:
		hdcThinking(c, p, ps, it, &a.hdcMarkdown(p).think, a.hdcFoldThinking())
	case herdr.KindTool:
		if it.Tool != nil && hdcIsSubagent(it.Tool) {
			a.hdcSubagentCard(c, p, ps, it.Tool, it.Time)
		} else if it.Tool != nil {
			a.hdcToolCard(c, p, ps, it.Tool)
		}
	case herdr.KindNotice:
		switch it.Command {
		case "input":
			hdcCommandBubble(c, p, it.Text, it.OnTerminal, showScreen)
		case "output":
			hdcCommandOutput(c, p, ps, it)
		default:
			a.hdcNotice(c, p, ps, it)
		}
	case herdr.KindRecap:
		a.hdcRecap(c, p, it.Text, it.Ask)
	case herdr.KindTeammate:
		a.hdcTeammate(c, p, ps, it)
	}
}

func (a *App) hdcUserBubble(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem) {
	if n := relayNoteOf(it.Text); n != nil && len(it.Images) == 0 { // relay_note.go: Alma's words, not the user's
		a.relayNoteRow(c, p, ps.key+":"+it.ID, n)
		return
	}
	var images []string
	for _, im := range it.Images {
		images = append(images, im.URL)
	}
	// What the composer attached shows as pictures, its paths out of the text.
	scan := hdcUserScanFor(it.Text)
	text := scan.text
	for _, u := range scan.ups {
		if !slices.Contains(images, u) {
			images = append(images, u)
		}
	}
	for _, u := range scan.imgPaths {
		if !slices.Contains(images, u) {
			images = append(images, u)
		}
	}
	col := ui.Column(c.Key("user")).FillWidth().AlignItems(ui.End).Gap(chatTight).Padding(0, 0, 0, 39)
	hov := col.Hovered()
	col.Children(func() {
		for _, src := range images {
			a.hdcImageCol(c, p, ps, src, 220)
		}
		if text != "" {
			md := a.hdcMarkdown(p)
			// bd_chatlink.go: what Alma added to a card's message folds away.
			shown, boardCtx := bdSplitContext(hdcDisplayQueued(text))
			quotes, rest, cited := hdcCiteSplitAll(shown) // hdc_cite.go: the quotes it opens with are cites
			if !cited {
				rest = shown
			}
			bubble := ui.Column(c.Key("bubble")).MaxWidthPercent(100).Shrink(1).Radius(13).Background(p.Muted).Padding(8.125, 11.375).Selectable()
			if it.ID != "" {
				if ps.citeRects == nil {
					ps.citeRects = map[string]ui.Rect{}
				}
				ps.citeRects[it.ID] = bubble.Bounds()
			}
			w3Bubble(bubble, p) // w3_retro.go: the retro bubble, as Alma's user messages
			bubble.Children(func() {
				for i, quote := range quotes {
					card := a.hdcCiteCard(c, p, ps, it, quote, i)
					if rest != "" || i < len(quotes)-1 {
						card.Margin(0, 0, 6.5, 0)
					}
				}
				if rest == "" {
					return
				}
				defer a.findMD(&md.user, it.ID, "u")() // hdc_find.go
				defer a.hdcCiteMarkMD(c, p, ps, &md.user, it.ID)()
				markdown.View(c, hdcUserWithSkillChips(rest), &md.user)
			})
			if shown == "" && !cited {
				bubble.Hidden(true)
			}
			if boardCtx != "" {
				a.hdcBoardContext(c, p, ps, it, boardCtx)
			}
		}
		if it.Queued {
			ui.Row(c.Key("queued")).Gap(3.25).AlignItems(ui.Center).Children(func() {
				fg := p.MutedForeground.Alpha(.8)
				ui.Icon(c, hdciClock).Size(9.75, 9.75).TextColor(fg)
				ui.Text(c, i18n.T("herdr.chat.sentWhileWorking", "Sent while working")).FontSize(11).TextColor(fg)
			})
		} else if it.Text != "" {
			a.ux58UserActs(c, p, ps, it, hov) // ux58_hdc_turn_footer.go
		}
	})
}

// hdcAssistant is a reply; id is its item's, for find to mark ("" for none).
// hdcRevealCatchUp is how long a reply that lands whole takes, mostly, to
// flow in; hdcRevealFor is how long after it lands it is still built as
// streaming, the reveal's start (the rest finishes by itself).
const (
	hdcRevealCatchUp = 700 * time.Millisecond
	hdcRevealFor     = 1500 * time.Millisecond
)

// hdcRevealing tells a reply that arrived live, moments ago.
func hdcRevealing(ps *hdcPaneSt, id string) bool {
	at, ok := ps.arrivedAt[id]
	return ok && time.Since(at) < hdcRevealFor
}

// hdcStreaming tells a reply still being written, or finished moments ago,
// so its flow catches up instead of jumping to the whole text.
func hdcStreaming(ps *hdcPaneSt, it *herdr.ChatItem) bool {
	if it.Streaming {
		if ps.streamedAt == nil {
			ps.streamedAt = map[string]time.Time{}
		}
		ps.streamedAt[it.ID] = time.Now()
		return true
	}
	at, ok := ps.streamedAt[it.ID]
	if ok && time.Since(at) >= hdcRevealFor {
		delete(ps.streamedAt, it.ID)
		return false
	}
	return ok
}

func (a *App) hdcAssistant(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, id, text string, live bool) {
	md := a.hdcMarkdown(p)
	col := ui.Column(c.Key("reply")).FillWidth().MinWidth(0).Gap(chatBlock)
	if id != "" { // hdc_cite.go: a selection's reply is the one under it
		if ps.citeRects == nil {
			ps.citeRects = map[string]ui.Rect{}
		}
		ps.citeRects[id] = col.Bounds()
	}
	col.Children(func() {
		shown := text
		if ps.sel != nil {
			if ps.sel.Remote || ps.sel.Machine != "" {
				shown = hdcRemoteReplyLinked(text)
			} else {
				shown = hdcReplyLinkedIn(text, a.hdcLinkDirs(ps.sel), hdcHome()) // hdc_filelinks.go; a lead's threads' folders too (lead_filelinks.go)
			}
		}
		if id != "" {
			end := a.findMD(&md.reply, id, "a") // hdc_find.go
			// hdc_cite.go: a cite's jump marks its passage.
			endCite := a.hdcCiteMarkMD(c, p, ps, &md.reply, id)
			hdcReplyMD(c, shown, &md.reply, live)
			endCite()
			end()
		} else {
			hdcReplyMD(c, shown, &md.reply, live)
		}
		for _, src := range hdcImagePathsCached(text) {
			a.hdcImageCol(c, p, ps, src, 260)
		}
		a.hdcFileCards(c, p, ps, text) // hdc_filecards.go
		a.hdcXmasStocking(c, ps, id)   // hdc_xmas.go
	})
}

// hdcReplyMD builds a reply, flowing in when live.
func hdcReplyMD(c *ui.Context, src string, o *markdown.Options, live bool) {
	if live {
		markdown.Stream(c, src, o)
		return
	}
	markdown.View(c, src, o)
}

// hdcChevron is ChevronRight turning 90° when open, over 200ms ease-out.
func hdcChevron(c *ui.Context, key string, open bool, size float32, col ui.Color) {
	ic := ui.Icon(c.Key(key), hdcs2ChevronRight).Size(size, size).TextColor(col).Shrink(0)
	ic.Rotate(ic.AnimateWith(hdcRevealKey{}, 90*boolf(open), 200*time.Millisecond, twEaseOut))
}

// hdcToggle flips ps.open[id].
func hdcToggle(ps *hdcPaneSt, id string) {
	ps.open[id] = !ps.open[id]
	ps.openedAt = time.Now()
}

// hdcItemIndex is where item id is in items, searched from the end; -1
// when it is not there.
func hdcItemIndex(items []herdr.ChatItem, id string) int {
	if id == "" {
		return -1
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].ID == id {
			return i
		}
	}
	return -1
}

// hdcThinkLive is whether thinking it is what the agent is on now: the
// last item of the chat while the agent works; secs is how long it took,
// from the item before it, 0 when that is not known.
func hdcThinkLive(ps *hdcPaneSt, it *herdr.ChatItem) (live bool, secs int) {
	items := ps.citeItems
	i := hdcItemIndex(items, it.ID)
	if i < 0 {
		return false, 0
	}
	working := ps.sel != nil && ps.sel.Pane.AgentStatus == "working" && !ps.send.held
	if i == len(items)-1 {
		return working, 0
	}
	if i > 0 && !items[i-1].Time.IsZero() && !it.Time.IsZero() {
		if d := it.Time.Sub(items[i-1].Time); d > 0 && d < time.Hour {
			secs = max(1, int(math.Round(d.Seconds())))
		}
	}
	return false, secs
}

// hdcThinking is the agent's thinking as T3Code shows it: open while the
// agent is on it (unless chat.autoCollapseReasoning is on), then folded to
// one "Thought for Ns" line once anything follows; the line opens and closes
// it, and a toggle by hand stays. md renders its body; nil leaves it plain text.
func hdcThinking(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem, md *markdown.Options, autoCollapse bool) {
	id := "think:" + it.ID
	live, secs := hdcThinkLive(ps, it)
	open := live && !autoCollapse
	if v, ok := ps.open[id]; ok {
		open = v
	}
	ui.Column(c.Key("think")).Children(func() {
		b := ui.ButtonBase(c.Key("btn")).Height(chatLine).Gap(3.25).AlignItems(ui.Center).AlignSelf(ui.Start)
		fg := p.MutedForeground
		if b.Hovered() {
			fg = p.Foreground
		}
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		label := hdcThoughtTitle(live, secs)
		b.Children(func() {
			ui.Text(c, label).FontSize(12.5).TextColor(fg)
			hdcChevron(c, "chev", open, 9.75, fg)
		})
		if b.Clicked() {
			ps.open[id] = !open
		}
		hdcReveal(c, "reveal", open, func() {
			// The rail of a run of steps (hdcStepsGroup).
			ui.Column(c).Padding(chatStep, 0, chatStepEnd, 5).Children(func() {
				ui.Column(c).BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Padding(0, 0, 0, 10).Children(func() {
					hdcThoughtBody(c, p, it, md)
				})
			})
		})
	})
}

// hdcThoughtFor is a finished thinking's line: "Thought for Ns" (or "10m 18s"
// once it reaches a minute), or "Thought" when how long isn't known.
func hdcThoughtFor(secs int) string {
	if secs >= 60 {
		return i18n.T("herdr.chat.thoughtForDuration", "Thought for {{duration}}", "duration", fmtElapsed(int64(secs)))
	}
	if secs > 0 {
		return i18n.T("herdr.chat.thoughtFor", "Thought for {{seconds}}s", "seconds", secs)
	}
	return i18n.T("herdr.chat.thought", "Thought")
}

// hdcThoughtTitle is a thinking item's header label: "Thinking" while live,
// otherwise "Thought for Ns" (or "Thought" when how long isn't known).
func hdcThoughtTitle(live bool, secs int) string {
	if live {
		return i18n.T("herdr.chat.thinking", "Thinking")
	}
	return hdcThoughtFor(secs)
}

// hdcFoldThinking is Settings → Chat → Fold thinking: a thought stays one
// line until it is opened, live or inside an opened run of steps.
func (a *App) hdcFoldThinking() bool { return truthy(a.settingAt("chat.autoCollapseReasoning")) }

// hdcStepThinking is one thinking segment inside an expanded steps rail: open
// by default when the outer steps run opens (unless hdcFoldThinking), with a clickable "Thought for Ns"
// header so the reader can fold an individual long thought while keeping
// surrounding tool calls and their outputs open.
func (a *App) hdcStepThinking(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem) {
	a.hdcStepThinkingKeyed(c, p, ps, it, "think:"+it.ID, !a.hdcFoldThinking())
}

func (a *App) hdcStepThinkingKeyed(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem, thinkID string, defaultOpen bool) {
	thinkOpen, chosen := ps.open[thinkID]
	if !chosen {
		thinkOpen = defaultOpen
	}
	live, secs := hdcThinkLive(ps, it)
	ui.Column(c.Key(it.ID)).FillWidth().Padding(0, hdcToolPadX).Children(func() {
		b := ui.ButtonBase(c.Key("btn")).AlignSelf(ui.Start).MinWidth(0).Shrink(1).Gap(3.25).AlignItems(ui.Center)
		fg := p.MutedForeground.Alpha(.8)
		if b.Hovered() {
			fg = p.Foreground
		}
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Text(c, hdcThoughtTitle(live, secs)).FontSize(12).LineHeight(1.4).TextColor(fg)
			hdcChevron(c, "chev", thinkOpen, 9, fg)
		})
		if b.Clicked() {
			ps.open[thinkID] = !thinkOpen
			ps.openedAt = time.Now()
		}
		hdcReveal(c, "body", thinkOpen, func() {
			ui.Column(c).FillWidth().Padding(3.25, 0, 0, 0).Children(func() {
				hdcThoughtBody(c, p, it, &a.hdcMarkdown(p).think)
			})
		})
	})
}

// hdcThoughtBody is a thinking's text; md renders it, nil leaves it plain.
func hdcThoughtBody(c *ui.Context, p *theme.Palette, it *herdr.ChatItem, md *markdown.Options) {
	if md != nil {
		markdown.View(c, it.Text, md)
	} else {
		ui.Text(c, it.Text).FontSize(12.5).LineHeight(1.625).TextColor(p.MutedForeground).Selectable()
	}
}

func (a *App) hdcNotice(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem) {
	body := strings.TrimSpace(it.Text)
	if ev := herdr.ParseNoticeEvent(body); ev != nil {
		a.hdcNoticeEvent(c, p, ps, it, ev)
		return
	}
	if sum := strings.TrimSpace(it.Summary); sum != "" {
		a.hdcCompacted(c, p, ps, it.ID, body, sum)
		return
	}
	if len([]rune(body)) <= 80 && !strings.Contains(body, "\n") {
		fg := p.MutedForeground.Alpha(.8)
		ui.Row(c.Key("divider")).FillWidth().AlignItems(ui.Center).Gap(9.75).Children(func() {
			ui.Box(c).Height(1).Grow(1).Background(p.Border)
			ui.Text(c, body).FontSize(11.5).TextColor(fg).SingleLine().Ellipsis("…").MaxWidthPercent(70).Shrink(1).Selectable()
			ui.Box(c).Height(1).Grow(1).Background(p.Border)
		})
		return
	}
	id := "notice:" + it.ID
	open := ps.open[id]
	long := strings.Count(body, "\n") >= 4 || len([]rune(body)) > 240
	replySurface(c.Key("long"), p).Children(func() {
		b := ui.ButtonBase(c.Key("btn")).FillWidth().MinWidth(0).Justify(ui.Start).AlignItems(ui.Start).Gap(replyRowGap).Padding(12, replyRowPad).Transition(colorFade(hoverDuration))
		if long && b.Hovered() {
			b.Background(p.Foreground.Alpha(.035))
		}
		if !long {
			b.Cursor(ui.CursorDefault)
		}
		b.Children(func() {
			t := ui.Text(c, body).FontSize(12.5).LineHeight(1.6).TextColor(p.MutedForeground).TextAlign(ui.Start).MinWidth(0).Grow(1).Shrink(1).Selectable()
			if !open {
				t.MaxLines(4).Ellipsis("…")
			}
			if long {
				ui.Box(c).Margin(4, 0, 0, 0).Shrink(0).Children(func() {
					hdcChevron(c, "chev", open, 12, p.Foreground.Alpha(.4))
				})
			}
		})
		if long && b.Clicked() {
			hdcToggle(ps, id)
		}
	})
}

// hdcCompacted is a compaction that wrote down its summary: the marker's line,
// with the summary, often pages of it, under it until it is asked for.
func (a *App) hdcCompacted(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, itemID, body, summary string) {
	id := "notice:" + itemID
	open := ps.open[id]
	ui.Column(c.Key("compacted")).FillWidth().Children(func() {
		b := ui.ButtonBase(c.Key("btn")).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(9.75).Label(body)
		fg := p.MutedForeground.Alpha(.8)
		if b.Hovered() {
			fg = p.Foreground
		}
		fg = fadeColor(b, "fg", fg, hoverDuration)
		b.Children(func() {
			ui.Box(c).Height(1).Grow(1).Background(p.Border)
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).MaxWidthPercent(70).Shrink(1).Children(func() {
				ui.Text(c, body).FontSize(11.5).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				hdcChevron(c, "chev", open, 9.75, fg)
			})
			ui.Box(c).Height(1).Grow(1).Background(p.Border)
		})
		if b.Clicked() {
			hdcToggle(ps, id)
		}
		hdcReveal(c, "reveal", open, func() {
			md := a.hdcMarkdown(p)
			// Room for the surface's hairline, which the fold would cut off.
			ui.Column(c).FillWidth().Padding(8, 1, 1, 1).Children(func() {
				replySurface(c, p).Padding(12, replyRowPad).Selectable().Children(func() {
					markdown.View(c, summary, &md.note)
				})
			})
		})
	})
}

func hdcShortModel(model string) string {
	s := strings.TrimSpace(model)
	if i := strings.LastIndex(s, "/"); i >= 0 && i+1 < len(s) {
		s = s[i+1:]
	}
	if base, effort, ok := strings.Cut(s, ":"); ok && base != "" {
		return herdr.ModelDisplayName(base) + ":" + effort
	}
	return herdr.ModelDisplayName(s)
}

func hdcNoticeSubjectIcon(subject string) *ui.SVG {
	switch subject {
	case "command":
		return hdciSquareTerminal
	case "agent":
		return hdciUsers
	case "monitor":
		return hdciMonitor
	default:
		return hdciLayers
	}
}

func (a *App) hdcNoticeEvent(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem, ev *herdr.NoticeEvent) {
	tool := it.Tool
	isAgentDetail := false
	hasDetail := false
	if tool != nil {
		_, hasCmd := hdcStr(tool.Input["command"])
		isAgentDetail = !hasCmd && (ev.Subject == "agent" || tool.Name == "Agent")
		if isAgentDetail {
			prompt, _ := hdcStr(tool.Input["prompt"])
			hasDetail = strings.TrimSpace(prompt) != "" || strings.TrimSpace(tool.Result) != "" || len(tool.ResultImages) > 0
		} else {
			hasDetail = strings.TrimSpace(tool.Result) != "" || len(tool.Input) > 0 || len(tool.ResultImages) > 0
		}
	}
	opens := hasDetail || len([]rune(ev.Name)) > 72 || strings.Contains(ev.Name, "\n")
	id := "event:" + it.ID
	open := ps.open[id]

	icon, tint := hdciCircleDot, p.MutedForeground
	var said, fault, note string // how it ended; what of that the row writes out
	switch ev.State {
	case "done":
		icon, tint = luCheck, hdsEmerald500
		said = i18n.T("herdr.chat.event.finished", "Finished")
		if ev.Subject == "command" {
			said = i18n.T("herdr.chat.event.completed", "Completed")
		}
	case "failed":
		icon, tint = hdciCircleX, msgRed(p)
		said = i18n.T("herdr.chat.event.failed", "Failed")
		if ev.ExitCode != nil {
			said = i18n.T("herdr.chat.event.exit", "Exited with code {{code}}", "code", strconv.Itoa(*ev.ExitCode))
		}
		fault = said
	case "waiting":
		icon = hdciHourglass
		said = i18n.T("herdr.chat.event.waiting", "Waiting on its background work")
		note = said
	case "stopped":
		icon = hdciCircleStop
		said = i18n.T("herdr.chat.event.stopped", "Stopped")
		note = said
	case "other":
		said = ev.Rest
		note = said
	}
	subjects := map[string]string{"command": "Background command", "agent": "Agent", "monitor": "Monitor", "task": "Task"}
	subject := i18n.T("herdr.chat.event."+ev.Subject, subjects[ev.Subject])

	var who []string // which agent, on what model
	if tool != nil && ev.Subject == "agent" {
		if k, ok := hdcStr(tool.Input["agent"]); ok {
			if k = strings.TrimSpace(k); k != "" && !strings.EqualFold(k, subject) {
				who = append(who, k)
			}
		}
		if m, ok := hdcStr(tool.Input["model"]); ok && strings.TrimSpace(m) != "" {
			who = append(who, hdcShortModel(m))
		}
	}
	// How long it took, else when it ended.
	var when string
	if tool != nil && !tool.StartedAt.IsZero() && it.Time.After(tool.StartedAt) {
		when = fmtElapsed(int64(it.Time.Sub(tool.StartedAt).Round(time.Second) / time.Second))
	} else if !it.Time.IsZero() {
		when = hdsClock(it.Time.Local())
	}
	filled := func(ss ...string) []string { return slices.DeleteFunc(ss, func(s string) bool { return s == "" }) }

	replySurface(c.Key("event"), p).Children(func() {
		if replyRowView(c.Key("btn"), p, replyItem{
			mark: func() {
				ui.Icon(c, hdcNoticeSubjectIcon(ev.Subject)).Size(replyMark, replyMark).TextColor(p.MutedForeground)
			},
			title: ev.Name,
			fault: fault,
			place: strings.Join(filled(append([]string{note}, who...)...), " · "),
			label: ev.Name,
			about: strings.Join(filled(append([]string{said, subject, when}, who...)...), ", "),
			state: func() {
				ui.Icon(c, icon).Size(12, 12).Shrink(0).TextColor(tint)
				if when != "" {
					replyWord(c, when, p.MutedForeground)
				}
			},
			folds: opens,
			still: !opens,
			open:  open,
		}) {
			hdcToggle(ps, id)
		}
		if hasDetail {
			replyFold(c, p, open, func() { a.hdcNoticeEventDetail(c, p, ps, isAgentDetail, tool) })
		}
	})
}

func (a *App) hdcNoticeEventDetail(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, isAgent bool, tool *herdr.ToolCall) {
	if isAgent {
		md := a.hdcMarkdown(p)
		ui.Column(c.Key("agent")).FillWidth().MinWidth(0).Gap(10).Children(func() {
			if prompt, ok := hdcStr(tool.Input["prompt"]); ok && strings.TrimSpace(prompt) != "" {
				ui.Column(c.Key("prompt")).FillWidth().BorderWidth(0, 0, 0, 2).BorderColor(p.Border).Padding(0, 0, 0, 9).Children(func() {
					ui.Text(c, strings.TrimSpace(prompt)).FontSize(12.5).LineHeight(1.55).TextColor(p.MutedForeground).TextAlign(ui.Start).Selectable()
				})
			}
			if report := strings.TrimSpace(tool.Result); report != "" {
				ui.Scroll(c.Key("report")).MaxHeight(380).Children(func() {
					ui.Column(c).FillWidth().Selectable().Children(func() {
						markdown.View(c, report, &md.note)
					})
				})
			}
			if len(tool.ResultImages) > 0 {
				strip := ui.ScrollHorizontal(c.Key("imgs")).FillWidth()
				vp := strip.Bounds()
				strip.Children(func() {
					ui.Row(c).Gap(6.5).Children(func() {
						for _, im := range tool.ResultImages {
							a.hdcImage(c, p, ps, im.URL, 200, vp)
						}
					})
				})
			}
		})
		return
	}
	ui.Column(c.Key("tool")).FillWidth().MinWidth(0).Gap(8).Children(func() {
		a.hdcToolDetail(c, p, tool)
		if len(tool.ResultImages) > 0 {
			strip := ui.ScrollHorizontal(c.Key("imgs")).FillWidth()
			vp := strip.Bounds()
			strip.Children(func() {
				ui.Row(c).Gap(6.5).Children(func() {
					for _, im := range tool.ResultImages {
						a.hdcImage(c, p, ps, im.URL, 200, vp)
					}
				})
			})
		}
	})
}

func hdcCommandBubble(c *ui.Context, p *theme.Palette, text string, onTerminal bool, showScreen func()) {
	ui.Column(c.Key("cmd")).FillWidth().AlignItems(ui.End).Gap(3.25).Padding(0, 0, 0, 39).Children(func() {
		ui.Column(c).MaxWidthPercent(100).Radius(13).Background(p.Muted).Padding(6.5, 11.375).Children(func() {
			ui.Text(c, strings.TrimSpace(text)).Font(theme.FontMono).FontSize(13).LineHeight(1.55).TextColor(p.Foreground).Selectable()
		})
		if onTerminal {
			fg := p.MutedForeground.Alpha(.8)
			ui.Row(c.Key("term")).Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("herdr.chat.commandOnTerminal", "Shown on the terminal")).FontSize(11).TextColor(fg)
				if showScreen != nil {
					b := ui.ButtonBase(c.Key("show")).Gap(3.25).AlignItems(ui.Center)
					bf := p.MutedForeground
					if b.Hovered() {
						bf = p.Foreground
					}
					b.Children(func() {
						ui.Icon(c, hdciSquareTerminal).Size(9.75, 9.75).TextColor(bf)
						ui.Text(c, i18n.T("herdr.pane.showScreen", "Show terminal")).FontSize(11).FontWeight(500).TextColor(bf)
					})
					if b.Clicked() {
						showScreen()
					}
				}
			})
		}
	})
}

func hdcCommandOutput(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem) {
	text := it.Text
	long := len(text) > 900 || strings.Count(text, "\n") >= 12
	id := "out:" + it.ID
	open := ps.open[id]
	ui.Column(c.Key("output")).MinWidth(0).AlignItems(ui.Start).Gap(3.25).Children(func() {
		pre := ui.ScrollHorizontal(c.Key("pre")).MaxWidthPercent(100).Radius(radiusMd+2).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.4)).Padding(6.5, 9.75)
		if long && !open {
			pre.MaxHeight(220).Clip()
		}
		pre.Children(func() {
			ui.Text(c, text).Font(theme.FontMono).FontSize(11.5).LineHeight(1.5).TextColor(p.MutedForeground).NoWrap().Selectable()
		})
		if long {
			b := ui.ButtonBase(c.Key("more"))
			fg := p.MutedForeground
			if b.Hovered() {
				fg = p.Foreground
			}
			label := i18n.T("herdr.chat.outputMore", "Show all")
			if open {
				label = i18n.T("herdr.chat.outputLess", "Show less")
			}
			b.Children(func() { ui.Text(c, label).FontSize(11).TextColor(fg) })
			if b.Clicked() {
				hdcToggle(ps, id)
			}
		}
	})
}

func (a *App) hdcRecap(c *ui.Context, p *theme.Palette, text, ask string) {
	md := a.hdcMarkdown(p)
	replySurface(c.Key("recap"), p).Padding(12, replyRowPad).Children(func() {
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).Margin(0, 0, 3.25, 0).Children(func() {
			ui.Icon(c, hdciHistory).Size(11.375, 11.375).TextColor(p.MutedForeground)
			ui.Text(c, i18n.T("herdr.chat.recap", "Recap")).FontSize(11).FontWeight(500).TextColor(p.MutedForeground)
		})
		ui.Column(c).Selectable().Children(func() {
			if ask != "" {
				ui.Text(c, i18n.T("herdr.chat.recapAsk", "Original request: {{ask}}", "ask", ask)).FontSize(12.5).LineHeight(1.55).TextColor(p.MutedForeground).TextAlign(ui.Start).FillWidth().Margin(0, 0, 4.875, 0)
			}
			markdown.View(c, strings.TrimSpace(text), &md.note)
		})
	})
}

func (a *App) hdcTeammate(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem) {
	text := strings.TrimSpace(it.Text)
	preview := strings.TrimSpace(it.Summary)
	if preview == "" {
		preview, _, _ = strings.Cut(text, "\n")
	}
	from := it.From
	if from == "" {
		from = "?"
	}
	id := "mate:" + it.ID
	open := ps.open[id]
	md := a.hdcMarkdown(p)
	if open {
		preview = ""
	}
	name := i18n.T("herdr.chat.teammateMessage", "Message from @{{name}}", "name", from)
	replySurface(c.Key("mate"), p).Children(func() {
		if replyRowView(c.Key("btn"), p, replyItem{
			mark:  func() { ui.Icon(c, hdciMessageSquare).Size(replyMark, replyMark).TextColor(p.MutedForeground) },
			title: name,
			place: preview,
			label: name,
			about: preview,
			folds: true,
			open:  open,
		}) {
			hdcToggle(ps, id)
		}
		replyFold(c, p, open, func() {
			ui.Column(c).FillWidth().Selectable().Children(func() {
				markdown.View(c, text, &md.note)
			})
		})
	})
}

// ---- tools ----

func hdcToolIcon(name string) *ui.SVG {
	switch name {
	case "Bash", "BashOutput", "eval":
		return hdciSquareTerminal
	case "Read":
		return hdciFileText
	case "Write":
		return hdciFilePen
	case "Edit", "MultiEdit", "NotebookEdit":
		return hdciPencil
	case "Grep", "Glob":
		return hdciSearch
	case "WebFetch", "WebSearch":
		return hdciGlobe
	case "Task", "Agent":
		return hdciUsers
	case "TodoWrite", "todo_write", "todowrite", "update_plan", "update_steps":
		return hdciListChecks
	}
	if strings.HasPrefix(name, "mcp__") {
		return hdciPuzzle
	}
	return hdciWrench
}

func hdcIsSubagent(t *herdr.ToolCall) bool { return t.Name == "Agent" || t.Name == "Task" }

func hdcToolStatus(c *ui.Context, p *theme.Palette, t *herdr.ToolCall) {
	switch {
	case !t.Done:
		hdcSpin(c, 11.375, p.MutedForeground)
	case t.IsError:
		ui.Icon(c, hdciCircleAlert).Size(11.375, 11.375).TextColor(p.Destructive).Shrink(0)
	default:
		ui.Icon(c, hdcs2Check).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.7)).Shrink(0)
	}
}

func hdcStr(v any) (string, bool) { s, ok := v.(string); return s, ok }

func (a *App) hdcCode(c *ui.Context, p *theme.Palette, code, lang string) {
	// The box Alma's own steps use, scrolling sideways; shiki's one-light /
	// one-dark-pro colours (hdc_code.go).
	box := msgToolBox(c, p).FillWidth().MinWidth(0).TextColor(p.Foreground)
	blocks := hdcCodeBlocks(box, code, lang, p.Dark)
	box.Children(func() {
		ui.ScrollHorizontal(c.Key("x")).FillWidth().Children(func() {
			ui.Column(c.Key("lines")).Padding(chatBoxY, chatBoxX).Children(func() {
				codeFont := a.uiCodeFont()
				for i, b := range blocks {
					ui.RichText(c.Key(i), b.spans...).Font(codeFont).FontSize(hdcCodeSize).LineHeight(1.5).NoWrap().
						MinHeight(hdcCodeSize * 1.5 * float32(b.lines)).Selectable()
				}
			})
		})
	})
}

// hdcDiff is EditToolDiff: the change as numbered lines, red out, green in.
func hdcDiff(c *ui.Context, p *theme.Palette, oldS, newS, path string) {
	red, green := ui.Hex("#b17d78").Alpha(.15), ui.Hex("#87ae8d").Alpha(.15)
	box := ui.Column(c).FillWidth().Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.4)).Clip()
	runs := hdcDiffRuns(box, oldS, newS)
	box.Children(func() {
		if path != "" {
			ui.Row(c).Padding(4.875, 8.125).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
				ui.Text(c, path).Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
			})
		}
		ui.ScrollHorizontal(c).Children(func() {
			ui.Column(c).Grow(1).Children(func() {
				for i, r := range runs {
					bg, fg := ui.Transparent, p.MutedForeground
					switch r.op {
					case '-':
						bg, fg = red, msgRed(p)
					case '+':
						bg, fg = green, msgGreen(p)
					}
					ui.Row(c.Key(i)).Height(18 * float32(r.lines)).Background(bg).Children(func() {
						ui.Text(c, r.nums).Font(theme.FontMono).FontSize(textXs).FixedLineHeight(18).TextColor(fg).
							Width(45.5).TextAlign(ui.End).PaddingEnd(6.5).Shrink(0).Unselectable()
						ui.Text(c, r.text).Font(theme.FontMono).FontSize(textXs).FixedLineHeight(18).TextColor(p.Foreground).NoWrap().Selectable()
					})
				}
			})
		})
	})
}

func hdcTodoList(c *ui.Context, p *theme.Palette, todos []herdr.TodoItem) {
	ui.Column(c).Gap(4.875).Children(func() {
		for _, td := range todos {
			icon := hdciCircle
			switch td.Status {
			case "completed":
				icon = hdciCircleCheck
			case "in_progress":
				icon = hdciCircleDot
			}
			ic, fg := p.MutedForeground, p.Foreground
			if td.Status == "in_progress" {
				ic = p.Foreground
			}
			if td.Status == "completed" {
				fg = p.MutedForeground
			}
			ui.Row(c).Gap(6.5).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, icon).Size(11.375, 11.375).TextColor(ic).Shrink(0).Margin(1.625, 0, 0, 0)
				tx := ui.Text(c, td.Content).FontSize(12.5).TextColor(fg).TextAlign(ui.Start)
				if td.Status == "completed" {
					tx.Strikethrough()
				}
			})
		}
	})
}

// hdcToolDetail is ToolDetail: what the call was given, and what it gave back.
func (a *App) hdcToolDetail(c *ui.Context, p *theme.Palette, t *herdr.ToolCall) {
	in := t.Input
	filePath, _ := hdcStr(in["file_path"])
	ui.Column(c.Key("detail")).FillWidth().MinWidth(0).Gap(chatStep).Children(func() {
		switch t.Name {
		case "Bash":
			if s, ok := hdcStr(in["command"]); ok && s != "" {
				a.hdcCode(c, p, s, "bash")
			}
		case "Edit":
			o, _ := hdcStr(in["old_string"])
			n, _ := hdcStr(in["new_string"])
			hdcDiff(c, p, o, n, filePath)
		case "MultiEdit":
			edits, _ := in["edits"].([]any)
			for i, e := range edits {
				m, _ := e.(map[string]any)
				o, _ := hdcStr(m["old_string"])
				n, _ := hdcStr(m["new_string"])
				ep, _ := hdcStr(m["file_path"])
				if ep == "" {
					ep = filePath
				}
				ui.Column(c.Key(i)).FillWidth().Children(func() { hdcDiff(c, p, o, n, ep) })
			}
		case "Write":
			if s, ok := hdcStr(in["content"]); ok {
				lang := "text"
				if i := strings.LastIndex(filePath, "."); i >= 0 {
					lang = filePath[i+1:]
				}
				a.hdcCode(c, p, s, lang)
			}
		case "TodoWrite", "todo_write", "todowrite":
			hdcTodoList(c, p, herdr.ParseTodos(in["todos"]))
		case "update_plan":
			hdcTodoList(c, p, herdr.ParseTodos(in["plan"]))
		case "update_steps":
			hdcTodoList(c, p, herdr.ParseTodos(in["steps"]))
		case "eval":
			if s, ok := hdcStr(in["code"]); ok && s != "" {
				lang, _ := hdcStr(in["language"])
				switch lang {
				case "py":
					lang = "python"
				case "js":
					lang = "javascript"
				case "":
					lang = "text"
				}
				a.hdcCode(c, p, s, lang)
			} else {
				hdcToolFields(c, p, in, hdcToolGist(t))
			}
		default:
			hdcToolFields(c, p, in, hdcToolGist(t))
		}
		if filePath != "" && t.Name != "Edit" && t.Name != "MultiEdit" {
			ui.Text(c, filePath).Font(theme.FontMono).FontSize(11.5).TextColor(p.MutedForeground).Selectable()
		}
		isTodoTool := t.Name == "TodoWrite" || t.Name == "todo_write" || t.Name == "todowrite" || t.Name == "update_plan" || t.Name == "update_steps"
		if t.Result != "" && (!isTodoTool || t.IsError) {
			fg := p.MutedForeground
			if t.IsError {
				fg = p.Destructive
			}
			ui.Scroll(c.Key("result")).MaxHeight(260).Children(func() {
				monoLinked(c, p, t.Result, 12, 1.625, fg) // codeurl.go
			})
		}
	})
}

func (a *App) hdcToolCard(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, t *herdr.ToolCall) {
	if hdcIsSubagent(t) {
		a.hdcSubagentCard(c, p, ps, t, time.Time{})
		return
	}
	if hdcIsAsk(t) && a.hdcAskCard(c, p, t) {
		return
	}
	id := "tool:" + t.ID
	open := hdcOpenAs(ps, id, func() bool {
		return !ps.readOnly && !hdcIsSubagent(t) && hdcToolDefaultOpen(a.ux25ToolExpandMode(), t.Name)
	})
	// A line, not a card ("你不要用卡片，设计的精致一点"): glyph, name, the
	// call's gist in mono, the status at the end; a soft wash on hover, and
	// the detail opens indented under the name, with no box around it.
	ui.Column(c.Key("tool:" + t.ID)).FillWidth().Children(func() {
		b := ui.ButtonBase(c.Key("btn")).FillWidth().MinWidth(0).Height(chatLine).Gap(6.5).AlignItems(ui.Center).Padding(0, hdcToolPadX).Radius(radiusMd).Transition(colorFade(hoverDuration))
		if b.Hovered() {
			b.Background(rowHover(p))
		}
		name := p.Foreground.Alpha(.8)
		if t.IsError {
			name = p.Destructive
		}
		b.Children(func() {
			ui.Icon(c, hdcToolIcon(t.Name)).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.8)).Shrink(0)
			ui.Text(c, t.Name).FontSize(12.5).LineHeight(1.4).FontWeight(500).TextColor(name).Shrink(0)
			ui.Text(c, hdcToolGist(t)).Font(theme.FontMono).FontSize(11.5).LineHeight(1.5).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Shrink(1).TextAlign(ui.Start)
			hdcToolStatus(c, p, t)
		})
		if b.Clicked() {
			if hdcIsSubagent(t) {
				a.hdcOpenSubagent(ps, t)
			} else {
				hdcToggle(ps, id)
			}
		}
		if open {
			ui.Column(c.Key("detail")).FillWidth().Padding(chatTight, hdcToolPadX, chatTight, hdcToolIndent).Children(func() {
				a.hdcToolDetail(c, p, t)
			})
		}
		if len(t.ResultImages) > 0 {
			strip := ui.ScrollHorizontal(c.Key("imgs")).FillWidth()
			vp := strip.Bounds()
			strip.Children(func() {
				ui.Row(c).Gap(6.5).Padding(chatTight, hdcToolPadX, chatTight, hdcToolIndent).Children(func() {
					for _, im := range t.ResultImages {
						a.hdcImage(c, p, ps, im.URL, 200, vp)
					}
				})
			})
		}
	})
}

// hdcToolGist is the row's line for t: the URL a fetch went to, else the
// summary the server made.
func hdcToolGist(t *herdr.ToolCall) string {
	if u, _ := hdcStr(t.Input["url"]); u != "" && strings.Contains(strings.ToLower(t.Name), "fetch") {
		return u
	}
	return t.Summary
}

// hdcToolFields is a call's input as name and value lines, not raw JSON
// ("把这个裸JSON显示出来感觉很low"): what the row already shows is left
// out, links open, and a nested value is one compact line.
func hdcToolFields(c *ui.Context, p *theme.Palette, in map[string]any, shown string) {
	// The agent's own order, which the decoder keeps under a hidden key.
	order, _ := in[herdr.ChatKeyOrder].([]string)
	if order == nil {
		for k := range in {
			order = append(order, k)
		}
		sort.Strings(order)
	}
	keys := make([]string, 0, len(order))
	for _, k := range order {
		v, ok := in[k]
		if k == herdr.ChatKeyOrder || !ok || v == nil {
			continue
		}
		if s, ok := v.(string); ok && (s == "" || s == shown) {
			continue
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return
	}
	ui.Column(c.Key("fields")).FillWidth().MinWidth(0).Gap(3.25).Children(func() {
		for _, k := range keys {
			v := in[k]
			s, ok := v.(string)
			if !ok {
				s = herdr.ChatJSONIndent(v)
			}
			ui.Row(c.Key(k)).FillWidth().MinWidth(0).Gap(9.75).AlignItems(ui.Start).Children(func() {
				ui.Text(c, k).FontSize(12).LineHeight(1.625).TextColor(p.MutedForeground.Alpha(.8)).Shrink(0).MinWidth(65)
				ui.Column(c).MinWidth(0).Grow(1).Shrink(1).Children(func() {
					monoLinked(c, p, hdcClip(s, 2000), 12, 1.625, p.Foreground.Alpha(.85))
				})
			})
		}
	})
}

func hdcClip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// hdcToolPadX is a tool row's horizontal inset, shared with thinking items in
// the same steps rail so their left edges align while hovered rows keep a gap
// from the hairline.
const hdcToolPadX = 6.5

// hdcToolIndent puts a tool's detail under its name: the row's inset, the
// glyph and the gap after it.
const hdcToolIndent = hdcToolPadX + 11.375 + 6.5

// ---- step runs ----

var hdcStepOrder = []string{"command", "edit", "read", "search", "web", "agent", "other"}

var hdcStepMCP = lazyre.New(`^mcp__([^_]+(?:_[^_]+)*)__(.+)$`)

func hdcNormalizeStepTool(name string) string {
	s := strings.TrimSpace(name)
	switch {
	case strings.HasPrefix(s, "default_api:"):
		return s[len("default_api:"):]
	case strings.HasPrefix(s, "functions."):
		return s[len("functions."):]
	case strings.HasPrefix(s, "mcp_tools_"):
		return s[len("mcp_tools_"):]
	}
	return s
}

func hdcPrettyStepToolName(name string) string {
	s := hdcNormalizeStepTool(name)
	if strings.HasPrefix(s, "mcp__") {
		if m := hdcStepMCP.FindStringSubmatch(s); m != nil {
			s = m[2]
		}
	}
	s = strings.NewReplacer("_", " ", "-", " ").Replace(strings.TrimSpace(s))
	if r := []rune(s); len(r) > 0 {
		return strings.ToUpper(string(r[0])) + string(r[1:])
	}
	return s
}

func hdcStepKind(name string) string {
	switch strings.ToLower(hdcNormalizeStepTool(name)) {
	case "bash", "bashoutput", "shell", "exec_command", "local_shell", "run_command", "terminal":
		return "command"
	case "edit", "multiedit", "write", "notebookedit", "apply_patch", "edit_file", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content":
		return "edit"
	case "read", "view", "read_file", "view_file", "view_file_outline", "view_code_item", "list_dir":
		return "read"
	case "grep", "glob", "ls", "find", "search", "grep_search", "find_by_name", "search_files", "ripgrep":
		return "search"
	case "webfetch", "websearch", "web_search", "search_web", "read_url_content", "fetch_url":
		return "web"
	case "task", "agent", "invoke_subagent", "subagent":
		return "agent"
	}
	return "other"
}

var hdcStepEnglish = map[string][2]string{
	"command": {"ran {{count}} command", "ran {{count}} commands"},
	"edit":    {"edited {{count}} file", "edited {{count}} files"},
	"read":    {"read {{count}} file", "read {{count}} files"},
	"search":  {"searched once", "searched {{count}} times"},
	"web":     {"looked up {{count}} page", "looked up {{count}} pages"},
	"agent":   {"ran {{count}} subagent", "ran {{count}} subagents"},
	"other":   {"{{count}} other step", "{{count}} other steps"},
}

// hdcStepsSummary is useStepsSummary: "Ran 4 commands, edited 2 files".
// Unclassified tools surface their own concise summary or prettified name
// instead of an opaque "1 other step" whenever possible.
func hdcStepsSummary(tools []*herdr.ToolCall) string {
	counts := map[string]int{}
	files := map[string]bool{}
	var others []*herdr.ToolCall
	for _, t := range tools {
		k := hdcStepKind(t.Name)
		if k == "edit" {
			path := herdr.ChatFirstString("file_path", t.Input)
			if path == "" {
				path = herdr.ChatFirstString("path", t.Input)
			}
			if path != "" {
				if files[path] {
					continue
				}
				files[path] = true
			}
		}
		if k == "other" {
			others = append(others, t)
		}
		counts[k]++
	}
	var parts []string
	for _, k := range hdcStepOrder {
		if n := counts[k]; n > 0 {
			if k == "other" {
				if lbl := hdcOtherStepsLabel(others); lbl != "" {
					parts = append(parts, lbl)
					continue
				}
			}
			e := hdcStepEnglish[k]
			parts = append(parts, hdcPlural("herdr.steps."+k, e[0], e[1], n))
		}
	}
	line := strings.Join(parts, i18n.T("herdr.steps.separator", ", "))
	if r := []rune(line); len(r) > 0 {
		return strings.ToUpper(string(r[0])) + string(r[1:])
	}
	return line
}

func hdcOtherStepsLabel(others []*herdr.ToolCall) string {
	if len(others) == 0 {
		return ""
	}
	if len(others) == 1 {
		if s := strings.TrimSpace(others[0].Summary); s != "" {
			return hdcClip(strings.Join(strings.Fields(s), " "), 56)
		}
		if nm := hdcPrettyStepToolName(others[0].Name); nm != "" {
			return nm
		}
		return ""
	}
	first := hdcPrettyStepToolName(others[0].Name)
	if first == "" {
		return ""
	}
	for _, t := range others[1:] {
		if hdcPrettyStepToolName(t.Name) != first {
			return ""
		}
	}
	return first + " ×" + strconv.Itoa(len(others))
}

// A subagent is no step: it stands on a line of its own, so two at work
// read as two (hdcSubagentCard).
func hdcIsStep(it herdr.ChatItem) bool {
	if it.Kind == herdr.KindTool && it.Tool != nil && hdcIsSubagent(it.Tool) {
		return false
	}
	// A question to the user stands on its own, as in Alma's chat.
	if it.Kind == herdr.KindTool && hdcIsAsk(it.Tool) && hdcAskPart(it.Tool) != nil {
		return false
	}
	return it.Kind == herdr.KindTool
}

// hdcStepHead is whether an item belongs to an activity run: a step tool call,
// or the agent's thinking interleaved with step calls.
func hdcStepHead(it herdr.ChatItem) bool {
	return hdcIsStep(it) || it.Kind == herdr.KindThinking
}

// hdcIsStepsGroup is whether a group is drawn as a run of steps.
func hdcIsStepsGroup(g []herdr.ChatItem) bool {
	return len(g) > 1 || hdcIsStep(g[0])
}

// hdcSupersededNotices is herdr.SupersededNotices of a pane's loaded items,
// worked out again only when they change.
func hdcSupersededNotices(ps *hdcPaneSt, all []herdr.ChatItem) map[string]bool {
	if len(all) == 0 {
		return nil
	}
	key := strconv.Itoa(len(all)) + "|" + all[0].ID + "|" + all[len(all)-1].ID
	if ps.supersededKey != key {
		ps.superseded, ps.supersededKey = herdr.SupersededNotices(all), key
	}
	return ps.superseded
}

// hdcStepGroups folds every contiguous run of thinking and step tool calls
// between messages into one group (mirroring Alma Chat's ActivitySegment),
// so a multi-step agent turn collapses into one readable summary line instead
// of dozens of stacked "Thought for Ns · 1 other step" rows. Pure-thinking
// runs with no tools still render as standalone thinking.
func hdcStepGroups(items []herdr.ChatItem) [][]herdr.ChatItem {
	var groups [][]herdr.ChatItem
	for _, it := range items {
		if n := len(groups); hdcStepHead(it) && n > 0 && hdcStepHead(groups[n-1][0]) {
			groups[n-1] = append(groups[n-1], it)
		} else {
			groups = append(groups, []herdr.ChatItem{it})
		}
	}
	return groups
}

// What a run of steps shows under its line.
type hdcStepsShown int

const (
	hdcStepsLine hdcStepsShown = iota // nothing
	hdcStepsTail                      // its last few steps, while the agent is on them
	hdcStepsAll
)

// hdcStepsLiveTail is how many steps hdcStepsTail is.
const hdcStepsLiveTail = 4

// hdcStepsShows is what run id shows. Until the reader folds or unfolds it,
// Settings → Chat → Tool calls says: Auto keeps the last few steps in view
// while the agent is on them, then the line; Expanded all of it; Folded the
// line, live too. A click then folds whatever shows to the line, and the
// line opens to all of it. A folded live run used to go on showing its last
// steps, so the click did nothing one could see (X: @elespitter). The
// read-only archive preview starts folded.
func (a *App) hdcStepsShows(ps *hdcPaneSt, id string, live bool) hdcStepsShown {
	if open, chosen := ps.open[id]; chosen {
		if open {
			return hdcStepsAll
		}
		return hdcStepsLine
	}
	mode := a.ux25ToolExpandMode()
	switch {
	case mode == "always" && !ps.readOnly:
		return hdcStepsAll
	case mode != "never" && live:
		return hdcStepsTail
	}
	return hdcStepsLine
}

// hdcStepsGroup is StepsGroup: a run of thinking and tool calls folded to one
// quiet line — showing the persisted tool-model summary when settled, or a
// clean deterministic fallback while loading / offline. span is how long the
// run took (hdcStepsSpans), drawn after the line once it is done; 0 for none.
func (a *App) hdcStepsGroup(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, items []herdr.ChatItem, settled bool, span time.Duration) {
	var tools []*herdr.ToolCall
	thoughtCount := 0
	thoughtSecs := 0
	for i := range items {
		switch items[i].Kind {
		case herdr.KindTool:
			if items[i].Tool != nil {
				tools = append(tools, items[i].Tool)
			}
		case herdr.KindThinking:
			thoughtCount++
			_, secs := hdcThinkLive(ps, &items[i])
			thoughtSecs += secs
		}
	}
	if len(tools) == 0 {
		ui.Column(c.Key("steps")).FillWidth().Gap(chatStep).Children(func() {
			for i := range items {
				ui.Column(c.Key(items[i].ID)).FillWidth().Children(func() { a.hdcItemView(c, p, ps, &items[i], nil) })
			}
		})
		return
	}
	var liveThought *herdr.ChatItem
	if last := &items[len(items)-1]; last.Kind == herdr.KindThinking {
		if live, _ := hdcThinkLive(ps, last); live {
			liveThought = last
		}
	}
	id := "steps:" + items[0].ID
	var running *herdr.ToolCall
	failed := false
	var images []herdr.ChatImage
	for _, t := range tools {
		if !t.Done && running == nil {
			running = t
		}
		failed = failed || t.IsError
		images = append(images, t.ResultImages...)
	}
	// Live: the turn is still working on this trailing steps group (or a
	// tool/thought inside it is active).
	held := !settled && !ps.readOnly
	live := running != nil || liveThought != nil || held
	groupSettled := !live
	shows := a.hdcStepsShows(ps, id, live)
	open := shows == hdcStepsAll
	ui.Column(c.Key("steps")).FillWidth().Children(func() {
		foldedImgs := !open && !live && len(images) > 0
		ui.Row(c.Key("hdr")).FillWidth().MinHeight(chatLine).AlignItems(ui.Center).Gap(8).Children(func() {
			b := ui.ButtonBase(c.Key("btn")).MinWidth(0).Shrink(1).Gap(3.25).AlignItems(ui.Center)
			fg := p.MutedForeground
			if b.Hovered() {
				fg = p.Foreground
			}
			fg = fadeColor(b, fgKey{}, fg, hoverDuration)
			b.Children(func() {
				var label string
				switch {
				case running != nil:
					hdcSpin(c, 9.75, fg).Margin(0, 1.625, 0, 0)
					label = running.Summary
					if label == "" {
						label = hdcPrettyStepToolName(running.Name)
					}
				case liveThought != nil:
					hdcSpin(c, 9.75, fg).Margin(0, 1.625, 0, 0)
					label = i18n.T("herdr.chat.thinking", "Thinking")
				case live:
					hdcSpin(c, 9.75, fg).Margin(0, 1.625, 0, 0)
					label = hdcStepsSummary(tools)
					if label == "" {
						label = i18n.T("herdr.pane.working", "Working…")
					}
				default:
					// One glyph leads the folded run, so the line reads as the
					// work at a glance, apart from the reply's prose.
					ui.Icon(c.Key("lead"), hdciWrench).Size(11.375, 11.375).TextColor(fg).Shrink(0).Margin(0, 1.625, 0, 0)
					if ai := a.tgsHerdrFor(ps.sel, items, groupSettled); ai != "" {
						label = ai
					} else {
						label = hdcStepsSummary(tools)
						if thoughtCount > 0 {
							label = hdcThoughtFor(thoughtSecs) + " · " + label
						}
					}
				}
				ui.Text(c, label).FontSize(13).LineHeight(1.4).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).TextAlign(ui.Start) // m2: leading 1.4, as the reference (18.2)
				// How long the run took, beside its line and never cut by it.
				if span > 0 && !live {
					ui.Text(c.Key("span"), fmtElapsed(int64(span/time.Second))).FontSize(13).LineHeight(1.4).FontFeatures("tnum").TextColor(fg.Alpha(.6)).SingleLine().Shrink(0).Margin(0, 0, 0, 3.25)
				}
				if failed && !live {
					ui.Icon(c, hdciCircleAlert).Size(9.75, 9.75).TextColor(fg).Shrink(0).Margin(0, 0, 0, 1.625)
				}
				hdcChevron(c, "chev", shows != hdcStepsLine, 9.75, fg)
			})
			if b.Clicked() {
				ps.open[id] = shows == hdcStepsLine
				ps.openedAt = time.Now()
			}
			if foldedImgs {
				ui.Spacer(c)
				a.hdcMiniImageStrip(c, p, ps, images)
			}
		})
		tail := func() {
			tail := items
			if len(tail) > hdcStepsLiveTail {
				tail = tail[len(tail)-hdcStepsLiveTail:]
			}
			foldThinking := a.hdcFoldThinking()
			ui.Column(c).FillWidth().Padding(chatStep, 0, chatStepEnd, 5).Children(func() {
				ui.Column(c).FillWidth().Gap(chatStep).Padding(0, 0, 0, 5).BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
					for i := range tail {
						it := &tail[i]
						if it.Kind == herdr.KindThinking {
							if liveThought == nil || it.ID != liveThought.ID {
								a.hdcStepThinkingKeyed(c, p, ps, it, "live-think:"+it.ID, false)
							} else if !foldThinking {
								ui.Column(c.Key("live-think:"+it.ID)).FillWidth().Padding(0, hdcToolPadX).Children(func() {
									hdcThoughtBody(c, p, it, &a.hdcMarkdown(p).think)
								})
							}
							continue
						}
						ui.Column(c.Key(it.ID)).FillWidth().Children(func() { a.hdcItemView(c, p, ps, it, nil) })
					}
				})
			})
		}
		// A click folds the tail away as the whole run does; a run that is
		// through drops it at once, for the reply that comes under it.
		if _, chosen := ps.open[id]; chosen || shows == hdcStepsTail {
			hdcReveal(c, "live-tail", shows == hdcStepsTail, tail)
		}
		hdcReveal(c, "items", open, func() {
			// The run hangs off the header on a hairline under its glyph, the
			// rows flat beside it.
			// Whole points: a run unfolding above a chat held at its end
			// grows it by a whole number, which the scroll's whole-pixel
			// end takes up exactly (at 6.5 the last line slid 0.4pt).
			ui.Column(c).FillWidth().Padding(chatStep, 0, chatStepEnd, 5).Children(func() {
				ui.Column(c).FillWidth().Gap(chatStep).Padding(0, 0, 0, 5).BorderWidth(0, 0, 0, 1).BorderColor(p.Border).Children(func() {
					for i := range items {
						if items[i].Kind == herdr.KindThinking {
							a.hdcStepThinking(c, p, ps, &items[i])
							continue
						}
						ui.Column(c.Key(items[i].ID)).FillWidth().Children(func() { a.hdcItemView(c, p, ps, &items[i], nil) })
					}
				})
			})
		})
		// When folded, intermediate tool screenshots sit compactly as micro-thumbnails
		// on the right end of the summary header above (hdcMiniImageStrip), keeping
		// replies tight and scannable while every image stays 1 click from the lightbox.
	})
}

const (
	miniThumbW   = 36
	miniThumbH   = 22
	miniThumbMax = 4
)

// hdcMiniImageStrip renders folded step-group images as a sleek right-aligned
// horizontal micro-thumbnail strip on the summary row itself.
func (a *App) hdcMiniImageStrip(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, images []herdr.ChatImage) {
	if len(images) == 0 {
		return
	}
	urls := make([]string, len(images))
	for i, im := range images {
		u := hdcImageURLFor(ps.sel, im.URL)
		if !ps.sel.Remote && ps.sel.Machine == "" {
			u = hdcImageVersioned(u, im.URL, hdcHome())
		}
		urls[i] = u
		ps.imgNow = append(ps.imgNow, u)
	}
	shown := min(len(images), miniThumbMax)
	ui.Row(c.Key("mini-imgs")).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		for i := range shown {
			u := urls[i]
			pic := a.gwThumbFit(u, miniThumbW*3, miniThumbH*3)
			if pic.failed {
				continue
			}
			btn := ui.ButtonBase(c.Key("mt-"+strconv.Itoa(i))).Size(miniThumbW, miniThumbH).Radius(4).Clip().
				Background(p.Muted.Alpha(0.45)).Cursor(ui.CursorZoomIn).Shrink(0).Label("Image " + strconv.Itoa(i+1))
			edge := p.Border.Alpha(0.75)
			if btn.Hovered() {
				edge = p.Foreground.Alpha(0.4)
			}
			btn.Border(1, edge).Transition(colorFade(hoverDuration))
			if pic.src != nil {
				btn.Children(func() {
					ui.Image(c, pic.src).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Cover)
				})
			}
			if btn.Clicked() {
				a.hdcOpenImages(ps, u, false)
			}
		}
		if extra := len(images) - shown; extra > 0 {
			more := ui.ButtonBase(c.Key("mt-more")).Height(miniThumbH).Padding(0, 6).Radius(4).
				AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
				Background(p.Muted.Alpha(0.65)).Border(1, p.Border.Alpha(0.6)).
				Label("+" + strconv.Itoa(extra))
			fg := p.MutedForeground
			if more.Hovered() {
				more.Background(p.Muted)
				fg = p.Foreground
			}
			more.Transition(colorFade(hoverDuration))
			more.Children(func() {
				ui.Text(c, "+"+strconv.Itoa(extra)).FontSize(10.5).FontWeight(500).TextColor(fg)
			})
			if more.Clicked() {
				a.hdcOpenImages(ps, urls[shown], false)
			}
		}
	})
}

// hdcQueuedStack is QueuedStack: messages sent while the agent works, until
// it takes them in. The stack RISEs in and out (in the flow, with what it
// showed last); a message comes as ITEM and goes popLayout, out of the
// flow at once, while the others slide over (layout="position").
func (a *App) hdcQueuedStack(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, st *herdr.ChatState, queued []herdr.QueuedMessage) {
	// A message shown as sent till now goes on from there, and one the
	// transcript has now is there, not here as well (hdc_sendmotion.go).
	key := func(q herdr.QueuedMessage) string { return st.ShownAs(q.ID) }
	fromSent := func(q herdr.QueuedMessage) bool { return ps.send.wasRow(key(q)) }
	in := ps.takenIn(st)
	taken := func(q herdr.QueuedMessage) bool { return in[herdr.SendKey(q.Text)] > 0 }
	var lists [][]herdr.QueuedMessage
	if len(queued) > 0 {
		lists = append(lists, queued)
	}
	// AnimatePresence initial={false}: one there when the chat opens is
	// shown at once.
	animate := ps.queuedSeen
	ps.queuedSeen = true
	for _, l := range hdcKeep(c, &ps.queuedKept, lists, func([]herdr.QueuedMessage) string { return "queued" }, hdcLeaveD) {
		queued, leaving := l.V, l.Leaving
		if leaving && !slices.ContainsFunc(queued, func(q herdr.QueuedMessage) bool { return !taken(q) }) {
			continue
		}
		handed := len(queued) > 0 && fromSent(queued[0])
		stack := ui.Column(c.Key("queued")).FillWidth().AlignItems(ui.End).Gap(4.875).Padding(0, 0, 0, 39)
		hdcMoPlay(stack, hdcMoRise, leaving, false, animate && !handed)
		fresh := ui.Local(stack, hdcQueuedStK{}, func() bool { return true })
		first := *fresh
		inner := !first // the messages there with the stack come with it
		*fresh = false
		kept := hdcKeepOn(c, stack, queued, key, hdcLeaveD)
		keys := append(make([]string, 0, len(kept)+1), hdcQueuedHead)
		for _, k := range kept {
			if !k.Leaving {
				keys = append(keys, k.Key)
			}
		}
		// The view follows the end of a transcript taller than the pane:
		// the stack stands on the bottom, so the messages before one that
		// left come down to close ranks. A shorter one stands on its top.
		// One that stands on its foot stays there as the chat above it moves.
		foot := ps.following && ps.scroll.MaxY > 0
		ps.scroll.FollowTail = foot
		flip := hdcFlipOn(c, stack, keys, foot).Inset(39, 0)
		stack.Children(func() {
			head := ui.Row(c.Key("head")).Gap(3.25).AlignItems(ui.Center)
			// The message the agent took in goes up over the head, which is
			// out of its way meanwhile.
			passed := ps.send.passed(kept, taken)
			if v := hdcHandover(head, first && handed) * hdcQueuedHeadIn(head, passed); v < 1 {
				head.Opacity(v)
			}
			flip.Item(head, hdcQueuedHead, false, 4.875)
			head.Children(func() {
				ui.Icon(c, hdciClock).Size(9.75, 9.75).TextColor(p.MutedForeground)
				ui.Text(c, hdcPlural("herdr.chat.queued", "Queued", "{{count}} queued", len(queued))).FontSize(11.5).FontWeight(500).TextColor(p.MutedForeground)
				if !leaving {
					a.hdcQueuedSendNow(c, p, ps, queued)
					a.hdcQueuedEdit(c, p, ps, queued)
				}
			})
			row := float32(0) // how far below the first bubble the next one stood
			for _, k := range kept {
				if k.Leaving && taken(k.V) {
					continue
				}
				b := ui.Column(c.Key("q:"+k.Key)).MaxWidthPercent(100).Radius(13).
					Padding(6.5, 9.75).TransformOrigin(1, .5)
				sent := fromSent(k.V)
				// From the bubble it was sent in to the one it waits in.
				v := hdcHandover(b, sent)
				if v < 1 && sent && handed {
					b.Translate(0, (row-hdcQueuedLift)*(1-v))
				}
				row += ps.send.rows[k.Key].h + 18 - hdcQueuedChip
				b.Border(1, p.Muted.Mix(p.Border.Alpha(.7), v)).Background(p.Muted.Mix(p.Background.Alpha(.8), v))
				mo := hdcMoItem
				if len(keys) > 2 {
					mo.Delay = hdcQueuedRoom
				}
				hdcMoPlay(b, mo, k.Leaving, flip.Held(k.Key), inner && !sent)
				if k.Leaving {
					hdcPopOut(b, stack, true)
				} else {
					flip.Item(b, k.Key, false, 4.875)
				}
				b.Children(func() {
					ui.Text(c, hdcDisplayQueued(k.V.Text)).FontSize(13).TextColor(p.Foreground.Mix(p.MutedForeground, v)).MaxLines(3).Ellipsis("…")
				})
			}
		})
		flip.Done()
	}
}

// hdcQueuedSendNow is the queued stack's Send now: the agent's own send-now
// key (herdr.SendNowKeys), so what waits goes in at its next step rather than
// after its turn (Discord: xy, xiaoyumuxi). Once pressed it rests while the same messages wait —
// a second press would only send the key again — and for at most
// hdcQueuedSendRest; the stack goes when the transcript says they were
// taken in.
func (a *App) hdcQueuedSendNow(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, queued []herdr.QueuedMessage) {
	sel := ps.sel
	if sel == nil {
		return
	}
	keys := herdr.SendNowKeys(sel.Pane.Agent, queued)
	if keys == nil {
		return
	}
	var ids strings.Builder
	for _, q := range queued {
		ids.WriteString(q.ID)
		ids.WriteByte(0)
	}
	resting := ps.queuedTaking || !ps.queuedSendAt.IsZero() && ps.queuedSendIDs == ids.String() && time.Since(ps.queuedSendAt) < hdcQueuedSendRest
	if resting && !ps.queuedTaking {
		c.After(hdcQueuedSendRest - time.Since(ps.queuedSendAt))
	}
	if !hdcQueuedAct(c, p, "send-now", i18n.T("herdr.chat.sendQueuedNow", "Send now"), resting) {
		return
	}
	ps.queuedSendAt, ps.queuedSendIDs = time.Now(), ids.String()
	a.uxCommitHaptic()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
		defer cancel()
		if err := sel.Backend.SendKeys(ctx, sel.Pane.ID, keys...); err != nil {
			a.update(func() {
				ps.queuedSendAt = time.Time{}
				headline, _ := uxSplitError(err.Error())
				a.showToast(headline)
			})
		}
	}()
}

// hdcQueuedSendRest is the longest Send now rests after a press while the
// same messages still wait, so a key the agent missed can be sent again.
const hdcQueuedSendRest = 10 * time.Second
