package turns

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// TestG453InjectParts: send-photo's parts reach only the Node-less turn
// streaming the named message, and queue after what it already holds.
func TestG453InjectParts(t *testing.T) {
	t.Setenv("ALMA_NODE_GEN_LOCAL_BRIDGE", "")
	if !localBridgeInGo() {
		t.Skip("local rows off in this build")
	}
	live := &turn{p: &nodebridge.TurnPrepareResponse{ThreadID: "th", NodeLess: true}, storageID: "m1"}
	r := &Runner{turns: map[string]*turn{
		"node": {p: &nodebridge.TurnPrepareResponse{ThreadID: "nd"}, storageID: "m9"},
		"go":   live,
	}}
	if id, ok := r.NodeLessTurn("th"); !ok || id != "m1" {
		t.Fatalf("NodeLessTurn(th) = %q %v", id, ok)
	}
	if _, ok := r.NodeLessTurn("nd"); ok {
		t.Fatal("a Node turn taken for Go's")
	}
	if _, ok := r.NodeLessTurn("none"); ok {
		t.Fatal("a thread with no turn")
	}
	photo := json.RawMessage(`[{"afterToolCallId":"call-1","part":{"type":"file","filename":"a.png","mediaType":"image/png","url":"u"}},{"afterToolCallId":"call-1","part":{"type":"text","text":"look"}}]`)
	if r.InjectParts("th", "m2", photo) {
		t.Fatal("another message took it")
	}
	if r.InjectParts("nd", "m9", photo) {
		t.Fatal("a Node turn took it")
	}
	if r.InjectParts("th", "m1", json.RawMessage(`null`)) {
		t.Fatal("nothing to queue")
	}
	if !r.InjectParts("th", "m1", photo) {
		t.Fatal("the streaming message refused it")
	}
	if !r.InjectParts("th", "m1", json.RawMessage(`[{"afterToolCallId":null,"part":{"type":"text","text":"end"}}]`)) {
		t.Fatal("second injection refused")
	}
	got, _ := json.Marshal(live.getInjected())
	want := `[{"afterToolCallId":"call-1","part":{"type":"file","filename":"a.png","mediaType":"image/png","url":"u"}},{"afterToolCallId":"call-1","part":{"type":"text","text":"look"}},{"afterToolCallId":null,"part":{"type":"text","text":"end"}}]`
	if string(got) != want {
		t.Fatalf("queued %s\nwant %s", got, want)
	}

	// past the stream: the finalize window, a stop, an abort, streamDone, retry retake
	for _, end := range []func(){
		func() { live.finWin = make(chan struct{}) },
		func() { live.finWin, live.stopClaimed = nil, true },
		func() { live.stopClaimed, live.aborted = false, true },
		func() { live.aborted, live.streamDone = false, true },
		func() { live.streamDone, live.retakenBy = false, "tu2" },
	} {
		end()
		if _, ok := r.NodeLessTurn("th"); ok {
			t.Error("a turn past its stream offered")
		}
		if r.InjectParts("th", "m1", photo) {
			t.Error("a turn past its stream took it")
		}
	}
	t.Setenv("ALMA_NODE_GEN_LOCAL_BRIDGE", "1")
	live.retakenBy = ""
	if _, ok := r.NodeLessTurn("th"); ok {
		t.Error("taken with the local bridge off")
	}
}

// TestAwaitLiveRowAndBubbleSwitch: AwaitLiveRow waits until the live turn's
// first row commits for both Node-less and Node-prepared Go turns, and
// setBubbleID switches storageID under t.mu with a fresh firstRow gate.
func TestAwaitLiveRowAndBubbleSwitch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	goTurn := &turn{ctx: ctx, p: &nodebridge.TurnPrepareResponse{TurnID: "g1", ThreadID: "th", NodeLess: true}, storageID: "th--m1", firstRow: make(chan struct{})}
	bridged := &turn{ctx: ctx, p: &nodebridge.TurnPrepareResponse{TurnID: "b1", ThreadID: "th2"}, storageID: "th2--m1", firstRow: make(chan struct{})}
	r := &Runner{turns: map[string]*turn{"g1": goTurn, "b1": bridged}}

	done := make(chan struct{})
	go func() {
		r.AwaitLiveRow(context.Background(), "th", "th--m1")
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("AwaitLiveRow returned before firstRowDone")
	case <-time.After(40 * time.Millisecond):
	}
	goTurn.firstRowDone()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("AwaitLiveRow did not wake after firstRowDone")
	}

	// Bridged (Node-prepared) Go turns are also awaited.
	done2 := make(chan struct{})
	go func() {
		r.AwaitLiveRow(context.Background(), "th2", "th2--m1")
		close(done2)
	}()
	select {
	case <-done2:
		t.Fatal("AwaitLiveRow returned before bridged firstRowDone")
	case <-time.After(40 * time.Millisecond):
	}
	bridged.firstRowDone()
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("AwaitLiveRow did not wake for bridged turn")
	}

	// Steering fold / ACP continuation resets firstRow for the new bubble.
	goTurn.setBubbleID("th--m2", "m2")
	if id, ok := r.NodeLessTurn("th"); !ok || id != "th--m2" {
		t.Fatalf("after setBubbleID: %q %v", id, ok)
	}
	done3 := make(chan struct{})
	go func() {
		r.AwaitLiveRow(context.Background(), "th", "th--m2")
		close(done3)
	}()
	select {
	case <-done3:
		t.Fatal("AwaitLiveRow did not wait for bubble 2's firstRow")
	case <-time.After(40 * time.Millisecond):
	}
	goTurn.firstRowDone()
	select {
	case <-done3:
	case <-time.After(time.Second):
		t.Fatal("AwaitLiveRow did not wake for bubble 2")
	}
}

// StreamingTurn: only while a turn here streams the thread's reply and will
// still save it.
func TestStreamingTurn(t *testing.T) {
	live := &turn{p: &nodebridge.TurnPrepareResponse{ThreadID: "th"}, storageID: "m1"}
	r := &Runner{turns: map[string]*turn{"a": {p: &nodebridge.TurnPrepareResponse{ThreadID: "new"}}, "b": live}}
	if !r.StreamingTurn("th") {
		t.Fatal("a streaming turn")
	}
	if r.StreamingTurn("new") || r.StreamingTurn("none") || r.StreamingTurn("") || (*Runner)(nil).StreamingTurn("th") {
		t.Fatal("no reply to save there")
	}
	for name, set := range map[string]func(*turn, bool){
		"aborted":  func(t *turn, on bool) { t.aborted = on },
		"stopping": func(t *turn, on bool) { t.stopClaimed = on },
		"ended":    func(t *turn, on bool) { t.streamDone = on },
	} {
		if set(live, true); r.StreamingTurn("th") {
			t.Errorf("%s: still taken for streaming", name)
		}
		set(live, false)
	}
}
