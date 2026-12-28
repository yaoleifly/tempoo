package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func setTestClock(t *testing.T, fn func() int64) {
	t.Helper()
	prev := nowMsFn
	nowMsFn = fn
	t.Cleanup(func() { nowMsFn = prev })
}

// Secondary windows (nw_window.go) and remote-computer chats (rc_host.go) are
// separate *App instances where gb1MainApp points to the primary window. Their
// loading watchdog must still arm via gb1Frame, retry on errors, surface Retry
// after patience, recover when the server answers, and stop on Close.
func TestGb1WatchRunsOnSecondaryAndRemoteApps(t *testing.T) {
	prevMain := gb1MainApp.Load()
	primary := New()
	gb1MainApp.Store(primary)
	t.Cleanup(func() {
		gb1MainApp.Store(prevMain)
		primary.Close()
	})

	var fail atomic.Bool
	fail.Store(true)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("content-type", "application/json")
		if fail.Load() {
			w.WriteHeader(500)
			w.Write([]byte(`{"error":"Failed to get thread: secondary boom"}`))
			return
		}
		json.NewEncoder(w).Encode(api.ThreadWithMessages{
			Thread:   api.Thread{ID: "T", Title: "Recovered"},
			Messages: []api.Message{{ID: "m1", ThreadID: "T", Message: api.UIMessage{ID: "m1", Role: "user", Parts: []api.Part{{Type: "text", Text: "hello"}}}}},
		})
	}))
	defer srv.Close()

	secondary, posted := watchApp(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	secondary.ctx, secondary.cancel = ctx, cancel
	defer secondary.Close()

	secondary.openThread("T")
	// Arm through gb1Frame (as View -> shortcuts does), NOT direct gb1Watch.
	secondary.gb1Frame()

	ts := secondary.states["T"]
	drain(posted, 700*time.Millisecond, func() bool { return ts.gaveUp })
	if !ts.slow || !ts.gaveUp {
		t.Fatalf("secondary App watchdog did not run via gb1Frame: slow=%v gaveUp=%v hits=%d", ts.slow, ts.gaveUp, hits.Load())
	}
	if n := hits.Load(); n < 2 {
		t.Fatalf("expected watchdog retries on secondary App, got %d hits", n)
	}
	if d := chatLoadDetail(ts); !strings.Contains(d, "secondary boom") {
		t.Fatalf("unexpected load detail %q", d)
	}

	// Server recovers and user clicks Retry: thread loads.
	fail.Store(false)
	secondary.retryThreadLoad("T")
	drain(posted, 500*time.Millisecond, func() bool { return ts.data != nil })
	if ts.data == nil || len(ts.data.Messages) != 1 || ts.gaveUp || ts.err != "" {
		t.Fatalf("secondary App did not recover on Retry: data=%v gaveUp=%v err=%q", ts.data, ts.gaveUp, ts.err)
	}

	// Closing a secondary App with an active watchdog stops future ticks.
	fail.Store(true)
	secondary.openThread("T2")
	secondary.gb1Frame()
	drain(posted, 40*time.Millisecond, nil)
	secondary.Close()
	afterClose := hits.Load()
	drain(posted, 150*time.Millisecond, nil)
	if hits.Load() > afterClose+1 {
		t.Fatalf("watchdog kept firing after Close: before=%d after=%d", afterClose, hits.Load())
	}
}

