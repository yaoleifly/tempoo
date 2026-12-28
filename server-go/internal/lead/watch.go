package lead

// watch.go is lead.ts' watching: each thread's state as the sweep sees
// it, the reports a lead gets when its threads stop, wait and read.

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func sameReply(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// setLive records a thread's state. A nil or empty reply keeps the one
// before; title "" is none. s.mu held.
func (s *Service) setLive(ref, state string, lastReply *string, title string) {
	prev := s.live[ref]
	var reply, report *string
	if lastReply != nil && *lastReply != "" {
		r, whole := clip(*lastReply, replyMax), clipEnds(*lastReply, reportMax)
		reply, report = &r, &whole
	} else if prev != nil {
		reply, report = prev.LastReply, prev.Report
	}
	if prev != nil && prev.State == state && sameReply(prev.LastReply, reply) && sameReply(prev.Report, report) && (title == "" || prev.Title == title) {
		return
	}
	updated := s.now()
	var ask *Ask
	var askAt int64
	if prev != nil && prev.State == state {
		updated, ask, askAt = prev.Updated, prev.Ask, prev.askAt
	}
	s.live[ref] = &liveRec{State: state, LastReply: reply, Report: report, Updated: updated, Title: title, Ask: ask, askAt: askAt}
}

// liveState is a thread's state as last seen this run, else def; s.mu held.
func (s *Service) liveState(ref, def string) string {
	if lv := s.live[ref]; lv != nil {
		return lv.State
	}
	return def
}

// remotePanes is another computer's herdr chats by pane; nil when they
// could not be read. Cached for a few seconds.
func (s *Service) remotePanes(ctx context.Context, computerID string) map[string]remoteChat {
	s.lock()
	if c := s.remote[computerID]; c != nil && s.now()-c.at < remoteChatTTL {
		s.mu.Unlock()
		return c.chats
	}
	s.mu.Unlock()
	var chats map[string]remoteChat
	if _, body, err := s.host().Remote(ctx, computerID, "GET", "workspaces", nil); err == nil {
		if o, ok := body.(*jsonx.Object); ok {
			if ws, ok := o.Val("workspaces").([]any); ok {
				chats = map[string]remoteChat{}
				for _, w := range ws {
					wo, _ := w.(*jsonx.Object)
					if wo == nil {
						continue
					}
					wsID := str(wo.Val("workspace_id"))
					wsFolder := str(wo.Val("folder"))
					cs, _ := wo.Val("chats").([]any)
					for _, c := range cs {
						co, _ := c.(*jsonx.Object)
						if co == nil {
							continue
						}
						cwd := str(co.Val("cwd"))
						if cwd == "" {
							cwd = wsFolder
						}
						chats[str(co.Val("pane_id"))] = remoteChat{
							workspaceID: wsID,
							agent:       str(co.Val("agent")),
							status:      str(co.Val("status")),
							title:       str(co.Val("title")),
							cwd:         cwd,
						}
					}
				}
			}
		}
	}
	s.lock()
	s.remote[computerID] = &remoteCache{at: s.now(), chats: chats}
	s.mu.Unlock()
	return chats
}

// lastAssistant is the last assistant line with text in a chat page; nil
// for none.
func lastAssistant(body any) *string {
	o, _ := body.(*jsonx.Object)
	if o == nil {
		return nil
	}
	page, _ := o.Val("page").(*jsonx.Object)
	if page == nil {
		return nil
	}
	items, _ := page.Val("items").([]any)
	for i := len(items) - 1; i >= 0; i-- {
		it, _ := items[i].(*jsonx.Object)
		if it == nil || it.Val("kind") != "assistant" {
			continue
		}
		if t, ok := it.Val("text").(string); ok && jsonx.TrimJS(t) != "" {
			return &t
		}
	}
	return nil
}

// knownState is a child's last observed state across live memory and the
// persisted store; "" when never observed. s.mu held.
func (s *Service) knownState(c *childRec) string {
	if lv := s.live[c.Ref]; lv != nil {
		return lv.State
	}
	if c.LastState != "" {
		return c.LastState
	}
	return c.ReportedState
}

// isChildSettled reports whether c is in a terminal stopped state that has
// already been reported to its lead, has no pending wakeup, and is outside
// its post-send fresh window. Settled children do not need 5s polling. s.mu held.
func (s *Service) isChildSettled(c *childRec, now int64) bool {
	if c.ReportedState == "" {
		return false
	}
	if s.woken[c.Ref] {
		return false
	}
	if at := s.freshAt[c.Ref]; at > 0 && now-at < freshMs {
		return false
	}
	st := s.knownState(c)
	if st == "" || !isStopped(st) || st == "needs_you" {
		return false
	}
	return true
}

// WakeThread marks a tracked Alma child thread for immediate polling on the
// next sweep (e.g. when a user sends a new message directly in a previously
// settled child thread). When running is true, ReportedState is cleared so
// the new turn's completion is reported even if it finishes before the next
// sweep tick.
func (s *Service) WakeThread(threadID string, running bool) {
	if s == nil || threadID == "" {
		return
	}
	ref := AlmaRef(threadID)
	s.lock()
	defer s.mu.Unlock()
	found := false
	for _, k := range s.order {
		l := s.leads[k]
		for _, c := range l.Children {
			if c.Archived || c.Ref != ref {
				continue
			}
			found = true
			if running && c.ReportedState != "" {
				c.ReportedState = ""
			}
		}
	}
	if found {
		s.woken[ref] = true
	}
}

// ObserveThreadEvent inspects a thread-sync broadcast frame and wakes any
// matching tracked Alma child thread so settled threads do not need fast
// background polling to detect user-initiated activity.
func (s *Service) ObserveThreadEvent(frame []byte) {
	if s == nil || len(frame) == 0 {
		return
	}
	if !bytes.Contains(frame, []byte(`"thread_generating"`)) &&
		!bytes.Contains(frame, []byte(`"generation_`)) &&
		!bytes.Contains(frame, []byte(`"thread_deleted"`)) {
		return
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		return
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	typ, _ := o.Val("type").(string)
	data, ok := jsonx.AsObject(o.Val("data"))
	if !ok {
		return
	}
	switch typ {
	case "thread_generating":
		if id, _ := data.Val("id").(string); id != "" && data.Val("isGenerating") == true {
			s.WakeThread(id, true)
		}
	case "generation_completed", "generation_error", "generation_stopped":
		if id, _ := data.Val("threadId").(string); id != "" {
			s.WakeThread(id, false)
		}
	case "thread_deleted":
		if id, _ := data.Val("id").(string); id != "" {
			s.WakeThread(id, false)
		}
	}
}

// refreshOne looks at one thread now. panes is herdr's snapshot (given
// false: taken here). settledState is non-empty during slow safety-net
// reconciliation of an already-settled child so reply extraction is skipped
// when its stopped state has not changed.
func (s *Service) refreshOne(ctx context.Context, ref string, p *Ref, panes map[string]*Pane, given bool, settledState string) {
	settled := settledState != ""
	h := s.host()
	if p.Kind == "alma" {
		s.lock()
		prev := s.live[ref]
		s.mu.Unlock()
		var st *AlmaStatus
		if opt, ok := h.(AlmaStatusOpt); ok {
			wantReply := !settled && (prev == nil || prev.State == "starting")
			st = opt.AlmaStatusOpt(ctx, p.ThreadID, wantReply)
			if st != nil && !wantReply && st.State != "running" {
				needFull := (!settled && (prev == nil || !isStopped(prev.State) || prev.LastReply == nil)) ||
					(settled && finishedClass(st.State) != finishedClass(settledState))
				if needFull {
					if full := opt.AlmaStatusOpt(ctx, p.ThreadID, true); full != nil {
						st = full
					}
				}
			}
			if st != nil && !wantReply && st.State == "running" && prev != nil && (prev.State == "working" || prev.State == "needs_you") {
				st.Answered = true
			}
		} else {
			st = h.AlmaStatus(ctx, p.ThreadID)
		}
		if st == nil {
			s.lock()
			s.setLive(ref, "missing", nil, "")
			s.mu.Unlock()
			return
		}
		waits := false
		if st.State == "running" {
			w, err := h.WaitsOnUser(ctx, p.ThreadID)
			waits = err == nil && w
		}
		s.setSeen(ctx, ref, p, almaState(st.State, waits, st.Answered, false), st.Reply, "")
		return
	}
	s.lock()
	prev := s.live[ref]
	fresh := s.now()-s.freshAt[ref] < freshMs
	s.mu.Unlock()
	needsReply := func(state string) bool {
		if settled && finishedClass(state) == finishedClass(settledState) {
			return false
		}
		return isStopped(state) && (prev == nil || !isStopped(prev.State) || prev.LastReply == nil)
	}
	// Seen at work: the ask has landed, so its next stop is real.
	landed := func(status string) {
		if fresh && (status == "working" || status == "blocked") {
			s.lock()
			delete(s.freshAt, ref)
			s.mu.Unlock()
		}
	}
	if p.ComputerID != "" {
		chats := s.remotePanes(ctx, p.ComputerID)
		if chats == nil {
			state := "starting"
			if prev != nil {
				state = prev.State
			}
			s.lock()
			s.setLive(ref, state, nil, "")
			s.mu.Unlock()
			return
		}
		chat, ok := chats[p.Pane]
		var hp *herdrPane
		if ok {
			landed(chat.status)
			hp = &herdrPane{agent: chat.agent, status: chat.status}
		}
		state := herdrState(hp, true, fresh && chat.status != "blocked")
		var reply *string
		if needsReply(state) {
			_, body, err := h.Remote(ctx, p.ComputerID, "GET", fmt.Sprintf("chat?pane=%s&limit=40", encodeURIComponent(p.Pane)), nil)
			if err == nil {
				reply = lastAssistant(body)
			}
		}
		s.setSeen(ctx, ref, p, state, reply, chat.title)
		return
	}
	hd := h.Herdr()
	if !given {
		panes = s.snapPanes()
	}
	pane := panes[p.Pane]
	var hp *herdrPane
	status, title := "", ""
	if pane != nil {
		status, title = pane.threadStatus(), pane.TurnTitle
		landed(status)
		hp = &herdrPane{agent: pane.Agent, status: status}
	}
	state := herdrState(hp, panes != nil, fresh && status != "blocked")
	var reply *string
	if hd != nil && panes != nil && state != "missing" && needsReply(state) {
		if r, err := hd.LastReply(ctx, p.Pane); err == nil {
			reply = r
		}
	}
	s.setSeen(ctx, ref, p, state, reply, title)
}

// Sweep refreshes active/unsettled threads and reports stops to their leads.
// Settled historical threads are skipped on the fast tick (and never polled on
// inactive/stale leads) to avoid unbounded polling overhead.
func (s *Service) Sweep(ctx context.Context) {
	s.lock()
	if s.ticking {
		s.mu.Unlock()
		return
	}
	s.ticking = true
	nowMs := s.now()
	type item struct {
		l            *leadRec
		c            *childRec
		p            *Ref
		settledState string
		lastAt       int64
	}
	var pollItems []item
	var localSettled []item
	var remoteSettled []item
	activeRefs := map[string]bool{}
	needLocalPanes := false
	for _, k := range s.order {
		l := s.leads[k]
		recentActive := l.Active && (nowMs-l.Updated < settledLeadWindowMs)
		for _, c := range l.Children {
			if c.Archived {
				continue
			}
			p := ParseRef(c.Ref)
			if p == nil {
				continue
			}
			isLocalHerdr := p.Kind == "herdr" && p.ComputerID == ""
			if isLocalHerdr {
				needLocalPanes = true
			}
			if !s.isChildSettled(c, nowMs) {
				pollItems = append(pollItems, item{l: l, c: c, p: p})
				activeRefs[c.Ref] = true
				continue
			}
			ks := s.knownState(c)
			if isLocalHerdr {
				localSettled = append(localSettled, item{l: l, c: c, p: p, settledState: ks})
				continue
			}
			if !recentActive {
				continue
			}
			last := s.lastPolled[c.Ref]
			if last == 0 {
				last = s.startedAt
				s.lastPolled[c.Ref] = last
			}
			if nowMs-last >= settledPollMs {
				remoteSettled = append(remoteSettled, item{l: l, c: c, p: p, settledState: ks, lastAt: last})
			}
		}
	}
	s.mu.Unlock()
	defer func() {
		s.lock()
		s.ticking = false
		s.mu.Unlock()
	}()

	var panes map[string]*Pane
	if needLocalPanes {
		panes = s.snapPanes()
	}

	var touched []string
	seen := map[string]bool{}
	markTouched := func(leadRef string) {
		if !seen[leadRef] {
			seen[leadRef] = true
			touched = append(touched, leadRef)
		}
	}

	// Settled local herdr panes are checked purely in memory against the snapshot
	// (zero disk/RPC I/O): if one woke up, promote it to full refresh; otherwise
	// only update in-memory state when the pane's stopped state changed.
	if len(localSettled) > 0 && panes != nil {
		for _, it := range localSettled {
			pane := panes[it.p.Pane]
			if pane != nil && (pane.threadStatus() == "working" || pane.threadStatus() == "blocked") {
				it.settledState = ""
				pollItems = append(pollItems, it)
				activeRefs[it.c.Ref] = true
				continue
			}
			var hp *herdrPane
			title := ""
			if pane != nil {
				title = pane.TurnTitle
				hp = &herdrPane{agent: pane.Agent, status: pane.threadStatus()}
			}
			state := herdrState(hp, true, false)
			s.lock()
			before := s.live[it.c.Ref]
			prevState := s.knownState(it.c)
			if before == nil && state == prevState && (title == "" || title == it.c.Title || it.c.Origin == "spawn") {
				s.mu.Unlock()
				continue
			}
			s.setLive(it.c.Ref, state, nil, title)
			now := s.live[it.c.Ref]
			if now != nil {
				if now.Title != "" && now.Title != it.c.Title && it.c.Origin != "spawn" {
					it.c.Title = now.Title
				}
				if before == nil || before.State != now.State || !sameReply(before.LastReply, now.LastReply) || before.askID() != now.askID() {
					markTouched(it.l.Ref)
				}
				it.c.LastState = now.State
				s.judge(it.l, it.c, now.State)
			}
			s.mu.Unlock()
		}
	}

	// Pick at most settledPollBatch oldest due settled alma/remote refs so
	// safety-net reconciliation never causes a burst.
	if len(remoteSettled) > 0 {
		stableSort(remoteSettled, func(a, b item) bool { return a.lastAt < b.lastAt })
		chosen := map[string]bool{}
		for _, it := range remoteSettled {
			if activeRefs[it.c.Ref] {
				pollItems = append(pollItems, it)
				continue
			}
			if !chosen[it.c.Ref] {
				if len(chosen) >= settledPollBatch {
					continue
				}
				chosen[it.c.Ref] = true
			}
			pollItems = append(pollItems, it)
		}
	}

	// Deduplicate refreshOne by c.Ref so a thread referenced by multiple leads
	// is polled at most once per sweep.
	type refSnap struct {
		before *liveRec
	}
	refreshed := map[string]*refSnap{}
	for _, it := range pollItems {
		rs, done := refreshed[it.c.Ref]
		if !done {
			s.lock()
			before := s.live[it.c.Ref]
			delete(s.woken, it.c.Ref)
			s.mu.Unlock()
			s.refreshOne(ctx, it.c.Ref, it.p, panes, true, it.settledState)
			s.lock()
			s.lastPolled[it.c.Ref] = s.now()
			s.mu.Unlock()
			rs = &refSnap{before: before}
			refreshed[it.c.Ref] = rs
		}
		s.lock()
		now := s.live[it.c.Ref]
		if now != nil {
			if now.Title != "" && now.Title != it.c.Title && it.c.Origin != "spawn" {
				it.c.Title = now.Title
			}
			unchangedSettled := it.settledState != "" && rs.before == nil && now.State == it.settledState && now.LastReply == nil
			if !unchangedSettled && (rs.before == nil || rs.before.State != now.State || !sameReply(rs.before.LastReply, now.LastReply) || rs.before.askID() != now.askID()) {
				markTouched(it.l.Ref)
			}
			it.c.LastState = now.State
			s.judge(it.l, it.c, now.State)
		}
		s.mu.Unlock()
	}
	for _, ref := range touched {
		s.changed(ref)
	}
	s.followPulls()
	s.deliverReports(ctx)
	s.fixPulls(ctx)
	s.lock()
	s.syncHerdrLeadMode()
	notes := len(s.pendingNotes.keys) > 0
	s.mu.Unlock()
	if notes {
		s.deliverNotes(ctx)
	}
}

// judge arms a working thread and queues a stop the lead has not been
// told; s.mu held.
func (s *Service) judge(l *leadRec, c *childRec, state string) {
	if !isStopped(state) {
		c.ReportedState = ""
		c.Owed = false
		c.backToWork()
		return
	}
	if finishedClass(state) == finishedClass(c.ReportedState) {
		return
	}
	if c.ReportedState != "" && (state == "idle" || state == "stopped" || state == "missing") {
		// A told stop that the user looked at, or whose agent is gone
		// since: put to sleep, or not back yet after a restart. Not
		// working in between, nothing happened the lead must hear of.
		return
	}
	c.ReportedState = state
	c.Owed = true
	pend := s.pending[l.Ref]
	if pend == nil {
		pend = &pendRec{since: s.now()}
		s.pending[l.Ref] = pend
		s.pendOrder = append(s.pendOrder, l.Ref)
	}
	if !pend.has(c.Ref) {
		pend.refs = append(pend.refs, c.Ref)
	}
}

// dropPending forgets a lead's queued reports; s.mu held.
func (s *Service) dropPending(leadRef string) {
	pend, ok := s.pending[leadRef]
	if !ok {
		return
	}
	if l := s.leads[leadRef]; l != nil {
		for _, c := range l.Children {
			if pend.has(c.Ref) {
				c.Owed = false
			}
		}
	}
	delete(s.pending, leadRef)
	for i, r := range s.pendOrder {
		if r == leadRef {
			s.pendOrder = append(s.pendOrder[:i:i], s.pendOrder[i+1:]...)
			break
		}
	}
}

// anyWorking is whether one of a lead's threads is at work; s.mu held.
func (s *Service) anyWorking(l *leadRec) bool {
	for _, c := range l.Children {
		if !c.Archived && !isStopped(s.liveState(c.Ref, "idle")) {
			return true
		}
	}
	return false
}

func (s *Service) deliverReports(ctx context.Context) {
	dirty := false
	s.lock()
	keys := append([]string(nil), s.pendOrder...)
	s.mu.Unlock()
	for _, leadRef := range keys {
		s.lock()
		pend := s.pending[leadRef]
		if pend == nil {
			s.mu.Unlock()
			continue
		}
		l := s.leads[leadRef]
		if l == nil {
			s.dropPending(leadRef)
			s.mu.Unlock()
			continue
		}
		if l.Held { // waits until the user lets it go on
			s.mu.Unlock()
			continue
		}
		// Several stops close together go in one message.
		if s.now()-pend.since < coalesceMs && s.anyWorking(l) {
			s.mu.Unlock()
			continue
		}
		if s.now()-pend.since < coalesceMs && s.pullsComing(l, pend) {
			s.mu.Unlock()
			continue
		}
		var items []reportItem
		for _, r := range pend.refs {
			for _, c := range l.Children {
				if c.Ref != r || c.Archived {
					continue
				}
				v := s.view(ctx, c)
				state := str(v.Val("state"))
				if !isStopped(state) {
					break
				}
				comp := ""
				if c.Computer != nil {
					comp = c.Computer.Label
				}
				var reply *string
				if lv := s.live[c.Ref]; lv != nil && lv.Report != nil {
					reply = lv.Report
				} else if lr, ok := v.Val("lastReply").(string); ok {
					reply = &lr
				}
				items = append(items, reportItem{n: c.N, title: str(v.Val("title")), agent: c.Agent, computer: comp, state: state, lastReply: reply, asks: s.live[c.Ref].asks(), pull: s.pullReport(c)})
				break
			}
		}
		if len(items) == 0 {
			s.dropPending(leadRef)
			s.mu.Unlock()
			continue
		}
		remaining := 0
		for _, c := range l.Children {
			if !c.Archived && !pend.has(c.Ref) && !isStopped(s.liveState(c.Ref, "idle")) {
				remaining++
			}
		}
		text := reportText(items, remaining)
		s.mu.Unlock()
		if strings.HasPrefix(leadRef, "herdr:") {
			// An Alma chat has them in its context at every turn.
			if o := s.ordersFor(leadRef); o != "" {
				text = strings.TrimSuffix(text, "</lead-report>") + o + "\n</lead-report>"
			}
		}
		if s.tellLead(ctx, leadRef, text) {
			s.lock()
			if l := s.leads[leadRef]; l != nil {
				l.Updated = s.now()
			}
			s.dropPending(leadRef)
			dirty = true
			s.mu.Unlock()
		}
	}
	if dirty {
		s.lock()
		s.save()
		s.mu.Unlock()
	}
}

// failRec is a conversation whose turn would not start.
type failRec struct{ since, last int64 }

const (
	failRetryMs = 30_000
	failGiveMs  = 10 * 60_000
)

// heldBack is whether the last failed try is too fresh for another.
func (s *Service) heldBack(ref string) bool {
	s.lock()
	defer s.mu.Unlock()
	f := s.failed[ref]
	return f != nil && s.now()-f.last < failRetryMs
}

// gaveUp notes a turn that would not start; true once it has not for so
// long that the message is dropped. One failed try dropped it before, and
// a lead never heard of a thread that was done.
func (s *Service) gaveUp(ref string) bool {
	s.lock()
	defer s.mu.Unlock()
	now := s.now()
	f := s.failed[ref]
	if f == nil {
		f = &failRec{since: now}
		s.failed[ref] = f
	}
	f.last = now
	if now-f.since < failGiveMs {
		return false
	}
	log.Printf("[lead] tell %s: no turn started for %d minutes, message dropped", ref, (now-f.since)/60_000)
	delete(s.failed, ref)
	return true
}

// StateOf is where a conversation stands, in the states of a lead's
// threads; ok false when that cannot be told now (herdr offline, another
// computer's chat).
func (s *Service) StateOf(ctx context.Context, ref string) (state string, ok bool) {
	p := ParseRef(ref)
	if p == nil {
		return "", false
	}
	if p.Kind == "alma" {
		h := s.host()
		var st *AlmaStatus
		if q, quick := h.(AlmaStatusOpt); quick {
			st = q.AlmaStatusOpt(ctx, p.ThreadID, false)
		} else {
			st = h.AlmaStatus(ctx, p.ThreadID)
		}
		if st == nil {
			return "missing", true
		}
		waits, err := h.WaitsOnUser(ctx, p.ThreadID)
		if err != nil {
			return "", false
		}
		return almaState(st.State, waits, st.Answered, false), true
	}
	if p.ComputerID != "" {
		return "", false
	}
	panes := s.snapPanes()
	if panes == nil {
		return "", false
	}
	pane := panes[p.Pane]
	if pane == nil {
		return "missing", true
	}
	return herdrState(&herdrPane{agent: pane.Agent, status: pane.threadStatus()}, true, false), true
}

// TellRef is a message for any conversation as a lead would get one;
// false while it is busy (try again).
func (s *Service) TellRef(ctx context.Context, ref, text string) bool {
	return s.tellLead(ctx, ref, text)
}

func (s *Service) tellLead(ctx context.Context, ref, text string) bool {
	p := ParseRef(ref)
	if p == nil {
		return true
	}
	h := s.host()
	if p.Kind == "alma" {
		if h.Thread(ctx, p.ThreadID) == nil {
			return true
		}
		if s.heldBack(ref) {
			return false
		}
		r, err := h.LeadTurn(ctx, p.ThreadID, text)
		if err != nil {
			log.Printf("[lead] tell %s: %v", ref, err)
			r = "failed"
		}
		if r == "failed" {
			return s.gaveUp(ref)
		}
		s.lock()
		delete(s.failed, ref)
		s.mu.Unlock()
		return r != "busy"
	}
	if p.ComputerID != "" {
		return true
	}
	hd := h.Herdr()
	panes := s.snapPanes()
	pane := panes[p.Pane]
	if hd == nil || pane == nil {
		return pane == nil && panes != nil
	}
	if pane.AgentStatus == "working" || pane.AgentStatus == "blocked" {
		return false
	}
	body := jsonx.NewObject()
	body.Set("text", text)
	body.Set("pane", p.Pane)
	if _, err := hd.Start(ctx, body); err != nil {
		log.Printf("[lead] tell %s: %v", ref, err)
		return false
	}
	return true
}

func (s *Service) sleep(ctx context.Context, d time.Duration) error {
	if s.o.Sleep != nil {
		return s.o.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// numberOr is Number(v) || def.
func numberOr(v any, def float64) float64 {
	n := jsonx.ToNumber(v)
	if math.IsNaN(n) || n == 0 {
		return def
	}
	return n
}

func (s *Service) views(ctx context.Context, kids []*childRec) []any {
	out := make([]any, len(kids))
	for i, c := range kids {
		out[i] = s.view(ctx, c)
	}
	return out
}

// waitViews is views for the lead itself: a stopped thread's reply that the
// cards cut short comes whole, as report.
func (s *Service) waitViews(ctx context.Context, kids []*childRec) []any {
	out := s.views(ctx, kids)
	for i, c := range kids {
		lv := s.live[c.Ref]
		if lv != nil && isStopped(lv.State) && lv.Report != nil && !sameReply(lv.Report, lv.LastReply) {
			out[i].(*jsonx.Object).Set("report", *lv.Report)
		}
	}
	return out
}

// Wait waits for threads to stop (all, or any).
func (s *Service) Wait(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	l, err := s.leadFor(b, "children")
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	asked, _ := b.Val("children").([]any)
	var kids []*childRec
	if len(asked) > 0 {
		for _, x := range asked {
			c, err := s.childOf(l, x)
			if err != nil {
				s.mu.Unlock()
				return nil, err
			}
			kids = append(kids, c)
		}
	} else {
		for _, c := range l.Children {
			if !c.Archived && !isStopped(s.liveState(c.Ref, "starting")) {
				kids = append(kids, c)
			}
		}
	}
	s.mu.Unlock()
	result := func(children []any, timedOut bool) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("children", children)
		o.Set("timedOut", timedOut)
		return o
	}
	if len(kids) == 0 {
		return result([]any{}, false), nil
	}
	timeout := math.Min(math.Max(numberOr(b.Val("timeoutMs"), waitMaxMs), 1_000), waitMaxMs)
	anyOne := b.Val("any") == true
	deadline := float64(s.now()) + timeout
	first := true
	for {
		for _, c := range kids {
			// Right after a spawn or a send, the first look can still see the turn before.
			if p := ParseRef(c.Ref); p != nil {
				s.refreshOne(ctx, c.Ref, p, nil, false, "")
			}
		}
		s.lock()
		done, fresh := 0, false
		for _, c := range kids {
			if isStopped(s.liveState(c.Ref, "starting")) {
				done++
			}
			if s.now()-s.freshAt[c.Ref] < 4_000 {
				fresh = true
			}
		}
		s.mu.Unlock()
		if !first || !fresh {
			if anyOne && done > 0 || !anyOne && done == len(kids) {
				break
			}
		}
		first = false
		if float64(s.now()) >= deadline {
			s.lock()
			defer s.mu.Unlock()
			return result(s.waitViews(ctx, kids), true), nil
		}
		if err := s.sleep(ctx, 2*time.Second); err != nil {
			return nil, err
		}
	}
	s.lock()
	defer s.mu.Unlock()
	// What wait returned is told: no report of it follows.
	pend := s.pending[l.Ref]
	dirty := false
	nowMs := s.now()
	for _, c := range kids {
		if lv := s.live[c.Ref]; lv != nil && isStopped(lv.State) {
			if c.ReportedState != lv.State {
				c.ReportedState = lv.State
				dirty = true
			}
			if c.LastState != lv.State {
				c.LastState = lv.State
				dirty = true
			}
			s.lastPolled[c.Ref] = nowMs
			if pend != nil && pend.has(c.Ref) {
				c.Owed = false
				pend.drop(c.Ref)
				dirty = true
			}
		}
	}
	if pend != nil && len(pend.refs) == 0 {
		s.dropPending(l.Ref)
	}
	if dirty {
		s.save()
	}
	return result(s.waitViews(ctx, kids), false), nil
}

// Read is a conversation's latest lines, as text.
func (s *Service) Read(ctx context.Context, q *jsonx.Object) (*jsonx.Object, error) {
	limit := int(math.Trunc(math.Min(math.Max(numberOr(q.Val("limit"), 20), 1), 200)))
	raw := trimmed(q.Val("child"))
	var ref string
	if childNum.MatchString(raw) {
		s.lock()
		l, err := s.leadFor(q, "child")
		var c *childRec
		if err == nil {
			c, err = s.childOf(l, raw)
		}
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		ref = c.Ref
	} else {
		r, _, err := s.ref(raw, "child")
		if err != nil {
			return nil, err
		}
		ref = r
	}
	p := ParseRef(ref)
	conv, err := s.conversationOf(ctx, p, limit)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, errf(404, "no conversation for that reference")
	}
	s.refreshOne(ctx, ref, p, nil, false, "")
	s.lock()
	defer s.mu.Unlock()
	d := s.describe(ctx, p)
	title := d.title
	found := false
	for _, k := range s.order {
		for _, c := range s.leads[k].Children {
			if c.Ref == ref {
				title, found = c.Title, true
				break
			}
		}
		if found {
			break
		}
	}
	o := jsonx.NewObject()
	o.Set("ref", ref)
	o.Set("title", title)
	o.Set("state", s.liveState(ref, "idle"))
	o.Set("text", transcriptText(conv.messages))
	return o, nil
}

type conversation struct {
	messages []Message
	file     string // "" = none
}

// conversationOf is a conversation's latest lines and the session file
// they are read from (an Alma chat has none); nil when there is none.
func (s *Service) conversationOf(ctx context.Context, p *Ref, limit int) (*conversation, error) {
	h := s.host()
	if p.Kind == "alma" {
		msgs := h.AlmaMessages(ctx, p.ThreadID, limit)
		if msgs == nil {
			return nil, nil
		}
		return &conversation{messages: msgs}, nil
	}
	if p.ComputerID != "" {
		_, body, err := h.Remote(ctx, p.ComputerID, "GET", fmt.Sprintf("chat?pane=%s&limit=%d", encodeURIComponent(p.Pane), min(limit*3, 400)), nil)
		if err != nil {
			return nil, err
		}
		o, _ := body.(*jsonx.Object)
		if o == nil {
			return nil, nil
		}
		page, _ := o.Val("page").(*jsonx.Object)
		if page == nil {
			return nil, nil
		}
		items, ok := page.Val("items").([]any)
		if !ok {
			return nil, nil
		}
		msgs := []Message{}
		for _, it := range items {
			io, _ := it.(*jsonx.Object)
			if io == nil {
				continue
			}
			kind := str(io.Val("kind"))
			text, _ := io.Val("text").(string)
			if (kind == "user" || kind == "assistant") && jsonx.TrimJS(text) != "" {
				msgs = append(msgs, Message{Role: kind, Text: text})
			}
		}
		if len(msgs) > limit {
			msgs = msgs[len(msgs)-limit:]
		}
		return &conversation{messages: msgs, file: str(o.Val("file"))}, nil
	}
	msgs, err := h.HerdrMessages(ctx, p.Pane, limit)
	file, ferr := h.HerdrSessionFile(ctx, p.Pane)
	if ferr != nil {
		file = ""
	}
	if err != nil {
		return nil, err
	}
	if msgs == nil {
		return nil, nil
	}
	return &conversation{messages: msgs, file: file}, nil
}
