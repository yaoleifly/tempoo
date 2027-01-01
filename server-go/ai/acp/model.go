package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

// Settings is ACPProviderSettings.
type Settings struct {
	// Command and Args start the agent; Env is merged over the server's.
	Command string
	Args    []string
	Env     map[string]string
	// Session is the session/new params base ({cwd, mcpServers, _meta, …});
	// cwd defaults to the working directory, mcpServers gets the tool proxy.
	Session *jsjson.Object
	// Initialize is the initialize params base; protocolVersion defaults to
	// 1 and clientCapabilities to no fs and no terminal.
	Initialize *jsjson.Object
	// AuthMethodID is authenticated with when the agent offers it.
	AuthMethodID string
	// ExistingSessionID loads that session (session/load) instead of
	// creating one.
	ExistingSessionID string
	// ResumeSessionID picks up a session an earlier agent process left
	// (Alma's idle reaper): session/resume when the agent offers it, else
	// session/load; any failure, or an agent offering neither, starts a new
	// session (fresh, so the next prompt carries the history).
	ResumeSessionID string
	// ResumeSystem is the system prompt ResumeSessionID was last given
	// (SessionSystemPrompt): a session opened before its next call is known
	// is opened with it.
	ResumeSystem string
	// SystemPromptAppend hands the call's system prompt to an agent that
	// takes one (AgentSystemPromptChannel: ACP's systemPrompt, agy's or
	// acp-extension-claude's _meta) on session/new and session/resume,
	// appended to the agent's own, instead of a "System: " text block in the
	// first prompt (X: @Xezn_w, @yuhaijun). A changed prompt goes again
	// through session/resume (sysprompt.go).
	SystemPromptAppend bool
	// Ephemeral asks Codex for a conversation it keeps in memory only: no
	// rollout under ~/.codex/sessions. An agent that doesn't offer it
	// (codex-acp before 2.17) saves the conversation as before. Such a session
	// ends with its agent process: there is nothing to resume later.
	Ephemeral bool
	// PersistSession keeps the agent and session alive after a call;
	// Cleanup is then a no-op and only ForceCleanup ends them.
	PersistSession bool
	// SessionDelayMs waits after the session is set up.
	SessionDelayMs int

	// Stderr receives the agent's stderr (os.Stderr, as stdio "inherit").
	Stderr io.Writer
	// Spawn replaces starting the agent process (SpawnProcess).
	Spawn SpawnFunc
	// SpawnCwd is where the process starts when that is not the session's
	// cwd: an SSH project's agent is ssh, started here, while session/new
	// carries the host's path (Discord: tovelo).
	SpawnCwd string
	// StdinFirst goes to the process ahead of the protocol's first message:
	// what an SSH project's agent needs and its command line must not show.
	StdinFirst string
	// ToolProxyServer replaces the tool proxy's MCP server entry
	// (NodeToolProxyServer: node -e RuntimeCode).
	ToolProxyServer ToolProxyServerConfig
}

// AgentProcess is a started agent: its stdio and how to stop it.
type AgentProcess struct {
	// Stdout is what the agent writes (the client reads it).
	Stdout io.ReadCloser
	// Stdin is what the agent reads.
	Stdin io.WriteCloser
	PID   int
	// Kill stops the agent (SIGTERM; TerminateProcess on Windows).
	Kill func() error
	// Exited is closed once the process has ended and its stderr is
	// drained; ExitStatus is then its exit code (-1 for a signal) and the
	// signal. Both are optional.
	Exited     <-chan struct{}
	ExitStatus func() (code int, signal string)
}

// SpawnFunc starts the agent: env is the full environment.
type SpawnFunc func(command string, args []string, cwd string, env []string, stderr io.Writer) (*AgentProcess, error)

// PromptHooks observe the session/prompt requests the model sends.
type PromptHooks struct {
	OnPromptStart   func(sessionID string)
	OnPromptSettled func(sessionID string, response *jsjson.Object, err error)
}

// PromptGuard runs one session/prompt (run) under its owner's Stop
// guard: ctx is the call's, so an abort can send session/cancel while run
// is still waiting on the agent (guardAcpModel's doPrompt wrap).
type PromptGuard func(ctx context.Context, sessionID string, run func() (*jsjson.Object, error)) (*jsjson.Object, error)

// SessionUpdateObserver sees every session/update notification before the
// stream handler (as a patch of client.sessionUpdate would). It returns the
// notification to hand on, possibly replaced, or nil to drop it.
type SessionUpdateObserver func(notification *jsjson.Object) *jsjson.Object

// MethodElicitationCreate is the agent→client form/url elicitation request;
// the SDK routes it as an ext method.
const (
	MethodElicitationCreate   = "elicitation/create"
	MethodElicitationComplete = "elicitation/complete"
)

// PendingNotice is an out-of-band notice inserted into a thread while its
// ACP session was idle (such as a pn-* Herdr/background completion report or
// an intervening thread notice). A fresh session already receives it in the
// full history replay; a reused or resumed session prepends any unseen
// notices in chronological order before the trailing user turn.
type PendingNotice struct {
	ID   string
	Text string
}

// Model is ACPLanguageModel, a provider.LanguageModel backed by an ACP
// agent process. Safe for concurrent use; setup (connect + session) is
// serialized.
type Model struct {
	settings Settings
	setupMu  sync.Mutex

	mu              sync.Mutex
	modelID         string
	modeID          string
	proc            *AgentProcess
	conn            *ClientSideConnection
	client          *AISDKClient
	sessionID       string
	sessionResponse *jsjson.Object
	currentModelID  string
	currentModeID   string
	isFresh         bool
	resumed         bool                // ResumeSessionID was picked up
	canLoad         bool                // agentCapabilities.loadSession
	canResume       bool                // agentCapabilities.sessionCapabilities.resume
	canClose        bool                // agentCapabilities.sessionCapabilities.close
	codexAgent      bool                // Codex cannot update an unused session through resume
	canEphemeral    bool                // agentCapabilities.sessionCapabilities._meta.ephemeral
	sysChannel      SystemPromptChannel // how the agent takes the system prompt ("" none)
	pendingSystem   string              // the call's system prompt, for the session's _meta
	appliedSystem   appliedSystem       // the system prompt the session holds
	sessionMCP      []any               // the session's mcpServers, named again by a resume
	sessionConfig   []any               // successful session/set_config_option overrides, in order
	loading         bool                // a session/load is replaying the conversation
	toolProxy       *ToolProxyHost
	emitter         emitter

	// hooks
	observer          SessionUpdateObserver
	permission        PermissionRequestHandler
	elicitation       ExtMethodHandler
	extMethod         ExtMethodHandler
	extNotification   ExtNotificationHandler
	promptHooks       PromptHooks
	promptGuard       PromptGuard
	afterStartSession func(context.Context)
	inflightSessionID string
	inflightDone      chan struct{}
	inflight          bool
	pendingNotices    []PendingNotice
	deliveredNotices  map[string]map[string]bool

	stream streamState
	debug  debugLog
}