// Rapid same-ms re-entry (requestedAt == *lastApplied) and wall-clock
// step-backs must never leave a thread blocked by ledger.Block, while a
// pre-entry fetch stamped before openThread is still rejected by entryFence.
func TestThreadLoadRapidSameMsAndClockStepBack(t *testing.T) {
	now := int64(1_800_000_000_000)
	setTestClock(t, func() int64 { return now })

	var respCount atomic.Int32
	gate := make(chan chan struct{}, 8)
	arrived := make(chan int32, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := respCount.Add(1)
		ch := <-gate
		arrived <- n
		if ch != nil {
			select {
			case <-ch:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("content-type", "application/json")
		msgText := "v" + string(rune('0'+n))
		json.NewEncoder(w).Encode(api.ThreadWithMessages{
			Thread: api.Thread{ID: "T", Title: "Thread"},
			Messages: []api.Message{{
				ID: "m" + string(rune('0'+n)), ThreadID: "T",
				Message: api.UIMessage{ID: "m" + string(rune('0'+n)), Role: "user", Parts: []api.Part{{Type: "text", Text: msgText}}},
			}},
		})
	}))
	defer srv.Close()

	a, posted := watchApp(t, srv)

	// 1. Initial openThread + fetch completes at the exact same millisecond.
	gate <- nil
	a.openThread("T")
	<-arrived
	ts := a.states["T"]
	drain(posted, 500*time.Millisecond, func() bool { return ts.data != nil })
	if ts.data == nil || ts.lastApplied == nil {
		t.Fatalf("initial fetch did not apply: data=%v lastApplied=%v", ts.data, ts.lastApplied)
	}
	firstApplied := *ts.lastApplied

	// 2. Rapid re-entry in the EXACT same ms (simulating leave + re-enter where
	// ts.data was cleared or reloaded): must reconcile, NOT collide with lastApplied.
	ts.data = nil
	gate <- nil
	a.openThread("T")
	<-arrived
	drain(posted, 500*time.Millisecond, func() bool { return ts.data != nil })
	if ts.data == nil || len(ts.data.Messages) != 1 || ts.data.Messages[0].ID != "m2" {
		t.Fatalf("same-ms re-entry did not reconcile: data=%+v", ts.data)
	}
	if ts.lastApplied == nil || *ts.lastApplied <= firstApplied {
		t.Fatalf("lastApplied did not advance: first=%d now=%v", firstApplied, ts.lastApplied)
	}

	// 3. Pre-entry in-flight fetch vs newer entry fetch (same ms): pre-entry
	// fetch must still be rejected by entryFence when it lands after openThread.
	ts.data = nil
	holdPre := make(chan struct{})
	preClosed := false
	defer func() {
		if !preClosed {
			close(holdPre)
		}
	}()
	gate <- holdPre // fetch #3 (pre-entry)
	a.fetchThread("T")
	<-arrived
	preStamp := ts.fetchReqAt

	// Now user re-enters the thread in the same ms -> raises entryFence >= preStamp.
	holdNew := make(chan struct{})
	newClosed := false
	defer func() {
		if !newClosed {
			close(holdNew)
		}
	}()
	gate <- holdNew // fetch #4 (post-entry)
	a.openThread("T")
	<-arrived
	if ts.entryFence < preStamp {
		t.Fatalf("entryFence %d did not fence pre-entry stamp %d", ts.entryFence, preStamp)
	}

	// Release pre-entry fetch first: must be blocked (ts.data stays nil).
	preClosed = true
	close(holdPre)
	drain(posted, 200*time.Millisecond, func() bool { return ts.fetching == 1 })
	if ts.data != nil {
		t.Fatalf("pre-entry fetch bypassed entryFence: data=%+v", ts.data)
	}

	// Release post-entry fetch: must reconcile cleanly.
	newClosed = true
	close(holdNew)
	drain(posted, 500*time.Millisecond, func() bool { return ts.data != nil })
	if ts.data == nil || len(ts.data.Messages) != 1 || ts.data.Messages[0].ID != "m4" {
		t.Fatalf("post-entry fetch did not reconcile: data=%+v", ts.data)
	}

	// 4. Wall-clock step-back: clock jumps 5s backwards; openThread + fetchThread
	// must still reconcile AND a live write after fetch starts must survive.
	now -= 5_000
	ts.data = nil
	holdBack := make(chan struct{})
	backClosed := false
	defer func() {
		if !backClosed {
			close(holdBack)
		}
	}()
	gate <- holdBack // fetch #5
	a.openThread("T")
	<-arrived
	// Live write arrives while fetch #5 is in flight (clock still stepped back).
	a.onMessage(api.Message{
		ID: "live1", ThreadID: "T",
		Message: api.UIMessage{ID: "live1", Role: "user", Parts: []api.Part{{Type: "text", Text: "live"}}},
	}, true)
	backClosed = true
	close(holdBack)
	drain(posted, 500*time.Millisecond, func() bool { return ts.fetching == 0 })
	if ts.data == nil {
		t.Fatal("clock step-back fetch did not apply")
	}
	var gotIDs []string
	for _, m := range ts.data.Messages {
		gotIDs = append(gotIDs, m.ID)
	}
	if len(gotIDs) != 2 || gotIDs[0] != "m5" || gotIDs[1] != "live1" {
		t.Fatalf("clock step-back reconcile lost live write or snapshot: %v", gotIDs)
	}
}

