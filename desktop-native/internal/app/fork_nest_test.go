package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func forkTestThreads() []api.Thread {
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	ptr := func(s string) *string { return &s }
	meta := func(of string) json.RawMessage {
		return json.RawMessage(`{"gtdStatus":"inbox","branchOf":"` + of + `"}`)
	}
	return []api.Thread{
		{ID: "f1", Title: "Fork one", ParentThreadID: ptr("p1"), Metadata: meta("p1"), UpdatedAt: at(0)},
		{ID: "o1", Title: "Other chat", UpdatedAt: at(time.Minute)},
		{ID: "p1", Title: "The source", UpdatedAt: at(2 * time.Minute)},
		// A channel's /new names its chat as the parent too: not a fork.
		{ID: "c1", Title: "Telegram chat", ParentThreadID: ptr("p1"), UpdatedAt: at(3 * time.Minute)},
		{ID: "f2", Title: "Fork of the fork", ParentThreadID: ptr("f1"), Metadata: meta("f1"), UpdatedAt: at(4 * time.Minute)},
		// A fork made before branchOf: known by its default title.
		{ID: "f3", Title: "Branch of The source - hi", ParentThreadID: ptr("p1"), UpdatedAt: at(5 * time.Minute)},
	}
}

func TestSbForkOf(t *testing.T) {
	th := forkTestThreads()
	want := map[string]string{"f1": "p1", "o1": "", "p1": "", "c1": "", "f2": "f1", "f3": "p1"}
	for i := range th {
		if got := sbForkOf(&th[i]); got != want[th[i].ID] {
			t.Errorf("%s: forked from %q, want %q", th[i].ID, got, want[th[i].ID])
		}
	}
	self := api.Thread{ID: "s", Metadata: json.RawMessage(`{"branchOf":"s"}`)}
	if got := sbForkOf(&self); got != "" {
		t.Errorf("a thread forked from itself: %q", got)
	}
}

// The plain list: forks under their source, a fork's fork under it, in
// the list's order; a /new continuation and other chats stay put. A
// source of forks starts open even with "Fold a lead's chats" on, and its
// chevron folds them.
func TestForkNestPlainList(t *testing.T) {
	a := New()
	a.threads = forkTestThreads()
	ids := func() []string {
		var out []string
		for _, ri := range a.leadNestRows([]int{0, 1, 2, 3, 4, 5}) {
			out = append(out, a.threads[ri].ID)
		}
		return out
	}
	if got, want := strings.Join(ids(), ","), "o1,p1,f1,f2,f3,c1"; got != want {
		t.Fatalf("rows %s, want %s", got, want)
	}
	n := &a.leadHub().nest
	if n.depth["f1"] != 1 || n.depth["f2"] != 2 || n.depth["f3"] != 1 || n.depth["c1"] != 0 || n.kids["p1"] != 2 || n.kids["f1"] != 1 {
		t.Fatalf("depth %v kids %v", n.depth, n.kids)
	}
	a.settingsTree = map[string]any{"ui": map[string]any{"foldLeadThreads": true}}
	if got := strings.Join(ids(), ","); got != "o1,p1,f1,f2,f3,c1" {
		t.Fatalf("with leads folded by default: %s, want the forks open", got)
	}
	n.folded = map[string]bool{"p1": true}
	if got := strings.Join(ids(), ","); got != "o1,p1,c1" {
		t.Fatalf("folded: %s", got)
	}
	a.current = "f2"
	if got := strings.Join(ids(), ","); got != "o1,p1,f1,f2,c1" {
		t.Fatalf("folded with a fork's fork open: %s, want it and its way up kept", got)
	}
}

