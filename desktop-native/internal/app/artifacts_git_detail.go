package app

// GitFileDiff and GitCommitDetail: a file's working-tree diff and a
// commit's message, stat list and per-file diffs.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type artGLineKind int

const (
	artGCtx artGLineKind = iota
	artGAdd
	artGDel
)

type artGLine struct {
	kind artGLineKind
	text string
}

type artGChunk struct {
	header string
	lines  []artGLine
}

type artGDiffFile struct {
	path       string
	add, del   int
	chunks     []artGChunk
	headerSeen bool
	geo        *artGDiffGeo // artifacts_git_window.go
}

// artGParseFileLines is parseSingleFileDiff's body: the metadata lines
// skipped, @@ chunks and their +/-/context lines counted.
func artGParseFileLines(f *artGDiffFile, lines []string) {
	var cur *artGChunk
	flush := func() {
		if cur != nil {
			f.chunks = append(f.chunks, *cur)
		}
	}
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "diff --git"):
			flush()
			cur = nil
			continue
		case strings.HasPrefix(l, "@@"):
			flush()
			cur = &artGChunk{header: l}
			continue
		}
		// A file's "index", "---" and "+++" lines come before its first
		// hunk; inside one every line is content: a deleted "-- note"
		// reads "--- note" and an added "++i" "+++i".
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(l, "+"):
			f.add++
			cur.lines = append(cur.lines, artGLine{artGAdd, l[1:]})
		case strings.HasPrefix(l, "-"):
			f.del++
			cur.lines = append(cur.lines, artGLine{artGDel, l[1:]})
		case strings.HasPrefix(l, " "):
			cur.lines = append(cur.lines, artGLine{artGCtx, l[1:]})
		case l == "":
			cur.lines = append(cur.lines, artGLine{artGCtx, ""})
		}
	}
	flush()
}

// artGParseSingle is parseSingleFileDiff.
func artGParseSingle(diff string) artGDiffFile {
	var f artGDiffFile
	artGParseFileLines(&f, strings.Split(diff, "\n"))
	return f
}

// artGParseDiff is GitCommitDetail's parseDiff: one file per
// "diff --git a/x b/y" part.
func artGParseDiff(diff string) []artGDiffFile {
	var files []artGDiffFile
	for i, part := range strings.Split("\n"+diff, "\ndiff --git ") {
		if i == 0 || part == "" {
			continue
		}
		lines := strings.Split("diff --git "+part, "\n")
		head := strings.TrimPrefix(lines[0], "diff --git ")
		j := strings.Index(head, " b/")
		if !strings.HasPrefix(head, "a/") || j < 0 {
			continue
		}
		f := artGDiffFile{path: head[j+3:]}
		artGParseFileLines(&f, lines[1:])
		files = append(files, f)
	}
	return files
}

// Every diff line is a row built each frame, so a commit with a lockfile
// or a generated bundle (tens of thousands of lines) stalled the app
// for seconds a frame, its memory growing with the diff (35µs and 27KB
// a line a frame). A file over artGFileMax lines, and any file once the
// commit has shown artGDetailBudget lines, waits behind Load diff, as
// GitHub's "Large diffs are not rendered by default".
const (
	artGFileMax      = 500
	artGDetailBudget = 2000
)

// lineCount is how many rows the file's diff takes: lines and headers.
func (f *artGDiffFile) lineCount() int {
	n := len(f.chunks)
	for _, ch := range f.chunks {
		n += len(ch.lines)
	}
	return n
}

// artGLargeDiff is a large file's place in a diff: what it is and Load
// diff, which it reports clicked.
func artGLargeDiff(c *ui.Context, p *theme.Palette) bool {
	clicked := false
	ui.Column(c.Key("large")).FillWidth().Padding(13).Gap(6.5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("artifactsUi.largeDiff", "Large diffs are not rendered by default.")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		clicked = artGBtn(c.Key("load"), p, artGOutline, 26, 8.45, false, nil, false, i18n.T("artifactsUi.loadDiff", "Load diff"), false).Clicked()
	})
	return clicked
}

