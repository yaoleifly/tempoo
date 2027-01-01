package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/internal/scene"
)

func TestOverlayScrollbarHoldDoesNotSpinFrames(t *testing.T) {
	old := ScrollbarsOnScroll
	ScrollbarsOnScroll = true
	defer func() { ScrollbarsOnScroll = old }()

	var sc ScrollState
	viewBuilds := 0
	var scID uint64
	view := func(c *Context) {
		viewBuilds++
		e := Scroll(c.Key("sc")).TrackScroll(&sc).Width(400).Height(300).Background(RGB(255, 255, 255))
		scID = e.ID()
		e.Children(func() {
			for i := 0; i < 60; i++ {
				Box(c.Key(i)).Height(40).Background(RGB(255, 255, 255))
			}
		})
	}
	tt := NewTester(view, 400, 300)
	tt.SetRefreshRate(120)
	tt.Frame()
	tt.Move(200, 150)

	// One precise scroll tick downward from Y=0: scrollbar appears and holds at alpha=1 for 1.0s.
	tt.Scroll(200, 150, 0, 24)
	if sc.Y <= 0 {
		t.Fatalf("expected scroll offset > 0 after downward scroll, got %v", sc.Y)
	}
	st := tt.rt.states[scID]
	if st == nil || !st.barsShown {
		t.Fatal("expected overlay scrollbar to show immediately after user scroll")
	}
	if tt.rt.animating {
		t.Fatal("overlay scrollbar hold must not set rt.animating=true")
	}
	if tt.rt.repaintDue.IsZero() {
		t.Fatal("expected one-shot repaint timer to be armed for end of hold window")
	}

	// Allow the single post-scroll rehover catch-up at scrollLatchGap (200ms),
	// then confirm zero frames run for the remainder of the 1.0s stationary hold.
	buildsAfterScroll := viewBuilds
	tt.Advance(scrollLatchGap + 20*time.Millisecond)
	if viewBuilds-buildsAfterScroll > 2 {
		t.Fatalf("expected at most the single rehover catch-up frame, got %d builds", viewBuilds-buildsAfterScroll)
	}
	buildsMidHold := viewBuilds
	paintsMidHold := tt.rt.paints
	tt.Advance(950*time.Millisecond - (scrollLatchGap + 20*time.Millisecond))
	if viewBuilds != buildsMidHold {
		t.Fatalf("view built %d extra times during stationary hold; want 0", viewBuilds-buildsMidHold)
	}
	if tt.rt.paints != paintsMidHold {
		t.Fatalf("painted %d extra times during stationary hold; want 0", tt.rt.paints-paintsMidHold)
	}
	if !st.barsShown {
		t.Fatal("scrollbar disappeared before 1.0s hold elapsed")
	}

	// Crossing 1.0s wakes via lightweight repaintFrame (no view rebuild!) and fades out.
	tt.Advance(100 * time.Millisecond)
	if viewBuilds != buildsMidHold {
		t.Fatalf("fade-out triggered %d full view rebuilds; want 0 (repaintFrame only)", viewBuilds-buildsMidHold)
	}
	if tt.rt.paints <= paintsMidHold {
		t.Fatal("expected repaint frames during fade-out window")
	}

	// Past 1.3s, fade finishes cleanly and barsShown turns false.
	tt.Advance(350 * time.Millisecond)
	if viewBuilds != buildsMidHold {
		t.Fatalf("fade completion triggered %d full view rebuilds; want 0", viewBuilds-buildsMidHold)
	}
	if st.barsShown {
		t.Fatal("expected overlay scrollbar to hide after 1.3s hold+fade")
	}

	// Fully idle afterwards: zero frames for another second.
	paintsAtRest := tt.rt.paints
	tt.Advance(time.Second)
	if tt.rt.paints != paintsAtRest || viewBuilds != buildsMidHold {
		t.Fatalf("unexpected frames after fade completed: paints +%d, builds +%d", tt.rt.paints-paintsAtRest, viewBuilds-buildsMidHold)
	}
}

