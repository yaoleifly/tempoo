package app

import (
	"bytes"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	expandTip   = "Expand the message box"
	collapseTip = "Collapse the message box (Esc)"
	alField     = "Type a message..."
)

func expandShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var b bytes.Buffer
		if err := png.Encode(&b, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func expandSettle(tt *ui.Tester) {
	tt.Frame()
	for range 12 {
		tt.Advance(30 * time.Millisecond)
		tt.Frame()
	}
}

// expandOpen opens the box of the field named label with its button, which
// shows once the pointer is there.
func expandOpen(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no field %q: %q", label, tt.Texts())
	}
	tt.Move(r.X+60, r.Y+15)
	expandSettle(tt)
	if err := tt.Click(expandTip); err != nil {
		t.Fatal(err)
	}
	expandSettle(tt)
}

func expandSent(a *App) bool {
	for _, it := range a.toasts {
		if it.title == "Not connected to the Alma server yet" {
			return true
		}
	}
	return false
}

// expandApp is the app on a chat with a few messages, with text typed.
func expandApp(t *testing.T, w, h int, text string) (*App, *ui.Tester) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a, _ := liveApp()
	a.defaultModel = "p:m"
	tt := ui.NewTester(a.View, w, h)
	tt.Frame()
	tt.Frame()
	if text != "" {
		tt.Type(text)
	}
	expandSettle(tt)
	return a, tt
}

func fieldH(t *testing.T, tt *ui.Tester, label string) float32 {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no field %q", label)
	}
	return r.H
}

func expandThemes(a *App, name string) {
	general := map[string]any{"theme": "light"}
	tree := map[string]any{"general": general}
	if themeIsDark(name) {
		general["theme"], a.themeSetting = "dark", "dark"
	}
	if palRetroThemes[name] {
		tree["themeConfig"] = map[string]any{"lightTheme": name, "darkTheme": name}
	}
	a.settingsTree = tree
}

func themeIsDark(name string) bool { return name == "dark" || name == "longhorn-dark" }

// TestComposerExpandKeys: opened, Enter breaks the line and ⌘Enter sends;
// Esc and the button close the box again, and then Enter sends as ever. A
// send key the user chose stays the send key.
func TestComposerExpandKeys(t *testing.T) {
	for _, setting := range []string{"", "Enter", "Shift+Enter", kbSFormat(ui.Cmd, ui.KeyEnter), "Alt+Enter"} {
		a, tt := expandApp(t, 1200, 800, "hello")
		if setting != "" {
			a.settingsTree = map[string]any{"keybindings": map[string]any{"sendMessage": setting}}
		}
		expandOpen(t, tt, alField)
		if !a.cmpExpanded("t1") {
			t.Fatalf("%q: the button didn't open the box", setting)
		}
		tt.Key(0, ui.KeyEnter)
		tt.Type("world")
		tt.Frame()
		if got := a.draft["t1"]; got != "hello\nworld" || expandSent(a) {
			t.Errorf("%q: after Enter the draft is %q, sent %v", setting, got, expandSent(a))
		}
		mods := map[string]ui.Modifiers{"Shift+Enter": ui.Shift, "Alt+Enter": ui.Alt}[setting]
		if mods == 0 {
			mods = ui.Cmd
		}
		tt.Key(mods, ui.KeyEnter)
		tt.Frame()
		if !expandSent(a) {
			t.Errorf("%q: the send key didn't send (draft %q)", setting, a.draft["t1"])
		}
	}
}

// TestComposerExpandLists: a list goes on by Enter alone.
func TestComposerExpandLists(t *testing.T) {
	a, tt := expandApp(t, 1200, 800, "- one")
	expandOpen(t, tt, alField)
	tt.Key(0, ui.KeyEnter)
	tt.Type("two")
	tt.Frame()
	if got := a.draft["t1"]; got != "- one\n- two" {
		t.Errorf("draft %q", got)
	}
}

