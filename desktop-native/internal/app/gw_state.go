package app

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/image/draw"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Secondary windows, part B: the Gallery and the Lightbox (with its
// annotate-to-edit mode), and the web sign-in / debug windows. Their state
// lives beside the App, keyed by it, so the App struct needs no new
// fields; everything here runs on the main thread.

type gwState struct {
	gal gwGal
	lb  gwLb
	// full is the lightbox's pictures by URL, kept for the image shown and
	// its neighbours; thumbs the gallery's, scaled down, at most
	// gwThumbCap of them.
	full     map[string]*gwPic
	thumbs   map[string]*gwPic
	thumbLRU []string
	// thumbSem holds a slot per thumbnail being fetched and decoded: a
	// fling through the Gallery queued a decode for every card it passed,
	// all at once, so the backlog (and the lag) grew the further it went.
	thumbSem chan struct{}
	// aspects is each gallery image's height over width once its picture
	// told it (by image id), kept after its thumbnail leaves the cache: a
	// tile laid out again as a square shifted everything below it.
	aspects map[string]float32
	// urls resolves gallery ids without a URL (fetchImageUrl): "" while
	// asked, gwNoURL when the server has none.
	urls map[string]string
	// extra are other windows of this area that read App state.
	extra map[*mygo.Window]bool
}

const (
	gwNoURL    = "\x00"
	gwThumbCap = 160
	gwThumbPx  = 480 // a column (≈220 DIPs) at 2x
	gwPageSize = 30
)

// gwPic is one picture on its way: src once decoded, data the bytes for
// copy / save / annotate.
type gwPic struct {
	src    ui.ImageSource
	play   *ui.VideoPlayer // src playing, for a GIF that moves; only gwFull's
	data   []byte
	w, h   float32
	failed bool
	// want is when a frame last drew it (UnixNano): a gallery tile still
	// queued once it has scrolled away is dropped, not decoded.
	want atomic.Int64
}

// gwThumbStale is how long a queued gallery tile may go undrawn before
// its decode is skipped (the placeholder pulses, so a tile in view is
// drawn every frame).
const gwThumbStale = 300 * time.Millisecond

var gwStates = map[*App]*gwState{}

func (a *App) gw() *gwState {
	s := gwStates[a]
	if s == nil {
		s = &gwState{full: map[string]*gwPic{}, thumbs: map[string]*gwPic{}, urls: map[string]string{}, extra: map[*mygo.Window]bool{}, aspects: map[string]float32{},
			thumbSem: make(chan struct{}, max(2, min(4, runtime.NumCPU()/2)))}
		gwStates[a] = s
	}
	return s
}

func init() {
	palHooks["open-gallery"] = func(a *App) { a.gwOpenGallery() }
}

// gwInvalidate redraws the area's windows after App state changed
// (App.update).
func (a *App) gwInvalidate() {
	s := gwStates[a]
	if s == nil {
		return
	}
	if s.gal.win != nil {
		s.gal.win.Invalidate()
	}
	if s.lb.win != nil {
		s.lb.win.Invalidate()
	}
	for w := range s.extra {
		w.Invalidate()
	}
}

// gwTrack has App.update redraw w too until it closes.
func (a *App) gwTrack(w *mygo.Window) {
	s := a.gw()
	s.extra[w] = true
	w.OnClosed(func() { a.update(func() { delete(s.extra, w) }) })
}

func gwMac() bool { return runtime.GOOS == "darwin" }

// gwImageURL is the image's URL, asking the server for it by id when the
// gallery index has none. "" while unknown or missing.
func (a *App) gwImageURL(img *api.GwImage) string {
	if img.URL != "" {
		return img.URL
	}
	s := a.gw()
	if u, ok := s.urls[img.ID]; ok {
		if u == gwNoURL {
			return ""
		}
		return u
	}
	s.urls[img.ID] = ""
	client := a.client
	if client == nil {
		s.urls[img.ID] = gwNoURL
		return ""
	}
	id := img.ID
	go func() {
		u, err := client.GwGalleryImageURL(a.ctx, id)
		a.update(func() {
			if err != nil || u == "" {
				s.urls[id] = gwNoURL
			} else {
				s.urls[id] = u
			}
		})
	}()
	return ""
}

// gwURLMissing reports whether the server said the image has no URL.
func (a *App) gwURLMissing(img *api.GwImage) bool {
	return img.URL == "" && a.gw().urls[img.ID] == gwNoURL
}

func gwFetchBytes(a *App, client *api.Client, u string) ([]byte, error) {
	if strings.HasPrefix(u, "data:") && strings.Contains(u, ",") {
		return cvTeamFetch(a, client, u)
	}
	b, _, err := client.GwFetch(a.ctx, u)
	return b, err
}

// gwImageClient resolves the originating pane before the fetch leaves the UI
// thread. A client-only window has no local client, even with a live pane.
func (a *App) gwImageClient(u string) *api.Client {
	if key := hdcLbChats[u]; key != "" {
		if ps := a.hdcSt().panes[key]; ps != nil && ps.sel != nil && ps.sel.Remote {
			b := ps.sel.Backend
			if b == nil {
				return nil
			}
			c := api.NewClient(b.Base)
			c.Remote = true
			if b.HTTP != nil {
				c.HTTP = b.HTTP
			}
			return c
		}
	}
	if a.client == nil {
		return a.rcFront().client
	}
	return a.client
}

