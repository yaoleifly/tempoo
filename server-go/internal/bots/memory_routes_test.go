package bots

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func TestBotMemoryAndRoutineRoutes(t *testing.T) {
	ctx := context.Background()
	db, dir := migratedDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(ctx, "th_main")
	orch := NewOrchestrator(reg)
	orch.Attach(&fakeHost{db: db})
	mira, _ := reg.CreateBot(ctx, CreateBotInput{Name: "Mira", Slug: "mira"})
	nova, _ := reg.CreateBot(ctx, CreateBotInput{Name: "Nova", Slug: "nova"})
	deleted := ""
	var edited []string
	chatLimit := 0
	r := router.New("")
	Register(r, RoutesDeps{
		Orchestrator: orch,
		ListRoutines: func(_ context.Context, b *BotProfile) ([]any, error) {
			// The cron service's jobs are *jsonx.Object, not maps: the list
			// once went out as [{}], rows with no name, time or id.
			job, _ := jsonx.Parse([]byte(`{"id":"job_` + b.ID + `","name":"Morning brief","scheduleType":"cron","schedule":"0 9 * * *","enabled":true,"nextRunAt":"2026-12-21T01:00:00.000Z","payload":{"botId":"` + b.ID + `"}}`))
			return []any{job}, nil
		},
		SearchMemories: func(_ context.Context, b *BotProfile, q string, _ int) []MemoryHit {
			return []MemoryHit{{Source: "memory", ID: "m_" + b.ID, Content: q, Score: 0.9}}
		},
		SearchChats: func(_ context.Context, b *BotProfile, q string, limit int) []MemoryHit {
			chatLimit = limit
			return []MemoryHit{{Source: "chat", Text: "said " + q, ThreadID: "dm_" + b.ID, MessageID: "u1", Author: "user"}}
		},
		OnBotDeleted: func(_ context.Context, b *BotProfile) { deleted = b.ID },
		OnBotEdited: func(_ context.Context, before, after *BotProfile) {
			edited = append(edited, before.Name+" > "+after.Name)
		},
	})
	do := func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		rt := r.Lookup(req)
		if rt == nil {
			t.Fatalf("no route %s %s", method, path)
		}
		if err := rt.Handler(rec, req, raw, false); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return rec
	}
	var mem BotMemory
	rec := do("GET", "/api/bots/mira/memory", nil, nil)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &mem) != nil || mem.Dir != filepath.Join(dir, "bots", mira.ID) || mem.Memory != "" {
		t.Fatalf("get: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("GET", "/api/bots/ghost/memory", nil, nil); rec.Code != 404 {
		t.Fatalf("unknown bot: %d", rec.Code)
	}
	// The owner edits it; another bot may not.
	if rec := do("PUT", "/api/bots/mira/memory", map[string]any{"content": "likes tea\n"}, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "likes tea") {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	novaTok := orch.Tokens.Issue(TurnTokenIdentity{BotID: nova.ID, ThreadID: "t"})
	if rec := do("PUT", "/api/bots/mira/memory", map[string]any{"content": "hijack"}, map[string]string{"X-Alma-Turn-Token": novaTok}); rec.Code != 403 {
		t.Fatalf("another bot wrote mira's memory: %d", rec.Code)
	}
	miraTok := orch.Tokens.Issue(TurnTokenIdentity{BotID: mira.ID, ThreadID: "t"})
	if rec := do("PUT", "/api/bots/mira/memory", map[string]any{"content": "likes tea\nand Kyoto\n"}, map[string]string{"X-Alma-Turn-Token": miraTok}); rec.Code != 200 {
		t.Fatalf("mira's own write: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("PUT", "/api/bots/mira/memory", map[string]any{}, nil); rec.Code != 400 {
		t.Fatalf("no content: %d", rec.Code)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "MEMORY.md")); strings.Contains(string(raw), "tea") {
		t.Fatal("a bot's memory landed in the default agent's MEMORY.md")
	}
	// Who is told of an edit hears what it was before.
	if rec := do("PUT", "/api/bots/mira", map[string]any{"name": "Mira B"}, nil); rec.Code != 200 || len(edited) != 1 || edited[0] != mira.Name+" > Mira B" {
		t.Fatalf("edit: %d %v", rec.Code, edited)
	}
	// Notes.
	_ = os.MkdirAll(filepath.Join(dir, "bots", mira.ID, "memory"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "bots", mira.ID, "memory", "2026-12-20.md"), []byte("tea in Kyoto\n"), 0o644)
	if rec := do("GET", "/api/bots/mira/memory/notes/2026-12-20", nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"content":"tea in Kyoto\n"`) {
		t.Fatalf("note: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("GET", "/api/bots/mira/memory/notes/2026-12-19", nil, nil); rec.Code != 404 {
		t.Fatalf("missing note: %d", rec.Code)
	}
	if rec := do("GET", "/api/bots/mira/memory/notes/bad", nil, nil); rec.Code != 400 {
		t.Fatalf("bad date: %d", rec.Code)
	}
	// Search: file lines + semantic memories + the bot's own chats.
	var res struct {
		Results []MemoryHit `json:"results"`
	}
	rec = do("GET", "/api/bots/mira/memory/search?q=kyoto", nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if len(res.Results) != 4 || res.Results[0].Source != "file" || res.Results[2].ID != "m_"+mira.ID {
		t.Fatalf("search: %s", rec.Body.String())
	}
	if c := res.Results[3]; c.Source != "chat" || c.ThreadID != "dm_"+mira.ID || c.Text != "said kyoto" || chatLimit != 10 {
		t.Fatalf("chat hit: %+v limit %d", c, chatLimit)
	}
	res.Results = nil
	rec = do("GET", "/api/bots/mira/memory/search?q=kyoto&chats=0", nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if len(res.Results) != 3 {
		t.Fatalf("chats=0: %s", rec.Body.String())
	}
	if rec := do("GET", "/api/bots/mira/memory/search", nil, nil); rec.Code != 400 {
		t.Fatalf("no q: %d", rec.Code)
	}
	// Routines.
	rec = do("GET", "/api/bots/mira/routines", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"routines":[{"id":"job_`+mira.ID+`","name":"Morning brief","scheduleType":"cron","schedule":"0 9 * * *","enabled":true,"nextRunAt":"2026-12-21T01:00:00.000Z"`) {
		t.Fatalf("routines: %s", rec.Body.String())
	}
	// Deleting a bot takes its routines with it.
	if rec := do("DELETE", "/api/bots/"+nova.ID, nil, nil); rec.Code != 200 || deleted != nova.ID {
		t.Fatalf("delete: %d deleted=%q %s", rec.Code, deleted, rec.Body.String())
	}
}
