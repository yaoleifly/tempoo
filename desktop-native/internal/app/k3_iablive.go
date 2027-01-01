package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	xdraw "golang.org/x/image/draw"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The phone's live browser (electron/iab-live.ts) for the native app. The
// server relays each phone's /ws/iab/<threadId> socket over the host
// socket (server-patches/iab-live-host.patch); every session here speaks
// iab-live.ts's wire protocol message for message:
//
//	mac -> phone : status{bound,url?,title?,loading?} page{url,title,loading}
//	               frame{data,width,height,seq} viewport{width,height}
//	               tabs{tabs:[{id,url,title,loading,pinned,agent}],activeId}
//	               error{message}
//	               rtc{state} rtc_offer{sdp,iceServers} rtc_ice{candidate}
//	phone -> mac : tap double_tap scroll text key navigate back forward
//	               reload tab{action:view|close|new,id?,url?}
//	               rtc_start{relayOnly,iceServers} rtc_answer rtc_ice rtc_stop
//
// The phone watches the active tab of its thread's workspace strip (a
// blank active tab is "nothing bound"). Frames are captures of that tab's
// web view, JPEG at quality 55 within 1024x768 (iabManager's screencast),
// paced at 66ms and sent only when the picture changed; width/height are
// the page's CSS viewport. A watched tab that is not on screen is kept
// mounted offscreen (k3LiveOverlays) so it renders. The WebRTC upgrade
// (rtc_start/answer/ice/stop) is z4_rtc.go's.

const (
	k3LiveFrameEvery = 66 * time.Millisecond // MIN_FRAME_INTERVAL_MS
	k3LiveStateEvery = 200 * time.Millisecond
	k3LiveVpEvery    = 2 * time.Second
	k3LiveJPEGQ      = 55
	k3LiveMaxW       = 1024
	k3LiveMaxH       = 768
	k3LiveIdleSkip   = 4 // a still page is captured every 5th tick (330ms)
	// After a page change the pictures go as JPEGs too for this long, at
	// most one per k3LiveStillGap: the first capture of a new page is
	// mostly the blank page still loading, and the loaded page went only
	// down the video track, onto the surface the phone was about to drop
	// (it shows video only from the first JPEG on), so the phone kept the
	// blank still (Discord: EC).
	k3LiveStillFor = 3 * time.Second
	k3LiveStillGap = 250 * time.Millisecond
)

// k3LiveTab is one strip entry as the phone sees it.
type k3LiveTab struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	Loading bool   `json:"loading"`
	Pinned  bool   `json:"pinned"`
	Agent   bool   `json:"agent"`
}

// k3LiveSnap is the strip and the watched tab, read on the UI thread.
type k3LiveSnap struct {
	tabs     []k3LiveTab
	activeID string
	tab      *bpTab
	page     brIabPage
	url      string
	title    string
	loading  bool
}

type k3LiveSess struct {
	a      *App
	h      *api.BrIabHost
	sid    string
	thread string
	wsID   string
	ctx    context.Context
	cancel context.CancelFunc
	inbox  chan json.RawMessage
	kick   chan struct{}

	mu       sync.Mutex
	tab      *bpTab
	page     brIabPage
	pending  string // the address the phone typed, until it commits
	attached bool   // a status went out
	tabsJS   string
	pageJS   string
	seq      int
	vpW      float64
	vpH      float64
	vpAt     time.Time
	lastPNG  []byte // the last capture's PNG or pixels (z4Capture)
	idle     int    // captures in a row that showed nothing new
	skip     int    // frame ticks left before the next capture
	// still: the next picture also goes as a JPEG frame, though the video
	// track is up. Set when the session turns to another page: the phone
	// drops the video it kept from the page before (a new tab showed the
	// last tab's page until its own moved, Discord: EC), and a still page
	// sends the video nothing new to show in its place.
	still bool
	// stillUntil: JPEGs go along with the video until then (k3LiveStillFor);
	// stillAt is the last one, and stillOwed a picture the gap held back.
	stillUntil time.Time
	stillAt    time.Time
	stillOwed  bool
}

