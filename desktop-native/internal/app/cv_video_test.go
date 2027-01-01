package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A video in a message plays in the chat (Discord: NIZIX): what counts
// as one, where its page loads it from, the player's shape, and a player
// off screen pausing, then letting go.
func TestCvInlineVideo(t *testing.T) {
	for _, tc := range []struct {
		mt, name string
		want     bool
	}{
		{"video/mp4", "", true},
		{"VIDEO/QuickTime", "", true},
		{"image/png", "clip.mp4", false},
		{"", "clip.MP4", true},
		{"", "/tmp/out.webm?x=1", true},
		{"", "data:video/mp4;base64,AAAA", true},
		{"", "data:image/png;base64,AAAA", false},
		{"", "notes.txt", false},
		{"", "", false},
	} {
		if got := cvIsVideo(tc.mt, tc.name); got != tc.want {
			t.Errorf("cvIsVideo(%q, %q) = %v", tc.mt, tc.name, got)
		}
	}

	a := &App{client: &api.Client{Base: "http://127.0.0.1:23001"}}
	srv := &apServer{base: "http://127.0.0.1:9/tok"}
	via := func(u string) string { return srv.base + "/f?u=" + url.QueryEscape(u) }
	for in, want := range map[string]string{
		"data:video/mp4;base64,AAAA":                     "data:video/mp4;base64,AAAA",
		"https://example.com/a.mp4":                      "https://example.com/a.mp4",
		"/api/gallery/cache/x.mp4":                       via("http://127.0.0.1:23001/api/gallery/cache/x.mp4"),
		"http://127.0.0.1:23001/api/gallery/cache/y.mp4": via("http://127.0.0.1:23001/api/gallery/cache/y.mp4"),
		"/Users/me/out.mp4":                              via("http://127.0.0.1:23001/api/files-abs-binary?path=" + url.QueryEscape("/Users/me/out.mp4")),
		"file:///Users/me/out.mov":                       via("http://127.0.0.1:23001/api/files-abs-binary?path=" + url.QueryEscape("/Users/me/out.mov")),
	} {
		if got := a.cvVidSource(srv, in); got != want {
			t.Errorf("cvVidSource(%q) = %q, want %q", in, got, want)
		}
	}
	if got := a.cvVidSource(srv, "rel/clip.mp4"); got != "" { // no workspace to find it in
		t.Errorf("a relative path with no workspace = %q", got)
	}

	if w, h := cvVidSize(0, 480, 0); w != 480 || h != 270 {
		t.Errorf("unknown shape: %vx%v, want 16:9", w, h)
	}
	if w, h := cvVidSize(9.0/16, 480, 400); h != 400 || w != 225 {
		t.Errorf("portrait under 400: %vx%v", w, h)
	}

	v := &cvVid{}
	v.msg("vid:1080:1920")
	if v.ratio != 1080.0/1920 {
		t.Errorf("ratio %v", v.ratio)
	}
	v.msg("err:Could not load video")
	if v.err == "" {
		t.Error("the page's error was dropped")
	}
	if !strings.Contains(cvVidDoc("x.mp4"), "controls") {
		t.Error("the player has no controls")
	}
	// The first frame shows before play, with a play button over it (Discord: NIZIX).
	if d := cvVidDoc("http://h/x.mp4"); !strings.Contains(d, `x.mp4#t=0.001`) || !strings.Contains(d, `id="p"`) {
		t.Error("the player shows no first frame or play button before it plays")
	}
	// The play triangle is already optically centered in its 24x24 viewBox;
	// an extra margin-left on #p svg double-shifts it noticeably to the right.
	if strings.Contains(cvVidPlayCSS, "margin-left:") {
		t.Error("cvVidPlayCSS double-shifts the play icon with margin-left")
	}
	// The side panel's video too: it was black until played (Discord: NIZIX).
	if d := apVideoDoc("http://h/x.mp4"); !strings.Contains(d, `x.mp4#t=0.001`) || !strings.Contains(d, `id="p"`) || !strings.Contains(d, "window.apCmd") {
		t.Error("the side panel's video shows no first frame or play button, or lost its commands")
	}
	if cvVidFrameSrc("http://h/x.mp4#t=5") != "http://h/x.mp4#t=5" || cvVidFrameSrc("data:video/mp4;base64,AA") != "data:video/mp4;base64,AA" {
		t.Error("a source with its own fragment, or a data URL, was changed")
	}

	ps := a.apS()
	w := &apWeb{a: a, done: make(chan struct{})}
	ps.webs["vid|m1"] = w
	ps.vids = map[string]*cvVid{"m1": {web: w, drawn: true, seen: time.Now()}}
	a.cvVidSweep() // drawn: kept, playing
	if p := ps.vids["m1"]; p == nil || p.paused || w.gone {
		t.Fatal("a player on screen was paused or dropped")
	}
	a.cvVidSweep() // left out: paused, kept
	if p := ps.vids["m1"]; p == nil || !p.paused || w.gone || len(w.pending) != 1 {
		t.Fatalf("a player off screen: %+v pending=%d", p, len(w.pending))
	}
	ps.vids["m1"].seen = time.Now().Add(-2 * cvVidKeep)
	a.cvVidSweep() // off screen long enough: gone
	if ps.vids["m1"] != nil || !w.gone || ps.webs["vid|m1"] != nil {
		t.Fatal("a player long off screen kept its page")
	}
}

