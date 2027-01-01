package acpsession

// acp-session-manager.ts's lifecycle: one agent per (thread, provider), the
// Stop guard and idle clock around each prompt, the turn file the agent's
// commands read, the idle reaper, and cleanup. The ACP connection itself is
// behind Agent, which the ai/acp provider implements.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// AcpIdleTTL: an agent with no prompt in flight this long is killed;
	// the next turn starts a fresh one and replays the bounded history.
	AcpIdleTTL = 10 * time.Minute
	// AcpMaxIdleSessions idle agents are kept warm; older idle ones go first.
	AcpMaxIdleSessions = 4
	// AcpMinIdleForCap: the cap never takes an agent idle this briefly (its
	// first prompt may still be starting — an npx cold start takes 90s).
	AcpMinIdleForCap  = 2 * time.Minute
	acpReapInterval   = time.Minute
	acpSessionKeySepr = ":"
)

// Agent is a running ACP agent.
type Agent interface {
	// Pid of the spawned agent process, 0 when unknown.
	Pid() int
	// SessionCancel sends session/cancel for sessionID.
	SessionCancel(sessionID string)
	// Close disconnects without killing the tree (Dispose does that).
	Close()
}

// SessionConfig is ACPSessionConfig; MCPServers are the session/new
// mcpServers (ConvertMCPServers) and do not decide whether a session is
// reused.
type SessionConfig struct {
	Command             string
	Args                []string
	Cwd                 string
	RequestThreadID     string
	AuthMethodID        string
	APIProviderEnv      map[string]*string
	LinkedProviderID    string
	TargetModelID       string
	PassthroughModelIDs []string
	MCPServers          []any
	// SpawnCwd is where the process starts when that is not Cwd (an SSH
	// project's ssh).
	SpawnCwd string
	// StdinFirst is what the process reads before the protocol: an SSH
	// project's agent's environment.
	StdinFirst string
	// AdditionalDirectories are the project's additional folders, the
	// session's additionalDirectories.
	AdditionalDirectories []string
	// Ephemeral asks Codex not to save the session under ~/.codex/sessions
	// (EphemeralFromSettings). Part of the agent's identity: switched, the
	// thread's next turn opens a new session with the history Alma has.
	Ephemeral bool
	// CompactWindow is the Context Window set on the model, for any agent:
	// past it Alma compacts the session (g_compactguard.go). Not part of
	// the agent's identity (sameAgent).
	CompactWindow int
	// CompactionMark is the thread's latest compaction by Alma (its
	// indicator's id, "" none) when the session started; GetOrCreate sets it.
	// A newer one means the agent still holds the history Alma compacted, so
	// the next turn starts afresh with the compacted thread (Discord:
	// xiaoyumuxi).
	CompactionMark string
}

// AvailableCommand is an ACP slash command the agent advertises.
type AvailableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       any    `json:"input,omitempty"`
}

// baselineRead captures an agent's process tree once asynchronously and lets
// multiple readers (Stop and idle reaping) wait on the same result.
type baselineRead struct {
	done chan struct{}
	tree map[int]bool
}

func (r *baselineRead) wait() map[int]bool {
	if r == nil {
		return nil
	}
	<-r.done
	return r.tree
}

// Session is one live agent.
type Session struct {
	Key, ThreadID, ProviderID string
	Agent                     Agent
	CreatedAt                 time.Time
	Config                    SessionConfig
	AlmaThreadID, TurnFile    string
	Guard                     *TurnGuard
	agy                       *agySubagents // agy's own, set by Observe

	mu                sync.Mutex
	availableCommands []AvailableCommand
	currentModelID    string
	activePrompts     int
	lastActiveAt      time.Time
	baseline          *baselineRead // per-turn baseline for Stop
	sessionBaseline   *baselineRead // initial session baseline preserved across turns for idle-reap bg check
	turnThread        string        // the in-flight Alma turn's thread and message
	turnMessage       string
	// secretsStamp is which injected secrets the agent started with (G340).
	secretsStamp string
	// ctxUsed is the agent's last usage_update.used (g_compactguard.go).
	ctxUsed   int
	ctxUsedOK bool
	// liveCtxUsed is the latest matching main-session usage_update.used (never a child's).
	liveCtxUsed int
}

// LiveContextUsed returns the latest matching main-session usage_update.used.
func (s *Session) LiveContextUsed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveCtxUsed
}

// CurrentModelID is Alma's id of the model the session runs.
func (s *Session) CurrentModelID() string { s.mu.Lock(); defer s.mu.Unlock(); return s.currentModelID }

// AvailableCommands is the agent's last advertised command list.
func (s *Session) AvailableCommands() []AvailableCommand {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AvailableCommand{}, s.availableCommands...)
}

