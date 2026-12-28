package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// Ctrl+Tab and Ctrl+Shift+Tab leave the terminal for the thread switcher;
// plain Tab and Shift+Tab still reach the shell.
func TestTermCtrlTabSwitchesThreads(t *testing.T) {
	vt := newVT(80, 24)
	for _, tc := range []struct {
		mods ui.Modifiers
		want string
	}{
		{0, "\t"},
		{ui.Shift, "\x1b[Z"},
		{ui.Ctrl, ""},
		{ui.Ctrl | ui.Shift, ""},
	} {
		seq, _ := artTermKey(vt, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyTab, Mods: tc.mods})
		if seq != tc.want {
			t.Errorf("Tab mods %v = %q, want %q", tc.mods, seq, tc.want)
		}
	}
}

func TestOpenExternalWebOnlyWeb(t *testing.T) {
	for u, want := range map[string]bool{
		"https://example.com/login": true,
		"http://localhost:8080/cb":  true,
		"file:///etc/passwd":        false,
		"vscode://open?x=1":         false,
		"javascript:alert(1)":       false,
		"https:/nohost":             false,
		"":                          false,
	} {
		if got := webURL(u); got != want {
			t.Errorf("webURL(%q) = %v, want %v", u, got, want)
		}
	}
}

// Several images of one message open in the lightbox together, on the
// one clicked.
func TestImageSetOfMessage(t *testing.T) {
	m := &api.Message{ID: "m1"}
	m.Message.Parts = []api.Part{
		{Type: "text", Text: "hi"},
		{Type: "file", MediaType: "image/png", URL: "https://x/a.png"},
		{Type: "file", MediaType: "image/png", URL: "https://x/b.png"},
	}
	a := &App{}
	set := a.msgFileImgSet(nil, m, 2)
	if len(set.imgs) != 2 || set.idx != 1 || set.imgs[1].URL != "https://x/b.png" {
		t.Fatalf("set = %+v", set)
	}
	m.Message.Parts = m.Message.Parts[:2]
	if set := a.msgFileImgSet(nil, m, 1); set.imgs != nil {
		t.Fatalf("a lone image has a set: %+v", set)
	}
	if set := msgImgSetOf([]string{"a", "b", "c"}, 2, "t"); len(set.imgs) != 3 || set.idx != 2 {
		t.Fatalf("msgImgSetOf = %+v", set)
	}
}

