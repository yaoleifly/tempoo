package herdr

// Putting a chat to sleep (index.ts sleepPane, backgroundOf; restart.ts
// sleepAgent, launchOf, quit): its agent quits, its tab stays, and what
// opens its session again is kept in the sleeping chats.

import (
	"context"
	"math"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// AgentDeps is restart.ts RestartDeps over a call function: Pause is
// deps.sleep, Kill is process.kill (nil: the process group a negative pid
// names), SessionOf is agySessionOf ("" for none; nil: none).
type AgentDeps struct {
	Call      func(method string, params any, timeout time.Duration) (any, error)
	Pause     func(ms int)
	Kill      func(pid float64, sig string)
	SessionOf func(paneID string) string
}

func (d AgentDeps) kill(pid float64, sig string) {
	if d.Kill != nil {
		d.Kill(pid, sig)
		return
	}
	if pid >= 0 || pid != math.Trunc(pid) || math.IsInf(pid, 0) {
		return // process.kill throws, and restart.ts ignores it
	}
	_ = killProcessGroup(int(-pid), sig) // restart.ts ignores a failed kill
}

func (d AgentDeps) processInfo(paneID string) (*jsonx.Object, error) {
	got, err := d.Call("pane.process_info", obj("pane_id", paneID), 10*time.Second)
	if err != nil {
		return nil, err
	}
	return objOf(routeField(got, "process_info")), nil
}

// leaderOf is the foreground group's leader: its pid is the group's.
func leaderOf(proc *jsonx.Object) (group any, leader *jsonx.Object) {
	if proc == nil {
		return nil, nil
	}
	group = proc.Val("foreground_process_group_id")
	for _, p := range asAnyList(proc.Val("foreground_processes")) {
		if o := objOf(p); o != nil && sameJS(o.Val("pid"), group) {
			return group, o
		}
	}
	return group, nil
}

// LaunchOf is launchOf: the flags and folder the agent in a pane was
// started with ("" cwd for none).
func LaunchOf(d AgentDeps, paneID, agent string) (flags []string, cwd string) {
	proc, err := d.processInfo(paneID)
	if err != nil {
		proc = nil
	}
	_, leader := leaderOf(proc)
	flags = keptFlags(agent, stringsIn(routeField(leader, "argv")))
	if c, ok := routeField(leader, "cwd").(string); ok {
		cwd = c
	}
	return flags, cwd
}

// SleepAgent is sleepAgent: quits the agent in paneID and leaves the shell,
// answering what opens its session again. before gets it, with the session
// as the sleeping chat keeps it, before the agent is told to quit.
func SleepAgent(d AgentDeps, paneID string, before func(launch PaneLaunch, session *jsonx.Object)) (PaneLaunch, error) {
	got, err := d.Call("pane.get", obj("pane_id", paneID), 10*time.Second)
	if err != nil {
		return PaneLaunch{}, err
	}
	pane := objOf(routeField(got, "pane"))
	if pane == nil {
		return PaneLaunch{}, &RPCError{Code: "pane_not_found", Message: "no such pane"}
	}
	agentV := routeField(pane, "agent_session", "agent")
	if agentV == nil {
		agentV = pane.Val("agent")
	}
	if pane.Val("agent") == "omp" {
		agentV = "omp"
	}
	agent, _ := agentV.(string)
	var session any
	if agent == "agy" && d.SessionOf != nil {
		if id, ok := pane.Val("pane_id").(string); ok {
			if s := d.SessionOf(id); s != "" {
				session = s
			}
		}
	}
	if session == nil {
		session = routeField(pane, "agent_session", "value")
	}
	if !jsonx.Truthy(pane.Val("agent")) || !isResumable(agent) {
		name := "this agent"
		if agentV != nil {
			name = jsonx.ToString(agentV)
		}
		return PaneLaunch{}, &RPCError{Code: "unsupported_agent", Message: name + " can't be opened again later"}
	}
	if !jsonx.Truthy(session) {
		return PaneLaunch{}, &RPCError{Code: "no_agent_session", Message: "the agent has no session to open again"}
	}
	sessionID := jsonx.ToString(session)
	proc, err := d.processInfo(paneID)
	if err != nil {
		return PaneLaunch{}, err
	}
	group, leader := leaderOf(proc)
	launch := PaneLaunch{Agent: agent, Session: sessionID, Flags: keptFlags(agent, stringsIn(routeField(leader, "argv")))}
	if c := routeField(leader, "cwd"); jsonx.Truthy(c) {
		launch.Cwd = jsonx.ToString(c)
	} else if c := pane.Val("foreground_cwd"); jsonx.Truthy(c) {
		launch.Cwd = jsonx.ToString(c)
	}
	if before != nil {
		as := jsonx.NewObject()
		if agent == "agy" {
			as.Set("agent", "agy")
			as.Set("kind", "id")
		} else if o := objOf(pane.Val("agent_session")); o != nil {
			as = o.Clone()
		}
		as.Set("value", session)
		before(launch, as)
	}
	if g, ok := group.(float64); ok && g != 0 && !sameJS(group, routeField(proc, "shell_pid")) {
		if err := quitAgent(d, paneID, g, routeField(proc, "shell_pid")); err != nil {
			return PaneLaunch{}, err
		}
	}
	return launch, nil
}

// quitAgent is quit: Esc, then Ctrl-C twice (how Claude, Codex, pi and omp
// all quit); the process group killed if it won't.
func quitAgent(d AgentDeps, paneID string, group float64, shell any) error {
	gone := func() bool {
		p, err := d.processInfo(paneID)
		if err != nil || p == nil {
			return false
		}
		sh := p.Val("shell_pid")
		if sh == nil {
			sh = shell
		}
		fg := p.Val("foreground_process_group_id")
		return sameJS(fg, sh) || !sameJS(fg, group)
	}
	waitGone := func(ms int) bool {
		for waited := 0; waited < ms; waited += pollMS {
			if gone() {
				return true
			}
			d.Pause(pollMS)
		}
		return gone()
	}
	keys := func(k string) {
		_, _ = d.Call("pane.send_keys", obj("pane_id", paneID, "keys", keysOf(k)), 10*time.Second)
	}

	keys("esc")
	d.Pause(300)
	keys("ctrl+c")
	d.Pause(200)
	keys("ctrl+c")
	if waitGone(quitGraceMS / 2) {
		return nil
	}
	// Something in the input box ate the first press.
	keys("ctrl+c")
	d.Pause(200)
	keys("ctrl+c")
	if waitGone(quitGraceMS / 2) {
		return nil
	}
	// The whole job: the agent and the MCP servers it started.
	d.kill(-group, "SIGTERM")
	if waitGone(killGraceMS) {
		return nil
	}
	d.kill(-group, "SIGKILL")
	if waitGone(killGraceMS) {
		return nil
	}
	return &RPCError{Code: "quit_timeout", Message: "the agent didn't quit"}
}

// agentDeps is directDeps.
func (c *SleepCalls) agentDeps() AgentDeps {
	return AgentDeps{Call: c.callDirect, Pause: c.pause, Kill: c.Kill, SessionOf: c.SessionOf}
}

// paneSession is the snapshot's pane (nil when it has none).
func (c *SleepCalls) paneSession(paneID string) *jsonx.Object {
	for _, v := range c.Router.currentPanes() {
		if p := objOf(v); p != nil && p.Val("pane_id") == paneID {
			return p
		}
	}
	return nil
}

// jsHead is s.slice(0, n), counted in UTF-16 units as JS counts.
func jsHead(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

// SleepPane is sleepPane: quits a chat's agent and keeps its tab; the first
// input wakes it (WakePane). A chat in use, or whose agent left work
// running, is RPCError busy.
func (c *SleepCalls) SleepPane(paneID string) error {
	if c.Asleep.Has(paneID) || c.Waking(paneID) {
		return nil
	}
	// A WSL distro's is this computer's: quitting its agent gives this
	// computer's memory back (Discord: krin).
	if c.Router.elsewhere(paneID) != "" {
		return &RPCError{Code: "unsupported", Message: "chats on another computer stay awake"}
	}
	shown := c.paneSession(paneID)
	if shown == nil {
		return &RPCError{Code: "not_found", Message: "no herdr chat " + paneID}
	}
	if st := shown.Val("agent_status"); st == "working" || st == "blocked" {
		return &RPCError{Code: "busy", Message: "the chat is in use"}
	}
	// herdr has another session than the one the agent holds: resumed, it
	// would open the wrong one.
	if routeField(shown, "agent_session", "source") == "alma:held" {
		return &RPCError{Code: "busy", Message: "herdr has the agent's session wrong"}
	}
	if left := c.backgroundOf(paneID); len(left) > 0 {
		cmds := make([]string, len(left))
		for i, p := range left {
			cmds[i] = jsHead(p.Command, 60)
		}
		return &RPCError{Code: "busy", Message: "the agent still runs " + strings.Join(cmds, "; ")}
	}
	d := c.agentDeps()
	end := c.BeginSleepOp(paneID)
	err := c.sleepOp(d, paneID, shown)
	if err != nil {
		c.Asleep.Remove(paneID)
	}
	end(err)
	c.kick()
	return err
}

func (c *SleepCalls) sleepOp(d AgentDeps, paneID string, shown *jsonx.Object) error {
	_, err := SleepAgent(d, paneID, func(launch PaneLaunch, session *jsonx.Object) {
		e := jsonx.NewObject()
		e.Set("pane_id", paneID)
		tab, hasTab := shown.Get("tab_id")
		setIfDefined(e, "tab_id", tab, hasTab)
		ws, hasWs := shown.Get("workspace_id")
		setIfDefined(e, "workspace_id", ws, hasWs)
		e.Set("agent", launch.Agent)
		e.Set("agent_session", session)
		e.Set("args", strs(launch.Flags))
		if launch.Cwd != "" {
			e.Set("cwd", launch.Cwd)
		} else {
			e.Set("cwd", nil)
		}
		if t := shown.Val("terminal_title_stripped"); jsonx.Truthy(t) {
			e.Set("terminal_title", t)
		} else {
			e.Set("terminal_title", nil)
		}
		e.Set("slept_at", c.now())
		e.Set("asleep", false)
		c.Asleep.Add(e)
	})
	if err != nil {
		return err
	}
	// herdr sees the shell a moment after the agent exits.
	for waited := 0; ; waited += 250 {
		got, err := c.Router.CallDirect("pane.get", obj("pane_id", paneID), 10*time.Second)
		if err != nil {
			return err
		}
		if now := objOf(routeField(got, "pane")); now == nil || !jsonx.Truthy(now.Val("agent")) {
			break
		}
		if waited >= 8_000 {
			return &RPCError{Code: "quit_timeout", Message: "the agent didn't quit"}
		}
		d.Pause(250)
	}
	c.Asleep.MarkAsleep(paneID)
	c.logf("[herdr] %s is asleep", paneID)
	if c.Notice != nil {
		c.Notice(paneID)
	}
	return nil
}

// backgroundOf is what the pane's agent left running in the background
// (BackgroundWork): a shell, a server, a subagent. Where the processes
// can't be listed (Windows) nothing is known to run; a WSL distro lists its
// own.
func (c *SleepCalls) backgroundOf(paneID string) []SleepProc {
	machine := MachineOf(c.Router.remoteAddress(paneID))
	if machine == "" && runtime.GOOS == "windows" || machine != "" && c.MachinePs == nil {
		return nil
	}
	info, err := c.Router.CallDirect("pane.process_info", obj("pane_id", paneID), 3*time.Second)
	if err != nil {
		info = nil
	}
	var fg []float64
	for _, p := range asAnyList(routeField(info, "process_info", "foreground_processes")) {
		pid := jsonx.ToNumber(routeField(p, "pid"))
		if pid > 0 && pid == math.Trunc(pid) && !math.IsInf(pid, 0) {
			fg = append(fg, pid)
		}
	}
	if len(fg) == 0 {
		return nil
	}
	if machine != "" {
		return BackgroundWork(ParseSleepPs(c.MachinePs(machine)), fg, 30)
	}
	return BackgroundWork(c.processesUnder(fg), fg, 30)
}

// processesUnder is the processes fg names and what runs under them: asked
// of the kernel on macOS, where a command line is read only for these few;
// elsewhere the whole of ps's list.
func (c *SleepCalls) processesUnder(fg []float64) []SleepProc {
	if c.Ps == nil {
		if procs, ok := nativeProcesses(); ok {
			return sleepProcsUnder(procs, fg, c.now())
		}
	}
	return ParseSleepPs(c.ps())
}

// sleepProcsUnder is procs' part from the processes roots names down, as
// ParseSleepPs reads them.
func sleepProcsUnder(procs *Processes, roots []float64, now float64) []SleepProc {
	children := map[int][]int{}
	for _, pid := range procs.Order {
		parent := procs.By[pid].PPID
		children[parent] = append(children[parent], pid)
	}
	var out []SleepProc
	seen := map[int]bool{}
	next := make([]int, 0, len(roots))
	for _, r := range roots {
		next = append(next, int(r))
	}
	for len(next) > 0 {
		pid := next[0]
		next = next[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		p, ok := procs.At(pid)
		if !ok {
			continue
		}
		out = append(out, SleepProc{
			Pid: float64(pid), Ppid: float64(p.PPID),
			Age: math.Max(0, math.Floor((now-p.Start)/1000)), Command: p.Command,
		})
		next = append(next, children[pid]...)
	}
	return out
}

// ps is `ps -axo pid=,ppid=,etime=,command=` ("" when it fails).
func (c *SleepCalls) ps() string {
	if c.Ps != nil {
		return c.Ps()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,etime=,command=").Output()
	if err != nil {
		return ""
	}
	return string(out)
}
