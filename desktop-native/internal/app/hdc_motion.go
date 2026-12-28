package app

// The herdr pane's motion (origin herdr/motion.tsx and index.css): Reveal,
// the shimmering label, Alma at her laptop, the subagent's face.

import (
	"embed"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

//go:embed hdc_assets/*.png
var hdcAssetFS embed.FS

var (
	hdcImgMu sync.Mutex
	hdcImgs  = map[string]ui.ImageSource{}
)

func hdcAsset(name string) ui.ImageSource {
	hdcImgMu.Lock()
	defer hdcImgMu.Unlock()
	if src, ok := hdcImgs[name]; ok {
		return src
	}
	data, err := hdcAssetFS.ReadFile("hdc_assets/" + name)
	var src ui.ImageSource
	if err == nil {
		src, _ = ui.DecodeImage(data)
		releaseBitmapPixels(src)
	}
	hdcImgs[name] = src
	return src
}

var (
	// hdcEaseOut is EASE_OUT, [0.23, 1, 0.32, 1].
	hdcEaseOut = ui.CubicBezier(.23, 1, .32, 1)
	hdcEnterD  = 220 * time.Millisecond
	hdcLeaveD  = 140 * time.Millisecond
	// hdcSpring is SPRING: 0.35s, no bounce, as framer resolves it
	// (hds_spring.go), not as SwiftUI reads a duration.
	hdcSpring = hdsFramerSpring(350*time.Millisecond, 0)
	// hdcMorph is the subagent glass, MORPH: 0.46s with a touch of give.
	hdcMorph = hdsFramerSpring(460*time.Millisecond, .16)
)

type hdcRevealSt struct {
	h      float32
	open   bool
	moving bool
}

type (
	hdcRevealKey  struct{}
	hdcRevealHKey struct{}
	hdcRevealOKey struct{}
	hdcSpinKey    struct{}
	hdcShimKey    struct{}
	hdcBusyKey    struct{}
	hdcBobKey     struct{}
)

// hdcReveal is Reveal: height 0 <-> auto on SPRING, opacity on ENTER /
// LEAVE, the content kept built so its height is known.
func hdcReveal(c *ui.Context, key string, open bool, fn func()) { hdcRevealGap(c, key, open, 0, fn) }

// hdcRevealGap is hdcReveal in a column with gap between its children: the
// one after it comes with it, so that closed it takes no room at all. At
// rest it cuts nothing off: a card's shadow, a focus ring.
func hdcRevealGap(c *ui.Context, key string, open bool, gap float32, fn func()) {
	outer := ui.Column(c.Key(key)).Shrink(0)
	if gap > 0 {
		outer.Margin(0, 0, -gap, 0)
	}
	st := ui.Local(outer, hdcRevealKey{}, func() hdcRevealSt { return hdcRevealSt{open: open} })
	if st.open != open {
		st.open, st.moving = open, true
	}
	if gap == 0 || !open || st.moving {
		outer.Clip()
	}
	if !open && !st.moving {
		outer.Height(0).Opacity(0)
		outer.Jump(hdcRevealHKey{}, 0)
		outer.Jump(hdcRevealOKey{}, 0)
		return
	}
	var inner ui.Element
	outer.Children(func() {
		inner = ui.Column(c).Shrink(0)
		if gap > 0 {
			inner.Padding(0, 0, gap, 0)
		}
		inner.Children(fn)
	})
	if h := inner.LayoutBounds().H; h > gap {
		st.h = h
	}
	if !st.moving {
		outer.Jump(hdcRevealHKey{}, st.h)
		outer.Jump(hdcRevealOKey{}, 1)
		return
	}
	h := outer.Spring(hdcRevealHKey{}, st.h*boolf(open), hdcSpring)
	var o float32
	if open {
		o = outer.AnimateWith(hdcRevealOKey{}, 1, hdcEnterD, hdcEaseOut)
	} else {
		o = outer.AnimateWith(hdcRevealOKey{}, 0, hdcLeaveD, hdcEaseOut)
	}
	outer.Height(max(0, h)).Opacity(o)
	if outer.Settled(hdcRevealHKey{}) && outer.Settled(hdcRevealOKey{}) {
		st.moving = false
	}
}

// hdcSpin is Loader2 animate-spin.
func hdcSpin(c *ui.Context, size float32, col ui.Color) ui.Element {
	ic := ui.Icon(c, hdciLoaderCircle).Size(size, size).TextColor(col).Shrink(0)
	ic.Spinning(hdcSpinKey{}, time.Second)
	return ic
}

// d2ShimEpoch is the shimmer's shared phase.
var d2ShimEpoch time.Time

// hdcShimmer is .shimmer-text.shimmer-text-active: the text in foreground
// at 45% with a band at 90% sweeping across every 2s, over the element's
// box, which the text fills however wide its row lets it grow.
func hdcShimmer(c *ui.Context, p *theme.Palette, key, s string, size float32) ui.Element {
	host := ui.Row(c.Key(key)).MinWidth(0).Shrink(1)
	spans := m1ShimmerSpans(c, p, []ui.Span{{Text: s}}) // m1_shimmer.go: a gradient over the span's box
	host.Children(func() {
		m1ShimmerOn(c, p, ui.RichText(c, spans...).FontSize(size).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Grow(1))
	})
	return host
}

// hdcBusy is AlmaBusy: the 8×4 sprite sheet stepping a frame every 1/8s
// along a row and a row every second, at 24px. It steps as the frames
// paint: each frame of the sheet asks for the next step alone
// (ui.Painter.After), 8 a second, without building the view, where asking
// for the endless animations' frames rebuilt the whole window 30 times a
// second while an agent worked.
func hdcBusy(c *ui.Context) {
	const sz = 19.5 // size-6
	const period, frames = 4 * time.Second, 32
	const step = period / frames
	box := ui.Box(c.Key("hdc-busy")).Size(sz, sz).Shrink(0).Clip()
	ran, running := m1PausedClockFor(c, box, hdcBusyKey{}) // m1_loop.go: paused behind another app
	sheet, _ := hdcAsset("alma-busy.png").(*ui.Bitmap)
	if sheet == nil {
		return
	}
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		t := ran(p.Now()) % period
		frame := int(t / step)
		col, row := frame%8, (frame/8)%4
		w, h := sheet.Size()
		fw, fh := float32(w)/8, float32(h)/4
		p.ImageRegion(sheet, ui.Rect{X: float32(col) * fw, Y: float32(row) * fh, W: fw, H: fh}, r, ui.ImageOptions{})
		if running {
			p.After(step - t%step)
		}
	})
}

