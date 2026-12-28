package herdr

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestParseMigration(t *testing.T) {
	m := parseMigration(map[string]any{"type": "migrate", "legacy": 3.0, "core": "missing"})
	if !m.Known || m.Legacy != 3 || m.Core != "missing" || m.Started || !m.CanStart() {
		t.Fatalf("%+v", m)
	}
	m = parseMigration(map[string]any{"legacy": 1.0, "core": "running", "state": map[string]any{
		"running": false, "total": 4.0, "done": 4.0, "moved": 3.0, "finished_at": 1.0,
		"skipped": []any{map[string]any{"pane_id": "w1:p2", "title": "fix", "reason": "busy"}},
	}})
	if !m.Started || m.Running || !m.Finished || m.Moved != 3 || m.Total != 4 ||
		!reflect.DeepEqual(m.Skipped, []MigrateSkipped{{PaneID: "w1:p2", Title: "fix", Reason: "busy"}}) || !m.CanStart() {
		t.Fatalf("%+v", m)
	}
	if (Migration{Known: true, Legacy: 2, Core: "unsupported"}).CanStart() || (Migration{Known: true, Core: "running"}).CanStart() {
		t.Fatal("nothing to move, or no Herdr Core here: no button")
	}
}

// The way back, and an Alma that doesn't know it.
func TestParseMoveBack(t *testing.T) {
	m := parseMigration(map[string]any{"type": "migrate", "legacy": 2.0, "core": "running"})
	if m.OnCore != 0 || m.Stay || m.Back.Started || m.CanReturn() {
		t.Fatalf("%+v", m)
	}
	m = parseMigration(map[string]any{"legacy": 0.0, "core": "running", "on_core": 5.0, "stay": true, "back": map[string]any{
		"running": true, "total": 6.0, "done": 1.0, "moved": 1.0, "current": "fix", "skipped": []any{},
	}})
	if m.OnCore != 5 || !m.Stay || !m.Back.Running || m.Back.Finished || m.Back.Total != 6 || m.Back.Current != "fix" || !m.Busy() || m.CanReturn() {
		t.Fatalf("%+v", m)
	}
	m = parseMigration(map[string]any{"legacy": 5.0, "core": "running", "on_core": 1.0, "stay": true, "back": map[string]any{
		"running": false, "total": 6.0, "done": 6.0, "moved": 5.0, "finished_at": 1.0,
		"skipped": []any{map[string]any{"pane_id": "hc:p2", "title": "fix", "reason": "account"}},
	}})
	if !m.Back.Finished || m.Back.Moved != 5 || len(m.Back.Skipped) != 1 || m.Back.Skipped[0].Reason != "account" || !m.CanReturn() || !m.CanStart() {
		t.Fatalf("%+v", m)
	}
}

