package board

// project_test.go is board.test.ts' "boards kept in their project" and
// "renderProjectFile".

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

var regexpUpdated = regexp.MustCompile(`"updatedAt": "[^"]+"`)

type projRig struct {
	*rig
	root, proj, file string
}

func newProjRig(t *testing.T) *projRig {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(root, "app")
	if err := os.Mkdir(proj, 0o777); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "userData", "boards.json")
	return &projRig{rig: newRig(t, Options{File: file}), root: root, proj: proj, file: file}
}

func (p *projRig) projFile() string { return filepath.Join(p.proj, ".alma", "boards.json") }

func (p *projRig) text() string {
	p.t.Helper()
	raw, err := os.ReadFile(p.projFile())
	if err != nil {
		p.t.Fatal(err)
	}
	return string(raw)
}

func (p *projRig) read() *jsonx.Object {
	p.t.Helper()
	v, err := jsonx.Parse([]byte(p.text()))
	if err != nil {
		p.t.Fatal(err)
	}
	o, _ := jsonx.AsObject(v)
	return o
}

// other is Alma on another computer: its own file, the same herdr.
func (p *projRig) other(file string) *Service {
	return New(Options{File: file, Host: func() Host { return p.herdr }})
}

// edit is something else changing the file (a pull): a new mtime, whatever the size.
func (p *projRig) edit(f func(root *jsonx.Object)) {
	p.t.Helper()
	root := p.read()
	f(root)
	p.write(append(jsonx.MarshalIndent(root, "  "), '\n'), 5*time.Second)
}

func (p *projRig) write(raw []byte, ahead time.Duration) {
	p.t.Helper()
	if err := os.WriteFile(p.projFile(), raw, 0o666); err != nil {
		p.t.Fatal(err)
	}
	later := time.Now().Add(ahead)
	if err := os.Chtimes(p.projFile(), later, later); err != nil {
		p.t.Fatal(err)
	}
}

func (p *projRig) create(kv ...any) *jsonx.Object {
	p.t.Helper()
	b, err := p.svc.CreateBoard(in(kv...))
	if err != nil {
		p.t.Fatal(err)
	}
	return b
}

func entries(root *jsonx.Object) []*jsonx.Object {
	var out []*jsonx.Object
	list, _ := root.Val("boards").([]any)
	for _, x := range list {
		o, _ := jsonx.AsObject(x)
		out = append(out, o)
	}
	return out
}

func entryCards(e *jsonx.Object) []*jsonx.Object {
	var out []*jsonx.Object
	list, _ := e.Val("cards").([]any)
	for _, x := range list {
		o, _ := jsonx.AsObject(x)
		out = append(out, o)
	}
	return out
}

func ids(list []*jsonx.Object) []string {
	var out []string
	for _, o := range list {
		out = append(out, str(o, "id"))
	}
	return out
}

