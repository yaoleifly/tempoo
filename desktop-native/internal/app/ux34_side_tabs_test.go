package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// ux34TabsApp is thread t1 beside side chats s1, s2 (open, in that order)
// and s3 (closed), each with one question of its own.
func ux34TabsApp(t *testing.T) *App {
	t.Helper()
	ux34Sides = map[string]*ux34Side{
		"s1": {Parent: "t1", Shown: 1, Title: "Why two stores?", At: 10},
		"s2": {Parent: "t1", Shown: 2, Title: "Is the lock needed?", At: 30},
		"s3": {Parent: "t1", Title: "What about Windows?", At: 20},
		"x1": {Parent: "t2", Shown: 1},
	}
	t.Cleanup(func() {
		ux34Sides = nil
		clear(ux34Busy)
		clear(ux34Prompt)
	})
	a, _ := liveApp()
	a.post = func(func()) {}
	a.handleEvent(ev("message_added", mustMsg("u1", "user", "Move the drafts into SQLite", 0)))
	a.handleEvent(ev("message_added", mustMsg("a1", "assistant", "Done: drafts now live in one table, written behind a lock.", 1)))
	for id, title := range map[string]string{"s1": "Why two stores?", "s2": "Is the lock needed?", "s3": "What about Windows?"} {
		th := api.Thread{ID: id, Title: title, UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
		a.threads = append(a.threads, th)
		ts := a.state(id)
		ts.data = &api.ThreadWithMessages{Thread: th, Messages: []api.Message{
			ux34Msg(id+"-u", "user", title), ux34Msg(id+"-a", "assistant", "Answer of "+id+"."),
		}}
	}
	return a
}

func TestUx34TabsKeepSeveralOpen(t *testing.T) {
	a := ux34TabsApp(t)
	if got := a.ux34Tabs("t1"); !slices.Equal(got, []string{"s1", "s2"}) {
		t.Fatalf("tabs from the records: %q", got)
	}
	if got := a.ux34ActiveSide("t1"); got != "s2" {
		t.Fatalf("active = %q, want the last one", got)
	}

	// "+" adds a blank one, and is that one again while nobody typed in it.
	a.ux34NewBlank("t1")
	blank := a.ux34ActiveKey("t1")
	if !ux34IsDraftKey(blank) || len(a.ux34Tabs("t1")) != 3 {
		t.Fatalf("active %q in %q", blank, a.ux34Tabs("t1"))
	}
	a.ux34SetActiveSide("t1", "s1")
	a.ux34NewBlank("t1")
	if got := a.ux34Tabs("t1"); a.ux34ActiveKey("t1") != blank || len(got) != 3 {
		t.Fatalf("a second untouched blank: %q", got)
	}
	a.draft[blank] = "half a question"
	a.ux34NewBlank("t1")
	second := a.ux34ActiveKey("t1")
	if second == blank || !ux34IsDraftKey(second) || a.draft[second] != "" {
		t.Fatalf("second draft %q beside %q", second, blank)
	}
	for _, k := range []string{blank, second} {
		if p, ok := ux34DraftParent(k); !ok || p != "t1" {
			t.Fatalf("%q belongs to %q", k, p)
		}
	}

	// A closed one opened again takes the untouched blank's place.
	if got := a.ux34Closed("t1"); !slices.Equal(got, []string{"s3"}) {
		t.Fatalf("closed: %q", got)
	}
	a.ux34SetActiveSide("t1", "s3")
	if got := a.ux34Tabs("t1"); !slices.Equal(got, []string{"s1", "s2", blank, "s3"}) {
		t.Fatalf("after reopening: %q", got)
	}

	// Closing shows the neighbour: the right one, else the left.
	a.ux34SetActiveSide("t1", "s1")
	a.ux34CloseTab("t1", "s1")
	if got := a.ux34ActiveKey("t1"); got != "s2" {
		t.Fatalf("after closing s1: %q", got)
	}
	a.ux34SetActiveSide("t1", "s3")
	a.ux34CloseTab("t1", "s3")
	if got := a.ux34ActiveKey("t1"); got != blank {
		t.Fatalf("after closing the last: %q", got)
	}
	a.ux34CloseTab("t1", "s2") // one not on screen moves nothing
	if got := a.ux34ActiveKey("t1"); got != blank {
		t.Fatalf("after closing another: %q", got)
	}
	a.ux34CloseTab("t1", blank)
	if got := a.ux34Tabs("t1"); len(got) != 1 || !a.ux34Untouched(got[0]) {
		t.Fatalf("with none left: %q", got)
	}
	if a.draft[blank] != "" {
		t.Fatal("a closed draft kept its text")
	}
	if got := a.ux34Closed("t1"); len(got) != 3 || got[2] == "x1" {
		t.Fatalf("closed: %q", got)
	}
	if ux34Of("s1").Shown != 0 || ux34Of("x1").Shown != 1 {
		t.Fatal("the records don't say what is open")
	}
}

func TestUx34TabsSurviveARestart(t *testing.T) {
	a := ux34TabsApp(t)
	a.ux34SetActiveSide("t1", "s3")
	a.ux34CloseTab("t1", "s1")
	b, _ := liveApp()
	if got := b.ux34OpenTabs("t1"); !slices.Equal(got, []string{"s2", "s3"}) {
		t.Fatalf("tabs after a restart: %q", got)
	}
	if got := b.ux34Closed("t1"); !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("closed after a restart: %q", got)
	}
}

