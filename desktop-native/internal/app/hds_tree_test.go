package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsTreeRig is the Agents list in the Tree style over conversations in
// folders of ~/code, one workspace with nothing in it.
type hdsTreeRig struct {
	a   *App
	tt  *ui.Tester
	sel hdsSel
}

func newHdsTreeRig(t *testing.T, dark bool) *hdsTreeRig {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	home := "/Users/me/code/"
	snap := herdr.Snapshot{Workspaces: []herdr.Workspace{
		{ID: "w1", Label: "alma", Folder: home + "alma"},
		{ID: "w2", Label: "site", Folder: home + "site"},
		{ID: "w3", Label: "notes", Folder: home + "notes"},
	}}
	for _, x := range []struct {
		id, ws, dir, title string
		st                 herdr.AgentStatus
	}{
		{"t1", "w1", "alma", "Plan the release", herdr.StatusIdle},
		{"t2", "w1", "alma/server", "Move the queue to SQLite", herdr.StatusWorking},
		{"t3", "w1", "alma/apps/ios", "Fold the sidebar", herdr.StatusIdle},
		{"t4", "w1", "alma/apps/android", "Draw tables narrower", herdr.StatusBlocked},
		{"t5", "w2", "site", "Rewrite the pricing page", herdr.StatusIdle},
		{"t6", "w2", "", "Compare the two mock-ups", herdr.StatusIdle},
	} {
		dir := strings.TrimSuffix(home+x.dir, "/")
		tab := herdr.Tab{ID: x.id, WorkspaceID: x.ws, Label: x.title, AgentStatus: x.st}
		snap.Tabs = append(snap.Tabs, tab)
		snap.Panes = append(snap.Panes, herdr.Pane{ID: "hc:" + x.id, TabID: x.id, WorkspaceID: x.ws, Cwd: dir, Agent: "codex", AgentStatus: x.st, Title: x.title})
	}
	store := herdr.NewStore(&herdr.Backend{HostID: herdr.LocalHostID})
	r := &hdsTreeRig{}
	r.a, _ = tlApp(4, 0)
	r.a.hds.foldedRead, r.a.hds.wsStyle = true, hdsWsTree
	p := theme.Light()
	if dark {
		p = theme.Dark()
	}
	r.sel = hdsSel{Host: &herdr.Host{ID: herdr.LocalHostID}, Store: store, Activity: herdr.NewActivity(store, nil),
		State: herdr.State{Connected: true, Live: true, HerdrOnline: true, Available: herdr.AvailYes, Snapshot: snap, Seq: 1}}
	r.tt = ui.NewTester(func(c *ui.Context) {
		r.a.ux3Begin()
		ui.Column(c).Size(280, 700).Background(p.Sidebar).Children(func() { r.a.hdsNav(c, p, r.sel) })
	}, 280, 700)
	r.tt.SetScale(2)
	r.tt.SetDark(dark)
	r.settle()
	return r
}

func (r *hdsTreeRig) settle() {
	for range 6 {
		r.tt.Frame()
	}
	r.tt.Advance(time.Second)
	r.tt.Frame()
}

// order is the texts of want as they stand from the top.
func (r *hdsTreeRig) order(want ...string) []string {
	var out []string
	for _, s := range r.tt.Texts() {
		if slices.Contains(want, s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func TestHdsTree(t *testing.T) {
	r := newHdsTreeRig(t, false)
	artThumbShot(t, r.tt, "tree-light")
	all := []string{"alma", "apps", "ios", "android", "server", "site", "notes", "Plan the release", "Fold the sidebar",
		"Move the queue to SQLite", "Rewrite the pricing page", "Compare the two mock-ups"}
	if got, want := r.order(all...), []string{"alma", "server", "Move the queue to SQLite", "apps", "ios", "Fold the sidebar", "android",
		"Plan the release", "site", "Rewrite the pricing page", "notes", "Compare the two mock-ups"}; !slices.Equal(got, want) {
		// The one waiting is under Needs you first, so its title is left out.
		t.Fatalf("the tree reads\n%q\nwant\n%q", got, want)
	}
	if r.tt.HasText("All") {
		t.Error("the workspace filter still shows")
	}

	// A folder closes over what is in it, and stays closed.
	if err := r.tt.Click("apps"); err != nil {
		t.Fatal(err)
	}
	r.settle()
	if r.tt.HasText("Fold the sidebar") || !r.tt.HasText("Plan the release") {
		t.Errorf("closed apps: %q", r.tt.Texts())
	}
	if !r.tt.HasText("2") {
		t.Error("a closed folder doesn't say how many are in it")
	}
	artThumbShot(t, r.tt, "tree-closed")
	var kept []string
	artPrefGet(hdsTreeFoldPref, &kept)
	if len(kept) != 1 || !strings.HasSuffix(kept[0], "/Users/me/code/alma/apps") {
		t.Errorf("kept as closed: %q", kept)
	}

	// Opening a conversation from elsewhere opens the folders over it;
	// closing them again after that is left alone.
	open := func(id string) {
		r.a.navigate(herdr.PaneRoute(herdr.LocalHostID, "hc:"+id))
		r.settle()
	}
	open("t5")
	if r.tt.HasText("Fold the sidebar") {
		t.Error("another folder's conversation opened apps")
	}
	open("t3")
	if !r.tt.HasText("Fold the sidebar") {
		t.Fatalf("the open conversation is hidden: %q", r.tt.Texts())
	}
	if err := r.tt.Click("apps"); err != nil {
		t.Fatal(err)
	}
	r.settle()
	if r.tt.HasText("Fold the sidebar") {
		t.Error("the folder of the open conversation can't be closed")
	}
}

func TestHdsTreeDark(t *testing.T) {
	r := newHdsTreeRig(t, true)
	r.a.navigate(herdr.PaneRoute(herdr.LocalHostID, "hc:t3"))
	r.settle()
	artThumbShot(t, r.tt, "tree-dark")
	if b, ok := r.tt.Find("Fold the sidebar"); !ok || b.X < 40 {
		t.Errorf("a conversation three folders in stands at %v", b)
	}
}

// The tree is worked out once for the same list.
func TestHdsTreeIsKept(t *testing.T) {
	r := newHdsTreeRig(t, false)
	was := r.a.hds.tree.top
	r.tt.Invalidate()
	r.settle()
	if r.a.hds.tree.top != was {
		t.Error("worked out again with nothing changed")
	}
	r.sel.State.Snapshot.Panes[0].Cwd = "/Users/me/code/site"
	r.sel.State.Seq++
	r.settle()
	if r.a.hds.tree.top == was {
		t.Error("a conversation moved and the tree didn't")
	}
}
