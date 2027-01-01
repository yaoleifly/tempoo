package app

// InfographicBlock's controls (src/components/ai-elements/
// infographic-block.tsx): zoom ×1.2 within 20–500% and Ctrl/Cmd+wheel
// ×0.9/×1.1, drag to pan, reset when zoomed or panned, copy source, Download
// as SVG, Copy as PNG (dpr 2), and the fullscreen preview (a portal over
// the window: bg-background/95 backdrop-blur-md, zoom header, wheel zoom
// ×0.95/×1.05, drag to pan, Esc to close). Item icons resolve as
// @antv/infographic's resource loader does.
//
// The diagram is drawn natively; "Download as SVG" draws it again into
// ui.RenderSVG, as vector shapes and text (x1_igsvg.go).

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// azCSSEaseOut is CSS's ease-out keyword (transition: transform 0.1s
// ease-out).
var azCSSEaseOut = ui.CubicBezier(0, 0, .58, 1)

const azIgTransform = 100 * time.Millisecond

// azIg is what an infographic block keeps besides msgMdBlock: its pan
// drag, when its PNG was copied, and its diagram's natural size.
type azIg struct {
	dragging bool
	pngAt    time.Time
	w, h     float32
}

var azIgs = map[*msgMdBlock]*azIg{}

func azIgOf(st *msgMdBlock) *azIg {
	g := azIgs[st]
	if g == nil {
		g = &azIg{}
		azIgs[st] = g
	}
	return g
}

// azIgFull is the open fullscreen preview.
type azIgFull struct {
	doc        *igDoc
	dark       bool
	zoom       float32
	panX, panY float32
	dragging   bool
}

var azIgFS *azIgFull

// azIgHeaderBtns is the header's buttons: zoom out/in, reset, |, copy
// source, download SVG, copy PNG, |, fullscreen.
func (a *App) azIgHeaderBtns(c *ui.Context, p *theme.Palette, st *msgMdBlock, code string, doc *igDoc, dark bool) {
	g := azIgOf(st)
	azIgIconMu.Lock()
	if azIgIconWake == nil {
		azIgIconWake = func() { a.update(func() {}) }
	}
	azIgIconMu.Unlock()
	if mdHeaderBtn(c, p, mdIcZoomOut, i18n.T("infographic.zoomOut", "Zoom out"), false) {
		st.zoom = max(0.2, st.zoom/1.2)
	}
	if mdHeaderBtn(c, p, mdIcZoomIn, i18n.T("infographic.zoomIn", "Zoom in"), false) {
		st.zoom = min(5, st.zoom*1.2)
	}
	if (st.zoom != 1 || st.panX != 0 || st.panY != 0) && mdHeaderBtn(c, p, msgIcRotateCcw, i18n.T("infographic.resetZoom", "Reset zoom"), false) {
		st.zoom, st.panX, st.panY = 1, 0, 0
	}
	mdDivider(c, p, 3.25)
	icon := msgIcCopy
	label := i18n.T("infographic.copySourceCode", "Copy source code")
	if mdCopied(c, st) {
		icon, label = msgIcCheck, i18n.T("codeBlock.copied", "Copied")
	}
	if mdHeaderBtn(c, p, icon, label, false) {
		mdCopy(c, st, code)
	}
	ready := doc != nil && len(doc.items) > 0 && g.w > 0
	if mdHeaderBtn(c, p, msgIcDownload, i18n.T("infographic.downloadSvg", "Download as SVG"), false) && ready {
		a.x1IgDownloadSVG(x1IgSVG(doc, dark, g.w, g.h)) // vector shapes and text (x1_igsvg.go)
	}
	icon, label = luImage, i18n.T("infographic.copyAsPng", "Copy as PNG")
	if !g.pngAt.IsZero() && c.Now().Sub(g.pngAt) < 2*time.Second {
		icon, label = msgIcCheck, i18n.T("codeBlock.copied", "Copied")
	}
	if mdHeaderBtn(c, p, icon, label, false) && ready {
		if data := azIgRasterPNG(doc, dark, g.w, g.h); data != nil {
			go func() {
				if err := mygo.Clipboard.WriteImage(data); err != nil {
					a.update(func() { a.showError(err.Error()) })
				}
			}()
			g.pngAt = c.Now()
			c.After(2 * time.Second)
		}
	}
	mdDivider(c, p, 3.25)
	if mdHeaderBtn(c, p, mdIcMaximize2, i18n.T("infographic.viewFullscreen", "View fullscreen"), false) && doc != nil {
		azIgFS = &azIgFull{doc: doc, dark: dark, zoom: 1}
	}
}

