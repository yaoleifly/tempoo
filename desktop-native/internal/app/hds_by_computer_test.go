package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// newHdsComputersRig is the list by workspace of a computer that reaches two
// others over SSH, one of them without a workspace yet.
func newHdsComputersRig(t *testing.T, dark bool) *hdsTreeRig {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	snap := herdr.Snapshot{Workspaces: []herdr.Workspace{
		{ID: "w3", Label: "queue", Machine: "build-box", Folder: "/srv/queue"},
		{ID: "w1", Label: "alma", Folder: "/Users/me/code/alma"},
		{ID: "w2", Label: "site", Folder: "/Users/me/code/site"},
		{ID: "w4", Label: "alma", Machine: "build-box", Folder: "/srv/alma"},
	}}
	for _, x := range []struct {
		id, ws, title string
		st            herdr.AgentStatus
	}{
		{"t1", "w1", "Plan the release", herdr.StatusIdle},
		{"t2", "w2", "Rewrite the pricing page", herdr.StatusIdle},
		{"t3", "w3", "Move the queue to SQLite", herdr.StatusWorking},
		{"t4", "w4", "Run the Linux tests", herdr.StatusIdle},
	} {
		tab := herdr.Tab{ID: x.id, WorkspaceID: x.ws, Label: x.title, AgentStatus: x.st}
		snap.Tabs = append(snap.Tabs, tab)
		snap.Panes = append(snap.Panes, herdr.Pane{ID: "hc:" + x.id, TabID: x.id, WorkspaceID: x.ws, Agent: "codex", AgentStatus: x.st, Title: x.title})
	}
	store := herdr.NewStore(&herdr.Backend{HostID: herdr.LocalHostID})
	r := &hdsTreeRig{}
	r.a, _ = tlApp(4, 0)
	r.a.hds.foldedRead, r.a.hds.byWorkspace = true, true
	r.a.hds.ssh.seq = map[string]int{herdr.LocalHostID: 1}
	r.a.hds.ssh.list = map[string][]herdr.SSHMachine{herdr.LocalHostID: {{Name: "build-box", State: "connected"}, {Name: "spare"}}}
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

// hdsListOrder is the texts of want in the order the list has them. The
// filter chips above the list name the workspaces and computers too, so
// the last place of each one counts.
func hdsListOrder(r *hdsTreeRig, want ...string) []string {
	texts := r.tt.Texts()
	at := func(s string) int {
		for i := len(texts) - 1; i >= 0; i-- {
			if texts[i] == s {
				return i
			}
		}
		return -1
	}
	got := slices.DeleteFunc(slices.Clone(want), func(s string) bool { return at(s) < 0 })
	slices.SortFunc(got, func(a, b string) int { return at(a) - at(b) })
	return got
}

func reversed(s []string) []string {
	s = slices.Clone(s)
	slices.Reverse(s)
	return s
}

func TestHdsByComputer(t *testing.T) {
	r := newHdsComputersRig(t, false)
	artThumbShot(t, r.tt, "computers-light")
	here := hdsHostName(r.sel.Host)
	all := []string{here, "site", "build-box", "queue", "spare", "Plan the release", "Rewrite the pricing page", "Move the queue to SQLite", "Run the Linux tests"}
	if got, want := hdsListOrder(r, all...), []string{here, "Plan the release", "site", "Rewrite the pricing page",
		"build-box", "queue", "Move the queue to SQLite", "Run the Linux tests", "spare"}; !slices.Equal(got, want) {
		t.Fatalf("by computer the list reads\n%q\nwant\n%q", got, want)
	}
	// The filter chips above the list do name both, so only the list counts.
	texts := r.tt.Texts()
	for _, s := range texts[len(texts)-1-slices.Index(reversed(texts), here):] {
		if strings.Contains(s, "alma · ") {
			t.Errorf("a workspace under its computer names it again: %q", s)
		}
	}

	// A computer folds over its workspaces and says how many are in it.
	heads := r.tt.FindAll("build-box")
	if len(heads) == 0 {
		t.Fatalf("no build-box: %q", r.tt.Texts())
	}
	head := heads[len(heads)-1]
	r.tt.ClickAt(head.X+head.W/2, head.Y+head.H/2)
	r.settle()
	if r.tt.HasText("Run the Linux tests") || !r.tt.HasText("Plan the release") || !r.tt.HasText("2") {
		t.Errorf("closed build-box: %q", r.tt.Texts())
	}
	artThumbShot(t, r.tt, "computers-closed")

	// A conversation opened from elsewhere opens its computer.
	r.a.navigate(herdr.PaneRoute(herdr.LocalHostID, "hc:t1"))
	r.settle()
	if r.tt.HasText("Run the Linux tests") {
		t.Error("another computer's conversation opened build-box")
	}
	r.a.navigate(herdr.PaneRoute(herdr.LocalHostID, "hc:t4"))
	r.settle()
	if !r.tt.HasText("Run the Linux tests") {
		t.Errorf("the open conversation is hidden: %q", r.tt.Texts())
	}
}

// The + on a computer opens New workspace on that computer.
func TestHdsByComputerNewWorkspace(t *testing.T) {
	r := newHdsComputersRig(t, true)
	artThumbShot(t, r.tt, "computers-dark")
	for _, m := range []string{"spare", "build-box", ""} {
		name := m
		if m == "" {
			name = hdsHostName(r.sel.Host)
		}
		r.a.hds.newWs, r.a.hds.newWsMachine = false, "?"
		if err := r.tt.Click("New workspace on " + name); err != nil {
			t.Fatal(err)
		}
		if !r.a.hds.newWs || r.a.hds.newWsMachine != m || r.a.hds.newWsStore != r.sel.Store {
			t.Errorf("+ on %s: open %v on %q", name, r.a.hds.newWs, r.a.hds.newWsMachine)
		}
	}
	r.settle()
	if !r.tt.HasText("Run the Linux tests") {
		t.Error("the + folded its computer")
	}
}

// With one computer, and by status, nothing of this shows.
func TestHdsByComputerOnlyWithSeveral(t *testing.T) {
	r := newHdsComputersRig(t, false)
	r.a.hds.byWorkspace = false
	r.settle()
	if _, ok := r.tt.Find("New workspace on build-box"); ok {
		t.Error("by status the list has computers")
	}
	r.a.hds.byWorkspace, r.a.hds.unreadOnly = true, true
	r.settle()
	if r.tt.HasText("spare") {
		t.Error("only unread, a computer with nothing is listed")
	}
	if l := hdsByComputer([]hdsSpacePart{{ws: herdr.Workspace{ID: "w1"}}}, nil, true); l != nil {
		t.Errorf("one computer: %+v", l)
	}
}