func TestOverlayScrollbarContinuous50HzOn120Hz(t *testing.T) {
	old := ScrollbarsOnScroll
	ScrollbarsOnScroll = true
	defer func() { ScrollbarsOnScroll = old }()

	var sc ScrollState
	viewBuilds := 0
	var scID uint64
	view := func(c *Context) {
		viewBuilds++
		e := Scroll(c.Key("sc")).TrackScroll(&sc).Width(400).Height(300)
		scID = e.ID()
		e.Children(func() {
			for i := 0; i < 200; i++ {
				Box(c.Key(i)).Height(40)
			}
		})
	}
	tt := NewTester(view, 400, 300)
	tt.SetRefreshRate(120)
	tt.Frame()
	tt.Move(200, 150)

	buildsBefore := viewBuilds
	// 50 scroll ticks at 20ms intervals (50 Hz) on a 120 Hz display (down 25, up 25).
	for i := 0; i < 50; i++ {
		dy := float32(12)
		if i >= 25 {
			dy = -12
		}
		tt.Scroll(200, 150, 0, dy)
		tt.Advance(20 * time.Millisecond)
	}
	gotBuilds := viewBuilds - buildsBefore
	if gotBuilds > 55 {
		t.Fatalf("50 scroll events at 50Hz on 120Hz display triggered %d full frames (expected ~50, not 120Hz spin)", gotBuilds)
	}
	st := tt.rt.states[scID]
	if st == nil || !st.barsShown {
		t.Fatal("expected scrollbar visible during continuous scroll")
	}

	// After stopping, at most the single rehover timer fires at scrollLatchGap;
	// zero spin frames occur during the hold window, and the bar hides by 1.4s.
	tt.Advance(scrollLatchGap + 20*time.Millisecond)
	paintsMidHold := tt.rt.paints
	buildsMidHold := viewBuilds
	tt.Advance(900*time.Millisecond - (scrollLatchGap + 20*time.Millisecond))
	if tt.rt.paints != paintsMidHold || viewBuilds != buildsMidHold {
		t.Fatalf("expected 0 spin frames during post-scroll hold, got paints +%d builds +%d", tt.rt.paints-paintsMidHold, viewBuilds-buildsMidHold)
	}
	tt.Advance(500 * time.Millisecond)
	if viewBuilds != buildsMidHold {
		t.Fatalf("fade-out triggered %d full view rebuilds; want 0", viewBuilds-buildsMidHold)
	}
	if st.barsShown {
		t.Fatal("expected scrollbar hidden after post-scroll hold+fade")
	}
}

func TestOverlayScrollbarHoverAndConcurrentAnimation(t *testing.T) {
	old := ScrollbarsOnScroll
	ScrollbarsOnScroll = true
	defer func() { ScrollbarsOnScroll = old }()

	var sc ScrollState
	animating := true
	viewBuilds := 0
	var scID uint64
	view := func(c *Context) {
		viewBuilds++
		if animating {
			c.AnimationFrame()
		}
		e := Scroll(c.Key("sc")).TrackScroll(&sc).Width(400).Height(300)
		scID = e.ID()
		e.Children(func() {
			for i := 0; i < 60; i++ {
				Box(c.Key(i)).Height(40)
			}
		})
	}
	tt := NewTester(view, 400, 300)
	tt.SetRefreshRate(60)
	tt.Frame()
	tt.Move(200, 150)

	// Scroll while another view animation is running: view animation must not be starved.
	tt.Scroll(200, 150, 0, 24)
	before := viewBuilds
	tt.Advance(100 * time.Millisecond)
	if viewBuilds-before < 4 {
		t.Fatalf("concurrent view animation starved: only %d builds in 100ms at 60Hz", viewBuilds-before)
	}

	// Hovering over the scrollbar track keeps it visible with no spin once other animations stop.
	animating = false
	tt.Move(396, 40)
	tt.Frame()
	st := tt.rt.states[scID]
	if st == nil || !st.barsShown {
		t.Fatal("expected scrollbar shown while hovered")
	}
	paintsHovered := tt.rt.paints
	tt.Advance(2 * time.Second)
	if tt.rt.paints != paintsHovered {
		t.Fatalf("hovered scrollbar spun %d frames", tt.rt.paints-paintsHovered)
	}
	if !st.barsShown {
		t.Fatal("hovered scrollbar should remain visible")
	}
}