var _ provider.LanguageModel = (*Model)(nil)

// NewModel is new ACPLanguageModel(modelId, modeId, config).
func NewModel(modelID, modeID string, settings Settings) *Model {
	m := &Model{settings: settings, modelID: modelID, modeID: modeID, isFresh: true}
	m.stream.reset()
	m.debug.ensure()
	return m
}

// Provider implements provider.LanguageModel ("acp").
func (m *Model) Provider() string { return "acp" }

// ModelID implements provider.LanguageModel.
func (m *Model) ModelID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.modelID
}

// ModeID is the mode the session is put in.
func (m *Model) ModeID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.modeID
}

// SetModelID / SetModeID set the model and mode the next session starts
// with (languageModel(modelId, modeId) on an existing model).
func (m *Model) SetModelID(id string) { m.mu.Lock(); m.modelID = id; m.mu.Unlock() }

// SetModeID: see SetModelID.
func (m *Model) SetModeID(id string) { m.mu.Lock(); m.modeID = id; m.mu.Unlock() }

// SetAfterStartSession installs a hook called whenever startSession opens
// or replaces a session, before the first prompt on that session.
func (m *Model) SetAfterStartSession(fn func(context.Context)) {
	m.mu.Lock()
	m.afterStartSession = fn
	m.mu.Unlock()
}

func (m *Model) runAfterStartSession(ctx context.Context) {
	m.mu.Lock()
	fn := m.afterStartSession
	m.mu.Unlock()
	if fn != nil {
		fn(ctx)
	}
}

// SupportedURLs implements provider.LanguageModel (none).
func (m *Model) SupportedURLs(context.Context) map[string][]*regexp.Regexp {
	return map[string][]*regexp.Regexp{}
}

// Tools is the model's tools getter: the agent dynamic tool.
func (m *Model) Tools() *ai.ToolSet { return DynamicToolSet() }

// SessionID is getSessionId ("" when none).
func (m *Model) SessionID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionID
}

// SessionResponse is the session/new answer (or {sessionId} after a load).
func (m *Model) SessionResponse() *jsjson.Object {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionResponse
}

// CurrentModelID / CurrentModeID are what the agent last reported or was set to.
func (m *Model) CurrentModelID() string { m.mu.Lock(); defer m.mu.Unlock(); return m.currentModelID }

// CurrentModeID: see CurrentModelID.
func (m *Model) CurrentModeID() string { m.mu.Lock(); defer m.mu.Unlock(); return m.currentModeID }

// SetCurrentModelID records a model the agent switched to by other means
// (e.g. a session config option).
func (m *Model) SetCurrentModelID(id string) { m.mu.Lock(); m.currentModelID = id; m.mu.Unlock() }

// IsFreshSession reports whether the next prompt sends the whole history.
func (m *Model) IsFreshSession() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.isFresh }

// SetPendingNotices queues out-of-band thread notices (e.g. pn-* background
// completion reports) for the next prompt call on this model. They are
// injected only when the session is reused or resumed (!isFresh) and have not
// already been delivered to that sessionID.
func (m *Model) SetPendingNotices(notices []PendingNotice) {
	m.mu.Lock()
	if len(notices) == 0 {
		m.pendingNotices = nil
	} else {
		m.pendingNotices = append([]PendingNotice(nil), notices...)
	}
	m.mu.Unlock()
}

// takePendingNoticesLocked consumes m.pendingNotices for sessionID (m.mu held).
// On a fresh session, full history replay already carries every notice, so IDs
// are recorded as delivered without prepending duplicate blocks. On a reused
// or resumed session, unseen notices are returned as ACP text blocks to
// prepend before the trailing user turn.
func (m *Model) takePendingNoticesLocked(sessionID string, isFresh bool) []any {
	notices := m.pendingNotices
	m.pendingNotices = nil
	if len(notices) == 0 {
		return nil
	}
	if m.deliveredNotices == nil {
		m.deliveredNotices = map[string]map[string]bool{}
	}
	seen := m.deliveredNotices[sessionID]
	if isFresh || seen == nil {
		seen = map[string]bool{}
		m.deliveredNotices[sessionID] = seen
	}
	if isFresh {
		for _, n := range notices {
			if n.ID != "" {
				seen[n.ID] = true
			}
		}
		return nil
	}
	var blocks []any
	for _, n := range notices {
		if n.Text == "" {
			continue
		}
		if n.ID != "" {
			if seen[n.ID] {
				continue
			}
			seen[n.ID] = true
		}
		blocks = append(blocks, jsjson.Obj("type", "text", "text", n.Text))
	}
	return blocks
}

// Connection is the live connection (nil when not connected).
func (m *Model) Connection() *ClientSideConnection { m.mu.Lock(); defer m.mu.Unlock(); return m.conn }

// Client is the live client (nil when not connected).
func (m *Model) Client() *AISDKClient { m.mu.Lock(); defer m.mu.Unlock(); return m.client }

// AgentPID is the agent process id (0 when none).
func (m *Model) AgentPID() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.proc == nil {
		return 0
	}
	return m.proc.PID
}

// DebugLogPath is the ACP_AI_PROVIDER_DEBUG message log ("" when off).
func (m *Model) DebugLogPath() string { return m.debug.Path() }

