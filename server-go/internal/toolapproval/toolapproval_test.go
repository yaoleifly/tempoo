package toolapproval

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/store"
)

func obj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("not an object: %s", s)
	}
	return o
}

type recorder struct {
	mu     sync.Mutex
	events []string
	shown  chan string
}

func (r *recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func listen(d *Dispatcher) (*recorder, func()) {
	rec := &recorder{shown: make(chan string, 16)}
	stop := d.Subscribe(func(b []byte) {
		rec.mu.Lock()
		rec.events = append(rec.events, string(b))
		rec.mu.Unlock()
		v, _ := jsonx.Parse(b)
		o, _ := jsonx.AsObject(v)
		if o.Val("type") == "show" {
			r, _ := jsonx.AsObject(o.Val("request"))
			rec.shown <- r.Val("requestId").(string)
		}
	})
	return rec, stop
}

func ask(t *testing.T, d *Dispatcher, ctx context.Context, s string) chan Decision {
	ch := make(chan Decision, 1)
	in := InputFrom(obj(t, s))
	go func() { ch <- d.Request(ctx, in) }()
	return ch
}

func shown(t *testing.T, rec *recorder) string {
	t.Helper()
	select {
	case id := <-rec.shown:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("no show event")
	}
	return ""
}

func wait(t *testing.T, ch chan Decision) Decision {
	t.Helper()
	select {
	case d := <-ch:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("no decision")
	}
	return Decision{}
}

// safeBashIn is a bash card whose Always Allow covers the thread.
const safeBashIn = `{"source":"bash","title":"Allow Bash Command?","message":"ls -la 2>&1","threadId":"t1","metadata":{"command":"ls -la 2>&1"}}`

const bashIn = `{"source":"bash","title":"Allow Bash Command?","message":"rm -rf x","confirmLabel":"Allow","cancelLabel":"Deny","type":"danger","threadId":"t1","metadata":{"toolCallId":"c1","riskLevel":"medium","command":" rm -rf x "}}`

func ask_(t *testing.T) { t.Setenv("ALMA_TOOL_APPROVAL", "ask") }

func TestApproveAndDeny(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), bashIn)
	id := shown(t, rec)
	if !strings.HasPrefix(id, "tool-approval-") || len(id) != len("tool-approval-")+13+1+8 {
		t.Fatalf("request id %q", id)
	}
	want := `[{"requestId":"` + id + `","source":"bash","title":"Allow Bash Command?","message":"rm -rf x","confirmLabel":"Allow","cancelLabel":"Deny","type":"danger","threadId":"t1","metadata":{"toolCallId":"c1","riskLevel":"medium","command":" rm -rf x "}}]`
	if got := d.PendingText(); got != want {
		t.Fatalf("pending\n got %s\nwant %s", got, want)
	}
	if !d.Respond(id, true) {
		t.Fatal("respond refused")
	}
	if got := jsonx.MarshalString(wait(t, ch).JSON()); got != `{"requestId":"`+id+`","approved":true,"reason":"approved","action":"allow_once"}` {
		t.Fatalf("decision %s", got)
	}
	if d.Respond(id, false) {
		t.Fatal("answered twice")
	}
	ev := rec.all()
	if len(ev) != 2 || !strings.HasPrefix(ev[0], `{"type":"show","request":{"requestId":"`+id+`"`) ||
		ev[1] != `{"type":"resolved","decision":{"requestId":"`+id+`","approved":true,"reason":"approved","action":"allow_once"}}` {
		t.Fatalf("events %v", ev)
	}

	ch = ask(t, d, context.Background(), bashIn)
	id = shown(t, rec)
	long := strings.Repeat("é", 799) + "😀😀"
	d.Respond(id, obj(t, `{"action":"deny_with_reason","reason":"  `+long+`  "}`))
	got := wait(t, ch)
	if got.Approved || got.Reason != "rejected" || got.Action != "deny_with_reason" || got.DenyReason == nil || *got.DenyReason != strings.Repeat("é", 799) {
		t.Fatalf("deny %+v", got)
	}

	ch = ask(t, d, context.Background(), bashIn)
	id = shown(t, rec)
	d.Respond(id, obj(t, `{"action":"deny","reason":"ignored"}`))
	if got := jsonx.MarshalString(wait(t, ch).JSON()); got != `{"requestId":"`+id+`","approved":false,"reason":"rejected","action":"deny"}` {
		t.Fatalf("plain deny %s", got)
	}

	ch = ask(t, d, context.Background(), bashIn)
	id = shown(t, rec)
	d.Respond(id, obj(t, `{"action":"maybe"}`))
	if got := wait(t, ch); got.Action != "deny" || got.Approved {
		t.Fatalf("bad action %+v", got)
	}
	ch = ask(t, d, context.Background(), bashIn)
	id = shown(t, rec)
	d.Respond(id, obj(t, `{"action":"deny_with_reason","reason":"   "}`))
	if got := jsonx.MarshalString(wait(t, ch).JSON()); got != `{"requestId":"`+id+`","approved":false,"reason":"rejected","action":"deny_with_reason"}` {
		t.Fatalf("blank reason %s", got)
	}
}

