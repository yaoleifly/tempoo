package activity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

const b87Schema = `
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT, updated_at TEXT);
CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT, type TEXT NOT NULL, models TEXT NOT NULL DEFAULT '[]',
	available_models TEXT NOT NULL DEFAULT '[]', api_key TEXT NOT NULL, base_url TEXT, enabled INTEGER NOT NULL DEFAULT 1,
	acp_args TEXT, acp_mcp_server_ids TEXT, acp_model_mapping TEXT, created_at TEXT NOT NULL);`

type fakeGen struct {
	calls  []string
	text   string
	ok     bool
	err    error
	models []string
}

func (g *fakeGen) Text(_ context.Context, pid, mid, instructions, prompt string, _ toolgen.Usage) (string, bool, error) {
	g.calls = append(g.calls, prompt)
	g.models = append(g.models, pid+":"+mid+"|"+instructions[:20])
	return g.text, g.ok, g.err
}

type b87 struct {
	*fixture
	svc     *Service
	ops     []string
	answer  func(op string, req *jsonx.Object) (*jsonx.Object, error)
	opened  []string
	gen     *fakeGen
	lastReq *jsonx.Object
}

func setupB87(t *testing.T) *b87 {
	t.Helper()
	f := &fixture{db: routetest.DB(t, schema+b87Schema), st: &State{Store: true}, ensure: new(int)}
	f.now = time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local)
	b := &b87{fixture: f, gen: &fakeGen{ok: true}}
	b.answer = func(string, *jsonx.Object) (*jsonx.Object, error) {
		o := jsonx.NewObject()
		o.Set("ok", true)
		return o, nil
	}
	b.svc = &Service{
		DB: func() *sql.DB { return f.db },
		State: func(_ context.Context, ensure bool) (State, error) {
			if ensure {
				*f.ensure++
			}
			return *f.st, nil
		},
		Now: func() time.Time { return f.now },
		Control: func(_ context.Context, req *jsonx.Object) (*jsonx.Object, error) {
			op, _ := req.Val("op").(string)
			b.ops = append(b.ops, op)
			b.lastReq = req
			return b.answer(op, req)
		},
		Gen:     b.gen,
		OpenURL: func(_ context.Context, u string) error { b.opened = append(b.opened, u); return nil },
		GOOS:    "darwin",
	}
	f.reg = router.New("")
	b.svc.Register(f.reg)
	return b
}

func (b *b87) do(t *testing.T, method, target, body string, code int) string {
	t.Helper()
	return string(jsonx.Marshal(routetest.Want(t, b.reg, method, target, body, code)))
}

func (b *b87) deferred(t *testing.T, method, target, body string) {
	t.Helper()
	w, err := routetest.Do(t, b.reg, method, target, body)
	if !errors.Is(err, httpx.ErrDefer) || w.Body.Len() != 0 {
		t.Fatalf("%s %s: want defer, got %v %d %s", method, target, err, w.Code, w.Body)
	}
}

func recorder(cfg string) *jsonx.Object {
	v, _ := jsonx.Parse([]byte(`{"running":true,"currentSessionId":null,"config":` + cfg + `,"outputDir":"/o"}`))
	return v.(*jsonx.Object)
}

const fullCfg = `{"enabled":true,"outputDir":"/o","snapshotDebounceMs":4000,"heartbeatIntervalMs":120000,"typingPauseMs":1200,"visualCheckIntervalMs":12000,"ocrEveryN":3,"jpegQuality":55,"browserPollIntervalMs":12000,"sensitiveApps":["a"],"ocrRedactRules":["r"]}`

// defaultApps is the normalized tail a config without the two lists gets.
const defaultApps = `,"sensitiveApps":["com.apple.keychainaccess","com.apple.Passwords","com.1password.1password","com.agilebits.onepassword7","com.bitwarden.desktop","com.lastpass.LastPass","com.dashlane.dashlanephonefinal"],"ocrRedactRules":[]}`

