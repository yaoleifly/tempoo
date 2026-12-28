package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/startup"
)

const g51Interrupted = `{"id":"a","role":"assistant","parts":[{"type":"text","text":"working"},{"type":"tool-Bash","toolCallId":"c1","state":"input-available","input":{"command":"ls"}}]}`

func g51Seed(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	iso := func(d time.Duration) string { return now.Add(-d).UTC().Format("2006-01-02T15:04:05.000Z") }
	th := func(id, title string, model any, updated string, fav int, app any) {
		if _, err := db.Exec(`INSERT INTO chat_threads (id, title, model, created_at, updated_at, is_favorited, prompt_app_id) VALUES (?, ?, ?, 'x', ?, ?, ?)`,
			id, title, model, updated, fav, app); err != nil {
			t.Fatal(err)
		}
	}
	msg := func(tid, id, raw string, at time.Duration) {
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, created_at, updated_at) VALUES (?, ?, ?, ?, 'x', 'x')`,
			id, tid, raw, iso(at)); err != nil {
			t.Fatal(err)
		}
	}
	// Reset by the startup steps (updated_at now; an hour old before).
	th("r1", "", "p:m", iso(0), 0, nil)
	msg("r1", "r1u", `{"id":"u","role":"user","parts":[{"type":"text","text":"go"}]}`, time.Hour)
	th("r2", "Old reset", nil, iso(0), 0, nil) // three hours old before the reset
	msg("r2", "r2u", `{"id":"u","role":"user","parts":[]}`, 3*time.Hour)
	// Not generating: an interrupted tool call within 30 minutes.
	th("i1", "Tool", nil, iso(10*time.Minute), 1, nil)
	msg("i1", "i1u", `{"id":"u","role":"user","parts":[]}`, 11*time.Minute)
	msg("i1", "i1a", g51Interrupted, 10*time.Minute)
	th("i2", "Done", nil, iso(10*time.Minute), 0, nil)
	msg("i2", "i2a", `{"id":"a","role":"assistant","parts":[{"type":"tool-Bash","state":"output-available"}]}`, 10*time.Minute)
	th("i3", "Stale", nil, iso(40*time.Minute), 0, nil)
	msg("i3", "i3a", g51Interrupted, 40*time.Minute)
	th("i4", "Restart marker", nil, iso(5*time.Minute), 0, nil)
	msg("i4", "i4a", `{"role":"assistant","parts":[{"type":"dynamic-tool","state":"output-error","errorText":"Interrupted (app restarted)"}]}`, 5*time.Minute)
	th("a1", "App", nil, iso(time.Minute), 0, "app")
	msg("a1", "a1a", g51Interrupted, time.Minute)
	th("n1", "NaN date", nil, "garbage", 0, nil) // NaN: never too old
	msg("n1", "n1a", g51Interrupted, time.Minute)
	th("e1", "Empty date", nil, "", 0, nil) // 0: too old
	msg("e1", "e1a", g51Interrupted, time.Minute)
	th("d1", "Double", nil, iso(2*time.Minute), 0, nil)
	b, _ := json.Marshal(g51Interrupted)
	msg("d1", "d1a", string(b), 2*time.Minute)
	th("x1", "No messages", nil, iso(time.Minute), 0, nil)
	th("o1", "Other value", nil, iso(time.Minute), 0, nil)
	msg("o1", "o1a", `[1]`, time.Minute)
}

func TestG51Threads(t *testing.T) {
	db := routetest.DB(t, strings.Split(g49Schema, "INSERT")[0])
	now := time.Now()
	g51Seed(t, db, now)
	hour := now.Add(-time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	old := now.Add(-3 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	resets := []startup.Reset{{ID: "r1", UpdatedAt: &hour}, {ID: "r2", UpdatedAt: &old}}
	got, err := recoveryThreads(context.Background(), db, resets, now)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.id)
	}
	// is_favorited first, then updated_at DESC (as stored: "garbage" sorts first).
	if strings.Join(ids, ",") != "i1,n1,r1,d1,i4" {
		t.Fatalf("threads %v", ids)
	}
	for _, r := range got {
		switch r.id {
		case "r1":
			if r.reset == nil || r.title != "Untitled" || r.model != "p:m" {
				t.Errorf("r1: %+v", r)
			}
		case "i1":
			if r.reset != nil || r.title != "Tool" || r.model != nil {
				t.Errorf("i1: %+v", r)
			}
		}
	}

	// A null message: Node throws reading it, so Go cannot pick.
	db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, created_at, updated_at) VALUES ('x1a', 'x1', 'null', '9', 'x', 'x')`)
	if _, err := recoveryThreads(context.Background(), db, nil, now); err == nil {
		t.Fatal("a null message read")
	}
}

