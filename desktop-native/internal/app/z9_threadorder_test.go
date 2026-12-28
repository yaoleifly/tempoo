package app

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Project chats default to recent activity (active/updated chats jump to the
// top even if a stale projectThreadOrder exists); switching to manual order
// applies and saves dragged order without discarding it across mode toggles
// (Discord: zyd147_79408, 不想睡觉).
func TestZ9ProjectThreadOrder(t *testing.T) {
	old := cvLocalPath
	dir := t.TempDir()
	cvLocalPath = func() string { return filepath.Join(dir, "ls.json") }
	t.Cleanup(func() {
		cvLocalPath = old
		ux39Scope, ux39Loaded = "", false
		ux72Active, ux72Loaded = "", false
	})
	ux39Scope, ux39Loaded = "", true // no project or space kept to
	ux72Active, ux72Loaded = "", true
	a := New()
	a.settingsTree = map[string]any{"ui": map[string]any{}}
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).UTC().Format(time.RFC3339) }
	a.sb.workspaces = []api.Workspace{{ID: "p", Name: "Proj", CreatedAt: at(100)}, {ID: "q", Name: "Quux", CreatedAt: at(100)}}
	p, q := "p", "q"
	a.threads = []api.Thread{
		{ID: "a", WorkspaceID: &p, UpdatedAt: at(1)},
		{ID: "b", WorkspaceID: &p, UpdatedAt: at(2)},
		{ID: "c", WorkspaceID: &p, UpdatedAt: at(3)},
		{ID: "x", WorkspaceID: &q, UpdatedAt: at(1)},
		{ID: "y", WorkspaceID: &q, UpdatedAt: at(2)},
		{ID: "u1", UpdatedAt: at(2)},
		{ID: "u2", UpdatedAt: at(1)},
	}
	a.threadsReady = true
	rows := func() map[string][]string {
		a.sbProjBuild()
		out := map[string][]string{}
		for gi := range a.sb.proj.groups {
			g := &a.sb.proj.groups[gi]
			for _, ti := range g.threads {
				out[g.id] = append(out[g.id], a.sbThread(ti).ID)
			}
		}
		return out
	}
	if got := a.z9SortMode(); got != z9SortRecent {
		t.Fatalf("default sort mode = %q, want %q", got, z9SortRecent)
	}
	if got := rows()["p"]; !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("default recent order: %v, want newest first", got)
	}

	// Switch to manual mode and drag c over a: c takes a's place, live
	a.z9SetSortMode(z9SortManual)
	st := a.z9()
	st.dragged, st.group = "c", "p"
	st.initial = []string{"a", "b", "c"}
	st.local = append([]string(nil), st.initial...)
	from, to := w8Index(st.local, "c"), w8Index(st.local, "a")
	next := append([]string(nil), st.local[:from]...)
	next = append(next[:to], append([]string{"c"}, next[to:]...)...)
	st.local = next
	a.sb.proj.rev++
	if got := rows()["p"]; !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Fatalf("while dragging in manual mode: %v", got)
	}
	a.z9Finalize()
	ui0, _ := a.settingsTree["ui"].(map[string]any)
	m, _ := ui0[z9OrderKey].(map[string]any)
	if got, _ := m["p"].([]any); !reflect.DeepEqual(got, []any{"c", "a", "b"}) {
		t.Fatalf("saved %v", ui0[z9OrderKey])
	}
	got := rows()
	if !reflect.DeepEqual(got["p"], []string{"c", "a", "b"}) || !reflect.DeepEqual(got["q"], []string{"x", "y"}) {
		t.Fatalf("after the drop: %v", got)
	}
	if !reflect.DeepEqual(got[sbUncat], []string{"u2", "u1"}) {
		t.Fatalf("Uncategorized: %v", got[sbUncat])
	}

	// In manual mode: a new chat leads; a message in b moves nothing
	a.threads = append(a.threads, api.Thread{ID: "n", WorkspaceID: &p, UpdatedAt: at(5)})
	a.threads[1].UpdatedAt = now.UTC().Format(time.RFC3339)
	a.sbTouch()
	if got := rows()["p"]; !reflect.DeepEqual(got, []string{"n", "c", "a", "b"}) {
		t.Fatalf("manual with a new chat: %v", got)
	}

	// Switching back to recent activity immediately sorts by UpdatedAt DESC,
	// ignoring projectThreadOrder without deleting it.
	a.z9SetSortMode(z9SortRecent)
	if got := rows()["p"]; !reflect.DeepEqual(got, []string{"b", "a", "c", "n"}) {
		t.Fatalf("recent mode after toggle: %v, want [b a c n]", got)
	}
	if saved, _ := m["p"].([]any); !reflect.DeepEqual(saved, []any{"c", "a", "b"}) {
		t.Fatalf("projectThreadOrder lost after switching to recent: %v", saved)
	}

	// Switching back to manual restores the saved manual order.
	a.z9SetSortMode(z9SortManual)
	if got := rows()["p"]; !reflect.DeepEqual(got, []string{"n", "c", "a", "b"}) {
		t.Fatalf("back to manual: %v", got)
	}

	// A drag that ends where it started saves nothing
	st = a.z9()
	st.dragged, st.group = "a", "q"
	st.initial, st.local = []string{"x", "y"}, []string{"x", "y"}
	ver := a.sb.settingsVer
	a.z9Finalize()
	if a.sb.settingsVer != ver {
		t.Fatalf("an unchanged drag saved q")
	}
}

