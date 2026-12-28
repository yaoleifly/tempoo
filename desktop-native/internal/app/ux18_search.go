package app

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Project search, after T3Code's projectSearch.toggle: ⌘⇧F opens a dialog
// over the open chat's workspace that searches the files' contents as you
// type, with Match case, Whole word and Regex toggles. Matches come
// grouped by file; ↑/↓ choose one, Enter or a click opens the file in the
// workspace panel at its line. The search runs here, over the folder on
// this computer: git's own and unignored files in a repository, the
// folder less its build and dependency folders elsewhere.

const (
	psMaxMatches = 2000
	psMaxFile    = 1 << 20 // larger files are skipped
	psMaxLine    = 240     // runes of a line shown
	psDebounce   = 150 * time.Millisecond
	psHeight     = 420
	psHeaderH    = 26
	psRowH       = 22.75
)

// psMatch is one matching line: start and end are the match's byte
// offsets in text.
type psMatch struct {
	path       string
	line       int
	text       string
	start, end int
}

type psResult struct {
	matches   []psMatch
	files     int
	truncated bool
	err       string
	invalid   bool
}

type psState struct {
	open, was      bool
	openedAt       time.Time
	focused        bool
	query          string
	caseSens, word bool
	regex          bool
	sel            int
	gen            int
	pending        bool
	key            string // the query and options res is for
	res            psResult
	root, name     string // the workspace
	unavailable    string // why there is nothing to search
	list           ui.ListState
	cancel         context.CancelFunc
	scrollSel      bool
	ptrX, ptrY     float32
	ptrKnown       bool
}

// ux18ToggleSearch is ⌘⇧F.
func (a *App) ux18ToggleSearch() {
	s := &a.ps
	if s.open {
		a.ux18CloseSearch()
		return
	}
	*s = psState{open: true, query: s.query, caseSens: s.caseSens, word: s.word, regex: s.regex}
	s.root, s.name, s.unavailable = a.ux18SearchRoot()
}

func (a *App) ux18CloseSearch() {
	s := &a.ps
	s.open = false
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// ux18SearchRoot is the folder of the open chat's workspace.
func (a *App) ux18SearchRoot() (root, name, why string) {
	defer pathsPatient()() // slow_paths.go
	id, _ := a.palWorkspace()
	if id == "" {
		return "", "", i18n.T("projectSearch.noWorkspace", "This chat has no workspace to search")
	}
	ws := a.cmpWsFind(id)
	if ws == nil {
		a.cmpWsLoad(false, func() {
			if a.ps.open && a.ps.root == "" {
				a.ps.root, a.ps.name, a.ps.unavailable = a.ux18SearchRoot()
				a.ps.key = "" // search again, now there is a folder
			}
		})
		return "", "", ""
	}
	if ws.RemoteHostID != nil || !edIsLocal(ws.Path) {
		return "", ws.Name, i18n.T("chat.workspaceNotHere", "This workspace isn't on this computer")
	}
	return ws.Path, ws.Name, ""
}

// psCompile is the query as a regular expression, with the options.
func psCompile(q string, caseSens, word, re bool) (*regexp.Regexp, error) {
	if !re {
		q = regexp.QuoteMeta(q)
	}
	if word {
		q = `\b(?:` + q + `)\b`
	}
	if !caseSens {
		q = `(?i)` + q
	}
	return regexp.Compile(q)
}

// psSkipDirs are left out of a folder that isn't a git repository.
var psSkipDirs = map[string]bool{
	"node_modules": true, "dist": true, "build": true, "out": true, "target": true,
	"vendor": true, "__pycache__": true, ".next": true, ".venv": true, "venv": true,
}

// psFiles lists the files to search under root, relative and sorted.
func psFiles(ctx context.Context, root string) []string {
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-co", "--exclude-standard", "-z")
	if out, err := cmd.Output(); err == nil {
		var files []string
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" {
				files = append(files, filepath.FromSlash(f))
			}
		}
		sort.Strings(files)
		return files
	}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || psSkipDirs[name]) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if rel, err := filepath.Rel(root, p); err == nil {
				files = append(files, rel)
			}
		}
		return nil
	})
	sort.Strings(files)
	return files
}

