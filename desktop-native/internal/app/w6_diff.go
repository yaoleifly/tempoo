package app

// EditToolDiff (edit-tool-diff.tsx) and ToolInput's Edit/Write branches:
// a line diff numbered from the tool's start_line (unchanged lines by
// their old number, as jsdiff's walk gives them), highlighted as shiki's
// one-light / one-dark-pro colour the file's language, at most 20 rows
// (360px) tall and scrolling, following its end as a streamed edit
// grows unless the user scrolled up from it. ui.showEditDiffPreview off
// swaps it for the "+N −M lines — diff preview disabled in Settings"
// summary.

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	w6DiffRow      = 18 // LINE_HEIGHT
	w6DiffMaxRows  = 20 // DEFAULT_MAX_VISIBLE_LINES
	w6DiffThrottle = 300 * time.Millisecond
	w6DiffGutter   = 45.5 // min-w-[3.5rem]
	// w6DiffWrapMax bounds the rows a wrapped diff builds every frame: a
	// longer one lays out unwrapped and virtualized (the reference wraps
	// any length; its DOM keeps the rows, this view rebuilds them).
	w6DiffWrapMax = 400
)

// w6DiffExt is getLanguageFromPath's map, by the part after the last dot:
// anything else is 'text' (wrapped, unhighlighted).
var w6DiffExt = map[string]string{
	"js": "js", "jsx": "js", "ts": "ts", "tsx": "ts", "py": "py", "rb": "rb", "go": "go", "rs": "rs",
	"java": "java", "kt": "kt", "swift": "swift", "c": "c", "cpp": "cpp", "h": "c", "hpp": "cpp",
	"cs": "cs", "php": "php", "html": "html", "css": "css", "scss": "css", "sass": "css", "less": "css",
	"json": "json", "yaml": "yaml", "yml": "yaml", "xml": "xml", "md": "markdown", "sql": "sql",
	"sh": "sh", "bash": "sh", "zsh": "sh", "ps1": "ps1", "dockerfile": "Dockerfile", "toml": "toml",
	"ini": "toml", "vim": "vim", "lua": "lua", "r": "r", "scala": "scala", "clj": "clj", "ex": "ex",
	"exs": "ex", "erl": "erl", "hs": "hs", "ml": "ml", "fs": "fs", "graphql": "graphql", "gql": "graphql",
	"vue": "vue", "svelte": "svelte",
}

type w6DiffLine struct {
	op   byte // ' ', '-', '+'
	num  int
	text string
}

// w6DiffState is one diff view: the diff of the strings it was given,
// their highlight, and where the view is scrolled.
type w6DiffState struct {
	old, new string
	start    int
	lines    []w6DiffLine
	code     string // the lines' text, joined
	maxCols  int

	langKey string
	lang    *editor.Language
	dark    bool
	x2gen   int    // x2_codetheme.go
	hlCode  string // the code hl colours
	hlText  []string
	hl      [][]ui.Span
	hlAt    time.Time
	hlBy    map[string]int // hlText's lines by their text (w6DiffSpans), built on demand

	scroll   ui.ScrollState
	seenY    float32
	seenN    int
	scrolled bool // userHasScrolledRef: away from the end

	// drawn is the frame (its time) that last drew the view, and bytes
	// what its lines and highlight hold (w6DiffSize).
	drawn time.Time
	bytes int
}

var w6Diffs = map[string]*w6DiffState{}

// Discord (Sloan, 2026-11-22): scrolling a chat of ~2000 tool calls with
// its activity rails open grew Alma by 1-2 GB that stayed. Every Edit and
// Write drawn kept its diff's lines and highlight here, a [][]ui.Span of
// ~150 bytes a token: ~1 MB for a 300-line edit, and up to 512 of them.
// Diffs no frame drew lately now give their lines and highlight back
// beyond w6DiffBudget, the least recently drawn first, keeping where they
// were scrolled; one drawn again rebuilds them.

// w6DiffBudget is how much the diffs kept hold, those on screen aside.
const w6DiffBudget = 24 << 20

// w6DiffBytes is the sum of the diffs' bytes.
var w6DiffBytes int

// w6DiffSize is what st's lines and highlight hold. Line texts and spans'
// texts are slices of st.code and the call's strings, counted once.
func w6DiffSize(st *w6DiffState) int {
	n := len(st.code) + cap(st.lines)*int(unsafe.Sizeof(w6DiffLine{})) + cap(st.hlText)*int(unsafe.Sizeof(""))
	for _, l := range st.hl {
		n += cap(l) * int(unsafe.Sizeof(ui.Span{}))
	}
	return n + cap(st.hl)*int(unsafe.Sizeof([]ui.Span(nil)))
}

