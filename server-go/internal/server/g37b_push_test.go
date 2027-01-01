package server

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilepush"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
	"github.com/yetone/alma/server-go/internal/nativepower"
	"github.com/yetone/alma/server-go/internal/nodechild"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/threads"
)

const g37bSchema = `
CREATE TABLE mobile_push_devices (token TEXT PRIMARY KEY, platform TEXT NOT NULL DEFAULT 'ios', environment TEXT NOT NULL DEFAULT 'production',
    device_name TEXT, app_version TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, device_id TEXT, notify_prefs TEXT);
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT NOT NULL);
CREATE TABLE chat_messages (id TEXT PRIMARY KEY, message TEXT, metadata TEXT);
CREATE TABLE channel_mappings (id TEXT PRIMARY KEY, thread_id TEXT, is_active INTEGER, attached INTEGER NOT NULL DEFAULT 0);
`

// pushServer is a lazy server whose Node is idle, with Go's push sender;
// sent collects the bodies (kind|title|body|data) that went out.
func pushServer(t *testing.T) (*Server, *sql.DB, *[]string) {
	t.Helper()
	return pushServerWith(t, g37bSchema)
}

func pushServerWith(t *testing.T, schema string) (*Server, *sql.DB, *[]string) {
	t.Helper()
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir()) // no personal state.json
	return pushServerOn(t, routetest.DB(t, schema))
}

