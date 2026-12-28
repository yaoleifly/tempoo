package herdr

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The feed asks for patches and follows them; one that doesn't follow on the
// screen it has (a frame was lost) makes it ask for the whole screen again.
func TestScreenFeedFollowsPatches(t *testing.T) {
	var dials atomic.Int32
	next := make(chan string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/herdr/screen" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.URL.Query().Get("patch") != "1" || r.URL.Query().Get("pane") != "p 1" {
			t.Errorf("asked with %q", r.URL.RawQuery)
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		dials.Add(1)
		gone := c.CloseRead(r.Context()).Done()
		for {
			select {
			case m := <-next:
				if c.Write(r.Context(), websocket.MessageText, []byte(m)) != nil {
					return
				}
			case <-gone:
				return
			}
		}
	}))
	defer srv.Close()
	f := NewScreenFeed(&Backend{Base: srv.URL, HTTP: srv.Client()}, "p 1", nil, func() {})
	defer f.Close()
	push := func(m, want string, cols int) {
		t.Helper()
		select {
		case next <- m:
		case <-time.After(5 * time.Second):
			t.Fatal("nobody listens")
		}
		end := time.Now().Add(5 * time.Second)
		for s := f.State(); s.Text != want || s.Cols != cols; s = f.State() {
			if time.Now().After(end) {
				t.Fatalf("%+v, want %q", s, want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	push(`{"type":"screen","seq":1,"cols":80,"rows":4,"read":{"text":"one\ntwo\n\n"}}`, "one\ntwo", 80)
	// The rows a patch counts from are the ones that came, blank ones too.
	push(`{"type":"screen","seq":2,"base":1,"patch":[[0,1],"2",[2,1],"four"],"cols":90,"rows":4,"read":{}}`, "one\n2\n\nfour", 90)
	push(`{"type":"screen","seq":3,"base":2,"patch":[[1,3],"five"],"cols":90,"rows":4,"read":{}}`, "2\n\nfour\nfive", 90)
	if n := dials.Load(); n != 1 {
		t.Fatalf("%d sockets for patches that fit", n)
	}
	next <- `{"type":"screen","seq":5,"base":4,"patch":[[0,3],"lost"],"cols":90,"rows":4,"read":{}}`
	for end := time.Now().Add(5 * time.Second); dials.Load() < 2 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	push(`{"type":"screen","seq":1,"cols":90,"rows":4,"read":{"text":"whole"}}`, "whole", 90)
	if n := dials.Load(); n != 2 {
		t.Fatalf("%d sockets after a lost frame, want 2", n)
	}
}