// SpawnRequest is what a new agent is launched with.
type SpawnRequest struct {
	Key     string
	Command string
	Args    []string
	Cwd     string
	Env     map[string]string
	Config  SessionConfig
	// ResumeSessionID is the agent session the reaper parked for this key:
	// the new agent picks it up (session/resume or session/load) rather
	// than starting over.
	ResumeSessionID string
	// ResumeSystem is the system prompt that session had.
	ResumeSystem string
}

// ManagerDeps are the manager's effects; tests fake them.
type ManagerDeps struct {
	Host  Host
	Now   func() time.Time
	Spawn func(SpawnRequest) (Agent, error)
	// Dispose kills the agent's tree (DisposeAgent); immediate on quit.
	Dispose func(s *Session, immediate bool)
	// OnDispose runs after Dispose for every retired session (reap, cleanup,
	// or replacement) so hosts can release per-session references.
	OnDispose func(s *Session)
	// ClaudeExecutableEnv is ClaudeCodeExecutableOverrides (nil = the real one).
	ClaudeExecutableEnv func(command string, args []string, env map[string]*string) map[string]string
	ListProcesses       func() []ProcessInfo
	KillTurnCommands    func(plan TurnCommandPlan) int
	WriteTurnState      func(file string, st TurnState)
	RemoveTurnFile      func(file string)
	TurnDir             string
	APIPort             string
	OwnPid              int
	// TurnContext is the in-flight Alma turn (toolHooksContext): thread and message id.
	TurnContext func(ctx context.Context) (threadID, messageID string)
	CancelGrace time.Duration
	// EndAtReply: the thread's turn is one nobody watches (a personal
	// run), so it ends at the agent's reply (TurnHooks.EndAtReply).
	EndAtReply        func(threadID string) bool
	OnPendingCleanup  func(threadID string) // cancelPendingQuestionsForThread
	Log               func(format string, a ...any)
	DisableAutoReaper bool
	// IdleLimits is how long an idle agent lives and how many idle agents
	// are kept (settings acp.idleTimeoutMinutes / acp.maxIdleSessions);
	// nil or a zero part is AcpIdleTTL / AcpMaxIdleSessions.
	IdleLimits func() (ttl time.Duration, maxIdle int)
	// SecretEnv is the user's secrets to inject into agent shells
	// (secretsService.getEnvSecrets, G340); Redact masks their values in
	// tool output (redactSecretValues). nil: none.
	SecretEnv func() map[string]string
	Redact    func(text string) string
	// CompactionMark is the thread's latest compaction indicator id ("" none),
	// read when a turn takes the thread's agent; ok false (a failed read)
	// keeps the agent. nil: never compacted.
	CompactionMark func(threadID string) (mark string, ok bool)
}

// parkedSession is an agent session the idle reaper ended: the thread's
// next agent resumes it.
type parkedSession struct {
	id                   string
	system               string // the system prompt it had
	threadID, providerID string
	cfg                  SessionConfig
	at                   time.Time
}

// maxParked bounds the reaped sessions remembered.
const maxParked = 256

// sessionIDer is an Agent that knows its ACP session id.
type sessionIDer interface{ AgentSessionID() string }

// systemPrompter is an Agent that knows the system prompt its session had.
type systemPrompter interface{ SessionSystemPrompt() string }

// ephemeralAgent is an Agent that knows its session is not saved.
type ephemeralAgent interface{ SessionEphemeral() bool }

// Manager is ACPSessionManager's lifecycle half.
type Manager struct {
	d ManagerDeps

	mu          sync.Mutex
	sessions    map[string]*Session
	listeners   map[string]map[int]func([]AvailableCommand)
	nextListen  int
	linkedModel map[string]string
	passthrough map[string][]string
	reapStop    chan struct{}
	tracked     *tracking
	parked      map[string]parkedSession
}