func TestUx34RemovedSideChatLeavesItsTab(t *testing.T) {
	a := ux34TabsApp(t)
	a.ux34SetActiveSide("t1", "s1")
	a.removeThread("s1")
	if got := a.ux34Tabs("t1"); !slices.Equal(got, []string{"s2"}) || a.ux34ActiveSide("t1") != "s2" {
		t.Fatalf("after s1 went: %q, on %q", got, a.ux34ActiveSide("t1"))
	}
	a.ux34Undelete("s1") // Undo: still a side chat, not a copy of t1
	if sd := ux34Of("s1"); sd == nil || sd.Parent != "t1" {
		t.Fatalf("after Undo: %+v", sd)
	}
	if got := a.ux34Closed("t1"); !slices.Contains(got, "s1") {
		t.Fatalf("closed after Undo: %q", got)
	}
}

func TestUx34NameOf(t *testing.T) {
	long := strings.Repeat("word ", 40)
	for in, want := range map[string]string{
		"Why two stores?":             "Why two stores?",
		"\n\n## Heading  here\nmore":  "Heading here",
		"> quoted\nthen the question": "quoted",
		"":                            "",
		" \n\t":                       "",
		"为什么要两个存储？\n第二行":              "为什么要两个存储？",
	} {
		if got := ux34NameOf(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := ux34NameOf(long); len([]rune(got)) > ux34NameMax+1 || !strings.HasSuffix(got, "…") {
		t.Errorf("long: %q", got)
	}
}

// Two questions sent one after the other, the first still being made: both
// become side chats, each in its own tab.
func TestUx34TwoSideChatsAtOnce(t *testing.T) {
	ux34Sides = map[string]*ux34Side{}
	defer func() {
		ux34Sides = nil
		clear(ux34Busy)
	}()
	release := make(chan struct{})
	var mu sync.Mutex
	titles := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/threads/t1/branch":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			title, _ := body["title"].(string)
			if title == "" {
				title, _ = body["name"].(string)
			}
			mu.Lock()
			titles = append(titles, title)
			mu.Unlock()
			if strings.HasPrefix(title, "First") {
				<-release
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "side-" + strings.ToLower(strings.Fields(title + " x")[0]), "title": title, "model": "p:m1", "messages": []any{}})
		case r.URL.Path == "/api/threads":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	a.socket = &api.Socket{}
	var postMu sync.Mutex
	a.post = func(fn func()) {
		postMu.Lock()
		defer postMu.Unlock()
		fn()
	}
	do := func(fn func()) {
		postMu.Lock()
		defer postMu.Unlock()
		fn()
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			done := false
			do(func() { done = ok() })
			if done {
				return
			}
		}
		do(func() { t.Fatalf("timed out: %s; tabs %q", what, a.ux34Tabs("t1")) })
	}
	a.models = []api.Model{{ProviderID: "p", ID: "m1"}}
	a.state("t1").data.Model = "p:m1"
	a.handleEvent(ev("message_added", mustMsg("u1", "user", "hi", 0)))
	a.cmpInit()

	var first string
	do(func() {
		a.ux34Open("t1", "First question?")
		first = a.ux34ActiveKey("t1")
		if !ux34Busy[first] {
			t.Errorf("the first question was not sent from %q", first)
		}
		a.ux34CloseTab("t1", first) // not while its thread is being made
		if a.ux34ActiveKey("t1") != first {
			t.Error("a side chat being made was closed")
		}
		a.ux34Open("t1", "Second question?")
		if k := a.ux34ActiveKey("t1"); k == first || !ux34Busy[k] {
			t.Errorf("the second question was not sent from a tab of its own: %q", k)
		}
	})
	wait("the second side chat", func() bool { return ux34Of("side-second") != nil })
	do(func() {
		if got := a.ux34Tabs("t1"); !slices.Equal(got, []string{first, "side-second"}) {
			t.Errorf("tabs: %q", got)
		}
	})
	close(release)
	wait("the first side chat", func() bool { return ux34Of("side-first") != nil })
	do(func() {
		if got := a.ux34Tabs("t1"); !slices.Equal(got, []string{"side-first", "side-second"}) {
			t.Errorf("tabs: %q", got)
		}
		if got := a.ux34ActiveSide("t1"); got != "side-second" {
			t.Errorf("on screen: %q; the first one finishing moved it", got)
		}
		if sd := ux34Of("side-first"); sd.Title != "First question?" || sd.Shown != 1 {
			t.Errorf("record: %+v", sd)
		}
		if len(ux34Busy) != 0 {
			t.Errorf("still busy: %v", ux34Busy)
		}
	})
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(titles, "First question?") || !slices.Contains(titles, "Second question?") {
		t.Errorf("titles sent: %q", titles)
	}
}

