package usage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const statsSchema = `
CREATE TABLE usage_migration_status (id INTEGER PRIMARY KEY CHECK (id = 1), status TEXT NOT NULL DEFAULT 'pending', total_count INTEGER DEFAULT 0, migrated_count INTEGER DEFAULT 0, last_migrated_id TEXT, started_at TEXT, completed_at TEXT, error_message TEXT);
CREATE TABLE usage_records (id TEXT PRIMARY KEY, message_id TEXT NOT NULL, thread_id TEXT NOT NULL, model TEXT, provider_id TEXT, date TEXT NOT NULL,
  input_tokens INTEGER DEFAULT 0, output_tokens INTEGER DEFAULT 0, cached_input_tokens INTEGER DEFAULT 0, cache_write_input_tokens INTEGER DEFAULT 0,
  reasoning_tokens INTEGER DEFAULT 0, total_tokens INTEGER DEFAULT 0, timestamp TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE aux_usage_records (id TEXT PRIMARY KEY, purpose TEXT NOT NULL, model TEXT, provider_id TEXT, thread_id TEXT, date TEXT NOT NULL,
  input_tokens INTEGER DEFAULT 0, output_tokens INTEGER DEFAULT 0, cached_input_tokens INTEGER DEFAULT 0, cache_write_input_tokens INTEGER DEFAULT 0,
  reasoning_tokens INTEGER DEFAULT 0, total_tokens INTEGER DEFAULT 0, timestamp TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL);
`

type fakePricer struct {
	ready   bool
	prices  map[string]string // model → pricing JSON
	plugins map[string]string
	asked   []string
	err     error
}

func (f *fakePricer) price(_ context.Context, models, ids []string) (bool, []any, []any, error) {
	f.asked = append(f.asked, strings.Join(models, ",")+"|"+strings.Join(ids, ","))
	if f.err != nil {
		return false, nil, nil, f.err
	}
	pr := make([]any, len(models))
	for i, m := range models {
		if s, ok := f.prices[m]; ok && f.ready {
			v, err := jsonx.Parse([]byte(s))
			if err != nil {
				panic(err)
			}
			pr[i] = v
		}
	}
	pl := make([]any, len(ids))
	for i, id := range ids {
		if n, ok := f.plugins[id]; ok {
			pl[i] = n
		}
	}
	return f.ready, pr, pl, nil
}

func seedStats(t *testing.T) *sql.DB {
	t.Helper()
	db := routetest.DB(t, statsSchema)
	ex := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	ex(`INSERT INTO providers VALUES ('p1', 'Prov One', 'openai'), ('plugin:x:y', 'Stale', 'custom')`)
	rec := func(table, id string, model any, date string, in, out, cached, total int) {
		t.Helper()
		extra, val := "message_id, thread_id", "'m', 't'"
		if table == "aux_usage_records" {
			extra, val = "purpose", "'tool'"
		}
		ex(`INSERT INTO `+table+` (id, `+extra+`, model, date, input_tokens, output_tokens, cached_input_tokens, reasoning_tokens, total_tokens, timestamp, created_at)
			VALUES (?, `+val+`, ?, ?, ?, ?, ?, 1, ?, ?, 'c')`, id, model, date, in, out, cached, total, date+"T06:00:00.000Z")
	}
	rec("usage_records", "r1", "p1:m1", "2026-11-10", 1_000_000, 100_000, 200_000, 1_300_000)
	rec("usage_records", "r2", "p1:m2", "2026-11-11", 10, 20, 0, 30)
	rec("usage_records", "r3", "plugin:x:y:m3", "2026-11-12", 5, 5, 0, 10)
	rec("usage_records", "r4", "123", "2026-11-12", 1, 1, 0, 2)
	rec("usage_records", "r5", nil, "2026-11-01", 7, 0, 0, 7)
	rec("aux_usage_records", "a1", "p1:m1", "2026-11-10", 1_000_000, 0, 0, 1_000_000)
	rec("aux_usage_records", "a2", "p2:m9", "2026-11-09", 4, 0, 0, 4)
	ex(`UPDATE usage_records SET provider_id = 'p1' WHERE model LIKE 'p1:%'`)
	ex(`UPDATE aux_usage_records SET provider_id = 'p1' WHERE model LIKE 'p1:%'`)
	return db
}