// When applySnapshot hits ledger.Block while ts.data == nil and nothing else
// is in flight for the current thread, it must schedule a bounded recovery
// fetch instead of leaving the thread blank forever.
func TestApplySnapshotBlockSchedulesBoundedRecovery(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(api.ThreadWithMessages{
			Thread: api.Thread{ID: "T", Title: "Recovered"},
			Messages: []api.Message{{
				ID: "m1", ThreadID: "T",
				Message: api.UIMessage{ID: "m1", Role: "assistant", Parts: []api.Part{{Type: "text", Text: "ok"}}},
			}},
		})
	}))
	defer srv.Close()

	a, posted := watchApp(t, srv)
	a.current = "T"
	ts := a.state("T")
	ts.entryFence = nowMs() + 10_000

	// If another fetch is already in flight, Block must NOT duplicate it.
	ts.fetching = 1
	staleSnap := &api.ThreadWithMessages{Thread: api.Thread{ID: "T", Title: "Stale"}}
	a.applySnapshot(ts, staleSnap, ts.entryFence-1)
	if ts.blockRetries != 0 || ts.fetching != 1 {
		t.Fatalf("Block scheduled duplicate fetch while fetching=1: retries=%d fetching=%d", ts.blockRetries, ts.fetching)
	}

	// With fetching == 0 and data == nil, Block schedules recovery fetch which lands.
	ts.fetching = 0
	a.applySnapshot(ts, staleSnap, ts.entryFence-1)
	if ts.blockRetries != 1 {
		t.Fatalf("expected blockRetries=1, got %d", ts.blockRetries)
	}
	drain(posted, 500*time.Millisecond, func() bool { return ts.data != nil })
	if ts.data == nil || len(ts.data.Messages) != 1 || ts.blockRetries != 0 {
		t.Fatalf("recovery fetch did not populate thread or reset retries: data=%v retries=%d", ts.data, ts.blockRetries)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 recovery request, got %d", hits.Load())
	}

	// Bounded cap: repeated synthetic Blocks stop at maxBlockRecoveryRetries.
	ts.data = nil
	ts.fetching = 0
	ts.entryFence = nowMs() + 100_000
	a.client = api.NewClient("http://127.0.0.1:1") // won't complete synchronously
	for range maxBlockRecoveryRetries + 4 {
		ts.fetching = 0
		a.applySnapshot(ts, staleSnap, ts.entryFence-1)
	}
	if ts.blockRetries != maxBlockRecoveryRetries {
		t.Fatalf("blockRetries=%d, want cap %d", ts.blockRetries, maxBlockRecoveryRetries)
	}
}

// An empty non-nil ts.data shell (e.g. after creation or failed refetch) with
// ts.err != "" and fetching == 0 must surface the error + Retry UI instead of
// rendering a silent blank chat pane.
func TestThreadLoadEmptyShellSurfacesErrorAndRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		json.NewEncoder(w).Encode(api.ThreadWithMessages{
			Thread: api.Thread{ID: "t1", Title: "Loaded"},
			Messages: []api.Message{{
				ID: "m1", ThreadID: "t1",
				Message: api.UIMessage{ID: "m1", Role: "user", Parts: []api.Part{{Type: "text", Text: "restored history"}}},
			}},
		})
	}))
	defer srv.Close()

	a, ts := liveApp()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.connected = true

	// Clean empty shell (no error): must NOT show load error UI.
	if a.chatShowsLoadState(ts) {
		t.Fatal("clean empty shell should not show load error state")
	}

	// Failed fetch on empty shell while generating: must NOT show load error UI.
	ts.err = "Failed to get thread: db busy"
	a.generating["t1"] = true
	if a.chatShowsLoadState(ts) {
		t.Fatal("generating thread should not show load error state")
	}
	delete(a.generating, "t1")

	// Failed fetch on empty shell with fetching == 0: MUST render error + Retry.
	if !a.chatShowsLoadState(ts) {
		t.Fatal("empty shell with ts.err and fetching==0 must show load error state")
	}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if !tt.HasText("Couldn't load this conversation") {
		t.Fatalf("missing load error title; texts=%v", tt.Texts())
	}
	if !tt.HasText("db busy") {
		t.Fatalf("missing load error detail; texts=%v", tt.Texts())
	}
	if !tt.HasText("Retry") {
		t.Fatalf("missing Retry button; texts=%v", tt.Texts())
	}

	// Clicking Retry clears the empty shell + error and reloads messages.
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry: %v", err)
	}
	if ts.err != "" || ts.data != nil {
		t.Fatalf("Retry did not reset empty shell: err=%q data=%v", ts.err, ts.data)
	}
	drain(posted, 500*time.Millisecond, func() bool { return ts.data != nil })
	if ts.data == nil || len(ts.data.Messages) != 1 {
		t.Fatalf("Retry did not load thread messages: data=%+v", ts.data)
	}
	tt.Frame()
	if !tt.HasText("restored history") {
		t.Fatalf("restored message not rendered; texts=%v", tt.Texts())
	}

	// Loaded thread with messages + later background fetch error: NEVER hide messages.
	ts.err = "transient error"
	if a.chatShowsLoadState(ts) {
		t.Fatal("thread with loaded messages must not be replaced by load error UI")
	}
}

