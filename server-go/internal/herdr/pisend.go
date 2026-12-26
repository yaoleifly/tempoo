package herdr

import (
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Messages pi loses (Discord: 8ugMak1r, postmortem 499).
//
// pi before 0.78.0 takes a message out of its input box and drops it when it
// comes while it isn't listening: as it starts (its extensions still load),
// before a turn it took runs, and while it waits to try a failed one again.
// Nothing is drawn, nothing runs; the text is left only in its history (the
// up arrow). And pi of any version swaps its input box just after it first
// reports, which loses a paste on its way.

const (
	// piFreshMS is how long after agent.start a first message still waits
	// for pi's input box; piReadyMS at most, piStillMS with nothing moving.
	piFreshMS = 15_000
	piReadyMS = 8_000
	piStillMS = 800
	// piDropMS is how long a message is given to show up (on top of what hc
	// gave it to start) before it counts as dropped; piPollMS between looks.
	piDropMS = 1_500
	piPollMS = 300
	// piBackLines is how far back pi's terminal is read.
	piBackLines = 5_000
	// piMarkLen is how much of a message's first line is looked for.
	piMarkLen = 24
)

// PiDroppedMessage is not_submitted's message for a message pi dropped.
const PiDroppedMessage = "pi took the message out of its input box but didn't start on it. Send it again."

var (
	piOldHeader = lazyre.New(`\bpi v(\d+)\.(\d+)\.\d+`)
	piNewHeader = lazyre.New(`[▀-▟]\s+v(\d+)\.(\d+)\.\d+`)
	piSpinner   = lazyre.New(`^\s*[⠀-⣿]\s`)
	piRetrying  = lazyre.New(`(?m)^\s*[⠀-⣿] Retrying \(\d+/\d+\)`)
	// piRuleRow is a ruleRow, or the one pi 1.x draws its spinner in
	// ("── ⠋ Working... ─────"); Node's piComposer knows the first only.
	piRuleRow = lazyre.New(`^[` + jsSpace + `]*(?:─{3,}|─{1,2} [⠀-⣿] .*─{3,}$)`)
)

// piKeepsEarly is whether the pi whose terminal text this is keeps a message
// it isn't ready for (0.78.0 on), by the version it prints as it starts;
// known false when that isn't there any more.
func piKeepsEarly(text string) (keeps, known bool) {
	at := -1
	var major, minor string
	for _, re := range []*lazyre.Regexp{piOldHeader, piNewHeader} {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if m[0] > at {
				at, major, minor = m[0], text[m[2]:m[3]], text[m[4]:m[5]]
			}
		}
	}
	if at < 0 {
		return false, false
	}
	return major != "0" || jsonx.ToNumber(minor) >= 78, true
}

// piTalk is the rows above pi's input box that say something, without its
// spinner's; ok false when the screen shows no such box.
func piTalk(screen string) (rows []string, box string, ok bool) {
	box, ok = PiComposer(screen)
	if !ok {
		return nil, "", false
	}
	all := crlf.Split(screen, -1)
	rules := 0
	for i := len(all) - 1; i >= 0; i-- {
		if piRuleRow.MatchString(trimEndJS(all[i])) {
			rules++
			continue
		}
		if rules < 2 {
			continue
		}
		if row := jsonx.TrimJS(all[i]); row != "" {
			rows = append(rows, row)
		}
	}
	return rows, box, true
}

// piUntouched is whether nothing was drawn above pi's input box from one
// screen to the next, and the box is empty: a message sent between them left
// no trace. The box's own height moves rows out at the top, so the shorter
// of the two is compared; a spinner that stopped is no trace either.
func piUntouched(before, after string) bool {
	was, _, ok := piTalk(before)
	if !ok {
		return false
	}
	now, box, ok := piTalk(after)
	if !ok || box != "" {
		return false
	}
	still := was[:0:0]
	for _, row := range was {
		if !piSpinner.MatchString(row) {
			still = append(still, row)
		}
	}
	n := min(len(still), len(now))
	if n == 0 {
		return len(still) == len(now)
	}
	// Bottom row first (piTalk).
	return strings.Join(still[:n], "\n") == strings.Join(now[:n], "\n")
}

// piReady waits, before the first message to a pi agent.start just brought
// up, for its input box to be there and still.
func (s *CoreSource) piReady(address string, timeout time.Duration) (string, bool) {
	s.typing.mu.Lock()
	at, fresh := s.typing.startedAt[address]
	delete(s.typing.startedAt, address)
	s.typing.mu.Unlock()
	if !fresh || s.now()-at > piFreshMS {
		return "", false
	}
	from := s.now()
	last, since := "", from
	for {
		screen, ok := s.readText(address, timeout)
		if !ok {
			return "", false
		}
		if screen != last {
			last, since = screen, s.now()
		}
		if WaitsOnPerson(screen) || PickerOpen(screen) {
			return screen, true
		}
		if _, box := PiComposer(screen); box && s.now()-since >= piStillMS {
			return screen, true
		}
		if s.now()-from >= piReadyMS {
			return screen, true
		}
		s.sleep(enterPollMS)
	}
}

