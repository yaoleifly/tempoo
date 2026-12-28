package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func jsObj(t *testing.T, v any) *jsonx.Object {
	t.Helper()
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("not an object: %v", v)
	}
	return o
}

// lands is where herdr opens the last chat started, by its own rule for a
// workspace (herdr/task.go findWorkspace: id, name, folder, the folder
// holding it, a part of one name): "<workspace id> <folder>".
func (r *rig) lands() string {
	r.t.Helper()
	r.svc.Wait()
	last := r.herdr.last()
	r.herdr.mu.Lock()
	defer r.herdr.mu.Unlock()
	name, cwd := str(last, "workspace"), str(last, "cwd")
	q := name
	if q == "" {
		q = cwd
	}
	find := func(ok func(w Workspace) bool) *Workspace {
		for i := range r.herdr.spaces {
			if ok(r.herdr.spaces[i]) {
				return &r.herdr.spaces[i]
			}
		}
		return nil
	}
	low := strings.ToLower
	ws := find(func(w Workspace) bool { return w.ID == q })
	for _, ok := range []func(w Workspace) bool{
		func(w Workspace) bool { return low(w.Label) == low(q) },
		func(w Workspace) bool { return w.Folder != "" && w.Folder == q },
		func(w Workspace) bool { return w.Folder != "" && strings.HasPrefix(q, w.Folder+"/") },
	} {
		if ws == nil {
			ws = find(ok)
		}
	}
	if ws == nil {
		n := 0
		for i, w := range r.herdr.spaces {
			if strings.Contains(low(w.Label), low(q)) {
				ws, n = &r.herdr.spaces[i], n+1
			}
		}
		if n != 1 {
			ws = nil
		}
	}
	if ws == nil {
		if cwd == "" || last.Val("new_workspace") != true {
			return "nowhere"
		}
		return "new " + filepath.Base(cwd)
	}
	if cwd == "" {
		cwd = ws.Folder
	}
	return ws.ID + " " + filepath.Base(cwd)
}

func (r *rig) open(spaces ...Workspace) {
	r.herdr.mu.Lock()
	r.herdr.spaces = spaces
	r.herdr.mu.Unlock()
}

// folders makes empty folders to work in.
func folders(t *testing.T, names ...string) []string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(root, filepath.FromSlash(n))
		if err := os.MkdirAll(out[i], 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// A board's workspace is closed, renamed, or one of two of its name: its
// cards run in the folder it was made with, never in another project.
func TestPlaceKeepsItsProject(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after func(app, site string) []Workspace
		want  string
	}{
		{"still open", func(app, site string) []Workspace {
			return []Workspace{{ID: "w2", Label: "site", Folder: site}, {ID: "w1", Label: "app", Folder: app}}
		}, "w1 app"},
		{"closed, a longer name open", func(app, site string) []Workspace {
			return []Workspace{{ID: "w2", Label: "app-site", Folder: site}}
		}, "new app"},
		{"closed, its id given to another", func(app, site string) []Workspace {
			return []Workspace{{ID: "w1", Label: "site", Folder: site}}
		}, "new app"},
		{"closed, another of its name open", func(app, site string) []Workspace {
			return []Workspace{{ID: "w2", Label: "app", Folder: site}}
		}, "new app"},
		{"another of its name before it", func(app, site string) []Workspace {
			return []Workspace{{ID: "w2", Label: "App", Folder: site}, {ID: "w1", Label: "app", Folder: app}}
		}, "w1 app"},
		{"renamed", func(app, site string) []Workspace {
			return []Workspace{{ID: "w2", Label: "app-site", Folder: site}, {ID: "w1", Label: "core", Folder: app}}
		}, "w1 app"},
		{"a terminal of it went into a folder of the project", func(app, site string) []Workspace {
			return []Workspace{{ID: "w2", Label: "site", Folder: site}, {ID: "w1", Label: "app", Folder: filepath.Join(app, "src")}}
		}, "w1 src"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Options{})
			d := folders(t, "app", "site", "app/src")
			r.open(Workspace{ID: "w1", Label: "app", Folder: d[0]})
			b := r.board("workspace", "app")
			r.open(tc.after(d[0], d[1])...)
			if _, msg := r.add(b, "title", "a", "column", "doing"); msg != "" {
				t.Fatal(msg)
			}
			eq(t, r.lands(), tc.want)
		})
	}
}

