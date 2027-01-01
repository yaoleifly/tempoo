package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/ledger"
)

func TestMessageUpdatedForAbsentRowKeepsEarlyDeltas(t *testing.T) {
	a := &App{states: map[string]*threadState{}}
	ts := a.state("t1")
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "t1"}}

	// Delta arrives before message_added (dropped).
	a.onDeltas("t1", "m1", []api.Delta{{Type: "text_append", Seq: 2, PartIndex: 0, Text: "tail"}})
	if len(ts.early["m1"]) != 1 {
		t.Fatalf("expected 1 early delta, got %d", len(ts.early["m1"]))
	}

	// Throttled message_updated arrives for absent row: must NOT consume ts.early or allocate ts.accs["m1"].
	a.onMessage(api.Message{
		ID:       "m1",
		ThreadID: "t1",
		Message:  api.UIMessage{ID: "m1", Role: "assistant", Parts: []api.Part{{Type: "text", Text: "head"}}},
	}, false)
	if len(ts.early["m1"]) != 1 {
		t.Fatalf("message_updated for absent row swallowed ts.early: len=%d", len(ts.early["m1"]))
	}
	if ts.accs["m1"] != nil {
		t.Fatal("message_updated for absent row leaked accumulator")
	}
}

func TestZombieGeneratingClearedByErrorAndSnapshot(t *testing.T) {
	a := &App{
		states:     map[string]*threadState{},
		generating: map[string]bool{"t1": true, "t2": true},
		unread:     map[string]bool{},
	}
	ts1 := a.state("t1")
	ts1.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "t1"}}
	a.handleEvent(api.Event{
		Type: "generation_error",
		Data: json.RawMessage(`{"threadId":"t1","error":"boom"}`),
	})
	if a.generating["t1"] {
		t.Fatal("expected generation_error to clear a.generating[t1]")
	}

	// Authoritative snapshot with IsGenerating=false requested after lastStreamAt heals zombie flag.
	ts2 := a.state("t2")
	ts2.entryFence = 100
	ts2.lastStreamAt = time.UnixMilli(200)
	ts2.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "t2"}}
	a.applySnapshot(ts2, &api.ThreadWithMessages{
		Thread:   api.Thread{ID: "t2", IsGenerating: false},
		Messages: []api.Message{{ID: "m1", ThreadID: "t2", Message: api.UIMessage{ID: "m1", Role: "assistant"}}},
	}, 300)
	if a.generating["t2"] {
		t.Fatal("expected authoritative IsGenerating=false snapshot to heal zombie a.generating[t2]")
	}
}

func TestSplitSwapPreservesPerPaneY2State(t *testing.T) {
	a := &App{current: "t1", y2: y2State{thread: "t1", waitAsked: time.Unix(100, 0)}}
	pc := &cvSplitPane{y2: y2State{thread: "t2", waitAsked: time.Unix(200, 0)}}

	a.cvSplitSwap(pc, "t2")
	a.y2Sync()
	if a.y2.thread != "t2" || !a.y2.waitAsked.Equal(time.Unix(200, 0)) {
		t.Fatalf("split pane y2 was wiped: %+v", a.y2)
	}
	a.cvSplitSwap(pc, "t1")
	a.y2Sync()
	if a.y2.thread != "t1" || !a.y2.waitAsked.Equal(time.Unix(100, 0)) {
		t.Fatalf("main pane y2 was wiped: %+v", a.y2)
	}
}

func TestNextOptimisticIDMonotonic(t *testing.T) {
	a := nextOptimisticID()
	b := nextOptimisticID()
	if a == b || !ledger.IsOptimistic(a) || !ledger.IsOptimistic(b) {
		t.Fatalf("expected distinct optimistic IDs, got %q and %q", a, b)
	}
}
