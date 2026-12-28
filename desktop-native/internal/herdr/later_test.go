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

func TestStoreLaterSyncAndRollback(t *testing.T) {
	var mu sync.Mutex
	later := map[string]int64{"t1": time.Now().Add(2 * time.Hour).UnixMilli()}
	failNext := false
	var wsConn *websocket.Conn

	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/info", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"online": true})
	})
	mux.HandleFunc("/api/herdr/mutes", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []string{}, "tabs": []string{}})
	})
	mux.HandleFunc("/api/herdr/pins", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tabs": []string{}, "workspaces": []string{}})
	})
	mux.HandleFunc("/api/herdr/groups", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"groups": map[string]any{}})
	})
	mux.HandleFunc("/api/herdr/agents", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": []string{"claude"}})
	})
	mux.HandleFunc("/api/herdr/later", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut {
			if failNext {
				failNext = false
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if tab, ok := body["tab"].(string); ok && tab != "" {
				if u, ok := body["until"].(float64); ok && u > 0 {
					later[tab] = int64(u)
				} else {
					delete(later, tab)
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tabs": later})
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		mu.Lock()
		wsConn = c
		snapLater := cloneLaterMap(later)
		mu.Unlock()
		defer c.Close(websocket.StatusNormalClosure, "")
		send := func(v any) {
			b, _ := json.Marshal(v)
			_ = c.Write(r.Context(), websocket.MessageText, b)
		}
		send(map[string]any{"type": "herdr", "online": true})
		send(map[string]any{"type": "later", "tabs": snapLater})
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	st := NewStore(&Backend{HostID: LocalHostID, Base: srv.URL, HTTP: srv.Client()})
	st.Start()
	defer st.Stop()

	waitFor := func(desc string, cond func(State) bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cond(st.State()) {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s; state.Later=%v", desc, st.State().Later)
	}

	waitFor("initial later", func(s State) bool { return s.Later != nil && s.Later["t1"] > 0 })

	u2 := time.Now().Add(3 * time.Hour).UnixMilli()
	if err := st.SetLater(context.Background(), "t2", u2); err != nil {
		t.Fatalf("SetLater t2: %v", err)
	}
	if st.State().Later["t2"] != u2 {
		t.Fatalf("state.Later[t2] = %d, want %d", st.State().Later["t2"], u2)
	}

	// Cancel t1.
	if err := st.SetLater(context.Background(), "t1", 0); err != nil {
		t.Fatalf("cancel t1: %v", err)
	}
	if _, has := st.State().Later["t1"]; has {
		t.Fatalf("t1 should be removed: %v", st.State().Later)
	}

	// Server WS broadcast from another device updates store immediately.
	u3 := time.Now().Add(5 * time.Hour).UnixMilli()
	mu.Lock()
	c := wsConn
	mu.Unlock()
	if c == nil {
		t.Fatal("missing ws conn")
	}
	msg, _ := json.Marshal(map[string]any{"type": "later", "tabs": map[string]int64{"t3": u3}})
	_ = c.Write(context.Background(), websocket.MessageText, msg)
	waitFor("ws later update", func(s State) bool { return len(s.Later) == 1 && s.Later["t3"] == u3 })

	// Failed PUT rolls back and reloads server truth.
	mu.Lock()
	failNext = true
	mu.Unlock()
	if err := st.SetLater(context.Background(), "t-fail", u3); err == nil {
		t.Fatal("expected SetLater error")
	}
	if _, has := st.State().Later["t-fail"]; has {
		t.Fatalf("failed SetLater leaked into state: %v", st.State().Later)
	}
}