// SetSessionUpdateObserver sets the observer every notification passes.
func (m *Model) SetSessionUpdateObserver(o SessionUpdateObserver) {
	m.mu.Lock()
	m.observer = o
	m.mu.Unlock()
}

// SetPermissionRequestHandler answers session/request_permission (nil:
// DefaultPermissionResponse). It applies to this and every later client.
func (m *Model) SetPermissionRequestHandler(h PermissionRequestHandler) {
	m.mu.Lock()
	m.permission = h
	m.mu.Unlock()
}

// SetElicitationHandler answers elicitation/create (nil: falls through to
// the ext method handler). elicitation/complete is swallowed while set.
func (m *Model) SetElicitationHandler(h ExtMethodHandler) {
	m.mu.Lock()
	m.elicitation = h
	m.mu.Unlock()
}

// SetExtMethodHandler answers other agent→client methods (nil: method not found).
func (m *Model) SetExtMethodHandler(h ExtMethodHandler) {
	m.mu.Lock()
	m.extMethod = h
	m.mu.Unlock()
}

// SetExtNotificationHandler handles other agent notifications.
func (m *Model) SetExtNotificationHandler(h ExtNotificationHandler) {
	m.mu.Lock()
	m.extNotification = h
	m.mu.Unlock()
}

// SetPromptGuard sets the guard every session/prompt runs under.
func (m *Model) SetPromptGuard(g PromptGuard) {
	m.mu.Lock()
	m.promptGuard = g
	m.mu.Unlock()
}

// SetPromptHooks sets the session/prompt observers.
func (m *Model) SetPromptHooks(h PromptHooks) {
	m.mu.Lock()
	m.promptHooks = h
	m.mu.Unlock()
}

// InflightPrompt is the session of the prompt being answered, if any, and
// a channel closed when it settles.
func (m *Model) InflightPrompt() (sessionID string, done <-chan struct{}, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.inflight {
		return "", nil, false
	}
	return m.inflightSessionID, m.inflightDone, true
}

// CancelPrompt sends session/cancel for the in-flight prompt. It reports
// whether there was one.
func (m *Model) CancelPrompt() (bool, error) {
	m.mu.Lock()
	conn, sid, ok := m.conn, m.inflightSessionID, m.inflight
	m.mu.Unlock()
	if !ok || conn == nil {
		return false, nil
	}
	return true, conn.Cancel(jsjson.Obj("sessionId", sid))
}

// newClient builds the client with the model's hooks wired in.
func (m *Model) newClient() *AISDKClient {
	c := &AISDKClient{}
	c.SetSessionUpdateHandler(m.dispatch)
	c.SetPermissionRequestHandler(func(ctx context.Context, params *jsjson.Object) (any, error) {
		m.mu.Lock()
		h := m.permission
		m.mu.Unlock()
		if h != nil {
			return h(ctx, params)
		}
		return DefaultPermissionResponse(params), nil
	})
	c.SetExtMethodHandler(func(ctx context.Context, method string, params any) (any, error) {
		m.mu.Lock()
		el, h := m.elicitation, m.extMethod
		m.mu.Unlock()
		if method == MethodElicitationCreate && el != nil {
			return el(ctx, method, params)
		}
		if h != nil {
			return h(ctx, method, params)
		}
		return nil, MethodNotFound(method)
	})
	c.SetExtNotificationHandler(func(ctx context.Context, method string, params any) error {
		m.mu.Lock()
		el, h := m.elicitation, m.extNotification
		m.mu.Unlock()
		if method == MethodElicitationComplete && el != nil {
			return nil
		}
		if h != nil {
			return h(ctx, method, params)
		}
		return MethodNotFound(method)
	})
	return c
}

// Inject takes a notification as if the agent had sent it, for what the
// agent did and does not say itself.
func (m *Model) Inject(notification *jsjson.Object) { m.dispatch(notification) }

// dispatch is the client's session update handler: the observer, then the
// running call's stream handler.
func (m *Model) dispatch(notification *jsjson.Object) {
	m.mu.Lock()
	obs, em, loading, sid := m.observer, m.emitter, m.loading, m.sessionID
	m.mu.Unlock()
	// The context the agent holds now, for the turn's usage — the session's
	// own, not a subagent's (withContextUsed).
	if used, ok := contextUsedOf(notification); ok && !loading {
		if n := notification.GetString("sessionId"); n == "" || sid == "" || n == sid {
			m.stream.mu.Lock()
			m.stream.contextUsed = used
			m.stream.mu.Unlock()
		}
	}
	// session/load replays the whole conversation as updates before it
	// answers (notifications are handled in order): none of it is news.
	if loading && isReplayUpdate(notification) {
		return
	}
	if obs != nil {
		if notification = obs(notification); notification == nil {
			return
		}
	}
	if em == nil {
		return
	}
	m.debug.append(notification)
	if err := m.stream.handle(em, notification); err != nil {
		kind := ""
		if update, _ := mustGet(notification, "update").(*jsjson.Object); update != nil {
			kind = update.GetString("sessionUpdate")
		}
		logf("Error handling session update %.80q: %v", kind, err)
	}
}

// StreamsTool reports whether the running prompt's stream already holds the
// tool call id, so that the call's next update reaches the caller as a stream
// part by itself. False between prompts, while a session loads, and for a
// prompt whose answer is only collected (doGenerate).
func (m *Model) StreamsTool(id string) bool {
	m.mu.Lock()
	em, loading := m.emitter, m.loading
	m.mu.Unlock()
	if _, ok := em.(*partQueue); !ok || loading {
		return false
	}
	m.stream.mu.Lock()
	defer m.stream.mu.Unlock()
	return m.stream.toolCalls[id] != nil
}

func (m *Model) setEmitter(e emitter) {
	m.mu.Lock()
	m.emitter = e
	m.mu.Unlock()
}

func (m *Model) sessionCwd(orOp bool) string {
	if m.settings.Session != nil {
		if v, ok := m.settings.Session.Get("cwd"); ok {
			if s, isStr := v.(string); isStr && (s != "" || !orOp) {
				return s
			}
		}
	}
	wd, _ := os.Getwd()
	return wd
}

