package app

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Images on the Team page (components/team/teamImages.ts, the composer's
// strip, MessageImages and the lightbox the private chat opens them in):
// a post takes up to six, shrunk and uploaded to this machine's gallery as
// they are added; posted images show as a quiet row that opens the
// lightbox.

const (
	cvTeamMaxImages = 6 // MAX_TEAM_IMAGES
	cvTeamMaxEdge   = 1600
	cvTeamKeepBytes = 600 * 1024
)

var cvTeamImageExts = []string{"png", "jpg", "jpeg", "gif", "webp", "bmp", "heic", "heif", "avif", "tiff", "tif", "svg"}

// cvTeamAtt is one image in the composer strip: previewed at once,
// uploaded in the background.
type cvTeamAtt struct {
	id       int
	key      string
	name     string
	label    string // removeAttachment
	thumb    ui.ImageSource
	uploaded *api.CVTeamSubmitFile
	err      string
}

// cvTeamPic is a posted image, fetched once per URL.
type cvTeamPic struct {
	src            ui.ImageSource
	data           []byte
	failed         bool
	loading        bool
	pixelsReleased bool
	used           uint64
	frame          uint64
	doneFrame      uint64
}

type cvTeamLbImg struct {
	url, mediaType, filename string
}

type cvTeamLightbox struct {
	open        bool
	imgs        []cvTeamLbImg
	idx         int
	counter     string
	scale, x, y float32
	panning     bool
	panMoved    bool
	imgW, imgH  float32
	copied      bool
	copyGen     int
	mxEnter     bool // the open's fade/zoom starts this frame (mx_lightbox.go)
}

type cvTeamImgs struct {
	atts  []*cvTeamAtt
	next  int
	pics  map[string]*cvTeamPic
	lb    cvTeamLightbox
	svc   ui.Services
	paste func(string) bool
}

type cvTeamFileIn struct {
	name, mediaType string
	data            []byte
}

func cvTeamIsImagePath(p string) bool {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")
	for _, e := range cvTeamImageExts {
		if e == ext {
			return true
		}
	}
	return false
}

func cvTeamMediaTypeOf(name string, b []byte) string {
	if mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); strings.HasPrefix(mt, "image/") {
		return mt
	}
	return http.DetectContentType(b)
}

// cvTeamAddPaths reads image files off the disk (a picker, a drop or a
// pasted file) and adds them.
func (a *App) cvTeamAddPaths(st *cvTeamState, paths []string) {
	var keep []string
	for _, p := range paths {
		if cvTeamIsImagePath(p) {
			keep = append(keep, p)
		}
	}
	if len(keep) == 0 {
		return
	}
	go func() {
		var in []cvTeamFileIn
		for _, p := range keep {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			in = append(in, cvTeamFileIn{name: filepath.Base(p), mediaType: cvTeamMediaTypeOf(p, b), data: b})
		}
		a.update(func() { a.cvTeamAddFiles(st, in) })
	}()
}

// cvTeamAddFiles is TeamPage's addFiles.
func (a *App) cvTeamAddFiles(st *cvTeamState, files []cvTeamFileIn) {
	if len(files) == 0 {
		return
	}
	im := &st.img
	room := cvTeamMaxImages - len(im.atts)
	if room <= 0 {
		st.sendErr = "Up to " + strconv.Itoa(cvTeamMaxImages) + " images per post."
		return
	}
	if len(files) > room {
		st.sendErr = "Up to " + strconv.Itoa(cvTeamMaxImages) + " images per post — the first " + strconv.Itoa(room) + " were kept."
		files = files[:room]
	}
	client := a.client
	for _, f := range files {
		im.next++
		at := &cvTeamAtt{id: im.next, key: "att-" + strconv.Itoa(im.next), name: f.name,
			label: i18n.T("team.composer.removeAttachment", "", "name", f.name)}
		im.atts = append(im.atts, at)
		go func() {
			thumb, _ := ui.DecodeImage(f.data)
			releaseBitmapPixels(thumb)
			a.update(func() { at.thumb = thumb })
			if client == nil {
				return
			}
			up, err := cvTeamUploadImage(a, client, f)
			a.update(func() {
				if err != nil {
					at.err = err.Error()
					return
				}
				at.uploaded = up
			})
		}()
	}
}

