package herdr

// The HerdrService assembly (index.ts constructor), part one: the hub on
// herdr's and herdr-core's sockets, and what its messages drive. A status
// change marks its pane used and goes to statusChanged, which follows the
// tasks the personal agent handed over (followtask.go), pushes the phone
// an agent that needs the user (alert.go) and tells the running-tasks
// list a followed chat changed; a snapshot tells the phone alert gate
// which panes are there, notes who uses which and updates the Live
// Activity. Followed chats that sit still are checked on every five
// minutes.
//
// Each pane of a snapshot gets Alma's own fields (PaneSources: a sleeping
// chat as it was, held pi sessions, agy's, OpenCode's and Grok's sessions,
// who is asked, the turn title, the last activity, the core it lives on),
// and each workspace its folders and worktree setting (CallRouter); calls
// go through the router to whichever herdr has the pane, waking a
// sleeping chat on the way (SleepCalls).
//
// The rest of the service's parts (the migration, turn and session
// namers) join the listener as they are assembled; until then their hooks
// are nil and HubListenerParts skips them.

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/macproc"
)

// RuntimeOptions are the HerdrOptions the runtime uses so far, and what a
// test stands in for.
type RuntimeOptions struct {
	// DataDir is the service's folder (<userData>/herdr).
	DataDir string
	// Session is ALMA_HERDR_SESSION: a named herdr session, no herdr-core
	// (tests use one so they never touch the user's real agents).
	Session string
	// Old and Core are the hub's backends; nil builds the real clients
	// (Core only without a Session). NoCore leaves herdr-core out.
	Old, Core Backend
	NoCore    bool
	// EnableHealth forces abnormal-state screen/transcript detection on even
	// when Old or Core is injected (tests); production enables it by default.
	EnableHealth bool
	// Hub is the hub's probe, home and clock.
	Hub HerdrHubOptions

	// OnTaskStopped is options.onTaskStopped (nil: tasks are not followed).
	OnTaskStopped func(TaskStop)
	// OnFollowedChange is options.onFollowedChange.
	OnFollowedChange func()
	// AutoFailover hands a blocked watched pane off to an available alternate
	// account/agent and transfers its watch.
	AutoFailover func(watch *jsonx.Object, sig *FailoverSignal) (newPane string, err error)
	// ListFailoverCandidates lists viable and skipped failover candidates for a pane.
	ListFailoverCandidates func(paneID string) (viable, skipped []FailoverCandidate)
	// OnAgentNeedsYou is options.onAgentNeedsYou (nil: no pushes).
	OnAgentNeedsYou func(AgentAlert)
	// OnLiveActivity is options.onLiveActivity.
	OnLiveActivity func(push *jsonx.Object)
	// Muted is mutes.has(workspace, tab).
	Muted func(workspaceID, tabID string) bool
	// TabsSeen and TabPrompted are the Service's (tabwatch.go): each
	// snapshot, and a message on its way to a pane.
	TabsSeen    func()
	TabPrompted func(pane string)
	// Checkpoints is the worktrees' checkpoints (nil: none).
	Checkpoints *Checkpoints

	// ClaudeDirs is claudeConfigDirsNow, the config folders running
	// Claude Codes use; TranscriptPath is transcriptFor's file (ok false
	// for none). nil: none.
	ClaudeDirs     func() []string
	TranscriptPath func(paneID string) (string, bool)
	// Lsof runs lsof (nil: the real one, in 5 s).
	Lsof func(args ...string) string
	// ClaudeProcesses is claudeProcessConfigDirsAsync, the folders running
	// Claude Codes were started with (nil: the real `ps -E`); ClaudeDirs
	// above defaults to them, cached half a minute.
	ClaudeProcesses func(ctx context.Context) []string
	// CodexHomes are the folders Codex keeps its threads in (nil: those of
	// codexHomes() for Home).
	CodexHomes func() []string
	// Finders fills the session namers' finders (nil: the Codex, Claude and
	// pi finders over this machine's processes and files).
	Finders func(o SessionNamersOptions) SessionNamersOptions
	// SummarizeTurn is options.summarizeTurn, the tool model naming turns
	// (nil: none, and no tab is named).
	SummarizeTurn TurnSummarizer
	// WriteRecap is options.writeRecap, the tool model writing a chat's
	// recap (nil: none, and no recap is written).
	WriteRecap RecapWriter
	// RecapsOn is options.recapsOn, Settings → General's recap switch
	// (nil: on); off, a chat's recaps are none and none is written.
	RecapsOn func() bool
	// NewWorkspacesOnTui is options.newWorkspacesOnTui, Settings → General
	// → New workspaces open in the herdr TUI (nil: off).
	NewWorkspacesOnTui func() bool
	// WorktreesDir is options.worktreesDir, Settings → Projects → "Worktree
	// folder" on this computer ("" or nil: the script's ~/alma/worktrees).
	WorktreesDir func() string
	// GitPrefs is options.gitPrefs, the Git workflow settings a new worktree
	// is made with (nil: none).
	GitPrefs func() gitprefs.Prefs
	// WriteReplies is options.writeReplies, the tool model writing the
	// replies a finished turn suggests (replies.go; nil: none, and clients
	// fall back to their own).
	WriteReplies RepliesWriter
	// RepliesOn is Settings → Chat → Auto suggestions (nil: on).
	RepliesOn func() bool
	// AutoResumeOn is Settings → General's "Resume after usage limits"
	// (general.autoResumeUsageLimit, nil: on).
	AutoResumeOn func() bool
	// Setup is Herdr Core's setup, which a move into it installs or starts
	// (nil: the real one where there is Herdr Core and no Session).
	Setup MigrationSetup

	// Items, ReadScreen and SendRetry are a followed chat's transcript, its
	// screen and its "继续" (TaskFollowOptions); ReadScreen also reads what
	// a blocked agent asks (AgentStatusOptions). nil: not read, not sent.
	Items      func(paneID string) ([]any, bool)
	ReadScreen func(paneID string) (string, error)
	SendRetry  func(paneID string) error

	// Now is Date.now (nil: the clock); After is setTimeout and gives back
	// its clearTimeout (nil: time.AfterFunc); Every is setInterval (nil: a
	// ticker); Getenv is process.env (nil: os.Getenv); Home is the home
	// folder (nil: os.UserHomeDir).
	Now    func() float64
	After  func(ms float64, f func()) (cancel func())
	Every  func(ms float64, f func()) (stop func())
	Getenv func(string) string
	Home   string
}

