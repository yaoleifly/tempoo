package herdr

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func redoPage(items ...string) string {
	var b strings.Builder
	for i, it := range items {
		id, text, _ := strings.Cut(it, "=")
		if i > 0 {
			b.WriteString(",")
		}
		kind := "assistant"
		if id[0] == 'u' {
			kind = "user"
		}
		b.WriteString(`{"id":"` + id + `","kind":"` + kind + `","text":"` + text + `"}`)
	}
	return `{"page":{"start":0,"end":10,"items":[` + b.String() + `]}}`
}

// redoShows is what a view draws: the items' ids, and the words shown as sent.
func redoShows(s *ChatStore) string {
	st := s.State()
	var out []string
	for _, it := range st.Items {
		out = append(out, it.ID)
	}
	for _, it := range st.Sending {
		out = append(out, "("+it.Text+")")
	}
	return strings.Join(out, " ")
}

type redoRig struct {
	t   *testing.T
	s   *ChatStore
	set func(string)
}

func newRedoRig(t *testing.T, items ...string) *redoRig {
	s, set := sendingMac(t)
	r := &redoRig{t, s, set}
	r.page(items...)
	return r
}

// page reads the whole transcript anew, as after a rewind.
func (r *redoRig) page(items ...string) {
	r.set(redoPage(items...))
	r.s.mu.Lock()
	r.s.mustReplace = true
	r.s.mu.Unlock()
	r.s.loadLatest(context.Background())
}

func (r *redoRig) want(when, want string) {
	r.t.Helper()
	if got := redoShows(r.s); got != want {
		r.t.Fatalf("%s: %q, want %q", when, got, want)
	}
}

// From the press on the old turn is gone and the message shows as sent, all
// the while the computer takes the conversation back.
func TestChatRedoTakesTheOldTurnAwayAtOnce(t *testing.T) {
	old := []string{"u1=go on", "a1=one", "u2=go on", "a2=two", "u3=and?", "a3=three"}
	r := newRedoRig(t, old...)
	id := r.s.Redo("u2", "go on")
	r.want("at the press", "u1 a1 (go on)")
	if st := r.s.State(); st.Redo != id {
		t.Errorf("Redo %q, want %q", st.Redo, id)
	}
	// The agent stops: what it says of that is the old turn's, and the page
	// read meanwhile has the old message, not the new one.
	r.page(append(old, "u4=[Request interrupted by user]")...)
	r.want("read again before the computer went back", "u1 a1 (go on)")

	r.s.RedoBack(id, "go on")
	r.want("the computer went back", "u1 a1 (go on)")
	r.page(append(old, "u4=[Request interrupted by user]")...)
	r.want("the old transcript once more", "u1 a1 (go on)")
	r.page("u1=go on", "a1=one")
	r.want("the cut one", "u1 a1 (go on)")
	r.page("u1=go on", "a1=one", "u9=go on", "a9=new")
	r.want("the new turn", "u1 a1 u9 a9")
	if st := r.s.State(); st.ShownAs("u9") != id || st.Redo != "" {
		t.Errorf("shown as %q, Redo %q", st.ShownAs("u9"), st.Redo)
	}
}

// The computer refused: all of it is in the chat again.
func TestChatRedoRefusedPutsItAllBack(t *testing.T) {
	r := newRedoRig(t, "u1=a", "a1=one", "u2=b", "a2=two")
	id := r.s.Redo("u1", "changed")
	r.want("at the press", "(changed)")
	r.s.Unsend(id)
	r.want("refused", "u1 a1 u2 a2")
	// A slash command has no bubble; it goes and comes back all the same.
	id = r.s.Redo("u2", "/review")
	r.want("a command", "u1 a1")
	r.s.Unsend(id)
	r.want("a command refused", "u1 a1 u2 a2")
}

// A transcript that keeps the old turn (nothing says it won't) shows what is
// new at once, and the old again only when it is there for good.
func TestChatRedoShowsWhatIsNew(t *testing.T) {
	defer func(d time.Duration) { chatRedoFor = d }(chatRedoFor)
	chatRedoFor = 300 * time.Millisecond
	r := newRedoRig(t, "u1=a", "a1=one")
	id := r.s.Redo("u1", "a")
	r.s.RedoBack(id, "a")
	r.set(redoPage("u1=a", "a1=one", "u2=a", "a2=two"))
	r.s.loadLatest(context.Background())
	r.want("the new turn after the old", "u2 a2")
	for end := time.Now().Add(5 * time.Second); r.s.State().Redo != "" && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	r.want("the old is there to stay", "u1 a1 u2 a2")
}

// What a view does with the list it got is its own affair.
func TestChatRedoListIsCapped(t *testing.T) {
	r := newRedoRig(t, "u1=a", "a1=one", "u2=b", "a2=two")
	id := r.s.Redo("u2", "b")
	_ = append(r.s.State().Items, ChatItem{ID: "mine"})
	r.s.Unsend(id)
	if ids := redoShows(r.s); ids != "u1 a1 u2 a2" {
		t.Fatal(ids)
	}
	// Sent before and not in the transcript yet: it goes with the rest, and
	// is back with it.
	r.s.Send("later")
	id = r.s.Redo("u2", "b")
	r.want("one on its way", "u1 a1 (b)")
	r.s.Unsend(id)
	r.want("refused", "u1 a1 u2 a2 (later)")
	id = r.s.Redo("u2", "b")
	r.s.RedoBack(id, "b, in full")
	r.want("gone back", "u1 a1 (b, in full)")
	if got := sendingIDs(r.s.State()); !slices.Equal(got, []string{id}) {
		t.Error(got)
	}
}

// The cut transcript can be here before the computer's answer is, and what
// was read of a long old one can start past the message.
func TestChatRedoTheTranscriptChangesFirst(t *testing.T) {
	r := newRedoRig(t, "u1=a", "a1=one", "u2=b", "a2=two", "u3=c", "a3=three")
	id := r.s.Redo("u2", "b")
	r.page("u1=a", "a1=one")
	r.s.RedoBack(id, "b")
	r.want("cut before the answer", "u1 a1 (b)")
	r.page("u1=a", "a1=one", "u9=b", "a9=new")
	r.want("the new turn", "u1 a1 u9 a9")

	r = newRedoRig(t, "u1=a", "a1=one", "u2=b", "a2=two", "u3=c", "a3=three")
	id = r.s.Redo("u2", "b")
	r.s.RedoBack(id, "b")
	r.page("a2=two", "u3=c", "a3=three")
	r.want("only its end read", "(b)")
	r.page("u2=b", "a9=new")
	r.want("cut after the message", "u2 a9")
}