func sorted(s ...string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

func listNames(s *Service) []string {
	var out []string
	for _, x := range s.List() {
		o, _ := jsonx.AsObject(x)
		out = append(out, str(o, "name"))
	}
	slices.Sort(out)
	return out
}

func getCards(t *testing.T, s *Service, board string) []*jsonx.Object {
	t.Helper()
	g, err := s.Get(board)
	if err != nil {
		t.Fatal(err)
	}
	var out []*jsonx.Object
	for _, c := range g.Val("cards").([]any) {
		o, _ := jsonx.AsObject(c)
		out = append(out, o)
	}
	return out
}

func paneOf(c *jsonx.Object) string {
	ch, _ := jsonx.AsObject(c.Val("chat"))
	if ch == nil {
		return ""
	}
	return str(ch, "paneId")
}

func TestProjectBoardsShared(t *testing.T) {
	p := newProjRig(t)
	b := p.create("name", "Ship", "cwd", p.proj, "project", true, "agent", "codex", "parallel", 0, "follow", true, "archiveDone", true, "worktrees", true)
	eq(t, str(b, "projectDir"), p.proj)
	bid := str(b, "id")
	one, _ := p.add(bid, "title", "One", "body", "Do one", "model", "gpt-5.5")
	two, _ := p.add(bid, "title", "Two", "column", "doing")
	text := p.text()
	if !strings.HasSuffix(text, "}\n") || strings.Split(text, "\n")[1] != `  "boards": [` {
		t.Fatal(text)
	}
	root := p.read()
	eqList(t, root.Keys(), "boards", "version")
	eq(t, numOf(root, "version"), 1)
	entry := entries(root)[0]
	eqList(t, entry.Keys(), "agent", "archiveDone", "cards", "createdAt", "id", "name", "updatedAt", "worktrees")
	eqList(t, ids(entryCards(entry)), sorted(str(one, "id"), str(two, "id"))...)
	for _, c := range entryCards(entry) {
		if str(c, "id") != str(one, "id") {
			continue
		}
		eqList(t, c.Keys(), "body", "column", "createdAt", "id", "model", "order", "title", "updatedAt")
		if str(c, "body") != "Do one" || str(c, "column") != "todo" || str(c, "model") != "gpt-5.5" || numOf(c, "order") != 0 ||
			str(c, "title") != "One" || str(c, "createdAt") != str(one, "createdAt") || str(c, "updatedAt") != str(one, "updatedAt") {
			t.Fatal(c)
		}
	}
	if paneOf(p.card(str(two, "id"))) == "" {
		t.Fatal("no chat")
	}
	// The same state writes the same bytes.
	if _, err := p.svc.UpdateBoard(bid, in()); err != nil {
		t.Fatal(err)
	}
	strip := func(s string) string { return regexpUpdated.ReplaceAllString(s, "") }
	eq(t, strip(p.text()), strip(text))

	// Another computer: its own Alma file, and a herdr workspace in the project.
	p.herdr.spaces = []Workspace{{ID: "w7", Label: "app", Folder: p.proj}}
	other := p.other(filepath.Join(p.root, "other", "boards.json"))
	g, err := other.Get("Ship")
	if err != nil {
		t.Fatal(err)
	}
	seen, _ := jsonx.AsObject(g.Val("board"))
	if str(seen, "id") != bid || str(seen, "agent") != "codex" || seen.Val("archiveDone") != true || seen.Val("worktrees") != true || numOf(seen, "parallel") != 0 ||
		seen.Val("follow") != false || str(seen, "projectDir") != p.proj || str(seen, "cwd") != p.proj {
		t.Fatal(seen)
	}
	cards := getCards(t, other, "Ship")
	eqList(t, ids(cards), str(one, "id"), str(two, "id"))
	eqList(t, titlesIn(cards, ""), "One", "Two")
	if str(cards[0], "body") != "Do one" || str(cards[0], "model") != "gpt-5.5" || str(cards[1], "column") != "doing" || cards[1].Has("model") || cards[1].Has("chat") {
		t.Fatal(cards)
	}
}

func TestProjectBoardsKeepLocalStateOut(t *testing.T) {
	p := newProjRig(t)
	b := p.create("name", "Local", "cwd", p.proj, "workspace", "secret-ws", "parallel", 0, "follow", true, "project", true)
	staged := stage(t, p.svc, "notes.txt", []byte("hi"), "")
	card, _ := p.add(str(b, "id"), "title", "Run", "column", "doing", "attach", []string{str(staged, "id")}, "cwd", "/private/here")
	pane := paneOf(card)
	p.herdr.mu.Lock()
	p.herdr.replies[pane] = "All done here"
	p.herdr.mu.Unlock()
	p.status(pane, "done")
	p.clock.advance(p.svc, 2*SettleTime)
	eq(t, str(p.card(str(card, "id")), "lastReply"), "All done here")
	text := p.text()
	for _, local := range []string{"secret-ws", "parallel", "follow", "projectDir", "cwd", "workspace", "chat", "paneId", "lastReply", "All done here", "history", "attachments", "notes.txt", "boardId", p.root} {
		if strings.Contains(text, local) {
			t.Fatalf("%q in the project file:\n%s", local, text)
		}
	}
	// Alma's own file keeps all of it.
	own, _ := os.ReadFile(p.file)
	for _, local := range []string{"secret-ws", "All done here", "notes.txt", "paneId"} {
		if !strings.Contains(string(own), local) {
			t.Fatalf("%q not in boards.json", local)
		}
	}
}

func TestProjectBoardsMoveInAndOut(t *testing.T) {
	p := newProjRig(t)
	bid := str(p.create("name", "Move", "cwd", p.proj, "parallel", 0), "id")
	a, _ := p.add(bid, "title", "A")
	run, _ := p.add(bid, "title", "Run", "column", "doing")
	if _, err := os.Stat(p.projFile()); err == nil {
		t.Fatal("a project file for a board not kept in it")
	}
	// A teammate's board already in the project stays in it (and shows here: its folder is the board's).
	if err := os.Mkdir(filepath.Dir(p.projFile()), 0o777); err != nil {
		t.Fatal(err)
	}
	p.write([]byte(`{"version":1,"boards":[{"id":"b_team","name":"Team","cards":[{"id":"c_t","title":"T","column":"todo","order":0}]}]}`), 0)

	moved, err := p.svc.UpdateBoard(bid, in("project", true))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, str(moved, "projectDir"), p.proj)
	eqList(t, ids(entries(p.read())), sorted(bid, "b_team")...)
	for _, e := range entries(p.read()) {
		if str(e, "id") == "b_team" {
			eqList(t, ids(entryCards(e)), "c_t")
		}
	}
	eqList(t, listNames(p.svc), "Move", "Team")
	eqList(t, ids(getCards(t, p.svc, bid)), str(a, "id"), str(run, "id"))
	eq(t, paneOf(p.card(str(run, "id"))), paneOf(run))
	eqList(t, ids(getCards(t, p.other(p.file), bid)), str(a, "id"), str(run, "id"))

	out, err := p.svc.UpdateBoard(bid, in("project", false))
	if err != nil {
		t.Fatal(err)
	}
	if out.Has("projectDir") {
		t.Fatal(out)
	}
	eqList(t, ids(entries(p.read())), "b_team")
	eqList(t, ids(getCards(t, p.svc, bid)), str(a, "id"), str(run, "id"))
	reloaded := p.other(p.file)
	cards := getCards(t, reloaded, bid)
	eqList(t, ids(cards), str(a, "id"), str(run, "id"))
	if paneOf(cards[0]) != "" || paneOf(cards[1]) == "" {
		t.Fatal(cards)
	}
	// The last board out takes the file (and an empty .alma) with it.
	if err := reloaded.DeleteBoard("Team"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.proj, ".alma")); !os.IsNotExist(err) {
		t.Fatal(".alma is still there", err)
	}
	eq(t, len(getCards(t, reloaded, bid)), 2)
}

