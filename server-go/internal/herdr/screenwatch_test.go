package herdr

import (
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// scrWatch is a CoreWatch whose screen the test draws.
type scrWatch struct {
	mu      sync.Mutex
	rows    []string
	err     error
	reads   int
	closed  bool
	changed func()
}

func (w *scrWatch) Read(time.Duration) (CoreScreenRead, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reads++
	if w.err != nil {
		return CoreScreenRead{}, w.err
	}
	return CoreScreenRead{Data: strings.Join(w.rows, "\r\n"), Cols: 40, Rows: 10}, nil
}

func (w *scrWatch) Close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
}

func (w *scrWatch) draw(rows ...string) {
	w.mu.Lock()
	w.rows = rows
	w.mu.Unlock()
	w.changed()
}

func (w *scrWatch) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reads
}

// scrView is a client that takes patches: the screen it shows.
type scrView struct {
	t       *testing.T
	mu      sync.Mutex
	seq     float64
	text    string
	shown   []string
	patches int
	drop    int // frames to refuse
}

func (v *scrView) send(m *jsonx.Object) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.drop > 0 {
		v.drop--
		return false
	}
	rd := m.Val("read")
	if p, ok := m.Get("patch"); ok {
		if base := m.Val("base"); base != v.seq {
			v.t.Errorf("a patch on %v, the last screen is %v", base, v.seq)
		}
		if _, ok := objOf(rd).Get("text"); ok {
			v.t.Error("a patch with the whole text")
		}
		text, ok := ScreenPatched(v.text, p.([]any))
		if !ok {
			v.t.Errorf("a patch that doesn't fit: %v", p)
		}
		v.text = text
		v.patches++
	} else {
		v.text, _ = ccGet(rd, "text").(string)
	}
	v.seq, _ = m.Val("seq").(float64)
	v.shown = append(v.shown, v.text)
	return true
}

func (v *scrView) last() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.text
}

func scrWatched(t *testing.T, w *scrWatch, call func(string, any, time.Duration) (any, error), send func(*jsonx.Object) bool, onEnd func(string)) (*ScreenStream, *int) {
	if call == nil {
		call = func(m string, _ any, _ time.Duration) (any, error) {
			t.Error("asked for", m)
			return nil, errors.New("no")
		}
	}
	s := NewScreenStream(call, "w1:p1", send, onEnd, 0)
	s.patches = true
	opened := new(int)
	s.Watch(func(changed func()) screenWatch {
		*opened++
		w.changed = changed
		return w
	})
	t.Cleanup(s.Stop)
	return s, opened
}

// Every step of a spinner shows, a resting pane is not read, and what goes
// over the socket is the row that changed.
func TestWatchedScreen(t *testing.T) {
	w := &scrWatch{rows: []string{"a", "b", "0"}}
	v := &scrView{t: t}
	s, _ := scrWatched(t, w, nil, v.send, func(r string) { t.Error("ended", r) })
	s.Start()
	scrUntil(t, "the first screen", func() bool { return v.last() != "" })
	for i := 1; i <= 12; i++ {
		at := time.Now()
		w.draw("a", "b", fmt.Sprint(i))
		scrUntil(t, "a step", func() bool { return strings.HasSuffix(v.last(), fmt.Sprint(i)) })
		if d := time.Since(at); d > 200*time.Millisecond {
			t.Error("a step after", d)
		}
		time.Sleep(time.Until(at.Add(45 * time.Millisecond)))
	}
	v.mu.Lock()
	if len(v.shown) != 13 || v.patches != 12 {
		t.Error(len(v.shown), "screens,", v.patches, "patches")
	}
	v.mu.Unlock()
	reads := w.count()
	time.Sleep(400 * time.Millisecond)
	if n := w.count(); n != reads {
		t.Error("a resting pane was read", n-reads, "times")
	}
	s.Stop()
	scrUntil(t, "the watch closed", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.closed })
}

// A frame the socket could not take comes again, on the last one it took.
func TestWatchedScreenDroppedFrame(t *testing.T) {
	w := &scrWatch{rows: []string{"a", "b"}}
	v := &scrView{t: t}
	s, _ := scrWatched(t, w, nil, v.send, func(string) {})
	s.Start()
	scrUntil(t, "the first screen", func() bool { return v.last() != "" })
	v.mu.Lock()
	v.drop = 1
	v.mu.Unlock()
	w.draw("a", "c")
	scrUntil(t, "the screen again", func() bool { return strings.HasSuffix(v.last(), "c") })
}

