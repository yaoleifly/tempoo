package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// ux34SyncRig is an app against a server that keeps threads' metadata.
type ux34SyncRig struct {
	t     *testing.T
	a     *App
	ch    chan func()
	puts  chan map[string]any // {id, side, …} of each PUT
	sides string              // GET /api/side-chats, "" for a server without it
}

func newUx34SyncRig(t *testing.T, rows, sides string) *ux34SyncRig {
	t.Helper()
	ux34Sides = map[string]*ux34Side{}
	t.Cleanup(func() { ux34Sides = nil })
	r := &ux34SyncRig{t: t, ch: make(chan func(), 256), puts: make(chan map[string]any, 16), sides: sides}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case q.Method == http.MethodPut:
			var body struct {
				Skip     bool           `json:"skipUpdatedAt"`
				Metadata map[string]any `json:"metadata"`
			}
			_ = json.NewDecoder(q.Body).Decode(&body)
			if !body.Skip {
				t.Errorf("a side chat's record made it the latest: %v", body)
			}
			id := q.URL.Path[len("/api/threads/"):]
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "metadata": body.Metadata})
			body.Metadata["id"] = id
			r.puts <- body.Metadata
		case q.URL.Path == "/api/threads":
			_, _ = w.Write([]byte(rows))
		case q.URL.Path == "/api/side-chats" && r.sides != "":
			_, _ = w.Write([]byte(r.sides))
		default:
			http.NotFound(w, q)
		}
	}))
	t.Cleanup(srv.Close)
	a, _ := liveApp()
	t.Cleanup(a.Close)
	a.post = func(fn func()) { r.ch <- fn }
	a.client = api.NewClient(srv.URL)
	r.a = a
	return r
}

// until runs posted work until ok holds.
func (r *ux34SyncRig) until(what string, ok func() bool) {
	r.t.Helper()
	end := time.After(5 * time.Second)
	for !ok() {
		select {
		case fn := <-r.ch:
			fn()
		case <-end:
			r.t.Fatalf("timed out: %s", what)
		}
	}
}

func (r *ux34SyncRig) put() map[string]any {
	r.t.Helper()
	end := time.After(5 * time.Second)
	for {
		select {
		case fn := <-r.ch:
			fn()
		case m := <-r.puts:
			return m
		case <-end:
			r.t.Fatal("nothing was written to the server")
			return nil
		}
	}
}

const ux34SyncRows = `[
	{"id":"t1","title":"Main","updatedAt":"2026-12-28T10:00:00Z"},
	{"id":"phone","title":"Why?","updatedAt":"2026-12-28T10:01:00Z","metadata":{"side":{"parent":"t1","base":4,"run":true}}},
	{"id":"old","title":"Before the mark","updatedAt":"2026-12-28T09:00:00Z","metadata":{"branchedFrom":{"threadId":"t1"}}}
]`

// A side chat asked on a phone is one here; one from before the mark, and a
// flip of the switch, are written to the server.
func TestUx34SyncThreadSides(t *testing.T) {
	r := newUx34SyncRig(t, ux34SyncRows, "")
	a := r.a
	ux34Sides["old"] = &ux34Side{Parent: "t1", Base: 2, Title: "Before the mark"}
	ux34Sides["gone"] = &ux34Side{Parent: "t1", Base: 2}
	a.fetchThreads()
	r.until("the phone's side chat", func() bool { return ux34Of("phone") != nil })
	if sd := ux34Of("phone"); sd.Parent != "t1" || sd.Base != 4 || !sd.Run || !sd.Shared {
		t.Fatalf("adopted %+v", sd)
	}
	if got := a.ux34Closed("t1"); !slices.Contains(got, "phone") {
		t.Fatalf("not beside its thread: %q", got)
	}
	m := r.put()
	if side, _ := m["side"].(map[string]any); m["id"] != "old" || side["parent"] != "t1" || side["base"] != 2.0 || side["run"] != false {
		t.Fatalf("shared %v", m)
	}
	r.until("the old one is shared", func() bool { return ux34Of("old").Shared })

	a.ux34SetCanRun("phone", false)
	if m := r.put(); m["id"] != "phone" || m["side"].(map[string]any)["run"] != false {
		t.Fatalf("flipped: %v", m)
	}
	// A list asked for before the flip still says it may run.
	a.ux34Adopt([]api.Thread{{ID: "phone", Metadata: json.RawMessage(`{"side":{"parent":"t1","base":4,"run":true}}`)}}, time.Now().Add(-time.Minute))
	if a.ux34CanRun("phone") {
		t.Fatal("an old list turned Can run commands back on")
	}
	r.until("the flip is shared", func() bool { return ux34Of("phone").Shared })
	if row := a.threadByID("phone"); ux34RecordOf(row.Metadata).Run {
		t.Error("the row kept here still says it may run")
	}
	// The phone turns it on.
	a.mergeThreadMeta(api.Thread{ID: "phone", UpdatedAt: "2026-12-28T10:01:00Z", Metadata: json.RawMessage(`{"side":{"parent":"t1","base":4,"run":true}}`)})
	if !a.ux34CanRun("phone") {
		t.Error("the phone's flip did not arrive")
	}
	select {
	case m := <-r.puts:
		t.Errorf("also wrote %v", m)
	default:
	}
}

// Those beside an agent's session are in no list: the dock asks for them.
func TestUx34SyncAgentSides(t *testing.T) {
	parent := "agent:" + herdr.LocalHostID + ":s-new"
	r := newUx34SyncRig(t, "[]", `[
		{"id":"p1","title":"Is it done?","parent":"`+parent+`","base":0,"run":false,"updatedAt":"2026-12-28T10:01:00.000Z",
		 "sideChat":{"host":"`+herdr.LocalHostID+`","pane":"p1","session":"s-old","agent":"Claude","cwd":"/code/alma"}},
		{"id":"p2","title":"No mark","parent":"`+parent+`","base":0,"run":false,"updatedAt":"2026-12-28T10:00:00.000Z"}
	]`)
	a := r.a
	a.ux34Refresh(parent)
	r.until("the session's side chats", func() bool { return ux34Of("p1") != nil })
	sd := ux34Of("p1")
	if sd.Agent == nil || sd.Agent.Session != "s-new" || sd.Agent.Away || sd.Title != "Is it done?" || sd.At == 0 || ux34Of("p2") != nil {
		t.Fatalf("adopted %+v (agent %+v), p2 %+v", sd, sd.Agent, ux34Of("p2"))
	}
	if got := a.ux34Closed(parent); !slices.Equal(got, []string{"p1"}) {
		t.Fatalf("beside the session: %q", got)
	}
	a.ux34SessionMoved(herdr.LocalHostID, "s-new", "s-3")
	m := r.put()
	if m["side"].(map[string]any)["parent"] != "agent:"+herdr.LocalHostID+":s-3" || m["sideChat"].(map[string]any)["session"] != "s-3" {
		t.Fatalf("moved: %v", m)
	}
}

// An older server has neither the list nor the mark: what is here stays.
func TestUx34SyncOldServer(t *testing.T) {
	r := newUx34SyncRig(t, "[]", "")
	ux34Sides["s1"] = &ux34Side{Parent: "t1", Base: 2, Run: true, Shared: true}
	r.a.ux34Refresh("t1")
	time.Sleep(50 * time.Millisecond)
	if sd := ux34Of("s1"); sd == nil || !sd.Run {
		t.Fatalf("lost: %+v", sd)
	}
}
