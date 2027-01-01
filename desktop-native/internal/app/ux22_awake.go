package app

import (
	"sync"
	"time"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// While a reply runs, or an agent in this computer's herdr works, the
// computer doesn't fall asleep from idleness: a long agent run left alone on
// a laptop otherwise stalls the moment the Mac sleeps, and the user comes
// back to half a turn (T3Code #34128). The display still sleeps, and a closed
// lid still sleeps; the hold ends as the last of them does.

// ux22KeepAwake holds the system awake until release; a test swaps it.
var ux22KeepAwake = func() (release func()) {
	if !mygo.App.IsReady() {
		return nil
	}
	return mygo.Power.KeepAwake("Alma's agents are working" /* as pmset -g assertions lists it */, false)
}

// ux22KeepAwakeOn is the saved general.keepAwakeWhileAgentsWork, default
// on (General → Behavior). The settings window writes a.settingsTree in
// an update, so turning it off lets go of a hold at once.
func (a *App) ux22KeepAwakeOn() bool {
	g, _ := a.settingsTree["general"].(map[string]any)
	v, ok := g["keepAwakeWhileAgentsWork"].(bool)
	return !ok || v
}

// ux22KeepAwakeForPhonesPath is Settings → Remote Access → Advanced → "Keep
// this computer awake for the phone", default off. On, the computer never
// sleeps from idleness while Alma runs (the display still does), so a phone
// reaching it through the relay finds it there: a Mac that sleeps drops the
// relay and only rejoins for a few seconds at each dark wake (Discord:
// Lifesign).
const ux22KeepAwakeForPhonesPath = "general.keepAwakeForPhones"

func (a *App) ux22KeepAwakeForPhones() bool {
	g, _ := a.settingsTree["general"].(map[string]any)
	v, _ := g["keepAwakeForPhones"].(bool)
	return v
}

// ux22AgentsSettle is how long the hold outlasts the last working agent in
// herdr: between two tool calls an agent can read as done for a moment, and
// the link to the server can drop and come back. A variable so tests can
// shorten it.
var ux22AgentsSettle = 45 * time.Second

// ux22Agents is whether an agent in this computer's herdr works, as
// ux22WatchAgents last saw it. UI thread only.
type ux22Agents struct {
	working bool
	settle  *time.Timer // the wait before working goes false
	stop    func()      // ends the watch; nil when none runs
}

// ux22AgentsWorking is whether st has an agent in the middle of a turn. One
// waiting for the user doesn't count: nothing moves until they are back.
func ux22AgentsWorking(st herdr.State) bool {
	if !st.Connected || !st.HerdrOnline {
		return false
	}
	for i := range st.Snapshot.Panes {
		if p := &st.Snapshot.Panes[i]; p.Agent != "" && !p.Sleeping && p.AgentStatus == herdr.StatusWorking {
			return true
		}
	}
	return false
}

// ux22WatchAgents follows the agents in s, this computer's herdr, for the
// hold on idle sleep: Claude Code or Codex at work in a pane is an agent
// working as much as Alma's own reply is (X: @wfg77177). Another computer's
// agents run on that computer, and its own Alma holds it awake.
func (a *App) ux22WatchAgents(s *herdr.Store) {
	var mu sync.Mutex // so the last change to check is the last one told
	was := false
	check := func() {
		mu.Lock()
		now := ux22AgentsWorking(s.State())
		same := now == was
		was = now
		mu.Unlock()
		if !same {
			a.updateIf(func() bool { a.ux22AgentsChanged(s); return false })
		}
	}
	a.awakeAgents.stop = s.Subscribe(check)
	check()
}

// ux22AgentsChanged takes the hold as an agent in s starts to work, and lets
// go once none has for ux22AgentsSettle.
func (a *App) ux22AgentsChanged(s *herdr.Store) {
	w := &a.awakeAgents
	if w.stop == nil {
		return // closed meanwhile
	}
	if w.settle != nil {
		w.settle.Stop()
		w.settle = nil
	}
	switch {
	case ux22AgentsWorking(s.State()):
		w.working = true
	case w.working:
		var t *time.Timer
		t = time.AfterFunc(ux22AgentsSettle, func() {
			a.updateIf(func() bool {
				if w.settle == t { // else an agent works again, or the app closed
					w.settle, w.working = nil, false
					a.ux22AwakeSync()
				}
				return false
			})
		})
		w.settle = t
	}
	a.ux22AwakeSync()
}

// ux22AwakeClose ends the watch and lets go of the hold.
func (a *App) ux22AwakeClose() {
	if w := &a.awakeAgents; w.stop != nil {
		w.stop()
		if w.settle != nil {
			w.settle.Stop()
		}
		*w = ux22Agents{}
	}
	if a.awakeRelease != nil {
		a.awakeRelease()
		a.awakeRelease = nil
	}
}

// ux22AwakeSync takes or lets go of the hold to match the replies and
// agents running (or the Remote Access setting). The main window's app alone
// holds it: a remote host's replies run on that host.
func (a *App) ux22AwakeSync() {
	if a.rc.parent != nil {
		return
	}
	busy := len(a.generating) > 0 || a.awakeAgents.working && a.hdsHerdrOn() || a.msgSubHasAnyRunning() || a.bdHasActiveRuns()
	want := (busy && a.ux22KeepAwakeOn()) || a.ux22KeepAwakeForPhones()
	switch {
	case want && a.awakeRelease == nil:
		a.awakeRelease = ux22KeepAwake()
	case !want && a.awakeRelease != nil:
		a.awakeRelease()
		a.awakeRelease = nil
	}
}