// Runtime is the assembled service's running part.
type Runtime struct {
	crews sync.WaitGroup // the archives of swarms' workers under way (archive_crew.go)

	panes paneIndex // PaneSession's lookup

	// Accounts are the further logins of Claude Code and Codex.
	Accounts *AgentAccounts

	Hub         *HerdrHub
	Use         *PaneUse
	PhoneAlerts *PhoneAlertGate
	Watches     *TaskWatches
	Retries     *TransportRetries
	Follow      *TaskFollow
	Status      *AgentStatus
	Activity    *LiveActivity
	Listener    *HubListener
	// CoreSource and CoreIds are herdr-core's (nil without it).
	CoreSource *CoreSource
	CoreIds    *HerdrCoreIds
	Sleep      *HerdrSleep
	Router     *CallRouter
	Calls      *SleepCalls
	Sources    *PaneSources
	ClaudeDirs *ClaudeDirs
	Namers     *SessionNamers
	// Transcripts is transcriptFor; Images is the chats' image store.
	Transcripts *PaneTranscripts
	Images      *herdrtranscript.ImageStore
	// sessionStarts is when each pane's session began (sessionStart), by
	// pane: {key, at} for the session it had.
	sessionStarts sync.Map
	// TurnTitles is the tool model's titles (nil without one); Turns
	// names the panes' turns with them.
	TurnTitles *TurnTitles
	// keptTurns are the turns read before, across restarts (turnkeep.go).
	keptTurns *TurnKeep
	// Recaps are the chats' recaps (recap.go).
	Recaps *Recaps
	// Replies are the replies finished turns suggest (replies.go).
	Replies *Replies
	// ompPredicts is whether omp was last seen writing its own (replies_omp.go).
	ompPredicts atomic.Bool
	// Ongoing reads the chats' goals and loops (keep-going.ts); agyCrons
	// is what agy's task panels last said (ongoing.go).
	Ongoing  *herdrtranscript.OngoingScan
	agyCrons agyCronScreens
	// agyQueue is the messages waiting in agy's panes (agy_queue.go).
	agyQueue agyQueues
	// gate: no message goes into a pane whose queue is being taken back
	// (queue_take.go).
	gate promptGate
	// The screen streams open now, by pane (index.ts screenStreams), and
	// the holds of terminal views that closed (parkedHolds). coreHold is
	// herdr-core's client.hold (nil without herdr-core).
	screenMu      sync.Mutex
	screenStreams map[string]map[*ScreenStream]bool
	parkedHolds   *ParkedHolds
	coreHold      func(terminal string, cols, rows int) ScreenHold
	coreWatch     func(terminal string, changed func()) screenWatch
	// coreCLI is Herdr Core's command and the environment that points it at
	// the core Alma talks to (machines.go); nil without Herdr Core.
	coreCLI func() (bin string, env []string)
	// lingering is the phones' holds whose sockets closed, by pane
	// (LeaveGrace); holdAfter is time.AfterFunc's (nil: it).
	lingering  map[string]*lingerEntry
	holdAfter  func(d time.Duration, f func()) (stop func() bool)
	screenCall func(method string, params any, timeout time.Duration) (any, error) // nil: Calls.Call
	// Installed is which agents a new tab can start here
	// (installed_agents.go).
	Installed *InstalledAgents
	Turns     *TurnNamer
	// Setup is Herdr Core's setup (nil without Herdr Core); Migration
	// moves the old herdr's chats into it.
	Setup     MigrationSetup
	Migration *Migration
	// AgentSetup is the agents being installed with Herdr Core (nil: none;
	// the server gives it where there is Herdr Core).
	AgentSetup *AgentSetup

	// AgentUpdates is the agents' versions and their updates (nil: none).
	AgentUpdates *AgentUpdates
	// onboarding is an Onboard under way: a second one waits for it.
	onboardMu  sync.Mutex
	onboarding *setupCall
	// Archive is the archived chats (archived-tabs.json).
	Archive *HerdrArchive
	// Sweeper puts idle chats to sleep and notes agents that quit
	// (runtime_sleep.go).
	Sweeper *SleepSweep

	// Resume schedules auto-resume "Continue" sends for usage-limited panes.
	Resume *ResumeScheduler
	// SchedSends are the user's scheduled sends, one per chat (sched_send.go).
	SchedSends *SendScheduler
	// The auto-archived chats tried this run, and a restore under way
	// (runtime_restore.go).
	restoreMu    sync.Mutex
	restoreTried map[string]bool
	restoring    bool

	// pruneSleep's (runtime_sleep.go): when it last looked, and the sleeping
	// chats whose tab it has seen.
	pruneMu   sync.Mutex
	prunedAt  float64
	sleepSeen map[string]bool

	o             RuntimeOptions
	sharedDir     string
	hasCore       bool
	codex         *herdrtranscript.CodexSessionFinder
	phoneSeenFile string
	phoneSeen     atomic.Bool
	// chatText is the chats' words for searchChats (content_search.go).
	chatText ChatTextIndex

	// restarting is the panes held while their agent restarts or moves.
	holdMu     sync.Mutex
	restarting map[string]bool
	// permHints holds recently applied per-pane permission modes for panes
	// without herdr-core (old herdr), before the next snapshot arrives, and
	// to fence pre-restart Claude transcript permissionMode lines.
	permHints      map[string]panePermHint
	claudePermBase map[string]claudePermBaseline
	// argvPerms are the modes read off the command lines of the old herdr's
	// agents (permission_argv.go); PaneProcess is how they are read (nil:
	// they aren't).
	argvPerms   map[string]*argvPerm
	PaneProcess func(paneID string) (*jsonx.Object, error)
	// rewinding is the rewinds under way, by pane (this.rewinding).
	rewinding map[string]*rewindRun

	// past is pastChats' half-minute cache; reopenedPast the past
	// sessions just opened again.
	pastMu       sync.Mutex
	past         *pastCache
	reopenedPast map[string]float64

	// sessionRepairMu guards cooldown for non-GUI launchd session repair
	// checks triggered before openShell (macOS).
	sessionRepairMu      sync.Mutex
	sessionRepairTriedAt float64
	// sessionRepairEnabled gates background reconnect repair (enabled once
	// the server opts in at herdrGoStart, respecting autostart/herdrEnabled).
	sessionRepairEnabled atomic.Bool

	mu      sync.Mutex
	leave   func()
	stopTck []func()
	started bool
}

