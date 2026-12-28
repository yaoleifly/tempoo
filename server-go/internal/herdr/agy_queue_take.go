package herdr

import (
	"log"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// agy's part of taking a queue back (queue_take.go). ↑ in its empty input box
// puts every message that waits in there, one under the other, and the agent
// works on. Nothing but the screen says so, and with nothing waiting ↑ brings
// up the last message sent instead. The two are told apart by the chat above
// the box: messages agy took in stand there as one, "> First extra…", and
// those it gave back don't.

// agyBox is the rows of text in the input box at the bottom of an agy screen
// and the rows above it; ok is false when none shows.
func agyBox(screen string) (box, above []string, ok bool) {
	lines := crlf.Split(screen, -1)
	top, bottom := agyBoxEdges(lines)
	if top < 0 || top+1 >= bottom || !strings.HasPrefix(strings.TrimSpace(lines[top+1]), ">") {
		return nil, nil, false
	}
	box = append(box, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[top+1]), ">")))
	for _, l := range lines[top+2 : bottom] {
		box = append(box, strings.TrimSpace(l))
	}
	for len(box) > 0 && box[len(box)-1] == "" {
		box = box[:len(box)-1]
	}
	return box, BlankHcNotes(lines[:top]), true
}

// agyTakenIn is how many of the messages in the rows of an agy chat begin as
// text does, and whether the last one is such a message.
func agyTakenIn(rows []string, text string) (n int, last bool) {
	text = strings.TrimLeft(text, string(herdrtranscript.PlainMark))
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	first = strings.Join(strings.Fields(first), " ")
	for _, l := range rows {
		row, is := strings.CutPrefix(l, "> ")
		if !is {
			continue
		}
		// A long line goes on in the row under it.
		row = strings.Join(strings.Fields(strings.TrimLeft(row, string(herdrtranscript.PlainMark))), " ")
		if last = row != "" && strings.HasPrefix(first, row); last {
			n++
		}
	}
	return n, last
}

// bareText is s without its blanks: what a screen's own line breaks leave.
func bareText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == herdrtranscript.PlainMark {
			return -1
		}
		return r
	}, s)
}

// agyHolds is whether the rows of an input box are the text words. A box too
// full for the screen starts with "↑ 40 more lines".
func agyHolds(box []string, words string) bool {
	if len(box) == 0 {
		return false
	}
	if agyMoreLines.MatchString(box[0]) {
		rest := bareText(strings.Join(box[1:], ""))
		return rest != "" && strings.HasSuffix(bareText(words), rest)
	}
	return bareText(strings.Join(box, "")) == bareText(words)
}

func (r *Runtime) takeAgyQueue(pane string) ([]string, error) {
	// clearBox empties the input box. ↑ leaves the caret on the first line and
	// typing at the end, so the keys clear both ways: ⌃U up to the caret, ⌃K
	// from it. Esc would stop the agent.
	clearBox := func(sc string, lines int) error {
		for range 4 {
			box, _, ok := agyBox(sc)
			if !ok || len(box) == 0 {
				return nil
			}
			n := 2*max(lines, len(box)) + 4
			if _, err := r.Calls.Call("pane.send_text", obj("pane_id", pane, "text", strings.Repeat("\x15", n)+strings.Repeat("\x0b", n)), queueTakeCall); err != nil {
				return err
			}
			r.Calls.pause(120)
			var err error
			if sc, err = r.paneScreen(pane); err != nil {
				return err
			}
		}
		return errQueueKept
	}

	sc, err := r.paneScreen(pane)
	if err != nil {
		return nil, err
	}
	q, ok := AgyQueuedOn(sc, r.agyQueue.askedOf(pane))
	if !ok || WaitsOnPerson(sc) || PickerOpen(sc) {
		return nil, errQueueBlocked
	}
	if len(q) == 0 {
		return nil, errQueueTaken
	}
	if !q[0].Editable {
		return nil, &RPCError{Code: "queue_cut", Message: "the waiting messages can't be read whole"}
	}
	var words []string
	for _, m := range q {
		words = append(words, m.Text)
	}
	all := strings.Join(words, "\n")
	lines := strings.Count(all, "\n") + 1

	// ↑ in a draft only moves the caret. The draft goes, as it does for a
	// message sent from here.
	if err := clearBox(sc, 0); err != nil {
		return nil, err
	}
	if sc, err = r.paneScreen(pane); err != nil {
		return nil, err
	}
	if q, ok = AgyQueuedOn(sc, nil); ok && len(q) == 0 {
		return nil, errQueueTaken // meanwhile
	}
	_, above, _ := agyBox(sc)
	had, wasLast := agyTakenIn(above, words[0])
	if _, err := r.Calls.Call("pane.send_keys", obj("pane_id", pane, "keys", []any{"up"}), queueTakeCall); err != nil {
		return nil, err
	}

	var box []string
	given := false
	for waited := 0; waited < queueTakeWait && !given; waited += queueTakeStep {
		r.Calls.pause(queueTakeStep)
		now, err := r.paneScreen(pane)
		if err != nil {
			continue
		}
		b, up, ok := agyBox(now)
		if !ok {
			continue
		}
		sc, box, above = now, b, up
		// The rows go and the words come in one drawing; ↑ on an empty queue
		// fills the box too.
		waiting, _ := AgyQueuedOn(now, nil)
		given = len(box) > 0 && len(waiting) == 0
	}
	n, isLast := agyTakenIn(above, words[0])
	taken := n > had || (isLast && !wasLast)
	if err := clearBox(sc, lines); err != nil {
		log.Printf("[herdr] emptying %s's input box failed: %v", pane, err)
	}
	r.agyQueue.took(pane, r.o.Now())
	switch {
	case taken:
		return nil, errQueueTaken
	case !given:
		return nil, errQueueKept
	case agyHolds(box, all):
		return words, nil
	}
	// Other words than the ones known by a line's beginning: those in the box
	// are what waited, unless it shows only the last of them, or a mark in
	// place of what was pasted.
	if agyMoreLines.MatchString(box[0]) || agyPasteMark.MatchString(strings.Join(box, "\n")) {
		return words, nil
	}
	return []string{strings.Join(box, "\n")}, nil
}