type k3LiveState struct {
	mu      sync.Mutex
	sess    map[string]*k3LiveSess
	watched map[string]*bpTab // UI thread: session id -> the tab it watches
	mounted map[string]bool   // UI thread: tab ids mounted this frame
}

var (
	k3LiveStatesMu sync.Mutex
	k3LiveStates   = map[*App]*k3LiveState{}
)

func (a *App) k3Live() *k3LiveState {
	k3LiveStatesMu.Lock()
	defer k3LiveStatesMu.Unlock()
	s := k3LiveStates[a]
	if s == nil {
		s = &k3LiveState{sess: map[string]*k3LiveSess{}, watched: map[string]*bpTab{}, mounted: map[string]bool{}}
		k3LiveStates[a] = s
	}
	return s
}

// k3LiveOn is the host's K3OnLive (from brIabStart). It runs on the
// socket's read goroutine and never blocks it.
func (a *App) k3LiveOn(h *api.BrIabHost) func(m api.K3LiveIn) {
	return func(m api.K3LiveIn) {
		s := a.k3Live()
		s.mu.Lock()
		old := s.sess[m.Sid]
		switch m.Type {
		case "live_open":
			ctx, cancel := context.WithCancel(a.ctx)
			// A chat with no project (or a phone's draft with no row yet)
			// browses in the no-project strip, the one the dock shows for
			// it; an empty id here used to read as "nothing bound", so the
			// phone's address bar opened pages it never got to see.
			ns := &k3LiveSess{a: a, h: h, sid: m.Sid, thread: m.ThreadID, wsID: bpWsKey(m.WorkspaceID), ctx: ctx, cancel: cancel,
				inbox: make(chan json.RawMessage, 256), kick: make(chan struct{}, 1)}
			s.sess[m.Sid] = ns
			s.mu.Unlock()
			if old != nil {
				old.cancel()
			}
			go ns.run()
			go ns.input()
			return
		case "live_close":
			delete(s.sess, m.Sid)
			s.mu.Unlock()
			if old != nil {
				old.cancel()
			}
			return
		}
		s.mu.Unlock()
		if old == nil {
			return
		}
		select {
		case old.inbox <- m.Msg:
		default: // a phone this far behind loses input, like a dropped touch
		}
	}
}

func (ss *k3LiveSess) send(msg map[string]any) {
	_ = ss.h.K3SendLive(ss.ctx, ss.sid, msg)
}

func (ss *k3LiveSess) alive() bool {
	return ss.ctx.Err() == nil && ss.a.brIab().host == ss.h && ss.h.Live()
}

func (ss *k3LiveSess) stop() {
	ss.cancel()
	s := ss.a.k3Live()
	s.mu.Lock()
	if s.sess[ss.sid] == ss {
		delete(s.sess, ss.sid)
	}
	s.mu.Unlock()
	ss.a.update(func() {
		s.mu.Lock()
		gone := s.sess[ss.sid] == nil
		s.mu.Unlock()
		if gone {
			delete(s.watched, ss.sid)
		}
	})
}

