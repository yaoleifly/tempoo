package server

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/modelcaps"
	"github.com/yetone/alma/server-go/internal/nodechild"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/store"
)

// G172: a personal reply's cost is priced in Go while Node is idle, as
// calculateCost(usage, resolveModelPricing(model)).totalCost; what Go does
// not read goes to Node.
func TestG172CostOf(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	for _, q := range []string{
		`CREATE TABLE model_capabilities_cache (id TEXT PRIMARY KEY, capabilities TEXT NOT NULL, fetched_at TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE providers (id TEXT PRIMARY KEY, type TEXT, enabled INTEGER, available_models TEXT)`,
		`INSERT INTO model_capabilities_cache VALUES ('zz-listed', '{"pricing":{"input":1,"output":2}}', '` + now + `', '', '')`,
		`INSERT INTO providers VALUES ('p1', 'openai', 1, '[{"id":"zz-listed","capabilityOverrides":{"pricing":{"output":5,"cacheRead":0.1}}},{"id":"zz-odd","capabilityOverrides":{"pricing":{"input":"3"}}}]')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	caps := &modelcaps.Catalog{DB: func() *sql.DB { return db }, Fetch: func(context.Context, string, [][2]string) (any, error) {
		return nil, errors.New("offline")
	}}
	s := &Server{Child: nodechild.New(nodechild.Config{Lazy: true}), db: db, Caps: caps}
	var asked int
	h := &personal.NodeHost{DB: s.DB, Call: func(context.Context, any, bool) (any, error) {
		asked++
		return 7.0, nil
	}}
	s.personalCostGo(h)
	ctx := context.Background()
	usage := func(js string) any {
		v, err := jsonx.Parse([]byte(js))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	u := usage(`{"inputTokens":1000000,"outputTokens":200000,"cachedInputTokens":1000000,"cacheWriteInputTokens":null}`)

	if f := h.CostOf(ctx, "p1:zz-listed", u); f != 0 || asked != 0 { // cold: 0, the load starts
		t.Fatal(f, asked)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !caps.Ready() {
		if time.Now().After(deadline) {
			t.Fatal("the catalog never loaded")
		}
		time.Sleep(10 * time.Millisecond)
	}
	want := 200000.0/1_000_000*5 + 1000000.0/1_000_000*0.1 // the whole input came from the cache
	if f := h.CostOf(ctx, "p1:zz-listed", u); f != want || asked != 0 {
		t.Fatal(f, want, asked)
	}
	if f := h.CostOf(ctx, "zz-listed", usage(`"n/a"`)); f != 0 || asked != 0 {
		t.Fatal(f, asked)
	}
	if f := h.CostOf(ctx, "p1:zz-none", u); f != 0 || asked != 0 { // no price
		t.Fatal(f, asked)
	}

	// To Node: a plugin model, a string price, a string count.
	for i, c := range []struct {
		model string
		usage any
	}{
		{"plugin:a:b:m", u},
		{"p1:zz-odd", u},
		{"p1:zz-listed", usage(`{"inputTokens":"5"}`)},
	} {
		if f := h.CostOf(ctx, c.model, c.usage); f != 7 || asked != i+1 {
			t.Fatal(i, f, asked)
		}
	}
	t.Setenv("ALMA_NODE_GEN_LAZY_USAGE", "1")
	if f := h.CostOf(ctx, "p1:zz-listed", u); f != 7 || asked != 4 {
		t.Fatal(f, asked)
	}
}
