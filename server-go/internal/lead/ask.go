package lead

// ask.go: what a thread waits on the user for, shown and answered from the
// lead's panel (docs/lead.md, "Needs you"). An Alma chat's question or tool
// approval, or the choice on a coding agent's screen, all in one shape, so a
// client draws one card for the three.
//
// The answer is the user's. There is no `alma lead` command for it: a lead
// tells the user what its threads ask, it does not answer for them.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"math"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// AskOption is one choice. Kind is set where the client has its own words
// for it: allow_once, allow_always, deny (an approval's), text (the choice
// that takes your own words).
type AskOption struct {
	Label, Description, Kind string
	Checked                  bool
	// Num is the option's own number where it is answered by one (a screen's).
	Num int
}

// AskQuestion is one question; Multi takes several of Options, Custom takes
// words of the user's own, Secret hides them.
type AskQuestion struct {
	Header, Question      string
	Multi, Custom, Secret bool
	Options               []AskOption
}

// Ask is what a thread waits for. ID names it: the request's id, or the
// screen's text (ScreenAskID), so that an answer meant for one question is
// never given to the next.
type Ask struct {
	ID, Source string // question, approval, screen
	// Title is what it is about, Detail why, Code the command or the rows it
	// asks about, as they are.
	Title, Detail, Code string
	Danger              bool
	Questions           []AskQuestion
}

// AskAnswer answers one question: Selected are 1-based numbers of Options.
type AskAnswer struct {
	Selected []int
	Text     string
}

// ChildAsker is an optional Host extension: what a thread waits on its user
// for (nil when it can't be told), and the user's answer to it. AnswerChild
// is given the Ask as ChildAsk just returned it.
type ChildAsker interface {
	ChildAsk(ctx context.Context, p *Ref) (*Ask, error)
	AnswerChild(ctx context.Context, p *Ref, a *Ask, answers []AskAnswer) error
}

// answeredMs is how long a coding agent may still read as blocked after its
// choice was answered: herdr looks at the screen every few seconds.
const answeredMs = 8_000

const (
	remoteAskTTL = 10_000

	askTextMax = 4_000
	askCodeMax = 8_000
)

// ScreenAskID names a choice on a screen by what it says; not by where the
// cursor is or what is ticked, which move without it being another choice.
func ScreenAskID(a *Ask) string {
	var b strings.Builder
	for _, s := range []string{a.Title, a.Detail, a.Code} {
		b.WriteString(s)
		b.WriteByte(0)
	}
	for _, q := range a.Questions {
		b.WriteString(q.Question)
		b.WriteByte(0)
		for _, o := range q.Options {
			// A line of your own shows what was typed in it so far.
			if o.Kind != "text" {
				b.WriteString(o.Label)
			}
			b.WriteByte(1)
		}
	}
	sum := sha1.Sum([]byte(b.String()))
	return "screen-" + hex.EncodeToString(sum[:])[:16]
}

func (a *Ask) json() any {
	if a == nil {
		return nil
	}
	o := jsonx.NewObject()
	o.Set("id", a.ID)
	o.Set("source", a.Source)
	o.Set("title", clip(a.Title, askTextMax))
	o.Set("detail", clip(a.Detail, askTextMax))
	o.Set("code", clip(a.Code, askCodeMax))
	if a.Danger {
		o.Set("danger", true)
	}
	qs := make([]any, len(a.Questions))
	for i, q := range a.Questions {
		x := jsonx.NewObject()
		x.Set("header", q.Header)
		x.Set("question", clip(q.Question, askTextMax))
		x.Set("multi", q.Multi)
		x.Set("custom", q.Custom)
		if q.Secret {
			x.Set("secret", true)
		}
		opts := make([]any, len(q.Options))
		for j, op := range q.Options {
			y := jsonx.NewObject()
			y.Set("label", op.Label)
			y.Set("description", op.Description)
			if op.Kind != "" {
				y.Set("kind", op.Kind)
			}
			if op.Checked {
				y.Set("checked", true)
			}
			opts[j] = y
		}
		x.Set("options", opts)
		qs[i] = x
	}
	o.Set("questions", qs)
	return o
}

// text is the ask in the lead's report: what the user has to decide, for
// the lead to pass on.
func (a *Ask) text() string {
	if a == nil {
		return ""
	}
	var lines []string
	add := func(s string) {
		if s = jsonx.TrimJS(s); s != "" {
			lines = append(lines, clip(s, 600))
		}
	}
	add(a.Title)
	add(a.Detail)
	add(a.Code)
	for _, q := range a.Questions {
		if q.Question != a.Title {
			add(q.Question)
		}
		for i, o := range q.Options {
			s := itoa(i+1) + ". " + o.Label
			if o.Description != "" {
				s += " — " + clip(o.Description, 200)
			}
			lines = append(lines, s)
		}
	}
	return strings.Join(lines, "\n")
}