// CoreBackend is herdr-core as the hub reads it: the client's socket and
// events, the source's snapshot (hub.ts read(core.client, ..., core.snapshot)).
type CoreBackend struct {
	Client *CoreClient
	Source *CoreSource
}

func (b CoreBackend) Socket() string     { return b.Client.Socket() }
func (b CoreBackend) SetSocket(s string) { b.Client.SetSocket(s) }
func (b CoreBackend) Sockets() []string  { return b.Client.Sockets() }
func (b CoreBackend) Snapshot(context.Context) (*jsonx.Object, error) {
	return b.Source.Snapshot()
}
func (b CoreBackend) Subscribe(onEvent func(string, *jsonx.Object), onClose func(error)) func() {
	return b.Client.Subscribe(onEvent, onClose)
}

// NewRuntime assembles the parts; Start starts the hub.
func NewRuntime(o RuntimeOptions) *Runtime {
	r := &Runtime{o: o}
	if r.o.Now == nil {
		r.o.Now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	if r.o.After == nil {
		r.o.After = func(ms float64, f func()) func() {
			t := time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), f)
			return func() { t.Stop() }
		}
	}
	if r.o.Every == nil {
		r.o.Every = every
	}
	if r.o.Getenv == nil {
		r.o.Getenv = os.Getenv
	}
	if r.o.Home == "" {
		r.o.Home, _ = os.UserHomeDir()
	}
	if r.o.Lsof == nil {
		r.o.Lsof = runLsof
	}
	old, core := o.Old, o.Core
	if old == nil {
		var socks []string
		if o.Session != "" {
			socks = []string{herdrSocketPath(o.Session, r.o.Getenv, r.o.Home, runtime.GOOS)}
		} else {
			socks = herdrSocketCandidates(r.o.Getenv, r.o.Home, runtime.GOOS)
		}
		old = NewOldClient(func() []string { return socks }, "")
	}
	if core == nil && o.Session == "" && !o.NoCore {
		socks := coreSocketCandidates(r.o.Getenv, r.o.Home, runtime.GOOS)
		list := func() []string { return socks }
		if runtime.GOOS == "windows" {
			// As core-client.ts: the pipes open now too, so a core whose
			// pipe Alma can't name (another session, or a user name hc
			// spells otherwise) is still found.
			probe := &Probe{Env: r.o.Getenv, Home: r.o.Home, GOOS: runtime.GOOS}
			list = probe.CoreSockets
		}
		client := NewCoreClient(list, "")
		src := NewCoreSource(client, coreSourceOptions(r.o.Home, o.DataDir, runtime.GOOS))
		core = CoreBackend{Client: client, Source: src}
	}
	shared := r.o.Getenv("ALMA_HERDR_SHARED_DIR")
	if shared == "" {
		shared = HerdrSharedDir(r.o.Home)
	}
	accountsFile := ""
	if o.Session == "" {
		accountsFile = filepath.Join(shared, "accounts.json")
	}
	r.Accounts = NewAgentAccounts(accountsFile, r.o.Home, r.o.Now)
	r.hasCore = core != nil
	r.Hub = NewHerdrHub(old, core, o.Hub)
	var route RouteCore
	if cb, ok := core.(CoreBackend); ok {
		r.CoreSource = cb.Source
		r.CoreSource.accounts = r.Accounts
		route = cb.Source
		r.CoreIds = NewHerdrCoreIds(cb.Client.Call, r.Hub.Redecorate)
		r.coreHold = func(terminal string, cols, rows int) ScreenHold { return cb.Client.Hold(terminal, cols, rows, nil) }
		r.coreWatch = func(terminal string, changed func()) screenWatch { return cb.Client.Watch(terminal, changed) }
		r.coreCLI = func() (string, []string) {
			exe, _ := os.Executable()
			env := CoreEnv(os.Environ(), runtime.GOOS, exe)
			if socket := cb.Client.Socket(); socket != "" {
				env = append(env, "HC_SOCKET="+socket)
			}
			return CoreBinary(r.o.Getenv, r.o.Home, runtime.GOOS), env
		}
	}

	// Sleeping chats are kept where every server on this herdr sees them.
	if o.Session == "" {
		r.sharedDir = shared
		r.Sleep = NewHerdrSleep(filepath.Join(shared, "sleeping.json"), []string{filepath.Join(o.DataDir, "sleeping.json")})
	} else {
		r.Sleep = NewHerdrSleep("", nil)
	}
	oldCall := func(string, any, time.Duration) (any, error) { return nil, errors.New("herdr is not running") }
	if c, ok := old.(interface {
		Call(method string, params any, timeout time.Duration) (any, error)
	}); ok {
		oldCall = c.Call
	}
	r.Router = NewCallRouter(o.DataDir, oldCall, route, r.Hub.Backends, r.Hub.CurrentSnapshot, r.Hub.Redecorate)
	r.Router.RawSnapshot = r.Hub.RawSnapshot
	r.Router.Notify = r.Hub.Notify
	r.Router.WorktreesDir = r.o.WorktreesDir
	r.Router.GitPrefs = r.o.GitPrefs
	r.Router.TuiFirst = r.o.NewWorkspacesOnTui

	r.Use = &PaneUse{Now: r.o.Now}
	r.ClaudeDirs = &ClaudeDirs{Home: r.o.Home, EnvDir: r.o.Getenv("CLAUDE_CONFIG_DIR"), Processes: o.ClaudeProcesses, Now: r.o.Now}
	if r.o.ClaudeDirs == nil {
		r.o.ClaudeDirs = r.ClaudeDirs.DirsNow
	}
	r.Images = herdrtranscript.NewImageStore(filepath.Join(o.DataDir, "images"))
	r.Archive = NewHerdrArchive(filepath.Join(o.DataDir, "archived-tabs.json"))
	r.Transcripts = NewPaneTranscripts(PaneTranscriptsOptions{
		PaneSession: r.PaneSession,
		Remote:      func(id string) string { return r.Sources.RemoteAddress(id) },
		Core:        r.CoreSource,
		Explain: func(id string) *herdrtranscript.CodexSessionMiss {
			if r.codex == nil {
				return nil
			}
			return r.codex.Explain(id)
		},
		Home:       r.o.Home,
		Getenv:     r.o.Getenv,
		ClaudeDirs: r.o.ClaudeDirs,
		CodexHomes: r.o.CodexHomes,
	})
	if r.o.TranscriptPath == nil {
		r.o.TranscriptPath = r.transcriptPath
	}
	r.Calls = &SleepCalls{Router: r.Router, Asleep: r.Sleep, Far: r.farSleep, FarAccount: r.farAccount, Kick: r.Hub.Kick, LastUsed: r.Use.SetLastUsed, Now: r.o.Now, WakeShell: r.wakeShell, Notice: r.sleepNotice, SessionOf: r.heldAgySession, MachinePs: r.machinePs, Woken: r.SetPanePermHint}
	if r.CoreSource != nil {
		r.CoreSource.Far.Changed = r.Hub.Redecorate
	}
	r.Calls.Sending = r.gate.send
	r.PaneProcess = r.paneProcess
	if r.CoreSource != nil {
		r.Calls.PaneAccount = func(paneID string) AgentAccount {
			if !isCoreID(paneID) {
				return AgentAccount{}
			}
			return r.CoreSource.PaneAccount(paneID)
		}
	}
	r.Calls.Prompted = func(pane, text string) {
		if p := r.PaneSession(pane); p != nil && (p.Val("agent") == "agy" || p.Val("agent") == "claude") {
			r.agyQueue.prompted(pane, text, r.o.Now())
		}
		if o.TabPrompted != nil {
			o.TabPrompted(pane)
		}
	}
	resumeFile := ""
	if o.DataDir != "" {
		resumeFile = filepath.Join(o.DataDir, "scheduled-resumes.json")
	}
	r.Resume = &ResumeScheduler{
		Send: func(paneID, text string) error {
			_, err := r.Calls.Call("agent.prompt", obj("target", paneID, "text", text), 15*time.Second)
			return err
		},
		IsWorking: func(paneID string) bool {
			if r.Sources == nil {
				return false
			}
			p := r.Sources.PaneSession(paneID)
			return p != nil && p.Val("agent_status") == "working"
		},
		AutoEnabled: o.AutoResumeOn,
		Redecorate:  r.Hub.Redecorate,
		Now:         func() time.Time { return time.UnixMilli(int64(r.o.Now())) },
		File:        resumeFile,
	}
	schedFile := ""
	if o.DataDir != "" {
		schedFile = filepath.Join(o.DataDir, "scheduled-sends.json")
	}
	r.SchedSends = &SendScheduler{
		Send: func(paneID, text string) error {
			_, err := r.Calls.Call("agent.prompt", obj("target", paneID, "text", text), 15*time.Second)
			return err
		},
		// A due send waits while the agent works or waits on the user (its
		// question would take the text as an answer), and while herdr is
		// offline; an unknown pane is tried, and gives up after its tries.
		Hold: func(paneID string) bool {
			if !r.Hub.Online() || r.Sources == nil {
				return true
			}
			p := r.Sources.PaneSession(paneID)
			if p == nil {
				return false
			}
			st := p.Val("agent_status")
			return st == "working" || st == "blocked"
		},
		Redecorate: r.Hub.Redecorate,
		Now:        func() time.Time { return time.UnixMilli(int64(r.o.Now())) },
		File:       schedFile,
	}
	r.Sources = NewPaneSources(PaneSourcesOptions{
		Home:              r.o.Home,
		Getenv:            r.o.Getenv,
		GOOS:              runtime.GOOS,
		Call:              r.Calls.Call,
		CallDirect:        r.Router.CallDirect,
		HasCore:           r.hasCore,
		CoreIds:           r.CoreIds,
		Sleep:             r.Sleep,
		FarSleep:          r.farSleep,
		Redecorate:        r.Hub.Redecorate,
		Snapshot:          r.Hub.CurrentSnapshot,
		RawSnapshot:       r.Hub.RawSnapshot,
		ClaudeDirs:        r.o.ClaudeDirs,
		Lsof:              r.o.Lsof,
		TranscriptPath:    r.o.TranscriptPath,
		LastUsed:          r.Use.LastUsed,
		AgyLook:           r.agyLook(),
		Now:               r.o.Now,
		After:             r.o.After,
		EnableHealth: o.EnableHealth || (o.Old == nil && o.Core == nil),
		OnCodexNewSession: func(paneID, sessionID string) {
			if isCoreID(paneID) && r.CoreSource != nil {
				r.CoreSource.ClearCodexSession(fromCoreID(paneID), sessionID)
			} else if r.codex != nil {
				r.codex.NoteLeft(paneID, sessionID, r.o.Now())
			}
			r.Hub.Kick()
		},
		ObserveUsageLimit: r.Resume.ObserveUsageLimit,
		ScheduledResume:   r.Resume.Get,
		ScheduledSend:     r.SchedSends.Get,
		PermissionMode:    r.panePermissionMode,
		Account:           r.paneAccount,
		RemoteGrokSession: func(paneID, cwd string, since float64) string {
			if r.CoreSource == nil {
				return ""
			}
			addr := CoreRemoteAddress(r.hasCore, paneID)
			if addr == "" {
				return ""
			}
			return r.CoreSource.RemoteGrokSession(addr, cwd, since)
		},
	})
	r.Resume.ClearHealth = r.Sources.Readers.ClearHealth
	r.Resume.Load()
	r.SchedSends.Load()
	namers := SessionNamersOptions{Call: oldCall, Now: r.o.Now, After: r.o.After}
	if o.Finders != nil {
		namers = o.Finders(namers)
	} else {
		namers = r.sessionFinders(namers)
	}
	r.Namers = NewSessionNamers(namers)
	r.Hub.SetPaneExtras(r.Sources.Extras)
	r.Hub.SetWorkspaceExtras(r.Router.WorkspaceExtras)
	r.PhoneAlerts = &PhoneAlertGate{}
	r.phoneSeenFile = filepath.Join(o.DataDir, "phone-seen")
	r.phoneSeen.Store(fileExists(r.phoneSeenFile))
	r.Retries = &TransportRetries{}
	r.Activity = NewLiveActivity(LiveActivityOptions{
		File: filepath.Join(o.DataDir, "live-activity.json"),
		Send: func(push *jsonx.Object) {
			if o.OnLiveActivity != nil {
				o.OnLiveActivity(push)
			}
		},
		Now:   r.o.Now,
		After: r.o.After,
	})
	watchFile := ""
	if o.OnTaskStopped != nil {
		watchFile = filepath.Join(o.DataDir, "task-watches.json")
	}
	// The watches tell the status of a change through followedChanged,
	// and the status is built after them: the hook looks it up when called.
	r.Watches = NewTaskWatches(watchFile, r.o.Now, func() {
		if r.Status != nil {
			r.Status.FollowedChanged()
		}
	})
	r.Follow = NewTaskFollow(TaskFollowOptions{
		Watches:         r.Watches,
		Retries:         r.Retries,
		OnStop:          o.OnTaskStopped,
		Snapshot:        r.snapshot,
		Online:          r.Hub.Online,
		PaneSession:     r.PaneSession,
		Items:           o.Items,
		ReadScreen:      o.ReadScreen,
		SendRetry:       o.SendRetry,
		AutoResumeOn:    o.AutoResumeOn,
		ScheduledResume: r.Resume.Get,
		AutoFailover:    o.AutoFailover,
		ListCandidates:  o.ListFailoverCandidates,
		DataDir:         o.DataDir,
		Now:             r.o.Now,
		After:           r.o.After,
	})
	r.Sweeper = r.newSleepSweep()
	// What each snapshot forgets (NoteUse): sleeping chats whose tab is
	// closed, when closed panes were written, archived chats open again.
	r.Calls.Forgotten = r.keepLost
	r.Use.PruneSleep, r.Use.PruneWritten = r.pruneSleep, r.Sources.Active.Prune
	r.Use.Archive, r.Use.ArchiveChanged = r.Archive, r.ArchiveChanged
	if r.CoreSource != nil && o.Session == "" {
		// A new tab that finds no free pty archives sleeping chats for one.
		r.CoreSource.SetOutOfPtys(func() int {
			need := 8
			if used, limit, ok := PtyUsage(); ok {
				need = max(need, PtysToFree(used, limit))
			}
			return r.Sweeper.FreePtys(need, "a new terminal found no free pty")
		})
	}
	r.restoreTried = map[string]bool{}
	r.Installed = NewInstalledAgents(InstalledAgentsOptions{Home: r.o.Home, Getenv: r.o.Getenv, Now: func() time.Time { return time.UnixMilli(int64(r.o.Now())) }})
	r.Ongoing = herdrtranscript.NewOngoingScan(r.o.Now)
	r.Sources.Readers.Ongoing = r.Ongoing
	r.Recaps = NewRecaps(RecapsOptions{
		Write: o.WriteRecap,
		File:  filepath.Join(o.DataDir, "recaps.json"),
		Now:   r.o.Now,
		After: r.o.After,
	})
	r.Replies = NewReplies(RepliesOptions{Write: o.WriteReplies, On: o.RepliesOn})
	if o.SummarizeTurn != nil {
		r.TurnTitles = NewTurnTitles(TurnTitlesOptions{
			Summarize: o.SummarizeTurn,
			File:      filepath.Join(o.DataDir, "turn-titles.json"),
			After:     r.o.After,
		})
	}
	if r.TurnTitles != nil {
		r.keptTurns = NewTurnKeep(filepath.Join(o.DataDir, "latest-turns.json"), r.o.After)
	}
	r.Turns = NewTurnNamer(TurnNamerOptions{
		Titles:     r.TurnTitles,
		Transcript: r.turnTranscript,
		PaneTurns:  r.Sources.Turns,
		Redecorate: r.Hub.Redecorate,
		Activity:   r.Activity,
		Kept:       r.keptTurns,
		IsWorking: func(id string) bool {
			p := r.PaneSession(id)
			return p != nil && p.Val("agent_status") == "working"
		},
		After: r.o.After,
	})
	r.Status = NewAgentStatus(AgentStatusOptions{
		NameTurnForActivity: r.Turns.NameTurnForActivity,
		NamePaneTurn:        r.Turns.NamePaneTurn,
		TurnTitle:           func(id string) string { return r.Turns.TurnTitle(id, 0) },
		Watched:             func(id string) bool { return r.Watches.Get(id) != nil },
		OnFollowedChange:    o.OnFollowedChange,
		FollowTask:          r.Follow.Follow,
		PhoneAlerts:         r.PhoneAlerts,
		PhoneSeen:           r.phoneSeen.Load,
		OnAgentNeedsYou:     o.OnAgentNeedsYou,
		Muted:               o.Muted,
		IsSnoozed:           r.waitsForLimit,
		ObserveUsageLimitScreen: func(id, screen string) bool {
			ul := ParseScreenUsageLimit(screen, time.UnixMilli(int64(r.o.Now())))
			if ul == nil {
				return false
			}
			if sr := r.Resume.ObserveUsageLimit(id, ul); sr != nil {
				r.Hub.Redecorate()
				return true
			}
			return false
		},
		Snapshot:    r.snapshot,
		PaneSession: r.PaneSession,
		ReadScreen:  o.ReadScreen,
		AgyTurn:     r.agyTurn,
		Remote:      func(id string) bool { return r.Sources.RemoteAddress(id) != "" },
		Mesh:        r.paneMesh,
		Checkpoints: o.Checkpoints,
		Now:         r.o.Now,
		After:       func(ms float64, f func()) { r.o.After(ms, f) },
	})
	r.Setup = o.Setup
	if r.Setup == nil && r.CoreSource != nil && o.Session == "" {
		r.Setup = NewCoreSetup(CoreSetupOptions{Home: r.o.Home, OnChange: func() {
			r.Hub.Announce()
			if r.Migration != nil {
				r.Migration.Announce()
			}
		}})
	}
	if r.Setup != nil {
		// index.ts: hub.setSetup(() => this.setupState()). Without it an
		// offline herdr message has no setup, so a computer with no Herdr
		// Core showed "herdr isn't running" and Retry instead of Set up.
		r.Hub.SetSetup(r.SetupState)
	}
	if r.Setup != nil && r.CoreSource != nil && runtime.GOOS == "darwin" && (o.Setup != nil || (o.Old == nil && o.Core == nil)) {
		r.CoreSource.SetBeforeLocalShell(r.ensureLocalGUISession)
	}
	r.Migration = r.newMigration()
	seenOnlineState, wasOnline := false, false
	parts := HubListenerParts{
		Migration:   r.Migration,
		Use:         r.Use,
		Status:      r.Status,
		Turns:       r.Turns,
		PhoneAlerts: r.PhoneAlerts,
		Activity:    r.Activity,
		Namers:      r.Namers,
		Sources:     r.Sources,
		Resume:      r.Resume,
		Tabs:        o.TabsSeen,
		Now:         r.o.Now,
		OnHerdrState: func(nowOnline bool) {
			becameOnline := seenOnlineState && !wasOnline && nowOnline
			seenOnlineState = true
			wasOnline = nowOnline
			if !becameOnline || !r.sessionRepairEnabled.Load() {
				return
			}
			if _, core := r.Hub.Backends(); core {
				go r.RepairCoreSession()
			}
		},
	}
	r.Listener = NewHubListener(parts.Handle)
	return r
}

