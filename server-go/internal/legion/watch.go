package legion

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// An operation runs on its commander's turns: each message to it (a member
// done, the user's answer) is one turn, and between them nothing moves.
// When a turn ended without starting the next piece, no further message
// came and the operation stood still until the user noticed (postmortem
// 606). So an operation nobody works on is noticed here: its commander is
// told to carry on, a few times, and then the user is told.

const (
	// stallMs is how long an open operation may stand still.
	stallMs = 3 * 60_000
	// stallRepeatMs is the wait between one nudge and the next.
	stallRepeatMs = 5 * 60_000
	// stallMax is how many nudges go out before the user is told.
	stallMax = 3
	// stallOldMs: an operation still for longer was left, not stuck.
	stallOldMs = 24 * 3600_000
	// watchEveryMs is how often a quiet commander's state is read.
	watchEveryMs = 20_000
	// quietMinutes is how long a member may work without a word.
	quietMinutes = 30
	// startMinutes is how long a member may take to start.
	startMinutes = 5
	// tellKeepMs is how long a message waits for a commander whose
	// operation is over.
	tellKeepMs = 24 * 3600_000
	// taskMax is how much of a task an operation keeps: at 4000 the end of
	// a long instruction, where its limits often stand, was cut off.
	taskMax = 20_000
	// ordersTask is how much of the task goes with the orders.
	ordersTask = 1500
)

// Stall is how often an operation that stands still has been nudged since
// something last happened in it.
type Stall struct {
	Count int   `json:"count"`
	At    int64 `json:"at,omitempty"`
	// Mark is the last thing that happened when Count was started.
	Mark int64 `json:"mark,omitempty"`
}

// watching is what the watch remembers between ticks only.
type watching struct {
	checked, since int64
}

func openAsk(op *Op, f func(*Ask) bool) *Ask {
	for _, a := range op.Asks {
		if a.AnsweredAt == nil && f(a) {
			return a
		}
	}
	return nil
}

// closeAsk ends a question that no longer needs the user.
func (s *Service) closeAsk(a *Ask, answer string) {
	now := s.now()
	a.AnsweredAt = &now
	if a.Answer == nil {
		a.Answer = &answer
	}
}

func isStall(a *Ask) bool { return a.Kind == "stall" }

// briefingWaits is whether a filed plan waits for the user's go.
func briefingWaits(op *Op) bool { return op.Phase == "briefing" && len(op.Rounds) > 0 }

// lastMove is when something last happened in an operation, the watch's
// own question aside.
func lastMove(op *Op) int64 {
	at := op.StartedAt
	for i := len(op.Feed) - 1; i >= 0; i-- {
		f := op.Feed[i]
		if f.Kind == "ask" && f.Ask != "" && slices.ContainsFunc(op.Asks, func(a *Ask) bool { return a.ID == f.Ask && isStall(a) }) {
			continue
		}
		at = max(at, f.At)
		break
	}
	for _, m := range op.Members {
		if n := len(m.Segments); n > 0 {
			at = max(at, m.Segments[n-1].From)
			if to := m.Segments[n-1].To; to != nil {
				at = max(at, *to)
			}
		}
	}
	return at
}

func anyoneLive(op *Op) bool {
	return slices.ContainsFunc(op.Members, func(m *Member) bool { return slices.Contains(liveStates, m.State) })
}

