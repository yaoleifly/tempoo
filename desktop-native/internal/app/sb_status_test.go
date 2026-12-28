package app

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// sbStatusApp is a project sidebar with two projects of four chats each.
func sbStatusApp(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	// The unread marks are saved as they change: into the test's own
	// file, not the host's, or one run's leftovers show in the next.
	old := cvLocalPath
	local := filepath.Join(t.TempDir(), "local.json")
	cvLocalPath = func() string { return local }
	cvLocal.mu.Lock()
	cvLocal.loaded, cvLocal.m = false, nil
	cvLocal.mu.Unlock()
	t.Cleanup(func() {
		cvLocalPath = old
		cvLocal.mu.Lock()
		cvLocal.loaded, cvLocal.m = false, nil
		cvLocal.mu.Unlock()
	})
	s := func(v string) *string { return &v }
	a, _ := liveApp()
	a.settingsTree = map[string]any{}
	a.sidebarMode = "project"
	a.sb.projFilter = map[string]uint8{} // not the host's saved filters
	a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Website"}, {ID: "p2", Name: "Backend"}}
	now := time.Now().UTC()
	a.threads = nil
	for i := 0; i < 8; i++ {
		ws := "p1"
		if i >= 4 {
			ws = "p2"
		}
		a.threads = append(a.threads, api.Thread{ID: fmt.Sprintf("c%d", i), Title: fmt.Sprintf("Chat %d", i), WorkspaceID: s(ws),
			UpdatedAt: now.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339)})
	}
	a.current = "c0"
	a.sidebarShown = true
	a.sbTouch()
	tt := ui.NewTester(a.View, 1100, 760)
	tt.SetScale(2)
	sbStatusFrames(tt)
	return a, tt
}