// A routine's run the person wrote in sits under its conversation, open
// even with "Fold a lead's chats" on, and is archived by hand only
// (X: @bxgz233).
func TestRunFollowUpNests(t *testing.T) {
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	a := New()
	a.threads = []api.Thread{
		{ID: "r1", Title: "Daily check", Metadata: json.RawMessage(`{"isCron":true,"cronFor":"home","cronFollowUp":true}`), UpdatedAt: at(0)},
		{ID: "o1", Title: "Other chat", UpdatedAt: at(time.Minute)},
		{ID: "home", Title: "Trip notes", UpdatedAt: at(2 * time.Minute)},
		{ID: "r2", Title: "Lone check", Metadata: json.RawMessage(`{"isCron":true,"cronFor":"gone","cronFollowUp":true}`), UpdatedAt: at(3 * time.Minute)},
	}
	a.settingsTree = map[string]any{"ui": map[string]any{"foldLeadThreads": true}}
	var out []string
	for _, ri := range a.leadNestRows([]int{0, 1, 2, 3}) {
		out = append(out, a.threads[ri].ID)
	}
	if got, want := strings.Join(out, ","), "o1,home,r1,r2"; got != want {
		t.Fatalf("rows %s, want %s", got, want)
	}
	if n := &a.leadHub().nest; n.depth["r1"] != 1 || n.kids["home"] != 1 || n.depth["r2"] != 0 {
		t.Fatalf("depth %v kids %v", n.depth, n.kids)
	}
	run := &a.threads[0]
	if sbIsCron(run) || !sbIsRun(run) {
		t.Fatal("a run written in is a chat to archive, but still a routine's")
	}
	quiet := api.Thread{ID: "q", Metadata: json.RawMessage(`{"isCron":true,"cronFor":"home"}`)}
	if !sbIsCron(&quiet) || sbForkOf(&quiet) != "" {
		t.Fatal("a run nobody wrote in is no chat of the list")
	}
}

// Without its source in the list a fork is a row like any other, and a
// loop of forks loses no row.
func TestForkNestOrphanAndLoop(t *testing.T) {
	a := New()
	a.threads = forkTestThreads()
	if got := a.sbNestOrder([]int{0, 1}, a.sbNestParents(), true, func(string, int, int) {}); len(got) != 2 || got[0] != 0 {
		t.Fatalf("orphan fork moved: %v", got)
	}
	a.threads = []api.Thread{
		{ID: "x", Metadata: json.RawMessage(`{"branchOf":"y"}`)},
		{ID: "y", Metadata: json.RawMessage(`{"branchOf":"x"}`)},
	}
	a.sbTouch()
	if got := a.sbNestOrder([]int{0, 1}, a.sbNestParents(), true, func(string, int, int) {}); len(got) != 2 {
		t.Fatalf("a loop lost rows: %v", got)
	}
}

// GTD and Projects build their rows ahead: forks nest there too, under a
// source in the same section, and folding rebuilds them.
func TestForkNestGtdAndProjects(t *testing.T) {
	a := New()
	a.threads = forkTestThreads()
	a.sidebarMode = "gtd"
	a.sbInit()
	a.sb.gtdOpen["inbox"] = true
	gtd := func() string {
		a.sbGtdBuild()
		var out []string
		for _, it := range a.sb.gtdItems {
			if it.kind == sbGKRow && it.sec == "status-inbox" {
				out = append(out, a.threads[it.ti].ID+":"+itoa(it.nest.depth))
			}
		}
		return strings.Join(out, ",")
	}
	if got, want := gtd(), "o1:0,p1:0,f1:1,f2:2,f3:1,c1:0"; got != want {
		t.Fatalf("GTD inbox %s, want %s", got, want)
	}
	// A fork filed under another status than its source stays a row there.
	a.threads[0].Metadata = json.RawMessage(`{"gtdStatus":"todo","branchOf":"p1"}`)
	a.sbTouch()
	if got, want := gtd(), "o1:0,p1:0,f3:1,c1:0,f2:0"; got != want {
		t.Fatalf("GTD inbox after the fork moved %s, want %s", got, want)
	}
	a.threads = forkTestThreads()
	a.leadHub().nest.folded = map[string]bool{"p1": true}
	a.sbTouch()
	if got, want := gtd(), "o1:0,p1:0,c1:0"; got != want {
		t.Fatalf("GTD folded %s, want %s", got, want)
	}

	a.leadHub().nest.folded = nil
	a.sidebarMode = "project"
	a.sbTouch()
	a.sbProjBuild()
	var rows []string
	for _, it := range a.sb.projItems {
		if it.kind == sbPKRow {
			rows = append(rows, a.sbThread(it.ti).ID+":"+itoa(it.nest.depth))
		}
	}
	if got := strings.Join(rows, ","); !strings.HasPrefix(got, "o1:0,p1:0,f1:1,f2:2") {
		t.Fatalf("Projects rows %s, want the forks under their source", got)
	}
}

