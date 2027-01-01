package herdr

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// LocalHostID is this computer's herdr.
const LocalHostID = "local"

// Backend is where a herdr host's API lives: the local server's /api/herdr
// routes, or a remembered computer's at /api/herdr-remote/<token>/<host> on
// the same server (backend.ts).
type Backend struct {
	// HostID is LocalHostID or the remembered host's id.
	HostID string
	// Base is http://127.0.0.1:port, plus the remote prefix for a remote host.
	Base string
	HTTP *http.Client
}

// BackendFor is backendFor: the local base, or the remote prefix on it.
func BackendFor(hostID, base, token string) *Backend {
	base = strings.TrimRight(base, "/")
	if hostID != LocalHostID {
		base = base + "/api/herdr-remote/" + token + "/" + hostID
	}
	return &Backend{HostID: hostID, Base: base, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

// URL is the full URL of path.
func (b *Backend) URL(path string) string { return b.Base + path }

// WSURL is the websocket URL of path.
func (b *Backend) WSURL(path string) string {
	if strings.HasPrefix(b.Base, "http") {
		return "ws" + strings.TrimPrefix(b.Base, "http") + path
	}
	return b.Base + path
}

// Response is an answer: its status and its body as JSON (nil when it is
// none: an older Alma answers unknown routes with its web app).
type Response struct {
	Status int
	OK     bool
	JSON   any
	Raw    []byte
}

// Request sends body (nil for none) with the given headers.
func (b *Backend) Request(ctx context.Context, method, path string, body io.Reader, header map[string]string) (Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, b.URL(path), body)
	if err != nil {
		return Response{}, err
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	hc := b.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return Response{}, err
	}
	r := Response{Status: res.StatusCode, OK: res.StatusCode >= 200 && res.StatusCode <= 299, Raw: raw}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &r.JSON)
	}
	return r, nil
}

// JSONRequest sends v as JSON.
func (b *Backend) JSONRequest(ctx context.Context, method, path string, v any) (Response, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return Response{}, err
	}
	return b.Request(ctx, method, path, bytes.NewReader(data), map[string]string{"content-type": "application/json"})
}

// Get is a GET of path.
func (b *Backend) Get(ctx context.Context, path string) (Response, error) {
	return b.Request(ctx, http.MethodGet, path, nil, nil)
}

// Post posts v as JSON.
func (b *Backend) Post(ctx context.Context, path string, v any) (Response, error) {
	return b.JSONRequest(ctx, http.MethodPost, path, v)
}

// Put puts v as JSON.
func (b *Backend) Put(ctx context.Context, path string, v any) (Response, error) {
	return b.JSONRequest(ctx, http.MethodPut, path, v)
}

// AgentError is herdr's or the host's error, in its words.
type AgentError struct{ Message string }

func (e *AgentError) Error() string { return e.Message }