func (a *App) cvTeamRemoveAttachment(st *cvTeamState, id int) {
	im := &st.img
	for i, at := range im.atts {
		if at.id == id {
			im.atts = append(im.atts[:i], im.atts[i+1:]...)
			return
		}
	}
}

// cvTeamAttachState is what send reads: the uploaded files, whether any is
// still on its way.
func (st *cvTeamState) cvTeamAttachState() (ready int, uploading bool) {
	for _, at := range st.img.atts {
		switch {
		case at.uploaded != nil:
			ready++
		case at.err == "":
			uploading = true
		}
	}
	return
}

func (st *cvTeamState) cvTeamUploadedFiles() []api.CVTeamSubmitFile {
	var out []api.CVTeamSubmitFile
	for _, at := range st.img.atts {
		if at.uploaded != nil {
			out = append(out, *at.uploaded)
		}
	}
	return out
}

type cvTeamErr string

func (e cvTeamErr) Error() string { return string(e) }

// cvTeamUploadImage is uploadTeamImage: small files stay as they are;
// anything bigger becomes a JPEG no larger than 1600 on its long edge.
func cvTeamUploadImage(a *App, client *api.Client, f cvTeamFileIn) (*api.CVTeamSubmitFile, error) {
	body, mt := f.data, f.mediaType
	if len(body) > cvTeamKeepBytes || mt == "image/heic" {
		b, err := cvTeamShrink(body)
		if err != nil {
			return nil, err
		}
		body, mt = b, "image/jpeg"
	}
	r, err := client.CVTeamUploadImage(a.ctx, body, mt)
	if err != nil {
		return nil, cvTeamErr(teamErr(err))
	}
	out := &api.CVTeamSubmitFile{URL: r.URL, MediaType: r.MediaType, Filename: f.name}
	if out.MediaType == "" {
		out.MediaType = mt
	}
	if out.MediaType == "" {
		out.MediaType = "image/jpeg"
	}
	return out, nil
}

func cvTeamShrink(b []byte) ([]byte, error) {
	src, _, err := ui.DecodeUpright(b)
	if err != nil {
		return nil, cvTeamErr(i18n.T("team.images.readFailed", ""))
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	scale := min(1, float64(cvTeamMaxEdge)/float64(max(w, h)))
	nw, nh := max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, cvTeamErr(i18n.T("team.images.encodeFailed", ""))
	}
	return out.Bytes(), nil
}

// cvTeamPickImages is the hidden accept="image/*" multiple input.
func (a *App) cvTeamPickImages(st *cvTeamState) {
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Multiple: true, Filters: []mygo.FileFilter{
			{Name: "Images", Extensions: cvTeamImageExts},
		}})
		if err != nil || len(paths) == 0 {
			return
		}
		a.update(func() { a.cvTeamAddPaths(st, paths) })
	}()
}

// cvTeamPasteFn is the textarea's onPaste: image files, else a bitmap on
// the clipboard; text pastes as usual. Made once.
func (a *App) cvTeamPasteFn(st *cvTeamState) func(string) bool {
	if st.img.paste == nil {
		st.img.paste = func(text string) bool {
			if st.channelID() == "" {
				return false
			}
			d := st.img.svc.ReadClipboardData(transfer.FileList, transfer.URIList, transfer.PNG)
			if paths, err := d.Files(); err == nil {
				n := 0
				for _, p := range paths {
					if cvTeamIsImagePath(p) {
						n++
					}
				}
				if n > 0 {
					a.cvTeamAddPaths(st, paths)
					return true
				}
			}
			if text != "" {
				return false
			}
			b, err := d.Read(transfer.PNG)
			if err != nil || len(b) == 0 {
				return false
			}
			a.cvTeamAddFiles(st, []cvTeamFileIn{{name: "image.png", mediaType: "image/png", data: b}})
			return true
		}
	}
	return st.img.paste
}