// TestComposerExpandEsc: Esc closes the box and leaves the turn running;
// the next one stops it. Closed, Enter sends.
func TestComposerExpandEsc(t *testing.T) {
	a, tt := expandApp(t, 1200, 800, "hello")
	rest := fieldH(t, tt, alField)
	expandOpen(t, tt, alField)
	open := fieldH(t, tt, alField)
	if open < 3*rest || open > 700 {
		t.Errorf("opened, the field is %.1f high, from %.1f", open, rest)
	}
	if _, ok := tt.Find(collapseTip); !ok {
		t.Errorf("no way back: %q", tt.Texts())
	}
	a.generating["t1"] = true
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	expandSettle(tt)
	if a.cmpExpanded("t1") {
		t.Error("Esc left the box open")
	}
	if !a.generating["t1"] || a.ux1Stopping("t1") {
		t.Error("the Esc that closed the box stopped the turn too")
	}
	if got := fieldH(t, tt, alField); got != rest {
		t.Errorf("closed, the field is %.1f high, was %.1f", got, rest)
	}
	delete(a.generating, "t1")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !expandSent(a) {
		t.Errorf("closed, Enter didn't send (draft %q)", a.draft["t1"])
	}
}

// TestComposerExpandPerChat: one chat's box opens, the other's stays.
func TestComposerExpandPerChat(t *testing.T) {
	a := New()
	defer a.Close()
	a.cmpSetExpanded("t1", true)
	a.cmpSetExpanded("t2", true)
	a.cmpSetExpanded("t1", false)
	if a.cmpExpanded("t1") || !a.cmpExpanded("t2") {
		t.Error("the boxes of two chats open and close as one")
	}
}

// TestComposerExpandFits: in any window the opened box leaves the
// conversation some room and its own bottom row on screen; the chat's room
// doesn't shake from frame to frame.
func TestComposerExpandFits(t *testing.T) {
	long := strings.Repeat("A line of a long prompt that goes on.\n", 60)
	for _, sz := range [][2]int{{1200, 800}, {900, 480}, {1200, 340}, {1600, 1400}} {
		for _, text := range []string{"", "hello", long} {
			for _, home := range []bool{false, true} {
				a, tt := expandApp(t, sz[0], sz[1], "")
				key, label := "t1", alField
				if home {
					a.current, key, label = "", "", "Type something. Anything."
				}
				a.draft[key] = text
				expandSettle(tt)
				before := fieldH(t, tt, label)
				a.cmpSetExpanded(key, true)
				expandSettle(tt)
				r, _ := tt.Find(label)
				// The hero of a new chat already runs out of so low a window.
				if fits := !home || sz[1] > 400; fits && (r.Y < 0 || r.Y+r.H+30 > float32(sz[1])) || r.H < before {
					t.Errorf("%v home=%v len=%d: the opened field is at %+v, was %.1f high", sz, home, len(text), r, before)
				}
				for range 4 {
					tt.Advance(20 * time.Millisecond)
					tt.Frame()
					if r2, _ := tt.Find(label); r2 != r {
						t.Errorf("%v home=%v len=%d: the field moves on by itself: %+v, then %+v", sz, home, len(text), r, r2)
					}
				}
				a.cmpSetExpanded(key, false)
				expandSettle(tt)
				if got := fieldH(t, tt, label); got != before {
					t.Errorf("%v home=%v len=%d: closed again, the field is %.1f high, was %.1f", sz, home, len(text), got, before)
				}
			}
		}
	}
}

// TestComposerExpandCaret: closing round a long text keeps the caret's line
// in the box.
func TestComposerExpandCaret(t *testing.T) {
	a, tt := expandApp(t, 1200, 800, strings.Repeat("line\n", 30)+"end")
	a.cmpSetExpanded("t1", true)
	expandSettle(tt)
	a.cmpSetExpanded("t1", false)
	expandSettle(tt)
	r, _ := tt.Find(alField)
	at, ok := tt.TextCaret()
	if !ok || at.Y < r.Y || at.Y+at.H > r.Y+r.H+1 {
		t.Errorf("the caret is at %+v (%v), the field at %+v", at, ok, r)
	}
}

// TestComposerExpandButtonShows: the button is there under the pointer, for
// a longer text and in the opened box, and nowhere else.
func TestComposerExpandButtonShows(t *testing.T) {
	a, tt := expandApp(t, 1200, 800, "hello")
	r, _ := tt.Find(alField)
	tt.Move(r.X+60, 200)
	expandSettle(tt)
	if _, ok := tt.Find(expandTip); ok {
		t.Error("the button shows with the pointer elsewhere")
	}
	tt.Move(r.X+60, r.Y+10)
	expandSettle(tt)
	b, ok := tt.Find(expandTip)
	if !ok {
		t.Fatal("no button under the pointer")
	}
	if b.X < r.X+r.W-cmpExpandPad || b.X+b.W > r.X+r.W || b.Y < r.Y || b.Y+b.H > r.Y+r.H {
		t.Errorf("the button is at %+v, the field at %+v", b, r)
	}
	tt.Move(r.X+60, 200)
	a.draft["t1"] = "1\n2\n3\n4"
	expandSettle(tt)
	if _, ok := tt.Find(expandTip); !ok {
		t.Error("no button for a four-line text")
	}
}