func TestTextForegroundInlineTransformFastPath(t *testing.T) {
	t.Run("plain_and_rich_without_inline_transforms", func(t *testing.T) {
		view := func(c *Context) {
			Column(c).Fill().Padding(16).Gap(8).Children(func() {
				Text(c, "Plain text paragraph").FontSize(14)
				RichText(c,
					Span{Text: "Styled "},
					Span{Text: "code", Background: RGBA(0, 0, 0, 0.1), Radius: 4, BackgroundPadding: 2},
					Span{Text: " and "},
					Span{Text: "link", Color: RGB(20, 100, 220), Underline: true},
				).FontSize(14)
			})
		}
		tt := NewTester(view, 400, 200)
		tt.Frame()
		s := &tt.rt.scene
		if len(s.Glyphs) == 0 {
			t.Fatal("expected glyphs to be emitted")
		}
		for i, g := range s.Glyphs {
			if g.Transform.Set {
				t.Fatalf("glyph %d unexpectedly had non-identity Transform: %+v", i, g.Transform)
			}
		}
	})

	t.Run("inline_and_nested_transforms", func(t *testing.T) {
		view := func(c *Context) {
			Column(c).Fill().Padding(16).Children(func() {
				RichText(c).FontSize(16).Children(func() {
					Text(c, "AAA")
					Text(c, "BBB").Translate(5, -3)
					RichText(c).Translate(10, 0).Children(func() {
						Text(c, "CCC")
						Text(c, "DDD").Scale(1.5, 1.5)
					})
				})
			})
		}
		tt := NewTester(view, 400, 200)
		tt.Frame()
		s := &tt.rt.scene
		if len(s.Glyphs) < 12 {
			t.Fatalf("expected at least 12 glyphs, got %d", len(s.Glyphs))
		}
		// Untransformed prefix "AAA" has identity transform; transformed runs have Set=true.
		setCount := 0
		unsetCount := 0
		for _, g := range s.Glyphs {
			if g.Transform.Set {
				setCount++
			} else {
				unsetCount++
			}
		}
		if unsetCount == 0 || setCount == 0 {
			t.Fatalf("expected both untransformed (%d) and transformed (%d) glyphs", unsetCount, setCount)
		}
	})

	t.Run("singular_parent_transform", func(t *testing.T) {
		view := func(c *Context) {
			Column(c).Fill().Background(RGB(255, 255, 255)).Children(func() {
				Box(c).Scale(0, 0).Children(func() {
					Text(c, "Hidden by singular scale").FontSize(16).TextColor(RGB(0, 0, 0))
				})
			})
		}
		tt := NewTester(view, 200, 100)
		tt.Frame()
		img := tt.Image()
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				px := img.RGBAAt(x, y)
				if px.R != 255 || px.G != 255 || px.B != 255 {
					t.Fatalf("singular parent text painted non-white pixel at (%d,%d): %v", x, y, px)
				}
			}
		}
	})
}

func TestSpanCacheUnchangedAndMutated(t *testing.T) {
	var sc spanCache
	s1 := []Span{
		{Text: "Hello "},
		{Text: "世界", Color: RGB(10, 20, 30)},
		{Text: "!", Weight: 700},
	}
	if got := sc.join(s1); got != "Hello 世界!" {
		t.Fatalf("join s1 = %q", got)
	}
	sc.update(s1)
	// Adjacent spans differing only in paint color coalesce into one layout style.
	if !sc.paints || len(sc.styles) != 2 || sc.styles[0].End != 8 || sc.styles[1].End != 9 {
		t.Fatalf("unexpected styles after s1: paints=%v styles=%+v", sc.paints, sc.styles)
	}
	k1 := sc.key

	// Unchanged fast path.
	if got := sc.join(s1); got != "Hello 世界!" {
		t.Fatalf("re-join s1 = %q", got)
	}
	sc.update(s1)
	if sc.key != k1 || !sc.paints {
		t.Fatalf("unchanged update mutated cache: key=%q paints=%v", sc.key, sc.paints)
	}

	// Paint-only change (color cleared) must update sc.paints even though layout key matches.
	s2 := []Span{
		{Text: "Hello "},
		{Text: "世界"},
		{Text: "!", Weight: 700},
	}
	_ = sc.join(s2)
	sc.update(s2)
	if sc.paints {
		t.Fatal("expected sc.paints=false after clearing span color")
	}

	// Text mutation with same byte length but different rune count ("世界" 6 bytes/2 runes vs "abcdef" 6 bytes/6 runes).
	s3 := []Span{
		{Text: "Hello "},
		{Text: "abcdef"},
		{Text: "!", Weight: 700},
	}
	if got := sc.join(s3); got != "Hello abcdef!" {
		t.Fatalf("join s3 = %q", got)
	}
	sc.update(s3)
	if len(sc.styles) != 2 || sc.styles[0].End != 12 || sc.styles[1].End != 13 {
		t.Fatalf("rune ends not recomputed on text change: %+v", sc.styles)
	}

	// Empty spans clear cleanly.
	if got := sc.join(nil); got != "" {
		t.Fatalf("join nil = %q", got)
	}
}

