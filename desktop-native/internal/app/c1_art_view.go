package app

// The Files tab's preview, beyond the workspace and the finished file:
//
//   - a file outside the workspace (an absolute path the agent wrote or a
//     message linked) loads through files-abs and wears the External badge;
//   - a file being written shows "Writing...", the streamed text, a caret
//     after its last line, and follows the end unless scrolled away;
//   - Cmd+A in the virtualised source view selects (and copies) the whole
//     file, not only the rows on screen;
//   - Ctrl/Cmd+wheel and a pinch zoom an image about the pointer;
//   - the Changes tab highlights a newly written file.

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// c1ArtLoadExternal loads an absolute path (getAbsoluteFileContent /
// getAbsoluteBinaryUrl). It reports whether it took the load.
func (a *App) c1ArtLoadExternal(s *artState, path string, seq int) bool {
	cl := s.extCl(a)
	if !c1ArtIsAbs(path) || cl == nil {
		return false
	}
	v := &s.files.view
	switch v.kind {
	case artKindImage:
		go func() {
			ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
			defer cancel()
			b, err := cl.ArtFetchBytes(ctx, cl.ArtExternalBinaryURL(path), 64<<20)
			var src ui.ImageSource
			var play *ui.VideoPlayer
			if err == nil {
				src, err = ui.DecodeImage(b)
				if err == nil {
					releaseBitmapPixels(src)
					play = gifPlayer(b)
				}
			}
			a.update(func() {
				if v.seq != seq {
					return
				}
				v.loading = false
				if err != nil {
					switch {
					case artNotFound(err):
						v.missing = true
					case artIsDirErr(err):
						v.kind = artKindDir
					default:
						v.err = err.Error()
					}
					return
				}
				v.img, v.imgPlay = src, play
				v.imgW, v.imgH = ui.ImageSize(src)
				v.zoom = 0
			})
		}()
	case artKindText:
		go func() {
			ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
			defer cancel()
			fc, err := cl.ArtExternalFileContent(ctx, path)
			a.update(func() {
				if v.seq != seq {
					return
				}
				v.loading = false
				if err != nil {
					switch {
					case artNotFound(err):
						v.missing = true
						v.content = nil
					case artIsDirErr(err):
						v.kind = artKindDir
						v.content = nil
					default:
						v.err = err.Error()
					}
					return
				}
				v.content = fc
			})
		}()
	default:
		v.loading = false
	}
	return true
}

// c1ArtBinaryURL is the bytes of a workspace file, or of an absolute one.
func c1ArtBinaryURL(cl *api.Client, ws, path string) string {
	if c1ArtIsAbs(path) {
		return cl.ArtExternalBinaryURL(path)
	}
	return cl.ArtBinaryURL(ws, path)
}

// c1ArtHeadBg is the path row's bg-muted/30, bg-primary/5 while written.
func (a *App) c1ArtHeadBg(p *theme.Palette, v *artFileView) ui.Color {
	if a.c1ArtViewStreaming(v) {
		return p.Primary.Alpha(0.05)
	}
	return p.Muted.Alpha(0.3)
}

// c1ArtHeadBadges follow the path: Writing..., External.
func (a *App) c1ArtHeadBadges(c *ui.Context, p *theme.Palette, v *artFileView) {
	if a.c1ArtViewStreaming(v) {
		ui.Row(c.Key("c1-writing")).Shrink(0).Gap(3.25).AlignItems(ui.Center).Children(func() {
			ic := ui.Icon(c, c1ArtIPenLine).Size(9.75, 9.75).TextColor(p.Primary)
			artPaintPulse(ic) // animate-pulse: 1 to 0.5 and back over 2s
			ui.Text(c, i18n.T("artifactsUi.writing", "Writing...")).FontSize(10).LineHeight(1.5).TextColor(p.Primary).NoWrap()
		})
	}
	if c1ArtIsAbs(v.path) {
		ui.Row(c.Key("c1-external")).Shrink(0).Gap(3.25).AlignItems(ui.Center).Padding(1.625, 4.875).Radius(999).
			Border(1, p.Border.Alpha(0.6)).
			Tooltip(i18n.T("artifactsUi.externalFileHint", "This file lives outside the project. The agent can read and change it, but it is not part of the project: it will not appear under @, and it cannot be edited here.")).
			Children(func() {
				ui.Icon(c, c1ArtIExternalLink).Size(8.125, 8.125).TextColor(p.MutedForeground)
				ui.Text(c, i18n.T("artifactsUi.externalFile", "External")).FontSize(10).LineHeight(1.4) // m2: inherits 14px, not 15.TextColor(p.MutedForeground).NoWrap()
			})
	}
}

// c1ArtEditable is whether the header offers Edit: a workspace file not
// being written.
func (a *App) c1ArtEditable(v *artFileView) bool {
	return !c1ArtIsAbs(v.path) && !a.c1ArtViewStreaming(v)
}

// c1ArtInWorkspace is whether locate and Open in Browser apply.
func (a *App) c1ArtInWorkspace(v *artFileView) bool {
	return !c1ArtIsAbs(v.path)
}