// A program that draws without end is read at the pace, and one whose
// output shows nothing less and less often.
func TestScreenPace(t *testing.T) {
	const interval = 280 * time.Millisecond
	run := func(changed bool, key bool, bytes int) (reads int) {
		now := time.Unix(100, 0)
		p := screenPace{gap: screenGap}
		p.begin(now)
		end := now.Add(2 * time.Second)
		for ; now.Before(end); now = now.Add(time.Millisecond) {
			if p.first.IsZero() {
				p.first = now
			}
			p.last = now
			if key {
				p.key = now
			}
			if !p.due(now, true, interval).After(now) {
				out := p.begin(now)
				p.done(out, changed, changed, bytes, interval)
				reads++
			}
		}
		return reads
	}
	for _, c := range []struct {
		name         string
		changed, key bool
		bytes        int
		least, most  int
	}{
		{"drawing", true, false, 100, 50, 61},
		{"after a key", true, true, 100, 140, 250},
		{"a big screen each time", true, false, 32 * 1024, 7, 9},
		{"nothing to see", false, false, 0, 7, 11},
	} {
		if n := run(c.changed, c.key, c.bytes); n < c.least || n > c.most {
			t.Errorf("%s: %d reads in 2s, not %d to %d", c.name, n, c.least, c.most)
		}
	}
}

// A herdr-core that doesn't say where a screen ends is read every
// interval, for good; one that went away is asked for pane.read, which
// knows whether the pane is gone.
func TestWatchedScreenWithoutAWatch(t *testing.T) {
	f := newScrFake("x", "y", "z")
	v := &scrView{t: t}
	w := &scrWatch{err: &RPCError{Code: watchNoMarker}}
	s, opened := scrWatched(t, w, f.call, v.send, func(string) {})
	s.interval = 5 * time.Millisecond
	s.Start()
	scrUntil(t, "the screens read", func() bool { return v.last() == "z" })
	scrUntil(t, "ten reads", func() bool { return f.count("pane.read") >= 10 })
	s.Stop()
	if *opened != 1 || w.count() != 1 {
		t.Error("watched again:", *opened, w.count())
	}

	ended := make(chan string, 1)
	w = &scrWatch{err: unavailable("herdr-core closed the connection")}
	s, _ = scrWatched(t, w, newScrFake(&RPCError{Code: "pane_not_found"}).call, v.send, func(r string) { ended <- r })
	s.Start()
	select {
	case r := <-ended:
		if r != "pane_not_found" {
			t.Error(r)
		}
	case <-time.After(3 * time.Second):
		t.Error("the pane is gone and the stream goes on")
	}
}

// What a patch makes of the screen before is the screen, whatever changed.
func TestScreenPatch(t *testing.T) {
	r := rand.New(rand.NewSource(51))
	screen := make([]string, 40)
	for i := range screen {
		screen[i] = fmt.Sprintf("row %d %s", i, strings.Repeat("·", r.Intn(60)))
	}
	big := 0
	for n := 0; n < 3000; n++ {
		next := append([]string(nil), screen...)
		what := r.Intn(6)
		switch what {
		case 0: // a row
			next[r.Intn(len(next))] = fmt.Sprint("spin ", n)
		case 1: // scrolled up, new rows below
			k := 1 + r.Intn(5)
			next = append(next[k:], make([]string, k)...)
			for i := len(next) - k; i < len(next); i++ {
				next[i] = fmt.Sprint("new ", n, i)
			}
		case 2: // scrolled down
			next = append([]string{fmt.Sprint("top ", n)}, next[:len(next)-1]...)
		case 3: // taller or shorter
			if len(next) > 30 {
				next = next[:len(next)-1-r.Intn(3)]
			} else {
				next = append(next, "", "", fmt.Sprint(n))
			}
		case 4: // blank rows
			for i := 0; i < 4; i++ {
				next[r.Intn(len(next))] = ""
			}
		}
		before, now := strings.Join(screen, "\n"), strings.Join(next, "\n")
		p, bytes := screenPatch(before, now)
		// As it arrives: through JSON.
		v, err := jsonx.Parse([]byte(jsonx.MarshalString(p)))
		if err != nil {
			t.Fatal(err)
		}
		got, ok := ScreenPatched(before, v.([]any))
		if !ok || got != now {
			t.Fatalf("%d (%d): %q\nnot %q", n, what, got, now)
		}
		if what == 1 {
			big = max(big, bytes)
		}
		screen = next
	}
	if big > 400 {
		t.Error("a scrolled screen takes", big, "bytes")
	}
	for _, p := range []string{`[[0,9]]`, `[[-1,1]]`, `[[1]]`, `[7]`, `[["a",1]]`} {
		v, _ := jsonx.Parse([]byte(p))
		if _, ok := ScreenPatched("a\nb", v.([]any)); ok {
			t.Error("taken:", p)
		}
	}
}

// watchCore is a herdr-core at the other end of a pipe, as far as a watch
// needs it: every attach gets a channel of its own.
type watchCore struct {
	mu      sync.Mutex
	conn    net.Conn
	channel uint32
	screen  string
	tail    string // right after the screen, in the same frame
	closed  []uint32
	attach  chan string
}

