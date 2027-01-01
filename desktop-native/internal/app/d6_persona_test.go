package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// d6FakePersonal is /api/personal with a main conversation and the ones
// before it, as the server keeps them (pastMain in state.json).
type d6FakePersonal struct {
	mu      sync.Mutex
	main    string
	past    []api.D6PastThread // oldest first
	titles  map[string]string
	calls   []string
	created int
	used    map[string]bool // threads with a message
	growth  string          // GET /api/soul-growth/status; "" for a server without it
}

func (f *d6FakePersonal) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		body, _ := io.ReadAll(r.Body)
		overview := func() {
			json.NewEncoder(w).Encode(map[string]any{
				"threadId": f.main,
				"settings": map[string]any{"threadId": f.main, "permissions": map[string]any{}, "routing": map[string]any{}},
				"today":    map[string]any{"spentUsd": 0},
			})
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/personal":
			overview()
		case "GET /api/soul-growth/status":
			if f.growth == "" {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"error":"Not found"}`))
				return
			}
			w.Write([]byte(f.growth))
		case "GET /api/personal/runs":
			w.Write([]byte(`{"runs":[],"approvals":[]}`))
		case "GET /api/personal/past":
			out := []api.D6PastThread{}
			for i := len(f.past) - 1; i >= 0; i-- {
				pt := f.past[i]
				if pt.ThreadID != f.main {
					pt.Title = f.titles[pt.ThreadID]
					out = append(out, pt)
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"threads": out})
		case "POST /api/threads":
			f.created++
			id := "new" + string(rune('0'+f.created))
			f.titles[id] = api.NewThreadTitle
			f.calls = append(f.calls, "create "+id)
			json.NewEncoder(w).Encode(api.Thread{ID: id, Title: api.NewThreadTitle, UpdatedAt: time.Now().UTC().Format(time.RFC3339)})
		case "PUT /api/personal/main":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(body, &in)
			f.calls = append(f.calls, "main "+in.ThreadID)
			if in.ThreadID != f.main {
				var past []api.D6PastThread
				for _, pt := range f.past {
					if pt.ThreadID != in.ThreadID && pt.ThreadID != f.main {
						past = append(past, pt)
					}
				}
				f.past = append(past, api.D6PastThread{ThreadID: f.main, Until: time.Now().UTC().Format(time.RFC3339)})
				f.main = in.ThreadID
			}
			overview()
		default:
			if id, ok := strings.CutPrefix(r.URL.Path, "/api/threads/"); ok && r.Method == "GET" && !strings.Contains(id, "/") {
				title, known := f.titles[id]
				if !known {
					w.WriteHeader(http.StatusNotFound)
					w.Write([]byte(`{"error":"Thread not found"}`))
					return
				}
				msgs := []any{}
				if f.used[id] {
					msgs = append(msgs, map[string]any{"id": "m-" + id, "role": "user", "parts": []any{map[string]any{"type": "text", "text": "hi"}}})
				}
				json.NewEncoder(w).Encode(map[string]any{"id": id, "title": title, "messages": msgs})
				return
			}
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *d6FakePersonal) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// d6PersonaApp is an App on the fake server whose a.update runs in the
// test's frames.
func d6PersonaApp(t *testing.T, f *d6FakePersonal) (*App, func(tt *ui.Tester, n int)) {
	fxWithLang(t, "en")
	srv := f.serve(t)
	a, _ := liveApp()
	now := time.Now().UTC().Format(time.RFC3339)
	a.threads = append(a.threads,
		api.Thread{ID: "main", Title: "Morning plans", UpdatedAt: now},
		api.Thread{ID: "old", Title: "Old chat", UpdatedAt: now})
	a.client = api.NewClient(srv.URL)
	a.sb.pers = sbPersonal{id: "main", asked: true, ti: -1}
	a.sbTouch()
	var mu sync.Mutex
	var posted []func()
	a.post = func(fn func()) { mu.Lock(); posted = append(posted, fn); mu.Unlock() }
	frames := func(tt *ui.Tester, n int) {
		for i := 0; i < n; i++ {
			mu.Lock()
			fs := posted
			posted = nil
			mu.Unlock()
			for _, fn := range fs {
				fn()
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
	}
	return a, frames
}

// d6RowButton is the button labelled label in the row whose text is row.
func d6RowButton(t *testing.T, tt *ui.Tester, row, label string) (float32, float32) {
	t.Helper()
	r, ok := tt.Find(row)
	if !ok {
		t.Fatalf("no %q: %q", row, tt.Texts())
	}
	cy := r.Y + r.H/2
	for _, b := range tt.FindAll(label) {
		if b.Y <= cy && cy <= b.Y+b.H && b.X > r.X {
			return b.X + b.W/2, b.Y + b.H/2
		}
	}
	t.Fatalf("no %q in the %q row", label, row)
	return 0, 0
}

// Settings → Personal agent lists Alma's persona files; Open makes a
// missing one empty and opens it, and leaves a written one as it is
// (Lifesign: "alma 人设的入口能否在设置中增加，方便调试").
func TestD6PersonaFiles(t *testing.T) {
	f := &d6FakePersonal{main: "main", titles: map[string]string{"main": "Morning plans"}}
	a, frames := d6PersonaApp(t, f)
	dir := filepath.Join(t.TempDir(), "alma")
	prevDir, prevOpen := d6PersonaDir, d6PersonaOpen
	var opened []string
	d6PersonaDir = func() string { return dir }
	d6PersonaOpen = func(p string) error { opened = append(opened, p); return nil }
	t.Cleanup(func() { d6PersonaDir, d6PersonaOpen = prevDir, prevOpen })

	a.settingsTree = map[string]any{}
	a.sw.tab, a.settingsTab = "personal", "personal"
	tt := ui.NewTester(a.SettingsView, 980, 1600)
	frames(tt, 40)
	for _, s := range []string{"Persona & memory", "Personality", "SOUL.md", "About you", "USER.md", "Long-term memory", "MEMORY.md", "Daily notes", "memory/"} {
		if !tt.HasText(s) {
			t.Fatalf("no %q: %q", s, tt.Texts())
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("the folder was made before any Open")
	}

	tt.ClickAt(d6RowButton(t, tt, "Personality", "Open"))
	frames(tt, 2)
	soul := filepath.Join(dir, "SOUL.md")
	if b, err := os.ReadFile(soul); err != nil || len(b) != 0 {
		t.Fatalf("SOUL.md after Open: %q %v", b, err)
	}
	if len(opened) != 1 || opened[0] != soul {
		t.Fatalf("opened %q, want SOUL.md", opened)
	}

	user := filepath.Join(dir, "USER.md")
	if err := os.WriteFile(user, []byte("name: Ada\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt.ClickAt(d6RowButton(t, tt, "About you", "Open"))
	frames(tt, 2)
	if b, _ := os.ReadFile(user); string(b) != "name: Ada\n" {
		t.Fatalf("Open rewrote USER.md: %q", b)
	}
	tt.ClickAt(d6RowButton(t, tt, "Daily notes", "Open"))
	frames(tt, 2)
	notes := filepath.Join(dir, "memory")
	if fi, err := os.Stat(notes); err != nil || !fi.IsDir() {
		t.Fatalf("the daily notes folder: %v", err)
	}
	if len(opened) != 3 || opened[1] != user || opened[2] != notes {
		t.Fatalf("opened %q", opened)
	}
	if _, err := os.Stat(filepath.Join(dir, "MEMORY.md")); !os.IsNotExist(err) {
		t.Fatal("MEMORY.md was made without its Open")
	}
}

// New conversation, from Settings and from the sidebar card's menu: a new
// thread becomes the main one and opens; the old one is listed under Past
// conversations, opens from there and can be made main again.
func TestD6NewMainConversation(t *testing.T) {
	f := &d6FakePersonal{main: "main", titles: map[string]string{"main": "Morning plans", "old": "Old chat"},
		past: []api.D6PastThread{{ThreadID: "old", Until: "2026-11-01T10:00:00Z"}}}
	a, frames := d6PersonaApp(t, f)

	// Settings: the main row's New conversation, and the past list.
	a.settingsTree = map[string]any{}
	a.sw.tab, a.settingsTab, a.settingsOpen = "personal", "personal", true
	st := ui.NewTester(a.SettingsView, 980, 740)
	frames(st, 40)
	delete(sAdvOpen, "personal-past")
	if err := st.Click("Past chats"); err != nil {
		t.Fatal(err)
	}
	defer delete(sAdvOpen, "personal-past")
	frames(st, 5)
	if !st.HasText("Old chat") {
		t.Fatalf("no past list: %q", st.Texts())
	}
	if err := st.Click("New chat"); err != nil {
		t.Fatal(err)
	}
	frames(st, 20)
	if got := f.log(); len(got) != 2 || got[0] != "create new1" || got[1] != "main new1" {
		t.Fatalf("calls %q, want create then main", got)
	}
	if a.sb.pers.id != "new1" || a.current != "new1" {
		t.Fatalf("main %q current %q, want new1", a.sb.pers.id, a.current)
	}
	if a.settingsOpen {
		t.Fatal("Settings stayed open over the new conversation")
	}
	if a.threadByID("new1") == nil {
		t.Fatal("the new conversation is not among the threads")
	}

	// The sidebar: the card is the new one; its menu starts another and
	// lists the old ones.
	a.sidebarShown = true
	mt := ui.NewTester(a.View, 1200, 800)
	frames(mt, 20)
	card, ok := mt.Find("Alma")
	if !ok {
		t.Fatalf("no Alma card: %q", mt.Texts())
	}
	mt.RightClickAt(card.X+card.W/2, card.Y+card.H/2)
	frames(mt, 30)
	if !mt.HasText("New chat") {
		t.Fatalf("the card's menu has no New chat: %q", mt.Texts())
	}
	past, ok := mt.Find("Past chats")
	if !ok {
		t.Fatalf("the card's menu has no Past chats: %q", mt.Texts())
	}
	mt.Move(past.X+past.W/2, past.Y+past.H/2)
	frames(mt, 30)
	if !mt.HasText("Morning plans") || !mt.HasText("Old chat") {
		t.Fatalf("the past submenu: %q", mt.Texts())
	}
	mp, _ := mt.Find("Morning plans")
	// Old chat is listed after Morning plans: newest first.
	if oc, _ := mt.Find("Old chat"); oc.Y <= mp.Y {
		t.Fatalf("Old chat (y %.1f) above Morning plans (y %.1f)", oc.Y, mp.Y)
	}
	mt.ClickAt(mp.X+mp.W/2, mp.Y+mp.H/2)
	frames(mt, 10)
	if a.current != "main" {
		t.Fatalf("the past pick opened %q", a.current)
	}
	if a.sb.pers.id != "new1" {
		t.Fatal("opening a past conversation made it main")
	}

	// Make main from Settings puts it back.
	a.sw.tab, a.settingsTab, a.settingsOpen = "personal", "personal", true
	st = ui.NewTester(a.SettingsView, 980, 740)
	frames(st, 40)
	st.ClickAt(d6RowButton(t, st, "Morning plans", "Make main"))
	frames(st, 20)
	if got := f.log(); got[len(got)-1] != "main main" {
		t.Fatalf("calls %q, want main main last", got)
	}
	if a.sb.pers.id != "main" {
		t.Fatalf("the card is on %q after Make main", a.sb.pers.id)
	}
	frames(st, 40)
	if st.HasText("Morning plans") && len(a.sb.pers.past) > 0 && a.sb.pers.past[0].ThreadID == "main" {
		t.Fatal("the main conversation is still listed as past")
	}
	if len(a.sb.pers.past) == 0 || a.sb.pers.past[0].ThreadID != "new1" {
		t.Fatalf("past %+v, want new1 first", a.sb.pers.past)
	}
}

// With no main conversation, Alma's card is still in each sidebar, and a
// click on it starts one and opens it, as iOS's entry does; before, the
// only way was Settings → Personal agent (Discord: humorce).
func TestD6CardStartsMainWhenNone(t *testing.T) {
	for _, mode := range []string{"", "project", "gtd"} {
		f := &d6FakePersonal{titles: map[string]string{}}
		a, frames := d6PersonaApp(t, f)
		a.sb.pers = sbPersonal{asked: true, none: true, ti: -1}
		a.sidebarMode = mode
		a.sidebarShown = true
		a.sbTouch()
		tt := ui.NewTester(a.View, 1200, 800)
		frames(tt, 10)
		card, ok := tt.Find("Alma")
		if !ok {
			t.Fatalf("mode %q: no Alma card without a main conversation: %q", mode, tt.Texts())
		}
		tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
		frames(tt, 20)
		if got := f.log(); len(got) != 2 || got[0] != "create new1" || got[1] != "main new1" {
			t.Fatalf("mode %q: calls %q, want create then main", mode, got)
		}
		if a.sb.pers.id != "new1" || a.current != "new1" {
			t.Fatalf("mode %q: main %q current %q, want new1", mode, a.sb.pers.id, a.current)
		}
		if _, ok := tt.Find("Alma"); !ok {
			t.Fatalf("mode %q: the card went away once the conversation began", mode)
		}
		for _, i := range a.sbVisible() {
			if a.threads[i].ID == "new1" {
				t.Fatalf("mode %q: the new main conversation is a row as well", mode)
			}
		}
	}
}

// Her main conversation deleted, her card stays as the way to start
// another; before, the card went with it until a restart (Discord:
// humorce).
func TestD6CardStaysWhenMainDeleted(t *testing.T) {
	f := &d6FakePersonal{titles: map[string]string{}}
	a, frames := d6PersonaApp(t, f)
	a.sidebarShown = true
	tt := ui.NewTester(a.View, 1200, 800)
	frames(tt, 10)
	if !a.persCardShown() {
		t.Fatal("no card over the main conversation")
	}
	f.main = "" // the server's main thread no longer exists
	a.removeThread("main") // thread_deleted
	frames(tt, 20)
	if !a.persCardShown() {
		t.Fatalf("the card went with its conversation: %+v", a.sb.pers)
	}
	card, ok := tt.Find("Alma")
	if !ok {
		t.Fatalf("no Alma card after the delete: %q", tt.Texts())
	}
	tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
	frames(tt, 20)
	if got := f.log(); len(got) < 2 || got[len(got)-1] != "main new1" {
		t.Fatalf("calls %q, want a new main conversation", got)
	}
}

// A sidebar row's More makes it Alma's main conversation, without the
// trip to Settings → Personal agent (Discord: ACAne0320); her own
// conversation, and a server without her, don't offer it.
func TestD6SidebarMakeMain(t *testing.T) {
	f := &d6FakePersonal{main: "main", titles: map[string]string{}}
	a, frames := d6PersonaApp(t, f)
	a.sidebarShown = true
	tt := ui.NewTester(a.View, 1200, 800)
	frames(tt, 10)
	if !a.persMakeMainOffer(a.threadByID("old")) || a.persMakeMainOffer(a.threadByID("main")) {
		t.Fatal("offered for the wrong rows")
	}
	r, ok := tt.Find("Old chat")
	if !ok {
		t.Fatalf("no row: %q", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	frames(tt, 40)
	if a.sb.menu == nil || a.sb.menu.threadID != "old" {
		t.Fatalf("no menu on the row: %+v %q", a.sb.menu, tt.Texts())
	}
	more := false // the menu's More, not the chat's
	for _, b := range tt.FindAll("More") {
		if b.X >= r.X+r.W/2-2 && b.Y >= r.Y {
			tt.Move(b.X+b.W/2, b.Y+b.H/2)
			tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
			more = true
			break
		}
	}
	if !more {
		t.Fatalf("no More in the menu: %+v", tt.FindAll("More"))
	}
	frames(tt, 40)
	if err := tt.Click("Make Alma's main chat"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	frames(tt, 20)
	if got := f.log(); len(got) == 0 || got[len(got)-1] != "main old" {
		t.Fatalf("calls %q, want main old", got)
	}
	if a.sb.pers.id != "old" {
		t.Fatalf("the card is on %q", a.sb.pers.id)
	}
	a.sb.pers = sbPersonal{}
	if a.persMakeMainOffer(a.threadByID("old")) {
		t.Fatal("offered on a server without the personal agent")
	}
}

// New chat on Alma's card while her main conversation is still an unused
// New Chat opens that one rather than making another: each click used to
// leave one more empty "New Chat" under Past chats and in the sidebar
// (Discord: Lifesign). Once it has a message, New chat starts a new one.
func TestD6NewMainReusesUnusedMain(t *testing.T) {
	f := &d6FakePersonal{main: "main", titles: map[string]string{"main": "Morning plans", "old": "Old chat"}, used: map[string]bool{}}
	a, frames := d6PersonaApp(t, f)
	a.sidebarShown = true
	tt := ui.NewTester(a.View, 1200, 800)
	frames(tt, 10)
	newChat := func() {
		t.Helper()
		card, ok := tt.Find("Alma")
		if !ok {
			t.Fatalf("no Alma card: %q", tt.Texts())
		}
		tt.RightClickAt(card.X+card.W/2, card.Y+card.H/2)
		frames(tt, 30)
		if err := tt.Click("New chat"); err != nil {
			t.Fatalf("%v: %q", err, tt.Texts())
		}
		frames(tt, 30)
	}
	creates := func() (n int) {
		for _, c := range f.log() {
			if strings.HasPrefix(c, "create ") {
				n++
			}
		}
		return n
	}

	// "main" has messages and a title: a new one.
	newChat()
	if creates() != 1 || a.sb.pers.id != "new1" || a.current != "new1" {
		t.Fatalf("calls %q main %q current %q, want new1 made and opened", f.log(), a.sb.pers.id, a.current)
	}
	// new1 is untouched: New chat again stays on it.
	a.navigate("old")
	frames(tt, 10)
	newChat()
	if creates() != 1 || a.sb.pers.id != "new1" || a.current != "new1" {
		t.Fatalf("calls %q main %q current %q, want new1 reopened, nothing made", f.log(), a.sb.pers.id, a.current)
	}

	// Not loaded here (another device made it): asked, and reused too.
	f.mu.Lock()
	f.titles["phone"] = api.NewThreadTitle
	f.mu.Unlock()
	a.threads = append(a.threads, api.Thread{ID: "phone", Title: api.NewThreadTitle, UpdatedAt: time.Now().UTC().Format(time.RFC3339)})
	delete(a.states, "phone")
	a.persMainSet("phone", nil)
	a.navigate("old")
	frames(tt, 10)
	delete(a.states, "phone")
	a.persNewMain(false)
	frames(tt, 30)
	if creates() != 1 || a.sb.pers.id != "phone" || a.current != "phone" {
		t.Fatalf("calls %q main %q current %q, want phone reopened", f.log(), a.sb.pers.id, a.current)
	}

	// Used: New chat makes another.
	f.mu.Lock()
	f.used["phone"] = true
	f.mu.Unlock()
	a.navigate("old")
	frames(tt, 10)
	delete(a.states, "phone")
	a.persNewMain(false)
	frames(tt, 30)
	if creates() != 2 || a.sb.pers.id != "new2" || a.current != "new2" {
		t.Fatalf("calls %q main %q current %q, want new2", f.log(), a.sb.pers.id, a.current)
	}
}