// gwFull is the picture at u at its own size.
func (a *App) gwFull(u string) *gwPic {
	s := a.gw()
	if pic := s.full[u]; pic != nil {
		return pic
	}
	pic := &gwPic{}
	s.full[u] = pic
	client := a.gwImageClient(u)
	go func() {
		b, err := gwFetchBytes(a, client, u)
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
			if err != nil {
				pic.failed = true
				return
			}
			pic.src, pic.play, pic.data = src, play, b
			pic.w, pic.h = ui.ImageSize(src)
		})
	}()
	return pic
}

// gwKeepFull drops the full pictures but those at keep.
func (a *App) gwKeepFull(keep ...string) {
	s := a.gw()
	for u := range s.full {
		hold := false
		for _, k := range keep {
			if k == u {
				hold = true
				break
			}
		}
		if !hold {
			delete(s.full, u)
		}
	}
}

// gwThumb is a gallery tile: the picture at u scaled to gwThumbPx wide at
// most, skipped while it waits if it scrolls out of view.
func (a *App) gwThumb(u string) *gwPic { return a.gwThumbLoad(u, gwThumbPx, 0, true) }

// gwThumbFit is the picture at u scaled down to fit maxW x maxH pixels
// (0 = no bound on that side). Each size is its own cache entry: a chat
// picture drawn 260 DIPs tall needs far more pixels than a gallery tile.
func (a *App) gwThumbFit(u string, maxW, maxH int) *gwPic { return a.gwThumbLoad(u, maxW, maxH, false) }

func (a *App) gwThumbLoad(u string, maxW, maxH int, lazy bool) *gwPic {
	key := u
	if maxW != gwThumbPx || maxH != 0 {
		key = fmt.Sprintf("%s#%dx%d", u, maxW, maxH)
	}
	s := a.gw()
	now := time.Now().UnixNano()
	if pic := s.thumbs[key]; pic != nil {
		pic.want.Store(now)
		return pic
	}
	if a.client == nil { // m2: not connected yet: loading, asked again once connected (no cached failure)
		return &gwPic{}
	}
	pic := &gwPic{}
	pic.want.Store(now)
	s.thumbs[key] = pic
	s.thumbLRU = append(s.thumbLRU, key)
	if len(s.thumbLRU) > gwThumbCap {
		drop := s.thumbLRU[0]
		s.thumbLRU = s.thumbLRU[1:]
		delete(s.thumbs, drop)
	}
	client := a.client
	if client == nil {
		pic.failed = true
		return pic
	}
	sem := s.thumbSem
	go func() {
		sem <- struct{}{}
		if lazy && time.Since(time.Unix(0, pic.want.Load())) > gwThumbStale {
			<-sem
			// Scrolled away while it waited: forget it, so a frame that
			// shows it again asks anew.
			a.update(func() { s.dropThumb(key, pic) })
			return
		}
		b, err := gwFetchBytes(a, client, u)
		var src ui.ImageSource
		var w, h float32
		if err == nil {
			src, w, h, err = gwShrink(b, maxW, maxH)
		}
		<-sem
		a.update(func() {
			if err != nil {
				pic.failed = true
				return
			}
			pic.src, pic.w, pic.h = src, w, h
		})
	}()
	return pic
}

// dropThumb forgets a tile that never loaded.
func (s *gwState) dropThumb(key string, pic *gwPic) {
	if s.thumbs[key] != pic {
		return
	}
	delete(s.thumbs, key)
	for i, k := range s.thumbLRU {
		if k == key {
			s.thumbLRU = append(s.thumbLRU[:i:i], s.thumbLRU[i+1:]...)
			break
		}
	}
}

// gwShrink decodes b and scales it down to fit maxW x maxH pixels (0 = no
// bound); w, h are the natural size. BiLinear, not ApproxBiLinear: the
// approximate one samples single pixels, so a big screenshot shrunk several
// times over came out jagged and smeared. SVGs keep their vectors. A bitmap keeps only its encoded
// bytes on the CPU (ui.Bitmap.ReleasePixels), the GPU its texture: the
// gallery's 160 decoded thumbnails held some 50 MB of the heap otherwise.
func gwShrink(b []byte, maxW, maxH int) (ui.ImageSource, float32, float32, error) {
	img, _, err := ui.DecodeUpright(b)
	if err != nil {
		src, err2 := ui.DecodeImage(b)
		if err2 != nil {
			return nil, 0, 0, err
		}
		releaseBitmapPixels(src)
		w, h := ui.ImageSize(src)
		return src, w, h, nil
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	f := 1.0
	if maxW > 0 && w > maxW {
		f = float64(maxW) / float64(w)
	}
	if maxH > 0 && h > maxH {
		f = min(f, float64(maxH)/float64(h))
	}
	if f < 1 {
		nw, nh := max(1, int(float64(w)*f+.5)), max(1, int(float64(h)*f+.5))
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.BiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
		var buf bytes.Buffer
		if dst.Opaque() {
			err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90})
		} else {
			err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, dst)
		}
		if err != nil {
			return ui.NewBitmap(dst), float32(w), float32(h), nil
		}
		b = buf.Bytes()
	}
	bm, err := ui.DecodeBitmap(b)
	if err != nil {
		return nil, 0, 0, err
	}
	bm.ReleasePixelsOnUpload() // not shown anywhere yet: no other goroutine draws it
	return bm, float32(w), float32(h), nil
}

// gwWindowOpts is the shell of the area's windows: a hidden title bar
// with the window buttons hidden on macOS (trafficLightPosition -100,-100),
// the page drawing its own close.
func gwWindowOpts(title string, w, h, minW, minH int, bg string, content func(c *ui.Context)) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: title, Width: w, Height: h, MinWidth: minW, MinHeight: minH,
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true,
		BackgroundColor:   bg,
		Content:           ui.View(content),
	}
}