// azIgBody is the body (overflow-auto flex justify-center, cursor grab):
// the diagram at py-4 under translate(pan) scale(zoom), centered, easing
// 0.1s unless dragged.
func azIgBody(c *ui.Context, p *theme.Palette, st *msgMdBlock, doc *igDoc, perr string, open bool) {
	g := azIgOf(st)
	body := ui.ScrollHorizontal(c).AlignSelf(ui.Stretch)
	body.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll || ev.DY == 0 || ev.Mods&(ui.Ctrl|ui.Super) == 0 {
			return false
		}
		f := float32(1.1)
		if ev.DY > 0 {
			f = 0.9
		}
		st.zoom = min(5, max(0.2, st.zoom*f))
		return true
	})
	var full bool
	if full, g.dragging = st.pointer(body); full && doc != nil && len(doc.items) > 0 {
		azIgFS = &azIgFull{doc: doc, dark: p.Dark, zoom: 1}
	}
	// justify-center: the content column is at least the body's width (the
	// last frame's), so the diagram centers and a wider one scrolls.
	vw := body.LayoutBounds().W
	body.Children(func() {
		ui.Column(c).Grow(1).MinWidth(vw).AlignItems(ui.Center).Children(func() { azIgContent(c, p, st, g, doc, perr, open) })
	})
}

func azIgContent(c *ui.Context, p *theme.Palette, st *msgMdBlock, g *azIg, doc *igDoc, perr string, open bool) {
	switch {
	case perr != "" && !open:
		ui.Text(c, perr).FontSize(textSm).TextColor(p.Destructive)
	case doc == nil || len(doc.items) == 0:
		// Nothing to draw yet, as the empty container while the DSL
		// streams in.
		ui.Box(c).Size(1, 120)
	default:
		wrap := ui.Column(c).Padding(13, 0).Unselectable().TransformOrigin(0.5, 0.5)
		z, x, y := st.zoom, st.panX, st.panY
		if !g.dragging {
			z = wrap.AnimateWith("az-ig-z", z, azIgTransform, azCSSEaseOut)
			x = wrap.AnimateWith("az-ig-x", x, azIgTransform, azCSSEaseOut)
			y = wrap.AnimateWith("az-ig-y", y, azIgTransform, azCSSEaseOut)
		}
		wrap.Translate(x, y).Scale(z, z)
		if b := wrap.LayoutBounds(); b.W > 0 {
			g.w, g.h = b.W, b.H-26
		}
		wrap.Children(func() { igDraw(c, p, doc) })
	}
}

// azIgRasterPNG draws doc at its natural w×h at 2x on its background (the
// block's colorBg) and encodes it.
func azIgRasterPNG(doc *igDoc, dark bool, w, h float32) []byte {
	if w <= 0 || h <= 0 {
		return nil
	}
	p := paletteLight
	bg := p.Popover
	if dark {
		p = paletteDark
		bg = p.Background
	}
	img := ui.Render(func(c *ui.Context) {
		ui.Column(c).Fill().Background(bg).AlignItems(ui.Center).Children(func() { igDraw(c, p, doc) })
	}, int(w+0.99), int(h+0.99), 2)
	if img == nil {
		return nil
	}
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return nil
	}
	return buf.Bytes()
}

