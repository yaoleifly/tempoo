package herdr

// G60 (PLAN.md): core-source.ts's rules for which Claude Code session each
// of Herdr Core's terminals is in: Claude's `<config>/sessions/<pid>.json`
// (ClaudeSession, cached by mtime), the job a Claude that parked its talk
// shows (claudeShown), the session found for a terminal whose foreground
// process wrote no such file: a wrapper, a launcher, Windows' shell
// (FindClaudeSessions), the one a Claude went on in when the one it names
// has no transcript (FollowWritten), and what that makes a terminal's agent
// and session (AgentOf, ClaudeSessionOf, LabelledSession).
// testdata/coreclaude-golden.jsonl, which electron/herdr/coreclaude.golden.
// test.ts writes from HerdrCoreSource itself, holds them to Node's answers.
//
// Node asks for the process list, a terminal's screen and the Claude
// processes' config folders in the background and uses each answer from
// the next look on; here each is asked for through Deps and answered with
// SetProcesses, ScreenRead and SetProcessDirs.

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The labels Alma puts on a terminal it found a session for.
const (
	// SessionLabel holds `<agent>:<id|path>:<value>`.
	SessionLabel = "alma.session"
	// ClaudeFgLabel is the foreground process a Claude session label was
	// found under: the label holds only while that process runs.
	ClaudeFgLabel = "alma.session.fg"
)

// ClaudeFileSession is what `<config>/sessions/<pid>.json` says, and the
// config folder it is in.
type ClaudeFileSession struct {
	ID          string
	Cwd         string
	HasCwd      bool
	ParkedJobID string // "" for none
	Dir         string
	// What Claude says it is doing (busy, idle, waiting, shell), and since when (ms).
	Status      string
	HasStatus   bool
	StatusAt    float64
	HasStatusAt bool
}

func orNull(s string, has bool) any {
	if !has {
		return nil
	}
	return s
}

// JSON is the session as Node's object.
func (s *ClaudeFileSession) JSON() *jsonx.Object {
	o := jsonx.NewRecord(6)
	o.Set("id", s.ID)
	o.Set("cwd", orNull(s.Cwd, s.HasCwd))
	o.Set("parkedJobId", orNull(s.ParkedJobID, s.ParkedJobID != ""))
	o.Set("dir", s.Dir)
	o.Set("status", orNull(s.Status, s.HasStatus))
	if s.HasStatusAt {
		o.Set("statusAt", s.StatusAt)
	} else {
		o.Set("statusAt", nil)
	}
	return o
}

// CoreClaudeDeps is what CoreClaude reads beyond the files.
type CoreClaudeDeps struct {
	Home string
	// EnvDir is CLAUDE_CONFIG_DIR.
	EnvDir string
	// Windows: hc names the shell as a terminal's foreground program
	// whatever runs in it, so an agent is a process under the shell.
	Windows bool
	// ConfigDirs are Claude config folders besides EnvDir and ~/.claude;
	// nil: those of the Claude processes running (AskProcessDirs).
	ConfigDirs func() []string
	// AskProcesses wants the process list; answered with SetProcesses.
	AskProcesses func()
	// AskProcessDirs wants the running Claudes' config folders; answered
	// with SetProcessDirs.
	AskProcessDirs func()
	// ReadScreen wants a terminal's screen; answered with ScreenRead.
	ReadScreen func(address string)
	// Label puts labels on a terminal (hc's terminal.label).
	Label func(address string, labels *jsonx.Object)
	// Alive is process.kill(pid, 0) succeeding; nil: herdrtranscript.PidAlive.
	Alive func(pid int) bool
	// Now is Date.now(); nil: the clock.
	Now func() float64
}

type claudeFileEntry struct {
	mtime   float64
	session *ClaudeFileSession
}

type claudeTitle struct {
	at    float64
	title string // "" for null
}

type claudeJobList struct {
	at   float64
	jobs []herdrtranscript.ClaudeJob
}

type claudeWent struct{ from, id string }

type claudeHas struct {
	at  float64
	has bool
}

type claudeLast struct {
	fg int
	id string
}

const (
	maxClaudeFiles    = 512
	maxClaudeJobLists = 128
)

// CoreClaude is HerdrCoreSource's Claude session state.
type CoreClaude struct {
	Deps CoreClaudeDeps

	mu        sync.Mutex
	files     map[string]claudeFileEntry
	titles    map[string]claudeTitle
	jobLists  map[string]claudeJobList
	found     map[string]string
	written   map[string]claudeWent
	hasTr     map[string]claudeHas
	lastFound map[string]claudeLast

	procs    *Processes
	children map[int][]int

	processesAsked  float64
	processDirs     []string
	processDirsAsks float64
	lastIdleShells  string

	// read is set between BeginRead and EndRead: one snapshot's look at
	// the session files.
	read *claudeRead
}

// claudeRead is what one snapshot read has learned of Claude's session
// files. The hub asks claudeSession for each Claude pane two or three
// times a read (finding sessions, naming them, following them), and for
// a sleeping one there is no file: hundreds of stats a read, most of them
// ENOENT. Within a read the answer for a pid is taken once, and a file
// not in its folder's listing is not stat'ed.
type claudeRead struct {
	dirs     []string // the folders the answers were taken in
	sessions map[int]*ClaudeFileSession
	names    map[string]map[string]bool // folder → its sessions/ names; nil: unknown
}

