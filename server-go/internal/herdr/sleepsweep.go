package herdr

// The sleep sweep and agent exits (index.ts sweepSleep, spawnedChats,
// recheckAwaitingAnswer, recheckGoingOn, noteAgentExits): chats nobody has
// used for a while are put to sleep, and a chat whose agent quit by itself
// is filed asleep as if a sweep had done it.

import (
	"errors"
	"math"
	"os"
	"strconv"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// SleepPrefs is the archive's sleep settings (archive.ts ArchiveSettings).
type SleepPrefs struct {
	SleepEnabled, ReapEnabled bool
	SleepMinutes, ReapMinutes float64
}

// SleepSweep is HerdrService's sweep over SleepCalls. Every hook may be
// nil: Online and MaySweep then say yes, the others no (or none).
type SleepSweep struct {
	Calls *SleepCalls
	Exits *AgentExits
	// SpawnedFile is spawned-chats.json: the chats `alma herdr new` opened
	// for a task ("": none).
	SpawnedFile string
	Prefs       func() SleepPrefs
	// Online is hub.isOnline; MaySweep is maySweep (claimSweep).
	Online   func() bool
	MaySweep func() bool
	// Follow is the task follow on a pane (this.watches.get).
	Follow func(paneID string) *FollowState
	// LastActive is when a pane's chat was last used (ok false: unknown).
	LastActive func(p *jsonx.Object) (ms float64, ok bool)
	// UsedWithin is whether a pane is known to have been used less than
	// idle ms ago without LastActive's look at its files (nil: never).
	UsedWithin func(p *jsonx.Object, idle float64) bool
	// Viewed: someone has the chat open; Closing: its tab is closing;
	// Restarting: its agent restarts; AtTerminal: the person is at its
	// terminal, so a quit there is theirs.
	Viewed, Closing, Restarting, AtTerminal func(paneID string) bool
	// WaitsOnAnswer: the agent asked the person something; GoesOn: it has
	// a loop scheduled or a goal not reached (keep-going.ts).
	WaitsOnAnswer, GoesOn func(paneID string) bool
	// Rest puts a sleeping chat's shell to rest (corerest.go) and answers
	// whether it did; nil: shells stay.
	Rest func(paneID string) (bool, error)
	// Archive archives a sleeping chat (closes its tab, Archive opens it
	// again) and Ptys is PtyUsage: the sweep keeps PtyReserve ptys free
	// (ptyroom.go). Nil: neither.
	Archive func(paneID string) error
	Ptys    func() (used, max int, ok bool)
	// AsleepMax is how many sleeping chats on this computer keep their
	// terminal; the sweep archives those over it (ptyroom.go). 0: no limit.
	AsleepMax int
	// Lost is the terminals that ended though nobody closed them, and Reopen
	// starts a shell in the place of one (corelost.go): the exit check opens
	// them again with their chats asleep (sleeplost.go). Nil: neither.
	Lost   func() ([]LostPane, error)
	Reopen func(paneID, cwd string) (pane, tab, workspace string, err error)
	// TypedInto: the person typed into its terminal just now, so an agent
	// that quit there was told to. An open terminal view alone (AtTerminal,
	// asked when this is nil) says nothing of that: a restart took the agent
	// under it, and its chat was forgotten.
	TypedInto func(paneID string) bool
	// AfterRestart: chats whose agent a restart took are put asleep with
	// sleeping and reaping off too, where they were left as bare shells.
	AfterRestart bool
	Warnf        func(format string, args ...any)

	// live, gone and reopened are reopenLost's, held by checking.
	live     map[string]livePane
	gone     map[string]*gonePane
	reopened map[string]float64

	mu sync.Mutex
	// freeMu: one FreePtys at a time (the sweep's and a new tab's).
	freeMu sync.Mutex
	// restChecked: when each sleeping chat's terminal was last rested or
	// found resting (or failed to), so each is asked once in a while.
	restChecked map[string]float64
	// restFound: when the sweep first found each sleeping chat asleep.
	restFound      map[string]float64
	sweeping       bool
	checking       bool
	awaitingAnswer []string
	goingOn        []string
	spawnedMissing map[string]float64
	// sleepBusy: the chats the sweep last couldn't put asleep (work left in
	// the background, a session herdr has wrong or doesn't name), and when:
	// tried again after SleepBusyRetryMS, so the oldest of them don't take
	// every turn and keep the ones behind them awake (Discord: JackL).
	sleepBusy map[string]float64
}

// SleepBusyRetryMS is how long the sweep leaves a chat it couldn't put
// asleep before trying it again.
const SleepBusyRetryMS = 10 * 60_000

func yes(f func() bool) bool { return f == nil || f() }

func has(f func(string) bool, id string) bool { return f != nil && f(id) }

func (w *SleepSweep) typedInto(id string) bool {
	if w.TypedInto != nil {
		return w.TypedInto(id)
	}
	return has(w.AtTerminal, id)
}

func (w *SleepSweep) warnf(format string, args ...any) {
	if w.Warnf != nil {
		w.Warnf(format, args...)
		return
	}
	w.Calls.logf(format, args...)
}

func (w *SleepSweep) prefs() SleepPrefs {
	if w.Prefs == nil {
		return SleepPrefs{}
	}
	return w.Prefs()
}

// begin takes the flag (sweeping or checking); false when it is taken.
func (w *SleepSweep) begin(flag *bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if *flag {
		return false
	}
	*flag = true
	return true
}

func (w *SleepSweep) end(flag *bool) {
	w.mu.Lock()
	*flag = false
	w.mu.Unlock()
}

func (w *SleepSweep) held(list *[]string, id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, x := range *list {
		if x == id {
			return true
		}
	}
	return false
}

func (w *SleepSweep) hold(list *[]string, id string) {
	if w.held(list, id) {
		return
	}
	w.mu.Lock()
	*list = append(*list, id)
	w.mu.Unlock()
}

// busyHeld is whether the sweep couldn't put the chat asleep within
// SleepBusyRetryMS.
func (w *SleepSweep) busyHeld(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.sleepBusy[id]
	return ok
}

// recheck lets go of the chats `still` no longer says to keep awake.
func (w *SleepSweep) recheck(list *[]string, still func(string) bool) {
	w.mu.Lock()
	ids := append([]string(nil), *list...)
	w.mu.Unlock()
	for _, id := range ids {
		if has(still, id) {
			continue
		}
		w.mu.Lock()
		for i, x := range *list {
			if x == id {
				*list = append((*list)[:i:i], (*list)[i+1:]...)
				break
			}
		}
		w.mu.Unlock()
	}
}

// Sweep is sweepSleep: puts the chats nobody has used for a while to sleep
// (four at most), and answers how many went. A chat Alma opened for a task
// goes soon after the task is over (SleepLimit); one someone has open, a
// task follows that still moves, another computer runs, or whose agent
// waits on an answer or goes on (a loop, a goal) stays awake.
func (w *SleepSweep) Sweep() int {
	w.mu.Lock()
	busy := w.sweeping
	w.mu.Unlock()
	// Claimed even when sleeping is off: the sweep is this Alma's, so
	// another Alma on the same herdr (a second data folder, a sandbox)
	// never takes it over and sleeps the chats by its own setting.
	if busy || !yes(w.Online) || !yes(w.MaySweep) {
		return 0
	}
	prefs := w.prefs()
	if !prefs.SleepEnabled && !prefs.ReapEnabled {
		return 0
	}
	if !w.begin(&w.sweeping) {
		return 0
	}
	defer w.end(&w.sweeping)
	c := w.Calls
	w.recheck(&w.awaitingAnswer, w.WaitsOnAnswer)
	w.recheck(&w.goingOn, w.GoesOn)
	var snapshot any
	if c.Router.Snapshot != nil {
		if s := c.Router.Snapshot(); s != nil {
			snapshot = s
		}
	}
	now := c.now()
	w.mu.Lock()
	for id, at := range w.sleepBusy {
		if now-at >= SleepBusyRetryMS {
			delete(w.sleepBusy, id)
		}
	}
	w.mu.Unlock()
	rule := ReapRule{Spawned: map[string]bool{}, Followed: func(id string) bool { return w.follow(id) != nil }}
	if prefs.SleepEnabled {
		ms := prefs.SleepMinutes * 60_000
		rule.SleepMS = &ms
	}
	if prefs.ReapEnabled {
		ms := prefs.ReapMinutes * 60_000
		rule.ReapMS = &ms
	}
	for _, id := range w.spawnedChats(snapshot, now) {
		rule.Spawned[id] = true
	}
	idle := math.Inf(1)
	if rule.SleepMS != nil {
		idle = *rule.SleepMS
	}
	picks := PickSleepable(snapshot, SleepPolicy{
		IdleMS: idle,
		IdleMSOf: func(p *jsonx.Object) (float64, bool) {
			id, _ := p.Val("pane_id").(string)
			if ms := SleepLimit(id, rule); ms != nil {
				return *ms, true
			}
			return 0, false
		},
		Now:      now,
		PerSweep: 4,
		LastActive: func(p *jsonx.Object) (float64, bool) {
			if w.LastActive == nil {
				return 0, false
			}
			return w.LastActive(p)
		},
		UsedWithin: w.UsedWithin,
		Keep: func(p *jsonx.Object) bool {
			id, _ := p.Val("pane_id").(string)
			return FollowKeepsAwake(w.follow(id), now) ||
				c.Router.elsewhere(id) != "" ||
				has(w.Viewed, id) ||
				has(w.Closing, id) ||
				c.Waking(id) ||
				c.Asleep.Has(id) ||
				w.held(&w.awaitingAnswer, id) ||
				w.held(&w.goingOn, id) ||
				w.busyHeld(id)
		},
	})
	n := 0
	for _, pick := range picks {
		id, _ := pick.Pane.Val("pane_id").(string)
		// Quitting the agent would cancel the question it asked.
		if has(w.WaitsOnAnswer, id) {
			w.hold(&w.awaitingAnswer, id)
			continue
		}
		// Quitting it would end its loop (a session cron, a wakeup) or stall its goal.
		if has(w.GoesOn, id) {
			w.hold(&w.goingOn, id)
			continue
		}
		if err := c.SleepPane(id); err != nil {
			// Whatever kept it awake, it keeps its turn from the others for
			// SleepBusyRetryMS: four chats that could never sleep took all
			// four turns of every sweep, and no other chat slept for days.
			w.mu.Lock()
			if w.sleepBusy == nil {
				w.sleepBusy = map[string]float64{}
			}
			w.sleepBusy[id] = now
			w.mu.Unlock()
			var re *RPCError
			if errors.As(err, &re) && re.Code == "busy" {
				c.logf("[herdr] %s stays awake for now: %s", id, re.Message)
				continue
			}
			w.warnf("[herdr] sleep %s: %s", id, err.Error())
			continue
		}
		w.mu.Lock()
		delete(w.sleepBusy, id)
		w.mu.Unlock()
		n++
	}
	if n > 0 {
		s := "s"
		if n == 1 {
			s = ""
		}
		c.logf("[herdr] put %d idle chat%s to sleep", n, s)
	}
	w.rest(snapshot, now, idle)
	w.makePtyRoom()
	w.limitAsleep()
	return n
}

// RestPerSweep is how many sleeping chats' shells one sweep rests at most;
// RestRecheckMS, how long before a chat's terminal is looked at again (a
// core that can't restart the rest gives a shell after a restart);
// RestIdleMS, the least a sleeping chat sits unused before its shell rests:
// one whose agent quit by itself may still be in use at its shell.
const (
	RestPerSweep  = 8
	RestRecheckMS = 30 * 60_000
	RestIdleMS    = 30 * 60_000
)

// rest rests the shells of sleeping chats nobody has used for idle (at
// least RestIdleMS): their agent is gone already, and their shell and what
// the shell keeps running go too. One someone has open, is typing into, or
// is waking stays as it is.
func (w *SleepSweep) rest(snapshot any, now, idle float64) {
	if w.Rest == nil {
		return
	}
	c := w.Calls
	if math.IsInf(idle, 1) || idle < RestIdleMS {
		idle = RestIdleMS
	}
	panes := map[string]*jsonx.Object{}
	for _, v := range asAnyList(routeField(snapshot, "panes")) {
		if p := objOf(v); p != nil {
			if id, ok := p.Val("pane_id").(string); ok {
				panes[id] = p
			}
		}
	}
	asleep := map[string]bool{}
	rested := 0
	for _, e := range c.Asleep.List() {
		id, _ := e.Val("pane_id").(string)
		asleep[id] = jsonx.Truthy(e.Val("asleep"))
		p := panes[id]
		if p == nil || !asleep[id] || rested >= RestPerSweep {
			continue
		}
		if c.Router.remoteAddress(id) != "" || has(w.Viewed, id) || has(w.Closing, id) || has(w.Restarting, id) ||
			has(w.AtTerminal, id) || c.Waking(id) || c.SleepOp(id) {
			continue
		}
		w.mu.Lock()
		if w.restFound == nil {
			w.restFound = map[string]float64{}
		}
		if _, ok := w.restFound[id]; !ok {
			w.restFound[id] = now
		}
		found := w.restFound[id]
		at, seen := w.restChecked[id]
		w.mu.Unlock()
		// What the maps know comes before the files: last active reads the
		// session's folder and every subagent's file in it, and this runs
		// each minute over every sleeping chat.
		if seen && now-at < RestRecheckMS {
			continue
		}
		// Last in use: when it went to sleep or was last active, else when
		// this sweep first found it asleep.
		last, known := e.Val("slept_at").(float64)
		if known && now-last < idle {
			continue // last active only makes it later
		}
		if w.LastActive != nil && w.UsedWithin != nil && w.UsedWithin(p, idle) {
			continue // so was it active less than that ago
		}
		if w.LastActive != nil {
			if at, ok := w.LastActive(p); ok {
				last, known = math.Max(last, at), true
			}
		}
		if !known {
			last = found
		}
		if now-last < idle {
			continue
		}

		did, err := w.Rest(id)
		w.mu.Lock()
		if w.restChecked == nil {
			w.restChecked = map[string]float64{}
		}
		w.restChecked[id] = now
		w.mu.Unlock()
		if err != nil {
			w.warnf("[herdr] rest %s: %s", id, err.Error())
			rested++ // a failure took as long as a rest
			continue
		}
		if did {
			rested++
		}
	}
	w.mu.Lock()
	for id := range w.restChecked {
		if !asleep[id] {
			delete(w.restChecked, id)
		}
	}
	for id := range w.restFound {
		if !asleep[id] {
			delete(w.restFound, id)
		}
	}
	w.mu.Unlock()
	if rested > 0 {
		c.logf("[herdr] rested %d sleeping chats' shells", rested)
	}
}

func (w *SleepSweep) follow(id string) *FollowState {
	if w.Follow == nil {
		return nil
	}
	return w.Follow(id)
}

// spawnedChats is the chats `alma herdr new` opened for a task that are
// still open. One gone from the snapshot for five minutes (its tab closed)
// is forgotten, so a pane id herdr hands out again later isn't taken for it.
func (w *SleepSweep) spawnedChats(snapshot any, now float64) []string {
	if w.SpawnedFile == "" {
		return nil
	}
	panes, _ := routeField(snapshot, "panes").([]any)
	// No panes at all: herdr is starting or restarting, not every tab closed.
	if len(panes) == 0 {
		return readOpenedFile(w.SpawnedFile)
	}
	ids := map[string]bool{}
	for _, p := range panes {
		if id, ok := routeField(p, "pane_id").(string); ok {
			ids[id] = true
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.spawnedMissing == nil {
		w.spawnedMissing = map[string]float64{}
	}
	for id := range w.spawnedMissing {
		if ids[id] {
			delete(w.spawnedMissing, id)
		}
	}
	left, err := pruneOpenedFile(w.SpawnedFile, func(id string) bool {
		if ids[id] {
			return false
		}
		since, seen := w.spawnedMissing[id]
		if !seen {
			w.spawnedMissing[id] = now
		} else if now-since > 5*60_000 {
			delete(w.spawnedMissing, id)
			return true
		}
		return false
	})
	if err != nil {
		w.warnf("[herdr] spawned chats: %s", err.Error())
		return readOpenedFile(w.SpawnedFile)
	}
	return left
}

// readOpenedFile is opened.ts readOpened: the file's non-empty strings;
// anything but an array is none.
func readOpenedFile(file string) []string {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(raw)))
	if err != nil {
		return nil
	}
	var ids []string
	for _, x := range asAnyList(v) {
		if s, ok := x.(string); ok && s != "" {
			ids = append(ids, s)
		}
	}
	return ids
}

// pruneOpenedFile is opened.ts pruneOpened: drops the ids gone says are
// gone, and rewrites the file only when one was.
func pruneOpenedFile(file string, gone func(id string) bool) ([]string, error) {
	ids := readOpenedFile(file)
	left := []string{}
	for _, id := range ids {
		if !gone(id) {
			left = append(left, id)
		}
	}
	if len(left) != len(ids) {
		if err := writeWhole(file, strconv.Itoa(os.Getpid()), []byte(jsonx.MarshalString(strs(left)))); err != nil {
			return nil, err
		}
	}
	return left, nil
}

// NoteExits is noteAgentExits: a chat whose agent quit by itself (it
// exited or crashed, or was told to quit in its terminal) is put asleep as
// if a sweep had done it, so the clients go on showing its chat and the
// next message opens its session again (AgentExits). Answers how many.
func (w *SleepSweep) NoteExits() int {
	w.mu.Lock()
	busy := w.checking
	w.mu.Unlock()
	if busy || !yes(w.Online) {
		return 0
	}
	// Only the Alma that sweeps watches for exits: Observe forgets the
	// panes it reports, so an exit seen while another Alma held the sweep
	// was lost and its chat never put asleep. Claimed before the setting
	// is read, as in Sweep.
	if !yes(w.MaySweep) {
		return 0
	}
	prefs := w.prefs()
	off := !prefs.SleepEnabled && !prefs.ReapEnabled
	if off && !w.AfterRestart {
		return 0
	}
	if !w.begin(&w.checking) {
		return 0
	}
	defer w.end(&w.checking)
	c := w.Calls
	var panes []*jsonx.Object
	for _, v := range c.Router.currentPanes() {
		p := objOf(v)
		if p == nil {
			continue
		}
		id, _ := p.Val("pane_id").(string)
		if c.Router.remoteAddress(id) == "" {
			panes = append(panes, p)
		}
	}
	str := func(v any) string { s, _ := v.(string); return s }
	exited, needLaunch := w.Exits.Observe(panes, c.now(),
		func(v any) bool {
			id := str(v)
			return c.Asleep.Has(id) || c.SleepOp(id) || c.Waking(id) || has(w.Closing, id) || has(w.Restarting, id)
		},
		func(v any) bool { return w.typedInto(str(v)) },
	)
	for _, n := range needLaunch {
		seen := w.Exits.Get(n.PaneID)
		if seen == nil {
			continue
		}
		agent, _ := seen.Val("agent").(string)
		if !isResumable(agent) {
			continue
		}
		flags, cwd := LaunchOf(c.agentDeps(), n.PaneID, agent)
		w.Exits.SetLaunch(n.PaneID, str(n.Session), flags, cwd)
	}
	n := w.reopenLost(panes)
	for _, e := range exited {
		id := str(e.Val("pane_id"))
		if off && w.Exits.Ran(id) {
			continue // it quit while Alma watched: with sleeping off, a shell is left
		}
		n++
		if c.Asleep.Has(id) {
			continue
		}
		c.Asleep.Add(e)
		c.logf("[herdr] %s's %s quit by itself; asleep on %s", id, jsonx.ToString(e.Val("agent")), jsonx.ToString(routeField(e, "agent_session", "value")))
	}
	if n > 0 {
		c.kick()
	}
	return n
}