// ConnectClient is connectClient: spawn the agent, initialize, and
// authenticate. It does not start a session; it is a no-op when connected.
func (m *Model) ConnectClient(ctx context.Context) error {
	m.setupMu.Lock()
	defer m.setupMu.Unlock()
	return m.connectClient(ctx)
}

// firstWriter puts first in front of the first write. The connection makes
// its writes one at a time.
type firstWriter struct {
	w     io.Writer
	first string
}

func (f *firstWriter) Write(p []byte) (int, error) {
	if f.first == "" {
		return f.w.Write(p)
	}
	n, err := f.w.Write(append([]byte(f.first), p...))
	n = max(n-len(f.first), 0)
	f.first = ""
	return n, err
}

func (m *Model) connectClient(ctx context.Context) error {
	m.debug.ensure()
	m.mu.Lock()
	connected := m.conn != nil
	m.mu.Unlock()
	if connected {
		return nil
	}
	spawn := m.settings.Spawn
	if spawn == nil {
		spawn = SpawnProcess
	}
	stderr := m.settings.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	cwd := m.sessionCwd(true)
	if m.settings.SpawnCwd != "" {
		cwd = m.settings.SpawnCwd
	}
	tail := &stderrTail{w: stderr}
	proc, err := spawn(m.settings.Command, m.settings.Args, cwd, MergeEnv(os.Environ(), m.settings.Env), tail)
	if err != nil {
		return &SpawnError{Command: m.settings.Command, Err: err}
	}
	if proc == nil || proc.Stdout == nil || proc.Stdin == nil {
		return errors.New("Failed to spawn agent process with stdio")
	}
	client := m.newClient()
	var stdin io.Writer = proc.Stdin
	if m.settings.StdinFirst != "" {
		stdin = &firstWriter{w: proc.Stdin, first: m.settings.StdinFirst}
	}
	conn := NewClientSideConnection(client, proc.Stdout, stdin)
	conn.onConfigOption = m.rememberSessionConfig
	m.mu.Lock()
	m.proc, m.client, m.conn = proc, client, conn
	m.mu.Unlock()

	init := jsjson.NewObject()
	if m.settings.Initialize != nil {
		init = m.settings.Initialize.Clone()
	}
	if v, ok := init.Get("protocolVersion"); !ok || v == nil {
		init.Set("protocolVersion", ProtocolVersion)
	}
	if v, ok := init.Get("clientCapabilities"); !ok || v == nil {
		init.Set("clientCapabilities", jsjson.Obj(
			"fs", jsjson.Obj("readTextFile", false, "writeTextFile", false),
			"terminal", false,
		))
	}
	initResult, err := conn.Initialize(ctx, init)
	if err != nil {
		failErr := startFailure(proc, m.settings.Command, tail, err)
		m.ForceCleanup()
		return failErr
	}
	caps, _ := mustGet(initResult, "agentCapabilities").(*jsjson.Object)
	canLoad, _ := mustGet(caps, "loadSession").(bool)
	sc, _ := mustGet(caps, "sessionCapabilities").(*jsjson.Object)
	_, canResume := mustGet(sc, "resume").(*jsjson.Object)
	_, canClose := mustGet(sc, "close").(*jsjson.Object)
	scMeta, _ := mustGet(sc, "_meta").(*jsjson.Object)
	_, canEphemeral := mustGet(scMeta, "ephemeral").(*jsjson.Object)
	info, _ := mustGet(initResult, "agentInfo").(*jsjson.Object)
	m.mu.Lock()
	m.canLoad, m.canResume, m.canClose = canLoad, canResume, canClose
	m.codexAgent = isCodexPromptAgent(info.GetString("name"))
	m.canEphemeral = m.codexAgent && canEphemeral
	m.sysChannel = ""
	if m.settings.SystemPromptAppend {
		m.sysChannel = AgentSystemPromptChannel(initResult)
	}
	m.mu.Unlock()
	methods, _ := mustGet(initResult, "authMethods").([]any)
	methodID := offeredAuthMethod(methods, m.settings.AuthMethodID)
	if len(methods) > 0 {
		if methodID == "" {
			logf("[acp-ai-provider] Warning: No authMethodId specified in config, skipping authentication step. If this is not desired, please set one of the authMethodId in the ACPProviderSettings. %s", strings.Join(authMethodIDs(methods), ", "))
			return nil
		}
		if _, err := conn.Authenticate(ctx, jsjson.Obj("methodId", methodID)); err != nil {
			m.ForceCleanup()
			return err
		}
	}
	return nil
}

// authMethodAliases maps the auth method ids Zed's codex-acp offered, which
// providers store, to @agentclientprotocol/codex-acp's.
var authMethodAliases = map[string]string{
	"openai-api-key": "api-key",
	"codex-api-key":  "api-key",
	"chatgpt":        "chat-gpt",
}

// offeredAuthMethod is the method to authenticate with: want when the agent
// offers it, else its alias when the agent offers that, else "" (skip).
// Without the alias, the new codex-acp skipped auth and session/new failed
// "Authentication required".
func offeredAuthMethod(methods []any, want string) string {
	if want == "" {
		return ""
	}
	offered := func(id string) bool {
		for _, a := range methods {
			if o, _ := a.(*jsjson.Object); o != nil && o.GetString("id") == id {
				return true
			}
		}
		return false
	}
	if offered(want) {
		return want
	}
	if alias := authMethodAliases[want]; alias != "" && offered(alias) {
		return alias
	}
	return ""
}

// authMethodIDs is what the log says of them: the rest is the agent's own
// text.
func authMethodIDs(methods []any) []string {
	ids := make([]string, 0, len(methods))
	for _, v := range methods {
		if o, _ := v.(*jsjson.Object); o != nil {
			ids = append(ids, o.GetString("id"))
		}
	}
	return ids
}

// inspectNames prints a string list as console.log does: [ 'a', 'b' ].
func inspectNames(tools []Tool) string {
	if len(tools) == 0 {
		return "[]"
	}
	parts := make([]string, len(tools))
	for i, t := range tools {
		parts[i] = "'" + strings.ReplaceAll(t.Name, "'", "\\'") + "'"
	}
	return "[ " + strings.Join(parts, ", ") + " ]"
}

