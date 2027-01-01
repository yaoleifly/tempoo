package turns

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/store"
)

func TestUsageRecordOwed(t *testing.T) {
	ms := 1.0
	for _, c := range []struct {
		name string
		o    *nodebridge.TurnOutcome
		want bool
	}{
		{"no outcome", nil, false},
		{"no usage", &nodebridge.TurnOutcome{MessageStorageID: "m", FirstTokenAtMs: &ms}, false},
		{"null usage", &nodebridge.TurnOutcome{MessageStorageID: "m", TotalUsage: json.RawMessage("null"), FirstTokenAtMs: &ms}, false},
		{"no row id", &nodebridge.TurnOutcome{TotalUsage: json.RawMessage(`{"inputTokens":1}`)}, false},
		{"counts", &nodebridge.TurnOutcome{MessageStorageID: "m", TotalUsage: json.RawMessage(`{"inputTokens":1}`)}, true},
		{"cache write only", &nodebridge.TurnOutcome{MessageStorageID: "m", TotalUsage: json.RawMessage(`{"inputTokenDetails":{},"outputTokenDetails":{}}`), CacheWriteInputTokens: &ms}, true},
		{"times only", &nodebridge.TurnOutcome{MessageStorageID: "m", TotalUsage: json.RawMessage(`{}`), LastStreamAtMs: &ms}, true},
		{"nothing to report", &nodebridge.TurnOutcome{MessageStorageID: "m", TotalUsage: json.RawMessage(`{"inputTokenDetails":{},"outputTokenDetails":{}}`)}, false},
	} {
		if _, got := usageRecordOwed(c.o); got != c.want {
			t.Errorf("%s: owed = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestWriteUsageRecord(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE chat_messages (id TEXT PRIMARY KEY, timestamp TEXT)`,
		`CREATE TABLE usage_records (id TEXT PRIMARY KEY, message_id TEXT NOT NULL, thread_id TEXT NOT NULL, model TEXT, provider_id TEXT,
			date TEXT NOT NULL, input_tokens INTEGER DEFAULT 0, output_tokens INTEGER DEFAULT 0, cached_input_tokens INTEGER DEFAULT 0,
			cache_write_input_tokens INTEGER DEFAULT 0, reasoning_tokens INTEGER DEFAULT 0, total_tokens INTEGER DEFAULT 0,
			timestamp TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`INSERT INTO chat_messages VALUES ('t1--a', '2026-11-18T23:59:58.123Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 1, 2, 3, 4_000_000, time.UTC)
	o := &nodebridge.TurnOutcome{MessageStorageID: "t1--a", TotalUsage: json.RawMessage(`{"inputTokens":120,"outputTokens":30,"inputTokenDetails":{"cacheReadTokens":40},"outputTokenDetails":{"reasoningTokens":7}}`)}
	u, _ := usageRecordOwed(o)
	if err := writeUsageRecord(ctx, db, "t1", "p1", "m1", o.MessageStorageID, u, o.CacheWriteInputTokens, now); err != nil {
		t.Fatal(err)
	}
	row := func(id string) string {
		var s string
		if err := db.QueryRow(`SELECT id||'|'||message_id||'|'||thread_id||'|'||ifnull(model,'null')||'|'||ifnull(provider_id,'null')||'|'||date||'|'||
			input_tokens||'|'||output_tokens||'|'||cached_input_tokens||'|'||cache_write_input_tokens||'|'||reasoning_tokens||'|'||total_tokens||'|'||
			timestamp||'|'||created_at||'|'||typeof(total_tokens) FROM usage_records WHERE message_id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	want := "usage_t1--a|t1--a|t1|p1:m1|p1|2026-11-18|120|30|40|0|7|150|2026-11-18T23:59:58.123Z|2026-11-19T01:02:03.004Z|integer"
	if got := row("t1--a"); got != want {
		t.Fatalf("row = %s\nwant %s", got, want)
	}
	// A re-save updates the counts only.
	o.TotalUsage = json.RawMessage(`{"inputTokens":5,"totalTokens":9,"inputTokenDetails":{},"outputTokenDetails":{}}`)
	cw := 3.0
	o.CacheWriteInputTokens = &cw
	u, _ = usageRecordOwed(o)
	if err := writeUsageRecord(ctx, db, "t1", "p1", "m1", o.MessageStorageID, u, o.CacheWriteInputTokens, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	want = "usage_t1--a|t1--a|t1|p1:m1|p1|2026-11-18|5|0|0|3|0|9|2026-11-18T23:59:58.123Z|2026-11-19T01:02:03.004Z|integer"
	if got := row("t1--a"); got != want {
		t.Fatalf("re-save row = %s\nwant %s", got, want)
	}
	// No row: the date is now's; no model: model and provider null.
	o2 := &nodebridge.TurnOutcome{MessageStorageID: "t1--gone", TotalUsage: json.RawMessage(`{"outputTokens":2}`)}
	u, _ = usageRecordOwed(o2)
	if err := writeUsageRecord(ctx, db, "t1", "p1", "", o2.MessageStorageID, u, o2.CacheWriteInputTokens, now); err != nil {
		t.Fatal(err)
	}
	want = "usage_t1--gone|t1--gone|t1|null|null|2026-11-19|0|2|0|0|0|2|2026-11-19T01:02:03.004Z|2026-11-19T01:02:03.004Z|integer"
	if got := row("t1--gone"); got != want {
		t.Fatalf("no-row record = %s\nwant %s", got, want)
	}
}

func TestUsageRecordKillSwitch(t *testing.T) {
	t.Setenv("ALMA_NODE_USAGE_RECORD", "1")
	if usageRecordInGo() {
		t.Fatal("ALMA_NODE_USAGE_RECORD=1 must keep the usage record in Node")
	}
}

// A turn's row is all its requests, not the last one's (Discord:
// xiaoyumuxi; postmortem/413), and a turn that ends with no row of its own
// keeps its spend in aux_usage_records.
func TestTurnSpend(t *testing.T) {
	step := func(in, cached, out int) *ai.StepResult {
		total := in + out
		return &ai.StepResult{Usage: ai.Usage{InputTokens: &in, OutputTokens: &out, TotalTokens: &total,
			InputTokenDetails: ai.InputTokenDetails{CacheReadTokens: &cached}}}
	}
	written := step(3000, 2000, 30)
	cw := 500
	written.Usage.InputTokenDetails.CacheWriteTokens = &cw
	steps := []*ai.StepResult{step(1000, 0, 10), step(2000, 1000, 20), {}, written}
	// An ACP turn is one step: its counts are the last request's, the sum goes along.
	n := func(v int) *int { return &v }
	acp := &ai.StepResult{Usage: ai.AsUsage(provider.Usage{
		InputTokens: provider.InputTokens{Total: n(3000), CacheRead: n(2000)}, OutputTokens: provider.OutputTokens{Total: n(60)},
		Spent: &provider.Usage{InputTokens: provider.InputTokens{Total: n(6000), CacheRead: n(3000), CacheWrite: n(500)}, OutputTokens: provider.OutputTokens{Total: n(60)}},
	})}
	last := json.RawMessage(`{"inputTokens":3000,"outputTokens":30,"totalTokens":3030,"inputTokenDetails":{"cacheReadTokens":2000},"outputTokenDetails":{}}`)
	outcome := func(id string) *nodebridge.TurnOutcome {
		return &nodebridge.TurnOutcome{MessageStorageID: id, TotalUsage: last, UsageRecordByGo: true}
	}
	fine := &nodebridge.TurnFinishResponse{}
	const sum = "6000|60|3000|500|6060"
	for _, c := range []struct {
		name  string
		steps []*ai.StepResult
		o     *nodebridge.TurnOutcome
		resp  *nodebridge.TurnFinishResponse
		err   error
		row   string // usage_records of the reply
		aux   string
	}{
		{name: "finished", steps: steps, o: outcome("th--a"), resp: fine, row: sum},
		{name: "an ACP turn", steps: []*ai.StepResult{acp}, o: outcome("th--a"), resp: fine, row: sum},
		{name: "no step told its usage", steps: []*ai.StepResult{{}}, o: outcome("th--a"), resp: fine, row: "3000|30|2000|0|3030"},
		{name: "stopped", steps: steps, o: outcome("th--a"), resp: &nodebridge.TurnFinishResponse{Aborted: true}, aux: sum},
		{name: "failed", steps: steps, resp: fine, aux: sum},
		{name: "the finish failed", steps: steps, o: outcome("th--a"), err: errors.New("no"), aux: sum},
		{name: "the reply is gone", steps: steps, o: outcome("th--gone"), resp: fine, aux: sum},
		{name: "stopped before a request ended", resp: fine},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr, _, _, _, db := localFinishTurn(t)
			for _, q := range []string{
				`PRAGMA foreign_keys = ON`,
				`ALTER TABLE chat_messages ADD COLUMN timestamp TEXT`,
				`CREATE TABLE usage_records (id TEXT PRIMARY KEY, message_id TEXT NOT NULL REFERENCES chat_messages(id), thread_id TEXT NOT NULL, model TEXT,
					provider_id TEXT, date TEXT NOT NULL, input_tokens INTEGER, output_tokens INTEGER, cached_input_tokens INTEGER,
					cache_write_input_tokens INTEGER, reasoning_tokens INTEGER, total_tokens INTEGER, timestamp TEXT NOT NULL, created_at TEXT NOT NULL)`,
				`CREATE TABLE aux_usage_records (id TEXT PRIMARY KEY, purpose TEXT NOT NULL, model TEXT, provider_id TEXT, thread_id TEXT, date TEXT NOT NULL,
					input_tokens INTEGER, output_tokens INTEGER, cached_input_tokens INTEGER, cache_write_input_tokens INTEGER,
					reasoning_tokens INTEGER, total_tokens INTEGER, timestamp TEXT NOT NULL, created_at TEXT NOT NULL)`,
				`INSERT INTO chat_messages (id, message, timestamp) VALUES ('th--a', '{}', '2026-12-24T01:00:00.000Z')`,
			} {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			tr.p.ThreadID = "th"
			for _, s := range c.steps {
				tr.addSpend(s)
			}
			tr.finishUsageRecord(c.o, c.resp, c.err)
			tr.finishUsageRecord(nil, c.resp, nil) // counted once
			read := func(table, where string) (got string) {
				err := db.QueryRow(`SELECT ifnull(group_concat(input_tokens||'|'||output_tokens||'|'||cached_input_tokens||'|'||cache_write_input_tokens||'|'||total_tokens), '')
					FROM ` + table + ` WHERE model = 'p:m' AND provider_id = 'p' AND thread_id = 'th' AND ` + where).Scan(&got)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			if got := read("usage_records", "message_id = 'th--a'"); got != c.row {
				t.Errorf("the reply's row %q, want %q", got, c.row)
			}
			if got := read("aux_usage_records", "purpose = 'turn'"); got != c.aux {
				t.Errorf("spend of its own %q, want %q", got, c.aux)
			}
		})
	}
}
