package herdr

// The reading and typing half of core-source.ts callCore: pane.read,
// pane.send_keys, pane.send_text, pane.process_info, agent.start
// (startAgent, waitForShellPrompt) and agent.prompt, and isCoreCall.

import (
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// typedRecentlyMS is TYPED_RECENTLY_MS: keys sent this soon after typing
// go as the bytes they are, on the attach the typing used (hc's
// terminal.keys would take its time to start one again).
const typedRecentlyMS = 4_000

// CoreTerminalIO is the part of CoreClient that attaches to a terminal:
// what pane.read, the keys and agent.start need beyond Call.
type CoreTerminalIO interface {
	Observe(terminal string, history int, timeout time.Duration) (CoreScreenRead, error)
	Type(terminal, data string, cols, rows int, timeout time.Duration) error
}

// coreTyping is CoreSource's own typing state: when each terminal was last
// typed into, the agents agent.start named, the new shells' screens.
type coreTyping struct {
	mu           sync.Mutex
	typedAt      map[string]float64
	started      map[string]string
	// startedAt is when agent.start last brought an agent up in a pane.
	startedAt map[string]float64
	// piKeepers: the pi (its pid) in each terminal that keeps a message it
	// isn't ready for (pisend.go).
	piKeepers    map[string]float64
	shellScreens map[string]shellScreen
	// goalAsk: until when a Codex just resumed may still open "Resume
	// paused goal?" (closeGoalPrompt).
	goalAsk map[string]float64
}

type shellScreen struct {
	text  string
	since float64
}

// procLoad is processesLoading: a process list under way.
type procLoad struct {
	mu      sync.Mutex
	inline  bool
	pending func()
	loading chan struct{}
	// at is when the list in hand was asked for, in ms.
	at float64
}

// listedAt is when the process list in hand was asked for; 0 for none.
func (s *CoreSource) listedAt() float64 {
	s.procs.mu.Lock()
	defer s.procs.mu.Unlock()
	return s.procs.at
}

var errNoAttach = &RPCError{Code: "method_not_found", Message: "this core client can't attach to terminals"}

func (s *CoreSource) io() (CoreTerminalIO, error) {
	if c, ok := s.client.(CoreTerminalIO); ok {
		return c, nil
	}
	return nil, errNoAttach
}

func (s *CoreSource) sleep(ms int) {
	if s.opts.Sleep != nil {
		s.opts.Sleep(ms)
		return
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

// askProcesses is the process list asked for (refreshProcesses' list()),
// in the background, or by awaitProcesses' caller.
func (s *CoreSource) askProcesses() {
	l := &s.procs
	l.mu.Lock()
	// One list at a time: an ask already under way stands for this one, and
	// awaitProcesses waits for it.
	if l.loading != nil {
		select {
		case <-l.loading:
		default:
			l.mu.Unlock()
			return
		}
	}
	inline := l.inline
	list := s.opts.Processes
	if list == nil {
		if s.opts.Windows {
			list = func() (*Processes, error) {
				var roots map[int]bool
				if !inline {
					roots = s.localTerminalRoots()
				}
				return listWindowsProcesses(roots)
			}
		} else {
			list = func() (*Processes, error) { return ListProcesses(false, s.now()) }
		}
	}
	done := make(chan struct{})
	run := func() {
		defer close(done)
		asked := s.now()
		if p, err := list(); err == nil {
			s.Claude.SetProcesses(p)
			l.mu.Lock()
			l.at = asked
			l.mu.Unlock()
		}
	}
	l.loading = done
	if inline {
		l.pending = run
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()
	s.async(run)
}

// awaitProcesses is `await this.refreshProcesses()`: the list asked for
// when it is due, and waited for, as is one already under way.
func (s *CoreSource) awaitProcesses() { s.awaitProcessList(false) }

func (s *CoreSource) awaitProcessList(force bool) {
	l := &s.procs
	l.mu.Lock()
	l.inline = true
	l.mu.Unlock()
	s.Claude.RefreshProcesses(force)
	l.mu.Lock()
	l.inline = false
	run, loading := l.pending, l.loading
	l.pending = nil
	l.mu.Unlock()
	if run != nil {
		run()
		return
	}
	if loading != nil {
		<-loading
	}
}

// termSize is { cols: t.cols ?? 80, rows: t.rows ?? 24 }.
func termSize(t *jsonx.Object) (int, int) {
	cols, rows := 80, 24
	if v := val(t, "cols"); v != nil {
		cols = int(jsonx.ToNumber(v))
	}
	if v := val(t, "rows"); v != nil {
		rows = int(jsonx.ToNumber(v))
	}
	return cols, rows
}

// closeLimitMenu is closeLimitMenu: Claude Code's usage-limit menu left
// open ("What do you want to do? 1. Stop and wait for limit to reset…")
// refused every message with "t4g is blocked (waiting)": Resume now, the
// resume Alma schedules for the reset, Switch model's /model. Esc closes it,
// as Stop and wait does. The screen after; the same screen when no such
// menu is open.
func (s *CoreSource) closeLimitMenu(address, screen string, t *jsonx.Object, timeout time.Duration) string {
	for i := 0; i < 3 && LimitMenuOpen(screen); i++ {
		if t == nil {
			t, _ = s.terminal(address)
		}
		if err := s.typeInto(address, "\x1b", t); err != nil {
			return screen
		}
		s.sleep(200)
		after, ok := s.readText(address, timeout)
		if !ok {
			return screen
		}
		screen = after
	}
	return screen
}

// goalAskMS is GOAL_ASK_MS: how long a message to a Codex just resumed
// waits for "Resume paused goal?", its goal known to be paused; goalAskFarMS
// is GOAL_ASK_FAR_MS, for one on another machine, whose goal can't be read.
// Codex opens it 0.4 s after it starts, 1.1 s with its daemon.
const (
	goalAskMS    = 5_000
	goalAskFarMS = 1_500
)

// goalAskFor is goalAskFor: how long after a start with args Codex may
// still ask whether to resume the thread's goal.
func (s *CoreSource) goalAskFor(pane string, args []string) float64 {
	thread, resumed := "", false
	for _, a := range args {
		if a == "resume" {
			resumed = true
		} else if resumed && !strings.HasPrefix(a, "-") {
			thread = a
			break
		}
	}
	if !resumed {
		return 0
	}
	if MachineOf(pane) != "" {
		return goalAskFarMS
	}
	for _, home := range s.Status.codexHomes() {
		if status, _, found, _ := herdrtranscript.CodexGoalStatus(home, thread); found {
			if status == "paused" || status == "blocked" || status == "usage_limited" {
				return goalAskMS
			}
			return 0
		}
	}
	return 0
}

// closeGoalPrompt is closeGoalPrompt: Codex's "Resume paused goal?" closed
// with Esc (Leave paused) before a message goes in: the message would be
// lost to it, and its Enter picked "Resume goal". A goal stays as the person
// left it; Resume on its card, or /goal resume, starts it. A Codex just
// resumed is given its moment to ask. The screen after.
func (s *CoreSource) closeGoalPrompt(address, screen string, t *jsonx.Object, timeout time.Duration) string {
	s.typing.mu.Lock()
	until := s.typing.goalAsk[address]
	delete(s.typing.goalAsk, address)
	s.typing.mu.Unlock()
	for !GoalPromptOpen(screen) {
		if s.now() >= until {
			return screen
		}
		s.sleep(200)
		after, ok := s.readText(address, timeout)
		if !ok {
			return screen
		}
		screen = after
	}
	// One Esc: a second, the popup gone, would open Codex's list of earlier
	// messages to edit.
	if err := s.typeInto(address, "\x1b", t); err != nil {
		return screen
	}
	for i := 0; i < 5 && GoalPromptOpen(screen); i++ {
		s.sleep(200)
		after, ok := s.readText(address, timeout)
		if !ok {
			break
		}
		screen = after
	}
	return screen
}

// typeInto is client.type(address, data, { cols, rows }) at t's size.
func (s *CoreSource) typeInto(address, data string, t *jsonx.Object) error {
	io, err := s.io()
	if err != nil {
		return err
	}
	cols, rows := termSize(t)
	return io.Type(address, data, cols, rows, 5*time.Second)
}

func (s *CoreSource) typed(address string) {
	s.typing.mu.Lock()
	s.typing.typedAt[address] = s.now()
	s.typing.mu.Unlock()
}

// HasAgent is hasAgent: whether agent.start gave an agent that name.
func (s *CoreSource) HasAgent(name string) bool {
	s.typing.mu.Lock()
	defer s.typing.mu.Unlock()
	_, ok := s.typing.started[name]
	return ok
}

// IsCoreCall is isCoreCall: whether a call is for one of herdr-core's
// panes, tabs or workspaces (or an agent agent.start named).
func IsCoreCall(params any, started func(name string) bool) bool {
	p := objOf(params)
	for _, k := range []string{"pane_id", "tab_id", "workspace_id"} {
		if id, ok := strAt(p, k); ok && strings.HasPrefix(id, CorePrefix) {
			return true
		}
	}
	target, ok := strAt(p, "target")
	if !ok {
		return false
	}
	return strings.HasPrefix(target, CorePrefix) || (started != nil && started(target))
}

// copyKey is `{ [to]: from?.[k] }` as JSON writes it: left out when
// undefined, null kept.
func copyKey(o *jsonx.Object, to string, from *jsonx.Object, k string) {
	if from == nil {
		return
	}
	if v, has := from.Get(k); has {
		o.Set(to, v)
	}
}

// readTextLines is `(await call('terminal.read', { terminal, lines }))?.text`:
// ok false when the read failed or answered nothing.
func (s *CoreSource) readTextLines(address string, lines int, timeout time.Duration) (string, bool) {
	r, err := s.client.Call("terminal.read", obj("terminal", address, "lines", float64(lines)), timeout)
	if err != nil || r == nil {
		return "", false
	}
	text, _ := strAt(objOf(r), "text")
	return text, true
}

// readText is `(await call('terminal.read', ...))?.text`: ok false when the
// read failed or answered nothing.
func (s *CoreSource) readText(address string, timeout time.Duration) (string, bool) {
	return s.readTextLines(address, 0, timeout)
}

// screenText is screenText: the pane's screen as text; ok false when it
// can't be read.
func (s *CoreSource) screenText(pane string) (string, bool) {
	return s.readText(pane, 3*time.Second)
}

func (s *CoreSource) screenTextLines(pane string, lines int) (string, bool) {
	return s.readTextLines(pane, lines, 3*time.Second)
}

func (s *CoreSource) paneRead(p *jsonx.Object, pane string, timeout time.Duration) (any, error) {
	lines := 0
	if n, ok := val(p, "lines").(float64); ok && n > 0 {
		lines = int(math.Min(math.Floor(n), 20_000))
	}
	wantsCursor := val(p, "cursor") == true && lines == 0
	read := jsonx.NewObject()
	copyKey(read, "pane_id", p, "pane_id")
	if val(p, "format") == "ansi" {
		if !wantsCursor && s.HasFeature("ansi", timeout) {
			r, err := s.client.Call("terminal.read", obj("terminal", pane, "lines", float64(lines), "format", "ansi"), timeout)
			if err != nil {
				return nil, err
			}
			ro := objOf(r)
			if lines == 0 || val(ro, "complete") != false {
				text, _ := strAt(ro, "text")
				read.Set("text", strings.TrimSuffix(text, "\n"))
				return obj("read", read), nil
			}
		}
		io, err := s.io()
		if err != nil {
			return nil, err
		}
		screen, err := io.Observe(pane, lines, timeout)
		if err != nil {
			return nil, err
		}
		rows, height := screen.Rows, 0
		if lines != 0 {
			rows, height = 0, screen.Rows
		}
		drawn, err := RenderRepaintScreen(screen.Data, screen.Cols, rows, height)
		if err != nil {
			return nil, err
		}
		if wantsCursor {
			setScreen(read, drawn)
		} else {
			read.Set("text", drawn.Text)
		}
		return obj("read", read), nil
	}
	r, err := s.client.Call("terminal.read", obj("terminal", pane, "lines", float64(lines)), timeout)
	if err != nil {
		return nil, err
	}
	text := val(objOf(r), "text")
	if text == nil {
		text = ""
	}
	read.Set("text", text)
	return obj("read", read), nil
}

func (s *CoreSource) paneSendKeys(p *jsonx.Object, pane string, timeout time.Duration) (any, error) {
	twice := s.stopsOnTwoEscs(pane, val(p, "keys"))
	r, err := s.sendKeys(p, pane, timeout)
	if err == nil && twice {
		s.sleep(150)
		return s.sendKeys(p, pane, timeout)
	}
	return r, err
}

// stopsOnTwoEscs is whether keys are the one Esc that stops an agent, sent to
// a CodeBuddy at work: it stops only when Esc is pressed twice in a row.
func (s *CoreSource) stopsOnTwoEscs(pane string, keys any) bool {
	if raw, ok := RawKeys(keys, nil); !ok || raw != "\x1b" || MachineOf(pane) != "" {
		return false
	}
	t, err := s.terminal(pane)
	return err == nil && s.Claude.AgentOf(t) == "codebuddy" && s.Status.CodeBuddyWorks(t)
}

func (s *CoreSource) sendKeys(p *jsonx.Object, pane string, timeout time.Duration) (any, error) {
	s.typing.mu.Lock()
	recent := s.now()-s.typing.typedAt[pane] < typedRecentlyMS
	s.typing.mu.Unlock()
	keys := val(p, "keys")
	raw, ok := "", false
	if recent {
		raw, ok = RawKeys(keys, nil)
		off := false
		if _, plain := RawKeys(keys, &off); !ok && plain {
			// Plain arrows: the redraw an attach starts with says the cursor-key mode.
			if io, err := s.io(); err == nil {
				if seen, err := io.Observe(pane, 0, min(timeout, 2*time.Second)); err == nil {
					app := AppCursorKeys(seen.Data)
					raw, ok = RawKeys(keys, &app)
				}
			}
		}
	}
	if !ok {
		if keys == nil {
			keys = []any{}
		}
		return s.client.Call("terminal.keys", obj("terminal", pane, "keys", keys), timeout)
	}
	t, err := s.terminal(pane)
	if err != nil {
		return nil, err
	}
	if err := s.typeInto(pane, raw, t); err != nil {
		return nil, err
	}
	// hc counts these bytes as typing too.
	s.typed(pane)
	return okResult(), nil
}

func (s *CoreSource) paneSendText(p *jsonx.Object, pane string) (any, error) {
	t, err := s.terminal(pane)
	if err != nil {
		return nil, err
	}
	text := paramStr(p, "text")
	// A paste of lines into Grok Build on a Windows console would send each
	// line as a message: typed as its own line breaks (core-source.ts).
	if strings.Contains(text, "\x1b[200~") && s.readsKeys(t) {
		text = ConsolePastes(text)
	}
	if err := s.typeInto(pane, text, t); err != nil {
		return nil, err
	}
	s.typed(pane)
	return okResult(), nil
}

// readsKeys is core-source.ts readsKeys: whether t runs Grok Build on this
// Windows machine's console, which reads keys rather than bytes: a paste's
// line breaks reach it as Enter (submit.go ConsoleLines). WSL's and other
// machines' are terminals.
func (s *CoreSource) readsKeys(t *jsonx.Object) bool {
	return s.opts.Windows && MachineOf(strVal(t, "address")) == "" && s.Claude.AgentOf(t) == "grok"
}

func (s *CoreSource) paneProcessInfo(pane string) (any, error) {
	t, err := s.terminal(pane)
	if err != nil {
		return nil, err
	}
	fg := objOf(t.Val("foreground"))
	// (A distro's pids are its own: they name nothing in Windows's list.)
	if shellMayHoldAgent(s.opts.Windows, t) {
		// The agent under the shell is what runs in front of it.
		s.awaitProcesses()
		if pid, argv, ok := s.Claude.AgentUnderShell(t); ok {
			words := make([]any, len(argv))
			for i, a := range argv {
				words[i] = a
			}
			under := obj("pid", float64(pid), "argv", words)
			copyKey(under, "cwd", fg, "cwd")
			fg = under
		}
	}
	info := jsonx.NewObject()
	argv, _ := val(t, "argv").([]any)
	first := ""
	if len(argv) > 0 {
		first, _ = argv[0].(string)
	}
	// The shell the terminal was started with, when it was.
	if len(argv) == 0 || shells[programName(first)] {
		if v := val(t, "pid"); v != nil {
			info.Set("shell_pid", v)
		}
	} else if IsShellTerminal(t) {
		copyKey(info, "shell_pid", fg, "pid")
	}
	copyKey(info, "foreground_process_group_id", fg, "pid")
	procs := []any{}
	if fg != nil {
		proc := jsonx.NewObject()
		copyKey(proc, "pid", fg, "pid")
		words := fg.Val("argv")
		if words == nil {
			words = []any{}
		}
		proc.Set("argv", words)
		copyKey(proc, "cwd", fg, "cwd")
		procs = append(procs, proc)
	}
	info.Set("foreground_processes", procs)
	return obj("process_info", info), nil
}

// Asking is whether a terminal with no turn yet showed a question when it
// was last looked at (Claude's "Do you trust this folder?").
func (s *CoreStatus) Asking(address string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, turn := s.turns[address]
	_, asked := s.screenAskedAt[address]
	return !turn && asked
}

func (s *CoreSource) agentPrompt(p *jsonx.Object, timeout time.Duration) (any, error) {
	target := paramStr(p, "target")
	s.typing.mu.Lock()
	address, named := s.typing.started[target]
	s.typing.mu.Unlock()
	if !named {
		address = fromCoreID(target)
	}
	var lastScreen string
	hasScreen := false
	readAttempted := false
	// An agent with no turn yet that shows a question (Claude's "Do you trust
	// this folder?") would take the message as the answer: Enter picks the
	// highlighted choice, "No, exit" quits.
	if s.Status.Asking(address) {
		readAttempted = true
		if screen, ok := s.readText(address, timeout); ok {
			screen = s.closeLimitMenu(address, screen, nil, timeout)
			lastScreen, hasScreen = screen, true
			if WaitsOnPerson(screen) && !PickerOpen(screen) && !GoalPromptOpen(screen) {
				return nil, &RPCError{Code: "agent_blocked", Message: "The agent is waiting on a choice: answer the question on screen first."}
			}
		}
	}
	// A picker of omp's left open (the model chip sends a bare /model) would
	// take the message as its search: close it.
	term, termErr := s.terminal(address)
	agent := ""
	if termErr == nil {
		agent = s.Claude.AgentOf(term)
		for i := 0; herdrtranscript.IsPiAgent(agent) && i < 3; i++ {
			readAttempted = true
			screen, ok := s.readText(address, timeout)
			if !ok {
				hasScreen = false
				break
			}
			lastScreen, hasScreen = screen, true
			if !PickerOpen(screen) {
				break
			}
			if err := s.typeInto(address, "\x1b", term); err != nil {
				return nil, err
			}
			hasScreen = false
			readAttempted = false
			s.sleep(150)
		}
		if agent == "codex" {
			if !readAttempted {
				readAttempted = true
				lastScreen, hasScreen = s.readText(address, timeout)
			}
			if hasScreen {
				held, err := s.takeOver(address, lastScreen, term, timeout)
				if err != nil {
					return nil, err
				}
				lastScreen = s.closeGoalPrompt(address, held, term, timeout)
			}
		}
	}
	// One just started may not listen yet (pisend.go).
	if herdrtranscript.IsPiAgent(agent) {
		if screen, ok := s.piReady(address, timeout); ok {
			lastScreen, hasScreen, readAttempted = screen, true, true
		}
	}
	text := PlainPrompt(paramStr(p, "text"))
	clearDraft := func(screen string, skipIfHolds bool) error {
		if skipIfHolds && ComposerHolds(screen, text) {
			return nil
		}
		draft := ComposerDraft(agent, screen)
		if draft == "" {
			return nil
		}
		piSlash := herdrtranscript.IsPiAgent(agent) && strings.HasPrefix(draft, "/")
		if err := s.typeInto(address, ClearDraftBytes(draft, piSlash), term); err != nil {
			return err
		}
		s.sleep(80)
		return nil
	}
	// A one-line slash command is typed, not pasted: Claude Code wraps a
	// paste in <pasted_content>, and the command never ran (submit.go).
	// Exception: pi's Editor triggers argument autocomplete on typed "/model …"
	// and "/thinking …", which swallows the following Enter (confirmAutocomplete
	// returns "applied" without submitting, Discord: Taichi94). pi's handlePaste
	// explicitly cancels autocomplete and inserts single-line text atomically.
	if termErr == nil && TypedSlashCommand(text) {
		screen, screenOK := lastScreen, hasScreen
		if !screenOK && !readAttempted {
			screen, screenOK = s.readText(address, timeout)
		}
		if screenOK {
			screen = s.closeLimitMenu(address, screen, term, timeout)
		}
		if screenOK && WaitsOnPerson(screen) {
			return nil, &RPCError{Code: "agent_blocked", Message: "The agent is waiting on a choice: answer the question on screen first."}
		}
		if screenOK {
			if err := clearDraft(screen, false); err != nil {
				return nil, err
			}
		}
		piAgent := herdrtranscript.IsPiAgent(agent)
		if piAgent {
			if err := s.typeInto(address, "\x1b[200~"+text+"\x1b[201~", term); err != nil {
				return nil, err
			}
			s.sleep(TypedSlashGapMS)
			if err := s.typeInto(address, "\r", term); err != nil {
				return nil, err
			}
			s.typed(address)
			if HasSlashArg(text) {
				for attempt := 0; attempt < 2; attempt++ {
					s.sleep(250)
					after, ok := s.readText(address, timeout)
					if !ok || !PiComposerHolds(after, text) {
						break
					}
					if err := s.typeInto(address, "\r", term); err != nil {
						return nil, err
					}
					s.typed(address)
				}
			}
			return obj("typed", true), nil
		}
		if err := s.typeInto(address, text, term); err != nil {
			return nil, err
		}
		s.sleep(TypedSlashGapMS)
		if err := s.typeInto(address, "\r", term); err != nil {
			return nil, err
		}
		s.typed(address)
		if agent == "codex" {
			cmd := strings.ToLower(jsonx.TrimJS(text))
			if cmd == "/new" || cmd == "/clear" {
				if sess := s.Sessions.SessionOf(term, "codex"); sess != nil {
					if sid, _ := strAt(sess, "value"); sid != "" {
						s.ClearCodexSession(address, sid)
					}
				}
			}
		}
		return obj("typed", true), nil
	}
	submitIO := SubmitIO{
		Read: func() (string, bool) {
			r, err := s.client.Call("terminal.read", obj("terminal", address, "lines", 0.0), timeout)
			if err != nil {
				return "", false
			}
			text, ok := strAt(objOf(r), "text")
			return text, ok
		},
		Enter: func() error {
			t, err := s.terminal(address)
			if err != nil {
				return err
			}
			if err := s.typeInto(address, "\r", t); err != nil {
				return err
			}
			s.typed(address)
			return nil
		},
		Sleep: s.sleep,
	}
	isPi := termErr == nil && herdrtranscript.IsPiAgent(agent)
	if isPi {
		submitIO.Holds = PiComposerHolds
	}
	// Grok Build on a Windows console takes a paste's line breaks as Enter,
	// one message a line (X: @lingran7031): a message of several lines is
	// typed, Alt+Enter between its lines, then Enter (submit.go ConsoleLines).
	if termErr == nil && s.readsKeys(term) && BreaksLine(text) && jsonx.TrimJS(text) != "" {
		screen, screenOK := lastScreen, hasScreen
		if !screenOK && !readAttempted {
			screen, screenOK = s.readText(address, timeout)
		}
		if screenOK {
			screen = s.closeLimitMenu(address, screen, term, timeout)
		}
		if screenOK && WaitsOnPerson(screen) {
			return nil, &RPCError{Code: "agent_blocked", Message: "The agent is waiting on a choice: answer the question on screen first."}
		}
		if err := s.typeInto(address, ConsoleLines(text), term); err != nil {
			return nil, err
		}
		s.sleep(TypedSlashGapMS)
		if err := s.typeInto(address, "\r", term); err != nil {
			return nil, err
		}
		s.typed(address)
		pressed, err := EnsureSubmitted(submitIO, text, SubmitSettleMS)
		if err != nil {
			return nil, err
		}
		if pressed {
			return obj("typed", true, "started", true), nil
		}
		return obj("typed", true), nil
	}
	// Clear any partial user-typed CLI draft sitting in the terminal's composer
	// so the incoming GUI message is not concatenated onto it (Discord: inaction).
	if termErr == nil && jsonx.TrimJS(text) != "" && (agent == "claude" || agent == "codex" || herdrtranscript.IsPiAgent(agent)) {
		screen, screenOK := lastScreen, hasScreen
		if !screenOK && !readAttempted {
			screen, screenOK = s.readText(address, timeout)
		}
		if screenOK {
			if err := clearDraft(screen, true); err != nil {
				return nil, err
			}
		}
	}
	var pi *piSend
	if agent == "pi" && jsonx.TrimJS(text) != "" && !isSlashCommand(text) {
		before := ""
		if hasScreen {
			before = lastScreen
		}
		pi = s.piSending(address, text, before, term, submitIO, timeout)
	}
	sent, err := s.client.Call("terminal.send", obj("terminal", address, "text", text), timeout)
	if err != nil {
		// The old herdr's code for an agent waiting on its own question.
		e, ok := asRPCError(err)
		if !ok || e.Code != "blocked" {
			return nil, err
		}
		// hc goes by what the agent last said of itself: Claude Code says
		// it is blocked when it asks, and may say nothing more once
		// answered, so every message after was refused with no question
		// left to answer (Discord: Ray, 2026-12-10). With no question on
		// its screen it waits on nobody: typed anyway (core-source.ts).
		r, _ := s.client.Call("terminal.read", obj("terminal", address, "lines", 0.0), timeout)
		screen, ok := strAt(objOf(r), "text")
		if ok {
			screen = s.closeLimitMenu(address, screen, term, timeout)
		}
		if !ok || WaitsOnPerson(screen) {
			return nil, &RPCError{Code: "agent_blocked", Message: e.Message}
		}
		if sent, err = s.client.Call("terminal.send", obj("terminal", address, "text", text, "force", true), timeout); err != nil {
			return nil, err
		}
	}
	// The agent never started (hc watched for it), or doesn't say: the Enter
	// after the paste may have been lost while the paste was still going in
	// (images Claude was still reading, a long paste, an Enter turned
	// newline), and the message sits in its input box. Press Enter again
	// while it does; fail if it never goes (submit.go).
	started := val(objOf(sent), "started")
	if started == true {
		if pi != nil {
			return pi.went(sent)
		}
		return sent, nil
	}
	settle := SubmitSettleMS
	if started == false {
		// hc gave it a moment already when it says it didn't start.
		settle = 0
	}
	pressed, err := EnsureSubmitted(submitIO, text, settle)
	if err != nil {
		return nil, err
	}
	if pressed {
		sent = withStarted(sent)
	}
	if pi != nil {
		return pi.went(sent)
	}
	return sent, nil
}

// withStarted is terminal.send's answer with started true.
func withStarted(sent any) *jsonx.Object {
	out := jsonx.NewObject()
	if o := objOf(sent); o != nil {
		out = o.Clone()
	}
	out.Set("started", true)
	return out
}

var agentKind = lazyre.New(`^[\w-]+$`)

// startAgent is startAgent: types the agent's command at the pane's shell
// and waits until the agent is up, as herdr's agent.start does. The name it
// is given answers agent.prompt afterwards.
func (s *CoreSource) startAgent(pane string, p *jsonx.Object) (any, error) {
	kind := paramStr(p, "kind")
	if !agentKind.MatchString(kind) {
		return nil, &RPCError{Code: "invalid_params", Message: "kind is required"}
	}
	t, err := s.shellNow(pane, true)
	if err != nil {
		return nil, err
	}
	localMac := runtime.GOOS == "darwin" && MachineOf(pane) == "" && t.Val("keep") == true
	if localMac {
		s.runBeforeLocalShell()
	}
	// A sleeping chat's resting terminal gets its shell back first.
	if IsRestingTerminal(t) {
		if _, err := s.WakeShell(pane); err != nil {
			return nil, err
		}
		if t, err = s.shellNow(pane, true); err != nil {
			return nil, err
		}
	}
	// The words herdr uses, which the phone and the restart wait out.
	if agent := s.Claude.AgentOf(t); !IsShellTerminal(t) || agent != "" {
		return nil, &RPCError{Code: "invalid_state", Message: "pane " + coreID(pane) + " is not an available shell" + runningWhy(t, agent)}
	}
	args := []string{}
	if list, ok := val(p, "args").([]any); ok {
		for _, a := range list {
			args = append(args, jsonx.ToString(a))
		}
	}
	account, onOne, err := AgentAccount{}, false, error(nil)
	if asked := paramStr(p, "account"); MachineOf(pane) == "" {
		if account, onOne, err = s.accounts.For(kind, args, asked); err != nil {
			return nil, err
		}
	} else if asked != "" {
		return nil, &RPCError{Code: "invalid_params", Message: "accounts are kept on each computer: this one's can't be used on another"}
	}
	if err := s.waitForShellPrompt(pane); err != nil {
		return nil, err
	}
	if localMac {
		if t, err = s.handoffShell(pane, t, shellParent); err != nil {
			return nil, err
		}
	}
	session := ""
	if herdrtranscript.IsPiAgent(kind) {
		session = LaunchedPiSession(kind, args)
	}
	if session != "" {
		s.Sessions.Launched(pane, session, float64(pidOrFg(t)))
		label := kind + ":id:" + session
		if had, _ := labelOf(t, SessionLabel); had != label {
			s.async(func() {
				_, _ = s.client.Call("terminal.label", obj("terminal", pane, "labels", obj(SessionLabel, label)), 2*time.Second)
			})
		}
	} else {
		s.Sessions.Launched(pane, "", 0)
	}
	reqPerm := ParsePermissionMode(paramStr(p, "permission_mode"))
	if kind == "pi" {
		piPerm := reqPerm
		if piPerm == "" && HasExplicitPermissionFlag(kind, args) {
			piPerm = PermissionModeFromArgs(kind, args)
		}
		if piPerm != "" {
			if MachineOf(pane) == "" {
				WritePiPermissionMode(s.opts.Home, pane, piPerm)
			}
			_, _ = s.client.Call("terminal.label", obj("terminal", pane, "labels", obj(PiPermissionLabel, piPerm)), time.Second)
		}
	}
	// What the screen said before: a "command not found" already there is an older one.
	before, _ := s.screenText(pane)
	missingBefore := len(CommandNotFound(before, kind))
	conflictsBefore := len(ArgConflict(before))
	words := make([]string, 0, len(args)+1)
	for _, w := range append([]string{kind}, args...) {
		words = append(words, shellQuote(w))
	}
	goalAsk := 0.0
	if kind == "codex" {
		goalAsk = s.goalAskFor(pane, args)
	}
	line := strings.Join(words, " ")
	if env := sanitizeAgentEnv(p.Val("env")); len(env) > 0 {
		line = withEnvVars(shellNameOf(t), line, env)
	}
	if onOne {
		line = onAccount(shellNameOf(t), line, account)
	}
	if err := s.typeInto(pane, line+"\r", t); err != nil {
		return nil, err
	}
	// The terminal says which account it is on until its session's file
	// does; one started on the default login takes an older one's off.
	if had, _ := labelOf(t, AccountLabel); had != account.ID {
		_, _ = s.client.Call("terminal.label", obj("terminal", pane, "labels", obj(AccountLabel, account.ID)), time.Second)
	}
	if SupportsPermissionMode(kind) {
		startedMode := reqPerm
		if kind == "claude" && (startedMode == "" || startedMode == PermissionModeAsk) && !HasExplicitPermissionFlag(kind, args) && MachineOf(pane) == "" {
			cwd, _ := val(objOf(t.Val("foreground")), "cwd").(string)
			if cwd == "" {
				cwd, _ = t.Val("cwd").(string)
			}
			if sm := s.claudeSettingsPerm(cwd, account, s.now()); sm != "" {
				startedMode = sm
			}
		}
		if startedMode == "" && (kind != "pi" || HasExplicitPermissionFlag(kind, args)) {
			startedMode = PermissionModeFromArgs(kind, args)
		}
		if startedMode != "" {
			s.SetStartedPermissionMode(pane, startedMode)
		}
	}
	if name, ok := strAt(p, "name"); ok && name != "" {
		s.typing.mu.Lock()
		s.typing.started[name] = pane
		s.typing.mu.Unlock()
	}

	wait := orNumber(val(p, "timeout_ms"))
	if wait == 0 {
		wait = 30_000
	}
	deadline := s.now() + wait
	shellPid := pidOrFg(t)
	canFastFail := !s.opts.Windows && !isWindowsShell(t)
	exitedScreen := ""
	hasExitedScreen := false
	seenAt := 0.0
	for round := 1; s.now() < deadline; round++ {
		s.sleep(250)
		if s.opts.Windows {
			s.awaitProcesses()
		}
		// (Without the status the agent before it left, which would have
		// called this one up before it was, or though it never came.)
		now, err := s.shellNow(pane, true)
		if err != nil || s.Claude.AgentOf(now) == "" {
			// The shell has no such command (an agent this computer has,
			// asked for on another machine): say so now, in its words, not
			// in 30 s.
			if round%4 == 0 {
				screen, _ := s.screenText(pane)
				if missing := CommandNotFound(screen, kind); len(missing) > missingBefore {
					return nil, &RPCError{Code: "agent_not_found", Message: kind + " isn't installed there: " + missing[len(missing)-1]}
				}
				if conflicts := ArgConflict(screen); len(conflicts) > conflictsBefore {
					return nil, &RPCError{Code: "invalid_args", Message: kind + " rejected launch arguments (check your shell alias or wrapper): " + conflicts[len(conflicts)-1]}
				}
				if canFastFail && now != nil && IsShellTerminal(now) && (shellPid == 0 || pidOrFg(now) == shellPid) && StartReturnedToShell(before, screen, kind) {
					if hasExitedScreen && exitedScreen == screen {
						detailScreen, ok := s.screenTextLines(pane, 80)
						if !ok {
							detailScreen = screen
						}
						return nil, startTimeoutError(kind, StartFailureDetail(before, detailScreen, kind))
					}
					exitedScreen = screen
					hasExitedScreen = true
				} else {
					exitedScreen = ""
					hasExitedScreen = false
				}
			}
			continue
		}
		// Up once it reports a status, or after a moment if it never does.
		if seenAt == 0 {
			seenAt = s.now()
		}
		if jsonx.Truthy(val(objOf(now.Val("status")), "state")) || s.now()-seenAt > 2_500 {
			s.typing.mu.Lock()
			s.typing.startedAt[pane] = s.now()
			delete(s.typing.goalAsk, pane)
			if goalAsk > 0 {
				s.typing.goalAsk[pane] = s.now() + goalAsk
			}
			s.typing.mu.Unlock()
			return obj("agent", obj("name", p.Val("name"), "pane_id", coreID(pane))), nil
		}
	}
	detailScreen, _ := s.screenTextLines(pane, 80)
	return nil, startTimeoutError(kind, StartFailureDetail(before, detailScreen, kind))
}

func isWindowsShell(t *jsonx.Object) bool {
	switch shellNameOf(t) {
	case "pwsh", "powershell", "cmd":
		return true
	}
	return false
}

func startTimeoutError(kind, detail string) *RPCError {
	msg := kind + " didn't start"
	if detail != "" {
		// A cut through an emoji drops its first half, which JavaScript
		// keeps (a lone surrogate Go strings cannot hold).
		cut, _ := utf16Prefix(detail, 200)
		msg += ": " + cut
	}
	return &RPCError{Code: "timeout", Message: msg}
}

// runningWhy is runningWhy: what a refused pane is running, so the refusal
// says why (Discord: tangcuyu), "" when the core reports nothing.
func runningWhy(t *jsonx.Object, agent string) string {
	name := agent
	if name == "" && t != nil {
		fg := objOf(t.Val("foreground"))
		n, _ := strAt(fg, "name")
		if n == "" {
			if argv := strsOf(val(fg, "argv")); len(argv) > 0 {
				n = argv[0]
			}
		}
		name = programName(n)
	}
	if name == "" {
		return ""
	}
	return ": " + name + " is running"
}

// waitForShellPrompt is waitForShellPrompt: waits, up to a moment, for a
// new shell to be at its prompt: its screen still for half a second and
// ending like a prompt (or still for 3 s), and not asking a yes/no
// question. Typed sooner, the command can go to what the startup reads
// ("[oh-my-zsh] Would you like to update? [Y/n]" takes its first letter and
// the shell runs `laude`). Otherwise refused with the words the caller asks
// again on; a question is the person's to answer, in the terminal.
func (s *CoreSource) waitForShellPrompt(pane string) error {
	return s.waitForPrompt(pane, 2_000)
}

func (s *CoreSource) waitForPrompt(pane string, timeout float64) error {
	until := s.now() + timeout
	for {
		text, ok := s.screenText(pane)
		if !ok {
			return nil // A core that can't read the screen gets the command typed, as before.
		}
		now := s.now()
		s.typing.mu.Lock()
		since := now
		if seen, had := s.typing.shellScreens[pane]; had && seen.text == text {
			since = seen.since
		}
		s.typing.shellScreens[pane] = shellScreen{text: text, since: since}
		s.typing.mu.Unlock()
		question := ShellQuestion(text)
		still := now - since
		if question == "" && jsTrim(text) != "" && (still >= 3_000 || (still >= 500 && LooksLikeShellPrompt(text))) {
			s.typing.mu.Lock()
			delete(s.typing.shellScreens, pane)
			s.typing.mu.Unlock()
			return nil
		}
		if now >= until {
			why := ": its screen hasn't settled at a prompt"
			if question != "" {
				cut, _ := utf16Prefix(question, 120)
				why = `: the shell asks "` + cut + `"`
			} else if jsTrim(text) == "" {
				why = ": its screen is still blank"
			}
			return &RPCError{Code: "invalid_state", Message: "pane " + coreID(pane) + " is not an available shell" + why}
		}
		s.sleep(150)
	}
}