// c1ArtReveal is the header's reveal: the absolute path itself outside
// the workspace.
func (a *App) c1ArtReveal(s *artState, path string) {
	if c1ArtIsAbs(path) {
		if mygo.App.IsReady() {
			a.sideReveal(a.artSide(s), path)
		}
		return
	}
	a.artRevealInFolder(s, path)
}

// c1ArtCodeRows are the source view's rows to build: those on screen, and
// the first and last line and the selection's ends, so that Select All
// (which spans the scope's first to last built paragraph) and a selection
// scrolled out of view keep their ends.
func (a *App) c1ArtCodeRows(c *ui.Context, scope uint64, first, last, n int) []int {
	cs := a.c1Art()
	rows := cs.rowsBuf[:0]
	if n == 0 {
		cs.rowsBuf = rows
		return rows
	}
	lo, hi := -1, -1
	if sel, ok := c.TextSelection(); ok && sel.Scope == scope && len(sel.Parts) > 0 {
		if l, ok := a.tk.qLines[sel.Parts[0].ID]; ok {
			lo = l - 1
		}
		if l, ok := a.tk.qLines[sel.Parts[len(sel.Parts)-1].ID]; ok {
			hi = l - 1
		}
	}
	for i := first; i < last; i++ {
		rows = append(rows, i)
	}
	for _, i := range [...]int{0, lo, hi, n - 1} {
		if i >= 0 && i < n && (i < first || i >= last) {
			rows = append(rows, i)
		}
	}
	rows = c1ArtSortSmall(rows)
	cs.rowsBuf = rows
	return rows
}

func c1ArtSortSmall(r []int) []int {
	for i := 1; i < len(r); i++ {
		for j := i; j > 0 && r[j-1] > r[j]; j-- {
			r[j-1], r[j] = r[j], r[j-1]
		}
	}
	out := r[:0]
	for i, x := range r {
		if i == 0 || x != r[i-1] {
			out = append(out, x)
		}
	}
	return out
}

// c1ArtCodeBody has Copy take the lines the selection spans from the
// file, the rows off screen included.
func (a *App) c1ArtCodeBody(body ui.Element, v *artFileView) {
	body.CopyData(func(parts []ui.SelectedText) transfer.Data {
		return transfer.TextData(a.c1ArtCopyText(v, parts))
	})
}