// sessionParams is session/new's params, and the system prompt its _meta
// carries ("" when none).
func (m *Model) sessionParams(mcpServers []any) (*jsjson.Object, string) {
	p := jsjson.NewObject()
	if m.settings.Session != nil {
		p = m.settings.Session.Clone()
	}
	p.Set("cwd", m.sessionCwd(false))
	p.Set("mcpServers", mcpServers)
	if m.settings.Ephemeral {
		m.mu.Lock()
		can := m.canEphemeral
		m.mu.Unlock()
		if can {
			setEphemeral(p)
		} else {
			logf("[ACP] The agent can't keep a session in memory only (codex-acp 2.17 or later does); it will be saved")
		}
	}
	return p, m.withSystem(p, false)
}

// setEphemeral opts session/new params in to a session Codex doesn't save:
// _meta.codex.ephemeral, _meta's other keys kept.
func setEphemeral(params *jsjson.Object) {
	base, _ := mustGet(params, "_meta").(*jsjson.Object)
	meta := base.Clone()
	if meta == nil {
		meta = jsjson.NewObject()
	}
	cur, _ := mustGet(base, "codex").(*jsjson.Object)
	codex := cur.Clone()
	if codex == nil {
		codex = jsjson.NewObject()
	}
	codex.Set("ephemeral", true)
	meta.Set("codex", codex)
	params.Set("_meta", meta)
}

// Ephemeral reports whether the session is one the agent doesn't save: it is
// gone with the agent's process, so no later one can resume it.
func (m *Model) Ephemeral() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ephemeralLocked()
}

func (m *Model) ephemeralLocked() bool {
	return m.settings.Ephemeral && m.canEphemeral && !m.resumed && m.settings.ExistingSessionID == ""
}

// newSession is session/new: the session it opens, with its params noted.
func (m *Model) newSession(ctx context.Context, conn *ClientSideConnection, mcpServers []any) (*jsjson.Object, error) {
	params, sent := m.sessionParams(mcpServers)
	resp, err := conn.NewSession(ctx, params)
	if err != nil {
		return nil, err
	}
	m.noteSessionOpened(resp.GetString("sessionId"), mcpServers, sent)
	return resp, nil
}

// withAdditionalDirectories carries the session config's
// additionalDirectories (a project's additional folders) onto a load or
// resume, which name the session's folders again as session/new does.
func (m *Model) withAdditionalDirectories(p *jsjson.Object) *jsjson.Object {
	if m.settings.Session != nil {
		if v, ok := m.settings.Session.Get("additionalDirectories"); ok && v != nil {
			p.Set("additionalDirectories", v)
		}
	}
	return p
}

// startSession is startSession(acpTools).
func (m *Model) startSession(ctx context.Context, tools []Tool) error {
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	if conn == nil {
		return errors.New("Not connected")
	}
	mcpServers := []any{}
	if m.settings.Session != nil {
		if arr, ok := mustGet(m.settings.Session, "mcpServers").([]any); ok {
			mcpServers = append(mcpServers, arr...)
		}
	}
	toolsAdded := false
	m.mu.Lock()
	proxy := m.toolProxy
	if len(tools) > 0 && proxy == nil {
		logf("[acp-ai-provider] Setting up tool proxy for client-side tools... %s", inspectNames(tools))
		proxy = NewToolProxyHost("acp-ai-sdk-tools")
		proxy.ServerConfig = m.settings.ToolProxyServer
		for _, t := range tools {
			proxy.RegisterTool(t)
		}
		m.toolProxy = proxy
		toolsAdded = true
	}
	sessionID := m.sessionID
	m.mu.Unlock()
	if proxy != nil {
		cfg, err := proxy.Start()
		if err != nil {
			return err
		}
		mcpServers = append(mcpServers, cfg)
	}
	if replaced, err := m.replaceUnpromptedCodexSession(ctx, conn, mcpServers); replaced || err != nil {
		return err
	}
	if sessionID != "" && toolsAdded {
		// A resumed session (slash commands opened it without tools) is
		// resumed again with the tool proxy, not replaced by a new one.
		m.mu.Lock()
		resumed := m.resumed
		m.mu.Unlock()
		if resumed && m.resumeSession(ctx, conn, sessionID, mcpServers) {
			m.applySessionDelay()
			m.runAfterStartSession(ctx)
			return nil
		}
		resp, err := m.newSession(ctx, conn, mcpServers)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.sessionResponse = resp
		m.sessionID = resp.GetString("sessionId")
		m.isFresh = true
		m.resumed = false
		m.mu.Unlock()
		m.applySessionDelay()
		m.runAfterStartSession(ctx)
		return nil
	}
	if sessionID != "" {
		return nil
	}
	if id := m.settings.ExistingSessionID; id != "" {
		if _, err := conn.LoadSession(ctx, m.withAdditionalDirectories(jsjson.Obj("sessionId", id, "cwd", m.sessionCwd(false), "mcpServers", mcpServers))); err != nil {
			return err
		}
		m.mu.Lock()
		m.sessionID = id
		m.sessionResponse = jsjson.Obj("sessionId", id)
		m.isFresh = false
		m.mu.Unlock()
		m.noteSessionOpened(id, mcpServers, "")
	} else if id := m.settings.ResumeSessionID; id != "" && m.resumeSession(ctx, conn, id, mcpServers) {
		// picked up where the reaped agent left off
	} else {
		resp, err := m.newSession(ctx, conn, mcpServers)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.sessionResponse = resp
		m.sessionID = resp.GetString("sessionId")
		m.isFresh = true
		m.mu.Unlock()
	}
	m.mu.Lock()
	resp := m.sessionResponse
	if models, _ := mustGet(resp, "models").(*jsjson.Object); models != nil {
		if id, _ := mustGet(models, "currentModelId").(string); id != "" {
			m.currentModelID = id
		}
	}
	if modes, _ := mustGet(resp, "modes").(*jsjson.Object); modes != nil {
		if id, _ := mustGet(modes, "currentModeId").(string); id != "" {
			m.currentModeID = id
		}
	}
	modelID, modeID, curModel, curMode := m.modelID, m.modeID, m.currentModelID, m.currentModeID
	m.mu.Unlock()
	if modelID != "" && modelID != curModel {
		if err := m.SetModel(ctx, modelID); err != nil {
			return err
		}
	}
	if modeID != "" && modeID != curMode {
		if err := m.SetMode(ctx, modeID); err != nil {
			return err
		}
	}
	m.applySessionDelay()
	m.runAfterStartSession(ctx)
	return nil
}

