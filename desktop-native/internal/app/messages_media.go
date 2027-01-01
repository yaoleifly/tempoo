package app

// Images in messages: attachment images (MemoizedImageFilePart), markdown
// images (response.tsx's LocalImage), the image context menu (Copy image,
// Open image, Save image, Add to references) and the lightbox they open
// in, which is the channel lightbox's (cvTeamLightbox) over a state of our
// own. Other attachments are ChatMessageContent's file cards.

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgMedia is the images' state: each fetched once per address, and the
// lightbox.
type msgMedia struct {
	pics map[string]*cvTeamPic
	lb   cvTeamState // its img (lb, pics, svc) drives cvTeamLightbox

	lbLaid             bool // the open lightbox has drawn a frame
	picsOver           bool // last trim left pinned entries above the cache budget
	picsPendingRelease bool // at least one large bitmap awaits dormant pixel release
}

var msgSchemeRe = lazyre.New(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)

// msgLocalImage reports a reference LocalImage reads from disk: file://,
// an absolute path, a Windows drive path or a workspace-relative path.
func msgLocalImage(src string) bool {
	switch {
	case strings.HasPrefix(src, "file://"):
		return true
	case strings.HasPrefix(src, "//"):
		return false
	case strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "/api/"):
		return true
	case len(src) > 2 && src[1] == ':' && (src[2] == '/' || src[2] == '\\'):
		return true
	case strings.HasPrefix(src, "#") || msgSchemeRe.MatchString(src):
		return false
	}
	return !strings.HasPrefix(src, "/api/")
}

// msgFetchImage reads an image's bytes: a data: URL, a server route, a
// web address, or a file on disk (relative ones in the workspace ws).
func msgFetchImage(ctx context.Context, client *api.Client, u, ws string) ([]byte, error) {
	if rest, ok := strings.CutPrefix(u, "data:"); ok {
		i := strings.IndexByte(rest, ',')
		if i < 0 {
			return nil, os.ErrInvalid
		}
		if strings.HasSuffix(rest[:i], ";base64") {
			return base64.StdEncoding.DecodeString(rest[i+1:])
		}
		s, err := url.PathUnescape(rest[i+1:])
		return []byte(s), err
	}
	if msgLocalImage(u) {
		path := u
		if rest, ok := strings.CutPrefix(path, "file://"); ok {
			path = rest
			if len(path) > 3 && path[0] == '/' && path[2] == ':' {
				path = path[1:]
			}
			if p, err := url.PathUnescape(path); err == nil {
				path = p
			}
		}
		if client != nil && (client.Remote || webBuild) { // the chat's computer reads it (rc_files.go)
			if !rcIsAbs(path) {
				if ws == "" {
					return nil, os.ErrNotExist
				}
				path = rcJoin(ws, path)
			}
			return client.ArtFetchBytes(ctx, rcAbsURL(client, path), 64<<20)
		}
		if !filepath.IsAbs(path) && !(len(path) > 2 && path[1] == ':') {
			if ws == "" {
				return nil, os.ErrNotExist
			}
			path = filepath.Join(ws, filepath.FromSlash(path))
		}
		return os.ReadFile(path)
	}
	if client == nil {
		return nil, os.ErrNotExist
	}
	if strings.HasPrefix(u, "/") {
		u = client.Base + u
	}
	return client.ArtFetchBytes(ctx, u, 64<<20)
}

func msgKeepPic(m *msgMedia, cur string) func(string) bool {
	return func(k string) bool {
		if k == cur {
			return true
		}
		if m.lb.img.lb.open {
			for _, li := range m.lb.img.lb.imgs {
				if li.url == k {
					return true
				}
			}
		}
		return false
	}
}

// msgTrimIdlePics reclaims deferred message-image cache entries once they leave
// the active frame and drops un-uploaded CPU RGBA pixels on large off-screen
// bitmaps so a single huge message row does not hold unbounded RGBA buffers.
func (a *App) msgTrimIdlePics() {
	m := &a.msgUI.media
	if len(m.pics) == 0 {
		m.picsOver = false
		m.picsPendingRelease = false
		return
	}
	if !m.picsOver && !m.picsPendingRelease {
		return
	}
	frame := a.picFrame.Load()
	if m.picsOver {
		m.picsOver = picCacheTrimAt(m.pics, msgKeepPic(m, ""), frame, picCacheMaxEntries, picCacheMaxBytes)
	}
	if m.picsPendingRelease {
		if m.picsOver || len(m.pics) > 4 {
			m.picsPendingRelease = picCacheReleaseDormantPixels(m.pics, frame)
		} else {
			m.picsPendingRelease = false
		}
	}
}