// artGStatBar is generateStatBar: git's +++-- bar, at most 20 wide.
func artGStatBar(add, del int) (plus, minus string, total int) {
	total = add + del
	if total == 0 {
		return "", "", 0
	}
	scale := float64(1)
	if t := 20 / float64(total); t < scale {
		scale = t
	}
	n := func(v int) int {
		r := int(float64(v)*scale + 0.5)
		if r == 0 && v > 0 {
			r = 1
		}
		return r
	}
	return strings.Repeat("+", n(add)), strings.Repeat("-", n(del)), total
}

// artGDiffChunks renders a file's chunks as GitFileDiff does: a text-xs
// mono column with blue-tinted @@ headers and green/red-tinted lines.
// minW is the scroll viewport's width (last frame's Bounds), so the
// tints span it like the web's block rows even when lines are short.
// Only the lines near v, the part in view, are built.
func (a *App) artGDiffChunks(c *ui.Context, p *theme.Palette, path string, minW float32, f *artGDiffFile, v artGView, stick bool) {
	a.dqForget(c)
	g := f.geometry(path)
	// One selection across the rows; the hunk headers and the signs
	// are not the file's text.
	col := ui.Column(c).FillWidth().MinWidth(minW).Selectable()
	near := a.artGNear(c, f, path, col.ID(), v)
	col.Children(func() {
		var away float32 // the height of the chunks before this one that are not built
		k := 0           // near's first part that reaches this chunk
		for ci, ch := range f.chunks {
			first, end := g.ords[ci], g.ords[ci]+len(ch.lines)
			for k < len(near) && near[k].hi <= first {
				k++
			}
			// Keys are per chunk: Key names only the next element, so
			// a chunk's lines keyed "l-0".. under one parent (or its
			// column keyed alike) gave every chunk's rows one shared
			// state with the first's.
			ck := "c" + itoa(ci) + "-"
			tall := artGHunkH + float32(len(ch.lines))*artGLineH
			if (k == len(near) || near[k].lo >= end) && ci != g.widestHunk && len(ch.lines) > 0 {
				away += tall
				continue
			}
			if away > 0 {
				a.artGGap(c, ck+"away", away)
				away = 0
			}
			hl := g.words(path, p.Dark, f.chunks, ci)
			header := func() {
				h := ui.Text(c.Key(ck+"h"), artGClipLine(ch.header)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(artGBlue400).
					FillWidth().Padding(3.25, 9.75).Background(artGBlue500.Alpha(0.1)).NoWrap().Unselectable()
				if stick {
					// GitFileDiff's sticky top-0 hunk header (w2), on the
					// dock's own colour: lines scroll under it.
					h.Sticky(0).Background(artGBlue500.Alpha(0.1).Over(p.Muted.Alpha(0.3).Over(p.Background)))
				}
			}
			line := func(li int) {
				l := ch.lines[li]
				lc := c.Key(ck + "l-" + itoa(li))
				row := ui.Row(lc).FillWidth().Padding(1.625, 9.75).MinWidth(0)
				sign, sfg := " ", p.MutedForeground.Alpha(0.5)
				switch l.kind {
				case artGAdd:
					row.Background(artGGreen500.Alpha(0.1))
					sign, sfg = "+", artGGreen500
				case artGDel:
					row.Background(artGRed500.Alpha(0.1))
					sign, sfg = "-", artGRed500
				}
				row.Children(func() {
					ui.Text(lc, sign).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(sfg).Width(5.85).Margin(0, 6.5, 0, 0).Shrink(0).Unselectable()
					var sp []ui.Span
					if li < len(hl) {
						sp = hl[li]
					} else {
						sp = []ui.Span{{Text: artDiffTabs(artGClipLine(l.text))}}
					}
					a.dqRow(ui.RichText(lc, sp...).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).NoWrap(), g.num[ci][li])
				})
				artGLinesBuilt++
			}
			// The chunk's rows from the top, a gap where some aren't built.
			var parts []artGPart // as lines of the chunk
			for i := k; i < len(near) && near[i].lo < end; i++ {
				parts = append(parts, artGPart{max(near[i].lo, first) - first, min(near[i].hi, end) - first})
			}
			gap := func(i int) { // the one above parts[i]
				from, to := 0, len(ch.lines)
				if i > 0 {
					from = parts[i-1].hi
				}
				if i < len(parts) {
					to = parts[i].lo
				}
				if to > from {
					a.artGGap(c, ck+"g"+itoa(i), float32(to-from)*artGLineH)
				}
			}
			rows := func() {
				for i, pt := range parts {
					gap(i)
					for li := pt.lo; li < pt.hi; li++ {
						line(li)
					}
				}
				gap(len(parts))
			}
			if !stick {
				header()
				rows()
				continue
			}
			// A sticky header paints in its place among its siblings, so it
			// comes after the lines, in a column built from the bottom up:
			// it covers those scrolling under it. The lines themselves are
			// built from the top, as they are copied in that order.
			ui.Column(c.Key(ck + "w2-chunk")).FillWidth().Reverse().Children(func() {
				ui.Column(c.Key(ck + "rows")).FillWidth().Children(rows)
				header()
			})
		}
		if away > 0 {
			a.artGGap(c, "away", away)
		}
	})
}

