package legion

import (
	"context"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Stop ends the turn of the commander and of every member at once, and
// keeps the operation still until the user lets it go on. A pause lets the
// members finish their step; the commander's own Stop button stopped the
// commander alone: the members worked on, and the first one to finish woke
// the commander, who sent the rest on (X: @GoodMan_Lee). The operation
// stays active, with its plan and its people; it is stopped on disk too, so
// a restart starts nothing.

// whyStop is Op.PausedWhy of an operation the user stopped.
const whyStop = "stop"

// Halt is somebody stopped in the middle of its work that has not worked
// since. It stays when the operation goes on: until it works again, its
// step is not done, whatever its conversation reads as.
type Halt struct {
	Ref string `json:"ref"`
	Who string `json:"who"` // "Rook", or "#4 Fix the login" for a thread that is no member
	// Down: seen at rest after the stop, so work seen later is new work.
	Down bool `json:"down,omitempty"`
}

const (
	stopTimeout = 30 * time.Second
	// stopAgain is when a stopped operation is looked over once more, for a
	// thread the commander was starting just as it was stopped.
	stopAgain = 3 * time.Second
)

func (op *Op) stopped() bool { return op.Paused && op.PausedWhy == whyStop }

func (op *Op) halt(ref string) *Halt {
	for _, h := range op.Halted {
		if h.Ref == ref {
			return h
		}
	}
	return nil
}

// StopOp is the user's stop of the whole operation. leadStopped: the
// commander's turn is stopped already (its own Stop button did that).
func (s *Service) StopOp(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	// Run by the commander itself: its turn is the one the command is in.
	own := str(b.Val("self")) == op.Lead
	s.stop(ctx, op, !own && b.Val("leadStopped") != true)
	return s.opView(op), nil
}

// LeadStopped is the user's Stop in a conversation: when it commands an
// operation, the operation stops with it.
func (s *Service) LeadStopped(ref string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, op := range s.st.Ops {
		if op.State == "active" && op.Members != nil && op.Lead == ref {
			s.stop(context.Background(), op, false)
			return
		}
	}
}

// stop holds the operation, then ends every turn in it; s.mu held.
func (s *Service) stop(ctx context.Context, op *Op, withLead bool) {
	if !op.stopped() {
		op.Paused, op.PausedWhy = true, whyStop
		s.feed(op, "pause", "", "", dataOf("paused", 1, "stop", 1), "")
	}
	s.save()
	lead := op.Lead
	if s.host.HoldLead != nil {
		s.unlocked(func() { s.host.HoldLead(lead) })
	}
	if s.host.StopTurn == nil {
		return
	}
	s.goBg(func() {
		known := s.stopTurns(ctx, op, withLead, nil)
		time.Sleep(s.stopAgain)
		s.stopTurns(ctx, op, false, known)
		s.Tick(ctx) // what everybody does now, without waiting for the clock
	})
}

// stopTurns ends the turns of everybody at work under op, the commander's
// with withLead, and answers the threads there are. With known, only a
// thread that is not in it is stopped: the user may have spoken to one
// since, and that one works for them.
func (s *Service) stopTurns(ctx context.Context, op *Op, withLead bool, known []string) []string {
	s.mu.Lock()
	lead := op.Lead
	s.mu.Unlock()
	var kids []LeadChild
	if s.host.LeadStatus != nil {
		kids, _ = s.host.LeadStatus(ctx, lead)
	}
	s.mu.Lock()
	if op.State != "active" || !op.stopped() {
		s.mu.Unlock()
		return nil
	}
	all, refs := []string{}, []string{}
	add := func(ref, who string) {
		if slices.Contains(all, ref) {
			return
		}
		all = append(all, ref)
		if known != nil && slices.Contains(known, ref) {
			return
		}
		refs = append(refs, ref)
		if h := op.halt(ref); h != nil {
			h.Down = false
		} else {
			op.Halted = append(op.Halted, &Halt{Ref: ref, Who: who})
		}
	}
	atRest := []string{}
	for _, c := range kids {
		if !slices.Contains(liveStates, memberState(c.State)) {
			atRest = append(atRest, c.Ref)
			continue
		}
		who := "#" + strconv.Itoa(c.N) + " " + cut(c.Title, 60)
		if m := memberAt(op, c.Ref); m != nil {
			if m.State == "withdrawn" {
				who = titleCase(m.Callsign) + " (withdrawn)"
			} else {
				who = titleCase(m.Callsign)
			}
		}
		add(c.Ref, who)
	}
	for _, m := range op.Members {
		// Not among the lead's threads (away, or not looked at yet).
		if m.Ref != "" && m.Ref != lead && slices.Contains(liveStates, m.State) && !slices.Contains(atRest, m.Ref) {
			add(m.Ref, titleCase(m.Callsign))
		}
	}
	s.save()
	s.mu.Unlock()
	if withLead {
		refs = append(refs, lead)
	}
	s.endTurns(ctx, refs)
	return append(all, atRest...)
}

// endTurns ends the turns of these conversations, all at the same time.
func (s *Service) endTurns(ctx context.Context, refs []string) {
	var wg sync.WaitGroup
	for _, ref := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, stopTimeout)
			defer cancel()
			if err := s.host.StopTurn(ctx, ref); err != nil {
				log.Printf("[legion] stop %s: %v", ref, err)
			}
		}()
	}
	wg.Wait()
}

func memberAt(op *Op, ref string) *Member {
	for _, m := range op.Members {
		if m.Ref == ref {
			return m
		}
	}
	return nil
}

// haltState is a thread's state with the user's stop in it: one stopped in
// the middle reads as done or idle, as a thread that finished does. Once it
// works again the stop is over; changed says so. s.mu held.
func (op *Op) haltState(ref, state string) (out string, changed bool) {
	h := op.halt(ref)
	if h == nil {
		return state, false
	}
	if slices.Contains(liveStates, state) {
		if h.Down {
			op.Halted = slices.DeleteFunc(op.Halted, func(x *Halt) bool { return x == h })
			return state, true
		}
		return state, false
	}
	changed = !h.Down
	h.Down = true
	if state == "done" || state == "idle" {
		state = "stopped"
	}
	return state, changed
}

// letGo lets a stopped operation's commander hear of things again. ended:
// the operation is over, and nothing in it is news any more. s.mu held.
func (s *Service) letGo(op *Op, ended bool) {
	if s.host.LetLeadGo == nil {
		return
	}
	lead, halted := op.Lead, []string{}
	for _, h := range op.Halted {
		halted = append(halted, h.Ref)
	}
	s.unlocked(func() {
		s.host.LetLeadGo(lead, func(ref string) bool { return ended || slices.Contains(halted, ref) })
	})
}

// resumeText is what the commander is told when a stopped operation goes on.
func resumeText(op *Op) string {
	if len(op.Halted) == 0 {
		return "The user lets the operation go on after stopping it. Nobody was stopped in the middle of a step: carry on from where it stands."
	}
	var who []string
	for _, h := range op.Halted {
		who = append(who, h.Who)
	}
	return "The user lets the operation go on after stopping it. Stopped in the middle of their step: " + strings.Join(who, ", ") +
		". Send each of them on (`alma lead send <thread> \"…\"`, by its number in `alma legion watch` or `alma lead status`) if its step is still wanted; their work so far is as they left it."
}
