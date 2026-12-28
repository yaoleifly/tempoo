package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Switching away from an untouched fresh chat must not mutate a.threads inside
// ui.List's click callback: mergeThreadMeta prepends fresh chats at index 0, so
// synchronous removal mid-frame shifts every later row/header index and leaves
// the tail index nil.
func TestSbGroupHeaderFreshThreadSwitchNoPanic(t *testing.T) {
	strPtr := func(v string) *string { return &v }
	for _, tc := range []struct {
		name       string
		collapsing bool
		prepend    bool
	}{
		{name: "collapsed_prepended", collapsing: false, prepend: true},
		{name: "collapsing_prepended", collapsing: true, prepend: true},
		{name: "collapsed_tail", collapsing: false, prepend: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := liveApp()
			a.settingsTree = map[string]any{}
			a.sidebarMode = "project"
			a.sidebarShown = true
			a.sbInit()

			now := time.Now().UTC()
			fresh := api.Thread{
				ID:          "fresh",
				Title:       api.NewThreadTitle,
				WorkspaceID: strPtr("p2"),
				UpdatedAt:   now.Format(time.RFC3339),
			}
			t1 := api.Thread{ID: "t1", Title: "Existing chat", WorkspaceID: strPtr("p1"), UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339)}
			tAlpha2 := api.Thread{ID: "t-alpha-2", Title: "Alpha second", WorkspaceID: strPtr("p1"), UpdatedAt: now.Add(-90 * time.Minute).Format(time.RFC3339)}
			t2 := api.Thread{ID: "t2", Title: "Other chat", WorkspaceID: strPtr("p2"), UpdatedAt: now.Add(-2 * time.Hour).Format(time.RFC3339)}
			t3 := api.Thread{ID: "t3", Title: "Gamma chat", WorkspaceID: strPtr("p3"), UpdatedAt: now.Add(-3 * time.Hour).Format(time.RFC3339)}
			a.sb.workspaces = []api.Workspace{
				{ID: "p1", Name: "Alpha", Path: "/src/alpha"},
				{ID: "p2", Name: "Beta", Path: "/src/beta"},
				{ID: "p3", Name: "Gamma", Path: "/src/gamma"},
			}
			if tc.prepend {
				a.threads = []api.Thread{fresh, t1, tAlpha2, t2, t3}
			} else {
				a.threads = []api.Thread{t1, tAlpha2, t2, t3, fresh}
			}
			a.current = "fresh"
			a.state("t1").data = &api.ThreadWithMessages{Thread: t1}
			a.state("fresh").data = &api.ThreadWithMessages{Thread: fresh}
			a.sbMarkFresh("fresh")
			a.unread["t2"] = true
			if !tc.collapsing {
				a.sb.projCollapsed["p2"] = true
			}
			a.sbTouch()

			tt := ui.NewTester(a.View, 1100, 760)
			tt.Frame()
			if tc.collapsing {
				a.sbProjToggle("p2")
			}
			tt.Advance(16 * time.Millisecond)
			tt.Frame()

			if tc.collapsing && a.sb.mo.closeID != "p2" {
				t.Fatalf("expected p2 to be collapsing, closeID=%q", a.sb.mo.closeID)
			}
			if err := tt.Click("Existing chat"); err != nil {
				t.Fatalf("click existing chat: %v", err)
			}
			// Immediately after the click frame (before advancing another frame),
			// sibling rows built after the clicked row must not be dropped by
			// mid-frame index shifting, while fresh is flushed right after list build.
			if !tt.HasText("Alpha second") || !tt.HasText("Gamma chat") {
				t.Fatalf("mid-frame index shift dropped sibling rows on click frame (Alpha second=%v, Gamma chat=%v)", tt.HasText("Alpha second"), tt.HasText("Gamma chat"))
			}
			if a.threadByID("fresh") != nil {
				t.Fatalf("fresh thread was not flushed at end of click frame")
			}
			tt.Advance(16 * time.Millisecond)
			tt.Frame()

			if a.current != "t1" {
				t.Fatalf("current = %q, want t1", a.current)
			}
			if !a.unread["t2"] {
				t.Fatalf("unrelated unread state on t2 was lost")
			}
			if !tt.HasText("Beta") || !tt.HasText("Alpha second") || !tt.HasText("Gamma chat") {
				t.Fatalf("expected project headers and sibling rows intact after switch")
			}
		})
	}
}

func TestSbProjBuildSkipsStaleThreadIndices(t *testing.T) {
	strPtr := func(v string) *string { return &v }
	now := time.Now().UTC().Format(time.RFC3339)

	for _, tc := range []struct {
		name      string
		collapsed bool
	}{
		{name: "expanded", collapsed: false},
		{name: "collapsed", collapsed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := liveApp()
			a.settingsTree = map[string]any{}
			a.sidebarMode = "project"
			a.sidebarShown = true
			a.sbInit()
			a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Alpha", Path: "/src/alpha"}}
			a.threads = []api.Thread{
				{ID: "t1", Title: "Live chat", WorkspaceID: strPtr("p1"), UpdatedAt: now},
			}
			a.current = "t1"
			if tc.collapsed {
				a.sb.projCollapsed["p1"] = true
			}
			// Simulate a stale cached visibility slice holding an out-of-range index.
			a.sb.vis = []int{0, 99}
			a.sb.visKey = a.sbVisKeyNow()
			a.sb.projKey = sbProjKey{}

			a.sbProjBuild()

			if a.sb.proj.total != 1 {
				t.Fatalf("proj.total = %d, want 1", a.sb.proj.total)
			}
			for _, it := range a.sb.projItems {
				if it.kind == sbPKRow && it.ti == 99 {
					t.Fatalf("stale thread index 99 leaked into projItems")
				}
			}
		})
	}
}