// EnableSessionRepair allows the runtime to repair a broken or non-GUI
// macOS Herdr Core session whenever Core reconnects after being offline.
func (r *Runtime) EnableSessionRepair() { r.sessionRepairEnabled.Store(true) }

// RepairCoreSession checks whether Herdr Core is in a dead or non-GUI
// macOS session, restarts it into Alma's Aqua session when needed, and
// kicks the hub so clients reconnect immediately.
func (r *Runtime) RepairCoreSession() bool {
	rep, ok := r.Setup.(interface{ RepairLostSession() bool })
	if !ok {
		return false
	}
	if !rep.RepairLostSession() {
		return false
	}
	r.sessionRepairMu.Lock()
	r.sessionRepairTriedAt = 0
	r.sessionRepairMu.Unlock()
	r.Hub.Kick()
	return true
}

const sessionRepairCooldownMS = 60_000

// ensureLocalGUISession runs right before openShell starts a new local
// terminal on macOS: it waits for any in-flight core start/repair and, if
// herdr-core's `hello` reports a non-GUI login_session (`gui: false`, e.g.
// started over SSH in Background), repairs it into Aqua before creating
// the terminal on the wrong holder.
func (r *Runtime) ensureLocalGUISession() {
	if r.Setup == nil || r.CoreSource == nil {
		return
	}
	if w, ok := r.Setup.(interface{ WaitPending() }); ok {
		w.WaitPending()
	}
	rep, ok := r.Setup.(interface{ RepairLostSession() bool })
	if !ok {
		return
	}
	res, err := r.CoreSource.client.Call("hello", obj(), 2*time.Second)
	if err != nil {
		return
	}
	ls := objOf(val(objOf(res), "login_session"))
	if ls == nil || ls.Val("gui") != false {
		return
	}
	now := r.o.Now()
	r.sessionRepairMu.Lock()
	if r.sessionRepairTriedAt > 0 && now-r.sessionRepairTriedAt < sessionRepairCooldownMS {
		r.sessionRepairMu.Unlock()
		return
	}
	r.sessionRepairTriedAt = now
	r.sessionRepairMu.Unlock()
	if rep.RepairLostSession() {
		r.sessionRepairMu.Lock()
		r.sessionRepairTriedAt = 0
		r.sessionRepairMu.Unlock()
		r.Hub.Kick()
	}
}