// psSearch searches the files under root, in order, up to psMaxMatches.
func psSearch(ctx context.Context, root string, rx *regexp.Regexp) psResult {
	files := psFiles(ctx, root)
	per := make([][]psMatch, len(files))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, f := range files {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, f string) {
			defer func() { <-sem; wg.Done() }()
			per[i] = psSearchFile(root, f, rx)
		}(i, f)
	}
	wg.Wait()
	var r psResult
	for _, ms := range per {
		if len(ms) == 0 {
			continue
		}
		if room := psMaxMatches - len(r.matches); len(ms) > room {
			ms, r.truncated = ms[:room], true
		}
		r.matches = append(r.matches, ms...)
		r.files++
		if r.truncated {
			break
		}
	}
	return r
}

func psSearchFile(root, rel string, rx *regexp.Regexp) []psMatch {
	p := filepath.Join(root, rel)
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > psMaxFile {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil || bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
		return nil
	}
	var out []psMatch
	path := filepath.ToSlash(rel)
	for n := 1; len(b) > 0; n++ {
		line := b
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			line, b = b[:i], b[i+1:]
		} else {
			b = nil
		}
		line = bytes.TrimSuffix(line, []byte{'\r'})
		loc := rx.FindIndex(line)
		if loc == nil || loc[0] == loc[1] {
			continue
		}
		text, s, e := psClip(string(line), loc[0], loc[1])
		out = append(out, psMatch{path: path, line: n, text: text, start: s, end: e})
		if len(out) >= psMaxMatches {
			break
		}
	}
	return out
}

// psClip trims a line to about psMaxLine runes around the match, its
// leading space dropped, and gives the match's new offsets.
func psClip(line string, s, e int) (string, int, int) {
	trim := len(line) - len(strings.TrimLeft(line, " \t"))
	if trim > s {
		trim = s
	}
	line, s, e = line[trim:], s-trim, e-trim
	if utf8.RuneCountInString(line) <= psMaxLine {
		return line, s, e
	}
	from := 0
	if s > psMaxLine/3 { // keep some of what comes before the match
		from = s - psMaxLine/3
		for from < s && !utf8.RuneStart(line[from]) {
			from++
		}
	}
	to := len(line)
	if from+psMaxLine*2 < to {
		to = max(e, from+psMaxLine*2)
		for to < len(line) && !utf8.RuneStart(line[to]) {
			to++
		}
	}
	pre := ""
	if from > 0 {
		pre = "…"
	}
	return pre + line[from:to], s - from + len(pre), e - from + len(pre)
}

// ux18SearchRun starts the search for the current query, after a pause
// in the typing.
func (a *App) ux18SearchRun() {
	s := &a.ps
	key := s.root + "\x00" + s.query + "\x00" + strconv.FormatBool(s.caseSens) + strconv.FormatBool(s.word) + strconv.FormatBool(s.regex)
	if key == s.key {
		return
	}
	s.key = key
	s.gen++
	gen := s.gen
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if strings.TrimSpace(s.query) == "" || s.root == "" {
		s.pending, s.res = false, psResult{}
		return
	}
	rx, err := psCompile(s.query, s.caseSens, s.word, s.regex)
	if err != nil {
		s.pending, s.res = false, psResult{invalid: true}
		return
	}
	s.pending = true
	ctx, cancel := context.WithCancel(artCtx(a))
	s.cancel = cancel
	root := s.root
	time.AfterFunc(psDebounce, func() {
		if ctx.Err() != nil {
			return
		}
		r := psSearch(ctx, root, rx)
		if ctx.Err() != nil {
			return
		}
		a.update(func() {
			if s.gen == gen {
				s.res, s.pending, s.sel = r, false, 0
				s.list.ScrollTo(0, ui.Start)
			}
		})
	})
}

// psRow is a row of the list: a file's header or one of its matches.
type psRow struct {
	header bool
	m      int // the match, or the file's first
	count  int // a header's matches
}

func psRows(ms []psMatch) []psRow {
	var rows []psRow
	hdr := -1
	for i, m := range ms {
		if i == 0 || ms[i-1].path != m.path {
			hdr = len(rows)
			rows = append(rows, psRow{header: true, m: i})
		}
		rows[hdr].count++
		rows = append(rows, psRow{m: i})
	}
	return rows
}

