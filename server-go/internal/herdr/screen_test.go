package herdr

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// screen.test.ts and hold-park.test.ts, on the Go stream.

func scrParse(s string) any {
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		panic(err)
	}
	return v
}

// scrFake is a herdr that shows screens in turn (the last one repeats) in
// a w×h pane; a non-nil block holds each pane.read until it gets a value.
type scrFake struct {
	mu      sync.Mutex
	screens []any // string or error
	i       int
	calls   []string
	w, h    float64
	block   chan struct{}
	entered chan struct{}
}

func newScrFake(screens ...any) *scrFake { return &scrFake{screens: screens, w: 120, h: 40} }

func (f *scrFake) call(method string, params any, _ time.Duration) (any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, method)
	if method == "pane.layout" {
		w, h := f.w, f.h
		f.mu.Unlock()
		return scrParse(fmt.Sprintf(`{"layout":{"panes":[{"pane_id":"w1:p1","focused":true,"rect":{"x":0,"y":0,"width":%v,"height":%v}}]}}`, w, h)), nil
	}
	next := f.screens[min(f.i, len(f.screens)-1)]
	f.i++
	i, block := f.i, f.block
	f.mu.Unlock()
	if block != nil {
		f.entered <- struct{}{}
		<-block
	}
	if err, ok := next.(error); ok {
		return nil, err
	}
	return scrParse(fmt.Sprintf(`{"type":"pane_read","read":{"pane_id":"w1:p1","text":%q,"revision":%d,"format":"ansi","source":"visible"}}`, next, i)), nil
}

func (f *scrFake) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == method {
			n++
		}
	}
	return n
}

type scrGot struct {
	mu   sync.Mutex
	msgs []*jsonx.Object
}

func (g *scrGot) send(m *jsonx.Object) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.msgs = append(g.msgs, m)
	return true
}

func (g *scrGot) texts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, m := range g.msgs {
		s, _ := ccGet(m.Val("read"), "text").(string)
		out = append(out, s)
	}
	return out
}

func (g *scrGot) len() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.msgs)
}

// scrUntil waits up to 5 s for ok.
func scrUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestScreenStreamPushesChanges(t *testing.T) {
	got := &scrGot{}
	s := NewScreenStream(newScrFake("a", "a", "b", "b", "a").call, "w1:p1", got.send, func(string) {}, 0)
	for k := 0; k < 6; k++ {
		s.Poll()
	}
	if txt := strings.Join(got.texts(), ","); txt != "a,b,a" {
		t.Fatal(txt)
	}
	var seqs []string
	for _, m := range got.msgs {
		seqs = append(seqs, jsonx.ToString(m.Val("seq")))
	}
	if strings.Join(seqs, ",") != "1,2,3" {
		t.Fatal(seqs)
	}
	wantJSON(t, got.msgs[0], `{"type":"screen","seq":1,"read":{"pane_id":"w1:p1","text":"a","revision":1,"format":"ansi","source":"visible"},"cols":120,"rows":40}`)
}

func TestScreenStreamResendsDropped(t *testing.T) {
	got := &scrGot{}
	accept := false
	s := NewScreenStream(newScrFake("a").call, "w1:p1", func(m *jsonx.Object) bool {
		if !accept {
			return false
		}
		return got.send(m)
	}, func(string) {}, 0)
	s.Poll()
	accept = true
	s.Poll()
	s.Poll()
	if got.len() != 1 || jsonx.ToString(got.msgs[0].Val("seq")) != "1" {
		t.Fatal(got.msgs)
	}
}

func TestScreenStreamEnds(t *testing.T) {
	got := &scrGot{}
	var ends []string
	f := newScrFake("a", &RPCError{Code: "herdr_unavailable", Message: "restarting"}, "b", &RPCError{Code: "pane_not_found", Message: "gone"})
	s := NewScreenStream(f.call, "w1:p1", got.send, func(r string) { ends = append(ends, r) }, 0)
	for k := 0; k < 6; k++ {
		s.Poll()
	}
	if txt := strings.Join(got.texts(), ","); txt != "a,b" {
		t.Fatal(txt)
	}
	if strings.Join(ends, ",") != "pane_not_found" {
		t.Fatal(ends)
	}
	// Another error is no end, even one that isn't herdr's.
	s = NewScreenStream(newScrFake(errors.New("timed out")).call, "w1:p1", got.send, func(r string) { t.Fatal(r) }, 0)
	s.Poll()
}

