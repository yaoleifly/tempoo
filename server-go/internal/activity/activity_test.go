package activity

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `
CREATE TABLE activity_sessions (id TEXT PRIMARY KEY, started_at INTEGER NOT NULL, ended_at INTEGER, duration_ms INTEGER,
 trigger_kind TEXT NOT NULL DEFAULT 'idle', app_names TEXT NOT NULL DEFAULT '[]', event_count INTEGER NOT NULL DEFAULT 0,
 snapshot_count INTEGER NOT NULL DEFAULT 0, total_bytes INTEGER NOT NULL DEFAULT 0, analysis_status TEXT NOT NULL DEFAULT 'pending',
 analysis_title TEXT, analysis_description TEXT, analysis_model TEXT, analysis_error TEXT, analyzed_at INTEGER,
 worth_memory INTEGER NOT NULL DEFAULT 0, worth_knowledge INTEGER NOT NULL DEFAULT 0, is_meeting INTEGER NOT NULL DEFAULT 0,
 storage_tier TEXT NOT NULL DEFAULT 'hot', entities TEXT NOT NULL DEFAULT '{}', topics TEXT NOT NULL DEFAULT '[]', project TEXT,
 highlights TEXT NOT NULL DEFAULT '[]', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE activity_events (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, timestamp INTEGER NOT NULL, kind TEXT NOT NULL,
 app_name TEXT, data TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL);
CREATE TABLE activity_snapshots (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, timestamp INTEGER NOT NULL, file_path TEXT NOT NULL,
 width INTEGER NOT NULL DEFAULT 0, height INTEGER NOT NULL DEFAULT 0, size_bytes INTEGER NOT NULL DEFAULT 0,
 trigger TEXT NOT NULL DEFAULT 'heartbeat', app_name TEXT, window_title TEXT, hash_hex TEXT, histogram TEXT, diff_pct REAL,
 storage_tier TEXT NOT NULL DEFAULT 'hot', created_at INTEGER NOT NULL);
CREATE TABLE activity_ocr_frames (id TEXT PRIMARY KEY, snapshot_id TEXT NOT NULL, session_id TEXT NOT NULL, text TEXT NOT NULL,
 char_count INTEGER NOT NULL DEFAULT 0, token_count INTEGER NOT NULL DEFAULT 0, embedding BLOB, embedding_model TEXT,
 embedding_dim INTEGER, created_at INTEGER NOT NULL);
CREATE TABLE activity_summaries (id TEXT PRIMARY KEY, kind TEXT NOT NULL, date_key TEXT NOT NULL, summary TEXT,
 stats TEXT NOT NULL DEFAULT '{}', model TEXT, is_partial INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL,
 updated_at INTEGER NOT NULL, UNIQUE(kind, date_key));`

type fixture struct {
	reg    *router.Registry
	db     *sql.DB
	st     *State
	ensure *int
	now    time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{db: routetest.DB(t, schema), st: &State{Store: true}, ensure: new(int)}
	f.now = time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local)
	f.reg = router.New("")
	(&Service{
		DB: func() *sql.DB { return f.db },
		State: func(_ context.Context, ensure bool) (State, error) {
			if ensure {
				*f.ensure++
			}
			return *f.st, nil
		},
		Now: func() time.Time { return f.now },
	}).Register(f.reg)
	return f
}

func (f *fixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) get(t *testing.T, target string, code int) string {
	t.Helper()
	return string(jsonx.Marshal(routetest.Want(t, f.reg, "GET", target, "", code)))
}

