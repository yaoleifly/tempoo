package threadshttp

import (
	"context"
	"database/sql"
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
