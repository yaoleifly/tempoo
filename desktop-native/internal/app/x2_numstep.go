package app

import (
	"math"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// <input type="number">: ArrowUp / ArrowDown step the value (a2NumberStep)
// and Chromium then puts the caret at the end of the new text, as setting
// an input's value does. NumberField (ui/number-field.tsx) is such an
// input, so every settings NumberField steps, applying the new value as
// its onChange would (stepping stays in [min, max], so always in range).

type x2CaretEndKey struct{}

// x2CaretEnd is in's pending caret move: set it from a key fn (between
// frames, when in's handle has expired), and the next build puts the
// caret at the end of the text then in.
func x2CaretEnd(in ui.Element) *bool {
	end := ui.Local(in, x2CaretEndKey{}, func() bool { return false })
	if *end {
		*end = false
		in.SetTextSelection(math.MaxInt32, math.MaxInt32) // clamped to the text
	}
	return end
}

// x2NumStepped steps in on ArrowUp / ArrowDown within [lo, hi] and
// reports a step taken since the last build, as the value its input event
// carries. draft, when given, also takes the new text: a caller whose
// draft is a per-frame copy writes it back there.
func x2NumStepped(in ui.Element, lo, hi float64, draft func(string)) (float64, bool) {
	return fa2NumStepped(in, lo, hi, 1, draft) // fa2_numstep.go
}

// x2PlNumStep is x2NumStepped over a plugin setting's minimum / maximum.
func x2PlNumStep(in ui.Element, prop api.PLConfigProp, draft func(string)) (float64, bool) {
	lo, hi := math.Inf(-1), math.Inf(1)
	if prop.Minimum != nil {
		lo = *prop.Minimum
	}
	if prop.Maximum != nil {
		hi = *prop.Maximum
	}
	return x2NumStepped(in, lo, hi, draft)
}
