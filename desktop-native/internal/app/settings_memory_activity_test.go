package app

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Memories from screen activity can be listed and cleared on their own, and
// kept out of chats (Discord: jym).
func TestMemoryActivityApart(t *testing.T) {
	var mu sync.Mutex
	var reqs []string
	activity := 2
	a, ch := newUnloadedSettingsApp(t, "memory", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/api/memories") && r.URL.Path != "/api/memories/stats" {
			reqs = append(reqs, r.Method+" "+r.URL.String()+" "+string(body))
		}
		const act = `{"id":"m1","content":"edits main.go","metadata":{"source":"auto","activitySource":"activity_session"},"createdAt":"2026-12-23T00:00:00Z"}`
		const chat = `{"id":"m2","content":"likes tea","metadata":{"source":"auto"},"createdAt":"2026-12-23T00:00:00Z"}`
		switch {
		case r.URL.Path == "/api/settings":
			io.WriteString(w, `{"memory":{"enabled":true,"autoRetrieve":true,"source":"builtin"}}`)
		case r.URL.Path == "/api/memories/clear":
			activity = 0
			io.WriteString(w, `{"deleted":2}`)
		case r.URL.Path == "/api/memories/stats":
			if activity == 0 {
				io.WriteString(w, `{"total":1,"bySource":{"auto":1},"byThread":{}}`)
				return
			}
			io.WriteString(w, `{"total":3,"bySource":{"auto":3},"byThread":{},"activity":2}`)
		case r.URL.Path == "/api/memories" && r.URL.Query().Get("from") == "activity":
			io.WriteString(w, `{"items":[`+act+`],"total":1}`)
		case r.URL.Path == "/api/memories" && activity == 0:
			io.WriteString(w, `{"items":[`+chat+`],"total":1}`)
		case r.URL.Path == "/api/memories":
			io.WriteString(w, `{"items":[`+act+`,`+chat+`],"total":2}`)
		default:
			io.WriteString(w, `{}`)
		}
	})
	tt := ui.NewTester(a.SettingsView, 980, 3000)
	asked := func(want string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range reqs {
			if strings.HasPrefix(r, want) {
				return true
			}
		}
		return false
	}
	wait := func(done func() bool) {
		t.Helper()
		pumpSettingsFrames(t, tt, ch, 5*time.Second, done)
	}
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatal(err)
		}
	}
	const sw = "Include memories from screen activity"
	wait(func() bool { return tt.HasText("likes tea") && tt.HasText("Other") && tt.HasText(sw) })
	seg, _ := tt.Find("Other")
	var chip bool
	for _, r := range tt.FindAll("Screen activity") {
		chip = chip || r.Y > seg.Y+seg.H
	}
	if !chip {
		t.Fatalf("the memory isn't marked: %v", tt.Texts())
	}
	// A memory's row has the card's own colour behind it, in both schemes: it
	// used to be a fixed blue-grey.
	plain := func(scheme string) {
		t.Helper()
		head, ok := tt.Find("Clear all")
		row, ok2 := tt.Find("likes tea")
		if !ok || !ok2 {
			t.Fatalf("%s: no memory list: %v", scheme, tt.Texts())
		}
		im := tt.Image()
		// Beside the row's text, and in the card's padding under Clear All.
		card, in := im.At(int(row.X-4), int(head.Y+head.H+8)), im.At(int(row.X-4), int(row.Y+row.H/2))
		if card != in {
			t.Errorf("%s: a memory's row is %v on a card of %v", scheme, in, card)
		}
	}
	// Past the page's fade, so a picture shows the colours it settles on.
	tt.Advance(time.Second)
	tt.Frame()
	rfSave(t, tt, "memory-activity-all")
	plain("light")
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	rfSave(t, tt, "memory-activity-all-dark")
	plain("dark")
	tt.SetDark(false)
	tt.Frame()

	click("Other")
	wait(func() bool { return asked("GET /api/memories?limit=20&offset=0&from=chat ") })
	click("Screen activity")
	wait(func() bool {
		return asked("GET /api/memories?limit=20&offset=0&from=activity ") && !tt.HasText("likes tea")
	})

	// Clearing now takes only those, through the route an older server lacks.
	click("Clear all")
	wait(func() bool { return pageState[memState](&a.sw, "memory").clearDlg })
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Delete every memory that came from screen activity? Your other memories stay. This action cannot be undone.") {
		t.Fatalf("the dialog doesn't say which: %v", tt.Texts())
	}
	rfSave(t, tt, "memory-activity-clear")
	r := tt.FindAll("Clear all")
	last := r[len(r)-1]
	tt.ClickAt(last.X+last.W/2, last.Y+last.H/2)
	wait(func() bool { return asked(`POST /api/memories/clear {"from":"activity"}`) })
	// With the last of them gone the filter is too, and the list is whole.
	wait(func() bool { return tt.HasText("likes tea") && !tt.HasText("Other") && !tt.HasText(sw) })
	if asked("DELETE ") {
		t.Fatalf("a DELETE went out: %v", reqs)
	}
}

