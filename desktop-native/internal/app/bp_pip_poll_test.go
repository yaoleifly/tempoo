package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// bpPipRig is a panel mirroring a computer-use item off a server whose
// picture and pointer the test sets. Its UI thread is the lock.
type bpPipRig struct {
	mu     sync.Mutex // the UI thread
	a      *App
	asked  atomic.Int32
	answer atomic.Pointer[map[string]any]
	hold   atomic.Pointer[chan struct{}] // the next answer waits for it
}

func bpPipShot(t *testing.T, x int) string {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, 64, 40))
	for i := range m.Pix {
		m.Pix[i] = 255
	}
	m.Set(x, 20, color.Black)
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func newBpPipRig(t *testing.T) *bpPipRig {
	r := &bpPipRig{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		r.asked.Add(1)
		if h := r.hold.Swap(nil); h != nil {
			<-*h
		}
		json.NewEncoder(w).Encode(*r.answer.Load())
	}))
	t.Cleanup(srv.Close)
	a := &App{ctx: context.Background(), client: api.NewClient(srv.URL)}
	a.post = func(fn func()) {
		go func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			fn()
		}()
	}
	ps := &a.bpS().pip
	ps.win = &mygo.Window{}
	ps.items = []bpPipItem{{id: "one", kind: "computer"}, {id: "two", kind: "computer"}}
	ps.active, ps.seq = "one", 1
	r.a = a
	t.Cleanup(func() { r.ui(func() { ps.seq = -1 }) })
	return r
}

func (r *bpPipRig) ui(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn()
}

// wait is until n more frames were asked for and the last was taken.
func (r *bpPipRig) wait(t *testing.T, n int32) {
	t.Helper()
	want := r.asked.Load() + n
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		idle := false
		r.ui(func() { idle = !r.a.bpS().pip.busy })
		if r.asked.Load() >= want && idle {
			return
		}
	}
	t.Fatalf("%d of %d more frames asked for", r.asked.Load()-want+n, n)
}

// TestBpPipPollLeavesTheMainWindow: a panel mirroring a screen builds
// nothing of the main window, which shows none of it, and a screen at rest
// keeps the frame it has. Each frame used to build the main window twice.
func TestBpPipPollLeavesTheMainWindow(t *testing.T) {
	r := newBpPipRig(t)
	ps := &r.a.bpS().pip
	r.answer.Store(&map[string]any{"success": true, "image_base64": bpPipShot(t, 10)})
	r.ui(func() { r.a.bpPipPoll(1) })
	r.wait(t, 1)
	first, look := ps.frame, ps.look
	if first == nil {
		t.Fatal("no frame")
	}
	before := r.a.looks.updates.Load()
	r.wait(t, 3)
	r.ui(func() {
		if ps.frame != first || ps.look != look {
			t.Error("a screen at rest got another frame")
		}
	})
	r.answer.Store(&map[string]any{"success": true, "image_base64": bpPipShot(t, 10), "cursor": map[string]any{"x": .5, "y": .25}})
	r.wait(t, 2)
	r.ui(func() {
		if ps.frame != first {
			t.Error("a moved pointer made another frame")
		}
		if ps.cursor == nil || *ps.cursor != [2]float64{.5, .25} {
			t.Errorf("the pointer is at %v", ps.cursor)
		}
	})
	r.wait(t, 5)
	r.ui(func() {
		if ps.still < 4 || bpPipWait(ps.still) <= bpPipWait(0) {
			t.Errorf("a screen at rest for %d frames is asked for every %v", ps.still, bpPipWait(ps.still))
		}
	})
	r.ui(func() { ps.px = 500 }) // widened: a frame of the new size
	r.wait(t, 2)
	r.ui(func() {
		if ps.frame == first {
			t.Error("a widened panel keeps the picture made for a narrow one")
		}
		first = ps.frame
	})
	r.wait(t, 2)
	r.ui(func() {
		if ps.frame != first {
			t.Error("a widened panel at rest goes on making frames")
		}
	})
	r.answer.Store(&map[string]any{"success": true, "image_base64": bpPipShot(t, 11)})
	r.wait(t, 2)
	r.ui(func() {
		if ps.still > 2 {
			t.Error("a changed screen is still asked for as one at rest")
		}
		if ps.frame == first {
			t.Error("a changed screen keeps the old frame")
		}
	})
	if n := r.a.looks.updates.Load() - before; n != 0 {
		t.Errorf("the main window was built %d times for the panel's frames", n)
	}
}

// TestBpPipPollGoesOnAfterASwitch: an item switched to while a frame of
// the last one is still coming gets its own. Its first poll found the
// other one busy, and no poll came after: the panel waited for ever.
func TestBpPipPollGoesOnAfterASwitch(t *testing.T) {
	r := newBpPipRig(t)
	ps := &r.a.bpS().pip
	r.answer.Store(&map[string]any{"success": true, "image_base64": bpPipShot(t, 10)})
	hold := make(chan struct{})
	r.hold.Store(&hold)
	r.ui(func() { r.a.bpPipPoll(1) })
	for r.asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	r.ui(func() { ps.active = "two"; r.a.bpPipShow() })
	close(hold)
	r.wait(t, 1)
	r.ui(func() {
		if ps.frame == nil {
			t.Error("the item switched to has no frame")
		}
	})
}

// TestBpPipWait: a picture that moves is asked for at the frame rate, one at
// rest at a third of it at the slowest.
func TestBpPipWait(t *testing.T) {
	const f = bpPipFrameMs * time.Millisecond
	for still, want := range map[int]time.Duration{0: f, 3: f, 4: 2 * f, 8: 3 * f, 1000: 3 * f} {
		if got := bpPipWait(still); got != want {
			t.Errorf("after %d still frames: %v, want %v", still, got, want)
		}
	}
}

// TestBpPipLook: two captures of a still page are told from one with a
// single pixel changed, or of another shape.
func TestBpPipLook(t *testing.T) {
	a, b := image.NewRGBA(image.Rect(0, 0, 40, 20)), image.NewRGBA(image.Rect(0, 0, 40, 20))
	if bpPipLook(a) == 0 || bpPipLook(a) != bpPipLook(b) {
		t.Fatal("the same picture looks different")
	}
	b.Set(39, 19, color.Black)
	if bpPipLook(a) == bpPipLook(b) {
		t.Fatal("a changed pixel looks the same")
	}
	if bpPipLook(a) == bpPipLook(image.NewRGBA(image.Rect(0, 0, 20, 40))) {
		t.Fatal("another shape looks the same")
	}
	g := image.NewGray(image.Rect(0, 0, 4, 4))
	if bpPipLook(g) == bpPipLook(g) {
		t.Fatal("a picture it can't read looks still")
	}
}