func statsAt(t *testing.T, db *sql.DB, q string, p *fakePricer) (*jsonx.Object, error) {
	t.Helper()
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
	return Stats(context.Background(), db, q, time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC), p.price)
}

func pick(o *jsonx.Object, list string, fields ...string) string {
	var out []string
	l, _ := o.Val(list).([]any)
	for _, e := range l {
		eo, _ := jsonx.AsObject(e)
		var parts []string
		for _, f := range fields {
			parts = append(parts, jsonx.MarshalString(eo.Val(f)))
		}
		out = append(out, strings.Join(parts, " "))
	}
	return strings.Join(out, "; ")
}

func TestB53Stats(t *testing.T) {
	db := seedStats(t)
	p := &fakePricer{ready: true, prices: map[string]string{
		"p1:m1": `{"input":3,"output":15,"cacheRead":0.3,"cacheWrite":null}`,
		"p1:m2": `{"input":0,"output":0}`,
	}, plugins: map[string]string{"plugin:x:y": "Plug"}}

	if _, err := statsAt(t, db, "", p); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("no migration row: %v", err)
	}
	db.Exec(`INSERT INTO usage_migration_status (id, status) VALUES (1, 'completed')`)

	o, err := statsAt(t, db, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.asked[len(p.asked)-1]; got != "unknown,p2:m9,p1:m1,p1:m2,123,plugin:x:y:m3|p2,p1,plugin:x:y" {
		t.Fatalf("asked %s", got)
	}
	if got := pick(o, "byModel", "modelId", "providerId", "providerName", "totalTokens", "pricingStatus"); got !=
		`"m1" "p1" "Prov One" 2300000 "priced"; "m2" "p1" "Prov One" 30 "included"; "m3" "plugin:x:y" "Plug" 10 "unknown"; `+
			`"unknown" "" "unknown" 7 "unknown"; "m9" "p2" "p2" 4 "unknown"; "123" "" "unknown" 2 "unknown"` {
		t.Fatalf("byModel %s", got)
	}
	if got := pick(o, "byProvider", "providerId", "providerName", "providerType", "messageCount", "pricingStatus"); got !=
		`"p1" "Prov One" "openai" 3 "priced"; "plugin:x:y" "Plug" "plugin" 1 "unknown"; "p2" "p2" "unknown" 1 "unknown"` {
		t.Fatalf("byProvider %s", got)
	}
	if got := pick(o, "byDate", "date", "inputTokens", "messageCount"); got !=
		`"2026-11-01" 7 1; "2026-11-09" 4 1; "2026-11-10" 2000000 2; "2026-11-11" 10 1; "2026-11-12" 6 2` {
		t.Fatalf("byDate %s", got)
	}
	sum, _ := jsonx.AsObject(o.Val("summary"))
	sum.Delete("totalCost")
	if got := jsonx.MarshalString(sum); got != `{"totalInputTokens":2000027,"totalOutputTokens":100026,"totalCachedTokens":200000,"totalCacheWriteTokens":0,"totalReasoningTokens":7,"totalTokens":2300053,"messageCount":7,"includedModelCount":1,"unknownPricingModelCount":4}` {
		t.Fatalf("summary %s", got)
	}
	m1, _ := jsonx.AsObject(o.Val("byModel").([]any)[0])
	if c := m1.Val("cost").(float64); c < 6.9599 || c > 6.9601 {
		t.Fatalf("cost %v", c)
	}
	act := o.Val("activityData").([]any)
	first, _ := jsonx.AsObject(act[0])
	last, _ := jsonx.AsObject(act[len(act)-1])
	peak, _ := jsonx.AsObject(act[len(act)-3])
	if len(act) != 366 || jsonx.MarshalString(first) != `{"date":"2025-11-12","count":0,"level":0}` ||
		jsonx.MarshalString(last) != `{"date":"2026-11-12","count":12,"level":1}` ||
		jsonx.MarshalString(peak) != `{"date":"2026-11-10","count":2100000,"level":4}` || o.Val("pricingReady") != true {
		t.Fatalf("activity %d %s %s %s", len(act), first, last, peak)
	}

	// Filters: the period, explicit dates, provider and model.
	for q, want := range map[string]string{
		"period=day":             `"2026-11-12"`,
		"period=week&period=day": `"2026-11-01"; "2026-11-09"; "2026-11-10"; "2026-11-11"; "2026-11-12"`,
		"period=week":            `"2026-11-09"; "2026-11-10"; "2026-11-11"; "2026-11-12"`,
		"startDate=2026-11-10&endDate=2026-11-11Z": `"2026-11-10"; "2026-11-11"`,
		"providerId=p1": `"2026-11-10"; "2026-11-11"`,
		"modelId=m9":    `"2026-11-09"`,
		"modelId=123":   `"2026-11-12"`,
	} {
		o, err := statsAt(t, db, q, p)
		if err != nil {
			t.Fatal(q, err)
		}
		if got := pick(o, "byDate", "date"); got != want {
			t.Fatalf("%s: %s", q, got)
		}
	}

	// The price list still loading: no costs, every model unknown.
	p.ready = false
	o, err = statsAt(t, db, "", p)
	if err != nil {
		t.Fatal(err)
	}
	sum, _ = jsonx.AsObject(o.Val("summary"))
	if sum.Val("totalCost") != 0.0 || sum.Val("unknownPricingModelCount") != 6.0 || o.Val("pricingReady") != false {
		t.Fatalf("not ready %s", jsonx.MarshalString(sum))
	}

	// Left to Node.
	p.ready = true
	p.prices["p1:m1"] = `{"input":"3"}`
	if _, err := statsAt(t, db, "", p); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("string price: %v", err)
	}
	delete(p.prices, "p1:m1")
	for _, q := range []string{"a=1;b=2", "x=%zz"} {
		if _, err := statsAt(t, db, q, p); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s: %v", q, err)
		}
	}
	p.err = errors.New("down")
	if _, err := statsAt(t, db, "", p); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("bridge down: %v", err)
	}
	p.err = nil
	db.Exec(`INSERT INTO usage_records (id, message_id, thread_id, model, date, timestamp, created_at) VALUES ('bad', 'm', 't', 'p1:m1', '11/12/2026', 'x', 'c')`)
	if _, err := statsAt(t, db, "", p); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("odd date: %v", err)
	}
	db.Exec(`DELETE FROM usage_records WHERE id = 'bad'`)
	db.Exec(`UPDATE usage_migration_status SET status = 'running'`)
	if _, err := statsAt(t, db, "", p); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("migration running: %v", err)
	}
}

