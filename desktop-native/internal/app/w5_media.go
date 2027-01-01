package app

// Markdown images in replies, as response.tsx's LocalImage shows them:
//   - every image, also one inside a line of text or a link (badges,
//     `text ![x](y) text`), shows as an image (Options.InlineImage);
//   - a relative path with no workspace says "Cannot resolve relative image
//     path: …", a failure names the resolved path;
//   - a local image, or a remote one at least 100×100 natural px, is
//     annotatable: pointer, hover 90% opacity, click opens the lightbox,
//     and the "Annotate & Edit" button shows on hover. Smaller remote ones
//     (badges, icons) stay inert but keep the image menu.

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w5InlineImgMaxW caps an image within text: the chat column's prose
// width (max-w-full of the paragraph).
const w5InlineImgMaxW = 624

// w5ImgRef resolves a markdown image's address as LocalImage does: the
// path a local one reads (relative ones in the workspace), whether it is
// local, and the error a relative path with no workspace gives.
func (a *App) w5ImgRef(u string) (resolved string, local bool, errMsg string) {
	if strings.HasPrefix(u, "data:") || !msgLocalImage(u) {
		return u, false, ""
	}
	path := strings.TrimPrefix(u, "file://")
	abs := strings.HasPrefix(u, "file://") || strings.HasPrefix(path, "/") || filepath.IsAbs(path) ||
		len(path) > 2 && path[1] == ':' && (path[2] == '/' || path[2] == '\\')
	if abs {
		return u, true, ""
	}
	ws := ""
	if w := a.cvThreadWorkspace(); w != nil {
		ws = w.Path
	}
	if ws == "" {
		return u, true, "Cannot resolve relative image path: " + u
	}
	return strings.TrimRight(ws, `/\`) + "/" + strings.TrimPrefix(path, "./"), true, ""
}

// w5ImgAnnotatable reports an image a click opens and the Annotate & Edit
// button edits: a local one, or a remote one of at least 100×100.
func w5ImgAnnotatable(local bool, pic *cvTeamPic) bool {
	if pic == nil || pic.src == nil {
		return false
	}
	if local {
		return true
	}
	w, h := ui.ImageSize(pic.src)
	return w >= 100 && h >= 100
}

// w5ImgError is LocalImage's error: inline-flex rounded-md
// bg-destructive/10 px-2 py-1 text-sm text-destructive.
func w5ImgError(c *ui.Context, p *theme.Palette, msg string) {
	ui.Row(c).Padding(3.25, 6.5).Radius(radiusMd).Background(p.Destructive.Alpha(.1)).Children(func() {
		ui.Text(c, msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).MaxLines(1)
	})
}

// w5MdImage is one image of a paragraph of images alone (msgImageBlock):
// local files at most maxH tall, remote ones as large as they are.
func (a *App) w5MdImage(c *ui.Context, p *theme.Palette, ts *threadState, u string, maxH float32) {
	a.w5MdImageSet(c, p, ts, u, maxH, msgImgSet{})
}

func (a *App) w5MdImageSet(c *ui.Context, p *theme.Palette, ts *threadState, u string, maxH float32, set msgImgSet) {
	_, a.w5().winH = c.Size()
	if cvIsVideo("", u) { // ![](clip.mp4) plays in place (cv_video.go)
		_, wh := c.Size()
		if maxH <= 0 {
			maxH = wh * .6
		}
		a.cvInlineVideo(c, p, "md:"+u, u, cvVidMaxW, maxH)
		return
	}
	resolved, local, errMsg := a.w5ImgRef(u)
	if errMsg != "" {
		w5ImgError(c, p, errMsg)
		return
	}
	pic := a.msgPic(u)
	switch {
	case pic.failed:
		w5ImgError(c, p, "Failed to load: "+resolved)
		return
	case pic.src == nil:
		ui.Box(c).Size(200, 150).Radius(radiusMd).Background(p.Muted).Label("Loading image...")
		return
	}
	w, h := ui.ImageSize(pic.src)
	if w <= 0 || h <= 0 {
		return
	}
	if local && maxH > 0 && h > maxH {
		w, h = w*maxH/h, maxH
	}
	annot := w5ImgAnnotatable(local, pic)
	name := msgImageName(resolved, "")
	threadID := ""
	if ts != nil {
		threadID = ts.id
	}
	// group/img relative inline-block
	box := ui.Box(c.Key("w5img")).MaxWidthPercent(100)
	hov := box.Hovered()
	box.Children(func() {
		img := ui.Image(c, pic.src).Width(w).AspectRatio(w / h).MaxWidthPercent(100).Radius(radiusMd).Label("Image")
		if annot {
			img.Cursor(ui.CursorPointer)
			op := float32(1)
			if img.Hovered() {
				op = .9
			}
			img.Opacity(img.AnimateWith("op", op, 150*time.Millisecond, ui.CubicBezier(.4, 0, .2, 1)))
			if img.Clicked() {
				a.msgLightboxSet(c, set, u, name, threadID, false)
			}
		}
		a.w5ImageMenu(c, img, pic, u, name, threadID)
		if annot {
			a.msgAnnotateButton(c, ts, u, name, hov)
		}
	})
}

// w5ImageMenu is useImageContextMenu's menu on an image element.
func (a *App) w5ImageMenu(c *ui.Context, el ui.Element, pic *cvTeamPic, u, name, threadID string) {
	el.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("chat.imageMenu.copyImage", "Copy Image")).Chosen() && pic.data != nil {
			lb := &a.msgState().media.lb
			lb.img.svc = c.Services()
			a.cvTeamLightboxCopy(lb, pic.data)
		}
		if m.Item(i18n.T("chat.imageMenu.openImage", "Open Image")).Chosen() {
			a.msgLightbox(c, u, name, threadID, false)
		}
		if m.Item(i18n.T("chat.imageMenu.saveImage", "Save Image")).Chosen() && pic.data != nil {
			a.cvTeamLightboxDownload(&cvTeamLbImg{url: u, filename: name}, pic.data)
		}
		if m.Item(i18n.T("references.scratch.addImage", "Add to References")).Chosen() {
			a.msgScratchImage(u, name, threadID)
		}
	})
}

func (a *App) w5ProseWidth() float32 {
	st := a.w5()
	if st.mdWByThread != nil {
		if w, ok := st.mdWByThread[a.current]; ok && w > 0 {
			return w
		}
	}
	return st.mdW
}

// w5ProseW keeps r's width, the assistant's prose column at the last
// layout, for images within text to fit it (InlineImage sizes them as it
// builds, before layout); a new width builds the prose again. Inline images
// are capped at w5InlineImgMaxW, quantized to whole DIPs, and tracked per
// thread so split panes / side chat with different widths never ping-pong
// prose.Revision++ at 120fps.
func (a *App) w5ProseW(c *ui.Context, r ui.Rect) {
	if r.W <= 0 {
		return
	}
	w := float32(int(min(r.W, w5InlineImgMaxW) + 0.5))
	st := a.w5()
	if st.mdWByThread == nil {
		st.mdWByThread = map[string]float32{}
	}
	prev, had := st.mdWByThread[a.current]
	if !had {
		prev = st.mdW
	}
	if w != prev {
		st.mdWByThread[a.current] = w
		if a.cvPane == nil {
			st.mdW = w
		}
		a.msgState().prose.Revision++
		c.Services().Invalidate()
	}
}

// w5MdOptions makes images within text images (Options.InlineImage), as
// the img renderer does for every markdown image.
func (a *App) w5MdOptions(p *theme.Palette, s *msgUIState) {
	muted := p.Muted
	s.prose.InlineImage = func(dest, alt string, size float32) (markdown.InlineObject, bool) {
		if dest == "" {
			return markdown.InlineObject{}, false
		}
		_, local, errMsg := a.w5ImgRef(dest)
		if errMsg != "" {
			return markdown.InlineObject{}, false
		}
		pic := a.msgPic(dest)
		switch {
		case pic.failed:
			return markdown.InlineObject{}, false
		case pic.src == nil:
			// inline-block rounded-md bg-muted, 200×150, while it loads.
			return markdown.InlineObject{Width: 200, Height: 150, Unsettled: true, Draw: func(pt *ui.Painter, r ui.Rect) {
				pt.Fill(r, muted, radiusMd)
			}}, true
		}
		w, h := ui.ImageSize(pic.src)
		if w <= 0 || h <= 0 {
			return markdown.InlineObject{}, false
		}
		if w > w5InlineImgMaxW {
			w, h = w5InlineImgMaxW, h*w5InlineImgMaxW/w
		}
		if wh := a.w5().winH; local && wh > 0 && h > wh*.6 {
			w, h = w*wh*.6/h, wh*.6
		}
		if cw := a.w5ProseWidth(); cw > 0 && w > cw {
			w, h = cw, h*cw/w // a narrow window's column (w5ProseW)
		}
		src := pic.src
		return markdown.InlineObject{Width: w, Height: h, Draw: func(pt *ui.Painter, r ui.Rect) {
			pt.Clip(r, radiusMd, func() { pt.Image(src, r, ui.FillBox) })
		}}, true
	}
	s.prose.ImageElement = func(c *ui.Context, dest string, el ui.Element) {
		_, a.w5().winH = c.Size()
		resolved, local, _ := a.w5ImgRef(dest)
		pic := a.msgPic(dest)
		if pic.src == nil {
			return
		}
		name := msgImageName(resolved, "")
		threadID := ""
		if ts := a.state(a.current); ts != nil {
			threadID = ts.id
		}
		if w5ImgAnnotatable(local, pic) {
			el.Cursor(ui.CursorPointer)
			op := float32(1)
			if el.Hovered() {
				op = .9
			}
			el.Opacity(el.AnimateWith("w5op", op, 150*time.Millisecond, ui.CubicBezier(.4, 0, .2, 1)))
			if el.Clicked() {
				a.msgLightbox(c, dest, name, threadID, false)
			}
		}
		a.w5ImageMenu(c, el, pic, dest, name, threadID)
	}
}
