package mobilerelay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type pushAnswer struct{ can, known bool }

func askPush(c *Client) chan pushAnswer {
	done := make(chan pushAnswer, 1)
	go func() {
		can, known := c.CanPush(context.Background())
		done <- pushAnswer{can, known}
	}()
	return done
}

func (a *agentSide) wantPushQuestion(t *testing.T) string {
	t.Helper()
	q := a.nextJSON(t, "push")
	if n, ok := q.Val("notifications").([]any); !ok || len(n) != 0 {
		t.Fatalf("the question carries a notification: %s", jsonx.Marshal(q))
	}
	return q.Val("id").(string)
}

func TestCanPush(t *testing.T) {
	m := newMockRelay(t)
	var results atomic.Int32
	c := startClient(t, ClientConfig{ServerURL: m.srv.URL, ConnectCode: "code",
		OnPushResult: func(*jsonx.Object) { results.Add(1) }}, fastTiming)
	if _, known := c.CanPush(context.Background()); known {
		t.Fatal("an answer without a connection")
	}
	a := m.accept(t)
	a.register(t, 3)
	waitState(t, c, "connected")

	// No push key: the answer is asked for once and kept.
	got := askPush(c)
	a.sendJSON(t, "t", "pushed", "id", a.wantPushQuestion(t), "unsupported", true)
	if g := <-got; g != (pushAnswer{false, true}) {
		t.Fatalf("unsupported read as %+v", g)
	}
	if g := <-askPush(c); g != (pushAnswer{false, true}) {
		t.Fatalf("kept answer %+v", g)
	}
	if results.Load() != 0 {
		t.Fatal("the question's answer went on to the push service")
	}

	// A real push's answer goes on, and says the same thing anew.
	a.sendJSON(t, "t", "pushed", "id", "p1", "results", []any{})
	for end := time.Now().Add(5 * time.Second); results.Load() == 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if can, known := c.CanPush(context.Background()); results.Load() != 1 || !can || !known {
		t.Fatalf("after a delivered push: %v %v, %d results", can, known, results.Load())
	}
}

func TestCanPushAsksEachConnection(t *testing.T) {
	m := newMockRelay(t)
	c := startClient(t, ClientConfig{ServerURL: m.srv.URL, ConnectCode: "code"}, fastTiming)
	a := m.accept(t)
	a.register(t, 3)
	waitState(t, c, "connected")
	got := askPush(c)
	a.sendJSON(t, "t", "pushed", "id", a.wantPushQuestion(t), "unsupported", true)
	<-got

	c.Reconnect()
	b := m.accept(t)
	b.register(t, 3)
	waitState(t, c, "connected")
	got = askPush(c)
	b.sendJSON(t, "t", "pushed", "id", b.wantPushQuestion(t), "results", []any{})
	if g := <-got; g != (pushAnswer{true, true}) {
		t.Fatalf("the new connection's relay: %+v", g)
	}
}

func TestProbeTurn(t *testing.T) {
	var status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/turn" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("%s %s %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	for code, want := range map[int32]string{
		200: `{"ok":true}`,
		404: `{"ok":false}`,
		401: `{"error":"HTTP 401 Unauthorized"}`,
		502: `{"error":"HTTP 502 Bad Gateway"}`,
	} {
		status.Store(code)
		if got := string(jsonx.Marshal(probeTurn(context.Background(), nil, srv.URL, "k"))); got != want {
			t.Errorf("%d: %s, want %s", code, got, want)
		}
	}
}
