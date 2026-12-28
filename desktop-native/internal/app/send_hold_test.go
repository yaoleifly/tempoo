package app

import (
	"context"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// holdRig is an App whose thread socket's server is away until serve.
type holdRig struct {
	a    *App
	ts   *threadState
	addr string

	mu  sync.Mutex
	got []string
	q   []func()
}

func newHoldRig(t *testing.T) *holdRig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &holdRig{addr: ln.Addr().String()}
	ln.Close()
	r.a, r.ts = liveApp()
	r.a.defaultModel = "p:m"
	r.a.post = func(f func()) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.q = append(r.q, f)
	}
	sock := &api.Socket{URL: "ws://" + r.addr}
	r.a.socket = sock
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); sock.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; r.a.Close() })
	time.Sleep(50 * time.Millisecond) // Run is at work
	return r
}

// serve lets the server be back.
func (r *holdRig) serve(t *testing.T) {
	t.Helper()
	ln, err := net.Listen("tcp", r.addr)
	if err != nil {
		t.Skipf("the port is taken: %v", err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		c, err := websocket.Accept(w, q, nil)
		if err != nil {
			return
		}
		for {
			_, b, err := c.Read(context.Background())
			if err != nil {
				return
			}
			r.mu.Lock()
			r.got = append(r.got, string(b))
			r.mu.Unlock()
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
}

func (r *holdRig) drain() {
	r.mu.Lock()
	q := r.q
	r.q = nil
	r.mu.Unlock()
	for _, f := range q {
		f()
	}
}

func (r *holdRig) arrived() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

func (r *holdRig) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r.drain()
		if ok() {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// A message sent while the server is away stays in the chat and goes out
// once it is back, with no error in between (Discord: 毛丁).
func TestSendWaitsForTheServer(t *testing.T) {
	for name, send := range map[string]func(a *App){
		"composer": func(a *App) { a.cmpSend("t1", "generate_response", "hello", nil, nil) },
		"sendTo":   func(a *App) { a.sendTo("t1", "hello") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newHoldRig(t)
			send(r.a)
			time.Sleep(300 * time.Millisecond)
			r.drain()
			if len(r.a.toasts) != 0 {
				t.Fatalf("a toast while it waits: %q %q", r.a.toasts[0].title, r.a.toasts[0].desc)
			}
			if len(r.ts.data.Messages) != 1 || !r.a.generating["t1"] || r.a.draft["t1"] != "" {
				t.Fatalf("messages %d, generating %v, draft %q", len(r.ts.data.Messages), r.a.generating["t1"], r.a.draft["t1"])
			}
			r.serve(t)
			r.until(t, "the message arrives", func() bool { return r.arrived() > 0 })
			time.Sleep(100 * time.Millisecond)
			r.drain()
			if r.arrived() != 1 || len(r.a.toasts) != 0 || len(r.ts.data.Messages) != 1 {
				t.Fatalf("arrived %d times, %d toasts, %d messages", r.arrived(), len(r.a.toasts), len(r.ts.data.Messages))
			}
		})
	}
}

// Stop takes back a message that still waits: the words are in the composer
// again, nothing is said about an error, and it never goes out.
func TestStopTakesBackAWaitingSend(t *testing.T) {
	r := newHoldRig(t)
	r.a.cmpSend("t1", "generate_response", "hello", nil, nil)
	time.Sleep(50 * time.Millisecond)
	r.a.stop("t1")
	r.until(t, "the words are back", func() bool { return r.a.draft["t1"] == "hello" })
	if len(r.a.toasts) != 0 || len(r.ts.data.Messages) != 0 || r.a.generating["t1"] {
		t.Fatalf("%d toasts, %d messages, generating %v", len(r.a.toasts), len(r.ts.data.Messages), r.a.generating["t1"])
	}
	r.serve(t)
	r.until(t, "connected", func() bool { return r.a.socket.Session() != 0 })
	time.Sleep(200 * time.Millisecond)
	if r.arrived() != 0 {
		t.Fatalf("arrived: %v", r.got)
	}
}

// After the wait the message comes back with a reason in the user's words.
func TestSendGivesUpOnTheServer(t *testing.T) {
	old := api.SendWaitFor
	api.SendWaitFor = 200 * time.Millisecond
	defer func() { api.SendWaitFor = old }()
	r := newHoldRig(t)
	r.a.cmpSend("t1", "generate_response", "hello", nil, nil)
	r.until(t, "a toast", func() bool { return len(r.a.toasts) > 0 })
	if it := r.a.toasts[0]; it.kind != toastError || it.desc != sendWhy(api.ErrNotConnected) {
		t.Fatalf("toast %q / %q", it.title, it.desc)
	}
	if r.a.draft["t1"] != "hello" || len(r.ts.data.Messages) != 0 {
		t.Fatalf("draft %q, %d messages", r.a.draft["t1"], len(r.ts.data.Messages))
	}
}
