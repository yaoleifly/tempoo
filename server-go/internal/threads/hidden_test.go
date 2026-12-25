package threads

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// laneEvents are the frames a room member's turn makes in its lane.
var laneEvents = []struct{ typ, data string }{
	{"thread_created", `{"id":"lane1","title":"Room lane · Alma · All","metadata":{"teamChannel":true,"botLane":{"botId":"alma","roomThreadId":"room"}}}`},
	{"thread_updated", `{"id":"lane1","title":"Room lane · Alma · All","metadata":{"teamChannel":true,"botLane":{"botId":"alma","roomThreadId":"room"}}}`},
	{"thread_generating", `{"id":"lane1","isGenerating":true}`},
	{"title_generating", `{"id":"lane1"}`},
	{"title_generated", `{"id":"lane1","title":"Room"}`},
	{"message_added", `{"id":"m1","threadId":"lane1","message":{"role":"user"}}`},
	{"message_delta", `{"messageId":"m1","deltas":[{"threadId":"other"}],"threadId":"lane1"}`},
	{"context_usage_update", `{"threadId":"lane1","used":1}`},
	{"generation_completed", `{"threadId":"lane1","messageId":"m1"}`},
	{"thread_generating", `{"id":"lane1","isGenerating":false}`},
}

type heardFrames struct {
	mu sync.Mutex
	fs []string
}

func (h *heardFrames) add(f []byte) { h.mu.Lock(); h.fs = append(h.fs, string(f)); h.mu.Unlock() }
func (h *heardFrames) lane() (n int, completed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, f := range h.fs {
		if strings.Contains(f, `"lane1"`) {
			n++
			completed = completed || strings.HasPrefix(f, `{"type":"generation_completed"`)
		}
	}
	return n, completed
}

