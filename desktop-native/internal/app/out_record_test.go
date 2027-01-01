package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func outToolItem(t *testing.T, id, name string, at time.Time, input map[string]any) herdr.ChatItem {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"id": id, "kind": "tool", "time": at.Format(time.RFC3339),
		"tool": map[string]any{"id": id, "name": name, "done": true, "result": "ok", "input": input}})
	if err != nil {
		t.Fatal(err)
	}
	var it herdr.ChatItem
	if err := json.Unmarshal(raw, &it); err != nil {
		t.Fatal(err)
	}
	return it
}

func outCollectTest(cwd string, local bool, items ...herdr.ChatItem) []outFile {
	col := outCollector{cwd: cwd, home: hdcHome(), far: !local}
	var memo outMemo
	var links outLinkMemo
	hdcCollect(&col, &memo, &links, items, local, nil)
	return col.list(cwd, local)
}

func outTestPanel(a *App, st *outPanelSt, files *[]outFile, ops outOps) (*ui.Tester, func()) {
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(360).Height(640).Children(func() { a.outPanel(c, p, st, *files, nil, ops) })
	}, 360, 640)
	frames := func() {
		for range 30 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	return tt, frames
}

func TestOutWhole(t *testing.T) {
	made := func(s string) outChange { return outChange{hdcChange{"", s}, true} }
	edit := func(old, nw string) outChange { return outChange{hdcChange{old, nw}, false} }
	for _, tc := range []struct {
		name string
		in   []outChange
		want string
		ok   bool
	}{
		{"a write", []outChange{made("a\nb")}, "a\nb", true},
		{"edited since", []outChange{made("a\nb"), edit("b", "c")}, "a\nc", true},
		{"written again", []outChange{made("a"), edit("zzz", "y"), made("b")}, "b", true},
		{"edits alone", []outChange{edit("a", "b")}, "", false},
		{"an edit in two places", []outChange{made("a a"), edit("a", "b")}, "", false},
		{"an edit that is nowhere", []outChange{made("a"), edit("q", "b")}, "", false},
		{"an insertion, its place unknown", []outChange{made("a"), edit("", "b")}, "", false},
		{"a write the server cut", []outChange{made("aaaa\n…")}, "", false},
		{"an edit the server cut", []outChange{made("a"), edit("a", "bbbb\n…")}, "", false},
		{"nothing", nil, "", false},
	} {
		if got, ok := outWhole(tc.in); got != tc.want || ok != tc.ok {
			t.Errorf("%s: %q %v; want %q %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

// A file a patch adds is whole, unless the server cut the patch in it.
func TestOutPatchMade(t *testing.T) {
	at := time.Now()
	dir := t.TempDir()
	patch := "*** Begin Patch\n*** Add File: a.md\n+# A\n+body\n*** Update File: b.md\n@@\n-x\n+y\n*** Add File: c.md\n+# C\n+long"
	files := outCollectTest(dir, true, outToolItem(t, "1", "apply_patch", at, map[string]any{"patch": patch + "\n…"}))
	got := map[string]bool{}
	for i := range files {
		text, ok := outWhole(files[i].changes)
		got[files[i].path] = ok
		if files[i].path == "a.md" && text != "# A\nbody" {
			t.Errorf("a.md: %q", text)
		}
	}
	if len(files) != 3 || !got["a.md"] || got["b.md"] || got["c.md"] {
		t.Fatalf("whole: %v", got)
	}
}

// An agent wrote in worktrees it then removed: each file still opens, as
// what the chat wrote to it, and says so.
func TestOutGoneFilesOpen(t *testing.T) {
	dir := t.TempDir()
	at := time.Now()
	readme, wrote, sent := filepath.Join(dir, "wt-a", "README.md"), filepath.Join(dir, "wt-b", "README.md"), filepath.Join(dir, "wt-b", "report.pdf")
	files := outCollectTest(dir, true,
		outToolItem(t, "1", "Edit", at.Add(-3*time.Minute), map[string]any{"file_path": readme, "old_string": "old line", "new_string": "new line"}),
		outToolItem(t, "2", "Write", at.Add(-2*time.Minute), map[string]any{"file_path": wrote, "content": "# Title\n\nfirst words"}),
		outToolItem(t, "3", "Edit", at.Add(-time.Minute), map[string]any{"file_path": wrote, "old_string": "first words", "new_string": "last words"}),
	)
	if len(files) != 2 || files[0].abs != "" || files[1].abs != "" || files[0].id() == files[1].id() {
		t.Fatalf("files: %+v", files)
	}
	a := New()
	t.Cleanup(a.Close)
	st := &outPanelSt{}
	tt, frames := outTestPanel(a, st, &files, outOps{attach: func(outFile) {}, reveal: func(outFile) {}})
	open := func(i int) {
		t.Helper()
		r, ok := tt.Find([]string{"wt-b", "wt-a"}[i]) // the row's folder
		if !ok {
			t.Fatalf("rows: %s", strings.Join(tt.Texts(), " | "))
		}
		tt.ClickAt(r.X+4, r.Y+4)
		frames()
	}
	const note = "This file isn't there anymore. Below is what this chat wrote."
	open(0) // newest first: the one the chat wrote whole, its edit made
	if texts := strings.Join(tt.Texts(), " | "); st.view == "" || !tt.HasText(note) || !tt.HasText("last words") || strings.Contains(texts, "first words") || strings.Contains(texts, "# Title") {
		t.Fatalf("the written file: %s", texts)
	}
	if tt.HasText("Open in editor") {
		t.Error("an editor for a file that is gone")
	}
	artThumbShot(t, tt, "out-gone-whole")
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	frames()
	open(1)
	if texts := strings.Join(tt.Texts(), " | "); !tt.HasText(note) || !strings.Contains(texts, "old line") || !strings.Contains(texts, "new line") {
		t.Fatalf("the edited file: %s", texts)
	}
	artThumbShot(t, tt, "out-gone-diff")

	// Nothing of it in the chat and gone: not listed.
	col := outCollector{cwd: dir, home: hdcHome()}
	col.link(sent, at, "")
	if got := col.list(dir, true); len(got) != 0 {
		t.Fatalf("listed: %+v", got)
	}
}

// A file open in the panel that is removed meanwhile turns into what the
// chat wrote; many changes show their last ones until all are asked for.
func TestOutFileRemovedWhileOpen(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(md, []byte("# On disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := outFile{path: md, key: md, abs: md, rel: "notes.md", at: time.Now()}
	for i := range outRecordMax + 5 {
		f.changes = append(f.changes, outChange{hdcChange{"was" + strings.Repeat("i", i), "now" + strings.Repeat("i", i)}, false})
	}
	files := []outFile{f}
	a := New()
	t.Cleanup(a.Close)
	st := &outPanelSt{}
	tt, frames := outTestPanel(a, st, &files, outOps{})
	if err := tt.Click("notes.md"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100 && !tt.HasText("On disk"); i++ {
		time.Sleep(10 * time.Millisecond)
		frames()
	}
	if !tt.HasText("On disk") || !tt.HasText("Open in editor") {
		t.Fatalf("on disk: %s", strings.Join(tt.Texts(), " | "))
	}
	if err := os.Remove(md); err != nil {
		t.Fatal(err)
	}
	frames()
	if !tt.HasText("Show all 25 changes") || tt.HasText("On disk") || tt.HasText("Open in editor") {
		t.Fatalf("removed: %s", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click("Show all 25 changes"); err != nil {
		t.Fatal(err)
	}
	frames()
	if !st.viewAll || tt.HasText("Show all 25 changes") {
		t.Fatal("not all of them")
	}
	// Another chat's files: the view closes.
	files = nil
	frames()
	if st.view != "" {
		t.Fatalf("view %q", st.view)
	}
}

// A chat on another computer: the file is read from there; one that is gone
// there, or can't be reached, shows what the chat wrote.
func TestOutFarFiles(t *testing.T) {
	at := time.Now()
	for path, want := range map[string]string{
		"/srv/app/docs/a.md": "/srv/app/docs/a.md", "docs/a.md": "/srv/app/docs/a.md", "./a.md": "/srv/app/a.md",
	} {
		if got := outFarPath(path, "/srv/app"); got != want {
			t.Errorf("outFarPath(%q) = %q, want %q", path, got, want)
		}
	}
	if got := outFarPath("a.md", ""); got != "" {
		t.Errorf("no folder: %q", got)
	}
	// The same path on this computer is another file.
	dir := t.TempDir()
	same := filepath.Join(dir, "same.md")
	if err := os.WriteFile(same, []byte("# Mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := outCollectTest(dir, false, outToolItem(t, "1", "Write", at, map[string]any{"file_path": same, "content": "# Written there"}))
	if len(files) != 1 || files[0].abs != "" || files[0].far != same {
		t.Fatalf("files: %+v", files)
	}
	for _, tc := range []struct {
		name string
		read func(context.Context, string) ([]byte, error)
		want []string
	}{
		{"there", func(context.Context, string) ([]byte, error) { return []byte("# Read there"), nil }, []string{"Read there"}},
		{"gone", func(context.Context, string) ([]byte, error) { return nil, &api.Error{Status: 404} },
			[]string{"This file isn't there anymore. Below is what this chat wrote.", "Written there"}},
		{"unreachable", func(context.Context, string) ([]byte, error) { return nil, errors.New("offline") },
			[]string{"This file can't be read right now. Below is what this chat wrote.", "Written there"}},
		{"no way there", nil, []string{"This file can't be read right now. Below is what this chat wrote.", "Written there"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New()
			t.Cleanup(a.Close)
			st := &outPanelSt{}
			var reads atomic.Int32
			ops := outOps{}
			if tc.read != nil {
				ops.read = func(ctx context.Context, path string) ([]byte, error) {
					reads.Add(1)
					if path != same {
						t.Errorf("read %q", path)
					}
					return tc.read(ctx, path)
				}
			}
			tt, frames := outTestPanel(a, st, &files, ops)
			if err := tt.Click("same.md"); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 100 && !tt.HasText(tc.want[0]); i++ {
				time.Sleep(10 * time.Millisecond)
				frames()
			}
			for _, s := range tc.want {
				if !tt.HasText(s) {
					t.Errorf("no %q: %s", s, strings.Join(tt.Texts(), " | "))
				}
			}
			if tt.HasText("Mine") {
				t.Error("this computer's file shown for the other's")
			}
			if n := reads.Load(); n > 1 {
				t.Errorf("read %d times", n)
			}
		})
	}
}

// A kind the panel can't show opens once, a double click included, as a
// click on its link does; a row's actions come with the pointer.
func TestOutRowOpensOnce(t *testing.T) {
	a := New()
	t.Cleanup(a.Close)
	opened := 0
	files := []outFile{{path: "remote.pdf", key: "remote.pdf", far: "/srv/remote.pdf", rel: "remote.pdf", at: time.Now()}}
	st := &outPanelSt{}
	tt, frames := outTestPanel(a, st, &files, outOps{attach: func(outFile) {}, open: func(outFile) { opened++ }})
	if tt.HasText("Attach") {
		t.Error("actions without the pointer")
	}
	r, ok := tt.Find("remote.pdf")
	if !ok {
		t.Fatal("no row")
	}
	tt.Move(r.X+4, r.Y+4)
	frames()
	if !tt.HasText("Attach") {
		t.Error("no actions under the pointer")
	}
	tt.ClickAt(r.X+4, r.Y+4)
	tt.ClickAt(r.X+4, r.Y+4)
	frames()
	if opened != 1 {
		t.Fatalf("opened %d times", opened)
	}
	for range 40 {
		frames()
	}
	tt.ClickAt(r.X+4, r.Y+4)
	frames()
	if opened != 2 {
		t.Fatalf("a later click: opened %d times", opened)
	}
}
