package turns

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestLocalRowKillSwitch(t *testing.T) {
	if !localRowInGo() {
		t.Fatal("Go writes the first/stopped rows by default")
	}
	for _, k := range []string{"ALMA_NODE_GEN_LOCAL_ROW", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "1")
			if localRowInGo() {
				t.Fatalf("%s=1 keeps the rows in Node", k)
			}
		})
	}
}

func TestMarkPartsStopped(t *testing.T) {
	cases := []struct{ in, want string }{
		{`{"id":"m","role":"assistant","parts":[{"type":"text","text":"a","state":"streaming"},{"type":"reasoning","text":"r","state":"streaming"},` +
			`{"type":"tool-Bash","toolCallId":"c","state":"input-available","input":{}},{"type":"dynamic-tool","state":"approval-requested"},` +
			`{"type":"tool-Read","state":"output-available","output":"x"},{"type":"text","text":"b","state":"done"}],"metadata":{"k":1}}`,
			`{"id":"m","role":"assistant","parts":[{"type":"text","text":"a","state":"done"},{"type":"reasoning","text":"r","state":"done"},` +
				`{"type":"tool-Bash","toolCallId":"c","state":"output-error","input":{},"errorText":"Generation stopped"},{"type":"dynamic-tool","state":"output-error","errorText":"Generation stopped"},` +
				`{"type":"tool-Read","state":"output-available","output":"x"},{"type":"text","text":"b","state":"done"}],"metadata":{"k":1}}`},
		// Nothing to settle: the snapshot as it was.
		{`{"id":"m","parts":[{"type":"text","text":"a"}]}`, `{"id":"m","parts":[{"type":"text","text":"a"}]}`},
		{`{"id":"m","parts":[]}`, `{"id":"m","parts":[]}`},
		{`{"id":"m"}`, `{"id":"m"}`},
	}
	for _, c := range cases {
		got, ok := markPartsStopped([]byte(c.in), "Generation stopped")
		if !ok || string(got) != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.in, got, c.want)
		}
	}
	if _, ok := markPartsStopped([]byte(`[1]`), "x"); ok {
		t.Error("not a message")
	}
}

func TestTotalAnnotatedReasoningSeconds(t *testing.T) {
	if s := totalAnnotatedReasoningSeconds([]byte(`{"parts":[{"type":"reasoning","reasoningDurationMs":1200},{"type":"text","reasoningDurationMs":9000},{"type":"reasoning","reasoningDurationMs":-5},{"type":"reasoning","reasoningDurationMs":300}]}`)); s == nil || *s != 1.5 {
		t.Fatalf("sum: %v", s)
	}
	if s := totalAnnotatedReasoningSeconds([]byte(`{"parts":[{"type":"reasoning","text":"r"}]}`)); s != nil {
		t.Fatalf("none: %v", *s)
	}
}

func TestAppendInsertOptions(t *testing.T) {
	if got := string(jsonx.Marshal(appendInsertOptions([]string{"a", "b"}))); got != `{"parentId":"b","slotId":null,"depth":2,"appendToActivePath":true}` {
		t.Fatal(got)
	}
	if got := string(jsonx.Marshal(appendInsertOptions(nil))); got != `{"parentId":null,"slotId":null,"depth":0,"appendToActivePath":true}` {
		t.Fatal(got)
	}
	if !sameJSON([]byte(`{"a":1,"b":null}`), []byte(`{"b":null,"a":1.0}`)) || sameJSON([]byte(`{"depth":1}`), []byte(`{"depth":2}`)) {
		t.Fatal("sameJSON")
	}
}

type fakeRowStore struct{ marked []string }

func (*fakeRowStore) InsertTurnAssistant(context.Context, string, string, []byte, []byte, *float64) (*jsonx.Object, bool) {
	return nil, false
}
func (*fakeRowStore) StopTurnAssistant(context.Context, string, []byte) *jsonx.Object { return nil }
func (f *fakeRowStore) MarkReasoningDuration(_ context.Context, id string, s float64) bool {
	f.marked = append(f.marked, fmt.Sprintf("%s=%v", id, s))
	return true
}