// Manual order holds still (Discord: 毛丁): a project never dragged keeps
// the order it had at the switch, and where there is no order to go by, chats
// go by when they were created, starred first. A reply moves nothing.
func TestZ9ManualOrderHoldsStill(t *testing.T) {
	old := cvLocalPath
	dir := t.TempDir()
	cvLocalPath = func() string { return filepath.Join(dir, "ls.json") }
	t.Cleanup(func() {
		cvLocalPath = old
		ux39Scope, ux39Loaded = "", false
		ux72Active, ux72Loaded = "", false
	})
	ux39Scope, ux39Loaded = "", true
	ux72Active, ux72Loaded = "", true
	now := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	p, q := "p", "q"
	setup := func(ui map[string]any) (*App, func(string) []string, func(string)) {
		a := New()
		t.Cleanup(a.Close)
		a.settingsTree = map[string]any{"ui": ui}
		a.sb.workspaces = []api.Workspace{{ID: "p", Name: "Proj", CreatedAt: at(100)}, {ID: "q", Name: "Quux", CreatedAt: at(100)}}
		a.threads = []api.Thread{ // recent activity: s, b, c, a; created: c, b, a, s
			{ID: "a", WorkspaceID: &p, CreatedAt: at(30), UpdatedAt: at(9)},
			{ID: "b", WorkspaceID: &p, CreatedAt: at(20), UpdatedAt: at(3)},
			{ID: "c", WorkspaceID: &p, CreatedAt: at(10), UpdatedAt: at(5)},
			{ID: "s", WorkspaceID: &p, CreatedAt: at(40), UpdatedAt: at(39), IsFavorited: true},
			{ID: "x", WorkspaceID: &q, CreatedAt: at(30), UpdatedAt: at(1)},
			{ID: "y", WorkspaceID: &q, CreatedAt: at(20), UpdatedAt: at(2)},
		}
		a.threadsReady = true
		list := func(id string) (out []string) {
			a.sbProjBuild()
			for gi := range a.sb.proj.groups {
				if g := &a.sb.proj.groups[gi]; g.id == id {
					for _, ti := range g.threads {
						out = append(out, a.sbThread(ti).ID)
					}
				}
			}
			return out
		}
		n := 0
		reply := func(id string) {
			n++
			for i := range a.threads {
				if a.threads[i].ID == id {
					a.threads[i].UpdatedAt = now.Add(time.Duration(n) * time.Minute).Format(time.RFC3339)
				}
			}
			a.sbTouch()
		}
		return a, list, reply
	}
	want := func(t *testing.T, when string, got []string, ids ...string) {
		t.Helper()
		if !reflect.DeepEqual(got, ids) {
			t.Fatalf("%s: %v, want %v", when, got, ids)
		}
	}

	t.Run("no order saved", func(t *testing.T) {
		_, list, reply := setup(map[string]any{z9SortKey: z9SortManual})
		want(t, "at first", list("p"), "s", "c", "b", "a")
		reply("a")
		want(t, "after a reply in a", list("p"), "s", "c", "b", "a")
	})

	t.Run("new chats", func(t *testing.T) {
		a, list, reply := setup(map[string]any{z9SortKey: z9SortManual, z9OrderKey: map[string]any{"p": []any{"a", "s", "b", "c"}}})
		a.threads = append(a.threads,
			api.Thread{ID: "n1", WorkspaceID: &p, CreatedAt: at(2), UpdatedAt: at(2)},
			api.Thread{ID: "n2", WorkspaceID: &p, CreatedAt: at(1), UpdatedAt: at(1)})
		a.sbTouch()
		want(t, "two new chats", list("p"), "n2", "n1", "a", "s", "b", "c")
		reply("n1")
		want(t, "after a reply in n1", list("p"), "n2", "n1", "a", "s", "b", "c")
	})

	t.Run("the menu", func(t *testing.T) {
		a, list, reply := setup(map[string]any{z9OrderKey: map[string]any{"q": []any{"y", "x"}}})
		want(t, "recent", list("p"), "s", "b", "c", "a")
		a.z9SetSortMode(z9SortManual)
		want(t, "at the switch", list("p"), "s", "b", "c", "a")
		want(t, "a dragged project", list("q"), "y", "x")
		reply("a")
		reply("c")
		want(t, "after two replies", list("p"), "s", "b", "c", "a")
	})

	t.Run("the settings page", func(t *testing.T) {
		a, list, reply := setup(map[string]any{})
		want(t, "recent", list("p"), "s", "b", "c", "a")
		all := a.z9Frozen()
		if got, _ := all["p"].([]any); !reflect.DeepEqual(got, []any{"s", "b", "c", "a"}) {
			t.Fatalf("frozen %v", all)
		}
		a.settingsTree["ui"] = map[string]any{z9SortKey: z9SortManual, z9OrderKey: all}
		if a.z9Frozen() != nil {
			t.Fatal("manual already, and still something to write")
		}
		reply("a")
		want(t, "after a reply", list("p"), "s", "b", "c", "a")
	})
}