func TestG51Text(t *testing.T) {
	db := routetest.DB(t, strings.Split(g49Schema, "INSERT")[0])
	put := func(tid, raw string) {
		db.Exec(`DELETE FROM chat_messages WHERE thread_id = ?`, tid)
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, created_at, updated_at) VALUES (?, ?, ?, '1', 'x', 'x')`, tid+"m", tid, raw); err != nil {
			t.Fatal(err)
		}
	}
	const head = "[System: The app was restarted while you were in the middle of a task. Your previous generation was interrupted.\n"
	const tail = "\nPlease review what you were doing and continue where you left off. Check the results of any interrupted tool calls — they may have partially completed. If the task is no longer relevant, just acknowledge the interruption.]"
	long := strings.Repeat("x", 400)
	for _, c := range []struct{ raw, ctx, why string }{
		{`{"role":"user","parts":[{"type":"text","text":"hi"}]}`, "", ""},
		{`{"role":"assistant","parts":[{"type":"text","text":"hello"},{"type":"tool-Bash","input":{"command":"ls"},"state":"input-available"},{"type":"text","text":"more"},{"type":"dynamic-tool","input":{"a":1}},{"type":"tool-Read","input":""}]}`,
			"Last message: hello\nmore\nLast tools: Bash: {\"command\":\"ls\"}; Read: \n", ""},
		{`{"role":"assistant"}`, "", ""},
		{`{"role":"assistant","parts":[{"type":"text"},{"type":"text","text":""}]}`, "Last message: \n\n", ""},
		{`{"role":"assistant","parts":[{"type":"text","text":"` + long + `"}]}`, "Last message: " + long[:300] + "\n", ""},
		{`{"role":"assistant","parts":[{"type":"text","text":"` + strings.Repeat("x", 299) + `😀"}]}`, "", "the text cut inside a surrogate pair"},
		{`{"role":"assistant","parts":[{"type":"text","text":3}]}`, "", "a text part's text not a string"},
		{`{"role":"assistant","parts":"x"}`, "", "parts not an array"},
		{`{"role":"assistant","parts":[null]}`, "", "a part not an object"},
	} {
		put("t", c.raw)
		got, why := recoveryText(context.Background(), db, "t")
		if why != c.why || c.why == "" && got != head+c.ctx+tail {
			t.Errorf("%s: %q %q", c.raw, got, why)
		}
	}

	for _, c := range []struct {
		s    string
		n    int
		want string
		ok   bool
	}{
		{"abc", 5, "abc", true}, {"ab", 1, "a", true}, {"a😀b", 2, "", false}, {"a😀b", 3, "a😀", true}, {"é😀", 1, "é", true},
	} {
		if got, ok := utf16Cut(c.s, c.n); got != c.want || ok != c.ok {
			t.Errorf("utf16Cut(%q, %d): %q %v", c.s, c.n, got, ok)
		}
	}
}

func TestG51Subagents(t *testing.T) {
	rec := func(s string) *jsonx.Object {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return o
	}
	cut := `"result":{"error":"Process terminated on app restart"}`
	for _, c := range []struct {
		recs []string
		want bool
	}{
		{nil, false},
		{[]string{`{"id":"k1","parentThreadId":"t","parentToolCallId":"c",` + cut + `}`}, true},
		{[]string{`{"id":"k1","parentThreadId":"u","parentToolCallId":"c",` + cut + `}`}, false},
		{[]string{`{"id":"k1","parentThreadId":"t","parentToolCallId":"",` + cut + `}`}, false},
		{[]string{`{"id":"k1","parentThreadId":"t","parentToolCallId":"c","result":{"error":"boom"}}`}, false},
		{[]string{`{"id":"k1","parentThreadId":"t","parentToolCallId":"c",` + cut + `}`, `{"id":"k2","resumeFrom":"k1"}`}, false},
	} {
		var recs []*jsonx.Object
		for _, s := range c.recs {
			recs = append(recs, rec(s))
		}
		if interruptedSubagents(recs, "t") != c.want {
			t.Errorf("%v", c.recs)
		}
	}
}

func TestG51RecoverAll(t *testing.T) {
	db := routetest.DB(t, strings.Split(g49Schema, "INSERT")[0])
	for _, id := range []string{"go", "busy", "sub", "pick", "nomodel"} {
		db.Exec(`INSERT INTO chat_threads (id, title, model, created_at, updated_at) VALUES (?, ?, 'p:m', 'x', 'x')`, id, "T "+id)
		db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, created_at, updated_at) VALUES (?, ?, ?, '1', 'x', 'x')`, id+"m", id, g51Interrupted)
	}
	path := filepath.Join(t.TempDir(), startup.ResetFile)
	upd := "2026-01-01T00:00:00.000Z"
	var frames []string
	var needs []string
	d := recoveryDeps{
		db:   func() *sql.DB { return db },
		busy: func(id string) bool { return id == "busy" },
		model: func(_ context.Context, _ *sql.DB, id, preferred string, current any) (string, bool, string) {
			switch id {
			case "pick":
				return "", false, "a model Go leaves to Node"
			case "nomodel":
				return "", false, ""
			}
			if preferred != "p:m" || current != "p:m" {
				t.Errorf("model args %q %v", preferred, current)
			}
			return "p:m2", true, ""
		},
		startTurn: func(id string, frame []byte) (string, bool, bool) {
			frames = append(frames, string(frame))
			return "c1", true, false
		},
		tasks: func() ([]*jsonx.Object, string) {
			v, _ := jsonx.Parse([]byte(`{"id":"k","parentThreadId":"sub","parentToolCallId":"c","result":{"error":"Process terminated on app restart"}}`))
			o, _ := jsonx.AsObject(v)
			return []*jsonx.Object{o}, ""
		},
		need: func(r string) { needs = append(needs, r) },
	}
	threads := []recoverThread{
		{id: "go", title: "T go", model: "p:m"},
		{id: "busy", title: "T busy", model: "p:m"},
		{id: "sub", title: "T sub", model: "p:m", reset: &startup.Reset{ID: "sub", UpdatedAt: &upd}},
		{id: "pick", title: "T pick", model: "p:m"},
		{id: "nomodel", title: "T nomodel", model: "p:m"},
	}
	recoverAll(context.Background(), threads, path, d)
	if len(frames) != 1 {
		t.Fatalf("frames %v", frames)
	}
	text, _ := recoveryText(context.Background(), db, "go")
	want := `{"type":"generate_response","data":{"threadId":"go","model":"p:m2","standInModel":true,"userMessage":{"role":"user","parts":[{"type":"text","text":` +
		string(jsonx.Marshal(text)) + `}]},"source":"recovery","userMessageMetadata":{"source":"recovery","automated":true,"isRecoveryInjected":true}}}`
	if frames[0] != want {
		t.Fatalf("frame\n%s\nwant\n%s", frames[0], want)
	}
	if len(needs) != 1 || needs[0] != "startup recovery: interrupted subagents" {
		t.Fatalf("needs %v", needs)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != `[{"id":"sub","title":null,"model":null,"updatedAt":"2026-01-01T00:00:00.000Z"}]` {
		t.Fatalf("handoff %s %v", b, err)
	}

	// Nothing for Node: no file, no wake.
	needs = nil
	recoverAll(context.Background(), threads[:1], path, d)
	if len(needs) != 0 {
		t.Fatalf("needs %v", needs)
	}
	// An unreadable tasks.json hands the thread over.
	d.tasks = func() ([]*jsonx.Object, string) { return nil, "tasks file not JSON" }
	recoverAll(context.Background(), threads[:1], path, d)
	if len(needs) != 1 || needs[0] != "startup recovery: tasks file not JSON" {
		t.Fatalf("needs %v", needs)
	}
}

