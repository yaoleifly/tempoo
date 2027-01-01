//go:build e2e

package app

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// fb1Find is the box of the first text of the frame that starts with s,
// the objects (U+FFFC) of inline code's padding and math aside.
func fb1Find(tt *ui.Tester, s string) (ui.Rect, bool) {
	for _, x := range tt.Texts() {
		if strings.HasPrefix(strings.ReplaceAll(x, "\uFFFC", ""), s) {
			return tt.Find(x)
		}
	}
	return ui.Rect{}, false
}

// fb1MdUser and fb1MdReply are the thread fb1-out/md/md-ref.mjs seeds on
// the Electron side too.
const (
	fb1MdUser  = "Run `npm test` before you push."
	fb1MdReply = "Above the rule, with `inline code` in it.\n\n---\n\nBelow the rule.\n\n- First item\n- Second item"
)

func fb1MdSeed(scheme string) map[string]any {
	id := "fb1-md-" + scheme
	u, r := id+"-u", id+"-a"
	return map[string]any{
		"id": id, "title": "Md rules", "model": "fake:fake-1",
		"metadata":  map[string]any{"activePath": []string{u, r}},
		"createdAt": "2026-11-06T11:00:00.000Z", "updatedAt": "2026-11-06T11:00:20.000Z",
		"messages": []any{
			map[string]any{"id": u, "role": "user", "parts": []any{map[string]any{"type": "text", "text": fb1MdUser}}, "_parentId": nil, "_depth": 0, "_createdAt": "2026-11-06T11:00:00.000Z"},
			map[string]any{"id": r, "role": "assistant", "parts": []any{map[string]any{"type": "step-start"}, map[string]any{"type": "text", "text": fb1MdReply, "state": "done"}}, "_parentId": u, "_depth": 1, "_metadata": map[string]any{"model": "fake:fake-1"}, "_createdAt": "2026-11-06T11:00:02.000Z"},
		},
	}
}

// TestE2EFb1Md: the chat's rules stand clear of the text by
// msgProseRuleGap above and below, and the user bubble's code its rounded bg-muted px-1.5 py-0.5
// box, in both schemes.
func TestE2EFb1Md(t *testing.T) {
	seed, _ := json.Marshal(map[string]any{"threads": []any{fb1MdSeed("light"), fb1MdSeed("dark")}})
	a, p, tt, _ := msgE2EStart(t, string(seed))
	defer a.Close()
	for _, scheme := range []string{"light", "dark"} {
		a.themeSetting = scheme
		tt.SetDark(scheme == "dark")
		id := "fb1-md-" + scheme
		a.msgUI = msgUIState{}
		a.openThread(id)
		p.until(t, id, 10*time.Second, tt, func() bool {
			ts := a.states[id]
			return ts != nil && ts.data != nil && len(ts.data.Messages) == 2
		})
		tt.Move(640, 20)
		tt.Advance(700 * time.Millisecond)
		above, ok1 := fb1Find(tt, "Above the rule, with")
		below, ok2 := fb1Find(tt, "Below the rule.")
		if !ok1 || !ok2 {
			t.Fatalf("%s: paragraphs not found: %v %v", scheme, ok1, ok2)
		}
		// The paragraph's 23px line, 22px, the 1px rule, 22px.
		if d := below.Y - above.Y; math.Abs(float64(d-68)) > 1 {
			t.Errorf("%s: paragraph to paragraph across the rule %.2f, want 68", scheme, d)
		}
		shot(t, tt, "fb1-md-"+scheme)
	}
}

// TestE2EFb1LzFold: the Live Coding editor draws CodeMirror's snippet
// fields (the typed name and params tinted, the body's empty field a
// dotted bar) and folds inline, `function f(params) {…}` with the
// closing line hidden; fb1-out/lz/lz-ref.mjs shoots the same.
func TestE2EFb1LzFold(t *testing.T) {
	a := New()
	defer a.Close()
	tt := ui.NewTester(a.GwlView, 900, 700)
	tt.SetScale(2)
	s := a.gwlS()
	s.ensureEditor()
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		settle := func() { tt.Frame(); tt.Advance(600 * time.Millisecond) }
		s.playing, s.ready, s.loading, s.err, s.help = false, true, false, "", false
		s.setCode("")
		tt.ClickAt(450, 30.25+52+12+11)
		tt.Frame()
		if !s.ed.Focused() {
			s.focusAt = tt.Now()
			settle()
		}
		s.ed.Select(0, 0)
		tt.Type("fun")
		settle()
		tt.Key(0, ui.KeyEnter)
		settle()
		tt.Type("f")
		tt.Frame()
		tt.Key(0, ui.KeyTab)
		tt.Move(890, 690)
		settle()
		if got := s.ed.SelectedText(); got != "params" {
			t.Fatalf("%s: Tab selects %q, want params", scheme, got)
		}
		shot(t, tt, "fb1-lz-"+scheme+"-snippet")
		if s.ed.LineTop(3) <= s.ed.LineTop(2) {
			t.Errorf("%s: unfolded, the closing line takes no room", scheme)
		}
		s.ed.Select(17, 17)
		s.ed.Fold(0)
		settle()
		// The fold hides the body and the closing line: one line shows.
		if h, l := s.ed.LineTop(3), s.ed.LineTop(1); h != l {
			t.Errorf("%s: folded, the lines take %.1f, want one line's %.1f", scheme, h, l)
		}
		shot(t, tt, "fb1-lz-"+scheme+"-folded")
		s.ed.Unfold(0)
		settle()
		if s.ed.LineTop(3) <= s.ed.LineTop(2) {
			t.Errorf("%s: unfolded again, the closing line is still hidden", scheme)
		}
	}
}

