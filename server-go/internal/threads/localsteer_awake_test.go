package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type nodeLessSteerRunner struct {
	nodeLessCtlRunner
}

func (r *nodeLessSteerRunner) SteerTurn(turnID string) (bool, bool) {
	return r.live[turnID], false
}

func TestSteerSendServesNodeLessTurnAfterNodeAwake(t *testing.T) {
	r := newLocalHubRig(t)
	runner := &nodeLessSteerRunner{nodeLessCtlRunner{ctlRunner: ctlRunner{log: r.log, live: map[string]bool{"tu1": true}}, stopped: map[string]bool{}}}
	r.svc.ctl.Runner = runner
	r.svc.ctl.PersonalMain = func(context.Context) (string, bool) { return "", true }
	r.svc.SteerSave = func(_ context.Context, _ string, _ json.RawMessage, _ json.RawMessage, _ func(context.Context, string, any) error, _ func(string, string, string)) (*jsonx.Object, *jsonx.Object, bool, string) {
		out := jsonx.NewObject()
		out.Set("id", "row-s1")
		out.Set("broadcast", true)
		msg := jsonx.NewObject()
		msg.Set("id", "user-steer-1")
		msg.Set("role", "user")
		return out, msg, false, ""
	}
	gen := r.svc.ctl.Gen
	gen.NodeSet("th1")
	if !gen.GoOwn("th1", "tu1") {
		t.Fatal("GoOwn")
	}
	// Simulate Node waking up mid-turn (e.g. for a Node tool shell).
	r.svc.onUpstreamUp()
	if r.svc.local() {
		t.Fatal("expected local()=false once Node woke up")
	}
	if !r.svc.HasNodeLessTurn("th1") {
		t.Fatal("expected HasNodeLessTurn(th1)=true")
	}
	if r.svc.HasNodeLessTurn("th-other") {
		t.Fatal("expected HasNodeLessTurn(th-other)=false")
	}

	frame := []byte(`{"type":"steer_generation","data":{"threadId":"th1","userMessage":{"role":"user","parts":[{"type":"text","text":"hi"}]},"userMessageMetadata":{"automated":true}}}`)
	served, live := r.svc.SteerSend(frame)
	if !served || !live {
		t.Fatalf("SteerSend on awake Node-less turn = (%v, %v), want (true, true)", served, live)
	}
	if q := gen.Steers("th1"); len(q) != 1 || q[0] != "user-steer-1" {
		t.Fatalf("steer queue = %v, want [user-steer-1]", q)
	}

	// Non-Node-less thread while Node is awake must still defer to Node (false, true).
	otherFrame := []byte(`{"type":"steer_generation","data":{"threadId":"th-other","userMessage":{"role":"user","parts":[{"type":"text","text":"hi"}]}}}`)
	served, live = r.svc.SteerSend(otherFrame)
	if served || !live {
		t.Fatalf("SteerSend on awake non-Node-less turn = (%v, %v), want (false, true)", served, live)
	}
}

// A steer that missed the turn's end runs on the chat's own model, or on the
// one standing in for it, and then says so: the chat is not moved to it.
func TestLocalFollowUpFrameModel(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, model TEXT);
		INSERT INTO chat_threads VALUES ('own', 'p:own'), ('dead', 'p:dead'), ('none', NULL);`)
	s := &Service{ctl: &Controls{DB: func() *sql.DB { return db }}}
	want := func(id, exp string) {
		t.Helper()
		if got := string(s.localFollowUpFrame(context.Background(), id)); got != exp {
			t.Errorf("%s: frame %s, want %s", id, got, exp)
		}
	}
	const tail = `"userMessage":null,"source":"steering-followup","goSettle":true}}`
	want("dead", `{"type":"generate_response","data":{"threadId":"dead","model":"p:dead",`+tail)
	s.ctl.TurnModel = func(_ context.Context, id string) (string, bool) {
		if id == "dead" {
			return "p:other", true
		}
		return "p:own", false
	}
	want("own", `{"type":"generate_response","data":{"threadId":"own","model":"p:own",`+tail)
	want("dead", `{"type":"generate_response","data":{"threadId":"dead","model":"p:other","standInModel":true,`+tail)
	want("none", "")
}
