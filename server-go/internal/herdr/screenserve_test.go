package herdr

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// scrConn is a screen socket: what it was sent, and how it closed.
type scrConn struct {
	mu     sync.Mutex
	sent   []string
	closed string
	refuse bool
}

func (c *scrConn) Send(msg []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refuse {
		return false
	}
	c.sent = append(c.sent, string(msg))
	return true
}

func (c *scrConn) Close(code int, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = fmt.Sprint(code, " ", reason)
}

func (c *scrConn) got() (int, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	last := ""
	if len(c.sent) > 0 {
		last = c.sent[len(c.sent)-1]
	}
	return len(c.sent), last
}

func (c *scrConn) closedWith() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func TestScreenServeRefused(t *testing.T) {
	conn := &scrConn{}
	(&Service{}).ServeScreen(context.Background(), "w1:p1", false, conn, nil)
	if conn.closedWith() != "1011 herdr is not available" {
		t.Fatal(conn.closedWith())
	}
	conn = &scrConn{}
	(&Service{Runtime: &Runtime{Use: &PaneUse{}}}).ServeScreen(context.Background(), "", false, conn, nil)
	if conn.closedWith() != "4400 pane required" {
		t.Fatal(conn.closedWith())
	}
}

func TestScreenServe(t *testing.T) {
	const pane = "hc:t1"
	var mu sync.Mutex
	reads, text, gone := 0, "$ ", false
	var made []*hpHold
	var madeFor []string
	r := &Runtime{Use: &PaneUse{Now: func() float64 { return 1000 }}}
	r.screenCall = func(method string, params any, _ time.Duration) (any, error) {
		if ccGet(params, "pane_id") != pane {
			t.Errorf("%s for %v", method, params)
		}
		if method == "pane.layout" {
			return nil, &RPCError{Code: "herdr_unavailable", Message: "no layout"}
		}
		mu.Lock()
		defer mu.Unlock()
		reads++
		if gone {
			return nil, &RPCError{Code: "pane_not_found", Message: "gone"}
		}
		return scrParse(fmt.Sprintf(`{"read":{"text":%q}}`, text)), nil
	}
	r.coreHold = func(terminal string, cols, rows int) ScreenHold {
		h := &hpHold{}
		h.Resize(cols, rows)
		made = append(made, h)
		madeFor = append(madeFor, terminal)
		return h
	}
	s := &Service{Runtime: r}
	conn := &scrConn{}
	ctx, cancel := context.WithCancel(context.Background())
	msgs := make(chan string)
	done := make(chan struct{})
	go func() {
		s.ServeScreen(ctx, pane, false, conn, msgs)
		close(done)
	}()
	scrUntil(t, "the first frame", func() bool { n, _ := conn.got(); return n == 1 })
	if _, last := conn.got(); last != `{"type":"screen","seq":1,"read":{"text":"$ "}}` {
		t.Fatal(last)
	}
	if !r.Use.Viewed(pane) || r.Use.AtTerminal(pane, 1000) {
		t.Fatal("a screen socket is a viewer, not yet a terminal view")
	}
	// A desktop's terminal view sends its grid: the pane is held at it.
	msgs <- `{"type":"size","cols":132,"rows":41}`
	msgs <- `{"type":"size","cols":140,"rows":41}`
	msgs <- `not json`
	msgs <- `{"type":"size","cols":1,"rows":41}`
	if len(made) != 1 || madeFor[0] != "t1" || fmt.Sprint(made[0].sizes) != "[[132 41] [140 41]]" {
		t.Fatal(madeFor, made)
	}
	if !r.Use.AtTerminal(pane, 1000) {
		t.Fatal("not at the terminal")
	}
	// Input to the pane reads it again soon.
	mu.Lock()
	text = "$ ls"
	mu.Unlock()
	r.NudgeScreens(pane)
	r.NudgeScreens(nil)
	scrUntil(t, "the echo", func() bool { n, _ := conn.got(); return n == 2 })
	if _, last := conn.got(); !strings.Contains(last, `"seq":2`) || !strings.Contains(last, `$ ls`) {
		t.Fatal(last)
	}
	// The view closes: its hold is parked, and the stream is gone.
	cancel()
	<-done
	if r.Use.Viewed(pane) || made[0].closed != 0 || r.parked().Size() != 1 || len(r.screenStreams) != 0 {
		t.Fatal("not let go", made[0].closed, r.parked().Size(), r.screenStreams)
	}

	// A phone typing takes the parked hold, and gives it back at its size.
	conn = &scrConn{}
	v, closed := s.OpenScreen(pane, false, conn)
	if closed != nil {
		t.Fatal(closed)
	}
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	if len(made) != 1 || made[0].last() != "60x18" || r.parked().Size() != 0 {
		t.Fatal(made, r.parked().Size())
	}
	v.Message(`{"type":"release"}`)
	if made[0].last() != "140x41" || r.parked().Size() != 1 {
		t.Fatal(made[0].sizes, r.parked().Size())
	}
	// Asked again, it takes the parked hold again: no second one.
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	if len(made) != 1 {
		t.Fatal("a second hold while typing", len(made))
	}
	// The pane ends: the socket is told, then closed.
	mu.Lock()
	gone = true
	mu.Unlock()
	r.NudgeScreens(pane)
	scrUntil(t, "the end", func() bool { return conn.closedWith() != "" })
	if _, last := conn.got(); last != `{"type":"closed","reason":"pane_not_found"}` || conn.closedWith() != "4404 pane_not_found" {
		t.Fatal(last, conn.closedWith())
	}
	v.Close()
	v.Close()
	if r.Use.Viewed(pane) || r.Use.AtTerminal(pane, 1000+TypedQuitMS+1) {
		t.Fatal("still viewed")
	}

	// A pane of the old herdr is never held.
	if r.HoldSize("w1:p1", 80, 24) != nil || (&Runtime{}).HoldSize(pane, 80, 24) != nil {
		t.Fatal("held")
	}
	if ScreenInput("pane.read") || !ScreenInput("agent.send_keys") {
		t.Fatal("INPUT_METHODS")
	}
}
