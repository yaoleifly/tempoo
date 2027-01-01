package herdr

// The session each pi, omp and Codex terminal is in: core-source.ts
// findSessions and sessionOf, with what they keep between looks
// (piLaunchedAs, piPidSession, piExtSession, readPiScreen, askStart).
// Codex and pi don't say which session they are in. Codex's rollout and
// pi's session file name the folder and when they began, which picks the
// terminal out; the answer is put on the terminal as a label.

import (
	"context"
	"math"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// FoundByLabel says how a session label was found.
	FoundByLabel = "alma.session.by"
	// FoundBy marks a Codex label found by the current rules: one without it
	// is looked for again.
	FoundBy = "codex-3"
	// piLaunchMs: how long a pi started on a session has to come up.
	piLaunchMs = 60_000
)

// CodexFinder is CodexSessionFinder's find.
type CodexFinder interface {
	Find(panes []herdrtranscript.CodexPane, mayRename, hooked func(paneID string) bool, held map[string]bool) []herdrtranscript.Named
}

// SessionMachine is what findSessions and sessionOf ask of another machine
// hc is connected to (RemoteMachine).
type SessionMachine interface {
	Looked() bool
	CodexFind(panes []herdrtranscript.CodexPane, held map[string]bool) []herdrtranscript.Named
	PiFind(panes []RemotePiPane, heldBy func(kind, id string) (string, bool)) []PiFound
	PiSession(pid float64, localTerminalID string) string
	ClaudeSession(pid float64) (ClaudeRemoteSession, bool)
	AgySession(address string) string
}

// NamedMachine is one of the machines, by name.
type NamedMachine struct {
	Name    string
	Machine SessionMachine
}

// CoreSessionsDeps is what CoreSessions reads through. Deps are called with
// its lock held: answers come back later, through PiScreenRead and
// PiStartAnswer, never from inside the call.
type CoreSessionsDeps struct {
	Home string
	// Windows is shellHidesChildren: the foreground is the shell whatever
	// runs in it.
	Windows bool
	Claude  *CoreClaude
	Codex   CodexFinder
	// CodeBuddy knows the CodeBuddys running here; nil for none.
	CodeBuddy *CoreCodeBuddy
	// Machines are the other machines, in the order they were met.
	Machines func() []NamedMachine
	// ReadPiScreen asks for a terminal's screen (terminal.read); the text
	// comes back through PiScreenRead.
	ReadPiScreen func(address string)
	// AskStart asks how long process pid has run (AskPiStart); the answer
	// comes back through PiStartAnswer.
	AskStart func(pid float64)
	// Label is terminal.label.
	Label func(address string, labels *jsonx.Object)
	// PidAlive is process.kill(pid, 0), for pruning pi-sessions/<pid>.json.
	PidAlive func(pid float64) bool
	// ProcessEnv is what the environment variables names were set to when
	// process pid started (macproc.Env); nil reads none.
	ProcessEnv func(pid int, names ...string) map[string]string
	Now        func() float64
}

type optNum struct {
	v  float64
	ok bool
}

type piScreen struct {
	at    float64
	fresh bool
	since optNum
}

type piLeftAt struct {
	pid  float64
	id   string
	from float64
}

type piPrevAt struct {
	pid float64
	id  string
}

type piLaunch struct {
	id    string
	at    float64
	shell float64
	pid   float64
	held  bool
}

// CoreSessions is HerdrCoreSource's pi/omp/Codex session state.
type CoreSessions struct {
	d  CoreSessionsDeps
	mu sync.Mutex

	// pi is when each pi pane was first seen.
	pi        map[string]float64
	piScreens map[string]*piScreen
	piLeft    map[string]piLeftAt
	// piUnsaved are the panes whose pi keeps its conversation in memory only.
	piUnsaved map[string]bool
	// piStarts is when pi processes began, by pid; not ok while asking or
	// when ps can't say.
	piStarts        map[float64]optNum
	piStartsPending map[float64]bool
	piPrev          map[string]piPrevAt
	piPruned        bool
	piLaunched      map[string]*piLaunch
	piWatchFrom     optNum
	piHolders       map[string]string
	piEnvs          map[float64]piEnvAt
	// piRead is what each pi process reported, while a snapshot is read
	// (BeginRead); nil outside one.
	piRead map[piReadKey]*herdrtranscript.PiPidSession
}

// piReadKey is one question to piPidSession.
type piReadKey struct {
	address string
	pid     float64
	start   optNum
}

// BeginRead starts a snapshot read: until EndRead the file a pi process
// wrote its session to is read once, not for each of the nine times a
// snapshot asks whose session it is.
func (s *CoreSessions) BeginRead() {
	s.mu.Lock()
	s.piRead = map[piReadKey]*herdrtranscript.PiPidSession{}
	s.mu.Unlock()
}

// EndRead ends what BeginRead started.
func (s *CoreSessions) EndRead() {
	s.mu.Lock()
	s.piRead = nil
	s.mu.Unlock()
}

// NewCoreSessions is a CoreSessions reading through d.
func NewCoreSessions(d CoreSessionsDeps) *CoreSessions {
	return &CoreSessions{
		d:               d,
		pi:              map[string]float64{},
		piScreens:       map[string]*piScreen{},
		piLeft:          map[string]piLeftAt{},
		piStarts:        map[float64]optNum{},
		piStartsPending: map[float64]bool{},
		piPrev:          map[string]piPrevAt{},
		piLaunched:      map[string]*piLaunch{},
		piHolders:       map[string]string{},
	}
}