// piMark is what a message is looked for by: the letters and digits its
// first line that has any begins with, which neither wrapping nor markdown
// changes. "" when there are none.
func piMark(text string) string {
	for _, line := range lineBreak.Split(text, -1) {
		if m := piLetters(line); len(m) > 0 {
			return string(m[:min(len(m), piMarkLen)])
		}
	}
	return ""
}

func piLetters(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

// piSend follows one message into a pi.
type piSend struct {
	s       *CoreSource
	address string
	text    string
	timeout time.Duration
	io      SubmitIO
	// before is the screen as the message was sent, "" when unread.
	before string
	// drops: a pi known to drop what it isn't ready for. mark is what the
	// message is looked for by, and marks how often it was there before.
	drops bool
	mark  string
	marks int
}

// back is the terminal's text far back; ok false when it can't be read, or
// there is so much that rows leave it at the top.
func (m *piSend) back() (string, bool) {
	r, err := m.s.client.Call("terminal.read", obj("terminal", m.address, "lines", float64(piBackLines)), m.timeout)
	if err != nil {
		return "", false
	}
	text, ok := strAt(objOf(r), "text")
	return text, ok && strings.Count(text, "\n") < piBackLines-200
}

// piSending readies the look at what becomes of text, just before it is
// sent to the pi on term.
func (s *CoreSource) piSending(address, text, before string, term *jsonx.Object, io SubmitIO, timeout time.Duration) *piSend {
	m := &piSend{s: s, address: address, text: text, timeout: timeout, io: io, before: before, mark: piMark(text)}
	pid := jsonx.ToNumber(val(objOf(term.Val("foreground")), "pid"))
	s.typing.mu.Lock()
	keeper := s.typing.piKeepers[address] == pid
	s.typing.mu.Unlock()
	if keeper || m.mark == "" {
		return m
	}
	all, ok := m.back()
	if !ok {
		return m
	}
	keeps, known := piKeepsEarly(all)
	if keeps {
		s.typing.mu.Lock()
		s.typing.piKeepers[address] = pid
		s.typing.mu.Unlock()
	}
	m.drops = known && !keeps
	m.marks = strings.Count(string(piLetters(all)), m.mark)
	return m
}

// landed is whether the message shows in pi's talk, or waits in its box or
// its queue, within piDropMS. What can't be told counts as landed: a message
// sent twice is no better.
func (m *piSend) landed() bool {
	for waited := 0; ; waited += piPollMS {
		all, ok := m.back()
		if !ok || strings.Count(string(piLetters(all)), m.mark) != m.marks {
			return true
		}
		if waited >= piDropMS {
			return false
		}
		m.s.sleep(piPollMS)
	}
}

// untouched is whether pi's screen stays as it was for piDropMS.
func (m *piSend) untouched() bool {
	for waited := 0; ; waited += piPollMS {
		screen, ok := m.s.readText(m.address, m.timeout)
		if !ok || !piUntouched(m.before, screen) {
			return false
		}
		if waited >= piDropMS {
			return true
		}
		m.s.sleep(piPollMS)
	}
}

// retryOver waits, at most piReadyMS, while pi waits to try a failed request
// again: it would drop the message a second time. The turn that follows
// takes it.
func (m *piSend) retryOver() {
	for waited := 0; waited < piReadyMS; waited += enterPollMS {
		screen, ok := m.s.readText(m.address, m.timeout)
		if !ok || !piRetrying.MatchString(screen) {
			return
		}
		m.s.sleep(enterPollMS)
	}
}

// went is agent.prompt's answer once hc has sent the message: sent, unless
// pi dropped it. A pi known to drop messages gets it once more; of another
// whose screen it left as it was, the caller hears that it didn't go.
func (m *piSend) went(sent any) (any, error) {
	started := val(objOf(sent), "started")
	dropped := &RPCError{Code: "not_submitted", Message: PiDroppedMessage}
	if !m.drops {
		s := m.s
		s.typing.mu.Lock()
		_, keeper := s.typing.piKeepers[m.address]
		s.typing.mu.Unlock()
		if started == false && !keeper && m.before != "" && m.untouched() {
			return nil, dropped
		}
		return sent, nil
	}
	// A turn that began may be the one pi was about to try again, not this
	// message's: only then is it looked for all the same.
	if started == true && !piWaiting(m.before) {
		return sent, nil
	}
	if m.landed() {
		return sent, nil
	}
	m.retryOver()
	again, err := m.s.client.Call("terminal.send", obj("terminal", m.address, "text", m.text), m.timeout)
	if err != nil {
		return nil, err
	}
	if val(objOf(again), "started") != true {
		if _, err := EnsureSubmitted(m.io, m.text, 0); err != nil {
			return nil, err
		}
	}
	if !m.landed() {
		return nil, dropped
	}
	return withStarted(again), nil
}

// piWaiting is whether pi's screen shows its spinner: it is busy with
// something (a retry it waits for), though no turn runs.
func piWaiting(screen string) bool {
	for _, row := range crlf.Split(screen, -1) {
		if piSpinner.MatchString(row) {
			return true
		}
	}
	return false
}
