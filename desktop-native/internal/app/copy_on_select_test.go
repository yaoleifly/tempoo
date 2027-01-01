package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func cosSet(a *App, sel, code bool) {
	a.settingsTree = map[string]any{"general": map[string]any{"theme": "light"},
		"chat": map[string]any{"copyOnSelect": sel, "clickCodeToCopy": code}}
}

// cosAt is where s is: inline code that takes clicks is a text of its own,
// with the marks of its box's ends about it.
func cosAt(t *testing.T, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	for _, x := range tt.Texts() {
		if strings.Trim(x, "\ufffc") == s {
			r, _ := tt.Find(x)
			return r
		}
	}
	t.Fatalf("no %q in %q", s, tt.Texts())
	return ui.Rect{}
}

// cosDrag selects the first half of r.
func cosDrag(tt *ui.Tester, r ui.Rect) {
	tt.Advance(time.Second)
	tt.Press(r.X+1, r.Y+r.H/2)
	rfFrames(tt, 2)
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	rfFrames(tt, 2)
	tt.Release(r.X+r.W/2, r.Y+r.H/2)
	rfFrames(tt, 3)
}

func cosClick(tt *ui.Tester, r ui.Rect, mods ui.Modifiers) {
	tt.Advance(time.Second)
	tt.ClickAtWith(mods, r.X+r.W/2, r.Y+r.H/2)
	rfFrames(tt, 3)
}

// Chats copy what a drag selects, and a click on inline code, only with the
// settings on, and follow them as they change (X: @OipsAnthony).
func TestCopyOnSelectOwnChat(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	a, ts := tfScene(t)
	ts.data.Messages[1] = mustMsg("a1", "assistant", "", 1)
	ts.data.Messages[1].Message.Parts = []api.Part{
		rfPart(t, `{"type":"text","text":"Run `+"`npm test`"+` in the repo, then read on.\n\nSee [`+"`docs`"+`](https://example.com/guide).","state":"done"}`),
	}
	cosSet(a, true, true) // plain code is a text of its own only while it takes clicks
	tt := ui.NewTester(a.View, 1100, 820)
	rfFrames(tt, 30)
	code, docs, mine := cosAt(t, tt, "npm test"), cosAt(t, tt, "docs"), cosAt(t, tt, "Fix the flaky cache test")
	cosSet(a, false, false)
	tt.Invalidate()
	rfFrames(tt, 3)

	tt.SetClipboard("before")
	cosDrag(tt, code)
	cosClick(tt, code, 0)
	if got := tt.Clipboard(); got != "before" {
		t.Fatalf("copied %q with the settings off", got)
	}

	cosSet(a, true, true)
	tt.Invalidate()
	rfFrames(tt, 3)
	cosDrag(tt, code)
	if got := tt.Clipboard(); got == "before" || got == "" || !strings.HasPrefix("npm test", got) {
		t.Fatalf("a drag over inline code copied %q", got)
	}
	tt.SetClipboard("before")
	cosDrag(tt, mine)
	if got := tt.Clipboard(); got == "before" || got == "" || !strings.HasPrefix("Fix the flaky cache test", got) {
		t.Fatalf("a drag in the user's message copied %q", got)
	}
	cosClick(tt, code, 0)
	if got := tt.Clipboard(); got != "npm test" {
		t.Fatalf("a click on inline code copied %q", got)
	}
	if !permHas(tt, i18n.T("common.copied", "Copied")) {
		t.Error("nothing says it was copied")
	}
	permShot(t, tt, "copy-code")

	// A web link whose label is code does not say its address: it opens.
	tt.SetClipboard("before")
	cosClick(tt, docs, 0)
	if got := tt.Clipboard(); got != "before" {
		t.Fatalf("a link's label was copied: %q", got)
	}

	cosSet(a, false, false)
	tt.Invalidate()
	rfFrames(tt, 3)
	cosClick(tt, code, 0)
	cosDrag(tt, code)
	if got := tt.Clipboard(); got != "before" {
		t.Fatalf("copied %q, switched off again", got)
	}
}

