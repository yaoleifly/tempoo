//go:build e2e

package app

// The herdr chat pane's motion, frame by frame, in the real pane: a
// subagent row coming and going, an attachment tile coming and going, a
// queued message coming and going. Each is sampled at every 16ms frame on
// the tester's clock and compared with framer's curves for origin's
// transitions (hdc_framer_test.go): where the items stand (layout on
// SPRING), their scale (the box's width) and their opacity (their ink).

import (
	"encoding/json"
	"image"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

type hdcMoE2E struct {
	*hdcE2E
	feed  chan any       // what /ws/herdr/chat sends next
	shown time.Time      // the last frame's time, as the view saw it
	t0    time.Time      // when the change under test was first built
	chat  map[string]any // p1's chat page

	keysMu sync.Mutex
	keys   []string // each pane.send_keys, its keys joined by ","
}

func (m *hdcMoE2E) sentKeys() []string {
	m.keysMu.Lock()
	defer m.keysMu.Unlock()
	return append([]string(nil), m.keys...)
}

// hdcMoMux adds routes to hdcMoSetup's host.
var hdcMoMux func(*http.ServeMux)

// hdcMoSetup is hdcE2ESetup with a herdr host whose chat socket sends what
// the test feeds it.
func hdcMoSetup(t *testing.T) *hdcMoE2E {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fx := hdcLoadFixture(t)
	m := &hdcMoE2E{feed: make(chan any, 16)}
	if err := json.Unmarshal(fx.Chats["p1"], &m.chat); err != nil {
		t.Fatal(err)
	}
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/chat", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pane") == "p1" && r.URL.Query().Get("before") == "" {
			js(w, m.chat)
			return
		}
		js(w, map[string]any{"error": map[string]any{"code": "no_session"}})
	})
	mux.HandleFunc("/api/herdr/commands", func(w http.ResponseWriter, r *http.Request) { w.Write(fx.Commands) })
	mux.HandleFunc("/api/herdr/subagent", func(w http.ResponseWriter, r *http.Request) { js(w, map[string]any{"items": []any{}}) })
	mux.HandleFunc("/api/herdr/rpc", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			Params struct {
				Keys []string `json:"keys"`
			} `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&req) == nil && req.Method == "pane.send_keys" {
			m.keysMu.Lock()
			m.keys = append(m.keys, strings.Join(req.Params.Keys, ","))
			m.keysMu.Unlock()
			js(w, map[string]any{"result": map[string]any{}})
			return
		}
		js(w, map[string]any{"result": map[string]any{"read": map[string]any{"text": fx.Screens["p1"]}}})
	})
	if hdcMoMux != nil {
		hdcMoMux(mux)
	}
	mux.HandleFunc("/ws/herdr/chat", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		for {
			select {
			case v := <-m.feed:
				b, _ := json.Marshal(v)
				if c.Write(ctx, websocket.MessageText, b) != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	b := herdr.NewChatBackend("local", srv.URL)
	sel := &hdcSel{HostID: "local", HostName: "This Mac", Backend: b, Pane: fx.pane("p1")}
	hdcTestSelect = func(a *App) *hdcSel { return sel }
	t.Cleanup(func() { hdcTestSelect = nil })
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	view := func(c *ui.Context) {
		m.shown = c.Now()
		pl := a.palette(c)
		cgDocRoot(ui.Box(c).Fill().Background(pl.Background)).Children(func() {
			ui.Column(c.Key("hdc-e2e-main")).Fill().Padding(39, 0, 0, 266).Children(func() {
				a.hdcPane(c, pl)
			})
			if hdcE2EToasts {
				a.toastCards(c, pl)
			}
		})
	}
	hdcSeedFavicon(t)
	tt := ui.NewTester(view, 1280, 820)
	tt.SetScale(2)
	tt.SetRefreshRate(62.5) // a frame each 16ms, as the curves are sampled
	t.Cleanup(a.Close)
	m.hdcE2E = &hdcE2E{a: a, tt: tt, p: p, cur: "p1"}
	return m
}

func (m *hdcMoE2E) state() herdr.ChatState {
	if s := m.a.hdcSt().store; s != nil {
		return s.State()
	}
	return herdr.ChatState{}
}

// send feeds the socket and builds the first frame with what it brought:
// t0 is that frame's time.
func (m *hdcMoE2E) send(t *testing.T, what string, v any, arrived func(herdr.ChatState) bool) {
	t.Helper()
	m.feed <- v
	m.p.until(t, what, 10*time.Second, nil, func() bool { return arrived(m.state()) })
	m.change()
}

// change builds the frame showing what just changed; the frames it asks
// for at once (a measuring frame, then the one showing) run at its time.
func (m *hdcMoE2E) change() {
	m.tt.Invalidate() // as a.update's Window.Update does
	m.tt.Frame()
	m.t0 = m.tt.Now()
}

// moTrack is one thing followed frame by frame: its box and its ink at
// each frame, and its box and picture before the change and once settled.
type moTrack struct {
	label string
	pick  func([]ui.Rect) (ui.Rect, bool)
	at    []time.Duration
	rects []ui.Rect
	seen  []bool
	inks  []float64 // over the part no other track covers (crops)
	crops []moCrop
	// before and final: the box and the screen before the change, and
	// once everything settled.
	before, final       ui.Rect
	beforeImg, finalImg *image.RGBA
	// copy: once not found, it is a leaving copy standing where it stood
	// (mygo's Exit copies are pictures, with no labels to find): its ink
	// is read there.
	copy bool
}

// moCrop is a part of a box, as fractions of it; ok false when no part of
// it stands clear of the others.
type moCrop struct {
	x0, x1, y0, y1 float32
	ok             bool
}

func (c moCrop) of(r ui.Rect) ui.Rect {
	return ui.Rect{X: r.X + c.x0*r.W, Y: r.Y + c.y0*r.H, W: (c.x1 - c.x0) * r.W, H: (c.y1 - c.y0) * r.H}
}

// moClear is the larger part of r that o does not cover, cut along x when
// o spans r's height, along y when it spans its width.
func moClear(c moCrop, r, o ui.Rect) moCrop {
	if !c.ok {
		return c
	}
	cr := c.of(r)
	if o.X >= cr.X+cr.W || o.X+o.W <= cr.X || o.Y >= cr.Y+cr.H || o.Y+o.H <= cr.Y {
		return c
	}
	frac := func(v, a, l float32) float32 { return (v - a) / l }
	switch {
	case o.Y <= cr.Y && o.Y+o.H >= cr.Y+cr.H:
		l, rt := o.X-cr.X, cr.X+cr.W-(o.X+o.W)
		if l >= rt {
			c.x1 = frac(o.X, r.X, r.W)
		} else {
			c.x0 = frac(o.X+o.W, r.X, r.W)
		}
	case o.X <= cr.X && o.X+o.W >= cr.X+cr.W:
		t, b := o.Y-cr.Y, cr.Y+cr.H-(o.Y+o.H)
		if t >= b {
			c.y1 = frac(o.Y, r.Y, r.H)
		} else {
			c.y0 = frac(o.Y+o.H, r.Y, r.H)
		}
	default:
		c.ok = false
	}
	if c.x1-c.x0 < .25 || c.y1-c.y0 < .25 {
		c.ok = false
	}
	return c
}

// moInk is how far the most inked pixel of r stands from r's top-left
// corner, where the background shows: against the same part of the item
// fully shown, its opacity.
func moInk(img *image.RGBA, r ui.Rect) float64 {
	at := func(x, y int) (float64, float64, float64) {
		px := img.RGBAAt(x, y)
		return float64(px.R), float64(px.G), float64(px.B)
	}
	x0, y0 := int(r.X*2)+1, int(r.Y*2)+1
	br, bg, bb := at(x0, y0)
	best := 0.0
	for y := y0; y < int((r.Y+r.H)*2)-1; y++ {
		for x := x0; x < int((r.X+r.W)*2)-1; x++ {
			cr, cg, cb := at(x, y)
			best = max(best, (math.Abs(cr-br)+math.Abs(cg-bg)+math.Abs(cb-bb))/3)
		}
	}
	return best
}

func moSnap(tt *ui.Tester) *image.RGBA {
	src := tt.Image()
	img := image.NewRGBA(src.Rect)
	copy(img.Pix, src.Pix)
	return img
}

// track starts following label: its box and the screen now.
func (m *hdcMoE2E) track(label string, pick func([]ui.Rect) (ui.Rect, bool)) *moTrack {
	tr := &moTrack{label: label, pick: pick}
	tr.before, _ = m.find(tr)
	tr.beforeImg = moSnap(m.tt)
	return tr
}

// moWidest picks the widest box with the label: a row's button over the
// text inside it.
func moWidest(rs []ui.Rect) (ui.Rect, bool) {
	var best ui.Rect
	for _, r := range rs {
		if r.W > best.W {
			best = r
		}
	}
	return best, len(rs) > 0
}

func moFirst(rs []ui.Rect) (ui.Rect, bool) {
	if len(rs) == 0 {
		return ui.Rect{}, false
	}
	return rs[0], true
}

func (m *hdcMoE2E) find(tr *moTrack) (ui.Rect, bool) {
	pick := tr.pick
	if pick == nil {
		pick = moFirst
	}
	return pick(m.tt.FindAll(tr.label))
}

// sample advances n frames of 16ms, noting each track's box and ink, then
// lets everything settle and notes where each ended.
func (m *hdcMoE2E) sample(n int, tracks ...*moTrack) {
	for i := 0; i < n; i++ {
		m.drain()
		m.tt.Advance(16 * time.Millisecond)
		img := m.tt.Image()
		rs := make([]ui.Rect, len(tracks))
		oks := make([]bool, len(tracks))
		for j, tr := range tracks {
			rs[j], oks[j] = m.find(tr)
		}
		for j, tr := range tracks {
			crop := moCrop{0, 1, 0, 1, oks[j]}
			if !oks[j] && tr.copy {
				rs[j], crop.ok = tr.before, true
			}
			for k := range tracks {
				if k != j && oks[k] {
					// With room for the other's own box round its label
					// (a bubble's padding and border).
					o := rs[k]
					crop = moClear(crop, rs[j], ui.Rect{X: o.X - 12, Y: o.Y - 12, W: o.W + 24, H: o.H + 24})
				}
			}
			ink := 0.0
			if crop.ok {
				ink = moInk(img, crop.of(rs[j]))
			}
			tr.at = append(tr.at, m.shown.Sub(m.t0))
			tr.rects = append(tr.rects, rs[j])
			tr.seen = append(tr.seen, oks[j])
			tr.crops = append(tr.crops, crop)
			tr.inks = append(tr.inks, ink)
		}
	}
	m.idle(1200 * time.Millisecond)
	for _, tr := range tracks {
		tr.final, _ = m.find(tr)
		tr.finalImg = moSnap(m.tt)
	}
}

func (m *hdcMoE2E) rect(t *testing.T, label string, pick func([]ui.Rect) (ui.Rect, bool)) ui.Rect {
	t.Helper()
	if pick == nil {
		pick = moFirst
	}
	r, ok := pick(m.tt.FindAll(label))
	if !ok {
		t.Fatalf("%q not shown; texts: %s", label, strings.Join(m.tt.Texts(), " | "))
	}
	return r
}

// moSpan checks a shown box against where it should stand, [lo, hi) along
// the axis: both ends, or, when a container clips the box, one end.
func moSpan(r ui.Rect, lo, hi float64, alongX bool, tol float64) (got float64, ok bool) {
	a, b := float64(r.Y), float64(r.Y+r.H)
	if alongX {
		a, b = float64(r.X), float64(r.X+r.W)
	}
	if math.Abs((b-a)-(hi-lo)) <= tol {
		return (a + b) / 2, math.Abs((a+b)/2-(lo+hi)/2) <= tol
	}
	// Clipped: the end standing clear of the clip is where it should be.
	if math.Abs(a-lo) <= tol {
		return a, b < hi
	}
	return b, math.Abs(b-hi) <= tol && a > lo
}

// moGlide checks a box sliding from where it stood to where it ends on
// framer's SPRING, starting start after the change: along y, or x.
func moGlide(t *testing.T, what string, tr *moTrack, start time.Duration, alongX bool) {
	t.Helper()
	pos := func(r ui.Rect) (float64, float64) {
		if alongX {
			return float64(r.X), float64(r.W)
		}
		return float64(r.Y), float64(r.H)
	}
	a, size := pos(tr.before)
	b, _ := pos(tr.final)
	if math.Abs(a-b) < 4 {
		t.Fatalf("%s: %s stood at %.1f and ends at %.1f; want it moved", what, tr.label, a, b)
	}
	bad := 0
	for i, at := range tr.at {
		if !tr.seen[i] {
			bad++
			t.Errorf("%s: %s not shown at %v", what, tr.label, at)
			continue
		}
		want := b + (a-b)*(1-fmSpring(350*time.Millisecond, 0, at-start))
		if got, ok := moSpan(tr.rects[i], want, want+size, alongX, .35); !ok {
			bad++
			t.Errorf("%s: %s at %v: %.2f, framer %.2f (%.1f→%.1f)", what, tr.label, at, got, want, a, b)
		}
	}
	if bad == 0 {
		t.Logf("%s: %s glided %.1f→%.1f on framer's SPRING, %d frames", what, tr.label, a, b, len(tr.at))
	}
}

// moCurve gives an item's opacity, scale and y (unscaled px) at a time.
type moCurve func(time.Duration) (o, s, y float64)

// moPresence checks an item coming (against its settled box) or going
// (against its box before): its scale (its width), its opacity (its ink
// over the part no other item covers, against the same part fully shown)
// and, when oy >= 0, where it stands: scaled about the point oy down its
// height, then moved by y. Frames past until are left out.
func moPresence(t *testing.T, what string, tr *moTrack, going bool, curve moCurve, oy float64, until time.Duration) {
	t.Helper()
	ref, refImg := tr.final, tr.finalImg
	if going {
		ref, refImg = tr.before, tr.beforeImg
	}
	bad, inked := 0, 0
	for i, at := range tr.at {
		if at > until {
			break
		}
		o, s, y := curve(at)
		if !tr.seen[i] && tr.copy && tr.crops[i].ok {
			// The copy: its opacity only.
			if full := moInk(refImg, tr.crops[i].of(ref)); full > 20 {
				inked++
				if g := tr.inks[i] / full; math.Abs(g-o) > .1 {
					bad++
					t.Errorf("%s: %s's copy at %v: opacity %.3f, framer %.3f", what, tr.label, at, g, o)
				}
			}
		}
		if !tr.seen[i] && !tr.copy {
			if o > .03 {
				bad++
				t.Errorf("%s: %s not shown at %v, framer's opacity %.3f", what, tr.label, at, o)
			}
			continue
		}
		r := tr.rects[i]
		if !tr.seen[i] {
			continue
		}
		gs := float64(r.W / ref.W)
		fail := math.Abs(gs-s) > .006
		gy, wy := 0.0, 0.0
		if oy >= 0 {
			h := float64(ref.H)
			wy = float64(ref.Y) + oy*h*(1-s) + y
			var ok bool
			gy, ok = moSpan(r, wy, wy+h*s, false, .35)
			fail = fail || !ok
		}
		gink := -1.0
		if c := tr.crops[i]; c.ok && float64(r.H) > float64(ref.H)*s-.5 {
			if full := moInk(refImg, c.of(ref)); full > 20 {
				gink = tr.inks[i] / full
				inked++
				fail = fail || math.Abs(gink-o) > .1
			}
		}
		if fail {
			bad++
			t.Errorf("%s: %s at %v: scale %.4f top %.2f opacity %.3f, framer %.4f %.2f %.3f", what, tr.label, at, gs, gy, gink, s, wy, o)
		}
	}
	if bad == 0 {
		t.Logf("%s: %s on framer's curve, %d frames (opacity read on %d)", what, tr.label, len(tr.at), inked)
	}
}

func moToolItem(id, desc, kind string, done bool) map[string]any {
	return map[string]any{"id": id, "kind": "tool", "time": "2026-11-02T10:00:20Z", "tool": map[string]any{
		"id": id, "name": "Agent", "summary": desc, "done": done,
		"input": map[string]any{"description": desc, "subagent_type": kind, "prompt": desc}}}
}

func (m *hdcMoE2E) open(t *testing.T) {
	t.Helper()
	m.p.until(t, "transcript", 20*time.Second, m.tt, func() bool { return m.tt.HasText("Keep the ledger merge-only") })
	m.tt.Move(640, 5)
	m.idle(1500 * time.Millisecond)
}

// TestE2EHdcMotionSubagents: a subagent starting adds a row at the card's
// foot (MORPH after its delay) while the rows over it rise on SPRING; one
// finishing fades and shrinks in place (0.18s easeOut), then the rows over
// it come down on SPRING. The card clips them, as origin's overflow-hidden.
func TestE2EHdcMotionSubagents(t *testing.T) {
	m := hdcMoSetup(t)
	m.open(t)
	if err := m.tt.Click("2 subagents working"); err != nil {
		t.Fatal(err)
	}
	m.idle(1500 * time.Millisecond)
	shot(t, m.tt, "motion-subagents-open")
	row := func(s string) *moTrack { return m.track(s, moWidest) }

	// A third starts.
	t4, t5, t6 := row("Check other listeners"), row("Run the ledger tests"), row("Bench the relay")
	m.send(t, "t6", map[string]any{"type": "items", "end": 10, "items": []any{moToolItem("t6", "Bench the relay", "Explore", false)}},
		func(st herdr.ChatState) bool { return len(st.Items) == 9 })
	m.sample(36, t4, t5, t6)
	shot(t, m.tt, "motion-subagents-added")
	moGlide(t, "row added", t4, 0, false)
	moGlide(t, "row added", t5, 0, false)
	moPresence(t, "row added", t6, false, func(at time.Duration) (float64, float64, float64) {
		p := fmSpring(460*time.Millisecond, .16, at-120*time.Millisecond)
		return math.Min(p, 1), .97 + .03*p, 8 * (1 - p)
	}, 1, time.Second)

	// The second finishes.
	t4, t5, t6 = row("Check other listeners"), row("Run the ledger tests"), row("Bench the relay")
	done := moToolItem("t5", "Run the ledger tests", "general-purpose", true)
	m.send(t, "t5 done", map[string]any{"type": "items", "end": 10, "items": []any{done}}, func(st herdr.ChatState) bool {
		for _, it := range st.Items {
			if it.ID == "t5" && it.Tool != nil {
				return it.Tool.Done
			}
		}
		return false
	})
	m.sample(36, t4, t5, t6)
	shot(t, m.tt, "motion-subagents-done")
	moPresence(t, "row leaving", t5, true, func(at time.Duration) (float64, float64, float64) {
		p := fmTween(180*time.Millisecond, fmEaseOut, at)
		return 1 - p, 1 - .03*p, 0
	}, 1, 175*time.Millisecond)
	// In the flow till gone: the row over it stands, then comes down.
	moGlide(t, "row gone", t4, 180*time.Millisecond, false)
	for i, at := range t6.at {
		if t6.rects[i] != t6.before {
			t.Errorf("row gone: the row under it moved at %v, %v→%v; want it standing (the card stands on its foot)", at, t6.before, t6.rects[i])
			break
		}
	}
}

// TestE2EHdcMotionAttachments: a tile coming first (ITEM's timing from
// scale .9) is laid out unseen for a frame, then the tiles after it slide
// over on SPRING; removed, it pops out of the flow (LEAVE) as they slide
// back.
func TestE2EHdcMotionAttachments(t *testing.T) {
	m := hdcMoSetup(t)
	m.open(t)
	d := m.a.hdcSt().draft("local:p1")
	d.atts = []*hdcAtt{{id: "a", name: "alpha.txt", path: "/tmp/alpha.txt"}, {id: "b", name: "beta.txt", path: "/tmp/beta.txt"}}
	m.tt.Frame()
	m.idle(1500 * time.Millisecond)
	ta, tb, tg := m.track("alpha.txt", nil), m.track("beta.txt", nil), m.track("gamma.txt", nil)
	d.atts = append([]*hdcAtt{{id: "g", name: "gamma.txt", path: "/tmp/gamma.txt"}}, d.atts...)
	m.change()
	m.sample(30, ta, tb, tg)
	shot(t, m.tt, "motion-atts-added")
	moGlide(t, "tile added", ta, 0, true)
	moGlide(t, "tile added", tb, 0, true)
	moPresence(t, "tile added", tg, false, func(at time.Duration) (float64, float64, float64) {
		p := fmTween(220*time.Millisecond, fmEaseOutQuint, at)
		return p, .9 + .1*p, 0
	}, -1, time.Second)

	ta, tb, tg = m.track("alpha.txt", nil), m.track("beta.txt", nil), m.track("gamma.txt", nil)
	d.atts = hdcDropAtt(d.atts, "g")
	m.change()
	m.sample(30, ta, tb, tg)
	shot(t, m.tt, "motion-atts-removed")
	moGlide(t, "tile removed", ta, 0, true)
	moGlide(t, "tile removed", tb, 0, true)
	moPresence(t, "tile removed", tg, true, func(at time.Duration) (float64, float64, float64) {
		p := fmTween(140*time.Millisecond, fmEaseOutQuint, at)
		return 1 - p, 1 - .1*p, 0
	}, -1, 135*time.Millisecond)
}

// TestE2EHdcMotionQueued: the stack RISEs in with its first message; a
// second comes as ITEM at its foot (the transcript is shorter than the
// pane, so nothing over it moves); the first taken in pops out (LEAVE) as
// the second rises into its place on SPRING.
func TestE2EHdcMotionQueued(t *testing.T) {
	m := hdcMoSetup(t)
	m.open(t)
	q := func(ids ...string) []any {
		var out []any
		for _, id := range ids {
			out = append(out, map[string]any{"id": id, "text": map[string]string{"q1": "Then run the tests", "q2": "And bump the version"}[id]})
		}
		return out
	}
	n := func(k int) func(herdr.ChatState) bool {
		return func(st herdr.ChatState) bool { return len(st.Queued) == k }
	}

	t1 := m.track("Then run the tests", nil)
	m.send(t, "q1", map[string]any{"type": "queued", "queued": q("q1")}, n(1))
	m.sample(20, t1)
	shot(t, m.tt, "motion-queued-1")
	// RISE: y 8 → 0 over ENTER.
	moPresence(t, "stack in", t1, false, func(at time.Duration) (float64, float64, float64) {
		p := fmTween(220*time.Millisecond, fmEaseOutQuint, at)
		return p, 1, 8 * (1 - p)
	}, .5, time.Second)

	t1, t2 := m.track("Then run the tests", nil), m.track("And bump the version", nil)
	m.send(t, "q2", map[string]any{"type": "queued", "queued": q("q1", "q2")}, n(2))
	m.sample(30, t1, t2)
	shot(t, m.tt, "motion-queued-2")
	// The transcript fitted the pane until this message: the view goes
	// along by what is now past the bottom, a few points, and no more.
	stands := t1.before
	stands.Y -= m.a.hdcSt().pane(hdcTestSelect(m.a)).scroll.MaxY
	// It goes there in a glide.
	last := t1.before.Y
	for i, at := range t1.at {
		if y := t1.rects[i].Y; t1.rects[i].X != stands.X || y > last+.5 || y < stands.Y-.5 {
			t.Errorf("queued added: the first moved at %v, %v→%v; want it to go to %v", at, t1.before, t1.rects[i], stands)
			break
		}
		last = t1.rects[i].Y
	}
	if d := last - stands.Y; d > .5 {
		t.Errorf("queued added: the first came to rest at %v, want %v", last, stands.Y)
	}
	// The second waits for the first to make room.
	moPresence(t, "queued added", t2, false, func(at time.Duration) (float64, float64, float64) {
		p := fmTween(220*time.Millisecond, fmEaseOutQuint, max(0, at-hdcQueuedRoom))
		return p, .97 + .03*p, 0
	}, -1, time.Second)

	t1, t2 = m.track("Then run the tests", nil), m.track("And bump the version", nil)
	m.send(t, "q1 taken", map[string]any{"type": "queued", "queued": q("q2")}, n(1))
	m.sample(30, t1, t2)
	shot(t, m.tt, "motion-queued-taken")
	moGlide(t, "queued taken", t2, 0, false)
	moPresence(t, "queued taken", t1, true, func(at time.Duration) (float64, float64, float64) {
		p := fmTween(140*time.Millisecond, fmEaseOutQuint, at)
		return 1 - p, 1 - .03*p, 0
	}, -1, 135*time.Millisecond)
}

// TestE2EHdcQueuedSendNow: the queued stack's Send now presses Claude
// Code's send-now key in the agent's pane (Discord: xy).
func TestE2EHdcQueuedSendNow(t *testing.T) {
	m := hdcMoSetup(t)
	m.open(t)
	m.send(t, "q1", map[string]any{"type": "queued", "queued": []any{map[string]any{"id": "q1", "text": "Then run the tests"}}},
		func(st herdr.ChatState) bool { return len(st.Queued) == 1 })
	m.until(t, "send now shown", func() bool { return m.tt.HasText("Send now") })
	shot(t, m.tt, "queued-send-now")
	if err := m.tt.Click("Send now"); err != nil {
		t.Fatal(err)
	}
	m.until(t, "send-now key", func() bool { return len(m.sentKeys()) > 0 })
	if got := m.sentKeys(); len(got) != 1 || got[0] != "ctrl+x,ctrl+s" {
		t.Fatalf("keys sent: %q; want one ctrl+x,ctrl+s", got)
	}
	// A second press while the first is on its way sends nothing more.
	m.tt.Click("Send now")
	m.idle(300 * time.Millisecond)
	if got := m.sentKeys(); len(got) != 1 {
		t.Fatalf("a second press sent again: %q", got)
	}
}

// TestE2EHdcQueuedEdit: Edit on the queued stack takes what waits back out of
// the agent and puts it in the box, ahead of what was typed there.
func TestE2EHdcQueuedEdit(t *testing.T) {
	var mu sync.Mutex
	var took []string
	answer := map[string]any{"ok": true, "text": "Then run teh tests\nAnd bump the version"}
	hdcMoMux = func(mux *http.ServeMux) {
		mux.HandleFunc("/api/herdr/queue/take", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			defer mu.Unlock()
			took = append(took, body["pane_id"])
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(answer)
		})
		mux.HandleFunc("/api/herdr/file", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("path") != "/data/uploads/1.png" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			png.Encode(w, image.NewNRGBA(image.Rect(0, 0, 8, 8)))
		})
	}
	hdcE2EToasts = true
	t.Cleanup(func() { hdcMoMux, hdcE2EToasts = nil, false })
	m := hdcMoSetup(t)
	m.open(t)
	say := func(name string, editable ...any) {
		t.Helper()
		var q []any
		for i, text := range []string{"Then run teh tests", "And bump the version"}[:len(editable)] {
			e := map[string]any{"id": "q" + string(rune('1'+i)), "text": text}
			if editable[i] == true {
				e["editable"] = true
			}
			q = append(q, e)
		}
		m.send(t, name, map[string]any{"type": "queued", "queued": q}, func(st herdr.ChatState) bool {
			return len(st.Queued) == len(q) && !slices.ContainsFunc(st.Queued, func(x herdr.QueuedMessage) bool { return x.Editable != (editable[0] == true) && x.ID == "q1" })
		})
	}
	// The queue's own Edit, beside Send now: a tool in the chat has the name too.
	edit := func() (ui.Rect, bool) {
		if now, ok := m.tt.Find("Send now"); ok {
			for _, r := range m.tt.FindAll("Edit") {
				if r.X > now.X && r.Y < now.Y+now.H && r.Y+r.H > now.Y {
					return r, true
				}
			}
		}
		return ui.Rect{}, false
	}
	shown := func() bool { _, ok := edit(); return ok }
	press := func() {
		t.Helper()
		r, ok := edit()
		if !ok {
			t.Fatal("no Edit to press")
		}
		m.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(took) }

	// A host that doesn't say so can't: no Edit. Nor with one that is stuck.
	say("old host", false, false)
	m.until(t, "send now shown", func() bool { return m.tt.HasText("Send now") })
	if shown() {
		t.Fatal("Edit on a queue that can't be taken back")
	}
	say("one stuck", true, false)
	m.idle(100 * time.Millisecond)
	if shown() {
		t.Fatal("Edit on a queue with a message that can't be taken back")
	}

	say("both", true, true)
	m.until(t, "edit shown", shown)
	d := m.a.hdcSt().draft(m.a.hdcSt().pane(hdcTestSelect(nil)).key)
	d.text = "half a thought"
	m.idle(100 * time.Millisecond)
	shot(t, m.tt, "queued-edit")
	press()
	m.until(t, "the words in the box", func() bool { return d.text != "half a thought" })
	if want := "Then run teh tests\nAnd bump the version\n\nhalf a thought"; d.text != want || d.sending || count() != 1 || took[0] != "p1" {
		t.Fatalf("box %q, sending %v, took %v", d.text, d.sending, took)
	}
	say("gone")
	m.idle(400 * time.Millisecond)
	if m.tt.HasText("2 queued") {
		t.Fatal("still shown as queued")
	}
	shot(t, m.tt, "queued-edit-box")
	m.tt.Type("!")
	m.idle(100 * time.Millisecond)
	if !strings.HasPrefix(d.text, "Then run teh tests\nAnd bump the version!") {
		t.Fatalf("the caret isn't at the end of what came back: %q", d.text)
	}

	// The files sent with them are attached again.
	mu.Lock()
	answer = map[string]any{"ok": true, "text": "", "attachments": []any{"/data/uploads/1.png", "/data/uploads/2/notes on it.pdf"}}
	mu.Unlock()
	was := d.text
	say("with files", true, true)
	m.until(t, "edit back", shown)
	press()
	m.until(t, "the files in the box", func() bool { return len(d.atts) == 2 && d.atts[0].thumb != nil })
	if d.text != was || !d.canSend() || hdcJoinMessage(d.atts, "x") != `/data/uploads/1.png "/data/uploads/2/notes on it.pdf" x` {
		t.Fatalf("box %q, sends %q", d.text, hdcJoinMessage(d.atts, "x"))
	}
	say("gone too")
	m.idle(400 * time.Millisecond)
	shot(t, m.tt, "queued-edit-files")

	// Taken in just before: the box stays as it is, and a word says why.
	mu.Lock()
	answer = map[string]any{"error": map[string]any{"code": "queue_empty", "message": "x"}}
	mu.Unlock()
	say("again", true, true)
	m.until(t, "edit back", shown)
	press()
	m.until(t, "said", func() bool {
		return slices.ContainsFunc(m.tt.Texts(), func(s string) bool { return strings.HasPrefix(s, "The agent already has this message") })
	})
	if d.text != was || len(d.atts) != 2 || d.sending {
		t.Fatalf("box %q, sending %v", d.text, d.sending)
	}
	shot(t, m.tt, "queued-edit-late")
}

// TestE2EHdcAgyQueuedSendNow: agy's waiting messages carry the key its
// screen names; Send now presses that, and is away once the message is on its
// way in (Discord: xiaoyumuxi).
func TestE2EHdcAgyQueuedSendNow(t *testing.T) {
	m := hdcMoSetup(t)
	hdcTestSelect(nil).Pane.Agent = "agy"
	m.open(t)
	say := func(name string, keys ...any) {
		t.Helper()
		last := map[string]any{"id": "q2", "text": "Then run the tests"}
		if keys != nil {
			last["send_keys"] = keys
		}
		m.send(t, name, map[string]any{"type": "queued", "queued": []any{map[string]any{"id": "q1", "text": "Read the notes"}, last}},
			func(st herdr.ChatState) bool { return len(st.Queued) == 2 && len(st.Queued[1].SendKeys) == len(keys) })
	}
	say("waiting", "alt+m")
	m.until(t, "send now shown", func() bool { return m.tt.HasText("Send now") })
	shot(t, m.tt, "queued-send-now-agy")
	if err := m.tt.Click("Send now"); err != nil {
		t.Fatal(err)
	}
	m.until(t, "send-now key", func() bool { return len(m.sentKeys()) > 0 })
	if got := m.sentKeys(); len(got) != 1 || got[0] != "alt+m" {
		t.Fatalf("keys sent: %q; want one alt+m", got)
	}
	say("sending")
	m.until(t, "send now gone", func() bool { return !m.tt.HasText("Send now") })
	if !m.tt.HasText("Then run the tests") {
		t.Fatal("the messages on their way are gone")
	}
}