// A card's place is its own whole or its board's whole.
func TestPlaceIsNotHalfTheBoards(t *testing.T) {
	d := folders(t, "app", "site", "app/web", "lab")
	spaces := []Workspace{{ID: "w1", Label: "app", Folder: d[0]}, {ID: "w2", Label: "site", Folder: d[1]}}
	for _, tc := range []struct {
		name        string
		board, card []any
		want        string
	}{
		{"a card's workspace, a board's folder", []any{"workspace", "", "cwd", d[0]}, []any{"workspace", "site"}, "w2 site"},
		{"a card's folder, a board's workspace", []any{"workspace", "app"}, []any{"cwd", d[1]}, "w2 site"},
		{"a card's folder no workspace has", []any{"workspace", "app"}, []any{"cwd", d[3]}, "new lab"},
		{"a card's folder in the board's workspace", []any{"workspace", "app"}, []any{"cwd", d[2]}, "w1 web"},
		{"nothing of the card's own", []any{"workspace", "app"}, nil, "w1 app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Options{})
			r.open(spaces...)
			b := r.board(tc.board...)
			if _, msg := r.add(b, append([]any{"title", "a", "column", "doing"}, tc.card...)...); msg != "" {
				t.Fatal(msg)
			}
			eq(t, r.lands(), tc.want)
		})
	}
}

// Two open workspaces of one name: the one picked is kept by its folder; a
// name alone says so instead of taking the first.
func TestPlaceOfTwoSameNames(t *testing.T) {
	r := newRig(t, Options{})
	d := folders(t, "a/app", "b/app")
	r.open(Workspace{ID: "w1", Label: "app", Folder: d[0]}, Workspace{ID: "w2", Label: "app", Folder: d[1]})
	b := r.board("workspace", "app")
	c, msg := r.add(b, "title", "a", "column", "doing")
	if !strings.Contains(msg, `There are 2 open workspaces called "app"`) || len(r.herdr.starts()) != 0 {
		t.Fatalf("started %d, said %q", len(r.herdr.starts()), msg)
	}
	v, err := r.svc.UpdateBoard(b, in("workspace", "app", "workspaceFolder", d[1]))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, str(v, "workspaceFolder"), d[1])
	if _, msg = r.update(str(c, "id"), "column", "doing"); msg != "" {
		t.Fatal(msg)
	}
	eq(t, str(r.herdr.last(), "workspace"), "w2")
	// Saved again by a client that knows only names: still the same one.
	if v, err = r.svc.UpdateBoard(b, in("workspace", "app")); err != nil {
		t.Fatal(err)
	}
	eq(t, str(v, "workspaceFolder"), d[1])
}

// The folder is learnt when the workspace is set, and for a board from
// before, when it first runs; it is dropped with the workspace.
func TestPlaceLearnsTheFolder(t *testing.T) {
	r := newRig(t, Options{})
	d := folders(t, "app", "site")
	b := r.board("workspace", "app")
	if _, msg := r.add(b, "title", "a", "column", "doing"); msg != "" {
		t.Fatal(msg)
	}
	eq(t, str(r.herdr.last(), "workspace"), "app") // herdr's workspaces unknown: its name, as before
	r.open(Workspace{ID: "w1", Label: "app", Folder: d[0]}, Workspace{ID: "w2", Label: "my-site", Folder: d[1]})
	if _, msg := r.add(b, "title", "b", "column", "doing"); msg != "" {
		t.Fatal(msg)
	}
	g, err := r.svc.Get(b)
	if err != nil {
		t.Fatal(err)
	}
	bo := g.Val("board")
	eq(t, str(jsObj(t, bo), "workspaceFolder"), d[0])
	eq(t, str(jsObj(t, bo), "workspace"), "app")
	if !strings.Contains(str(r.herdr.last(), "text"), "It runs in: workspace app") {
		t.Fatalf("the chat is told %q", str(r.herdr.last(), "text"))
	}
	// A part of a name, as the command takes one.
	v, err := r.svc.UpdateBoard(b, in("workspace", "site"))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, str(v, "workspaceFolder"), d[1])
	if v, err = r.svc.UpdateBoard(b, in("workspace", nil, "cwd", d[0])); err != nil {
		t.Fatal(err)
	}
	eq(t, v.Has("workspaceFolder"), false)
}