// ---- the composer strip ----

// cvTeamStrip is `flex flex-wrap gap-2 px-4 pt-3` of size-14 thumbnails.
func (a *App) cvTeamStrip(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	if len(st.img.atts) == 0 {
		return
	}
	remove := 0
	defer func() {
		if remove != 0 {
			a.cvTeamRemoveAttachment(st, remove)
		}
	}()
	ui.Row(c.Key("tm-strip")).Wrap().Gap(6.5).Padding(9.75, 13, 0, 13).Children(func() {
		for _, at := range st.img.atts {
			tip := at.name
			if at.err != "" {
				tip = at.err
			}
			cell := ui.Box(c.Key(at.key)).Size(45.5, 45.5).Shrink(0).Tooltip(tip)
			hover := cell.Hovered()
			cell.Children(func() {
				edge := p.Border.Alpha(0.6)
				if at.err != "" {
					edge = p.Destructive
				}
				thumb := ui.Box(c).Size(45.5, 45.5).Radius(8.125).Border(1, edge).Clip()
				if at.uploaded == nil {
					thumb.Opacity(0.5)
				}
				thumb.Children(func() {
					if at.thumb != nil {
						ui.Image(c, at.thumb).Size(43.5, 43.5).Fit(ui.Cover)
					}
				})
				if at.uploaded == nil && at.err == "" {
					ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().Justify(ui.Center).AlignItems(ui.Center).
						Children(func() { cvLoadingOrb(c, p, 16).Label(i18n.T("team.composer.uploading", "")) })
				}
				rm := ui.ButtonBase(c.Key("rm")).Label(at.label).Absolute().Right(-4.875).Top(-4.875).Size(16.25, 16.25).
					Radius(8.125).Border(1, p.Border).Background(p.Background).
					Justify(ui.Center).AlignItems(ui.Center)
				op := fadeValue(rm, "op", cvTeamB2f(hover || rm.Focused()), hoverDuration)
				rm.Opacity(op)
				fg := p.MutedForeground
				if rm.Hovered() {
					fg = p.Foreground
				}
				fg = fadeColor(rm, fgKey{}, fg, hoverDuration)
				rm.Children(func() { ui.Icon(c, cvtiX).Size(8.9375, 8.9375).TextColor(fg) })
				if rm.Clicked() {
					remove = at.id
				}
			})
		}
	})
}

// ---- posted images ----

type cvTeamPart struct{ i int }

// cvTeamMessageImages is MessageImages: mt-1 flex flex-wrap gap-2 of
// contained images at most 288 tall and min(100%, 420px) wide.
func (a *App) cvTeamMessageImages(c *ui.Context, p *theme.Palette, st *cvTeamState, m *api.CVTeamMessage, colW float32) {
	maxW := float32(420) // 420px, not rem: literal px stay 1:1
	if colW > 0 && colW < maxW {
		maxW = colW
	}
	ui.Row(c.Key("imgs")).Wrap().Gap(6.5).Margin(3.25, 0, 0, 0).Children(func() {
		n := 0
		for i := range m.Parts {
			pt := &m.Parts[i]
			if pt.Type != "file" || pt.URL == "" || !strings.HasPrefix(pt.MediaType, "image/") {
				continue
			}
			n++
			pic := a.cvTeamPic(st, pt.URL)
			name := pt.Filename
			if name == "" {
				name = i18n.T("team.messages.imageN", "", "n", n)
			}
			b := ui.ButtonBase(c.Key(cvTeamPart{i})).Label(name).Tooltip(name).Radius(8.125).Border(1, p.Border.Alpha(0.6)).Clip().Shrink(0)
			if b.Hovered() {
				b.BorderColor(p.Foreground.Alpha(0.3))
			}
			b.Transition(colorFade(hoverDuration))
			if b.Clicked() {
				a.cvTeamOpenLightbox(st, m, n-1)
			}
			b.Children(func() {
				if pic.src == nil {
					return
				}
				w, h := ui.ImageSize(pic.src)
				if w <= 0 || h <= 0 {
					return
				}
				s := min(1, 234/h, maxW/w)
				ui.Image(c, pic.src).Size(w*s, h*s).Fit(ui.Contain)
			})
		}
	})
}

