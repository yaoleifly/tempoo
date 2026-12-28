package app

// The room between a chip in a line of text and the words beside it. A
// space typed there is that room and stays. Chinese and Japanese are
// written without one ("看看[Magpie](alma://…)是啥"), and there the chip's
// edge stood right against the letters: the side that touches gets a gap of
// its own. A side at the end of a line gets none, so a chip that starts a
// message lines up with the lines under it.

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// srcChipGap is about a space of the text the chip is in.
const srcChipGap = 3.25

// The sides of a chip that touch text, as its link's destination carries
// them (mz-uref:, mz-occ:, w4-skill:).
const (
	srcTouchLeft  = "l"
	srcTouchRight = "r"
)

// Full-width marks whose own box is blank on the side of a chip after them
// (before them): room enough without a gap.
const (
	srcBlankAfter  = "，。、；：！？）」』】》〉"
	srcBlankBefore = "（「『【《〈"
)

// srcChipTouch is the sides on which text[start:end], a chip's source, has
// text right against it. The marks of the emphasis it is in show as
// nothing, so what is past them counts.
func srcChipTouch(text string, start, end int) string {
	const marks = "*_~"
	touch := ""
	if r, n := utf8.DecodeLastRuneInString(strings.TrimRight(text[:start], marks)); n > 0 && !unicode.IsSpace(r) && !strings.ContainsRune(srcBlankAfter, r) {
		touch = srcTouchLeft
	}
	if r, n := utf8.DecodeRuneInString(strings.TrimLeft(text[end:], marks)); n > 0 && !unicode.IsSpace(r) && !strings.ContainsRune(srcBlankBefore, r) {
		touch += srcTouchRight
	}
	return touch
}

// srcChipRoom gives a chip's object its gap on the sides that touch text.
func srcChipRoom(o markdown.InlineObject, touch string) markdown.InlineObject {
	var l, r float32
	if strings.Contains(touch, srcTouchLeft) {
		l = srcChipGap
	}
	if strings.Contains(touch, srcTouchRight) {
		r = srcChipGap
	}
	if l+r == 0 || o.Draw == nil {
		return o
	}
	draw := o.Draw
	o.Width += l + r
	o.Draw = func(p *ui.Painter, b ui.Rect) {
		b.X += l
		b.W -= l + r
		draw(p, b)
	}
	return o
}

// srcLinkStart is where the [label] whose "]" is at text[end] starts, or
// end when it has no "[" within the length of a label.
func srcLinkStart(text string, end int) int {
	depth := 0
	for i := end - 1; i >= max(0, end-4096); i-- {
		c := text[i]
		if c != '[' && c != ']' {
			continue
		}
		esc := 0
		for j := i - 1; j >= 0 && text[j] == '\\'; j-- {
			esc++
		}
		switch {
		case esc%2 == 1:
		case c == ']':
			depth++
		case depth > 0:
			depth--
		default:
			return i
		}
	}
	return end
}