func TestNormalizeConfig(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{fullCfg, fullCfg},
		{`{"snapshotDebounceMs":10,"heartbeatIntervalMs":0,"typingPauseMs":null,"visualCheckIntervalMs":-1,"ocrEveryN":2.5,"jpegQuality":200,"browserPollIntervalMs":"x"}`,
			`{"snapshotDebounceMs":3000,"heartbeatIntervalMs":120000,"typingPauseMs":1200,"visualCheckIntervalMs":0,"ocrEveryN":3,"jpegQuality":95,"browserPollIntervalMs":0` + defaultApps},
		{`{"visualCheckIntervalMs":5,"browserPollIntervalMs":20000,"jpegQuality":1,"ocrEveryN":0.4}`,
			`{"visualCheckIntervalMs":10000,"browserPollIntervalMs":20000,"jpegQuality":30,"ocrEveryN":1,"snapshotDebounceMs":8000,"heartbeatIntervalMs":120000,"typingPauseMs":1200` + defaultApps},
		// upgradeSensitiveApps: an old default list, Bitwarden's wrong id; the
		// redact rules keep their strings.
		{`{"sensitiveApps":["org.bitwarden.desktop","com.lastpass.LastPass","com.1password.1password","com.apple.keychainaccess"],"ocrRedactRules":["a",1,null,"b"]}`,
			`{"sensitiveApps":["com.apple.keychainaccess","com.apple.Passwords","com.1password.1password","com.agilebits.onepassword7","com.bitwarden.desktop","com.lastpass.LastPass","com.dashlane.dashlanephonefinal"],"ocrRedactRules":["a","b"],"snapshotDebounceMs":8000,"heartbeatIntervalMs":120000,"typingPauseMs":1200,"visualCheckIntervalMs":0,"browserPollIntervalMs":0,"ocrEveryN":3,"jpegQuality":55}`},
		{`{"sensitiveApps":["x","org.bitwarden.desktop","com.bitwarden.desktop",2],"ocrRedactRules":"no"}`,
			`{"sensitiveApps":["x","com.bitwarden.desktop",2],"ocrRedactRules":[],"snapshotDebounceMs":8000,"heartbeatIntervalMs":120000,"typingPauseMs":1200,"visualCheckIntervalMs":0,"browserPollIntervalMs":0,"ocrEveryN":3,"jpegQuality":55}`},
	} {
		v, _ := jsonx.Parse([]byte(c.in))
		got, err := normalizeConfig(v.(*jsonx.Object))
		if err != nil {
			t.Fatal(c.in, err)
		}
		if s := jsonx.MarshalString(got); s != c.want {
			t.Fatalf("%s:\n got %s\nwant %s", c.in, s, c.want)
		}
	}
	v, _ := jsonx.Parse([]byte(`{"snapshotDebounceMs":"5000"}`))
	if _, err := normalizeConfig(v.(*jsonx.Object)); !errors.Is(err, errDefer) {
		t.Fatal("a string Math.max coerces: defer", err)
	}
}