func TestProjectBoardsPickUpEdits(t *testing.T) {
	p := newProjRig(t)
	bid := str(p.create("name", "Pull", "cwd", p.proj, "project", true, "parallel", 0), "id")
	keep, _ := p.add(bid, "title", "Keep")
	gone, _ := p.add(bid, "title", "Gone", "column", "doing")
	before := p.text()

	p.edit(func(root *jsonx.Object) {
		entry := entries(root)[0]
		entry.Set("name", "Pulled")
		var cards []any
		for _, c := range entryCards(entry) {
			if str(c, "id") == str(gone, "id") {
				continue
			}
			if str(c, "id") == str(keep, "id") {
				c.Set("title", "Kept")
			}
			cards = append(cards, c)
		}
		cards = append(cards,
			in("id", "c_new", "title", "From a teammate", "body", "x", "column", "review", "order", 0, "createdAt", "a", "updatedAt", "b"),
			in("id", "c_odd", "title", "Odd column", "column", "later", "order", -1, "agent", "nobody"),
			in("id", "c_untitled", "column", "todo"))
		entry.Set("cards", cards)
		list := root.Val("boards").([]any)
		root.Set("boards", append(list, in("id", "b_new", "name", "Their board", "cards", []any{in("id", "c_their", "title", "Theirs", "column", "todo", "order", 0)})))
	})
	g, err := p.svc.Get(bid)
	if err != nil {
		t.Fatal(err)
	}
	gb, _ := jsonx.AsObject(g.Val("board"))
	eq(t, str(gb, "name"), "Pulled")
	cards := getCards(t, p.svc, bid)
	eqList(t, ids(cards), str(keep, "id"), "c_odd", "c_new")
	eqList(t, titlesIn(cards, ""), "Kept", "Odd column", "From a teammate")
	var cols, agents []string
	for _, c := range cards {
		cols = append(cols, str(c, "column"))
		agents = append(agents, str(c, "agent"))
	}
	eqList(t, cols, "todo", "todo", "review")
	eqList(t, agents, "", "", "")
	_, err = p.svc.Card(str(gone, "id"))
	wantErr(t, err, "no card")
	eqList(t, listNames(p.svc), "Pulled", "Their board")
	tg, err := p.svc.Get("Their board")
	if err != nil {
		t.Fatal(err)
	}
	tb, _ := jsonx.AsObject(tg.Val("board"))
	if str(tb, "projectDir") != p.proj || numOf(tb, "parallel") != 0 {
		t.Fatal(tb)
	}

	// The file goes (a branch without it): the boards hide, nothing is lost.
	if err := os.Remove(p.projFile()); err != nil {
		t.Fatal(err)
	}
	eq(t, len(p.svc.List()), 0)
	p.write([]byte(before), 10*time.Second)
	eqList(t, listNames(p.svc), "Pull")
	eq(t, paneOf(p.card(str(gone, "id"))), paneOf(gone))
	eqList(t, titlesIn(getCards(t, p.svc, bid), ""), "Keep", "Gone")
}

