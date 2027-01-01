package toolapproval

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"testing"
)

func modeIn(source, thread, meta string) string {
	return `{"source":"` + source + `","title":"x","message":"y","threadId":"` + thread + `","metadata":` + meta + `}`
}

// A chat's permission mode (X: @LockUrLep): auto runs its tools and still
// asks before a command that can destroy work, bypass asks for nothing, and
// both are this chat's alone and outlive the server.
func TestSetMode(t *testing.T) {
	ask_(t)
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE tool_approval_grants (policy_key TEXT PRIMARY KEY, thread_id TEXT NOT NULL, granted_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	free := func(d *Dispatcher, thread, source, meta string) bool {
		got, ok := d.Decide(InputFrom(obj(t, modeIn(source, thread, meta))))
		return ok && got.Approved
	}
	const (
		safe  = `{"command":"npm test"}`
		harsh = `{"command":"rm -rf build"}`
	)
	want := func(when string, d *Dispatcher, thread string, plain, destructive bool) {
		t.Helper()
		if got := free(d, thread, "bash", safe); got != plain {
			t.Fatalf("%s: npm test runs without asking = %v", when, got)
		}
		if got := free(d, thread, "ptc", `{}`); got != plain {
			t.Fatalf("%s: a script runs without asking = %v", when, got)
		}
		if got := free(d, thread, "acp", `{"toolName":"Edit"}`); got != plain {
			t.Fatalf("%s: an agent's edit runs without asking = %v", when, got)
		}
		if got := free(d, thread, "bash", harsh); got != destructive {
			t.Fatalf("%s: rm -rf runs without asking = %v", when, got)
		}
	}
	set := func(thread, mode string) {
		t.Helper()
		if err := d.SetMode(thread, mode); err != nil {
			t.Fatal(err)
		}
	}
	want("at first", d, "t1", false, false)
	set("t1", ModeAuto)
	want("auto", d, "t1", true, false)
	want("another chat", d, "t2", false, false)
	set("t1", ModeBypass)
	want("full access", d, "t1", true, true)
	want("another chat", d, "t2", false, false)
	restarted := &Dispatcher{DB: d.DB}
	want("full access after a restart", restarted, "t1", true, true)
	if got := restarted.Modes(); len(got) != 1 || got["t1"] != ModeBypass {
		t.Fatalf("modes after a restart %v", got)
	}
	set("t1", ModeAuto)
	want("back to auto", d, "t1", true, false)
	if got := d.Modes(); got["t1"] != ModeAuto {
		t.Fatalf("modes %v", got)
	}
	set("t1", ModeAsk)
	want("back to asking", d, "t1", false, false)
	want("asking after a restart", &Dispatcher{DB: d.DB}, "t1", false, false)
	if got := d.Modes(); len(got) != 1 || got["t1"] != ModeAsk || len(d.GrantedThreads()) != 0 {
		t.Fatalf("modes %v, granted %v", got, d.GrantedThreads())
	}
	if d.SetMode("t1", "yolo") == nil || d.SetMode("", ModeAuto) == nil {
		t.Fatal("a wrong mode or no chat was taken")
	}
}

// Switching answers the chat's cards that the new mode would not have
// raised, and leaves the others and the other chats' waiting.
func TestSetModeAnswersWaiting(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	next := func(in string) (chan Decision, string) {
		ch := ask(t, d, context.Background(), in)
		return ch, shown(t, rec)
	}
	safe, _ := next(modeIn("bash", "t1", `{"command":"npm test"}`))
	harsh, _ := next(modeIn("bash", "t1", `{"command":"rm -rf build"}`))
	other, otherID := next(modeIn("bash", "t2", `{"command":"npm test"}`))
	if err := d.SetMode("t1", ModeAuto); err != nil {
		t.Fatal(err)
	}
	if got := wait(t, safe); !got.Approved || got.Action != "allow_once" {
		t.Fatalf("npm test under auto: %+v", got)
	}
	if n := len(d.Pending()); n != 2 {
		t.Fatalf("%d cards wait under auto, want rm -rf and the other chat's", n)
	}
	if err := d.SetMode("t1", ModeBypass); err != nil {
		t.Fatal(err)
	}
	if got := wait(t, harsh); !got.Approved {
		t.Fatalf("rm -rf under full access: %+v", got)
	}
	d.Respond(otherID, false)
	if got := wait(t, other); got.Approved {
		t.Fatalf("the other chat: %+v", got)
	}
}

// One command allowed for good is no mode: the chat still asks for others.
func TestModeOfOneCommand(t *testing.T) {
	ask_(t)
	d := &Dispatcher{}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), modeIn("bash", "t1", `{"command":"rm -rf x:all"}`))
	d.Respond(shown(t, rec), obj(t, `{"action":"allow_always"}`))
	wait(t, ch)
	if got := d.Modes(); len(got) != 0 {
		t.Fatalf("modes %v", got)
	}
}

