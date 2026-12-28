//go:build e2e

package app

// Every action of the artifacts dock, done in a herdr chat (hd_art.go) the
// way a person does it — a click, a context menu item, a key — and checked
// by what it changed: the herdr composer's draft, a file on disk, the
// repository, the clipboard, the dock's own state. Not that the element is
// there: the dock in a herdr chat once drew every control and most of them
// did nothing, because their handlers acted on "the Alma thread", which a
// herdr chat does not have.
//
// The table of results goes to $ALMA_E2E_SHOTS/hd-dock-actions.md.

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// hdProbe is the before → after table of the dock's actions: a row for
// each action's observable effect, written to $ALMA_E2E_SHOTS/<file>
// (hd-dock-actions.md when unset).
type hdProbe struct {
	t    *testing.T
	rows []string
	file string
}

func (p *hdProbe) check(area, action string, ok bool, detail string) {
	p.t.Helper()
	v := "✅"
	if !ok {
		v = "❌"
		p.t.Errorf("%s / %s: %s", area, action, detail)
	}
	p.rows = append(p.rows, fmt.Sprintf("| %s | %s | %s | %s |", area, action, v, strings.ReplaceAll(detail, "|", "\\|")))
}

func (p *hdProbe) write() {
	dir := os.Getenv("ALMA_E2E_SHOTS")
	if dir == "" {
		return
	}
	body := "| Area | Action | Result | Observed |\n|---|---|---|---|\n" + strings.Join(p.rows, "\n") + "\n"
	name := p.file
	if name == "" {
		name = "hd-dock-actions.md"
	}
	_ = os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
}

func hdGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, _ := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	return string(out)
}

