package threadshttp

import (
	"context"
	"database/sql"
	"net/url"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/sidechat"
)

// A side chat opened beside a coding agent's session says whose it is, and
// keeps saying so when its metadata is written again.
func TestSideChatCreate(t *testing.T) {
	db, reg, _ := setupB22(t, &fakeNode{})
	side := func(o *jsonx.Object) *jsonx.Object {
		m, _ := jsonx.AsObject(o.Val("metadata"))
		if m == nil {
			return nil
		}
		s, _ := jsonx.AsObject(m.Val("sideChat"))
		return s
	}
	created := routetest.Obj(t, reg, "POST", "/api/threads",
		`{"title":"Why","noProject":true,"sideChat":{"host":"local","pane":" p1\n","session":"s-1","agent":"claude","cwd":"/work","extra":"x","title":3}}`, 201)
	s := side(created)
	if s == nil || s.String() != `{"host":"local","pane":"p1","session":"s-1","agent":"claude","cwd":"/work"}` {
		t.Fatalf("created %s", created.String())
	}
	id, _ := created.Val("id").(string)
	put := routetest.Obj(t, reg, "PUT", "/api/threads/"+id, `{"metadata":{"other":1}}`, 200)
	if side(put) == nil {
		t.Fatalf("lost on update: %s", put.String())
	}
	if m, _ := jsonx.AsObject(put.Val("metadata")); m == nil || js(m.Val("side")) != `{"parent":"agent:local:s-1","base":0,"run":false}` {
		t.Fatalf("record %s", put.String())
	}
	for _, bad := range []string{`{"host":"local"}`, `"p1"`, `null`, `{"pane":7}`} {
		o := routetest.Obj(t, reg, "POST", "/api/threads", `{"title":"Plain","noProject":true,"sideChat":`+bad+`}`, 201)
		if side(o) != nil {
			t.Errorf("%s became %s", bad, o.String())
		}
	}

	// It is that session's: no list of the user's chats has it, asked for by
	// id it is there, and a restarted server knows it.
	listed := func(path string) bool {
		t.Helper()
		rows, _ := routetest.Want(t, reg, "GET", path, "", 200).([]any)
		for _, v := range rows {
			if o, _ := jsonx.AsObject(v); o != nil && o.Val("id") == id {
				return true
			}
		}
		return false
	}
	for _, path := range []string{"/api/threads", "/api/threads?fields=list", "/api/threads?showExternal=true"} {
		if listed(path) {
			t.Errorf("%s lists the side chat", path)
		}
	}
	if !listed("/api/threads?ids=" + id) {
		t.Error("the side chat cannot be fetched by id")
	}
	var known botlane.Set
	if err := known.LoadFrom(t.Context(), db, sidechat.IDs); err != nil {
		t.Fatal(err)
	}
	if !known.Has(id) {
		t.Error("a restarted server does not know the side chat")
	}
	n := 0
	if err := db.QueryRow(`SELECT count(*) FROM (` + sidechat.IDs + `)`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d threads are side chats, want 1 (%v)", n, err)
	}
}

// The server knows a side chat before the first frame about it goes out.
func TestSideChatIsKnownBeforeItsFirstFrame(t *testing.T) {
	db := routetest.DB(t, schema)
	var order []string
	reg := router.New("")
	Register(reg, &Service{DB: func() *sql.DB { return db },
		ThreadSync:      func(_ context.Context, typ string, _ any) error { order = append(order, typ); return nil },
		Node:            (&fakeNode{}).call,
		SideChatCreated: func(id string) { order = append(order, "known") }})
	routetest.Obj(t, reg, "POST", "/api/threads", `{"title":"Plain","noProject":true}`, 201)
	routetest.Obj(t, reg, "POST", "/api/threads", `{"title":"Why","noProject":true,"sideChat":{"pane":"p1"}}`, 201)
	if got := strings.Join(order, " "); got != "thread_created known thread_created" {
		t.Fatalf("order %q", got)
	}
}