func (f *fakeRowStore) MarkLoadedTools(_ context.Context, id string, tools []string) bool {
	f.marked = append(f.marked, id+"="+strings.Join(tools, ","))
	return true
}

// A reply's tools are on its row before the turn is over (GitHub #670): a
// stopped turn keeps them for the next one. Written once per row, and again
// when a ToolSearch loads more.
func TestKeepLoadedTools(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_messages (id TEXT PRIMARY KEY, message TEXT);`)
	initial := []string{"ToolSearch", "Read"}
	turnOf := func(sticky bool) (*turn, *fakeRowStore) {
		rows := &fakeRowStore{}
		r := &Runner{DB: func() *sql.DB { return db }, Threads: &fakeThreads{}, TurnRows: rows}
		p := &nodebridge.TurnPrepareResponse{TurnID: "tu", ThreadID: "th", StickyTools: sticky, InitialActiveTools: &initial,
			Tools: []nodebridge.TurnTool{{Name: "ToolSearch"}, {Name: "Read"}, {Name: "WebFetch"}}}
		return &turn{r: r, p: p, storageID: "th--a"}, rows
	}
	tr, rows := turnOf(true)
	tr.keepLoadedTools()
	if len(rows.marked) != 0 {
		t.Fatalf("written before there is a row: %v", rows.marked)
	}
	tr.rowKeepsTools.Store(true)
	tr.keepLoadedTools()
	tr.keepLoadedTools()
	tr.activated = []string{"WebFetch"}
	tr.keepLoadedTools()
	tr.keepLoadedTools()
	tr.storageID = "th--b"
	tr.keepLoadedTools()
	want := "th--a=ToolSearch,Read|th--a=ToolSearch,Read,WebFetch|th--b=ToolSearch,Read,WebFetch"
	if got := strings.Join(rows.marked, "|"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if tr, rows := turnOf(false); true {
		tr.rowKeepsTools.Store(true)
		tr.keepLoadedTools()
		if len(rows.marked) != 0 {
			t.Fatalf("without auto selection: %v", rows.marked)
		}
	}
}

// The `read` op in Go: the turn's bubble as stored, nil for none or a
// user row; Node's op without TouchPush or under the kill switch.
func TestReadRowGo(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_messages (id TEXT PRIMARY KEY, message TEXT);`)
	if _, err := db.Exec(`INSERT INTO chat_messages VALUES ('th--a', '{"id":"a","role":"assistant","parts":[{"type":"text","text":"so far"}]}'), ('th--u', '{"id":"u","role":"user","parts":[]}')`); err != nil {
		t.Fatal(err)
	}
	r := &Runner{DB: func() *sql.DB { return db }, Threads: &fakeThreads{}, TurnRows: &fakeRowStore{}}
	tr := &turn{r: r, p: &nodebridge.TurnPrepareResponse{TurnID: "tu", ThreadID: "th", TouchPush: true}, storageID: "th--a"}
	m, ok := tr.readRowGo()
	if !ok || m == nil || m.Role != "assistant" || len(m.Parts) != 1 || m.Parts[0].Text != "so far" {
		t.Fatalf("assistant row: %v %+v", ok, m)
	}
	for id, why := range map[string]string{"th--u": "a user row", "th--gone": "no row"} {
		tr.storageID = id
		if m, ok := tr.readRowGo(); !ok || m != nil {
			t.Errorf("%s: %v %+v", why, ok, m)
		}
	}
	tr.storageID = "th--a"
	tr.p.TouchPush = false
	if _, ok := tr.readRowGo(); ok {
		t.Error("without TouchPush the op's answer carries the abort: Node's")
	}
	tr.p.TouchPush = true
	t.Setenv("ALMA_NODE_GEN_LOCAL_ROW", "1")
	if _, ok := tr.readRowGo(); ok {
		t.Error("kill switch: Node's op")
	}
}