// sessionFinders is the service's codexSessions, claudeSessions and
// piSessions: the Claude finder asks herdr for a pane's processes and
// looks in the cached config folders.
func (r *Runtime) sessionFinders(o SessionNamersOptions) SessionNamersOptions {
	home, envDir, call := r.o.Home, r.o.Getenv("CLAUDE_CONFIG_DIR"), o.Call
	claude := &herdrtranscript.ClaudeSessionFinder{Deps: herdrtranscript.ClaudeSessionFinderDeps{
		ConfigDirs: r.ClaudeDirs.Dirs,
		PaneProcesses: func(_ context.Context, paneID string) ([]int, error) {
			res, err := call("pane.process_info", obj("pane_id", paneID), 2*time.Second)
			if err != nil {
				return nil, err
			}
			return foregroundPids(res), nil
		},
		TranscriptWritten: func(id, cwd string, dirs []string) (float64, bool) {
			file := herdrtranscript.FindClaudeTranscript(id, cwd, home, dirs, envDir)
			if file == "" {
				return 0, false
			}
			st, err := os.Stat(file)
			if err != nil {
				return 0, false
			}
			return float64(st.ModTime().UnixNano()) / 1e6, true
		},
	}}
	codex := herdrtranscript.NewCodexSessionFinder(herdrtranscript.CodexSessionFinderDeps{Home: home})
	r.codex = codex
	return SessionFinders(o, codex, claude, herdrtranscript.NewPiSessionFinder(home))
}

