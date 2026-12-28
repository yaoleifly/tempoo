package herdr

// What brings a chat back from Later and from Done by itself, looked at in
// each snapshot of the hub (hublisten.go):
//
//   - Later ends when the chat asks something. It used to stay hidden until
//     its time came, while the agent waited for an answer nobody saw was
//     needed. A chat put off while it was already asking stays put off: that
//     question is what the user chose to answer later. Its next one isn't.
//   - Done ends when the chat works or asks again, whoever started it.
//
// The chats nested under a main chat (a swarm's workers, a lead's threads, an
// agent's own helpers) are one row with it on every client, so what happens
// in one of them brings the main chat's row back too.
//
// Snapshots, not status changes: a question asked while Alma was not running
// has no change to hear, only a chat that waits.

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// tabSettleMS is how long a chat must work or ask before it leaves Later or
// Done: a terminal redrawn shows either for a moment.
const tabSettleMS = 3000

type paneState struct {
	status string
	since  int64
	asleep bool
	// woke is when the pane was first seen, or woken from sleep. What an
	// agent flips through as it starts is no work of the user's: a chat
	// opened to be read stays Done (PhoneAlertStartupMS).
	woke int64
}

// tabWatch looks at one snapshot at a time, on a goroutine of its own: the
// main chats are asked of the lead and swarm services, which may be waiting
// for the hub themselves.
type tabWatch struct {
	mu             sync.Mutex
	running, again bool
	panes          map[string]paneState
	at             int64 // when look runs again by itself
	cancel         func()
}

// watchedPane is an agent's pane in a snapshot.
type watchedPane struct {
	id, status string
	asleep     bool
	// tabs is its tab, then its main chat's, and that one's.
	tabs []string
}

func (p watchedPane) asks() bool { return p.status == "blocked" }
func (p watchedPane) busy() bool { return p.asks() || p.status == "working" }

// watchedPanes reads the agents' panes of snap. One out of quota, or waiting
// for its limit to end, counts as neither working nor asking: it has stopped,
// and every client offers Done for it.
func (s *Service) watchedPanes(snap any) []watchedPane {
	list := asAnyList(ccGet(snap, "panes"))
	tabOf := make(map[string]string, len(list))
	for _, v := range list {
		if p := objOf(v); p != nil {
			tabOf[jsonx.ToString(p.Val("pane_id"))] = jsonx.ToString(p.Val("tab_id"))
		}
	}
	under := map[string]string{} // a tab -> its main chat's
	nest := func(kid, lead string) {
		k, l := tabOf[kid], tabOf[lead]
		if k != "" && l != "" && k != l && under[k] == "" {
			under[k] = l
		}
	}
	if s.MainChats != nil {
		for kid, lead := range s.MainChats() {
			nest(kid, lead)
		}
	}
	for _, v := range list {
		if p := objOf(v); p != nil {
			if lead, ok := p.Val("parent_pane_id").(string); ok {
				nest(jsonx.ToString(p.Val("pane_id")), lead)
			}
		}
	}
	out := make([]watchedPane, 0, len(list))
	for _, v := range list {
		p := objOf(v)
		if p == nil || !jsonx.Truthy(p.Val("agent")) {
			continue
		}
		w := watchedPane{id: jsonx.ToString(p.Val("pane_id")), asleep: jsonx.Truthy(p.Val("asleep"))}
		w.status, _ = p.Val("agent_status").(string)
		if w.busy() && (p.Val("usage_limit") != nil || s.Runtime != nil && s.Runtime.waitsForLimit(w.id)) {
			w.status = ""
		}
		for t := tabOf[w.id]; t != "" && !slices.Contains(w.tabs, t); t = under[t] {
			w.tabs = append(w.tabs, t)
		}
		out = append(out, w)
	}
	return out
}

func (s *Service) snapshotNow() any {
	if s.Runtime == nil || s.Runtime.Hub == nil {
		return nil
	}
	return s.Runtime.snapshot()
}

// unitBusy is whether the chat in tab, or one nested under it, works or asks.
func (s *Service) unitBusy(tab string) bool {
	for _, p := range s.watchedPanes(s.snapshotNow()) {
		if p.busy() && slices.Contains(p.tabs, tab) {
			return true
		}
	}
	return false
}

// asking is each tab whose unit asks something now, with the panes that do.
func (s *Service) asking() map[string][]string {
	out := map[string][]string{}
	for _, p := range s.watchedPanes(s.snapshotNow()) {
		if p.asks() {
			for _, t := range p.tabs {
				out[t] = append(out[t], p.id)
			}
		}
	}
	return out
}

// TabsSeen is the hub listener's call for each snapshot: looked at soon.
func (s *Service) TabsSeen() {
	w := &s.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	w.again = true
	if w.running {
		return
	}
	w.running = true
	go func() {
		for {
			w.mu.Lock()
			if !w.again {
				w.running = false
				w.mu.Unlock()
				return
			}
			w.again = false
			w.mu.Unlock()
			s.lookAtTabs()
		}
	}()
}