// w6DiffResize records st's size anew after its lines or highlight changed.
func w6DiffResize(st *w6DiffState) {
	w6DiffBytes -= st.bytes
	st.bytes = w6DiffSize(st)
	w6DiffBytes += st.bytes
}

// w6DiffTrim drops the lines and highlight of the diffs not drawn at now,
// the least recently drawn first, until those kept fit in budget.
func w6DiffTrim(now time.Time, budget int) {
	if w6DiffBytes <= budget {
		return
	}
	idle := make([]*w6DiffState, 0, len(w6Diffs))
	for _, st := range w6Diffs {
		if st.bytes > 0 && !st.drawn.Equal(now) {
			idle = append(idle, st)
		}
	}
	slices.SortFunc(idle, func(x, y *w6DiffState) int { return x.drawn.Compare(y.drawn) })
	for _, st := range idle {
		if w6DiffBytes <= budget*3/4 {
			return
		}
		st.old, st.new, st.code, st.lines, st.maxCols = "", "", "", nil, 0
		st.hlCode, st.hlText, st.hl, st.hlBy = "", nil, nil, nil
		w6DiffResize(st)
	}
}

// w6DiffSetting is settings.ui.showEditDiffPreview (default on).
func (a *App) w6DiffSetting() bool {
	v := a.settingAt("ui.showEditDiffPreview")
	return v == nil || truthy(v)
}

// w6EditStrings is an Edit or Write call's file, old and new text and
// start line; ok is false for another tool or a malformed input.
func w6EditStrings(pt *api.Part, name string) (path, old, new string, start int, ok bool) {
	in := msgInput(pt)
	path = msgStr(in["file_path"])
	start = 1
	if name == "Write" {
		c, isStr := in["content"].(string)
		return path, "", c, start, isStr
	}
	o, ok1 := in["old_string"].(string)
	n, ok2 := in["new_string"].(string)
	var out struct {
		FilePath     *string  `json:"file_path"`
		Replacements *float64 `json:"replacements"`
		StartLine    *float64 `json:"start_line"`
	}
	if len(pt.Output) > 0 && json.Unmarshal(pt.Output, &out) == nil && out.FilePath != nil && out.Replacements != nil && out.StartLine != nil {
		start = int(*out.StartLine)
	}
	return path, o, n, start, ok1 && ok2
}

// w6DiffBare is msgDiffBare's view (the rail's bareDiff): the summary
// when the preview is off, else the diff without a path bar.
func (a *App) w6DiffBare(c *ui.Context, p *theme.Palette, pt *api.Part, name string) bool {
	path, old, nw, start, ok := w6EditStrings(pt, name)
	if !ok {
		in := msgInput(pt)
		old, nw = msgStr(in["old_string"]), msgStr(in["new_string"])
		if name == "Write" {
			old, nw = "", msgStr(in["content"])
		}
	} else if !a.w6DiffSetting() {
		w6DiffSummary(c, p, name, path, old, nw)
		return true
	}
	ui.Column(c).Children(func() {
		a.w6Diff(c, p, pt.ToolCallID+"|bare", old, nw, path, start)
	})
	return true
}

// w6EditBlock is the Edit/Write body outside the rail: the heading over
// the diff with its path bar, or the summary.
func (a *App) w6EditBlock(c *ui.Context, p *theme.Palette, pt *api.Part, name string) bool {
	path, old, nw, start, ok := w6EditStrings(pt, name)
	if !ok {
		return false
	}
	if !a.w6DiffSetting() {
		w6DiffSummary(c, p, name, path, old, nw)
		return true
	}
	key, fb := "toolBlock.changes", "Changes"
	if name == "Write" {
		key, fb = "toolBlock.content", "Content"
	}
	msgToolSection(c).Children(func() {
		a.msgSectionTitle(c, p, key, fb)
		a.w6Diff(c, p, pt.ToolCallID+"|block", old, nw, path, start)
	})
	return true
}

// w6ACPDiff is one ACP diff entry's EditToolDiff, with its path bar.
func (a *App) w6ACPDiff(c *ui.Context, p *theme.Palette, callID string, i int, path, old, nw string) {
	a.w6Diff(c, p, fmt.Sprintf("%s|acp%d", callID, i), old, nw, path, 1)
}