// askID is the ask's id, "" for none.
func (lv *liveRec) askID() string {
	if lv == nil || lv.Ask == nil {
		return ""
	}
	return lv.Ask.ID
}

// asks is what the lead is told of the ask.
func (lv *liveRec) asks() string {
	if lv == nil {
		return ""
	}
	return lv.Ask.text()
}

// setAsk keeps what a thread waits for beside its state; s.mu held.
func (s *Service) setAsk(ref string, a *Ask) {
	lv := s.live[ref]
	if lv == nil {
		return
	}
	// A new record: the sweep compares the one before with this one.
	n := *lv
	n.Ask, n.askAt = a, s.now()
	if n.State != "needs_you" {
		n.Ask, n.askAt = nil, 0
	}
	s.live[ref] = &n
}

// askOf looks at what a thread that needs the user waits for; nil when it
// can't be told.
func (s *Service) askOf(ctx context.Context, p *Ref) *Ask {
	h, ok := s.host().(ChildAsker)
	if !ok {
		return nil
	}
	a, err := h.ChildAsk(ctx, p)
	if err != nil {
		return nil
	}
	return a
}

// setSeen records a thread's state as just looked at, and what it waits for
// when that is the user. A screen here is read on every look, one on another
// computer every remoteAskTTL.
func (s *Service) setSeen(ctx context.Context, ref string, p *Ref, state string, reply *string, title string) {
	if state != "needs_you" {
		s.lock()
		s.setLive(ref, state, reply, title)
		s.mu.Unlock()
		return
	}
	s.lock()
	prev := s.live[ref]
	answered := s.justAnswered(ref)
	recent := p.ComputerID != "" && !answered && prev != nil && prev.State == state && s.now()-prev.askAt < remoteAskTTL
	s.mu.Unlock()
	var a *Ask
	if !recent {
		a = s.askOf(ctx, p)
	}
	s.lock()
	defer s.mu.Unlock()
	if a == nil && answered && !recent {
		// herdr says blocked for a few seconds more; the choice is gone.
		state = "working"
	}
	s.setLive(ref, state, reply, title)
	if !recent {
		s.setAsk(ref, a)
	}
}

// justAnswered: the user answered this thread a moment ago; s.mu held.
func (s *Service) justAnswered(ref string) bool {
	at, ok := s.answeredAt[ref]
	return ok && s.now()-at < answeredMs
}

// answersOf reads the body's answers for a: one per question, each picking
// what the question has.
func answersOf(a *Ask, v any) ([]AskAnswer, error) {
	list, _ := v.([]any)
	if len(list) != len(a.Questions) {
		return nil, errf(400, "one answer for each question is required")
	}
	out := make([]AskAnswer, len(list))
	for i, x := range list {
		q := a.Questions[i]
		o, ok := jsonx.AsObject(x)
		if !ok {
			return nil, errf(400, "an answer is {selected, text}")
		}
		sel, _ := o.Val("selected").([]any)
		seen := map[int]bool{}
		needsText := false
		for _, n := range sel {
			f, ok := n.(float64)
			if !ok || f != math.Trunc(f) || f < 1 || f > float64(len(q.Options)) {
				return nil, errf(400, "pick an option from 1 to %d", len(q.Options))
			}
			if seen[int(f)] {
				continue
			}
			seen[int(f)] = true
			needsText = needsText || q.Options[int(f)-1].Kind == "text"
			out[i].Selected = append(out[i].Selected, int(f))
		}
		if len(out[i].Selected) > 1 && !q.Multi {
			return nil, errf(400, "this question takes one answer")
		}
		if t, ok := o.Val("text").(string); ok && jsonx.TrimJS(t) != "" {
			if !q.Custom {
				return nil, errf(400, "this question takes no words of your own")
			}
			out[i].Text = jsonx.TrimJS(t)
		}
		if needsText && out[i].Text == "" {
			return nil, errf(400, "that option takes your own words")
		}
		// None of several is an answer too, where the screen lets it be sent.
		if len(out[i].Selected) == 0 && out[i].Text == "" && !(q.Multi && a.Source == "screen") {
			return nil, errf(400, "pick an option")
		}
	}
	return out, nil
}

