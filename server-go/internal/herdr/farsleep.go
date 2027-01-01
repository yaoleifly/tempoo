package herdr

// The sleeping chats of the other computers hc is connected to. A chat an
// Alma puts to sleep leaves only a shell in its terminal, and which agent
// and session it was is in that computer's own sleeping.json: here it was a
// terminal like any other, so opening the chat showed the shell in place of
// the conversation, and a message went to the shell. That computer's list is
// read through hc and laid over its terminals as this computer's own is.
//
// It stays that computer's: nothing of it is written here or there. Its Alma
// takes a chat off once it sees the agent run again.

import (
	"errors"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// farSleepIdleMS is how long a computer's list is good while none of its
	// terminals change.
	farSleepIdleMS = 30_000
	// For farSleepWatchMS after its terminals changed the list is looked at
	// every farSleepSoonMS: the agent is gone a moment before its chat is
	// written down as asleep.
	farSleepWatchMS = 20_000
	farSleepSoonMS  = 1_500
	// farSleepRetryMS is the longest wait between tries of a computer that
	// can't be read (it is away, or has no sh).
	farSleepRetryMS = 300_000
	// farSleepWait is how long a snapshot waits for a computer's first list:
	// without it a sleeping chat shows as a terminal at first.
	farSleepWait = 1500 * time.Millisecond
)

// farSleepScript prints "S <sum>" for the list and, unless the sum is the
// one had, the list after it. %s is had.
const farSleepScript = `f="${ALMA_HERDR_SHARED_DIR:-$HOME/.local/state/alma/herdr}/sleeping.json"
s=; [ -f "$f" ] && { s=$(cksum <"$f") || exit 3; }
echo "S $s"
[ -z "$s" ] || [ "$s" = '%s' ] || cat "$f"`

var farSum = regexp.MustCompile(`^[0-9]+ +[0-9]+$`)

// FarSleep keeps the other computers' sleeping chats.
type FarSleep struct {
	// List has them by the pane id they have here (hc:<machine>/t1). In
	// memory only.
	List *HerdrSleep
	// Changed hears that List did, outside a snapshot's own read (nil:
	// nobody).
	Changed func()

	exec  MachineExec
	now   func() float64
	async func(func())

	mu       sync.Mutex
	machines map[string]*farSleepLook
}

// farSleepLook is what is known of one computer's list.
type farSleepLook struct {
	sum       string // of the list last taken in, "" for none
	entries   []*jsonx.Object
	shells    map[string]bool // its terminals no agent runs in, by pane id here
	changedAt float64
	askedAt   float64
	asked     bool // at least once
	fails     int
	running   bool
}

func newFarSleep(exec MachineExec, now func() float64, async func(func())) *FarSleep {
	if now == nil {
		now = sleepNowMS
	}
	list := NewHerdrSleep("", nil)
	list.Now = now
	list.far, list.taken, list.chosen = true, map[string]*jsonx.Object{}, map[string]farChosen{}
	return &FarSleep{List: list, exec: exec, now: now, async: async, machines: map[string]*farSleepLook{}}
}

func farSleepPrefix(machine string) string { return CorePrefix + machine + "/" }

// due is whether the computer's list is to be read now.
func (l *farSleepLook) due(now float64, changed bool) bool {
	switch {
	case l.running:
		return false
	case !l.asked:
		return true
	case l.fails > 0:
		wait := float64(farSleepRetryMS)
		if l.fails < 8 {
			wait = min(wait, float64(int(farSleepSoonMS)<<l.fails))
		}
		return now-l.askedAt >= wait
	case changed:
		return true
	case now-l.changedAt < farSleepWatchMS:
		return now-l.askedAt >= farSleepSoonMS
	}
	return now-l.askedAt >= farSleepIdleMS
}