func sbStatusFrames(tt *ui.Tester) {
	for i := 0; i < 30; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

// Other chats that run or wait on you are listed over the projects; the
// open chat is not, and the group goes when nothing is left.
func TestSbStatusGroup(t *testing.T) {
	a, tt := sbStatusApp(t)
	if _, ok := tt.Find("Running"); ok {
		t.Fatal("a Running group with nothing running")
	}
	base := map[string]int{}
	for _, k := range []string{"Chat 0", "Chat 6", "Chat 5"} {
		base[k] = len(tt.FindAll(k))
		if base[k] == 0 {
			t.Fatalf("no %s in its project; texts: %q", k, tt.Texts())
		}
	}
	a.generating = map[string]bool{"c0": true, "c5": true}
	a.msgPend = &msgPendState{approvals: []api.ApprovalRequest{{RequestID: "r1", ThreadID: "c6"}}}
	a.sbTouch()
	sbStatusFrames(tt)
	run, ok := tt.Find("Running")
	if !ok {
		t.Fatalf("no Running group; texts: %q", tt.Texts())
	}
	needs, ok := tt.Find("Needs you")
	if !ok || needs.Y > run.Y {
		t.Fatalf("Needs you %v (found %v) should lead Running %v", needs, ok, run)
	}
	// A row is found once per project row; each listed chat doubles it,
	// and the open chat is not listed.
	for k, want := range map[string]int{"Chat 0": base["Chat 0"], "Chat 6": 2 * base["Chat 6"], "Chat 5": 2 * base["Chat 5"]} {
		if n := len(tt.FindAll(k)); n != want {
			t.Fatalf("%s found %d times, want %d", k, n, want)
		}
	}
	a.generating = map[string]bool{}
	a.msgPend = nil
	a.sbTouch()
	sbStatusFrames(tt)
	if _, ok := tt.Find("Running"); ok {
		t.Fatal("the Running group stayed after the runs ended")
	}
}

// Replies not read yet are listed under Running, at most sbStUnreadMax of
// them, the newest first; a chat that runs is listed as running only, and
// the open chat not at all (Discord: Kayphoon).
func TestSbStatusUnread(t *testing.T) {
	a, tt := sbStatusApp(t)
	if _, ok := tt.Find("Unread replies"); ok {
		t.Fatalf("an Unread replies group with nothing unread; texts: %q", tt.Texts())
	}
	a.unread = map[string]bool{"c0": true, "c1": true, "c2": true, "c3": true, "c4": true, "c5": true, "c6": true, "c7": true}
	a.generating = map[string]bool{"c1": true}
	got := []string{}
	for _, r := range a.sbStatusRows() {
		got = append(got, fmt.Sprintf("%s:%d", r.t.ID, r.kind))
	}
	want := fmt.Sprint([]string{"c1:1", "c2:2", "c3:2", "c4:2", "c5:2", "c6:2"})
	if fmt.Sprint(got) != want {
		t.Fatalf("rows %v, want %v", got, want)
	}
	a.sbTouch()
	sbStatusFrames(tt)
	run, ok1 := tt.Find("Running")
	unread, ok2 := tt.Find("Unread replies")
	if !ok1 || !ok2 || unread.Y < run.Y {
		t.Fatalf("Running %v (%v) should lead Unread replies %v (%v); texts: %q", run, ok1, unread, ok2, tt.Texts())
	}
	a.unread = map[string]bool{}
	a.generating = map[string]bool{}
	a.sbTouch()
	sbStatusFrames(tt)
	if _, ok := tt.Find("Unread replies"); ok {
		t.Fatal("the Unread replies group stayed after every chat was read")
	}
}

func TestSbStatusPersonalChat(t *testing.T) {
	a, _ := sbStatusApp(t)
	a.sb.pers.id, a.sb.pers.ti = "c1", 1
	a.unread = map[string]bool{"c1": true}
	if rows := a.sbStatusRows(); len(rows) != 1 || rows[0].t.ID != "c1" || rows[0].kind != sbStUnread {
		t.Fatalf("unread personal chat: %+v", rows)
	}
	delete(a.unread, "c1")
	if rows := a.sbStatusRows(); len(rows) != 0 {
		t.Fatalf("read personal chat: %+v", rows)
	}
	a.generating = map[string]bool{"c1": true}
	if rows := a.sbStatusRows(); len(rows) != 0 {
		t.Fatalf("personal card already shows the spinner: %+v", rows)
	}
	a.msgPend = &msgPendState{approvals: []api.ApprovalRequest{{ThreadID: "c1"}}}
	if rows := a.sbStatusRows(); len(rows) != 1 || rows[0].kind != sbStNeeds {
		t.Fatalf("personal chat waiting for approval: %+v", rows)
	}
}

// The open chat stays in sight under its project when the project is
// shut, and only it.
func TestSbCollapsedKeepsOpenChat(t *testing.T) {
	a, tt := sbStatusApp(t)
	a.current = "c6"
	if a.sb.projCollapsed == nil {
		a.sb.projCollapsed = map[string]bool{}
	}
	a.sb.projCollapsed["p2"] = true
	a.sb.proj.rev++
	sbStatusFrames(tt)
	if _, ok := tt.Find("Chat 6"); !ok {
		t.Fatalf("the open chat is hidden under its shut project; texts: %q", tt.Texts())
	}
	if _, ok := tt.Find("Chat 5"); ok {
		t.Fatal("a shut project shows more than the open chat")
	}
}

// TestSbStatusShots draws the project sidebar in a full window, light and
// dark: projects shut and open, the open chat under a shut one, a chat
// running, one waiting on you and two unread (ALMA_SBP_SHOTS saves them).
func TestSbStatusShots(t *testing.T) {
	dir := os.Getenv("ALMA_SBP_SHOTS")
	if dir == "" {
		t.Skip("ALMA_SBP_SHOTS not set")
	}
	now := time.Now().UTC()
	s := func(v string) *string { return &v }
	projects := []struct {
		id, name string
		chats    []string
	}{
		{"p1", "alma", []string{"Sidebar polish", "Release 0.4.1483", "Reading column width", "Herdr chat header", "Fix relay reconnect", "Old idea"}},
		{"p2", "confirmo", []string{"Pricing page"}},
		{"p3", "kimi-cli", []string{"Streaming bug", "Docs"}},
		{"p4", "openai-translator", []string{"Gemini cancel", "WebDAV sync", "Settings redesign"}},
		{"p5", "screenpipe", []string{"Capture perf"}},
	}
	for _, dark := range []bool{false, true} {
		a, _ := liveApp()
		a.settingsTree = map[string]any{}
		a.sidebarMode = "project"
		a.sbInit()
		a.sb.projFilter = map[string]uint8{} // not the host's saved filters
		a.threads = nil
		a.sb.workspaces = nil
		k := 0
		for _, pr := range projects {
			a.sb.workspaces = append(a.sb.workspaces, api.Workspace{ID: pr.id, Name: pr.name, Path: "/src/" + pr.name, ShowInList: true, CreatedAt: now.Format(time.RFC3339)})
			for _, c := range pr.chats {
				a.threads = append(a.threads, api.Thread{ID: fmt.Sprintf("t%d", k), Title: c, WorkspaceID: s(pr.id),
					UpdatedAt: now.Add(-time.Duration(k*37) * time.Minute).Format(time.RFC3339)})
				k++
			}
		}
		for i := 0; i < 3; i++ {
			a.threads = append(a.threads, api.Thread{ID: fmt.Sprintf("u%d", i), Title: fmt.Sprintf("Loose chat %d", i+1),
				UpdatedAt: now.Add(-time.Duration(i*900) * time.Minute).Format(time.RFC3339)})
		}
		a.current = "t9" // WebDAV sync, under a shut project
		a.state("t9").data = &api.ThreadWithMessages{Thread: a.threads[9]}
		a.sb.projCollapsed["p3"] = true
		a.sb.projCollapsed["p4"] = true
		a.generating = map[string]bool{"t1": true}
		a.msgPend = &msgPendState{approvals: []api.ApprovalRequest{{RequestID: "r1", ThreadID: "t6"}}}
		a.unread = map[string]bool{"t3": true, "t11": true}
		a.sidebarShown = true
		a.sbTouch()
		tt := ui.NewTester(a.View, 1800, 900)
		tt.SetScale(2)
		tt.SetDark(dark)
		sbStatusFrames(tt)
		sbStatusFrames(tt)
		name := "sbs-project"
		if dark {
			name += "-dark"
		}
		f, _ := os.Create(dir + "/" + name + ".png")
		png.Encode(f, tt.Image())
		f.Close()
		// hovered Add Project: the counts come up
		if r, ok := tt.Find("Add Project"); ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			sbStatusFrames(tt)
			f, _ := os.Create(dir + "/" + name + "-hover.png")
			png.Encode(f, tt.Image())
			f.Close()
		}
	}
}