// artDiffTabs expands tabs, as whitespace-pre's 8-column tab stops.
func artDiffTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := 8 - col%8
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

// artGCloseState is the loading / failed / empty states the two views
// share: a centered message with an outline Close.
func artGCloseState(c *ui.Context, p *theme.Palette, msg string, close func()) {
	ui.Column(c).Grow(1).FillWidth().Gap(6.5).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Text(c, msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		if artGBtn(c.Key("close"), p, artGOutline, 26, 8.45, false, nil, false, i18n.T("common.close", "Close"), false).Clicked() {
			close()
		}
	})
}

func artGFill(c *ui.Context, label string, p *theme.Palette) {
	ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		artGIcon(c, artGILoader2, 13, p.MutedForeground, true).Margin(0, 6.5, 0, 0)
		ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
	})
}

// artGHeader is the views' p-3 border-b header with the size-6 close.
func artGHeader(c *ui.Context, p *theme.Palette, left func(), close func()) {
	ui.Row(c.Key("art-git-hdr")).FillWidth().Padding(9.75).Gap(6.5).AlignItems(ui.Center).Justify(ui.SpaceBetween).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Shrink(0).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(left)
		if artGIconBtn(c.Key("x"), p, 22.75, 22.75, artGIX, 13, p.Foreground, false, i18n.T("common.close", "Close"), false).Clicked() {
			close()
		}
	})
}

// ---- GitFileDiff ----