// A bot room's mode is its members': each works in a hidden thread of its
// own, and its card is shown in the room.
func TestModeOfRoom(t *testing.T) {
	ask_(t)
	d := &Dispatcher{ShownThread: func(id string) string {
		if id == "lane" {
			return "room"
		}
		return id
	}}
	rec, _ := listen(d)
	ch := ask(t, d, context.Background(), modeIn("bash", "lane", `{"command":"npm test"}`))
	shown(t, rec)
	if err := d.SetMode("room", ModeAuto); err != nil {
		t.Fatal(err)
	}
	if got := wait(t, ch); !got.Approved {
		t.Fatalf("the waiting card %+v", got)
	}
	decide := func(cmd string) bool {
		_, ok := d.Decide(InputFrom(obj(t, modeIn("bash", "lane", `{"command":"`+cmd+`"}`))))
		return ok
	}
	if !decide("go build") || decide("rm -rf out") {
		t.Fatal("auto in the room: a plain command must run and rm -rf ask")
	}
	d.SetMode("room", ModeBypass)
	if !decide("rm -rf out") {
		t.Fatal("full access in the room does not reach its member")
	}
	d.SetMode("room", ModeAsk)
	if decide("go build") {
		t.Fatal("the room asks again, its member does not")
	}
}

func TestAsks(t *testing.T) {
	ask_(t)
	db := testDB(t)
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	if !d.Asks("") || !d.Asks("t1") || d.AutoApprove() {
		t.Fatal("a plain chat does not ask")
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', '{"security":{"autoApproveToolRequests":true}}')`); err != nil {
		t.Fatal(err)
	}
	if d.Asks("") || !d.AutoApprove() {
		t.Fatal("everything is approved, and the clients are not told why")
	}
	t.Setenv("ALMA_TOOL_APPROVAL", "auto")
	if d.Asks("") || d.Asks("t1") || d.AutoApprove() {
		t.Fatal("a headless server that approves by itself asks")
	}
}

// The default permission mode (X: @LockUrLep) is that of every chat nobody
// chose one for, a chat with one tool allowed for good included; a chat's own
// choice, "ask" too, holds under any default.
func TestDefaultMode(t *testing.T) {
	ask_(t)
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE tool_approval_grants (policy_key TEXT PRIMARY KEY, thread_id TEXT NOT NULL, granted_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	setDefault := func(mode string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, `{"security":{"defaultToolMode":"`+mode+`"}}`); err != nil {
			t.Fatal(err)
		}
	}
	open := func() *sql.DB { return db }
	d := &Dispatcher{DB: open, ShownThread: func(id string) string {
		if id == "lane" {
			return "asks"
		}
		return id
	}}
	for id, mode := range map[string]string{"asks": ModeAsk, "auto": ModeAuto, "full": ModeBypass} {
		if err := d.SetMode(id, mode); err != nil {
			t.Fatal(err)
		}
	}
	d.persistGrants("once", []string{"ptc:thread:once:all"})
	// What runs unasked in each chat: a plain command, one that can destroy work.
	free := func(d *Dispatcher, thread, cmd string) bool {
		_, ok := d.Decide(InputFrom(obj(t, modeIn("bash", thread, `{"command":"`+cmd+`"}`))))
		return ok
	}
	check := func(when string, want map[string][2]bool, modes map[string]string) {
		t.Helper()
		for _, d := range []*Dispatcher{d, {DB: open, ShownThread: d.ShownThread}} { // and after a restart
			for id, w := range want {
				if got := [2]bool{free(d, id, "npm test"), free(d, id, "rm -rf build")}; got != w {
					t.Errorf("%s: %s runs %v, want %v", when, id, got, w)
				}
			}
			if got := d.Modes(); !maps.Equal(got, modes) {
				t.Errorf("%s: modes %v, want %v", when, got, modes)
			}
		}
	}
	own := map[string][2]bool{"asks": {}, "lane": {}, "auto": {true, false}, "full": {true, true}}
	with := func(plain [2]bool) map[string][2]bool {
		out := maps.Clone(own)
		out["new"], out["once"] = plain, plain
		return out
	}
	modes := map[string]string{"asks": ModeAsk, "auto": ModeAuto, "full": ModeBypass, "once": ModeAuto}
	check("ask", with([2]bool{}), modes)
	setDefault("auto")
	check("auto", with([2]bool{true, false}), modes)
	setDefault("bypass")
	modes["once"] = ModeBypass
	check("bypass", with([2]bool{true, true}), modes)
	if d.DefaultMode() != ModeBypass {
		t.Fatal("DefaultMode")
	}
	setDefault("yolo")
	modes["once"] = ModeAuto
	check("a value it does not know", with([2]bool{}), modes)
	if got := d.GrantedThreads(); !slices.Equal(got, []string{"auto", "full", "once"}) {
		t.Fatalf("granted %v", got)
	}
}