func TestArtAbsPathSeparator(t *testing.T) {
	for _, tc := range [][3]string{
		{`C:\work\app`, "src/main.go", `C:\work\app\src\main.go`},
		{`C:\work\app\`, "a.txt", `C:\work\app\a.txt`},
		{"/Users/me/app/", "src/main.go", "/Users/me/app/src/main.go"},
		{"/home/me/app", "x", "/home/me/app/x"},
	} {
		if got := artAbsPath(tc[0], tc[1]); got != tc[2] {
			t.Errorf("artAbsPath(%q, %q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

// A title that arrives while the rename input is open survives an
// untouched Enter; an edit still wins.
func TestRenameKeepsArrivedTitle(t *testing.T) {
	a, _ := liveApp()
	tt := ui.NewTester(a.View, 1200, 800)
	a.renaming, a.renameText = "t1", "Hello"
	tt.Frame()
	if a.sb.renameFor != "t1" {
		t.Fatalf("rename input not shown: renameFor=%q", a.sb.renameFor)
	}
	a.threads[0].Title = "Generated title"
	a.sbCommitRename("t1", "Generated title")
	if got := a.threads[0].Title; got != "Generated title" {
		t.Fatalf("untouched rename wrote %q over the new title", got)
	}
	a.renaming, a.renameText = "t1", "Generated title"
	tt.Frame()
	a.renameText = "Mine"
	a.sbCommitRename("t1", "Generated title")
	if got := a.threads[0].Title; got != "Mine" {
		t.Fatalf("edited rename = %q, want Mine", got)
	}
}

// A send that fails puts its words back into an empty composer and
// leaves no bubble behind.
func TestFailedSendKeepsText(t *testing.T) {
	a, _ := liveApp()
	a.defaultModel = "p:m"
	id := a.current
	tt := ui.NewTester(a.View, 1100, 760)
	a.socket = &api.Socket{} // not connected: the write fails
	tt.Frame()
	a.cmpSend(id, "generate_response", "please keep me", nil, nil)
	for range 200 {
		tt.Frame()
		if failedSendToast(a) {
			break
		}
	}
	if !failedSendToast(a) {
		t.Fatal("no toast")
	}
	if got := a.draft[id]; got != "please keep me" {
		t.Fatalf("draft = %q, want the failed message back", got)
	}
	for _, m := range a.state(id).data.Messages {
		if m.Metadata.OptimisticID != "" {
			t.Fatalf("ghost bubble %s left", m.ID)
		}
	}
	// Something new in the composer is not overwritten.
	a.toasts = nil
	a.draft[id] = "new words"
	a.cmpSend(id, "generate_response", "second", nil, nil)
	for range 200 {
		tt.Frame()
		if failedSendToast(a) {
			break
		}
	}
	if got := a.draft[id]; got != "new words" {
		t.Fatalf("draft = %q, want the new words kept", got)
	}
}

// The mouse's back button over the side panel leaves the chat's history
// alone; over the chat it goes back.
func TestSideButtonOverPanelKeepsChat(t *testing.T) {
	a, _ := liveApp()
	tt := ui.NewTester(a.View, 1400, 800)
	a.artSetOpen(true)
	tt.Advance(600 * time.Millisecond)
	a.navBack = []string{"gone-route"}
	tt.Move(1350, 400)
	tt.Frame()
	if !a.artS().hovered {
		t.Fatal("panel not hovered at x=1350")
	}
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if len(a.navBack) != 1 {
		t.Fatalf("back over the panel moved the chat's history: %v", a.navBack)
	}
	tt.Move(300, 400)
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if len(a.navBack) != 0 {
		t.Fatalf("back over the chat did nothing: %v", a.navBack)
	}
}

// Changes keeps each thread's opened files and scroll, Files each
// workspace's open folders, across a switch away and back.
func TestPanelTabsRememberState(t *testing.T) {
	a, _ := liveApp()
	s := a.artS()
	st := &s.diff
	s.threadID = "t1"
	st.bind(a, s)
	st.expanded["edit-a.go-1"] = true
	st.sc.Y = 120
	s.threadID = "t2"
	st.bind(a, s)
	if len(st.expanded) != 0 || st.restoreY != 0 {
		t.Fatalf("t2 inherited t1's state: %v %v", st.expanded, st.restoreY)
	}
	s.threadID = "t1"
	st.bind(a, s)
	if !st.expanded["edit-a.go-1"] || st.restoreY != 120 {
		t.Fatalf("t1 came back with %v, y %v", st.expanded, st.restoreY)
	}

	fs := &s.files
	s.wsPath = "/a"
	fs.bind(a, s)
	fs.expanded["src"] = true
	fs.leave(a, s)
	s.wsPath = "/b"
	fs.bind(a, s)
	if len(fs.expanded) != 0 {
		t.Fatalf("/b inherited /a's folders: %v", fs.expanded)
	}
	fs.leave(a, s)
	s.wsPath = "/a"
	fs.bind(a, s)
	if !fs.expanded["src"] {
		t.Fatalf("/a came back with %v", fs.expanded)
	}
}

// failedSendToast: the send's own "Couldn't send" toast is up, not just any
// toast (a loaded machine can show another one first, before the write has
// failed and the words are back).
func failedSendToast(a *App) bool {
	for _, t := range a.toasts {
		if strings.HasPrefix(t.title, "Couldn't send") {
			return true
		}
	}
	return false
}
