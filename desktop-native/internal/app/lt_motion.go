package app

// Live translation's motion: a paragraph being translated shimmers, and its
// translation fades in when it comes.
//
// While a block is asked for and has no translation yet, its original
// rests at 55% and a soft band of light sweeps it, the "Thinking" label's
// sweep (m1_shimmer.go: 2s linear, on the shared phase) run along the
// block's diagonal so a paragraph of many lines is lit across, not line by
// line. The dim comes in only after ltShimmerDelay, over 250ms, so a block
// the server answers from its cache in a moment never flickers. Behind
// another app or under reduced motion the band rests: the original stays
// dimmed, still.
//
// A translation that arrives while the block is on screen fades in over
// 220ms (strong ease-out); in bilingual mode the original comes back to
// full over 150ms as it does, or stays at 55% when the translation is the
// one to stand out (liveTranslation.emphasis). One already known when the
// block is built (a chat opened again) shows at once.

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

const (
	ltShimmerDelay = 450 * time.Millisecond // the 300ms debounce and a cache answer
	ltDimIn        = 250 * time.Millisecond
	ltDimOut       = 150 * time.Millisecond
	ltFadeIn       = 220 * time.Millisecond
	ltDimRest      = .55 // the original's opacity under the dim, outside the band
)

var ltEaseOut = ui.CubicBezier(.23, 1, .32, 1)

const ltShimmerSrc = `package main

var T float
var K float
var R float

func ColorEffect(pos vec2, color vec4) vec4 {
	sz := rectSize()
	d := (pos.x + 0.35*pos.y) / (sz.x + 0.35*sz.y)
	u := (d - (-0.5 + 1.75*T)) / 0.5
	f := 0.0
	if u > 0 && u < 1 {
		if u < 0.4 {
			f = u / 0.4
		} else if u <= 0.6 {
			f = 1
		} else {
			f = (1 - u) / 0.4
		}
	}
	return color * (1 - K*(1-R)*(1-f))
}
`

var ltShim = sync.OnceValue(func() *shader.Shader { return shader.MustCompile(ltShimmerSrc) })

// ltShimmering dims and sweeps e, the original of a block being
// translated since since (zero: not being translated). The dim's level
// lives on e (key "lt-dim"), so it eases in and, when the translation
// comes, back out; faded keeps it there with the band gone.
func ltShimmering(c *ui.Context, e ui.Element, since time.Time, faded bool) {
	target := float32(0)
	if faded {
		target = 1
	}
	if !since.IsZero() {
		if left := ltShimmerDelay - c.Now().Sub(since); left > 0 {
			c.After(left) // the dim starts then: no frames before it
		} else {
			target = 1
		}
	}
	d := ltDimOut
	if target == 1 {
		d = ltDimIn
	}
	k := e.AnimateWith("lt-dim", target, d, ltEaseOut)
	if k <= .001 {
		return
	}
	if since.IsZero() && faded {
		e.Opacity(1 - k*(1-ltDimRest))
		return
	}
	o := shader.Options{Uniforms: map[string]any{"K": k, "R": float32(ltDimRest)}}
	if fx, ok := d1ShimmerFx(c, ltShim(), o); ok { // the window focused and motion not reduced
		e.Effect(fx)
		return
	}
	o.Uniforms["T"] = float32(-1) // the band off the block: the dim alone
	e.Effect(ltShim().Effect(o))
}

// ltFade fades e in from the newest of arrived (zero: known before the
// block was built), over ltFadeIn.
func ltFade(c *ui.Context, e ui.Element, arrived time.Time) {
	if arrived.IsZero() {
		return
	}
	p := float32(c.Now().Sub(arrived)) / float32(ltFadeIn)
	if p >= 1 {
		return
	}
	c.AnimationFrame()
	e.Opacity(ltEaseOut(max(0, p)))
}
