package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/settings"
	"github.com/yetone/alma/server-go/internal/threads"
	"github.com/yetone/alma/server-go/internal/workspaces"
	"github.com/yetone/alma/server-go/internal/wshub"
)

func TestParseThreadSend(t *testing.T) {
	obj := func(s string) *jsonx.Object {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return o
	}
	for _, c := range []struct {
		body, want string
		status     int
	}{
		{`{}`, "", 400},
		{`{"text":"  \n "}`, "", 400},
		{`{"text":7}`, "", 400},
		{`{"text":" hi ","model":" p:m ","fromThreadId":" f "}`, "hi|p:m|f", 0},
		{`{"text":"hi","model":"  ","fromThreadId":3}`, "hi||", 0},
		{`{"text":"hi","fromThreadId":"t1"}`, "", 400},
		{`{"text":"hi","fromThreadId":" t1 "}`, "", 400},
	} {
		in, status, msg := parseThreadSend(obj(c.body), "t1")
		if status != c.status {
			t.Errorf("%s: status %d (%s), want %d", c.body, status, msg, c.status)
			continue
		}
		if status == 0 {
			if got := in.text + "|" + in.model + "|" + in.fromThreadID; got != c.want {
				t.Errorf("%s: %q, want %q", c.body, got, c.want)
			}
		}
	}
	long := jsonx.NewObject()
	long.Set("text", strings.Repeat("é", threadSendMaxLength))
	if _, status, _ := parseThreadSend(long, "t"); status != 0 {
		t.Fatalf("100000 UTF-16 units refused")
	}
	long.Set("text", strings.Repeat("😀", threadSendMaxLength/2)+"x")
	if _, status, msg := parseThreadSend(long, "t"); status != http.StatusBadRequest || msg != "text must be at most 100000 characters" {
		t.Fatalf("100001 UTF-16 units: %d %q", status, msg)
	}
}

func TestThreadSendContext(t *testing.T) {
	got, ok := threadSendContext("f1", "")
	if !ok || !strings.HasPrefix(got, "<system-notice>This message was sent by another Alma thread, f1, with `alma thread send`: that session") ||
		!strings.HasSuffix(got, "and anything left open.</system-notice>") {
		t.Fatalf("no title: %q", got)
	}
	got, _ = threadSendContext("f1", strings.Repeat("a", 130))
	if !strings.Contains(got, `f1 ("`+strings.Repeat("a", 120)+`"), with`) {
		t.Fatalf("title cut: %q", got)
	}
	if _, ok := threadSendContext("f1", strings.Repeat("a", 119)+"😀"); ok {
		t.Fatal("a cut inside a surrogate pair is Node's")
	}
}