func (a *App) artGFileDiff(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	f := st.selFile
	key := f.Path
	if f.Staged {
		key += "\x00s"
	}
	if st.fileFor != key {
		st.fileFor = key
		st.fileDiff, st.fileDiffErr, st.fileBusy2, st.fileLoad = "", false, true, false
		st.fileSc = ui.ScrollState{}
		path, staged := f.Path, f.Staged
		a.artGGo(s, func(cl *api.Client, ws string) func() {
			d, err := cl.ArtGitDiff(a.ctx, ws, path, &staged)
			return func() {
				if st.fileFor != key {
					return
				}
				st.fileBusy2 = false
				st.fileDiffErr = err != nil
				st.fileDiff = d
			}
		})
	}
	close := func() { st.selFile, st.fileFor = nil, "" }
	if st.fileBusy2 {
		artGFill(c, i18n.T("artifactsUi.loadingDiff", "Loading diff..."), p)
		return
	}
	if st.fileDiffErr {
		artGCloseState(c, p, i18n.T("artifactsUi.failedDiff", "Failed to load diff"), close)
		return
	}
	if st.fileOf != st.fileDiff || st.fileParsed.chunks == nil {
		st.fileOf, st.fileParsed = st.fileDiff, artGParseSingle(st.fileDiff)
	}
	d := &st.fileParsed
	if len(d.chunks) == 0 {
		artGCloseState(c, p, i18n.T("artifactsUi.noChanges", "No changes"), close)
		return
	}
	name, _ := artGSplitPath(f.Path)
	artGHeader(c, p, func() {
		ui.Text(c, name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).
			Shrink(1).MinWidth(0).Tooltip(f.Path)
		tag := i18n.T("artifactsUi.unstagedTag", "(unstaged)")
		if f.Staged {
			tag = i18n.T("artifactsUi.stagedTag", "(staged)")
		}
		ui.Text(c, tag).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		ui.Row(c).Gap(6.5).Shrink(0).Children(func() {
			ui.Text(c, "+"+itoa(d.add)).FontSize(textXs).LineHeight(lhXs).TextColor(artGGreen500)
			ui.Text(c, "-"+itoa(d.del)).FontSize(textXs).LineHeight(lhXs).TextColor(artGRed500)
		})
	}, close)
	if !st.fileLoad && d.lineCount() > artGDetailBudget {
		ui.Column(c.Key("art-git-filediff-large")).Grow(1).FillWidth().Justify(ui.Center).Children(func() {
			if artGLargeDiff(c, p) {
				st.fileLoad = true
			}
		})
		return
	}
	sc := ui.ScrollBoth(c.Key("art-git-filediff")).TrackScroll(&st.fileSc).Grow(1).Shrink(1).MinHeight(0).FillWidth()
	if b := sc.Bounds(); b.W > 0 {
		st.fileVW = b.W
	}
	sc.Children(func() {
		a.artGDiffChunks(c, p, f.Path, st.fileVW, d, artGSeen(c, &st.fileSc), true)
	})
	a.dqDiffQuote(c, p, s, "file:"+f.Path, sc.Bounds()) // select and quote (dq_diffquote.go)
}

// ---- GitCommitDetail ----

func (a *App) artGCommitDetail(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.gitp
	hash := st.selCommit
	if st.detailFor != hash {
		st.detailFor = hash
		st.detail, st.detailErr, st.detailBusy = nil, false, true
		st.detailSc, st.detailXs = ui.ScrollState{}, nil
		a.artGGo(s, func(cl *api.Client, ws string) func() {
			d, err := cl.ArtGitCommitDetail(a.ctx, ws, hash)
			return func() {
				if st.detailFor != hash {
					return
				}
				st.detailBusy = false
				st.detailErr = err != nil || d == nil
				st.detail = d
			}
		})
	}
	close := func() { st.selCommit, st.detailFor, st.detail = "", "", nil }
	if st.detailBusy {
		artGFill(c, i18n.T("artifactsUi.loadingCommitDetails", "Loading commit details..."), p)
		return
	}
	if st.detailErr {
		artGCloseState(c, p, i18n.T("artifactsUi.failedCommitDetails", "Failed to load commit details"), close)
		return
	}
	d := st.detail
	if d == nil {
		artGCloseState(c, p, i18n.T("artifactsUi.failedCommitDetails", "Failed to load commit details"), close)
		return
	}
	if st.detailOf != d {
		st.detailOf, st.detailFiles, st.detailLoad = d, artGParseDiff(d.Diff), nil
	}
	files := st.detailFiles
	add, del := 0, 0
	for _, f := range files {
		add += f.add
		del += f.del
	}
	artGHeader(c, p, func() {
		ui.Text(c, d.ShortHash).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary)
		ui.Text(c, artGTimeAgo(artGParseTime(d.Date), time.Now())).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	}, close)
	dsc := ui.Scroll(c.Key("art-git-detail")).TrackScroll(&st.detailSc).Grow(1).Shrink(1).MinHeight(0).FillWidth()
	defer func() { a.dqDiffQuote(c, p, s, "commit:"+hash, dsc.Bounds()) }() // select and quote (dq_diffquote.go)
	dsc.Children(func() {
		in := ui.Column(c).FillWidth().Padding(9.75).Gap(13).MinWidth(0)
		st.detailY = in.LayoutBounds().Y
		in.Children(func() {
			// Commit info (space-y-2)
			ui.Column(c).FillWidth().Gap(6.5).Children(func() {
				ui.Text(c, d.Message).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).Wrap()
				if d.Body != "" {
					ui.Text(c, d.Body).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Wrap()
				}
				ui.Row(c).Gap(13).AlignItems(ui.Center).Children(func() {
					ui.Text(c, d.Author).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					ui.Text(c, "<"+d.AuthorEmail+">").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(0.7))
				})
			})
			if len(files) > 0 {
				a.artGStatList(c, p, s, files, add, del)
			}
			a.artGFileBlocks(c, p, st, files)
		})
	})
}