// watchCommander nudges the commander of an operation that stands still;
// true when the operation changed. s.mu held, let go of while the
// commander's state is read.
func (s *Service) watchCommander(ctx context.Context, op *Op) bool {
	if s.host.LeadState == nil || s.host.Tell == nil {
		return false
	}
	w := s.watched[op.ID]
	if w == nil {
		w = &watching{}
		s.watched[op.ID] = w
	}
	still := func() bool {
		return op.State == "active" && op.Members != nil && !op.Paused && !briefingWaits(op) && !s.debriefing[op.ID] &&
			!anyoneLive(op) && len(s.pendingTells(op.Lead)) == 0 &&
			openAsk(op, func(a *Ask) bool { return !isStall(a) }) == nil && s.now()-lastMove(op) < stallOldMs
	}
	awake := func() bool {
		w.since = 0
		if a := openAsk(op, isStall); a != nil && (anyoneLive(op) || op.Paused) {
			s.closeAsk(a, "")
			return true
		}
		return false
	}
	if !still() {
		return awake()
	}
	now := s.now()
	if now-w.checked < watchEveryMs {
		return false
	}
	w.checked = now
	state, ok := "", false
	lead := op.Lead
	s.unlocked(func() { state, ok = s.host.LeadState(ctx, lead) })
	if !still() {
		return awake()
	}
	if !ok || !slices.Contains([]string{"idle", "done", "error", "stopped", "missing"}, state) {
		// At work, or not to be told from here.
		w.since = 0
		if a := openAsk(op, isStall); a != nil && ok && (state == "working" || state == "starting") {
			s.closeAsk(a, "")
			return true
		}
		return false
	}
	now = s.now()
	if w.since == 0 {
		w.since = now
	}
	st := op.Stall
	if move := lastMove(op); st == nil || move > st.Mark {
		st = &Stall{Mark: move}
	}
	if st.Count > stallMax || openAsk(op, isStall) != nil {
		return false // the user knows
	}
	wait, users := int64(stallMs), state == "stopped" || state == "missing"
	if users {
		wait = stallRepeatMs
	}
	if now-w.since < wait || (st.Count > 0 && now-st.At < stallRepeatMs) {
		return false
	}
	op.Stall = st
	st.At = now
	if users || st.Count == stallMax {
		// Stopped by hand is not nudged over the user's head.
		st.Count = stallMax + 1
		text := "The squad stands still: nobody is at work and the commander has stopped."
		switch state {
		case "missing":
			text = "The squad stands still: nobody is at work and the commander's chat is gone."
		case "stopped":
		default:
			text = "The squad stands still: nobody is at work and the commander did not carry on after " + strconv.Itoa(stallMax) + " messages."
		}
		s.addAsk(op, askIn{from: s.commanderOf(op), text: text, kind: "stall"})
		return true
	}
	st.Count++
	s.tell(op, s.stallText(op, state, now-lastMove(op)))
	return true
}

// stallText tells a commander its operation stands still and what is next.
func (s *Service) stallText(op *Op, state string, still int64) string {
	var b strings.Builder
	b.WriteString("The operation stands still: it is not over, nobody in the squad is at work, and nothing has happened for " + minutesText(still) + ".")
	if state == "error" {
		b.WriteString(" Your last turn ended in an error.")
	}
	var who []string
	for _, m := range op.Members {
		if m.Role == "cmd" {
			continue
		}
		st := m.State
		if st == "" || st == "pending" {
			st = "not started"
		}
		who = append(who, titleCase(m.Callsign)+" "+st)
	}
	if len(who) > 0 {
		b.WriteString(" Members: " + strings.Join(who, ", ") + ".")
	}
	b.WriteString("\nNext: ")
	switch {
	case op.Phase == "briefing":
		b.WriteString("there is no plan yet; file it (`alma legion plan --file -`).")
	case len(op.Rounds) == 0:
		b.WriteString("start the members the task needs (`alma legion spawn <callsign> \"<its piece>\"`), or debrief if the work is in (`alma legion debrief`).")
	case op.Round == 0:
		b.WriteString("the plan is filed; start round 1 (`alma legion go`).")
	case op.Round < len(op.Rounds):
		b.WriteString("round " + strconv.Itoa(op.Round) + " of " + strconv.Itoa(len(op.Rounds)) + " was the last one started. If its work is in, start the next one (`alma legion go`); if something is missing, send it back (`alma lead send <n>`).")
	default:
		b.WriteString("that was the last round. Check the work against the task, send back what is missing (`alma lead send <n>`), then debrief (`alma legion debrief`).")
	}
	b.WriteString("\nCarry on now, without waiting to be asked. If only the user can decide something, ask them with `alma legion ask me \"<question>\"`: a question left in this conversation reaches nobody. If a command of yours is still running, wait for it.")
	if x := s.squadOf(op); x != nil {
		b.WriteString("\nThe standing orders still hold:\n" + bullets(standingOrders(x.Orders, almaLed(op.Lead))))
	}
	return b.String()
}