func (s *CoreSessions) now() float64 {
	if s.d.Now != nil {
		return s.d.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (s *CoreSessions) machine(name string) SessionMachine {
	if s.d.Machines == nil {
		return nil
	}
	for _, m := range s.d.Machines() {
		if m.Name == name {
			return m.Machine
		}
	}
	return nil
}

// Launched is startAgent's note of the session a pi or omp was started on
// in a pane, by the shell's pid (0 for none).
func (s *CoreSessions) Launched(pane, id string, shell float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		delete(s.piLaunched, pane)
		return
	}
	s.piLaunched[pane] = &piLaunch{id: id, at: s.now(), shell: shell}
}

// LaunchedPiSession is launchedPiSession: the session id in a pi/omp
// `agent.start` arg list (`--session`, plus `--resume` for omp), a session
// file's path as its id; "" for none.
func LaunchedPiSession(kind string, args []string) string {
	for i, w := range args {
		flag, raw, inline := strings.Cut(w, "=")
		if flag != "--session" && (kind != "omp" || flag != "--resume") {
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return ""
			}
			raw = args[i+1]
		}
		if raw == "" || strings.HasPrefix(raw, "-") {
			return ""
		}
		base := raw[strings.LastIndexAny(raw, `/\`)+1:]
		if f := herdrtranscript.PiSessionFileName(base); f != nil {
			return f.ID
		}
		return raw
	}
	return ""
}

func fgArgv(t *jsonx.Object) []string {
	// A pane just made by `herdr new` has no foreground yet (absent or null).
	fg := objOf(t.Val("foreground"))
	if fg == nil {
		return nil
	}
	v, _ := fg.Get("argv")
	if _, ok := v.([]any); !ok {
		return nil
	}
	return strsOf(v)
}

// piPidOf is piPidOf: a pi's own pid, under the shell on Windows and when the
// shell runs a command.
func (s *CoreSessions) piPidOf(t *jsonx.Object, agent string) (float64, []string, bool) {
	pid, _ := numAt(objOf(t.Val("foreground")), "pid")
	argv, under := fgArgv(t), false
	if !herdrtranscript.IsPiAgent(agent) {
		return pid, argv, false
	}
	if shellMayHoldAgent(s.d.Windows, t) {
		if p, a, ok := s.d.Claude.AgentUnderShell(t); ok {
			pid, argv, under = float64(p), a, true
		}
	}
	if by := s.piReporter(t, pid); by != 0 {
		pid = by
	}
	return pid, argv, under
}

// piReporterDepth is how far below what a terminal runs its pi may be: a
// shell, a shim and a launcher, each starting the next.
const piReporterDepth = 6

// piReporter is the process that said which session it is in (alma-live.ts)
// for the pi seen as pid in a terminal; 0 for none. It is pid itself, but a
// pi started through a shim (`pi.exe` of bun or scoop on Windows, a version
// manager's) is a process below it: the shim is what runs in front and is
// named pi, while the pid reported is the one it started, so the report was
// taken for another process's and the chat had no session (Discord: hans).
func (s *CoreSessions) piReporter(t *jsonx.Object, pid float64) float64 {
	if s.d.Claude == nil || MachineOf(addressOf(t)) != "" {
		return 0
	}
	if pid != 0 && s.piPidSession(t, pid) != nil {
		return pid
	}
	root := int(pid)
	if root == 0 {
		root = pidOrFg(t)
	}
	by, _ := labelOf(t, FoundByLabel)
	labelled, _ := herdrtranscript.PiExtPidOf(by)
	found, at := 0.0, 0.0
	for _, p := range s.d.Claude.Under(root, piReporterDepth) {
		below := float64(p)
		if below == labelled {
			return below
		}
		if r := s.piPidSession(t, below); r != nil && (found == 0 || r.At > at) {
			found, at = below, r.At
		}
	}
	return found
}

// SessionOf is sessionOf: the session the agent in t is in; nil for none.
func (s *CoreSessions) SessionOf(t *jsonx.Object, agent string) *jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionOf(t, agent)
}

func (s *CoreSessions) sessionOf(t *jsonx.Object, agent string) *jsonx.Object {
	address := addressOf(t)
	machine := MachineOf(address)
	pid := float64(pidOrFg(t))
	if agent == "claude" && machine != "" {
		// Its session file is on its own machine, and its pid that machine's.
		if m := s.machine(machine); m != nil {
			if cs, ok := m.ClaudeSession(pid); ok {
				return agentSession("claude", "id", cs.ID)
			}
		}
		return nil
	}
	if agent == "agy" && machine != "" {
		// The lock its process holds on its own machine; else what herdr's hook said.
		if m := s.machine(machine); m != nil {
			if id := m.AgySession(address); id != "" {
				return agentSession("agy", "id", id)
			}
		}
	}
	if herdrtranscript.IsPiAgent(agent) && machine != "" {
		// The session the remote pi/omp TUI extension wrote for its pid.
		if m := s.machine(machine); m != nil {
			if id := m.PiSession(pid, address[len(machine)+1:]); id != "" {
				return agentSession("pi", "id", id)
			}
		}
	}
	if herdrtranscript.IsPiAgent(agent) && machine == "" {
		// The session alma-live.ts wrote for this foreground pi/omp pid.
		p, _, _ := s.piPidOf(t, agent)
		if ext := s.piPidSession(t, p); ext != nil {
			return agentSession("pi", "id", ext.SessionID)
		}
	}
	if agent == "claude" {
		return s.d.Claude.ClaudeSessionOf(t)
	}
	if agent == "codebuddy" && machine == "" && s.d.CodeBuddy != nil {
		if id := s.d.CodeBuddy.SessionOf(t); id != "" {
			return agentSession("codebuddy", "id", id)
		}
	}
	return LabelledSession(t, agent)
}

func (s *CoreSessions) piPidSession(t *jsonx.Object, pid float64) *herdrtranscript.PiPidSession {
	if pid == 0 || MachineOf(addressOf(t)) != "" {
		return nil
	}
	if !s.piPruned {
		s.piPruned = true
		herdrtranscript.PruneDeadPiSessions(s.d.Home, s.now(), s.d.PidAlive)
	}
	var startedAt *float64
	if st := s.piStarts[pid]; st.ok {
		v := st.v
		startedAt = &v
	} else if v, ok := s.d.Claude.ProcessStart(int(pid)); ok && float64(int(pid)) == pid {
		startedAt = &v
	}
	key := piReadKey{address: addressOf(t), pid: pid}
	if startedAt != nil {
		key.start = optNum{*startedAt, true}
	}
	if known, ok := s.piRead[key]; ok {
		return known
	}
	session := herdrtranscript.ReadPiPidSession(pid, herdrtranscript.PiPidSessionOpts{Home: s.d.Home, TerminalID: key.address, StartedAt: startedAt})
	if s.piRead != nil {
		s.piRead[key] = session
	}
	return session
}

// Unsaved says the pi in a terminal keeps its conversation in memory only
// (`pi --no-session`): there is no file of it to read.
func (s *CoreSessions) Unsaved(address string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.piUnsaved[address]
}

// piExtSession is piExtSession: the session alma-live.ts reported for a pi/omp
// terminal's foreground pid; "" for none.
func (s *CoreSessions) piExtSession(t *jsonx.Object, agent string, pid float64) string {
	if !herdrtranscript.IsPiAgent(agent) || pid == 0 {
		return ""
	}
	address := addressOf(t)
	if machine := MachineOf(address); machine != "" {
		if m := s.machine(machine); m != nil {
			if id := m.PiSession(pid, address[len(machine)+1:]); id != "" {
				return id
			}
		}
	} else if f := s.piPidSession(t, pid); f != nil {
		return f.SessionID
	}
	if by, _ := labelOf(t, FoundByLabel); by == herdrtranscript.PiExtLabel(pid) {
		label, _ := labelOf(t, SessionLabel)
		if m := piOmpLabelRe.FindStringSubmatch(label); m != nil && m[1] == agent {
			return m[2]
		}
	}
	return ""
}

// piLaunchedAs is piLaunchedAs: the session the pi in pane was started on
// here, while it is the pi that came up then and still in it: once it moves
// on (`/new`, or its label moved), the files say where it is.
func (s *CoreSessions) piLaunchedAs(pane string, pid float64, had string) string {
	l := s.piLaunched[pane]
	if l == nil {
		return ""
	}
	if l.pid == 0 {
		// Never up at all.
		if s.now()-l.at > piLaunchMs {
			delete(s.piLaunched, pane)
		}
		if pid == 0 || pid == l.shell {
			return ""
		}
		l.pid = pid
	}
	if had == l.id {
		l.held = true
	}
	left, hasLeft := s.piLeft[pane]
	if l.pid != pid || (hasLeft && left.id == l.id) || (l.held && had != l.id) {
		delete(s.piLaunched, pane)
		return ""
	}
	return l.id
}

// readPiScreen is readPiScreen: a pi's screen asked for, at most every 2 s.
func (s *CoreSessions) readPiScreen(address string) {
	now := s.now()
	e := s.piScreens[address]
	if e != nil && e.at > now-2_000 {
		return
	}
	n := &piScreen{at: now}
	if e != nil {
		n.fresh, n.since = e.fresh, e.since
	}
	s.piScreens[address] = n
	if s.d.ReadPiScreen != nil {
		s.d.ReadPiScreen(address)
	}
}

// PiScreenRead is a pi's screen read: whether it shows a `/new` it has said
// nothing in yet, and since when.
func (s *CoreSessions) PiScreenRead(address, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.piScreens[address]
	if e == nil {
		return
	}
	e.fresh = herdrtranscript.PiScreenShowsNewSession(text)
	if !e.fresh {
		e.since = optNum{}
	} else if !e.since.ok {
		e.since = optNum{s.now(), true}
	}
}

// askStart is askStart: when a pi process began, from the process list, or
// else asked of ps (PowerShell on Windows).
func (s *CoreSessions) askStart(pid float64) {
	listed, ok := s.d.Claude.ProcessStart(int(pid))
	if float64(int(pid)) != pid {
		ok = false
	}
	if ok && listed != 0 {
		s.piStarts[pid] = optNum{listed, true}
		return
	}
	s.piStarts[pid] = optNum{}
	s.piStartsPending[pid] = true
	if s.d.AskStart != nil {
		s.d.AskStart(pid)
	} else {
		go func() {
			out, failed := AskPiStart(s.d.Windows, pid)
			s.PiStartAnswer(pid, out, failed)
		}()
	}
}

// AskPiStart asks how long process pid has run: `ps -o etime=`, or
// native Win32 GetProcessTimes milliseconds on Windows. failed is the call failing.
func AskPiStart(windows bool, pid float64) (out string, failed bool) {
	if windows {
		return askWindowsPiStart(pid)
	}
	p := jsonx.FormatNumber(pid)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "etime=", "-p", p)
	procAttr(cmd, false)
	b, err := cmd.Output()
	return string(b), err != nil
}

// PiStartAnswer is AskPiStart's answer for pid.
func (s *CoreSessions) PiStartAnswer(pid float64, out string, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.piStartsPending, pid)
	if _, ok := s.piStarts[pid]; !ok {
		return
	}
	if s.d.Windows {
		age := math.NaN()
		if !failed {
			age = numberOf(out)
		}
		if !math.IsNaN(age) && !math.IsInf(age, 0) && age >= 0 {
			s.piStarts[pid] = optNum{s.now() - age, true}
		} else {
			s.piStarts[pid] = optNum{}
		}
		return
	}
	if age, ok := ParseEtime(out); !failed && ok {
		s.piStarts[pid] = optNum{s.now() - age, true}
	} else {
		s.piStarts[pid] = optNum{}
	}
}

// sessPane is findSessions' paneOf.
type sessPane struct {
	id       string
	pid      float64
	argv     []string
	cwd      string
	// codexCwd is the folder its Codex files its thread under (codexFolder).
	codexCwd string
	agent    string
	session  *jsonx.Object
	status   string
	launched string
	ext      string
	// folder is where its pi keeps its sessions; unsaved says it was told to
	// keep none (`--no-session`).
	folder  herdrtranscript.PiFolder
	unsaved bool
	t       *jsonx.Object
}

func (p *sessPane) value() string {
	v, _ := strAt(p.session, "value")
	return v
}

func (p *sessPane) kind() string {
	if p.agent == "omp" {
		return "omp"
	}
	return "pi"
}

func (p *sessPane) codex() herdrtranscript.CodexPane {
	c := herdrtranscript.CodexPane{PaneID: p.id, Cwd: p.codexCwd, Agent: p.agent, Status: p.status}
	c.Title, _ = p.t.Val("title").(string)
	if p.session != nil {
		a, _ := strAt(p.session, "agent")
		c.Session = &herdrtranscript.CodexPaneSession{Agent: a, Value: p.value()}
	}
	return c
}

func (p *sessPane) remote() RemotePiPane {
	return RemotePiPane{PaneID: p.id, Agent: p.agent, Cwd: p.cwd, Pid: p.pid, Argv: p.argv, Session: p.value(), Launched: p.launched, Ext: p.ext}
}

func (s *CoreSessions) paneOf(t *jsonx.Object) *sessPane {
	agent := s.d.Claude.AgentOf(t)
	// On Windows the foreground is the shell whatever runs in it: a pi's
	// pid and command line are its own process's, under it.
	pid, argv, _ := s.piPidOf(t, agent)
	p := &sessPane{id: addressOf(t), pid: pid, argv: argv, cwd: cwdOf(t), codexCwd: cwdOf(t), agent: agent, t: t}
	by, _ := labelOf(t, FoundByLabel)
	if !(agent == "codex" && by != FoundBy) {
		p.session = s.sessionOf(t, agent)
	}
	p.status, _ = strAt(objOf(t.Val("status")), "state")
	if herdrtranscript.IsPiAgent(agent) {
		p.launched = s.piLaunchedAs(p.id, pid, p.value())
	}
	p.ext = s.piExtSession(t, agent, pid)
	if agent == "codex" {
		p.codexCwd = s.codexFolder(t)
	}
	return p
}

var codexLabelRe = lazyre.New(`^codex:id:(` + jsDotPlus + `)$`)
var piOmpLabelRe = lazyre.New(`^(pi|omp):id:(` + jsDotPlus + `)$`)

type foundLabel struct {
	address, value, by string
	hasBy              bool
}

// FindSessions is findSessions: the Claude, Codex, pi and omp session of
// each terminal found and put on it as a label (on terminals too).
func (s *CoreSessions) FindSessions(terminals []*jsonx.Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Claude.FindClaudeSessions(terminals)
	s.d.Claude.FollowWritten(terminals)
	var all []*jsonx.Object
	for _, t := range terminals {
		if isLiveTerminal(t) {
			all = append(all, t)
		}
	}
	// Each machine's terminals are matched with its own processes and
	// files: matched here, a remote Codex never found its thread, or took
	// one of this machine's in a folder of the same name.
	for id := range s.piLaunched {
		there := false
		for _, t := range all {
			if addressOf(t) == id {
				there = true
				break
			}
		}
		if !there {
			delete(s.piLaunched, id)
		}
	}
	var live, localAll []*jsonx.Object
	for _, t := range terminals {
		if MachineOf(addressOf(t)) == "" {
			localAll = append(localAll, t)
		}
	}
	for _, t := range all {
		if MachineOf(addressOf(t)) == "" {
			live = append(live, t)
		}
	}
	panes := make([]*sessPane, len(live))
	for i, t := range live {
		panes[i] = s.paneOf(t)
	}
	// A Codex thread a terminal shows stays its own while its Codex is not
	// seen for a look, or after its terminal finishes, so a folder-mate is
	// never moved onto it.
	held := func(ts []*jsonx.Object) map[string]bool {
		out := map[string]bool{}
		for _, t := range ts {
			if isLiveTerminal(t) && s.d.Claude.AgentOf(t) == "codex" {
				continue
			}
			label, _ := labelOf(t, SessionLabel)
			if m := codexLabelRe.FindStringSubmatch(label); m != nil {
				out[m[1]] = true
			}
		}
		return out
	}
	for _, t := range terminals {
		if isLiveTerminal(t) {
			continue
		}
		label, _ := labelOf(t, SessionLabel)
		if m := piOmpLabelRe.FindStringSubmatch(label); m != nil {
			s.piHolders[MachineOf(addressOf(t))+"|"+m[1]+":"+m[2]] = addressOf(t)
		}
	}
	for _, t := range all {
		label, _ := labelOf(t, SessionLabel)
		if m := piOmpLabelRe.FindStringSubmatch(label); m != nil {
			s.piHolders[MachineOf(addressOf(t))+"|"+m[1]+":"+m[2]] = addressOf(t)
		}
	}
	heldBy := func(machine, kind, id string) (string, bool) {
		a, ok := s.piHolders[machine+"|"+kind+":"+id]
		return a, ok
	}
	codexPanes := func(ps []*sessPane) []herdrtranscript.CodexPane {
		out := make([]herdrtranscript.CodexPane, len(ps))
		for i, p := range ps {
			out[i] = p.codex()
		}
		return out
	}
	var found []foundLabel
	if s.d.Codex != nil {
		for _, f := range s.d.Codex.Find(codexPanes(panes), nil, nil, held(localAll)) {
			found = append(found, foundLabel{f.PaneID, "codex:id:" + f.SessionID, FoundBy, true})
		}
	}
	if s.d.Machines != nil {
		for _, nm := range s.d.Machines() {
			name, machine := nm.Name, nm.Machine
			if !machine.Looked() {
				continue
			}
			var mine, mineAll []*jsonx.Object
			for _, t := range terminals {
				if MachineOf(addressOf(t)) == name {
					mineAll = append(mineAll, t)
				}
			}
			for _, t := range all {
				if MachineOf(addressOf(t)) == name {
					mine = append(mine, t)
				}
			}
			theirs := make([]*sessPane, len(mine))
			for i, t := range mine {
				theirs[i] = s.paneOf(t)
			}
			for _, f := range machine.CodexFind(codexPanes(theirs), held(mineAll)) {
				found = append(found, foundLabel{f.PaneID, "codex:id:" + f.SessionID, FoundBy, true})
			}
			// A pi's or omp's, from that machine's session files (and alma-live.ts when present).
			remote := make([]RemotePiPane, len(theirs))
			for i, p := range theirs {
				remote[i] = p.remote()
			}
			updated := map[string]bool{}
			for _, f := range machine.PiFind(remote, func(kind, id string) (string, bool) { return heldBy(name, kind, id) }) {
				found = append(found, foundLabel{f.PaneID, f.Value, f.By, f.By != ""})
				updated[f.PaneID] = true
			}
			for _, p := range theirs {
				if p.ext == "" || p.pid == 0 || updated[p.id] {
					continue
				}
				found = s.extFound(found, p)
			}
		}
	}

	now := s.now()
	// A pi's label is only Alma's guess unless alma-live.ts reported it for
	// the foreground pid, so unverified labels are looked at again.
	var piPanes []*sessPane
	unsaved := map[string]bool{}
	for _, p := range panes {
		if herdrtranscript.IsPiAgent(p.agent) && p.cwd != "" {
			p.folder, p.unsaved = s.piPlace(p)
			if !p.unsaved {
				// A pi that saves names its file from the start.
				said := s.piPidSession(p.t, p.pid)
				p.unsaved = said != nil && said.SessionID != "" && said.SessionFile == ""
			}
			if p.unsaved {
				unsaved[p.id] = true
			}
			piPanes = append(piPanes, p)
		}
	}
	s.piUnsaved = unsaved
	for pid := range s.piEnvs {
		if !slices.ContainsFunc(piPanes, func(p *sessPane) bool { return p.pid == pid }) {
			delete(s.piEnvs, pid)
		}
	}
	if !s.piWatchFrom.ok {
		s.piWatchFrom = optNum{now, true}
	}
	hasPane := func(id string) bool {
		for _, p := range piPanes {
			if p.id == id {
				return true
			}
		}
		return false
	}
	for id := range s.pi {
		if !hasPane(id) {
			delete(s.pi, id)
		}
	}
	for pid := range s.piStarts {
		there := false
		for _, p := range piPanes {
			if p.pid == pid {
				there = true
				break
			}
		}
		if !there {
			delete(s.piStarts, pid)
			delete(s.piStartsPending, pid)
		}
	}
	for id := range s.piScreens {
		if !hasPane(id) {
			delete(s.piScreens, id)
		}
	}
	for id := range s.piLeft {
		if !hasPane(id) {
			delete(s.piLeft, id)
		}
	}
	for id := range s.piPrev {
		if !hasPane(id) {
			delete(s.piPrev, id)
		}
	}
	for _, p := range piPanes {
		if _, ok := s.pi[p.id]; !ok {
			s.pi[p.id] = now
		}
		if _, ok := s.piStarts[p.pid]; p.pid != 0 && !ok {
			s.askStart(p.pid)
		}
	}
	extByPane := map[string]string{}
	for _, p := range piPanes {
		if p.ext == "" || p.pid == 0 {
			continue
		}
		extByPane[p.id] = p.ext
		found = s.extFound(found, p)
		delete(s.piPrev, p.id)
	}
	claimed := map[string]bool{}
	for _, p := range panes {
		if v := extByPane[p.id]; v != "" {
			claimed[v] = true
		} else if v := p.value(); v != "" {
			claimed[v] = true
		}
	}
	startOf := func(p *sessPane) (float64, bool) {
		if p.pid == 0 {
			return 0, false
		}
		st := s.piStarts[p.pid]
		return st.v, st.ok && st.v != 0
	}
	home := s.d.Home
	authByPane := make(map[string]string, len(extByPane))
	for k, v := range extByPane {
		authByPane[k] = v
	}
	for _, p := range piPanes {
		if _, ok := authByPane[p.id]; ok {
			continue
		}
		kind := p.kind()
		if named := herdrtranscript.PiArgvSession(p.argv); named != nil {
			authByPane[p.id] = named.ID
		} else if id := herdrtranscript.PiArgvResumeID(kind, p.argv); id != "" {
			authByPane[p.id] = id
		} else if p.launched != "" {
			authByPane[p.id] = p.launched
		}
	}
	promptByPane := map[string]string{}
	asksByPane := map[string]string{}
	for _, p := range piPanes {
		if _, ok := authByPane[p.id]; ok {
			continue
		}
		ask := herdrtranscript.PiArgvPrompt(p.argv)
		if ask == "" {
			ask = piLaunchPrompt(p.t, home)
		}
		if ask != "" {
			asksByPane[p.id] = ask
		}
	}
	authClaimed := map[string]bool{}
	for _, v := range authByPane {
		authClaimed[v] = true
	}
	for _, p := range piPanes {
		ask, ok := asksByPane[p.id]
		if !ok {
			continue
		}
		kind := p.kind()
		began, hasStart := startOf(p)
		if !hasStart {
			began = s.pi[p.id]
		}
		var hits []herdrtranscript.PiSessionFile
		for _, f := range p.folder.Sessions() {
			if f.At < began-60_000 || authClaimed[f.ID] {
				continue
			}
			first := p.folder.FirstAsk(f.ID)
			if first != "" && herdrtranscript.SamePiAsk(first, ask) {
				hits = append(hits, f)
			}
		}
		if len(hits) != 1 {
			continue
		}
		hit := hits[0]
		firstAsk := p.folder.FirstAsk(hit.ID)
		contested := false
		for _, q := range piPanes {
			if q.id == p.id || q.folder != p.folder {
				continue
			}
			if _, ok := authByPane[q.id]; ok {
				continue
			}
			if qAsk, ok := asksByPane[q.id]; ok && herdrtranscript.SamePiAsk(firstAsk, qAsk) {
				contested = true
				break
			}
		}
		if contested {
			continue
		}
		promptByPane[p.id] = hit.ID
		authByPane[p.id] = hit.ID
		authClaimed[hit.ID] = true
		claimed[hit.ID] = true
		if p.value() != hit.ID {
			found = append(found, foundLabel{address: p.id, value: kind + ":id:" + hit.ID})
		}
		delete(s.piPrev, p.id)
	}
	// With two pis in a folder, a session begun as one of them started is
	// that one's: the other, seen first, took it, so one chat showed the
	// other's talk and the other's stayed empty (X: Anthony25794594).
	// When several start within piStartSlackMs of each other, start time is tied.
	ownerOf := func(folder herdrtranscript.PiFolder, at float64, sessionID string) string {
		type cand struct {
			id    string
			start float64
		}
		var cands []cand
		for _, q := range piPanes {
			start, ok := startOf(q)
			if q.folder != folder || !ok {
				continue
			}
			if auth := authByPane[q.id]; sessionID != "" && auth != "" && auth != sessionID {
				continue
			}
			if start-piStartSlackMs <= at && at <= start+piBootMs {
				cands = append(cands, cand{q.id, start})
			}
		}
		if len(cands) == 0 {
			return ""
		}
		best := cands[0]
		for _, c := range cands[1:] {
			if c.start > best.start {
				best = c
			}
		}
		for _, c := range cands {
			if c.id != best.id && best.start-c.start <= piStartSlackMs {
				return ""
			}
		}
		return best.id
	}
	// ranAt is whether pane q's pi was running when a session was begun at
	// at, so the session may be its `/new`: from its process's start, or a
	// minute before Alma saw one come up; one there before Alma looked, its
	// start not known, may have begun any.
	ranAt := func(q *sessPane, at float64) bool {
		if start, ok := startOf(q); ok {
			return at >= start-piStartSlackMs
		}
		seen := s.pi[q.id]
		return seen <= s.piWatchFrom.v || at >= seen-60_000
	}
	// Pre-pass: yield any guessed label whose session file began right as
	// another live pi pane booted (taken during a boot tick before that
	// peer appeared or its `ps` start returned), or was matched to another
	// pane by CLI prompt, so the real owner can reclaim it now.
	stolen := map[string]bool{}
	for _, p := range piPanes {
		if _, ok := extByPane[p.id]; ok {
			continue
		}
		if _, ok := promptByPane[p.id]; ok {
			continue
		}
		kind, had := p.kind(), p.value()
		if had == "" {
			continue
		}
		if herdrtranscript.PiArgvSession(p.argv) != nil || herdrtranscript.PiArgvResumeID(kind, p.argv) == had || p.launched == had {
			continue
		}
		promptOwner := false
		for pid, sid := range promptByPane {
			if pid != p.id && sid == had {
				promptOwner = true
				break
			}
		}
		if promptOwner {
			stolen[p.id] = true
			continue
		}
		hadBegan, ok := p.folder.BeganAt(had)
		if !ok {
			continue
		}
		owner := ownerOf(p.folder, hadBegan, had)
		if owner == "" || owner == p.id {
			continue
		}
		if ownerExt := extByPane[owner]; ownerExt != "" && ownerExt != had {
			continue
		}
		myStart, ok := startOf(p)
		iCouldOwn := ok && myStart-piStartSlackMs <= hadBegan && hadBegan <= myStart+piBootMs
		if !iCouldOwn {
			stolen[p.id] = true
			delete(claimed, had)
		}
	}
	for _, p := range piPanes {
		if _, ok := extByPane[p.id]; ok {
			continue
		}
		if _, ok := promptByPane[p.id]; ok {
			continue
		}
		kind := p.kind()
		originalHad := p.value()
		had := originalHad
		// pi names its session file for when it began, which is when its
		// process did. Lacking that, when Alma first saw it: right only for
		// a pi Alma was already watching start.
		start, hasStart := startOf(p)
		began := start
		if !hasStart {
			began = s.pi[p.id]
		}
		var peers []*sessPane
		for _, q := range piPanes {
			if q.folder == p.folder {
				peers = append(peers, q)
			}
		}
		bootingPeer := false
		for _, t := range live {
			if addressOf(t) == p.id || cwdOf(t) != p.cwd {
				continue
			}
			par, _ := strAt(t, "parent")
			if par == p.id || (!IsShellTerminal(t) && CoreAgentOf(t) == "") {
				bootingPeer = true
				break
			}
		}
		var finishedChildren []*jsonx.Object
		for _, t := range localAll {
			if addressOf(t) == p.id || isLiveTerminal(t) || cwdOf(t) != p.cwd {
				continue
			}
			if par, _ := strAt(t, "parent"); par == p.id {
				finishedChildren = append(finishedChildren, t)
			}
		}
		alone := len(peers) == 1 && !bootingPeer
		childSession := func(at float64) bool {
			for _, c := range finishedChildren {
				created, ok := numAt(c, "created_ms")
				if !ok || created == 0 {
					continue
				}
				end := created
				if sm, ok := numAt(c, "status_ms"); ok && sm > created {
					end = sm
				}
				if created-piStartSlackMs <= at && at <= end+piBootMs {
					return true
				}
			}
			return false
		}
		hasUnknownFinishedChild := false
		for _, c := range finishedChildren {
			if created, ok := numAt(c, "created_ms"); !ok || created == 0 {
				hasUnknownFinishedChild = true
				break
			}
		}
		// A pi run with `--session <file>` is in that session, written yet or
		// not, until it begins a later one (`/new`), looked for below. One
		// Alma started on a session is too: its command line reads plain
		// `pi` once it is up.
		launched := p.launched
		named := herdrtranscript.PiArgvSession(p.argv)
		if named == nil {
			if argvResume := herdrtranscript.PiArgvResumeID(kind, p.argv); argvResume != "" {
				at, ok := p.folder.BeganAt(argvResume)
				if !ok {
					at = math.Inf(1)
				}
				named = &herdrtranscript.PiSessionFile{ID: argvResume, At: at}
			}
		}
		if named == nil && launched != "" {
			at, ok := p.folder.BeganAt(launched)
			if !ok {
				at = math.Inf(1)
			}
			named = &herdrtranscript.PiSessionFile{ID: launched, At: at}
		}
		if named != nil {
			value := kind + ":id:" + named.ID
			var hadBegan float64
			hasBegan := false
			if had != "" {
				hadBegan, hasBegan = p.folder.BeganAt(had)
			}
			claimed[named.ID] = true
			cond := !hasBegan || hadBegan < named.At
			if had == named.ID {
				cond = !hasBegan
			}
			if cond {
				if had != named.ID {
					found = append(found, foundLabel{address: p.id, value: value})
				}
				continue
			}
		}
		drop := false
		if stolen[p.id] {
			if prev, ok := s.piPrev[p.id]; ok && prev.pid == p.pid && prev.id != had && !claimed[prev.id] {
				if _, ok := p.folder.BeganAt(prev.id); ok {
					claimed[prev.id] = true
					found = append(found, foundLabel{address: p.id, value: kind + ":id:" + prev.id})
					delete(s.piPrev, p.id)
					continue
				}
			}
			had = ""
			drop = true
		}
		// Wait for a peer pi's initial `ps` start time before speculating in
		// a shared folder, so a session it just opened is not taken.
		if !alone {
			waiting := false
			for _, q := range peers {
				if q.id != p.id && q.pid != 0 && s.piStartsPending[q.pid] {
					waiting = true
					break
				}
			}
			if waiting {
				if drop {
					found = append(found, foundLabel{address: p.id})
				}
				continue
			}
		}
		// A pi run anew in the pane (not `pi -c`) is in no session begun
		// before it until it writes one: the label an earlier pi left, or
		// Alma's guess, goes. Without its process's start, a pi Alma saw
		// come up began about when it was first seen; only one already there
		// when Alma started may be in a session written before (GitHub:
		// alma-releases#568).
		seen := s.pi[p.id]
		known, hasKnown := start, hasStart
		if !hasKnown && s.piWatchFrom.ok && seen > s.piWatchFrom.v {
			known, hasKnown = seen-60_000, true
		}
		var ownSince float64
		hasOwnSince := false
		if hasKnown && known != 0 && !herdrtranscript.PiResumes(p.argv) && launched == "" {
			ownSince, hasOwnSince = known-piStartSlackMs, true
		}
		if had != "" && hasOwnSince && !p.folder.TouchedSince(had, ownSince) {
			had = ""
			drop = true
		}
		// A pi that began a new session (`/new`) and has said nothing in it
		// has written no file for it: its screen tells. The session it left,
		// last written before the screen showed that, goes.
		left, hasLeft := s.piLeft[p.id]
		if hasLeft && (left.pid != p.pid || (had != "" && had != left.id)) {
			delete(s.piLeft, p.id)
			hasLeft = false
		}
		if had != "" || hasLeft {
			s.readPiScreen(p.id)
		}
		if screen := s.piScreens[p.id]; had != "" && screen != nil && screen.fresh && screen.since.ok && !(hasLeft && had == left.id) {
			written, ok := p.folder.WrittenAt(had)
			if !ok || written < screen.since.v-piStartSlackMs {
				from := written
				if !ok {
					from = screen.since.v
				}
				left, hasLeft = piLeftAt{pid: p.pid, id: had, from: from}, true
				s.piLeft[p.id] = left
				delete(s.piPrev, p.id)
				had = ""
				drop = true
			}
		}
		// A labelled pi moves only to another session begun since it started
		// and after the one it is in (`/new`, or the first it wrote), not to
		// whichever file in its folder was written to last, nor back to the
		// one it left.
		var hadBegan float64
		hasBegan := false
		if had != "" {
			hadBegan, hasBegan = p.folder.BeganAt(had)
		}
		aloneForSwitch := alone && !(had != "" && !hasLeft && hasUnknownFinishedChild)
		// An omp that took up a session (`/resume`, `--resume`) is in it,
		// though it began before the one it was in: omp writes that it
		// activated it (Discord: SayaGoodBye).
		if kind == "omp" && aloneForSwitch && !hasLeft {
			others := make(map[string]bool, len(claimed))
			for k := range claimed {
				others[k] = true
			}
			delete(others, had)
			for _, f := range p.folder.Sessions() {
				if holder, ok := heldBy("", kind, f.ID); (ok && holder != p.id) || childSession(f.At) {
					others[f.ID] = true
				}
			}
			tookID, tookAt, took := p.folder.OmpActivated(began-piStartSlackMs, others)
			if took && tookID != had && (!hasBegan || tookAt > hadBegan) {
				claimed[tookID] = true
				found = append(found, foundLabel{address: p.id, value: kind + ":id:" + tookID})
				continue
			}
			if took && tookID == had {
				if !hasBegan {
					hadBegan = math.Inf(-1)
				}
				hadBegan, hasBegan = math.Max(hadBegan, tookAt), true
			}
		}
		// Not its own: a session another pi here began as it started, and,
		// for a pi that has one, any it didn't begin as it started, since with
		// another pi in the folder a session begun later (a `/new`) may be
		// that one's. A pi with none takes no such session either: the first
		// pi's next one went to an idle second, whose chat showed the first's
		// talk.
		notOwn := make(map[string]bool, len(claimed))
		for k := range claimed {
			notOwn[k] = true
		}
		if !aloneForSwitch {
			for _, f := range p.folder.Sessions() {
				owner := ownerOf(p.folder, f.At, f.ID)
				if (owner != "" && owner != p.id) || (had != "" && owner != p.id) {
					notOwn[f.ID] = true
				} else if owner == "" && had == "" && !hasLeft {
					for _, q := range peers {
						if q.id != p.id && ranAt(q, f.At) {
							notOwn[f.ID] = true
							break
						}
					}
				}
			}
		}
		// A pi that has a session, or left one, moves on only to a session of
		// its own: not one another pane was in, nor, unless it began as this
		// pi started, one not written to since Alma has been watching, nor
		// one begun before `had` itself was last written to.
		if had != "" || hasLeft {
			watched := s.piWatchFrom.v - piStartSlackMs
			var hadWritten float64
			hasWritten := false
			if had != "" && !hasLeft {
				hadWritten, hasWritten = p.folder.WrittenAt(had)
			}
			for _, f := range p.folder.Sessions() {
				if holder, ok := heldBy("", kind, f.ID); ok && holder != p.id {
					notOwn[f.ID] = true
				} else if childSession(f.At) {
					notOwn[f.ID] = true
				} else if hasWritten && f.At < hadWritten-1_000 {
					notOwn[f.ID] = true
				} else if ownerOf(p.folder, f.At, f.ID) != p.id && !p.folder.TouchedSince(f.ID, watched) {
					notOwn[f.ID] = true
				}
			}
		}
		var id string
		if hasLeft && had == "" {
			id = p.folder.SessionIn(math.Max(began-60_000, left.from+1), notOwn, alone, left.from+1)
		} else {
			since := math.Inf(-1)
			if hasBegan {
				since = hadBegan + 1
			}
			writtenSince := math.Inf(-1)
			if hasOwnSince {
				writtenSince = ownSince
			}
			id = p.folder.SessionIn(math.Max(began-60_000, since), notOwn, alone && had == "", writtenSince)
		}
		if id != "" {
			if originalHad != "" && originalHad != id && !hasLeft && !drop {
				if prev, ok := s.piPrev[p.id]; !ok || prev.pid != p.pid {
					s.piPrev[p.id] = piPrevAt{pid: p.pid, id: originalHad}
				}
			}
			claimed[id] = true
			found = append(found, foundLabel{address: p.id, value: kind + ":id:" + id})
		} else if drop {
			found = append(found, foundLabel{address: p.id})
		}
	}

	// A session in a folder of the pi's own is found again by its id alone,
	// which is all its label says.
	for _, p := range piPanes {
		id := p.value()
		for _, f := range found {
			if f.address == p.id {
				_, id, _ = strings.Cut(f.value, ":id:")
			}
		}
		if id != "" {
			p.folder.Remember(id)
		}
	}

	for _, f := range found {
		var t *jsonx.Object
		for _, x := range all {
			if addressOf(x) == f.address {
				t = x
				break
			}
		}
		labels := jsonx.NewRecord(2)
		labels.Set(SessionLabel, f.value)
		if f.hasBy {
			labels.Set(FoundByLabel, f.by)
		} else if t != nil {
			if by, _ := labelOf(t, FoundByLabel); strings.HasPrefix(by, herdrtranscript.PiExtLabelPrefix) {
				labels.Set(FoundByLabel, "")
			}
		}
		if t != nil {
			// An empty value takes the label off, in hc as here.
			next := jsonx.NewObject()
			if old := objOf(t.Val("labels")); old != nil {
				next = old.Clone()
			}
			for _, k := range labels.Keys() {
				next.Set(k, labels.Val(k))
			}
			if f.value == "" {
				next.Delete(SessionLabel)
			}
			if v, ok := labels.Get(FoundByLabel); ok && v == "" {
				next.Delete(FoundByLabel)
			}
			t.Set("labels", next)
		}
		if s.d.Label != nil {
			s.d.Label(f.address, labels)
		}
	}
}

// extFound adds the label alma-live.ts's session for a pi/omp pane makes, when
// the pane doesn't have it yet.
func (s *CoreSessions) extFound(found []foundLabel, p *sessPane) []foundLabel {
	value := p.kind() + ":id:" + p.ext
	by := herdrtranscript.PiExtLabel(p.pid)
	l, _ := labelOf(p.t, SessionLabel)
	b, _ := labelOf(p.t, FoundByLabel)
	if l != value || b != by {
		found = append(found, foundLabel{p.id, value, by, true})
	}
	return found
}
