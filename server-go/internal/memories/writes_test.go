package memories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// writeSchema is schema with memories.thread_id's foreign key (Drizzle's
// references(chatThreads.id, set null)) and the default vec0 table.
const writeSchema = `
CREATE TABLE chat_threads (id TEXT PRIMARY KEY);
CREATE TABLE memories (id TEXT PRIMARY KEY, content TEXT NOT NULL, metadata TEXT NOT NULL, thread_id TEXT REFERENCES chat_threads(id) ON DELETE SET NULL, message_id TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, user_id TEXT);
CREATE TABLE memory_archive (id TEXT PRIMARY KEY, original_id TEXT NOT NULL, content TEXT NOT NULL, metadata TEXT NOT NULL, thread_id TEXT, message_id TEXT, user_id TEXT, original_created_at TEXT NOT NULL, original_updated_at TEXT NOT NULL, archived_at TEXT NOT NULL, archived_reason TEXT NOT NULL, archived_by TEXT NOT NULL, merged_into TEXT);
CREATE VIRTUAL TABLE memory_embeddings USING vec0(memory_id TEXT PRIMARY KEY, embedding FLOAT[1536]);
INSERT INTO chat_threads (id) VALUES ('t1');
`

type fakeEmbed struct {
	noProvider bool
	calls      []string
}

// embed answers a 4-dim vector derived from the text; "boom" fails.
func (f *fakeEmbed) embed(_ context.Context, text *string) (*nodebridge.MemoryEmbedding, error) {
	if text == nil {
		f.calls = append(f.calls, "<probe>")
	} else {
		f.calls = append(f.calls, *text)
	}
	switch {
	case f.noProvider:
		return &nodebridge.MemoryEmbedding{NoProvider: true}, nil
	case text == nil:
		return &nodebridge.MemoryEmbedding{}, nil
	case *text == "boom":
		return &nodebridge.MemoryEmbedding{Failed: true, Details: "kaboom", Text: "kaboom", Restore: "kaboom"}, nil
	case *text == "weird":
		return &nodebridge.MemoryEmbedding{Unusual: true}, nil
	}
	n := float64(len(*text))
	return &nodebridge.MemoryEmbedding{JSON: fmt.Sprintf("[%g,0.5,0.25,1]", n), Dims: 4}, nil
}

func wsetup(t *testing.T) (*sql.DB, *router.Registry, *fakeEmbed, *bool) {
	db := routetest.DB(t, writeSchema)
	f := &fakeEmbed{}
	ready := true
	reg := router.New("")
	(&Service{
		DB:    func() *sql.DB { return db },
		Ready: func(context.Context) (bool, error) { return ready, nil },
		Embed: f.embed,
	}).Register(reg)
	return db, reg, f, &ready
}