// resumeSession tries ResumeSessionID: session/resume, else session/load
// with its replay dropped. False when the agent offers neither or refuses.
func (m *Model) resumeSession(ctx context.Context, conn *ClientSideConnection, id string, mcpServers []any) bool {
	m.mu.Lock()
	canLoad, canResume := m.canLoad, m.canResume
	m.mu.Unlock()
	params := m.withAdditionalDirectories(jsjson.Obj("sessionId", id, "cwd", m.sessionCwd(false), "mcpServers", mcpServers))
	if m.settings.Session != nil {
		if base, ok := m.settings.Session.Get("_meta"); ok {
			params.Set("_meta", base)
		}
	}
	sent := m.withSystem(params, true)
	var resp *jsjson.Object
	var err error
	switch {
	case canResume:
		resp, err = conn.ResumeSession(ctx, params)
	case canLoad:
		m.mu.Lock()
		m.loading = true
		m.mu.Unlock()
		resp, err = conn.LoadSession(ctx, params)
		m.mu.Lock()
		m.loading = false
		m.mu.Unlock()
	default:
		logf("[acp-ai-provider] Agent cannot load sessions; starting a new one instead of %s", id)
		return false
	}
	if err != nil {
		logf("[acp-ai-provider] Resuming session %s failed, starting a new one: %v", id, err)
		return false
	}
	if resp == nil {
		resp = jsjson.NewObject()
	} else {
		resp = resp.Clone()
	}
	resp.Set("sessionId", id)
	m.mu.Lock()
	m.sessionID = id
	m.sessionResponse = resp
	m.isFresh = false
	m.resumed = true
	m.mu.Unlock()
	m.noteSessionOpened(id, mcpServers, sent)
	m.mu.Lock()
	m.appliedSystem.reopened = sent != ""
	m.mu.Unlock()
	logf("[acp-ai-provider] Resumed session %s", id)
	return true
}

// Resumed reports whether the session is ResumeSessionID picked up.
func (m *Model) Resumed() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.resumed }

// isReplayUpdate is a session/update that is conversation content, which
// session/load replays; state updates (commands, mode, config) still count.
func isReplayUpdate(n *jsjson.Object) bool {
	u, _ := mustGet(n, "update").(*jsjson.Object)
	switch u.GetString("sessionUpdate") {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan":
		return true
	}
	return false
}

func (m *Model) applySessionDelay() {
	if d := m.settings.SessionDelayMs; d > 0 {
		logf("[acp-ai-provider] Waiting %dms after session setup...", d)
		time.Sleep(time.Duration(d) * time.Millisecond)
	}
}

// EnsureConnected is ensureConnected(acpTools): connect, then start or
// reuse the session (a first call with tools starts a new session with the
// tool proxy).
func (m *Model) EnsureConnected(ctx context.Context, tools []Tool) error {
	m.setupMu.Lock()
	defer m.setupMu.Unlock()
	if err := m.connectClient(ctx); err != nil {
		return err
	}
	return m.startSession(ctx, tools)
}

// InitSession is initSession(tools): set up the session and return its
// session/new answer (models, modes, _meta).
func (m *Model) InitSession(ctx context.Context, tools *ai.ToolSet) (*jsjson.Object, error) {
	if err := m.EnsureConnected(ctx, ExtractACPToolsFromSet(tools)); err != nil {
		return nil, err
	}
	return m.SessionResponse(), nil
}

func idList(arr []any, key string) string {
	ids := make([]string, 0, len(arr))
	for _, a := range arr {
		o, _ := a.(*jsjson.Object)
		ids = append(ids, jsDisplay(undefinedIfAbsent(o, key)))
	}
	return strings.Join(ids, ", ")
}

func hasID(arr []any, key, id string) bool {
	for _, a := range arr {
		if o, _ := a.(*jsjson.Object); o != nil && o.GetString(key) == id {
			if _, isStr := mustGet(o, key).(string); isStr {
				return true
			}
		}
	}
	return false
}

// SetMode is setMode: session/set_mode, checked against the session's
// available modes.
func (m *Model) SetMode(ctx context.Context, modeID string) error {
	m.mu.Lock()
	conn, sid, resp := m.conn, m.sessionID, m.sessionResponse
	m.mu.Unlock()
	if conn == nil || sid == "" {
		return errors.New("Not connected. Call preconnect() first.")
	}
	modes, _ := mustGet(resp, "modes").(*jsjson.Object)
	if available, ok := mustGet(modes, "availableModes").([]any); ok {
		if !hasID(available, "id", modeID) {
			current := ""
			if c, _ := mustGet(modes, "currentModeId").(string); c != "" {
				current = fmt.Sprintf(" (Current: %q)", c)
			}
			return fmt.Errorf("Mode %q is not available%s. Available modes: %s", modeID, current, idList(available, "id"))
		}
	}
	if _, err := conn.SetSessionMode(ctx, jsjson.Obj("sessionId", sid, "modeId", modeID)); err != nil {
		return err
	}
	m.mu.Lock()
	m.currentModeID = modeID
	m.mu.Unlock()
	return nil
}

