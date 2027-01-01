package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func y2Msgs(roles ...string) []api.Message {
	out := make([]api.Message, len(roles))
	for i, r := range roles {
		out[i] = api.Message{ID: "m" + string(rune('0'+i)), Message: api.UIMessage{Role: r}}
	}
	return out
}

func redoGen(on bool, more ...string) api.Event {
	d := map[string]any{"id": "t1", "isGenerating": on}
	for i := 0; i+1 < len(more); i += 2 {
		d[more[i]] = more[i+1]
	}
	return ev("thread_generating", d)
}

func redoApp() (*App, *threadState) {
	a := New()
	a.current = "t1"
	ts := a.state("t1")
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "t1"}, Messages: y2Msgs("user", "assistant", "user", "assistant")}
	return a, ts
}

func shownIDs(a *App, ts *threadState) string {
	s := ""
	for _, m := range a.shownMsgs(ts) {
		s += m.ID
	}
	return s
}

// The retried message and what follows hide at once and stay hidden until
// the retry's own turn ends, whatever chat is open.
func TestY2Retry(t *testing.T) {
	a, ts := redoApp()
	see := func(when, want string) {
		t.Helper()
		if got := shownIDs(a, ts); got != want {
			t.Fatalf("%s: shown %s, want %s", when, got, want)
		}
	}
	a.y2Sync()
	a.y2.toolStage, a.y2.toolMsg = "analyzing", "Choosing tools..."
	ts.lastError = "boom"
	a.redoStart("t1", "m3", false)
	if a.y2.toolStage != "" || ts.lastError != "" || !ts.ledger.IsPendingReplacement("m3") {
		t.Fatal("retry start kept the stages or the error, or did not mark the replacement")
	}
	see("pressed", "m0m1m2")
	if !a.redoWaiting(ts) {
		t.Fatal("no typing row for the reply to come")
	}
	// Another chat is opened and this one again.
	a.current = "t2"
	a.y2Sync()
	see("another chat open", "m0m1m2")
	a.current = "t1"
	a.y2Sync()
	see("back", "m0m1m2")
	// The end of some turn before the retry's own began, and a reset sync.
	a.handleEvent(redoGen(false))
	see("an earlier turn's end", "m0m1m2")
	a.handleEvent(redoGen(true))
	a.handleEvent(redoGen(false, "reason", "reset"))
	a.generating["t1"] = true // the turn runs on
	see("reset sync", "m0m1m2")
	// Its own turn ends with no reply: the old one is still the reply.
	a.handleEvent(redoGen(false))
	see("ended with no reply", "m0m1m2m3")
	if ts.redo != nil || ts.ledger.IsPendingReplacement("m3") {
		t.Fatal("the turn's end did not end the retry")
	}
	// An error ends it too, begun or not.
	a.redoStart("t1", "m1", false)
	see("retry of an earlier reply", "m0")
	a.handleEvent(ev("generation_error", map[string]any{"threadId": "t1", "error": "boom"}))
	see("error", "m0m1m2m3")
	if ts.ledger.IsPendingReplacement("m1") {
		t.Fatal("the error left the mark")
	}
	// So does a request refused without naming its chat.
	a.redoStart("t1", "m3", false)
	a.handleEvent(ev("error", map[string]any{"message": "bad request"}))
	see("refused", "m0m1m2m3")
	// And a send that failed; not one from before the last press.
	first := a.redoStart("t1", "m3", false)
	second := a.redoStart("t1", "m3", false)
	a.redoFailed("t1", first)
	see("the first of two sends failed", "m0m1m2")
	a.redoFailed("t1", second)
	see("send failed", "m0m1m2m3")
	// A turn that never begins is given up on.
	r := a.redoStart("t1", "m3", false)
	r.until = time.Now().Add(-time.Second)
	see("never began", "m0m1m2m3")
	// An end this window missed (a snapshot healed a.generating).
	a.redoStart("t1", "m3", false)
	a.handleEvent(redoGen(true))
	delete(a.generating, "t1")
	see("missed end", "m0m1m2m3")
}

// The live report: Regenerate pressed again and again while it generates.
// Each press stops the turn before, and that turn's end is not the retry's.
func TestRetryPressedAgainStaysHidden(t *testing.T) {
	a, ts := redoApp()
	press := func() {
		target := a.redoTarget(ts)
		if target == "" {
			target = "m3"
		}
		r := a.redoStart("t1", target, false)
		if r.id != "m3" {
			t.Fatalf("pressed again it retries %q", r.id)
		}
		if a.generating["t1"] {
			r.stops++
		}
	}
	see := func(when string) {
		t.Helper()
		if got := shownIDs(a, ts); got != "m0m1m2" {
			t.Fatalf("%s: shown %s", when, got)
		}
	}
	press()
	see("pressed")
	a.handleEvent(redoGen(true))
	for i := 0; i < 5; i++ {
		press()
		see("pressed again")
		a.handleEvent(redoGen(false))
		a.handleEvent(ev("generation_stopped", map[string]any{"threadId": "t1"}))
		see("the turn before stopped")
		a.handleEvent(redoGen(true))
		see("begun")
	}
	// Two presses before the first one's stop is answered.
	press()
	press()
	a.handleEvent(redoGen(false))
	see("first stop")
	a.handleEvent(redoGen(false, "reason", "reset"))
	see("second stop, of nothing")
	a.handleEvent(redoGen(true))
	see("begun")
	a.handleEvent(redoGen(false))
	if got := shownIDs(a, ts); got != "m0m1m2m3" {
		t.Fatalf("stopped by hand: shown %s", got)
	}
}

