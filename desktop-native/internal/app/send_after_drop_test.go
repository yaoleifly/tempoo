package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/ledger"
)

// The connection drops just after a send: it is looked for as soon as the
// socket is back, not at the next optimisticWatch, 15 seconds on.

func sendAfterDrop(t *testing.T, a *App, sock *api.Socket, srv *sendServer) {
	t.Helper()
	first := sock.Session()
	sendNoDupSend(t, a, sock)
	waitFor(t, "the send at the server", func() bool { return srv.frames.Load() == 1 })
	srv.drop()
	waitFor(t, "the next connection", func() bool { n := sock.Session(); return n != 0 && n != first })
}

func TestLostSendGoesAgainAtOnce(t *testing.T) {
	a, sock, srv := sendNoDupSetup(t)             // optimisticWatch is its 15s
	a.post(func() { a.generating["th1"] = true }) // the send's own mark, from before the drop
	sendAfterDrop(t, a, sock, srv)
	waitFor(t, "the send again", func() bool { return srv.frames.Load() == 2 })
	time.Sleep(300 * time.Millisecond)
	if n := srv.frames.Load(); n != 2 {
		t.Fatalf("the server got the send %d times, want 2", n)
	}
}

// The frame made it and only its echo was lost: the thread says so, and the
// frame does not go again.
func TestArrivedSendNotSentAgainAfterReconnect(t *testing.T) {
	a, sock, srv := sendNoDupSetup(t)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/threads/th1") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"th1","messages":[{"id":"row1","threadId":"th1","message":{"id":"row1","role":"user","parts":[{"type":"text","text":"hi"}],"metadata":{"optimisticId":"optimistic-1"}},"metadata":{"optimisticId":"optimistic-1"}}]}`))
	}))
	t.Cleanup(hs.Close)
	a.update(func() {
		a.client = api.NewClient(hs.URL)
		a.states["th1"].ledger = ledger.New()
	})
	sendAfterDrop(t, a, sock, srv)
	waitFor(t, "the row in place of the bubble", func() bool {
		gone := false
		a.post(func() { gone = indexOf(a.states["th1"].data.Messages, "optimistic-1") < 0 })
		return gone
	})
	time.Sleep(300 * time.Millisecond)
	if n := srv.frames.Load(); n != 1 {
		t.Fatalf("the server got the send %d times, want 1: its row was there", n)
	}
}
