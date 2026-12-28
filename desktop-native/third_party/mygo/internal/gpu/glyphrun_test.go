package gpu

import (
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

// randomText is a scene of runs of glyphs between boxes, under clips of
// every kind.
func randomText(r *rand.Rand) *scene.Scene {
	s := &scene.Scene{Width: 400, Height: 300, MaskAtlas: &scene.Atlas{BPP: 1, W: 1024, H: 512}, ColorAtlas: &scene.Atlas{BPP: 4, W: 512, H: 700}}
	if r.Intn(8) == 0 {
		s.ColorAtlas = nil
	}
	s.Text = scene.TextParams{Contrast: .5, SubpixelContrast: .7, GammaRatios: [4]float32{.1, .2, .3, .4}}
	s.Wide = []scene.WideColors{{Set: scene.WideColor, Color: [4]float32{1.2, -.1, .3, 1}}, {Set: scene.WideColor | scene.WideColor2, Color: [4]float32{.2, 1.1, .3, .5}}}
	color := func() scene.Color {
		return scene.Color{R: uint8(r.Intn(3) * 100), G: 7, B: uint8(r.Intn(2) * 90), A: uint8(255 - r.Intn(2)*100)}
	}
	rect := func() scene.Rect {
		return scene.Rect{X: float32(r.Intn(360)), Y: float32(r.Intn(260)), W: float32(r.Intn(300)), H: float32(r.Intn(200))}
	}
	transform := func() scene.Affine {
		switch r.Intn(9) {
		case 0:
			return scene.Matrix(1, 0, 0, 1, float32(r.Intn(40)), 3.5)
		case 1:
			return scene.Matrix(.8, .1, -.1, .8, 12, 4)
		case 2:
			return scene.Matrix(0, 0, 0, 0, 0, 0) // no inverse
		}
		return scene.Affine{}
	}
	open := 0
	for range 1 + r.Intn(25) {
		switch k := r.Intn(10); {
		case k == 0:
			op := scene.Op{Kind: scene.OpPushClip, Rect: rect(), Transform: transform()}
			if r.Intn(2) == 0 {
				op.Radii = scene.Uniform(12)
			}
			s.Ops = append(s.Ops, op)
			open++
		case k == 1 && open > 0:
			s.Ops = append(s.Ops, scene.Op{Kind: scene.OpPopClip})
			open--
		case k == 2:
			s.Ops = append(s.Ops, scene.Op{Kind: scene.OpFill, Rect: rect(), Color: color(), Transform: transform()})
		default:
			op := scene.Op{Kind: scene.OpGlyphs, Start: int32(len(s.Glyphs)), Transform: transform(), Wide: uint16(r.Intn(3))}
			switch r.Intn(6) {
			case 0:
				op.Paint, op.Color, op.Color2, op.Gradient, op.Opacity = scene.PaintLinear, color(), color(), [4]float32{1, 2, 3, 4}, .5
			case 1:
				op.Paint, op.Color, op.Color2, op.Gradient = scene.PaintOklab, color(), color(), [4]float32{5, 2, 3, 4}
			}
			x, y := float32(r.Intn(400)-20), float32(r.Intn(320)-10)
			g := scene.Glyph{Color: color()}
			for range r.Intn(30) {
				switch r.Intn(12) {
				case 0:
					g.Color = color()
				case 1:
					g.Colored = !g.Colored
				case 2:
					g.Subpixel = !g.Subpixel
				case 3:
					g.Thin = !g.Thin
				case 4:
					g.Wide = uint16(r.Intn(4))
				case 5:
					g.Transform = transform()
				}
				g.X, g.Y = x+float32(r.Intn(3))*.5, y-float32(r.Intn(4))
				g.U, g.V, g.UW, g.VH = uint16(r.Intn(500)), uint16(r.Intn(400)), uint16(r.Intn(12)), uint16(r.Intn(14))
				s.Glyphs = append(s.Glyphs, g)
				x += 7
			}
			op.End = int32(len(s.Glyphs))
			s.Ops = append(s.Ops, op)
		}
	}
	return s
}

// What a glyph draws with doesn't depend on whether it was prepared by
// itself or as the one before it.
func TestGlyphRunsAreTheirGlyphs(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	glyphs, batches := 0, 0
	// Builders are kept from frame to frame, as renderers do.
	var fast, slow [8]Builder
	for round := range 6000 {
		s := randomText(r)
		k := round % len(fast)
		for i, b := range []*Builder{&fast[k], &slow[k]} {
			b.NoGlyphRuns = i == 1
			b.ClipSkip, b.Classes, b.Wide = k&1 != 0, k&2 != 0, k&4 != 0
			b.Build(s, func(*scene.Image) uintptr { return 1 })
		}
		f, w := &fast[k], &slow[k]
		if !slices.Equal(f.Instances, w.Instances) {
			t.Fatalf("round %d: the instances differ (%d, want %d)", round, len(f.Instances), len(w.Instances))
		}
		if !slices.EqualFunc(f.Batches, w.Batches, func(a, b Batch) bool {
			return a.Start == b.Start && a.Count == b.Count && a.Scissor == b.Scissor && a.Image == b.Image && a.ClipMask == b.ClipMask &&
				a.Opaque == b.Opaque && a.Class == b.Class && a.Joined == b.Joined && a.Continuous == b.Continuous
		}) {
			t.Fatalf("round %d: the batches differ:\n%+v\nwant\n%+v", round, f.Batches, w.Batches)
		}
		if !slices.Equal(f.Stops, w.Stops) || f.Culled != w.Culled {
			t.Fatalf("round %d: stops or culled ops differ", round)
		}
		glyphs, batches = glyphs+len(s.Glyphs), batches+len(f.Batches)
	}
	t.Logf("%d glyphs, %d batches", glyphs, batches)
}

// glyphsVisibleEach is glyphsVisible, each glyph by its matrix.
func glyphsVisibleEach(s *scene.Scene, op *scene.Op, sc Scissor) Scissor {
	if sc.Empty() || op.Start >= op.End {
		return Scissor{}
	}
	var u scene.Rect
	margin := float32(0)
	for i, g := range s.Glyphs[op.Start:op.End] {
		m := op.Transform.Mul(g.Transform)
		margin = max(margin, cullMargin(m))
		r := m.Bounds(scene.Rect{X: float32(math.Round(float64(g.X))), Y: float32(math.Round(float64(g.Y))), W: float32(g.UW), H: float32(g.VH)})
		if i == 0 {
			u = r
			continue
		}
		x0, y0 := min(u.X, r.X), min(u.Y, r.Y)
		x1, y1 := max(u.X+u.W, r.X+r.W), max(u.Y+u.H, r.Y+r.H)
		u = scene.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	}
	return visibleOf(sc, u, margin)
}

func TestGlyphsVisible(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	runs := 0
	for range 3000 {
		s := randomText(r)
		for i := range s.Ops {
			op := &s.Ops[i]
			if op.Kind != scene.OpGlyphs {
				continue
			}
			sc := Scissor{int32(r.Intn(100)), int32(r.Intn(100)), int32(100 + r.Intn(300)), int32(100 + r.Intn(200))}
			if got, want := glyphsVisible(s, op, sc), glyphsVisibleEach(s, op, sc); got != want {
				t.Fatalf("run %d: %v, want %v", runs, got, want)
			}
			runs++
		}
	}
	t.Logf("%d runs", runs)
}