// msgPic returns the cache entry for an image, starting its fetch.
func (a *App) msgPic(u string) *cvTeamPic {
	m := &a.msgState().media
	frame := a.picFrame.Load()
	if pic := m.pics[u]; pic != nil {
		picCacheTouchAt(pic, frame)
		return pic
	}
	if m.pics == nil {
		m.pics = map[string]*cvTeamPic{}
	}
	pic := &cvTeamPic{loading: true}
	picCacheTouchAt(pic, frame)
	m.pics[u] = pic
	if picCacheTrimAt(m.pics, msgKeepPic(m, u), frame, picCacheMaxEntries, picCacheMaxBytes) {
		m.picsOver = true
	}
	ws := ""
	if w := a.cvThreadWorkspace(); w != nil {
		ws = w.Path
	}
	client, ctx := a.client, a.ctx
	holdForFetch := picNeedsDecodeSlotForFetch(u, client != nil && client.Remote)
	go func() {
		b, src, err, canceled := picFetchAndDecode(
			ctx,
			holdForFetch,
			func() ([]byte, error) { return msgFetchImage(ctx, client, u, ws) },
			msgDecodeSafe, // a panic here, off the UI thread, would quit the app
		)
		a.update(func() {
			pic.loading = false
			defer a.z5PicDone(u, pic) // z5_picwait.go
			if m.pics[u] != pic {
				return
			}
			if canceled {
				delete(m.pics, u)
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
			m.picsOver = picCacheTrimAt(m.pics, msgKeepPic(m, u), now, picCacheMaxEntries, picCacheMaxBytes)
			if picIsLargeBitmap(src) && m.pics[u] == pic {
				m.picsPendingRelease = true
			}
		})
	}()
	return pic
}

// msgImageName is the file name an image saves and copies as.
func msgImageName(u, filename string) string {
	if filename != "" {
		return filename
	}
	if strings.HasPrefix(u, "data:") {
		return ""
	}
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	return u[strings.LastIndexAny(u, "/\\")+1:]
}

// msgImage is one image of a message, at most maxH tall (0: as tall as
// it is): a muted 200×150 box while it loads, then the picture, which a
// click opens in the lightbox and a right click offers the image menu.
//
// in is the row of images it is one of, when there are several: the
// lightbox then opens on it with the others beside it, so the arrow keys
// step through them (T3Code #36321).
func (a *App) msgImage(c *ui.Context, p *theme.Palette, ts *threadState, u, filename string, maxH, radius float32, border bool, in ...msgImgSet) {
	a.msgImageFit(c, p, ts, u, filename, 0, maxH, radius, border, in...)
}

// msgUserImgMaxW and msgUserImgMaxH bound an image the user pasted, dropped
// or picked into their own message: a thumbnail, as ChatGPT and Claude
// show one, since a Retina screenshot at its pixel size filled the chat
// column (Lifesign). A click still opens it whole in the lightbox.
const (
	msgUserImgMaxW = 360
	msgUserImgMaxH = 280
)

// msgImageFit is msgImage within maxW as well (0 for no bound).
func (a *App) msgImageFit(c *ui.Context, p *theme.Palette, ts *threadState, u, filename string, maxW, maxH, radius float32, border bool, in ...msgImgSet) *cvTeamPic {
	pic := a.msgPic(u)
	switch {
	case pic.failed:
		ui.Row(c).Padding(3.25, 6.5).Radius(radiusMd).Background(p.Destructive.Alpha(.1)).Children(func() {
			ui.Text(c, i18n.T("errors.mediaFailed", "Failed to load: {{url}}", "url", u)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).MaxLines(1)
		})
		return pic
	case pic.src == nil:
		ui.Box(c).Size(200, 150).Radius(radiusMd).Background(p.Muted).Label("Loading image...")
		return pic
	}
	w, h := ui.ImageSize(pic.src)
	if w <= 0 || h <= 0 {
		return pic
	}
	if maxW > 0 && w > maxW {
		w, h = maxW, h*maxW/w
	}
	w, h, sliver := msgImgBox(w, h, maxH)
	img := ui.Image(c, pic.src).Width(w).AspectRatio(w / h).MaxWidthPercent(100).Radius(radius).Label("Image").Cursor(ui.CursorPointer)
	if sliver {
		img.Fit(ui.Contain).Background(p.Muted) // ux_imgsliver.go
	}
	if border {
		img.Border(1, p.Border)
	}
	op := float32(1)
	if img.Hovered() {
		op = .9
	}
	img.Opacity(img.AnimateWith("op", op, 150*time.Millisecond, ui.CubicBezier(.4, 0, .2, 1)))
	name := msgImageName(u, filename)
	threadID := ""
	if ts != nil {
		threadID = ts.id
	}
	set := msgImgSet{}
	if len(in) > 0 {
		set = in[0]
	}
	if img.Clicked() {
		a.msgLightboxSet(c, set, u, name, threadID, false)
	}
	img.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("chat.imageMenu.copyImage", "Copy Image")).Chosen() && pic.data != nil {
			lb := &a.msgState().media.lb
			lb.img.svc = c.Services()
			a.cvTeamLightboxCopy(lb, pic.data)
		}
		if m.Item(i18n.T("chat.imageMenu.openImage", "Open Image")).Chosen() {
			a.msgLightboxSet(c, set, u, name, threadID, false)
		}
		if m.Item(i18n.T("chat.imageMenu.saveImage", "Save Image")).Chosen() && pic.data != nil {
			a.cvTeamLightboxDownload(&cvTeamLbImg{url: u, filename: name}, pic.data)
		}
		if m.Item(i18n.T("references.scratch.addImage", "Add to References")).Chosen() {
			a.msgScratchImage(u, name, threadID)
		}
	})
	return pic
}