// BeginRead starts a snapshot read (see claudeRead); EndRead ends it.
func (c *CoreClaude) BeginRead() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.read = &claudeRead{sessions: map[int]*ClaudeFileSession{}, names: map[string]map[string]bool{}}
	c.mu.Unlock()
}

// EndRead ends what BeginRead started.
func (c *CoreClaude) EndRead() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.read = nil
	c.mu.Unlock()
}

// sessionNames is dir's sessions/ names in this read; nil when they can't
// be listed (each file is stat'ed then, as outside a read).
func (r *claudeRead) sessionNames(dir string) map[string]bool {
	if names, ok := r.names[dir]; ok {
		return names
	}
	var names map[string]bool
	f, err := os.Open(filepath.Join(dir, "sessions"))
	if err == nil {
		list, err := f.Readdirnames(-1)
		f.Close()
		if err == nil {
			names = make(map[string]bool, len(list))
			for _, n := range list {
				names[n] = true
			}
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		names = map[string]bool{}
	}
	r.names[dir] = names
	return names
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// NewCoreClaude is a CoreClaude reading through deps.
func NewCoreClaude(deps CoreClaudeDeps) *CoreClaude {
	return &CoreClaude{
		Deps:      deps,
		files:     map[string]claudeFileEntry{},
		titles:    map[string]claudeTitle{},
		jobLists:  map[string]claudeJobList{},
		found:     map[string]string{},
		written:   map[string]claudeWent{},
		hasTr:     map[string]claudeHas{},
		lastFound: map[string]claudeLast{},
		procs:     &Processes{},
		children:  map[int][]int{},
	}
}

func (c *CoreClaude) now() float64 {
	if c.Deps.Now != nil {
		return c.Deps.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (c *CoreClaude) alive(pid int) bool {
	if pid == 0 {
		return false
	}
	if c.Deps.Alive != nil {
		return c.Deps.Alive(pid)
	}
	return herdrtranscript.PidAlive(pid)
}

// SetProcesses is a process list read: who started whom, when, with what.
func (c *CoreClaude) SetProcesses(p *Processes) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p == nil {
		p = &Processes{}
	}
	children := map[int][]int{}
	for _, pid := range p.Order {
		pp := p.By[pid].PPID
		children[pp] = append(children[pp], pid)
	}
	c.procs, c.children = p, children
}

// SetProcessDirs is the running Claudes' config folders read.
func (c *CoreClaude) SetProcessDirs(dirs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.processDirs = dirs
}

// ScreenRead is a terminal's screen read for the job on its composer border.
func (c *CoreClaude) ScreenRead(address, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.titles[address] = claudeTitle{at: c.now(), title: herdrtranscript.ClaudeBorderTitle(text)}
}

// ForgetTitles drops the screens read of terminals no longer there.
func (c *CoreClaude) ForgetTitles(addresses map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for a := range c.titles {
		if !addresses[a] {
			delete(c.titles, a)
		}
	}
}

// RefreshProcesses is refreshProcesses: the process list (and the Claude
// processes' config folders) asked for again, at most every few seconds.
func (c *CoreClaude) RefreshProcesses(force bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshProcesses(force)
}

func (c *CoreClaude) refreshProcesses(force bool) {
	c.refreshProcessesWithIdle(force, false)
}

func (c *CoreClaude) refreshProcessesWithIdle(force, idle bool) {
	now := c.now()
	every := 3_000.0
	if force {
		every = 750
	} else if idle {
		every = 30_000
	} else if c.Deps.Windows {
		every = 5_000
	}
	if c.processesAsked > now-every {
		return
	}
	c.processesAsked = now
	if c.Deps.AskProcesses != nil {
		c.Deps.AskProcesses()
	}
	if c.Deps.ConfigDirs == nil && !c.Deps.Windows && c.processDirsAsks < now-30_000 {
		c.processDirsAsks = now
		if c.Deps.AskProcessDirs != nil {
			c.Deps.AskProcessDirs()
		}
	}
}

// bareIdleShellKey returns a stable fingerprint when every live local terminal
// is an idle bare Windows shell (no reported status and no agent detected under
// it in the last process list).
func (c *CoreClaude) bareIdleShellKey(liveTerminals []*jsonx.Object) (string, bool) {
	if len(liveTerminals) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(liveTerminals))
	for _, t := range liveTerminals {
		if !IsShellTerminal(t) || CoreAgentOf(t) != "" || c.agentUnderShell(t) != nil {
			return "", false
		}
		if st := objOf(t.Val("status")); st != nil && (jsonx.Truthy(st.Val("state")) || jsonx.Truthy(st.Val("app"))) {
			return "", false
		}
		parts = append(parts, addressOf(t)+":"+strconv.Itoa(pidOrFg(t)))
	}
	sort.Strings(parts)
	return strings.Join(parts, "|"), true
}

// claudeDirs is claudeDirs: CLAUDE_CONFIG_DIR, ~/.claude and the others.
func (c *CoreClaude) claudeDirs() []string {
	extra := c.processDirs
	if c.Deps.ConfigDirs != nil {
		extra = c.Deps.ConfigDirs()
	}
	return herdrtranscript.ClaudeConfigDirs(c.Deps.Home, extra, c.Deps.EnvDir)
}

// Terminal fields, as core-source.ts reads them.

func numAt(o *jsonx.Object, k string) (float64, bool) {
	f, ok := val(o, k).(float64)
	return f, ok
}

// fgPid is t.foreground?.pid ?? 0.
func fgPid(t *jsonx.Object) int {
	f, _ := numAt(objOf(t.Val("foreground")), "pid")
	return int(f)
}

// pidOrFg is t.foreground?.pid ?? t.pid ?? 0.
func pidOrFg(t *jsonx.Object) int {
	fg := objOf(t.Val("foreground"))
	if fg != nil {
		if v := fg.Val("pid"); v != nil {
			f, _ := v.(float64)
			return int(f)
		}
	}
	f, _ := numAt(t, "pid")
	return int(f)
}

// cwdOf is t.foreground?.cwd || t.cwd || "".
func cwdOf(t *jsonx.Object) string {
	if s, _ := strAt(objOf(t.Val("foreground")), "cwd"); s != "" {
		return s
	}
	s, _ := strAt(t, "cwd")
	return s
}

func addressOf(t *jsonx.Object) string {
	s, _ := strAt(t, "address")
	return s
}

// isLiveTerminal is t.state === 'live' || t.state === undefined.
func isLiveTerminal(t *jsonx.Object) bool {
	v, has := t.Get("state")
	return !has || v == "live"
}

// machineRe is core-machine.ts's machine pattern; MachineOf follows it
// without the regexp.
var machineRe = lazyre.New(`^([^/]+)/(.+)$`)

// MachineOf is core-machine.ts machineOf: the other machine an address is
// on, "" for this one.
func MachineOf(address string) string {
	// machineRe, ^([^/]+)/(.+)$, without the regexp (it ran for every
	// terminal, several times a read): the part before the first slash
	// when there is one, and after it something with no newline.
	i := strings.IndexByte(address, '/')
	if i <= 0 || i == len(address)-1 || strings.IndexByte(address[i+1:], '\n') >= 0 {
		return ""
	}
	return address[:i]
}

func labelOf(t *jsonx.Object, k string) (string, bool) {
	return strAt(objOf(t.Val("labels")), k)
}

var (
	jsDotPlus      = `[^\n\r\x{2028}\x{2029}]+`
	jsDecimal      = lazyre.New(`^[+-]?(?:Infinity|(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)$`)
	jsRadix        = lazyre.New(`^0([xXoObB])([0-9a-fA-F]+)$`)
)

// numberOf is JS Number(s) for a string.
func numberOf(s string) float64 {
	s = jsonx.TrimJS(s)
	if s == "" {
		return 0
	}
	if m := jsRadix.FindStringSubmatch(s); m != nil {
		base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[m[1][0]]
		n, err := strconv.ParseUint(m[2], base, 64)
		if err != nil {
			return math.NaN()
		}
		return float64(n)
	}
	if !jsDecimal.MatchString(s) {
		return math.NaN()
	}
	switch strings.TrimLeft(s, "+-") {
	case "Infinity":
		if s[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// labelledClaudeOf is labelledClaude: the Claude session a terminal's
// labels keep from an earlier look, with the process it was found under.
func labelledClaudeOf(t *jsonx.Object) (claudeLast, bool) {
	label, _ := labelOf(t, SessionLabel)
	id, labelled := labelledClaudeMatch(label)
	var fg float64
	switch v := val(objOf(t.Val("labels")), ClaudeFgLabel).(type) {
	case string:
		fg = numberOf(v)
	case float64:
		fg = v
	case bool:
		if v {
			fg = 1
		}
	case nil:
		fg = math.NaN()
		if l := objOf(t.Val("labels")); l != nil && l.Has(ClaudeFgLabel) {
			fg = 0 // Number(null)
		}
	default:
		fg = math.NaN()
	}
	if !labelled || fg != math.Trunc(fg) || math.IsInf(fg, 0) || fg <= 0 {
		return claudeLast{}, false
	}
	return claudeLast{fg: int(fg), id: id}, true
}

var (
	sessionIDRe = lazyre.New(`^[\w-]{8,}$`)
	parkedIDRe  = lazyre.New(`^[\w-]{4,}$`)
	pidFileRe   = lazyre.New(`^\d+\.json$`)
)

func mtimeOf(fi os.FileInfo) float64 {
	return float64(fi.ModTime().UnixNano()) / 1e6
}

// ClaudeSession is claudeSession: the session Claude Code wrote in
// `<config>/sessions/<pid>.json`; nil when no folder has one.
func (c *CoreClaude) ClaudeSession(pid int) *ClaudeFileSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.claudeSession(pid)
}

func (c *CoreClaude) claudeSession(pid int) *ClaudeFileSession {
	if pid == 0 {
		return nil
	}
	dirs := c.claudeDirs()
	r := c.read
	if r == nil {
		return c.claudeSessionIn(dirs, pid, nil)
	}
	if !sameStrings(r.dirs, dirs) {
		// Another folder found (or gone) since: the answers start over.
		r.dirs = dirs
		clear(r.sessions)
	}
	if s, ok := r.sessions[pid]; ok {
		return s
	}
	s := c.claudeSessionIn(dirs, pid, r)
	r.sessions[pid] = s
	return s
}

func (c *CoreClaude) claudeSessionIn(dirs []string, pid int, r *claudeRead) *ClaudeFileSession {
	for _, dir := range dirs {
		base := strconv.Itoa(pid) + ".json"
		if r != nil {
			if names := r.sessionNames(dir); names != nil && !names[base] {
				continue
			}
		}
		file := filepath.Join(dir, "sessions", base)
		fi, err := os.Stat(file)
		if err != nil {
			continue
		}
		mtime := mtimeOf(fi)
		if cached, ok := c.files[file]; ok && cached.mtime == mtime {
			if cached.session != nil {
				return cached.session
			}
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			continue // none here, or being rewritten
		}
		j := herdrtranscript.ParseSessionFile(string(raw))
		var session *ClaudeFileSession
		if id, ok := strAt(j, "sessionId"); ok && sessionIDRe.MatchString(id) {
			session = &ClaudeFileSession{ID: id, Dir: dir}
			session.Cwd, session.HasCwd = strAt(j, "cwd")
			if p, ok := strAt(j, "parkedJobId"); ok && parkedIDRe.MatchString(p) {
				session.ParkedJobID = p
			}
			session.Status, session.HasStatus = strAt(j, "status")
			session.StatusAt, session.HasStatusAt = numAt(j, "statusUpdatedAt")
		}
		c.files[file] = claudeFileEntry{mtime: mtime, session: session}
		for len(c.files) > maxClaudeFiles {
			var oldest string
			var oldestMtime float64
			first := true
			for k, v := range c.files {
				if k == file {
					continue
				}
				if first || v.mtime < oldestMtime {
					oldest, oldestMtime, first = k, v.mtime, false
				}
			}
			if first {
				break
			}
			delete(c.files, oldest)
		}
		if session != nil {
			return session
		}
	}
	return nil
}

// claudeShown is claudeShown: the session on a Claude's screen. Once it has
// parked its talk that is a job's, named on the composer border, which is
// read off the screen in the background.
func (c *CoreClaude) claudeShown(address string, file *ClaudeFileSession) string {
	if file.ParkedJobID == "" {
		delete(c.titles, address)
		return file.ID
	}
	now := c.now()
	seen, ok := c.titles[address]
	if !ok || seen.at < now-2_000 {
		c.titles[address] = claudeTitle{at: now, title: seen.title}
		if c.Deps.ReadScreen != nil {
			c.Deps.ReadScreen(address)
		}
	}
	list, ok := c.jobLists[file.Dir]
	if !ok || list.at < now-2_000 {
		list = claudeJobList{at: now, jobs: herdrtranscript.ClaudeJobs(file.Dir)}
		c.jobLists[file.Dir] = list
		for len(c.jobLists) > maxClaudeJobLists {
			var oldest string
			var oldestAt float64
			first := true
			for k, v := range c.jobLists {
				if k == file.Dir {
					continue
				}
				if first || v.at < oldestAt {
					oldest, oldestAt, first = k, v.at, false
				}
			}
			if first {
				break
			}
			delete(c.jobLists, oldest)
		}
	}
	return herdrtranscript.ClaudeShownSession(
		herdrtranscript.ShownFile{SessionID: file.ID, Cwd: file.Cwd, ParkedJobID: file.ParkedJobID},
		list.jobs,
		c.titles[address].title,
		func(id string) bool {
			return herdrtranscript.FindClaudeTranscript(id, file.Cwd, c.Deps.Home, []string{file.Dir}, c.Deps.EnvDir) != ""
		},
	)
}

type liveClaude struct {
	pid     int
	session *ClaudeFileSession
}

// liveClaudes is liveClaudes: the live Claude processes that wrote a
// session file, by pid, in the order found.
func (c *CoreClaude) liveClaudes() []liveClaude {
	var out []liveClaude
	seen := map[int]bool{}
	for _, dir := range c.claudeDirs() {
		entries, err := os.ReadDir(filepath.Join(dir, "sessions"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !pidFileRe.MatchString(name) {
				continue
			}
			pid, err := strconv.Atoi(strings.TrimSuffix(name, ".json"))
			if err != nil || seen[pid] || !c.alive(pid) {
				continue
			}
			if s := c.claudeSession(pid); s != nil {
				seen[pid] = true
				out = append(out, liveClaude{pid, s})
			}
		}
	}
	return out
}

// AgentOf is agentOf: the agent in a terminal: what it reports or runs, else
// Claude when a Claude runs under a program hc doesn't know.
func (c *CoreClaude) AgentOf(t *jsonx.Object) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.agentOf(t)
}

// AgentUnderShell is agentUnderShell: the agent process nearest below a
// terminal's shell, from the last process list; ok false for none.
func (c *CoreClaude) AgentUnderShell(t *jsonx.Object) (pid int, argv []string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	u := c.agentUnderShell(t)
	if u == nil {
		return 0, nil, false
	}
	return u.pid, u.argv, true
}

// Under is root and every process below it, nearest first, from the last
// process list, at most levels down. On Windows, where a shim stays in front
// of what it starts, the list is asked for again when it was read before root
// started, or as it did: what root starts is not in it yet.
func (c *CoreClaude) Under(root, levels int) []int {
	if root == 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.procs.By[root]; c.Deps.Windows && (!ok || p.Start > c.processesAsked-10_000) {
		c.refreshProcesses(false)
	}
	out := []int{root}
	level := out
	for ; len(level) > 0 && levels > 0; levels-- {
		var next []int
		for _, pid := range level {
			for _, child := range c.children[pid] {
				if child != pid {
					next = append(next, child)
				}
			}
		}
		out = append(out, next...)
		level = next
	}
	return out
}

// ProcessStart is processes.get(pid)?.start: when process pid started, from
// the last process list.
func (c *CoreClaude) ProcessStart(pid int) (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.procs.By[pid]
	return p.Start, ok
}

func (c *CoreClaude) agentOf(t *jsonx.Object) string {
	known := CoreAgentOf(t)
	// Another machine's pids are not in this one's process list.
	if known != "" || fgPid(t) == 0 || MachineOf(addressOf(t)) != "" {
		return known
	}
	if IsShellTerminal(t) {
		if c.Deps.Windows {
			if u := c.agentUnderShell(t); u != nil {
				return u.agent
			}
		}
		return ""
	}
	if len(c.claudesUnder(t)) > 0 {
		return "claude"
	}
	return ""
}

// underShell is an agent process under a terminal's shell.
type underShell struct {
	agent   string
	pid     int
	command string
	argv    []string
}

// agentUnderShell is agentUnderShell: the agent nearest below a terminal's
// shell, from the last process list.
func (c *CoreClaude) agentUnderShell(t *jsonx.Object) *underShell {
	root := pidOrFg(t)
	if root == 0 {
		return nil
	}
	level := c.children[root]
	for depth := 0; len(level) > 0 && depth < 32; depth++ {
		var next []int
		for _, pid := range level {
			proc, ok := c.procs.At(pid)
			if !ok {
				continue
			}
			argv := proc.Argv
			if argv == nil {
				argv = jsSpaces.Split(jsonx.TrimJS(proc.Command), -1)
			}
			agent := ""
			if IsClaudeCommand(proc.Command, proc.Argv) {
				agent = "claude"
			} else {
				fg := jsonx.NewRecord(2)
				fg.Set("pid", float64(pid))
				list := make([]any, len(argv))
				for i, a := range argv {
					list[i] = a
				}
				fg.Set("argv", list)
				t := jsonx.NewRecord(2)
				t.Set("address", "")
				t.Set("foreground", fg)
				agent = CoreAgentOf(t)
			}
			if agent != "" {
				return &underShell{agent: agent, pid: pid, command: proc.Command, argv: argv}
			}
			next = append(next, c.children[pid]...)
		}
		level = next
	}
	return nil
}

type claudeUnder struct {
	pid, depth int
	start      float64
	command    string
}

// claudesUnder is claudesUnder: the Claude processes under a terminal's
// foreground program, nearest first, from the last process list.
func (c *CoreClaude) claudesUnder(t *jsonx.Object) []claudeUnder {
	root := pidOrFg(t)
	if root == 0 {
		return nil
	}
	var out []claudeUnder
	level := []int{root}
	for depth := 0; len(level) > 0 && depth < 32; depth++ {
		var next []int
		for _, pid := range level {
			if proc, ok := c.procs.At(pid); ok && IsClaudeCommand(proc.Command, proc.Argv) {
				out = append(out, claudeUnder{pid: pid, depth: depth, start: proc.Start, command: proc.Command})
			}
			next = append(next, c.children[pid]...)
		}
		level = next
	}
	return out
}

// depthUnder is how many generations below one of roots process pid is (0:
// it is one); false when it isn't below any.
func (c *CoreClaude) depthUnder(pid int, roots []int) (int, bool) {
	at := pid
	for depth := 0; at != 0 && depth < 32; depth++ {
		for _, r := range roots {
			if r == at {
				return depth, true
			}
		}
		proc, ok := c.procs.By[at]
		if !ok {
			break
		}
		at = proc.PPID
	}
	return 0, false
}

type claudeTranscript struct {
	id    string
	mtime float64
}

// claudeTranscriptsSince is claudeTranscriptsSince: Claude transcripts of a
// folder written to since since, newest first.
func (c *CoreClaude) claudeTranscriptsSince(cwd string, since float64) []claudeTranscript {
	var out []claudeTranscript
	for _, dir := range c.claudeDirs() {
		folder := filepath.Join(dir, "projects", projectDirName(cwd))
		entries, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			id := strings.TrimSuffix(name, ".jsonl")
			if !sessionIDRe.MatchString(id) {
				continue
			}
			fi, err := os.Stat(filepath.Join(folder, name))
			if err != nil {
				continue // gone
			}
			if m := mtimeOf(fi); m >= since {
				out = append(out, claudeTranscript{id, m})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].mtime > out[j].mtime })
	return out
}

// projectDirName is cwd.replace(/[^A-Za-z0-9]/g, '-'), per UTF-16 unit.
func projectDirName(cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func liveLocal(t *jsonx.Object) bool {
	return isLiveTerminal(t) && MachineOf(addressOf(t)) == ""
}

// FindClaudeSessions is findClaudeSessions: the sessions of Claude terminals
// whose foreground pid has no session file. In order, their session is:
//   - the live Claude's with a session file that runs under the terminal's
//     processes, the one nearest the top;
//   - the one a Claude under them was started in (`--session-id`, or
//     `--resume` while that transcript is still being written);
//   - for a Claude under them that writes no session file, the newest
//     transcript in its folder written since it started that no one else has;
//   - the live Claude's in the same folder that no other terminal has, when
//     exactly one fits;
//   - the last one found, while the same wrapper still runs.
func (c *CoreClaude) FindClaudeSessions(terminals []*jsonx.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.findClaudeSessions(terminals)
}

func (c *CoreClaude) findClaudeSessions(terminals []*jsonx.Object) {
	c.found = map[string]string{}
	var liveTerminals, claudes, missing []*jsonx.Object
	unknown := false
	for _, t := range terminals {
		if liveLocal(t) {
			liveTerminals = append(liveTerminals, t)
		}
	}
	for _, t := range liveTerminals {
		if CoreAgentOf(t) == "" && fgPid(t) != 0 && (!IsShellTerminal(t) || c.Deps.Windows) {
			unknown = true
		}
	}
	for _, t := range liveTerminals {
		if c.agentOf(t) == "claude" {
			claudes = append(claudes, t)
		}
	}
	isMissing := map[string]bool{}
	for _, t := range claudes {
		if c.claudeSession(pidOrFg(t)) == nil {
			missing = append(missing, t)
			isMissing[addressOf(t)] = true
		}
	}
	for a := range c.lastFound {
		if !isMissing[a] {
			delete(c.lastFound, a)
		}
	}
	if len(missing) > 0 || unknown {
		idle := false
		if c.Deps.Windows && len(missing) == 0 && len(c.procs.By) > 0 {
			if key, ok := c.bareIdleShellKey(liveTerminals); ok {
				idle = key == c.lastIdleShells
				c.lastIdleShells = key
			} else {
				c.lastIdleShells = ""
			}
		} else {
			c.lastIdleShells = ""
		}
		c.refreshProcessesWithIdle(false, idle)
	} else {
		c.lastIdleShells = ""
	}
	if len(missing) == 0 {
		return
	}
	direct := map[string]bool{}
	for _, t := range claudes {
		if s := c.claudeSession(pidOrFg(t)); s != nil {
			direct[s.ID] = true
		}
	}
	liveFiles := c.liveClaudes()
	var live []liveClaude
	for _, l := range liveFiles {
		if !direct[l.session.ID] {
			live = append(live, l)
		}
	}
	taken := map[string]bool{}
	found := func(t *jsonx.Object, id string) {
		c.found[addressOf(t)] = id
		taken[id] = true
	}

	// Under the terminal's processes: certain, where ps can say.
	for _, t := range missing {
		var roots []int
		if p := fgPid(t); p != 0 {
			roots = append(roots, p)
		}
		if f, _ := numAt(t, "pid"); int(f) != 0 {
			roots = append(roots, int(f))
		}
		bestID, bestDepth, has := "", 0, false
		for _, l := range live {
			if d, ok := c.depthUnder(l.pid, roots); ok && (!has || d < bestDepth) {
				bestID, bestDepth, has = l.session.ID, d, true
			}
		}
		if has && !taken[bestID] {
			found(t, bestID)
		}
	}

	// A Claude under the terminal that wrote no session file.
	owned := map[string]bool{}
	for id := range direct {
		owned[id] = true
	}
	for _, l := range liveFiles {
		owned[l.session.ID] = true
	}
	for _, t := range missing {
		if _, ok := c.found[addressOf(t)]; ok {
			continue
		}
		cwd := cwdOf(t)
		for _, u := range c.claudesUnder(t) {
			if named := ClaudeArg(u.command, "--session-id"); named != "" && !taken[named] {
				found(t, named)
				break
			}
			if cwd == "" || u.start == 0 {
				continue
			}
			var recent []claudeTranscript
			for _, f := range c.claudeTranscriptsSince(cwd, u.start-2_000) {
				if !taken[f.id] && !owned[f.id] {
					recent = append(recent, f)
				}
			}
			resumed := ClaudeArg(u.command, "--resume")
			peerInCwd := false
			cwdKey := herdrtranscript.SamePath(cwd)
			for _, o := range liveTerminals {
				oAddr := addressOf(o)
				if oAddr == addressOf(t) || herdrtranscript.SamePath(cwdOf(o)) != cwdKey {
					continue
				}
				par, _ := strAt(o, "parent")
				if par == addressOf(t) || (c.agentOf(o) == "claude" && c.claudeSession(pidOrFg(o)) == nil && c.found[oAddr] == "") {
					peerInCwd = true
					break
				}
			}
			pick := ""
			for _, f := range recent {
				if f.id == resumed {
					pick = f.id
					break
				}
			}
			if pick == "" && len(recent) == 1 && !peerInCwd {
				pick = recent[0].id
			}
			if pick != "" {
				found(t, pick)
				break
			}
		}
	}

	// By folder: a guess, so only where it can't be anyone else's.
	type freeOne struct{ id, cwd string }
	var free []freeOne
	for _, l := range live {
		if !taken[l.session.ID] && l.session.Cwd != "" {
			free = append(free, freeOne{l.session.ID, herdrtranscript.SamePath(l.session.Cwd)})
		}
	}
	var fitOrder []string
	fits := map[string][]freeOne{}
	for _, t := range missing {
		a := addressOf(t)
		if _, ok := c.found[a]; ok {
			continue
		}
		folder := herdrtranscript.SamePath(cwdOf(t))
		var list []freeOne
		for _, s := range free {
			if s.cwd == folder {
				list = append(list, s)
			}
		}
		if _, ok := fits[a]; !ok {
			fitOrder = append(fitOrder, a)
		}
		fits[a] = list
	}
	for _, address := range fitOrder {
		list := fits[address]
		if len(list) != 1 {
			continue
		}
		id := list[0].id
		shared := false
		for _, other := range fitOrder {
			if other == address {
				continue
			}
			for _, s := range fits[other] {
				if s.id == id {
					shared = true
				}
			}
		}
		if shared {
			continue
		}
		c.found[address] = id
		taken[id] = true
	}

	for _, t := range missing {
		address := addressOf(t)
		fg := fgPid(t)
		id, ok := c.found[address]
		if !ok {
			// Kept on the terminal too, so an Alma restarted while the same
			// Claude runs knows it.
			last, has := c.lastFound[address]
			if !has {
				last, has = labelledClaudeOf(t)
			}
			if has && fg != 0 && last.fg == fg && !taken[last.id] {
				found(t, last.id)
				id = last.id
			}
		}
		if id == "" {
			continue
		}
		c.lastFound[address] = claudeLast{fg: fg, id: id}
		value := "claude:id:" + id
		if fg == 0 {
			continue
		}
		if l, _ := labelOf(t, SessionLabel); l == value {
			if f, _ := labelOf(t, ClaudeFgLabel); f == strconv.Itoa(fg) {
				continue
			}
		}
		labels := jsonx.NewRecord(2)
		labels.Set(SessionLabel, value)
		labels.Set(ClaudeFgLabel, strconv.Itoa(fg))
		merged := jsonx.NewObject()
		if old := objOf(t.Val("labels")); old != nil {
			for _, k := range old.Keys() {
				merged.Set(k, old.Val(k))
			}
		}
		merged.Set(SessionLabel, value)
		merged.Set(ClaudeFgLabel, strconv.Itoa(fg))
		t.Set("labels", merged)
		if c.Deps.Label != nil {
			c.Deps.Label(address, labels)
		}
	}
}

// FollowWritten is followWritten: for a Claude whose session has no
// transcript while it writes another, where exactly one transcript in its
// folder has been written since that Claude started, and no other live
// Claude or terminal has it, that is the session it went on in.
func (c *CoreClaude) FollowWritten(terminals []*jsonx.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.followWritten(terminals)
}

func (c *CoreClaude) followWritten(terminals []*jsonx.Object) {
	now := c.now()
	var claudes []*jsonx.Object
	for _, t := range terminals {
		if liveLocal(t) && c.agentOf(t) == "claude" {
			claudes = append(claudes, t)
		}
	}
	named := map[string]string{}
	for _, t := range claudes {
		if id := c.namedSession(t); id != "" {
			named[addressOf(t)] = id
		}
	}
	for a := range c.written {
		if _, ok := named[a]; !ok {
			delete(c.written, a)
		}
	}
	for id, h := range c.hasTr {
		if !h.has && h.at < now-5_000 {
			delete(c.hasTr, id)
		}
	}
	var unwritten []*jsonx.Object
	isUnwritten := map[string]bool{}
	for _, t := range claudes {
		id := named[addressOf(t)]
		if id != "" && !c.hasClaudeTranscript(id, cwdOf(t), now) {
			unwritten = append(unwritten, t)
			isUnwritten[addressOf(t)] = true
		}
	}
	for a := range c.written {
		if !isUnwritten[a] {
			delete(c.written, a)
		}
	}
	if len(unwritten) == 0 {
		return
	}
	c.refreshProcesses(false)
	if len(c.procs.By) == 0 {
		return
	}
	held := map[string]bool{}
	for _, id := range named {
		held[id] = true
	}
	for _, l := range c.liveClaudes() {
		held[l.session.ID] = true
	}
	for _, t := range unwritten {
		address := addressOf(t)
		id := named[address]
		cwd := cwdOf(t)
		start, has := 0.0, false
		for _, u := range c.claudesUnder(t) {
			if u.start != 0 && (!has || u.start > start) {
				start, has = u.start, true
			}
		}
		if cwd == "" || !has {
			continue
		}
		// Not one it left: after a /clear the session file names the new
		// session, written after the talk before it.
		from := start
		if at, ok := c.claudeSessionWrittenAt(pidOrFg(t)); ok {
			from = math.Max(start, at)
		} else {
			from = math.Max(start, 0)
		}
		hasPeerInCwd := false
		cwdKey := herdrtranscript.SamePath(cwd)
		for _, o := range terminals {
			oAddr := addressOf(o)
			if oAddr == address || MachineOf(oAddr) != "" {
				continue
			}
			if herdrtranscript.SamePath(cwdOf(o)) != cwdKey {
				continue
			}
			isLive := isLiveTerminal(o)
			if par, _ := strAt(o, "parent"); par == address {
				created, hasCreated := numAt(o, "created_ms")
				if isLive || !hasCreated || created == 0 || created >= from-2_000 {
					hasPeerInCwd = true
					break
				}
			}
			if isLive && c.agentOf(o) == "claude" && named[oAddr] == "" {
				hasPeerInCwd = true
				break
			}
		}
		if hasPeerInCwd {
			delete(c.written, address)
			continue
		}
		var since []claudeTranscript
		for _, f := range c.claudeTranscriptsSince(cwd, from-2_000) {
			if f.id == id || held[f.id] {
				continue
			}
			other := false
			for a, w := range c.written {
				if a != address && w.id == f.id {
					other = true
				}
			}
			if !other {
				since = append(since, f)
			}
		}
		if len(since) == 1 {
			c.written[address] = claudeWent{from: id, id: since[0].id}
		} else {
			delete(c.written, address)
		}
	}
}

// namedSession is the session a Claude terminal names: its session file's
// (or the parked job's), else the one found for it.
func (c *CoreClaude) namedSession(t *jsonx.Object) string {
	if file := c.claudeSession(pidOrFg(t)); file != nil {
		return c.claudeShown(addressOf(t), file)
	}
	return c.found[addressOf(t)]
}

// claudeSessionWrittenAt is when a Claude last wrote its session file, as
// read; false where it has none.
func (c *CoreClaude) claudeSessionWrittenAt(pid int) (float64, bool) {
	if pid == 0 {
		return 0, false
	}
	for _, dir := range c.claudeDirs() {
		if e, ok := c.files[filepath.Join(dir, "sessions", strconv.Itoa(pid)+".json")]; ok && e.session != nil {
			return e.mtime, true
		}
	}
	return 0, false
}

func (c *CoreClaude) hasClaudeTranscript(id, cwd string, now float64) bool {
	if h, ok := c.hasTr[id]; ok && (h.has || h.at > now-5_000) {
		return h.has
	}
	has := herdrtranscript.FindClaudeTranscript(id, cwd, c.Deps.Home, c.claudeDirs(), c.Deps.EnvDir) != ""
	c.hasTr[id] = claudeHas{at: now, has: has}
	if len(c.hasTr) > 8192 {
		c.hasTr = map[string]claudeHas{}
	}
	return has
}

// ClaudeSessionOf is sessionOf's answer for a Claude on this machine: the
// session its session file names (or the job it shows), else the one found
// for it, or the one it went on in; nil for none.
func (c *CoreClaude) ClaudeSessionOf(t *jsonx.Object) *jsonx.Object {
	c.mu.Lock()
	defer c.mu.Unlock()
	named := c.namedSession(t)
	id := named
	if went, ok := c.written[addressOf(t)]; ok && went.from == named {
		id = went.id
	}
	if id == "" {
		return nil
	}
	return agentSession("claude", "id", id)
}

func agentSession(agent, kind, value string) *jsonx.Object {
	o := jsonx.NewRecord(3)
	o.Set("agent", agent)
	o.Set("kind", kind)
	o.Set("value", value)
	return o
}

// LabelledSession is sessionOf's answer from the session label Alma put on a
// terminal; nil when it has none for agent. An omp (oh-my-pi) session is a
// pi session file, read as pi's.
func LabelledSession(t *jsonx.Object, agent string) *jsonx.Object {
	label, _ := labelOf(t, SessionLabel)
	name, kind, value, ok := splitSessionLabel(label)
	if !ok || name != agent {
		return nil
	}
	if name == "omp" {
		return agentSession("pi", kind, value)
	}
	return agentSession(name, kind, value)
}

// splitSessionLabel is sessionLabelRe's match, without the regexp (which
// ran, and allocated its submatches, for every terminal each read): agent
// ([a-z-]+), kind (id|path) and the value, a JS `.+`.
func splitSessionLabel(label string) (agent, kind, value string, ok bool) {
	i := strings.IndexByte(label, ':')
	if i <= 0 {
		return "", "", "", false
	}
	for j := 0; j < i; j++ {
		if c := label[j]; (c < 'a' || c > 'z') && c != '-' {
			return "", "", "", false
		}
	}
	rest := label[i+1:]
	switch {
	case strings.HasPrefix(rest, "id:"):
		kind, value = "id", rest[3:]
	case strings.HasPrefix(rest, "path:"):
		kind, value = "path", rest[5:]
	default:
		return "", "", "", false
	}
	if !jsDotPlusMatch(value) {
		return "", "", "", false
	}
	return label[:i], kind, value, true
}

// jsDotPlusMatch is ^jsDotPlus$: one or more characters, none a JS line
// terminator.
func jsDotPlusMatch(s string) bool {
	return s != "" && !strings.ContainsAny(s, "\n\r\u2028\u2029")
}

// labelledClaudeMatch is /^claude:id:(.+)$/'s session id, ok false for no
// match.
func labelledClaudeMatch(label string) (string, bool) {
	if v, ok := strings.CutPrefix(label, "claude:id:"); ok && jsDotPlusMatch(v) {
		return v, true
	}
	return "", false
}
