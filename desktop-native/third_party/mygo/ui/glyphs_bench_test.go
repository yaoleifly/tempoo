package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/internal/gpu"
	"github.com/egoist/mygo/internal/scene"
)

func terminalRows() [][]Glyph {
	font := Font{Family: "monospace", Size: 13}
	var rows [][]Glyph
	for i := 0; i < 50; i++ {
		rows = append(rows, Shape(strings.Repeat("func (s *System) Glyph(f *Font, id uint32) ", 4)[i%7:160], font))
	}
	return rows
}

func paintRows(p *Painter, r Rect, rows [][]Glyph) {
	for i, row := range rows {
		p.Glyphs(row, r.X, r.Y+float32(i+1)*16, RGB(uint8(40*(i%3)), 40, 40))
	}
}

// BenchmarkGlyphs_Terminal paints a full terminal screen, whose rows the
// caller shaped before, as every frame of one on screen does.
func BenchmarkGlyphs_Terminal(b *testing.B) {
	rows := terminalRows()
	view := func(c *Context) {
		Box(c).Fill().Draw(func(p *Painter, r Rect) {
			paintRows(p, r, rows)
		})
	}
	tt := NewTester(view, 1400, 900)
	tt.Frame()
	rt := tt.rt
	root := rt.c.root
	b.ReportAllocs()
	for b.Loop() {
		rt.text.BeginFrame()
		rt.paint(root, 1400, 900, 2)
		rt.text.EndFrame()
	}
	b.ReportMetric(float64(len(rt.scene.Glyphs)), "glyphs")
}

// BenchmarkGlyphs_Instances turns the scene of a full terminal screen into
// what the GPU draws.
func BenchmarkGlyphs_Instances(b *testing.B) {
	rows := terminalRows()
	tt := NewTester(func(c *Context) {
		Box(c).Fill().Draw(func(p *Painter, r Rect) { paintRows(p, r, rows) })
	}, 1400, 900)
	tt.Frame()
	tt.rt.text.BeginFrame()
	tt.rt.paint(tt.rt.c.root, 1400, 900, 2)
	tt.rt.text.EndFrame()
	var g gpu.Builder
	g.ClipSkip = true
	b.ReportAllocs()
	for b.Loop() {
		g.Build(&tt.rt.scene, func(*scene.Image) uintptr { return 1 })
	}
	b.ReportMetric(float64(len(g.Instances)), "instances")
}