func TestDefaultsAndUndefined(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), `{"source":"ptc","title":"T","message":"M","type":null}`)
	id := shown(t, rec)
	if got := d.PendingText(); got != `[{"requestId":"`+id+`","source":"ptc","title":"T","message":"M","type":"warning"}]` {
		t.Fatalf("pending %s", got)
	}
	d.Respond(id, false)
	wait(t, ch)
}

func TestGrants(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), safeBashIn)
	d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
	if got := wait(t, ch); !got.Approved || got.Action != "allow_always" || got.Reason != "approved" {
		t.Fatalf("allow_always %+v", got)
	}
	n := len(rec.all())
	// Any bash command in the thread is allowed now, without a card.
	got := d.Request(context.Background(), InputFrom(obj(t, `{"source":"bash","title":"x","message":"y","threadId":"t1","metadata":{"command":"git push"}}`)))
	if !got.Approved || got.Action != "allow_always" || got.Reason != "approved" || len(rec.all()) != n {
		t.Fatalf("granted %+v events %v", got, rec.all())
	}
	// Not in another thread, nor for another source.
	for _, other := range []string{
		`{"source":"bash","title":"x","message":"y","threadId":"t2","metadata":{"command":"git push"}}`,
		`{"source":"ptc","title":"x","message":"y","threadId":"t1"}`,
	} {
		ch := ask(t, d, context.Background(), other)
		d.Respond(shown(t, rec), false)
		if got := wait(t, ch); got.Approved {
			t.Fatalf("%s granted", other)
		}
	}
	// ACP grants key on kind, then toolName; global without a thread.
	ch = ask(t, d, context.Background(), `{"source":"acp","title":"x","message":"y","metadata":{"kind":" ","toolName":"edit"}}`)
	d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
	wait(t, ch)
	if got := policyKeys(InputFrom(obj(t, `{"source":"acp","metadata":{"kind":" ","toolName":"edit"}}`))); strings.Join(got, ",") != "acp:thread:global:tool:edit,acp:thread:global:all" {
		t.Fatalf("acp keys %v", got)
	}
	if got := d.Request(context.Background(), InputFrom(obj(t, `{"source":"acp","title":"x","message":"y","metadata":{"toolName":"other"}}`))); got.Action != "allow_always" {
		t.Fatalf("acp grant %+v", got)
	}
	if got := policyKeys(InputFrom(obj(t, safeBashIn))); strings.Join(got, ",") != "bash:thread:t1:command:ls -la 2>&1,bash:thread:t1:all" {
		t.Fatalf("bash keys %v", got)
	}
	// A destructive command is never under the thread's grant: it asks, and
	// its own Always Allow covers that command only (Discord: flydreamu2).
	if got := policyKeys(InputFrom(obj(t, bashIn))); strings.Join(got, ",") != "bash:thread:t1:command:rm -rf x" {
		t.Fatalf("destructive keys %v", got)
	}
	ch = ask(t, d, context.Background(), bashIn)
	d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
	wait(t, ch)
	if got := d.Request(context.Background(), InputFrom(obj(t, bashIn))); got.Action != "allow_always" {
		t.Fatalf("exact destructive grant %+v", got)
	}
	other := `{"source":"bash","title":"x","message":"y","threadId":"t1","metadata":{"command":"git reset --hard HEAD~3"}}`
	ch = ask(t, d, context.Background(), other)
	d.Respond(shown(t, rec), false)
	if got := wait(t, ch); got.Approved {
		t.Fatal("git reset --hard went through on the thread's grant")
	}
}

func TestDestructiveBash(t *testing.T) {
	for c, want := range map[string]bool{
		"rm -rf build": true, "rm -r x": true, "rm -f a": true, "cd x && rm -fr \"$base\"": true, "rm --recursive d": true,
		"sudo rm a": true, "find . -name '*.o' -delete": true, "git reset --hard": true, "git clean -fd": true,
		"git push --force origin main": true, "git push -f": true, "git branch -D wip": true, "dd if=a of=/dev/disk2": true,
		"mkfs.ext4 /dev/sdb1": true, "python -c 'import shutil; shutil.rmtree(p)'": true, "npx rimraf dist": true,
		"rm a.txt": false, "ls -la 2>&1": false, "git status": false, "git push origin main": false, "git reset HEAD a": false,
		"find . -name x": false, "npm run perform -r": false, "git clean -n": false,
	} {
		if got := destructiveBash(c); got != want {
			t.Errorf("destructiveBash(%q) = %v", c, got)
		}
	}
}