func errMsg(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// LacksMethod is herdr's answer to a method it doesn't know, or an older
// host's to one it doesn't let clients call.
func LacksMethod(err error) bool {
	m := errMsg(err)
	return strings.Contains(m, "unknown variant") || strings.Contains(m, "not available from the phone")
}

// PromptNotReady is the answer to a prompt for an agent herdr never saw
// ready, or a herdr before 0.7.5's, which has no agent.prompt ("invalid
// request: unknown variant `agent.prompt`"): either way the text is pasted.
func PromptNotReady(err error) bool {
	m := errMsg(err)
	return strings.Contains(m, "is not an active named agent") || strings.Contains(m, "unknown variant")
}

// ShellNotReady is the answer to agent.start in a shell not at its prompt yet.
func ShellNotReady(err error) bool {
	return strings.Contains(errMsg(err), "not an available shell")
}

// Availability is whether the host's Alma has herdr support.
type Availability int

// The availabilities: unknown until the host answers.
const (
	AvailUnknown Availability = iota
	AvailYes
	AvailNo
)

// RestartPhase is where an agent restart is.
type RestartPhase string

// The restart phases.
const (
	RestartQuitting  RestartPhase = "quitting"
	RestartReopening RestartPhase = "reopening"
	RestartReady     RestartPhase = "ready"
	RestartDone      RestartPhase = "done"
	RestartFailed    RestartPhase = "failed"
)

// Restart is one agent restart (AgentRestart).
type Restart struct {
	Phase RestartPhase
	// Message is the failure's, when Phase is RestartFailed.
	Message    string
	AgentName  string
	ThenPrompt string
	Started    time.Time
	Finished   time.Time
	// Lost: the request was cut off, so the snapshot says when it's done.
	Lost        bool
	AfterItemID string
	Anchored    bool
}

// Running is quitting or reopening.
func (r Restart) Running() bool { return r.Phase == RestartQuitting || r.Phase == RestartReopening }

// SetupPhase is how far Herdr Core is from running on a host.
type SetupPhase string

const (
	// SetupMissing: not installed; the host's Alma can install it.
	SetupMissing SetupPhase = "missing"
	// SetupStopped: installed, not running; the host's Alma can start it.
	SetupStopped     SetupPhase = "stopped"
	SetupInstalling  SetupPhase = "installing"
	SetupStarting    SetupPhase = "starting"
	SetupUnsupported SetupPhase = "unsupported"
)

// Setup is Herdr Core's setup on a host, as its Alma says.
type Setup struct {
	Phase SetupPhase
	// Error is what went wrong with the last install or start.
	Error string
	// Code is what kind of failure Error is: network, region, checksum,
	// disk, permission, timeout, unsupported, needs or failed.
	Code string
	// Log is the installer's output, for a failure's report.
	Log string
	// Step is where an install stands: download, install or start.
	Step string
	// Progress is the download's fraction (0–1); -1 when unknown.
	Progress float64
	// Agents are the coding agents the host's Alma is installing, or
	// installed or failed to in this run (onboard); sent online too.
	Agents []AgentInstall
	// Installable are the agents the host's Alma can install; nil from an
	// older one, which can't.
	Installable []AgentKind
}

// AgentInstall is one coding agent being installed on a host.
type AgentInstall struct {
	Kind AgentKind
	Name string
	// Phase is queued, installing, installed or failed.
	Phase    string
	Step     string
	Progress float64
	Error    string
	Code     string
	Log      string
}

// Busy is whether the install waits or runs.
func (j AgentInstall) Busy() bool { return j.Phase == "queued" || j.Phase == "installing" }

// AgentsBusy is whether any agent install waits or runs.
func (s Setup) AgentsBusy() bool {
	for _, j := range s.Agents {
		if j.Busy() {
			return true
		}
	}
	return false
}

func jprogress(m map[string]any) float64 {
	if v, ok := m["progress"].(float64); ok {
		return v
	}
	return -1
}

// parseSetup reads /ws/herdr's and the setup routes' setup state.
func parseSetup(m map[string]any) Setup {
	str := func(k string) string { v, _ := m[k].(string); return v }
	st := Setup{Phase: SetupPhase(str("phase")), Error: str("error"), Code: str("code"), Log: str("log"), Step: str("step"), Progress: jprogress(m)}
	if l, ok := m["agents"].([]any); ok {
		for _, x := range l {
			j := jobj(x)
			g := func(k string) string { v, _ := j[k].(string); return v }
			if g("kind") == "" {
				continue
			}
			st.Agents = append(st.Agents, AgentInstall{Kind: AgentKind(g("kind")), Name: g("name"), Phase: g("phase"), Step: g("step"), Progress: jprogress(j), Error: g("error"), Code: g("code"), Log: g("log")})
		}
	}
	if l, ok := m["installable"].([]any); ok {
		st.Installable = []AgentKind{}
		for _, x := range l {
			if k, ok := x.(string); ok && k != "" {
				st.Installable = append(st.Installable, AgentKind(k))
			}
		}
	}
	return st
}

// State is one host's agents (AgentsState). A State and everything in it is
// never mutated once published: read it freely from any goroutine.
type State struct {
	Available Availability
	// HerdrOnline is whether herdr runs on the host.
	HerdrOnline bool
	// OfflineReason is why herdr is offline, as the host's Alma says.
	OfflineReason string
	// Setup is where setting up Herdr Core on the host stands while herdr
	// is offline; zero when the host's Alma doesn't say (an older one).
	Setup    Setup
	Snapshot Snapshot
	// Seq changes whenever Snapshot does (the TS compares identities).
	Seq uint64
	// Connected: the socket is open and has said something.
	Connected bool
	// Live: the snapshot came from the host, not from before a reconnect.
	Live bool
	// NoDisplay: the host has no desktop to show, a server nobody is signed
	// in to; DisplayAsked once its Alma said (display.go).
	NoDisplay, DisplayAsked bool
	// Muted and MutedTabs are nil when the host's Alma can't mute.
	Muted     map[string]bool
	MutedTabs map[string]bool
	// Pins are the tabs pinned to the top of the agents list, in pin order,
	// kept by the host's Alma for all its clients; nil when it doesn't keep
	// them (an older one), and the app keeps its own.
	Pins []string
	// PinnedWorkspaces are the workspaces pinned to the front of the workspace
	// list, in pin order, kept by the host's Alma alongside Pins; nil when an
	// older Alma doesn't keep workspace pins yet.
	PinnedWorkspaces []string
	// Groups maps tab ID → ThreadGroup on this host; nil when the host is
	// an older Alma that doesn't keep groups (the app falls back to local prefs).
	Groups map[string]ThreadGroup
	// Later maps tab ID → unix ms expiry on this host; nil when the host is
	// an older Alma that doesn't keep Later (the app falls back to local prefs).
	Later map[string]int64
	// DoneTabs maps tab ID → unix ms it was marked Done on this host; nil when
	// the host's Alma keeps none, and nothing offers it.
	DoneTabs map[string]int64
	// SmartCategories holds the host's AI-generated session classification state;
	// nil when the host's Alma does not support smart categories yet.
	SmartCategories *SmartCategoriesState
	Restarts map[string]Restart
	// Archived is how many chats the host's Alma archived (archive.go);
	// CanArchive is false against an older one, which can't.
	Archived   int
	CanArchive bool
	// Installed is the agents a new tab can start on the host (its
	// /api/herdr/agents); nil when it can't tell or is an older Alma, and
	// the menus list every kind.
	Installed []AgentKind
	// Installable is what /api/herdr/agents says the host's Alma can
	// install; nil from an older one. Non-nil with Installed nil: the host
	// has no coding agent.
	Installable []AgentKind
	// Accounts is the further logins of Claude Code and Codex a new chat
	// there can start on (accounts.go); none when the host has none, or
	// can't start on one.
	Accounts []AgentAccount
	// Migration is where moving the old herdr's chats into Herdr Core
	// stands (migrate.go); Moves maps each pane that moved to its new one.
	Migration Migration
	Moves     map[string]string
}

// How /api/herdr/info is retried while the host can't be reached; vars so
// tests can shorten them.
var (
	infoRetryFirst = 3 * time.Second
	infoRetryMax   = 30 * time.Second
)

const startAttempts = 60

var (
	// startRetryFor is the wait between agent.start asks while the new
	// shell comes up; tests shorten it.
	startRetryFor = 500 * time.Millisecond
	promptSettle  = 30 * time.Second
	promptRetry   = 500 * time.Millisecond
)

// Store is the coding agents on one herdr host: state over /ws/herdr,
// actions over /api/herdr/rpc (agentsStore.ts).
type Store struct {
	Backend *Backend

	mu     sync.Mutex
	st     State
	subs   map[int]func()
	nsub   int
	cancel context.CancelFunc
	conn   *websocket.Conn
	// agentsAsk counts asks for the installed agents (loadAgentsIn).
	agentsAsk int
	// worktreeSteps hears the steps of the worktrees being made for this
	// app, by the id each was asked for under (NewAgentTabSteps).
	worktreeSteps map[string]func(WorktreeStep)
}

// WorktreeStep is where making a worktree is, as the host's Alma says over
// /ws/herdr (electron/herdr/worktree.ts): Step is repo (Detail: the
// repository's name), fetch (the remote), base (the start point), dir (the
// folder, ~ for home), branch (the new one) or open (the tab is opening).
type WorktreeStep struct {
	Step, Detail string
}

// NewStore returns a stopped store for b.
func NewStore(b *Backend) *Store {
	return &Store{Backend: b, st: State{HerdrOnline: true, Restarts: map[string]Restart{}}, subs: map[int]func(){}}
}

// State is the current state.
func (s *Store) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

// Subscribe calls fn after every change, on whatever goroutine made it.
func (s *Store) Subscribe(fn func()) (unsubscribe func()) {
	s.mu.Lock()
	id := s.nsub
	s.nsub++
	s.subs[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}
}

// update applies f to the state under the lock, then tells the listeners.
func (s *Store) update(f func(st *State)) {
	s.mu.Lock()
	f(&s.st)
	fns := make([]func(), 0, len(s.subs))
	for _, fn := range s.subs {
		fns = append(fns, fn)
	}
	s.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// Start runs the store until Stop; a running store stays as it is.
func (s *Store) Start() {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.mu.Unlock()
	go s.run(ctx)
}

// Stop ends the loop and closes the socket.
func (s *Store) Stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	c := s.conn
	s.conn = nil
	s.mu.Unlock()
	if c != nil {
		c.CloseNow()
	}
}

// Kick: after the tunnel changed roads or the window woke, a dead socket
// redials now.
func (s *Store) Kick() {
	if s.State().Available == AvailNo {
		s.update(func(st *State) { st.Available = AvailUnknown })
		s.Stop()
		s.Start()
		return
	}
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c != nil {
		c.CloseNow()
	}
}

// Restart starts over on a link that was just started over; what is on
// screen stays until the new snapshot.
func (s *Store) Restart() {
	if s.State().Available == AvailNo {
		s.update(func(st *State) { st.Available = AvailUnknown })
	}
	s.Stop()
	s.Start()
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (s *Store) run(ctx context.Context) {
	// An older Alma answers unknown routes with its web app, not JSON.
	// A 5xx is no answer from the host's Alma at all: the remote proxy's
	// host_unreachable while the computer sleeps. Taking it for "too old"
	// stopped the store until the registry's heal, minutes later (Discord:
	// pseudoyu), so it is retried like a failed request.
	retry := infoRetryFirst
	for s.State().Available == AvailUnknown && ctx.Err() == nil {
		r, err := s.Backend.Get(ctx, "/api/herdr/info")
		if err != nil || r.Status >= 500 {
			sleepCtx(ctx, retry)
			retry = min(retry*2, infoRetryMax)
			continue
		}
		_, isBool := jobj(r.JSON)["online"].(bool)
		ok := r.OK && isBool
		s.update(func(st *State) {
			if ok {
				st.Available = AvailYes
			} else {
				st.Available = AvailNo
			}
		})
	}
	if s.State().Available != AvailYes || ctx.Err() != nil {
		s.loadDisplay(ctx) // no herdr there, but Remote Desktop needs none
		return
	}
	go s.loadMutes(ctx)
	go s.loadPins(ctx)
	go s.loadGroups(ctx)
	go s.loadLater(ctx)
	go s.loadDone(ctx)
	go s.loadAgents(ctx)
	delay := time.Second
	// A socket that just closed redials once straight away before the page
	// says it lost the host: a tunnel moving between the relay and the LAN
	// closes every socket on purpose and is back within a second.
	redialNow := false
	for ctx.Err() == nil {
		heard := s.listen(ctx)
		if ctx.Err() != nil {
			return
		}
		if heard {
			delay = time.Second
			redialNow = true
			sleepCtx(ctx, 200*time.Millisecond)
			continue
		}
		if redialNow {
			redialNow = false
			sleepCtx(ctx, 300*time.Millisecond)
			continue
		}
		s.update(func(st *State) { st.Connected = false })
		sleepCtx(ctx, delay)
		delay = min(delay*2, 8*time.Second)
	}
}

// listen is one socket's life; true when it delivered anything.
func (s *Store) listen(ctx context.Context) bool {
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	c, _, err := websocket.Dial(dctx, s.Backend.WSURL("/ws/herdr?client=desktop&delta=1"), nil)
	cancel()
	if err != nil {
		return false
	}
	go s.loadDisplay(ctx)
	c.SetReadLimit(64 << 20)
	s.mu.Lock()
	s.conn = c
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.conn == c {
			s.conn = nil
		}
		s.mu.Unlock()
		c.CloseNow()
	}()
	heard := false
	// The last snapshot as sent and its number, for the deltas that follow it (delta.go).
	var raw map[string]any
	var seq float64
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return heard
		}
		var j map[string]any
		if json.Unmarshal(data, &j) != nil {
			continue
		}
		heard = true
		switch j["type"] {
		case "snapshot":
			raw, _ = j["snapshot"].(map[string]any)
			seq, _ = j["seq"].(float64)
		case "snapshot_delta":
			n, _ := j["seq"].(float64)
			var next map[string]any
			ok := raw != nil && n == seq+1
			if ok {
				next, ok = applySnapshotDelta(raw, j)
			}
			if !ok {
				// Doesn't follow what is held here: redial for a whole snapshot.
				return heard
			}
			raw, seq = next, n
			j = map[string]any{"type": "snapshot", "snapshot": next}
		}
		s.apply(j)
	}
}

func (s *Store) apply(j map[string]any) {
	switch j["type"] {
	case "snapshot":
		snap := ParseSnapshot(j["snapshot"])
		s.update(func(st *State) {
			st.Connected = true
			st.Snapshot = snap
			st.Seq++
			st.Live = true
		})
		s.followRestarts()
	case "accounts": // one was added, renamed or removed
		s.RefreshAgents()
	case "herdr":
		online := j["online"] != false
		reason := ""
		if r, ok := j["reason"].(string); ok && !online {
			reason = r
		}
		var setup Setup
		if m, ok := j["setup"].(map[string]any); ok {
			setup = parseSetup(m)
			if online {
				// Online, only the agents being installed count.
				setup = Setup{Agents: setup.Agents, Installable: setup.Installable}
			}
		}
		// An agent just installed: the New Tab menus list it.
		newly := false
		before := s.State().Setup.Agents
		for _, j := range setup.Agents {
			if j.Phase != "installed" {
				continue
			}
			was := false
			for _, b := range before {
				was = was || (b.Kind == j.Kind && b.Phase == "installed")
			}
			newly = newly || !was
		}
		s.update(func(st *State) {
			st.Connected = true
			if online && !st.HerdrOnline && len(st.Snapshot.Workspaces) == 0 && len(st.Snapshot.Panes) == 0 {
				// Back from offline: the blank held is offline's, not this
				// herdr's (its snapshot comes next). Live on it read every
				// chat as closed and every pin as gone for that moment.
				st.Live = false
			}
			st.HerdrOnline = online
			st.OfflineReason = reason
			st.Setup = setup
			if !online {
				st.Snapshot = Snapshot{}
				st.Seq++
				st.Live = true
			}
		})
		if newly {
			s.RefreshAgents()
		}
	case "pins":
		s.takePins(j)
	case "groups":
		s.takeGroups(j)
	case "later":
		s.takeLater(j)
	case "done":
		s.takeDone(j)
	case "smart_categories":
		s.takeSmartCategories(j)
	case "archived":
		n, _ := jnum(j, "count")
		s.update(func(st *State) { st.CanArchive, st.Archived = true, n })
	case "migrate":
		m := parseMigration(j)
		s.update(func(st *State) { st.Migration = m })
	case "moved":
		if m, ok := parseMoved(j); ok {
			s.takeMoved(m)
		}
	case "worktree_progress":
		id, _ := j["id"].(string)
		step, _ := j["step"].(string)
		detail, _ := j["detail"].(string)
		s.mu.Lock()
		fn := s.worktreeSteps[id]
		s.mu.Unlock()
		if fn != nil && step != "" {
			fn(WorktreeStep{Step: step, Detail: detail})
		}
	default:
		// Status changes reach the user through the snapshot.
		if !s.State().Connected {
			s.update(func(st *State) { st.Connected = true })
		}
	}
}