func TestScreenStreamTimer(t *testing.T) {
	f := newScrFake("a")
	s := NewScreenStream(f.call, "w1:p1", func(*jsonx.Object) bool { return true }, func(string) {}, 5*time.Millisecond)
	s.Start()
	scrUntil(t, "ten reads", func() bool { return f.count("pane.read") >= 10 })
	s.Stop()
	reads := f.count("pane.read")
	time.Sleep(30 * time.Millisecond)
	// A read already out when it stopped may still land: at most one more.
	if n := f.count("pane.read"); n > reads+1 {
		t.Fatal(reads, n)
	}
	// The size is read once at the start and then every eighth tick.
	if l := f.count("pane.layout"); float64(l) >= float64(f.count("pane.read"))/4 {
		t.Fatal(l, f.count("pane.read"))
	}
}

func TestScreenStreamCursor(t *testing.T) {
	got := &scrGot{}
	cols := []int{2, 2, 3}
	k := 0
	call := func(method string, params any, _ time.Duration) (any, error) {
		if method == "pane.layout" {
			return scrParse(`{"layout":{"panes":[]}}`), nil
		}
		if ccGet(params, "cursor") != true {
			t.Error("no cursor asked for")
		}
		c := cols[min(k, len(cols)-1)]
		k++
		return scrParse(fmt.Sprintf(`{"read":{"text":"$ ","cursor":{"row":0,"col":%d,"visible":true}}}`, c)), nil
	}
	s := NewScreenStream(call, "w1:p1", got.send, func(string) {}, 0)
	for n := 0; n < 3; n++ {
		s.Poll()
	}
	var cs []string
	for _, m := range got.msgs {
		cs = append(cs, jsonx.MarshalString(m.Val("cursor")))
		if _, ok := m.Get("cols"); ok {
			t.Error("a size no layout gave", m)
		}
	}
	if strings.Join(cs, " ") != `{"row":0,"col":2,"visible":true} {"row":0,"col":3,"visible":true}` {
		t.Fatal(cs)
	}
	// The mouse turned on, the text the same: a change; alt too.
	cur := scrParse(`{"read":{"text":"x","mouse":{"tracking":"any"}}}`)
	s = NewScreenStream(func(m string, _ any, _ time.Duration) (any, error) {
		if m == "pane.layout" {
			return nil, errors.New("no layout")
		}
		return cur, nil
	}, "w1:p1", got.send, func(string) {}, 0)
	n := got.len()
	s.Poll()
	s.Poll()
	cur = scrParse(`{"read":{"text":"x","mouse":{"tracking":"any","sgr":true}}}`)
	s.Poll()
	cur = scrParse(`{"read":{"text":"x","mouse":{"tracking":"any","sgr":true},"alt":true}}`)
	s.Poll()
	s.Poll()
	if got.len()-n != 3 {
		t.Fatal(got.len() - n)
	}
	if k := s.lastCursor; k != "|any,true|alt|0x0" {
		t.Fatal(k)
	}
}

func TestScreenStreamNudge(t *testing.T) {
	f := newScrFake("a", "b", "c", "d")
	got := &scrGot{}
	s := NewScreenStream(f.call, "w1:p1", got.send, func(string) {}, time.Minute)
	s.Nudge([]int{10})
	scrUntil(t, "the nudge's read", func() bool { return got.len() == 1 })
	// A nudge while a read is out reads again right after it.
	f.mu.Lock()
	f.block, f.entered = make(chan struct{}), make(chan struct{})
	f.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.Poll()
		close(done)
	}()
	<-f.entered
	s.Nudge([]int{0})
	scrUntil(t, "the nudge to wait", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.again
	})
	f.mu.Lock()
	block := f.block
	f.block = nil
	f.mu.Unlock()
	close(block)
	<-done
	if txt := strings.Join(got.texts(), ","); txt != "a,b,c" {
		t.Fatal(txt)
	}
	s.Stop()
	s.Nudge([]int{1})
	time.Sleep(20 * time.Millisecond)
	if got.len() != 3 {
		t.Fatal(got.texts())
	}
}

// Input that keeps coming (a touchpad's scroll) doesn't put the read off:
// the screen is read all along, and once more after the last of it
// (Discord: xiaoyumuxi).
func TestScreenStreamNudgedWithoutPause(t *testing.T) {
	var mu sync.Mutex
	reads, input, seen := 0, 0, 0
	s := NewScreenStream(func(m string, _ any, _ time.Duration) (any, error) {
		if m == "pane.layout" {
			return nil, errors.New("no layout")
		}
		mu.Lock()
		defer mu.Unlock()
		reads++
		seen = input
		return scrParse(`{"read":{"text":"x"}}`), nil
	}, "w1:p1", func(*jsonx.Object) bool { return true }, func(string) {}, time.Minute)
	defer s.Stop()
	start := time.Now()
	for time.Since(start) < 600*time.Millisecond {
		mu.Lock()
		input++
		mu.Unlock()
		s.Nudge(nil)
		time.Sleep(8 * time.Millisecond)
	}
	mu.Lock()
	during := reads
	mu.Unlock()
	if during < 8 || during > 26 {
		t.Fatalf("%d reads in 600 ms of input, want one about every 25 ms", during)
	}
	scrUntil(t, "a read after the last input", func() bool { mu.Lock(); defer mu.Unlock(); return seen == input && reads > during })
}