// lookAtTabs brings back the chats that ask or work; one at a time.
func (s *Service) lookAtTabs() {
	w := &s.watch
	later, asked := s.laterAskedNow()
	done := s.doneNow()
	if len(later) == 0 && len(done) == 0 {
		w.panes = nil
		return
	}
	snap := s.snapshotNow()
	if snap == nil {
		return
	}
	now := s.clock().UnixMilli()
	panes := s.watchedPanes(snap)
	next := make(map[string]paneState, len(panes))
	var surface, undone []string
	var again int64 // the next time a chat may have asked or worked long enough
	atLeast := func(from, ms int64) bool {
		if from+ms <= now {
			return true
		}
		if again == 0 || from+ms < again {
			again = from + ms
		}
		return false
	}
	answered := map[string]bool{}
	for _, p := range panes {
		st, ok := w.panes[p.id]
		if !ok || st.asleep && !p.asleep {
			st.woke = now
		}
		if !ok || st.status != p.status {
			st.status, st.since = p.status, now
		}
		st.asleep = p.asleep
		next[p.id] = st
		if !p.asks() && wasAsked(asked, p.id) && (p.status == "working" || atLeast(st.since, tabSettleMS)) {
			answered[p.id] = true
		}
		if !p.busy() {
			continue
		}
		for _, t := range p.tabs {
			if _, ok := later[t]; ok && p.asks() && !slices.Contains(asked[t], p.id) && atLeast(st.since, tabSettleMS) {
				surface = append(surface, t)
			}
			if _, ok := done[t]; ok && atLeast(st.since, tabSettleMS) && (p.asks() || atLeast(st.woke, PhoneAlertStartupMS)) {
				undone = append(undone, t)
			}
		}
	}
	w.panes = next
	if tabs := asAnyList(ccGet(snap, "tabs")); len(tabs) > 0 {
		here := map[string]bool{}
		for _, v := range tabs {
			here[jsonx.ToString(ccGet(v, "tab_id"))] = true
		}
		for t, at := range done {
			if !here[t] && now-at > doneKeepMS {
				undone = append(undone, t)
			}
		}
	}
	if len(surface) > 0 {
		s.unlater(surface...)
	}
	if len(undone) > 0 {
		s.undone(undone...)
	}
	s.dropAnswered(answered)
	s.lookAgainAt(again, now)
}

// lookAgainAt runs lookAtTabs by itself at at (0: not), unless it will sooner.
func (s *Service) lookAgainAt(at, now int64) {
	w := &s.watch
	if at == 0 || w.at > now && w.at <= at {
		return
	}
	if w.cancel != nil {
		w.cancel()
	}
	w.at = at
	w.cancel = s.Runtime.o.After(float64(at-now), s.TabsSeen)
}

// wasAsked is whether a chat was put off while pane asked something.
func wasAsked(asked map[string][]string, pane string) bool {
	for _, l := range asked {
		if slices.Contains(l, pane) {
			return true
		}
	}
	return false
}

// TabPrompted: a message is on its way to the agent in pane, so its chat is
// Done no more, however short the turn.
func (s *Service) TabPrompted(pane string) {
	if len(s.doneNow()) == 0 {
		return
	}
	go func() { // the sender may hold the locks MainChats takes
		for _, p := range s.watchedPanes(s.snapshotNow()) {
			if p.id == pane {
				s.undone(p.tabs...)
			}
		}
	}()
}

// The questions a chat was put off with: tab -> panes, beside
// later-tabs.json, whose readers take only numbers.

func (s *Service) laterAskedFile() string { return filepath.Join(s.dir(), "later-asked.json") }

func (s *Service) loadAskedLocked() {
	if s.later.asked != nil {
		return
	}
	s.later.asked = map[string][]string{}
	b, err := os.ReadFile(s.laterAskedFile())
	if err != nil {
		return
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b)))
	if err != nil {
		return
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	for _, t := range o.Keys() {
		for _, p := range asAnyList(o.Val(t)) {
			if id, ok := p.(string); ok && id != "" {
				s.later.asked[t] = append(s.later.asked[t], id)
			}
		}
	}
}

// keepAskedLocked keeps the marks of the tabs still in Later.
func (s *Service) keepAskedLocked(next map[string][]string) {
	for t, panes := range next {
		if _, ok := s.later.byTab[t]; !ok || len(panes) == 0 {
			delete(next, t)
		}
	}
	same := len(next) == len(s.later.asked)
	for t, panes := range next {
		same = same && slices.Equal(panes, s.later.asked[t])
	}
	if same {
		return
	}
	s.later.asked = next
	o := jsonx.NewObject()
	for _, t := range slices.Sorted(maps.Keys(next)) {
		o.Set(t, stringsAny(next[t]))
	}
	s.writeTabFile(s.laterAskedFile(), o)
}

func (s *Service) cloneAskedLocked() map[string][]string {
	s.loadAskedLocked()
	out := make(map[string][]string, len(s.later.asked))
	for t, panes := range s.later.asked {
		out[t] = slices.Clone(panes)
	}
	return out
}

// laterAskedNow is a copy of Later and of the questions its chats were put
// off with.
func (s *Service) laterAskedNow() (map[string]int64, map[string][]string) {
	s.later.mu.Lock()
	defer s.later.mu.Unlock()
	if !s.loadLaterLocked() {
		return nil, nil
	}
	return cloneLaterMap(s.later.byTab), s.cloneAskedLocked()
}

// dropAnswered forgets the questions no longer asked, so the next one in the
// same chat brings it back.
func (s *Service) dropAnswered(answered map[string]bool) {
	s.later.mu.Lock()
	defer s.later.mu.Unlock()
	next := s.cloneAskedLocked()
	for t, panes := range next {
		next[t] = slices.DeleteFunc(panes, func(p string) bool { return answered[p] })
	}
	s.keepAskedLocked(next)
}