// What comes after the press is shown wherever its row lands, and an attempt
// the server takes back (postmortem/155) does not bring the old reply up.
func TestRetryShowsOnlyWhatIsNew(t *testing.T) {
	a, ts := redoApp()
	a.redoStart("t1", "m3", false)
	a.handleEvent(redoGen(true))
	set := func(ids ...string) {
		next := *ts.data
		next.Messages = nil
		for i, id := range ids {
			role := "user"
			if i%2 == 1 {
				role = "assistant"
			}
			next.Messages = append(next.Messages, api.Message{ID: id, Message: api.UIMessage{Role: role}})
		}
		ts.data = &next
	}
	for _, c := range []struct {
		held []string
		want string
	}{
		{[]string{"m0", "m1", "m2", "m3", "n1"}, "m0m1m2n1"}, // no slot on its row
		{[]string{"m0", "m1", "m2", "n1"}, "m0m1m2n1"},       // replaced
		{[]string{"m0", "m1", "m2", "m3"}, "m0m1m2"},         // the attempt taken back
		{[]string{"m0", "m1", "m2", "n2"}, "m0m1m2n2"},
	} {
		set(c.held...)
		if got := shownIDs(a, ts); got != c.want {
			t.Fatalf("held %v: shown %s, want %s", c.held, got, c.want)
		}
	}
	if a.redoWaiting(ts) {
		t.Fatal("a typing row under the new reply")
	}
	a.handleEvent(redoGen(false))
	if ts.redo != nil || !ts.ledger.IsPendingReplacement("m3") {
		t.Fatal("the end left the retry, or took the replaced message's mark")
	}
}

// An edited message stays; what followed it goes.
func TestEditHidesWhatFollowed(t *testing.T) {
	a, ts := redoApp()
	r := a.redoStart("t1", "m2", true)
	if got := shownIDs(a, ts); got != "m0m1m2" || a.redoTarget(ts) != "" {
		t.Fatalf("edit: shown %s, retries %q", got, a.redoTarget(ts))
	}
	a.redoFailed("t1", r)
	if got := shownIDs(a, ts); got != "m0m1m2m3" {
		t.Fatalf("edit not sent: shown %s", got)
	}
}

// A retry on another device, and one this window finds under way when it
// connects or opens the chat.
func TestRetryFromElsewhereHides(t *testing.T) {
	a, ts := redoApp()
	a.handleEvent(ev("thread_generating", map[string]any{"id": "t1", "isGenerating": true, "replacesMessageId": "m3"}))
	if got := shownIDs(a, ts); got != "m0m1m2" {
		t.Fatalf("another device's retry: shown %s", got)
	}
	a.handleEvent(redoGen(false))
	if got := shownIDs(a, ts); got != "m0m1m2m3" {
		t.Fatalf("its end: shown %s", got)
	}
	// The next turn is an ordinary one.
	a.handleEvent(redoGen(true))
	if got := shownIDs(a, ts); got != "m0m1m2m3" {
		t.Fatalf("an ordinary turn: shown %s", got)
	}
	a.handleEvent(redoGen(false))

	a, ts = redoApp()
	held := ts.data
	ts.data = nil
	a.handleEvent(ev("generating_snapshot", map[string]any{"ids": []string{"t1"}, "replacing": map[string]any{"t1": "m2"}}))
	if a.shownMsgs(ts) != nil {
		t.Fatal("messages of a chat not read yet")
	}
	ts.data = held
	if got := shownIDs(a, ts); got != "m0m1" {
		t.Fatalf("opened during another device's retry: shown %s", got)
	}
}

// TypingIndicator picks the orb kind in the same branch as the label.
func TestY2TypingKind(t *testing.T) {
	a := New()
	a.current = "t1"
	a.y2Sync()
	kind := func() y2OrbKind { _, k, _ := a.y2Typing(); return k }
	if kind() != y2OrbThinking {
		t.Fatal("idle")
	}
	a.y2.toolStage, a.y2.toolMsg = "analyzing", "Choosing tools..."
	if kind() != y2OrbChoosingTools {
		t.Fatal("tools")
	}
	a.y2.skillStage, a.y2.skillMsg = "analyzing", "Choosing skills..."
	if kind() != y2OrbChoosingSkills {
		t.Fatal("skills")
	}
	a.y2.skillStage = "ready" // a conclusive echo falls through
	if kind() != y2OrbChoosingTools {
		t.Fatal("ready skills")
	}
	a.y2.memStage, a.y2.memMsg = "retrieving", "Searching"
	if kind() != y2OrbSearchingMemory {
		t.Fatal("memory")
	}
	a.y2.info = &y2CompactionInfo{count: 2, saved: 10}
	if kind() != y2OrbThinking {
		t.Fatal("compacted")
	}
	a.cv.compacting = true
	if kind() != y2OrbCompacting {
		t.Fatal("compacting")
	}
}
