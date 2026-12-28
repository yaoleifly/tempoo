package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// sideGaugeSeed is thread t1 with its side chat "side", each with its own
// context usage. What the server answers waits in the returned channel until
// the test runs it, as it waits for the next frame in the app.
func sideGaugeSeed(t *testing.T) (*App, *ui.Tester, func(int), chan func()) {
	t.Helper()
	a, tt, frames := ux34SplitSeed(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/compact"):
			json.NewEncoder(w).Encode(map[string]any{"success": false, "code": "nothing_to_compact"})
		case strings.HasSuffix(r.URL.Path, "/context-images"):
			json.NewEncoder(w).Encode(map[string]any{"images": []any{map[string]any{"key": "k1", "messageId": "s-u2", "source": "attachment"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.ctxUsage = map[string]*api.ContextUsage{
		"t1":   {UsagePercent: 20, TotalTokens: 25600, ContextWindow: 128000},
		"side": {UsagePercent: 81, TotalTokens: 103700, ContextWindow: 128000},
	}
	return a, tt, frames, posted
}

// answered runs what the server's answers posted until ok.
func answered(t *testing.T, posted chan func(), what string, ok func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !ok() {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatalf("%s: still not after 5 s", what)
		}
	}
}

// "Compact now" in a split's gauge put its end into the main chat's state:
// the split's ring pulsed on and its button stayed dead.
func TestCvGaugeCompactEndsInItsPane(t *testing.T) {
	a, _, frames, posted := sideGaugeSeed(t)
	frames(3)
	pc := a.cvSplitPaneOf("side")
	routed := a.current
	a.cvSplitSwap(pc, "side")
	a.cvCompactNow()
	a.cvSplitSwap(pc, routed)
	if !pc.cv.gaugeBusy || a.cv.gaugeBusy {
		t.Fatalf("busy: pane %v, main chat %v; want the pane alone", pc.cv.gaugeBusy, a.cv.gaugeBusy)
	}
	answered(t, posted, "the compaction ends in its pane", func() bool { return !pc.cv.gaugeBusy })
	if !pc.cv.gaugeNotice || pc.cv.gaugeErr == "" {
		t.Errorf("the pane does not say why nothing was compacted: %q", pc.cv.gaugeErr)
	}
	if a.cv.gaugeErr != "" || a.cv.gaugeBusy {
		t.Errorf("the main chat's gauge got the pane's answer: %q busy=%v", a.cv.gaugeErr, a.cv.gaugeBusy)
	}
	if a.current != routed || a.cvPane != nil {
		t.Errorf("after the answer current = %q, pane %v; want %q and none", a.current, a.cvPane, routed)
	}
}

// A split's gauge never listed the pictures in its context.
func TestCvGaugeImagesReachTheirPane(t *testing.T) {
	a, _, frames, posted := sideGaugeSeed(t)
	frames(3)
	pc := a.cvSplitPaneOf("side")
	routed := a.current
	a.cvSplitSwap(pc, "side")
	a.cvImgsFetch()
	a.cvSplitSwap(pc, routed)
	answered(t, posted, "the pictures reach the pane", func() bool { return pc.cv.imgs != nil })
	if len(pc.cv.imgs.Images) != 1 || a.cv.imgs != nil {
		t.Errorf("pane has %d pictures, main chat %v; want 1 and none", len(pc.cv.imgs.Images), a.cv.imgs)
	}
}

// The server's compaction events reach the main chat's state only; a pane
// showing that thread reads them there.
func TestCvGaugePaneShowsCompaction(t *testing.T) {
	a, _, frames, _ := sideGaugeSeed(t)
	frames(3)
	pc := a.cvSplitPaneOf("side")
	a.cvSetCompacting("side", true)
	frames(2)
	if !pc.cv.compacting || a.cv.compacting {
		t.Fatalf("compacting: pane %v, main chat %v; want the pane alone", pc.cv.compacting, a.cv.compacting)
	}
	a.cvSetCompacting("side", false)
	frames(2)
	if pc.cv.compacting {
		t.Fatal("the pane still says it is compacting")
	}
}

// The dock's side chat shows how full its own context is, beside the send
// button (Discord: Kayphoon), also in a narrow dock.
func TestUx34DockShowsContextUsage(t *testing.T) {
	for _, w := range []int{1400, 900} {
		a, _, _, _ := sideGaugeSeed(t)
		a.cvSplitClose("side")
		tt := ui.NewTester(a.View, w, 820)
		frames := func(n int) {
			for range n {
				tt.Advance(20 * time.Millisecond)
				tt.Frame()
			}
		}
		frames(3)
		a.ux21OpenRow("side")
		frames(30)
		s := a.artS()
		if !s.open || s.tab != artTabSideChat {
			t.Fatalf("%d: dock open=%v tab=%q", w, s.open, s.tab)
		}
		artThumbShot(t, tt, "side-gauge-"+strconv.Itoa(w))
		run := narrowFind(t, tt, "Can run commands") // the row above the dock's composer
		var g ui.Rect
		for _, h := range tt.FindAll("Context Usage") {
			if h.X > run.X-200 && h.X > g.X {
				g = h
			}
		}
		if g.W == 0 {
			t.Fatalf("%d: the side chat shows no context usage beside %+v: %+v", w, run, tt.FindAll("Context Usage"))
		}
		if g.X < 0 || g.X+g.W > float32(w) {
			t.Errorf("%d: the gauge is out of the window: %+v", w, g)
		}
		for _, label := range []string{"Send message", "Send"} {
			for _, b := range tt.FindAll(label) {
				if g.X < b.X+b.W && b.X < g.X+g.W && g.Y < b.Y+b.H && b.Y < g.Y+g.H {
					t.Errorf("%d: the gauge %+v runs into %q %+v", w, g, label, b)
				}
			}
		}
		tt.ClickAt(g.X+g.W/2, g.Y+g.H/2)
		frames(30)
		artThumbShot(t, tt, "side-gauge-card-"+strconv.Itoa(w))
		r, ok := tt.Find("Compact now")
		if !ok || !tt.HasText("81%") {
			t.Fatalf("%d: no card with the side chat's own figure: %q", w, tt.Texts())
		}
		if r.X < 0 || r.X+r.W > float32(w) {
			t.Errorf("%d: the card is out of the window: %+v", w, r)
		}
	}
}