func cvTeamKeepPic(im *cvTeamImgs, cur string) func(string) bool {
	return func(k string) bool {
		if k == cur {
			return true
		}
		if im.lb.open {
			for _, li := range im.lb.imgs {
				if li.url == k {
					return true
				}
			}
		}
		return false
	}
}

// cvTeamPic returns the cache entry for a posted image, starting its fetch.
func (a *App) cvTeamPic(st *cvTeamState, u string) *cvTeamPic {
	im := &st.img
	frame := a.picFrame.Load()
	if pic := im.pics[u]; pic != nil {
		picCacheTouchAt(pic, frame)
		return pic
	}
	if im.pics == nil {
		im.pics = map[string]*cvTeamPic{}
	}
	pic := &cvTeamPic{loading: true}
	picCacheTouchAt(pic, frame)
	im.pics[u] = pic
	picCacheTrimAt(im.pics, cvTeamKeepPic(im, u), frame, picCacheMaxEntries, picCacheMaxBytes)
	client := a.client
	if client == nil {
		pic.loading = false
		pic.failed = true
		return pic
	}
	ctx := a.ctx
	holdForFetch := picNeedsDecodeSlotForFetch(u, client.Remote)
	go func() {
		b, src, err, canceled := picFetchAndDecode(
			ctx,
			holdForFetch,
			func() ([]byte, error) { return cvTeamFetch(a, client, u) },
			func(raw []byte) (ui.ImageSource, error) {
				s, derr := ui.DecodeImage(raw)
				if derr == nil {
					releaseBitmapPixels(s)
				}
				return s, derr
			},
		)
		a.update(func() {
			pic.loading = false
			if im.pics[u] != pic {
				return
			}
			if canceled {
				delete(im.pics, u)
				return
			}
			if err != nil {
				pic.failed = true
				return
			}
			pic.src, pic.data = src, b
			now := a.picFrame.Load()
			pic.doneFrame = max(now, 1)
			picCacheTouch(pic)
			picCacheTrimAt(im.pics, cvTeamKeepPic(im, u), now, picCacheMaxEntries, picCacheMaxBytes)
		})
	}()
	return pic
}

func cvTeamFetch(a *App, client *api.Client, u string) ([]byte, error) {
	if rest, ok := strings.CutPrefix(u, "data:"); ok {
		if i := strings.IndexByte(rest, ','); i >= 0 {
			if strings.HasSuffix(rest[:i], ";base64") {
				return base64.StdEncoding.DecodeString(rest[i+1:])
			}
			return []byte(rest[i+1:]), nil
		}
	}
	return client.CVTeamFetchFile(a.ctx, u)
}

// ---- the lightbox ----

func (a *App) cvTeamOpenLightbox(st *cvTeamState, m *api.CVTeamMessage, idx int) {
	lb := &st.img.lb
	lb.imgs = lb.imgs[:0]
	for _, pt := range m.Parts {
		if pt.Type == "file" && pt.URL != "" && strings.HasPrefix(pt.MediaType, "image/") {
			lb.imgs = append(lb.imgs, cvTeamLbImg{url: pt.URL, mediaType: pt.MediaType, filename: pt.Filename})
		}
	}
	if len(lb.imgs) == 0 {
		return
	}
	lb.open = true
	lb.mxEnter = true
	a.cvTeamLightboxGo(st, idx)
}

func (a *App) cvTeamLightboxGo(st *cvTeamState, idx int) {
	lb := &st.img.lb
	n := len(lb.imgs)
	lb.idx = ((idx % n) + n) % n
	lb.scale, lb.x, lb.y = 1, 0, 0
	lb.counter = strconv.Itoa(lb.idx+1) + " / " + strconv.Itoa(n)
}

