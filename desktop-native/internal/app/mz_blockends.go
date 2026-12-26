package app

// mz_blockends: a user's lines stay the lines they typed (T3Code #38414,
// #29663). The composer is plain text, but its bubble renders markdown,
// where a line after a list item or a quote joins it (lazy
// continuation) and dashes under a line underline it into a heading.
// A blank line ends the list or quote before an unindented line that is
// neither, and keeps a dash rule a rule; fenced code is left as typed.
// Only the rendering changes: Copy and Edit keep the text as sent.

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

var (
	mzListItemRe  = lazyre.New(`^ {0,3}(?:[-*+]|\d{1,9}[.)])(?:[ \t]|$)`)
	mzQuoteLineRe = lazyre.New(`^ {0,3}>`)
	mzDashLineRe  = lazyre.New(`^ {0,3}-{2,}[ \t]*$`)
)

// mzBlockEnds returns text with the blank lines that keep each typed line
// in the block it was typed in.
func mzBlockEnds(text string) string {
	if !strings.Contains(text, "\n") {
		return text
	}
	const (
		none = iota
		list
		quote
		para
	)
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines)+4)
	fence, ctx := "", none
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if fence != "" {
			out = append(out, l)
			if mdFenceCloses(l, fence) {
				fence = ""
			}
			continue
		}
		if open := mdFenceOpen(l); open != "" { // md_fence.go
			fence = open
			out = append(out, l)
			ctx = none
			continue
		}
		if t == "" {
			out = append(out, l)
			ctx = none
			continue
		}
		isQuote := mzQuoteLineRe.MatchString(l)
		isItem := !isQuote && mzListItemRe.MatchString(l)
		indented := len(l)-len(strings.TrimLeft(l, " \t")) >= 2
		dash := mzDashLineRe.MatchString(l)
		if ctx == quote && !isQuote ||
			ctx == list && !isItem && !indented ||
			ctx == para && dash {
			out = append(out, "")
		}
		out = append(out, l)
		switch {
		case isQuote:
			ctx = quote
		case isItem || ctx == list && indented:
			ctx = list
		case dash:
			ctx = none
		default:
			ctx = para
		}
	}
	return strings.Join(out, "\n")
}