// hdcExpandRig is a herdr agent's chat composer under a conversation.
func hdcExpandRig(t *testing.T, p *theme.Palette, status string, w, h int) (*App, *hdcDraft, *ui.Tester) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a := New()
	t.Cleanup(a.Close)
	pane := herdr.ChatPane{ID: "p1", Agent: "claude", Cwd: "/w", AgentStatus: status}
	s := &hdcState{panes: map[string]*hdcPaneSt{}, drafts: map[string]*hdcDraft{}}
	ps := &hdcPaneSt{key: "local:p1", sel: &hdcSel{HostID: "local", Backend: herdr.NewChatBackend("local", "http://127.0.0.1:1"), Pane: pane}}
	d := s.draft(ps.key)
	d.focus = true
	tt := ui.NewTester(func(c *ui.Context) {
		a.shortcuts(c) // the window's, whose Esc comes before the text area's
		ui.Column(c).Width(float32(w)).Height(float32(h)).Padding(16).Background(p.Background).Children(func() {
			wrap := ui.Box(c.Key("hdc-scroll-wrap")).Grow(1).MinHeight(0).FillWidth()
			a.cmpNoteFree(wrap)
			a.hdcComposer(c, p, s, ps, herdr.ChatState{})
		})
	}, w, h)
	tt.Frame()
	tt.Frame()
	return a, d, tt
}

// TestHdcComposerExpand: a herdr agent's composer opens the same way: Enter
// breaks the line, ⌘Enter sends without stopping the turn, Esc closes.
func TestHdcComposerExpand(t *testing.T) {
	a, d, tt := hdcExpandRig(t, theme.Light(), "working", 760, 700)
	key := cmpExpandHdc("local:p1")
	label := "Message " + herdr.ChatPane{Agent: "claude"}.AgentName()
	rest := fieldH(t, tt, label)
	tt.Type("- one")
	expandOpen(t, tt, label)
	if got := fieldH(t, tt, label); got < 4*rest {
		t.Errorf("opened, the field is %.1f high, from %.1f", got, rest)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Type("two")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("three")
	tt.Frame()
	if d.text != "- one\n- two\n- three" || d.sending {
		t.Errorf("draft %q, sending %v", d.text, d.sending)
	}
	tt.Key(0, ui.KeyEscape)
	expandSettle(tt)
	if a.cmpExpanded(key) {
		t.Error("Esc left the box open")
	}
	saved := d.text
	d.edit, d.editSaved, d.text = "m1", saved, "the sent message" // Edit on a sent message: the next Esc leaves it
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if d.edit != "" || d.text != saved {
		t.Errorf("Esc doesn't leave the edit: %q, draft %q", d.edit, d.text)
	}
	tt.Frame()
	a.cmpSetExpanded(key, true)
	expandSettle(tt)
	tt.Key(ui.Cmd, ui.KeyEnter)
	if d.interrupt {
		t.Error("⌘Enter in the opened box stops the agent's turn")
	}
	if a.cmpExpanded(key) {
		t.Errorf("sent, the box stays open (draft %q)", d.text)
	}
}

// lazyExpandRig is the page of a herdr conversation not begun yet, whose
// first message starts the agent.
func lazyExpandRig(t *testing.T, p *theme.Palette, w, h int) (*App, *hdsCreating, *ui.Tester) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a := New()
	t.Cleanup(a.Close)
	store := herdr.NewStore(&herdr.Backend{HostID: "local", Base: "http://127.0.0.1:1", HTTP: http.DefaultClient})
	cr := &hdsCreating{id: "creating:test", host: "local", agent: "claude", cwd: "/w", lazy: true, store: store}
	tt := ui.NewTester(func(c *ui.Context) {
		a.shortcuts(c)
		ui.Column(c).Width(float32(w)).Height(float32(h)).Background(p.Background).Children(func() {
			a.hdsLazyPage(c, p, hdsSel{Store: store}, cr)
		})
	}, w, h)
	tt.Frame()
	tt.Frame()
	return a, cr, tt
}

