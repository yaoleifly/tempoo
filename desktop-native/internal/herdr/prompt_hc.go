package herdr

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// reHcOpen is where a HERDR Core message starts: `<hc>` (a note about a
// child) or `<hc from="t6k">` (another terminal's hc send).
var reHcOpen = lazyre.New(`<hc(\s[^>]*)?>`)

// blankHcNotes blanks the rows of HERDR Core's messages, `<hc>…</hc>`,
// keeping the row count. Typed into an agent, they stay on its screen as
// what the person said, and may carry another screen's words: a child's
// last lines, a question to put to the person, its "Esc to cancel". Read as
// the screen's own, they made a dialog that isn't there, and the chat's
// "waiting for you" came up over and over (X: @Orz_C). A message cut off
// by the screen's end stops at a rule, the edge of the input box or of a
// real dialog under it.
func blankHcNotes(lines []string) []string {
	var out []string
	in := false
	for i, l := range lines {
		blank := false
		if in {
			if isRule(trimFrame(l)) {
				in = false
			} else {
				blank = true
				in = !strings.Contains(l, "</hc>")
			}
		} else if loc := reHcOpen.FindStringIndex(l); loc != nil {
			blank = true
			in = !strings.Contains(l[loc[1]:], "</hc>")
		}
		if blank {
			if out == nil {
				out = append([]string(nil), lines...)
			}
			out[i] = ""
		}
	}
	if out == nil {
		return lines
	}
	return out
}
