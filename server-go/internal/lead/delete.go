package lead

import (
	"context"
	"slices"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ChildDeleter is an optional Host extension: a thread's own chat is deleted
// as from the sidebar: an Alma chat into Recently Deleted, a herdr chat
// closed with the agent's record of the session kept. A chat that is gone
// already is no error. It is called without the service's lock held.
type ChildDeleter interface {
	DeleteLeadChild(ctx context.Context, p *Ref) error
}

// Delete takes a thread off its lead for good and deletes its chat
// (X: @T_t__biu); archiving keeps both.
func (s *Service) Delete(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	d, ok := s.host().(ChildDeleter)
	if !ok {
		return nil, errf(501, "threads can't be deleted here")
	}
	s.lock()
	l, err := s.leadFor(b, "child")
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	c, err := s.childOf(l, b.Val("child"))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	// Off the lead first: its chat closing is the user's doing, not a stop
	// the lead is told of.
	at := slices.Index(l.Children, c)
	l.LastN = max(l.LastN, c.N)
	l.Children = slices.Concat(l.Children[:at], l.Children[at+1:])
	owed := s.unqueue(l.Ref, c.Ref)
	l.Updated = s.now()
	s.save()
	leadRef := l.Ref
	s.changed(leadRef, c.Ref)
	s.mu.Unlock()

	if p := ParseRef(c.Ref); p != nil {
		if err := d.DeleteLeadChild(ctx, p); err != nil {
			s.lock()
			defer s.mu.Unlock()
			if l := s.leads[leadRef]; l != nil && !slices.ContainsFunc(l.Children, func(x *childRec) bool { return x.Ref == c.Ref }) {
				if owed {
					c.Owed, c.ReportedState = false, "" // told at the next look
				}
				l.Children = slices.Insert(l.Children, min(at, len(l.Children)), c)
				s.save()
				s.changed(leadRef, c.Ref)
			}
			return nil, err
		}
	}
	s.lock()
	defer s.mu.Unlock()
	delete(s.live, c.Ref)
	delete(s.woken, c.Ref)
	delete(s.lastPolled, c.Ref)
	out := jsonx.NewObject()
	out.Set("ok", true)
	return out, nil
}

// unqueue takes a thread's stop out of what a lead is still to be told, and
// says whether it was in there; s.mu held.
func (s *Service) unqueue(leadRef, ref string) bool {
	pend := s.pending[leadRef]
	if pend == nil || !pend.has(ref) {
		return false
	}
	pend.refs = slices.DeleteFunc(slices.Clone(pend.refs), func(r string) bool { return r == ref })
	if len(pend.refs) == 0 {
		s.dropPending(leadRef)
	}
	return true
}