// The strip switches, closes and lists side chats ($ALMA_FEAT_SHOTS saves
// the whole window in both looks and every language).
func TestUx34TabStrip(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	for _, lang := range []string{"en", "zh", "ja", "ru", "ko"} {
		t.Run(lang, func(t *testing.T) {
			i18n.SetLanguage(lang)
			T := i18n.T
			dark := lang == "zh" || lang == "ru"
			mode := map[bool]string{true: "dark", false: "light"}[dark]
			a := ux34TabsApp(t)
			a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}}
			a.themeSetting = mode
			tt := ui.NewTester(a.View, 1400, 820)
			tt.SetScale(2)
			tt.SetDark(dark)
			tt.Frame()
			a.ux34Open("t1", "")
			// The sidebar lists the same chats: the dock's is the rightmost.
			click := func(s string) {
				t.Helper()
				var at ui.Rect
				for _, r := range tt.FindAll(s) {
					if r.X > at.X {
						at = r
					}
				}
				if at.X < 700 {
					t.Fatalf("no %q in the dock: %v", s, tt.Texts())
				}
				tt.ClickAt(at.X+at.W/2, at.Y+at.H/2)
			}
			featShot(t, tt, "tabs-"+lang)
			if !tt.HasText("Answer of s2.") {
				t.Fatalf("the active side chat is not shown: %v", tt.Texts())
			}
			click("Why two stores?")
			a.generating["s2"] = true
			featShot(t, tt, "switched-"+lang)
			if a.ux34ActiveSide("t1") != "s1" || !tt.HasText("Answer of s1.") || tt.HasText("Answer of s2.") {
				t.Fatalf("on %q: %v", a.ux34ActiveSide("t1"), tt.Texts())
			}
			click(T("chat.sideChat.newChat", ""))
			featShot(t, tt, "blank-"+lang)
			if !tt.HasText(T("chat.sideChat.emptySubtitle", "")) || len(a.ux34Tabs("t1")) != 3 {
				t.Fatalf("no blank side chat in %q", a.ux34Tabs("t1"))
			}
			click(T("chat.sideChat.history", ""))
			featShot(t, tt, "history-"+lang)
			click("What about Windows?")
			featShot(t, tt, "reopened-"+lang)
			if a.ux34ActiveSide("t1") != "s3" || !tt.HasText("Answer of s3.") {
				t.Fatalf("on %q after opening a closed one", a.ux34ActiveSide("t1"))
			}
			// Many: the strip scrolls and "+" stays in reach.
			for i := range 9 {
				id := fmt.Sprintf("m%d", i)
				ux34Sides[id] = &ux34Side{Parent: "t1", Title: fmt.Sprintf("Another question number %d", i)}
				a.state(id).data = &api.ThreadWithMessages{Thread: api.Thread{ID: id}, Messages: []api.Message{ux34Msg(id+"u", "user", "q"), ux34Msg(id+"a", "assistant", "Answer of "+id+".")}}
				a.ux34SetActiveSide("t1", id)
			}
			featShot(t, tt, "many-"+lang)
			click(T("chat.sideChat.newChat", ""))
			tt.Frame()
			if !ux34IsDraftKey(a.ux34ActiveKey("t1")) {
				t.Fatalf("on %q after \"+\"", a.ux34ActiveKey("t1"))
			}
		})
	}
}