func TestPickAutoModel(t *testing.T) {
	base := func() autoModelInputs {
		return autoModelInputs{
			enabled:           []string{"p:a", "p:dall-e-3", "q:b"},
			recent:            func() ([]string, error) { return nil, nil },
			resolveUnprefixed: func(id string) (string, error) { return "", nil },
		}
	}
	late := func(m string) (bool, error) { return m == "p:late", nil }
	type tc struct {
		name          string
		mod           func(*autoModelInputs)
		model, source string
	}
	for _, c := range []tc{
		{"thread", func(in *autoModelInputs) { in.threadModel = " q:b " }, "q:b", "thread"},
		{"default", func(in *autoModelInputs) { in.threadModel = "x:gone"; in.defaultModel = "p:a" }, "p:a", "default"},
		{"unprefixed", func(in *autoModelInputs) {
			in.threadModel = "b"
			in.resolveUnprefixed = func(id string) (string, error) { return "q:" + id, nil }
		}, "q:b", "thread"},
		{"recent skips image-only", func(in *autoModelInputs) {
			in.recent = func() ([]string, error) { return []string{"p:dall-e-3", "q:b"}, nil }
		}, "q:b", "recent-thread"},
		{"first enabled", func(in *autoModelInputs) {}, "p:a", "first-enabled"},
		{"boundary", func(in *autoModelInputs) { in.threadModel = "p:a"; in.allowed = []string{"q:b"} }, "q:b", "first-enabled"},
		{"unverified", func(in *autoModelInputs) { in.enabled = nil; in.threadModel = "z:z" }, "z:z", "unverified"},
		{"unverified raw trim", func(in *autoModelInputs) { in.enabled = nil; in.threadModel = " "; in.defaultModel = "d:d" }, "d:d", "unverified"},
		{"null", func(in *autoModelInputs) { in.enabled = nil }, "", ""},
		{"only the list lacks it", func(in *autoModelInputs) {
			in.threadModel, in.defaultModel, in.unlisted = "p:late", "p:a", late
		}, "p:late", "thread-unlisted"},
		{"switched off", func(in *autoModelInputs) {
			in.threadModel, in.defaultModel, in.unlisted = "p:off", "p:a", late
		}, "p:a", "default"},
		{"only the list lacks the default", func(in *autoModelInputs) {
			in.threadModel, in.defaultModel, in.unlisted = "p:off", "p:late", late
		}, "p:late", "default-unlisted"},
		{"unlisted outside the boundary", func(in *autoModelInputs) {
			in.threadModel, in.allowed, in.unlisted = "p:late", []string{"q:b"}, late
		}, "q:b", "first-enabled"},
		{"outside boundary", func(in *autoModelInputs) { in.enabled = nil; in.threadModel = "z:z"; in.allowed = []string{"q:b"} }, "", ""},
	} {
		in := base()
		c.mod(&in)
		m, src, why := pickAutoModel(in)
		if why != "" || m != c.model || src != c.source {
			t.Errorf("%s: %q %q %q, want %q %q", c.name, m, src, why, c.model, c.source)
		}
	}
	in := base()
	in.recent = func() ([]string, error) { return nil, errors.New("x") }
	if _, _, why := pickAutoModel(in); why == "" {
		t.Fatal("a failed recent read is Node's")
	}
	in = base()
	in.threadModel, in.unlisted = "p:late", func(string) (bool, error) { return false, errors.New("x") }
	if _, _, why := pickAutoModel(in); why == "" {
		t.Fatal("a failed provider read is Node's")
	}
}

// A chat's model that only the list lacks stays the chat's; one its person
// switched off, or whose provider is gone or off, is stood in for, and the
// chat is not moved to the stand-in (Discord: kars).
func TestAutomatedTurnPickKeepsTheChatsModel(t *testing.T) {
	ctx := context.Background()
	db, _ := openBotsServerTestDB(t)
	get := func() *sql.DB { return db }
	s := &Server{db: db, Settings: &settings.Service{DB: get}, Workspaces: &workspaces.Service{DB: get}}
	for _, p := range [][4]string{
		{"p", "1", `[{"id":"a"}]`, `[{"id":"a"},{"id":"off"}]`},
		{"down", "0", `["d"]`, `["d"]`},
	} {
		mustExec(t, db, `INSERT INTO providers (id, name, type, api_key, enabled, models, available_models, created_at, updated_at) VALUES (?, ?, 'custom', 'k', ?, ?, ?, 'c', 'u')`, p[0], p[0], p[1], p[2], p[3])
	}
	mustExec(t, db, `INSERT INTO chat_threads (id, title, model, created_at, updated_at) VALUES ('th', 'T', 'p:off', 'c', 'u')`)
	for _, c := range []struct {
		own, preferred any
		model          string
		standIn        bool
	}{
		{"p:a", "", "p:a", false},
		{"p:late", "", "p:late", false}, // a list that came back short
		{" p:late ", "", "p:late", false},
		{"p:off", "", "p:a", true},                  // switched off
		{"down:d", "", "p:a", true},                 // its provider is off
		{"gone:x", "", "p:a", true},                 // its provider is gone
		{"plugin:x:y:m", "", "plugin:x:y:m", false}, // no plugin list could be read
		{nil, "", "p:a", false},                     // no model of its own: it gets this one
		{"", "", "p:a", false},
		{"p:off", "p:a", "p:a", false}, // asked for by name
		{"p:off", "p:off", "p:a", true},
	} {
		model, standIn, why := s.automatedTurnPick(ctx, db, "th", "Test", c.preferred.(string), c.own)
		if why != "" || model != c.model || standIn != c.standIn {
			t.Errorf("own %v, preferred %v: %q stand-in %v (%s), want %q %v", c.own, c.preferred, model, standIn, why, c.model, c.standIn)
		}
	}
	if m, in := s.chatTurnModel(ctx, "th"); m != "p:a" || !in {
		t.Errorf("a follow-up in the chat: %q stand-in %v", m, in)
	}
	if m, _ := s.chatTurnModel(ctx, "none"); m != "" {
		t.Errorf("a chat that is not there: %q", m)
	}
}