// OrdersFor is what the commander of an operation is told again and again
// while it is on: the first message has it once, and a long conversation
// is cut down to a summary without it. "" for a conversation that commands
// none.
func (s *Service) OrdersFor(ref string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, op := range s.st.Ops {
		if op.State != "active" || op.Lead != ref {
			continue
		}
		x := s.squadOf(op)
		if x == nil {
			return ""
		}
		where := "no plan filed yet"
		if n := len(op.Rounds); n > 0 {
			where = "round " + strconv.Itoa(op.Round) + " of " + strconv.Itoa(n)
		}
		goesOn := "\nThe operation is on until `alma legion debrief`: end no turn with work left and nobody at it."
		if op.stopped() {
			where += ", stopped by the user"
			goesOn = "\nThe user stopped the operation, and everybody in it: nobody works, and you start nobody and send nothing. If what they say now asks for work on it, run `alma legion resume` first, then do it; if it is only a question, answer it and leave the operation stopped."
		} else if op.Paused {
			where += ", paused"
		}
		asked := ""
		for _, a := range op.Asks {
			if a.AnsweredAt == nil && inWords(a) && !isStall(a) {
				asked += "\n- " + a.ID + ": " + cut(a.Text, 200)
			}
		}
		if asked != "" {
			asked = "\nYour questions still open with the user. If they have answered one in this conversation, close it (`alma legion answered <id> \"<their answer>\"`), or it goes on asking them:" + asked
		}
		return "<legion-orders>\nYou command the squad " + x.Name + " (" + where + "). The task, in the user's words; keep to every limit it sets:\n" + cut(op.Task, ordersTask) +
			"\nStanding orders, for the whole operation:\n" + bullets(standingOrders(x.Orders, almaLed(op.Lead))) + asked +
			goesOn + "\n</legion-orders>"
	}
	return ""
}

// watchMembers tells the commander of a member that has not started, or
// has worked for long without a word: once for each stretch of work. A
// hung member kept its operation waiting for good.
func (s *Service) watchMembers(op *Op) bool {
	if op.Paused || s.host.Tell == nil {
		return false
	}
	now := s.now()
	told := false
	for _, m := range op.Members {
		if m.Role == "cmd" || (m.State != "working" && m.State != "starting") || len(m.Segments) == 0 {
			continue
		}
		seg := m.Segments[len(m.Segments)-1]
		key := m.State + ":" + strconv.FormatInt(seg.From, 10)
		if seg.To != nil || m.QuietTold == key {
			continue
		}
		last, limit := seg.From, float64(startMinutes)
		if m.State == "working" {
			limit = max(quietMinutes, 2*float64(estOf(op, m)))
			for _, f := range op.Feed {
				if f.Who == m.Callsign {
					last = max(last, f.At)
				}
			}
		}
		if float64(now-last) < limit*60_000 || now-last > stallOldMs {
			continue
		}
		m.QuietTold = key
		told = true
		name, n := titleCase(m.Callsign), "<n>"
		if m.N > 0 {
			n = strconv.Itoa(m.N)
		}
		if m.State == "starting" {
			s.tell(op, name+" was asked to start "+minutesText(now-last)+" ago and has not. See what its conversation waits for (`alma lead read "+n+"`) and send it on, or give its piece to someone else.")
			continue
		}
		s.tell(op, name+" has been at work for "+minutesText(now-last)+" without a word. Look at what it is doing (`alma lead read "+n+"`). If it is getting on, leave it; if it hangs or waits for something that will not come, send it on (`alma lead send "+n+"`).")
	}
	return told
}

// estOf is the minutes the plan gives a member in this round.
func estOf(op *Op, m *Member) int {
	n := 0
	if r := op.Round; r > 0 && r <= len(op.Rounds) {
		for _, t := range op.Rounds[r-1].Tasks {
			if t.Callsign == m.Callsign {
				n += t.Est
			}
		}
	}
	return n
}

func minutesText(ms int64) string {
	n := max(1, ms/60_000)
	if n == 1 {
		return "1 minute"
	}
	if n >= 120 {
		return strconv.FormatInt(n/60, 10) + " hours"
	}
	return strconv.FormatInt(n, 10) + " minutes"
}