// Answer is POST /api/lead/answer {lead?, child, ask, answers}: the user's
// answer to what a thread waits for. The thread is looked at again first; a
// question that is no longer the one the user saw is not answered (409).
func (s *Service) Answer(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	l, err := s.leadFor(b, "child")
	if err == nil {
		err = l.refuseHeld(b)
	}
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	c, err := s.childOf(l, b.Val("child"))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	leadRef, childRef := l.Ref, c.Ref
	s.mu.Unlock()
	h, ok := s.host().(ChildAsker)
	p := ParseRef(childRef)
	if !ok || p == nil {
		return nil, errf(501, "threads can't be answered from here")
	}
	a, err := h.ChildAsk(ctx, p)
	if err != nil {
		return nil, errf(502, "could not look at the thread: %v", err)
	}
	if a == nil || a.ID != str(b.Val("ask")) {
		s.lock()
		s.setAsk(childRef, a)
		s.changed(leadRef, childRef)
		s.mu.Unlock()
		if a == nil {
			return nil, errf(409, "it no longer waits for this answer")
		}
		return nil, errf(409, "it asks something else now")
	}
	answers, err := answersOf(a, b.Val("answers"))
	if err != nil {
		return nil, err
	}
	if err := h.AnswerChild(ctx, p, a, answers); err != nil {
		return nil, err
	}
	s.lock()
	s.answeredAt[childRef] = s.now()
	s.woken[childRef] = true
	s.mu.Unlock()
	// What it does now, or asks next (a question of several, one screen at a time).
	s.refreshOne(ctx, childRef, p, nil, false, "")
	s.lock()
	defer s.mu.Unlock()
	if s.liveState(childRef, "") != "needs_you" {
		// It goes on: its next stop is told, however soon.
		for _, k := range s.order {
			for _, x := range s.leads[k].Children {
				if x.Ref == childRef {
					x.ReportedState = ""
				}
			}
		}
	}
	s.changed(leadRef, childRef)
	return s.view(ctx, c), nil
}

// Detail is GET /api/lead/detail?lead=&child=: a thread for the panel, its
// row, what it last said and its pull request.
func (s *Service) Detail(ctx context.Context, q *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	l, err := s.leadFor(q, "child")
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	c, err := s.childOf(l, q.Val("child"))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.seenLead(l.Ref)
	childRef := c.Ref
	var says *string
	stopped := false
	if lv := s.live[childRef]; lv != nil {
		says, stopped = lv.Report, isStopped(lv.State)
	}
	s.mu.Unlock()
	// Its reply so far, while it works; the one it stopped with is kept.
	if p := ParseRef(childRef); p != nil && (!stopped || says == nil) {
		if t := s.lastSaid(ctx, p); t != "" {
			t = clipEnds(t, reportMax)
			says = &t
		}
	}
	s.lock()
	defer s.mu.Unlock()
	out := jsonx.NewObject()
	out.Set("child", s.view(ctx, c))
	if says != nil {
		out.Set("says", *says)
	} else {
		out.Set("says", nil)
	}
	if p := c.pullNow(); p != nil {
		out.Set("pr", p.PR)
	} else {
		out.Set("pr", s.prOf(childRef))
	}
	return out, nil
}

// ChildPRer is an optional Host extension: the pull request of the branch a
// thread works on, nil for none. It may take seconds (gh).
type ChildPRer interface {
	ChildPR(ctx context.Context, p *Ref) *jsonx.Object
}

const (
	prLookMs      = 20_000 // the host caches too: a look is cheap until it is due
	prLookTimeout = 30 * time.Second
)

type prLook struct {
	at   int64
	busy bool
	pr   *jsonx.Object
}

// prOf is the thread's pull request as last seen, nil for none or not yet
// known; when that is a while ago it is looked up again, meanwhile. s.mu held.
func (s *Service) prOf(ref string) any {
	h, ok := s.host().(ChildPRer)
	p := ParseRef(ref)
	if !ok || p == nil {
		return nil
	}
	l := s.prs[ref]
	if l == nil {
		l = &prLook{}
		s.prs[ref] = l
	}
	if !l.busy && (l.at == 0 || s.now()-l.at >= prLookMs) {
		l.busy = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), prLookTimeout)
			defer cancel()
			pr := h.ChildPR(ctx, p)
			s.lock()
			l.pr, l.at, l.busy = pr, s.now(), false
			s.mu.Unlock()
		}()
	}
	if l.pr == nil {
		return nil
	}
	return l.pr
}

// lastSaid is the thread's latest words, mid-turn too; "" for none.
func (s *Service) lastSaid(ctx context.Context, p *Ref) string {
	h := s.host()
	var msgs []Message
	switch {
	case p.Kind == "alma":
		msgs = h.AlmaMessages(ctx, p.ThreadID, 6)
	case p.ComputerID != "":
		_, body, err := h.Remote(ctx, p.ComputerID, "GET", "chat?pane="+encodeURIComponent(p.Pane)+"&limit=40", nil)
		if err == nil {
			if t := lastAssistant(body); t != nil {
				return *t
			}
		}
		return ""
	default:
		msgs, _ = h.HerdrMessages(ctx, p.Pane, 12)
	}
	// Oldest first (Read prints them so); the last thing said to it by the
	// user ends the look back: what it said before that answers another ask.
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" && jsonx.TrimJS(msgs[i].Text) != "" {
			return msgs[i].Text
		}
		if msgs[i].Role == "user" {
			break
		}
	}
	return ""
}