// msgScratchImage is the menu's 「加入参考」: the server keeps its own
// copy for 30 minutes.
func (a *App) msgScratchImage(u, name, threadID string) {
	a.mxAddScratch("image", name, api.PjScratchPayload{URL: u, Filename: name}, threadID)
}

// msgOpenLightboxWindow opens the Lightbox window (LightboxWindow.tsx) on
// one image, straight in Annotate & Edit when annotate is set, and reports
// whether it did. The window lives elsewhere (gw_lightbox.go's
// gwOpenLightbox / gwOpenLightboxAnnotate); until it is wired, the image
// opens in the in-window lightbox below.
var msgOpenLightboxWindow func(a *App, imgs []api.GwImage, index int, annotate bool) bool

// msgImgSet is a row of images and which of them this one is.
type msgImgSet struct {
	imgs []api.GwImage
	idx  int
}

// msgFileImgSet is the set of a message's image parts that part idx is
// one of.
func (a *App) msgFileImgSet(ts *threadState, m *api.Message, idx int) msgImgSet {
	tid := ""
	if ts != nil {
		tid = ts.id
	}
	var imgs []api.GwImage
	at := -1
	for k := range m.Message.Parts {
		pt := &m.Message.Parts[k]
		if pt.Type != "file" || !strings.Contains(pt.MediaType, "image") || pt.URL == "" {
			continue
		}
		u, name, draw := a.msgShown(m.Message.Parts, k) // msg_joined.go
		if !draw {
			continue
		}
		if k == idx {
			at = len(imgs)
		}
		imgs = append(imgs, api.GwImage{ID: u, URL: u, Filename: msgImageName(u, name), MediaType: pt.MediaType, ThreadID: tid, MessageID: m.ID})
	}
	if len(imgs) < 2 || at < 0 {
		return msgImgSet{}
	}
	return msgImgSet{imgs: imgs, idx: at}
}

// msgImgSetOf is the set for image i of urls, nil when it stands alone.
func msgImgSetOf(urls []string, i int, threadID string) msgImgSet {
	if len(urls) < 2 {
		return msgImgSet{}
	}
	imgs := make([]api.GwImage, len(urls))
	for k, u := range urls {
		imgs[k] = api.GwImage{ID: u, URL: u, Filename: msgImageName(u, ""), ThreadID: threadID}
	}
	return msgImgSet{imgs: imgs, idx: i}
}

