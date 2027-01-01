package herdr

// Sleeping chats in the call path (index.ts call, wakePane, callAwake,
// pruneSleep; restart.ts startSession): typing into a sleeping chat opens
// its agent's session again first, and pane.get shows a sleeping pane as
// its agent's, as the snapshot does.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// SleepCalls is HerdrService.call over the router's CallDirect, with the
// sleeping chats (Asleep) woken on the way.
type SleepCalls struct {
	Router *CallRouter
	Asleep *HerdrSleep
	// Far is PaneExtras.Far; FarAccount whether a sleeping chat on another
	// computer is on a further login there (nil: none is).
	Far        func(paneID string) *HerdrSleep
	FarAccount func(paneID string) bool
	// Kick is hub.kick(); LastUsed is lastUsed.set; Now is Date.now (nil:
	// the clock); RandHex is Math.random().toString(16).slice(2, 10) (nil:
	// 8 random hex digits); Pause the waits (nil: Router.Sleep, else
	// time.Sleep); Logf the log.
	Kick     func()
	LastUsed func(paneID string, at float64)
	Now      func() float64
	RandHex  func() string
	Pause    func(ms int)
	Logf     func(format string, args ...any)
	// Kill is process.kill (nil: the process group a negative pid names);
	// Ps is `ps -axo pid=,ppid=,etime=,command=` (nil: run it); SessionOf
	// is agySessionOf ("" for none).
	Kill      func(pid float64, sig string)
	Ps        func() string
	SessionOf func(paneID string) string

	// MachinePs is Ps run on one of hc's machines, a WSL distro ("" when it
	// can't be asked; nil: none can).
	MachinePs func(machine string) string

	// WakeShell runs a resting terminal's shell again (corerest.go) before
	// the agent is started in it; nil: none rests.
	WakeShell func(paneID string) error

	// PaneAccount is the further login a core pane was started on ({} for
	// none); passed to agent.start on wake as a fallback if Accounts.Where
	// does not find the session file, matching restart.go.
	PaneAccount func(paneID string) AgentAccount

	// Woken hears the permission mode a sleeping agent was started again
	// with, before its sleeping entry, which held it, is put away (nil:
	// nobody).
	Woken func(paneID, mode string)

	// Prompted hears of each message on its way to a pane (nil: nobody).
	Prompted func(pane, text string)
	// Sending holds a message to a pane back while the pane's input box is in
	// use, and is told when the message has gone in (nil: it never is).
	Sending func(pane string) (done func())
	// Notice leaves a line in a chat's terminal once its agent is asleep,
	// so the shell it is left with reads as sleep, not a crash (Discord:
	// ylorn); nil: none.
	Notice func(paneID string)
	// Forgotten hears each chat PruneSleep took off the list; nil: nobody.
	Forgotten func(entry *jsonx.Object)

	mu           sync.Mutex
	waking       map[string]*sleepRun
	sleepOps     map[string]*sleepRun
	sleepMissing map[string]float64
}

// sleepRun is a wake (or a sleep) under way: done closes when it is over.
type sleepRun struct {
	done chan struct{}
	err  error
}