func (w *watchCore) serve(conn net.Conn) {
	var buf []byte
	framed := false
	chunk := make([]byte, 4096)
	for {
		n, err := conn.Read(chunk)
		if err != nil {
			return
		}
		buf = append(buf, chunk[:n]...)
		if !framed {
			i := strings.IndexByte(string(buf), '\n')
			if i < 0 {
				continue
			}
			buf, framed = buf[i+1:], true
			conn.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{"framed":true}}` + "\n"))
		}
		frames, rest := DecodeFrames(buf)
		for _, f := range frames {
			if f.Channel != 0 {
				if f.Type == FrameClose {
					w.mu.Lock()
					w.closed = append(w.closed, f.Channel)
					w.mu.Unlock()
				}
				continue
			}
			v, _ := jsonx.Parse(f.Payload)
			req := objOf(v)
			w.mu.Lock()
			w.channel++
			ch, screen := w.channel, w.screen+w.tail
			w.mu.Unlock()
			conn.Write(EncodeFrame(0, FrameData, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"channel":%d,"terminal":{"address":"t1","cols":20,"rows":2}}}`, jsonx.MarshalString(req.Val("id")), ch))))
			for len(screen) > 0 {
				n := min(len(screen), 7) // the end marker falls across frames
				conn.Write(EncodeFrame(ch, FrameData, []byte(screen[:n])))
				screen = screen[n:]
			}
			w.attach <- jsonx.MarshalString(req.Val("params"))
		}
		buf = append([]byte(nil), rest...)
	}
}

// put is the program writing.
func (w *watchCore) put(s string) {
	w.mu.Lock()
	ch := w.channel
	w.mu.Unlock()
	w.conn.Write(EncodeFrame(ch, FrameData, []byte(s)))
}

func TestCoreWatch(t *testing.T) {
	near, far := net.Pipe()
	core := &watchCore{conn: far, attach: make(chan string, 8), screen: "\x18\x1b[H\x1b[2Jhi\x1b[?9001l", tail: "\x1b]7501;a=b\x1b\\\x1b]7501;c\x07"}
	go core.serve(far)
	dials := 0
	c := NewCoreClient(func() []string { return []string{"/x"} }, "")
	c.goos = "linux"
	c.dial = func(string, time.Duration) (io.ReadWriteCloser, error) { dials++; return near, nil }
	news := make(chan struct{}, 64)
	w := c.Watch("t1", func() { news <- struct{}{} })
	defer w.Close()
	quiet := func(what string) {
		t.Helper()
		select {
		case <-news:
			t.Error(what, "is taken for output")
		case <-time.After(40 * time.Millisecond):
		}
	}
	r, err := w.Read(time.Second)
	if err != nil || r.Data != core.screen || r.Cols != 20 || r.Rows != 2 {
		t.Fatalf("%q %v %v", r.Data, r, err)
	}
	if p := <-core.attach; p != `{"terminal":"t1","cols":80,"rows":24,"history":0,"observe":true}` {
		t.Error("attach", p)
	}
	quiet("the status the core keeps for the terminal")
	core.put("x")
	select {
	case <-news:
	case <-time.After(time.Second):
		t.Fatal("the program wrote and nothing was heard")
	}

	// The next draw lets go of the attach before, on the same connection.
	core.mu.Lock()
	core.screen = "\x18\x1b[H\x1b[2Jho\x1b[?9001h"
	core.mu.Unlock()
	if r, err = w.Read(time.Second); err != nil || r.Data != core.screen {
		t.Fatalf("again: %q %v", r.Data, err)
	}
	<-core.attach
	scrUntil(t, "the first attach closed", func() bool {
		core.mu.Lock()
		defer core.mu.Unlock()
		return len(core.closed) == 1 && core.closed[0] == 1
	})
	quiet("the second screen")
	if dials != 1 {
		t.Error(dials, "connections")
	}

	// A flood says no more than its first bytes: the attach is let go of.
	for i := 0; i < 5; i++ {
		core.put(strings.Repeat("y", 8*1024))
	}
	scrUntil(t, "the flooded attach closed", func() bool {
		core.mu.Lock()
		defer core.mu.Unlock()
		return len(core.closed) == 2
	})

	// No end marker: said so, that the stream reads another way.
	core.mu.Lock()
	core.screen, core.tail = "\x1b[Hhi", ""
	core.mu.Unlock()
	if _, err = w.Read(5 * time.Second); !strings.HasPrefix(rpcCode(err), watchNoMarker) {
		t.Error("no marker:", err)
	}

	// The core going away is heard of.
	near, far = net.Pipe()
	core = &watchCore{conn: far, attach: make(chan string, 8), screen: "\x1b[?9001l"}
	go core.serve(far)
	for len(news) > 0 {
		<-news
	}
	w = c.Watch("t1", func() { news <- struct{}{} })
	if _, err = w.Read(time.Second); err != nil {
		t.Fatal(err)
	}
	far.Close()
	select {
	case <-news:
	case <-time.After(time.Second):
		t.Error("the core went away and nothing was heard")
	}
	if _, err = w.Read(time.Second); err == nil {
		t.Error("read from a core that went away")
	}
}