// SetModel is setModel: session/set_model, checked against the session's
// available models.
func (m *Model) SetModel(ctx context.Context, modelID string) error {
	m.mu.Lock()
	conn, sid, resp, cur := m.conn, m.sessionID, m.sessionResponse, m.currentModelID
	m.mu.Unlock()
	if conn == nil || sid == "" {
		return errors.New("Not connected. Call preconnect() first.")
	}
	models, _ := mustGet(resp, "models").(*jsjson.Object)
	if available, ok := mustGet(models, "availableModels").([]any); ok {
		if !hasID(available, "modelId", modelID) {
			current := ""
			if cur != "" {
				current = fmt.Sprintf(" (Current: %q)", cur)
			}
			return fmt.Errorf("Model %q is not available%s. Available models: %s", modelID, current, idList(available, "modelId"))
		}
	}
	if _, err := conn.SetSessionModel(ctx, jsjson.Obj("sessionId", sid, "modelId", modelID)); err != nil {
		return err
	}
	m.mu.Lock()
	m.currentModelID = modelID
	m.mu.Unlock()
	return nil
}

// Cleanup is cleanup(): ForceCleanup unless PersistSession.
func (m *Model) Cleanup() {
	if m.settings.PersistSession {
		return
	}
	m.ForceCleanup()
}

// ForceCleanup stops the tool proxy and the agent and forgets the session.
func (m *Model) ForceCleanup() {
	m.mu.Lock()
	proxy, proc := m.toolProxy, m.proc
	m.toolProxy, m.proc = nil, nil
	m.conn, m.client = nil, nil
	m.sessionID, m.sessionResponse = "", nil
	m.sysChannel, m.appliedSystem, m.sessionMCP = "", appliedSystem{}, nil
	m.sessionConfig = nil
	m.pendingNotices, m.deliveredNotices = nil, nil
	m.mu.Unlock()
	if proxy != nil {
		proxy.Stop()
	}
	if proc != nil {
		if proc.Kill != nil {
			_ = proc.Kill()
		}
		_ = proc.Stdin.Close()
		_ = proc.Stdout.Close()
	}
}

// prompt sends session/prompt with the prompt hooks around it. The request
// outlives the call's ctx, as the library does not pass the abort signal on.
func (m *Model) prompt(ctx context.Context, conn *ClientSideConnection, sessionID string, content []any) (*jsjson.Object, error) {
	m.mu.Lock()
	guard := m.promptGuard
	m.mu.Unlock()
	if guard != nil {
		return guard(ctx, sessionID, func() (*jsjson.Object, error) { return m.promptUnguarded(conn, sessionID, content) })
	}
	return m.promptUnguarded(conn, sessionID, content)
}

func (m *Model) promptUnguarded(conn *ClientSideConnection, sessionID string, content []any) (*jsjson.Object, error) {
	done := make(chan struct{})
	m.mu.Lock()
	hooks := m.promptHooks
	m.inflight, m.inflightSessionID, m.inflightDone = true, sessionID, done
	m.mu.Unlock()
	if hooks.OnPromptStart != nil {
		hooks.OnPromptStart(sessionID)
	}
	resp, err := conn.Prompt(context.Background(), jsjson.Obj("sessionId", sessionID, "prompt", content))
	m.mu.Lock()
	if m.inflightDone == done {
		m.inflight, m.inflightSessionID, m.inflightDone = false, "", nil
	}
	m.mu.Unlock()
	close(done)
	if hooks.OnPromptSettled != nil {
		hooks.OnPromptSettled(sessionID, resp, err)
	}
	return resp, err
}

// partQueue is the stream's controller: unbounded, so the read loop never
// blocks on the consumer. Parts enqueued after close are dropped.
type partQueue struct {
	mu     sync.Mutex
	items  []provider.StreamPart
	closed bool
	signal chan struct{}
}

func newPartQueue() *partQueue { return &partQueue{signal: make(chan struct{}, 1)} }

func (q *partQueue) wake() {
	select {
	case q.signal <- struct{}{}:
	default:
	}
}

func (q *partQueue) enqueue(p provider.StreamPart) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.items = append(q.items, p)
	q.mu.Unlock()
	q.wake()
}

func (q *partQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.wake()
}

// next waits for a part; ok is false once closed and drained or ctx ends.
func (q *partQueue) next(ctx context.Context) (provider.StreamPart, bool, error) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			p := q.items[0]
			q.items[0] = provider.StreamPart{}
			q.items = q.items[1:]
			q.mu.Unlock()
			return p, true, nil
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return provider.StreamPart{}, false, nil
		}
		select {
		case <-q.signal:
		case <-ctx.Done():
			return provider.StreamPart{}, false, ctx.Err()
		}
	}
}

// DoStream implements provider.LanguageModel. The agent's tool calls come
// through as provider-executed calls of AgentDynamicToolName. Breaking off
// the stream, or ctx ending, is the stream's cancel: Cleanup.
func (m *Model) DoStream(ctx context.Context, opts provider.CallOptions) (*provider.StreamResult, error) {
	system, rest := m.takeSystemPrompt(opts.Prompt)
	if err := m.EnsureConnected(ctx, ExtractACPTools(opts.Tools)); err != nil {
		return nil, err
	}
	prompt := opts.Prompt
	if m.applySystemPrompt(ctx, system) {
		prompt = rest
	}
	m.mu.Lock()
	isFresh := m.isFresh
	content := ConvertMessagesToACP(prompt, isFresh)
	m.isFresh = false
	if extra := m.takePendingNoticesLocked(m.sessionID, isFresh); len(extra) > 0 {
		content = append(extra, content...)
	}
	conn, sessionID := m.conn, m.sessionID
	m.mu.Unlock()

	q := newPartQueue()
	go m.runStream(ctx, q, conn, sessionID, content)
	var once sync.Once
	cancel := func() { once.Do(m.Cleanup) }
	return &provider.StreamResult{Stream: func(yield func(provider.StreamPart) bool) {
		for {
			p, ok, err := q.next(ctx)
			if err != nil {
				cancel()
				return
			}
			if !ok {
				return
			}
			if !yield(p) {
				cancel()
				return
			}
		}
	}}, nil
}