// Look reads the lists that are due, for a snapshot's terminals, and lays
// what is known over them; agentOf is the agent running in one ("" for
// none), far whether a machine's name is another computer (not a WSL distro,
// whose sleeping chats are this computer's).
func (f *FarSleep) Look(terminals []*jsonx.Object, agentOf func(*jsonx.Object) string, far func(machine string) bool) {
	shells := map[string]map[string]bool{}
	present := map[string]bool{}
	for _, t := range terminals {
		address := addressOf(t)
		name := MachineOf(address)
		if name == "" || !isLiveTerminal(t) {
			continue
		}
		if _, seen := present[name]; !seen {
			present[name] = far(name)
		}
		if !present[name] {
			continue
		}
		if shells[name] == nil {
			shells[name] = map[string]bool{}
		}
		if agentOf(t) == "" {
			shells[name][coreID(address)] = true
		}
	}
	now := f.now()
	var first []chan struct{}
	var reads []func()
	f.mu.Lock()
	for name := range f.machines {
		if !present[name] {
			delete(f.machines, name)
			f.List.TakeFar(farSleepPrefix(name), nil, nil)
		}
	}
	for name, here := range shells {
		l := f.machines[name]
		if l == nil {
			l = &farSleepLook{}
			f.machines[name] = l
		}
		changed := !maps.Equal(l.shells, here)
		if changed {
			l.shells, l.changedAt = here, now
		}
		f.List.TakeFar(farSleepPrefix(name), l.entries, here)
		if len(here) == 0 || !l.due(now, changed) {
			continue
		}
		isFirst := !l.asked
		l.asked, l.running, l.askedAt = true, true, now
		done := make(chan struct{})
		if isFirst {
			first = append(first, done)
		}
		reads = append(reads, func() {
			took := f.read(name, l)
			close(done)
			if took && f.Changed != nil {
				f.Changed()
			}
		})
	}
	f.mu.Unlock()
	for _, read := range reads {
		f.async(read)
	}
	if len(first) == 0 {
		return
	}
	late := time.NewTimer(farSleepWait)
	defer late.Stop()
	for _, done := range first {
		select {
		case <-done:
		case <-late.C:
			return
		}
	}
}

// read takes a computer's list in: whether it changed what is known.
func (f *FarSleep) read(name string, l *farSleepLook) bool {
	f.mu.Lock()
	had := l.sum
	f.mu.Unlock()
	sum, entries, err := f.ask(name, had)
	f.mu.Lock()
	defer f.mu.Unlock()
	l.running = false
	if err != nil {
		// What is known stays: a computer out of reach for a moment didn't
		// wake its chats.
		l.fails++
		return false
	}
	l.fails = 0
	if f.machines[name] != l || (sum == had && sum != "") {
		return false
	}
	l.sum, l.entries = sum, entries
	return f.List.TakeFar(farSleepPrefix(name), entries, l.shells)
}

var errFarSleep = errors.New("no sleeping list in the answer")

// ask is the list's sum and, when it isn't had, its chats under the pane
// ids they have here.
func (f *FarSleep) ask(name, had string) (sum string, entries []*jsonx.Object, err error) {
	res, err := f.exec(name, strings.Replace(farSleepScript, "%s", had, 1), 15)
	if err != nil {
		return "", nil, err
	}
	if res.Code != 0 {
		return "", nil, errFarSleep
	}
	// A login shell may have said something first.
	text := "\n" + strings.ReplaceAll(jsonx.DecodeUTF8(res.Stdout), "\r\n", "\n")
	at := strings.Index(text, "\nS ")
	if at < 0 {
		return "", nil, errFarSleep
	}
	line, body, _ := strings.Cut(text[at+3:], "\n")
	sum = strings.TrimSpace(line)
	if sum == "" {
		return "", nil, nil // no chat ever slept there
	}
	if !farSum.MatchString(sum) {
		return "", nil, errFarSleep
	}
	if sum == had {
		return sum, nil, nil
	}
	list, ok := parseSleeping([]byte(body))
	if !ok {
		return "", nil, errFarSleep
	}
	for _, e := range list {
		// Its own terminals only: not the old herdr's, nor those of a
		// computer it is itself connected to.
		id := jsStr(e.Val("pane_id"))
		if !isCoreID(id) || MachineOf(fromCoreID(id)) != "" {
			continue
		}
		e.Set("pane_id", farSleepPrefix(name)+fromCoreID(id))
		if as := objOf(e.Val("agent_session")); as != nil && jsStr(as.Val("agent")) == "" {
			as.Set("agent", e.Val("agent"))
		}
		entries = append(entries, e)
	}
	return sum, entries, nil
}