// ---- actions ----

func (s *Store) rpc(ctx context.Context, method string, params map[string]any) (any, string, error) {
	if params == nil {
		params = map[string]any{}
	}
	r, err := s.Backend.Post(ctx, "/api/herdr/rpc", map[string]any{"method": method, "params": params})
	if err != nil {
		return nil, "", err
	}
	j := jobj(r.JSON)
	if e, ok := j["error"]; ok && e != nil && e != false {
		msg, code := rpcErrText(e, method)
		return nil, code, &AgentError{msg}
	}
	if !r.OK {
		return nil, "", &AgentError{fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
	}
	return j["result"], "", nil
}

// RPC calls a herdr method; the result is the decoded "result".
func (s *Store) RPC(ctx context.Context, method string, params map[string]any) (any, error) {
	res, _, err := s.rpc(ctx, method, params)
	return res, err
}

// InstallCore asks the host's Alma to install Herdr Core and start it.
// Progress and failure come back over /ws/herdr as State.Setup.
func (s *Store) InstallCore(ctx context.Context) error {
	return s.setupCall(ctx, "/api/herdr/setup/install")
}

// StartCore asks the host's Alma to start Herdr Core.
func (s *Store) StartCore(ctx context.Context) error {
	return s.setupCall(ctx, "/api/herdr/setup/start")
}

// Onboard asks the host's Alma to set up everything a first look at the
// agents needs: Herdr Core installed and started, and the coding agents
// given (nil: Claude Code, when the host has none) installed. Progress and
// failures come back over /ws/herdr as State.Setup. An older Alma, which
// can't, gets Herdr Core's install alone.
func (s *Store) Onboard(ctx context.Context, agents []AgentKind) error {
	body := map[string]any{}
	if agents != nil {
		body["agents"] = agents
	}
	err := s.setupCallWith(ctx, "/api/herdr/setup/onboard", body, 20*time.Minute)
	if e, ok := err.(*setupHTTPError); ok && e.status == http.StatusNotFound {
		return s.InstallCore(ctx)
	}
	if err == nil {
		s.RefreshAgents()
	}
	return err
}

// InstallAgent asks the host's Alma to install a coding agent with its
// vendor's installer; progress comes back over /ws/herdr.
func (s *Store) InstallAgent(ctx context.Context, kind AgentKind) error {
	err := s.setupCallWith(ctx, "/api/herdr/agents/install", map[string]any{"kind": kind}, 15*time.Minute)
	s.RefreshAgents()
	return err
}

// DismissAgentInstall takes a finished or failed install off the list.
func (s *Store) DismissAgentInstall(ctx context.Context, kind AgentKind) error {
	_, err := s.Backend.Post(ctx, "/api/herdr/agents/dismiss", map[string]any{"kind": kind})
	return err
}

// setupHTTPError is a setup route's failure answer.
type setupHTTPError struct {
	status int
	msg    string
}

func (e *setupHTTPError) Error() string { return e.msg }

func (s *Store) setupCall(ctx context.Context, path string) error {
	err := s.setupCallWith(ctx, path, map[string]any{}, 6*time.Minute)
	if e, ok := err.(*setupHTTPError); ok {
		return &AgentError{e.msg}
	}
	return err
}

func (s *Store) setupCallWith(ctx context.Context, path string, body map[string]any, timeout time.Duration) error {
	// An install downloads Herdr Core: longer than the API's usual minute.
	b := *s.Backend
	b.HTTP = &http.Client{Timeout: timeout}
	if s.Backend.HTTP != nil {
		b.HTTP.Transport = s.Backend.HTTP.Transport
	}
	r, err := b.Post(ctx, path, body)
	if err != nil {
		return err
	}
	if !r.OK {
		msg, _ := jobj(jobj(r.JSON)["error"])["message"].(string)
		if msg == "" {
			msg, _ = jobj(r.JSON)["error"].(string)
		}
		if msg == "" {
			msg = fmt.Sprintf("The computer answered with HTTP %d.", r.Status)
		}
		return &setupHTTPError{status: r.Status, msg: msg}
	}
	return nil
}

// Prompt sends text to the pane's agent; one herdr never saw ready gets it
// pasted and Enter pressed, as the phone does.
func (s *Store) Prompt(ctx context.Context, p Pane, text string) (any, error) {
	res, err := s.RPC(ctx, "agent.prompt", map[string]any{"target": p.ID, "text": text})
	if err == nil || !PromptNotReady(err) {
		return res, err
	}
	if _, err := s.RPC(ctx, "pane.send_text", map[string]any{"pane_id": p.ID, "text": "\x1b[200~" + text + "\x1b[201~"}); err != nil {
		return nil, err
	}
	sleepCtx(ctx, 150*time.Millisecond)
	return s.RPC(ctx, "pane.send_keys", map[string]any{"pane_id": p.ID, "keys": []string{"enter"}})
}

// SendKeys presses keys in the pane.
// SendQueuedNowKeys is Claude Code's send-now key (ctrl+x ctrl+s): the
// messages queued while it works go in at once, at the next step it can take
// them, instead of after its turn. Not a stop: the turn goes on.
var SendQueuedNowKeys = []string{"ctrl+x", "ctrl+s"}

func (s *Store) SendKeys(ctx context.Context, p Pane, keys []string) (any, error) {
	return s.RPC(ctx, "pane.send_keys", map[string]any{"pane_id": p.ID, "keys": keys})
}

// SendText types text in the pane.
func (s *Store) SendText(ctx context.Context, p Pane, text string) (any, error) {
	return s.RPC(ctx, "pane.send_text", map[string]any{"pane_id": p.ID, "text": text})
}

// Screen is the text the pane shows now; ansi keeps colors.
func (s *Store) Screen(ctx context.Context, p Pane, ansi bool) (string, error) {
	format := "text"
	if ansi {
		format = "ansi"
	}
	res, err := s.RPC(ctx, "pane.read", map[string]any{"pane_id": p.ID, "source": "visible", "format": format})
	if err != nil {
		return "", err
	}
	t, _ := jobj(jobj(res)["read"])["text"].(string)
	return t, nil
}

// ---- restart ----

func (s *Store) patchRestart(id string, f func(r *Restart), remove bool) {
	s.update(func(st *State) {
		r, ok := st.Restarts[id]
		if !ok {
			return
		}
		m := make(map[string]Restart, len(st.Restarts))
		for k, v := range st.Restarts {
			m[k] = v
		}
		if remove {
			delete(m, id)
		} else {
			f(&r)
			m[id] = r
		}
		st.Restarts = m
	})
}

// RestartAgent quits the pane's agent and opens its session again, then
// sends thenPrompt. The host does it in one request.
func (s *Store) RestartAgent(p Pane, thenPrompt string) {
	st := s.State()
	if !PaneCanRestart(p) || st.Restarts[p.ID].Running() {
		return
	}
	id, name := p.ID, PaneAgentName(p)
	s.update(func(st *State) {
		m := make(map[string]Restart, len(st.Restarts)+1)
		for k, v := range st.Restarts {
			m[k] = v
		}
		m[id] = Restart{Phase: RestartQuitting, AgentName: name, ThenPrompt: thenPrompt, Started: time.Now()}
		st.Restarts = m
	})
	go func() {
		body := map[string]string{"pane_id": id}
		if thenPrompt != "" {
			body["then_prompt"] = thenPrompt
		}
		if p.Disconnected != nil {
			if p.Disconnected.Agent != "" {
				body["agent"] = p.Disconnected.Agent
			}
			if p.Disconnected.SessionID != "" {
				body["session_id"] = p.Disconnected.SessionID
			}
		}
		r, err := s.Backend.Post(context.Background(), "/api/herdr/restart-agent", body)
		if err != nil {
			// The host carries on without us: follow it in the snapshot.
			s.patchRestart(id, func(r *Restart) { r.Lost = true }, false)
			s.followRestarts()
			time.Sleep(90 * time.Second)
			if s.State().Restarts[id].Running() {
				s.failRestart(id, "Lost touch with the computer while "+name+" restarted. Check the screen.")
			}
			return
		}
		e := jobj(jobj(r.JSON)["error"])
		switch {
		case r.Status == 404:
			s.failRestart(id, "Update Alma on that computer to restart "+name+" from here.")
		case e != nil:
			code, _ := e["code"].(string)
			msg, _ := e["message"].(string)
			s.failRestart(id, RestartErrorMessage(code, msg, name))
		case !r.OK:
			s.failRestart(id, fmt.Sprintf("The computer answered with HTTP %d.", r.Status))
		default:
			s.finishRestart(id)
		}
	}()
}

// SetPermissionMode switches a supported agent pane between "ask" and
// "bypass" via POST /api/herdr/permission-mode. Sleeping panes update in place;
// live panes restart on the same session with updated flags.
func (s *Store) SetPermissionMode(p Pane, mode string) {
	if mode != PermissionModeAsk && mode != PermissionModeBypass {
		return
	}
	st := s.State()
	if !PaneCanSetPermission(p) || st.Restarts[p.ID].Running() {
		return
	}
	id, name := p.ID, PaneAgentName(p)
	body := map[string]string{"pane_id": id, "mode": mode}
	if p.SessionID != "" {
		body["session_id"] = p.SessionID
	}
	if p.Disconnected != nil {
		if p.Disconnected.Agent != "" {
			body["agent"] = p.Disconnected.Agent
		}
		if p.Disconnected.SessionID != "" {
			body["session_id"] = p.Disconnected.SessionID
		}
	}
	if p.Sleeping {
		go func() {
			_, _ = s.Backend.Post(context.Background(), "/api/herdr/permission-mode", body)
			s.Kick()
		}()
		return
	}
	s.update(func(st *State) {
		m := make(map[string]Restart, len(st.Restarts)+1)
		for k, v := range st.Restarts {
			m[k] = v
		}
		m[id] = Restart{Phase: RestartQuitting, AgentName: name, Started: time.Now()}
		st.Restarts = m
	})
	go func() {
		r, err := s.Backend.Post(context.Background(), "/api/herdr/permission-mode", body)
		if err != nil {
			s.patchRestart(id, func(r *Restart) { r.Lost = true }, false)
			s.followRestarts()
			time.Sleep(90 * time.Second)
			if s.State().Restarts[id].Running() {
				s.failRestart(id, "Lost touch with the computer while switching "+name+"'s permission mode. Check the screen.")
			}
			return
		}
		e := jobj(jobj(r.JSON)["error"])
		switch {
		case r.Status == 404:
			s.failRestart(id, "Update Alma on that computer to switch "+name+"'s permission mode from here.")
		case e != nil:
			code, _ := e["code"].(string)
			msg, _ := e["message"].(string)
			s.failRestart(id, RestartErrorMessage(code, msg, name))
		case !r.OK:
			s.failRestart(id, fmt.Sprintf("The computer answered with HTTP %d.", r.Status))
		default:
			s.finishRestart(id)
			s.Kick()
		}
	}()
}

// DismissRestart forgets a finished restart.
func (s *Store) DismissRestart(paneID string) {
	if r, ok := s.State().Restarts[paneID]; ok && !r.Running() {
		s.patchRestart(paneID, nil, true)
	}
}

// AnchorRestart places the "Restarted" line after afterItemID, once.
func (s *Store) AnchorRestart(paneID, afterItemID string) {
	if r, ok := s.State().Restarts[paneID]; ok && !r.Anchored {
		s.patchRestart(paneID, func(r *Restart) { r.AfterItemID, r.Anchored = afterItemID, true }, false)
	}
}

func (s *Store) followRestarts() {
	st := s.State()
	for id, r := range st.Restarts {
		if !r.Running() {
			continue
		}
		p := st.Snapshot.FindPane(id)
		if p == nil {
			continue
		}
		if p.Agent == "" && r.Phase == RestartQuitting {
			s.patchRestart(id, func(r *Restart) { r.Phase = RestartReopening }, false)
		} else if p.Agent != "" && r.Phase == RestartReopening && r.Lost {
			s.finishRestart(id)
		}
	}
}

func (s *Store) finishRestart(id string) {
	if !s.State().Restarts[id].Running() {
		return
	}
	s.patchRestart(id, func(r *Restart) { r.Phase, r.Finished = RestartReady, time.Now() }, false)
	time.AfterFunc(1500*time.Millisecond, func() {
		if s.State().Restarts[id].Phase == RestartReady {
			s.patchRestart(id, func(r *Restart) { r.Phase = RestartDone }, false)
		}
	})
}

func (s *Store) failRestart(id, msg string) {
	s.patchRestart(id, func(r *Restart) { r.Phase, r.Message = RestartFailed, msg }, false)
}

// ---- tabs and workspaces ----

// NewAgentTab opens a tab in ws and starts agent in it (a bare shell when
// agent is ""); returns its pane ("" when herdr named none) as soon as
// herdr names it: the snapshot lists it a moment later, a poll later when
// the hub's read missed it, and waiting for that kept the page the person
// was on up for seconds (Discord: smithereens).
func (s *Store) NewAgentTab(ctx context.Context, ws Workspace, cwd string, agent AgentKind, worktree bool) (string, error) {
	return s.NewAgentTabSteps(ctx, ws, cwd, agent, worktree, nil)
}

// NewAgentTabWithPerm is NewAgentTab with an explicit per-pane permission mode
// override ("ask", "bypass", or "" for the global default).
func (s *Store) NewAgentTabWithPerm(ctx context.Context, ws Workspace, cwd string, agent AgentKind, worktree bool, permMode string) (string, error) {
	return s.NewAgentTabStepsWithPerm(ctx, ws, cwd, agent, worktree, permMode, nil)
}

func (s *Store) createTabSteps(ctx context.Context, ws Workspace, cwd string, worktree bool, onStep func(WorktreeStep)) (string, error) {
	params := map[string]any{"workspace_id": ws.ID, "focus": false}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if worktree {
		params["worktree"] = true // the computer's Alma makes it (electron/herdr/worktree.ts)
		if onStep != nil {
			id := "wt-" + randHex8() + randHex8()
			params["worktree"] = map[string]any{"progress": id}
			s.mu.Lock()
			if s.worktreeSteps == nil {
				s.worktreeSteps = map[string]func(WorktreeStep){}
			}
			s.worktreeSteps[id] = onStep
			s.mu.Unlock()
			defer func() {
				s.mu.Lock()
				delete(s.worktreeSteps, id)
				s.mu.Unlock()
			}()
		}
	}
	res, err := s.RPC(ctx, "tab.create", params)
	if err != nil {
		return "", err
	}
	return FirstString("pane_id", res), nil
}

// NewAgentTabSteps is NewAgentTab, with onStep hearing each step of making
// the worktree as the host's Alma takes it (an older one says nothing).
func (s *Store) NewAgentTabSteps(ctx context.Context, ws Workspace, cwd string, agent AgentKind, worktree bool, onStep func(WorktreeStep)) (string, error) {
	return s.NewAgentTabStepsWithPerm(ctx, ws, cwd, agent, worktree, "", onStep)
}

// NewAgentTabStepsWithPerm is NewAgentTabSteps with an explicit permission mode
// override ("ask", "bypass", or "" for the global default).
func (s *Store) NewAgentTabStepsWithPerm(ctx context.Context, ws Workspace, cwd string, agent AgentKind, worktree bool, permMode string, onStep func(WorktreeStep)) (string, error) {
	paneID, err := s.createTabSteps(ctx, ws, cwd, worktree, onStep)
	if err != nil || paneID == "" {
		return paneID, err
	}
	if agent != "" {
		go s.startAgentWithPerm(agent, paneID, permMode)
	}
	return paneID, nil
}

// NewAgentTabPromptSteps opens a tab in ws (optionally in a fresh worktree),
// waits for agent to start, and delivers prompt. When tab.create succeeds and
// starting or prompting fails, it returns the created pane id alongside the
// error so callers can open that tab instead of making a second worktree.
// launch is the arguments a new chat's model and thinking pickers add
// (AgentLaunch.Args).
func (s *Store) NewAgentTabPromptSteps(ctx context.Context, ws Workspace, cwd string, agent AgentKind, worktree bool, prompt string, onStep func(WorktreeStep), launch ...string) (string, error) {
	return s.NewAgentTabPromptWithPermSteps(ctx, ws, cwd, agent, worktree, prompt, "", onStep, launch...)
}

// NewAgentTabPromptWithPermSteps is NewAgentTabPromptSteps with an explicit
// per-pane permission mode override ("ask", "bypass", or "" for the global default).
func (s *Store) NewAgentTabPromptWithPermSteps(ctx context.Context, ws Workspace, cwd string, agent AgentKind, worktree bool, prompt, permMode string, onStep func(WorktreeStep), launch ...string) (string, error) {
	return s.NewAgentTabPromptOn(ctx, ws, cwd, agent, worktree, prompt, StartOptions{PermMode: permMode, Launch: launch}, onStep)
}

// NewAgentTabPromptOn is NewAgentTabPromptSteps with everything a new chat
// can choose.
func (s *Store) NewAgentTabPromptOn(ctx context.Context, ws Workspace, cwd string, agent AgentKind, worktree bool, prompt string, opt StartOptions, onStep func(WorktreeStep)) (string, error) {
	if !worktree && onStep != nil {
		onStep(WorktreeStep{Step: "open"})
	}
	paneID, err := s.createTabSteps(ctx, ws, cwd, worktree, onStep)
	if err != nil || paneID == "" {
		return "", err
	}
	return s.StartPromptOn(ctx, paneID, agent, prompt, opt, onStep)
}

// StartPromptSteps is NewAgentTabPromptSteps in a shell pane already open
// (a new workspace's first): it starts agent there with launch's arguments
// and delivers prompt, and answers paneID either way.
func (s *Store) StartPromptSteps(ctx context.Context, paneID string, agent AgentKind, prompt string, onStep func(WorktreeStep), launch ...string) (string, error) {
	return s.StartPromptWithPermSteps(ctx, paneID, agent, prompt, "", onStep, launch...)
}

// StartPromptWithPermSteps is StartPromptSteps with an explicit per-pane
// permission mode override ("ask", "bypass", or "" for the global default).
func (s *Store) StartPromptWithPermSteps(ctx context.Context, paneID string, agent AgentKind, prompt, permMode string, onStep func(WorktreeStep), launch ...string) (string, error) {
	return s.StartPromptOn(ctx, paneID, agent, prompt, StartOptions{PermMode: permMode, Launch: launch}, onStep)
}

// StartPromptOn is StartPromptSteps with everything a new chat can choose.
func (s *Store) StartPromptOn(ctx context.Context, paneID string, agent AgentKind, prompt string, opt StartOptions, onStep func(WorktreeStep)) (string, error) {
	emit := func(step, detail string) {
		if onStep != nil {
			onStep(WorktreeStep{Step: step, Detail: detail})
		}
	}
	target := paneID
	if agent != "" {
		emit("agent", ChatPane{Agent: string(agent)}.AgentName())
		name, err := s.startAgentOn(ctx, agent, paneID, false, opt)
		if err != nil {
			return paneID, err
		}
		if name != "" {
			target = name
		}
	}
	if prompt != "" {
		emit("send", "")
		if err := s.waitInputBox(ctx, paneID, agent); err != nil {
			return paneID, err
		}
		if err := s.promptStarted(ctx, paneID, target, prompt); err != nil {
			return paneID, err
		}
	}
	return paneID, nil
}

// NewWorkspace opens a workspace in cwd and, when agent is set, starts it
// in its first pane.
func (s *Store) NewWorkspace(ctx context.Context, label, cwd string, agent AgentKind, extraDirs []string) (string, error) {
	return s.NewWorkspaceWithPerm(ctx, label, cwd, agent, extraDirs, "")
}

// NewWorkspaceWithPerm is NewWorkspace with an explicit permission mode
// override ("ask", "bypass", or "" for the global default).
func (s *Store) NewWorkspaceWithPerm(ctx context.Context, label, cwd string, agent AgentKind, extraDirs []string, permMode string) (string, error) {
	return s.NewWorkspaceOn(ctx, "", label, cwd, agent, extraDirs, permMode)
}

// NewWorkspaceOn is NewWorkspaceWithPerm in a folder of one of the
// computer's ssh computers (machines.go); "" for its own.
func (s *Store) NewWorkspaceOn(ctx context.Context, machine, label, cwd string, agent AgentKind, extraDirs []string, permMode string) (string, error) {
	params := map[string]any{"focus": false}
	if machine != "" {
		params["machine"] = machine
	}
	if label != "" {
		params["label"] = label
	}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if len(extraDirs) > 0 {
		params["extra_dirs"] = extraDirs // the computer's Alma keeps them (electron/herdr/index.ts)
	}
	res, err := s.RPC(ctx, "workspace.create", params)
	if err != nil {
		return "", err
	}
	paneID := FirstString("pane_id", res)
	if paneID == "" {
		return "", nil
	}
	if agent != "" {
		go s.startAgentWithPerm(agent, paneID, permMode)
	}
	s.waitForPane(ctx, paneID)
	return paneID, nil
}

func (s *Store) waitForPane(ctx context.Context, paneID string) {
	for i := 0; i < 40 && s.State().Snapshot.FindPane(paneID) == nil && ctx.Err() == nil; i++ {
		sleepCtx(ctx, 100*time.Millisecond)
	}
}

func randHex8() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// startAgentWait asks herdr to start agent once the shell is at its prompt;
// a herdr without agent.start (or, when fallbackOnTimeout is true, a shell
// that never settles) gets the command typed.
func (s *Store) startAgentWait(ctx context.Context, agent AgentKind, paneID string, fallbackOnTimeout bool, launch ...string) (string, error) {
	return s.startAgentWaitWithPerm(ctx, agent, paneID, fallbackOnTimeout, "", launch...)
}

func (s *Store) startAgentWaitWithPerm(ctx context.Context, agent AgentKind, paneID string, fallbackOnTimeout bool, permMode string, launch ...string) (string, error) {
	return s.startAgentOn(ctx, agent, paneID, fallbackOnTimeout, StartOptions{PermMode: permMode, Launch: launch})
}

func (s *Store) startAgentOn(ctx context.Context, agent AgentKind, paneID string, fallbackOnTimeout bool, opt StartOptions) (string, error) {
	permMode, launch := opt.PermMode, opt.Launch
	name := string(agent) + "-" + randHex8()
	params := map[string]any{"name": name, "kind": string(agent), "pane_id": paneID}
	if opt.Account != "" {
		params["account"] = opt.Account
	}
	var args []string
	if permMode == PermissionModeAsk || permMode == PermissionModeBypass {
		args = ApplyPermissionMode(string(agent), launch, permMode)
		if SupportsPermissionMode(string(agent)) {
			params["permission_mode"] = permMode
		}
	} else {
		args = append(StartArgs(agent), launch...)
	}
	if len(args) > 0 {
		params["args"] = args
	}
	var lastErr error
	for attempt := 0; ; attempt++ {
		_, err := s.RPC(ctx, "agent.start", params)
		if err == nil {
			return name, nil
		}
		lastErr = err
		if ShellNotReady(err) && attempt < startAttempts-1 {
			sleepCtx(ctx, startRetryFor)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue
		}
		if !LacksMethod(err) && !ShellNotReady(err) {
			log.Printf("[herdr] agent.start %s in %s failed: %v", agent, paneID, err)
			return "", err
		}
		if ShellNotReady(err) && strings.Contains(errMsg(err), "the shell asks") {
			// A question the shell's startup still waits on would take the
			// typed command's first letter: the person answers it.
			return "", err
		}
		break
	}
	// The command typed would start it on the default login instead.
	if opt.Account != "" || !fallbackOnTimeout && !LacksMethod(lastErr) {
		return "", lastErr
	}
	if _, err := s.RPC(ctx, "pane.send_text", map[string]any{"pane_id": paneID, "text": ShellWords(append([]string{string(agent)}, args...))}); err != nil {
		return "", err
	}
	if _, err := s.RPC(ctx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": []string{"enter"}}); err != nil {
		return "", err
	}
	if !fallbackOnTimeout {
		// Without agent.start we cannot confirm the agent is ready yet; let the
		// caller open the tab with the draft preserved instead of pasting into sh.
		return "", lastErr
	}
	return "", nil
}

// StartAgent starts agent in the open shell paneID, the way a new tab's
// is started.
func (s *Store) StartAgent(agent AgentKind, paneID string) { s.startAgentWithPerm(agent, paneID, "") }

// StartAgentWithPerm is StartAgent with an explicit permission mode override
// ("ask", "bypass", or "" for the global default).
func (s *Store) StartAgentWithPerm(agent AgentKind, paneID, permMode string) {
	s.startAgentWithPerm(agent, paneID, permMode)
}

func (s *Store) startAgent(agent AgentKind, paneID string) {
	s.startAgentWithPerm(agent, paneID, "")
}

func (s *Store) startAgentWithPerm(agent AgentKind, paneID, permMode string) {
	if _, err := s.startAgentWaitWithPerm(context.Background(), agent, paneID, true, permMode); err != nil {
		startFailed(agent, paneID, err)
	}
}

// inputBoxWait is how long a just-started agy has to draw its input box
// before its first message goes anyway; inputBoxPoll how often it is read.
var (
	inputBoxWait = 15 * time.Second
	inputBoxPoll = 150 * time.Millisecond
)

// waitInputBox waits for agy's input box in the pane. agy drops what is
// typed before its TUI is up, and nothing else holds the message back
// until then: herdr counts agy as started once the process runs, and
// agent.prompt's wait for quiet output counts from the shell's start, so
// in a shell open a while it doesn't wait at all. The message vanished
// and had to be sent again by hand (Discord: Cerk).
//
// A question on its screen instead (agy's "Do you trust the contents of
// this project?" in a folder new to it) holds the message: herdr-core
// refuses it while agy waits ("t30 is blocked (permission)"), and typed in
// it would answer the question. ErrAgentAsks says so, seen on two reads in
// a row, so the chat opens on the question with the message kept unsent
// (Discord: HuanCheng Bai).
func (s *Store) waitInputBox(ctx context.Context, paneID string, agent AgentKind) error {
	if agent != "agy" {
		return nil
	}
	asked := 0
	deadline := time.Now().Add(inputBoxWait)
	for time.Now().Before(deadline) {
		if screen, err := s.Screen(ctx, Pane{ID: paneID}, false); err == nil {
			if InputBoxShows(screen) {
				return nil
			}
			if ScreenDialog(screen) && ParsePrompt(PromptStripAnsi(screen)) != nil {
				if asked++; asked >= 2 {
					return ErrAgentAsks
				}
			} else {
				asked = 0
			}
		}
		sleepCtx(ctx, inputBoxPoll)
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}

// ErrAgentAsks: a just-started agent asks the person something before it
// takes a message (waitInputBox).
var ErrAgentAsks = errors.New("the agent asks something first")

// promptStarted sends the first prompt to an agent just launched by
// startAgentWait, waiting out brief startup delays before falling back to
// bracketed paste when herdr cannot target it by name.
func (s *Store) promptStarted(ctx context.Context, paneID, target, text string) error {
	deadline := time.Now().Add(promptSettle)
	for {
		_, code, err := s.rpc(ctx, "agent.prompt", map[string]any{"target": target, "text": text})
		if err == nil {
			return nil
		}
		notReady := code == "agent_not_ready" || ((code == "unavailable" || code == "") && strings.Contains(err.Error(), "still starting"))
		if notReady && time.Now().Before(deadline) {
			sleepCtx(ctx, promptRetry)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if notReady || PromptNotReady(err) {
			if _, err := s.RPC(ctx, "pane.send_text", map[string]any{"pane_id": paneID, "text": "\x1b[200~" + text + "\x1b[201~"}); err != nil {
				return err
			}
			sleepCtx(ctx, 150*time.Millisecond)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_, err = s.RPC(ctx, "pane.send_keys", map[string]any{"pane_id": paneID, "keys": []string{"enter"}})
			return err
		}
		return err
	}
}

var onStartFailed atomic.Pointer[func(agent AgentKind, paneID string, err error)]

// SetOnStartFailed hears an agent that a new tab or workspace was opened
// for and that didn't start (not installed there, a shell that never came
// up…). Discord (brodyliu68): the desktop only logged it, leaving a bare
// shell where the agent was asked for; iOS and Android say so.
func SetOnStartFailed(f func(agent AgentKind, paneID string, err error)) { onStartFailed.Store(&f) }

func startFailed(agent AgentKind, paneID string, err error) {
	if f := onStartFailed.Load(); f != nil && *f != nil {
		(*f)(agent, paneID, err)
	}
}

var skipPermissions atomic.Bool

// SetSkipPermissions is General → Behavior's "Start Claude Code and Codex
// without permission prompts" (general.herdrSkipPermissions), read when an
// agent is started. Discord (tangcuyu): a new agent stopped on its first
// prompt waiting for an approval nobody was there to give.
func SetSkipPermissions(on bool) { skipPermissions.Store(on) }

// DefaultPermissionMode returns "bypass" when general.herdrSkipPermissions is on, else "ask".
func DefaultPermissionMode() string {
	if skipPermissions.Load() {
		return PermissionModeBypass
	}
	return PermissionModeAsk
}

// StartArgs are the extra arguments a new agent of kind starts with.
func StartArgs(kind AgentKind) []string {
	if !skipPermissions.Load() {
		return nil
	}
	switch kind {
	case "claude", "codebuddy":
		return []string{"--dangerously-skip-permissions"}
	case "codex":
		return []string{"--dangerously-bypass-approvals-and-sandbox"}
	case "agy":
		return []string{"--dangerously-skip-permissions"}
	case "omp":
		return []string{"--auto-approve"}
	case "pi":
		return []string{"--approve"}
	case "opencode":
		return []string{"--auto"}
	case "grok":
		return []string{"--always-approve"}
	case "devin":
		return []string{"--permission-mode", "dangerous"}
	case "amp":
		return []string{"--dangerously-allow-all"}
	case "gemini", "hermes":
		return []string{"--yolo"}
	}
	return nil
}

// parseCodexConfigOverride splits a codex `-c key=value` argument.
func parseCodexConfigOverride(kv string) (key, val string, ok bool) {
	k, v, found := strings.Cut(kv, "=")
	if !found {
		return "", "", false
	}
	k = strings.ToLower(strings.TrimSpace(k))
	if k == "" {
		return "", "", false
	}
	v = strings.TrimSpace(v)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		v = v[1 : len(v)-1]
	}
	return k, v, true
}

func isCodexPermissionConfigKey(key string) bool {
	return key == "approval_policy" || key == "sandbox_mode" || key == "features.guardian_approval"
}

func codexConfigOverride(args []string, i int) (key, val string, consume int, ok bool) {
	a := args[i]
	switch {
	case (a == "-c" || a == "--config") && i+1 < len(args):
		k, v, _ := parseCodexConfigOverride(args[i+1])
		return k, v, 2, true
	case strings.HasPrefix(a, "-c="):
		k, v, _ := parseCodexConfigOverride(strings.TrimPrefix(a, "-c="))
		return k, v, 1, true
	case strings.HasPrefix(a, "--config="):
		k, v, _ := parseCodexConfigOverride(strings.TrimPrefix(a, "--config="))
		return k, v, 1, true
	default:
		return "", "", 0, false
	}
}

// ApplyPermissionMode rewrites launch flags for supported agents to match
// mode ("ask" or "bypass"), preserving unrelated flags such as --model.
func ApplyPermissionMode(agent string, flags []string, mode string) []string {
	if !SupportsPermissionMode(agent) || (mode != PermissionModeAsk && mode != PermissionModeBypass) {
		return append([]string(nil), flags...)
	}
	out := make([]string, 0, len(flags)+2)
	switch agent {
	case "claude", "codebuddy":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-skip-permissions" || a == "-y" && agent == "codebuddy" {
				continue
			}
			if a == "--permission-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "bypassPermissions") || strings.EqualFold(v, "dontAsk") || strings.EqualFold(v, "auto") {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				v := strings.TrimPrefix(a, "--permission-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "bypassPermissions") || strings.EqualFold(v, "dontAsk") || strings.EqualFold(v, "auto") {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-skip-permissions"}, out...)
		}
		return out
	case "codex":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-bypass-approvals-and-sandbox" || a == "--yolo" {
				continue
			}
			if k, v, consume, ok := codexConfigOverride(flags, i); ok {
				if (mode == PermissionModeBypass && isCodexPermissionConfigKey(k)) ||
					(mode != PermissionModeBypass && k == "approval_policy" && strings.EqualFold(v, "never")) {
					i += consume - 1
					continue
				}
				out = append(out, flags[i:i+consume]...)
				i += consume - 1
				continue
			}
			if mode == PermissionModeBypass {
				if a == "--full-auto" || a == "--approve-for-me" {
					continue
				}
				if (a == "-a" || a == "--ask-for-approval" || a == "-s" || a == "--sandbox") && i+1 < len(flags) {
					i++
					continue
				}
				if strings.HasPrefix(a, "-a=") || strings.HasPrefix(a, "--ask-for-approval=") ||
					strings.HasPrefix(a, "-s=") || strings.HasPrefix(a, "--sandbox=") {
					continue
				}
			} else {
				if (a == "-a" || a == "--ask-for-approval") && i+1 < len(flags) {
					if strings.EqualFold(flags[i+1], "never") {
						i++
						continue
					}
					out = append(out, a, flags[i+1])
					i++
					continue
				}
				if strings.HasPrefix(a, "-a=") && strings.EqualFold(strings.TrimPrefix(a, "-a="), "never") {
					continue
				}
				if strings.HasPrefix(a, "--ask-for-approval=") && strings.EqualFold(strings.TrimPrefix(a, "--ask-for-approval="), "never") {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-bypass-approvals-and-sandbox"}, out...)
		}
		return out
	case "agy":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-skip-permissions" {
				continue
			}
			if a == "--mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "auto") {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--mode=") {
				v := strings.TrimPrefix(a, "--mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "auto") {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-skip-permissions"}, out...)
		}
		return out
	case "omp":
		hasAskMode := false
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--auto-approve" || a == "--yolo" {
				continue
			}
			if a == "--approval-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					i++
					continue
				}
				hasAskMode = true
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--approval-mode=") {
				v := strings.TrimPrefix(a, "--approval-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					continue
				}
				hasAskMode = true
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--auto-approve"}, out...)
		} else if !hasAskMode {
			out = append([]string{"--approval-mode", "always-ask"}, out...)
		}
		return out
	case "pi":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--approve" || a == "-a" || a == "--no-approve" || a == "-na" {
				continue
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--approve"}, out...)
		}
		return out
	case "opencode":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--auto" {
				continue
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--auto"}, out...)
		}
		return out
	case "grok":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--always-approve" {
				continue
			}
			if a == "--permission-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "bypassPermissions") || strings.EqualFold(v, "dontAsk") || strings.EqualFold(v, "auto") {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				v := strings.TrimPrefix(a, "--permission-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "bypassPermissions") || strings.EqualFold(v, "dontAsk") || strings.EqualFold(v, "auto") {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--always-approve"}, out...)
		}
		return out
	case "devin":
		hasAskMode := false
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--permission-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "dangerous") {
					i++
					continue
				}
				hasAskMode = true
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				v := strings.TrimPrefix(a, "--permission-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "dangerous") {
					continue
				}
				hasAskMode = true
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--permission-mode", "dangerous"}, out...)
		} else if !hasAskMode {
			out = append([]string{"--permission-mode", "auto"}, out...)
		}
		return out
	case "amp":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-allow-all" {
				continue
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-allow-all"}, out...)
		}
		return out
	case "gemini":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "-y" || a == "--yolo" {
				continue
			}
			if a == "--approval-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--approval-mode=") {
				v := strings.TrimPrefix(a, "--approval-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--yolo"}, out...)
		}
		return out
	}
	return append([]string(nil), flags...)
}