// msgLightboxSet opens the lightbox on set when the image has siblings,
// else on it alone.
func (a *App) msgLightboxSet(c *ui.Context, set msgImgSet, u, name, threadID string, annotate bool) {
	if len(set.imgs) < 2 || set.idx < 0 || set.idx >= len(set.imgs) {
		a.msgLightbox(c, u, name, threadID, annotate)
		return
	}
	if msgOpenLightboxWindow != nil && msgOpenLightboxWindow(a, set.imgs, set.idx, annotate) {
		return
	}
	a.msgOpenLightboxImgs(c, set.imgs, set.idx)
}

// msgLightbox is openImageInLightbox: the Lightbox window, else the
// in-window lightbox.
func (a *App) msgLightbox(c *ui.Context, u, name, threadID string, annotate bool) {
	if msgOpenLightboxWindow != nil && msgOpenLightboxWindow(a, []api.GwImage{{ID: u, URL: u, Filename: name, ThreadID: threadID}}, 0, annotate) {
		return
	}
	a.msgOpenLightbox(c, u, name)
}

// msgOpenLightbox opens one image in the lightbox, as openImageInLightbox
// opens the LightboxWindow with it alone.
func (a *App) msgOpenLightbox(c *ui.Context, u, name string) {
	a.msgOpenLightboxImgs(c, []api.GwImage{{URL: u, Filename: name}}, 0)
}

// msgOpenLightboxImgs opens the in-window lightbox on imgs at idx.
func (a *App) msgOpenLightboxImgs(c *ui.Context, imgs []api.GwImage, idx int) {
	st := &a.msgState().media.lb
	st.img.pics = make(map[string]*cvTeamPic, len(imgs))
	st.img.svc = c.Services()
	st.img.lb.imgs = st.img.lb.imgs[:0]
	for _, im := range imgs {
		st.img.pics[im.URL] = a.msgPic(im.URL)
		st.img.lb.imgs = append(st.img.lb.imgs, cvTeamLbImg{url: im.URL, filename: im.Filename})
	}
	st.img.lb.open = true
	st.img.lb.mxEnter = true
	a.cvTeamLightboxGo(st, idx)
}

// msgMediaOverlay draws the lightbox while it is open: once a frame, from
// above the composer.
func (a *App) msgMediaOverlay(c *ui.Context, p *theme.Palette) {
	m := &a.msgState().media
	st := &m.lb
	if !st.img.lb.open {
		m.lbLaid = false
		if len(st.img.pics) > 0 {
			st.img.pics = nil
			st.img.lb.imgs = nil
		}
		return
	}
	a.cvTeamLightbox(c, p, st)
	// The picture sizes itself from its area's last layout, which the
	// first frame has not had: draw one more.
	if !m.lbLaid {
		m.lbLaid = true
		c.After(time.Millisecond)
	}
}

// msgImagesOnly reports a paragraph of images and the spaces between
// them alone, which shows the images.
func msgImagesOnly(in []parser.Inline) bool {
	n := 0
	for k := 0; k < len(in); k = in[k].Next {
		switch in[k].Kind {
		case parser.Image:
			n++
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(in[k].Text) != "" {
				return false
			}
		default:
			return false
		}
	}
	return n > 0
}

// msgImageBlock builds a paragraph of markdown images as LocalImage: local
// files at most 60vh tall, remote images as large as they are, both
// rounded-md and at most as wide as the message.
func (a *App) msgImageBlock(p *theme.Palette) func(c *ui.Context, d *parser.Document, i int) bool {
	return func(c *ui.Context, d *parser.Document, i int) bool {
		b := d.Block(i)
		if b.Kind != parser.Paragraph {
			return false
		}
		in := d.Inlines(i)
		if !msgImagesOnly(in) {
			return false
		}
		_, wh := c.Size()
		ts := a.state(a.current)
		var urls []string
		for k := 0; k < len(in); k = in[k].Next {
			n := &in[k]
			if n.Kind == parser.Image && !n.Pending && n.Dest != "" && !cvIsVideo("", n.Dest) {
				urls = append(urls, n.Dest)
			}
		}
		tid := ""
		if ts != nil {
			tid = ts.id
		}
		ui.Row(c.Key("imgs:" + itoa(b.Start))).Wrap().Gap(6.5).AlignSelf(ui.Stretch).Children(func() {
			imgIdx := 0
			for k := 0; k < len(in); k = in[k].Next {
				n := &in[k]
				if n.Kind != parser.Image || n.Pending || n.Dest == "" {
					continue
				}
				maxH := float32(0)
				if msgLocalImage(n.Dest) {
					maxH = wh * .6
				}
				var set msgImgSet
				if !cvIsVideo("", n.Dest) && len(urls) > 1 {
					set = msgImgSetOf(urls, imgIdx, tid)
				}
				if !cvIsVideo("", n.Dest) {
					imgIdx++
				}
				ui.Box(c.Key(n.Dest)).MaxWidthPercent(100).Children(func() { // never wider than the column
					a.w5MdImageSet(c, p, ts, n.Dest, maxH, set) // w5_media.go
				})
			}
		})
		return true
	}
}