// NewManager fills unset deps with the real ones.
func NewManager(d ManagerDeps) *Manager {
	if d.Host.GOOS == "" {
		d.Host = DefaultHost()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = log.Printf
	}
	if d.ListProcesses == nil {
		d.ListProcesses = ListProcessesDetailed
	}
	if d.KillTurnCommands == nil {
		d.KillTurnCommands = func(p TurnCommandPlan) int { return KillTurnCommands(p, KillDeps{}) }
	}
	if d.WriteTurnState == nil {
		d.WriteTurnState = func(f string, st TurnState) { WriteTurnState(f, st) }
	}
	if d.RemoveTurnFile == nil {
		d.RemoveTurnFile = RemoveTurnFile
	}
	if d.TurnDir == "" {
		d.TurnDir = DefaultTurnDir()
	}
	if d.OwnPid == 0 {
		d.OwnPid = os.Getpid()
	}
	if d.Dispose == nil {
		d.Dispose = func(s *Session, immediate bool) {
			DisposeAgent(s.Agent.Pid(), s.Agent.Close, DisposeDeps{Immediate: immediate, KillDeps: KillDeps{Log: func(m string) { d.Log("%s (session %s)", m, s.Key) }}})
		}
	}
	if d.ClaudeExecutableEnv == nil {
		d.ClaudeExecutableEnv = func(c string, a []string, env map[string]*string) map[string]string {
			plain := map[string]string{}
			for k, v := range env {
				if v != nil {
					plain[k] = *v
				}
			}
			return d.Host.ClaudeCodeExecutableOverrides(c, a, ClaudeExecutableOptions{Env: plain})
		}
	}
	return &Manager{d: d, sessions: map[string]*Session{}, listeners: map[string]map[int]func([]AvailableCommand){},
		linkedModel: map[string]string{}, passthrough: map[string][]string{}, parked: map[string]parkedSession{}}
}

// SessionKey is getSessionKey.
func SessionKey(threadID, providerID string) string { return threadID + acpSessionKeySepr + providerID }

func envJSON(m map[string]*string) string {
	if m == nil {
		m = map[string]*string{}
	}
	b, _ := json.Marshal(m) // sorted keys: equal maps compare equal
	return string(b)
}

func (c SessionConfig) sameAgent(o SessionConfig) bool {
	return c.Cwd == o.Cwd && c.Ephemeral == o.Ephemeral && envJSON(c.APIProviderEnv) == envJSON(o.APIProviderEnv) &&
		strings.Join(c.AdditionalDirectories, "\x00") == strings.Join(o.AdditionalDirectories, "\x00")
}

// stoppedPromptWait is how long a turn sent after Stop waits for the stopped
// prompt to end in the agent before a fresh agent takes over.
var stoppedPromptWait = 3 * time.Second

// GetOrCreate is getOrCreateSession: the thread's agent for providerID,
// reused unless its cwd, API-provider env or Ephemeral changed.
func (m *Manager) GetOrCreate(threadID, providerID string, cfg SessionConfig) (*Session, error) {
	key := SessionKey(threadID, providerID)
	m.mu.Lock()
	pre := m.sessions[key]
	m.mu.Unlock()
	secretEnv := m.secretEnv()
	stamp := AcpSecretsStamp(secretEnv)
	if m.d.CompactionMark != nil {
		if mark, ok := m.d.CompactionMark(threadID); ok {
			cfg.CompactionMark = mark
		} else if pre != nil {
			cfg.CompactionMark = pre.Config.CompactionMark
		}
	}
	// Send right after Stop: the agent is most often still ending the stopped
	// prompt. Replacing it at once lost its context, its cache and its
	// background tasks, so it gets a moment first.
	if pre != nil && pre.Guard != nil && pre.secretsStamp == stamp && pre.Config.sameAgent(cfg) {
		pre.Guard.waitCancelled(stoppedPromptWait)
	}
	m.mu.Lock()
	if ex := m.sessions[key]; ex != nil {
		secretsChanged := ex.secretsStamp != stamp
		// Past the window set on the model, an agent with no compact command
		// starts afresh, not resumed (g_compactguard.go).
		overWindow := ex.needsFresh(cfg)
		// Alma compacted the thread since the agent started: the agent's own
		// history is the one that was too long.
		compacted := ex.Config.CompactionMark != cfg.CompactionMark
		stopping := ex.Guard != nil && ex.Guard.cancelledInflight()
		agent, isModel := ex.Agent.(*ModelAgent)
		disconnected := isModel && agent.disconnected()
		if ex.Config.sameAgent(cfg) && !secretsChanged && !overWindow && !compacted && !stopping && !disconnected {
			ex.mu.Lock()
			ex.lastActiveAt = m.d.Now()
			ex.mu.Unlock()
			m.mu.Unlock()
			m.d.Log("[ACP] Reusing existing session for thread %s, provider %s", threadID, providerID)
			return ex, nil
		}
		if overWindow {
			m.d.Log("[ACP] Context passed the window set on the model and the agent has no compact command; starting a fresh session (%s)", key)
		}
		if compacted {
			m.d.Log("[ACP] Alma compacted the thread; starting a fresh session with the compacted history (%s)", key)
		}
		if stopping {
			m.d.Log("[ACP] The stopped prompt is still running in the agent; starting a fresh one (%s)", key)
		}
		if disconnected {
			m.d.Log("[ACP] The agent's connection is closed; starting it again (%s)", key)
		}
		if secretsChanged {
			m.d.Log("[ACP] Injected secrets changed, recreating session (%s)", key)
		}
		if !ex.Config.sameAgent(cfg) {
			m.d.Log("[ACP] CWD, API provider env or temporary mode changed, recreating session (%s)", key)
		}
		m.dropLocked(key, ex)
		m.d.RemoveTurnFile(ex.TurnFile)
		m.mu.Unlock()
		m.disposeSession(ex, false)
	} else {
		m.mu.Unlock()
	}

	// The user's injected secrets first, so Alma's own launch vars win over
	// a same-named one (G340).
	env := map[string]string{}
	for k, v := range secretEnv {
		env[k] = v
	}
	for k, v := range m.d.Host.BuildAcpEnv(cfg.Command, cfg.APIProviderEnv, cfg.Args) {
		env[k] = v
	}
	for k, v := range m.d.ClaudeExecutableEnv(cfg.Command, cfg.Args, cfg.APIProviderEnv) {
		env[k] = v
	}
	alma := cfg.RequestThreadID
	if alma == "" {
		alma = threadID
	}
	turnFile := TurnFilePath(key, m.d.TurnDir)
	m.d.WriteTurnState(turnFile, TurnState{ThreadID: alma})
	for k, v := range ThreadEnv(alma, turnFile, m.d.APIPort) {
		env[k] = v
	}
	resume, resumeSystem := m.unparkFor(key, cfg)
	if resume != "" {
		m.d.Log("[ACP] Resuming reaped session %s for thread %s, provider %s (command %s)", resume, threadID, providerID, cfg.Command)
	} else {
		m.d.Log("[ACP] Creating new session for thread %s, provider %s (command %s)", threadID, providerID, cfg.Command)
	}
	agent, err := m.d.Spawn(SpawnRequest{Key: key, Command: cfg.Command, Args: cfg.Args, Cwd: cfg.Cwd, Env: env, Config: cfg, ResumeSessionID: resume, ResumeSystem: resumeSystem})
	if err != nil {
		m.d.RemoveTurnFile(turnFile)
		return nil, err
	}
	now := m.d.Now()
	s := &Session{Key: key, ThreadID: threadID, ProviderID: providerID, Agent: agent, CreatedAt: now, Config: cfg,
		AlmaThreadID: alma, TurnFile: turnFile, lastActiveAt: now, availableCommands: []AvailableCommand{}, secretsStamp: stamp}
	s.Guard = NewTurnGuard(m.hooks(s), m.d.CancelGrace)

	m.mu.Lock()
	m.sessions[key] = s
	if cfg.LinkedProviderID != "" {
		if cfg.TargetModelID != "" {
			m.linkedModel[cfg.LinkedProviderID] = cfg.TargetModelID
		}
		m.passthrough[cfg.LinkedProviderID] = append([]string{}, cfg.PassthroughModelIDs...)
	}
	m.mu.Unlock()
	m.ensureReaper()
	return s, nil
}

