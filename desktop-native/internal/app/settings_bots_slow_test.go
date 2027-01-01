package app

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"
)

// slowBots is a server on the far end of a slow line: each list answers with
// what it held when it was asked, and arrives only when let through.
type slowBots struct {
	mu    sync.Mutex
	bots  []map[string]any
	soul  string
	puts  []map[string]any
	held  bool
	pass  chan struct{}
	souls chan struct{} // a soul waits here when set
	noGet bool          // the soul can't be read
	noMem bool          // nor the memory
}

func (s *slowBots) list() []byte {
	b, _ := json.Marshal(map[string]any{"bots": s.bots, "proposals": []any{}})
	return b
}

func (s *slowBots) hold(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held = on; !on {
		close(s.pass)
		s.pass = make(chan struct{})
	}
}

func (s *slowBots) serve(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	wait := func(ch chan struct{}) {
		s.mu.Unlock()
		select {
		case <-ch:
		case <-time.After(20 * time.Second):
		}
		s.mu.Lock()
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/bots":
		body := s.list()
		if s.held {
			wait(s.pass)
		}
		w.Write(body)
	case "POST /api/bots":
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		in["id"], in["slug"], in["enabled"] = "new", "new", true
		s.bots = append(s.bots, in)
		_ = json.NewEncoder(w).Encode(in)
	case "PUT /api/bots/writer":
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.puts = append(s.puts, in)
		out := map[string]any{}
		for k, v := range s.bots[1] {
			out[k] = v
		}
		for k, v := range in {
			out[k] = v
		}
		s.bots[1] = out
		_ = json.NewEncoder(w).Encode(out)
	case "GET /api/bots/alma/soul", "GET /api/bots/writer/soul", "GET /api/bots/new/soul":
		if s.souls != nil {
			wait(s.souls)
		}
		if s.noGet {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"content": s.soul})
	case "GET /api/bots/writer/memory":
		if s.noMem {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"memory": "likes tea"})
	default:
		return false
	}
	return true
}

func newSlowBots(t *testing.T) (*slowBots, *settingsHarness, *botsSettingsState) {
	t.Helper()
	s := &slowBots{pass: make(chan struct{}), soul: "# Writer", bots: []map[string]any{
		{"id": "alma", "slug": "alma", "name": "Alma", "color": "#1f1f23", "isDefault": true, "enabled": true},
		{"id": "writer", "slug": "writer", "name": "Writer", "color": "#ec4899", "enabled": true,
			"channels": []any{map[string]any{"platform": "telegram", "chatId": "7"}}},
	}}
	sh := newSettingsHarnessWith(t, "bots", 2400, s.serve)
	st := pageState[botsSettingsState](&sh.a.sw, "bots")
	st.selectedBotID = "writer"
	sh.until(t, "the editor", func() bool { return st.loadedBotID == "writer" && !st.soulLoading && !sh.a.bots.loading })
	return s, sh, st
}

func (sh *settingsHarness) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		if sh.frames(1); ok() {
			return
		}
	}
	t.Fatalf("never came: %s", what)
}

// Over a slow line the bot editor went back to what it showed before Save:
// it was filled again from the list the save had just made old, and the new
// list, when it came, didn't fill it. The next Save then wrote the old values
// back (Discord: Ringe).
func TestBotEditorKeepsWhatWasSavedOverASlowLine(t *testing.T) {
	s, sh, st := newSlowBots(t)
	s.hold(true)
	st.editName, st.editDesc, st.editProactive = "Scribe ", "Writes things", true
	st.editBudget = "2.50"
	st.soulDraft = "# Half written"
	sh.frames(2)
	sh.click(t, "Save profile")
	sh.until(t, "the save", func() bool { return !st.busy && st.msg != "" })
	sh.frames(20)
	check := func(when string) {
		t.Helper()
		if st.editName != "Scribe" || st.editDesc != "Writes things" || !st.editProactive || st.editBudget != "2.5" {
			t.Fatalf("%s the editor shows %q %q proactive=%v budget=%q", when, st.editName, st.editDesc, st.editProactive, st.editBudget)
		}
		if b := sh.a.botByID("writer"); b.Name != "Scribe" || len(b.Channels) != 1 {
			t.Fatalf("%s the list has %+v", when, b)
		}
		if st.soulDraft != "# Half written" {
			t.Fatalf("%s the SOUL.md being written is %q", when, st.soulDraft)
		}
	}
	check("before the list is read again")
	s.hold(false)
	sh.until(t, "the list", func() bool { return !sh.a.bots.loading && !sh.a.bots.dirty })
	sh.frames(20)
	check("after the list is read again")
}