// k3LiveSnapOf reads the strip of wsID (UI thread). An empty workspace or
// one without a strip has nothing to show, as resolveKey's undefined. It
// redraws only when that mounts a page or parks another workspace's.
func (a *App) k3LiveSnapOf(wsID string) k3LiveSnap {
	var out k3LiveSnap
	if wsID == "" {
		return out
	}
	key := bpWsKey(wsID)
	w := a.bpS().ws[key]
	if w == nil {
		return out
	}
	out.activeID = w.active
	for _, t := range w.tabs {
		out.tabs = append(out.tabs, k3LiveTab{ID: t.id, URL: t.url, Title: t.title, Loading: t.loading, Pinned: t.pinned, Agent: t.id == w.agent && !t.pinned})
	}
	t := w.activeTab()
	if t == nil || t.url == "" {
		return out
	}
	p := a.brIabPageOf(t)
	if p == nil {
		// Still mounting (or the view was dropped while parked): bring it
		// up; the phone sees "nothing bound" until it exists.
		a.bpEnsureView(w, t)
		a.redrawAll()
		return out
	}
	if t.id == w.agent {
		was := slices.Clone(a.c4S().agentWs)
		a.c4AgentTouch(key) // c4_agentcap.go: keep the watched agent page parked
		if !slices.Equal(was, a.c4S().agentWs) {
			a.redrawAll()
		}
	}
	out.tab, out.page, out.url, out.title, out.loading = t, p, t.url, t.title, t.loading
	return out
}

// run keeps the phone's status, strip, page and frames current.
func (ss *k3LiveSess) run() {
	defer ss.stop()
	state := time.NewTicker(k3LiveStateEvery)
	defer state.Stop()
	frame := time.NewTicker(k3LiveFrameEvery)
	defer frame.Stop()
	ss.sync()
	for {
		select {
		case <-ss.ctx.Done():
			return
		case <-ss.kick:
			ss.sync()
		case <-state.C:
			if !ss.alive() {
				return
			}
			ss.sync()
		case <-frame.C:
			ss.frame()
			frame.Reset(ss.z4FrameEvery()) // z4_hd.go: 30 fps while the video track is up
		}
	}
}

func (ss *k3LiveSess) poke() {
	select {
	case ss.kick <- struct{}{}:
	default:
	}
}

// sync is attach() plus the page and strip events.
func (ss *k3LiveSess) sync() {
	var snap k3LiveSnap
	if !ss.a.brIabPeek(func() { // five times a second: k3LiveSnapOf redraws when it must
		snap = ss.a.k3LiveSnapOf(ss.wsID)
		if s := ss.a.k3Live(); snap.tab != nil {
			s.watched[ss.sid] = snap.tab
		} else {
			delete(s.watched, ss.sid)
		}
	}) {
		return
	}
	tabs := snap.tabs
	if tabs == nil {
		tabs = []k3LiveTab{}
	}
	tb, _ := json.Marshal(map[string]any{"tabs": tabs, "activeId": snap.activeID})
	pb, _ := json.Marshal([]any{snap.url, snap.title, snap.loading})

	ss.mu.Lock()
	var out []map[string]any
	forget := ss.attached && snap.page != ss.page
	if !ss.attached || snap.tab != ss.tab || snap.page != ss.page {
		ss.attached, ss.tab, ss.page = true, snap.tab, snap.page
		ss.vpW, ss.vpH, ss.vpAt, ss.lastPNG = 0, 0, time.Time{}, nil
		ss.still = snap.tab != nil
		ss.stillUntil, ss.stillAt, ss.stillOwed = time.Time{}, time.Time{}, false
		if ss.still {
			ss.stillUntil = time.Now().Add(k3LiveStillFor)
		}
		if snap.tab == nil {
			out = append(out, map[string]any{"type": "status", "bound": false})
		} else {
			out = append(out, map[string]any{"type": "status", "bound": true, "url": snap.url, "title": snap.title, "loading": snap.loading})
		}
		out = append(out, map[string]any{"type": "tabs", "tabs": tabs, "activeId": snap.activeID})
		ss.tabsJS, ss.pageJS = string(tb), string(pb)
	} else {
		if string(tb) != ss.tabsJS {
			ss.tabsJS = string(tb)
			out = append(out, map[string]any{"type": "tabs", "tabs": tabs, "activeId": snap.activeID})
		}
		if string(pb) != ss.pageJS && snap.tab != nil {
			ss.pageJS = string(pb)
			// Until the typed address commits the page still reports the
			// one it is leaving; echoing that would flick the phone's
			// address bar back (iab-live.ts pendingUrl).
			if ss.pending != "" && snap.url != ss.pending {
				out = append(out, map[string]any{"type": "page", "url": ss.pending, "title": "", "loading": true})
			} else {
				ss.pending = ""
				out = append(out, map[string]any{"type": "page", "url": snap.url, "title": snap.title, "loading": snap.loading})
			}
		}
	}
	ss.mu.Unlock()
	if forget {
		ss.z4RtcForget() // z4_rtc.go: no more of the page before on the track
	}
	for _, m := range out {
		ss.send(m)
	}
}