// cvTeamLightbox is LightboxWindow for a channel's images, in the window:
// bg-black/95, the header (i / N; copy, download, close) and the image
// with prev / next. Drag pans; a double click zooms 2× and back.
func (a *App) cvTeamLightbox(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	lb := &st.img.lb
	if !lb.open || len(lb.imgs) == 0 {
		return
	}
	ww, wh := c.Size()
	cur := &lb.imgs[lb.idx]
	pic := a.cvTeamPic(st, cur.url)
	white := ui.RGB(255, 255, 255)
	ui.Overlay(c, func() {
		root := ui.Column(c.Key("tm-lightbox")).Absolute().Left(0).Top(0).Width(ww).Height(wh).Modal().
			Background(ui.RGBA(12, 13, 17, 0.86))
		if root.OverlayShortcut(0, ui.KeyEscape) {
			lb.open = false
		}
		if len(lb.imgs) > 1 {
			if root.OverlayShortcut(0, ui.KeyLeft) {
				a.cvTeamLightboxGo(st, lb.idx-1)
			}
			if root.OverlayShortcut(0, ui.KeyRight) {
				a.cvTeamLightboxGo(st, lb.idx+1)
			}
		}
		if root.OverlayShortcut(0, ui.KeyEqual) || root.OverlayShortcut(ui.Cmd, ui.KeyEqual) {
			lb.scale = min(lb.scale*1.25, 5)
		}
		if root.OverlayShortcut(0, ui.KeyMinus) || root.OverlayShortcut(ui.Cmd, ui.KeyMinus) {
			lb.scale = max(lb.scale*0.8, 0.5)
		}
		if root.OverlayShortcut(0, ui.Key0) || root.OverlayShortcut(ui.Cmd, ui.Key0) {
			lb.scale, lb.x, lb.y = 1, 0, 0
		}
		root.Children(func() {
			ui.Row(c.Key("lb-head")).Padding(10, 16).Background(ui.RGBA(0, 0, 0, 0.24)).
				BorderWidth(0, 0, 1, 0).BorderColor(white.Alpha(0.06)).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
					if fn := strings.TrimSpace(cur.filename); fn != "" {
						ui.Text(c, filepath.Base(fn)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(white.Alpha(0.92)).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
					}
					ui.Text(c, lb.counter).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(white.Alpha(0.55)).NoWrap().Shrink(0)
				})
				ui.Spacer(c)
				ui.Row(c).Gap(6.5).AlignItems(ui.Center).Shrink(0).Children(func() {
					icon := luCopy
					if lb.copied {
						icon = cvtiCheck
					}
					if cvTeamLbButton(c.Key("lb-copy"), "Copy", icon, 29.25, 13) && pic.data != nil {
						a.cvTeamLightboxCopy(st, pic.data)
					}
					if cvTeamLbButton(c.Key("lb-dl"), "Download", cvtiDownload, 29.25, 13) && pic.data != nil {
						a.cvTeamLightboxDownload(cur, pic.data)
					}
					if cvTeamLbButton(c.Key("lb-close"), i18n.T("chat.splitPane.close", ""), cvtiX, 29.25, 13) {
						lb.open = false
					}
				})
			})
			area := ui.Box(c.Key("lb-area")).Grow(1).MinHeight(0).Padding(13).Justify(ui.Center).AlignItems(ui.Center).Clip()
			ab := area.LayoutBounds()
			mxLbEnter(c, root, area, lb, ab)
			area.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputScroll && ev.DY != 0 {
					k := float32(1.1)
					if ev.DY > 0 {
						k = 0.9
					}
					lb.scale = min(max(lb.scale*k, 0.5), 5)
					return true
				}
				return false
			})
			dx, dy, pressed := area.Dragged()
			if pressed {
				if !lb.panning {
					lb.panMoved = false
				}
				lb.panning = true
				lb.x += dx
				lb.y += dy
				if dx != 0 || dy != 0 {
					lb.panMoved = true
				}
			} else {
				lb.panning = false
			}
			px, py, over := area.PointerPosition()
			if area.Clicked() && !lb.panMoved && over && (lb.imgW <= 0 || lb.imgH <= 0 || px < ab.W/2+lb.x-lb.imgW*lb.scale/2 || px > ab.W/2+lb.x+lb.imgW*lb.scale/2 || py < ab.H/2+lb.y-lb.imgH*lb.scale/2 || py > ab.H/2+lb.y+lb.imgH*lb.scale/2) {
				lb.open = false
			}
			if area.DoubleClicked() {
				if lb.scale > 1 {
					lb.scale, lb.x, lb.y = 1, 0, 0
				} else {
					lb.scale = 2
				}
			}
			lb.imgW, lb.imgH = 0, 0
			area.Children(func() {
				switch {
				case pic.failed:
					ui.Text(c, i18n.T("errors.imageFailed", "Failed to load image")).FontSize(textSm).LineHeight(lhSm).TextColor(white.Alpha(0.6))
				case pic.src == nil:
					g5Spinner(c, 26, white)
				default:
					w, h := ui.ImageSize(pic.src)
					maxW, maxH := ab.W-26-97.5, ab.H-26
					if w > 0 && h > 0 && maxW > 0 && maxH > 0 {
						s := min(1, maxW/w, maxH/h)
						lb.imgW, lb.imgH = w*s, h*s
						img := ui.Image(c, pic.src).Size(w*s, h*s).Fit(ui.Contain).Radius(10).TransformOrigin(0.5, 0.5)
						if lb.scale <= 1.01 {
							img.Shadow(0, 12, 36, 0, ui.RGBA(0, 0, 0, 0.45))
						}
						cur := ui.CursorGrab
						if lb.panning {
							cur = ui.CursorGrabbing
						}
						img.Cursor(cur)
						sc, x, y := lb.scale, lb.x, lb.y
						if sc == 1 && !lb.panning {
							sc = img.AnimateWith("sc", sc, 200*time.Millisecond, ui.CubicBezier(0, 0, .58, 1))
							x = img.AnimateWith("x", x, 200*time.Millisecond, ui.CubicBezier(0, 0, .58, 1))
							y = img.AnimateWith("y", y, 200*time.Millisecond, ui.CubicBezier(0, 0, .58, 1))
						} else {
							sc = img.AnimateWith("sc", sc, 0, ui.Linear)
							x = img.AnimateWith("x", x, 0, ui.Linear)
							y = img.AnimateWith("y", y, 0, ui.Linear)
						}
						if sc != 1 || x != 0 || y != 0 {
							img.Translate(x, y).Scale(sc, sc)
						}
					}
				}
				if len(lb.imgs) > 1 {
					ui.Box(c).Absolute().Left(16).Top(0).Bottom(0).Justify(ui.Center).Children(func() {
						if gwLbNavCircle(c.Key("lb-prev"), "Previous", luChevronLeft) {
							a.cvTeamLightboxGo(st, lb.idx-1)
						}
					})
					ui.Box(c).Absolute().Right(16).Top(0).Bottom(0).Justify(ui.Center).Children(func() {
						if gwLbNavCircle(c.Key("lb-next"), "Next", cvtiChevronRight) {
							a.cvTeamLightboxGo(st, lb.idx+1)
						}
					})
				}
			})
			ui.Column(c.Key("lb-foot")).Padding(4, 16, 12, 16).Gap(6).AlignItems(ui.Center).Shrink(0).FillWidth().Children(func() {
				if len(lb.imgs) > 1 {
					ui.ScrollHorizontal(c.Key("lb-pills-scroll")).Scrollbars(false).MaxWidthPercent(92).Shrink(0).Children(func() {
						ui.Row(c.Key("lb-pills")).Padding(3, 4).Gap(2).Radius(999).AlignItems(ui.Center).
							Background(white.Alpha(0.07)).Border(1, white.Alpha(0.11)).Children(func() {
							for i := range lb.imgs {
								active := i == lb.idx
								name := strings.TrimSpace(lb.imgs[i].filename)
								if name != "" {
									name = filepath.Base(name)
								} else {
									name = "#" + strconv.Itoa(i+1)
								}
								pill := ui.ButtonBase(c.Key("lb-pill-"+strconv.Itoa(i))).Height(22).Padding(0, 10).Radius(999).
									MaxWidth(170).AlignItems(ui.Center).Justify(ui.Center).Label(name).Shrink(0)
								fg := white.Alpha(0.55)
								switch {
								case active:
									pill.Background(white.Alpha(0.18))
									fg = white
								case pill.Hovered():
									pill.Background(white.Alpha(0.09))
									fg = white.Alpha(0.88)
								}
								pill.Transition(colorFade(hoverDuration))
								if pill.Clicked() && !active {
									a.cvTeamLightboxGo(st, i)
								}
								if active {
									pill.ScrollIntoView()
								}
								pill.Children(func() {
									t := ui.Text(c, name).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine().Ellipsis("…")
									if active {
										t.FontWeight(500)
									}
								})
							}
						})
					})
				}
				hint := i18n.T("lightbox.hintSingle", "Scroll to zoom · Esc to close")
				if len(lb.imgs) > 1 {
					hint = i18n.T("lightbox.hintMulti", "← → to browse · Scroll to zoom · Esc to close")
				}
				ui.Text(c, hint).FontSize(11).LineHeight(1.3).TextColor(white.Alpha(0.42))
			})
		})
		a.mxLbToaster(c, p) // mx_lightbox.go: toasts show above the lightbox
	})
}

