package lead

import (
	"slices"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A lead that is held is one the user stopped together with everybody under
// it (legion's Stop). Nothing Alma has to tell it wakes it: the reports and
// notes for it wait in their queues, no pull request sends a thread back to
// work, and what the lead itself runs (`alma lead spawn`, `alma lead send`)
// is refused, so a turn that was still ending can't start the work again.
// What the user sends to a thread goes through. Kept on disk: a stop that
// a restart forgot would be no stop.

// heldText is the lead's own command refused while it is held.
const heldText = "the user stopped this work, and everybody in it. Start nobody and send nothing on your own. When the user asks you to carry on, run `alma legion resume` first"

// Hold holds a lead until LetGo.
func (s *Service) Hold(ref string) {
	s.lock()
	l := s.leads[ref]
	if l == nil || l.Held {
		s.mu.Unlock()
		return
	}
	l.Held = true
	s.save()
	s.mu.Unlock()
	s.changed(ref)
}

// LetGo lets a held lead go on. known says of a thread that its stop is no
// news to the lead (the caller tells it itself): that one isn't reported.
// nil: every stop that waits is reported.
func (s *Service) LetGo(ref string, known func(childRef string) bool) {
	s.lock()
	l := s.leads[ref]
	if l == nil || !l.Held {
		s.mu.Unlock()
		return
	}
	l.Held = false
	if known != nil {
		s.forget(l, known)
	}
	s.save()
	s.mu.Unlock()
	s.changed(ref)
}

// Held is whether a lead is held.
func (s *Service) Held(ref string) bool {
	s.lock()
	defer s.mu.Unlock()
	l := s.leads[ref]
	return l != nil && l.Held
}

// forget takes threads' queued stops off a lead's reports; s.mu held.
func (s *Service) forget(l *leadRec, known func(string) bool) {
	pend := s.pending[l.Ref]
	if pend == nil {
		return
	}
	for _, c := range l.Children {
		if pend.has(c.Ref) && known(c.Ref) {
			c.Owed = false
		}
	}
	pend.refs = slices.DeleteFunc(pend.refs, known)
	if len(pend.refs) == 0 {
		s.dropPending(l.Ref)
	}
}

// refuseHeld is the refusal of a held lead's own command: b.self is the
// conversation the command runs in (bin/alma). s.mu held.
func (l *leadRec) refuseHeld(b *jsonx.Object) error {
	if l.Held && str(b.Val("self")) == l.Ref {
		return errf(409, "%s", heldText)
	}
	return nil
}