// RecordLinkedProviderModels is recordLinkedProviderModels: a turn's
// session config's linked-provider models, for the Anthropic / Responses
// proxies (GetOrCreate records them for a session it starts; a turn Go
// prepared records them each time, as Node's prepare did).
func (m *Manager) RecordLinkedProviderModels(linkedID, targetModelID string, passthrough []string) {
	if linkedID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if targetModelID != "" {
		m.linkedModel[linkedID] = targetModelID
	}
	m.passthrough[linkedID] = append([]string{}, passthrough...)
}

// Prompt runs one prompt turn under the Stop guard (guardAcpModel).
func (m *Manager) Prompt(ctx context.Context, s *Session, sessionID string, prompt func() (any, error)) (any, error) {
	m.mu.Lock()
	current := s != nil && m.sessions[s.Key] == s
	m.mu.Unlock()
	if !current {
		return nil, context.Canceled
	}
	var tid, mid string
	if m.d.TurnContext != nil {
		tid, mid = m.d.TurnContext(ctx)
	}
	s.mu.Lock()
	s.turnThread, s.turnMessage = tid, mid
	s.mu.Unlock()
	return s.Guard.Prompt(ctx, sessionID, s.Agent.SessionCancel, prompt)
}

func (m *Manager) hooks(s *Session) TurnHooks {
	return TurnHooks{
		OnPromptStart: func() {
			m.mu.Lock()
			if m.sessions[s.Key] != s {
				m.mu.Unlock()
				return
			}
			s.mu.Lock()
			s.activePrompts++
			s.lastActiveAt = m.d.Now()
			tid, mid := s.turnThread, s.turnMessage
			r := &baselineRead{done: make(chan struct{})}
			s.baseline = r
			if s.sessionBaseline == nil {
				s.sessionBaseline = r
			} else {
				select {
				case <-s.sessionBaseline.done:
					if s.sessionBaseline.tree == nil {
						s.sessionBaseline = r
					}
				default:
				}
			}
			s.mu.Unlock()
			m.d.WriteTurnState(s.TurnFile, TurnStateFor(s.AlmaThreadID, tid, mid))
			m.mu.Unlock()
			go func() {
				r.tree = m.readAgentTree(s)
				close(r.done)
			}()
		},
		OnPromptSettled: func() {
			s.mu.Lock()
			s.activePrompts = max(0, s.activePrompts-1)
			s.lastActiveAt = m.d.Now()
			done := s.activePrompts == 0
			if done {
				s.baseline = nil
			}
			s.mu.Unlock()
			if done {
				m.mu.Lock()
				if m.sessions[s.Key] == s {
					m.d.WriteTurnState(s.TurnFile, TurnState{ThreadID: s.AlmaThreadID})
				}
				m.mu.Unlock()
			}
			m.ReapIdle(m.d.Now())
		},
		OnCancel: func() { go m.killTurnCommands(s) },
		OnCancelIgnored: func() {
			m.mu.Lock()
			cur := m.sessions[s.Key] == s
			m.mu.Unlock()
			if !cur {
				return
			}
			m.d.Log("[ACP] Agent kept running after session/cancel — killing it (%s)", s.Key)
			m.dispose(s, false)
		},
		// A personal run nobody watches ends at Claude Code's reply; a chat
		// keeps the follow-ups its background tasks bring (turnguard.go).
		EndAtReply: func() bool {
			return m.d.EndAtReply != nil && IsClaudeCodeAcp(s.Config.Command, s.Config.Args) && m.d.EndAtReply(s.ThreadID)
		},
		Log: func(msg string) { m.d.Log("%s (%s)", msg, s.Key) },
	}
}