func vecOf(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	var s sql.NullString
	err := db.QueryRow(`SELECT vec_to_json(embedding) FROM memory_embeddings WHERE memory_id = ?`, id).Scan(&s)
	if err == sql.ErrNoRows {
		return "<none>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return s.String
}

func count(t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var stamp = regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z"`)

// shape is the row without its generated id and timestamps.
func shape(o *jsonx.Object) string {
	c := o.Clone()
	c.Set("id", "ID")
	return stamp.ReplaceAllString(jsonx.MarshalString(c), `"T"`)
}

func wantErr(t *testing.T, reg *router.Registry, method, target, body string, status int, want string) {
	t.Helper()
	w, err := routetest.Do(t, reg, method, target, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	if w.Code != status || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%s %s %s: %d %s, want %d %s", method, target, body, w.Code, w.Body, status, want)
	}
}

func wantWriteDefer(t *testing.T, reg *router.Registry, method, target, body string) {
	t.Helper()
	if _, err := routetest.Do(t, reg, method, target, body); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("%s %s %s: err = %v, want defer", method, target, body, err)
	}
}

func TestCreate(t *testing.T) {
	db, reg, f, ready := wsetup(t)
	wantErr(t, reg, "POST", "/api/memories", `{"content":"  "}`, 400, `{"error":"Content is required"}`)
	wantErr(t, reg, "POST", "/api/memories", `{"content":5}`, 400, `{"error":"Content is required"}`)
	wantErr(t, reg, "POST", "/api/memories", `{"content":"boom"}`, 500, `{"error":"Failed to create memory","details":"kaboom"}`)
	wantWriteDefer(t, reg, "POST", "/api/memories", `{"content":"weird"}`)
	wantWriteDefer(t, reg, "POST", "/api/memories", `{"content":"x","threadId":5}`)
	wantWriteDefer(t, reg, "POST", "/api/memories", `{"content":"x","metadata":"ab"}`)
	wantWriteDefer(t, reg, "POST", "/api/memories", `{"content":"x","metadata":{"__proto__":{}}}`)
	wantWriteDefer(t, reg, "POST", "/api/memories", `[]`)
	*ready = false
	wantWriteDefer(t, reg, "POST", "/api/memories", `{"content":"x"}`)
	*ready = true

	// The empty vec table is recreated with the embedding's dimensions.
	o := routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"  hello  ","threadId":"t1","messageId":"m1","metadata":{"tags":["a"],"importance":0,"source":"chat","1":"x"}}`, 201)
	if got := shape(o); got != `{"id":"ID","content":"hello","metadata":{"1":"x","source":"chat","tags":["a"],"importance":0,"accessCount":0},"threadId":"t1","messageId":"m1","userId":null,"createdAt":"T","updatedAt":"T"}` {
		t.Fatalf("created = %s", got)
	}
	id := o.Val("id").(string)
	if v := vecOf(t, db, id); v != `[5.000000,0.500000,0.250000,1.000000]` {
		t.Fatalf("vector = %s", v)
	}
	if f.calls[len(f.calls)-1] != "hello" {
		t.Fatalf("embedded %q", f.calls)
	}

	// An unknown thread is retried with a null threadId.
	o = routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"orphan","threadId":"nope"}`, 201)
	if got := shape(o); got != `{"id":"ID","content":"orphan","metadata":{"source":"manual","tags":[],"importance":0.5,"accessCount":0},"threadId":null,"messageId":null,"userId":null,"createdAt":"T","updatedAt":"T"}` {
		t.Fatalf("orphan = %s", got)
	}
	if n := count(t, db, `SELECT count(*) FROM memory_embeddings`); n != 2 {
		t.Fatalf("vectors = %d", n)
	}

	// With no embedding model the text is kept, without a vector.
	f.noProvider = true
	o = routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"x"}`, 201)
	if id, _ := o.Val("id").(string); id == "" || o.Val("content") != "x" || vecOf(t, db, id) != "<none>" {
		t.Fatalf("no provider = %s", jsonx.Marshal(o))
	}
}

func TestUpdateDeleteClear(t *testing.T) {
	db, reg, f, _ := wsetup(t)
	a := routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"aaaa","threadId":"t1","metadata":{"keep":1}}`, 201).Val("id").(string)
	b := routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"bb","threadId":"t1"}`, 201).Val("id").(string)
	c := routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"c"}`, 201).Val("id").(string)

	wantErr(t, reg, "PUT", "/api/memories/none", `{"content":"x"}`, 404, `{"error":"Memory not found"}`)
	wantWriteDefer(t, reg, "PUT", "/api/memories/a'b", `{"content":"x"}`)
	wantWriteDefer(t, reg, "PUT", "/api/memories/"+a, `{"content":7}`)
	wantErr(t, reg, "PUT", "/api/memories/"+a, `{"content":"boom"}`, 500, `{"error":"Failed to update memory: kaboom"}`)

	// No content: the old content is embedded again; metadata merges.
	f.calls = nil
	o := routetest.Obj(t, reg, "PUT", "/api/memories/"+a, `{"metadata":{"importance":0.9,"x":true}}`, 200)
	if got := shape(o); got != `{"id":"ID","content":"aaaa","metadata":{"source":"manual","tags":[],"importance":0.9,"accessCount":0,"keep":1,"x":true},"threadId":"t1","messageId":null,"userId":null,"createdAt":"T","updatedAt":"T"}` {
		t.Fatalf("updated = %s", got)
	}
	if len(f.calls) != 1 || f.calls[0] != "aaaa" {
		t.Fatalf("embedded %q", f.calls)
	}
	o = routetest.Obj(t, reg, "PUT", "/api/memories/"+a, `{"content":" longer one "}`, 200)
	if o.Val("content") != "longer one" || vecOf(t, db, a) != `[10.000000,0.500000,0.250000,1.000000]` {
		t.Fatalf("content update = %s, %s", jsonx.Marshal(o), vecOf(t, db, a))
	}

	if w, err := routetest.Do(t, reg, "DELETE", "/api/memories/"+c, ""); err != nil || w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("delete = %v %v", w, err)
	}
	if vecOf(t, db, c) != "<none>" {
		t.Fatal("vector kept")
	}
	wantErr(t, reg, "DELETE", "/api/memories/"+c, "", 404, `{"error":"Memory not found"}`)

	wantErr(t, reg, "DELETE", "/api/memories?threadId=none", "", 200, `{"deleted":0}`)
	wantWriteDefer(t, reg, "DELETE", "/api/memories?threadId=a&threadId=b", "")
	wantErr(t, reg, "DELETE", "/api/memories?threadId=t1", "", 200, `{"deleted":2}`)
	if vecOf(t, db, a) != "<none>" || vecOf(t, db, b) != "<none>" {
		t.Fatal("thread vectors kept")
	}
	routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"d"}`, 201)
	wantErr(t, reg, "DELETE", "/api/memories", "", 200, `{"message":"All memories cleared"}`)
	if count(t, db, `SELECT count(*) FROM memories`)+count(t, db, `SELECT count(*) FROM memory_embeddings`) != 0 {
		t.Fatal("rows left")
	}
}

func TestRestore(t *testing.T) {
	db, reg, f, _ := wsetup(t)
	target := routetest.Obj(t, reg, "POST", "/api/memories", `{"content":"merged"}`, 201).Val("id").(string)
	arch := func(id, content, reason string, into any) {
		exec(t, db, `INSERT INTO memory_archive VALUES (?, 'orig', ?, '{"source":"chat","importance":0.7}', '', 'm9', 'u1', 'c', 'u', ?, ?, 'run', ?)`,
			id, content, "2026-01-0"+id[len(id)-1:], reason, into)
	}
	arch("r1", "first", "llm_merge", target)
	arch("r2", "second", "exact", nil)
	arch("r3", "boom", "exact", nil)

	wantErr(t, reg, "POST", "/api/memories/archive/none/restore", "", 404, `{"error":"Archive entry not found"}`)
	wantErr(t, reg, "POST", "/api/memories/archive/r3/restore", "", 500, `{"error":"Failed to restore: kaboom"}`)

	o := routetest.Obj(t, reg, "POST", "/api/memories/archive/r1/restore", "", 200)
	mem, _ := jsonx.AsObject(o.Val("memory"))
	if got := shape(mem); got != `{"id":"ID","content":"first","metadata":{"source":"chat","tags":[],"importance":0.7,"accessCount":0,"restoredAt":"T"},"threadId":null,"messageId":"m9","userId":"u1","createdAt":"c","updatedAt":"u"}` {
		t.Fatalf("restored = %s", got)
	}
	if mem.Val("id") != "orig" { // links to it still find it
		t.Fatalf("restored as %v", mem.Val("id"))
	}
	if got := jsonx.MarshalString(o.Val("mergedTarget")); got != `{"id":"`+target+`","content":"merged"}` {
		t.Fatalf("mergedTarget = %s", got)
	}
	if count(t, db, `SELECT count(*) FROM memory_archive WHERE id = 'r1'`) != 0 {
		t.Fatal("archive row kept")
	}
	o = routetest.Obj(t, reg, "POST", "/api/memories/archive/r2/restore", "", 200)
	if o.Val("mergedTarget") != nil || o.Val("success") != true {
		t.Fatalf("plain restore = %s", jsonx.Marshal(o))
	}
	if mem, _ := jsonx.AsObject(o.Val("memory")); mem.Val("id") == "orig" || mem.Val("id") == "" { // taken by r1
		t.Fatalf("restored over another: %s", jsonx.Marshal(o))
	}

	// With no embedding model an entry that is there comes back without a
	// vector; one that isn't gets Node's answer.
	f.noProvider = true
	o = routetest.Obj(t, reg, "POST", "/api/memories/archive/r3/restore", "", 200)
	if m, _ := jsonx.AsObject(o.Val("memory")); m == nil || vecOf(t, db, m.Val("id").(string)) != "<none>" {
		t.Fatalf("restore without a provider = %s", jsonx.Marshal(o))
	}
	wantErr(t, reg, "POST", "/api/memories/archive/r3/restore", "", 400, `{"error":"`+restoreNoProviderMsg+`"}`)
}
