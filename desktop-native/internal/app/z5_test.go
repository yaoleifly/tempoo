package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// z5Pump runs the work an App posts to its UI thread.
type z5Pump struct{ ch chan func() }

func (p *z5Pump) until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-p.ch:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func z5PNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	img.Set(1, 1, color.NRGBA{200, 0, 0, 255})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// TestZ5EditThumbOneFetch: editing a message whose image the bubble is
// still loading asks the server once; the chip gets the bubble's image.
// A failed load lets the chip ask again on its own.
func TestZ5EditThumbOneFetch(t *testing.T) {
	pic := z5PNG()
	var hits, fail atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
		if fail.Load() > 0 {
			fail.Add(-1)
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pic)
	}))
	defer srv.Close()
	a := New()
	defer a.Close()
	p := &z5Pump{ch: make(chan func(), 64)}
	a.post = func(fn func()) { p.ch <- fn }
	a.client = api.NewClient(srv.URL)
	if a.ctx == nil {
		a.ctx = context.Background()
	}

	at := &cmpAtt{}
	a.msgPic(srv.URL + "/one.png") // the bubble starts its load
	a.x1EditThumb(at, srv.URL+"/one.png")
	close(release)
	p.until(t, "thumb", func() bool {
		if pc := a.msgState().media.pics[srv.URL+"/one.png"]; pc != nil && pc.failed {
			t.Fatalf("bubble load failed (hits %d)", hits.Load())
		}
		return at.thumb != nil
	})
	if n := hits.Load(); n != 1 {
		t.Errorf("image fetched %d times, want 1", n)
	}
	if len(z5PicWaiters[a]) != 0 {
		t.Errorf("waiters left: %v", z5PicWaiters[a])
	}

	hits.Store(0)
	fail.Store(1)
	at2 := &cmpAtt{}
	a.msgPic(srv.URL + "/two.png")
	a.x1EditThumb(at2, srv.URL+"/two.png")
	p.until(t, "thumb after a failed load", func() bool { return at2.thumb != nil })
	if n := hits.Load(); n != 2 {
		t.Errorf("after a failure: %d fetches, want 2", n)
	}
}

// TestZ5PaErrorText: each error window shows the error it opened with.
func TestZ5PaErrorText(t *testing.T) {
	a := New()
	defer a.Close()
	msg := "Prompt app not found"
	tt := ui.NewTester(func(c *ui.Context) { a.c2PaErrorView(c, msg, func() {}) }, 480, 360)
	tt.Frame()
	if !tt.HasText(msg) {
		t.Errorf("error text missing: %v", tt.Texts())
	}
	msg = "Failed to load prompt app"
	tt.Frame()
	if !tt.HasText(msg) {
		t.Errorf("second error text missing: %v", tt.Texts())
	}
}

// TestZ5ActWheel: a wheel anywhere on the list ends a segment's anchor.
func TestZ5ActWheel(t *testing.T) {
	a := New()
	defer a.Close()
	tt := ui.NewTester(func(c *ui.Context) {
		a.z5ActWheel(ui.Scroll(c.Key("list")).Fill()).Children(func() {
			ui.Column(c).Selectable().Children(func() {
				for i := range 80 {
					ui.Text(c, fmt.Sprintf("line %d", i))
				}
			})
		})
	}, 400, 300)
	tt.Frame()
	a.w5().act.anchor = w5ActAnchor{key: "seg", target: 120, at: time.Now()}
	tt.Frame()
	tt.Wheel(200, 150, 0, 40)
	tt.Frame()
	if a.w5().act.anchor.key != "" {
		t.Errorf("anchor survived a wheel: %+v", a.w5().act.anchor)
	}
	a.w5().act.anchor = w5ActAnchor{key: "seg", target: 120, at: time.Now()}
	a.z5ActAnchorStop()
	if a.w5().act.anchor.key != "" {
		t.Errorf("stop kept the anchor")
	}
}

// TestZ5TaskFloor: while live the Task card's scroll area never gets
// shorter than its content has been; it lets go at once when the run ends.
func TestZ5TaskFloor(t *testing.T) {
	a := New()
	defer a.Close()
	live, n, letGo := true, 8, false
	a.w5().winH = 800 // the window, as the main view records it
	var boxH float32
	tt := ui.NewTester(func(c *ui.Context) {
		if letGo {
			letGo = false
			a.w5FloorLetGo(c)
		}
		ui.Column(c).Fill().Children(func() {
			box := a.z5TaskFloor("k", live, 300, ui.Scroll(c.Key("sc")).FillWidth().MaxHeight(300))
			boxH = box.Bounds().H
			box.Children(func() {
				a.z5TaskFloorContent(c, "k", ui.Column(c).FillWidth()).Children(func() {
					for i := range n {
						ui.Box(c.Key(fmt.Sprint(i))).FillWidth().Height(20)
					}
				})
			})
		})
	}, 400, 800)
	settle := func() {
		for range 3 {
			tt.Frame()
			tt.Advance(20 * time.Millisecond)
		}
	}
	settle()
	if h := boxH; h < 159 || h > 161 {
		t.Fatalf("start height %.1f, want 160", h)
	}
	n = 3 // the activity rail swaps to a shorter phase
	settle()
	if h := boxH; h < 159 {
		t.Errorf("shrank while live: %.1f", h)
	}
	letGo = true // the user folded a tool's steps
	settle()
	if h := boxH; h > 60.5 {
		t.Errorf("a fold by hand left %.1f, want 60", h)
	}
	tt.Advance(w5FloorHand)
	n = 8
	settle()
	n = 3 // by itself again: held
	settle()
	if h := boxH; h < 159 {
		t.Errorf("shrank by itself after a fold by hand: %.1f", h)
	}
	n = 40 // taller than the cap
	settle()
	if h := boxH; h > 300.5 {
		t.Errorf("floor beyond the cap: %.1f", h)
	}
	n = 3
	live = false
	settle()
	if h := boxH; h > 60.5 {
		t.Errorf("floor kept after the run: %.1f", h)
	}
	if _, ok := z5TaskFloors[a]["k"]; ok {
		t.Errorf("floor entry kept")
	}
}