// The model a stand-in turn runs on is announced as this turn's only and not
// written into the chat; any other turn's is the chat's from now on.
func TestIdleGeneratingKeepsTheChatsModelOnAStandIn(t *testing.T) {
	ctx := context.Background()
	db, _ := openBotsServerTestDB(t)
	s := &Server{db: db, Threads: &threads.Service{Channel: &wshub.Channel{}}}
	mustExec(t, db, `INSERT INTO chat_threads (id, title, model, created_at, updated_at) VALUES ('th', 'T', 'p:own', 'c', 'u')`)
	for _, c := range []struct {
		model   string
		standIn bool
		want    string
	}{{"p:other", true, "p:own"}, {"p:next", false, "p:next"}} {
		mustExec(t, db, `UPDATE chat_threads SET is_generating = 0 WHERE id = 'th'`)
		s.idleGenerating(ctx, db, "th", c.model, "", c.standIn)
		var model string
		var on int
		if err := db.QueryRow(`SELECT model, is_generating FROM chat_threads WHERE id = 'th'`).Scan(&model, &on); err != nil {
			t.Fatal(err)
		}
		if model != c.want || on != 1 {
			t.Errorf("a turn on %s (stand-in %v) left the chat on %q, generating %d; want %q", c.model, c.standIn, model, on, c.want)
		}
	}
}

// The mark travels from the frame a starter built to the turn's facts.
func TestStandInReachesTheTurnsFacts(t *testing.T) {
	for _, in := range []bool{true, false} {
		data := threadSendFrameData("th", "p:a", jsonx.NewObject(), nil, turnSettings{}, "", "")
		setStandIn(data, in)
		frame := jsonx.NewObject()
		frame.Set("type", "generate_response")
		frame.Set("data", data)
		var e enteredSends
		e.note("th", jsonx.Marshal(frame), true)
		if got, ok := e.take("th"); !ok || got.Facts.StandIn != in {
			t.Errorf("stand-in %v: facts %+v (entered %v)", in, got.Facts, ok)
		}
	}
}

func TestAutoModelReads(t *testing.T) {
	ctx := context.Background()
	db := routetest.DB(t, `
CREATE TABLE providers (id TEXT PRIMARY KEY, enabled INTEGER, api_key TEXT, models TEXT, available_models TEXT, created_at INTEGER);
INSERT INTO providers VALUES ('old', 1, 'k', '["m1",{"id":"m2"},{"id":""},5]', '[]', 1);
INSERT INTO providers VALUES ('new', 1, 'dummy', '["n1"]', '[]', 2);
INSERT INTO providers VALUES ('off', 0, 'k', '["o1"]', '[]', 3);
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, model TEXT, updated_at TEXT, prompt_app_id TEXT, metadata TEXT);
INSERT INTO chat_threads VALUES ('a', 'old:m1', '2026-01-01', NULL, NULL);
INSERT INTO chat_threads VALUES ('b', 'new:n1', '2026-01-03', NULL, '{"teamChannel":true}');
INSERT INTO chat_threads VALUES ('c', 'old:m2', '2026-01-02', NULL, '{}');
INSERT INTO chat_threads VALUES ('d', 'x:y', '2026-01-04', 'app', NULL);
INSERT INTO chat_threads VALUES ('e', 'z:z', '2026-01-05', NULL, NULL);
INSERT INTO chat_threads VALUES ('f', 'lane:m', '2026-01-06', NULL, '{"botLane":{"botId":"alma","roomThreadId":"a"}}');
`)
	got, why := enabledModelStrings(ctx, db)
	if why != "" || strings.Join(got, ",") != "new:n1,old:m1,old:m2" {
		t.Fatalf("enabled %q %q", got, why)
	}
	if r, err := resolveUnprefixedModel(ctx, db, "m2"); err != nil || r != "old:m2" {
		t.Fatalf("unprefixed m2: %q %v", r, err)
	}
	if r, _ := resolveUnprefixedModel(ctx, db, "n1"); r != "" {
		t.Fatalf("a dummy key's provider resolved: %q", r)
	}
	rec, err := recentThreadModels(ctx, db, "e", 5)
	if err != nil || strings.Join(rec, ",") != "old:m2,old:m1" {
		t.Fatalf("recent %q %v", rec, err)
	}
}