func TestConfigRoutes(t *testing.T) {
	b := setupB87(t)
	b.st.Recorder = recorder(fullCfg)
	if got := b.do(t, "GET", "/api/activity-recorder/config", "", 200); got != fullCfg {
		t.Fatal(got)
	}
	if *b.ensure != 1 {
		t.Fatal("GET config runs ensureActivityServices", *b.ensure)
	}
	// The body goes to the op as sent; the answer is the recorder's config
	// after it (getConfig()).
	put := `{"jpegQuality":90.6,"enableOcr":false,"snapshotDebounceMs":1}`
	want := strings.Replace(strings.Replace(fullCfg, `"jpegQuality":55`, `"jpegQuality":91`, 1), `"snapshotDebounceMs":4000`, `"snapshotDebounceMs":3000`, 1)
	want = strings.TrimSuffix(want, "}") + `,"enableOcr":false}`
	answer := b.answer
	b.answer = func(op string, req *jsonx.Object) (*jsonx.Object, error) {
		b.st.Recorder = recorder(want)
		return answer(op, req)
	}
	if got := b.do(t, "PUT", "/api/activity-recorder/config", put, 200); got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	if strings.Join(b.ops, ",") != "update-config" || jsonx.MarshalString(b.lastReq.Val("config")) != put {
		t.Fatal(b.ops, jsonx.MarshalString(b.lastReq))
	}
	b.answer = answer
	b.st.Recorder = recorder(fullCfg)
	// Not a JSON object, an ensure failure, an unanswerable bridge: Node's.
	b.deferred(t, "PUT", "/api/activity-recorder/config", `[1]`)
	b.deferred(t, "PUT", "/api/activity-recorder/config", `{"__proto__":{"x":1}}`)
	b.deferred(t, "PUT", "/api/activity-recorder/config", `{"typingPauseMs":"9"}`)
	b.answer = func(string, *jsonx.Object) (*jsonx.Object, error) {
		o := jsonx.NewObject()
		o.Set("ensureError", "Database not initialized")
		return o, nil
	}
	b.deferred(t, "PUT", "/api/activity-recorder/config", `{}`)
	b.answer = func(string, *jsonx.Object) (*jsonx.Object, error) {
		o := jsonx.NewObject()
		o.Set("error", "boom")
		return o, nil
	}
	if got := b.do(t, "PUT", "/api/activity-recorder/config", `{}`, 500); got != `{"error":"boom"}` {
		t.Fatal(got)
	}
	b.st.EnsureError = "Database not initialized"
	b.deferred(t, "GET", "/api/activity-recorder/config", "")
}

func TestStartStop(t *testing.T) {
	b := setupB87(t)
	b.st.Recorder = recorder(`{"outputDir":"/o"}`)
	b.exec(t, `INSERT INTO activity_sessions (id, started_at, created_at, updated_at) VALUES ('s1', 1, 1, 1)`)
	b.exec(t, `INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, size_bytes, created_at) VALUES ('p1','s1',1,'/a',7,1)`)
	if got := b.do(t, "POST", "/api/activity-recorder/start", "", 200); got != `{"running":true,"currentSessionId":null,"config":{"outputDir":"/o"},"outputDir":"/o","totalBytes":7,"sessionCount":1}` {
		t.Fatal(got)
	}
	if got := b.do(t, "POST", "/api/activity-recorder/stop", "", 200); got != `{"running":false}` {
		t.Fatal(got)
	}
	if strings.Join(b.ops, ",") != "start,stop" {
		t.Fatal(b.ops)
	}
	b.svc.Control = nil
	b.deferred(t, "POST", "/api/activity-recorder/start", "")
}

func TestPermissions(t *testing.T) {
	b := setupB87(t)
	b.answer = func(op string, _ *jsonx.Object) (*jsonx.Object, error) {
		v, _ := jsonx.Parse([]byte(`{"screen":"denied","accessibility":false}`))
		return v.(*jsonx.Object), nil
	}
	if got := b.do(t, "GET", "/api/activity-recorder/permissions", "", 200); got != `{"platform":"darwin","screenRecording":"denied","accessibility":false,"openSettingsCapable":true,"_shell":true}` {
		t.Fatal(got)
	}
	if got := b.do(t, "POST", "/api/activity-recorder/permissions/open?which=accessibility", "", 200); got != `{"ok":true}` {
		t.Fatal(got)
	}
	b.do(t, "POST", "/api/activity-recorder/permissions/open?which=other", "", 200)
	b.do(t, "POST", "/api/activity-recorder/permissions/open", "", 200)
	if strings.Join(b.opened, " ") != settingsURLs["accessibility"]+" "+settingsURLs["screen"]+" "+settingsURLs["screen"] {
		t.Fatal(b.opened)
	}
	b.deferred(t, "POST", "/api/activity-recorder/permissions/open?which=constructor", "")
	b.svc.OpenURL = func(context.Context, string) error { return fmt.Errorf("no handler") }
	if got := b.do(t, "POST", "/api/activity-recorder/permissions/open", "", 500); got != `{"error":"no handler"}` {
		t.Fatal(got)
	}
	b.answer = func(string, *jsonx.Object) (*jsonx.Object, error) {
		o := jsonx.NewObject()
		o.Set("error", "Cannot find package 'electron'")
		return o, nil
	}
	if got := b.do(t, "GET", "/api/activity-recorder/permissions", "", 500); got != `{"error":"Cannot find package 'electron'"}` {
		t.Fatal(got)
	}
	for goos, plat := range map[string]string{"windows": "win32", "linux": "linux"} {
		b.svc.GOOS = goos
		if got := b.do(t, "GET", "/api/activity-recorder/permissions", "", 200); got != `{"platform":"`+plat+`","screenRecording":"granted","accessibility":true,"openSettingsCapable":false}` {
			t.Fatal(got)
		}
		if got := b.do(t, "POST", "/api/activity-recorder/permissions/open?which=constructor", "", 200); got != `{"ok":false,"reason":"not darwin"}` {
			t.Fatal(got)
		}
	}
}

