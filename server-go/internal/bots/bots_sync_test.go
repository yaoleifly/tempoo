package bots

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

// Every bot, proposal, channel, group, SOUL.md, and MEMORY.md write must
// broadcast bot_state_changed so desktop and mobile clients refresh their
// Bots list without restarting (GitHub: yetone/alma#27). Adding another
// Registry change listener (such as proactive check-in syncing) must not
// overwrite the broadcast listener, and reads must stay quiet.
func TestBotMutationsBroadcastBotStateChanged(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "th_main")
	orch := NewOrchestrator(reg)
	host := &fakeHost{db: db}
	orch.Attach(host)

	var extraCalls atomic.Int32
	reg.AddOnChange(nil)
	reg.AddOnChange(func() { extraCalls.Add(1) })

	r := router.New("")
	Register(r, RoutesDeps{Orchestrator: orch})

	do := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		rt := r.Lookup(req)
		if rt == nil {
			t.Fatalf("route not found: %s %s", method, path)
		}
		if err := rt.Handler(rec, req, raw, false); err != nil {
			t.Fatalf("handler error on %s %s: %v", method, path, err)
		}
		return rec
	}

	botEvents := func() int {
		host.evMu.Lock()
		defer host.evMu.Unlock()
		n := 0
		for _, e := range host.events {
			if e.typ == "bot_state_changed" {
				n++
			}
		}
		return n
	}

	expectBroadcast := func(label string, fn func()) {
		t.Helper()
		beforeEv := botEvents()
		beforeExtra := extraCalls.Load()
		fn()
		if got := botEvents(); got <= beforeEv {
			t.Fatalf("%s: expected bot_state_changed broadcast (before=%d after=%d)", label, beforeEv, got)
		}
		if got := extraCalls.Load(); got <= beforeExtra {
			t.Fatalf("%s: expected secondary AddOnChange listener to run (before=%d after=%d)", label, beforeExtra, got)
		}
	}

	// Reading bots must not broadcast (would loop clients that refetch on bot_state_changed).
	if rec := do("GET", "/api/bots?all=1", nil); rec.Code != 200 {
		t.Fatalf("GET /api/bots: %d %s", rec.Code, rec.Body.String())
	}
	if n := botEvents(); n != 0 {
		t.Fatalf("GET /api/bots broadcast %d bot_state_changed event(s), want 0", n)
	}

	var createdID string
	expectBroadcast("POST /api/bots", func() {
		rec := do("POST", "/api/bots", map[string]any{"name": "Writer", "createDm": false})
		if rec.Code != 200 {
			t.Fatalf("POST /api/bots: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		createdID = out.ID
	})
	if createdID == "" {
		t.Fatal("POST /api/bots returned empty id")
	}

	expectBroadcast("POST /api/bots/from-template", func() {
		rec := do("POST", "/api/bots/from-template", map[string]any{"templateId": "designer", "createDm": false})
		if rec.Code != 200 {
			t.Fatalf("POST /api/bots/from-template: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("PUT /api/bots/:id", func() {
		rec := do("PUT", "/api/bots/"+createdID, map[string]any{"name": "Editor"})
		if rec.Code != 200 {
			t.Fatalf("PUT /api/bots/:id: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("PUT /api/bots/:id/soul", func() {
		rec := do("PUT", "/api/bots/"+createdID+"/soul", map[string]any{"content": "# Editor"})
		if rec.Code != 200 {
			t.Fatalf("PUT /api/bots/:id/soul: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("PUT /api/bots/:id/memory", func() {
		rec := do("PUT", "/api/bots/"+createdID+"/memory", map[string]any{"content": "Remembers things"})
		if rec.Code != 200 {
			t.Fatalf("PUT /api/bots/:id/memory: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("POST /api/bots/:id/channels", func() {
		rec := do("POST", "/api/bots/"+createdID+"/channels", map[string]any{
			"platform": "telegram", "chatId": "1001", "name": "Ops",
		})
		if rec.Code != 200 {
			t.Fatalf("POST /api/bots/:id/channels: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("DELETE /api/bots/:id/channels", func() {
		rec := do("DELETE", "/api/bots/"+createdID+"/channels?platform=telegram&chatId=1001", nil)
		if rec.Code != 200 {
			t.Fatalf("DELETE /api/bots/:id/channels: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("POST /api/bots/:id/groups", func() {
		rec := do("POST", "/api/bots/"+createdID+"/groups", map[string]any{
			"targetKind": "team_channel", "platform": "team", "targetId": "general",
		})
		if rec.Code != 200 {
			t.Fatalf("POST /api/bots/:id/groups: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("DELETE /api/bots/:id/groups/:target", func() {
		rec := do("DELETE", "/api/bots/"+createdID+"/groups/general", nil)
		if rec.Code != 200 {
			t.Fatalf("DELETE /api/bots/:id/groups: %d %s", rec.Code, rec.Body.String())
		}
	})

	var propID string
	expectBroadcast("POST /api/bots/proposals", func() {
		rec := do("POST", "/api/bots/proposals", map[string]any{"name": "Scout", "reason": "tracks releases"})
		if rec.Code != 200 {
			t.Fatalf("POST /api/bots/proposals: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		propID = out.ID
	})

	expectBroadcast("POST /api/bots/proposals/:id", func() {
		rec := do("POST", "/api/bots/proposals/"+propID, map[string]any{"decision": "deny"})
		if rec.Code != 200 {
			t.Fatalf("POST /api/bots/proposals/:id: %d %s", rec.Code, rec.Body.String())
		}
	})

	expectBroadcast("DELETE /api/bots/:id", func() {
		rec := do("DELETE", "/api/bots/"+createdID, nil)
		if rec.Code != 200 {
			t.Fatalf("DELETE /api/bots/:id: %d %s", rec.Code, rec.Body.String())
		}
	})
}