// azIgOverlay is the fullscreen preview, over everything.
func (a *App) azIgOverlay(c *ui.Context, _ *theme.Palette) {
	fs := azIgFS
	if fs == nil {
		return
	}
	// Esc closes it in the root shortcuts (view.go), first of all.
	p := paletteLight
	if fs.dark {
		p = paletteDark
	}
	ui.Column(c.Key("az-ig-fs")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Background.Alpha(0.95)).BackdropBlur(24).
		AlignItems(ui.Stretch).Children(func() {
		// px-4 py-3 border-b border-border/50, the controls at the end
		ui.Row(c).Padding(9.75, 13).Justify(ui.End).AlignItems(ui.Center).Gap(3.25).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
			if azIgFSBtn(c, p, mdIcZoomOut, i18n.T("infographic.zoomOut", "Zoom out")) {
				fs.zoom = max(0.2, fs.zoom/1.2)
			}
			ui.Text(c, strconv.Itoa(int(fs.zoom*100+0.5))+"%").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				MinWidth(39).TextAlign(ui.Center).Unselectable()
			if azIgFSBtn(c, p, mdIcZoomIn, i18n.T("infographic.zoomIn", "Zoom in")) {
				fs.zoom = min(5, fs.zoom*1.2)
			}
			if (fs.zoom != 1 || fs.panX != 0 || fs.panY != 0) && azIgFSBtn(c, p, msgIcRotateCcw, i18n.T("infographic.resetZoom", "Reset zoom")) {
				fs.zoom, fs.panX, fs.panY = 1, 0, 0
			}
			ui.Box(c).Size(1, 16.25).Margin(0, 6.5).Background(p.Border).Shrink(0)
			if azIgFSBtn(c, p, polX, i18n.T("common.closeEsc", "Close (Esc)")) {
				azIgFS = nil
			}
		})
		body := ui.Column(c.Key("az-ig-fs-body")).Grow(1).MinHeight(0).Clip().Justify(ui.Center).AlignItems(ui.Center)
		body.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || ev.DY == 0 {
				return false
			}
			f := float32(1.05)
			if ev.DY > 0 {
				f = 0.95
			}
			fs.zoom = min(5, max(0.2, fs.zoom*f))
			return true
		})
		fs.dragging = false
		if dx, dy, ok := body.Dragged(); ok {
			fs.panX += dx
			fs.panY += dy
			fs.dragging = true
		}
		if fs.dragging {
			body.Cursor(ui.CursorGrabbing)
		} else {
			body.Cursor(ui.CursorGrab)
		}
		body.Children(func() {
			wrap := ui.Column(c).Unselectable().TransformOrigin(0.5, 0.5)
			z, x, y := fs.zoom, fs.panX, fs.panY
			if !fs.dragging {
				z = wrap.AnimateWith("az-ig-fz", z, azIgTransform, azCSSEaseOut)
				x = wrap.AnimateWith("az-ig-fx", x, azIgTransform, azCSSEaseOut)
				y = wrap.AnimateWith("az-ig-fy", y, azIgTransform, azCSSEaseOut)
			}
			wrap.Translate(x, y).Scale(z, z)
			wrap.Children(func() { igDraw(c, p, fs.doc) })
		})
		// The hint: text-center py-2 text-xs text-muted-foreground/60
		ui.Text(c, i18n.T("infographic.hint", "Scroll to zoom • Drag to pan • Press Esc to close")).FontSize(textXs).LineHeight(lhXs).
			TextColor(p.MutedForeground.Alpha(0.6)).TextAlign(ui.Center).Padding(6.5, 0).AlignSelf(ui.Stretch).Unselectable()
	})
}

// azIgFSBtn is the fullscreen header's buttons: rounded px-2 py-1.5,
// size-4 icons, text-muted-foreground, hover:bg-muted hover:text-foreground.
func azIgFSBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) bool {
	b := ui.ButtonBase(c).Padding(4.875, 6.5).Radius(radiusXs).Label(label).Tooltip(label).AlignItems(ui.Center)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(fg) })
	return b.Clicked()
}

// ---- item icons ----

// azIgIconURL is @antv/infographic's ICON_SERVICE_URL (resource/loaders/
// search.js): a text query returns the best icon as SVG, a data URI or a
// URL.
const azIgIconURL = "https://www.weavefox.cn/api/open/v1/icon"

type azIgIconEntry struct {
	img  ui.ImageSource
	done bool
}

var (
	azIgIconMu    sync.Mutex
	azIgIconCache = map[string]*azIgIconEntry{}
	azIgIconWake  func()
)

