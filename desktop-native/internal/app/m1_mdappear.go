package app

// Streaming blocks (m1): .streaming-response > * as index.css animates
// them while a response streams or its text still reveals. A block
// appended after the response mounted plays streamingTextReveal, 0.5s
// cubic-bezier(.22,1,.36,1) with backwards fill: opacity 0 → 1 and
// translateY(4px) → 0; a list (ol, ul) plays streamingListReveal, the
// opacity alone; p and blockquote none (their words fade, fadeText.tsx),
// nor an infographic. The delay is by nth-last-child, 0 / .08 / .15 / .2s
// for the last four blocks and 0 above them, and it changes as blocks
// come after: a block that falls to second-last mid-reveal steps back
// 80ms, as Chrome re-times a running animation whose delay changed.
// Blocks shown when the view first showed are [data-pre-mounted]: none.
// Reduced motion: none. mygo's markdown asks through Options.Appear (a
// small hook added for this; see NOTES).

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const m1RevealDur = 500 * time.Millisecond

var m1RevealEase = ui.CubicBezier(.22, 1, .36, 1)

// m1RevealDelays is animation-delay by nth-last-child(1-4).
var m1RevealDelays = [4]time.Duration{0, 80 * time.Millisecond, 150 * time.Millisecond, 200 * time.Millisecond}

// m1RevealAt is a block's reveal (0-1, eased) age after it first showed
// with after blocks behind it; ok is false once it has finished.
func m1RevealAt(age time.Duration, after int) (k float32, ok bool) {
	if after < len(m1RevealDelays) {
		age -= m1RevealDelays[after]
	}
	if age >= m1RevealDur {
		return 1, false
	}
	if age <= 0 {
		return 0, true // backwards fill: the first keyframe through the delay
	}
	return m1RevealEase(float32(age) / float32(m1RevealDur)), true
}

type m1RevealAfterKey struct{}

// m1MdAppear is Options.Appear for the assistant's Markdown.
func m1MdAppear(c *ui.Context, a markdown.Appear) {
	if a.At.IsZero() || c.Preferences().ReduceMotion {
		return
	}
	b := a.Doc.Block(a.Block)
	switch {
	case b.Kind == parser.Paragraph, b.Kind == parser.Quote:
		return
	case b.Kind == parser.CodeBlock && b.Language() == "infographic":
		return
	}
	// Latch the block's initial nth-last-child stagger on first appearance so
	// appending new blocks below never increases its delay retroactively and
	// rewinds an already-visible block back to opacity 0 / translateY(4px).
	after := a.After
	if latched := ui.Local(a.El, m1RevealAfterKey{}, func() int { return a.After }); latched != nil {
		after = *latched
	}
	k, ok := m1RevealAt(c.Now().Sub(a.At), after)
	if !ok {
		return
	}
	c.AnimationFrameRate(sfStreamFPS) // sf_frames.go
	a.El.Opacity(k)
	if b.Kind != parser.List {
		a.El.Translate(0, 4*(1-k))
	}
}
