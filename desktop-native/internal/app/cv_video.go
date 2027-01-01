package app

// A video in a message plays where it is (Discord: NIZIX): a video file
// part, or a markdown image whose source is a video, is the system's
// <video> with its own controls in the chat, not only a card that opens
// the side panel. The page loads the file through the panel's loopback
// server (ap_server.go), so it seeks by range like the panel's preview.

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	cvVidMaxW = 720
	// cvVidKeep is how long a player scrolled out of the chat keeps its
	// page (paused) before it lets go.
	cvVidKeep = 60 * time.Second
)

// cvVid is one inline player.
type cvVid struct {
	web    *apWeb
	src    string  // the URL the page plays
	ratio  float32 // width / height, once the metadata is in
	err    string
	drawn  bool // a frame built it (cvVidSweep)
	paused bool // paused for leaving the screen
	seen   time.Time
}

var cvVidExts = map[string]bool{"mp4": true, "m4v": true, "mov": true, "webm": true, "ogv": true}

// cvIsVideo reports a video by its media type, or else by its name.
func cvIsVideo(mediaType, name string) bool {
	if mediaType != "" {
		return strings.HasPrefix(strings.ToLower(mediaType), "video/")
	}
	n := name
	if i := strings.IndexAny(n, "?#"); i >= 0 && !strings.HasPrefix(n, "data:") {
		n = n[:i]
	}
	if strings.HasPrefix(n, "data:") {
		return strings.HasPrefix(n, "data:video/")
	}
	return cvVidExts[msgExt(n)]
}

// cvVidSource is the URL the player's page loads for u: a data URL or
// another site's as it is, the Alma server's (or a remote herdr pane's)
// through the loopback server, a file on its computer as the server's
// binary file route.
func (a *App) cvVidSource(srv *apServer, u string) string {
	cl := a.client
	switch {
	case strings.HasPrefix(u, "data:"):
		return u
	case cl != nil && strings.HasPrefix(u, cl.Base+"/"):
		return srv.fileURL(u)
	case cl != nil && strings.HasPrefix(u, "/api/"):
		return srv.fileURL(cl.Base + u)
	}
	if rc := a.apClientFor(u); rc != nil && rc.Base != "" && strings.HasPrefix(u, rc.Base+"/") {
		return srv.fileURL(u)
	}
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	if cl == nil {
		return ""
	}
	resolved, local, errMsg := a.w5ImgRef(u)
	if errMsg != "" || !local {
		return ""
	}
	return srv.fileURL(cl.ArtExternalBinaryURL(strings.TrimPrefix(resolved, "file://")))
}

// cvVidFrameSrc asks for the first frame: with preload=metadata WebKit
// loads the size but draws nothing, so a player showed black until it
// played (Discord: NIZIX). A #t= fragment makes it seek there and draw that
// frame; a source with its own fragment, or a data URL, stays as it is.
func cvVidFrameSrc(src string) string {
	if strings.HasPrefix(src, "data:") || strings.Contains(src, "#") {
		return src
	}
	return src + "#t=0.001"
}

// cvVidPlayCSS, cvVidPlayBtn and cvVidPlayJS are the play button in the
// middle of a video that has not played yet (here and the side panel's,
// apVideoDoc); the page's <video> is m.
const cvVidPlayCSS = `#p{position:absolute;left:50%;top:50%;width:56px;height:56px;margin:-28px 0 0 -28px;padding:0;border:0;border-radius:50%;
background:rgba(0,0,0,.5);-webkit-backdrop-filter:blur(12px);backdrop-filter:blur(12px);box-shadow:0 0 0 1px rgba(255,255,255,.14);
display:flex;align-items:center;justify-content:center;cursor:pointer;transition:opacity .16s cubic-bezier(.23,1,.32,1),transform .12s cubic-bezier(.23,1,.32,1)}
#p svg{width:22px;height:22px;fill:#fff}
#p:active{transform:scale(.97)}
body.on #p{opacity:0;pointer-events:none}
`

// The triangle sits optically centered in the 24x24 box (x≈5.9…20.5, matching
// SF Symbols play.circle.fill), so #p svg needs no extra margin-left.
const cvVidPlayBtn = `<button id="p" aria-label="Play"><svg viewBox="0 0 24 24"><path d="M5.9 4.5v15a1 1 0 0 0 1.5.86l12.6-7.5a1 1 0 0 0 0-1.72L7.4 3.64A1 1 0 0 0 5.9 4.5z"/></svg></button>`

const cvVidPlayJS = `
document.getElementById('p').addEventListener('click', () => { m.play(); });
m.addEventListener('play', () => { document.body.classList.add('on'); });
m.addEventListener('ended', () => { document.body.classList.remove('on'); });
`