// ShellWords is words as a POSIX shell reads them back (core-source.ts
// shellQuote): a model like opus[1m] would be a glob unquoted.
func ShellWords(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		if shellPlain.MatchString(w) {
			out[i] = w
		} else {
			out[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

var shellPlain = lazyre.New(`^[\w@%+=:,./-]+$`)

// RenameTab renames a tab.
func (s *Store) RenameTab(ctx context.Context, t Tab, label string) error {
	_, err := s.RPC(ctx, "tab.rename", map[string]any{"tab_id": t.ID, "label": label})
	return err
}

// RenameWorkspace renames a workspace, and those folded into it.
func (s *Store) RenameWorkspace(ctx context.Context, ws Workspace, label string) error {
	_, err := s.RPC(ctx, "workspace.rename", map[string]any{"workspace_id": ws.ID, "label": label})
	for _, id := range ws.Also {
		if err == nil {
			_, err = s.RPC(ctx, "workspace.rename", map[string]any{"workspace_id": id, "label": label})
		}
	}
	return err
}

// CloseTab closes a tab. herdr drops a workspace whose last tab closes,
// so closing it took the workspace off the list and the next chat there
// meant making the workspace again (Discord: INNOKSADK). A plain terminal
// opens in its folder first and the workspace stays, as archiving or
// deleting its last chat already does (electron/herdr/keep-workspace.ts).
// Closing that terminal, or any tab with no agent in it, opens no other:
// it had come back as a new Tab 1 each time it was closed (Discord:
// xiaoyumuxi). The workspace then stays with no tabs, until it is closed
// itself (keep_workspace; Discord: Ian).
func (s *Store) CloseTab(ctx context.Context, t Tab) error {
	snap := s.State().Snapshot
	if keep := KeepWorkspaceParams(snap, t); keep != nil && TabRunsAgent(snap, t.ID) {
		if _, err := s.RPC(ctx, "tab.create", keep); err != nil {
			log.Printf("herdr: keeping the workspace of tab %s: %v", t.ID, err)
		}
	}
	_, err := s.RPC(ctx, "tab.close", map[string]any{"tab_id": t.ID, "keep_workspace": true})
	return err
}

// TabRunsAgent is whether an agent runs in a pane of tab id.
func TabRunsAgent(snap Snapshot, id string) bool {
	for _, p := range snap.Panes {
		if p.TabID == id && p.Agent != "" {
			return true
		}
	}
	return false
}

// KeepWorkspaceParams is the tab.create that keeps t's workspace once t
// closes: a terminal, unfocused, in t's folder. nil when the workspace has
// another tab or isn't known.
func KeepWorkspaceParams(snap Snapshot, t Tab) map[string]any {
	wid := t.WorkspaceID
	if wid == "" {
		for _, x := range snap.Tabs {
			if x.ID == t.ID {
				wid = x.WorkspaceID
			}
		}
	}
	if wid == "" {
		return nil
	}
	for _, x := range snap.Tabs {
		if x.WorkspaceID == wid && x.ID != t.ID {
			return nil
		}
	}
	for _, p := range snap.Panes {
		if p.WorkspaceID == wid && p.TabID != t.ID {
			return nil
		}
	}
	params := map[string]any{"workspace_id": wid, "focus": false}
	if ws := snap.FindWorkspace(wid); ws != nil && ws.Folder != "" {
		params["cwd"] = ws.Folder
	} else if ws := snap.SpaceOf(wid); ws != nil && ws.Folder != "" {
		params["cwd"] = ws.Folder
	} else {
		for _, p := range snap.PanesOf(t.ID) {
			if p.Cwd != "" {
				params["cwd"] = p.Cwd
				break
			}
		}
	}
	return params
}

// CloseWorkspace closes a workspace, and those folded into it.
func (s *Store) CloseWorkspace(ctx context.Context, ws Workspace) error {
	_, err := s.RPC(ctx, "workspace.close", map[string]any{"workspace_id": ws.ID})
	for _, id := range ws.Also {
		if err == nil {
			_, err = s.RPC(ctx, "workspace.close", map[string]any{"workspace_id": id})
		}
	}
	return err
}

// MoveTab moves a tab to offset among its workspace's tabs. It shows at
// once; the next snapshot undoes a failed move.
func (s *Store) MoveTab(ctx context.Context, t Tab, offset int) error {
	s.update(func(st *State) {
		snap := st.Snapshot
		snap.Tabs = Moving(t.ID, offset, snap.Tabs, func(x Tab) string { return x.ID }, func(x Tab) bool { return x.WorkspaceID == t.WorkspaceID })
		st.Snapshot = snap
		st.Seq++
	})
	_, err := s.RPC(ctx, "tab.move", map[string]any{"tab_id": t.ID, "insert_index": offset})
	return err
}

// MoveWorkspace moves a workspace to offset.
func (s *Store) MoveWorkspace(ctx context.Context, ws Workspace, offset int) error {
	s.update(func(st *State) {
		snap := st.Snapshot
		snap.Workspaces = Moving(ws.ID, offset, snap.Workspaces, func(x Workspace) string { return x.ID }, func(Workspace) bool { return true })
		st.Snapshot = snap
		st.Seq++
	})
	_, err := s.RPC(ctx, "workspace.move", map[string]any{"workspace_id": ws.ID, "insert_index": offset})
	return err
}

// ---- mutes (they silence the phone's pushes and the desktop's alerts) ----

func (s *Store) loadMutes(ctx context.Context) {
	r, err := s.Backend.Get(ctx, "/api/herdr/mutes")
	if err == nil && r.OK {
		s.takeMutes(r.JSON)
	}
}

func strSet(v any) map[string]bool {
	l, ok := v.([]any)
	if !ok {
		return nil
	}
	m := make(map[string]bool, len(l))
	for _, x := range l {
		if s, ok := x.(string); ok {
			m[s] = true
		}
	}
	return m
}

func (s *Store) takeMutes(v any) bool {
	j := jobj(v)
	ws := strSet(j["workspaces"])
	if ws == nil {
		return false
	}
	tabs := strSet(j["tabs"])
	s.update(func(st *State) { st.Muted, st.MutedTabs = ws, tabs })
	return true
}

// SetWorkspaceMuted mutes or unmutes a workspace.
func (s *Store) SetWorkspaceMuted(ctx context.Context, ws Workspace, on bool) error {
	return s.setMuted(ctx, map[string]any{"workspace": ws.ID, "muted": on})
}

// SetTabMuted mutes or unmutes a tab.
func (s *Store) SetTabMuted(ctx context.Context, t Tab, on bool) error {
	return s.setMuted(ctx, map[string]any{"tab": t.ID, "muted": on})
}

func (s *Store) setMuted(ctx context.Context, body map[string]any) error {
	r, err := s.Backend.Put(ctx, "/api/herdr/mutes", body)
	if err != nil {
		return err
	}
	if !r.OK || !s.takeMutes(r.JSON) {
		return &AgentError{fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
	}
	return nil
}

// ---- pins (pinned chats, the same on every client of the host) ----

func (s *Store) loadAgents(ctx context.Context) { s.loadAgentsIn(ctx, "") }

// loadAgentsIn reads the agents a new tab in workspace ws can start ("" for
// the host's own): on Windows, a workspace inside WSL has the distro's
// (Discord: jym). An answer overtaken by a later ask is dropped.
func (s *Store) loadAgentsIn(ctx context.Context, ws string) {
	q := ""
	if ws != "" {
		q = "workspace=" + url.QueryEscape(ws)
	}
	s.loadAgentsQuery(ctx, q)
}

// loadAgentsQuery is loadAgentsIn with the query (workspace= or folder=).
func (s *Store) loadAgentsQuery(ctx context.Context, q string) {
	s.mu.Lock()
	s.agentsAsk++
	ask := s.agentsAsk
	s.mu.Unlock()
	path := "/api/herdr/agents"
	if q != "" {
		path += "?" + q
	}
	r, err := s.Backend.Get(ctx, path)
	if err != nil || !r.OK {
		return
	}
	s.mu.Lock()
	stale := ask != s.agentsAsk
	s.mu.Unlock()
	if !stale {
		s.takeAgents(r.JSON)
	}
}

// takeAgents reads /api/herdr/agents: {installed: [kind…] | null}.
func (s *Store) takeAgents(v any) {
	l, ok := jobj(v)["installed"].([]any)
	var kinds []AgentKind
	if ok {
		kinds = make([]AgentKind, 0, len(l))
		for _, x := range l {
			if k, ok := x.(string); ok && k != "" {
				kinds = append(kinds, AgentKind(k))
			}
		}
		if len(kinds) == 0 {
			kinds = nil
		}
	}
	var can []AgentKind
	if l, ok := jobj(v)["installable"].([]any); ok {
		can = []AgentKind{}
		for _, x := range l {
			if k, ok := x.(string); ok && k != "" {
				can = append(can, AgentKind(k))
			}
		}
	}
	accounts := parseAccounts(jobj(v)["accounts"])
	s.update(func(st *State) {
		st.Installed = kinds
		st.Installable = can
		st.Accounts = accounts
	})
}

// RefreshAgents reads the installed agents again, for a New Tab menu just
// opened: an agent installed since shows without restarting Alma.
func (s *Store) RefreshAgents() { s.RefreshAgentsIn("") }

// RefreshAgentsIn is RefreshAgents for a new tab in workspace ws.
func (s *Store) RefreshAgentsIn(ws string) {
	q := ""
	if ws != "" {
		q = "workspace=" + url.QueryEscape(ws)
	}
	s.refreshAgentsQuery(q)
}

// RefreshAgentsAt is RefreshAgents for an agent started in folder dir: on
// Windows, a folder inside WSL has the distro's (a board's cards).
func (s *Store) RefreshAgentsAt(dir string) {
	q := ""
	if dir != "" {
		q = "folder=" + url.QueryEscape(dir)
	}
	s.refreshAgentsQuery(q)
}

func (s *Store) refreshAgentsQuery(q string) {
	if s.State().Available != AvailYes {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s.loadAgentsQuery(ctx, q)
	}()
}

func (s *Store) loadPins(ctx context.Context) {
	r, err := s.Backend.Get(ctx, "/api/herdr/pins")
	if err == nil && r.OK {
		s.takePins(r.JSON)
	}
}

func (s *Store) takePins(v any) bool {
	o := jobj(v)
	l, ok := o["tabs"].([]any)
	if !ok {
		return false
	}
	pins := make([]string, 0, len(l))
	for _, x := range l {
		if id, ok := x.(string); ok {
			pins = append(pins, id)
		}
	}
	var wsPins []string
	hasWs := false
	if wl, ok := o["workspaces"].([]any); ok {
		hasWs = true
		wsPins = make([]string, 0, len(wl))
		for _, x := range wl {
			if id, ok := x.(string); ok {
				wsPins = append(wsPins, id)
			}
		}
	}
	s.update(func(st *State) {
		st.Pins = pins
		if hasWs {
			st.PinnedWorkspaces = wsPins
		}
	})
	return true
}

// SetPinned pins a tab last or unpins it. The list changes here at once;
// if the host refuses, it is read again.
func (s *Store) SetPinned(ctx context.Context, tabID string, on bool) error {
	var prevTabs, prevWs []string
	s.update(func(st *State) {
		prevTabs = st.Pins
		prevWs = st.PinnedWorkspaces
		next := make([]string, 0, len(st.Pins)+1)
		for _, id := range st.Pins {
			if id != tabID {
				next = append(next, id)
			} else if on {
				return // pinned already: it keeps its place
			}
		}
		if on {
			next = append(next, tabID)
		}
		st.Pins = next
	})
	return s.putPins(ctx, map[string]any{"tab": tabID, "pinned": on}, prevTabs, prevWs)
}

// SetPins replaces the whole tab list (pins of tabs that are gone left out,
// or the pins this app kept itself before the host kept them).
func (s *Store) SetPins(ctx context.Context, tabs []string) error {
	var prevTabs, prevWs []string
	s.update(func(st *State) {
		prevTabs = st.Pins
		prevWs = st.PinnedWorkspaces
		st.Pins = append([]string{}, tabs...)
	})
	return s.putPins(ctx, map[string]any{"tabs": tabs}, prevTabs, prevWs)
}

// SetWorkspacePinned pins a workspace last or unpins it (including any folded
// legacy IDs in ws.Also). The list changes here at once; if the host refuses,
// it rolls back and reads the list again.
func (s *Store) SetWorkspacePinned(ctx context.Context, ws Workspace, on bool) error {
	var prevTabs, prevWs, next []string
	already := false
	s.update(func(st *State) {
		prevTabs = st.Pins
		prevWs = st.PinnedWorkspaces
		next = make([]string, 0, len(st.PinnedWorkspaces)+1)
		for _, id := range st.PinnedWorkspaces {
			if ws.Has(id) {
				if on {
					already = true
					return
				}
				continue
			}
			next = append(next, id)
		}
		if on {
			next = append(next, ws.ID)
		}
		st.PinnedWorkspaces = next
	})
	if already {
		return nil
	}
	body := map[string]any{"workspace": ws.ID, "pinned": on}
	if !on && len(ws.Also) > 0 {
		body = map[string]any{"workspaces": next}
	}
	return s.putPins(ctx, body, prevTabs, prevWs)
}

// SetPinnedWorkspaces replaces the whole pinned workspaces list.
func (s *Store) SetPinnedWorkspaces(ctx context.Context, workspaces []string) error {
	var prevTabs, prevWs []string
	s.update(func(st *State) {
		prevTabs = st.Pins
		prevWs = st.PinnedWorkspaces
		st.PinnedWorkspaces = append([]string{}, workspaces...)
	})
	return s.putPins(ctx, map[string]any{"workspaces": workspaces}, prevTabs, prevWs)
}

func (s *Store) putPins(ctx context.Context, body map[string]any, prevTabs, prevWs []string) error {
	r, err := s.Backend.Put(ctx, "/api/herdr/pins", body)
	if err == nil && r.OK && s.takePins(r.JSON) {
		return nil
	}
	s.update(func(st *State) {
		st.Pins = prevTabs
		st.PinnedWorkspaces = prevWs
	})
	s.loadPins(ctx)
	if err != nil {
		return err
	}
	return &AgentError{fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
}

// SetWorktree remembers whether new chats in workspace id get a worktree
// of their own and, with base non-nil, the branch they start from (PUT
// /api/herdr/worktree-settings). The workspace shows the change at once,
// and goes back if the computer refuses it.
func (s *Store) SetWorktree(ctx context.Context, id string, on *bool, base *string) (WorktreeSetting, error) {
	set := func(w WorktreeSetting) {
		s.update(func(st *State) {
			ws := append([]Workspace(nil), st.Snapshot.Workspaces...) // states handed out keep theirs
			for i := range ws {
				if ws[i].Has(id) {
					ws[i].Worktree = w
				}
			}
			st.Snapshot.Workspaces = ws
		})
	}
	var was WorktreeSetting
	if w := s.State().Snapshot.FindWorkspace(id); w != nil {
		was = w.Worktree
		next := w.Worktree
		if on != nil {
			next.On = *on
		}
		if base != nil {
			next.Base = strings.TrimSpace(*base)
		}
		set(next)
	}
	body := map[string]any{"workspace": id}
	if on != nil {
		body["on"] = *on
	}
	if base != nil {
		body["base"] = strings.TrimSpace(*base)
	}
	r, err := s.Backend.Put(ctx, "/api/herdr/worktree-settings", body)
	if err == nil && !r.OK {
		if msg := jstr(jobj(jobj(r.JSON)["error"]), "message"); msg != "" {
			err = &AgentError{msg}
		} else if r.Status == 404 {
			err = &AgentError{"Update Alma on that computer to give chats a worktree."}
		} else {
			err = &AgentError{fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
		}
	}
	if err != nil {
		set(was)
		return was, err
	}
	j := jobj(r.JSON)
	got := WorktreeSetting{}
	got.On, _ = j["on"].(bool)
	got.Base, _ = j["base"].(string)
	set(got)
	return got, nil
}

// SetWorkspaceDirs sets the folders workspace id spans besides its own;
// the computer's Alma keeps them and hands them to every agent started in
// it (--add-dir). The snapshot that follows carries them (extra_dirs).
func (s *Store) SetWorkspaceDirs(ctx context.Context, id string, dirs []string) ([]string, error) {
	if dirs == nil {
		dirs = []string{}
	}
	r, err := s.Backend.Put(ctx, "/api/herdr/workspace-dirs", map[string]any{"workspace": id, "dirs": dirs})
	if err != nil {
		return nil, err
	}
	j := jobj(r.JSON)
	if !r.OK {
		if msg := jstr(jobj(j["error"]), "message"); msg != "" {
			return nil, &AgentError{msg}
		}
		if r.Status == 404 {
			return nil, &AgentError{"Update Alma on that computer to give a workspace more folders."}
		}
		return nil, &AgentError{fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
	}
	var out []string
	for _, d := range jsonArr(j["dirs"]) {
		if d, ok := d.(string); ok {
			out = append(out, d)
		}
	}
	s.update(func(st *State) {
		ws := append([]Workspace(nil), st.Snapshot.Workspaces...) // states handed out keep theirs
		for i := range ws {
			if ws[i].Has(id) {
				ws[i].ExtraDirs = out
			}
		}
		st.Snapshot.Workspaces = ws
	})
	return out, nil
}

// ---- files ----

// Upload puts an image, or any file under name, on the host; returns its
// path there.
func (s *Store) Upload(ctx context.Context, data []byte, mimeType, name string) (string, error) {
	q := ""
	ct := mimeType
	if name != "" {
		q = "?name=" + url.QueryEscape(name)
		// A named file is bytes to the host, whatever it is.
		ct = "application/octet-stream"
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	r, err := s.Backend.Request(ctx, http.MethodPost, "/api/herdr/upload"+q, bytes.NewReader(data), map[string]string{"content-type": ct})
	if err != nil {
		return "", err
	}
	j := jobj(r.JSON)
	if p, ok := j["path"].(string); ok && r.OK {
		return p, nil
	}
	if r.Status == 415 && name != "" {
		return "", &AgentError{"Update Alma on that computer to send files."}
	}
	if e, ok := j["error"].(string); ok {
		return "", &AgentError{e}
	}
	return "", &AgentError{fmt.Sprintf("Upload failed (HTTP %d).", r.Status)}
}

// PanesOf is the tab's panes in the current snapshot.
func (s *Store) PanesOf(t Tab) []Pane { return s.State().Snapshot.PanesOf(t.ID) }
