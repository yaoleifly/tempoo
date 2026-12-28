package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// effortServer is one Alma server with several clients on it: every write
// is announced to all of them, and each reads the settings again.
type effortServer struct {
	mu      sync.Mutex
	ui      map[string]any
	writes  int
	clients []*App
}

func (s *effortServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != "/api/settings" {
		_, _ = w.Write([]byte("{}"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method != http.MethodGet {
		var p struct{ UI map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&p)
		for k, v := range p.UI {
			s.ui[k] = v
		}
		s.writes++
		for _, a := range s.clients {
			go a.syncSettingsEvent(a.client, api.Event{Type: "settings_updated"})
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ui": s.ui, "general": map[string]any{}})
}

func (s *effortServer) held() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, _ := s.ui[cmpEffortUIKey].(string)
	return e, s.writes
}

// Two windows on one server that stand at different levels: the one with a
// choice of its own says so once, and neither answers the other (#680).
func TestTwoClientsDoNotFightOverTheEffort(t *testing.T) {
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	s := &effortServer{ui: map[string]any{cmpEffortUIKey: "low", "sidebarMode": "simple"}}
	srv := httptest.NewServer(s)
	defer srv.Close()
	client := func(level string, chosen bool) *App {
		a := New()
		a.client = api.NewClient(srv.URL)
		q := make(chan func(), 4096)
		a.post = func(fn func()) { q <- fn }
		a.cmpInit()
		a.cmp.prefsRead, a.cmp.lastEffort, a.cmp.effortUnsent = true, level, chosen
		done := make(chan struct{})
		go func() {
			for {
				select {
				case fn := <-q:
					fn()
				case <-done:
					return
				}
			}
		}()
		t.Cleanup(func() { close(done) })
		return a
	}
	window := client("high", true) // read from native-composer.json
	page := client("medium", false)
	s.mu.Lock()
	s.clients = []*App{window, page}
	s.mu.Unlock()
	window.loadSettings(window.client)
	page.loadSettings(page.client)
	time.Sleep(700 * time.Millisecond)
	if e, n := s.held(); e != "high" || n > 2 {
		t.Fatalf("after opening both: %q after %d writes, want high after one", e, n)
	}

	// A level picked in the page is the last choice, and stays.
	page.post(func() { page.cmpSetEffort("", "low") })
	time.Sleep(700 * time.Millisecond)
	if e, n := s.held(); e != "low" || n > 4 {
		t.Fatalf("after a pick in the page: %q after %d writes", e, n)
	}
	got := make(chan string, 1)
	window.post(func() { got <- window.cmp.lastEffort })
	if e := <-got; e != "high" {
		t.Fatalf("the pick moved the window's own level to %q", e)
	}
}