// frame sends the watched page's picture when it changed.
func (ss *k3LiveSess) frame() {
	ss.mu.Lock()
	p := ss.page
	needVp := ss.vpW == 0 || time.Since(ss.vpAt) > k3LiveVpEvery
	if ss.skip > 0 {
		ss.skip--
		p = nil
	}
	ss.mu.Unlock()
	if p == nil {
		return
	}
	img, raw, err := ss.z4Capture(p) // z4_hd.go: 2x for the video, pixels on macOS
	if err != nil || (img == nil && len(raw) == 0) {
		return
	}
	var vw, vh float64
	if needVp {
		if v, err := p.Eval("[innerWidth, innerHeight]"); err == nil {
			if n := brIabNums(v); len(n) == 2 && n[0] > 0 && n[1] > 0 {
				vw, vh = n[0], n[1]
			}
		}
	}
	ss.mu.Lock()
	if ss.page != p {
		ss.mu.Unlock()
		return
	}
	var msgs []map[string]any
	if vw > 0 {
		ss.vpAt = time.Now()
		if vw != ss.vpW || vh != ss.vpH {
			ss.vpW, ss.vpH = vw, vh
			msgs = append(msgs, map[string]any{"type": "viewport", "width": vw, "height": vh})
		}
	}
	same := len(raw) > 0 && bytes.Equal(raw, ss.lastPNG)
	if same {
		// A still page backs off; input or a new picture resumes full rate.
		ss.idle++
		ss.skip = min(ss.idle, k3LiveIdleSkip)
	} else {
		ss.idle, ss.skip = 0, 0
	}
	ss.mu.Unlock()
	for _, m := range msgs {
		ss.send(m)
	}
	if same {
		return
	}
	if img == nil {
		if img, err = png.Decode(bytes.NewReader(raw)); err != nil {
			return
		}
	}
	ss.mu.Lock()
	now := time.Now()
	still, owed := ss.stillDue(now)
	ss.mu.Unlock()
	if ss.z4RtcFrame(img) && !still { // z4_rtc.go: the video track carries it
		ss.mu.Lock()
		ss.lastPNG, ss.stillOwed = raw, owed
		if owed {
			ss.lastPNG = nil // captured again, so the JPEG held back still goes
		}
		ss.mu.Unlock()
		return
	}
	jp, err := k3LiveJPEG(img)
	if err != nil {
		return
	}
	ss.mu.Lock()
	w, h := ss.vpW, ss.vpH
	if w == 0 {
		b := img.Bounds()
		w, h = float64(b.Dx()), float64(b.Dy())
	}
	ss.lastPNG = raw
	ss.stillAt, ss.stillOwed = now, false
	ss.seq++
	seq := ss.seq
	ss.mu.Unlock()
	ss.send(map[string]any{"type": "frame", "data": base64.StdEncoding.EncodeToString(jp), "width": w, "height": h, "seq": seq})
}

// stillDue tells whether this capture also goes as a JPEG (ss.mu held):
// the first after a page change always, then one per k3LiveStillGap until
// stillUntil, and one the gap held back (owed) whenever it may go.
func (ss *k3LiveSess) stillDue(now time.Time) (still, owed bool) {
	still = ss.still || ss.stillOwed || now.Before(ss.stillUntil)
	if still && !ss.still && now.Sub(ss.stillAt) < k3LiveStillGap {
		still, owed = false, true
	}
	ss.still = false
	return still, owed
}