// cvVidDoc is the player's page: the system's <video> with its controls,
// and a play button in the middle until it first plays, so a still frame
// reads as a video.
func cvVidDoc(src string) string {
	return apPreviewHead + `<style>
html,body{margin:0;height:100%;overflow:hidden;background:#000}
video{display:block;width:100%;height:100%;object-fit:contain}
` + cvVidPlayCSS + `
</style></head><body><video id="m" controls playsinline preload="metadata" src=` + apJSString(cvVidFrameSrc(src)) + `></video>
` + cvVidPlayBtn + `
<script>
const m = document.getElementById('m');
m.addEventListener('loadedmetadata', () => { document.title = 'ap:vid:' + m.videoWidth + ':' + m.videoHeight; });
m.addEventListener('error', () => { document.title = 'ap:err:Could not load video'; });
` + cvVidPlayJS + cvVidFullJS + `
</script></body></html>`
}

// msg takes what the player's page posts.
func (v *cvVid) msg(m string) {
	switch {
	case strings.HasPrefix(m, "vid:"):
		f := strings.Split(strings.TrimPrefix(m, "vid:"), ":")
		if len(f) == 2 {
			w, _ := strconv.ParseFloat(f[0], 32)
			h, _ := strconv.ParseFloat(f[1], 32)
			if w > 0 && h > 0 {
				v.ratio = float32(w / h)
			}
		}
	case strings.HasPrefix(m, "err:"):
		v.err = strings.TrimPrefix(m, "err:")
	}
}

// cvVidSize is the player's box: as wide as maxW allows at the video's
// shape (16:9 until it is known), no taller than maxH.
func cvVidSize(ratio, maxW, maxH float32) (float32, float32) {
	if ratio <= 0 {
		ratio = 16.0 / 9
	}
	w := maxW
	if maxH > 0 && w/ratio > maxH {
		w = maxH * ratio
	}
	return w, w / ratio
}

// cvInlineVideo builds the player for u under key.
func (a *App) cvInlineVideo(c *ui.Context, p *theme.Palette, key, u string, maxW, maxH float32) {
	ps := a.apS()
	if ps.vids == nil {
		ps.vids = map[string]*cvVid{}
	}
	// The same video twice in a frame (one clip in two messages) is two
	// players.
	for ps.vids[key] != nil && ps.vids[key].drawn {
		key += "+"
	}
	v := ps.vids[key]
	if v == nil {
		v = &cvVid{}
		ps.vids[key] = v
	}
	v.drawn, v.seen = true, time.Now()
	if v.web == nil && v.err == "" {
		if srv := a.apServe(); srv == nil {
			v.err = "local server unavailable"
		} else if v.src = a.cvVidSource(srv, u); v.src == "" {
			v.err = "Could not load video"
		} else {
			v.web = a.apWebGet(ps, "vid|"+key)
			web := v.web
			v.web.onMsg = func(m string) {
				if !a.cvVidFullMsg(web, m) {
					v.msg(m)
				}
			}
			v.web.loadURL(srv.pageURL(cvVidDoc(v.src)), time.Now())
		}
	}
	if v.paused && v.web != nil {
		v.paused = false // back on screen: the user plays it again
	}
	if maxW <= 0 {
		maxW = cvVidMaxW
	}
	w, h := cvVidSize(v.ratio, maxW, maxH)
	box := ui.Column(c.Key(key)).Width(w).AspectRatio(w / h).MaxWidthPercent(100).Radius(radiusXl).Clip().
		Background(ui.Hex("#000000")).Label("Video")
	box.Children(func() {
		if v.err != "" {
			ui.Row(c).Grow(1).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Text(c, v.err).FontSize(textSm).LineHeight(lhSm).TextColor(ui.RGB(255, 255, 255).Alpha(.7))
			})
			return
		}
		if a.apS().fullWeb == v.web { // full screen: cvVidFullscreen draws it
			return
		}
		v.web.build(c, ui.Hex("#000000"))
	})
}

// cvVidSweep pauses a player the last frame left out (a hidden page goes
// on playing) and lets go of one off screen for cvVidKeep.
func (a *App) cvVidSweep() {
	ps := a.apS()
	for k, v := range ps.vids {
		if v.drawn || (v.web != nil && v.web == ps.fullWeb) {
			v.drawn, v.seen = false, time.Now()
			continue
		}
		if v.web != nil && !v.paused {
			v.paused = true
			v.web.do(func(wv *mygo.WebView) { _, _ = wv.Page().Eval("document.getElementById('m').pause()") })
		}
		if time.Since(v.seen) > cvVidKeep {
			if v.web != nil {
				v.web.destroy()
				delete(ps.webs, "vid|"+k)
			}
			delete(ps.vids, k)
		}
	}
}
