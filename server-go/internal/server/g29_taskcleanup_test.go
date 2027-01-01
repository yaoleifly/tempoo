package server

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/routetest"
)

func g29TaskFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tasks.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	old := idleTaskFile
	idleTaskFile = func() (string, error) { return p, nil }
	t.Cleanup(func() { idleTaskFile = old })
	return p
}

func TestG29SettleTaskZombies(t *testing.T) {
	p := g29TaskFile(t, `[{"id":"a","status":"running","updatedAt":"2020-01-01T00:00:00.000Z"},
 {"id":"b","status":"completed","result":{"success":true},"x":1,"updatedAt":"2026-12-01T00:00:00.000Z"},
 {"id":"c","result":"old","status":"resumed"},
 {"description":"no id"},
 {"id":"a","status":"created","n":-0}]`)
	if _, ok := loadIdleTasks(); ok {
		t.Fatal("zombies: loadIdleTasks must defer before the cleanup")
	}
	now := time.Date(2026, 12, 7, 1, 2, 3, 4_500_000, time.UTC)
	ids, ok, err := settleTaskZombies(now)
	if err != nil || !ok || len(ids) != 2 || ids[0] != "a" || ids[1] != "c" {
		t.Fatalf("settle = %v %v %v", ids, ok, err)
	}
	got, _ := os.ReadFile(p)
	const res = `{
      "success": false,
      "result": "",
      "error": "Process terminated on app restart",
      "completedAt": "2026-12-07T01:02:03.004Z"
    }`
	want := `[
  {
    "id": "a",
    "status": "failed",
    "n": 0,
    "result": ` + res + `
  },
  {
    "id": "b",
    "status": "completed",
    "result": {
      "success": true
    },
    "x": 1,
    "updatedAt": "2026-12-01T00:00:00.000Z"
  },
  {
    "id": "c",
    "result": ` + res + `,
    "status": "failed"
  }
]`
	if string(got) != want {
		t.Fatalf("tasks.json =\n%s\nwant\n%s", got, want)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v", fi.Mode())
	}
	recs, ok := loadIdleTasks()
	if !ok || len(recs) != 3 {
		t.Fatalf("after: %d %v", len(recs), ok)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".tasks-*"))
	if len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}

	// Nothing to settle: the file is not written.
	before, _ := os.ReadFile(p)
	if ids, ok, err := settleTaskZombies(now.Add(time.Hour)); len(ids) != 0 || !ok || err != nil {
		t.Fatalf("again = %v %v %v", ids, ok, err)
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Error("a settled file was rewritten")
	}
}

func TestG29SettleTaskZombiesLeftToNode(t *testing.T) {
	for _, body := range []string{
		`[{"id":"a","status":"running"},null]`,         // Node's loop throws on null
		`[{"id":7,"status":"running"}]`,                // a key Go does not keep
		`[{"id":"a","status":"running","t":"\ud800"}]`, // a lone surrogate
		`[{"id":"a","status":"running"}`,               // JSON.parse fails
	} {
		p := g29TaskFile(t, body)
		ids, ok, err := settleTaskZombies(time.Now())
		if ok || err != nil || len(ids) != 0 {
			t.Errorf("%s: %v %v %v", body, ids, ok, err)
		}
		if got, _ := os.ReadFile(p); string(got) != body {
			t.Errorf("%s: rewritten to %s", body, got)
		}
	}
	// No file, or not an array: nothing to settle.
	old := idleTaskFile
	defer func() { idleTaskFile = old }()
	idleTaskFile = func() (string, error) { return filepath.Join(t.TempDir(), "none.json"), nil }
	if ids, ok, err := settleTaskZombies(time.Now()); !ok || err != nil || len(ids) != 0 {
		t.Errorf("missing: %v %v %v", ids, ok, err)
	}
}

const g29CrewSchema = `
CREATE TABLE agent_missions (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, root_message_id TEXT NOT NULL, title TEXT NOT NULL,
 objective TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'running', shared_summary TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE agent_runs (id TEXT PRIMARY KEY, mission_id TEXT NOT NULL, task_id TEXT NOT NULL UNIQUE, agent_id TEXT NOT NULL,
 agent_name TEXT NOT NULL, parent_run_id TEXT, spawned_by_handoff_id TEXT, execution_mode TEXT NOT NULL, model TEXT,
 status TEXT NOT NULL DEFAULT 'queued', input_summary TEXT NOT NULL, output_summary TEXT, created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL, harness_role TEXT, sprint_id TEXT, attempt_number INTEGER);
CREATE TABLE agent_handoffs (id TEXT PRIMARY KEY, mission_id TEXT NOT NULL, from_run_id TEXT, to_agent_id TEXT NOT NULL,
 to_agent_name TEXT NOT NULL, to_run_id TEXT, status TEXT NOT NULL DEFAULT 'created', packet TEXT NOT NULL, result_summary TEXT,
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
INSERT INTO agent_missions VALUES ('m1', 'th1', 'r', 'T', 'O', 'running', NULL, 'x', 'x');
INSERT INTO agent_handoffs VALUES ('h1', 'm1', NULL, 'a', 'A', 'r1', 'accepted', '{}', NULL, 'x', 'x');
INSERT INTO agent_runs (id, mission_id, task_id, agent_id, agent_name, spawned_by_handoff_id, execution_mode, status, input_summary, created_at, updated_at) VALUES
 ('r1', 'm1', 't1', 'a', 'A', 'h1', 'inline', 'running', 'i', 'x', 'x'),
 ('r2', 'm1', 't2', 'a', 'A', NULL, 'inline', 'queued', 'i', 'x', 'x'),
 ('r3', 'm1', 't3', 'a', 'A', NULL, 'inline', 'completed', 'i', 'x', 'x');
`

func g29One(t *testing.T, db *sql.DB, q string) string {
	t.Helper()
	var s sql.NullString
	if err := db.QueryRow(q).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s.String
}

func TestG29SettleCutOffCrewRuns(t *testing.T) {
	db := routetest.DB(t, g29CrewSchema)
	if n := settleCutOffCrewRuns(context.Background(), db); n != 2 {
		t.Fatalf("settled %d, want 2", n)
	}
	for q, want := range map[string]string{
		`SELECT group_concat(id || ':' || status || ':' || coalesce(output_summary, '-'), ',') FROM (SELECT * FROM agent_runs ORDER BY id)`: "r1:failed:Process terminated on app restart,r2:failed:Process terminated on app restart,r3:completed:-",
		`SELECT status || ':' || result_summary FROM agent_handoffs`:                                                                        "failed:Process terminated on app restart",
		`SELECT count(*) FROM agent_runs WHERE updated_at = 'x'`:                                                                            "1",
	} {
		if got := g29One(t, db, q); got != want {
			t.Errorf("%s = %q, want %q", q, got, want)
		}
	}
	if n := settleCutOffCrewRuns(context.Background(), db); n != 0 {
		t.Errorf("again settled %d", n)
	}
}