// foregroundPids is a pane.process_info answer's foreground pids, the
// whole positive numbers among them.
func foregroundPids(res any) []int {
	pids := []int{}
	for _, p := range asAnyList(routeField(res, "process_info", "foreground_processes")) {
		n := jsonx.ToNumber(ccGet(p, "pid"))
		if n > 0 && n == math.Trunc(n) && !math.IsInf(n, 0) {
			pids = append(pids, int(n))
		}
	}
	return pids
}

// agyTurn is agyTurnOf for the pane, with the session it goes by:
// agy.get(id)?.id ?? pane.agent_session?.value.
func (r *Runtime) agyTurn(id string, pane *jsonx.Object) AgyTurnState {
	var session any
	if f, ok := r.Sources.Agy.Get(id); ok {
		session = f.ID
	} else if pane != nil {
		session = routeField(pane, "agent_session", "value")
	}
	return r.Sources.Readers.AgyTurnOf(id, pane, session)
}

// runLsof is execFile('lsof', args, {timeout: 5_000}): its output, even
// when it exits non-zero (a pid gone since).
func runLsof(args ...string) string {
	if text, ok := herdrtranscript.LsofOpenFiles(args); ok {
		return text
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "lsof", args...).Output()
	return string(out)
}

// every is setInterval on a ticker.
func every(ms float64, f func()) func() {
	t := time.NewTicker(time.Duration(ms * float64(time.Millisecond)))
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-t.C:
				f()
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { t.Stop(); close(done) }) }
}

// Start joins the hub, starts it, and checks on followed chats every five
// minutes when tasks are followed; its own herdr's server also reopens
// auto-archived chats asleep, moves settled chats, sweeps idle ones and
// notes agents that quit. A second Start does nothing.
func (r *Runtime) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started {
		return
	}
	r.started = true
	_, r.leave = r.Hub.Join(r.Listener.Listen)
	r.Hub.Start()
	if r.o.OnTaskStopped != nil {
		r.stopTck = append(r.stopTck, r.o.Every(5*60_000, r.Follow.CheckIdle))
	}
	if r.o.Session == "" {
		r.stopTck = append(r.stopTck, r.o.Every(60_000, func() { go r.RestoreAutoArchived() }))
		r.stopTck = append(r.stopTck, r.o.Every(60_000, func() {
			go func() {
				r.Migration.FoldSameNamed()
				r.Migration.Settled()
			}()
		}))
		r.stopTck = append(r.stopTck, r.startSleep()...)
	}
}

