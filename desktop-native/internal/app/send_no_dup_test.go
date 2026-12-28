package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// sendServer counts the generate_response frames it receives and never
// echoes them (a slow turn preparation); drop closes the live connection.
type sendServer struct {
	frames atomic.Int32
	mu     sync.Mutex
	conn   *websocket.Conn
}

func (s *sendServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.conn = c
	s.mu.Unlock()
	for {
		_, data, err := c.Read(context.Background())
		if err != nil {
			return
		}
		if strings.Contains(string(data), `"generate_response"`) {
			s.frames.Add(1)
		}
	}
}

func (s *sendServer) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		s.conn.CloseNow()
	}
}

func sendNoDupSetup(t *testing.T) (*App, *api.Socket, *sendServer) {
	t.Helper()
	srv := &sendServer{}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	a := New()
	var mu sync.Mutex
	over := false
	a.post = func(f func()) {
		mu.Lock()
		defer mu.Unlock()
		if !over {
			f()
		}
	}
	sock := &api.Socket{URL: "ws" + strings.TrimPrefix(hs.URL, "http")}
	ctx, cancel := context.WithCancel(context.Background())
	a.ctx = ctx
	t.Cleanup(func() { // a send still watched ends with its test
		cancel()
		mu.Lock()
		over = true
		mu.Unlock()
	})
	go sock.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for sock.Session() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the socket never connected")
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.socket = sock
	a.states["th1"] = &threadState{id: "th1", data: &api.ThreadWithMessages{Messages: []api.Message{{ID: "optimistic-1"}}}}
	return a, sock, srv
}

func sendNoDupSend(t *testing.T, a *App, sock *api.Socket) map[string]any {
	t.Helper()
	payload := map[string]any{"threadId": "th1", "userMessage": map[string]any{"role": "user"}, "userMessageMetadata": map[string]any{"optimisticId": "optimistic-1"}}
	if err := sock.Send(context.Background(), "generate_response", payload); err != nil {
		t.Fatal(err)
	}
	a.confirmOptimistic(sock, "th1", "optimistic-1", "generate_response", payload)
	return payload
}

// TestSlowEchoNotResent (Discord: pseudoyu): the echo of a send is late, on
// a connection that stayed up. The bubble waits; the frame is never sent
// again (each copy became one more user row and steer on the busy thread).
func TestSlowEchoNotResent(t *testing.T) {
	old := optimisticWatch
	optimisticWatch = 30 * time.Millisecond
	defer func() { optimisticWatch = old }()
	a, sock, srv := sendNoDupSetup(t)
	sendNoDupSend(t, a, sock)
	time.Sleep(time.Duration(optimisticChecks+2) * optimisticWatch)
	if n := srv.frames.Load(); n != 1 {
		t.Fatalf("the server got the send %d times over a live connection, want 1", n)
	}
}

// TestSendResentAfterReconnect: the connection the send went out on dropped
// before the echo; once the socket is back, the frame goes again, once.
func TestSendResentAfterReconnect(t *testing.T) {
	old := optimisticWatch
	optimisticWatch = 1300 * time.Millisecond // past the socket's 1s reconnect backoff
	defer func() { optimisticWatch = old }()
	a, sock, srv := sendNoDupSetup(t)
	first := sock.Session()
	sendNoDupSend(t, a, sock)
	deadline := time.Now().Add(5 * time.Second)
	for srv.frames.Load() != 1 { // it arrived; its echo is what the drop loses
		if time.Now().After(deadline) {
			t.Fatal("the send never reached the server")
		}
		time.Sleep(5 * time.Millisecond)
	}
	srv.drop()
	time.Sleep(optimisticWatch*3 + 300*time.Millisecond)
	if sock.Session() == first || sock.Session() == 0 {
		t.Fatalf("the socket did not reconnect (session %d)", sock.Session())
	}
	if n := srv.frames.Load(); n != 2 {
		t.Fatalf("the server got the send %d times, want 2 (once more after the reconnect)", n)
	}
}
