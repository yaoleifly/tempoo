package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// threadServer is a stand-in for the server's /ws/threads that can go away
// and come back on the same address.
type threadServer struct {
	addr string

	mu    sync.Mutex
	srv   *http.Server
	conns []*websocket.Conn
	got   []string // the "n" of every frame, in order
}

func (f *threadServer) start(t *testing.T) {
	t.Helper()
	addr := f.addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	var ln net.Listener
	var err error
	for range 50 {
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns = append(f.conns, c)
		f.mu.Unlock()
		for {
			_, b, err := c.Read(context.Background())
			if err != nil {
				return
			}
			var m struct {
				Data struct{ N string }
			}
			_ = json.Unmarshal(b, &m)
			f.mu.Lock()
			f.got = append(f.got, m.Data.N)
			f.mu.Unlock()
		}
	})}
	f.mu.Lock()
	f.addr, f.srv = ln.Addr().String(), srv
	f.mu.Unlock()
	go srv.Serve(ln)
}

// stop ends the server as a crash does: the port closed, connections cut.
func (f *threadServer) stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.srv.Close()
	for _, c := range f.conns {
		c.CloseNow()
	}
	f.conns = nil
}

func (f *threadServer) frames() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.got, " ")
}

func within(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(d); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within %s: %s", d, what)
		}
	}
}

func runSocket(t *testing.T, f *threadServer) *Socket {
	t.Helper()
	s := &Socket{URL: "ws://" + f.addr}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; f.stop() })
	within(t, 5*time.Second, "connected", func() bool { return s.Session() != 0 })
	return s
}

func n(v string) map[string]any { return map[string]any{"n": v} }

func waitFor(t *testing.T, d time.Duration) {
	old := SendWaitFor
	SendWaitFor = d
	t.Cleanup(func() { SendWaitFor = old })
}

// Messages sent while the server is away go out when it is back: each once,
// in the order they were sent (Discord: 毛丁).
func TestSendWaitGoesOutAfterTheReconnect(t *testing.T) {
	f := &threadServer{}
	f.start(t)
	s := runSocket(t, f)
	f.stop()
	within(t, 5*time.Second, "down", func() bool { return s.Session() == 0 })
	if err := s.Send(context.Background(), "generate_response", n("now")); err != ErrNotConnected {
		t.Fatalf("Send while down: %v", err)
	}
	errs := make(chan error, 3)
	for _, v := range []string{"a", "b", "c"} {
		go func() { errs <- s.SendWait(context.Background(), nil, "generate_response", n(v)) }()
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-errs:
		t.Fatalf("answered while the server is away: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	f.start(t)
	for range 3 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	within(t, 5*time.Second, "all three arrive", func() bool { return len(strings.Fields(f.frames())) >= 3 })
	time.Sleep(100 * time.Millisecond)
	if got := f.frames(); got != "a b c" {
		t.Fatalf("arrived %q", got)
	}
}

// A connection that is dead but not noticed yet fails the write: the message
// goes out on the next one.
func TestSendWaitWritesAgainOnTheNextConnection(t *testing.T) {
	f := &threadServer{}
	f.start(t)
	s := runSocket(t, f)
	first := s.Session()
	s.mu.Lock()
	dead := s.conn
	s.mu.Unlock()
	dead.CloseNow() // writes fail from here on
	s.mu.Lock()
	if s.conn == nil && s.sessions == first {
		s.conn = dead // the read loop has not seen it yet
	}
	s.mu.Unlock()
	if err := s.SendWait(context.Background(), nil, "generate_response", n("a")); err != nil {
		t.Fatal(err)
	}
	within(t, 5*time.Second, "the message arrives", func() bool { return f.frames() != "" })
	if got := f.frames(); got != "a" || s.Session() == first {
		t.Fatalf("arrived %q on connection %d", got, s.Session())
	}
}

func TestSendWaitGivesUp(t *testing.T) {
	f := &threadServer{}
	f.start(t)
	s := runSocket(t, f)
	f.stop()
	within(t, 5*time.Second, "down", func() bool { return s.Session() == 0 })
	waitFor(t, 200*time.Millisecond)
	at := time.Now()
	if err := s.SendWait(context.Background(), nil, "x", n("a")); err != ErrNotConnected {
		t.Fatal(err)
	}
	if d := time.Since(at); d < 150*time.Millisecond || d > 3*time.Second {
		t.Fatalf("gave up after %s", d)
	}
	// What it gave up on never goes out later.
	f.start(t)
	within(t, 12*time.Second, "back", func() bool { return s.Session() != 0 })
	time.Sleep(100 * time.Millisecond)
	if got := f.frames(); got != "" {
		t.Fatalf("arrived %q", got)
	}
}

func TestSendWaitTakenBack(t *testing.T) {
	f := &threadServer{}
	f.start(t)
	s := runSocket(t, f)
	f.stop()
	within(t, 5*time.Second, "down", func() bool { return s.Session() == 0 })
	back := make(chan struct{})
	errs := make(chan error, 2)
	go func() { errs <- s.SendWait(context.Background(), back, "x", n("a")) }()
	time.Sleep(50 * time.Millisecond)
	close(back)
	if err := <-errs; err != ErrTakenBack {
		t.Fatal(err)
	}
	// The next one isn't held up by it.
	go func() { errs <- s.SendWait(context.Background(), nil, "x", n("b")) }()
	f.start(t)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	within(t, 5*time.Second, "b arrives", func() bool { return f.frames() != "" })
	if got := f.frames(); got != "b" {
		t.Fatalf("arrived %q", got)
	}
}

// A socket nobody runs (none was opened yet) answers at once.
func TestSendWaitWithoutRun(t *testing.T) {
	at := time.Now()
	if err := (&Socket{}).SendWait(context.Background(), nil, "x", n("a")); err != ErrNotConnected {
		t.Fatal(err)
	}
	if d := time.Since(at); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}
}