// TestE2EFb1Annotate{Light,Dark}: the image viewer's Annotate on a herdr chat's image
// is LightboxWindow's annotate mode, as origin's: the button reads
// herdr.annotate.action, the bar keeps chat.imageAnnotate's hint and ⌘↵
// (a plain Enter in the note doesn't apply), the apply reads
// herdr.annotate.add, and the marked image and annotationDraft's words go
// to the chat's composer (annotateForHerdr → attachAnnotated).
func TestE2EFb1AnnotateLight(t *testing.T) { testE2EFb1Annotate(t, false) }
func TestE2EFb1AnnotateDark(t *testing.T)  { testE2EFb1Annotate(t, true) }

func testE2EFb1Annotate(t *testing.T, dark bool) {
	{
		scheme := map[bool]string{false: "light", true: "dark"}[dark]
		e, lt, _ := hdc2E2ESetup(t, dark)
		tt := e.tt
		e.until(t, "idle transcript", func() bool { return tt.HasText("Run the tests") })
		st := e.a.hdcSt()
		ps := st.panes["local:p2"]
		if ps == nil || ps.sel == nil {
			t.Fatal("no pane state for local:p2")
		}
		d := st.draft("local:p2")
		d.text = "Look"
		u := hdcImageURL(ps.sel.Backend, "/tmp/fb1-shot.png")
		e.a.hdcOpenImages(ps, u, false)
		frame := func() { lt.Frame() }
		e.p.until(t, scheme+": viewer", 20*time.Second, lt, func() bool { return lt.HasText("Annotate") })
		e.idle(600 * time.Millisecond)
		frame()
		if lt.HasText("Annotate & Edit") {
			t.Fatalf("%s: the herdr image's button reads the thread's words", scheme)
		}
		if err := lt.Click("Annotate"); err != nil {
			t.Fatal(err)
		}
		hintText := "Draw the spots to change — a note box appears at each; write what to change."
		e.p.until(t, scheme+": annotate mode", 20*time.Second, lt, func() bool { return lt.HasText(hintText) })
		frame()
		if lt.HasText("Draw on the image where you mean, then say what each spot is about") {
			t.Errorf("%s: the lightbox shows AnnotateDialog's hint", scheme)
		}
		lb := &e.a.gw().lb
		hint, _ := lt.Find(hintText)
		cx, cy := hint.X+hint.W/2, hint.Y-120
		lt.Press(cx-60, cy-40)
		for i := 1; i <= 6; i++ {
			lt.Move(cx-60+float32(i)*20, cy-40+float32(i)*10)
			lt.Advance(16 * time.Millisecond)
		}
		lt.Release(cx+60, cy+20)
		lt.Advance(300 * time.Millisecond)
		an := lb.anno
		if an == nil || len(an.regions) != 1 {
			t.Fatalf("%s: regions: %+v", scheme, an)
		}
		an.regions[0].label = "this button"
		// The note: px-4 py-3 in the 700-high window's bottom bar.
		lt.ClickAt(300, 700-9.75-16.25)
		lt.Advance(100 * time.Millisecond)
		lt.Type("Keep the colors")
		lt.Advance(100 * time.Millisecond)
		if an.note != "Keep the colors" {
			t.Fatalf("%s: note %q", scheme, an.note)
		}
		lt.Advance(400 * time.Millisecond)
		frame()
		if !lt.HasText("Add to message (1)") || lt.HasText("Apply edit (1)") {
			t.Errorf("%s: apply button: %v", scheme, lt.Texts())
		}
		shot(t, lt, "fb1-anno-"+scheme)
		lt.Key(0, ui.KeyEnter)
		e.idle(300 * time.Millisecond)
		if an.applying || !lb.annotate {
			t.Fatalf("%s: a plain Enter applied the marks", scheme)
		}
		oldN := len(d.atts)
		lt.Key(ui.Cmd, ui.KeyEnter)
		e.until(t, scheme+": applied", func() bool { return len(d.atts) == oldN+1 && d.atts[len(d.atts)-1].path != "" })
		want := "Look\n\nMarks on the image (numbers match the regions):\n① this button\n\nKeep the colors"
		if d.text != want {
			t.Fatalf("%s: draft %q", scheme, d.text)
		}
		// The work happened in the viewer's window: the main one redraws.
		tt.Move(640, 5)
		tt.Frame()
		e.idle(900 * time.Millisecond)
		if !tt.HasText("Remove") {
			t.Errorf("%s: the composer shows no attachment: %v", scheme, tt.Texts())
		}
		shot(t, tt, "fb1-anno-"+scheme+"-composer")
	}
}