// Live conversation events (generation start/end, new/updated message even in
// a background chat, completion) immediately promote the thread to the top of
// its project; reset syncs and subagent messages do not (Discord: 不想睡觉).
func TestZ9LiveActivityMovesProjectChatToTop(t *testing.T) {
	old := cvLocalPath
	dir := t.TempDir()
	cvLocalPath = func() string { return filepath.Join(dir, "ls.json") }
	t.Cleanup(func() {
		cvLocalPath = old
		ux39Scope, ux39Loaded = "", false
		ux72Active, ux72Loaded = "", false
	})
	ux39Scope, ux39Loaded = "", true
	ux72Active, ux72Loaded = "", true
	a := New()
	// Even with a pre-existing projectThreadOrder from earlier dragging,
	// default mode is recent activity.
	a.settingsTree = map[string]any{"ui": map[string]any{
		z9OrderKey: map[string]any{"p": []any{"a", "b", "c"}},
	}}
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	fmtTS := func(d time.Duration) string { return base.Add(d).Format("2006-01-02T15:04:05.000Z") }
	p := "p"
	a.sb.workspaces = []api.Workspace{{ID: "p", Name: "Proj", CreatedAt: fmtTS(-time.Hour)}}
	a.threads = []api.Thread{
		{ID: "a", WorkspaceID: &p, UpdatedAt: fmtTS(3 * time.Minute)},
		{ID: "b", WorkspaceID: &p, UpdatedAt: fmtTS(2 * time.Minute)},
		{ID: "c", WorkspaceID: &p, UpdatedAt: fmtTS(1 * time.Minute)},
	}
	a.threadsReady = true
	projOrder := func() []string {
		a.sbProjBuild()
		for gi := range a.sb.proj.groups {
			if a.sb.proj.groups[gi].id == "p" {
				var ids []string
				for _, ti := range a.sb.proj.groups[gi].threads {
					ids = append(ids, a.sbThread(ti).ID)
				}
				return ids
			}
		}
		return nil
	}
	send := func(typ string, ts string, payload any) {
		raw, _ := json.Marshal(payload)
		a.handleEvent(api.Event{Type: typ, Data: raw, Timestamp: ts})
	}

	if got := projOrder(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("initial = %v", got)
	}

	// 1. Reset sync must NOT bump c (postmortem/012).
	send("thread_generating", fmtTS(5*time.Minute), map[string]any{"id": "c", "isGenerating": true, "reason": "reset"})
	if got := projOrder(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("after reset sync = %v, want unchanged", got)
	}

	// 2. Starting generation on c moves c to the top immediately (without manual sbProjKey reset).
	send("thread_generating", fmtTS(6*time.Minute), map[string]any{"id": "c", "isGenerating": true})
	if got := projOrder(); !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Fatalf("after thread_generating(true) = %v, want [c a b]", got)
	}

	// 3. Subagent row in b must NOT bump b.
	send("message_added", fmtTS(7*time.Minute), map[string]any{
		"id": "m-sub", "threadId": "b", "parentToolCallId": "tc1",
		"updatedAt": fmtTS(7 * time.Minute),
		"message":   map[string]any{"id": "u-sub", "role": "assistant", "parts": []any{}},
	})
	if got := projOrder(); !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Fatalf("after subagent message = %v, want [c a b]", got)
	}

	// 4. Reply arriving in background thread b (not open in a.states) promotes b immediately.
	send("message_added", fmtTS(8*time.Minute), map[string]any{
		"id": "m1", "threadId": "b",
		"updatedAt": fmtTS(8 * time.Minute),
		"message":   map[string]any{"id": "u1", "role": "assistant", "parts": []any{}},
	})
	if got := projOrder(); !reflect.DeepEqual(got, []string{"b", "c", "a"}) {
		t.Fatalf("after background message_added = %v, want [b c a]", got)
	}

	// 5. generation_completed on a promotes a immediately.
	send("generation_completed", fmtTS(9*time.Minute), map[string]any{"threadId": "a"})
	if got := projOrder(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("after generation_completed = %v, want [a b c]", got)
	}
}