// With an MCP server as the memory, screen activity's memories are still
// Alma's own: their switch and their list stay, and Clear All can only clear
// them (Discord: jym).
func TestMemoryActivityBesideMCP(t *testing.T) {
	var mu sync.Mutex
	var reqs []string
	a, ch := newUnloadedSettingsApp(t, "memory", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		reqs = append(reqs, r.Method+" "+r.URL.String()+" "+string(body))
		switch {
		case r.URL.Path == "/api/settings":
			io.WriteString(w, `{"memory":{"enabled":true,"autoRetrieve":true,"source":"mcp","mcpServer":"magpie"}}`)
		case r.URL.Path == "/api/memories/clear":
			io.WriteString(w, `{"deleted":2}`)
		case r.URL.Path == "/api/memories/stats":
			io.WriteString(w, `{"total":3,"bySource":{"auto":3},"byThread":{},"activity":2}`)
		case r.URL.Path == "/api/memories" && r.URL.Query().Get("from") == "activity":
			io.WriteString(w, `{"items":[{"id":"m1","content":"edits main.go","metadata":{"source":"auto","activitySource":"activity_session"},"createdAt":"2026-12-23T00:00:00Z"}],"total":1}`)
		case r.URL.Path == "/api/memories":
			io.WriteString(w, `{"items":[{"id":"m2","content":"likes tea","metadata":{"source":"auto"},"createdAt":"2026-12-23T00:00:00Z"}],"total":1}`)
		default:
			io.WriteString(w, `{}`)
		}
	})
	tt := ui.NewTester(a.SettingsView, 980, 1600)
	asked := func(want string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range reqs {
			if strings.HasPrefix(r, want) {
				return true
			}
		}
		return false
	}
	wait := func(done func() bool) {
		t.Helper()
		pumpSettingsFrames(t, tt, ch, 5*time.Second, done)
	}
	const sw = "Include memories from screen activity"
	wait(func() bool { return tt.HasText("edits main.go") && tt.HasText(sw) })
	if tt.HasText("likes tea") || tt.HasText("Other") || tt.HasText("Embedding model") {
		t.Fatalf("the built-in memory shows: %v", tt.Texts())
	}
	rfSave(t, tt, "memory-activity-mcp")
	if err := tt.Click(sw); err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return !a.sw.on("memory.activityInChats") })
	if err := tt.Click("Clear all"); err != nil {
		t.Fatal(err)
	}
	st := pageState[memState](&a.sw, "memory")
	wait(func() bool { return st.clearDlg })
	// Even with the filter gone, only screen activity's are cleared.
	st.from = ""
	a.memClearAll(st)
	wait(func() bool { return asked(`POST /api/memories/clear {"from":"activity"}`) })
	if asked("DELETE /api/memories") {
		t.Fatal("cleared everything")
	}
}