func (m *Manager) readAgentTree(s *Session) map[int]bool {
	pid := s.Agent.Pid()
	if pid == 0 {
		return nil
	}
	table := m.d.ListProcesses()
	if len(table) == 0 {
		return nil
	}
	return AgentTree(pid, table)
}

// baselineOf waits for the prompt-start tree read.
func (s *Session) baselineOf() map[int]bool {
	s.mu.Lock()
	r := s.baseline
	s.mu.Unlock()
	return r.wait()
}

// sessionBaselineOf waits for the session's initial agent-tree baseline.
func (s *Session) sessionBaselineOf() map[int]bool {
	s.mu.Lock()
	r := s.sessionBaseline
	s.mu.Unlock()
	return r.wait()
}

func (s *Session) hasSessionBaseline() bool {
	s.mu.Lock()
	r := s.sessionBaseline
	s.mu.Unlock()
	if r == nil {
		return false
	}
	select {
	case <-r.done:
		return r.tree != nil
	default:
		return true
	}
}

// killTurnCommands is Stop's kill of the shells the agent started this turn.
func (m *Manager) killTurnCommands(s *Session) int {
	if m.d.Host.GOOS == "windows" {
		return 0
	}
	base := s.baselineOf()
	pid := s.Agent.Pid()
	if base == nil || pid == 0 {
		return 0
	}
	table := m.d.ListProcesses()
	own := -1
	for _, p := range table {
		if p.Pid == m.d.OwnPid {
			own = p.Pgid
		}
	}
	return m.d.KillTurnCommands(TurnCommands(pid, base, table, own))
}

func (m *Manager) dropLocked(key string, s *Session) {
	if m.sessions[key] == s {
		delete(m.sessions, key)
	}
	delete(m.listeners, key)
	delete(m.parked, key)
}

func agentSessionID(s *Session) string {
	if a, ok := s.Agent.(sessionIDer); ok {
		return a.AgentSessionID()
	}
	return ""
}

func agentSystemPrompt(s *Session) string {
	if a, ok := s.Agent.(systemPrompter); ok {
		return strings.Clone(a.SessionSystemPrompt())
	}
	return ""
}

// park remembers a reaped session's agent session id, and the system prompt
// it had, for its key. One the agent didn't save ended with it.
func (m *Manager) park(s *Session, id, system string, now time.Time) {
	// One past the window with no compact command is not resumed: the next
	// turn starts afresh (g_compactguard.go).
	if id == "" || s.needsFresh(s.Config) {
		return
	}
	if a, ok := s.Agent.(ephemeralAgent); ok && a.SessionEphemeral() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.Key] != nil {
		return // a new agent took the key meanwhile
	}
	for _, p := range m.parked {
		if p.system == system { // most threads of a provider share one text
			system = p.system
			break
		}
	}
	m.parked[s.Key] = parkedSession{id: id, system: system, threadID: s.ThreadID, providerID: s.ProviderID, cfg: s.Config, at: now}
	for len(m.parked) > maxParked {
		oldest := ""
		for k, p := range m.parked {
			if oldest == "" || p.at.Before(m.parked[oldest].at) {
				oldest = k
			}
		}
		delete(m.parked, oldest)
	}
}