// artGFileBlocks is a commit's files, each its header and its diff. Those
// near the view are built, and gaps of the others' height.
func (a *App) artGFileBlocks(c *ui.Context, p *theme.Palette, st *artGitState, files []artGDiffFile) {
	col := ui.Column(c).FillWidth().Gap(artGFileGap).MinWidth(0)
	v := artGSeen(c, &st.detailSc)
	if b := col.LayoutBounds(); b.H > 0 {
		v.top -= b.Y - st.detailY
	}
	// Which show their diff, and where each block is.
	show, tops := make([]bool, len(files)), make([]float32, len(files)+1)
	budget, jump, lines := artGDetailBudget, -1, 0
	for i := range files {
		f := &files[i]
		n := f.lineCount()
		show[i] = st.detailLoad[f.path] || n <= min(artGFileMax, budget)
		h := float32(artGFileH + artGLargeH)
		if show[i] {
			if !st.detailLoad[f.path] {
				budget -= n
			}
			lines += n
			h = artGFileH + f.height()
		}
		tops[i+1] = tops[i] + h + artGFileGap
		if st.detailJump == f.path {
			st.detailJump, jump = "", i
			v.top = artGNearest(v.top, v.h, tops[i], h) // where ScrollIntoView takes it
		}
	}
	sel, selected := a.artGSelectedFile(c)
	whole := lines+len(files) <= artGDiffMin || c.Accessible()
	col.Children(func() {
		var away float32
		for i := range files {
			f := &files[i]
			top, end := tops[i], tops[i+1]-artGFileGap
			near := top < v.top+v.h+artGAhead && end > v.top-artGAhead
			if !whole && !near && i != jump && !(selected && f.path == sel) {
				if away > 0 {
					away += artGFileGap
				}
				away += end - top
				continue
			}
			if away > 0 {
				a.artGGap(c, "file-away-"+itoa(i), away)
				away = 0
			}
			fc := c.Key("file-" + itoa(i))
			box := ui.Column(fc).FillWidth().Radius(radiusMd).Border(1, p.Border).Clip().MinWidth(0)
			if i == jump {
				box.ScrollIntoView()
			}
			box.Children(func() {
				ui.Row(fc).FillWidth().Padding(4.875, 9.75).Gap(6.5).Justify(ui.SpaceBetween).AlignItems(ui.Center).
					Background(p.Muted.Alpha(0.5)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					ui.Text(fc, f.path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Shrink(1).MinWidth(0)
					ui.Row(fc).Gap(6.5).Shrink(0).Children(func() {
						ui.Text(fc, "+"+itoa(f.add)).FontSize(textXs).LineHeight(lhXs).TextColor(artGGreen500)
						ui.Text(fc, "-"+itoa(f.del)).FontSize(textXs).LineHeight(lhXs).TextColor(artGRed500)
					})
				})
				if !show[i] {
					if artGLargeDiff(fc, p) {
						if st.detailLoad == nil {
							st.detailLoad = map[string]bool{}
						}
						st.detailLoad[f.path] = true
					}
					return
				}
				x := st.detailXs[f.path]
				if x == nil {
					if st.detailXs == nil {
						st.detailXs = map[string]*ui.ScrollState{}
					}
					x = &ui.ScrollState{}
					st.detailXs[f.path] = x
				}
				xs := ui.ScrollHorizontal(fc.Key("x")).TrackScroll(x).FillWidth()
				if b := xs.Bounds(); b.W > 0 {
					st.detailVW = b.W
				}
				xs.Children(func() {
					a.artGDiffChunks(fc, p, f.path, st.detailVW, f, artGView{v.top - top - (artGFileH - 1), v.h}, false)
				})
			})
		}
		if away > 0 {
			a.artGGap(c, "file-away", away)
		}
	})
}