// Stop stops the hub and the checks, and lets the messages queued so far
// be handled.
func (r *Runtime) Stop() {
	r.mu.Lock()
	if !r.started {
		r.mu.Unlock()
		return
	}
	r.started = false
	leave, stops := r.leave, r.stopTck
	r.leave, r.stopTck = nil, nil
	r.mu.Unlock()
	for _, s := range stops {
		s()
	}
	if leave != nil {
		leave()
	}
	if r.Resume != nil {
		r.Resume.StopAll()
	}
	if r.SchedSends != nil {
		r.SchedSends.StopAll()
	}
	r.Hub.Stop()
	r.Listener.Wait()
	r.keptTurns.Save()
}

// waitsForLimit is whether the pane waits for its usage limit to end, to be
// sent on by itself then.
func (r *Runtime) waitsForLimit(paneID string) bool {
	if r.Resume == nil {
		return false
	}
	sr := r.Resume.Get(paneID)
	return sr != nil && sr.SendAt > int64(r.o.Now())
}

// snapshot is hub.currentSnapshot(), a nil any for none.
func (r *Runtime) snapshot() any {
	if s := r.Hub.CurrentSnapshot(); s != nil {
		return s
	}
	return nil
}

// PaneSession is paneSession: the pane in the current snapshot, or nil.
func (r *Runtime) PaneSession(paneID string) *jsonx.Object {
	return r.panes.find(r.snapshot(), paneID)
}

// transcriptPath is the file of transcriptFor(paneID), ok false for none.
func (r *Runtime) transcriptPath(paneID string) (string, bool) {
	t := r.Transcripts.For(paneID)
	return t.Path, t.Code == ""
}

// turnTranscript is prepareTranscript then transcriptFor, for the turn
// namer: ok false for a lookup error.
func (r *Runtime) turnTranscript(paneID string) (TurnTailReader, string, bool, error) {
	r.Transcripts.Prepare(paneID)
	found := r.Transcripts.For(paneID)
	t := found.Reader(r.Images)
	if t == nil {
		return nil, "", false, nil
	}
	return t, found.SessionID, true, nil
}

// NameActivityTurns is nameActivityTurns: names the turns of the agents
// at work for the Live Activity just registered.
func (r *Runtime) NameActivityTurns() { r.Turns.NameActivityTurns(r.snapshot()) }

// Followed is followed(): the chats the personal agent follows, as the
// running-tasks list shows them (none while herdr is down).
func (r *Runtime) Followed() ([]*jsonx.Object, error) {
	return FollowedChats(r.Watches.All(), r.snapshot(), r.Hub.Online())
}

// MarkPhoneSeen is markPhoneSeen: the phone opened the agents screen, and
// from then on agents that need the user are pushed. The flag is kept in
// phone-seen; unwritable, it lasts this run.
func (r *Runtime) MarkPhoneSeen() {
	if r.phoneSeen.Swap(true) {
		return
	}
	if err := os.MkdirAll(r.o.DataDir, 0o755); err == nil {
		_ = os.WriteFile(r.phoneSeenFile, []byte(time.Now().UTC().Format("2006-01-02T15:04:05.000Z")), 0o644)
	}
}

// paneMesh is the core pane's key across an hc mesh, for its phone pushes.
func (r *Runtime) paneMesh(id string) (core, key string, own, ok bool) {
	if !isCoreID(id) || r.CoreIds == nil {
		return "", "", false, false
	}
	address := fromCoreID(id)
	core = r.CoreIds.Of(address)
	key, own, ok = MeshOf(address, core)
	return core, key, own, ok
}

// coreSourceOptions is the runtime's CoreSource options. Windows must say
// so: hc names a Windows terminal's shell as its foreground program, so an
// agent there is found under the shell in PowerShell's process list. Left
// false, the server ran ps (absent on Windows) and took every shell's
// terminal for one with no agent, so agy, Claude Code and Codex all showed
// as plain terminals once herdr ran on Go (Discord: Dawson).
func coreSourceOptions(home, dataDir, goos string) CoreSourceOptions {
	return CoreSourceOptions{Home: home, MirrorDir: filepath.Join(dataDir, "machines"), Windows: goos == "windows", ProcessEnv: macproc.Env}
}

// agyLook is AgySessions' look with herdr-core's agy processes, as Node's
// (nil without herdr-core: the default, which has none to give on Windows).
func (r *Runtime) agyLook() func() herdrtranscript.AgyLook {
	src := r.CoreSource
	if src == nil {
		return nil
	}
	return func() herdrtranscript.AgyLook {
		return herdrtranscript.AgyConversations(herdrtranscript.AgyScan{}, src.AgyPanes)
	}
}

// CodexLeftSession reports whether a Codex pane explicitly left sessionID
// (e.g. via /new or /clear) and is waiting for a replacement rollout.
func (r *Runtime) CodexLeftSession(paneID, sessionID string) bool {
	if r == nil || paneID == "" {
		return false
	}
	if isCoreID(paneID) && r.CoreSource != nil {
		return r.CoreSource.CodexLeftSession(fromCoreID(paneID), sessionID)
	}
	if r.codex != nil {
		return r.codex.LeftSession(paneID, sessionID)
	}
	return false
}

// AgySessionOf returns the live conversation id AgySessions observed for paneID.
func (r *Runtime) AgySessionOf(paneID string) string {
	if r == nil || r.Sources == nil || r.Sources.Agy == nil || paneID == "" {
		return ""
	}
	if f, ok := r.Sources.Agy.Get(paneID); ok {
		return f.ID
	}
	return ""
}

// heldAgySession is the conversation the agy in paneID itself holds open, ""
// when there is none or it was only guessed from the pane's folder: what
// asks for it quits the agent and opens this conversation again, and a
// guess could open another one. herdr's own pane names no session for agy.
func (r *Runtime) heldAgySession(paneID string) string {
	if r == nil || r.Sources == nil || r.Sources.Agy == nil {
		return ""
	}
	if f, ok := r.Sources.Agy.Get(paneID); ok && f.Sure {
		return f.ID
	}
	return ""
}

