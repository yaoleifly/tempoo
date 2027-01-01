//go:build e2e

package app

// The dock's actions that a herdr chat now routes through its own adapter
// (art_conv.go, hd_art.go), done in an Alma chat: each must still land in
// the Alma thread exactly as before — its composer, its quote card, its
// workspace — and never in a herdr draft. The twin of TestE2EHdDockActions;
// the table goes to $ALMA_E2E_SHOTS/alma-dock-actions.md.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestE2EAlmaDockActions(t *testing.T) {
	e := artE2ESetup(t, false)
	a, tt := e.a, e.tt
	pr := &hdProbe{t: t, file: "alma-dock-actions.md"}
	defer pr.write()
	s := a.artS()
	c1E2EOpenDock(t, e)
	if s.tab != artTabFiles {
		a.artSetTab(artTabFiles)
	}
	e.wait(t, "tree", func() bool {
		tt.Frame()
		return s.open && s.wsID != "" && tt.HasText("package.json") && tt.HasText("README.md")
	})
	e.idle(600 * time.Millisecond)
	pr.check("Dock", "owner is the Alma thread", a.artOwner() == e.id && !a.artHdMode(), fmt.Sprintf("owner %q, herdr %v", a.artOwner(), a.artHdMode()))

	// Nothing done here may reach a herdr chat.
	hdTouched := func() string {
		for k, d := range a.hdcSt().drafts {
			if d.text != "" || d.quote != nil || len(d.atts) > 0 {
				return k
			}
		}
		return ""
	}
	bound := func(id string) {
		t.Helper()
		v, _ := a.palBinding(id)
		mods, key, ok := kbSParse(v)
		if !ok {
			t.Fatalf("binding %s %q", id, v)
		}
		tt.Key(mods, key)
	}
	reset := func() {
		a.draft[e.id] = ""
		delete(a.cmpRefS().toks, e.id)
		a.tk.quote = nil
	}
	choose := func(row, item string) bool {
		t.Helper()
		tt.CloseMenu()
		e.idle(100 * time.Millisecond)
		ex, ok := tt.Find("Explorer")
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
		if !apHas(tt.Menu(), item) {
			t.Logf("%q not in %q's menu: %v", item, row, tt.Menu())
			tt.CloseMenu()
			return false
		}
		if err := tt.ChooseMenuItem(item); err != nil {
			t.Fatal(err)
		}
		e.idle(400 * time.Millisecond)
		return true
	}

	// ---- Files ----
	reset()
	in := choose("package.json", "Mention in chat")
	ref := false
	for _, tk := range a.cmpRefS().toks[e.id] {
		ref = ref || strings.Contains(tk.uri, "package.json")
	}
	pr.check("Files", "Mention in chat → Alma composer reference", in && ref && hdTouched() == "",
		fmt.Sprintf("in menu %v, reference token %v, Alma draft %q, herdr draft %q", in, ref, a.draft[e.id], hdTouched()))
	reset()
	in = choose("package.json", "Add as reference")
	pr.check("Files", "Add as reference is offered (Alma scratch)", in && hdTouched() == "", fmt.Sprintf("in menu %v", in))
	e.idle(800 * time.Millisecond)
	reset()

	// ---- Preview: Quote selection → the Alma quote card ----
	if err := tt.Click("package.json"); err == nil {
		e.wait(t, "package.json", func() bool { v := &s.files.view; return v.path == "package.json" && !v.loading })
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
	q := a.tk.quote
	pr.check("Preview", "Quote selection → Alma quote card", q != nil && strings.Contains(q.content, `"name": "demo"`) && hdTouched() == "",
		fmt.Sprintf("Alma quote %v, herdr draft %q", q != nil, hdTouched()))
	reset()

	// ---- Commit: ⌘⇧G and ⌘⇧K, as before ----
	a.artSetTab(artTabCommit)
	e.wait(t, "git status", func() bool { return s.gitp.status != nil })
	bound("branchPicker")
	e.idle(400 * time.Millisecond)
	pr.check("Commit", "⌘⇧G opens the branch picker", s.tab == artTabCommit && s.gitp.branchOpen, fmt.Sprintf("tab %s, picker %v", s.tab, s.gitp.branchOpen))
	s.gitp.branchOpen = false
	e.idle(200 * time.Millisecond)
	a.toasts = nil
	bound("copyPRNumber")
	for i := 0; i < 40 && len(a.toasts) == 0; i++ {
		e.idle(100 * time.Millisecond)
	}
	pr.check("Commit", "⌘⇧K copy PR number: no PR says so", len(a.toasts) > 0 && a.toasts[0].title == i18n.T("chat.noPullRequest", "This chat has no pull request"),
		fmt.Sprintf("toasts %d", len(a.toasts)))

	// ---- Terminal: Quote in Chat → the Alma quote card ----
	a.artSetTab(artTabTerminal)
	e.wait(t, "sessions", func() bool { return !s.term.loading && s.term.threadID == s.threadID })
	n0 := len(s.term.sessions)
	if err := tt.Click("New Terminal"); err != nil {
		a.artTermCreate(s)
	}
	e.wait(t, "terminal", func() bool { return len(s.term.sessions) > n0 })
	a.artTermSendRaw(s.term.sessions[len(s.term.sessions)-1], "echo ALMAPROBE-OUT\r")
	e.idle(1500 * time.Millisecond)
	reset()
	quoted := false
	if tab, ok := tt.Find("Terminal"); ok {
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
	q = a.tk.quote
	pr.check("Terminal", "Quote in Chat → Alma quote card", quoted && q != nil && strings.Contains(q.content, "ALMAPROBE-OUT") && hdTouched() == "",
		fmt.Sprintf("in menu %v, Alma quote %v, herdr draft %q", quoted, q != nil, hdTouched()))
	reset()

	// ---- Dock chrome: fill, the floating composer, F6 ----
	a.artSetTab(artTabFiles)
	e.idle(300 * time.Millisecond)
	bound("toggleDockFill")
	e.idle(400 * time.Millisecond)
	filled := a.bpFocusActive()
	pr.check("Dock", "⌘⌥F fill", filled, fmt.Sprintf("filled %v", filled))
	if filled {
		// The floating pill opens the thread's composer (⌘L there only
		// moves the caret once it is open, as before this change).
		if err := tt.Click(i18n.T("chat.typing", "Type a message...")); err != nil {
			t.Fatal(err)
		}
		e.idle(500 * time.Millisecond)
		tt.Type("hello from the filled dock")
		e.idle(300 * time.Millisecond)
		pr.check("Dock", "filled: the pill opens the Alma composer", a.draft[e.id] == "hello from the filled dock" && hdTouched() == "",
			fmt.Sprintf("Alma draft %q, herdr draft %q", a.draft[e.id], hdTouched()))
		reset()
		a.bpS().fcExpanded = false
		bound("toggleDockFill")
		e.idle(400 * time.Millisecond)
	}
	tt.Key(0, ui.KeyF6)
	e.idle(400 * time.Millisecond)
	pr.check("Dock", "F6 cycles through the dock", a.f6.inDock, fmt.Sprintf("regions %v, in dock %v", a.ux19Regions(), a.f6.inDock))
	// On round to the chat: past the sidebar, which comes first here.
	for i := 0; i < len(a.ux19Regions()) && !a.f6.inCmp; i++ {
		tt.Key(0, ui.KeyF6)
		e.idle(400 * time.Millisecond)
	}
	tt.Type("f6")
	e.idle(300 * time.Millisecond)
	pr.check("Dock", "F6 to the chat → Alma composer", strings.HasSuffix(a.draft[e.id], "f6") && hdTouched() == "",
		fmt.Sprintf("Alma draft %q, herdr draft %q", a.draft[e.id], hdTouched()))
	reset()

	// ---- Browser: bound to the Alma thread ----
	a.artOpen(artTabPreview)
	e.idle(400 * time.Millisecond)
	k := bpWsKey(s.wsID)
	pr.check("Browser", "dock Browser counts as on screen (no auto PiP)", a.brIabPanelVisible(k), fmt.Sprintf("ws %q, tab %s", s.wsID, s.tab))
	pr.check("Browser", "PiP goes back to this Alma thread", a.c4PipThread(k) == e.id, fmt.Sprintf("thread %q, want %q", a.c4PipThread(k), e.id))
	pr.check("Browser", "agent's workspace is the dock's", a.c4FgKey() == k, fmt.Sprintf("fg %q, ws %q", a.c4FgKey(), s.wsID))
	if at := a.bpWorkspace(s.wsID).activeTab(); at != nil {
		at.url, at.title = "http://localhost:5173/alma-restore", "Restore"
	}
	saved := func() bool {
		rec, ok := c4ReadSessions()[e.id]
		return ok && len(rec.BrowserTabs) > 0 && rec.BrowserTabs[len(rec.BrowserTabs)-1].URL == "http://localhost:5173/alma-restore"
	}
	for i := 0; i < 100 && !saved(); i++ {
		e.idle(100 * time.Millisecond)
	}
	pr.check("Browser", "browser tabs saved for the Alma thread", saved(), fmt.Sprintf("record %+v", c4ReadSessions()[e.id]))
	bound("toggleArtifacts")
	e.idle(400 * time.Millisecond)
	pr.check("Dock", "⌘⌥B close", !s.open, fmt.Sprintf("open %v", s.open))
	pr.write()
}