func TestDeleteSessionCascades(t *testing.T) {
	b := setupB87(t)
	b.db = routetest.DB(t, `
CREATE TABLE activity_sessions (id TEXT PRIMARY KEY);
CREATE TABLE activity_events (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE);`)
	b.exec(t, `INSERT INTO activity_sessions VALUES ('s1'), ('s2')`)
	b.exec(t, `INSERT INTO activity_events VALUES ('e1','s1'), ('e2','s2')`)
	if got := b.do(t, "DELETE", "/api/activity-recorder/sessions/s1", "", 200); got != `{"ok":true}` {
		t.Fatal(got)
	}
	b.do(t, "DELETE", "/api/activity-recorder/sessions/nope", "", 200)
	var n int
	b.db.QueryRow(`SELECT COUNT(*) FROM activity_events`).Scan(&n)
	var left string
	b.db.QueryRow(`SELECT group_concat(id) FROM activity_sessions`).Scan(&left)
	if n != 1 || left != "s2" {
		t.Fatal(n, left)
	}
	b.st.Store = false
	if got := b.do(t, "DELETE", "/api/activity-recorder/sessions/s2", "", 404); got != `{"error":"not initialized"}` {
		t.Fatal(got)
	}
}

func TestDeleteSessionPrunesOcrFts(t *testing.T) {
	b := setupB87(t)
	b.db = routetest.DB(t, `
CREATE TABLE fts_metadata (key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE activity_sessions (id TEXT PRIMARY KEY);
CREATE TABLE activity_snapshots (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE);
CREATE TABLE activity_ocr_frames (
	id TEXT PRIMARY KEY,
	snapshot_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	text TEXT NOT NULL,
	FOREIGN KEY (snapshot_id) REFERENCES activity_snapshots(id) ON DELETE CASCADE,
	FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE
);
CREATE INDEX idx_activity_ocr_frames_session ON activity_ocr_frames(session_id);
CREATE VIRTUAL TABLE activity_ocr_fts USING fts5(frame_id UNINDEXED, text, tokenize='trigram');`)
	b.exec(t, `INSERT INTO fts_metadata VALUES ('ocr_fts_trigram', '1')`)
	b.exec(t, `INSERT INTO activity_sessions VALUES ('s1'), ('s2'), ('empty')`)
	b.exec(t, `INSERT INTO activity_snapshots VALUES ('p1','s1'), ('p2','s2')`)
	b.exec(t, `INSERT INTO activity_ocr_frames VALUES ('o1','p1','s1','alpha kubernetes cluster'), ('o2','p1','s1','beta deployment pod'), ('o3','p2','s2','gamma kubernetes node')`)
	b.exec(t, `INSERT INTO activity_ocr_fts (frame_id, text) VALUES ('o1','alpha kubernetes cluster'), ('o2','beta deployment pod'), ('o3','gamma kubernetes node')`)

	if got := b.do(t, "DELETE", "/api/activity-recorder/sessions/s1", "", 200); got != `{"ok":true}` {
		t.Fatal(got)
	}
	if got := b.do(t, "DELETE", "/api/activity-recorder/sessions/empty", "", 200); got != `{"ok":true}` {
		t.Fatal(got)
	}
	var left string
	if err := b.db.QueryRow(`SELECT COALESCE(group_concat(frame_id), '') FROM activity_ocr_fts`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != "o3" {
		t.Fatalf("expected only o3 in activity_ocr_fts, got %q", left)
	}
	var matched int
	if err := b.db.QueryRow(`SELECT COUNT(*) FROM activity_ocr_fts WHERE activity_ocr_fts MATCH '"kubernetes"'`).Scan(&matched); err != nil {
		t.Fatal(err)
	}
	if matched != 1 {
		t.Fatalf("expected 1 match for kubernetes, got %d", matched)
	}
}

func TestDeleteSessionRemovesSnapshotFiles(t *testing.T) {
	b := setupB87(t)
	root := t.TempDir()
	b.st.Recorder = recorder(fmt.Sprintf(`{"outputDir":%q}`, root))
	write := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("jpeg"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	day1 := filepath.Join(root, "snapshots", "2026-01-01")
	s1a := filepath.Join(day1, "a.jpg")
	s1b := filepath.Join(root, "snapshots", "2026-01-02", "b.jpg")
	s2a := filepath.Join(day1, "keep.jpg")
	write(s1a)
	write(s1b)
	write(s2a)

	outside := filepath.Join(t.TempDir(), "outside.jpg")
	write(outside)
	link := filepath.Join(root, "snapshots", "2026-01-03", "link.jpg")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "snapshots", "2026-01-03", "missing.jpg")

	b.exec(t, `INSERT INTO activity_sessions (id, started_at, created_at, updated_at) VALUES ('s1', 1, 1, 1), ('s2', 1, 1, 1)`)
	b.exec(t, `INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, size_bytes, created_at) VALUES
		('p1', 's1', 1, ?, 4, 1),
		('p2', 's1', 2, ?, 4, 1),
		('p3', 's2', 3, ?, 4, 1),
		('p4', 's1', 4, ?, 0, 1),
		('p5', 's1', 5, ?, 0, 1),
		('p6', 's1', 6, ?, 4, 1),
		('p7', 's1', 7, '../outside.jpg', 4, 1)`,
		s1a, s1b, s2a, outside, link, missing)

	if got := b.do(t, "DELETE", "/api/activity-recorder/sessions/s1", "", 200); got != `{"ok":true}` {
		t.Fatal(got)
	}
	for _, gone := range []string{s1a, s1b} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("snapshot file still on disk: %s (%v)", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Dir(s1b)); !os.IsNotExist(err) {
		t.Fatalf("empty date dir still on disk: %v", err)
	}
	for _, kept := range []string{s2a, outside} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("file must survive session delete: %s (%v)", kept, err)
		}
	}
	if got := b.do(t, "DELETE", "/api/activity-recorder/sessions/nope", "", 200); got != `{"ok":true}` {
		t.Fatal(got)
	}
}