// Not open and no folder known: it says so, and starts nothing.
func TestPlaceSaysWhatIsMissing(t *testing.T) {
	r := newRig(t, Options{})
	d := folders(t, "site", "gone")
	b := r.board("workspace", "app")
	r.open(Workspace{ID: "w2", Label: "app-site", Folder: d[0]})
	if _, msg := r.add(b, "title", "a", "column", "doing"); !strings.Contains(msg, `The workspace "app" is not open any more`) {
		t.Fatal(msg)
	}
	if _, err := r.svc.UpdateBoard(b, in("workspace", "old", "workspaceFolder", d[1])); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(d[1]); err != nil {
		t.Fatal(err)
	}
	if _, msg := r.add(b, "title", "b", "column", "doing"); !strings.Contains(msg, "is not there") {
		t.Fatal(msg)
	}
	if n := len(r.herdr.starts()); n != 0 {
		t.Fatalf("%d chats started", n)
	}
}

// The chats a board takes in are its project's: those of its workspace, of
// one opened again on its folder, and of its repo's worktrees; a board of no
// place takes in every chat.
func TestGatherTakesItsProjectsChats(t *testing.T) {
	d := folders(t, "app", "site", "app-wt")
	spaces := []Workspace{
		{ID: "w1", Label: "app", Folder: d[0], Repo: d[0]}, {ID: "w2", Label: "site", Folder: d[1], Repo: d[1]},
		{ID: "w3", Label: "fix", Folder: d[2], Repo: d[0]}, {ID: "w4", Label: "empty"},
	}
	for _, tc := range []struct {
		name  string
		place []any
		want  []string
	}{
		{"a workspace", []any{"workspace", "app"}, []string{"in w1", "in w3"}},
		{"a worktree's", []any{"workspace", "fix"}, []string{"in w1", "in w3"}},
		{"a folder", []any{"workspace", "", "cwd", d[1]}, []string{"in w2"}},
		{"no place", []any{"workspace", ""}, []string{"in w1", "in w2", "in w3", "in w4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Options{})
			r.open(spaces...)
			b := r.board(tc.place...)
			for _, w := range spaces {
				r.herdr.push(&Pane{PaneID: w.ID + ":p1", WorkspaceID: w.ID, Agent: "claude", AgentStatus: "working", TurnTitle: "in " + w.ID})
			}
			r.gather(b)
			eqList(t, titlesIn(r.cards(b), ""), tc.want...)
		})
	}
	r := newRig(t, Options{})
	b := r.board("workspace", "gone")
	r.open(spaces...)
	r.herdr.push(&Pane{PaneID: "w1:p1", WorkspaceID: "w1", Agent: "claude", AgentStatus: "working"})
	res, ids := r.gather(b)
	if msg, _ := res.Val("error").(string); len(ids) != 0 || !strings.Contains(msg, `The workspace "gone" is not open any more`) {
		t.Fatal(ids, msg)
	}
}

// The chat that writes the cards runs in the board's own project too.
func TestGatherKeepsItsProject(t *testing.T) {
	r := newRig(t, Options{})
	d := folders(t, "app", "site")
	r.open(Workspace{ID: "w1", Label: "app", Folder: d[0]})
	b := r.board("workspace", "app")
	r.herdr.push(&Pane{PaneID: "w1:p9", WorkspaceID: "w1", Agent: "claude", AgentStatus: "working", TurnTitle: "Port it"})
	r.gather(b)
	eq(t, r.lands(), "w1 app")
	r.herdr.mu.Lock()
	r.herdr.panes = r.herdr.panes[:1]
	r.herdr.mu.Unlock()
	r.open(Workspace{ID: "w2", Label: "app-site", Folder: d[1]})
	r.gather(b)
	eq(t, r.lands(), "new app")
}