func (a *App) c1ArtCopyText(v *artFileView, parts []ui.SelectedText) string {
	join := func() string {
		var b strings.Builder
		for i, pt := range parts {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(c1ArtRunes(pt.Text, pt.Start, pt.End))
		}
		return b.String()
	}
	if len(parts) == 0 || v.content == nil {
		return join()
	}
	if parts[0].All { // Select All: the rows the wrapped list did not build too
		return v.content.Content
	}
	f, l := parts[0], parts[len(parts)-1]
	lf, ok1 := a.tk.qLines[f.ID]
	ll, ok2 := a.tk.qLines[l.ID]
	if !ok1 || !ok2 || ll <= lf {
		return join()
	}
	lines := strings.Split(strings.ReplaceAll(v.content.Content, "\r\n", "\n"), "\n")
	if ll > len(lines) {
		return join()
	}
	var b strings.Builder
	for i := lf - 1; i < ll; i++ {
		line := lines[i]
		switch {
		case i == lf-1 && f.Start > 0:
			line = c1ArtRunes(f.Text, f.Start, utf8.RuneCountInString(f.Text))
		case i == ll-1 && l.End < utf8.RuneCountInString(l.Text):
			line = c1ArtRunes(l.Text, 0, l.End)
		}
		if i > lf-1 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}

// c1ArtRunes is s's runes [from, to).
func c1ArtRunes(s string, from, to int) string {
	if from >= to {
		return ""
	}
	i, start, end := 0, -1, len(s)
	for off := range s {
		if i == from {
			start = off
		}
		if i == to {
			end = off
			break
		}
		i++
	}
	if start < 0 {
		return ""
	}
	return s[start:end]
}

// c1ArtCodeCaret is the streaming caret after the last line:
// inline-block w-2 h-4 bg-primary animate-pulse rounded-sm ml-0.5.
func (a *App) c1ArtCodeCaret(c *ui.Context, p *theme.Palette, v *artFileView, left float32, n int) {
	if n == 0 || v.content == nil || !a.c1ArtViewStreaming(v) {
		return
	}
	text := v.content.Content
	last := text[strings.LastIndexByte(text, '\n')+1:]
	cols := utf8.RuneCountInString(artExpandTabs(strings.TrimSuffix(last, "\r")))
	x := left + float32(cols)*artMonoAdvance() + 1.625
	b := ui.Box(c.Key("c1-caret")).Size(6.5, 13).Radius(2.6).Background(p.Primary).Absolute().
		Top(float32(n-1)*artCodeRow + (artCodeRow-13)/2).Left(x).Unselectable()
	artPaintPulse(b) // animate-pulse: 1 to 0.5 and back over 2s
}

// c1ArtFollow scrolls the source view to the end as the text arrives,
// unless the person scrolled more than 20px up from it.
func (a *App) c1ArtFollow(s *artState, changed bool) {
	sc := &s.files.codeScroll
	if !changed {
		return
	}
	if sc.MaxY <= 0 || sc.MaxY-sc.Y < 20 {
		sc.Y = 1e9
	}
}

// c1ArtImageZoomInput zooms the image with Ctrl/Cmd+wheel and a pinch,
// about the pointer (ImagePreview's handleWheel).
func (a *App) c1ArtImageZoomInput(area ui.Element, v *artFileView) {
	bd := area.Bounds() // the last frame's: Bounds is frame-only
	area.HandleInput(func(ev ui.InputEvent) bool {
		return c1ArtImageZoomStep(v, bd.W, bd.H, ev)
	})
}

// c1ArtImageZoomStep applies one zoom event to v in an area w x h, and
// reports whether the event was a zoom.
func c1ArtImageZoomStep(v *artFileView, w, h float32, ev ui.InputEvent) bool {
	var next float32
	scale := v.imgZoom()
	switch {
	case ev.Kind == ui.InputZoom && ev.Scale > 0:
		next = scale * ev.Scale
	case ev.Kind == ui.InputScroll && ev.Mods&(ui.Ctrl|ui.Super) != 0:
		next = scale + (-ev.DY*0.01)*scale
	default:
		return false
	}
	next = min(10, max(0.1, next))
	if next == scale {
		return true
	}
	f := next / scale
	ox := ev.X - w/2 - v.panX
	oy := ev.Y - h/2 - v.panY
	v.panX -= ox * (f - 1)
	v.panY -= oy * (f - 1)
	v.zoom = next
	return true
}

// c1ArtDiffHL is a write's highlighted text in the Changes tab.
type c1ArtDiffHL struct {
	content string
	dark    bool
	x2gen   int // x2_codetheme.go
	spans   []ui.Span
}

// c1ArtDiffWriteHL draws a written file's content as shiki does in the
// Changes tab: highlighted, not wrapped, scrolling sideways in
// pre.text-xs.p-3.leading-relaxed.
func (a *App) c1ArtDiffWriteHL(c *ui.Context, p *theme.Palette, ch *artDiffChange) bool {
	if ch == nil || ch.Content == "" {
		return false
	}
	lang := editor.LanguageFor(ch.FilePath)
	if lang == nil {
		return false
	}
	cs := a.c1Art()
	if cs.diffHL == nil {
		cs.diffHL = map[string]*c1ArtDiffHL{}
	}
	k := ch.key()
	h := cs.diffHL[k]
	if h == nil || h.content != ch.Content || h.dark != p.Dark || h.x2gen != x2CodeGen(p.Dark) {
		pal := x2CodePal(p.Dark) // x2_codetheme.go: the base46 scheme's colours
		lines := artTokenize(lang, ch.Content)
		var spans []ui.Span
		for i, runs := range lines {
			if i > 0 {
				spans = append(spans, ui.Span{Text: "\n", Color: pal[artRText]})
			}
			for _, r := range runs {
				spans = append(spans, ui.Span{Text: r.text, Color: pal[r.role], Italic: r.role == artRComment})
			}
		}
		if len(cs.diffHL) > 64 {
			clear(cs.diffHL)
		}
		h = &c1ArtDiffHL{content: ch.Content, dark: p.Dark, spans: spans, x2gen: x2CodeGen(p.Dark)}
		cs.diffHL[k] = h
	}
	ui.ScrollHorizontal(c.Key("c1-dw")).FillWidth().Children(func() {
		ui.RichText(c.Key("c1-dw-t"), h.spans...).Font(theme.FontMono).FontSize(textXs).LineHeight(1.625).
			NoWrap().Padding(9.75).Shrink(0)
	})
	return true
}

// ---- the explorer row of a file being written (FileTreeNode) ----

// c1ArtRowFg is the row's text-primary while its file streams.
func (a *App) c1ArtRowFg(p *theme.Palette, path string, fg ui.Color) ui.Color {
	if a.c1ArtRowStreaming(path) {
		return p.Primary
	}
	return fg
}

// c1ArtRowIcon draws the spinning Loader2 in place of the file's icon
// while it streams, reporting whether it did.
func (a *App) c1ArtRowIcon(c *ui.Context, p *theme.Palette, path string) bool {
	if !a.c1ArtRowStreaming(path) {
		return false
	}
	ic := ui.Icon(c.Key("c1-spin"), c1ArtILoader2).Size(13, 13).Shrink(0).TextColor(p.Primary)
	ic.TransformOrigin(0.5, 0.5).Spinning("spin", 1e9)
	return true
}

// c1ArtRowLabel is the "writing" after the name.
func (a *App) c1ArtRowLabel(c *ui.Context, p *theme.Palette, path string) {
	if !a.c1ArtRowStreaming(path) {
		return
	}
	ui.Text(c.Key("c1-writing"), i18n.T("artifactsUi.writing", "Writing...")).FontSize(10).LineHeight(1.5).
		TextColor(p.Primary.Alpha(0.7)).Shrink(0).MarginStart(3.25).NoWrap().Unselectable()
}