func TestPrepareSelectableNestedScopes(t *testing.T) {
	var outerID, innerID uint64
	var plainID, btnTextID, unselTextID, innerTextID uint64
	view := func(c *Context) {
		outer := Column(c.Key("outer")).Selectable()
		outerID = outer.ID()
		outer.Children(func() {
			plainID = Text(c.Key("plain"), "Outer selectable").ID()
			ButtonBase(c.Key("btn")).Children(func() {
				btnTextID = Text(c.Key("btntxt"), "Button label").ID()
			})
			Column(c.Key("unsel")).Unselectable().Children(func() {
				unselTextID = Text(c.Key("unseltxt"), "Unselectable").ID()
			})
			inner := Column(c.Key("inner")).Selectable()
			innerID = inner.ID()
			inner.Children(func() {
				innerTextID = Text(c.Key("innertxt"), "Inner selectable").ID()
			})
		})
	}
	tt := NewTester(view, 400, 300)
	tt.Frame()
	if got := tt.rt.states[plainID].textScope; got != outerID {
		t.Fatalf("plain text scope = %d, want outer %d", got, outerID)
	}
	if got := tt.rt.states[btnTextID].textScope; got != 0 {
		t.Fatalf("button text scope = %d, want 0", got)
	}
	if got := tt.rt.states[unselTextID].textScope; got != 0 {
		t.Fatalf("unselectable text scope = %d, want 0", got)
	}
	if got := tt.rt.states[innerTextID].textScope; got != innerID {
		t.Fatalf("inner text scope = %d, want inner %d", got, innerID)
	}
}

func TestSceneBackgroundOpaqueFlag(t *testing.T) {
	tt := NewTester(func(c *Context) {
		Box(c).Fill().Background(RGB(250, 250, 250))
	}, 200, 120)
	tt.Frame()
	if tt.rt.scene.Background.A != 255 {
		t.Fatalf("opaque root scene Background.A = %d, want 255", tt.rt.scene.Background.A)
	}
	if tt.rt.scene.Clear != tt.rt.scene.Background {
		t.Fatalf("opaque root scene Clear = %+v, want Background %+v", tt.rt.scene.Clear, tt.rt.scene.Background)
	}

	tt.SetVibrancy(true)
	tt.Frame()
	if tt.rt.scene.Background.A != 0 || tt.rt.scene.Clear.A != 0 {
		t.Fatalf("vibrancy window scene Background=%+v Clear=%+v, want transparent", tt.rt.scene.Background, tt.rt.scene.Clear)
	}

	tt2 := NewTester(func(c *Context) {
		c.Root().Background(Transparent)
		Box(c).Fill()
	}, 200, 120)
	tt2.Frame()
	if tt2.rt.scene.Background.A != 0 || tt2.rt.scene.Clear.A != 0 {
		t.Fatalf("transparent root scene Background=%+v Clear=%+v, want transparent", tt2.rt.scene.Background, tt2.rt.scene.Clear)
	}

	tt3 := NewTester(func(c *Context) {
		c.Root().Radius(16)
		Box(c).Fill()
	}, 200, 120)
	tt3.Frame()
	if tt3.rt.scene.Background.A != 0 || tt3.rt.scene.Clear.A != 0 {
		t.Fatalf("rounded root scene Background=%+v Clear=%+v, want transparent", tt3.rt.scene.Background, tt3.rt.scene.Clear)
	}
}