// A thread's Always Allow outlives the server (a long task spans app
// restarts): a new Dispatcher on the same database still honors it, in
// that thread only. A threadless grant is not kept.
func TestGrantsSurviveRestart(t *testing.T) {
	ask_(t)
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE tool_approval_grants (policy_key TEXT PRIMARY KEY, thread_id TEXT NOT NULL, granted_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), safeBashIn)
	d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
	wait(t, ch)
	ch = ask(t, d, context.Background(), `{"source":"acp","title":"x","message":"y","metadata":{"toolName":"edit"}}`)
	d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
	wait(t, ch)
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM tool_approval_grants WHERE thread_id = 't1'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("kept %d rows for t1 (%v)", n, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM tool_approval_grants WHERE thread_id <> 't1'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("kept %d threadless rows (%v)", n, err)
	}

	restarted := &Dispatcher{DB: func() *sql.DB { return db }}
	rec2, _ := listen(restarted)
	n0 := len(rec2.all())
	got := restarted.Request(context.Background(), InputFrom(obj(t, `{"source":"bash","title":"x","message":"y","threadId":"t1","metadata":{"command":"ffmpeg -i a.mov b.mp4"}}`)))
	if !got.Approved || got.Action != "allow_always" || len(rec2.all()) != n0 {
		t.Fatalf("after restart %+v events %v", got, rec2.all())
	}
	for _, other := range []string{
		`{"source":"bash","title":"x","message":"y","threadId":"t2","metadata":{"command":"ls"}}`,
		`{"source":"acp","title":"x","message":"y","metadata":{"toolName":"edit"}}`,
	} {
		ch := ask(t, restarted, context.Background(), other)
		restarted.Respond(shown(t, rec2), false)
		if got := wait(t, ch); got.Approved {
			t.Fatalf("%s granted after restart", other)
		}
	}
	// A database without the table (an older Node made it) asks as before.
	bare := testDB(t)
	d3 := &Dispatcher{DB: func() *sql.DB { return bare }}
	rec3, _ := listen(d3)
	ch = ask(t, d3, context.Background(), bashIn)
	d3.Respond(shown(t, rec3), obj(t, `{"action":"allow_always"}`))
	if got := wait(t, ch); !got.Approved {
		t.Fatalf("no table %+v", got)
	}
}

// Revoke takes one thread's grants back, in memory and in the database, and
// leaves the others' (Discord: humorce).
func TestRevoke(t *testing.T) {
	ask_(t)
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE tool_approval_grants (policy_key TEXT PRIMARY KEY, thread_id TEXT NOT NULL, granted_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	in := func(thread string) string {
		return `{"source":"bash","title":"x","message":"y","threadId":"` + thread + `","metadata":{"command":"ls :thread:t9:"}}`
	}
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	rec, _ := listen(d)
	for _, id := range []string{"t2", "t1"} {
		ch := ask(t, d, context.Background(), in(id))
		d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
		wait(t, ch)
	}
	if got := strings.Join(d.GrantedThreads(), ","); got != "t1,t2" {
		t.Fatalf("granted %s", got)
	}
	if err := d.Revoke("t1"); err != nil {
		t.Fatal(err)
	}
	restarted := &Dispatcher{DB: d.DB}
	rec2, _ := listen(restarted)
	for name, x := range map[string]struct {
		d   *Dispatcher
		rec *recorder
	}{"now": {d, rec}, "after a restart": {restarted, rec2}} {
		if got := strings.Join(x.d.GrantedThreads(), ","); got != "t2" {
			t.Fatalf("%s: granted %s", name, got)
		}
		if got := x.d.Request(context.Background(), InputFrom(obj(t, in("t2")))); !got.Approved {
			t.Fatalf("%s: t2 lost its grant", name)
		}
		ch := ask(t, x.d, context.Background(), in("t1"))
		x.d.Respond(shown(t, x.rec), false)
		if got := wait(t, ch); got.Approved {
			t.Fatalf("%s: t1 still allowed", name)
		}
	}
	// No database, or one without the table: only memory to clear.
	for _, bare := range []*Dispatcher{{}, {DB: func() *sql.DB { return testDB(t) }}} {
		if err := bare.Revoke("t1"); err != nil || len(bare.GrantedThreads()) != 0 {
			t.Fatalf("bare: %v %v", err, bare.GrantedThreads())
		}
	}
}

// Parallel run_script calls raise one card each at once; Always Allow on
// one settles the others its grant covers, and only those.
func TestGrantSettlesWaitingSiblings(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	ptc := func(thread, call string) string {
		return `{"source":"ptc","title":"Allow run_script (programmatic tool calling)?","message":"code","threadId":"` + thread + `","metadata":{"toolCallId":"` + call + `"}}`
	}
	first := ask(t, d, context.Background(), ptc("p1", "call_a"))
	firstID := shown(t, rec)
	second := ask(t, d, context.Background(), ptc("p1", "call_b"))
	shown(t, rec)
	elsewhere := ask(t, d, context.Background(), ptc("p2", "call_c"))
	elsewhereID := shown(t, rec)
	d.Respond(firstID, obj(t, `{"action":"allow_always"}`))
	for _, ch := range []chan Decision{first, second} {
		if got := wait(t, ch); !got.Approved || got.Action != "allow_always" || got.Reason != "approved" {
			t.Fatalf("sibling %+v", got)
		}
	}
	if p := d.Pending(); len(p) != 1 || p[0].(*jsonx.Object).Val("requestId") != elsewhereID {
		t.Fatalf("pending %v", p)
	}
	d.Respond(elsewhereID, false)
	if got := wait(t, elsewhere); got.Approved {
		t.Fatalf("other thread granted %+v", got)
	}
	// Allow once settles only its own card.
	a := ask(t, d, context.Background(), ptc("p3", "call_d"))
	aID := shown(t, rec)
	b := ask(t, d, context.Background(), ptc("p3", "call_e"))
	bID := shown(t, rec)
	d.Respond(aID, obj(t, `{"action":"allow_once"}`))
	wait(t, a)
	if p := d.Pending(); len(p) != 1 {
		t.Fatalf("allow once settled %d", 1-len(p))
	}
	d.Respond(bID, false)
	wait(t, b)
}

// The turn's clocks leave out the time a card waits (WaitState); a card
// nobody can see (no window) is no wait.
func TestWaitState(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	d.Request(context.Background(), InputFrom(obj(t, bashIn)))
	if w, total := d.WaitState("t1"); w || total != 0 {
		t.Fatalf("no window counted: %v %v", w, total)
	}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), bashIn)
	id := shown(t, rec)
	time.Sleep(30 * time.Millisecond)
	if w, total := d.WaitState("t1"); !w || total < 30*time.Millisecond {
		t.Fatalf("open card: %v %v", w, total)
	}
	if w, _ := d.WaitState("t2"); w {
		t.Fatal("t2 waits")
	}
	d.Respond(id, true)
	wait(t, ch)
	if w, total := d.WaitState("t1"); w || total < 30*time.Millisecond {
		t.Fatalf("answered: %v %v", w, total)
	}
}

