package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func replyRowsTest(t *testing.T, w float32, items func(c *ui.Context) []replyItem) (tt *ui.Tester, clicked *[]int) {
	t.Helper()
	prev := i18n.Language()
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	clicked = new([]int)
	p := paletteSoftDark
	tt = ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(20).Background(p.Background).Children(func() {
			list := items(c)
			replyRows(c, p, len(list), func(i int) {
				if replyRowView(c.Key(i), p, list[i]) {
					*clicked = append(*clicked, i)
				}
			})
		})
	}, int(w), 260)
	bgdSettle(tt)
	return tt, clicked
}

// The right side of a row gives way to "Open" with the pointer on it: the
// title keeps its place and its width, and the row its height.
func TestReplyRowHoverKeepsTitle(t *testing.T) {
	const title = "Find what the desktop app keeps in memory after a long chat and bring it down"
	tt, clicked := replyRowsTest(t, 420, func(c *ui.Context) []replyItem {
		p := paletteSoftDark
		return []replyItem{
			{title: title, place: "alma", label: "Row one", mark: func() {}, state: func() { replyWord(c, "3:08 PM", p.MutedForeground) }},
			{title: "Second", place: "docs site", label: "Row two", mark: func() {}},
		}
	})
	was, _ := tt.Find(title)
	row, ok := tt.Find("Row one")
	if !ok || row.H != replyRowH || row.W != 380 {
		t.Fatalf("the row is %+v", row)
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	bgdSettle(tt)
	if now, _ := tt.Find(title); now != was {
		t.Errorf("the title moved with the pointer on its row: %+v, was %+v", now, was)
	}
	if now, _ := tt.Find("Row one"); now != row {
		t.Errorf("the row changed with the pointer on it: %+v, was %+v", now, row)
	}
	if two, _ := tt.Find("Row two"); two.X != row.X || two.Y != row.Y+row.H+1 {
		t.Errorf("rows %+v and %+v, want a hairline between them", row, two)
	}
	tt.ClickAt(row.X+row.W-30, row.Y+row.H/2)
	tt.Frame()
	if len(*clicked) != 1 || (*clicked)[0] != 0 {
		t.Errorf("clicked %v, want the first row", *clicked)
	}
}

// A row's own button does its own thing, and a closed row nothing.
func TestReplyRowButtonAndClosed(t *testing.T) {
	ran := 0
	tt, clicked := replyRowsTest(t, 420, func(c *ui.Context) []replyItem {
		p := paletteSoftDark
		return []replyItem{
			{title: "report.pdf", place: "Document", label: "Open report.pdf", mark: func() {},
				state: func() { replyWord(c, "1.2 MB", p.MutedForeground) },
				act:   &replyAction{icon: luFolder, label: "Show in Finder", run: func() { ran++ }}},
			{title: "Gone", place: "alma", label: "Open Gone", mark: func() {}, closed: true,
				state: func() { replyWord(c, "Closed", p.MutedForeground) }},
		}
	})
	act, ok := tt.Find("Show in Finder")
	row, _ := tt.Find("Open report.pdf")
	if !ok || act.W != replyAct || act.H != replyAct || act.X+act.W > row.X+row.W-4 || act.Y < row.Y+4 || act.Y+act.H > row.Y+row.H-4 {
		t.Fatalf("the button is %+v in a row of %+v", act, row)
	}
	if row.H != replyRowH {
		t.Errorf("a button makes its row %v high", row.H)
	}
	tt.ClickAt(act.X+act.W/2, act.Y+act.H/2)
	tt.Frame()
	if ran != 1 || len(*clicked) != 0 {
		t.Errorf("the button ran %d times, rows clicked %v", ran, *clicked)
	}
	tt.ClickAt(row.X+60, row.Y+row.H/2)
	tt.Frame()
	gone, _ := tt.Find("Open Gone")
	tt.ClickAt(gone.X+60, gone.Y+gone.H/2)
	tt.Frame()
	if ran != 1 || len(*clicked) != 1 || (*clicked)[0] != 0 {
		t.Errorf("the button ran %d times, rows clicked %v; want the first row's once", ran, *clicked)
	}
}

// A row that opens in place keeps how the thing stands with the pointer on
// it, and shows its whole title once open; a still one answers no click.
func TestReplyRowFoldsAndStill(t *testing.T) {
	const long = "Rebuild the iOS UI tests and rerun the three finger tests on the machine that has the simulator for them"
	open := false
	tt, clicked := replyRowsTest(t, 420, func(c *ui.Context) []replyItem {
		p := paletteSoftDark
		took := func() { replyWord(c, "18m 55s", p.MutedForeground) }
		return []replyItem{
			{title: long, label: "Job", mark: func() {}, state: took, folds: true, open: open},
			{title: "Late diagnostics", label: "Watch", fault: "Failed", place: "task", mark: func() {}, state: took, still: true},
		}
	})
	job, _ := tt.Find("Job")
	if job.H != replyRowH {
		t.Fatalf("a closed row is %+v", job)
	}
	tt.Move(job.X+job.W/2, job.Y+job.H/2)
	bgdSettle(tt)
	if tt.HasText("Open") || !tt.HasText("18m 55s") {
		t.Errorf("with the pointer on a row that folds: %q", tt.Texts())
	}
	tt.ClickAt(job.X+job.W-20, job.Y+job.H/2)
	tt.Frame()
	still, _ := tt.Find("Watch")
	tt.ClickAt(still.X+60, still.Y+still.H/2)
	tt.Frame()
	if len(*clicked) != 1 || (*clicked)[0] != 0 {
		t.Errorf("clicked %v, want the one that folds", *clicked)
	}
	if !tt.HasText("Failed · task") {
		t.Errorf("what went wrong isn't said: %q", tt.Texts())
	}
	open = true
	bgdSettle(tt)
	if now, _ := tt.Find("Job"); now.H <= replyRowH {
		t.Errorf("open, the row is %v high with a title of two lines", now.H)
	}
}

// What comes after the title gives way first, and all of it: with room for
// the title but not for both, the title was cut by a letter too.
func TestReplyRowPlaceGivesWayFirst(t *testing.T) {
	const title = "Update the install guide"
	width := func(w float32) (float32, float32) {
		tt, _ := replyRowsTest(t, w, func(c *ui.Context) []replyItem {
			return []replyItem{{title: title, place: "the docs site", label: "Row", mark: func() {}}}
		})
		ti, _ := tt.Find(title)
		pl, _ := tt.Find("the docs site")
		return ti.W, pl.W
	}
	whole, place := width(600)
	for w := float32(600); w > 200; w -= 7 {
		ti, pl := width(w)
		if pl > 1 && pl < place && ti < whole-.01 {
			t.Errorf("%v wide: the title has %v of its %v while the place still has %v", w, ti, whole, pl)
		}
	}
}

func TestReplyFilePlace(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	for _, tc := range []struct{ path, title, want string }{
		{"/out/report.pdf", "report.pdf", "Document"},
		{"/out/report.pdf", "The report", "Document · PDF"},
		{"/out/sales.XLSX", "sales.XLSX", "Spreadsheet"},
		{"/home/u/proj/main.go", "main.go", "~/proj"},
		{"/home/u/main.go", "main.go", "~"},
		{"/home/user2/main.go", "main.go", "/home/user2"},
		{"/tmp/notes.pdf", "notes.pdf", "Document"},
		{"main.go", "main.go", ""},
	} {
		if got := replyFilePlace(filepath.FromSlash(tc.path), tc.title, filepath.FromSlash("/home/u")); got != filepath.FromSlash(tc.want) {
			t.Errorf("replyFilePlace(%q, %q) = %q, want %q", tc.path, tc.title, got, tc.want)
		}
	}
	for path, want := range map[string]string{
		"/out/notes.pdf":                     "Document",
		"/tmp/notes.pdf":                     "Document · Temp",
		"/home/u/.alma/memory/2026-11-27.md": "Document · Global",
	} {
		if got := replyFileLoc(path, filepath.Base(path), "/home/u"); got != want {
			t.Errorf("replyFileLoc(%q) = %q, want %q", path, got, want)
		}
	}
}

// A file's size is asked for off the UI thread, and only a file has one.
func TestHdcFileSize(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.pdf")
	if err := os.WriteFile(f, make([]byte, 86016), 0o644); err != nil {
		t.Fatal(err)
	}
	var n int64
	var ok bool
	for end := time.Now().Add(5 * time.Second); !ok && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		n, ok = hdcFileSize(f)
	}
	if !ok || n != 86016 {
		t.Errorf("size %d, %v", n, ok)
	}
	for _, p := range []string{dir, filepath.Join(dir, "none.pdf")} {
		hdcFileSize(p)
		time.Sleep(60 * time.Millisecond)
		if n, ok := hdcFileSize(p); ok {
			t.Errorf("%s has a size of %d", p, n)
		}
	}
}