func BenchmarkTextForeground_Plain(b *testing.B) {
	const para = "Scrolling a conversation at fifty events per second on a 120Hz display should avoid per-glyph matrix inverse and multiply calls when no inline element transforms are set."
	view := func(c *Context) {
		Column(c).Fill().Padding(16).Gap(8).Children(func() {
			for i := 0; i < 20; i++ {
				Text(c.Key(i), para).FontSize(14).LineHeight(1.5).FillWidth()
			}
		})
	}
	tt := NewTester(view, 800, 900)
	tt.Frame()
	rt := tt.rt
	root := rt.c.root
	rt.text.BeginFrame()
	rt.paint(root, 800, 900, 2)
	rt.text.EndFrame()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rt.text.BeginFrame()
		rt.paint(root, 800, 900, 2)
		rt.text.EndFrame()
	}
}

func BenchmarkTextForeground_RichNoInlineTransform(b *testing.B) {
	spans := []Span{
		{Text: "Checked "},
		{Text: "desktop-native/third_party/mygo/ui/paint.go", Background: RGBA(0, 0, 0, 0.08), Radius: 4, BackgroundPadding: 2},
		{Text: " and "},
		{Text: "overlayBarAlpha", Weight: 600, Color: RGB(30, 100, 220)},
		{Text: " across repeated scroll frames without inline transforms."},
	}
	view := func(c *Context) {
		Column(c).Fill().Padding(16).Gap(8).Children(func() {
			for i := 0; i < 20; i++ {
				RichText(c.Key(i), spans...).FontSize(14).LineHeight(1.5).FillWidth()
			}
		})
	}
	tt := NewTester(view, 800, 900)
	tt.Frame()
	rt := tt.rt
	root := rt.c.root
	rt.text.BeginFrame()
	rt.paint(root, 800, 900, 2)
	rt.text.EndFrame()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rt.text.BeginFrame()
		rt.paint(root, 800, 900, 2)
		rt.text.EndFrame()
	}
}

func BenchmarkSpanCache_Unchanged(b *testing.B) {
	spans := []Span{
		{Text: "func "},
		{Text: "overlayBarAlpha", Color: RGB(40, 120, 220)},
		{Text: "(e *node, hovered bool) float32 // 中文注释和性能分析，跳过每帧重复 UTF-8 解码"},
		{Text: " { return 1 }"},
	}
	var sc spanCache
	_ = sc.join(spans)
	sc.update(spans)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = sc.join(spans)
		sc.update(spans)
	}
}

func BenchmarkPrepareSelectable_DeepTree(b *testing.B) {
	view := func(c *Context) {
		Column(c).Fill().Selectable().Children(func() {
			for i := 0; i < 40; i++ {
				Column(c.Key(i)).Children(func() {
					Column(c).Children(func() {
						Column(c).Children(func() {
							Column(c).Children(func() {
								Text(c, "Message paragraph text inside a deep selectable container.")
							})
						})
					})
				})
			}
		})
	}
	tt := NewTester(view, 800, 900)
	tt.Frame()
	rt := tt.rt
	root := rt.c.root
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rt.prepareSelectable(root)
	}
}

func BenchmarkOverlayScroll_50HzOn120Hz(b *testing.B) {
	old := ScrollbarsOnScroll
	ScrollbarsOnScroll = true
	defer func() { ScrollbarsOnScroll = old }()
	var sc ScrollState
	view := func(c *Context) {
		Scroll(c.Key("sc")).TrackScroll(&sc).Width(400).Height(300).Children(func() {
			for i := 0; i < 80; i++ {
				Box(c.Key(i)).Height(40)
			}
		})
	}
	tt := NewTester(view, 400, 300)
	tt.SetRefreshRate(120)
	tt.Frame()
	tt.Move(200, 150)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Scroll(200, 150, 0, 12)
		tt.Advance(20 * time.Millisecond)
		tt.Scroll(200, 150, 0, -12)
		tt.Advance(20 * time.Millisecond)
	}
	// Ensure scene import stays referenced cleanly.
	_ = scene.Affine{}
}
