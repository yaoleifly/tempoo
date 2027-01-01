package herdr

// The readers behind the snapshot's pane extras (index.ts asksPerson,
// piAsksOnScreen, agyBoxOnScreen, piRunsByTranscript, piGoalGoesOn, agyTurnOf): where
// herdr misreads an agent, its transcript or its screen says what it does.
// A transcript is read again only when it changes; a screen is read in the
// background, at most every 2 s, and a change sends the snapshot again.

import (
	"bytes"
	"hash/fnv"
	"io"
	"math"
	"os"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// PaneReaders keeps what each reader last saw. Every hook may be nil.
type PaneReaders struct {
	// Call is HerdrService.call (pane.read).
	Call func(method string, params any, timeout time.Duration) (any, error)
	// Redecorate is hub.redecorate: the snapshot is sent again.
	Redecorate func()
	// RemoteAddress is remoteAddress ("" for this computer's).
	RemoteAddress func(paneID string) string
	// ClaudeDirs is claudeConfigDirsNow: the config folders running Claude
	// Codes use.
	ClaudeDirs func() []string
	// Home is os.homedir() ("" for the user's); Getenv is process.env (nil:
	// os.Getenv).
	Home   string
	Getenv func(string) string
	// Now is Date.now (nil: the clock); Spawn runs a screen read (nil: a
	// goroutine); After is setTimeout (nil: time.AfterFunc).
	Now   func() float64
	Spawn func(func())
	After func(ms float64, f func())
	// TranscriptPath resolves a pane's transcript file path (optional; used by PaneHealth).
	TranscriptPath func(paneID string) (string, bool)
	// EnableHealth turns on abnormal-state detection (usage limit & disconnected agent).
	EnableHealth bool
	// OnCodexNewSession is called when a Codex pane's screen shows a fresh
	// `/new` or `/clear` session while still bound to an old session ID.
	OnCodexNewSession func(paneID, sessionID string)

	mu           sync.Mutex
	claudeFiles  map[string]*claudeFileSeen
	claudeTurns  map[string]claudeTurnSeen
	claudePerms  map[string]*claudePermSeen
	piScreens    map[string]*screenSeen
	agyScreens   map[string]*screenSeen
	piTurns      map[string]*transcriptSeen
	agyTurns     map[string]*transcriptSeen
	piGoals      map[string]*piGoalSeen
	piTitleFiles map[string]*piTitleFileSeen
	health       map[string]*paneHealthSeen
	subagents    map[string]*subagentsSeen

	// Ongoing is the runtime's OngoingScan (nil: one of its own).
	Ongoing *herdrtranscript.OngoingScan
}

type subagentsSeen struct {
	agent     string
	session   string
	file      string
	at        float64
	mtime     float64
	size      int64
	pending   []herdrtranscript.PendingSubagent
	checkedAt float64
	active    bool
	again     bool
}

type claudePermSeen struct {
	mtime     float64
	size      int64
	mode      string
	lineStart int64
}

type piTitleFileSeen struct {
	session string
	file    string
	at      float64
	// While the chat sleeps: the title read when it was last looked at, and
	// when that look stops standing (0: not looked at since it went to sleep).
	title string
	until float64
}

type paneHealthSeen struct {
	at            float64
	limit         *UsageLimitInfo
	disc          *DisconnectedInfo
	acctErr       *AccountErrorInfo
	bareShell     bool
	codexLeftSess string
	hasScreen     bool
	screenText    string
	screenAgent   string
	screenSess    string
	sig           string
	trFile        string
	trMtime       float64
	trSize        int64
	trLimit       *UsageLimitInfo
	trAcctErr     *AccountErrorInfo
	// asleep: the screen ends at Alma's sleep notice; asleepInfo is the
	// resume command its agent printed above it (nil for none).
	asleep     bool
	asleepInfo *DisconnectedInfo
}

// piGoalSeen is an omp or pi pane's goal mode as its transcript last said,
// for PiGoalGoesOn.
type piGoalSeen struct {
	session string
	file    string
	at      float64
	mtime   float64
	goal    bool
	again   bool
}

type claudeFileSeen struct {
	file string
	at   float64
}

type claudeTurnSeen struct {
	mtime float64
	asks  bool
}

type screenSeen struct {
	at   float64
	says bool
}

type transcriptSeen struct {
	session string
	file    string
	at      float64
	mtime   float64
	size    int64
	turn    *Turn
	again   bool
}

func (r *PaneReaders) now() float64 {
	if r.Now != nil {
		return r.Now()
	}
	return sleepNowMS()
}

func (r *PaneReaders) home() string {
	if r.Home != "" {
		return r.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

func (r *PaneReaders) getenv(k string) string {
	if r.Getenv != nil {
		return r.Getenv(k)
	}
	return os.Getenv(k)
}

func (r *PaneReaders) remote(id string) bool {
	return r.RemoteAddress != nil && r.RemoteAddress(id) != ""
}

func (r *PaneReaders) redecorate() {
	if r.Redecorate != nil {
		r.Redecorate()
	}
}

func (r *PaneReaders) spawn(f func()) {
	if r.Spawn != nil {
		r.Spawn(f)
	} else {
		go f()
	}
}

func (r *PaneReaders) after(ms float64, f func()) {
	if r.After != nil {
		r.After(ms, f)
	} else {
		time.AfterFunc(time.Duration(ms)*time.Millisecond, f)
	}
}

func (r *PaneReaders) init() {
	if r.claudeFiles == nil {
		r.claudeFiles = map[string]*claudeFileSeen{}
		r.claudeTurns = map[string]claudeTurnSeen{}
		r.claudePerms = map[string]*claudePermSeen{}
		r.piScreens = map[string]*screenSeen{}
		r.agyScreens = map[string]*screenSeen{}
		r.piTurns = map[string]*transcriptSeen{}
		r.agyTurns = map[string]*transcriptSeen{}
	}
	if r.claudePerms == nil {
		r.claudePerms = map[string]*claudePermSeen{}
	}
	if r.piGoals == nil {
		r.piGoals = map[string]*piGoalSeen{}
	}
	if r.piTitleFiles == nil {
		r.piTitleFiles = map[string]*piTitleFileSeen{}
	}
	if r.health == nil {
		r.health = map[string]*paneHealthSeen{}
	}
	if r.subagents == nil {
		r.subagents = map[string]*subagentsSeen{}
	}
	if r.Ongoing == nil {
		r.Ongoing = herdrtranscript.NewOngoingScan(r.now)
	}
}

func agentOf(p *jsonx.Object) string {
	s, _ := p.Val("agent").(string)
	return s
}

// AsksPerson is asksPerson: whether a Claude Code pane waits on an
// AskUserQuestion still unanswered in its transcript. herdr calls such a
// turn done (the question is a tool call, not a permission prompt it
// knows); a pane herdr calls blocked may be asking too.
func (r *PaneReaders) AsksPerson(p *jsonx.Object) bool {
	id, _ := p.Val("pane_id").(string)
	if isCoreID(id) || agentOf(p) != "claude" {
		return false
	}
	s := objOf(p.Val("agent_session"))
	if s == nil || s.Val("kind") != "id" {
		return false
	}
	value, _ := s.Val("value").(string)
	if value == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.init()
	now := r.now()
	known := r.claudeFiles[value]
	if known == nil || (known.file == "" && now-known.at > 30_000) || (known.file != "" && !fileExists(known.file)) {
		cwd, _ := p.Val("foreground_cwd").(string)
		if cwd == "" {
			cwd, _ = p.Val("cwd").(string)
		}
		envDir := r.getenv("CLAUDE_CONFIG_DIR")
		file := herdrtranscript.FindClaudeTranscript(value, cwd, r.home(), nil, envDir)
		if file == "" && r.ClaudeDirs != nil {
			file = herdrtranscript.FindClaudeTranscript(value, cwd, r.home(), r.ClaudeDirs(), envDir)
		}
		known = &claudeFileSeen{file: file, at: now}
		r.claudeFiles[value] = known
	}
	if known.file == "" {
		return false
	}
	st, err := os.Stat(known.file)
	if err != nil {
		return false
	}
	mtime := mtimeMS(st)
	if seen, ok := r.claudeTurns[known.file]; ok && seen.mtime == mtime {
		return seen.asks
	}
	turn := ClaudeTurn(TailLines(known.file, 0))
	asks := turn != nil && turn.Asks
	r.claudeTurns[known.file] = claudeTurnSeen{mtime: mtime, asks: asks}
	return asks
}

// claudeTranscriptFileLocked locates and caches the local Claude Code
// transcript path for pane p. Caller must hold r.mu.
func (r *PaneReaders) claudeTranscriptFileLocked(paneID string, p *jsonx.Object) string {
	if p == nil || agentOf(p) != "claude" || jsonx.Truthy(p.Val("sleeping")) {
		return ""
	}
	s := objOf(p.Val("agent_session"))
	if s == nil || s.Val("kind") != "id" {
		return ""
	}
	value, _ := s.Val("value").(string)
	if value == "" || r.remote(paneID) {
		return ""
	}
	r.init()
	now := r.now()
	known := r.claudeFiles[value]
	if known == nil || (known.file == "" && now-known.at > 30_000) || (known.file != "" && !fileExists(known.file)) {
		cwd, _ := p.Val("foreground_cwd").(string)
		if cwd == "" {
			cwd, _ = p.Val("cwd").(string)
		}
		envDir := r.getenv("CLAUDE_CONFIG_DIR")
		file := herdrtranscript.FindClaudeTranscript(value, cwd, r.home(), nil, envDir)
		if file == "" && r.ClaudeDirs != nil {
			file = herdrtranscript.FindClaudeTranscript(value, cwd, r.home(), r.ClaudeDirs(), envDir)
		}
		known = &claudeFileSeen{file: file, at: now}
		r.claudeFiles[value] = known
	}
	return known.file
}

// ClaudeTranscriptState returns the current local Claude transcript file path
// and byte size for pane p, used to fence pre-restart transcript permissionMode
// lines when Alma switches a pane's permission mode.
func (r *PaneReaders) ClaudeTranscriptState(paneID string, p *jsonx.Object) (string, int64) {
	r.mu.Lock()
	file := r.claudeTranscriptFileLocked(paneID, p)
	r.mu.Unlock()
	if file == "" {
		return "", 0
	}
	st, err := os.Stat(file)
	if err != nil {
		return "", 0
	}
	return file, st.Size()
}

// ClaudePermissionMode observes the newest permissionMode recorded in a local
// live Claude Code pane's transcript (e.g. Shift+Tab into auto mode in the
// terminal). Returns (mappedMode, transcriptFile, lineStartOffset, fileSize).
func (r *PaneReaders) ClaudePermissionMode(paneID string, p *jsonx.Object) (string, string, int64, int64) {
	r.mu.Lock()
	file := r.claudeTranscriptFileLocked(paneID, p)
	if file == "" {
		r.mu.Unlock()
		return "", "", -1, 0
	}
	cached := r.claudePerms[file]
	r.mu.Unlock()

	st, err := os.Stat(file)
	if err != nil {
		return "", "", -1, 0
	}
	mt := mtimeMS(st)
	sz := st.Size()
	if cached != nil && cached.mtime == mt && cached.size == sz {
		return cached.mode, file, cached.lineStart, sz
	}
	mode, lineStart := readClaudeTranscriptPermissionMode(file)
	r.mu.Lock()
	r.init()
	r.claudePerms[file] = &claudePermSeen{mtime: mt, size: sz, mode: mode, lineStart: lineStart}
	r.mu.Unlock()
	return mode, file, lineStart, sz
}

// readClaudeTranscriptPermissionMode scans the tail of a Claude Code transcript
// backward for the newest non-sidechain permission-mode or user record carrying
// a permissionMode field. Returns (mappedMode, lineStartOffsetInFile).
func readClaudeTranscriptPermissionMode(file string) (string, int64) {
	f, err := os.Open(file)
	if err != nil {
		return "", -1
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 {
		return "", -1
	}
	const tailBytes = 256 * 1024
	start := max(int64(0), st.Size()-tailBytes)
	buf := make([]byte, st.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return "", -1
	}
	end := len(buf)
	for end > 0 {
		nl := bytes.LastIndexByte(buf[:end], '\n')
		lineStart := nl + 1
		if start > 0 && nl < 0 {
			break
		}
		line := bytes.TrimSpace(buf[lineStart:end])
		if nl >= 0 {
			end = nl
		} else {
			end = 0
		}
		if len(line) == 0 || !bytes.Contains(line, []byte(`"permissionMode"`)) {
			continue
		}
		v, err := jsonx.Parse(line)
		if err != nil {
			continue
		}
		o, ok := jsonx.AsObject(v)
		if !ok || jsonx.Truthy(o.Val("isSidechain")) {
			continue
		}
		typ, _ := o.Val("type").(string)
		if typ != "permission-mode" && typ != "user" {
			continue
		}
		if pm, ok := o.Val("permissionMode").(string); ok && pm != "" {
			return ClaudePermissionModeFromRaw(pm), start + int64(lineStart)
		}
	}
	return "", -1
}

// paneReadText is the text of a pane.read answer, ok false where reading it
// would throw in Node.
func paneReadText(res any) (string, bool) {
	if res == nil {
		return "", false
	}
	o := objOf(res)
	if o == nil {
		return "", true
	}
	read := objOf(o.Val("read"))
	if read == nil {
		return "", true
	}
	switch t := read.Val("text").(type) {
	case nil:
		return "", true
	case string:
		return t, true
	}
	return "", false
}

// onScreen is the body of piAsksOnScreen and agyBoxOnScreen: what the
// pane's screen last said (says), read again when 2 s old.
func (r *PaneReaders) onScreen(screens func() map[string]*screenSeen, id string, says func(string) bool) bool {
	r.mu.Lock()
	r.init()
	m := screens()
	now := r.now()
	seen := m[id]
	last := seen != nil && seen.says
	start := seen == nil || seen.at <= now-2_000
	if start {
		m[id] = &screenSeen{at: now, says: last}
	}
	r.mu.Unlock()
	if start && r.Call != nil {
		r.spawn(func() {
			res, err := r.Call("pane.read", obj("pane_id", id, "source", "visible", "format", "text"), 3*time.Second)
			if err != nil {
				return
			}
			text, ok := paneReadText(res)
			if !ok {
				return
			}
			now := says(text)
			r.mu.Lock()
			e := screens()[id]
			if e == nil {
				r.mu.Unlock()
				return
			}
			changed := e.says != now
			e.says = now
			r.mu.Unlock()
			// herdr sends nothing new while the agent waits, so look again until it stops.
			r.after(2_000, r.redecorate)
			if changed {
				r.redecorate()
			}
		})
	}
	return last
}

// PiAsksOnScreen is piAsksOnScreen: whether a pi herdr reports working
// shows its approval list on screen.
func (r *PaneReaders) PiAsksOnScreen(id string, p *jsonx.Object) bool {
	if isCoreID(id) || !herdrtranscript.IsPiAgent(agentOf(p)) || p.Val("agent_status") != "working" {
		r.mu.Lock()
		delete(r.piScreens, id)
		r.mu.Unlock()
		return false
	}
	return r.onScreen(func() map[string]*screenSeen { return r.piScreens }, id, WaitsOnPerson)
}

// AgyBoxOnScreen is agyBoxOnScreen: whether an agy herdr calls blocked
// shows its input box at the bottom of its screen, so no approval or
// question is up (herdr reads a finished answer ending in "1. … 2. …" as a
// choice).
func (r *PaneReaders) AgyBoxOnScreen(id string, p *jsonx.Object) bool {
	if isCoreID(id) || agentOf(p) != "agy" || p.Val("agent_status") != "blocked" {
		r.mu.Lock()
		delete(r.agyScreens, id)
		r.mu.Unlock()
		return false
	}
	return r.onScreen(func() map[string]*screenSeen { return r.agyScreens }, id, InputBoxShows)
}

// transcriptOf is the entry of a pane's transcript, found again when the
// session changes or, while missing, every retryMS; the turn is read again
// when the file changes. ok false when there is no file.
func (r *PaneReaders) transcriptOf(m map[string]*transcriptSeen, id, session string, retryMS float64, now float64, find func() string, read func([]string) *Turn) (*transcriptSeen, bool) {
	e := m[id]
	if e == nil || e.session != session || (e.file == "" && now-e.at > retryMS) {
		e = &transcriptSeen{session: session, file: find(), at: now, size: -1}
		m[id] = e
	}
	if e.file == "" {
		return e, false
	}
	st, err := os.Stat(e.file)
	if err != nil {
		e.file = ""
		return e, false
	}
	if mt := mtimeMS(st); mt != e.mtime || st.Size() != e.size {
		e.mtime = mt
		e.size = st.Size()
		e.turn = read(TailLines(e.file, 0))
	}
	return e, true
}

// PiRunsByTranscript is piRunsByTranscript: whether a pi or omp pane herdr
// calls idle or done is in the middle of a turn by its transcript. While
// it is, the snapshot is looked at again every few seconds, so the end
// shows.
func (r *PaneReaders) PiRunsByTranscript(id string, p *jsonx.Object) bool {
	s := objOf(p.Val("agent_session"))
	var value, kind string
	if s != nil {
		value, _ = s.Val("value").(string)
		kind, _ = s.Val("kind").(string)
	}
	status, _ := p.Val("agent_status").(string)
	if isCoreID(id) || r.remote(id) || !herdrtranscript.IsPiAgent(agentOf(p)) || value == "" || kind == "" || (status != "" && status != "idle" && status != "done") {
		r.mu.Lock()
		delete(r.piTurns, id)
		r.mu.Unlock()
		return false
	}
	r.mu.Lock()
	r.init()
	now := r.now()
	e, ok := r.transcriptOf(r.piTurns, id, value, 30_000, now, func() string {
		return herdrtranscript.FindPiTranscript(kind, value, r.home())
	}, PiTurn)
	if !ok {
		r.mu.Unlock()
		return false
	}
	runs := PiTurnRuns(e.turn, e.mtime, now)
	again := runs && !e.again
	if again {
		e.again = true
	}
	r.mu.Unlock()
	if again {
		r.after(3_000, func() {
			r.mu.Lock()
			e.again = false
			r.mu.Unlock()
			r.redecorate()
		})
	}
	return runs
}

// PiGoalGoesOn is piGoalGoesOn: whether an omp or pi pane herdr calls idle
// or done is only between two rounds of a goal that goes on
// (herdrtranscript.PiGoalBetweenRounds): omp starts the next round by
// itself, so the chat stays at work, and no "Finished" goes out for each
// round (X: @Orz_C). While it is, the snapshot is looked at again once the
// gap is over, so a goal omp stopped going on with shows done then.
func (r *PaneReaders) PiGoalGoesOn(id string, p *jsonx.Object) bool {
	s := objOf(p.Val("agent_session"))
	var value, kind string
	if s != nil {
		value, _ = s.Val("value").(string)
		kind, _ = s.Val("kind").(string)
	}
	status, _ := p.Val("agent_status").(string)
	// A sleeping chat has no omp running to start another round.
	if r.remote(id) || jsonx.Truthy(p.Val("sleeping")) || !herdrtranscript.IsPiAgent(agentOf(p)) || value == "" || kind == "" || (status != "idle" && status != "done") {
		r.mu.Lock()
		delete(r.piGoals, id)
		r.mu.Unlock()
		return false
	}
	r.mu.Lock()
	r.init()
	now := r.now()
	e := r.piGoals[id]
	if e == nil || e.session != value || (e.file == "" && now-e.at > 30_000) {
		e = &piGoalSeen{session: value, file: herdrtranscript.FindPiTranscript(kind, value, r.home()), at: now}
		r.piGoals[id] = e
	}
	if e.file == "" {
		r.mu.Unlock()
		return false
	}
	st, err := os.Stat(e.file)
	if err != nil {
		e.file = ""
		r.mu.Unlock()
		return false
	}
	if mt := mtimeMS(st); mt != e.mtime {
		e.mtime = mt
		e.goal = r.Ongoing.Of(herdrtranscript.Pi, e.file, value, now) == herdrtranscript.OngoingGoalWork
	}
	on := herdrtranscript.PiGoalBetweenRounds(e.goal, e.mtime, now)
	again := on && !e.again
	if again {
		e.again = true
	}
	wait := math.Max(1_000, e.mtime+herdrtranscript.PiGoalGapMs-now+250)
	r.mu.Unlock()
	if again {
		r.after(wait, func() {
			r.mu.Lock()
			e.again = false
			r.mu.Unlock()
			r.redecorate()
		})
	}
	return on
}

// AgyTurnOf is agyTurnOf: what an agy pane on this computer's transcript
// says, a question of its own it waits on, or work on its next step that
// no screen asks anything in. session nil for none.
func (r *PaneReaders) AgyTurnOf(id string, p *jsonx.Object, session any) AgyTurnState {
	sess, _ := session.(string)
	if agentOf(p) != "agy" || sess == "" || r.remote(id) {
		r.mu.Lock()
		delete(r.agyTurns, id)
		r.mu.Unlock()
		return AgyTurnState{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.init()
	now := r.now()
	// A conversation's transcript appears with its first step.
	e, ok := r.transcriptOf(r.agyTurns, id, sess, 5_000, now, func() string {
		return herdrtranscript.FindAgyTranscript(sess, herdrtranscript.AgyDataDirs(r.home(), r.getenv))
	}, AgyTurn)
	if !ok {
		return AgyTurnState{}
	}
	return AgyTurnState{
		Asks:    e.turn != nil && e.turn.Asks,
		Busy:    TranscriptBusy(e.turn, e.mtime, now),
		Pending: e.turn != nil && e.turn.ToolPending && now-e.mtime < 10*60_000,
	}
}

// SubagentsRunning reports whether an idle/done local agent pane still has
// active background subagents or teammates working in its session transcript.
// Parent transcript reads are cached by (mtime, size), side-file liveness
// checks are throttled to at most once every 2 s, and while active a 3 s
// redecorate timer ensures the pane cleanly settles as soon as its subagents
// finish.
func (r *PaneReaders) SubagentsRunning(id string, p *jsonx.Object, session any) bool {
	agent := agentOf(p)
	if r.remote(id) || jsonx.Truthy(p.Val("sleeping")) {
		r.mu.Lock()
		delete(r.subagents, id)
		r.mu.Unlock()
		return false
	}
	switch agent {
	case "claude", "codex", "pi", "omp", "agy":
	default:
		r.mu.Lock()
		delete(r.subagents, id)
		r.mu.Unlock()
		return false
	}
	sess, _ := session.(string)
	if sess == "" {
		r.mu.Lock()
		delete(r.subagents, id)
		r.mu.Unlock()
		return false
	}
	kind := ""
	if s := objOf(p.Val("agent_session")); s != nil {
		kind, _ = s.Val("kind").(string)
	}
	if herdrtranscript.IsPiAgent(agent) && kind == "" {
		r.mu.Lock()
		delete(r.subagents, id)
		r.mu.Unlock()
		return false
	}

	r.mu.Lock()
	r.init()
	now := r.now()
	e := r.subagents[id]
	findFile := func() string {
		switch agent {
		case "claude":
			if known := r.claudeFiles[sess]; known != nil && (known.file != "" && fileExists(known.file) || (known.file == "" && now-known.at <= 30_000)) {
				return known.file
			}
			cwd, _ := p.Val("foreground_cwd").(string)
			if cwd == "" {
				cwd, _ = p.Val("cwd").(string)
			}
			envDir := r.getenv("CLAUDE_CONFIG_DIR")
			file := herdrtranscript.FindClaudeTranscript(sess, cwd, r.home(), nil, envDir)
			if file == "" && r.ClaudeDirs != nil {
				file = herdrtranscript.FindClaudeTranscript(sess, cwd, r.home(), r.ClaudeDirs(), envDir)
			}
			r.claudeFiles[sess] = &claudeFileSeen{file: file, at: now}
			return file
		case "codex":
			osHome, _ := os.UserHomeDir()
			homes := herdrtranscript.CodexHomes(r.home(), osHome, r.getenv("CODEX_HOME"), herdrtranscript.SeenCodexHomes())
			return herdrtranscript.FindCodexTranscript(sess, homes)
		case "pi", "omp":
			return herdrtranscript.FindPiTranscript(kind, sess, r.home())
		case "agy":
			if at := r.agyTurns[id]; at != nil && at.session == sess && at.file != "" && fileExists(at.file) {
				return at.file
			}
			return herdrtranscript.FindAgyTranscript(sess, herdrtranscript.AgyDataDirs(r.home(), r.getenv))
		}
		return ""
	}
	retryMS := 30_000.0
	if agent == "agy" {
		retryMS = 5_000.0
	}
	if e == nil || e.agent != agent || e.session != sess || (e.file == "" && now-e.at > retryMS) {
		e = &subagentsSeen{agent: agent, session: sess, file: findFile(), at: now, size: -1}
		r.subagents[id] = e
	}
	if e.file == "" {
		r.mu.Unlock()
		return false
	}
	st, err := os.Stat(e.file)
	if err != nil {
		e.file = ""
		e.pending = nil
		e.active = false
		r.mu.Unlock()
		return false
	}
	mt := mtimeMS(st)
	sz := st.Size()
	fileChanged := mt != e.mtime || sz != e.size
	if fileChanged {
		e.mtime = mt
		e.size = sz
		e.pending = herdrtranscript.ParsePendingSubagents(agent, TailLines(e.file, 0), mt)
	}
	if len(e.pending) == 0 {
		e.active = false
		r.mu.Unlock()
		return false
	}
	if fileChanged || now-e.checkedAt >= 2_000 {
		e.checkedAt = now
		e.active = herdrtranscript.HasLivePendingSubagents(agent, e.file, e.pending, now, herdrtranscript.SubagentCheckOpts{
			AgyDirs: func() []string { return herdrtranscript.AgyDataDirs(r.home(), r.getenv) },
			CodexHomes: func() []string {
				osHome, _ := os.UserHomeDir()
				return herdrtranscript.CodexHomes(r.home(), osHome, r.getenv("CODEX_HOME"), herdrtranscript.SeenCodexHomes())
			},
			IsSubagentTranscriptDone: func(subAgent, subFile string) bool {
				switch subAgent {
				case herdrtranscript.Agy:
					t := AgyTurn(TailLines(subFile, 0))
					return t != nil && t.State == "done"
				case herdrtranscript.Codex:
					t := CodexTurn(TailLines(subFile, 0))
					return t != nil && t.State == "done"
				}
				return false
			},
		})
	}
	active := e.active
	again := active && !e.again
	if again {
		e.again = true
	}
	r.mu.Unlock()
	if again {
		r.after(3_000, func() {
			r.mu.Lock()
			e.again = false
			r.mu.Unlock()
			r.redecorate()
		})
	}
	return active
}

// sleepingTitleMS is how long a sleeping chat's title stands before its file
// is looked at again; each chat's a little longer by its id (spreadOf), so
// they don't all fall due on one read.
const sleepingTitleMS = 30_000

// spreadOf is a whole number of ms under within, the same for the same id.
func spreadOf(id string, within uint32) float64 {
	h := fnv.New32a()
	h.Write([]byte(id))
	return float64(h.Sum32() % within)
}

// SessionTitle is sessionTitle: the session's own title from its agent's
// metadata on disk — agy's conversation_summaries.db / metadata cache, or
// pi/omp's .jsonl session title — "" when unknown or remote (X: @Orz_C).
func (r *PaneReaders) SessionTitle(id string, p *jsonx.Object, session any) string {
	agent := agentOf(p)
	if agent != "agy" && agent != "grok" && !herdrtranscript.IsPiAgent(agent) {
		return ""
	}
	if r.remote(id) {
		return ""
	}
	if agent == "agy" {
		sess, _ := session.(string)
		if sess == "" {
			return ""
		}
		return herdrtranscript.AgySessionTitle(sess, herdrtranscript.AgyDataDirs(r.home(), r.getenv))
	}
	if agent == "grok" {
		sess, _ := session.(string)
		if sess == "" {
			return ""
		}
		return herdrtranscript.GrokSessionTitle(sess, herdrtranscript.GrokSessionsDir(herdrtranscript.GrokHome(r.getenv("GROK_HOME"), r.home())))
	}
	if !herdrtranscript.IsPiAgent(agent) {
		return ""
	}
	s := objOf(p.Val("agent_session"))
	var value, kind string
	if s != nil {
		value, _ = s.Val("value").(string)
		kind, _ = s.Val("kind").(string)
	}
	if value == "" || kind == "" {
		return ""
	}
	r.mu.Lock()
	r.init()
	now := r.now()
	e := r.piTitleFiles[id]
	// No pi runs in a sleeping chat, so nothing writes its file: it is read
	// once as the chat goes to sleep and then now and then. Most chats of a
	// long list sleep, and each cost a stat every two seconds.
	sleeping := p.Val("sleeping") == true
	if e != nil && e.session == value {
		if !sleeping {
			e.until = 0
		} else if now < e.until && e.until-now <= 2*sleepingTitleMS {
			title := e.title
			r.mu.Unlock()
			return title
		}
	}
	if e == nil || e.session != value || (e.file == "" && now-e.at > 2_000) {
		e = &piTitleFileSeen{session: value, file: herdrtranscript.FindPiTranscript(kind, value, r.home()), at: now}
		r.piTitleFiles[id] = e
	}
	file := e.file
	r.mu.Unlock()
	title := ""
	if file != "" {
		title = herdrtranscript.PiSessionTitle(file)
	}
	if sleeping {
		r.mu.Lock()
		if r.piTitleFiles[id] == e {
			e.title, e.until = title, now+sleepingTitleMS+spreadOf(id, sleepingTitleMS/2)
		}
		r.mu.Unlock()
	}
	if file == "" {
		return ""
	}
	if title == "" {
		if _, err := os.Stat(file); err != nil {
			r.mu.Lock()
			if cur := r.piTitleFiles[id]; cur != nil && cur.file == file {
				cur.file = ""
			}
			r.mu.Unlock()
		}
	}
	return title
}

// ClearPaneHealth drops cached usage-limit / disconnected state for paneID
// (e.g. right before resuming a disconnected agent).
func (r *PaneReaders) ClearPaneHealth(paneID string) {
	if r == nil || paneID == "" {
		return
	}
	r.mu.Lock()
	delete(r.health, paneID)
	r.mu.Unlock()
}

// ClearHealth drops any cached usage-limit or disconnected state for pane id.
func (r *PaneReaders) ClearHealth(id string) {
	if r == nil || id == "" {
		return
	}
	r.mu.Lock()
	delete(r.health, id)
	r.mu.Unlock()
}

// PaneHealth detects abnormal states on a non-working pane:
//  1. Usage limit reached (from transcript error/synthetic record or terminal screen tail)
//  2. Disconnected/exited agent (terminal screen ends in a shell prompt with a reconnect command)
//
// Reads are cached by transcript mtime/size and screen-throttled to at most once every 4s.
func (r *PaneReaders) PaneHealth(id string, p *jsonx.Object) (*UsageLimitInfo, *DisconnectedInfo) {
	if r == nil || !r.EnableHealth || p == nil || id == "" {
		return nil, nil
	}
	status, _ := p.Val("agent_status").(string)
	sleeping := p.Val("sleeping") == true
	if status == "working" || sleeping {
		r.mu.Lock()
		if h := r.health[id]; h != nil && (h.limit != nil || h.disc != nil || h.acctErr != nil || h.trAcctErr != nil || h.bareShell || h.hasScreen) {
			h.limit, h.disc, h.acctErr, h.trLimit, h.trAcctErr, h.bareShell = nil, nil, nil, nil, nil, false
			h.hasScreen, h.screenText, h.screenAgent, h.screenSess = false, "", "", ""
			h.asleep, h.asleepInfo = false, nil
		}
		r.mu.Unlock()
		return nil, nil
	}

	agent := agentOf(p)
	sessVal, _ := routeField(p, "agent_session", "value").(string)
	title, _ := p.Val("terminal_title_stripped").(string)
	sig := agent + "|" + status + "|" + sessVal + "|" + title
	now := r.now()
	nowTime := time.UnixMilli(int64(now))

	// 1. Transcript check (fast, mtime+size cached, zero IPC).
	var trLimit *UsageLimitInfo
	if (agent == "claude" || agent == "codex" || agent == "pi" || agent == "omp") && r.TranscriptPath != nil && !r.remote(id) {
		if file, ok := r.TranscriptPath(id); ok && file != "" {
			if fi, err := os.Stat(file); err == nil {
				mt := mtimeOf(fi)
				sz := fi.Size()
				r.mu.Lock()
				r.init()
				h := r.health[id]
				if h == nil {
					h = &paneHealthSeen{}
					r.health[id] = h
				}
				cached := h.trFile == file && h.trMtime == mt && h.trSize == sz
				if cached {
					trLimit = h.trLimit
				}
				r.mu.Unlock()
				if !cached {
					tailLines := TailLines(file, 64*1024)
					found := TranscriptUsageLimit(agent, tailLines, nowTime)
					var foundAcct *AccountErrorInfo
					if found == nil {
						foundAcct = TranscriptAccountError(agent, tailLines)
					}
					r.mu.Lock()
					h := r.health[id]
					if h == nil {
						h = &paneHealthSeen{}
						r.health[id] = h
					}
					h.trFile, h.trMtime, h.trSize, h.trLimit, h.trAcctErr = file, mt, sz, found, foundAcct
					trLimit = found
					r.mu.Unlock()
				}
			}
		}
	}

	// 2. Screen check (async, throttled to every 4s or when pane signature changes).
	r.mu.Lock()
	r.init()
	h := r.health[id]
	if h == nil {
		h = &paneHealthSeen{}
		r.health[id] = h
	}
	screenLimit, screenDisc := h.limit, h.disc
	shouldRead := r.Call != nil && (h.sig != sig || now-h.at >= 4_000)
	if shouldRead {
		h.at = now
		h.sig = sig
	}
	r.mu.Unlock()

	if shouldRead {
		r.spawn(func() {
			res, err := r.Call("pane.read", obj("pane_id", id, "source", "visible", "format", "text"), 3*time.Second)
			if err != nil {
				return
			}
			text, ok := paneReadText(res)
			if !ok {
				return
			}
			r.mu.Lock()
			prev := r.health[id]
			unchanged := prev != nil && prev.hasScreen && prev.screenText == text && prev.screenAgent == agent && prev.screenSess == sessVal
			r.mu.Unlock()
			if unchanged {
				return
			}
			nowT := time.UnixMilli(int64(r.now()))
			disc := ParseScreenDisconnected(text)
			// A chat Alma put to sleep: the resume command above the
			// notice is its agent quitting, not a disconnect.
			asleep := ScreenShowsAsleep(text)
			var asleepInfo *DisconnectedInfo
			if asleep {
				asleepInfo, disc = disc, nil
			}
			var lim *UsageLimitInfo
			var acctErr *AccountErrorInfo
			if disc == nil && agent != "" {
				lim = ParseScreenUsageLimit(text, nowT)
				if lim == nil {
					acctErr = ParseScreenAccountError(text)
				}
			}
			bareShell := disc == nil && lim == nil && acctErr == nil && IsBareShellScreen(text)
			codexNew := agent == "codex" && sessVal != "" && disc == nil && CodexScreenShowsNewSession(text)
			r.mu.Lock()
			cur := r.health[id]
			if cur == nil {
				cur = &paneHealthSeen{}
				r.health[id] = cur
			}
			changed := !cur.limit.Equal(lim) || !cur.disc.Equal(disc) || !cur.acctErr.Equal(acctErr) || cur.bareShell != bareShell || cur.asleep != asleep || !cur.asleepInfo.Equal(asleepInfo)
			cur.limit, cur.disc, cur.acctErr, cur.bareShell = lim, disc, acctErr, bareShell
			cur.asleep, cur.asleepInfo = asleep, asleepInfo
			cur.hasScreen, cur.screenText, cur.screenAgent, cur.screenSess = true, text, agent, sessVal
			notifyCodexNew := false
			if codexNew {
				if cur.codexLeftSess != sessVal {
					cur.codexLeftSess = sessVal
					notifyCodexNew = true
				}
			} else {
				cur.codexLeftSess = ""
			}
			r.mu.Unlock()
			if notifyCodexNew && r.OnCodexNewSession != nil {
				r.OnCodexNewSession(id, sessVal)
			}
			if changed {
				r.redecorate()
			}
		})
	}

	if screenDisc != nil {
		return nil, screenDisc
	}
	if trLimit != nil {
		return trLimit, nil
	}
	return screenLimit, nil
}

// PaneAccountError returns the cached account/authentication error (logged out,
// banned/suspended, or billing balance exhausted) detected by PaneHealth for
// pane id, or nil when healthy, working, sleeping, disconnected, or limited.
func (r *PaneReaders) PaneAccountError(id string, p *jsonx.Object) *AccountErrorInfo {
	if r == nil || !r.EnableHealth || p == nil || id == "" {
		return nil
	}
	status, _ := p.Val("agent_status").(string)
	if status == "working" || p.Val("sleeping") == true {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[id]
	if h == nil || h.disc != nil || h.trLimit != nil || h.limit != nil {
		return nil
	}
	if h.trAcctErr != nil {
		return h.trAcctErr
	}
	return h.acctErr
}

// AsleepScreen is what the pane's last screen read says of Alma's sleep
// notice: asleep when the screen ends at it, with the agent and session the
// resume command above it names (nil when none shows). known is false while
// there is no read since the pane last showed as asleep; true, and not
// asleep, where screens are not read at all.
func (r *PaneReaders) AsleepScreen(id string) (info *DisconnectedInfo, asleep, known bool) {
	if r == nil || !r.EnableHealth || r.Call == nil || id == "" {
		return nil, false, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[id]
	if h == nil || !h.hasScreen {
		return nil, false, false
	}
	return h.asleepInfo, h.asleep, true
}

// StaleBlocked reports whether a pane herdr/hc still marks "blocked" is
// actually sitting at a bare shell prompt with no reconnect banner or usage
// limit, so its stale "Needs input" badge should be cleared (Discord: jym).
func (r *PaneReaders) StaleBlocked(id string, p *jsonx.Object) bool {
	if r == nil || !r.EnableHealth || p == nil || id == "" {
		return false
	}
	status, _ := p.Val("agent_status").(string)
	if status != "blocked" || p.Val("sleeping") == true {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.health[id]
	return h != nil && h.bareShell && h.disc == nil && h.limit == nil
}

// PaneTurnTitles is turn-title.ts PaneTurnTitles: each agent pane's turn
// title, for the session it names.
type PaneTurnTitles struct {
	mu       sync.Mutex
	titles   map[string]turnTitle
	sessions map[string]string
}

type turnTitle struct{ session, title string }

func (t *PaneTurnTitles) init() {
	if t.titles == nil {
		t.titles = map[string]turnTitle{}
		t.sessions = map[string]string{}
	}
}

// Seen notes the snapshot's agent panes and forgets the rest; it returns
// the panes to name: those seen for the first time or now in another
// session.
func (t *PaneTurnTitles) Seen(panes []any) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.init()
	var agents []*jsonx.Object
	ids := map[string]bool{}
	for _, pv := range panes {
		p := objOf(pv)
		if p == nil || !jsonx.Truthy(p.Val("agent")) {
			continue
		}
		agents = append(agents, p)
		ids[jsonx.ToString(p.Val("pane_id"))] = true
	}
	for id := range t.sessions {
		if !ids[id] {
			delete(t.sessions, id)
		}
	}
	for id := range t.titles {
		if !ids[id] {
			delete(t.titles, id)
		}
	}
	out := []string{}
	for _, p := range agents {
		id := jsonx.ToString(p.Val("pane_id"))
		session := ""
		if v := routeField(p, "agent_session", "value"); v != nil {
			session = jsonx.ToString(v)
		}
		if had, ok := t.sessions[id]; ok && had == session {
			continue
		}
		t.sessions[id] = session
		out = append(out, id)
	}
	return out
}

// Has is whether a pane is still among the agent panes last seen.
func (t *PaneTurnTitles) Has(paneID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.sessions[paneID]
	return ok
}

// Set keeps title as the pane's, for session; true when that changed what
// it shows.
func (t *PaneTurnTitles) Set(paneID, session, title string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.init()
	if _, ok := t.sessions[paneID]; !ok {
		return false
	}
	if had, ok := t.titles[paneID]; ok && had.session == session && had.title == title {
		return false
	}
	t.titles[paneID] = turnTitle{session, title}
	return true
}

// Get is the pane's title while it is still in the session the title
// names ("" for none; session nil for none).
func (t *PaneTurnTitles) Get(paneID string, session any) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	tt, ok := t.titles[paneID]
	s, _ := session.(string)
	if !ok || s == "" || tt.session != s {
		return ""
	}
	return tt.title
}