// Settings → User Interface → Project Chat Order writes the order down with
// the switch, as the project's own menu does.
func TestZ9SettingsPageKeepsTheOrder(t *testing.T) {
	sh := newSettingsHarness(t, "ui", 4200)
	ux39Scope, ux39Loaded = "", true
	ux72Active, ux72Loaded = "", true
	t.Cleanup(func() {
		ux39Scope, ux39Loaded = "", false
		ux72Active, ux72Loaded = "", false
	})
	p := "p"
	sh.a.sb.workspaces = []api.Workspace{{ID: "p", Name: "Proj", CreatedAt: "2026-01-01T00:00:00Z"}}
	sh.a.threads = []api.Thread{
		{ID: "a", WorkspaceID: &p, CreatedAt: "2026-01-02T00:00:00Z", UpdatedAt: "2026-02-03T00:00:00Z"},
		{ID: "b", WorkspaceID: &p, CreatedAt: "2026-01-03T00:00:00Z", UpdatedAt: "2026-02-02T00:00:00Z"},
	}
	sh.a.threadsReady = true
	sh.a.sbTouch()
	sh.frames(10)
	sh.click(t, "Manual order")
	sh.waitPut(t, 1)
	saved := map[string]any{}
	sh.mu.Lock()
	for _, put := range sh.puts {
		ui, _ := put["ui"].(map[string]any)
		for k, v := range ui {
			saved[k] = v
		}
	}
	sh.mu.Unlock()
	if saved[z9SortKey] != z9SortManual {
		t.Fatalf("saved %v", saved)
	}
	if got, want := saved[z9OrderKey], (map[string]any{"p": []any{"a", "b"}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved the order %v, want %v", got, want)
	}
}