func TestTimeoutAbortNoWindow(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	// Nobody listening: denied at once.
	if got := d.Request(context.Background(), InputFrom(obj(t, bashIn))); got.Reason != "no-window" || got.Action != "deny" || got.Approved {
		t.Fatalf("no window %+v", got)
	}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), `{"source":"bash","title":"x","message":"y","timeoutMs":30}`)
	shown(t, rec)
	if got := wait(t, ch); got.Reason != "timeout" || got.Action != "deny" {
		t.Fatalf("timeout %+v", got)
	}
	for v, want := range map[string]time.Duration{`5`: 5 * time.Millisecond, `500000`: maxTimeout, `0`: defaultTimeout, `-1`: defaultTimeout, `"5"`: defaultTimeout, `null`: defaultTimeout} {
		if got := timeoutOf(obj(t, `{"t":`+v+`}`).Val("t")); got != want {
			t.Errorf("timeout %s = %v, want %v", v, got, want)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch = ask(t, d, ctx, bashIn)
	other := ask(t, d, context.Background(), bashIn)
	id := shown(t, rec)
	id2 := shown(t, rec)
	cancel()
	got := wait(t, ch)
	if got.Reason != "aborted" || got.Action != "deny" || got.Approved {
		t.Fatalf("abort %+v", got)
	}
	left := id2
	if got.RequestID == id2 {
		left = id
	}
	if p := d.Pending(); len(p) != 1 {
		t.Fatalf("pending after abort %v", p)
	}
	d.Respond(left, true)
	if got := wait(t, other); !got.Approved {
		t.Fatalf("the other one %+v", got)
	}
	// Already aborted: no card.
	n := len(rec.all())
	in := InputFrom(obj(t, bashIn))
	in.Aborted = true
	if got := d.Request(context.Background(), in); got.Reason != "aborted" || len(rec.all()) != n {
		t.Fatalf("pre-aborted %+v", got)
	}
}

func TestHeadlessPolicy(t *testing.T) {
	d := &Dispatcher{}
	listen(d)
	for policy, want := range map[string]string{"": `"approved":true,"reason":"approved","action":"allow_once"`, "auto": `"approved":true,"reason":"approved","action":"allow_once"`,
		"deny": `"approved":false,"reason":"rejected","action":"deny"`, "allow": `"approved":true,"reason":"approved","action":"allow_once"`} {
		t.Setenv("ALMA_TOOL_APPROVAL", policy)
		if got := jsonx.MarshalString(d.Request(context.Background(), InputFrom(obj(t, bashIn))).JSON()); !strings.HasSuffix(got, ","+want+"}") {
			t.Errorf("policy %q: %s", policy, got)
		}
	}
}

func testDB(t *testing.T) *sql.DB {
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT, updated_at TEXT)`,
		`CREATE TABLE channel_mappings (thread_id TEXT, platform TEXT, external_chat_id TEXT, external_user_id TEXT, is_active INTEGER, attached INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, tools TEXT, skill_ids TEXT, metadata TEXT)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestSkips(t *testing.T) {
	ask_(t)
	db := testDB(t)
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	rec, _ := listen(d)
	exec := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO channel_mappings (thread_id, platform, external_chat_id, external_user_id, is_active) VALUES ('tg','telegram','c','u',1), ('old','discord','c','u',0), ('act','slack','c','u',1), ('act','discord','c','u',0), ('wx','weixin','c','u',1)`)
	exec(`INSERT INTO chat_threads VALUES ('cron','x',NULL,NULL,'{"isCron":1}'), ('titled','⏰ Cron: daily',NULL,NULL,NULL), ('bad','⏰ Cron: daily','{',NULL,NULL), ('plain','hi',NULL,NULL,'{}')`)
	skipped := func(s string) bool {
		ch := ask(t, d, context.Background(), s)
		select {
		case got := <-ch:
			return got.Approved && got.Action == "allow_once"
		case id := <-rec.shown:
			d.Respond(id, false)
			wait(t, ch)
			return false
		}
	}
	for s, want := range map[string]bool{
		`{"source":"bash","threadId":"tg"}`:                             true,
		`{"source":"bash","threadId":"wx"}`:                             true, // Discord: fan
		`{"source":"bash","metadata":{"source":"weixin"}}`:              true,
		`{"source":"bash","threadId":"old"}`:                            true,
		`{"source":"bash","threadId":"act"}`:                            false, // the active mapping decides
		`{"source":"bash","threadId":"cron"}`:                           true,
		`{"source":"bash","threadId":"titled"}`:                         true,
		`{"source":"bash","threadId":"bad"}`:                            false, // drizzle throws on the tools column
		`{"source":"bash","threadId":"plain"}`:                          false,
		`{"source":"bash","metadata":{"isSubagent":true}}`:              true,
		`{"source":"bash","metadata":{"isSubagent":1}}`:                 false,
		`{"source":"bash","metadata":{"source":" Telegram-bot "}}`:      true,
		`{"source":"bash","metadata":{"source":"ROUTED"}}`:              true,
		`{"source":"bash","metadata":{"source":"DİSCORD"}}`:             false, // JS lower-cases İ to i + U+0307
		`{"source":"bash","metadata":{"source":"heartbeat"}}`:           true,
		`{"source":"bash","metadata":{"source":"chat"}}`:                false,
		`{"source":"bash","threadId":"","metadata":{"source":"slack"}}`: false,
	} {
		if got := skipped(s); got != want {
			t.Errorf("%s skipped=%v, want %v", s, got, want)
		}
	}
	exec(`INSERT INTO app_settings VALUES ('default','{"security":{"autoApproveToolRequests":true}}','','')`)
	if !skipped(`{"source":"bash","threadId":"plain"}`) {
		t.Error("autoApproveToolRequests did not skip")
	}
	exec(`UPDATE app_settings SET settings_data = '{"security":{"autoApproveToolRequests":"true"}}'`)
	if skipped(`{"source":"bash","threadId":"plain"}`) {
		t.Error(`autoApproveToolRequests "true" skipped`)
	}
}

func TestHandleRaw(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	for body, want := range map[string]string{
		``:                                `400 {"error":"Invalid approval response"}`,
		`{`:                               `400 {"error":"Invalid JSON"}`,
		`[1]`:                             `400 {"error":"Invalid approval response"}`,
		`{"requestId":1,"response":{}}`:   `400 {"error":"Invalid approval response"}`,
		`{"requestId":"x","response":[]}`: `400 {"error":"Invalid approval response"}`,
		`{"requestId":"x","response":{"action":"nope"}}`:                `400 {"error":"Invalid approval action"}`,
		`{"requestId":"x","response":{"action":"deny","reason":null}}`:  `400 {"error":"Invalid approval action"}`,
		`{"requestId":"x","response":{"action":"deny","reason":"why"}}`: `409 {"ok":false}`,
	} {
		var b []byte
		if body != "" {
			b = []byte(body)
		}
		st, text := d.HandleRaw("POST", b)
		if got := jsonx.ToString(float64(st)) + " " + text; got != want {
			t.Errorf("%s: %s, want %s", body, got, want)
		}
	}
	if st, text := d.HandleRaw("PUT", nil); st != 405 || text != `{"error":"Method not allowed"}` {
		t.Errorf("PUT %d %s", st, text)
	}
	ch := ask(t, d, context.Background(), bashIn)
	id := shown(t, rec)
	if st, text := d.HandleRaw("GET", nil); st != 200 || !strings.HasPrefix(text, `[{"requestId":"`+id+`"`) {
		t.Errorf("GET %d %s", st, text)
	}
	if st, text := d.HandleRaw("POST", []byte(`{"requestId":"`+id+`","response":{"action":"deny_with_reason","reason":" no "}}`)); st != 200 || text != `{"ok":true}` {
		t.Errorf("answer %d %s", st, text)
	}
	if got := wait(t, ch); got.DenyReason == nil || *got.DenyReason != "no" {
		t.Errorf("decision %+v", got)
	}
}

func TestServeNode(t *testing.T) {
	ask_(t)
	keepAlive = 20 * time.Millisecond
	defer func() { keepAlive = 25 * time.Second }()
	d := &Dispatcher{}
	rec, _ := listen(d)
	srv := httptest.NewServer(http.HandlerFunc(d.ServeNode))
	defer srv.Close()

	type res struct {
		body string
		err  error
	}
	post := func(ctx context.Context, body string) chan res {
		ch := make(chan res, 1)
		go func() {
			req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL, strings.NewReader(body))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				ch <- res{err: err}
				return
			}
			defer resp.Body.Close()
			var buf bytes.Buffer
			_, err = bufio.NewReader(resp.Body).WriteTo(&buf)
			ch <- res{buf.String(), err}
		}()
		return ch
	}
	ch := post(context.Background(), `{"op":"request","input":`+bashIn+`}`)
	id := shown(t, rec)
	time.Sleep(60 * time.Millisecond) // a few keepalive spaces
	d.Respond(id, obj(t, `{"action":"deny_with_reason","reason":"x"}`))
	r := <-ch
	if r.err != nil || !strings.HasPrefix(r.body, " ") || strings.TrimLeft(r.body, " ") != `{"value":{"requestId":"`+id+`","approved":false,"reason":"rejected","action":"deny_with_reason","denyReason":"x"}}` {
		t.Fatalf("node answer %q %v", r.body, r.err)
	}

	r = <-post(context.Background(), `{"op":"request","aborted":true,"input":`+bashIn+`}`)
	if !strings.Contains(r.body, `"approved":false,"reason":"aborted","action":"deny"}}`) {
		t.Fatalf("pre-aborted %q", r.body)
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch = post(ctx, `{"op":"request","input":`+bashIn+`}`)
	id = shown(t, rec)
	cancel()
	<-ch
	want := `{"type":"resolved","decision":{"requestId":"` + id + `","approved":false,"reason":"aborted","action":"deny"}}`
	deadline := time.Now().Add(5 * time.Second)
	ev := rec.all()
	for ev[len(ev)-1] != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		ev = rec.all()
	}
	if len(d.Pending()) != 0 || ev[len(ev)-1] != want {
		t.Fatalf("abort over the bridge: pending %v events %v", d.Pending(), ev)
	}

	// peek is approvalWithoutAsking: null and no card while someone would
	// be asked; the grant once an Always Allow is on record.
	before := len(rec.all())
	if r := <-post(context.Background(), `{"op":"peek","input":`+bashIn+`}`); r.body != `{"value":null}` || len(rec.all()) != before || len(d.Pending()) != 0 {
		t.Fatalf("peek, nothing granted %q", r.body)
	}
	ch = post(context.Background(), `{"op":"request","input":`+bashIn+`}`)
	d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
	<-ch
	before = len(rec.all())
	if r := <-post(context.Background(), `{"op":"peek","input":`+bashIn+`}`); !strings.Contains(r.body, `"approved":true,"reason":"approved","action":"allow_always"}}`) || len(rec.all()) != before {
		t.Fatalf("peek, granted %q", r.body)
	}

	// waiting: whether a card of the thread is open now.
	if r := <-post(context.Background(), `{"op":"waiting","threadId":"t1"}`); r.body != `{"value":false}` {
		t.Fatalf("waiting, none open %q", r.body)
	}
	ch = post(context.Background(), `{"op":"request","input":`+strings.Replace(bashIn, `"t1"`, `"t9"`, 1)+`}`)
	id = shown(t, rec)
	if r := <-post(context.Background(), `{"op":"waiting","threadId":"t9"}`); r.body != `{"value":true}` {
		t.Fatalf("waiting, open %q", r.body)
	}
	if r := <-post(context.Background(), `{"op":"waiting","threadId":"t1"}`); r.body != `{"value":false}` {
		t.Fatalf("waiting, another thread %q", r.body)
	}
	d.Respond(id, false)
	<-ch
	// An AskUserQuestion card of the thread counts too.
	d.OtherWaits = func(threadID string) bool { return threadID == "q1" }
	if r := <-post(context.Background(), `{"op":"waiting","threadId":"q1"}`); r.body != `{"value":true}` {
		t.Fatalf("waiting, question open %q", r.body)
	}
	d.OtherWaits = nil

	if r := <-post(context.Background(), `{"op":"nope"}`); !strings.Contains(r.body, "unknown op") {
		t.Fatalf("unknown op %q", r.body)
	}
}

func TestEnabled(t *testing.T) {
	t.Setenv("ALMA_NODE_TOOL_APPROVAL", "")
	if !Enabled(true) || Enabled(false) {
		t.Fatal("enabled")
	}
	t.Setenv("ALMA_NODE_TOOL_APPROVAL", "1")
	if Enabled(true) {
		t.Fatal("kill switch")
	}
}

// A headless server's only screen is a paired phone: with no window or app
// listening, the card waits for it (and is pushed to it) instead of being
// denied at once; the phone answers over the handoff route later
// (Discord: dalek).
func TestNoWindowWaitsForPairedPhone(t *testing.T) {
	ask_(t)
	pushed := make(chan *jsonx.Object, 1)
	d := &Dispatcher{Phones: func() bool { return true }, Notify: func(r *jsonx.Object) { pushed <- r }}
	ch := ask(t, d, context.Background(), bashIn)
	var req *jsonx.Object
	select {
	case req = <-pushed:
	case <-time.After(5 * time.Second):
		t.Fatal("not pushed")
	}
	if req.Val("threadId") != "t1" || req.Val("title") != "Allow Bash Command?" {
		t.Fatalf("pushed %s", jsonx.MarshalString(req))
	}
	select {
	case got := <-ch:
		t.Fatalf("decided without the phone: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
	if p := d.Pending(); len(p) != 1 {
		t.Fatalf("pending %v", p)
	}
	id, _ := req.Val("requestId").(string)
	if !d.Respond(id, true) {
		t.Fatal("respond")
	}
	if got := wait(t, ch); !got.Approved || got.Action != "allow_once" {
		t.Fatalf("answer %+v", got)
	}
	// No phone either: denied at once, as before.
	d.Phones = func() bool { return false }
	if got := d.Request(context.Background(), InputFrom(obj(t, bashIn))); got.Reason != "no-window" {
		t.Fatalf("no phone %+v", got)
	}
}

// A trusted project (security.trustedWorkspaceIds) and its worktrees run
// without asking; other projects, project-less chats and a malformed list
// still ask (X: @fukui_wuzhi).
func TestTrustedWorkspaceSkips(t *testing.T) {
	ask_(t)
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT, updated_at TEXT)`,
		`CREATE TABLE channel_mappings (thread_id TEXT, platform TEXT, external_chat_id TEXT, external_user_id TEXT, is_active INTEGER, attached INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, tools TEXT, skill_ids TEXT, metadata TEXT, workspace_id TEXT)`,
		`CREATE TABLE workspaces (id TEXT PRIMARY KEY, parent_workspace_id TEXT)`,
		`INSERT INTO workspaces VALUES ('proj',NULL), ('wt','proj'), ('other',NULL)`,
		`INSERT INTO chat_threads VALUES ('in','a',NULL,NULL,NULL,'proj'), ('wtc','b',NULL,NULL,NULL,'wt'), ('else','c',NULL,NULL,NULL,'other'), ('none','d',NULL,NULL,NULL,NULL)`,
		`INSERT INTO app_settings VALUES ('default','{"security":{"trustedWorkspaceIds":["proj"]}}','','')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	skipped := func(tid string) bool {
		_, ok := d.Decide(InputFrom(obj(t, `{"source":"bash","threadId":"`+tid+`"}`)))
		return ok
	}
	for tid, want := range map[string]bool{"in": true, "wtc": true, "else": false, "none": false} {
		if got := skipped(tid); got != want {
			t.Errorf("%s skipped=%v, want %v", tid, got, want)
		}
	}
	if _, err := db.Exec(`UPDATE app_settings SET settings_data = '{"security":{"trustedWorkspaceIds":"proj"}}'`); err != nil {
		t.Fatal(err)
	}
	if skipped("in") {
		t.Error("a string trustedWorkspaceIds skipped")
	}
}

// Auto-approve turned on while cards wait: they are approved too, not left
// asking (Discord: Miracle-).
func TestApproveWaiting(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	ptc := ask(t, d, context.Background(), `{"source":"ptc","title":"Allow run_script (programmatic tool calling)?","message":"x","threadId":"t1"}`)
	shown(t, rec)
	bash := ask(t, d, context.Background(), bashIn)
	shown(t, rec)
	if n := d.ApproveWaiting(); n != 2 {
		t.Fatalf("approved %d, want 2", n)
	}
	for _, ch := range []chan Decision{ptc, bash} {
		if dec := wait(t, ch); !dec.Approved || dec.Action != "allow_once" {
			t.Fatalf("decision %+v", dec)
		}
	}
	if n := d.ApproveWaiting(); n != 0 || d.PendingText() != "[]" {
		t.Fatalf("still waiting: %d %s", n, d.PendingText())
	}
	if !AutoApproveOn(obj(t, `{"security":{"autoApproveToolRequests":true}}`)) ||
		AutoApproveOn(obj(t, `{"security":{"autoApproveToolRequests":"true"}}`)) || AutoApproveOn(nil) {
		t.Fatal("AutoApproveOn")
	}
}

// A bot room member asks from its hidden lane: the card is its room's, the
// grant and the waiting clock stay the lane's.
func TestShownThread(t *testing.T) {
	ask_(t)
	d := &Dispatcher{ShownThread: func(id string) string { return strings.Replace(id, "lane1", "room1", 1) }}
	rec, _ := listen(d)
	in := strings.Replace(safeBashIn, `"t1"`, `"lane1"`, 1)
	ch := ask(t, d, context.Background(), in)
	id := shown(t, rec)
	if p := jsonx.MarshalString(d.Pending()); !strings.Contains(p, `"threadId":"room1"`) || strings.Contains(p, "lane1") {
		t.Fatalf("card %s", p)
	}
	if ev := rec.all()[0]; strings.Contains(ev, "lane1") {
		t.Fatalf("event %s", ev)
	}
	if waiting, _ := d.WaitState("lane1"); !waiting {
		t.Fatal("the lane's turn clock runs while its card waits")
	}
	d.Respond(id, obj(t, `{"action":"allow_always"}`))
	wait(t, ch)
	if got := d.Request(context.Background(), InputFrom(obj(t, in))); got.Action != "allow_always" {
		t.Fatalf("the lane asks again: %+v", got)
	}
	ch = ask(t, d, context.Background(), strings.Replace(safeBashIn, `"t1"`, `"room1"`, 1))
	d.Respond(shown(t, rec), false)
	if got := wait(t, ch); got.Approved {
		t.Fatal("the lane's grant covers the room")
	}
}

func readApprovalEvent(t *testing.T, ctx context.Context, ws *websocket.Conn) *jsonx.Object {
	t.Helper()
	_, b, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		t.Fatalf("frame %q: %v", b, err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("frame not an object: %s", b)
	}
	return o
}

func approvalEventID(o *jsonx.Object) string {
	if o.Val("type") == "show" {
		req, _ := jsonx.AsObject(o.Val("request"))
		return jsonx.ToString(req.Val("requestId"))
	}
	dec, _ := jsonx.AsObject(o.Val("decision"))
	return jsonx.ToString(dec.Val("requestId"))
}

// A client that (re)connects after missing a show frame (a phone's LAN
// direct reset) receives the cards still pending, oldest first, then the
// live events: a resolved request is not replayed.
func TestStreamReplaysPendingOnConnect(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	c1 := ask(t, d, context.Background(), bashIn)
	id1 := shown(t, rec)
	c2 := ask(t, d, context.Background(), safeBashIn)
	id2 := shown(t, rec)

	srv := httptest.NewServer(http.HandlerFunc(d.ServeWS))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.CloseNow()

	if o := readApprovalEvent(t, ctx, ws); o.Val("type") != "show" || approvalEventID(o) != id1 {
		t.Fatalf("first frame %s, want show %s", jsonx.MarshalString(o), id1)
	}
	if o := readApprovalEvent(t, ctx, ws); o.Val("type") != "show" || approvalEventID(o) != id2 {
		t.Fatalf("second frame %s, want show %s", jsonx.MarshalString(o), id2)
	}

	// Resolving while connected still reaches the stream as a resolved frame.
	if !d.Respond(id2, true) {
		t.Fatal("respond refused")
	}
	wait(t, c2)
	if o := readApprovalEvent(t, ctx, ws); o.Val("type") != "resolved" || approvalEventID(o) != id2 {
		t.Fatalf("frame %s, want resolved %s", jsonx.MarshalString(o), id2)
	}

	// A request raised while connected shows up on the same stream.
	c3 := ask(t, d, context.Background(), bashIn)
	id3 := shown(t, rec)
	if o := readApprovalEvent(t, ctx, ws); o.Val("type") != "show" || approvalEventID(o) != id3 {
		t.Fatalf("frame %s, want show %s", jsonx.MarshalString(o), id3)
	}

	// A later connection gets only what is still pending: id1 and id3, not id2.
	ws2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	defer ws2.CloseNow()
	if o := readApprovalEvent(t, ctx, ws2); o.Val("type") != "show" || approvalEventID(o) != id1 {
		t.Fatalf("reconnect first frame %s, want show %s", jsonx.MarshalString(o), id1)
	}
	if o := readApprovalEvent(t, ctx, ws2); o.Val("type") != "show" || approvalEventID(o) != id3 {
		t.Fatalf("reconnect second frame %s, want show %s", jsonx.MarshalString(o), id3)
	}
	// The next frame on the new connection is a live event, not id2 replayed.
	if !d.Respond(id1, true) {
		t.Fatal("respond refused")
	}
	wait(t, c1)
	if o := readApprovalEvent(t, ctx, ws2); o.Val("type") != "resolved" || approvalEventID(o) != id1 {
		t.Fatalf("reconnect third frame %s, want resolved %s", jsonx.MarshalString(o), id1)
	}
	if !d.Respond(id3, true) {
		t.Fatal("respond refused")
	}
	wait(t, c3)
}
