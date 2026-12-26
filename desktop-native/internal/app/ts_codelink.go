package app

// Inline code holding an address, as async-code-block.tsx's AsyncCode
// shows it ahead of a file reference: a local preview server's address is
// a PreviewLinkChip (preview-link.tsx), which opens the dock's Preview
// and starts the workspace's preview server; any other http(s) address
// is an InlineCodeLink, the code in text-primary underlined on hover,
// opening as any link does (mxOpenHTTP).

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// tsPreviewScheme marks a link made of inline code holding a local
// preview server's address.
const tsPreviewScheme = "alma-preview:"

// tsPreviewURL is previewLink.ts's LOCALHOST_URL_RE.
var tsPreviewURL = lazyre.New(`(?i)^https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(?::\d{1,5})?(?:/\S*)?$`)

// tsCodeAddress is the link inline code holding an address makes, or "":
// parsePreviewUrl's chip first, then INLINE_CODE_URL's link, whose
// address it notes for its element's look.
func (a *App) tsCodeAddress(code string) string {
	// codeurl.go: a bare host:port (localhost:3000, my.local:8788) is
	// its http:// address.
	t := codeURL(code)
	switch {
	case t == "":
		return ""
	case len(t) <= 256 && tsPreviewURL.MatchString(t):
		return tsPreviewScheme + t
	}
	s := a.tsCodeS()
	if len(s.urls) > 1024 {
		clear(s.urls)
	}
	s.urls[t] = true
	return t
}

// tsPreviewLabel is the chip's label: the address without its scheme and
// trailing slashes.
func tsPreviewLabel(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	return strings.TrimRight(u, "/")
}

type tsCodeState struct {
	pal   *theme.Palette
	hov   map[string]float32
	owner map[string]ui.Element
	// urls are the addresses inline code links to (InlineCodeLink).
	urls map[string]bool
	// rects are the chips' bounds, by link (for tests).
	rects map[string]ui.Rect
	objs  map[tsChipKey]markdown.InlineObject
}

type tsChipKey struct {
	url  string
	size float32
}

var (
	tsCodeStatesMu sync.Mutex
	tsCodeStates   = map[*App]*tsCodeState{}
)

func (a *App) tsCodeS() *tsCodeState {
	tsCodeStatesMu.Lock()
	defer tsCodeStatesMu.Unlock()
	s := tsCodeStates[a]
	if s == nil {
		s = &tsCodeState{hov: map[string]float32{}, owner: map[string]ui.Element{}, urls: map[string]bool{}, rects: map[string]ui.Rect{}, objs: map[tsChipKey]markdown.InlineObject{}}
		tsCodeStates[a] = s
	}
	return s
}

// tsCodeLinkOptions gives o's links the chip and the address link (called
// by tsMdOptions on the prose's and the thinking's options).
func (a *App) tsCodeLinkOptions(p *theme.Palette, o *markdown.Options) {
	a.tsCodeS().pal = p
	prevObj, prevEl := o.LinkObject, o.LinkElement
	o.LinkObject = func(dest, text string, size float32) (markdown.InlineObject, bool) {
		if u, ok := strings.CutPrefix(dest, tsPreviewScheme); ok {
			return a.tsPreviewObject(u, size), true
		}
		if prevObj != nil {
			return prevObj(dest, text, size)
		}
		return markdown.InlineObject{}, false
	}
	o.LinkElement = func(dest string, l ui.Element) {
		if u, ok := strings.CutPrefix(dest, tsPreviewScheme); ok {
			a.tsPreviewElement(dest, u, l)
			return
		}
		if a.tsCodeS().urls[dest] {
			// InlineCodeLink: decoration-primary/40 (a link elsewhere to
			// the same address takes it too), the text code's own color,
			// not a link's (codeurl.go).
			if th := o.Theme; th != nil {
				code := th.Code
				if code.A == 0 {
					code = th.Text
				}
				l.TextColor(code)
			}
			l.DecorationColor(p.Primary.Alpha(.4))
		}
		if prevEl != nil {
			prevEl(dest, l)
		}
	}
}