// Today is the user's local day: east of UTC, usage between local midnight
// and UTC midnight carries yesterday's UTC date in the stored date column,
// and Today showed two bars (Discord: Lifesign).
func TestStatsTodayIsOneLocalDay(t *testing.T) {
	db := routetest.DB(t, statsSchema)
	for _, q := range []string{
		`INSERT INTO usage_migration_status (id, status) VALUES (1, 'completed')`,
		// 01:30 and 11:00 on 12-02 in UTC+8; the first is 12-01 in UTC.
		`INSERT INTO usage_records (id, message_id, thread_id, model, date, input_tokens, total_tokens, timestamp, created_at)
			VALUES ('a', 'm', 't', 'p:m', '2026-12-01', 3, 3, '2026-12-01T17:30:00.000Z', 'c'),
			       ('b', 'm', 't', 'p:m', '2026-12-02', 4, 4, '2026-12-02T03:00:00.000Z', 'c'),
			       ('c', 'm', 't', 'p:m', '2026-12-01', 9, 9, '2026-12-01T15:00:00.000Z', 'c')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Local
	time.Local = time.FixedZone("UTC+8", 8*3600)
	t.Cleanup(func() { time.Local = old })
	p := &fakePricer{ready: true}
	o, err := Stats(context.Background(), db, "period=day", time.Date(2026, 12, 2, 4, 0, 0, 0, time.UTC), p.price)
	if err != nil {
		t.Fatal(err)
	}
	if got := pick(o, "byDate", "date", "inputTokens"); got != `"2026-12-02" 7` {
		t.Fatalf("byDate %s", got)
	}
	act, _ := o.Val("activityData").([]any)
	last, _ := jsonx.AsObject(act[len(act)-1])
	prev, _ := jsonx.AsObject(act[len(act)-2])
	if last.Val("date") != "2026-12-02" || jsonx.MarshalString(last.Val("count")) != "7" ||
		prev.Val("date") != "2026-12-01" || jsonx.MarshalString(prev.Val("count")) != "9" {
		t.Fatalf("activity tail %v %v", jsonx.MarshalString(prev), jsonx.MarshalString(last))
	}
}