// farChosen is a permission mode picked here for a chat asleep on another
// computer, for that sleep of it.
type farChosen struct {
	sleep string
	args  any
	mode  string
}

// sleepKey tells one sleep of a chat from its next.
func sleepKey(p *jsonx.Object) string {
	return jsonx.ToString(routeField(p, "agent_session", "value")) + " " + jsonx.ToString(p.Val("slept_at"))
}

// farWokeMS is how long a chat woken from here isn't taken for asleep again:
// its computer's list may still have it, and its terminal not show the agent.
const farWokeMS = 10_000

// TakeFar puts entries, a computer's list, in place of the ones under
// prefix: whether that changed anything. Only those with a terminal in
// shells, the ones no agent runs in, are asleep: the list and the terminals
// are read at different times.
func (s *HerdrSleep) TakeFar(prefix string, entries []*jsonx.Object, shells map[string]bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, changed := s.Now(), false
	listed := make(map[string]bool, len(entries))
	for _, e := range entries {
		id := jsStr(e.Val("pane_id"))
		if !shells[id] {
			continue
		}
		listed[id] = true
		if at, ok := s.wokeAt[id]; ok {
			if now-at < farWokeMS {
				continue
			}
			delete(s.wokeAt, id)
		}
		if s.taken[id] == e && s.panes.has(id) {
			continue
		}
		p := e.Clone()
		if c, ok := s.chosen[id]; ok && c.sleep == sleepKey(e) {
			p.Set("args", c.args)
			p.Set("permission_mode", c.mode)
		} else {
			delete(s.chosen, id)
		}
		if old := s.panes.get(id); old == nil || jsonx.MarshalString(old) != jsonx.MarshalString(p) {
			changed = true
		}
		s.panes.set(id, p)
		s.taken[id] = e
	}
	for _, id := range append([]string(nil), s.panes.order...) {
		if !strings.HasPrefix(id, prefix) || listed[id] {
			continue
		}
		// One filed off its screen (Adopt) is on no list: it goes with its
		// terminal.
		if s.taken[id] == nil && shells[id] {
			continue
		}
		if p := s.panes.get(id); shells != nil {
			s.noteWoken(id, p, now)
		}
		s.panes.delete(id)
		delete(s.taken, id)
		changed = true
	}
	return changed
}

// sleepIn is the list that has the pane's sleep: another computer's (far)
// for its panes, else this one's. A far pane filed in this one's list, by an
// Alma from before, stays there.
func sleepIn(own *HerdrSleep, far func(paneID string) *HerdrSleep, paneID string) *HerdrSleep {
	if far == nil {
		return own
	}
	f := far(paneID)
	if f == nil || (own != nil && !f.Has(paneID) && own.Has(paneID)) {
		return own
	}
	return f
}

// farSleep is the other computers' sleeping list for a pane on one of them,
// nil for this computer's (a WSL distro's too).
func (r *Runtime) farSleep(paneID string) *HerdrSleep {
	if r.CoreSource == nil || r.Router.elsewhere(paneID) == "" {
		return nil
	}
	return r.CoreSource.Far.List
}

// SleepOf is the list that has the pane's sleep.
func (r *Runtime) SleepOf(paneID string) *HerdrSleep { return sleepIn(r.Sleep, r.farSleep, paneID) }

// farAccount is whether a sleeping chat on another computer runs on one of
// that computer's further logins, which can't be named from here.
func (r *Runtime) farAccount(paneID string) bool {
	if r.CoreSource == nil || r.farSleep(paneID) == nil {
		return false
	}
	t, err := r.CoreSource.terminal(fromCoreID(paneID))
	if err != nil {
		return false
	}
	id, _ := labelOf(t, AccountLabel)
	return id != ""
}