// cvTeamLbButton is Button size="icon" variant="ghost" text-white/70
// hover:text-white hover:bg-white/10.
func cvTeamLbButton(c *ui.Context, label string, icon *ui.SVG, size, iconPx float32) bool {
	b := ui.ButtonBase(c).Size(size, size).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Shrink(0)
	white := ui.RGB(255, 255, 255)
	fg := white.Alpha(0.7)
	if b.Hovered() {
		fg = white
		b.Background(white.Alpha(0.1))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() { ui.Icon(c, icon).Size(iconPx, iconPx).TextColor(fg) })
	return b.Clicked()
}

// cvTeamLightboxCopy is copyImageFromUrlToClipboard: the image as a PNG,
// then a check for 1.5s.
func (a *App) cvTeamLightboxCopy(st *cvTeamState, data []byte) {
	lb := &st.img.lb
	svc := st.img.svc
	go func() {
		b := data
		if !bytes.HasPrefix(b, []byte("\x89PNG")) {
			img, _, err := ui.DecodeUpright(data)
			if err != nil {
				a.update(func() { a.mxLbFailed(true) })
				return
			}
			var out bytes.Buffer
			if png.Encode(&out, img) != nil {
				a.update(func() { a.mxLbFailed(true) })
				return
			}
			b = out.Bytes()
		}
		a.update(func() {
			svc.WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, b))))
			lb.copied = true
			lb.copyGen++
			gen := lb.copyGen
			time.AfterFunc(1500*time.Millisecond, func() {
				a.update(func() {
					if lb.copyGen == gen {
						lb.copied = false
					}
				})
			})
		})
	}()
}

// cvTeamLightboxDownload saves the image under its name, or image-<ms>.<ext>.
func (a *App) cvTeamLightboxDownload(img *cvTeamLbImg, data []byte) {
	name := img.filename
	if name == "" {
		ext := "png"
		if _, sub, ok := strings.Cut(http.DetectContentType(data), "/"); ok {
			ext, _, _ = strings.Cut(sub, "+")
		}
		name = "image-" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "." + ext
	}
	win := a.win
	go func() {
		dir, _ := os.UserHomeDir()
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, DefaultPath: filepath.Join(dir, "Downloads", name)})
		if err != nil || path == "" {
			return
		}
		if os.WriteFile(path, data, 0o644) != nil {
			a.update(func() { a.mxLbFailed(false) })
		}
	}()
}
