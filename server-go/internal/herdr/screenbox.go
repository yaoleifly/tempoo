package herdr

// The parts of shared/lib/herdr/prompt.ts that core-status.ts reads a
// screen with: a HERDR Core note blanked (BlankHcNotes), and an agent's
// input box told from a dialog (InputBoxBelow and UnderInputBox, which are
// B88's inputBoxBelow and underInputBox). Golden-tested with core-status.ts
// (testdata/coreturn-golden.jsonl).

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	hcOpen = lazyre.New(`<hc(` + jsS + `[^>]*)?>`)
	hcRule = lazyre.New(`^[─━═]{3,}$`)
)

// BlankHcNotes is prompt.ts blankHcNotes: the rows of a HERDR Core note
// (`<hc>…</hc>`, which quotes another agent's screen) blanked; a note cut
// off by the input box ends at the box's rule.
func BlankHcNotes(lines []string) []string {
	var out []string
	inside := false
	for i, l := range lines {
		blank := false
		if inside {
			if hcRule.MatchString(strings.TrimFunc(l, isFrame)) {
				inside = false
			} else {
				blank = true
				inside = !strings.Contains(l, "</hc>")
			}
		} else if m := hcOpen.FindStringIndex(l); m != nil {
			blank = true
			inside = !strings.Contains(l[m[1]:], "</hc>")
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

// InputBoxBelow is prompt.ts inputBoxBelow: whether the agent's input box
// shows below row end.
func InputBoxBelow(lines []string, end int) bool { return inputBoxBelow(lines, end) }

// UnderInputBox is prompt.ts underInputBox: whether hint row h is the
// footer of the agent's input box.
func UnderInputBox(lines []string, h int) bool { return underInputBox(lines, h) }

// agyFooter is agy's footer when it gives no keys: "? for shortcuts", or
// "Press up to edit queued messages" while a message waits.
var agyFooter = lazyre.New(`^(\? for shortcuts|Press up to edit queued messages)\b`)

// InputBoxShows is prompt.ts inputBoxShows: whether the screen ends in the
// agent's input box, its footer under it ("esc to cancel" while agy works,
// "? for shortcuts" when it is idle), so no dialog is up: one takes the
// input box's place.
func InputBoxShows(screen string) bool {
	lines := BlankHcNotes(crlf.Split(screen, -1))
	if AgyApprovalRow(lines) >= 0 || OmpApprovalRow(lines) >= 0 {
		return false
	}
	h := hintRow(lines)
	if h < 0 {
		for i := len(lines) - 1; i >= 0; i-- {
			t := strings.TrimFunc(lines[i], isFrame)
			if t == "" {
				continue
			}
			if agyFooter.MatchString(t) {
				h = i
			}
			break
		}
	}
	return h >= 0 && underInputBox(lines, h)
}

// DialogShows: a dialog's keys stand where the agent's input box would be
// ("↑/↓ Navigate · enter Confirm" under agy's trust question), with no
// input box under or around them.
func DialogShows(screen string) bool {
	lines := BlankHcNotes(crlf.Split(screen, -1))
	if AgyApprovalRow(lines) >= 0 || OmpApprovalRow(lines) >= 0 {
		return true
	}
	h := hintRow(lines)
	return h >= 0 && !underInputBox(lines, h) && !inputBoxBelow(lines, h)
}

// agyApprovalKeys is the keys row of agy's approval panel for a subagent's
// call.
var agyApprovalKeys = lazyre.New(`^ctrl\+k approve\b.*\balt\+j manage\b`)

// AgyApprovalRow is prompt.ts agyApprovalRow: the keys row of agy's
// approval panel when one stands right over its input box, -1 otherwise. A
// subagent's call waits in a "┃" bar with the input box still up under it,
// so the box says nothing of a question then (X: @_Orion0o).
func AgyApprovalRow(lines []string) int {
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-40; i-- {
		if !strings.HasPrefix(strings.TrimLeftFunc(lines[i], jsonx.IsJSSpace), "┃") || !agyApprovalKeys.MatchString(strings.TrimFunc(lines[i], isFrame)) {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			t := strings.TrimFunc(lines[j], isFrame)
			if t == "" {
				continue
			}
			if isRule(t) {
				return i
			}
			return -1
		}
		return -1
	}
	return -1
}