// ux18OpenMatch opens the match's file in the workspace panel at its line.
func (a *App) ux18OpenMatch(m psMatch) {
	a.ux18CloseSearch()
	a.artOpenFile(m.path)
	st := &a.artS().files
	st.gotoPath, st.gotoLine = st.pending, m.line
}

// projectSearch is the dialog.
func (a *App) projectSearch(c *ui.Context, p *theme.Palette) {
	s := &a.ps
	if !s.open {
		s.was = false
		return
	}
	entering := !s.was
	s.was = true
	if entering {
		s.openedAt = c.Now()
	}
	a.ux18SearchRun()
	ms := s.res.matches
	if s.sel >= len(ms) {
		s.sel = max(0, len(ms)-1)
	}
	rows := psRows(ms)

	ww, wh := c.Size()
	pw := min(float32(palWidth), ww*0.9)
	ph := min(float32(psHeight), wh*0.7)
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("project-search")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		if entering {
			root.Jump(palFadeKey{}, 0)
		}
		v := root.AnimateWith(palFadeKey{}, 1, dialogDuration, twDefault)
		root.Opacity(v)
		if root.OverlayShortcut(0, ui.KeyEscape) {
			a.ux18CloseSearch()
		}
		if bv, ok := a.palBinding("projectSearch"); ok {
			if mods, key, ok := kbSParse(bv); ok && root.OverlayShortcut(mods, key) {
				a.ux18CloseSearch()
			}
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(lightScrim(ui.RGBA(0, 0, 0, 0.4)))
			if back.Clicked() {
				a.ux18CloseSearch()
			}
			panel := popShadow(ui.Column(c.Key("ps-panel")).Absolute().Left((ww-pw)/2).Top(wh*0.15).Width(pw).Height(ph).
				Radius(palRadius).Clip().Background(p.Popover).TextColor(p.PopoverForeground).
				Border(1, p.Border), p).TransformOrigin(0.5, 0.5)
			if v < 1 {
				sc := .95 + .05*v
				panel.Scale(sc, sc)
			}
			panel.Children(func() {
				a.psInput(c, p, ms)
				a.psStatus(c, p, ms)
				a.psList(c, p, ms, rows)
			})
		})
	})
}

func (a *App) psInput(c *ui.Context, p *theme.Palette, ms []psMatch) {
	s := &a.ps
	ui.Row(c).Height(palInputH+1).Shrink(0).Padding(0, 6.5, 0, 9.75).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Icon(c, piSearch).Size(iconSize, iconSize).TextColor(p.PopoverForeground).Opacity(0.5).Margin(0, 6.5, 0, 0).Shrink(0)
		ph := i18n.T("projectSearch.placeholder", "Search project contents…")
		if s.name != "" {
			ph = i18n.T("projectSearch.placeholderIn", "Search in {{name}}", "name", s.name)
		}
		in := ui.TextInputBase(c.Key("ps-in"), &s.query).PlainSelection().Placeholder(ph).PlaceholderColor(p.MutedForeground).
			TextColor(p.PopoverForeground).FontSize(textBody).LineHeight(1.5).Grow(1).Height(palInputH).
			Padding(2, 0, 0, 0).Background(ui.Transparent).BorderWidth(0).Label(i18n.T("projectSearch.title", "Search project contents"))
		if !s.focused {
			if left := palFocusDelay - c.Now().Sub(s.openedAt); left > 0 {
				c.After(left)
			} else {
				in.Focus()
				in.SetTextSelection(0, len(s.query)) // the last search, chosen to type over
				s.focused = true
			}
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			n := len(ms)
			switch {
			case k.Key == ui.KeyEscape:
				a.ux18CloseSearch()
			case k.Key == ui.KeyDown && k.Mods == 0, k.Mods == ui.Ctrl && k.Key == ui.KeyN:
				if n > 0 {
					s.sel, s.scrollSel = (s.sel+1)%n, true
				}
			case k.Key == ui.KeyUp && k.Mods == 0, k.Mods == ui.Ctrl && k.Key == ui.KeyP:
				if n > 0 {
					s.sel, s.scrollSel = (s.sel-1+n)%n, true
				}
			case k.Key == ui.KeyEnter && k.Mods == 0:
				if !s.pending && s.sel < n {
					a.ux18OpenMatch(ms[s.sel])
				}
			case k.Mods == ui.Alt && k.Key == ui.KeyC:
				s.caseSens = !s.caseSens
			case k.Mods == ui.Alt && k.Key == ui.KeyW:
				s.word = !s.word
			case k.Mods == ui.Alt && k.Key == ui.KeyR:
				s.regex = !s.regex
			default:
				return false
			}
			return true
		})
		ui.Row(c).Gap(1.625).Shrink(0).Padding(1.625).Radius(radiusMd).Border(1, p.Border).Background(p.Muted.Alpha(0.3)).Children(func() {
			psOption(c.Key("ps-case"), p, "Aa", i18n.T("projectSearch.matchCase", "Match case")+"  "+offMacKeys("⌥C"), &s.caseSens, false)
			psOption(c.Key("ps-word"), p, "ab", i18n.T("projectSearch.wholeWord", "Match whole word")+"  "+offMacKeys("⌥W"), &s.word, true)
			psOption(c.Key("ps-regex"), p, ".*", i18n.T("projectSearch.regex", "Use regular expression")+"  "+offMacKeys("⌥R"), &s.regex, false)
		})
	})
}

