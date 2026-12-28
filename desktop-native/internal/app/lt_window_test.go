package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func ltMsgs(from, to int) []api.Message {
	var out []api.Message
	for i := from; i < to; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		out = append(out, mustMsg(fmt.Sprintf("m%d", i), role, fmt.Sprintf("message %d", i), i))
	}
	return out
}

// A tail fetch over a thread already paged back keeps every held message:
// what the window does not cover is not the server removing it.
func TestLtTailKeepsHeldEarlier(t *testing.T) {
	a, ts := liveApp()
	ts.data.Messages = ltMsgs(0, 1000)
	off := 700
	snap := &api.ThreadWithMessages{Thread: ts.data.Thread, Messages: ltMsgs(700, 1001), MessagesOffset: &off}
	a.applySnapshot(ts, a.ltStitch(ts, snap), nowMs())
	got := ids(ts)
	if len(got) != 1001 || got[0] != "m0" || got[1000] != "m1000" {
		t.Fatalf("held %d: %v … %v", len(got), got[:2], got[len(got)-1])
	}
	if ts.lt.earlier != 0 {
		t.Fatalf("earlier = %d", ts.lt.earlier)
	}
	// An older server's whole read is the whole path.
	a.ltStitch(ts, &api.ThreadWithMessages{Thread: ts.data.Thread, Messages: ltMsgs(0, 3)})
	if ts.lt.earlier != 0 {
		t.Fatal("whole read left earlier messages")
	}
}

// ltServer serves a thread of these messages the way GET /api/threads/:id
// does: its tail, or the page before a message.
func ltServer(t *testing.T, all []api.Message) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		start, end := 0, len(all)
		if b := q.Get("before"); b != "" {
			end = -1
			for i, m := range all {
				if m.ID == b {
					end = i
				}
			}
			if end < 0 {
				w.WriteHeader(409)
				return
			}
			l, _ := strconv.Atoi(q.Get("limit"))
			start = max(0, end-l)
		} else if n, _ := strconv.Atoi(q.Get("tail")); n > 0 {
			start = max(0, end-n)
		}
		total := len(all)
		json.NewEncoder(w).Encode(api.ThreadWithMessages{
			Thread:   api.Thread{ID: "t1", Title: "Hello"},
			Messages: all[start:end], MessagesOffset: &start, MessagesTotal: &total,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A 1,000-message thread opens with its last page and the header counts
// all of it; reaching the top brings the page before in, the list staying
// on the message it showed.
func TestLtOpensTailAndPagesBack(t *testing.T) {
	srv := ltServer(t, ltMsgs(0, 1000))

	a, ts := liveApp()
	ts.data = nil
	ch := make(chan func(), 64)
	a.post = func(fn func()) { ch <- fn }
	a.client = api.NewClient(srv.URL)
	tt := ui.NewTester(a.View, 1200, 800)
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !cond() {
			select {
			case fn := <-ch:
				fn()
			case <-time.After(20 * time.Millisecond):
			case <-deadline:
				t.Fatalf("timed out: %s", what)
			}
			tt.Frame()
		}
	}
	a.openThread("t1")
	until("tail", func() bool { return ts.data != nil && len(ts.data.Messages) > 0 })
	if n := len(ts.data.Messages); n != ltTail || ts.data.Messages[0].ID != "m700" || ts.lt.earlier != 700 {
		t.Fatalf("opened with %d from %s, earlier %d", n, ts.data.Messages[0].ID, ts.lt.earlier)
	}
	tt.Frame()
	if !tt.HasText("1000 messages") {
		t.Fatalf("header does not count the whole thread: %v", tt.Texts())
	}
	ts.list.FollowEnd = false
	ts.list.ScrollTo(0, ui.Start)
	tt.Frame()
	until("page", func() bool { return len(ts.data.Messages) == ltTail+ltPage })
	if ts.data.Messages[0].ID != "m500" || ts.lt.earlier != 500 {
		t.Fatalf("paged to %s, earlier %d", ts.data.Messages[0].ID, ts.lt.earlier)
	}
	tt.Frame()
	tt.Frame()
	if first, _ := ts.list.Visible(); first < ltPage-2 {
		t.Fatalf("the list jumped to row %d instead of staying on m700", first)
	}
}