func TestScreenSizeRequest(t *testing.T) {
	c, r, typing, ok := ScreenSizeRequest(`{"type":"size","cols":132,"rows":41}`)
	if c != 132 || r != 41 || typing || !ok {
		t.Fatal(c, r, typing, ok)
	}
	for _, m := range []string{"", "size", `{"type":"size","cols":132}`, `{"type":"size","cols":1.5,"rows":40}`, `{"type":"size","cols":0,"rows":40}`, `{"type":"size","cols":80,"rows":5000}`, `{"type":"keys","cols":80,"rows":24}`, "null", `{"type":"size","cols":"80","rows":24}`} {
		if _, _, _, ok := ScreenSizeRequest(m); ok {
			t.Error(m)
		}
	}
	if c, r, typing, ok := ScreenSizeRequest(`{"type":"size","cols":132,"rows":18,"typing":true}`); c != 132 || r != 18 || !typing || !ok {
		t.Fatal(c, r, typing, ok)
	}
	if _, _, typing, _ := ScreenSizeRequest(`{"type":"size","cols":132,"rows":18,"typing":"yes"}`); typing {
		t.Fatal("typing: yes")
	}
	if !ScreenReleaseRequest(`{"type":"release"}`) {
		t.Fatal("release")
	}
	for _, m := range []string{"", "release", `{"type":"size","cols":80,"rows":24}`, "null", `["release"]`} {
		if ScreenReleaseRequest(m) {
			t.Error(m)
		}
	}
}

func TestScreenStreamResized(t *testing.T) {
	f := newScrFake("a")
	f.w, f.h = 200, 120
	got := &scrGot{}
	s := NewScreenStream(f.call, "w1:p1", got.send, func(string) {}, time.Minute)
	s.Poll()
	f.mu.Lock()
	f.w, f.h = 132, 41
	f.mu.Unlock()
	s.Resized()
	scrUntil(t, "the resized frame", func() bool { return got.len() == 2 })
	s.Stop()
	var sizes []string
	for _, m := range got.msgs {
		sizes = append(sizes, jsonx.ToString(m.Val("cols"))+"x"+jsonx.ToString(m.Val("rows")))
	}
	if strings.Join(sizes, " ") != "200x120 132x41" {
		t.Fatal(sizes)
	}
}

// hpHold is a fake HerdrCoreHold.
type hpHold struct {
	mu     sync.Mutex
	closed int
	sizes  [][2]int
	over   bool
}

func (h *hpHold) Resize(cols, rows int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sizes = append(h.sizes, [2]int{cols, rows})
}

func (h *hpHold) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed++
	h.over = true
}

func (h *hpHold) end() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.over = true
}

func (h *hpHold) Ended() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.over
}

func (h *hpHold) Size() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.sizes) == 0 {
		return 80, 24
	}
	l := h.sizes[len(h.sizes)-1]
	return l[0], l[1]
}

func (h *hpHold) last() string {
	c, r := h.Size()
	return fmt.Sprint(c, "x", r)
}

func TestParkedHolds(t *testing.T) {
	parked := NewParkedHolds(0)
	hold := &hpHold{}
	parked.Park("p1", hold)
	if hold.closed != 0 || parked.Take("p2") != nil || parked.Take("p1") != hold || parked.Take("p1") != nil || hold.closed != 0 {
		t.Fatal("a closed view's hold is kept until the next view takes it")
	}
	// A second view of the pane closing lets go of the older hold.
	a, b := &hpHold{}, &hpHold{}
	parked.Park("p1", a)
	parked.Park("p1", b)
	if a.closed != 1 || b.closed != 0 || parked.Take("p1") != b {
		t.Fatal(a.closed, b.closed)
	}
	// A hold whose terminal ended is dropped.
	hold = &hpHold{}
	parked.Park("p1", hold)
	hold.end()
	if parked.Take("p1") != nil {
		t.Fatal("ended hold taken")
	}
	gone := &hpHold{}
	gone.end()
	parked.Park("p2", gone)
	if parked.Size() != 0 {
		t.Fatal(parked.Size())
	}
	// The oldest past the limit lets go.
	parked = NewParkedHolds(2)
	holds := []*hpHold{{}, {}, {}}
	for i, h := range holds {
		parked.Park(fmt.Sprint("p", i), h)
	}
	if holds[0].closed != 1 || holds[1].closed != 0 || holds[2].closed != 0 || parked.Size() != 2 || parked.Take("p0") != nil {
		t.Fatal(holds[0].closed, parked.Size())
	}
	// Parked again, a pane's hold is the newest.
	parked = NewParkedHolds(2)
	parked.Park("p0", &hpHold{})
	parked.Park("p1", &hpHold{})
	parked.Park("p0", parked.Take("p0"))
	parked.Park("p2", &hpHold{})
	if parked.Take("p1") != nil || parked.Size() != 2 {
		t.Fatal("the pane parked again was let go")
	}
}

