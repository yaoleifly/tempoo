package herdr

import (
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Codex 0.180 lets one program at a time write a conversation. Opened while
// the ChatGPT desktop app (or another Codex) has it, the terminal shows what
// was said up to then and, where the input box was:
//
//	🔒  This conversation is open in another app              r to retry
//	Close it there and press R to continue here.
//
// It never looks again by itself, and single letters are commands there: a
// message typed into it forked the conversation (f) and quit Codex (q)
// (X: @elespitter). So before a message goes in, R is pressed for the
// person; while the other app still has the conversation nothing is typed.

// HeldElsewhereCode is the error's code.
const HeldElsewhereCode = "open_elsewhere"

// HeldElsewhereMessage is its message.
const HeldElsewhereMessage = "This conversation is open in another app, such as ChatGPT on that computer, so Codex can't write to it here. Close it there, then send again."

const (
	// heldAskMS is how long Codex is given to open the conversation after R.
	heldAskMS  = 5_000
	heldPollMS = 200
)

var (
	heldNote   = lazyre.New(`🔒\s*This conversation is open in another app\b.*?\bClose it there and press R to continue here\.`)
	codexInput = lazyre.New(`(?m)^[ \t]*[❯›>](?:[ \t]|$)`)
	blanks     = lazyre.New(`\s+`)
)

// screenFoot is the last n rows of a screen with anything on them, top first.
func screenFoot(screen string, n int) []string {
	rows := BlankHcNotes(crlf.Split(screen, -1))
	var foot []string
	for i := len(rows) - 1; i >= 0 && len(foot) < n; i-- {
		if strings.TrimSpace(rows[i]) != "" {
			foot = append(foot, rows[i])
		}
	}
	slices.Reverse(foot)
	return foot
}

// HeldElsewhere: Codex shows, in place of its input box, that another app
// has the conversation. Only at the foot of the screen, with no input box
// under it: the words may be in the conversation too.
func HeldElsewhere(screen string) bool {
	foot := screenFoot(screen, 12)
	for i := len(foot) - 1; i >= 0; i-- {
		if strings.Contains(foot[i], "🔒") {
			tail := strings.Join(foot[i:], "\n")
			return !codexInput.MatchString(tail) && heldNote.MatchString(blanks.ReplaceAllString(tail, " "))
		}
	}
	return false
}

// takeOver presses R while screen says another app has the conversation,
// and waits for Codex to open it. The screen after; an error when it is
// still held, so nothing may be typed.
func takeOver(screen string, press func() error, read func() (string, bool), sleep func(ms int)) (string, error) {
	if !HeldElsewhere(screen) {
		return screen, nil
	}
	if err := press(); err != nil {
		return screen, err
	}
	for waited := 0; waited < heldAskMS; waited += heldPollMS {
		sleep(heldPollMS)
		// Until the box is there, Codex draws neither it nor the note.
		if after, ok := read(); ok && !HeldElsewhere(after) && codexInput.MatchString(strings.Join(screenFoot(after, 12), "\n")) {
			return after, nil
		}
	}
	return screen, &RPCError{Code: HeldElsewhereCode, Message: HeldElsewhereMessage}
}

// takeOver is takeOver on one of Herdr Core's terminals.
func (s *CoreSource) takeOver(address, screen string, t *jsonx.Object, timeout time.Duration) (string, error) {
	return takeOver(screen,
		func() error { return s.typeInto(address, "r", t) },
		func() (string, bool) { return s.readText(address, timeout) },
		s.sleep)
}