// A running chat of another workspace, opened from the group, moves the
// footer's workspace to the one it is in, so the tree below shows it
// (Discord: Sloan, 点击进行中的会话下方的工作区不会跳过去).
func TestSbStatusClickFollowsWorkspace(t *testing.T) {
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
	a, tt := sbStatusApp(t)
	wa := a.ux72Create("Web")
	a.ux72Move("p1", wa)
	wb := a.ux72Create("Server")
	a.ux72Move("p2", wb)
	a.ux72Select(wa)
	a.generating = map[string]bool{"c5": true}
	a.sbTouch()
	sbStatusFrames(tt)
	if _, ok := tt.Find("Chat 6"); ok {
		t.Fatalf("workspace Web lists Server's chats; texts: %q", tt.Texts())
	}
	if _, ok := tt.Find("Chat 5"); !ok {
		t.Fatalf("no Chat 5 in the Running group; texts: %q", tt.Texts())
	}
	if err := tt.Click("Chat 5"); err != nil {
		t.Fatal(err)
	}
	sbStatusFrames(tt)
	if a.current != "c5" {
		t.Fatalf("current %q, want c5", a.current)
	}
	if ux72Active != wb {
		t.Fatalf("workspace %q after the click, want Server (%q)", ux72Active, wb)
	}
	if _, ok := tt.Find("Chat 6"); !ok {
		t.Fatalf("the tree did not move to Server's chats; texts: %q", tt.Texts())
	}
}

// The group's height is worked out from its rows and must match how they
// lay out: a measured height came a frame late, and with only the Running
// spinners repainting the third row stayed cut in half (Discord: ndemonctur).
func TestSbStatusHeightMatchesLayout(t *testing.T) {
	a, tt := sbStatusApp(t)
	a.generating = map[string]bool{"c1": true, "c2": true, "c3": true}
	a.msgPend = &msgPendState{approvals: []api.ApprovalRequest{{RequestID: "r1", ThreadID: "c6"}}}
	a.unread = map[string]bool{"c7": true}
	a.sbTouch()
	sbStatusFrames(tt)
	rows := a.sbStatusRows()
	if len(rows) != 5 {
		t.Fatalf("rows: %+v", rows)
	}
	h := sbStatusHeight(rows, [sbStKinds]bool{})
	if want := float32(sbStPadBot + sbStHdrH + 2*sbStHdrUnder + 5*mgNavSubH); h != want {
		t.Fatalf("height %v, want %v", h, want)
	}
	first, ok := tt.Find("Needs you")
	if !ok {
		t.Fatalf("no Needs you; texts: %q", tt.Texts())
	}
	// The last row, Chat 7, is the group's last; Find gives the first match,
	// which is the group's (it is drawn over the projects).
	last, ok := tt.Find("Chat 7")
	if !ok {
		t.Fatalf("no Chat 7; texts: %q", tt.Texts())
	}
	got := (last.Y + last.H/2) - (first.Y + first.H/2)
	want := h - sbStPadBot - mgNavSubH/2 - sbStHdrH/2
	if d := got - want; d < -1 || d > 1 {
		t.Fatalf("the last row's centre is %v under the first title's, the height says %v", got, want)
	}
}