// azIgIcon draws it's icon in white, size-3.5 in the item's badge, once
// its resource loaded; false while loading or when it does not resolve
// (Electron then shows the item without one too).
func azIgIcon(c *ui.Context, it *igItem) bool {
	if it == nil || strings.TrimSpace(it.icon) == "" {
		return false
	}
	key := it.icon + "\x00" + it.label + "\x00" + it.desc
	azIgIconMu.Lock()
	e := azIgIconCache[key]
	if e == nil {
		e = &azIgIconEntry{}
		azIgIconCache[key] = e
		icon, label, desc := it.icon, it.label, it.desc
		go func() {
			img := azIgLoadIcon(icon, label, desc)
			azIgIconMu.Lock()
			e.img, e.done = img, true
			wake := azIgIconWake
			azIgIconMu.Unlock()
			if wake != nil && img != nil {
				wake()
			}
		}()
	}
	img := e.img
	azIgIconMu.Unlock()
	if img == nil {
		return false
	}
	ui.Image(c, img).Size(11.375, 11.375).TextColor(ui.Hex("#ffffff"))
	return true
}

// azIgLoadIcon is loader.js's getResource: an inline SVG, a data URI or a
// ref:remote URL loads directly, ref:search queries the service, and
// anything else (or a failed load) falls back to searching the item's
// label, then desc, then the config.
func azIgLoadIcon(cfg, label, desc string) ui.ImageSource {
	cfg = strings.TrimSpace(cfg)
	var img ui.ImageSource
	query := ""
	switch {
	case strings.HasPrefix(cfg, "<svg") || strings.HasPrefix(cfg, "<symbol"):
		img = azIgDecode([]byte(cfg))
	case strings.HasPrefix(cfg, "data:"):
		img = azIgDataURI(cfg)
	case strings.HasPrefix(cfg, "ref:"):
		rest := cfg[4:]
		src, payload, _ := strings.Cut(rest, ":")
		if f, after, ok := strings.Cut(payload, ":"); ok && azIgFormat(f) {
			payload = after
		}
		switch src {
		case "remote", "url":
			img = azIgRemote(payload)
		case "search":
			img = azIgSearch(payload)
		case "svg":
			img = azIgDecode([]byte(payload))
		}
		query = payload
	default:
		query = cfg
	}
	if img != nil {
		return img
	}
	// getFallbackQuery: the datum's label or desc before the config.
	for _, q := range []string{label, desc, query} {
		if q = strings.TrimSpace(q); q != "" {
			return azIgSearch(q)
		}
	}
	return azIgSearch("icon")
}

func azIgFormat(f string) bool {
	switch strings.ToLower(f) {
	case "svg", "png", "jpg", "jpeg", "webp", "gif":
		return true
	}
	return false
}

func azIgDecode(b []byte) ui.ImageSource {
	img, err := ui.DecodeImage(b)
	if err != nil {
		return nil
	}
	return img
}

func azIgDataURI(s string) ui.ImageSource {
	head, data, ok := strings.Cut(s, ",")
	if !ok {
		return nil
	}
	if strings.HasSuffix(head, ";base64") {
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil
		}
		return azIgDecode(b)
	}
	if u, err := url.PathUnescape(data); err == nil {
		data = u
	}
	return azIgDecode([]byte(data))
}

var azIgHTTP = &http.Client{Timeout: 15 * time.Second}

func azIgGet(u string) []byte {
	resp, err := azIgHTTP.Get(u)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(resp.Body, 4<<20)); err != nil {
		return nil
	}
	return buf.Bytes()
}

func azIgRemote(u string) ui.ImageSource {
	if pu, err := url.Parse(u); err != nil || pu.Scheme == "" {
		return nil
	}
	return azIgDecode(azIgGet(u))
}

func azIgSearch(q string) ui.ImageSource {
	b := azIgGet(azIgIconURL + "?" + url.Values{"text": {q}, "topK": {"1"}}.Encode())
	if b == nil {
		return nil
	}
	var r struct {
		Status any `json:"status"`
		Data   struct {
			Data []string `json:"data"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil || r.Status == nil || r.Status == false || len(r.Data.Data) == 0 {
		return nil
	}
	res := strings.TrimSpace(r.Data.Data[0])
	switch {
	case strings.HasPrefix(res, "<svg") || strings.HasPrefix(res, "<symbol"):
		return azIgDecode([]byte(res))
	case strings.HasPrefix(res, "data:"):
		return azIgDataURI(res)
	}
	return azIgRemote(res)
}
