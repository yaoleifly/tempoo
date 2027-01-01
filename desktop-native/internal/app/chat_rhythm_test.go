package app

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// rhythmLine is where the nth text that starts with prefix is, by the
// middle of its line.
func rhythmLine(t *testing.T, tt *ui.Tester, prefix string, nth int) float32 {
	t.Helper()
	var ys []float32
	seen := map[string]bool{}
	for _, s := range tt.Texts() {
		if seen[s] || !strings.HasPrefix(s, prefix) {
			continue
		}
		seen[s] = true
		for _, r := range tt.FindAll(s) {
			ys = append(ys, r.Y+r.H/2)
		}
	}
	if len(ys) <= nth {
		t.Fatalf("no text %q (%d) in %q", prefix, nth, tt.Texts())
	}
	return ys[nth]
}

type rhythmPair struct {
	above, below string
	na, nb       int     // which of the texts that start so
	want         float32 // between the middles of the two lines; 0: two lines of text
}

func rhythmCheck(t *testing.T, tt *ui.Tester, pairs []rhythmPair) {
	t.Helper()
	for _, p := range pairs {
		want := p.want
		if want == 0 {
			want = chatLine + chatBlock
		}
		got := rhythmLine(t, tt, p.below, p.nb) - rhythmLine(t, tt, p.above, p.na)
		if math.Abs(float64(got-want)) > 1.5 {
			t.Errorf("%q to %q: %.1f, want %.1f", p.above, p.below, got, want)
		}
	}
}

// Every block of a reply stands chatBlock from the one before it, whatever
// the two are: text, steps, a table, a quote, a chart, an embedded page.
func TestReplyRhythm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	p := func(m map[string]any) api.Part { return narrowPart(t, m) }
	text := func(s string) api.Part { return p(map[string]any{"type": "text", "state": "done", "text": s}) }
	tool := func(id, name string, in map[string]any) api.Part {
		return p(map[string]any{"type": "tool-" + name, "toolCallId": id, "state": "output-available", "input": in, "output": map[string]any{"success": true}})
	}
	bash := func(id string) api.Part {
		return tool(id, "Bash", map[string]any{"command": "true", "description": "Run it"})
	}
	page := func(id, title string, seamless bool) api.Part {
		return tool(id, "widgetRenderer", map[string]any{"title": title, "description": title + " does this", "html": "<p>hi</p>", "seamless": seamless})
	}

	a, ts := liveApp()
	a.client = api.NewClient(srv.URL)
	ts.data.Messages = []api.Message{
		bgdMsg("u1", "user", text("Why?")),
		bgdMsg("a1", "assistant",
			bash("b1"), text("Alpha one.\n\nAlpha two."),
			bash("b2"), text("| Head | Two |\n|---|---|\n| Cell | b |\n\n> Quoted\n\nAfter the quote."),
			tool("c1", "barChart", map[string]any{"title": "Chart", "description": "Users", "data": []any{map[string]any{"label": "Jan", "value": 3}, map[string]any{"label": "Feb", "value": 5}}}),
			text("After the chart."),
			page("w1", "Framed", false), text("After the page."),
			page("w2", "Seamless", true), text("### Next\n\nLast words."),
		),
	}
	for i := range ts.data.Messages {
		d := i
		ts.data.Messages[i].Metadata = api.Meta{Depth: &d}
		ts.data.Messages[i].CreatedAt = time.Date(2026, 12, 30, 10, i, 0, 0, time.UTC).Format(time.RFC3339)
	}
	tt := ui.NewTester(a.View, 1280, 2400)
	bgdSettle(tt)
	const pageH = 120
	for _, w := range a.bpg().widgets {
		w.loaded, w.height = true, pageH
	}
	for range 3 {
		bgdSettle(tt)
	}

	const (
		cell  = 21 // a table's line
		small = 20 // a title's second line
		label = bpgTickH
	)
	lines := func(a, b float32) float32 { return a/2 + chatBlock + b/2 }
	rhythmCheck(t, tt, []rhythmPair{
		{above: "1 tool used", below: "Alpha one."},
		{above: "Alpha one.", below: "Alpha two."},
		{above: "Alpha two.", below: "1 tool used", nb: 1},
		{above: "1 tool used", na: 1, below: "Head", want: lines(chatLine, cell)},
		{above: "Cell", below: "Quoted", want: lines(cell, chatLine)},
		{above: "Quoted", below: "After the quote."},
		{above: "After the quote.", below: "Chart"},
		{above: "Chart", below: "Users", want: chatLine/2. + chatTight + small/2},
		{above: "Users", below: "5", want: lines(small, label)},
		{above: "Jan", below: "After the chart.", want: lines(label, chatLine)},
		{above: "After the chart.", below: "Framed"},
		{above: "Framed", below: "Framed does", want: chatLine/2. + chatTight + small/2},
		{above: "Framed does", below: "After the page.", want: lines(small, chatLine) + pageH + chatBlock},
		{above: "After the page.", below: "Seamless"},
		{above: "Seamless does", below: "Next", want: lines(small, chatLine) + pageH + chatBlock + chatHeadExtra},
	})
}

// An embedded page keeps the reply's type, and a retro theme's rules still
// come after it.
func TestEmbeddedPageProse(t *testing.T) {
	doc := bpgFullDoc("<h2>Hi</h2><p>there</p>", bpgThemeSnap{retro: "win98"})
	prose, theme := strings.Index(doc, "Embedded in a reply"), strings.Index(doc, `<style id="alma-theme">`)
	if prose < 0 || theme < prose {
		t.Fatalf("the reply's type is at %d, the theme's rules at %d", prose, theme)
	}
}

// A reply's widest blocks, the user's bubble and the composer end on one
// line, and the reply's text and the composer start on one.
func TestReplyKeepsTheComposersEdges(t *testing.T) {
	part := func(s string) api.Part {
		return narrowPart(t, map[string]any{"type": "text", "state": "done", "text": s})
	}
	a, ts := liveApp()
	ts.data.Messages = []api.Message{
		bgdMsg("u1", "user", part("Why?")),
		bgdMsg("a1", "assistant", part("Because.\n\n```\ncode\n```")),
	}
	tt := ui.NewTester(a.View, 1280, 900)
	tt.SetDark(false)
	bgdSettle(tt)
	img := tt.Image()
	bg := img.At(700, 400)
	edges := func(y float32) (l, r int) {
		l, r = -1, -1
		for x := 360; x < 1240; x++ {
			if img.At(x, int(y)) != bg {
				if l < 0 {
					l = x
				}
				r = x
			}
		}
		return l, r
	}
	mid := func(s string) float32 {
		r := tt.FindAll(s)
		if len(r) == 0 {
			t.Fatalf("no %q", s)
		}
		return r[0].Y + r[0].H/2
	}
	_, bubble := edges(mid("Why?"))
	left, code := edges(mid("code"))
	cl, cr := edges(900 - 60)
	for _, d := range []struct {
		what string
		a, b int
	}{{"the bubble and the composer end", bubble, cr}, {"the code block and the composer end", code, cr}, {"the code block and the composer start", left, cl}} {
		if d.a-d.b > 1 || d.b-d.a > 1 {
			t.Errorf("%s at %d and %d", d.what, d.a, d.b)
		}
	}
}