// A failed DELETE must lift the optimistic tombstone so the authoritative
// fetch restores the row: both when the failure arrives before the 750ms
// smoke finishes (so the smoke timer must not drop it a second later) and
// when the failure arrives after the smoke already dropped it.
func TestDeleteFailureRestoresMessage(t *testing.T) {
	for _, slow := range []bool{false, true} {
		name := "before-smoke-finishes"
		if slow {
			name = "after-smoke-finished"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
			gate := make(chan struct{})
			var gateOnce sync.Once
			openGate := func() { gateOnce.Do(func() { close(gate) }) }
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "application/json")
				switch {
				case r.Method == http.MethodDelete && r.URL.Path == "/api/messages/m1":
					if slow {
						<-gate
					}
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"error":"delete refused"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/threads/T":
					_ = json.NewEncoder(w).Encode(api.ThreadWithMessages{
						Thread: api.Thread{ID: "T", Title: "t"},
						Messages: []api.Message{
							{ID: "m1", ThreadID: "T", Message: api.UIMessage{ID: "m1", Role: "user", Parts: []api.Part{{Type: "text", Text: "keep me"}}}},
							{ID: "m2", ThreadID: "T", Message: api.UIMessage{ID: "m2", Role: "assistant", Parts: []api.Part{{Type: "text", Text: "reply"}}}},
						},
					})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			defer openGate()

			a, posted := watchApp(t, srv)
			ts := a.state("T")
			a.openThread("T")
			drain(posted, 2*time.Second, func() bool { return ts.data != nil && len(ts.data.Messages) == 2 })
			if ts.data == nil || len(ts.data.Messages) != 2 {
				t.Fatalf("initial load: %+v", ts.data)
			}

			a.deleteMessage("T", "m1")
			if !ts.ledger.IsTombstoned("m1") || !a.mpSmoking("m1") {
				t.Fatal("optimistic delete did not start tombstone and smoke")
			}

			hasM1 := func() bool {
				if ts.data == nil {
					return false
				}
				for _, m := range ts.data.Messages {
					if m.ID == "m1" {
						return true
					}
				}
				return false
			}

			if slow {
				// Let the 750ms smoke timer fire and drop m1 while DELETE is still pending.
				drain(posted, 850*time.Millisecond, nil)
				openGate()
				if hasM1() || !ts.ledger.IsTombstoned("m1") {
					t.Fatalf("expected m1 dropped and still tombstoned before slow DELETE failed: present=%v tombstoned=%v", hasM1(), ts.ledger.IsTombstoned("m1"))
				}
			}

			drain(posted, 2*time.Second, func() bool { return hasM1() && !ts.ledger.IsTombstoned("m1") })
			if !hasM1() || ts.ledger.IsTombstoned("m1") {
				t.Fatalf("failed DELETE did not restore m1: present=%v tombstoned=%v", hasM1(), ts.ledger.IsTombstoned("m1"))
			}
			if a.mpSmoking("m1") {
				t.Fatal("failed DELETE left m1 smoking")
			}

			// Past the old smoke deadline, the cancelled smoke must not drop m1 again.
			drain(posted, 900*time.Millisecond, nil)
			if !hasM1() || ts.ledger.IsTombstoned("m1") {
				t.Fatalf("m1 vanished again after smoke window: present=%v tombstoned=%v", hasM1(), ts.ledger.IsTombstoned("m1"))
			}
		})
	}
}