func TestE2EHdDockActions(t *testing.T) {
	if os.Getenv("ALMA_E2E_URL") == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	repo, err := filepath.EvalSymlinks(artSeedRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(repo, "src")
	hdcE2EFixture = func(fx *hdcFixture) {
		hdArtChat(fx, "p2", cwd, "main", []any{
			map[string]any{"id": "u1", "kind": "user", "text": "Say bye in main as well.", "time": "2026-11-28T09:00:00Z"},
			hdArtTool("t3", "Write", map[string]any{"file_path": filepath.Join(repo, "new-file.txt"), "content": "untracked\n"}),
			map[string]any{"id": "a1", "kind": "assistant", "text": "`new-file.txt` is in.", "time": "2026-11-28T09:01:00Z"},
		})
	}
	hdcE2ESnapshot = func(s string) string { return hdArtSnapshot(s, map[string]string{"p2": cwd}) }
	hdcE2EDock, hdcE2EKeys = true, true
	var pmu sync.Mutex
	var prompts []string
	hdcE2ERPC = func(method string, params map[string]any) {
		if method == "agent.prompt" {
			text, _ := params["text"].(string)
			pmu.Lock()
			prompts = append(prompts, text)
			pmu.Unlock()
		}
	}
	sent := func() []string { pmu.Lock(); defer pmu.Unlock(); return append([]string(nil), prompts...) }
	t.Cleanup(func() { hdcE2EFixture, hdcE2ESnapshot, hdcE2EDock, hdcE2ERPC = nil, nil, false, nil })

	e := hdcE2ESetup(t, false)
	a, tt := e.a, e.tt
	pr := &hdProbe{t: t}
	defer pr.write()
	e.cur = "p2"
	tt.Frame()
	e.until(t, "p2's transcript", func() bool { return tt.HasText("Say bye in main as well.") })
	e.until(t, "the dock's rail", func() bool { return tt.HasText("Outputs") && tt.HasText("Changes") })
	if err := tt.Click("Files"); err != nil {
		t.Fatal(err)
	}
	s := a.artS()
	e.until(t, "workspace", func() bool { return s.open && !s.binding && s.wsID != "" && s.threadID == "hd:local:p2" })
	e.until(t, "tree", func() bool { return tt.HasText("package.json") && tt.HasText("README.md") })
	bound := func(id string) {
		t.Helper()
		v, _ := a.palBinding(id)
		mods, key, ok := kbSParse(v)
		if !ok {
			t.Fatalf("binding %s %q", id, v)
		}
		tt.Key(mods, key)
	}
	draft := func() string { return a.hdcSt().draft("local:p2").text }
	hd := func() *hdcDraft { return a.hdcSt().draft("local:p2") }
	clearDraft := func() { d := hd(); d.text, d.atts, d.quote, d.cites = "", nil, nil, nil }
	menu := func(row string) []string {
		t.Helper()
		tt.CloseMenu()
		e.idle(100 * time.Millisecond)
		// The explorer's row: an attachment chip in the composer, or a
		// toast, can show the same name.
		ex, ok := tt.Find("EXPLORER")
		if !ok {
			t.Fatalf("no explorer: %v", tt.Texts())
		}
		var r ui.Rect
		found := false
		for _, x := range tt.FindAll(row) {
			if x.X >= ex.X-8 && (!found || x.X < r.X) {
				r, found = x, true
			}
		}
		if !found {
			t.Fatalf("no %q row in the explorer: %v", row, tt.Texts())
		}
		tt.RightClickAt(r.X+4, r.Y+r.H/2)
		e.idle(200 * time.Millisecond)
		return tt.Menu()
	}
	choose := func(row, item string) bool {
		t.Helper()
		m := menu(row)
		if !apHas(m, item) {
			t.Logf("%q not in %q's menu: %v", item, row, m)
			tt.CloseMenu()
			return false
		}
		if err := tt.ChooseMenuItem(item); err != nil {
			t.Fatal(err)
		}
		e.idle(400 * time.Millisecond)
		return true
	}
	exists := func(rel string) bool { _, err := os.Stat(filepath.Join(repo, rel)); return err == nil }
	// The dock's keys, before anything has the focus.
	tab0 := a.artS().tab
	bound("toggleTerminal")
	e.idle(400 * time.Millisecond)
	pr.check("Dock", "⌘J opens Terminal", a.artS().open && a.artS().tab == artTabTerminal, fmt.Sprintf("open %v, tab %s", a.artS().open, a.artS().tab))
	a.artOpen(tab0)
	e.idle(300 * time.Millisecond)
	// The dock's own controls must never be dead: an item a herdr chat
	// cannot do is not in the menu at all.
	rowMenu := menu("package.json")
	tt.CloseMenu()
	pr.check("Files", "row menu items", len(rowMenu) > 0, strings.Join(rowMenu, ", "))

	// ---- Files: file tree context menu ----
	clearDraft()
	if choose("package.json", "Mention in chat") {
		e.idle(300 * time.Millisecond)
		pr.check("Files", "Mention in chat → herdr composer", strings.Contains(draft(), "package.json"), fmt.Sprintf("herdr draft %q", draft()))
		tt.Move(640, 5)
		e.idle(500 * time.Millisecond)
		shot(t, tt, "hd-dock-mention")
	} else {
		pr.check("Files", "Mention in chat → herdr composer", false, "not in the menu")
	}
	clearDraft()
	if choose("package.json", "Add as reference") {
		e.idle(1200 * time.Millisecond)
		d := a.hdcSt().draft("local:p2")
		got := strings.Contains(d.text, "package.json")
		for _, at := range d.atts {
			got = got || strings.HasSuffix(at.path, "package.json")
		}
		pr.check("Files", "Add as reference → herdr composer", got, fmt.Sprintf("herdr draft %q, %d attachments", d.text, len(d.atts)))
		tt.Move(640, 5)
		e.idle(500 * time.Millisecond)
		shot(t, tt, "hd-dock-addref")
	} else {
		pr.check("Files", "Add as reference (hidden in herdr)", true, "not in the menu")
	}
	clearDraft()
	tt.SetClipboard("")
	choose("package.json", "Copy Relative Path")
	pr.check("Files", "Copy Relative Path", tt.Clipboard() == "package.json", fmt.Sprintf("clipboard %q", tt.Clipboard()))
	choose("package.json", "Copy Absolute Path")
	pr.check("Files", "Copy Absolute Path", tt.Clipboard() == filepath.Join(repo, "package.json"), fmt.Sprintf("clipboard %q", tt.Clipboard()))
	choose("package.json", "Copy")
	choose("docs", "Paste")
	e.until(t, "pasted", func() bool { return exists("docs/package.json") || time.Now().IsZero() })
	pr.check("Files", "Copy + Paste into a folder", exists("docs/package.json"), "docs/package.json on disk")
	// One package.json row again for the rest.
	os.Remove(filepath.Join(repo, "docs/package.json"))
	a.artLoadTree(s)
	e.idle(800 * time.Millisecond)
	if len(tt.FindAll("package.json")) > 1 || tt.HasText("notes.txt") {
		_ = tt.Click("docs") // fold it again
		e.idle(400 * time.Millisecond)
	}

	// New File from the tree's background menu.
	sc := tt.FindAll("README.md")
	if len(sc) > 0 {
		tt.RightClickAt(sc[0].X+40, sc[0].Y+sc[0].H+200)
		e.idle(200 * time.Millisecond)
		if err := tt.ChooseMenuItem("New File"); err == nil {
			e.idle(400 * time.Millisecond)
			tt.Type("probe-new.txt")
			tt.Key(0, ui.KeyEnter)
			e.idle(1200 * time.Millisecond)
		}
	}
	pr.check("Files", "New File (background menu)", exists("probe-new.txt"), "probe-new.txt on disk")
	if choose("docs", "New Folder") {
		tt.Type("probe-dir")
		tt.Key(0, ui.KeyEnter)
		e.idle(1200 * time.Millisecond)
	}
	pr.check("Files", "New Folder (folder menu)", exists("docs/probe-dir"), "docs/probe-dir on disk")
	e.until(t, "probe-new row", func() bool { return tt.HasText("probe-new.txt") })
	if choose("probe-new.txt", "Rename") {
		st := &s.files
		st.renameVal = "probe-renamed.txt"
		e.idle(200 * time.Millisecond)
		_ = tt.Click("Save")
		e.idle(1200 * time.Millisecond)
	}
	pr.check("Files", "Rename", exists("probe-renamed.txt") && !exists("probe-new.txt"), "probe-renamed.txt on disk")
	e.until(t, "renamed row", func() bool { return tt.HasText("probe-renamed.txt") })
	if choose("probe-renamed.txt", "Delete") {
		e.idle(300 * time.Millisecond)
		for _, r := range tt.FindAll("Delete") {
			_ = r
		}
		all := tt.FindAll("Delete")
		if len(all) > 0 {
			last := all[len(all)-1]
			tt.ClickAt(last.X+last.W/2, last.Y+last.H/2)
		}
		e.idle(1200 * time.Millisecond)
	}
	pr.check("Files", "Delete", !exists("probe-renamed.txt"), "probe-renamed.txt gone")
	var revealed []string
	artRevealHook = func(p string) { revealed = append(revealed, p) }
	t.Cleanup(func() { artRevealHook = nil })
	choose("package.json", artRevealLabel())
	pr.check("Files", "Reveal in Finder", len(revealed) == 1 && revealed[0] == filepath.Join(repo, "package.json"), fmt.Sprintf("revealed %v", revealed))

	// ---- Files: preview ----
	if err := tt.Click("README.md"); err != nil {
		t.Fatal(err)
	}
	e.until(t, "README preview", func() bool { v := &s.files.view; return v.path == "README.md" && !v.loading })
	e.idle(400 * time.Millisecond)
	pr.check("Preview", "click a file opens it", s.files.view.path == "README.md", "view "+s.files.view.path)
	md := s.files.mdCode
	_ = tt.Click("Code")
	e.idle(200 * time.Millisecond)
	pr.check("Preview", "Preview / Code switch", s.files.mdCode != md, fmt.Sprintf("mdCode %v → %v", md, s.files.mdCode))
	if ed := dockFind(t, e, "Edit"); ed.W > 0 { // a message has an Edit too
		tt.ClickAt(ed.X+ed.W/2, ed.Y+ed.H/2)
		e.idle(200 * time.Millisecond)
		s.files.draft = "# Edited from the herdr dock\n"
		_ = tt.Click("Save")
		e.idle(1200 * time.Millisecond)
	}
	b, _ := os.ReadFile(filepath.Join(repo, "README.md"))
	pr.check("Preview", "Edit + Save", strings.Contains(string(b), "Edited from the herdr dock"), fmt.Sprintf("README.md %q", firstLine(string(b))))

	// Quote a line of a file into the reply.
	clearDraft()
	if err := tt.Click("package.json"); err == nil {
		e.until(t, "package.json", func() bool { v := &s.files.view; return v.path == "package.json" && !v.loading })
		e.idle(600 * time.Millisecond)
		if line, ok := tt.Find(`  "name": "demo",`); ok {
			for i := 0; i < 2; i++ {
				tt.Press(line.X+30, line.Y+line.H/2)
				tt.Release(line.X+30, line.Y+line.H/2)
				e.idle(40 * time.Millisecond)
			}
			e.idle(400 * time.Millisecond)
			_ = tt.Click("Quote selection")
			e.idle(600 * time.Millisecond)
		}
	}
	qd := hd().quote
	pr.check("Preview", "Quote selection → herdr composer", qd != nil && strings.Contains(qd.content, `"name": "demo"`) && a.tk.quote == nil,
		fmt.Sprintf("herdr quote %v, Alma quote card set %v", qd != nil, a.tk.quote != nil))
	a.tk.quote = nil
	tt.Move(640, 5)
	e.idle(400 * time.Millisecond)
	shot(t, tt, "hd-dock-quote")
	clearDraft()

	// ---- Commit ----
	a.artSetTab(artTabCommit)
	e.until(t, "git status", func() bool { return s.gitp.status != nil })
	e.idle(800 * time.Millisecond)
	before := hdGit(t, repo, "diff", "--cached", "--name-only")
	// The row's checkbox is labelled with the path, left of the name.
	if rs := tt.FindAll("README.md"); len(rs) > 0 {
		cb := rs[0]
		for _, r := range rs {
			if r.X < cb.X {
				cb = r
			}
		}
		tt.ClickAt(cb.X+cb.W/2, cb.Y+cb.H/2)
	}
	e.idle(1500 * time.Millisecond)
	after := hdGit(t, repo, "diff", "--cached", "--name-only")
	pr.check("Commit", "stage a file (checkbox)", strings.Contains(after, "README.md"), fmt.Sprintf("staged %q → %q", strings.TrimSpace(before), strings.TrimSpace(after)))
	bound("branchPicker")
	e.idle(400 * time.Millisecond)
	pr.check("Commit", "⌘⇧G opens the branch picker", s.tab == artTabCommit && s.gitp.branchOpen, fmt.Sprintf("tab %s, picker %v", s.tab, s.gitp.branchOpen))
	s.gitp.branchOpen = false
	// ⌘⇧K: the seed repo has no PR, so it says so (it used to do nothing).
	a.toasts = nil
	bound("copyPRNumber")
	for i := 0; i < 40 && len(a.toasts) == 0; i++ {
		e.idle(100 * time.Millisecond)
	}
	pr.check("Commit", "⌘⇧K copy PR number: answers", len(a.toasts) > 0 && a.toasts[0].title == i18n.T("chat.noPullRequest", "This chat has no pull request"),
		fmt.Sprintf("toasts %d", len(a.toasts)))

	// ---- Terminal ----
	a.artSetTab(artTabTerminal)
	e.until(t, "sessions", func() bool { return !s.term.loading && s.term.threadID == s.threadID })
	n0 := len(s.term.sessions)
	if err := tt.Click("New Terminal"); err != nil {
		a.artTermCreate(s)
	}
	e.p.until(t, "terminal", 20*time.Second, tt, func() bool { return len(s.term.sessions) > n0 })
	pr.check("Terminal", "new terminal", len(s.term.sessions) > n0, fmt.Sprintf("%d → %d sessions", n0, len(s.term.sessions)))
	if n := len(s.term.sessions); n > 0 {
		a.artTermSendRaw(s.term.sessions[n-1], "echo HDPROBE-OUT\r")
	}
	e.idle(1500 * time.Millisecond)
	clearDraft()
	a.tk.quote = nil
	quoted := false
	// Pick the dock's Terminal tab (rightmost), not the header's Chat | Terminal toggle.
	var tab ui.Rect
	foundTab := false
	for _, r := range tt.FindAll("Terminal") {
		if !foundTab || r.X > tab.X {
			tab, foundTab = r, true
		}
	}
	if foundTab {
		tt.CloseMenu()
		tt.RightClickAt(tab.X+60, tab.Y+300)
		e.idle(200 * time.Millisecond)
		if apHas(tt.Menu(), "Quote in Chat") {
			_ = tt.ChooseMenuItem("Quote in Chat")
			e.idle(400 * time.Millisecond)
			quoted = true
		} else {
			tt.CloseMenu()
		}
	}
	tq := hd().quote
	pr.check("Terminal", "Quote in Chat → herdr composer", quoted && tq != nil && strings.Contains(tq.content, "HDPROBE-OUT") && a.tk.quote == nil,
		fmt.Sprintf("in menu %v, herdr quote %v, Alma quote card set %v", quoted, tq != nil, a.tk.quote != nil))
	a.tk.quote = nil
	clearDraft()

	// ---- Outputs ----
	a.artSetTab(artTabOutputs)
	e.until(t, "outputs row", func() bool { return tt.HasText("new-file.txt") })
	_ = tt.Click("new-file.txt")
	e.idle(300 * time.Millisecond)
	_ = tt.Click("Attach")
	e.idle(300 * time.Millisecond)
	pr.check("Outputs", "Attach → herdr composer", strings.Contains(draft(), "new-file.txt"), fmt.Sprintf("herdr draft %q", draft()))
	clearDraft()

	// ---- Browser: Inspect's element pick ----
	clearDraft()
	a.x3InspectSubmit(&bpTab{url: "http://localhost:5173/", title: "Demo"}, []bpPickEl{{Kind: "element", Selector: "button.primary", Tag: "button", Text: "Buy now"}})
	e.idle(300 * time.Millisecond)
	pr.check("Browser", "Inspect pick → herdr composer", strings.Contains(draft(), "button.primary") && a.draft[""] == "",
		fmt.Sprintf("herdr draft %q, Alma home draft %q", firstLine(draft()), a.draft[""]))
	clearDraft()

	// ---- Slides: a design edit's Send ----
	n0p := len(sent())
	a.e1PptSubmit(&c1ArtPptState{}, "Make the title on slide 2 red", "title")
	e.until(t, "the edit reaches the agent", func() bool { return len(sent()) > n0p || time.Now().IsZero() })
	got := sent()
	pr.check("Slides", "design edit Send → herdr agent", len(got) > n0p && strings.Contains(got[len(got)-1], "slide 2 red") && a.draft[""] == "",
		fmt.Sprintf("prompts %d → %d, Alma home draft %q", n0p, len(got), a.draft[""]))
	clearDraft()

	// ---- Not in a herdr chat: shown, dimmed, with the reason ----
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), 120, uint8(y * 5), 255})
		}
	}
	if f, err := os.Create(filepath.Join(repo, "logo.png")); err == nil {
		_ = png.Encode(f, img)
		f.Close()
	}
	a.artSetTab(artTabFiles)
	a.artLoadTree(s)
	e.until(t, "logo row", func() bool { return tt.HasText("logo.png") })
	_ = tt.Click("logo.png")
	e.until(t, "image preview", func() bool { v := &s.files.view; return v.path == "logo.png" && !v.loading })
	e.idle(600 * time.Millisecond)
	_, why := a.artConv().supports(artActAnnotate)
	a.toasts = nil
	an, ok := tt.Find("Annotate & Edit")
	if ok {
		tt.Move(an.X+an.W/2, an.Y+an.H/2)
		e.idle(1500 * time.Millisecond) // the tooltip's delay
		shot(t, tt, "hd-dock-annotate")
		tt.ClickAt(an.X+an.W/2, an.Y+an.H/2)
		e.idle(300 * time.Millisecond)
	}
	toast := ""
	if len(a.toasts) > 0 {
		toast = a.toasts[0].title
	}
	pr.check("Preview", "image Annotate & Edit: disabled, reason shown", ok && toast == why && why != "",
		fmt.Sprintf("button %v, toast %q", ok, toast))
	for _, act := range []artAct{artActDeleteWorktree, artActArchiveThread} {
		ok, why := a.artConv().supports(act)
		err := a.artConv().cleanupWorktree(nil, s.wsID, map[artAct]string{artActDeleteWorktree: "delete", artActArchiveThread: "archive"}[act])
		pr.check("Commit", fmt.Sprintf("merged PR: %s refused", map[artAct]string{artActDeleteWorktree: "Delete worktree", artActArchiveThread: "Delete and archive thread"}[act]),
			!ok && why != "" && err != nil && exists("README.md"), fmt.Sprintf("why %q", why))
	}

	// ---- Dock chrome ----
	bound("toggleDockFill")
	e.idle(400 * time.Millisecond)
	filled := a.bpFocusActive()
	ta, _ := tt.TextInputActive()
	pr.check("Dock", "⌘⌥F fill", filled, fmt.Sprintf("filled %v, owner %q, text input %v", filled, a.artOwner(), ta))
	if filled {
		shot(t, tt, "hd-dock-filled")
		// The agent can still be written to: the pane's composer floats
		// over the filled dock, as Alma Chat's does; ⌘L opens it and
		// puts the caret there (an Alma thread's opens from its pill).
		_, pill := tt.Find(i18n.T("chat.typing", "Type a message..."))
		clearDraft()
		bound("focusInput")
		e.idle(500 * time.Millisecond)
		tt.Type("hello from the filled dock")
		e.idle(300 * time.Millisecond)
		pr.check("Dock", "filled: floating composer → herdr draft", pill && a.bpS().fcExpanded && draft() == "hello from the filled dock" && a.draft[""] == "",
			fmt.Sprintf("pill %v, expanded %v, herdr draft %q, Alma home draft %q", pill, a.bpS().fcExpanded, draft(), a.draft[""]))
		shot(t, tt, "hd-dock-filled-composer")
		clearDraft()
		a.bpS().fcExpanded = false
		bound("toggleDockFill")
		e.idle(400 * time.Millisecond)
	}
	// F6 goes through the dock too (ux19_focus.go), and back to the
	// herdr composer.
	tt.Key(0, ui.KeyF6)
	e.idle(400 * time.Millisecond)
	pr.check("Dock", "F6 cycles through the dock", a.f6.inDock, fmt.Sprintf("regions %v, in dock %v", a.ux19Regions(), a.f6.inDock))
	clearDraft()
	tt.Key(0, ui.KeyF6)
	e.idle(400 * time.Millisecond)
	tt.Type("f6")
	e.idle(300 * time.Millisecond)
	pr.check("Dock", "F6 to the chat → herdr composer", draft() == "f6" && a.draft[""] == "", fmt.Sprintf("herdr draft %q, Alma home draft %q", draft(), a.draft[""]))
	clearDraft()

	// ---- Browser: the agent's page, its mirror, its tabs after a restart ----
	a.artOpen(artTabPreview)
	e.idle(400 * time.Millisecond)
	pr.check("Browser", "dock Browser counts as on screen (no auto PiP)", a.brIabPanelVisible(bpWsKey(s.wsID)), fmt.Sprintf("ws %q, tab %s", s.wsID, s.tab))
	pr.check("Browser", "PiP of a herdr dock never opens an Alma thread", a.c4PipThread(bpWsKey(s.wsID)) == "", fmt.Sprintf("thread %q", a.c4PipThread(bpWsKey(s.wsID))))
	pr.check("Browser", "agent's workspace is the dock's", a.c4FgKey() == bpWsKey(s.wsID), fmt.Sprintf("fg %q, ws %q", a.c4FgKey(), s.wsID))
	w := a.bpWorkspace(s.wsID)
	if at := w.activeTab(); at != nil {
		at.url, at.title = "http://localhost:5173/restore", "Restore"
	}
	// The save is debounced on the frame clock: idle advances it, until
	// does not.
	for i := 0; i < 100; i++ {
		if rec, ok := c4ReadSessions()["hd:local:p2"]; ok && len(rec.BrowserTabs) > 0 && rec.BrowserTabs[len(rec.BrowserTabs)-1].URL == "http://localhost:5173/restore" {
			break
		}
		e.idle(100 * time.Millisecond)
	}
	rec := c4ReadSessions()["hd:local:p2"]
	pr.check("Browser", "browser tabs saved for the herdr chat", rec.WorkspaceID == s.wsID && len(rec.BrowserTabs) > 0 && rec.BrowserTabs[len(rec.BrowserTabs)-1].URL == "http://localhost:5173/restore",
		fmt.Sprintf("record %+v", rec))
	bound("toggleArtifacts")
	e.idle(400 * time.Millisecond)
	pr.check("Dock", "⌘⌥B close", !s.open, fmt.Sprintf("open %v", s.open))
	if !s.open {
		a.artSetOpen(true)
		e.idle(400 * time.Millisecond)
	}
	_ = tt.Click(a.artFillLabel(false))
	e.idle(400 * time.Millisecond)
	filled = a.bpFocusActive()
	pr.check("Dock", "Fill button", filled, fmt.Sprintf("filled %v", filled))
	if filled {
		shot(t, tt, "hd-dock-filled")
		_ = tt.Click(a.artFillLabel(true))
		e.idle(400 * time.Millisecond)
		pr.check("Dock", "Restore button", !a.bpFocusActive(), fmt.Sprintf("filled %v", a.bpFocusActive()))
	}
	_ = tt.Click("Close")
	e.idle(400 * time.Millisecond)
	pr.check("Dock", "Close button", !s.open, fmt.Sprintf("open %v", s.open))
	pr.write()
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