// unparkFor takes key's parked session id, and the system prompt it had,
// when it ran the same agent (command, cwd, API-provider env); "" otherwise.
func (m *Manager) unparkFor(key string, cfg SessionConfig) (id, system string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.parked[key]
	if !ok {
		return "", ""
	}
	delete(m.parked, key)
	if p.cfg.Command != cfg.Command || !p.cfg.sameAgent(cfg) || p.cfg.CompactionMark != cfg.CompactionMark {
		return "", ""
	}
	return p.id, p.system
}

// unpark forgets the parked sessions match picks (a thread deleted, a
// provider switched).
func (m *Manager) unpark(match func(p parkedSession) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, p := range m.parked {
		if match(p) {
			delete(m.parked, k)
		}
	}
}

// Parked is the agent session id the reaper left for key ("" when none).
func (m *Manager) Parked(key string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.parked[key].id
}

// idleLimits is IdleLimits with the defaults filled in.
func (m *Manager) idleLimits() (time.Duration, int) {
	ttl, n := AcpIdleTTL, AcpMaxIdleSessions
	if m.d.IdleLimits != nil {
		t, c := m.d.IdleLimits()
		if t > 0 {
			ttl = t
		}
		if c > 0 {
			n = c
		}
	}
	return ttl, n
}

func (m *Manager) disposeSession(s *Session, immediate bool) {
	m.d.Dispose(s, immediate)
	if m.d.OnDispose != nil {
		m.d.OnDispose(s)
	}
}

func (m *Manager) dispose(s *Session, immediate bool) {
	m.mu.Lock()
	if m.sessions[s.Key] != s {
		m.mu.Unlock()
		return
	}
	m.dropLocked(s.Key, s)
	m.d.RemoveTurnFile(s.TurnFile)
	m.mu.Unlock()
	m.disposeSession(s, immediate)
}

func (m *Manager) ensureReaper() {
	if m.d.DisableAutoReaper {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reapStop != nil {
		return
	}
	stop := make(chan struct{})
	m.reapStop = stop
	go func() {
		t := time.NewTicker(acpReapInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				m.ReapIdle(m.d.Now())
			}
		}
	}()
}

func formatBackgroundProcesses(procs []ProcessInfo) string {
	const limit = 3
	n := len(procs)
	if n > limit {
		n = limit
	}
	parts := make([]string, 0, n+1)
	for i := 0; i < n; i++ {
		parts = append(parts, fmt.Sprintf("%d %s", procs[i].Pid, baseNameCrossPlatform(procs[i].Comm)))
	}
	if len(procs) > limit {
		parts = append(parts, fmt.Sprintf("+%d more", len(procs)-limit))
	}
	return strings.Join(parts, ", ")
}