// The chip, in DIPs (a rem is 13): mx-px, border, px-2 py-0.5,
// gap-1.5, a size-3.5 AppWindow icon, the label text-[0.85em]
// leading-normal font-mono font-medium (which the mono face, as in
// Electron, shows at its regular weight).
const (
	tsChipMargin = 1
	tsChipBorder = 1
	tsChipPadX   = 6.5
	tsChipPadY   = 1.625
	tsChipGap    = 4.875
	tsChipIcon   = 11.375
)

// tsPreviewObject is the PreviewLinkChip for u, within text of size DIPs.
func (a *App) tsPreviewObject(u string, size float32) markdown.InlineObject {
	s := a.tsCodeS()
	k := tsChipKey{u, size}
	if o, ok := s.objs[k]; ok {
		return o
	}
	label := tsPreviewLabel(u)
	f := .85 * size
	lh := 1.5 * f
	sp := ui.Span{Text: label, Font: theme.FontMono, Size: f}
	lw, hn, measured := tsMeasure(a, sp)
	inner := max(lh, tsChipIcon)
	h := inner + 2*(tsChipPadY+tsChipBorder)
	w := 2*(tsChipMargin+tsChipBorder+tsChipPadX) + tsChipIcon + tsChipGap + lw
	// align-middle: the chip's middle half the text's x-height above the
	// baseline.
	asc := h/2 + .27*size
	dest := tsPreviewScheme + u
	o := markdown.InlineObject{Width: w, Height: asc, Depth: h - asc, Draw: func(p *ui.Painter, r ui.Rect) {
		pal := s.pal
		if pal == nil {
			return
		}
		hov := s.hov[dest]
		box := ui.Rect{X: r.X + tsChipMargin, Y: r.Y, W: r.W - 2*tsChipMargin, H: h}
		p.Fill(box, pal.Primary.Alpha(.06+.06*hov), radiusMd)
		p.Stroke(box, pal.Primary.Alpha(.25+.2*hov), radiusMd, tsChipBorder)
		x := box.X + tsChipBorder + tsChipPadX
		top := box.Y + tsChipBorder + tsChipPadY
		p.Icon(srcIcAppWindow, ui.Rect{X: x, Y: top + (inner-tsChipIcon)/2, W: tsChipIcon, H: tsChipIcon}, pal.Primary.Alpha(.7+.3*hov))
		x += tsChipIcon + tsChipGap
		lsp := sp
		lsp.Color = pal.Primary
		p.RichText(x, top+(inner-hn)/2, 0, lsp)
	}}
	if measured {
		s.objs[k] = o
	}
	return o
}

// tsMeasure measures sp with the window's text, or estimates it before
// there is one (and says so).
func tsMeasure(a *App, sp ui.Span) (float32, float32, bool) {
	if c := a.srcS().ctx; c != nil {
		if w, h := c.MeasureText(0, sp); w > 0 || h > 0 {
			return w, h, true
		}
	}
	return float32(utf8.RuneCountInString(sp.Text)) * sp.Size * .6, sp.Size * 1.19, false
}

type tsChipHovKey struct{}

// tsPreviewElement is the chip's element: its hover (transition-colors,
// kept by the occurrence hovered last), its title and its click.
func (a *App) tsPreviewElement(dest, u string, l ui.Element) {
	s := a.tsCodeS()
	v := float32(0)
	if l.Hovered() {
		v = 1
	}
	if f := fadeValue(l, tsChipHovKey{}, v, hoverDuration); f > 0 || s.owner[dest] == l {
		s.hov[dest], s.owner[dest] = f, l
	}
	s.rects[dest] = l.Bounds()
	l.Cursor(ui.CursorPointer)
	l.Tooltip(i18n.T("chat.previewLink.open", "Open preview"))
	if l.Clicked() {
		a.tsOpenPreview()
	}
}

// tsOpenPreview is the opener ArtifactWorkspaceContext publishes for
// openPreviewLive: the dock open on Preview, the workspace's preview
// server started unless it is running, starting or installing.
func (a *App) tsOpenPreview() {
	s := a.artS()
	a.artOpen(artTabPreview)
	switch artPreviewStatus(s) {
	case "running", "starting", "installing":
		return
	}
	if a.client == nil || s.wsID == "" {
		return
	}
	a.artBrowserStartEntry(s, "")
}
