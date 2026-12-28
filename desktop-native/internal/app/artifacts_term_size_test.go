package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// artTermSizeRig is an App whose server keeps the terminals it was asked
// for, with the dock closed.
type artTermSizeRig struct {
	a  *App
	s  *artState
	tt *ui.Tester

	mu      sync.Mutex
	created []map[string]any
}

func newArtTermSizeRig(t *testing.T) *artTermSizeRig {
	t.Helper()
	r := &artTermSizeRig{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if q.URL.Path == "/api/terminal/create" {
			var body map[string]any
			_ = json.NewDecoder(q.Body).Decode(&body)
			r.mu.Lock()
			r.created = append(r.created, body)
			n := len(r.created)
			r.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"sessionId": "s" + itoa(n)})
			return
		}
		if strings.HasPrefix(q.URL.Path, "/api/terminal") {
			_, _ = w.Write([]byte("[]"))
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	r.a, _ = liveApp()
	r.a.client = api.NewClient(srv.URL)
	r.tt = ui.NewTester(r.a.View, 1300, 800)
	r.frames(3)
	r.s = r.a.artS()
	r.s.wsID, r.s.threadID = "w1", r.a.current
	return r
}

func (r *artTermSizeRig) frames(n int) {
	for range n {
		r.tt.Advance(16 * time.Millisecond)
		r.tt.Frame()
	}
}

// until draws frames until ok.
func (r *artTermSizeRig) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); r.frames(1) {
		if time.Now().After(end) {
			t.Fatalf("no %s: created %v, loading %v", what, r.asked(), r.s.term.loading)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (r *artTermSizeRig) asked() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.created...)
}

// sameAsDrawn says every terminal asked for came with the grid the tab
// then draws it at.
func (r *artTermSizeRig) sameAsDrawn(t *testing.T) {
	t.Helper()
	r.until(t, "drawn terminal", func() bool {
		ss := r.s.term.activeSession()
		return ss != nil && ss.fitCols > 0 && !r.a.artDockAnimating()
	})
	ss := r.s.term.activeSession()
	if ss.fitCols == 80 && ss.fitRows == 24 {
		t.Fatal("the dock holds the default grid: the test shows nothing")
	}
	for _, b := range r.asked() {
		if b["cols"] != float64(ss.fitCols) || b["rows"] != float64(ss.fitRows) {
			t.Fatalf("asked for %vx%v, drawn at %dx%d", b["cols"], b["rows"], ss.fitCols, ss.fitRows)
		}
	}
}

// The terminal the tab opens by itself, while the dock still slides in, and
// one from the + button start at the size they are drawn at (Discord:
// wankeycheng, postmortem 670).
func TestArtTermStartsAtItsSize(t *testing.T) {
	r := newArtTermSizeRig(t)
	r.a.artOpen(artTabTerminal)
	r.until(t, "first terminal", func() bool { return len(r.asked()) == 1 })
	r.sameAsDrawn(t)
	r.a.artTermCreate(r.s)
	r.until(t, "second terminal", func() bool { return len(r.asked()) == 2 && len(r.s.term.sessions) == 2 })
	r.sameAsDrawn(t)
}

// A project action opens the tab and its terminal in one go: the terminal
// waits for the tab to be laid out.
func TestArtTermActionStartsAtItsSize(t *testing.T) {
	r := newArtTermSizeRig(t)
	r.a.ux35RunBound(ux35Action{Name: "dev", Command: "true"})
	if n := len(r.asked()); n != 0 {
		t.Fatalf("%d terminals before the tab was laid out", n)
	}
	r.until(t, "the action's terminal", func() bool {
		for _, b := range r.asked() {
			if b["name"] == "dev" {
				return true
			}
		}
		return false
	})
	r.sameAsDrawn(t)
}

// A tab that never comes on screen still gets its terminal, at the server's
// own size.
func TestArtTermSizedWithoutATab(t *testing.T) {
	a, _ := liveApp()
	st := &a.artS().term
	got := make(chan [2]int, 1)
	a.artTermSized(st, func(cols, rows int) { got <- [2]int{cols, rows} })
	select {
	case g := <-got:
		if g != [2]int{} {
			t.Fatalf("grid %v", g)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("never made")
	}
}
