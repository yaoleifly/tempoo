package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/trash"
)

// Creating, updating, or deleting a bot via HTTP must broadcast
// bot_state_changed on /ws/threads even after wireBotCheckIns attaches its
// own Registry listener (GitHub: yetone/alma#27).
func TestBotHTTPMutationsBroadcastAfterWireBotCheckIns(t *testing.T) {
	db, dir := openBotsServerTestDB(t)
	t.Setenv("ALMA_USER_DATA_DIR", dir)
	home := t.TempDir() // the deleted bot's folder goes to this home's trash
	t.Setenv("XDG_DATA_HOME", home)
	defer func(old func() (string, error)) { trash.Home = old }(trash.Home)
	trash.Home = func() (string, error) { return home, nil }

	s := &Server{
		cfg:      Config{DataDir: dir},
		db:       db,
		Registry: router.New(""),
		Cron:     &cron.Service{},
	}
	s.Threads = threads.New(func() string { return "" }, "", nil, nil, nil)
	s.Threads.EnableControls(&threads.Controls{Gen: &genreg.Registry{}, DB: s.DB})
	s.Threads.LocalHub = func() bool { return true }

	var mu sync.Mutex
	var types []string
	s.Threads.OnBroadcast = func(frame []byte) {
		var env struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(frame, &env) == nil && env.Type != "" {
			mu.Lock()
			types = append(types, env.Type)
			mu.Unlock()
		}
	}

	s.initBots(&threadshttp.Service{DB: s.DB}, nil)
	s.wireBotCheckIns()

	do := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		rt := s.Registry.Lookup(req)
		if rt == nil {
			t.Fatalf("route not found: %s %s", method, path)
		}
		if err := rt.Handler(rec, req, raw, false); err != nil {
			t.Fatalf("handler error on %s %s: %v", method, path, err)
		}
		return rec
	}

	countBotEvents := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, typ := range types {
			if typ == "bot_state_changed" {
				n++
			}
		}
		return n
	}

	rec := do("POST", "/api/bots", map[string]any{"name": "Mobile Bot"})
	if rec.Code != 200 {
		t.Fatalf("POST /api/bots: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID         string `json:"id"`
		DmThreadID string `json:"dmThreadId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("unexpected POST /api/bots body: %s (%v)", rec.Body.String(), err)
	}
	afterCreate := countBotEvents()
	if afterCreate == 0 {
		t.Fatalf("POST /api/bots did not broadcast bot_state_changed (saw %v)", types)
	}

	if rec := do("PUT", "/api/bots/"+created.ID, map[string]any{"name": "Renamed Bot"}); rec.Code != 200 {
		t.Fatalf("PUT /api/bots/:id: %d %s", rec.Code, rec.Body.String())
	}
	afterUpdate := countBotEvents()
	if afterUpdate <= afterCreate {
		t.Fatalf("PUT /api/bots/:id did not broadcast bot_state_changed (before=%d after=%d)", afterCreate, afterUpdate)
	}

	if rec := do("DELETE", "/api/bots/"+created.ID, nil); rec.Code != 200 {
		t.Fatalf("DELETE /api/bots/:id: %d %s", rec.Code, rec.Body.String())
	}
	if afterDelete := countBotEvents(); afterDelete <= afterUpdate {
		t.Fatalf("DELETE /api/bots/:id did not broadcast bot_state_changed (before=%d after=%d)", afterUpdate, afterDelete)
	}
}