// psOption is one of the input's toggles.
func psOption(c *ui.Context, p *theme.Palette, label, tip string, on *bool, underline bool) {
	b := ui.ButtonBase(c).Size(22.75, 19.5).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).Label(tip).Tooltip(tip)
	fg, bg := p.MutedForeground, ui.Transparent
	switch {
	case *on:
		fg, bg = p.Foreground, p.Accent.Alpha(0.9)
		if p.Dark {
			bg = p.Muted
		}
	case b.Hovered():
		fg = p.Foreground
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	b.Children(func() {
		t := ui.Text(c, label).Font(theme.FontMono).FontSize(textXs).FontWeight(500).TextColor(fg).Unselectable()
		if underline {
			t.Underline()
		}
	})
	if b.Clicked() {
		*on = !*on
	}
}

func (a *App) psStatus(c *ui.Context, p *theme.Palette, ms []psMatch) {
	s := &a.ps
	if s.root == "" || strings.TrimSpace(s.query) == "" {
		return
	}
	ui.Row(c).Height(29.25).Shrink(0).Padding(0, 9.75).AlignItems(ui.Center).Gap(6.5).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		switch {
		case s.pending:
			ic := ui.Icon(c.Key("ps-spin"), artILoader2).Size(11.375, 11.375).TextColor(p.MutedForeground)
			ic.TransformOrigin(0.5, 0.5).Spinning("spin", 800*time.Millisecond)
			ui.Text(c, i18n.T("projectSearch.searching", "Searching…")).FontSize(textXs).TextColor(p.MutedForeground)
		case s.res.invalid:
			ui.Text(c, i18n.T("projectSearch.invalidRegex", "Invalid regular expression")).FontSize(textXs).TextColor(p.Destructive)
		case s.res.err != "":
			ui.Text(c, s.res.err).FontSize(textXs).TextColor(p.Destructive)
		default:
			n := strconv.Itoa(len(ms))
			if s.res.truncated {
				n += "+"
			}
			ui.Text(c, i18n.T("projectSearch.summary", "{{results}} results in {{files}} files", "results", n, "files", strconv.Itoa(s.res.files))).
				FontSize(textXs).TextColor(p.MutedForeground).FontFeatures("tnum")
		}
	})
}