// hdcBeats is BEATS: [face, hold seconds].
var hdcBeats = [][2]float64{
	{1, 1.6}, {2, .11}, {1, .9}, {3, 1.0}, {1, .35}, {4, 1.3},
	{2, .11}, {1, .6}, {5, .85}, {8, .55}, {1, 1.2}, {2, .11},
	{1, .7}, {9, .6}, {1, .9}, {6, .75},
}

func hdcBeatAt(t float64) int {
	face, _ := hdcBeatCut(t)
	return face
}

// hdcBeatCut returns the face of the beat at t, and the seconds until the
// next beat cuts in.
func hdcBeatCut(t float64) (face int, left float64) {
	loop := 0.0
	for _, b := range hdcBeats {
		loop += b[1]
	}
	at := math.Mod(math.Mod(t, loop)+loop, loop)
	for _, b := range hdcBeats {
		if at < b[1] {
			return int(b[0]), b[1] - at
		}
		at -= b[1]
	}
	return 1, hdcBeats[0][1]
}

// hdcFace is SubagentFace: her expression cut by the beats, bobbing. Both
// are read as she paints (PaintKeyframes, Draw), so she bobs and changes
// face without building the view: the bob asks for the frames, on the
// endless animations' grid, and every frame it paints reads the cut.
func hdcFace(c *ui.Context, key string, size, phase float32) {
	box := ui.Box(c.Key(key)).Size(size, size).Shrink(0).TransformOrigin(.5, 1)
	rest := .9 + phase*.35
	total := .32 + .34 + .7 + rest
	at := func(s float32) time.Duration { return time.Duration(s * float32(time.Second)) }
	ease := ui.EaseInOut
	kf := func(vals ...float32) []ui.Keyframe {
		times := []float32{0, .32, .66, 1.0, 1.36, total}
		out := make([]ui.Keyframe, len(vals))
		for i, v := range vals {
			out[i] = ui.Keyframe{At: at(times[i]), Value: v, Ease: ease}
		}
		return out
	}
	rep := ui.KeyframeOptions{Repeat: ui.RepeatForever}
	y := box.PaintKeyframes(hdcBobKey{}, kf(0, .025*size, -.08*size, .01*size, 0, 0), rep)
	sy := box.PaintKeyframes("sy", kf(1, .965, 1.025, .995, 1, 1), rep)
	sx := box.PaintKeyframes("sx", kf(1, 1.035, .975, 1.005, 1, 1), rep)
	rot := box.PaintKeyframes("rot", kf(0, -1.5, -3.5, 2, 0, 0), rep)
	ry := box.PaintKeyframes("ry", kf(0, 4, 8, -3.5, 0, 0), rep)
	persp := size * 4
	// Perspective(size*4).Translate(0, y).Scale(sx, sy).Rotate(rot).RotateY(ry).
	box.PaintTransform(func(p *ui.Painter, _ ui.Rect) ui.Transform {
		return ui.Transform{}.Then(ui.Perspective(persp)).Then(ui.Translation(0, y(p))).Then(ui.Scaling(sx(p), sy(p))).
			Then(ui.Rotation(rot(p))).Then(ui.RotationY(ry(p)))
	})
	// The cut at the frame painting.
	cut := func(now time.Time) (string, time.Duration) {
		face, left := hdcBeatCut(float64(now.UnixNano())/1e9 + float64(phase)*4.3)
		return "subagent-face-" + string(rune('0'+face)) + ".png", time.Duration(left * float64(time.Second))
	}
	name, _ := cut(c.Now())
	if hdcAsset(name) == nil {
		return
	}
	// Under reduced motion she stands still, as her bob does: the face
	// cut at the build.
	still := c.Preferences().ReduceMotion
	if still {
		cut = func(time.Time) (string, time.Duration) { return name, 0 }
	}
	faceAt := func(now time.Time) string { name, _ := cut(now); return name }
	box.Children(func() {
		hdcFaceShadowAt(c, name, size, faceAt)
		// Absolute as its shadow is: a positioned box paints over the
		// flow, so a face left in it lay under its own shadow, greyed.
		ui.Box(c.Key("face")).Absolute().Left(0).Top(0).Size(size, size).Draw(func(p *ui.Painter, r ui.Rect) {
			name, left := cut(p.Now())
			if !still {
				p.After(max(left, time.Millisecond)) // painted again as the next face cuts in
			}
			if src := hdcAsset(name); src != nil {
				p.Image(src, r, ui.FillBox)
			}
		})
	})
}