// ReapIdle is reapIdleSessions: kills agents idle past AcpIdleTTL and the
// oldest idle ones beyond AcpMaxIdleSessions, never one with a prompt in
// flight or active turn-spawned background worker processes still alive under
// its process tree. Returns the keys reaped.
func (m *Manager) ReapIdle(now time.Time) []string {
	type entry struct {
		s    *Session
		last time.Time
	}
	m.mu.Lock()
	var idle []entry
	for _, s := range m.sessions {
		s.mu.Lock()
		if s.activePrompts == 0 {
			idle = append(idle, entry{s, s.lastActiveAt})
		}
		s.mu.Unlock()
	}
	m.mu.Unlock()
	sort.SliceStable(idle, func(i, j int) bool {
		if idle[i].last.Equal(idle[j].last) {
			return idle[i].s.CreatedAt.Before(idle[j].s.CreatedAt) || idle[i].s.Key < idle[j].s.Key
		}
		return idle[i].last.Before(idle[j].last)
	})
	reaped := []string{}
	ttl, maxIdle := m.idleLimits()

	anyEligible := false
	needProcs := false
	for i, e := range idle {
		idleFor := now.Sub(e.last)
		if idleFor >= ttl || (len(idle)-i > maxIdle && idleFor >= AcpMinIdleForCap) {
			anyEligible = true
		}
		if e.s.hasSessionBaseline() && e.s.Agent.Pid() > 0 {
			needProcs = true
		}
	}
	if !anyEligible {
		return reaped
	}

	var table []ProcessInfo
	if needProcs {
		table = m.d.ListProcesses()
	}

	trulyIdle := idle
	if len(table) > 0 {
		trulyIdle = make([]entry, 0, len(idle))
		for i, e := range idle {
			pid := e.s.Agent.Pid()
			if pid > 0 {
				if base := e.s.sessionBaselineOf(); base != nil {
					if bg := BackgroundProcesses(m.d.Host.GOOS, pid, base, table); len(bg) > 0 {
						idleFor := now.Sub(e.last)
						if idleFor >= ttl || (len(idle)-i > maxIdle && idleFor >= AcpMinIdleForCap) {
							m.d.Log("[ACP] Deferring idle reap of %s (idle %ds): %d background process(es) still running (%s)",
								e.s.Key, int(idleFor.Round(time.Second)/time.Second), len(bg), formatBackgroundProcesses(bg))
						}
						continue
					}
				}
			}
			trulyIdle = append(trulyIdle, e)
		}
	}

	for i, e := range trulyIdle {
		idleFor := now.Sub(e.last)
		overCap := len(trulyIdle)-i > maxIdle && idleFor >= AcpMinIdleForCap
		if !overCap && idleFor < ttl {
			continue
		}
		m.mu.Lock()
		if m.sessions[e.s.Key] != e.s {
			m.mu.Unlock()
			continue
		}
		e.s.mu.Lock()
		stillIdle := e.s.activePrompts == 0 && e.s.lastActiveAt.Equal(e.last)
		e.s.mu.Unlock()
		if !stillIdle {
			m.mu.Unlock()
			continue
		}
		m.dropLocked(e.s.Key, e.s)
		m.mu.Unlock()
		note := ""
		if overCap {
			note = ", over idle cap"
		}
		m.d.Log("[ACP] Reaping idle agent %s (idle %ds%s)", e.s.Key, int(idleFor.Round(time.Second)/time.Second), note)
		id, system := agentSessionID(e.s), agentSystemPrompt(e.s) // before dispose: cleanup forgets them
		m.disposeSession(e.s, false)
		m.d.RemoveTurnFile(e.s.TurnFile)
		m.park(e.s, id, system, now)
		reaped = append(reaped, e.s.Key)
	}
	return reaped
}

func (m *Manager) take(match func(*Session) bool) []*Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Session
	for k, s := range m.sessions {
		if match(s) {
			out = append(out, s)
			m.dropLocked(k, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (m *Manager) disposeAll(ss []*Session, immediate bool) {
	for _, s := range ss {
		m.disposeSession(s, immediate)
		m.d.RemoveTurnFile(s.TurnFile)
	}
}

// CleanupThread is cleanupSession: a deleted thread's agents and pending
// question cards.
func (m *Manager) CleanupThread(threadID string) {
	if m.d.OnPendingCleanup != nil {
		m.d.OnPendingCleanup(threadID)
	}
	m.disposeAll(m.take(func(s *Session) bool { return s.ThreadID == threadID }), false)
	m.unpark(func(p parkedSession) bool { return p.threadID == threadID })
}

// CleanupForProvider is cleanupSessionForProvider.
func (m *Manager) CleanupForProvider(threadID, providerID string) {
	key := SessionKey(threadID, providerID)
	m.disposeAll(m.take(func(s *Session) bool { return s.Key == key }), false)
	m.unpark(func(p parkedSession) bool { return p.threadID == threadID && p.providerID == providerID })
}

// CleanupOtherProviders is cleanupOtherProvidersForThread.
func (m *Manager) CleanupOtherProviders(threadID, keepProviderID string) int {
	ss := m.take(func(s *Session) bool { return s.ThreadID == threadID && s.ProviderID != keepProviderID })
	m.disposeAll(ss, false)
	m.unpark(func(p parkedSession) bool { return p.threadID == threadID && p.providerID != keepProviderID })
	return len(ss)
}

// CleanupAll is cleanupAllSessions: quit, so every tree is SIGKILLed now.
func (m *Manager) CleanupAll() {
	m.disposeAll(m.take(func(*Session) bool { return true }), true)
	m.mu.Lock()
	if m.reapStop != nil {
		close(m.reapStop)
		m.reapStop = nil
	}
	m.mu.Unlock()
}

// SessionInfo is getSessionInfo.
type SessionInfo struct {
	ThreadID   string    `json:"threadId"`
	ProviderID string    `json:"providerId"`
	CreatedAt  time.Time `json:"createdAt"`
}

// Info lists live sessions, oldest first.
func (m *Manager) Info() []SessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SessionInfo{}
	for _, s := range m.sessions {
		out = append(out, SessionInfo{s.ThreadID, s.ProviderID, s.CreatedAt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Get is getSession.
func (m *Manager) Get(threadID, providerID string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[SessionKey(threadID, providerID)]
}

// CancelForSteer sends a soft session/cancel to any active session for
// threadID that has a prompt in flight, without disposing the agent if it
// ignores cancellation.
func (m *Manager) CancelForSteer(threadID string) bool {
	m.mu.Lock()
	var matches []*Session
	for _, s := range m.sessions {
		if s.Guard != nil && (s.ThreadID == threadID || s.AlmaThreadID == threadID || s.Config.RequestThreadID == threadID) {
			matches = append(matches, s)
		}
	}
	m.mu.Unlock()
	cancelled := false
	for _, s := range matches {
		if s.Guard.SoftCancel() {
			cancelled = true
		}
	}
	return cancelled
}

// Has is hasSession.
func (m *Manager) Has(threadID, providerID string) bool { return m.Get(threadID, providerID) != nil }

// SetSessionModel is setSessionModel.
func (m *Manager) SetSessionModel(threadID, providerID, modelID string) {
	if s := m.Get(threadID, providerID); s != nil {
		s.mu.Lock()
		s.currentModelID = modelID
		s.mu.Unlock()
	}
}

// AvailableCommands is getAvailableCommands.
func (m *Manager) AvailableCommands(threadID, providerID string) []AvailableCommand {
	if s := m.Get(threadID, providerID); s != nil {
		return s.AvailableCommands()
	}
	return []AvailableCommand{}
}

// SetAvailableCommands records an available_commands_update and tells the
// subscribers.
func (m *Manager) SetAvailableCommands(s *Session, cmds []AvailableCommand) {
	s.mu.Lock()
	s.availableCommands = append([]AvailableCommand{}, cmds...)
	s.mu.Unlock()
	m.mu.Lock()
	var fs []func([]AvailableCommand)
	for _, f := range m.listeners[s.Key] {
		fs = append(fs, f)
	}
	m.mu.Unlock()
	for _, f := range fs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					m.d.Log("[ACP] command listener: %v", fmt.Sprint(r))
				}
			}()
			f(cmds)
		}()
	}
}

// SubscribeCommands is subscribeToCommandUpdates; it returns unsubscribe.
func (m *Manager) SubscribeCommands(threadID, providerID string, f func([]AvailableCommand)) func() {
	key := SessionKey(threadID, providerID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listeners[key] == nil {
		m.listeners[key] = map[int]func([]AvailableCommand){}
	}
	id := m.nextListen
	m.nextListen++
	m.listeners[key][id] = f
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.listeners[key], id)
		if len(m.listeners[key]) == 0 {
			delete(m.listeners, key)
		}
	}
}

// TargetModelForLinkedProvider is getTargetModelForLinkedProvider.
func (m *Manager) TargetModelForLinkedProvider(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.linkedModel[id]
}

// PassthroughModelsForLinkedProvider is getPassthroughModelsForLinkedProvider.
func (m *Manager) PassthroughModelsForLinkedProvider(id string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{}, m.passthrough[id]...)
}