// TestHdsLazyComposerExpand: so does the box a new agent conversation's
// first message is written in.
func TestHdsLazyComposerExpand(t *testing.T) {
	a, cr, tt := lazyExpandRig(t, theme.Light(), 760, 700)
	key := cmpExpandHdc("local:creating:test")
	label := "Message " + herdr.ChatPane{Agent: "claude"}.AgentName()
	rest := fieldH(t, tt, label)
	tt.Type("1. one")
	expandOpen(t, tt, label)
	if got := fieldH(t, tt, label); got < 4*rest || got > 620 {
		t.Errorf("opened, the field is %.1f high, from %.1f", got, rest)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Type("two")
	tt.Frame()
	if d := cr.draft; d.text != "1. one\n2. two" || cr.busy {
		t.Errorf("draft %q, starting %v", d.text, cr.busy)
	}
	tt.Key(0, ui.KeyEscape)
	expandSettle(tt)
	if a.cmpExpanded(key) {
		t.Error("Esc left the box open")
	}
	a.cmpSetExpanded(key, true)
	expandSettle(tt)
	tt.Key(ui.Cmd, ui.KeyEnter)
	if cr.pending != "1. one\n2. two" || a.cmpExpanded(key) {
		t.Errorf("⌘Enter: sent %q, open %v", cr.pending, a.cmpExpanded(key))
	}
}

// TestComposerExpandShots saves the opened and closed boxes to ALMA_SHOTS.
func TestComposerExpandShots(t *testing.T) {
	if os.Getenv("ALMA_SHOTS") == "" {
		t.Skip("ALMA_SHOTS not set")
	}
	text := "Please rework the settings page:\n\n1. Group the switches by what they change\n2. Fold what is seldom used under Advanced\n3. Keep the search at the top\n\nThe page should read as simple at a glance. Don't touch the shortcuts, and leave the old keys readable for people who come from an earlier version."
	for _, dark := range []bool{false, true} {
		p, n := theme.Light(), "light"
		if dark {
			p, n = theme.Dark(), "dark"
		}
		a, d, tt := hdcExpandRig(t, p, "idle", 760, 700)
		tt.SetScale(2)
		d.text = text
		expandSettle(tt)
		expandShot(t, tt, "expand-hdc-"+n+"-0long")
		a.cmpSetExpanded(cmpExpandHdc("local:p1"), true)
		expandSettle(tt)
		expandShot(t, tt, "expand-hdc-"+n+"-1open")
		b, cr, tt := lazyExpandRig(t, p, 760, 700)
		tt.SetScale(2)
		expandSettle(tt)
		cr.draft.text = text
		expandSettle(tt)
		expandShot(t, tt, "expand-lazy-"+n+"-0long")
		b.cmpSetExpanded(cmpExpandHdc("local:creating:test"), true)
		expandSettle(tt)
		expandShot(t, tt, "expand-lazy-"+n+"-1open")
	}
	for _, th := range []string{"light", "dark", "win98", "winxp", "longhorn"} {
		a, tt := expandApp(t, 1240, 820, "")
		expandThemes(a, th)
		tt.SetDark(th == "dark")
		tt.SetScale(2)
		ts := a.state("t1")
		ts.data.Messages = []api.Message{mustMsg("u1", "user", "How is the settings page built?", 0), mustMsg("a1", "assistant", "Each section is a list of rows. A row has a label on the left and its control on the right; the search filters the rows by label.\n\nThe Advanced part of a section folds.", 1)}
		a.draft["t1"] = "Hello"
		expandSettle(tt)
		r, _ := tt.Find(alField)
		tt.Move(r.X+80, r.Y+12)
		expandSettle(tt)
		expandShot(t, tt, "expand-"+th+"-0rest")
		a.draft["t1"] = text
		expandSettle(tt)
		expandShot(t, tt, "expand-"+th+"-1long")
		_ = tt.Click(expandTip)
		tt.Frame()
		for i := range 3 {
			tt.Advance(40 * time.Millisecond)
			tt.Frame()
			if th == "light" {
				expandShot(t, tt, "expand-light-2move"+string(rune('a'+i)))
			}
		}
		expandSettle(tt)
		expandShot(t, tt, "expand-"+th+"-3open")
		a.current = ""
		a.draft[""] = text
		expandSettle(tt)
		a.cmpSetExpanded("", true)
		expandSettle(tt)
		expandShot(t, tt, "expand-"+th+"-4home")
	}
}