func (m *Model) runStream(ctx context.Context, q *partQueue, conn *ClientSideConnection, sessionID string, content []any) {
	q.enqueue(provider.StreamPart{Type: provider.StreamStreamStart, Warnings: []provider.Warning{}})
	abort := make(chan struct{})
	var abortOnce sync.Once
	m.stream.mu.Lock()
	m.stream.reset()
	m.stream.clientToolAbort = func() { abortOnce.Do(func() { close(abort) }) }
	m.stream.mu.Unlock()
	m.setEmitter(q)

	type answer struct {
		resp *jsjson.Object
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		if conn == nil {
			answered <- answer{err: errors.New("Cannot read properties of null (reading 'prompt')")}
			return
		}
		resp, err := m.prompt(ctx, conn, sessionID, content)
		answered <- answer{resp, err}
	}()
	select {
	case <-abort:
		// The handler emitted finish and closed the stream.
		m.Cleanup()
	case a := <-answered:
		if a.err != nil {
			m.Cleanup()
			q.enqueue(provider.StreamPart{Type: provider.StreamError, Error: a.err})
			q.close()
			return
		}
		finish := finishWith(stopReasonToFinish(a.resp))
		m.stream.mu.Lock()
		used := m.stream.contextUsed
		m.stream.mu.Unlock()
		finish.Usage = withContextUsed(promptUsage(a.resp), used)
		q.enqueue(finish)
		q.close()
		m.Cleanup()
	}
}

// collector is doGenerate's mock controller.
type collector struct {
	text        strings.Builder
	toolCalls   []collectedCall
	toolResults map[string]any
}

type collectedCall struct {
	id, name string
	input    any
}

func (c *collector) enqueue(p provider.StreamPart) {
	switch p.Type {
	case provider.StreamTextDelta:
		c.text.WriteString(p.Delta)
	case provider.StreamToolCall:
		v, _ := jsjson.DecodeString(p.Input)
		o, _ := v.(*jsjson.Object)
		name, _ := mustGet(o, "toolName").(string)
		c.toolCalls = append(c.toolCalls, collectedCall{id: p.ToolCallID, name: name, input: undefinedIfAbsent(o, "args")})
	case provider.StreamToolResult:
		c.toolResults[p.ToolCallID] = p.Result
	}
}

func (c *collector) close() {}

// DoGenerate implements provider.LanguageModel: one prompt, collected. Each
// agent tool call is a tool-call content item whose Input is the JSON of
// its args and Result its output.
func (m *Model) DoGenerate(ctx context.Context, opts provider.CallOptions) (*provider.GenerateResult, error) {
	defer m.Cleanup()
	if err := m.EnsureConnected(ctx, nil); err != nil {
		return nil, err
	}
	m.mu.Lock()
	isFresh := m.isFresh
	content := ConvertMessagesToACP(opts.Prompt, isFresh)
	m.isFresh = false
	if extra := m.takePendingNoticesLocked(m.sessionID, isFresh); len(extra) > 0 {
		content = append(extra, content...)
	}
	conn, sessionID := m.conn, m.sessionID
	m.mu.Unlock()
	col := &collector{toolResults: map[string]any{}}
	m.stream.mu.Lock()
	m.stream.reset()
	m.stream.mu.Unlock()
	m.setEmitter(col)
	if conn == nil {
		return nil, errors.New("Cannot read properties of null (reading 'prompt')")
	}
	resp, err := m.prompt(ctx, conn, sessionID, content)
	if err != nil {
		return nil, err
	}
	out := []provider.Content{}
	text := col.text.String()
	if strings.TrimSpace(text) != "" {
		out = append(out, provider.Content{Type: provider.PartText, Text: text})
	}
	for _, tc := range col.toolCalls {
		out = append(out, provider.Content{
			Type:       provider.StreamToolCall,
			ToolCallID: tc.id,
			ToolName:   tc.name,
			Input:      jsjson.MarshalString(tc.input),
			Result:     col.toolResults[tc.id],
		})
	}
	return &provider.GenerateResult{
		Content:      out,
		FinishReason: stopReasonToFinish(resp),
		Usage:        *promptUsage(resp),
		Warnings:     []provider.Warning{},
	}, nil
}

// Provider is ACPProvider: one model per provider.
type Provider struct {
	settings Settings
	mu       sync.Mutex
	model    *Model
}

// NewProvider is createACPProvider(settings).
func NewProvider(settings Settings) *Provider { return &Provider{settings: settings} }

// LanguageModel is languageModel(modelId, modeId): the provider's model,
// created on first use; non-empty ids replace the model's.
func (p *Provider) LanguageModel(modelID, modeID string) *Model {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.model == nil {
		p.model = NewModel(modelID, modeID, p.settings)
	}
	if modelID != "" {
		p.model.SetModelID(modelID)
	}
	if modeID != "" {
		p.model.SetModeID(modeID)
	}
	return p.model
}

// Call is call(): LanguageModel("", "").
func (p *Provider) Call() *Model { return p.LanguageModel("", "") }

// Model is the provider's model, nil before LanguageModel.
func (p *Provider) Model() *Model {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.model
}

// Tools is the provider's tools (nil before a model exists).
func (p *Provider) Tools() *ai.ToolSet {
	if m := p.Model(); m != nil {
		return m.Tools()
	}
	return nil
}

// SessionID is getSessionId ("" when none).
func (p *Provider) SessionID() string {
	if m := p.Model(); m != nil {
		return m.SessionID()
	}
	return ""
}

// InitSession is initSession(tools).
func (p *Provider) InitSession(ctx context.Context, tools *ai.ToolSet) (*jsjson.Object, error) {
	return p.Call().InitSession(ctx, tools)
}

// Connect is connect(): spawn and initialize without a session.
func (p *Provider) Connect(ctx context.Context) error { return p.Call().ConnectClient(ctx) }

var errNoModel = errors.New("No model initialized. Call languageModel() first.")

// SetMode is setMode(modeId).
func (p *Provider) SetMode(ctx context.Context, modeID string) error {
	m := p.Model()
	if m == nil {
		return errNoModel
	}
	return m.SetMode(ctx, modeID)
}

// SetModel is setModel(modelId).
func (p *Provider) SetModel(ctx context.Context, modelID string) error {
	m := p.Model()
	if m == nil {
		return errNoModel
	}
	return m.SetModel(ctx, modelID)
}

// Cleanup is cleanup(): the model's ForceCleanup.
func (p *Provider) Cleanup() {
	if m := p.Model(); m != nil {
		m.ForceCleanup()
	}
}