// Idle-limit bounds for chat.acpIdleTimeoutMinutes / chat.acpMaxIdleSessions.
const (
	MinIdleTimeoutMinutes = 1
	MaxIdleTimeoutMinutes = 24 * 60
	MinMaxIdleSessions    = 1
	MaxMaxIdleSessions    = 32
)

// IdleLimitsFromSettings reads chat.acpIdleTimeoutMinutes and
// chat.acpMaxIdleSessions from the app settings JSON, clamped; a missing or
// junk value is 0 (the default).
func IdleLimitsFromSettings(raw []byte) (time.Duration, int) {
	var v struct {
		Chat struct {
			Timeout any `json:"acpIdleTimeoutMinutes"`
			MaxIdle any `json:"acpMaxIdleSessions"`
		} `json:"chat"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return 0, 0
	}
	num := func(x any, lo, hi int) int {
		f, ok := x.(float64)
		if !ok || f != f || f <= 0 {
			return 0
		}
		n := int(f + 0.5)
		return min(max(n, lo), hi)
	}
	mins := num(v.Chat.Timeout, MinIdleTimeoutMinutes, MaxIdleTimeoutMinutes)
	return time.Duration(mins) * time.Minute, num(v.Chat.MaxIdle, MinMaxIdleSessions, MaxMaxIdleSessions)
}

// EphemeralFromSettings reads the scenes whose Codex sessions are not saved
// under ~/.codex/sessions from the app settings JSON: the user's chats
// (chat.codexEphemeralChats) and the runs Alma starts on a schedule
// (chat.codexEphemeralScheduled). Unset is off: saved, as ever.
func EphemeralFromSettings(raw []byte) (chats, scheduled bool) {
	var v struct {
		Chat struct {
			Chats     any `json:"codexEphemeralChats"`
			Scheduled any `json:"codexEphemeralScheduled"`
		} `json:"chat"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return false, false
	}
	return v.Chat.Chats == true, v.Chat.Scheduled == true
}