// weekKeyOf is the JS approximation, W00 included (checked against node).
func TestWeekKeyOf(t *testing.T) {
	for in, want := range map[string]string{"2026-01-01": "2026-W00", "2024-12-30": "2025-W00", "2021-01-03": "2020-W52", "2026-11-10": "2026-W45"} {
		y, m, d, ok := parseDateKey(in)
		if !ok {
			t.Fatal(in)
		}
		if got := weekKeyOf(localDay(y, m, d)); got != want {
			t.Fatal(in, got, want)
		}
	}
	for _, bad := range []string{"2026-1-01", "0099-01-01", "today", "2026-01-01x"} {
		if _, _, _, ok := parseDateKey(bad); ok {
			t.Fatal(bad)
		}
	}
}

func TestGenerateSummaries(t *testing.T) {
	b := setupB87(t)
	day := time.Date(2026, 11, 9, 0, 0, 0, 0, time.Local)
	at := func(h, m int) int64 {
		return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute).UnixMilli()
	}
	b.exec(t, `INSERT INTO app_settings VALUES ('default', '{"toolModel":{"model":"p:m"}}', '', '')`)
	b.exec(t, `INSERT INTO activity_sessions (id, started_at, ended_at, duration_ms, app_names, analysis_status, analysis_title, snapshot_count, created_at, updated_at) VALUES
		('a', ?, ?, 600000, '["Code"]', 'analyzed', 'Porting B87', 3, 1, 1),
		('b', ?, ?, NULL, '["Safari","Mail"]', 'not_worth', NULL, 2, 1, 1),
		('c', ?, NULL, NULL, '[]', 'analyzed', 'Short', 0, 1, 1),
		('x', ?, ?, 99, '["Other"]', 'pending', NULL, 9, 1, 1)`,
		at(9, 0), at(9, 10), at(14, 0), at(14, 20), at(23, 59), at(24, 1), at(24, 2))
	b.exec(t, `INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, data, created_at) VALUES
		('e1','a',?,'app_focus','Code','{}',1),('e2','a',?,'app_focus','Term','{}',1)`, at(9, 0), at(9, 4))
	b.exec(t, `INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, char_count, created_at) VALUES ('o1','p','a','x',40,1),('o2','p','b','y',2,1)`)
	b.gen.text = "  A quiet day.  "

	got := b.do(t, "POST", "/api/activity-recorder/summary/daily/2026-11-09?narrative=true", "", 200)
	hours := make([]string, 24)
	for h := range hours {
		c := 0
		for _, ms := range []int64{at(9, 0), at(14, 0), at(23, 59)} {
			if time.UnixMilli(ms).Hour() == h {
				c++
			}
		}
		hours[h] = fmt.Sprintf(`{"hour":%d,"count":%d}`, h, c)
	}
	stats := `{"dateKey":"2026-11-09","sessionCount":3,"totalActiveMs":1800000,"analyzedCount":2,"notWorthCount":1,"snapshotCount":5,"ocrCharCount":42,` +
		`"apps":[{"app":"Safari","durationMs":600000},{"app":"Mail","durationMs":600000},{"app":"Term","durationMs":360000},{"app":"Code","durationMs":240000}],` +
		`"hours":[` + strings.Join(hours, ",") + `],` +
		fmt.Sprintf(`"keyMoments":[{"sessionId":"a","title":"Porting B87","startedAt":%d,"durationMs":600000},{"sessionId":"c","title":"Short","startedAt":%d,"durationMs":0}]}`, at(9, 0), at(23, 59))
	nowMs := b.now.UnixMilli()
	want := fmt.Sprintf(`{"id":"daily:2026-11-09","kind":"daily","dateKey":"2026-11-09","summary":"A quiet day.","stats":%s,"model":"p:m","isPartial":false,"createdAt":%d,"updatedAt":%d}`, stats, nowMs, nowMs)
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if len(b.gen.calls) != 1 || b.gen.calls[0] != "Date: 2026-11-09\nActive time: 30 minutes across 3 sessions\nAnalyzed: 2   Not worth: 1\nTop apps: Safari (10m), Mail (10m), Term (6m), Code (4m)\n\nNotable sessions:\n• Porting B87\n• Short" || b.gen.models[0] != "p:m|You write short narr" {
		t.Fatalf("%q %v", b.gen.calls, b.gen.models)
	}
	if *b.ensure != 1 {
		t.Fatal("the POST runs ensureActivityServices")
	}

	// Again without the narrative: the row is updated in place.
	b.now = b.now.Add(time.Minute)
	got = b.do(t, "POST", "/api/activity-recorder/summary/daily/2026-11-09", "", 200)
	if !strings.Contains(got, `"summary":null`) || !strings.Contains(got, `"model":null`) || !strings.Contains(got, fmt.Sprintf(`"createdAt":%d,"updatedAt":%d`, nowMs, nowMs+60000)) {
		t.Fatal(got)
	}
	// A failed generation keeps the model; no tool model leaves both null.
	b.gen.err = fmt.Errorf("429")
	if got := b.do(t, "POST", "/api/activity-recorder/summary/daily/2026-11-10?narrative=true", "", 200); !strings.Contains(got, `"summary":null,"stats":{"dateKey":"2026-11-10","sessionCount":1,`) || !strings.Contains(got, `"model":"p:m","isPartial":true`) {
		t.Fatal(got)
	}
	b.gen.err = toolgen.ErrNode
	b.deferred(t, "POST", "/api/activity-recorder/summary/daily/2026-11-10?narrative=true", "")
	b.exec(t, `UPDATE app_settings SET settings_data = '{"toolModel":{"model":"nocolon"}}'`)
	b.gen.err = nil
	if got := b.do(t, "POST", "/api/activity-recorder/summary/daily/2026-11-08?narrative=true", "", 200); !strings.Contains(got, `"summary":null`) || !strings.Contains(got, `"model":null`) {
		t.Fatal(got)
	}
	b.deferred(t, "POST", "/api/activity-recorder/summary/daily/today", "")

	got = b.do(t, "POST", "/api/activity-recorder/summary/weekly/2026-11-10", "", 200)
	wantWeek := `{"id":"weekly:2026-W45","kind":"weekly","dateKey":"2026-W45","summary":null,"stats":{"weekKey":"2026-W45","startDate":"2026-11-04","endDate":"2026-11-10","totalActiveMs":1800099,"sessionCount":4,` +
		`"apps":[{"app":"Safari","durationMs":600000},{"app":"Mail","durationMs":600000},{"app":"Term","durationMs":360000},{"app":"Code","durationMs":240000},{"app":"Other","durationMs":60000}],` +
		`"daily":[{"dateKey":"2026-11-04","activeMs":0,"sessionCount":0},{"dateKey":"2026-11-05","activeMs":0,"sessionCount":0},{"dateKey":"2026-11-06","activeMs":0,"sessionCount":0},{"dateKey":"2026-11-07","activeMs":0,"sessionCount":0},{"dateKey":"2026-11-08","activeMs":0,"sessionCount":0},{"dateKey":"2026-11-09","activeMs":1800000,"sessionCount":3},{"dateKey":"2026-11-10","activeMs":99,"sessionCount":1}]},"model":null,"isPartial":true`
	if !strings.HasPrefix(got, wantWeek) {
		t.Fatalf("got  %s\nwant %s", got, wantWeek)
	}
	if d := describeWeekly(&weeklyStats{weekKey: "2026-W46", startDate: "a", endDate: "b", totalActiveMs: 90000, sessionCount: 2, daily: []dayTotal{{"a", 30000, 1}}}); d != "Week 2026-W46 (a … b)\nTotal active time: 2 minutes across 2 sessions\nTop apps: (none)\n\nDaily breakdown:\na: 1m (1 sessions)" {
		t.Fatalf("%q", d)
	}
}

func TestServeNodeDailySummary(t *testing.T) {
	b := setupB87(t)
	b.exec(t, `INSERT INTO app_settings VALUES ('default', '{"toolModel":{"model":"p:m"}}', '', '')`)
	call := func(body string) string {
		w := httptest.NewRecorder()
		b.svc.ServeNode(w, httptest.NewRequest(http.MethodPost, NodeBridgePath, strings.NewReader(body)))
		out, _ := io.ReadAll(w.Body)
		return fmt.Sprint(w.Code, " ", strings.TrimSpace(string(out)))
	}
	if got := call(`{"op":"daily-summary","dateKey":"2026-11-09"}`); got != `200 {"ok":true}` {
		t.Fatal(got)
	}
	var n int
	b.db.QueryRow(`SELECT COUNT(*) FROM activity_summaries WHERE id = 'daily:2026-11-09' AND is_partial = 0`).Scan(&n)
	if n != 1 {
		t.Fatal("no row")
	}
	if got := call(`{"op":"daily-summary","dateKey":"bad"}`); got != `200 {"defer":true}` {
		t.Fatal(got)
	}
	if got := call(`{"op":"other"}`); !strings.HasPrefix(got, "400") {
		t.Fatal(got)
	}
}