// yetone, 2026-12-24: 「这种 thread 不应该显示出来」. A room member's hidden
// lane reached the phones through thread_updated. None of a lane's frames
// goes out to a client, with Node idle and with Node awake; the server's own
// observers (the bots' orchestrator) hear every one of them.
func TestHiddenThreadFramesStayInTheServer(t *testing.T) {
	r := newLocalHubRig(t)
	heard := &heardFrames{}
	r.svc.OnBroadcast = heard.add
	r.svc.HiddenThread = func(id string) bool { return id == "lane1" }
	c := r.dial()
	if got := read(t, c); !strings.HasPrefix(got, `{"type":"generating_snapshot"`) {
		t.Fatalf("first frame %s", got)
	}
	next := func(want string) {
		t.Helper()
		if got := read(t, c); !strings.HasPrefix(got, want) {
			t.Fatalf("the client got %s\nwant %s…", got, want)
		}
	}

	// Node idle.
	for _, e := range laneEvents {
		v, err := jsonx.Parse([]byte(e.data))
		if err != nil {
			t.Fatal(err)
		}
		r.svc.IdleSync(e.typ, v)
	}
	r.svc.IdleSync("thread_updated", map[string]any{"id": "room"})
	next(`{"type":"thread_updated","data":{"id":"room"}`)
	if n, done := heard.lane(); n != len(laneEvents) || !done {
		t.Fatalf("the server heard %d of the lane's %d frames (completed %v)", n, len(laneEvents), done)
	}
	// A client that got hold of the lane before drops it.
	r.svc.IdleSync("thread_deleted", map[string]any{"id": "lane1"})
	next(`{"type":"thread_deleted","data":{"id":"lane1"}`)

	// Node awake.
	heard.mu.Lock()
	heard.fs = nil
	heard.mu.Unlock()
	r.svc.Demand("test")
	r.ready()
	up := <-r.node.conns
	write := func(f string) {
		t.Helper()
		if err := up.Write(context.Background(), websocket.MessageText, []byte(f)); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range laneEvents {
		write(`{"type":"` + e.typ + `","data":` + e.data + `,"timestamp":"2026-12-24T12:33:00.000Z"}`)
	}
	write(`{"type":"thread_updated","data":{"id":"room","n":2}}`)
	next(`{"type":"thread_updated","data":{"id":"room","n":2}`)
	if n, done := heard.lane(); n != len(laneEvents) || !done {
		t.Fatalf("awake: the server heard %d of the lane's %d frames (completed %v)", n, len(laneEvents), done)
	}
	write(`{"type":"thread_deleted","data":{"id":"lane1"}}`)
	next(`{"type":"thread_deleted","data":{"id":"lane1"}`)
}

func TestHiddenFrame(t *testing.T) {
	s := &Service{HiddenThread: func(id string) bool { return id == "lane1" }}
	for f, want := range map[string]bool{
		`{"type":"thread_updated","data":{"id":"lane1"}}`:                                          true,
		`{"type":"message_added","data":{"id":"m","threadId":"lane1"}}`:                            true,
		`{"type":"message_added","data":{"message":{"threadId":"x","id":"y"},"threadId":"lane1"}}`: true,
		`{"type":"message_added","data":{"id":"m","threadId":"t1","text":"lane1"}}`:                false,
		`{"type":"message_added","data":{"id":"m","threadId":"t1","quoted":{"threadId":"lane1"}}}`: false,
		`{"type":"thread_deleted","data":{"id":"lane1"}}`:                                          false,
		`{"type":"thread_updated","data":{"id":7}}`:                                                false,
		`{"type":"sync","data":null}`:                                                              false,
		`{"type":"sync"}`:                                                                          false,
		`["lane1"]`:                                                                                false,
		`{"type":"thread_updated","data":{"id"`:                                                    false,
		`{"type":"room_state_changed","data":{"roomThreadId":"room","thinkingBotIds":["lane1"]}}`:  false,
	} {
		if got := s.hiddenFrame([]byte(f)); got != want {
			t.Errorf("%s: hidden %v, want %v", f, got, want)
		}
	}
	if (&Service{}).hiddenFrame([]byte(`{"type":"thread_updated","data":{"id":"lane1"}}`)) {
		t.Error("nothing is hidden without HiddenThread")
	}
}

// A client that connects while a room thinks is told of the room, not of
// the lanes that generate for it.
func TestHiddenThreadsLeaveTheSnapshot(t *testing.T) {
	s := &Service{HiddenThread: func(id string) bool { return id == "lane1" }}
	for in, want := range map[string]string{
		`{"type":"generating_snapshot","data":{"ids":["room","lane1","t2"],"compacting":["lane1"],"subagents":["lane1","t2"]}}`: `{"type":"generating_snapshot","data":{"ids":["room","t2"],"compacting":[],"subagents":["t2"]}}`,
		`{"type":"generating_snapshot","data":{"ids":["room"],"compacting":[]}}`:                                                `{"type":"generating_snapshot","data":{"ids":["room"],"compacting":[]}}`,
		`{"type":"thread_updated","data":{"ids":["lane1"]}}`:                                                                    `{"type":"thread_updated","data":{"ids":["lane1"]}}`,
	} {
		if got := string(s.shownSnapshot([]byte(in))); got != want {
			t.Errorf("got %s\nwant %s", got, want)
		}
	}

	r := newLocalHubRig(t)
	reg := &genreg.Registry{}
	reg.NodeSet("lane1")
	reg.NodeSet("room")
	r.svc.ctl.Gen = reg
	r.svc.HiddenThread = s.HiddenThread
	if got := read(t, r.dial()); got != `{"type":"generating_snapshot","data":{"ids":["room"],"compacting":[]}}` {
		t.Fatalf("idle snapshot %s", got)
	}
}

// A chat beside a coding agent's session is opened from there and listed
// nowhere: its row reaches no client (a phone lists any row it is sent), a
// change says only that it is to be read again, and its turns go out as any
// chat's, with Node idle and with Node awake.
func TestUnlistedRowsStayInTheServer(t *testing.T) {
	r := newLocalHubRig(t)
	heard := &heardFrames{}
	r.svc.OnBroadcast = heard.add
	r.svc.UnlistedThread = func(id string) bool { return id == "lane1" }
	c := r.dial()
	read(t, c) // the snapshot
	events := []struct{ typ, data, want string }{
		{"thread_created", `{"id":"lane1","title":"Why","metadata":{"sideChat":{"pane":"p"}}}`, ""},
		{"thread_updated", `{"id":"lane1","title":"Why","metadata":{"sideChat":{"pane":"p"}}}`, `{"type":"thread_messages_reloaded","data":{"threadId":"lane1"}`},
		{"thread_generating", `{"id":"lane1","isGenerating":true}`, `{"type":"thread_generating","data":{"id":"lane1"`},
		{"message_added", `{"id":"m1","threadId":"lane1","message":{"role":"user"}}`, `{"type":"message_added","data":{"id":"m1"`},
		{"generation_completed", `{"threadId":"lane1","messageId":"m1"}`, `{"type":"generation_completed","data":{"threadId":"lane1"`},
		{"thread_updated", `{"id":"t2","title":"lane1"}`, `{"type":"thread_updated","data":{"id":"t2"`},
		{"thread_deleted", `{"id":"lane1"}`, `{"type":"thread_deleted","data":{"id":"lane1"}`},
	}
	expect := func(how string) {
		t.Helper()
		for _, e := range events {
			if e.want == "" {
				continue
			}
			if got := read(t, c); !strings.HasPrefix(got, e.want) {
				t.Fatalf("%s: the client got %s\nwant %s…", how, got, e.want)
			}
		}
		if n, done := heard.lane(); n != len(events) || !done {
			t.Fatalf("%s: the server heard %d of %d frames (completed %v)", how, n, len(events), done)
		}
	}
	for _, e := range events {
		v, err := jsonx.Parse([]byte(e.data))
		if err != nil {
			t.Fatal(err)
		}
		r.svc.IdleSync(e.typ, v)
	}
	expect("Node idle")

	heard.mu.Lock()
	heard.fs = nil
	heard.mu.Unlock()
	r.svc.Demand("test")
	r.ready()
	up := <-r.node.conns
	for _, e := range events {
		f := `{"type":"` + e.typ + `","data":` + e.data + `,"timestamp":"2026-12-25T12:33:00.000Z"}`
		if err := up.Write(context.Background(), websocket.MessageText, []byte(f)); err != nil {
			t.Fatal(err)
		}
	}
	expect("Node awake")
}