// pushServerOn is pushServerWith on a database already made.
func pushServerOn(t *testing.T, db *sql.DB) (*Server, *sql.DB, *[]string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO mobile_push_devices (token, created_at, updated_at) VALUES (?, '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	s := &Server{Child: nodechild.New(nodechild.Config{Lazy: true}), db: db, NativePower: &nativepower.Service{}}
	var sent []string
	s.Push = &mobilepush.Sender{DB: s.DB, Send: func(f *jsonx.Object) bool {
		n, _ := jsonx.AsObject(f.Val("notifications").([]any)[0])
		p, _ := jsonx.AsObject(n.Val("payload"))
		aps, _ := jsonx.AsObject(p.Val("aps"))
		alert, _ := jsonx.AsObject(aps.Val("alert"))
		alma, _ := jsonx.AsObject(p.Val("alma"))
		extra := ""
		if id, ok := alma.Val("requestId").(string); ok {
			extra = "|" + id
		}
		sent = append(sent, alma.Val("kind").(string)+"|"+alert.Val("title").(string)+"|"+alert.Val("body").(string)+extra)
		return true
	}}
	if !s.goPushes() {
		t.Fatal("Go does not push while Node is idle")
	}
	return s, db, &sent
}

func TestG37bReplyNotifyGo(t *testing.T) {
	s, db, sent := pushServer(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO chat_threads (id, title) VALUES ('t1', '  Trip plan '), ('t2', '   ')`)
	exec(`INSERT INTO chat_messages (id, message) VALUES ('m1', ?), ('m2', ?), ('m3', 'not json')`,
		`{"parts":[{"type":"reasoning","text":"hm"},{"type":"text","text":"  Booked the\ttrain.\n \nDetails:\n- 9:00"},{"type":"text","text":"more"}]}`,
		`{"parts":[{"type":"tool-x","input":{}}]}`)
	run := func(thread, msg, overview string) error {
		t.Helper()
		return s.replyNotifyGo(ctx, db, thread, msg, overview)
	}

	// Someone is at the Mac (no idle feed yet reads as 0 s): nothing goes out.
	if err := run("t1", "m1", ""); err != nil || len(*sent) != 0 {
		t.Fatalf("at desk: %v %v", err, *sent)
	}
	t.Setenv("ALMA_MOBILE_PUSH_IGNORE_IDLE", "1")
	for _, c := range []struct{ thread, msg, overview string }{
		{"t1", "m1", ""}, // the reply's first paragraph
		{"t2", "m1", " Overview\n  of the turn "}, // the overview; a blank title is Alma
		{"t1", "m2", ""},                        // tool calls only: nothing
		{"t1", "nope", ""},                      // no message: nothing
		{"t1", "m1", strings.Repeat("ab ", 50)}, // clamped to 110 + …
	} {
		if err := run(c.thread, c.msg, c.overview); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"reply|Trip plan|Booked the train.",
		"reply|Alma|Overview of the turn",
		"reply|Trip plan|" + strings.TrimRight(strings.Repeat("ab ", 37)[:110], " ") + "…",
	}
	if strings.Join(*sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent\n%s\nwant\n%s", strings.Join(*sent, "\n"), strings.Join(want, "\n"))
	}

	// A message Node would fail to read, and a personal agent with state:
	// Node's to send.
	if err := run("t1", "m3", ""); !errors.Is(err, errReplyNotifyNode) {
		t.Fatalf("bad json: %v", err)
	}
	// A channel thread is answered in that app: no push.
	exec(`INSERT INTO channel_mappings (id, thread_id, is_active) VALUES ('c1', 't1', 0)`)
	n := len(*sent)
	if err := run("t1", "m1", ""); err != nil || len(*sent) != n {
		t.Fatalf("channel thread: %v %v", err, *sent)
	}
	dir := filepath.Join(os.Getenv("ALMA_USER_DATA_DIR"), "personal")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run("t2", "m1", ""); !errors.Is(err, errReplyNotifyNode) {
		t.Fatalf("personal state: %v", err)
	}
}

// A cron reply's notice (CronPost) goes the way a turn's does: with Node
// idle Go sends it, and Node stays down.
func TestCronReplyNotifyLeavesNodeIdle(t *testing.T) {
	s, db, _ := pushServer(t)
	t.Setenv("ALMA_MOBILE_PUSH_IGNORE_IDLE", "1")
	s.Threads = &threads.Service{}
	out := make(chan *jsonx.Object, 4)
	s.Push.Send = func(f *jsonx.Object) bool { out <- f; return true }
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title) VALUES ('t1', 'Alma')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_messages (id, message) VALUES ('m1', '{"role":"assistant","parts":[{"type":"text","text":"Take a break."}]}')`); err != nil {
		t.Fatal(err)
	}
	s.replyNotify("t1", "m1", "")
	select {
	case <-out:
	case <-time.After(10 * time.Second):
		t.Fatal("no push")
	}
	if !s.nodeIdle() {
		t.Fatal("Node was woken")
	}
	select {
	case <-out:
		t.Fatal("pushed twice")
	case <-time.After(50 * time.Millisecond):
	}
}

// The personal agent's main conversation speaks in her name, whatever its own
// title is; every other conversation keeps its title (X: @T_t__biu).
func TestMainConversationPushTitle(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	t.Setenv("ALMA_MOBILE_PUSH_IGNORE_IDLE", "1")
	db, _ := openBotsServerTestDB(t)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	at := `'2026-03-01T10:00:00.000Z', '2026-03-01T10:00:00.000Z'`
	exec(`INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('main', 'Trip to Kyoto', ` + at + `), ('t1', 'Deploy', ` + at + `)`)
	s, _, sent := pushServerOn(t, db)
	s.Registry = router.New("")
	var calls []string
	g38Personal(s, &calls)
	ctx := context.Background()
	writePersonalState(t, `{"settings":{"threadId":"main"}}`)
	s.personalAttachIdle(ctx)
	ask := func(thread, want string) {
		t.Helper()
		*sent = nil
		if err := s.phoneQuestion(ctx, thread, "r", "", "Which one?"); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(*sent, "\n"); got != "question|"+want+"|Which one?|r" {
			t.Errorf("%s: sent %q, want the title %q", thread, got, want)
		}
	}
	exec(`DELETE FROM bots`)
	ask("main", "Alma")
	exec(`INSERT INTO bots (id, slug, name, is_default, soul_path, created_at, updated_at) VALUES ('alma', 'alma', ' Mia ', 1, '', ` + at + `)`)
	ask("main", "Mia")
	ask("t1", "Deploy")
}

func TestG37bQuestionPushGo(t *testing.T) {
	s, db, sent := pushServer(t)
	ctx := context.Background()
	t.Setenv("ALMA_MOBILE_PUSH_IGNORE_IDLE", "1")
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title) VALUES ('t1', 'Deploy')`); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][4]string{
		{"t1", "r1", " Which env? ", " staging or prod "},
		{"gone", "r2", "", "  "},
		{"t1", "r3", "", "rm -rf build"},
	} {
		if err := s.phoneQuestion(ctx, c[0], c[1], c[2], c[3]); err != nil {
			t.Fatal(err)
		}
	}
	want := "question|Deploy|Which env? — staging or prod|r1\nquestion|Alma|Alma has a question for you|r2\nquestion|Deploy|rm -rf build|r3"
	if got := strings.Join(*sent, "\n"); got != want {
		t.Fatalf("sent\n%s", got)
	}
	// No phone: nothing.
	if _, err := db.Exec(`DELETE FROM mobile_push_devices`); err != nil {
		t.Fatal(err)
	}
	if err := s.phoneQuestion(ctx, "t1", "r4", "h", "q"); err != nil || len(*sent) != 3 {
		t.Fatalf("no phone: %v %v", err, *sent)
	}
}

func TestG37bGoPushOn(t *testing.T) {
	if !goPushOn(router.New("")) {
		t.Fatal("off by default")
	}
	if goPushOn(router.New("-mobile-relay")) {
		t.Fatal("on without Go's relay")
	}
	t.Setenv(mobilePushKill, "1")
	if goPushOn(router.New("")) {
		t.Fatal("kill switch ignored")
	}
}

func TestG37bFirstParagraph(t *testing.T) {
	for in, want := range map[string]string{
		"a\n\nb":    "a",
		"a\n \t\nb": "a",
		"a\nb\n\nc": "a\nb",
		"a\n b\n":   "a\n b\n",
		"a":         "a",
		"\n\nb":     "",
		"x　\ny":     "x　\ny",
	} {
		if got := firstParagraph(in); got != want {
			t.Errorf("firstParagraph(%q) = %q, want %q", in, got, want)
		}
	}
}

// G37c: with the relay and its pushes in Go, the live status of a running
// relay is answered while Node is idle (Node's link only mirrored it).
func TestG37cIdleRelayLive(t *testing.T) {
	s, _, _ := pushServer(t)
	ctx := context.Background()
	extra := jsonx.NewObject()
	rs := jsonx.NewObject()
	rs.Set("state", "connected")
	rs.Set("lastError", nil)
	rs.Set("connectedAt", float64(1000))
	rs.Set("activeTunnels", float64(1))
	rs.Set("lastPhoneActivityAt", nil)
	extra.Set("relay", rs)
	if _, ok := s.idleRelayLive(ctx, false, extra); ok {
		t.Fatal("a connected relay answered without Go's sync")
	}
	s.RelaySync = &mobilerelay.Syncer{}
	live, ok := s.idleRelayLive(ctx, false, extra)
	if !ok {
		t.Fatal("a connected relay woke Node")
	}
	ph, _ := jsonx.AsObject(live.Val("phones"))
	if live.Val("state") != "connected" || live.Val("connectedAt") != float64(1000) || ph.Val("connectedNow") != true {
		t.Fatalf("live %s", jsonx.Marshal(live))
	}
	if !s.relayGo() {
		t.Fatal("relayGo")
	}
}