// SessionInSnapshot returns the decorated agent_session.value recorded for
// paneID in the latest hub snapshot (covers agy, opencode, grok, etc.).
func (r *Runtime) SessionInSnapshot(paneID string) string {
	if r == nil || r.Hub == nil || paneID == "" {
		return ""
	}
	snap := r.Hub.CurrentSnapshot()
	if snap == nil {
		return ""
	}
	for _, v := range asAnyList(snap.Val("panes")) {
		p := objOf(v)
		if p == nil || p.Val("pane_id") != paneID {
			continue
		}
		if s, ok := routeField(p, "agent_session", "value").(string); ok {
			return s
		}
		return ""
	}
	return ""
}

type panePermHint struct {
	mode      string
	file      string
	minOffset int64
}

type claudePermBaseline struct {
	file string
	size int64
}

// SetPanePermHint records a recently applied permission_mode for paneID so
// non-core panes and immediate snapshots reflect the switch right away, and
// fences pre-restart Claude transcript permissionMode records until Claude
// appends a new record.
func (r *Runtime) SetPanePermHint(paneID, mode string) {
	mode = ParsePermissionMode(mode)
	if paneID == "" || mode == "" {
		return
	}
	trFile := ""
	var trSize int64 = -1
	if r.Sources != nil && r.Sources.Readers != nil {
		if p := r.PaneSession(paneID); p != nil {
			if f, sz := r.Sources.Readers.ClaudeTranscriptState(paneID, p); f != "" {
				trFile, trSize = f, sz
			}
		}
	}
	r.holdMu.Lock()
	if r.permHints == nil {
		r.permHints = map[string]panePermHint{}
	}
	r.permHints[paneID] = panePermHint{mode: mode, file: trFile, minOffset: trSize}
	delete(r.claudePermBase, paneID)
	// The program this was read off is being started again.
	delete(r.argvPerms, paneID)
	r.holdMu.Unlock()
	if r.CoreSource != nil && isCoreID(paneID) {
		r.CoreSource.SetStartedPermissionMode(fromCoreID(paneID), mode)
	}
}

// panePermissionMode computes a pane's observed per-session permission tier
// ("ask", "auto", or "bypass") for supported coding agent panes, returning ""
// for other agents.
// paneAccount is the further login the agent in a pane is on: the one whose
// folder holds its session, else the one its terminal was started on.
func (r *Runtime) paneAccount(paneID string, p *jsonx.Object) (AgentAccount, bool) {
	if len(r.Accounts.List()) == 0 {
		return AgentAccount{}, false
	}
	agent, _ := p.Val("agent").(string)
	if accountVar(agent) == "" || (r.Sources != nil && r.Sources.RemoteAddress(paneID) != "") {
		return AgentAccount{}, false
	}
	var x AgentAccount
	id, found := "", false
	if s := objOf(p.Val("agent_session")); s != nil && s.Val("kind") == "id" {
		id, found = r.Accounts.Where(agent, jsStr(s.Val("value")))
	}
	if found {
		x, _ = r.Accounts.Get(id)
	} else if r.CoreSource != nil && isCoreID(paneID) {
		x = r.CoreSource.PaneAccount(paneID)
	}
	return x, x.Agent == agent
}

func (r *Runtime) panePermissionMode(paneID string, p *jsonx.Object) string {
	if r.Sleep != nil {
		if m := r.SleepOf(paneID).PermissionMode(paneID); m != "" {
			return m
		}
	}
	agent, _ := p.Val("agent").(string)
	if !SupportsPermissionMode(agent) {
		return ""
	}
	coreMode := ""
	if r.CoreSource != nil && isCoreID(paneID) {
		coreMode = r.CoreSource.PermissionMode(paneID)
	}
	r.holdMu.Lock()
	hint, hasHint := r.permHints[paneID]
	r.holdMu.Unlock()

	baseMode := coreMode
	if baseMode == "" && hasHint {
		baseMode = hint.mode
	}
	if baseMode == "" && agent == "pi" {
		baseMode = ReadPiPermissionMode(r.o.Home, paneID)
	}
	if baseMode == "" {
		baseMode = r.argvPermissionMode(paneID, agent, p)
	}
	if baseMode == "" && agent == "claude" && r.CoreSource != nil && (r.Sources == nil || r.Sources.RemoteAddress(paneID) == "") {
		cwd, _ := p.Val("foreground_cwd").(string)
		if cwd == "" {
			cwd, _ = p.Val("cwd").(string)
		}
		account, _ := r.paneAccount(paneID, p)
		baseMode = r.CoreSource.ClaudeSettingsPerm(cwd, account)
	}
	if baseMode == "" {
		baseMode = DefaultPermissionModeForAgent(agent)
	}

	if agent == "claude" && !jsonx.Truthy(p.Val("sleeping")) && r.Sources != nil && r.Sources.Readers != nil {
		trMode, trFile, trLineStart, trSize := r.Sources.Readers.ClaudePermissionMode(paneID, p)
		if trFile != "" {
			if hasHint {
				if hint.minOffset < 0 {
					r.holdMu.Lock()
					if cur, ok := r.permHints[paneID]; ok && cur.minOffset < 0 {
						cur.file = trFile
						cur.minOffset = trSize
						r.permHints[paneID] = cur
						hint = cur
					}
					r.holdMu.Unlock()
				}
				if hint.file == trFile {
					if trMode != "" && trLineStart >= hint.minOffset {
						return trMode
					}
					return baseMode
				}
				// Different transcript file: old restart fence belongs to a previous session.
				r.holdMu.Lock()
				if cur, ok := r.permHints[paneID]; ok && cur.file == hint.file {
					delete(r.permHints, paneID)
				}
				r.holdMu.Unlock()
			}
			if trMode != "" {
				if baseMode == PermissionModeAsk {
					if trMode == PermissionModeAuto || trMode == PermissionModeBypass {
						return trMode
					}
				} else {
					r.holdMu.Lock()
					if r.claudePermBase == nil {
						r.claudePermBase = map[string]claudePermBaseline{}
					}
					base, ok := r.claudePermBase[paneID]
					if !ok || base.file != trFile {
						base = claudePermBaseline{file: trFile, size: trSize}
						r.claudePermBase[paneID] = base
					}
					r.holdMu.Unlock()
					if trLineStart >= base.size || trMode == PermissionModeBypass {
						return trMode
					}
				}
			}
		}
	}
	return baseMode
}
