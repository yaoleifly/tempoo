package bots

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

// A person arranges the bots, and every client reads that order from the
// computer (X: @ycyc0421).
func TestBotsKeepTheOrderAPersonGaveThem(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	orch := NewOrchestrator(reg)
	host := &fakeHost{db: db}
	orch.Attach(host)
	r := router.New("")
	Register(r, RoutesDeps{Orchestrator: orch})

	do := func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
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
	ids := map[string]string{} // name → id
	names := map[string]string{DefaultBotID: "Alma"}
	add := func(name string) {
		t.Helper()
		b, err := reg.CreateBot(ctx, CreateBotInput{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		// Bots made within one second would tie.
		if _, err := db.Exec(`UPDATE bots SET created_at = ? WHERE id = ?`, "2026-01-01T00:00:0"+string(rune('0'+len(ids)))+"Z", b.ID); err != nil {
			t.Fatal(err)
		}
		ids[name], names[b.ID] = b.ID, name
	}
	list := func(want string, arranged bool) {
		t.Helper()
		var got struct {
			Bots     []BotProfile `json:"bots"`
			Arranged *bool        `json:"arranged"`
		}
		if err := json.Unmarshal(do("GET", "/api/bots?all=1", nil, nil).Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		var have []string
		for _, b := range got.Bots {
			have = append(have, names[b.ID])
		}
		if s := strings.Join(have, " "); s != want {
			t.Errorf("order = %q, want %q", s, want)
		}
		if got.Arranged == nil || *got.Arranged != arranged {
			t.Errorf("arranged = %v, want %v", got.Arranged, arranged)
		}
	}
	order := func(names ...string) *httptest.ResponseRecorder {
		t.Helper()
		in := []string{}
		for _, n := range names {
			if id := ids[n]; id != "" {
				n = id
			}
			in = append(in, n)
		}
		return do("PUT", "/api/bots/order", map[string]any{"ids": in}, nil)
	}

	for _, n := range []string{"Ada", "Bea", "Cid", "Dov"} {
		add(n)
	}
	list("Alma Ada Bea Cid Dov", false)

	host.clearEvents()
	if rec := order("Dov", "Ada", "Bea", "Cid"); rec.Code != 200 {
		t.Fatalf("order: %d %s", rec.Code, rec.Body.String())
	}
	list("Alma Dov Ada Bea Cid", true)
	host.evMu.Lock()
	told := slices.ContainsFunc(host.events, func(e fakeEvent) bool { return e.typ == "bot_state_changed" })
	host.evMu.Unlock()
	if !told {
		t.Error("no client was told that the order changed")
	}

	// A client that shows some of the bots moves those only.
	off := false
	if _, err := reg.UpdateBot(ctx, ids["Ada"], UpdateBotInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	order("Cid", "Dov", "Bea")
	list("Alma Cid Ada Dov Bea", true)

	// A bot made later comes after those a person placed.
	add("Eve")
	list("Alma Cid Ada Dov Bea Eve", true)

	// The default bot stays first; unknown and repeated ids change nothing.
	order("Eve", DefaultBotID, "gone", "Eve", "Cid")
	list("Alma Eve Ada Dov Bea Cid", true)

	// A bot may not rearrange its owner's list from a tool turn.
	tok := orch.Tokens.Issue(TurnTokenIdentity{BotID: DefaultBotID, ThreadID: "th_1"})
	if rec := do("PUT", "/api/bots/order", map[string]any{"ids": []string{ids["Ada"]}}, map[string]string{"X-Alma-Turn-Token": tok}); rec.Code != 403 {
		t.Errorf("a tool turn's order: %d, want 403", rec.Code)
	}
	if rec := do("PUT", "/api/bots/order", map[string]any{}, nil); rec.Code != 400 {
		t.Errorf("no ids: %d, want 400", rec.Code)
	}
	list("Alma Eve Ada Dov Bea Cid", true)

	// An empty list puts back the order they were made in.
	order()
	list("Alma Ada Bea Cid Dov Eve", false)
}

// A database made before the column existed gets it, with its bots.
func TestBotOrderOnAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	db, dir := openTestDB(t)
	if err := EnsureTables(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE bots DROP COLUMN sort_order`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bots (id, slug, name, soul_path, created_at, updated_at) VALUES ('b1','one','One','','1','1'), ('b2','two','Two','','2','2')`); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	if err := reg.OrderBots(ctx, []string{"b2", "b1"}); err != nil {
		t.Fatal(err)
	}
	list, err := reg.ListBots(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range list {
		got = append(got, b.ID)
	}
	if want := []string{DefaultBotID, "b2", "b1"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}