func TestG51State(t *testing.T) {
	path := filepath.Join(t.TempDir(), startup.ResetFile)
	write := func() {
		if err := os.WriteFile(path, []byte(`[]`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Go's timer first: it takes the threads and the file.
	var r recoveryState
	write()
	if !r.install([]recoverThread{{id: "a"}}) {
		t.Fatal("install")
	}
	if got := r.take(path); len(got) != 1 {
		t.Fatalf("take %v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file kept")
	}
	if r.take(path) != nil {
		t.Fatal("taken twice")
	}
	// Node first: everything stays Node's.
	var n recoveryState
	write()
	n.install([]recoverThread{{id: "a"}})
	n.handBack()
	if n.take(path) != nil {
		t.Fatal("taken after a Node start")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("file removed after a Node start")
	}
	var m recoveryState
	m.handBack()
	if m.install([]recoverThread{{id: "a"}}) {
		t.Fatal("installed after a Node start")
	}
}

// Discord: radishzz, zvc — if a thread deterministically crashes the server
// during startup recovery, stop auto-resuming after recoveryMaxAttempts
// recovery injections inside recoveryLoopWindow instead of crash-looping forever.
func TestG51RecoveryCrashLoopGuard(t *testing.T) {
	db := routetest.DB(t, strings.Split(g49Schema, "INSERT")[0])
	now := time.Now().UTC().Truncate(time.Second)
	iso := func(d time.Duration) string { return now.Add(-d).Format("2006-01-02T15:04:05.000Z") }
	th := func(id string) startup.Reset {
		u := iso(time.Minute)
		if _, err := db.Exec(`INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES (?, ?, 'x', ?)`, id, id, u); err != nil {
			t.Fatal(err)
		}
		return startup.Reset{ID: id, UpdatedAt: &u}
	}
	msg := func(tid, id, raw, meta string, at time.Duration) {
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message, metadata, timestamp, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'x', 'x')`,
			id, tid, raw, meta, iso(at)); err != nil {
			t.Fatal(err)
		}
	}
	recovMsg := `{"role":"user","parts":[{"type":"text","text":"[System: The app was restarted while you were in the middle of a task.]"}]}`
	recovMeta := `{"source":"recovery","isRecoveryInjected":true}`
	userMsg := `{"role":"user","parts":[{"type":"text","text":"continue please"}]}`
	asstMsg := `{"role":"assistant","parts":[{"type":"text","text":"working..."}]}`

	// 1) One prior recovery attempt: still allowed to resume.
	rOne := th("one")
	msg("one", "o1", userMsg, `{}`, 5*time.Minute)
	msg("one", "o2", recovMsg, recovMeta, 2*time.Minute)

	// 2) Two recent recovery attempts (even with a partial assistant message): tripped.
	rLoop := th("loop")
	msg("loop", "l1", userMsg, `{}`, 8*time.Minute)
	msg("loop", "l2", recovMsg, recovMeta, 3*time.Minute)
	msg("loop", "l3", asstMsg, `{}`, 2*time.Minute+30*time.Second)
	msg("loop", "l4", recovMsg, recovMeta, 1*time.Minute)

	// 3) Real user message after two recovery attempts: resets streak, allowed to resume.
	rUser := th("user-reset")
	msg("user-reset", "u1", recovMsg, recovMeta, 4*time.Minute)
	msg("user-reset", "u2", recovMsg, recovMeta, 3*time.Minute)
	msg("user-reset", "u3", userMsg, `{}`, 1*time.Minute)

	// 4) Two recovery attempts older than recoveryLoopWindow (10m): outside window, allowed to resume.
	rOld := th("old-window")
	msg("old-window", "w1", recovMsg, recovMeta, 15*time.Minute)
	msg("old-window", "w2", recovMsg, recovMeta, 12*time.Minute)
	msg("old-window", "w3", asstMsg, `{}`, 1*time.Minute)

	got, err := recoveryThreads(context.Background(), db, []startup.Reset{rOne, rLoop, rUser, rOld}, now)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range got {
		seen[r.id] = true
	}
	if !seen["one"] || !seen["user-reset"] || !seen["old-window"] {
		t.Fatalf("expected one, user-reset, old-window to resume; got %v", seen)
	}
	if seen["loop"] {
		t.Fatalf("expected loop thread to be tripped by crash-loop guard; got %v", seen)
	}
}