// k3LiveJPEG scales img to fit the screencast's 1024x768 and encodes it.
func k3LiveJPEG(img image.Image) ([]byte, error) {
	b := img.Bounds()
	s := min(1.0, float64(k3LiveMaxW)/float64(b.Dx()), float64(k3LiveMaxH)/float64(b.Dy()))
	if s < 1 {
		dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(b.Dx())*s+0.5)), max(1, int(float64(b.Dy())*s+0.5))))
		xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: k3LiveJPEGQ})
	return buf.Bytes(), err
}

// input runs the phone's messages in order (iab-live.ts handleInput).
func (ss *k3LiveSess) input() {
	for {
		select {
		case <-ss.ctx.Done():
			return
		case raw := <-ss.inbox:
			var msg map[string]any
			if json.Unmarshal(raw, &msg) != nil || msg == nil {
				continue
			}
			ss.handle(msg)
			ss.mu.Lock()
			ss.idle, ss.skip = 0, 0
			ss.mu.Unlock()
			ss.poke()
		}
	}
}

func (ss *k3LiveSess) report(status int, body any) {
	m, _ := body.(map[string]any)
	if m == nil {
		return
	}
	if e, _ := m["error"].(string); e != "" && (status != 200 || m["success"] != true) {
		ss.send(map[string]any{"type": "error", "message": e})
	}
}

func k3LiveNum(msg map[string]any, k string) float64 {
	if v, ok := msg[k].(float64); ok {
		return v
	}
	return 0
}

func (ss *k3LiveSess) handle(msg map[string]any) {
	typ, _ := msg["type"].(string)
	if ss.z4RtcHandle(typ, msg) { // z4_rtc.go
		return
	}
	ss.mu.Lock()
	p := ss.page
	ss.mu.Unlock()
	switch typ {
	case "tap", "double_tap", "scroll", "text", "key", "back", "forward", "reload":
		// Nothing attached (a blank active tab): page input has no target.
		if p == nil {
			return
		}
	}
	x, y := k3LiveNum(msg, "x"), k3LiveNum(msg, "y")
	switch typ {
	case "tap":
		ss.report(brIabCua(p, map[string]any{"action": "click", "x": x, "y": y}))
	case "double_tap":
		ss.report(brIabCua(p, map[string]any{"action": "double_click", "x": x, "y": y}))
	case "scroll":
		ss.report(brIabCua(p, map[string]any{"action": "scroll", "x": x, "y": y, "deltaX": k3LiveNum(msg, "dx"), "deltaY": k3LiveNum(msg, "dy")}))
	case "text":
		if t, _ := msg["text"].(string); t != "" {
			ss.report(brIabCua(p, map[string]any{"action": "type", "text": t}))
		}
	case "key":
		if k, _ := msg["key"].(string); k != "" {
			ss.report(brIabCua(p, map[string]any{"action": "keypress", "keys": []any{k}}))
		}
	case "back":
		if p.CanGoBack() {
			p.GoBack()
		}
	case "forward":
		if p.CanGoForward() {
			p.GoForward()
		}
	case "reload":
		p.Reload()
	case "navigate":
		u, ok := msg["url"].(string)
		if !ok {
			return
		}
		u = k3ResolveTyped(u)
		ss.setPending(u)
		// With a strip the active tab takes the address like the Mac's own
		// address bar (the user claims it); otherwise the agent's browse
		// brings a tab up, as iabManager.navigate.
		done := false
		ss.a.brIabUI(func() {
			if ss.wsID == "" {
				return
			}
			w := ss.a.bpS().ws[bpWsKey(ss.wsID)]
			if w == nil {
				return
			}
			if t := w.activeTab(); t != nil {
				w.claim(t)
				ss.a.bpNavigate(w, t, u)
				done = true
			}
		})
		if !done {
			ss.report(ss.a.brIabNavigate(ss.wsID, u, ""))
		}
		ss.setPending("")
	case "tab":
		if ss.wsID == "" {
			return
		}
		action, _ := msg["action"].(string)
		id, _ := msg["id"].(string)
		u := ""
		if s, _ := msg["url"].(string); strings.TrimSpace(s) != "" {
			u = k3ResolveTyped(s)
		}
		strip := false
		ss.a.brIabUI(func() {
			w := ss.a.bpS().ws[bpWsKey(ss.wsID)]
			if w == nil {
				return
			}
			strip = true
			switch action {
			case "view":
				if id != "" && w.find(id) != nil {
					w.active = id
				}
			case "close":
				if id != "" {
					ss.a.bpClose(w, id)
				}
			case "new":
				if u != "" {
					t := ss.a.bpOpenURL(w, u, "user")
					ss.a.bpEnsureView(w, t)
				} else {
					ss.a.bpNewTabHere(w)
				}
			}
		})
		if !strip && action == "new" && u != "" {
			// No strip yet: opening a page is the one thing that brings one up.
			ss.setPending(u)
			ss.report(ss.a.brIabNavigate(ss.wsID, u, ""))
			ss.setPending("")
		}
	}
}

