package app

// The mermaid block's Expand and Annotate actions (mermaid-block.tsx
// handleExpand / handleAnnotate), after Copy in the hover toolbar.
//
// Expand opens the diagram full screen, as artifact
// `mermaid-inline-<hash>` in preview mode (apExpandMermaid, ap_panel.go),
// as a click on the diagram does.
//
// Annotate rasterizes the diagram on the reply's background at 2x and
// opens the Lightbox in Annotate & Edit with the source attached
// (mermaidSource), so the edit request rewrites the code. It shows only
// with a thread open (the TSX's threadId), with a spinner while busy.

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strconv"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// polMerHash is mermaid-block.tsx hashCode: djb2-xor over UTF-16 units,
// base 36.
func polMerHash(s string) string {
	h := int32(5381)
	for _, u := range utf16.Encode([]rune(s)) {
		h = int32(uint32(int64(h)*33)) ^ int32(u)
	}
	return strconv.FormatUint(uint64(uint32(h)), 36)
}

// polMerToolbar adds Expand and Annotate to the block's toolbar.
func (a *App) polMerToolbar(c *ui.Context, p *theme.Palette, d *merDiagram, code string) {
	if merToolBtn(c, p, polMaximize2, i18n.T("infographic.expandDiagram", "Expand diagram"), false) {
		a.apExpandMermaid(code)
	}
	if a.current == "" {
		if a.artHdMode() { // a herdr chat: shown, with why it can't (art_conv.go)
			_, why := a.artConv().supports(artActAnnotate)
			b := ui.ButtonBase(c).Size(19.5, 19.5).Radius(3.25).Label(i18n.T("chat.mermaidAnnotate.buttonTitle", "Annotate & Edit")).
				Justify(ui.Center).AlignItems(ui.Center)
			b.Children(func() { ui.Icon(c, polWand2).Size(11.375, 11.375).TextColor(p.MutedForeground) })
			a.artUnsupported(b, why)
		}
		return
	}
	st := a.pol()
	key := polMerHash(code)
	busy := st.merBusy[key]
	label := i18n.T("chat.mermaidAnnotate.buttonTitle", "Annotate & Edit")
	if busy {
		b := ui.ButtonBase(c).Size(19.5, 19.5).Radius(3.25).Label(label).Tooltip(label).Disabled(true).
			Justify(ui.Center).AlignItems(ui.Center).Opacity(0.4)
		b.Children(func() {
			ic := ui.Icon(c, polLoader2).Size(11.375, 11.375).TextColor(p.MutedForeground)
			ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
		})
		return
	}
	if merToolBtn(c, p, polWand2, label, false) {
		a.polMerAnnotate(d, code, p.Background)
	}
}

// polMerRaster draws d on bg at 2x with a 16px margin, as a PNG data URL.
func polMerRaster(d *merDiagram, bg ui.Color) string {
	const pad = 16
	w, h := int(d.w+2*pad+0.5), int(d.h+2*pad+0.5)
	img := ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(float32(w), float32(h)).Background(bg).Draw(func(pt *ui.Painter, r ui.Rect) {
			d.draw(pt, r.X+pad, r.Y+pad)
		})
	}, w, h, 2)
	if img == nil {
		return ""
	}
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func (a *App) polMerAnnotate(d *merDiagram, code string, bg ui.Color) {
	st := a.pol()
	key := polMerHash(code)
	if d == nil || st.merBusy[key] {
		return
	}
	st.merBusy[key] = true
	threadID := a.current
	// Off this frame, as the TSX's async rasterize.
	time.AfterFunc(0, func() {
		a.update(func() {
			defer delete(a.pol().merBusy, key)
			url := polMerRaster(d, bg)
			if url == "" {
				return
			}
			a.gwOpenLightboxAnnotate([]api.GwImage{{
				ID: "mermaid-" + key, MediaType: "image/png", Filename: "mermaid-diagram.png",
				ThreadID: threadID, URL: url, MermaidSource: code,
			}}, 0)
		})
	})
}
