package ui

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

// glyphColors returns the colors of the glyphs a rich text of spans is
// painted with, a run of one color as one.
func glyphColors(t *testing.T, tt *Tester) []scene.Color {
	var out []scene.Color
	for _, g := range paintedGlyphs(t, tt) {
		if len(out) == 0 || out[len(out)-1] != g.Color {
			out = append(out, g.Color)
		}
	}
	return out
}

// Spans that differ in color alone are laid out as one run (spanCache),
// and each still paints its own color: code is highlighted by such spans.
// They once painted the color of the span at their run's index, so that a
// whole code block took its first word's.
func TestRichTextSpansOfOneShapePaintTheirColors(t *testing.T) {
	red, green, blue := RGB(200, 0, 0), RGB(0, 150, 0), RGB(0, 0, 200)
	spans := []Span{{Text: "func", Color: red}, {Text: "name", Color: green}, {Text: "世界", Color: blue}, {Text: "end", Color: red}}
	tt := NewTester(func(c *Context) { RichText(c, spans...).FontSize(20) }, 400, 80)
	check := func(what string, want ...Color) {
		t.Helper()
		tt.Frame()
		var w []scene.Color
		for _, c := range want {
			w = append(w, c.scene())
		}
		if got := glyphColors(t, tt); !slices.Equal(got, w) {
			t.Fatalf("%s: painted %v, want %v", what, got, w)
		}
	}
	check("four spans", red, green, blue, red)
	// The same layout, split elsewhere: as many spans, then fewer.
	spans = []Span{{Text: "fu", Color: green}, {Text: "ncname", Color: red}, {Text: "世", Color: green}, {Text: "界end", Color: blue}}
	check("split elsewhere", green, red, green, blue)
	spans = []Span{{Text: "funcname", Color: blue}, {Text: "世界end", Color: red}}
	check("two spans", blue, red)
	// A span of another shape between them.
	spans = []Span{{Text: "func", Color: red}, {Text: "name", Color: green}, {Text: "世界", Color: blue, Weight: 700}, {Text: "end", Color: green}}
	check("a bold span", red, green, blue, green)
}

// Two rich texts sharing a state (a duplicate key) with one layout and as
// many spans, split in different places, paint each its own.
func TestRichTextSharedStateSplitsApart(t *testing.T) {
	red, blue := RGB(200, 0, 0), RGB(0, 0, 200)
	var sc spanCache
	a := []Span{{Text: "ab", Color: red}, {Text: "cd", Color: blue}}
	b := []Span{{Text: "a", Color: red}, {Text: "bcd", Color: blue}}
	sc.join(a)
	sc.update(a)
	if !sc.holds(a) || sc.holds(b) || sc.holds(a[:1]) {
		t.Fatalf("holds: a %v, b %v, a[:1] %v", sc.holds(a), sc.holds(b), sc.holds(a[:1]))
	}
}