func TestLeadThread(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ALMA_USER_DATA_DIR", dir)
	if leadThread("t1") {
		t.Fatal("no leads file")
	}
	if err := os.MkdirAll(filepath.Join(dir, "leads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "leads", "leads.json"), []byte(`{"leads":{"alma:t1":{"active":true},"alma:t2":{"active":false}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !leadThread("t1") || leadThread("t2") || leadThread("t3") {
		t.Fatal("lead reads")
	}
}

func TestSendsInFlight(t *testing.T) {
	var c sendsInFlight
	c.add("t", 1)
	c.add("t", 1)
	c.add("t", -1)
	if c.get("t") != 1 {
		t.Fatal(c.get("t"))
	}
	c.add("t", -1)
	if c.get("t") != 0 || len(c.m) != 0 {
		t.Fatal("not removed")
	}
}

func TestThreadSendSteeredBodyAndEffortIsolation(t *testing.T) {
	// Plain steer without model/effort omits ignored & warning.
	plain := threadSendSteeredBody("t1", "", "")
	if plain.Val("steered") != true || plain.Has("ignored") || plain.Has("warning") {
		t.Fatalf("plain steered body = %s", jsonx.Marshal(plain))
	}

	// Steer with reasoningEffort reports ignored + warning.
	withEffort := threadSendSteeredBody("t1", "", "high")
	if got := string(jsonx.Marshal(withEffort.Val("ignored"))); got != `["reasoningEffort"]` {
		t.Fatalf("ignored = %s", got)
	}
	if w, _ := withEffort.Val("warning").(string); !strings.Contains(w, "reasoningEffort ignored") {
		t.Fatalf("warning = %q", w)
	}

	// Steer with both model and reasoningEffort names both.
	withBoth := threadSendSteeredBody("t1", "p:m", "max")
	if got := string(jsonx.Marshal(withBoth.Val("ignored"))); got != `["model","reasoningEffort"]` {
		t.Fatalf("ignored = %s", got)
	}
	if w, _ := withBoth.Val("warning").(string); !strings.Contains(w, "model and reasoningEffort ignored") {
		t.Fatalf("warning = %q", w)
	}

	// Borrowed interactive settings carry tools/MCP only — never cached effort/fastMode.
	borrowed := turnSettings{
		toolKeys: []any{"Read", "Glob"},
		mcp:      []any{"m1"},
		effort:   "xhigh",
		fast:     true,
	}
	userTurn := jsonx.NewObject()
	meta := jsonx.NewObject()
	noExplicit := threadSendFrameData("target", "p:m", userTurn, meta, borrowed, "", "")
	if noExplicit.Has("reasoningEffort") || noExplicit.Has("fastMode") {
		t.Fatalf("borrowed effort/fastMode leaked into frame: %s", jsonx.Marshal(noExplicit))
	}
	if got := string(jsonx.Marshal(noExplicit.Val("tools"))); got != `["Read","Glob"]` {
		t.Fatalf("tools = %s", got)
	}
	if got := string(jsonx.Marshal(noExplicit.Val("enabledMCPServerIds"))); got != `["m1"]` {
		t.Fatalf("mcp = %s", got)
	}

	// Explicit --effort IS forwarded.
	withExplicit := threadSendFrameData("target", "p:m", userTurn, meta, borrowed, "low", "")
	if withExplicit.Val("reasoningEffort") != "low" {
		t.Fatalf("explicit effort missing: %s", jsonx.Marshal(withExplicit))
	}
}