func TestProjectBoardsFromWorkspace(t *testing.T) {
	p := newProjRig(t)
	p.herdr.spaces = []Workspace{{ID: "w9", Label: "App", Folder: p.proj + "/"}}
	eq(t, str(p.create("name", "WS", "workspace", "app", "project", true), "projectDir"), p.proj)
	if _, err := os.Stat(p.projFile()); err != nil {
		t.Fatal(err)
	}
	_, err := p.svc.CreateBoard(in("name", "Nowhere", "project", true))
	wantErr(t, err, "needs a folder")
	_, err = p.svc.CreateBoard(in("name", "Missing", "cwd", filepath.Join(p.root, "nope"), "project", true))
	wantErr(t, err, "not a folder")
	_, err = p.svc.CreateBoard(in("name", "Bad", "cwd", p.proj, "project", "yes"))
	wantErr(t, err, "true or false")
	eqList(t, listNames(p.svc), "WS")
}

func TestProjectBoardsReasoningEffort(t *testing.T) {
	p := newProjRig(t)
	b := p.create("name", "Shared", "cwd", p.proj, "project", true, "parallel", 0)
	bid := str(b, "id")
	c, _ := p.add(bid, "title", "Think", "reasoningEffort", "xhigh")
	cid := str(c, "id")

	cards := entryCards(entries(p.read())[0])
	eq(t, str(cards[0], "reasoningEffort"), "xhigh")

	p.herdr.spaces = []Workspace{{ID: "w7", Label: "app", Folder: p.proj}}
	other := p.other(filepath.Join(p.root, "other.json"))
	otherCards := getCards(t, other, bid)
	eq(t, str(otherCards[0], "reasoningEffort"), "xhigh")

	// Clearing removes it from .alma/boards.json and propagates on sync.
	p.update(cid, "reasoningEffort", "")
	cards = entryCards(entries(p.read())[0])
	if cards[0].Has("reasoningEffort") {
		t.Fatalf("expected cleared reasoningEffort in project file, got %v", cards[0].Val("reasoningEffort"))
	}
	later := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(p.projFile(), later, later); err != nil {
		t.Fatal(err)
	}
	otherCards = getCards(t, other, bid)
	if otherCards[0].Has("reasoningEffort") {
		t.Fatalf("expected cleared reasoningEffort after project sync, got %v", otherCards[0].Val("reasoningEffort"))
	}
}

func TestProjectBoardsBrokenFile(t *testing.T) {
	p := newProjRig(t)
	if err := os.Mkdir(filepath.Dir(p.projFile()), 0o777); err != nil {
		t.Fatal(err)
	}
	p.write([]byte("<<<<<<< HEAD\n"), 0)
	_, err := p.svc.CreateBoard(in("name", "X", "cwd", p.proj, "project", true))
	wantErr(t, err, "not a boards file")
	eq(t, p.text(), "<<<<<<< HEAD\n")
	eq(t, len(p.svc.List()), 0)
}

// TestRenderProjectFile: electron/board/board.test.ts has the same text.
func TestRenderProjectFile(t *testing.T) {
	b2 := in("id", "b_2", "name", "Zed <&> \"q\" ü 😀  ", "cards", []any{}, "updatedAt", "t", "createdAt", "t")
	b1 := in("id", "b_1", "name", "A", "pause", "14:00-18:00", "archiveDone", false,
		"cards", []any{in("order", 1, "id", "c_1", "title", "T", "body", "line\nnext\ttab \\ /", "column", "todo")})
	eq(t, string(RenderProjectFile([]*jsonx.Object{b2, b1})), strings.ReplaceAll(projectGolden, "<LS>", " "))
	got, ok := ParseProjectFile(RenderProjectFile([]*jsonx.Object{b2, b1}))
	if !ok || len(got) != 2 || str(got[0], "id") != "b_1" {
		t.Fatal(got)
	}
}

const projectGolden = `{
  "boards": [
    {
      "archiveDone": false,
      "cards": [
        {
          "body": "line\nnext\ttab \\ /",
          "column": "todo",
          "id": "c_1",
          "order": 1,
          "title": "T"
        }
      ],
      "id": "b_1",
      "name": "A",
      "pause": "14:00-18:00"
    },
    {
      "cards": [],
      "createdAt": "t",
      "id": "b_2",
      "name": "Zed <&> \"q\" ü 😀 <LS>",
      "updatedAt": "t"
    }
  ],
  "version": 1
}
`