// An agent's reply: an address in code opens by a click, and with the
// setting on is copied by one and opened by Cmd/Ctrl-click.
func TestClickCodeAgentChat(t *testing.T) {
	a := New()
	t.Cleanup(a.Close)
	was := openCodeURL
	t.Cleanup(func() { openCodeURL = was })
	var opened []string
	openCodeURL = func(u string) { opened = append(opened, u) }
	src := "It runs at `http://127.0.0.1:8788/` with `--watch`, see [`docs`](https://example.com/guide)."
	tt := ui.NewTester(func(c *ui.Context) {
		md := a.hdcMarkdown(a.palette(c))
		ui.Column(c).Fill().Padding(20).Selectable().Children(func() { markdown.View(c, src, &md.reply) })
	}, 800, 300)
	rfFrames(tt, 3)
	const url = "http://127.0.0.1:8788/"
	cosSet(a, false, true)
	tt.Invalidate()
	rfFrames(tt, 2)
	addr, watch, docs := cosAt(t, tt, url), cosAt(t, tt, "--watch"), cosAt(t, tt, "docs")
	cosSet(a, false, false)
	tt.Invalidate()
	rfFrames(tt, 2)
	tt.SetClipboard("before")
	cosClick(tt, addr, 0)
	cosClick(tt, watch, 0)
	if got := tt.Clipboard(); got != "before" || len(opened) != 1 {
		t.Fatalf("off: copied %q, opened %q", got, opened)
	}
	cosSet(a, false, true)
	tt.Invalidate()
	rfFrames(tt, 2)
	opened = nil
	cosClick(tt, addr, 0)
	if got := tt.Clipboard(); got != url || len(opened) != 0 {
		t.Fatalf("a click: copied %q, opened %q", got, opened)
	}
	cosClick(tt, watch, 0)
	if got := tt.Clipboard(); got != "--watch" {
		t.Fatalf("a click on plain code copied %q", got)
	}
	tt.SetClipboard("before")
	cosClick(tt, docs, 0)
	if got := tt.Clipboard(); got != "before" || !slices.Equal(opened, []string{"https://example.com/guide"}) {
		t.Fatalf("a link's label: copied %q, opened %q", got, opened)
	}
	opened = nil
	cosClick(tt, addr, ui.Cmd)
	if got := tt.Clipboard(); got != "before" || !slices.Equal(opened, []string{url}) {
		t.Fatalf("Cmd-click: copied %q, opened %q", got, opened)
	}
}

// Both terminals take what a drag or a double click selects.
func TestCopyOnSelectTerminals(t *testing.T) {
	a := New()
	t.Cleanup(a.Close)
	at := func(k ui.InputKind, x, y float32, clicks int) ui.InputEvent {
		return ui.InputEvent{Kind: k, X: x, Y: y, Clicks: clicks}
	}
	for _, on := range []bool{false, true} {
		cosSet(a, on, false)

		st, ss := &artTermState{}, &artTermSession{vt: newVT(40, 5), mouseBtn: -1}
		ss.vt.Write([]byte("hello world"))
		m := &artTermMetrics{cw: 8, ch: 16}
		drag := func(x0, x1 float32) {
			a.artTermPointer(st, ss, m, at(ui.InputPointerDown, x0, 8, 1))
			a.artTermPointer(st, ss, m, at(ui.InputPointerMove, x1, 8, 0))
			if st.copyReq {
				t.Fatalf("on=%v: copied before the button was let go", on)
			}
			a.artTermPointer(st, ss, m, at(ui.InputPointerUp, x1, 8, 0))
		}
		drag(0, 40)
		if ss.selText() != "hello" || st.copyReq != on {
			t.Fatalf("on=%v: a drag selected %q, copies %v", on, ss.selText(), st.copyReq)
		}
		st.copyReq = false
		drag(80, 80)
		if st.copyReq {
			t.Fatalf("on=%v: a click copies", on)
		}
		a.artTermPointer(st, ss, m, at(ui.InputPointerDown, 60, 8, 2))
		if ss.selText() != "world" || st.copyReq != on {
			t.Fatalf("on=%v: a double click selected %q, copies %v", on, ss.selText(), st.copyReq)
		}

		// An agent's screen in Herdr keeps what was selected, so a second
		// look shows what is on the clipboard.
		row := &hdtRow{text: []rune("hello world")}
		for i := range len(row.text) + 1 {
			row.xs = append(row.xs, float32(i*8))
		}
		hd := &hdtScreenState{rows: []*hdtRow{row}, metrics: hdtMetrics{lh: 16}, top: hdtPadTop}
		y := float32(hdtPadTop + 8)
		hdDrag := func(from, to int) {
			x0, x1 := float32(hdtPadX+from*8), float32(hdtPadX+to*8)
			a.hdtScreenInput(hd, &hdtPane{}, at(ui.InputPointerDown, x0, y, 1))
			a.hdtScreenInput(hd, &hdtPane{}, at(ui.InputPointerMove, x1, y, 0))
			a.hdtScreenInput(hd, &hdtPane{}, at(ui.InputPointerUp, x1, y, 0))
		}
		hdDrag(0, 5)
		if hd.selText() != "hello" || hd.copyReq != on || hd.copyClear {
			t.Fatalf("on=%v: Herdr's screen selected %q, copies %v, clears %v", on, hd.selText(), hd.copyReq, hd.copyClear)
		}
		hd.copyReq = false
		hdDrag(3, 3)
		if hd.copyReq || !hd.focusReq {
			t.Fatalf("on=%v: a click on Herdr's screen copies %v, types %v", on, hd.copyReq, hd.focusReq)
		}
	}
}

func TestCopyOnSelectSettings(t *testing.T) {
	sh := newSettingsHarness(t, "chat", 3200)
	sh.frames(20)
	for i, row := range [][2]string{{"Copy text as you select it", "copyOnSelect"}, {"Click inline code to copy it", "clickCodeToCopy"}} {
		sh.clickSwitch(t, row[0])
		sh.waitPut(t, i+1)
		sh.mu.Lock()
		chat, _ := sh.puts[len(sh.puts)-1]["chat"].(map[string]any)
		sh.mu.Unlock()
		if chat[row[1]] != true {
			t.Fatalf("%s: chat is %v", row[0], chat)
		}
	}
	permShot(t, sh.tt, "copy-settings")
}