// halfReplyServer answers a thread's read with its whole reply, after failing
// the first failures of them.
func halfReplyServer(t *testing.T, failures int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		if !strings.HasPrefix(r.URL.Path, "/api/threads/") {
			w.Write([]byte(`[]`))
			return
		}
		if hits.Add(1) <= failures {
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte(`{"error":"the other computer didn't answer"}`))
			return
		}
		json.NewEncoder(w).Encode(api.ThreadWithMessages{
			Thread:   api.Thread{ID: "T", Title: "T"},
			Messages: []api.Message{replyRow("the whole reply")},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func replyRow(text string) api.Message {
	return api.Message{ID: "m1", ThreadID: "T", Message: api.UIMessage{ID: "m1", Role: "assistant", Parts: []api.Part{{Type: "text", Text: text}}}}
}

func quickReadAgain(t *testing.T) {
	t.Helper()
	first, longest := readAgainFirst, readAgainMax
	readAgainFirst, readAgainMax = 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { readAgainFirst, readAgainMax = first, longest })
}

func shownReply(ts *threadState) string {
	if ts.data == nil || len(ts.data.Messages) == 0 {
		return ""
	}
	return ts.data.Messages[0].Message.Parts[0].Text
}

// The rest of a reply came while the connection to the other computer was down,
// and the read that follows the reconnect fails too: it is asked for again, and
// the half on screen becomes the whole (Discord: watsonldac).
func TestReplyMissedWhileAwayIsReadUntilItComes(t *testing.T) {
	quickReadAgain(t)
	srv, hits := halfReplyServer(t, 3)
	a, posted := watchApp(t, srv)
	a.current = "T"
	ts := a.state("T")
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "T"}, Messages: []api.Message{replyRow("the whole")}}

	a.refreshAll() // the socket is back
	drain(posted, 3*time.Second, func() bool { return shownReply(ts) == "the whole reply" })
	if got := shownReply(ts); got != "the whole reply" {
		t.Fatalf("on screen %q after %d reads, want the whole reply", got, hits.Load())
	}
	if ts.err != "" || ts.readTries != 0 {
		t.Fatalf("err %q, tries %d after the read came", ts.err, ts.readTries)
	}
	n := hits.Load()
	drain(posted, 100*time.Millisecond, nil)
	if hits.Load() != n {
		t.Fatalf("read again after it came: %d reads, then %d", n, hits.Load())
	}
}

// One off screen waits until it is drawn, as for any other change.
func TestReplyMissedOffScreenIsReadWhenDrawn(t *testing.T) {
	quickReadAgain(t)
	srv, hits := halfReplyServer(t, 1)
	a, posted := watchApp(t, srv)
	a.current = "other"
	ts := a.state("T")
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "T"}, Messages: []api.Message{replyRow("the whole")}}

	a.fetchThread("T")
	drain(posted, time.Second, func() bool { return ts.stale })
	if !ts.stale || hits.Load() != 1 {
		t.Fatalf("stale %v after %d reads, want it marked and not read off screen", ts.stale, hits.Load())
	}
}

// A computer that keeps failing isn't asked forever.
func TestReadAgainStops(t *testing.T) {
	quickReadAgain(t)
	srv, hits := halfReplyServer(t, 1<<30)
	a, posted := watchApp(t, srv)
	a.current = "T"
	ts := a.state("T")
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "T"}, Messages: []api.Message{replyRow("the whole")}}

	a.fetchThread("T")
	drain(posted, 1500*time.Millisecond, nil)
	if n := int(hits.Load()); n != readAgainTries+1 {
		t.Fatalf("%d reads, want %d", n, readAgainTries+1)
	}
	if got := shownReply(ts); got != "the whole" {
		t.Fatalf("on screen %q, want what was there", got)
	}
}