// With Alma's conversation open and other chats running, she keeps her
// rest size: the room she would grow into goes to the Running rows
// (Discord: ndemonctur). With nothing running she grows as before.
func TestSbStatusKeepsAlmaSmall(t *testing.T) {
	a, tt := sbStatusApp(t)
	a.sb.pers = sbPersonal{id: "c7", asked: true}
	a.sbTouch()
	a.current = "c1"
	sbStatusFrames(tt)
	r, ok := tt.Find("Alma")
	if !ok {
		t.Fatalf("no Alma card; texts: %q", tt.Texts())
	}
	rest := r.H
	a.current = "c7"
	a.generating = map[string]bool{"c2": true, "c5": true}
	a.sbTouch()
	sbStatusFrames(tt)
	if r, _ = tt.Find("Alma"); r.H > rest+0.5 {
		t.Fatalf("open with chats running, her card grew from %v to %v", rest, r.H)
	}
	if _, ok := tt.Find("Running"); !ok {
		t.Fatal("no Running group")
	}
	a.generating = nil
	a.sbTouch()
	sbStatusFrames(tt)
	if r, _ = tt.Find("Alma"); r.H < rest+sbMascotSize*sbMascotGrow-1 {
		t.Fatalf("open with nothing running, her card is %v tall, want her grown size %v", r.H, rest+sbMascotSize*sbMascotGrow)
	}
}

// A chat opened from Running stays listed while it runs, so the group is
// not gone the moment it is clicked; one that starts while open keeps out
// (Discord: ndemonctur, 有正在执行的任务，但是不显示了).
func TestSbStatusOpenedStaysListed(t *testing.T) {
	a, tt := sbStatusApp(t)
	a.generating = map[string]bool{"c5": true}
	a.sbTouch()
	sbStatusFrames(tt)
	if _, ok := tt.Find("Running"); !ok {
		t.Fatalf("no Running group; texts: %q", tt.Texts())
	}
	a.ux21OpenRow("c5")
	a.sbTouch()
	sbStatusFrames(tt)
	if a.current != "c5" {
		t.Fatalf("current %q, want c5", a.current)
	}
	if _, ok := tt.Find("Running"); !ok {
		t.Fatalf("the Running group went when its chat was opened; texts: %q", tt.Texts())
	}
	if r := a.sbStatusRows(); len(r) != 1 || r[0].t.ID != "c5" {
		t.Fatalf("the group lists %v, want c5 still running", r)
	}
	// Done, it leaves; run again while open, it keeps out.
	a.generating = map[string]bool{}
	a.sbTouch()
	sbStatusFrames(tt)
	a.generating = map[string]bool{"c5": true}
	a.sbTouch()
	sbStatusFrames(tt)
	if _, ok := tt.Find("Running"); ok {
		t.Fatalf("a run started in the open chat listed it; texts: %q", tt.Texts())
	}
}

// A long group folds to its header with a count, and stays folded in the
// next session (Discord: 毛丁).
func TestSbStatusFold(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	a, tt := sbStatusApp(t)
	base := map[string]int{}
	for _, k := range []string{"Chat 5", "Chat 6"} {
		base[k] = len(tt.FindAll(k))
	}
	a.generating["c5"], a.generating["c6"] = true, true
	a.sbTouch()
	sbStatusFrames(tt)
	rows := a.sbStatusRows()
	if len(rows) != 2 || len(tt.FindAll("Chat 5")) != 2*base["Chat 5"] {
		t.Fatalf("rows = %+v, texts %q", rows, tt.Texts())
	}
	rfSave(t, tt, "status-open")
	open := sbStatusHeight(rows, a.sbStatusFolds())

	if err := tt.Click("Running"); err != nil {
		t.Fatal(err)
	}
	sbStatusFrames(tt)
	for k, n := range base {
		if got := len(tt.FindAll(k)); got != n {
			t.Errorf("%s shows %d times folded, want %d", k, got, n)
		}
	}
	if _, ok := tt.Find("2"); !ok {
		t.Errorf("no count on the folded header: %q", tt.Texts())
	}
	folded := sbStatusHeight(rows, a.sbStatusFolds())
	if folded >= open || folded <= 0 {
		t.Errorf("height folded %v, open %v", folded, open)
	}
	rfSave(t, tt, "status-folded")

	b := &App{}
	if f := b.sbStatusFolds(); !f[sbStRunning] || f[sbStNeeds] || f[sbStUnread] {
		t.Errorf("the next session has folds %v", f)
	}

	if err := tt.Click("Running"); err != nil {
		t.Fatal(err)
	}
	sbStatusFrames(tt)
	if got := len(tt.FindAll("Chat 6")); got != 2*base["Chat 6"] {
		t.Errorf("Chat 6 shows %d times after unfolding", got)
	}
	if f := (&App{}).sbStatusFolds(); f != [sbStKinds]bool{} {
		t.Errorf("folds left behind: %v", f)
	}
}