// msgFilePart is a message's file part, as ChatMessageContent shows it:
// an image (my-2, at most 60vh, rounded-lg, bordered), a text file's
// first 500 characters, or a file card.
func (a *App) msgFilePart(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, idx int) {
	pt := &m.Message.Parts[idx]
	key := c.Key(m.ID + ":file:" + itoa(idx))
	_, wh := c.Size()
	switch {
	case cvIsVideo(pt.MediaType, "") || cvIsVideo("", pt.Filename) || cvIsVideo("", pt.URL):
		// cv_video.go: it plays here (Discord: NIZIX).
		maxW, maxH := float32(cvVidMaxW), wh*.6
		if m.Role() == "user" {
			maxW, maxH = msgUserImgMaxW, min(maxH, msgUserImgMaxH)
		}
		ui.Box(key).Margin(chatPartGap(m), 0).AlignSelf(ui.Start).MaxWidthPercent(100).Children(func() {
			a.cvInlineVideo(c, p, m.ID+":file:"+itoa(idx), pt.URL, maxW, maxH)
		})
	case strings.Contains(pt.MediaType, "image"):
		u, name, draw := a.msgShown(m.Message.Parts, idx) // msg_joined.go
		if !draw {
			return
		}
		// relative inline-block my-2 group/img, with the Annotate & Edit
		// button that shows on hover at top-2 right-2.
		box := ui.Box(key).Margin(chatPartGap(m), 0).AlignSelf(ui.Start).MaxWidthPercent(100) // w5: inline-block, so the button sits on the image
		hov := box.Hovered()
		box.Children(func() {
			maxW, maxH := float32(0), wh*.6
			if m.Role() == "user" {
				maxW, maxH = msgUserImgMaxW, min(maxH, msgUserImgMaxH)
			}
			if a.msgImageFit(c, p, ts, u, name, maxW, maxH, radiusXl, true, a.msgFileImgSet(ts, m, idx)).src != nil {
				a.msgAnnotateButton(c, ts, u, msgImageName(u, name), hov)
			}
		})
	case strings.HasPrefix(pt.MediaType, "text/") || pt.MediaType == "application/json" && strings.HasPrefix(pt.URL, "data:"):
		content := "Error reading file content"
		if b, err := msgFetchImage(a.ctx, nil, pt.URL, ""); err == nil && strings.HasPrefix(pt.URL, "data:") {
			content = string(b)
		}
		// A pre's trailing newline opens no line.
		content = strings.TrimSuffix(content, "\n")
		if r := []rune(content); len(r) > 500 {
			content = string(r[:500]) + "..."
		}
		name := pt.Filename
		if name == "" {
			name = "text file"
		}
		ui.Column(key).Margin(chatPartGap(m), 0, 0, 0).Padding(9.75).Radius(radiusXl).Border(1, p.Border).Background(p.Muted.Alpha(.3)).
			MaxWidth(520).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Margin(0, 0, 6.5, 0).Children(func() {
				ui.Icon(c, msgFileIcon("document")).Size(13, 13)
				ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).FontWeight(500)
			})
			// pre max-h-32 overflow-y-auto: as tall as its text up to 104,
			// then it scrolls.
			pre := func() {
				ui.Text(c, content).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).Selectable()
			}
			if msgPreLines(content, 76) <= 6 {
				ui.Column(c).Radius(3.25).Background(p.Background.Alpha(.5)).Padding(6.5).Children(pre)
			} else {
				ui.Scroll(c).Height(104).Radius(3.25).Background(p.Background.Alpha(.5)).Padding(6.5).Children(pre)
			}
		})
	default:
		name := pt.Filename
		if name == "" {
			name = "Unknown file"
		}
		card := ui.Row(key).Margin(chatPartGap(m), 0, 0, 0).Padding(9.75).Gap(9.75).AlignItems(ui.Center).Radius(radiusXl).
			Border(1, p.Border).MaxWidth(312)
		bg := p.Muted.Alpha(.3)
		if w4IsGalleryAttachment(pt.URL) {
			if a.w4AttachmentCard(pt.URL, card) { // w4_open.go
				bg = p.Muted.Alpha(.6)
			}
			a.ux59DragAttachment(card, pt.URL) // ux59_dragout.go: into Finder / Explorer as the file
		}
		card.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
			ui.Box(c).Padding(6.5).Radius(3.25).Background(p.Background.Alpha(.5)).Children(func() {
				ui.Icon(c, msgFileIcon(msgFileKind(name))).Size(16.25, 16.25)
			})
			ux24CardText(c, p, name, ux24FileMeta(name, ux24DataSize(pt.URL)), true) // ux24_filecards.go
			if strings.HasPrefix(pt.URL, "data:") {
				a.fa1DataDownload(c, p, name, pt.URL) // fa1_media.go: the Download button
			}
		})
	}
}