// Changing the default answers the waiting cards it would not have raised,
// except in a chat with a choice of its own, and tells the clients.
func TestDefaultModeAnswersWaiting(t *testing.T) {
	ask_(t)
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE tool_approval_grants (policy_key TEXT PRIMARY KEY, thread_id TEXT NOT NULL, granted_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	rec, _ := listen(d)
	next := func(in string) (chan Decision, string) {
		ch := ask(t, d, context.Background(), in)
		return ch, shown(t, rec)
	}
	if err := d.SetMode("mine", ModeAsk); err != nil {
		t.Fatal(err)
	}
	safe, _ := next(modeIn("bash", "t1", `{"command":"npm test"}`))
	harsh, harshID := next(modeIn("bash", "t1", `{"command":"rm -rf build"}`))
	mine, mineID := next(modeIn("bash", "mine", `{"command":"npm test"}`))
	if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', '{"security":{"defaultToolMode":"auto"}}')`); err != nil {
		t.Fatal(err)
	}
	d.DefaultModeSet()
	if got := wait(t, safe); !got.Approved || got.Action != "allow_once" {
		t.Fatalf("npm test under auto: %+v", got)
	}
	if n := len(d.Pending()); n != 2 {
		t.Fatalf("%d cards wait, want rm -rf and the chat set to ask", n)
	}
	d.Respond(harshID, false)
	d.Respond(mineID, false)
	wait(t, harsh)
	wait(t, mine)
}

// A request of no chat follows the default too: with full access it runs, and
// one that waits is answered when full access is picked.
func TestDefaultModeWithoutAChat(t *testing.T) {
	ask_(t)
	db := testDB(t)
	if _, err := db.Exec(`CREATE TABLE tool_approval_grants (policy_key TEXT PRIMARY KEY, thread_id TEXT NOT NULL, granted_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	d := &Dispatcher{DB: func() *sql.DB { return db }}
	rec, _ := listen(d)
	const in = `{"source":"acp","toolName":"Write","input":{"path":"a.txt"}}`
	set := func(mode string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, `{"security":{"defaultToolMode":"`+mode+`"}}`); err != nil {
			t.Fatal(err)
		}
		d.DefaultModeSet()
	}
	waiting := ask(t, d, context.Background(), in)
	shown(t, rec)
	set(ModeAuto)
	if n := len(d.Pending()); n != 1 {
		t.Fatalf("%d cards wait under auto, want 1", n)
	}
	set(ModeBypass)
	if got := wait(t, waiting); !got.Approved {
		t.Fatalf("waiting when full access was picked: %+v", got)
	}
	if got := wait(t, ask(t, d, context.Background(), in)); !got.Approved || len(d.Pending()) != 0 {
		t.Fatalf("asked for with full access: %+v", got)
	}
}