// TestZ5DiffSelection: a selection in a long wrapped diff survives
// scrolling its rows out of view.
func TestZ5DiffSelection(t *testing.T) {
	a := New()
	defer a.Close()
	var lines []string
	for i := range 520 {
		s := fmt.Sprintf("row %d", i)
		if i%10 == 0 {
			s += " " + strings.Repeat("long words wrap here ", 12)
		}
		lines = append(lines, s)
	}
	var sel ui.TextSelection
	var has bool
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(paletteLight.Background).Padding(16).Children(func() {
			a.w6Diff(c, paletteLight, "z5-diffsel", "", strings.Join(lines, "\n"), "notes.md", 1)
		})
		sel, has = c.TextSelection()
	}, 700, 520)
	for range 4 {
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
	}
	st := w6Diffs["z5-diffsel"]
	if st == nil {
		t.Fatal("no diff state")
	}
	st.scroll.Y = 0
	for range 3 {
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
	}
	r2, ok2 := tt.Find("row 2")
	r4, ok4 := tt.Find("row 4")
	if !ok2 || !ok4 {
		t.Fatalf("rows not shown: %v", tt.Texts())
	}
	tt.Press(r2.X+1, r2.Y+r2.H/2)
	tt.Move(r4.X+r4.W-1, r4.Y+r4.H/2)
	tt.Release(r4.X+r4.W-1, r4.Y+r4.H/2)
	tt.Frame()
	if !has || len(sel.Parts) < 2 {
		t.Fatalf("no selection: %v %+v", has, sel)
	}
	st.scroll.Y = 1e6 // to the end: rows 2-4 leave the view
	for range 4 {
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
	}
	if !has || !strings.HasPrefix(sel.Parts[0].Text, "row 2") {
		t.Errorf("selection after scrolling: %v %+v", has, sel)
	}
	if !tt.HasText("row 519") {
		t.Errorf("end not shown: %v", tt.Texts())
	}
}

// One window's Reset Layout moves only its own dock and explorer
// (LAYOUT_RESET_EVENT is a window event), and a closed window's
// subscribers are dropped.
func TestZ5LayoutResetPerWindow(t *testing.T) {
	a, b := New(), New()
	defer b.Close()
	for _, x := range []*App{a, b} {
		x.c1ArtLayoutResetSub()
		x.c1ArtLayoutResetSub() // once per window
		s := x.artS()
		s.width, s.explorerW = 640, 300
		x.sidebarWidth = 333
	}
	a.cvRequestLayoutReset()
	if s := a.artS(); s.width != artDefaultWidth || s.explorerW != artExplorerDefault || a.sidebarWidth != 256 {
		t.Fatalf("a after reset: dock %v explorer %v sidebar %v", s.width, s.explorerW, a.sidebarWidth)
	}
	if s := b.artS(); s.width != 640 || s.explorerW != 300 || b.sidebarWidth != 333 {
		t.Fatalf("b moved by a's reset: dock %v explorer %v sidebar %v", s.width, s.explorerW, b.sidebarWidth)
	}
	z5LayoutMu.Lock()
	n := len(z5LayoutSubs[b])
	z5LayoutMu.Unlock()
	if n != 1 {
		t.Fatalf("b has %d subscribers, want 1", n)
	}
	a.Close()
	z5LayoutMu.Lock()
	_, still := z5LayoutSubs[a]
	z5LayoutMu.Unlock()
	if still {
		t.Fatal("closed window kept its subscribers")
	}
}

// TestZ5ListHold: ListState.Hold keeps an element of a row where it was in
// the frame that relays the row out, where ScrollBy corrects one frame
// later (the activity segment's toggle anchor).
func TestZ5ListHold(t *testing.T) {
	for _, hold := range []bool{false, true} {
		var ls ui.ListState
		above := float32(200)
		holding := false
		tt := ui.NewTester(func(c *ui.Context) {
			ui.List(c.Key("l"), &ls, 30, func(i int) {
				ui.Column(c.Key(fmt.Sprint("r", i))).FillWidth().Children(func() {
					if i == 3 {
						ui.Box(c.Key("above")).FillWidth().Height(above)
					}
					h := ui.Box(c.Key(fmt.Sprint("h", i))).FillWidth().Height(40).Children(func() {
						ui.Text(c, fmt.Sprint("HDR ", i))
					})
					if i == 3 && holding {
						ls.Hold(h, 100)
					}
					ui.Box(c.Key(fmt.Sprint("b", i))).FillWidth().Height(60)
				})
			}).Fill()
		}, 400, 600)
		tt.Frame()
		ls.ScrollTo(3, ui.Start)
		tt.Frame()
		ls.ScrollBy(100)
		tt.Frame()
		r, ok := tt.Find("HDR 3")
		if !ok || r.Y < 99 || r.Y > 141 {
			t.Fatalf("hold=%v: setup header at %+v ok=%v", hold, r, ok)
		}
		start := r.Y
		above, holding = 50, hold // the row relays out shorter above it
		tt.Frame()
		r, ok = tt.Find("HDR 3")
		moved := !ok || r.Y < start-0.5 || r.Y > start+0.5
		if hold && moved {
			t.Errorf("held header moved in the toggle's frame: %+v ok=%v, want y %.1f", r, ok, start)
		}
		if !hold && !moved {
			t.Errorf("control: the header did not move without Hold (%+v)", r)
		}
	}
}
