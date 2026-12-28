package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// "Ask every time" asks in the group's menu and under "In another
// workspace" too; a default agent starts there without asking (Discord:
// Felix).
func TestHdsAskEveryTimeAsksEverywhere(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))

	f := &hdsAgentsFake{second: true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.serve(w, r) {
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	a, _ := liveApp()
	ch := make(chan func(), 1024)
	a.post = func(fn func()) { ch <- fn }
	a.hdsConnect(srv.URL)
	tt := ui.NewTester(a.View, 1200, 760)
	frames := func(n int) {
		for range n {
			for drained := false; !drained; {
				select {
				case fn := <-ch:
					fn()
				default:
					drained = true
				}
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(1)
	if a.hds.reg == nil {
		t.Fatal("no herdr registry")
	}
	t.Cleanup(a.hds.reg.Close)
	a.navigate(a.hdsSidePath(true))
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ready := func() bool {
		st := a.hdsSelected().State
		return st.HerdrOnline && len(st.Snapshot.Workspaces) == 2 && st.Installed != nil
	}
	for ctx.Err() == nil && !ready() {
		frames(5)
		time.Sleep(10 * time.Millisecond)
	}
	if !ready() {
		t.Fatal("the fake herdr never came online")
	}

	home := func() {
		a.hds.creating, a.hds.newTabMenu, a.hds.ctxMenu, a.hds.nc.open = nil, false, nil, false
		a.navigate(herdr.PaneRoute(herdr.LocalHostID, "p1"))
		frames(60)
	}
	group := herdr.ThreadGroup{ID: "grp_1", Name: "Release"}
	inGroup := func() {
		t.Helper()
		ws := *a.hdsSelected().State.Snapshot.FindWorkspace("w2")
		a.hdsOpenCtx(&hdsCtxMenu{group: &group, groupTabs: []string{"t2"}, groupWS: &ws, x: 60, y: 200})
		frames(40)
		if err := tt.Click("New chat in group"); err != nil {
			t.Fatalf("New chat in group: %v (texts=%v)", err, tt.Texts())
		}
		frames(40)
	}
	elsewhere := func() {
		t.Helper()
		a.hds.newTabMenu = true
		frames(60)
		at, ok := tt.Find("In another workspace")
		if !ok {
			t.Fatalf("no In another workspace in %v", tt.Texts())
		}
		for _, r := range tt.FindAll("docs") {
			if r.Y > at.Y && r.X+r.W > at.X && r.X < at.X+195 {
				tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
				frames(40)
				return
			}
		}
		t.Fatalf("no docs under In another workspace: %v", tt.FindAll("docs"))
	}
	started := func(where string, inGroup bool) {
		t.Helper()
		c := a.hds.creating
		if c == nil || c.agent != "claude" || c.ws.ID != "w2" {
			t.Fatalf("%s: creating = %+v, want claude in w2", where, c)
		}
		if got := c.group != nil && c.group.ID == group.ID; got != inGroup {
			t.Fatalf("%s: group = %+v, want in the group: %v", where, c.group, inGroup)
		}
	}

	for _, at := range []struct {
		name  string
		open  func()
		group bool
	}{{"New chat in group", inGroup, true}, {"In another workspace", elsewhere, false}} {
		// Ask every time.
		a.settingsTree = map[string]any{}
		home()
		at.open()
		if a.hds.creating != nil {
			t.Fatalf("%s: started %q without asking", at.name, a.hds.creating.agent)
		}
		if !a.hds.nc.open || a.hds.nc.ws != "w2" {
			t.Fatalf("%s: picker = %+v, want open on w2", at.name, a.hds.nc)
		}
		if at.group != tt.HasText(group.Name) {
			t.Errorf("%s: the picker names the group: %v, want %v", at.name, !at.group, at.group)
		}
		a.hdncStart(a.hdsSelected(), "claude")
		frames(4)
		started(at.name+", asked", at.group)

		// A default agent that is installed starts right away.
		a.settingsTree = map[string]any{"general": map[string]any{"herdrDefaultAgent": "claude"}}
		home()
		at.open()
		if a.hds.nc.open {
			t.Fatalf("%s: asked although a default is set", at.name)
		}
		started(at.name+", default", at.group)

		// One this computer doesn't have: asked, as the pen and ⌘N do.
		a.settingsTree = map[string]any{"general": map[string]any{"herdrDefaultAgent": "codex"}}
		home()
		at.open()
		if a.hds.creating != nil || !a.hds.nc.open {
			t.Fatalf("%s: default not installed: creating %+v, picker open %v", at.name, a.hds.creating, a.hds.nc.open)
		}
	}

	// ⌘N after a group's picker is an ordinary new chat.
	a.settingsTree = map[string]any{}
	home()
	inGroup()
	a.hds.nc.open = false
	frames(20)
	a.hdncNewChat()
	if a.hds.nc.group != nil {
		t.Fatalf("⌘N kept the group %+v", a.hds.nc.group)
	}
}