// A video's full screen button on Windows and Linux (Discord: TheSiren):
// the page goes over the window and the window full screen, and both come
// back when the page leaves; a window full screen already stays so.
func TestCvVidFull(t *testing.T) {
	oldNative := cvVidNativeFull
	cvVidNativeFull = func() bool { return false }
	t.Cleanup(func() { cvVidNativeFull = oldNative })
	win := &hdtFakeFullWin{}
	hdtUseFullWin(t, win)
	a := &App{}
	ps := a.apS()
	w := &apWeb{a: a, done: make(chan struct{})}

	if a.cvVidFullMsg(w, "vid:16:9") {
		t.Fatal("a size message was taken as full screen")
	}
	if !a.cvVidFullMsg(w, "full:1:123") || ps.fullWeb != w || !win.full {
		t.Fatalf("entering: fullWeb=%v window full=%v", ps.fullWeb == w, win.full)
	}
	a.cvVidFullMsg(w, "full:0:124")
	if ps.fullWeb != nil || win.full {
		t.Fatalf("leaving: fullWeb=%v window full=%v", ps.fullWeb != nil, win.full)
	}

	win.full = true // full screen before: it stays so
	a.cvVidFullMsg(w, "full:1:125")
	a.cvVidFullMsg(w, "full:0:126")
	if !win.full || ps.fullWeb != nil {
		t.Fatal("a window full screen before the video left full screen")
	}

	cvVidNativeFull = func() bool { return true }
	win.full = false
	if !a.cvVidFullMsg(w, "full:1:127") || ps.fullWeb != nil || win.full {
		t.Fatal("macOS: the web view's own full screen was taken over")
	}
	if !strings.Contains(cvVidDoc("http://h/x.mp4"), "fullscreenchange") || !strings.Contains(apVideoDoc("http://h/x.mp4"), "fullscreenchange") {
		t.Fatal("a player page does not report full screen")
	}
}

// A video sent from a remote herdr pane loads through apServer (same-origin,
// with Range & HEAD forwarding) using the pane's ChatBackend even when the
// remote backend runs on a different loopback port from a.client.
func TestCvVidSourceRemoteHerdrProxy(t *testing.T) {
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/herdr/sent" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", "10")
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Header.Get("Range") != "bytes=0-3" {
			t.Errorf("Range = %q, want bytes=0-3", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", "bytes 0-3/10")
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("ftyp"))
	}))
	t.Cleanup(remoteSrv.Close)

	cb := herdr.NewChatBackend("hq", remoteSrv.URL)
	a := &App{client: &api.Client{Base: "http://127.0.0.1:23001"}}
	oldSel := hdcTestSelect
	hdcTestSelect = func(*App) *hdcSel {
		return &hdcSel{HostID: "hq", HostName: "hq", Remote: true, Backend: cb, Pane: herdr.ChatPane{ID: "hc:t1kc"}}
	}
	t.Cleanup(func() { hdcTestSelect = oldSel })

	srv := &apServer{
		base:      "http://127.0.0.1:9/tok",
		client:    func() *api.Client { return a.client },
		clientFor: func(u string) *api.Client { return a.apClientFor(u) },
	}
	sentU := hdcSentURL(hdcTestSelect(a), "/tmp/promo.mp4")
	got := a.cvVidSource(srv, sentU)
	want := srv.base + "/f?u=" + url.QueryEscape(sentU)
	if got != want {
		t.Fatalf("cvVidSource(remote herdr) = %q, want %q", got, want)
	}

	// Range GET through apServer.file reaches the remote herdr backend cleanly.
	req := httptest.NewRequest(http.MethodGet, "/f?u="+url.QueryEscape(sentU), nil)
	req.Header.Set("Range", "bytes=0-3")
	rec := httptest.NewRecorder()
	srv.file(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusPartialContent || string(body) != "ftyp" || res.Header.Get("Content-Length") != "4" || res.Header.Get("Content-Range") != "bytes 0-3/10" {
		t.Fatalf("range proxy: status=%d body=%q headers=%v", res.StatusCode, string(body), res.Header)
	}

	// HEAD stays HEAD.
	hreq := httptest.NewRequest(http.MethodHead, "/f?u="+url.QueryEscape(sentU), nil)
	hrec := httptest.NewRecorder()
	srv.file(hrec, hreq)
	if hrec.Code != http.StatusOK || hrec.Header().Get("Content-Length") != "10" || hrec.Body.Len() != 0 {
		t.Fatalf("head proxy: status=%d len=%d headers=%v", hrec.Code, hrec.Body.Len(), hrec.Header())
	}
}