// In GTD, the layout the request came from: a fork's title lines up with
// its source's past the chevron, the chevron folds it, and the menu's
// Copy Link beside "Have Alma read this conversation" copies the link.
func TestForkNestGtdSidebar(t *testing.T) {
	i18n.SetLanguage("en")
	a := New()
	a.threadsReady = true
	a.sidebarMode = "gtd"
	a.threads = forkTestThreads()[:3] // f1 under p1, and o1
	a.sbInit()
	a.sb.gtdOpen["inbox"] = true
	tt := ui.NewTester(a.View, 1200, 800)
	frames := func(n int) {
		for i := 0; i < n; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	side := func(s string) (ui.Rect, bool) {
		var best ui.Rect
		ok := false
		for _, r := range tt.FindAll(s) {
			if r.X < a.sb.width && (!ok || r.X > best.X) {
				best, ok = r, true
			}
		}
		return best, ok
	}
	frames(4)
	src, ok1 := side("The source")
	fork, ok2 := side("Fork one")
	other, ok3 := side("Other chat")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("rows missing: %q", tt.Texts())
	}
	if fork.Y <= src.Y {
		t.Errorf("the fork (y %.1f) is not under its source (y %.1f)", fork.Y, src.Y)
	}
	if d := fork.X - src.X; d < -1 || d > 1 {
		t.Errorf("the fork's title at x %.1f, its source's at %.1f: not lined up", fork.X, src.X)
	}
	if src.X-other.X < 10 {
		t.Errorf("the source's title (x %.1f) not past its chevron (others at %.1f)", src.X, other.X)
	}
	dir := os.Getenv("ALMA_E2E_SHOTS")
	if dir != "" {
		leadNestShot(tt, filepath.Join(dir, "fork-nest-gtd-open.png"))
	}
	fold, ok := tt.Find("Hide its threads")
	if !ok {
		t.Fatalf("no fold on the source's row: %q", tt.Texts())
	}
	tt.ClickAt(fold.X+fold.W/2, fold.Y+fold.H/2)
	tt.Move(600, 600)
	frames(16)
	if a.current != "" {
		t.Fatalf("the fold opened %q", a.current)
	}
	if _, ok := side("Fork one"); ok {
		t.Error("the fork still shows with its source folded")
	}
	if dir != "" {
		leadNestShot(tt, filepath.Join(dir, "fork-nest-gtd-folded.png"))
	}

	var clip string
	old := ux37Clip
	ux37Clip = func(s string) { clip = s }
	defer func() { ux37Clip = old }()
	a.sbOpenMenu("p1", 80, 120)
	frames(20)
	read, ok1 := tt.Find("Have Alma read this conversation")
	link, ok2 := tt.Find("Copy Link")
	if !ok1 || !ok2 {
		t.Fatalf("menu items missing: %q", tt.Texts())
	}
	if link.Y <= read.Y || link.Y-read.Y > 60 {
		t.Errorf("Copy Link (y %.1f) is not right under Have Alma read (y %.1f)", link.Y, read.Y)
	}
	if dir != "" {
		leadNestShot(tt, filepath.Join(dir, "session-link-gtd-menu.png"))
	}
	tt.ClickAt(link.X+link.W/2, link.Y+link.H/2)
	frames(4)
	if clip != "alma://thread/p1" {
		t.Fatalf("copied %q", clip)
	}
}