// Every client reads one record of a side chat: a branch asked for as one
// says what it is beside and how much of it is copied, the switch is written
// back without losing the rest, and the list has only that parent's.
func TestSideChatRecord(t *testing.T) {
	db, reg, _ := setupB22(t, &fakeNode{})
	settled(t, db)
	list := func(parent string) string {
		t.Helper()
		rows, _ := routetest.Want(t, reg, "GET", "/api/side-chats?parent="+url.QueryEscape(parent), "", 200).([]any)
		var b strings.Builder
		for _, v := range rows {
			o, _ := jsonx.AsObject(v)
			b.WriteString(js(o.Val("title")) + js(o.Val("base")) + js(o.Val("run")) + js(o.Val("isGenerating")) + " ")
			if o.Val("parent") != parent || o.Val("updatedAt") == "" {
				t.Errorf("row %s", js(o))
			}
		}
		return strings.TrimSpace(b.String())
	}
	routetest.Obj(t, reg, "GET", "/api/side-chats", "", 400)
	if got := list("t"); got != "" {
		t.Fatalf("before any: %s", got)
	}

	plain := routetest.Obj(t, reg, "POST", "/api/threads/t/branch", `{"targetMessageId":"a","title":"plain"}`, 201)
	if m, _ := jsonx.AsObject(plain.Val("metadata")); m.Has("side") {
		t.Fatalf("an ordinary branch is marked: %s", js(m))
	}
	made := routetest.Obj(t, reg, "POST", "/api/threads/t/branch", `{"targetMessageId":"a","title":"why","side":true}`, 201)
	m, _ := jsonx.AsObject(made.Val("metadata"))
	if got := js(m.Val("side")); got != `{"parent":"t","base":2,"run":false}` {
		t.Fatalf("record %s", got)
	}
	if n := len(made.Val("messages").([]any)); n != 2 {
		t.Fatalf("%d copies", n)
	}
	if got := list("t"); got != `"why"2falsefalse` {
		t.Fatalf("list %s", got)
	}

	id := made.Val("id").(string)
	put := routetest.Obj(t, reg, "PUT", "/api/threads/"+id, `{"skipUpdatedAt":true,"metadata":{"side":{"parent":"t","base":2,"run":true}}}`, 200)
	if m, _ := jsonx.AsObject(put.Val("metadata")); m.Val("branchOf") != "t" {
		t.Fatalf("the switch lost the rest: %s", js(m))
	}
	if got := list("t"); got != `"why"2truefalse` {
		t.Fatalf("list after the switch %s", got)
	}
	routetest.Obj(t, reg, "POST", "/api/threads/t/branch", `{"targetMessageId":"a","title":"runs","side":{"run":true}}`, 201)
	if got := list("t"); !strings.Contains(got, `"runs"2truefalse`) || !strings.Contains(got, `"why"`) || strings.Contains(got, "plain") {
		t.Fatalf("list of two %s", got)
	}

	// Beside an agent's session: one made before the record too.
	routetest.Obj(t, reg, "POST", "/api/threads", `{"title":"new","noProject":true,"side":{"run":true},"sideChat":{"host":"local","pane":"p1","session":"s-1"}}`, 201)
	thread(t, db, "old", "old", `{"sideChat":{"host":"local","pane":"p9","session":"s-1","agent":"Codex"}}`)
	thread(t, db, "else", "else", `{"sideChat":{"host":"mac2","pane":"p1","session":"s-1"}}`)
	thread(t, db, "moved", "moved", `{"side":{"parent":"agent:local:s-1","base":0,"run":false},"sideChat":{"host":"local","pane":"p1","session":"s-0"}}`)
	thread(t, db, "broken", "broken", `{"side":{"parent":"agent:local:s-1"`)
	got := list("agent:local:s-1")
	for _, want := range []string{`"new"0truefalse`, `"old"0falsefalse`, `"moved"0falsefalse`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s is not in %s", want, got)
		}
	}
	if len(strings.Fields(got)) != 3 {
		t.Errorf("list %s", got)
	}
	if got := list("agent:local:s-0"); got != "" {
		t.Errorf("a side chat stayed with the session it left: %s", got)
	}
}