func (f *fixture) deferred(t *testing.T, target string) {
	t.Helper()
	w, err := routetest.Do(t, f.reg, "GET", target, "")
	if !errors.Is(err, httpx.ErrDefer) || w.Body.Len() != 0 {
		t.Fatalf("%s: want defer, got %v %d %s", target, err, w.Code, w.Body)
	}
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func TestStatusAndNotInitialized(t *testing.T) {
	f := setup(t)
	if got := f.get(t, "/api/activity-recorder/status", 200); got != `{"running":false,"config":null}` {
		t.Fatal(got)
	}
	rec := jsonx.NewObject()
	rec.Set("running", true)
	rec.Set("outputDir", "/x")
	f.st.Recorder = rec
	f.exec(t, `INSERT INTO activity_sessions (id, started_at, created_at, updated_at) VALUES ('s1', 1, 1, 1), ('s2', 2, 2, 2)`)
	f.exec(t, `INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, size_bytes, created_at) VALUES ('p1','s1',1,'/a',10,1),('p2','s1',2,'/b',32,1)`)
	if got := f.get(t, "/api/activity-recorder/status", 200); got != `{"running":true,"outputDir":"/x","totalBytes":42,"sessionCount":2}` {
		t.Fatal(got)
	}
	if rec.Has("totalBytes") {
		t.Fatal("status mutated the bridge's object")
	}

	f.st.Store = false
	for target, want := range map[string]string{
		"/api/activity-recorder/sessions":           `{"sessions":[]}`,
		"/api/activity-recorder/search/keyword?q=x": `{"results":[]}`,
	} {
		if got := f.get(t, target, 200); got != want {
			t.Fatal(target, got)
		}
	}
	for target, code := range map[string]int{
		"/api/activity-recorder/sessions/s1":              404,
		"/api/activity-recorder/summary/daily/2026-01-01": 503,
		"/api/activity-recorder/summary/weekly/2026-W01":  503,
		"/api/activity-recorder/digest":                   503,
	} {
		if got := f.get(t, target, code); !strings.Contains(got, "not initialized") {
			t.Fatal(target, got)
		}
	}
}

func TestSessions(t *testing.T) {
	f := setup(t)
	f.exec(t, `INSERT INTO activity_sessions (id, started_at, ended_at, duration_ms, app_names, analysis_status, analysis_title,
		worth_memory, entities, topics, highlights, created_at, updated_at) VALUES
		('sess-alpha-1', 100, 200, 100, '["Code","Safari"]', 'analyzed', 'T1', 1, '{"a":1}', 'not json', '[1]', 1, 2),
		('sess-beta-22', 300, NULL, NULL, '', 'pending', NULL, 0, '{}', '[]', '[]', 3, 4)`)
	got := f.get(t, "/api/activity-recorder/sessions", 200)
	want := `{"sessions":[` +
		`{"id":"sess-beta-22","startedAt":300,"endedAt":null,"durationMs":null,"triggerKind":"idle","appNames":[],"eventCount":0,"snapshotCount":0,"totalBytes":0,"analysisStatus":"pending","analysisTitle":null,"analysisDescription":null,"analysisModel":null,"analysisError":null,"analyzedAt":null,"worthMemory":false,"worthKnowledge":false,"isMeeting":false,"storageTier":"hot","entities":{},"topics":[],"project":null,"highlights":[],"createdAt":3,"updatedAt":4},` +
		`{"id":"sess-alpha-1","startedAt":100,"endedAt":200,"durationMs":100,"triggerKind":"idle","appNames":["Code","Safari"],"eventCount":0,"snapshotCount":0,"totalBytes":0,"analysisStatus":"analyzed","analysisTitle":"T1","analysisDescription":null,"analysisModel":null,"analysisError":null,"analyzedAt":null,"worthMemory":true,"worthKnowledge":false,"isMeeting":false,"storageTier":"hot","entities":{"a":1},"topics":[],"project":null,"highlights":[1],"createdAt":1,"updatedAt":2}]}`
	if got != want {
		t.Fatalf("%s\n%s", got, want)
	}
	for target, n := range map[string]int{
		"/api/activity-recorder/sessions?limit=1":                 1,
		"/api/activity-recorder/sessions?limit=0":                 1, // clamped to 1
		"/api/activity-recorder/sessions?offset=1":                1,
		"/api/activity-recorder/sessions?offset=-5":               2,
		"/api/activity-recorder/sessions?since=200":               1,
		"/api/activity-recorder/sessions?since=":                  2,
		"/api/activity-recorder/sessions?until=200":               1,
		"/api/activity-recorder/sessions?analysisStatus=analyzed": 1,
		"/api/activity-recorder/sessions?limit=%20%2B1x":          1,
		"/api/activity-recorder/sessions?since=150abc&until=999":  1,
	} {
		o, _ := jsonx.AsObject(routetest.Want(t, f.reg, "GET", target, "", 200))
		if l := len(o.Val("sessions").([]any)); l != n {
			t.Fatal(target, l)
		}
	}
	for _, target := range []string{
		"/api/activity-recorder/sessions?limit=abc",
		"/api/activity-recorder/sessions?limit=1&limit=2",
		"/api/activity-recorder/sessions?since[a]=1",
		"/api/activity-recorder/sessions?limit=%zz",
		"/api/activity-recorder/sessions?limit=99999999999999999",
	} {
		f.deferred(t, target)
	}
	f.exec(t, `UPDATE activity_sessions SET entities = '"\ud800"' WHERE id = 'sess-alpha-1'`)
	f.deferred(t, "/api/activity-recorder/sessions")
}

func TestSessionDetail(t *testing.T) {
	f := setup(t)
	f.exec(t, `INSERT INTO activity_sessions (id, started_at, created_at, updated_at) VALUES ('abcdef-1', 1, 1, 1), ('abcdef-2', 1, 1, 1), ('xyzuvw-1', 1, 1, 1)`)
	f.exec(t, `INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, data, created_at) VALUES ('e2','xyzuvw-1',5,'app_focus','Code','{"k":1}',1),('e1','xyzuvw-1',4,'click',NULL,'',1)`)
	f.exec(t, `INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, histogram, diff_pct, created_at) VALUES ('p1','xyzuvw-1',3,'/f.png','[1,2]',0.5,1)`)
	f.exec(t, `INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, char_count, embedding, created_at) VALUES ('o1','p1','xyzuvw-1','hello',5,x'00000000',2),('o2','p1','xyzuvw-1','',0,NULL,1)`)
	want := `{"session":{"id":"xyzuvw-1","startedAt":1,"endedAt":null,"durationMs":null,"triggerKind":"idle","appNames":[],"eventCount":0,"snapshotCount":0,"totalBytes":0,"analysisStatus":"pending","analysisTitle":null,"analysisDescription":null,"analysisModel":null,"analysisError":null,"analyzedAt":null,"worthMemory":false,"worthKnowledge":false,"isMeeting":false,"storageTier":"hot","entities":{},"topics":[],"project":null,"highlights":[],"createdAt":1,"updatedAt":1},` +
		`"events":[{"id":"e1","sessionId":"xyzuvw-1","timestamp":4,"kind":"click","appName":null,"data":{},"createdAt":1},{"id":"e2","sessionId":"xyzuvw-1","timestamp":5,"kind":"app_focus","appName":"Code","data":{"k":1},"createdAt":1}],` +
		`"snapshots":[{"id":"p1","sessionId":"xyzuvw-1","timestamp":3,"filePath":"/f.png","width":0,"height":0,"sizeBytes":0,"trigger":"heartbeat","appName":null,"windowTitle":null,"hashHex":null,"histogram":[1,2],"diffPct":0.5,"storageTier":"hot","createdAt":1}],` +
		`"ocr":[{"id":"o2","snapshotId":"p1","text":"","charCount":0,"createdAt":1,"hasEmbedding":false},{"id":"o1","snapshotId":"p1","text":"hello","charCount":5,"createdAt":2,"hasEmbedding":true}]}`
	if got := f.get(t, "/api/activity-recorder/sessions/xyzuvw-1", 200); got != want {
		t.Fatalf("%s\n%s", got, want)
	}
	if got := f.get(t, "/api/activity-recorder/sessions/xyzuv", 404); got != `{"error":"not found"}` { // under 6: no prefix
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/sessions/xyzuvw", 200); !strings.Contains(got, `"id":"xyzuvw-1"`) {
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/sessions/XYZUVW", 200); !strings.Contains(got, `"id":"xyzuvw-1"`) {
		t.Fatal(got)
	}
	f.exec(t, `CREATE INDEX IF NOT EXISTS idx_activity_sessions_id_lower ON activity_sessions(LOWER(id))`)
	if got := f.get(t, "/api/activity-recorder/sessions/XyZuVw", 200); !strings.Contains(got, `"id":"xyzuvw-1"`) {
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/sessions/abcdef", 404); got != `{"error":"not found"}` { // ambiguous
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/sessions/xyz_vw", 200); !strings.Contains(got, `"id":"xyzuvw-1"`) { // LIKE wildcard fallback
		t.Fatal(got)
	}
	f.exec(t, `UPDATE activity_ocr_frames SET embedding = x'000000' WHERE id = 'o1'`)
	f.deferred(t, "/api/activity-recorder/sessions/xyzuvw-1")
}

func TestSearchAndSummaries(t *testing.T) {
	f := setup(t)
	f.exec(t, `INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, created_at) VALUES ('o1','p','s','100% done',1),('o2','p','s','100 done',2),('o3','p','s','a_b',3)`)
	if got := f.get(t, "/api/activity-recorder/search/keyword?q=%20100%25%20", 200); got != `{"results":[{"id":"o1","sessionId":"s","snapshotId":"p","text":"100% done","createdAt":1}]}` {
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/search/keyword?q=done&limit=1", 200); !strings.Contains(got, `"o2"`) || strings.Contains(got, `"o1"`) {
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/search/keyword?q=_", 200); strings.Count(got, `"id"`) != 3 { // _ is a LIKE wildcard in Node too
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/search/keyword?q=+&limit=abc", 200); got != `{"results":[]}` {
		t.Fatal(got)
	}
	f.deferred(t, "/api/activity-recorder/search/keyword?q=x&limit=abc")

	if got := f.get(t, "/api/activity-recorder/search/semantic?q=%20", 200); got != `{"results":[]}` || *f.ensure != 1 {
		t.Fatal(got, *f.ensure)
	}
	f.deferred(t, "/api/activity-recorder/search/semantic?q=x")

	f.exec(t, `INSERT INTO activity_summaries (id, kind, date_key, summary, stats, model, is_partial, created_at, updated_at) VALUES
		('d1','daily','2026-01-01','S','{"n":1}',NULL,0,1,2),('w1','weekly','2026-W01',NULL,'bad',NULL,1,1,2)`)
	if got := f.get(t, "/api/activity-recorder/summary/daily/2026-01-01", 200); got != `{"id":"d1","kind":"daily","dateKey":"2026-01-01","summary":"S","stats":{"n":1},"model":null,"isPartial":false,"createdAt":1,"updatedAt":2}` {
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/summary/weekly/2026-W01", 200); got != `{"id":"w1","kind":"weekly","dateKey":"2026-W01","summary":null,"stats":{},"model":null,"isPartial":true,"createdAt":1,"updatedAt":2}` {
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/summary/daily/2026-W01", 200); got != `null` {
		t.Fatal(got)
	}
}

func TestDigest(t *testing.T) {
	f := setup(t)
	w, err := routetest.Do(t, f.reg, "GET", "/api/activity-recorder/digest", "")
	if err != nil || w.Body.String() != "_No recent activity recorded._" || w.Header().Get("Content-Type") != "text/markdown; charset=utf-8" {
		t.Fatal(err, w.Body.String(), w.Header())
	}
	now := f.now
	s1 := now.Add(-50 * time.Minute)
	s2 := now.Add(-20 * time.Minute)
	f.exec(t, `INSERT INTO activity_sessions (id, started_at, ended_at, duration_ms, app_names, analysis_status, analysis_title, analysis_description, event_count, snapshot_count, created_at, updated_at) VALUES
		('a1', ?, ?, ?, '["Code","Safari"]', 'analyzed', 'Fixing  bug', 'line1
	line2', 3, 2, 1, 1),
		('a2', ?, NULL, NULL, '["Terminal"]', 'pending', NULL, NULL, 7, 1, 1, 1)`,
		ms(s1), ms(s1.Add(10*time.Minute)), 600000, ms(s2))
	f.exec(t, `INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, created_at) VALUES
		('e1','a1',?,'app_focus','Code',1),('e2','a1',?,'app_focus','Safari',1),('e3','a1',?,'app_focus',NULL,1)`,
		ms(s1.Add(time.Minute)), ms(s1.Add(4*time.Minute)), ms(s1.Add(6*time.Minute)))
	long := strings.Repeat("x", 199) + "😀tail"
	f.exec(t, `INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, created_at) VALUES
		('o1','p','a1','  hello   world ',1),('o2','p','a1','   ',2),('o3','p','a1',?,3),('o4','p','a1','four',4)`, long)
	w, err = routetest.Do(t, f.reg, "GET", "/api/activity-recorder/digest?lookbackMin=1&maxCrystals=5", "")
	if err != nil {
		t.Fatal(err)
	}
	hhmm := time.UnixMilli(ms(s1)).UTC().Format("15:04")
	// a1: Code from its start to Safari's focus (4m), Safari to its end
	// (6m, the NULL focus keeps it); a2 has no focus events and no end:
	// Terminal gets start..now (20m) but no active time.
	want := strings.Join([]string{
		"# Recent activity digest", "",
		"**Active session** (a2) — Terminal, started 20 min ago, 7 events / 1 snapshots.", "",
		"**Today**: 10 min active across 2 sessions. Top apps: Terminal (20m), Safari (6m), Code (4m).", "",
	}, "\n")
	if w.Body.String() != want {
		t.Fatalf("%q\n%q", w.Body.String(), want)
	}
	w, _ = routetest.Do(t, f.reg, "GET", "/api/activity-recorder/digest?maxAnalyzed=3&maxCrystals=0", "")
	want += "\n" + strings.Join([]string{
		"**Recent sessions (last 120 min):**",
		"- `a1` — " + hhmm + " (10m) **Fixing  bug**",
		"  - line1 line2",
		"  - OCR:  hello world ",
		"  - OCR:  ",
		"  - OCR: " + strings.Repeat("x", 199) + "�…",
	}, "\n")
	if w.Body.String() != want {
		t.Fatalf("%q\n%q", w.Body.String(), want)
	}
	f.deferred(t, "/api/activity-recorder/digest?lookbackMin=x")
	f.exec(t, `UPDATE activity_sessions SET app_names = '[1]' WHERE id = 'a2'`)
	f.deferred(t, "/api/activity-recorder/digest")
}

func TestSnapshotFile(t *testing.T) {
	f := setup(t)
	if got := f.get(t, "/api/activity-recorder/snapshot-file", 400); got != `{"error":"path required"}` {
		t.Fatal(got)
	}
	if got := f.get(t, "/api/activity-recorder/snapshot-file?path=/x.png", 503); got != `{"error":"recorder not configured"}` {
		t.Fatal(got)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base = filepath.Join(base, ".config") // where Linux keeps the data
	root := filepath.Join(base, "rec")
	outside := filepath.Join(base, "rec-evil")
	for _, d := range []string{root, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	img := filepath.Join(root, "a.png")
	if err := os.WriteFile(img, []byte("PNG"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "b.png"), []byte("NO"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	cfg := jsonx.NewObject()
	cfg.Set("outputDir", root)
	rec := jsonx.NewObject()
	rec.Set("config", cfg)
	f.st.Recorder = rec
	q := func(p string) string {
		return "/api/activity-recorder/snapshot-file?path=" + url.QueryEscape(p)
	}
	for p, code := range map[string]int{
		filepath.Join(outside, "b.png"):      403,
		root + "/../rec-evil/b.png":          403,
		filepath.Join(root, "link", "b.png"): 403,
		filepath.Join(root, "missing.png"):   404,
		root + "/x%00.png":                   403,
	} {
		if p == root+"/x%00.png" {
			if got := f.get(t, "/api/activity-recorder/snapshot-file?path="+p, code); got != `{"error":"forbidden path"}` {
				t.Fatal(got)
			}
			continue
		}
		f.get(t, q(p), code)
	}
	w, err := routetest.Do(t, f.reg, "GET", q(root+"/./a.png"), "")
	if err != nil || w.Code != 200 || w.Body.String() != "PNG" || w.Header().Get("Cache-Control") != "public, max-age=0" || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(err, w.Code, w.Body, w.Header())
	}
	f.deferred(t, q("rel/a.png"))
	if runtime.GOOS == "windows" {
		// path.win32: either separator, any case of the folders, the drive
		// letter required (a rooted path is on Node's cwd's drive).
		for _, p := range []string{filepath.ToSlash(img), strings.ToUpper(root) + `\a.png`, strings.ToLower(root) + `\sub\..\a.png`} {
			if w, err := routetest.Do(t, f.reg, "GET", q(p), ""); err != nil || w.Code != 200 || w.Body.String() != "PNG" {
				t.Fatal(p, err, w.Code, w.Body)
			}
		}
		f.deferred(t, q(img[2:]))
		f.get(t, q(strings.ToUpper(outside)+`\b.png`), 403)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("t"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.deferred(t, q(filepath.Join(root, "a.txt")))
	cfg.Set("outputDir", 5.0)
	f.deferred(t, q(img))
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]float64{"12": 12, " \n+7x": 7, "-3.9": -3, "0x10": 0, "  9": 9} {
		if got, ok := parseInt(in); !ok || got != want {
			t.Fatal(in, got, ok)
		}
	}
	for _, in := range []string{"", "x", "+", "-"} {
		if _, ok := parseInt(in); ok {
			t.Fatal(in)
		}
	}
	for in, want := range map[float64]float64{0.5: 1, -0.5: 0, 2.4999: 2, -2.5: -2, -2.6: -3} {
		if got := jsRound(in); got != want {
			t.Fatal(in, got)
		}
	}
	if got := collapse(" a\t　b\n\n"); got != " a b " {
		t.Fatalf("%q", got)
	}
	if s, n := slice200(strings.Repeat("é", 300)); n != 200 || len([]rune(s)) != 200 {
		t.Fatal(n)
	}
	if got := num(math.Copysign(0, -1)); got != "0" {
		t.Fatal(got)
	}
	if _, err := isoHHMM(8.64e15 + 1); err == nil {
		t.Fatal("out of range")
	}
	if got, err := isoHHMM(-1); err != nil || got != "23:59" {
		t.Fatal(got, err)
	}
}

func TestPerAppCoveringIndexAndClosedSessionCache(t *testing.T) {
	f := setup(t)
	// Create both the older kind+timestamp index and the new covering index,
	// without sqlite_stat1, to confirm SQLite still chooses the covering index.
	f.exec(t, `CREATE INDEX idx_activity_events_session ON activity_events(session_id, timestamp)`)
	f.exec(t, `CREATE INDEX idx_activity_events_kind_timestamp ON activity_events(kind, timestamp)`)
	f.exec(t, `CREATE INDEX idx_activity_events_session_kind_ts ON activity_events(session_id, kind, timestamp, app_name)`)

	now := f.now
	start := ms(now.Add(-10 * time.Minute))
	end := ms(now)
	f.exec(t, `INSERT INTO activity_sessions (id, started_at, ended_at, duration_ms, app_names, event_count, created_at, updated_at)
		VALUES ('s-closed', ?, ?, 600000, '["Code","Safari"]', 2, 1, 10)`, start, end)
	f.exec(t, `INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, created_at) VALUES
		('e1', 's-closed', ?, 'app_focus', 'Code', 1),
		('e2', 's-closed', ?, 'app_focus', 'Safari', 2)`, ms(now.Add(-8*time.Minute)), ms(now.Add(-3*time.Minute)))

	planRows, err := queryRows(f.db, `EXPLAIN QUERY PLAN SELECT timestamp, app_name FROM activity_events WHERE session_id = ? AND kind = 'app_focus' ORDER BY timestamp ASC`, "s-closed")
	if err != nil {
		t.Fatal(err)
	}
	foundCovering := false
	for _, r := range planRows {
		if detail, _ := r.get("detail").(string); strings.Contains(detail, "COVERING INDEX idx_activity_events_session_kind_ts") {
			foundCovering = true
		}
	}
	if !foundCovering {
		t.Fatalf("expected COVERING INDEX idx_activity_events_session_kind_ts in query plan, got %v", planRows)
	}

	got, err := perApp(f.db, "s-closed", float64(end))
	if err != nil {
		t.Fatal(err)
	}
	if got.m["Code"] != 420000 || got.m["Safari"] != 180000 {
		t.Fatalf("unexpected initial durations: %+v", got.m)
	}

	// Removing events while updated_at stays unchanged hits the closed-session cache.
	f.exec(t, `DELETE FROM activity_events WHERE session_id = 's-closed'`)
	cached, err := perApp(f.db, "s-closed", float64(end))
	if err != nil {
		t.Fatal(err)
	}
	if cached.m["Code"] != 420000 || cached.m["Safari"] != 180000 {
		t.Fatalf("expected cached durations, got %+v", cached.m)
	}

	// Updating updated_at invalidates the fingerprint and recomputes.
	f.exec(t, `UPDATE activity_sessions SET updated_at = 20 WHERE id = 's-closed'`)
	recomputed, err := perApp(f.db, "s-closed", float64(end))
	if err != nil {
		t.Fatal(err)
	}
	if recomputed.m["Code"] != 300000 || recomputed.m["Safari"] != 300000 {
		t.Fatalf("expected recomputed even durations after updated_at bump, got %+v", recomputed.m)
	}
}