func (c *SleepCalls) pause(ms int) {
	switch {
	case c.Pause != nil:
		c.Pause(ms)
	case c.Router != nil && c.Router.Sleep != nil:
		c.Router.Sleep(ms)
	default:
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
}

func (c *SleepCalls) now() float64 {
	if c.Now != nil {
		return c.Now()
	}
	return sleepNowMS()
}

func (c *SleepCalls) kick() {
	if c.Kick != nil {
		c.Kick()
	}
}

func (c *SleepCalls) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (c *SleepCalls) randHex() string {
	if c.RandHex != nil {
		return c.RandHex()
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Call is call(): a call that types into a sleeping chat wakes its agent
// first (WakeTarget); pane.get shows a sleeping pane as its agent's.
func (c *SleepCalls) Call(method string, params any, timeout time.Duration) (any, error) {
	if pane, text, ok := promptedText(method, params); ok {
		if c.Sending != nil {
			defer c.Sending(pane)()
		}
		if c.Prompted != nil {
			c.Prompted(pane, text)
		}
	}
	if target, ok := WakeTarget(method, params); ok && sleepIn(c.Asleep, c.Far, target).Has(target) {
		if err := c.WakePane(target); err != nil {
			return nil, err
		}
		return c.callAwake(method, params, timeout)
	}
	out, err := c.Router.CallDirect(method, params, timeout)
	if method != "pane.get" || err != nil {
		return out, err
	}
	r := objOf(out)
	if r == nil {
		return out, nil
	}
	pane := objOf(r.Val("pane"))
	if pane == nil || !jsonx.Truthy(pane.Val("pane_id")) {
		return out, nil
	}
	id, _ := pane.Val("pane_id").(string)
	ov, _ := sleepIn(c.Asleep, c.Far, id).Overlay(id, pane)
	if ov == nil {
		return out, nil
	}
	shown := pane.Clone()
	for _, k := range ov.Keys() {
		shown.Set(k, ov.Val(k))
	}
	res := r.Clone()
	res.Set("pane", shown)
	return res, nil
}

// WakePane opens a sleeping chat's session again in its pane and waits
// until the agent takes input. One wake per pane at a time: a second
// caller waits for the first one's.
func (c *SleepCalls) WakePane(paneID string) error {
	c.mu.Lock()
	if run := c.waking[paneID]; run != nil {
		c.mu.Unlock()
		<-run.done
		return run.err
	}
	run := &sleepRun{done: make(chan struct{})}
	if c.waking == nil {
		c.waking = map[string]*sleepRun{}
	}
	c.waking[paneID] = run
	c.mu.Unlock()
	run.err = c.wake(paneID)
	c.mu.Lock()
	delete(c.waking, paneID)
	c.mu.Unlock()
	c.kick()
	close(run.done)
	return run.err
}

// Waking is whether a wake of the pane is under way (this.waking.has).
func (c *SleepCalls) Waking(paneID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waking[paneID] != nil
}

// BeginSleepOp marks the pane as going to sleep (this.sleepOps.set); a wake
// waits for end, which takes the sleep's outcome.
func (c *SleepCalls) BeginSleepOp(paneID string) (end func(err error)) {
	run := &sleepRun{done: make(chan struct{})}
	c.mu.Lock()
	if c.sleepOps == nil {
		c.sleepOps = map[string]*sleepRun{}
	}
	c.sleepOps[paneID] = run
	c.mu.Unlock()
	return func(err error) {
		c.mu.Lock()
		if c.sleepOps[paneID] == run {
			delete(c.sleepOps, paneID)
		}
		c.mu.Unlock()
		run.err = err
		close(run.done)
	}
}

// SleepOp is whether the pane is going to sleep now (this.sleepOps.has).
func (c *SleepCalls) SleepOp(paneID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sleepOps[paneID] != nil
}

func (c *SleepCalls) wake(paneID string) error {
	c.mu.Lock()
	op := c.sleepOps[paneID]
	c.mu.Unlock()
	if op != nil {
		<-op.done // its failure is the sleep's, not this wake's
	}
	sleep := sleepIn(c.Asleep, c.Far, paneID)
	e := sleep.Get(paneID)
	if e == nil || !jsonx.Truthy(e.Val("asleep")) {
		return nil
	}
	session, _ := routeField(e, "agent_session", "value").(string)
	if session == "" {
		return nil
	}
	got, err := c.Router.CallDirect("pane.get", obj("pane_id", paneID), 10*time.Second)
	if err != nil {
		return err
	}
	if now := objOf(routeField(got, "pane")); now == nil || !jsonx.Truthy(now.Val("agent")) {
		agent := jsonx.ToString(e.Val("agent"))
		if c.FarAccount != nil && c.FarAccount(paneID) {
			// Started from here it would be on that computer's first login.
			return rpcErr("invalid_state", "this chat runs on one of the other "+agent+" accounts of "+MachineOf(fromCoreID(paneID))+": open it in Alma there first")
		}
		c.logf("[herdr] waking %s: %s %s", paneID, agent, session)
		cwd, _ := e.Val("cwd").(string)
		pm, _ := e.Val("permission_mode").(string)
		launch := PaneLaunch{Agent: agent, Session: session, Flags: stringsIn(e.Val("args")), Cwd: cwd, PermissionMode: ParsePermissionMode(pm)}
		if c.PaneAccount != nil {
			if x := c.PaneAccount(paneID); x.Agent == agent {
				launch.Account = x.ID
			}
		}
		// Its shell first: the cd StartSession may type must reach a shell.
		if c.WakeShell != nil {
			if err := c.WakeShell(paneID); err != nil {
				return err
			}
		}
		if _, err := StartSession(c.callDirect, c.pause, c.randHex, paneID, launch); err != nil {
			return err
		}
		// agent.start returns once the agent is up; wait, briefly, for the
		// snapshot to say it is waiting for input.
		for waited := 0; waited < 15_000; waited += 500 {
			c.kick()
			c.pause(500)
			if c.readyIn(paneID) {
				break
			}
		}
		mode := launch.PermissionMode
		if mode == "" && HasExplicitPermissionFlag(agent, launch.Flags) {
			mode = ParsePermissionMode(PermissionModeFromArgs(agent, launch.Flags))
		}
		if c.Woken != nil && mode != "" {
			c.Woken(paneID, mode)
		}
	}
	sleep.Wake(paneID, -1)
	if c.LastUsed != nil {
		c.LastUsed(paneID, c.now())
	}
	return nil
}

// readyIn is whether the snapshot shows the pane's agent awake and waiting.
func (c *SleepCalls) readyIn(paneID string) bool {
	for _, v := range c.Router.currentPanes() {
		p := objOf(v)
		if p == nil || p.Val("pane_id") != paneID {
			continue
		}
		st := p.Val("agent_status")
		return jsonx.Truthy(p.Val("agent")) && !jsonx.Truthy(p.Val("sleeping")) && (st == "idle" || st == "done")
	}
	return false
}

func (c *SleepCalls) callDirect(method string, params any, timeout time.Duration) (any, error) {
	return c.Router.CallDirect(method, params, timeout)
}

// callAwake is a call into a pane just woken: its agent may still say it
// isn't ready (agent_not_ready), for up to 30s.
func (c *SleepCalls) callAwake(method string, params any, timeout time.Duration) (any, error) {
	for waited := 0; ; waited += 500 {
		r, err := c.Router.CallDirect(method, params, timeout)
		if err == nil {
			return r, nil
		}
		var re *RPCError
		if !errors.As(err, &re) || re.Code != "agent_not_ready" || waited >= 30_000 {
			return nil, err
		}
		c.pause(500)
	}
}

// PruneSleep forgets sleeping chats whose tab has been gone over five
// minutes (closed); ids is every pane the snapshot has.
func (c *SleepCalls) PruneSleep(ids map[string]bool) {
	now := c.now()
	var forgotten []*jsonx.Object
	defer func() {
		if c.Forgotten != nil {
			for _, e := range forgotten {
				c.Forgotten(e)
			}
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sleepMissing == nil {
		c.sleepMissing = map[string]float64{}
	}
	for _, e := range c.Asleep.List() {
		id, _ := e.Val("pane_id").(string)
		if ids[id] {
			delete(c.sleepMissing, id)
			continue
		}
		since, seen := c.sleepMissing[id]
		if !seen {
			c.sleepMissing[id] = now
		} else if now-since > 5*60_000 {
			c.Asleep.Remove(id)
			delete(c.sleepMissing, id)
			forgotten = append(forgotten, e)
		}
	}
}

// KeepAsleep starts PruneSleep's five minutes again for a sleeping chat
// whose terminal is still to be opened again (sleeplost.go).
func (c *SleepCalls) KeepAsleep(paneID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sleepMissing, paneID)
}

// PaneLaunch is what it takes to open an agent's session again in the
// same pane (restart.ts PaneLaunch).
type PaneLaunch struct {
	Agent, Session string
	Flags          []string
	Cwd            string // "" for none
	PermissionMode string // "" for none
	Account        string // "" for none
}

func stringsIn(v any) []string {
	var out []string
	for _, x := range asAnyList(v) {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func asAnyList(v any) []any { l, _ := v.([]any); return l }

// StartSession is startSession: opens launch's session in paneID once its
// shell is back, from the folder it ran in, and answers the started
// agent's name once herdr has it running; an agent.start that fails is
// RPCError start_failed.
func StartSession(call func(method string, params any, timeout time.Duration) (any, error), pause func(ms int), randHex func() string, paneID string, launch PaneLaunch) (string, error) {
	// herdr notices the shell prompt a moment after the agent exits, and
	// agent.start refuses the pane until it has.
	var now *jsonx.Object
	for waited := 0; ; waited += pollMS {
		got, err := call("pane.get", obj("pane_id", paneID), 10*time.Second)
		if err != nil {
			return "", err
		}
		now = objOf(routeField(got, "pane"))
		if now == nil || !jsonx.Truthy(now.Val("agent")) || waited >= settleMS {
			break
		}
		pause(pollMS)
	}
	// Claude keeps sessions per folder: open it where it was.
	if cwd := launch.Cwd; cwd != "" && now != nil {
		if fg := now.Val("foreground_cwd"); jsonx.Truthy(fg) && fg != cwd {
			cd := "cd -- '" + strings.ReplaceAll(cwd, "'", `'\''`) + "'"
			if _, err := call("pane.send_text", obj("pane_id", paneID, "text", cd), 10*time.Second); err != nil {
				return "", err
			}
			if _, err := call("pane.send_keys", obj("pane_id", paneID, "keys", keysOf("enter")), 10*time.Second); err != nil {
				return "", err
			}
		}
	}
	name := launch.Agent + "-" + randHex()
	start := obj("name", name, "kind", launch.Agent, "pane_id", paneID, "args", strs(resumeArgs(launch.Agent, launch.Flags, launch.Session)), "timeout_ms", float64(startTimeoutMS))
	if launch.PermissionMode != "" {
		start.Set("permission_mode", launch.PermissionMode)
	}
	if launch.Account != "" {
		start.Set("account", launch.Account)
	}
	for attempt := 1; ; attempt++ {
		_, err := call("agent.start", start, (startTimeoutMS+10_000)*time.Millisecond)
		if err == nil {
			return name, nil
		}
		if attempt < 4 && notAvailableShell.MatchString(err.Error()) {
			pause(1_000)
			continue
		}
		return "", &RPCError{Code: "start_failed", Message: err.Error()}
	}
}