// w6DiffSummary is ToolInput's "diff preview disabled" summary. Its
// heading is the literal 'Changes' / 'Content', as the reference's.
func w6DiffSummary(c *ui.Context, p *theme.Palette, name, path, old, nw string) {
	count := func(s string) int {
		if s == "" {
			return 0
		}
		return strings.Count(s, "\n") + 1
	}
	added, removed := count(nw), count(old)
	head := "Changes"
	if name == "Write" {
		head = "Content"
	}
	msgToolSection(c).Clip().Children(func() {
		mgLabelText(c, p, head).Unselectable()
		msgToolBox(c, p).Padding(chatBoxY, chatBoxX).Children(func() {
			ui.Text(c, path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				TextAlign(ui.Start).MaxLines(1).Ellipsis("…").Selectable()
			spans := []ui.Span{{Text: "+" + strconv.Itoa(added), Color: msgEmerald(p)}}
			if removed > 0 {
				spans = append(spans, ui.Span{Text: " "}, ui.Span{Text: "−" + strconv.Itoa(removed), Color: msgRed(p)})
			}
			spans = append(spans, ui.Span{Text: " " + i18n.T("chat.diffPreviewOff", "lines — diff preview disabled in Settings"), Color: p.MutedForeground})
			ui.RichText(c, spans...).FontSize(textXs).LineHeight(lhXs).Margin(3.25, 0, 0, 0)
		})
	})
}

// w6DiffLines is EditToolDiff's line walk over a line diff: removals
// before additions in each change, both counters from start, an
// unchanged line numbered by the old file.
func w6DiffLines(old, nw string, start int) ([]w6DiffLine, int) {
	raw := msgLineDiff(strings.TrimSuffix(old, "\n"), strings.TrimSuffix(nw, "\n"))
	out := make([]w6DiffLine, 0, len(raw))
	o, n, maxCols := start, start, 0
	for i := 0; i < len(raw); {
		if raw[i].op == ' ' {
			out = append(out, w6DiffLine{' ', o, raw[i].text})
			o++
			n++
			i++
			continue
		}
		j := i
		for j < len(raw) && raw[j].op != ' ' {
			j++
		}
		for k := i; k < j; k++ {
			if raw[k].op == '-' {
				out = append(out, w6DiffLine{'-', o, raw[k].text})
				o++
			}
		}
		for k := i; k < j; k++ {
			if raw[k].op == '+' {
				out = append(out, w6DiffLine{'+', n, raw[k].text})
				n++
			}
		}
		i = j
	}
	for _, l := range out {
		maxCols = max(maxCols, len([]rune(artExpandTabs(l.text))))
	}
	return out, maxCols
}

// w6DiffLang is getLanguageFromPath as the lexers know it, with whether
// the view wraps (markdown and text do).
func w6DiffLang(path string) (key string, lang *editor.Language, wrap bool) {
	if path == "" {
		return "text", nil, true
	}
	base := path[strings.LastIndexAny(path, `/\`)+1:]
	ext := strings.ToLower(base[strings.LastIndex(base, ".")+1:])
	key = w6DiffExt[ext]
	switch key {
	case "":
		return "text", nil, true
	case "Dockerfile":
		return key, editor.LanguageNamed("Dockerfile"), false
	case "markdown":
		return key, editor.LanguageNamed("Markdown"), true
	}
	return key, editor.LanguageFor(path), false
}

// w6DiffLH is a diff line's height as a multiple of its text size. Not
// w6DiffRow / textXs: both are whole numbers, so that is 1.
const w6DiffLH = float32(w6DiffRow) / textXs

// w6DiffFont is a diff line's font, as the view draws it.
func w6DiffFont() ui.Font {
	return ui.Font{Family: theme.FontMono, Size: textXs, LineHeight: w6DiffLH}
}

// w6DiffMonoW is the advance of the diff's mono text.
var w6DiffMonoW float32

func w6DiffAdvance() float32 {
	if w6DiffMonoW == 0 {
		l := ui.ShapeText(strings.Repeat("0", 100), w6DiffFont(), 0)
		w, _ := l.Size()
		w6DiffMonoW = w / 100
		if w6DiffMonoW <= 0 {
			w6DiffMonoW = textXs * .6
		}
	}
	return w6DiffMonoW
}

// w6Diff is EditToolDiff: key names its state (a tool call's view).
func (a *App) w6Diff(c *ui.Context, p *theme.Palette, key, old, nw, path string, start int) {
	a.w6DiffView(c, p, key, old, nw, path, start, false)
}

// w6DiffView is w6Diff; settled is a finished change in a list that
// names the file already (hdc_changed.go): no path bar (the path still
// picks the language), and it starts at its top, not following its end.
func (a *App) w6DiffView(c *ui.Context, p *theme.Palette, key, old, nw, path string, start int, settled bool) {
	st := w6Diffs[key]
	if st == nil {
		if len(w6Diffs) > 512 {
			clear(w6Diffs)
			w6DiffBytes = 0
		}
		st = &w6DiffState{seenN: -1}
		w6Diffs[key] = st
	}
	st.drawn = c.Now()
	defer w6DiffTrim(st.drawn, w6DiffBudget)
	if st.lines == nil || st.old != old || st.new != nw || st.start != start {
		st.old, st.new, st.start = old, nw, start
		st.lines, st.maxCols = w6DiffLines(old, nw, start)
		var b strings.Builder
		for i, l := range st.lines {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(l.text)
		}
		st.code = b.String()
		w6DiffResize(st)
	}
	langKey, lang, wrap := w6DiffLang(path)
	a.w6DiffHighlight(c, p, st, langKey, lang)
	n := len(st.lines)

	// Follow the end: a scroll (the user's, or ours landing) tells whether
	// the view is at it; more lines scroll to it unless it is not.
	if st.scroll.Y != st.seenY {
		st.scrolled = st.scroll.MaxY-st.scroll.Y >= 20
	}
	if n != st.seenN && n > 0 && !st.scrolled && !settled {
		st.scroll.Y = math.MaxFloat32
	}
	st.seenN = n

	red, green := ui.Hex("#b17d78").Alpha(.1), ui.Hex("#87ae8d").Alpha(.1)
	adv := w6DiffAdvance()
	digits := 1
	for _, l := range st.lines {
		digits = max(digits, len(strconv.Itoa(l.num)))
	}
	gutter := max(float32(w6DiffGutter), float32(digits+1)*adv+3.25+6.5)
	mono := func(e ui.Element) ui.Element {
		return e.Font(theme.FontMono).FontSize(textXs).LineHeight(w6DiffLH)
	}
	look := func(l w6DiffLine) (bg, gut, fg ui.Color) {
		switch l.op {
		case '-':
			return red, red.Over(p.Muted), msgRed(p)
		case '+':
			return green, green.Over(p.Muted), msgGreen(p)
		}
		return p.Muted.Alpha(0), p.Muted, p.MutedForeground
	}
	number := func(lc *ui.Context, l w6DiffLine, fg ui.Color) ui.Element {
		return mono(ui.RichText(lc, ui.Span{Text: strconv.Itoa(l.num), Color: fg}, ui.Span{Text: " " + string(l.op), Color: fg})).
			NoWrap().TextAlign(ui.End).Width(gutter).Padding(0, 6.5, 0, 0).Unselectable()
	}
	spans := func(i int) []ui.Span { return w6DiffSpans(st, i, p.Foreground) }

	ui.Column(c.Key("w6-diff-"+key)).Radius(radiusMd).Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.4)).Clip().Children(func() {
		if path != "" && !settled {
			ui.Text(c, path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				MaxLines(1).Ellipsis("…").Padding(4.875, 9.75).Background(p.Muted.Alpha(.6)).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.6))
		}
		if n == 0 {
			return
		}
		if wrap && n > w6DiffWrapMax { // x1_diffwrap.go: wrapped, virtualized
			x1DiffWrapped(c, st, gutter, look, number, spans, mono)
			st.seenY = st.scroll.Y
			return
		}
		if wrap {
			ui.Scroll(c.Key("w6-diff-sc")).MaxHeight(w6DiffMaxRows * w6DiffRow).TrackScroll(&st.scroll).Children(func() {
				for i, l := range st.lines {
					lc := c.Key(i)
					bg, gut, fg := look(l)
					ui.Row(lc).FillWidth().AlignItems(ui.Stretch).Background(bg).Children(func() {
						number(lc, l, fg).Shrink(0).Background(gut)
						mono(ui.RichText(lc, spans(i)...)).Grow(1).Shrink(1).MinWidth(0).Selectable()
					})
				}
			})
			st.seenY = st.scroll.Y
			return
		}
		sc := ui.ScrollBoth(c.Key("w6-diff-sc")).Height(float32(min(n, w6DiffMaxRows)) * w6DiffRow).FillWidth().TrackScroll(&st.scroll)
		vp := sc.Bounds()
		viewH := vp.H
		if viewH <= 0 {
			viewH = w6DiffMaxRows * w6DiffRow
		}
		y := min(st.scroll.Y, float32(n)*w6DiffRow)
		first := max(0, int(y/w6DiffRow)-5)
		last := min(n, int((y+viewH)/w6DiffRow)+6)
		bodyW := max(gutter+float32(st.maxCols)*adv+8.125, vp.W)
		sc.Children(func() {
			ui.Box(c.Key("w6-diff-body")).Width(bodyW).Height(float32(n) * w6DiffRow).Selectable().Children(func() {
				for i := first; i < last; i++ {
					l := st.lines[i]
					lc := c.Key(i)
					top := float32(i) * w6DiffRow
					bg, gut, fg := look(l)
					if l.op != ' ' {
						ui.Box(lc).Absolute().Left(0).Top(top).Width(bodyW).Height(w6DiffRow).Background(bg).PassThrough()
					}
					mono(ui.RichText(lc, spans(i)...)).NoWrap().Absolute().Top(top).Left(gutter)
					// sticky left-0: the number rides the horizontal scroll.
					number(lc, l, fg).Absolute().Top(top).Left(st.scroll.X).Height(w6DiffRow).Background(gut)
				}
			})
		})
		st.seenY = st.scroll.Y
	})
}

// w6DiffHighlight colours st's lines for its language and the scheme,
// at most every 300ms while they change (HIGHLIGHT_THROTTLE_MS); lines
// the last pass coloured keep their colours meanwhile.
func (a *App) w6DiffHighlight(c *ui.Context, p *theme.Palette, st *w6DiffState, langKey string, lang *editor.Language) {
	fresh := st.langKey != langKey || st.dark != p.Dark || st.x2gen != x2CodeGen(p.Dark) // x2_codetheme.go
	if !fresh && st.hlCode == st.code && st.hl != nil {
		return
	}
	if !fresh && st.hl != nil {
		if wait := w6DiffThrottle - c.Now().Sub(st.hlAt); wait > 0 {
			c.After(wait)
			return
		}
	}
	st.langKey, st.lang, st.dark, st.hlCode, st.hlAt = langKey, lang, p.Dark, st.code, c.Now()
	st.x2gen = x2CodeGen(p.Dark)
	pal := x2CodePal(p.Dark) // x2_codetheme.go: the base46 scheme's colours
	toks := artTokenize(lang, st.code)
	st.hl = make([][]ui.Span, len(st.lines))
	st.hlText = make([]string, len(st.lines))
	st.hlBy = nil
	for i := range st.lines {
		st.hlText[i] = st.lines[i].text
		if i >= len(toks) {
			continue
		}
		spans := make([]ui.Span, 0, len(toks[i]))
		for _, r := range toks[i] {
			spans = append(spans, ui.Span{Text: r.text, Color: pal[r.role], Italic: r.role == artRComment})
		}
		st.hl[i] = spans
	}
	w6DiffResize(st)
}

// w6DiffSpans is line i's colours. Between highlight passes (one every
// 300ms while an edit streams) a line keeps the colours the last pass gave
// its text wherever it was: a streamed Edit's new lines push every line
// below them down, and matching by index alone drew all of those in plain
// ink until the next pass, so the whole diff flashed between coloured and
// plain and back as it streamed (Discord: tangcuyu). The line being written
// keeps the colours of what it had then, its new tail in plain ink.
func w6DiffSpans(st *w6DiffState, i int, fg ui.Color) []ui.Span {
	text := st.lines[i].text
	if i < len(st.hl) && i < len(st.hlText) && st.hlText[i] == text {
		return st.hl[i]
	}
	if len(st.hl) > 0 && text != "" {
		if st.hlBy == nil {
			st.hlBy = make(map[string]int, len(st.hlText))
			for j, t := range st.hlText {
				if _, ok := st.hlBy[t]; !ok && t != "" {
					st.hlBy[t] = j
				}
			}
		}
		if j, ok := st.hlBy[text]; ok && j < len(st.hl) {
			return st.hl[j]
		}
	}
	full := artExpandTabs(text)
	if i < len(st.hl) && i < len(st.hlText) && st.hlText[i] != "" && strings.HasPrefix(text, st.hlText[i]) {
		head, n := st.hl[i], 0
		for _, sp := range head {
			n += len(sp.Text)
		}
		if n <= len(full) {
			out := make([]ui.Span, 0, len(head)+1)
			out = append(out, head...)
			if n < len(full) {
				out = append(out, ui.Span{Text: full[n:], Color: fg})
			}
			return out
		}
	}
	return []ui.Span{{Text: full, Color: fg}}
}