// A list asked for before the save says what was there before it: another one
// is read after it, and what is typed while the save is on its way stays.
func TestBotEditorSaveOutlivesAnOlderList(t *testing.T) {
	s, sh, st := newSlowBots(t)
	s.hold(true)
	sh.a.botsRefresh()
	time.Sleep(50 * time.Millisecond) // the server has read its list
	st.editName = "Scribe"
	sh.a.botsSaveProfile(st, "writer")
	st.editDesc = "typed meanwhile"
	sh.until(t, "the save", func() bool { return !st.busy })
	s.hold(false)
	sh.until(t, "the list", func() bool { return !sh.a.bots.loading && !sh.a.bots.dirty })
	sh.frames(20)
	if b := sh.a.botByID("writer"); b.Name != "Scribe" {
		t.Fatalf("the list went back to %q", b.Name)
	}
	if st.editName != "Scribe" || st.editDesc != "typed meanwhile" {
		t.Fatalf("the editor shows %q %q", st.editName, st.editDesc)
	}
}

// A new bot is the one being edited, not the first in a list that hasn't
// heard of it.
func TestNewBotIsEditedOverASlowLine(t *testing.T) {
	s, sh, st := newSlowBots(t)
	s.hold(true)
	st.newName = "Painter"
	sh.a.botsCreateCustom(st)
	sh.until(t, "the new bot", func() bool { return !st.busy })
	sh.frames(20)
	if st.selectedBotID != "new" || st.editName != "Painter" {
		t.Fatalf("editing %q %q", st.selectedBotID, st.editName)
	}
	s.hold(false)
	sh.until(t, "the list", func() bool { return !sh.a.bots.loading && !sh.a.bots.dirty })
	if st.selectedBotID != "new" || len(sh.a.bots.bots) != 3 {
		t.Fatalf("editing %q of %d", st.selectedBotID, len(sh.a.bots.bots))
	}
}

// A SOUL.md that couldn't be read is not an empty one: Save would wipe it.
func TestBotSoulThatDidNotLoadIsNotSaved(t *testing.T) {
	s, sh, st := newSlowBots(t)
	s.mu.Lock()
	s.noGet = true
	s.mu.Unlock()
	st.loadedBotID = ""
	sh.until(t, "the answer", func() bool { return st.loadedBotID == "writer" && !st.soulLoading })
	if st.err == "" || st.soulReady() {
		t.Fatalf("err %q, can be saved %v", st.err, st.soulReady())
	}
	s.mu.Lock()
	s.noGet = false
	s.mu.Unlock()
	sh.click(t, "Retry")
	sh.until(t, "SOUL.md", st.soulReady)
	if st.soulDraft != "# Writer" || st.err != "" {
		t.Fatalf("read again it is %q, err %q", st.soulDraft, st.err)
	}
}

// The same for its MEMORY.md: nothing to type in until it has been read.
func TestBotMemoryThatDidNotLoadIsNotAnEmptyOne(t *testing.T) {
	s, sh, st := newSlowBots(t)
	s.mu.Lock()
	s.noMem = true
	s.mu.Unlock()
	st.mem = nil
	sh.until(t, "the answer", func() bool { return st.mem != nil && st.mem.err != "" })
	sh.frames(20)
	if st.mem.loaded || sh.tt.HasText("Save MEMORY.md") {
		t.Fatal("a memory that wasn't read can be written over")
	}
	s.mu.Lock()
	s.noMem = false
	s.mu.Unlock()
	sh.click(t, "Retry")
	sh.until(t, "MEMORY.md", func() bool { return st.mem.loaded && st.mem.draft == "likes tea" && st.mem.err == "" })
}