// msgPreLines estimates the wrapped lines of a pre-wrap block cols wide.
func msgPreLines(s string, cols int) int {
	n := 0
	for _, ln := range strings.Split(s, "\n") {
		n += 1 + len([]rune(ln))/cols
	}
	return n
}

// msgAnnotateButton is the image's Annotate & Edit button: absolute
// top-2 right-2, rounded-md bg-black/60 (black/80 on hover) px-2 py-1
// text-xs white with backdrop-blur-sm, opacity 0 until the image is
// hovered (transition-opacity, 150ms).
func (a *App) msgAnnotateButton(c *ui.Context, ts *threadState, u, name string, show bool) {
	white := ui.RGB(255, 255, 255)
	b := ui.ButtonBase(c.Key("annotate")).Absolute().Top(6.5).Right(6.5).Padding(3.25, 6.5).Gap(3.25).AlignItems(ui.Center).
		Radius(radiusMd).Tooltip(i18n.T("chat.imageAnnotate.imageButtonTitle", "Annotate & Edit — draw marks and let AI edit"))
	bg := ui.RGBA(0, 0, 0, .6)
	if b.Hovered() {
		bg = ui.RGBA(0, 0, 0, .8)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	b.BackdropBlur(8) // backdrop-blur-sm
	op := float32(0)
	if show {
		op = 1
	}
	op = b.AnimateWith("op", op, 150*time.Millisecond, ui.CubicBezier(.4, 0, .2, 1))
	b.Opacity(op)
	if op == 0 {
		b.PassThrough()
	}
	if b.Clicked() && op > 0 {
		threadID := ""
		if ts != nil {
			threadID = ts.id
		}
		a.msgLightbox(c, u, name, threadID, true)
	}
	b.Children(func() {
		ui.Icon(c, msgIcWand2).Size(11.375, 11.375).TextColor(white)
		ui.Text(c, i18n.T("chat.imageAnnotate.button", "Annotate & Edit")).FontSize(textXs).LineHeight(lhXs).TextColor(white).NoWrap()
	})
}

// msgDecodeSafe is ui.DecodeImage with a decoder's panic (a corrupt or
// hostile image) turned into an error: it runs on its own goroutine,
// where a panic takes the whole app down.
func msgDecodeSafe(b []byte) (src ui.ImageSource, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("decode image (%d bytes): panic: %v\n%s", len(b), r, debug.Stack())
			src, err = nil, fmt.Errorf("decode image: %v", r)
		}
	}()
	src, err = ui.DecodeImage(b)
	if err != nil && !imgDecodable(b) { // ux_heic.go: HEIC, AVIF…
		if j, jerr := osTranscodeJPEG(b); jerr == nil {
			src, err = ui.DecodeImage(j)
		}
	}
	if err == nil {
		releaseBitmapPixels(src)
	}
	return src, err
}
