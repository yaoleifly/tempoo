package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// doneHost is a computer that keeps Later and Done; old, one that knows no
// /done.
type doneHost struct {
	mu          sync.Mutex
	old         bool
	refuse      string // the next PUT is a 409 saying this
	later, done map[string]int64
	got         []any // every "done" PUT
	conn        *websocket.Conn
}

func (h *doneHost) serve(t *testing.T) *Store {
	t.Helper()
	js := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/info", func(w http.ResponseWriter, r *http.Request) { js(w, map[string]any{"online": true}) })
	mux.HandleFunc("/api/herdr/later", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if r.Method == http.MethodPut {
			var in struct {
				Tab   string `json:"tab"`
				Until int64  `json:"until"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if delete(h.later, in.Tab); in.Until > 0 {
				h.later[in.Tab] = in.Until
				delete(h.done, in.Tab)
			}
		}
		js(w, map[string]any{"tabs": h.later})
	})
	mux.HandleFunc("/api/herdr/done", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.old {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			if h.refuse != "" {
				w.WriteHeader(http.StatusConflict)
				js(w, map[string]any{"error": map[string]any{"code": "busy", "message": h.refuse}})
				h.refuse = ""
				return
			}
			var in struct {
				Tab  string `json:"tab"`
				Done any    `json:"done"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			h.got = append(h.got, in.Done)
			delete(h.done, in.Tab)
			switch v := in.Done.(type) {
			case float64:
				h.done[in.Tab] = int64(v)
			case bool:
				if v {
					h.done[in.Tab] = 4242 // the computer's own clock
					delete(h.later, in.Tab)
				}
			}
		}
		js(w, map[string]any{"tabs": h.done})
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		h.mu.Lock()
		h.conn = c
		h.mu.Unlock()
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"herdr","online":true}`))
		_, _, _ = c.Read(r.Context())
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	st := NewStore(&Backend{HostID: LocalHostID, Base: srv.URL, HTTP: srv.Client()})
	st.Start()
	t.Cleanup(st.Stop)
	return st
}

func doneWait(t *testing.T, st *Store, what string, ok func(State) bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok(st.State()) {
			return
		}
	}
	t.Fatalf("never %s: later %v done %v", what, st.State().Later, st.State().DoneTabs)
}

func TestStoreDone(t *testing.T) {
	until := time.Now().Add(2 * time.Hour).UnixMilli()
	h := &doneHost{later: map[string]int64{"t1": until}, done: map[string]int64{"t0": 7}}
	st := h.serve(t)
	doneWait(t, st, "loaded", func(s State) bool { return s.Later["t1"] > 0 && s.DoneTabs["t0"] == 7 })

	// Done with a chat that was put off: the computer's time, and no longer
	// for later.
	ctx := context.Background()
	if err := st.SetDone(ctx, "t1", time.Now().UnixMilli(), false); err != nil {
		t.Fatal(err)
	}
	if s := st.State(); s.DoneTabs["t1"] != 4242 || s.DoneTabs["t0"] != 7 || s.Later["t1"] != 0 {
		t.Fatalf("done: later %v done %v", s.Later, s.DoneTabs)
	}
	// Put off again: out of Done at once.
	if err := st.SetLater(ctx, "t1", until); err != nil {
		t.Fatal(err)
	}
	if s := st.State(); s.DoneTabs["t1"] != 0 || s.Later["t1"] != until {
		t.Fatalf("later: later %v done %v", s.Later, s.DoneTabs)
	}
	// An earlier mark put back keeps its time; one taken out is gone.
	if err := st.SetDone(ctx, "t2", 99, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetDone(ctx, "t0", 0, false); err != nil {
		t.Fatal(err)
	}
	if s := st.State(); s.DoneTabs["t2"] != 99 || len(s.DoneTabs) != 1 {
		t.Fatalf("done = %v", s.DoneTabs)
	}
	h.mu.Lock()
	if len(h.got) != 3 || h.got[0] != true || h.got[1] != float64(99) || h.got[2] != false {
		t.Fatalf("sent %v", h.got)
	}
	// Refused, as when it began to work meanwhile: what the computer has.
	h.refuse = "This chat isn't finished yet."
	h.mu.Unlock()
	if err := st.SetDone(ctx, "t3", time.Now().UnixMilli(), false); err == nil || err.Error() != "This chat isn't finished yet." {
		t.Fatalf("refused: %v", err)
	}
	if s := st.State(); s.DoneTabs["t3"] != 0 || s.DoneTabs["t2"] != 99 {
		t.Fatalf("after a refusal: %v", s.DoneTabs)
	}
	// The computer brings one back by itself.
	h.mu.Lock()
	c := h.conn
	h.mu.Unlock()
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"done","tabs":{"t8":5}}`))
	doneWait(t, st, "told", func(s State) bool { return len(s.DoneTabs) == 1 && s.DoneTabs["t8"] == 5 })
}

// A computer whose Alma keeps no Done leaves DoneTabs nil, so nothing offers it.
func TestStoreDoneOldHost(t *testing.T) {
	h := &doneHost{old: true, later: map[string]int64{"t1": time.Now().Add(time.Hour).UnixMilli()}}
	st := h.serve(t)
	doneWait(t, st, "loaded", func(s State) bool { return s.Later["t1"] > 0 })
	time.Sleep(100 * time.Millisecond)
	if d := st.State().DoneTabs; d != nil {
		t.Fatalf("DoneTabs = %v", d)
	}
}