func TestAllToTui(t *testing.T) {
	status, answer, asked := http.StatusOK, `{"type":"migrate","legacy":0,"core":"running","on_core":4,"stay":true,"back":{"running":true,"total":4,"done":0,"moved":0,"skipped":[]}}`, ""
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/move-to-tui", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = string(b)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	before := Migration{Known: true, Core: "running", OnCore: 4, Started: true, Finished: true, Auto: true}
	s.update(func(st *State) { st.Migration = before })
	if err := s.AllToTui(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m := s.State().Migration; asked != `{"all":true}` || !m.Back.Running || m.Started || m.Auto || !m.Stay || m.Back.Total != 4 {
		t.Fatalf("%q %+v", asked, m)
	}
	status, answer = http.StatusBadGateway, `{"error":{"code":"herdr_unavailable","message":"herdr is not running"}}`
	s.update(func(st *State) { st.Migration = before })
	if err := s.AllToTui(context.Background()); err == nil || err.Error() != "herdr is not running" {
		t.Fatal(err)
	}
	if m := s.State().Migration; m.Busy() || !m.Back.Finished || m.Back.Error != "herdr is not running" {
		t.Fatalf("%+v", m)
	}
}

func TestMovedTo(t *testing.T) {
	st := State{Moves: map[string]string{"a": "hc:b", "hc:b": "hc:c"}}
	if st.MovedTo("a") != "hc:c" || st.MovedTo("x") != "" {
		t.Fatal(st.MovedTo("a"))
	}
}

// A moved chat keeps its pin, in its place, and its mutes.
func TestMovedKeepsPinAndMutes(t *testing.T) {
	var mu sync.Mutex
	pins := []any{"w1:t0", "w1:t1", "w1:t2"}
	wsPins := []any{"w0", "w1", "w2"}
	var muted []map[string]any
	msgs := make(chan any, 8)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/info", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"online":true}`)) })
	mux.HandleFunc("/api/herdr/pins", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			if t, ok := b["tabs"].([]any); ok {
				pins = t
			}
			if ws, ok := b["workspaces"].([]any); ok {
				wsPins = ws
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tabs": pins, "workspaces": wsPins})
	})
	mux.HandleFunc("/api/herdr/mutes", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		ws, tabs := []any{"w1"}, []any{"w1:t1"}
		if r.Method == http.MethodPut {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			muted = append(muted, b)
		}
		for _, b := range muted {
			if t, ok := b["tab"].(string); ok {
				tabs = append(tabs, t)
			}
			if w, ok := b["workspace"].(string); ok {
				ws = append(ws, w)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": ws, "tabs": tabs})
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"snapshot","snapshot":{"workspaces":[],"tabs":[],"panes":[]}}`))
		for {
			select {
			case v := <-msgs:
				b, _ := json.Marshal(v)
				_ = c.Write(r.Context(), websocket.MessageText, b)
			case <-r.Context().Done():
				return
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	s.Start()
	t.Cleanup(s.Stop)
	waitPins(t, s, []string{"w1:t0", "w1:t1", "w1:t2"})
	waitWsPins(t, s, []string{"w0", "w1", "w2"})
	for end := time.Now().Add(5 * time.Second); !s.State().MutedTabs["w1:t1"]; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("mutes never came")
		}
	}

	msgs <- map[string]any{"type": "migrate", "legacy": 2.0, "core": "running"}
	msgs <- map[string]any{"type": "moved", "moved": map[string]any{
		"from_pane": "w1:p1", "from_tab": "w1:t1", "from_workspace": "w1", "to_pane": "hc:p5", "to_tab": "hc:t5", "to_workspace": "hc:w4",
	}}
	waitPins(t, s, []string{"w1:t0", "hc:t5", "w1:t2"})
	waitWsPins(t, s, []string{"w0", "hc:w4", "w2"})
	for end := time.Now().Add(5 * time.Second); !(s.State().MutedTabs["hc:t5"] && s.State().Muted["hc:w4"]); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("mutes %v %v", s.State().MutedTabs, s.State().Muted)
		}
	}
	st := s.State()
	if st.MovedTo("w1:p1") != "hc:p5" || st.Migration.Legacy != 2 || st.Migration.Core != "running" {
		t.Fatalf("%+v %v", st.Migration, st.Moves)
	}
	mu.Lock()
	got := pins
	mu.Unlock()
	if !reflect.DeepEqual(got, []any{"w1:t0", "hc:t5", "w1:t2"}) {
		t.Fatalf("host's pins %v", got)
	}
}

func TestMigrateReportsRefusal(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/migrate", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"code":"herdr_unavailable","message":"herdr is not running"}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	s.update(func(st *State) { st.Migration = Migration{Known: true, Legacy: 2, Core: "running"} })
	if err := s.Migrate(context.Background()); err == nil || err.Error() != "herdr is not running" {
		t.Fatal(err)
	}
	if m := s.State().Migration; m.Running || !m.Finished || m.Error != "herdr is not running" {
		t.Fatalf("%+v", m)
	}
}