func (a *App) psList(c *ui.Context, p *theme.Palette, ms []psMatch, rows []psRow) {
	s := &a.ps
	if len(ms) == 0 {
		msg := i18n.T("projectSearch.empty", "Type to search across your project.")
		switch {
		case s.unavailable != "":
			msg = s.unavailable
		case s.root == "":
			msg = i18n.T("projectSearch.loading", "Finding the workspace…")
		case s.res.invalid || s.pending:
			msg = ""
		case strings.TrimSpace(s.query) != "":
			msg = i18n.T("projectSearch.noResults", "No results found.")
		}
		ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(0, 19.5).Children(func() {
			ui.Text(c, msg).FontSize(textSm).TextColor(p.MutedForeground).TextAlign(ui.Center)
		})
		return
	}
	if s.scrollSel {
		s.scrollSel = false
		for i, r := range rows {
			if !r.header && r.m == s.sel {
				s.list.ScrollIntoView(i)
				break
			}
		}
	}
	selBg := hoverFill(p)
	numFg := p.MutedForeground.Alpha(0.7)
	ui.List(c.Key("ps-list"), &s.list, len(rows), func(i int) {
		r := rows[i]
		m := ms[r.m]
		lc := c.Key(i)
		if r.header {
			dir, name := filepath.Split(filepath.FromSlash(m.path))
			ui.Row(lc).Height(psHeaderH).FillWidth().Padding(0, 9.75).Gap(6.5).AlignItems(ui.Center).Children(func() {
				ui.Icon(lc, artFileIcon(name)).Size(11.375, 11.375).Shrink(0)
				ui.Text(lc, name).FontSize(textXs).FontWeight(500).TextColor(p.Foreground).NoWrap().Shrink(0)
				ui.Text(lc, strings.TrimSuffix(filepath.ToSlash(dir), "/")).FontSize(textXs).TextColor(p.MutedForeground).SingleLine().Shrink(1).MinWidth(0)
				ui.Spacer(lc)
				ui.Text(lc, strconv.Itoa(r.count)).FontSize(10).TextColor(p.MutedForeground).FontFeatures("tnum").
					Padding(0.8, 4.875).Radius(999).Background(p.Muted).Shrink(0)
			})
			return
		}
		b := ui.ButtonBase(lc).Height(psRowH).FillWidth().Padding(0, 9.75).Gap(9.75).AlignItems(ui.Center).Label(m.path + ":" + strconv.Itoa(m.line))
		if r.m == s.sel {
			b.Background(selBg)
		}
		if x, y, over := b.PointerPosition(); over && b.Hovered() && (x != s.ptrX || y != s.ptrY) {
			if s.ptrKnown {
				s.sel = r.m // only as the pointer moves, not as rows slide under it
			}
			s.ptrX, s.ptrY, s.ptrKnown = x, y, true
		}
		b.Children(func() {
			ui.Text(lc, strconv.Itoa(m.line)).Font(theme.FontMono).FontSize(textXs).TextColor(numFg).TextAlign(ui.End).
				Width(32.5).Shrink(0).FontFeatures("tnum").Unselectable()
			ui.RichText(lc,
				ui.Span{Text: m.text[:m.start], Color: p.MutedForeground},
				ui.Span{Text: m.text[m.start:m.end], Color: p.Foreground, Weight: 600, Background: p.Primary.Alpha(0.22), Radius: 2},
				ui.Span{Text: m.text[m.end:], Color: p.MutedForeground},
			).Font(theme.FontMono).FontSize(textXs).SingleLine().Grow(1).Shrink(1).MinWidth(0)
		})
		if b.Clicked() && !s.pending {
			a.ux18OpenMatch(m)
		}
	}).Grow(1).FillWidth().MinHeight(0).Padding(3.25, 0)
}

// ux18Flash is the glow on the line project search opened the file at,
// fading out over a second and a half.
func ux18Flash(c *ui.Context, p *theme.Palette, st *artFilesState, top float32) {
	if st.flashLine <= 0 {
		return
	}
	const hold, fade = 600 * time.Millisecond, 900 * time.Millisecond
	t := c.Now().Sub(st.flashAt)
	if t >= hold+fade {
		st.flashLine = 0
		return
	}
	alpha := float32(1)
	if t > hold {
		alpha = 1 - float32(t-hold)/float32(fade)
		c.AnimationFrame()
	} else {
		c.After(hold - t) // it holds still until it fades
	}
	ui.Box(c.Key("ux18-flash")).Absolute().Top(top).Left(0).Right(0).Height(artCodeRow).
		Background(p.Primary.Alpha(0.16 * alpha)).PassThrough().Unselectable()
}
