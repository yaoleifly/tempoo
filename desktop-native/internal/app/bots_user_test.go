package app

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
)

// A bot that answers somebody else's chat can be told who that is: its own
// USER.md, folded on its page until it holds something. The default bot and
// an older server offer none (Discord: Grex).
func TestBotOwnUserFile(t *testing.T) {
	var mu sync.Mutex
	user, offered := "", true
	var puts []string
	s := &slowBots{pass: make(chan struct{}), soul: "# Writer", bots: []map[string]any{
		{"id": "alma", "slug": "alma", "name": "Alma", "color": "#1f1f23", "isDefault": true, "enabled": true},
		{"id": "writer", "slug": "writer", "name": "Writer", "color": "#ec4899", "enabled": true},
	}}
	sh := newSettingsHarnessWith(t, "bots", 2400, func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/bots/writer":
			out := map[string]any{"id": "writer"}
			if offered {
				out["user"] = user
			}
			_ = json.NewEncoder(w).Encode(out)
		case "PUT /api/bots/writer/user":
			var in struct{ Content string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			user = in.Content
			puts = append(puts, user)
			_ = json.NewEncoder(w).Encode(map[string]any{"content": user})
		default:
			return s.serve(w, r)
		}
		return true
	})
	const title = "Who it talks with (USER.md)"
	st := pageState[botsSettingsState](&sh.a.sw, "bots")
	shows := func(text string) bool {
		_, ok := sh.tt.Find(text)
		return ok
	}
	pick := func(id string) {
		t.Helper()
		st.selectedBotID, st.loadedBotID, st.user = id, "", nil
		sh.until(t, "the editor", func() bool { return st.loadedBotID == id && !st.soulLoading && !sh.a.bots.loading })
		sh.frames(20)
	}
	delete(sAdvOpen, "bot-user-writer")
	pick("writer")
	sh.until(t, "its USER.md", func() bool { return st.user != nil && st.user.offered })
	sh.frames(2)
	if !shows(title) || sAdvOpen["bot-user-writer"] {
		t.Fatalf("the fold isn't there, closed: %q", sh.tt.Texts())
	}
	sh.click(t, title)
	sh.frames(2)
	if !sAdvOpen["bot-user-writer"] {
		t.Fatal("a click didn't open it")
	}
	st.user.draft = "Sam, my partner"
	sh.frames(1)
	sh.a.botsSaveUser(st, st.user)
	sh.until(t, "the save", func() bool { return !st.busy })
	mu.Lock()
	if len(puts) != 1 || puts[0] != "Sam, my partner" {
		t.Fatalf("saved %q", puts)
	}
	mu.Unlock()
	if st.user.saved != "Sam, my partner" || st.err != "" {
		t.Fatalf("after the save: %+v %q", st.user, st.err)
	}

	// The default bot reads the owner's: nothing to edit.
	pick("alma")
	if shows(title) {
		t.Fatal("the default bot offers a USER.md of its own")
	}
	// Nor does a server that doesn't know of it.
	mu.Lock()
	offered = false
	mu.Unlock()
	pick("writer")
	if shows(title) {
		t.Fatal("offered on a server without it")
	}
}