// artGStatList is the commit's file list with git-style stat bars and
// its summary line; a click scrolls to that file's block.
func (a *App) artGStatList(c *ui.Context, p *theme.Palette, s *artState, files []artGDiffFile, add, del int) {
	st := &s.gitp
	list := ui.Column(c.Key("art-git-stats")).FillWidth().Radius(radiusMd).Border(1, p.Border).Background(p.Muted.Alpha(0.3)).Clip()
	lo, hi := 0, len(files)
	if hi > artGDiffMin && !c.Accessible() { // those near the view, as artGFileBlocks
		v := artGSeen(c, &st.detailSc)
		if b := list.LayoutBounds(); b.H > 0 {
			v.top -= b.Y - st.detailY
		}
		lo = min(max(0, int((v.top-artGAhead)/artGHunkH)), hi)
		hi = max(lo, min(hi, int((v.top+v.h+artGAhead)/artGHunkH)+1))
	}
	list.Children(func() {
		if lo > 0 {
			a.artGGap(c, "stat-above", float32(lo)*artGHunkH)
		}
		for i := lo; i < hi; i++ {
			f := &files[i]
			fc := c.Key("stat-" + itoa(i))
			plus, minus, total := artGStatBar(f.add, f.del)
			b := ui.ButtonBase(fc).Justify(ui.Start).FillWidth().Padding(3.25, 9.75).Gap(6.5).AlignItems(ui.Center).Label(f.path).MinWidth(0)
			hov := b.Hovered()
			if hov {
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() {
				pt := ui.Text(fc, f.path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary.Alpha(0.9)).
					MaxLines(1).Grow(1).Shrink(1).MinWidth(0)
				if hov {
					pt.Underline()
				}
				ui.Text(fc, "|").Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
				ui.Text(fc, itoa(total)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
					Width(26).TextAlign(ui.End).Shrink(0)
				ui.Row(fc).Shrink(0).Children(func() {
					ui.Text(fc, plus).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(artGGreen500)
					ui.Text(fc, minus).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(artGRed500)
				})
			})
			b.ContextMenu(func(m *ui.Menu) { artPathMenu(fc, m, s, f.path) })
			if b.Clicked() {
				st.detailJump = f.path
			}
		}
		if hi < len(files) {
			a.artGGap(c, "stat-below", float32(len(files)-hi)*artGHunkH)
		}
		ui.Row(c).FillWidth().Padding(4.875, 9.75).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			fs := func(t string, col ui.Color) {
				ui.Text(c, t).FontSize(textXs).LineHeight(lhXs).TextColor(col)
			}
			fs(i18n.T("artifactsUi.filesChanged", "{{n}} files changed", "n", len(files)), p.MutedForeground)
			if add > 0 {
				fs(", ", p.MutedForeground)
				fs(i18n.T("artifactsUi.insertions", "{{n}} insertions(+)", "n", add), artGGreen500)
			}
			if del > 0 {
				fs(", ", p.MutedForeground)
				fs(i18n.T("artifactsUi.deletions", "{{n}} deletions(-)", "n", del), artGRed500)
			}
		})
	})
}