func (ss *k3LiveSess) setPending(u string) {
	ss.mu.Lock()
	ss.pending = u
	ss.mu.Unlock()
	if u != "" {
		ss.send(map[string]any{"type": "page", "url": u, "title": "", "loading": true})
	}
}

var (
	k3SchemeRe = lazyre.New(`(?i)^[a-z][a-z0-9+.-]*:`)
	k3SpaceRe  = lazyre.New(`\s`)
	k3LocalRe  = lazyre.New(`(?i)^localhost(:\d+)?(/|$)`)
	k3HostRe   = lazyre.New(`^[\w-]+(\.[\w-]+)+(:\d+)?(/|$)`)
	k3IPv4Re   = lazyre.New(`^\d{1,3}(\.\d{1,3}){3}(:\d+)?(/|$)`)
)

// k3ResolveTyped is iab-live.ts resolveTypedAddress.
func k3ResolveTyped(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "about:blank"
	}
	if k3SchemeRe.MatchString(s) {
		return s
	}
	if !k3SpaceRe.MatchString(s) && (k3LocalRe.MatchString(s) || k3HostRe.MatchString(s) || k3IPv4Re.MatchString(s)) {
		return bpAddress(s) // http where a browser would: localhost, IPs, ports but 443
	}
	return "https://www.google.com/search?q=" + k3EncodeURIComponent(s)
}

// k3EncodeURIComponent is JavaScript's encodeURIComponent.
func k3EncodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// k3LiveMounted notes a tab's web view mounted this frame (from
// brIabWebView, the only mount point of browser tab views).
func (a *App) k3LiveMounted(t *bpTab) {
	s := a.k3Live()
	if len(s.watched) > 0 {
		s.mounted[t.id] = true
	}
}

// k3LiveOverlays mounts every phone-watched tab that is not on screen,
// offscreen like a parked agent page, so its view keeps rendering (from
// bpOverlays, after the panel and the parked pages).
func (a *App) k3LiveOverlays(c *ui.Context) {
	s := a.k3Live()
	for _, t := range s.watched {
		id := t.id
		if s.mounted[id] || t.view == nil || t.view.IsDestroyed() {
			continue
		}
		s.mounted[id] = true // two phones on one tab mount it once
		bpParkBox(c, "k3-live-"+id, a.z4ParkSize).Children(func() {
			a.brIabWebView(c, "k3-live-wv-"+id, t, true) // br_iab_viewport.go
		})
	}
	clear(s.mounted)
}