func TestViewHold(t *testing.T) {
	// A desktop view's hold is parked when it closes.
	h := &hpHold{}
	var parked []ScreenHold
	v := NewViewHold(func(int, int) *TakenHold { return &TakenHold{Hold: h} }, func(x ScreenHold) { parked = append(parked, x) })
	if !v.Ask(120, 40, false) {
		t.Fatal("not held")
	}
	v.Release()
	if len(parked) != 1 || parked[0] != h || h.closed != 0 {
		t.Fatal(parked, h.closed)
	}
	// A typing phone's own hold lets go, so the viewer before has the size again.
	h, parked = &hpHold{}, nil
	v = NewViewHold(func(int, int) *TakenHold { return &TakenHold{Hold: h} }, func(x ScreenHold) { parked = append(parked, x) })
	v.Ask(120, 18, true)
	v.Ask(120, 16, true)
	if fmt.Sprint(h.sizes) != "[[120 16]]" {
		t.Fatal(h.sizes)
	}
	v.Release()
	if h.closed != 1 || len(parked) != 0 {
		t.Fatal(h.closed, parked)
	}
	// A parked hold a typing phone took goes back to its size and is parked again.
	h, parked = &hpHold{}, nil
	h.Resize(120, 40)
	v = NewViewHold(func(int, int) *TakenHold {
		c, r := h.Size()
		h.Resize(120, 18)
		return &TakenHold{Hold: h, HasBefore: true, BeforeCols: c, BeforeRows: r}
	}, func(x ScreenHold) { parked = append(parked, x) })
	v.Ask(120, 18, true)
	v.Release()
	if h.last() != "120x40" || len(parked) != 1 || h.closed != 0 {
		t.Fatal(h.sizes, parked, h.closed)
	}
	// Released twice (the keyboard went, then the socket closed): once.
	v.Release()
	if len(parked) != 1 {
		t.Fatal(parked)
	}
	// Nothing is held for a pane the old herdr sizes.
	v = NewViewHold(func(int, int) *TakenHold { return nil }, func(ScreenHold) { t.Fatal("parked") })
	if v.Ask(120, 18, true) {
		t.Fatal("held")
	}
	v.Release()
}

// TestScreenNodeSource: the parts of screen.ts, hold-park.ts and index.ts
// this port follows.
func TestScreenNodeSource(t *testing.T) {
	for name, lines := range map[string][]string{
		"screen.ts": {
			"export const SCREEN_POLL_MS = 280;",
			"const LAYOUT_EVERY = 8;",
			"export const NUDGE_DELAYS_MS = [20, 70, 160];",
			"export const RESIZE_NUDGE_DELAYS_MS = [40, 150, 400];",
			"if (this.tick++ % LAYOUT_EVERY === 0 || this.sizeDue) {",
			"if (code === 'pane_not_found' || code === 'not_found') {",
		},
		"hold-park.ts": {"constructor(private readonly max = 32) {}"},
		"index.ts": {
			"const INPUT_METHODS = new Set(['pane.send_text', 'pane.send_keys', 'pane.send_input', 'agent.send_keys']);",
			"ws.close(4400, 'pane required');",
			"if (ws.readyState !== ws.OPEN || ws.bufferedAmount >= 1024 * 1024) return false;",
			"ws.close(4404, end.reason);",
			"terminal ??= svc.viewingTerminal(pane);",
			"if (hold.ask(size.cols, size.rows, size.typing)) stream.resized();",
			"if (!this.core || !isCoreId(paneId)) return null;",
			"return { hold: this.core.client.hold(fromCoreId(paneId), { cols, rows }), before: null };",
		},
	} {
		src := readNodeSource(t, name)
		for _, line := range lines {
			if !strings.Contains(src, line) {
				t.Errorf("%s no longer has %q", name, line)
			}
		}
	}
}
