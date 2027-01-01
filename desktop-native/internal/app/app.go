// Package app is the native Alma desktop UI: state, backend sync and views.
//
// Threading: every field of App is owned by the UI (main) thread. Network
// goroutines hand results back with win.Update, never by touching state.
//
// Thread message state follows CLAUDE.md's ledger rules (postmortem/011):
// a thread's message list only changes through setMessages, which takes
// a list that came out of the ledger (Merge / ReconcileSnapshot) and runs
// the vanish guard on the transition.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/ledger"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// maxLiveThreads bounds how many visited threads keep live state.
const maxLiveThreads = 12

// maxBlockRecoveryRetries bounds automatic recovery refetches when
// applySnapshot hits ledger.Block while ts.data == nil and nothing else is
// in flight for the open thread.
const maxBlockRecoveryRetries = 3

// threadLoadSlowLog is the duration past which fetchThread logs a slow load.
var threadLoadSlowLog = 2 * time.Second

// threadState is one thread's live, ledger-governed message state.
type threadState struct {
	id     string
	data   *api.ThreadWithMessages // nil until the entry fetch lands
	ledger *ledger.Ledger
	accs   map[string]*api.Accumulator
	early  map[string][]api.Delta // deltas that came before their message

	rowKeys   []any                   // the list's row keys (rowKey) ...
	rowKeysOf *api.ThreadWithMessages // ... worked out for this data

	entryFence        int64
	fetchReqAt        int64 // highest requestedAt stamped on this thread
	lastApplied       *int64
	blockRetries      int // consecutive ledger.Block recovery fetches while data == nil
	loading           bool
	fetching          int  // thread fetches in flight
	stale             bool // refetchLive: changed while off screen; read again when drawn
	readTries         int  // readAgain: reads in a row that failed over messages on screen
	readAgainSet      bool // readAgain: one is waiting
	slow              bool // the loading watchdog has fired: say it is still loading
	gaveUp            bool // the watchdog stopped: say so, with Retry
	err               string
	lastError         string
	lastErrKey        string      // the provider whose key the last error refused (a1_main.go)
	redo              *threadRedo // the retry or edit under way (y2_retry.go)
	errDetailOpen     bool        // progressive disclosure for raw error payloads (a1_main.go)
	unseenBelow       int         // information scent: new messages arrived while scrolled away from bottom
	lastStreamAt      time.Time
	lastLivenessProbe time.Time
	list              ui.ListState
	usedAt            int64
	lt                ltWindow // lt_window.go: how much of a long thread is held
}

// App is the whole UI state.
type App struct {
	win        *mygo.Window
	post       func(func()) // tests: where update sends work when there is no window
	postQuiet  func(func()) // tests: where updateIf sends it, not redrawing
	qh         quitHold     // ux14_quithold.go
	msgPass    msgPass      // msg_pass.go
	client     *api.Client
	swarmBell  hdcBell // hdc_swarm.go: rung on swarm_changed
	socket     *api.Socket
	ctx        context.Context
	cancel     context.CancelFunc
	looks      idleLooks                   // what a poll asks before it wakes the UI thread (idle_looks.go)
	picFrame   atomic.Uint64               // monotonic UI frame counter for image-cache pinning (mem_cache.go)
	sf         sfState                     // which chats a frame drew, for streamed deltas (sf_frames.go)
	hds        hdsState                    // herdr side (hds_state.go)
	sideHd     string                      // the herdr dock's owner while a side chat is drawn in it (ux34DockTab)
	bd         bdHosts                     // boards, per computer (bd_api.go)
	rc         rcState                     // the Alma side on another computer (rc_host.go)
	nw         nwState                     // another window, on a chat of its own (nw_window.go)
	plp        plpState                    // plugin panels (plp_panel.go)
	rcb        rcBrowseState               // its folder browser (rc_browse.go)
	n3a        n3aState                    // replies, reactions, herdr chat cards (n3a_state.go)
	replacing  map[string]string           // the reply each running turn replaces, as the server says (y2_retry.go)
	y2         y2State                     // typing indicator: compaction result, analysis stages (y2_origin.go)
	retryLast  retryTurnState              // the turn F5 ran last (retry_key.go)
	y2Retries  map[string]*y2UpstreamRetry // per-thread live upstream retry status (y2_upstream_retry.go)
	y2RetrySeq int                         // bumps on retry status change to cancel stale countdown ticks

	memNote memNotice // why memory found nothing (memory_notice.go)

	memExtract *api.MemoryExtraction // why nothing was extracted (memory_notice.go)

	backendErr string
	bkOverdue  atomic.Bool // the backend's deadline passed (bk_wait.go)
	connected  bool

	threads            []api.Thread
	threadsReady       bool
	threadsFetchSeq    atomic.Uint64
	modelsFetchSeq     atomic.Uint64
	settingsFetchSeq   atomic.Uint64
	settingsLoading    bool
	settingsLoadErr    string
	settingsLoadMu     sync.Mutex
	settingsLoadCancel context.CancelFunc
	settingsLoadWake   chan struct{}
	generating         map[string]bool
	// genSnapSeen: a generating_snapshot came in on this connection, so the
	// live socket owns a.generating and a list fetch's isGenerating (a
	// database flag, behind the socket) may not put a finished chat back
	// under Running (Discord: ndemonctur).
	genSnapSeen  bool
	titleShown   string                   // the window's title as last set (ux22_title.go)
	awakeRelease func()                   // the hold on idle sleep while replies run (ux22_awake.go)
	awakeAgents  ux22Agents               // the agents at work in this computer's herdr, for that hold
	ux1Stops     map[string]*ux1StopState // a Stop in flight per thread (ux1_stop.go)
	ux1TurnEnd   map[string]time.Time     // natural turn-end coyote guard per thread (ux1_stop.go)
	ux1TypedAt   time.Time                // the composer's last edit (ux1_keys.go)
	sbSubCoyote  subCoyoteState           // context submenu safe-triangle coyote state (ux_principles.go)
	unread       map[string]bool
	states       map[string]*threadState

	current string // thread id; "" = home / new chat
	// routed is the routed thread while a secondary pane (split, side
	// chat, team) builds with current swapped to its own thread; "" otherwise.
	routed string
	cv     cvState // chat view chrome: routes, title meta, gauge, timeline (chatview_*.go)

	// cvPane is the pane whose state is in cv now, nil for the routed chat
	// (cvSplitSwap).
	cvPane *cvSplitPane

	crew cvCrewState // agent crew pill + panel (chatview_crew.go)

	trash trashState // Recently Deleted (trash.go)

	relayIn relaySignInState // the relay sign-in ran out (relay_signin.go)

	n1    n1State   // origin/main renderer catch-up (n1_*.go)
	ux2   ux2State  // persistent drafts (ux2_*.go)
	ux7   ux7State  // undoable deletes (ux7_undo.go)
	ux3   ux3State  // ⌘1–9 thread jumps (ux3_jump.go)
	ux4   ux4State  // the Reconnecting… pill (ux4_conn.go)
	bgd   bgdState  // browser_guide.go: adding the browser extension from a chat
	ux59  ux59State // attachment paths for drag-out (ux59_dragout.go)
	ux30G ux30Guard
	ux33  map[string]*ux33Limit // ux33_usage_limit.go  // approvals held while typing (ux30_redirect.go)
	stash stashState            // the prompt stash (composer_stash.go)
	swipe swipeState            // two-finger back/forward swipes (ux11_swipe.go)
	find  findState             // find in thread (ux12_find.go)
	// hdc_changed.go: a turn's changed files shown / showing all, a file's
	// diff turned from how it starts.
	hdcChangedShown, hdcChangedAll, hdcChangedFlip map[string]bool

	gd1        gd1State        // the launch target and client-only mode (gd1_launch.go)
	openPath   openPathState   // single-folder / single-file "Open with Alma" queue (open_path.go)
	updRestore updRestoreState // post-update route/view restore (upd_restore.go)

	cvs cvSplitState // split panes (chatview_split.go)

	sp spState        // speech input (speech.go)
	po promptOptState // prompt optimization (prompt_optimize.go)

	models        []api.Model
	modelsLoaded  bool // the model list has been fetched at least once
	modelsGen     int  // bumped on every models load (cmpLoadModels refetches capabilities)
	defaultModel  string
	favoriteModel []string
	collapsedProv []string // the model picker's folded providers (composer_model.go)
	themeSetting  string   // light | dark | system
	draftModel    string   // model picked before a thread exists

	// view state
	sidebarShown bool
	sbNarrow     sbNarrowState   // sidebar_narrow.go
	pc           paneChromeState // pane_chrome.go
	sidebarWidth float32
	threadList   ui.ListState
	filter       string
	renaming     string
	renameText   string
	draft        map[string]string
	md           markdown.Options
	toasts       []*toastItem
	toastSeq     int
	n4Swapped    bool // n4_swtoast.go
	toastTick    time.Time
	toastHover   bool
	reminderIn   bool
	openTools    map[string]bool

	navBack, navFwd []string

	held heldSends // send_hold.go: messages on their way out

	menu          *threadMenuState
	modelMenuOpen bool
	cmp           cmpState // the composer (composer_state.go)
	modelFilter   string
	msgMenu       string
	// Presences keep each menu built through its exit animation.
	menuShown          threadMenuState
	menuPres, morePres presence
	modelPres          presence
	msgMenuLast        string
	msgMenuH           float32
	msgFlash           string // the menu row showing its success state
	msgFlashUntil      time.Time
	msgBranching       bool
	cronPosting        map[string]bool // replies on their way to a routine's conversation (cron_postback.go)
	copiedMsg          string
	copiedUntil        time.Time
	modelMenuH         float32
	settingsOpen       bool
	sw                 settingsWindow
	showExternal       bool
	sidebarMode        string

	armedDelete  string
	armedAt      time.Time
	armedHovered bool

	selectMode bool
	selected   map[string]bool
	// goneThreads tombstones deleted threads: a late rename echo,
	// thread_updated or list fetch must not bring one back.
	goneThreads map[string]bool
	// ux17SettledFrom is the status each thread ⌘⇧S marked Done had
	// (ux17_settle.go).
	ux17SettledFrom map[string]string
	// ux25SettleTimer is set once the hourly auto-settle pass is running.
	ux25SettleTimer bool

	gb1 gb1State // analytics: the route last pageviewed, the loading watchdog (gb1_analytics.go)

	// sb is the sidebar's own state (sidebar_state.go).
	sb sbState

	pal            paletteState
	ps             psState        // project search, ux18_search.go
	th             thState        // theme picker, ux19_theme.go
	f6             f6State        // F6 between the window's parts, ux19_focus.go
	menus          menusState     // menus_more.go, menus_sys.go
	settingsTree   map[string]any // the decoded settings, for the palette's toggles
	launchTree     map[string]any // the settings row read before the backend answered; all there is client-only (gd1_client_settings.go)
	launchTC       map[string]any // themeConfig read before the backend answered (gd1_launch_theme.go)
	launchUI       map[string]any // ui, likewise (uiLocal)
	settingsTab    string
	settingsAnchor string

	as *asService // Appshots (as_service.go)

	ctxUsage map[string]*api.ContextUsage
	ctxSeq   map[string]uint64
	ctxKey   string

	incognito bool
	// incognitoDefault is chat.incognitoByDefault as home last took it
	// (nil: not yet): a change, the first read included, sets home's.
	incognitoDefault *bool
	mdDark           bool
	mdPal            *theme.Palette // the palette the window's Markdown was last themed for (w5_codeblock.go)
	msgUI            msgUIState
	msgPend          *msgPendState
	copiedAt         map[string]time.Time

	toolModel              string
	toolModelKnown         bool
	toolModelDismissed     bool
	toolModelDismissLoaded bool

	qw qwState // secondary windows A: Quick Chat, Share (qw_*.go)

	tk tkState // Task tool and composer gaps (tk_*.go)

	mp mpState // motion parity (mp_*.go)

	td tdState // Alma's conversation: Today (td_today.go)

	bots botsState // multi-bot personal agents & rooms (bots_*.go)
}

// New creates the app state.
func New() *App {
	x1InitLanguage() // x1_locale.go: LanguageDetector before settings load
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		ctx: ctx, cancel: cancel,
		generating:   map[string]bool{},
		unread:       map[string]bool{},
		states:       map[string]*threadState{},
		draft:        map[string]string{},
		openTools:    map[string]bool{},
		selected:     map[string]bool{},
		goneThreads:  map[string]bool{},
		ctxUsage:     map[string]*api.ContextUsage{},
		ctxSeq:       map[string]uint64{},
		copiedAt:     map[string]time.Time{},
		sidebarShown: true,
		sidebarWidth: 260,
		themeSetting: "system",
	}
	theme.RegisterFonts()
	a.md.Reveal = &markdown.Reveal{Unit: markdown.ByWord, FrameRate: sfStreamFPS}
	a.threadList.Key = func(i int) any { return a.visibleThreads()[i].ID }
	a.herdrHearStartFailures()
	return a
}

// Attach binds the window the app draws into.
func (a *App) Attach(w *mygo.Window) {
	a.win = w
	// Start the UI stall watchdog in all modes (including client-only, where
	// fa6PowerStart never runs because there is no local backend).
	uiStallWatchStart()
	a.watchLatePaths()
}

// SetBackendError shows why the backend could not start.
func (a *App) SetBackendError(err error) { a.backendErr = err.Error() }

// Close stops background work.
func (a *App) Close() {
	if a.rc.parent == nil {
		a.ux7Flush() // deletes still waiting out their Undo (ux7_undo.go)
	}
	if a.cancel != nil {
		a.cancel()
	}
	a.gb1StopTimer()
	a.ux22AwakeClose()
	for id := range a.rc.kids {
		a.rc.kids[id].Close()
	}
	for id := range a.rc.docks {
		a.rc.docks[id].Close()
	}
	a.nwCloseKids() // nw_window.go
	if a.rc.parent != nil || a.nwExtra() {
		if a.socket != nil {
			a.socket.Close()
		}
		a.cleanupAppCaches()
		return
	}
	a.updRestoreClose()
	a.asClose() // Appshots: disarm the daemon's tap (as_service.go)
	a.z5LayoutResetDrop()
	if a.socket != nil {
		a.socket.Close()
	}
	a.cleanupAppCaches()
}

// update runs fn on the UI thread (or now, in tests without a window).
func (a *App) update(fn func()) {
	switch {
	case a.win != nil:
		a.win.Update(func() {
			fn()
			a.looks.updates.Add(1)
			a.ux22AwakeSync()
			if a.sw.win != nil {
				a.sw.win.Invalidate() // the Settings window reads the same state
			}
			a.gwInvalidate() // so do the secondary windows (gw_state.go)
		})
	case a.post != nil:
		a.post(func() { fn(); a.looks.updates.Add(1); a.ux22AwakeSync() })
	default:
		fn()
		a.looks.updates.Add(1)
		a.ux22AwakeSync()
	}
}

// updateIf runs fn on the UI thread, then redraws as update does only if
// fn reports a change: for a poll whose answer is mostly the same.
func (a *App) updateIf(fn func() bool) {
	switch {
	case a.win != nil:
		a.win.Post(func() {
			if fn() {
				a.update(func() {})
			}
		})
	case a.postQuiet != nil:
		a.postQuiet(func() {
			if fn() {
				a.update(func() {})
			}
		})
	default:
		a.update(func() { fn() })
	}
}

// updateMainOnly runs fn on the UI thread without invalidating the Settings
// or secondary windows (used for high-frequency streaming message deltas).
func (a *App) updateMainOnly(fn func()) {
	switch {
	case a.win != nil:
		a.win.Update(func() {
			fn()
			a.looks.updates.Add(1)
			a.ux22AwakeSync()
		})
	case a.post != nil:
		a.post(func() { fn(); a.looks.updates.Add(1); a.ux22AwakeSync() })
	default:
		fn()
		a.looks.updates.Add(1)
		a.ux22AwakeSync()
	}
}

// onSocketEvent takes an event of /ws/threads, from the socket's goroutine.
func (a *App) onSocketEvent(ev api.Event) {
	ev.Read()
	if ev.Type == "message_delta" && a.win != nil {
		a.sfDelta(ev) // sf_frames.go: a frame only for a chat on screen
		return
	}
	if ev.Type == "message_delta" || ev.Type == "subagent_message_delta" {
		a.updateMainOnly(func() { a.handleEvent(ev) })
		return
	}
	a.update(func() { a.handleEvent(ev) })
}

// Connect starts syncing with the backend at base. Safe from any goroutine.
func (a *App) Connect(base string) {
	client := api.NewClient(base)
	a.tzFollow()
	sock := &api.Socket{URL: client.WSURL("/ws/threads")}
	sock.OnEvent = a.onSocketEvent
	sock.OnConnect = func() {
		a.update(func() {
			a.connected = true
			a.refreshAll()
			a.openPathFlush()
			a.rcRoot().updRestoreStep()
		})
		// Every (re)connect: a load that failed while the server was still
		// starting, or changes made while disconnected, are picked up. The
		// client goes in by value (a.client is set on the UI thread).
		go a.loadModels(client)
		go a.loadSettings(client)
	}
	sock.OnClose = func(error) { a.update(func() { a.connected = false; a.genSnapSeen = false }) }
	gb1Bind(a, client, sock) // gb1_analytics.go: whose window an event is from
	a.cancelSettingsLoad()
	a.update(func() {
		a.client = client
		a.socket = sock
		a.backendErr = ""
		a.settingsLoading = false
		a.settingsLoadErr = ""
		a.openPathFlush()
		a.updRestoreArm()
		a.rcRoot().updRestoreStep()
	})
	go sock.Run(a.ctx)
	a.syncSocketsStart(client) // /ws/settings, /ws/providers (sync_ws.go)
	if a.nwExtra() {
		return // nw_window.go: the hosts below are the first window's
	}
	if webBuild {
		// web_js.go: a browser tab hosts nothing for the server (no
		// in-app browser, capture, updater or plugin windows of its own).
		a.hdsConnect(base)
		a.w4TtsToastsStart(client)
		return
	}
	a.brPlStart(client)  // /ws/plugins plugin UI host (br_pl_channel.go)
	a.brIabStart(client) // /ws/iab-host in-app browser host (br_iab.go)
	a.hdsConnect(base)   // herdr: computers, alerts, badge (hds_state.go)
	a.k2UpdateHostStart(client)
	a.fa6CaptureHostStart(client)
	a.w4TtsToastsStart(client) // TTS download toasts (w4_tts.go)
}

var nowMsFn = func() int64 { return time.Now().UnixMilli() }

func nowMs() int64 { return nowMsFn() }

// refreshAll refetches the list and every live thread (after a reconnect
// the server may have dropped frames): the open one now, the rest when
// they are drawn (refetchLive).
func (a *App) refreshAll() {
	a.fetchThreads()
	a.botsRefresh()
	a.sb.pers.stale = true // and which is Alma's (sidebar_personal.go)
	for id, ts := range a.states {
		ts.readTries = 0
		a.refetchLive(id)
	}
}

// refetchLive reads a live thread again after a change the socket only
// announced: the open thread now; one in a split or Team pane on its next
// frame (chat), and one off screen when it is next opened or drawn. Every
// live thread read again on every thread_updated and reconnect was the
// 86 reads a minute of a long conversation over a remote computer's relay
// (Discord: 羡鱼); the web app reads only the open one.
func (a *App) refetchLive(id string) {
	ts := a.states[id]
	if ts == nil {
		return
	}
	if id == a.current {
		a.fetchThread(id)
		return
	}
	ts.stale = true
}

func (a *App) fetchThreads() {
	c := a.client
	if c == nil || a.rc.dock { // a dock App lists none (ux34_side_home.go)
		return
	}
	seq, asked := a.threadsFetchSeq.Add(1), time.Now()
	// The list honors Show External Chats from the first fetch: a kept
	// "on" left channel chats (Telegram…) out after a start or reload
	// until the More menu was opened (Discord: doraemon).
	ext := a.palExternal()
	go func() {
		ts, err := c.Threads(a.ctx, ext)
		a.update(func() {
			// Linearizability: drop stale responses from an earlier fetch or a
			// replaced client (e.g. switched computer / reconnected sidecar).
			if a.client != c || a.threadsFetchSeq.Load() != seq {
				return
			}
			if err != nil {
				a.showError(i18n.T("errors.loadChats", "Couldn't load chats: {{error}}", "error", err.Error()))
				return
			}
			live := ts[:0:0]
			for _, t := range ts {
				if !a.goneThreads[t.ID] && !neverListed(t) {
					live = append(live, t)
				}
			}
			a.ux34Adopt(live, asked)
			a.ux34ShareOld(c)
			a.threads = live
			a.threadsReady = true
			a.ux25SettleLoaded()  // ux25_autosettle.go
			a.rsApplyReadAt(live) // rs_readsync.go
			a.rcRoot().updRestoreStep()
			if !a.genSnapSeen {
				for _, t := range ts {
					if t.IsGenerating {
						a.generating[t.ID] = true
					}
				}
			}
		})
	}()
}

func (a *App) loadModels(c *api.Client) {
	seq := a.modelsFetchSeq.Add(1)
	ms, err := c.Models(a.ctx)
	if err != nil {
		log.Printf("models: %v", err)
		return
	}
	a.update(func() {
		if a.client != nil && a.client != c || a.modelsFetchSeq.Load() != seq {
			return
		}
		a.models = ms
		a.modelsLoaded = true
		a.modelsGen++
	})
}

func (a *App) loadSettings(c *api.Client) {
	if c == nil {
		return
	}
	seq, reqCtx, cancel, wake := a.beginSettingsLoad()
	a.update(func() {
		if a.client != nil && a.client != c || a.settingsFetchSeq.Load() != seq {
			return
		}
		if a.settingsTree == nil {
			a.settingsLoading = true
			a.settingsLoadErr = ""
		}
	})
	a.loadSettingsRun(c, seq, reqCtx, cancel, wake)
}

func (a *App) loadSettingsRun(c *api.Client, seq uint64, reqCtx context.Context, cancel context.CancelFunc, wake <-chan struct{}) {
	defer cancel()
	s, err := a.fetchSettingsWithRetry(reqCtx, wake, c, seq, "settings", func() {
		a.update(func() {
			if a.client != nil && a.client != c || a.settingsFetchSeq.Load() != seq {
				return
			}
			a.frRevealSettingsFailed() // fr_reveal.go: loadOnboardingState catch
		})
	})
	if err != nil {
		a.update(func() {
			if a.client != nil && a.client != c || a.settingsFetchSeq.Load() != seq {
				return
			}
			a.clearSettingsLoadHandle(seq)
			a.settingsLoading = false
			if a.settingsTree == nil {
				a.settingsLoadErr = err.Error()
			}
		})
		return
	}
	var chat struct {
		DefaultModel string `json:"defaultModel"`
	}
	var general struct {
		Theme    string `json:"theme"`
		Language string `json:"language"`
	}
	var uiS struct {
		SidebarMode string `json:"sidebarMode"`
	}
	var fav, folded []string
	_ = json.Unmarshal(s["collapsedModelProviders"], &folded)
	_ = json.Unmarshal(s["chat"], &chat)
	_ = json.Unmarshal(s["general"], &general)
	_ = json.Unmarshal(s["favoriteModels"], &fav)
	_ = json.Unmarshal(s["ui"], &uiS)
	tree := map[string]any{}
	for k, raw := range s {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			tree[k] = v
		}
	}
	fxNetSetProxy(s["network"])  // the herdr relay's proxy (fx_relayproxy.go)
	fxNetSetRoutes(s["network"]) // remote computers' roads (fx_remoteroutes.go)
	// x3_customca.go, x3_webproxy.go: the custom CA, the web views' proxy
	a.x3NetChanged(s["network"])
	w7NormalizeTree(tree) // w7_misc.go: applyDefaultsAndNormalize's fixes
	a.update(func() {
		if a.client != nil && a.client != c || a.settingsFetchSeq.Load() != seq {
			return
		}
		a.clearSettingsLoadHandle(seq)
		a.settingsLoading = false
		a.settingsLoadErr = ""
		a.settingsTree = tree
		a.tcEnsureSelectedCustoms(tree)
		herdrApplySkipPerms(tree) // herdr_skipperms.go
		// gb1_analytics.go: analyticsEnabled opt-in/out
		a.gb1OnSettings(tree)
		a.asOnSettings(tree) // Appshots: prewarm + restore the hotkey (as_service.go)
		a.a2OnSettings(tree) // a2_update.go: auto-download turned on
		a.c3LoginSync(false) // c3_login.go: the login item, read back from the OS
		a.sbApplySettings(tree)
		a.cmpPublishEffort() // rc_effort.go: a remote chat starts at this computer's level
		a.sidebarMode = uiS.SidebarMode
		if a.sidebarMode == "smart" {
			a.sbSmartEnsureLoaded()
		}
		a.defaultModel = chat.DefaultModel
		a.favoriteModel = fav
		a.collapsedProv = folded
		if general.Theme != "" {
			a.themeSetting = general.Theme
		}
		fxApplyLanguage(s["general"]) // fx_locale.go: "" keeps the detected language
		// The tray, now: a window that starts minimized to it draws no
		// frames, where menusSync runs otherwise.
		a.menusSync()
		a.rcRoot().updRestoreStep()
	})
	go a.loadToolModel(c, seq)
}

// setSidebarMode switches Simple / Project / GTD (settings.ui.sidebarMode).
// In a remote computer's chat the sidebar is still the window's: the mode
// lives in this computer's settings and rcSync copies it from the parent
// every frame, so the parent switches it.
func (a *App) setSidebarMode(mode string) {
	a.sidebarMode = mode
	if mode == "smart" {
		a.sb.smart.autoTriggered = false
		a.sbSmartEnsureLoaded()
	}
	if p := a.rc.parent; p != nil {
		p.setSidebarMode(mode)
		return
	}
	write := a.settingsWrite(map[string]any{"ui": map[string]any{"sidebarMode": mode}})
	if write == nil {
		return
	}
	go func() {
		if err := write(); err != nil {
			a.update(func() { a.showToast(err.Error()) })
		}
	}()
}

// state returns (creating) the live state of a thread.
func (a *App) state(id string) *threadState {
	ts := a.states[id]
	if ts == nil {
		ts = &threadState{id: id, ledger: ledger.New(), accs: map[string]*api.Accumulator{}, early: map[string][]api.Delta{}}
		// Keep live-write stamps strictly ahead of any fetch already stamped
		// on this thread across same-ms collisions or wall-clock step-backs.
		ts.ledger.Now = func() int64 {
			n := nowMs()
			if n <= ts.fetchReqAt {
				return ts.fetchReqAt + 1
			}
			return n
		}
		ts.list.FollowEnd = true
		ts.list.FollowAnimation = &ui.Smooth
		ts.list.FollowFrameRate = sfStreamFPS
		ts.list.Estimate = cvRowEstimate
		a.states[id] = ts
		a.evictStates()
	}
	ts.usedAt = nowMs()
	return ts
}

// raiseEntryFence advances ts.entryFence monotonically so any pre-entry
// in-flight fetch (including one stamped in the same ms or before a clock
// step-back) is fenced out while a fresh fetchThread right after passes.
func (ts *threadState) raiseEntryFence() {
	fence := nowMs() - 1
	if ts.entryFence > fence {
		fence = ts.entryFence
	}
	if ts.fetchReqAt > fence {
		fence = ts.fetchReqAt
	}
	if ts.lastApplied != nil && *ts.lastApplied > fence {
		fence = *ts.lastApplied
	}
	ts.entryFence = fence
	ts.blockRetries = 0
}

// nextFetchStamp captures requestedAt BEFORE a fetch starts (rule 1),
// strictly monotonic past entryFence, lastApplied, and any prior fetch on
// this thread so clock jitter or same-ms collisions never hit ledger.Block.
func (ts *threadState) nextFetchStamp() int64 {
	stamp := nowMs()
	if stamp <= ts.entryFence {
		stamp = ts.entryFence + 1
	}
	if ts.lastApplied != nil && stamp <= *ts.lastApplied {
		stamp = *ts.lastApplied + 1
	}
	if stamp <= ts.fetchReqAt {
		stamp = ts.fetchReqAt + 1
	}
	ts.fetchReqAt = stamp
	return stamp
}

func (a *App) evictStates() {
	if len(a.states) <= maxLiveThreads {
		return
	}
	var ids []string
	for id := range a.states {
		if id != a.current && !a.generating[id] {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return a.states[ids[i]].usedAt < a.states[ids[j]].usedAt })
	for _, id := range ids {
		if len(a.states) <= maxLiveThreads {
			break
		}
		ts := a.states[id]
		delete(a.states, id)
		a.pruneThreadCaches(id, ts)
	}
}

// openThread enters a thread: a new entry fence, then a fetch requested
// after it (rule 8: no cached object is ever submit-capable history).
func (a *App) openThread(id string) {
	if id != "" {
		a.rcRoot().updRestoreUserNav()
	}
	a.sbLeaveFresh(a.current, id) // sb_fresh.go: an untouched + chat goes
	a.cv.page = ""
	a.current = id
	a.rsRead(id)  // rs_readsync.go: read on every device
	ux36Held = "" // ux36_mark_unread.go: opening a thread reads it
	if id == "" {
		return
	}
	ts := a.state(id)
	ts.err, ts.gaveUp, ts.slow = "", false, false
	ts.raiseEntryFence()
	a.fetchThread(id)
}

// fetchThread loads a thread and folds the snapshot in through the ledger.
func (a *App) fetchThread(id string) { a.fetchThreadThen(id, nil) }

// fetchThreadThen is fetchThread with then (nil for none) run once the answer
// is in place, or failed.
func (a *App) fetchThreadThen(id string, then func()) {
	c := a.client
	if c == nil || id == "" {
		if then != nil {
			then()
		}
		return
	}
	ts := a.state(id)
	ts.loading = ts.data == nil
	ts.fetching++
	ts.stale = false
	requestedAt := ts.nextFetchStamp() // captured BEFORE the request (rule 1)
	started := time.Now()
	go func() {
		snap, err := c.ThreadWindow(a.ctx, id, ltTail, "", 0) // lt_window.go
		a.update(func() {
			if then != nil {
				defer then()
			}
			elapsed := time.Since(started)
			ts := a.states[id]
			if ts == nil {
				log.Printf("[thread-load] dropped thread=%s reason=ts_nil elapsedMs=%d err=%v", id, elapsed.Milliseconds(), err)
				return
			}
			if ts.fetching > 0 {
				ts.fetching--
			}
			ts.loading = ts.data == nil && ts.fetching > 0
			if err != nil {
				if e, ok := err.(*api.Error); ok && e.Status == 404 {
					log.Printf("[thread-load] error thread=%s elapsedMs=%d status=404 err=%v", id, elapsed.Milliseconds(), err)
					a.removeThread(id)
					return
				}
				log.Printf("[thread-load] error thread=%s elapsedMs=%d err=%v", id, elapsed.Milliseconds(), err)
				ts.err = err.Error()
				a.readAgain(ts)
				return
			}
			ts.readTries = 0
			ts.err, ts.gaveUp, ts.slow = "", false, false
			if elapsed > threadLoadSlowLog {
				log.Printf("[thread-load] slow thread=%s elapsedMs=%d msgs=%d hasMore=%v", id, elapsed.Milliseconds(), len(snap.Messages), ts.lt.earlier > 0)
			}
			a.applySnapshot(ts, snap, requestedAt)
		})
	}()
}

// How long readAgain waits before the first try, at most, and how many times it
// tries. A connection that comes back later reads every thread anyway
// (refreshAll).
var (
	readAgainFirst = time.Second
	readAgainMax   = 30 * time.Second
	readAgainTries = 10
)

// readAgain asks for a thread again after a read of it failed over messages
// already on screen. That read was asked for because they may have changed
// where the socket couldn't say so, as after a reconnect to another computer;
// dropped, it left the first half of a reply on screen until Alma was started
// again (Discord: watsonldac). With no messages to show, the pane says what went
// wrong itself, with Retry (gb1Watch).
func (a *App) readAgain(ts *threadState) {
	if ts.data == nil || len(ts.data.Messages) == 0 || ts.readAgainSet || ts.readTries >= readAgainTries {
		return
	}
	wait := min(readAgainFirst<<ts.readTries, readAgainMax)
	ts.readTries++
	ts.readAgainSet = true
	time.AfterFunc(wait, func() {
		a.update(func() {
			ts.readAgainSet = false
			if a.states[ts.id] != ts || a.ctx.Err() != nil || ts.err == "" || ts.fetching > 0 {
				return // closed, or another read answered or is out
			}
			a.refetchLive(ts.id)
		})
	})
}

func (a *App) applySnapshot(ts *threadState, snap *api.ThreadWithMessages, requestedAt int64) {
	genuine := ledger.IsGenuineEntryFetch(snap.ID, ts.id, &requestedAt, ts.entryFence, ts.lastApplied)
	switch ledger.DecideSnapshotApplication(genuine, ts.data != nil, false) {
	case ledger.Reconcile:
		snap = a.ltStitch(ts, snap)
		snapByID := make(map[string]api.Message, len(snap.Messages))
		for i := range snap.Messages {
			snapByID[snap.Messages[i].ID] = snap.Messages[i]
		}
		next, _ := ts.ledger.ReconcileSnapshot(ts.data, snap, requestedAt)
		// Adopt deltas buffered for rows whose message_added was lost, and
		// reconcile active accumulators against the raw server snapshot (not
		// the ledger-held live copy, which cannot clear a delta gap) then write
		// the protected live view back into next.Messages so streaming tails
		// and terminal tool states never flash backwards until the next delta.
		for i := range next.Messages {
			m := next.Messages[i]
			slot := m.Metadata.SlotID
			if acc := ts.accs[m.ID]; acc != nil {
				raw, hasRaw := snapByID[m.ID]
				hadGap := acc.HasGap()
				rawEpoch, rawSeq, rawHasSeq := "", int64(0), false
				if hasRaw {
					rawEpoch, rawSeq, rawHasSeq = api.MessageStreamWatermark(&raw)
				}
				hasWatermark := rawEpoch != "" || (rawHasSeq && rawSeq > 0)
				lt, hasLive := ts.ledger.LiveWriteTime(m.ID)
				snapCurrent := !hasLive || lt <= requestedAt
				src := m
				if hasRaw && (hasWatermark || (hadGap && snapCurrent)) {
					src = raw
				}
				beforeStale := acc.StaleSnapshots
				acc.ReconcileSnapshot(src, hasWatermark || snapCurrent)
				if delta := acc.StaleSnapshots - beforeStale; delta > 0 {
					streamDiagCounters.staleSnapshots.Add(delta)
				}
				mergedMsg := acc.Msg.Clone()
				if slot != "" && mergedMsg.Metadata.SlotID != slot {
					mergedMsg.Metadata.SlotID = slot
				}
				next.Messages[i] = mergedMsg
				streamDiagCounters.snapshotWritebacks.Add(1)
				if acc.HasGap() {
					a.scheduleGapResync(ts.id, m.ID)
				} else {
					a.clearGapResync(ts.id, m.ID)
				}
				continue
			}
			if early := ts.early[m.ID]; len(early) > 0 {
				delete(ts.early, m.ID)
				src := m
				if raw, hasRaw := snapByID[m.ID]; hasRaw {
					src = raw
				}
				acc := api.NewAccumulator(src)
				beforeDedup := acc.PartAddDeduped
				acc.AdoptSnapshotEarly(early)
				if delta := acc.PartAddDeduped - beforeDedup; delta > 0 {
					streamDiagCounters.partAddDeduped.Add(delta)
				}
				ts.accs[m.ID] = acc
				mergedMsg := acc.Msg.Clone()
				if slot != "" && mergedMsg.Metadata.SlotID != slot {
					mergedMsg.Metadata.SlotID = slot
				}
				next.Messages[i] = mergedMsg
				streamDiagCounters.snapshotWritebacks.Add(1)
				if acc.HasGap() {
					a.scheduleGapResync(ts.id, m.ID)
				} else {
					a.clearGapResync(ts.id, m.ID)
				}
			}
		}
		a.setMessages(ts, next, "fetch")
		ra := requestedAt
		ts.lastApplied = &ra
		ts.blockRetries = 0
		// Heal zombie a.generating states (e.g. optimistic send rejected before
		// thread_generating:false, or missed turn-end event): when an
		// authoritative fetch requested after the last live stream activity
		// reports IsGenerating == false and no optimistic user bubble awaits echo,
		// clear the stuck flag.
		if a.generating[ts.id] && !snap.IsGenerating && (ts.lastStreamAt.IsZero() || ts.lastStreamAt.UnixMilli() <= requestedAt) {
			hasPendingOpt := false
			for i := range next.Messages {
				if ledger.IsOptimistic(next.Messages[i].ID) {
					hasPendingOpt = true
					break
				}
			}
			if !hasPendingOpt {
				delete(a.generating, ts.id)
				delete(ux50Since, ts.id)
				a.sb.gtdRev++
				a.finalizeThreadAccs(ts, false)
			}
		}
		a.mergeThreadMeta(snap.Thread)
	case ledger.CacheMetadata:
		a.setMessages(ts, ts.ledger.ApplyCacheMetadata(ts.data, snap), "metadata")
		a.mergeThreadMeta(snap.Thread)
	case ledger.Block:
		var lastApp int64 = -1
		if ts.lastApplied != nil {
			lastApp = *ts.lastApplied
		}
		log.Printf("[thread-load] blocked thread=%s requestedAt=%d entryFence=%d lastApplied=%d dataNil=%v fetching=%d retries=%d",
			ts.id, requestedAt, ts.entryFence, lastApp, ts.data == nil, ts.fetching, ts.blockRetries)
		if ts.data == nil && a.current == ts.id && ts.fetching == 0 && a.client != nil && ts.blockRetries < maxBlockRecoveryRetries {
			ts.blockRetries++
			a.fetchThread(ts.id)
		}
	}
}

// setMessages is the only place a thread's list changes. next must come
// from the ledger. The vanish guard heals and reports any illegitimate loss.
func (a *App) setMessages(ts *threadState, next *api.ThreadWithMessages, reason string) {
	if next == nil {
		return
	}
	if ts.data != nil {
		if lost := ts.ledger.FindIllegitimatelyLost(ts.data, next); len(lost) > 0 {
			ids := make([]string, len(lost))
			for i, m := range lost {
				ids[i] = m.ID
			}
			log.Printf("ERROR thread_messages_vanish_guard_triggered thread=%s reason=%s lost=%v", ts.id, reason, ids)
			a.gb1VanishGuard(ts.id, lost) // gb1_analytics.go
			next = ts.ledger.RestoreLost(ts.data, next, lost)
		}
	}
	a.mpNoteWrite(ts.data, next) // mp_messages.go: a send earns its entry motion
	ts.data = next
	if ts.list.Key == nil {
		ts.list.Key = func(i int) any {
			return ts.rowKey(ux34SkipCount(ts, ts.msgCount()) + i)
		}
	}
}

func (ts *threadState) msgCount() int {
	if ts == nil || ts.data == nil {
		return 0
	}
	return len(ts.data.Messages)
}

// rowKey is the message list's key for row i: the message's send
// (ledger.SendKey), not its id. The list keeps a row's element, its
// measured height and where it follows the end by this key; keyed by id,
// the server's row taking the optimistic bubble's place was a row the
// list had never seen, built afresh (postmortem/364). The keys are worked
// out once per list: two rows of one send (never both kept by the ledger)
// fall back to their ids, as keys must differ.
func (ts *threadState) rowKey(i int) any {
	d := ts.data
	if d == nil || i < 0 || i >= len(d.Messages) {
		return i
	}
	if ts.rowKeysOf != d || len(ts.rowKeys) != len(d.Messages) {
		ts.rowKeysOf = d
		ts.rowKeys = ts.rowKeys[:0]
		seen := make(map[string]bool, len(d.Messages))
		for j := range d.Messages {
			k := ledger.SendKey(&d.Messages[j])
			if seen[k] {
				k = d.Messages[j].ID
			}
			seen[k] = true
			ts.rowKeys = append(ts.rowKeys, k)
		}
	}
	return ts.rowKeys[i]
}

// mergeThreadMeta updates the sidebar's copy of a thread. One updated
// since it was listed (a message sent in it) moves to where GET
// /api/threads would put it now, as a fetch of the list would.
func (a *App) mergeThreadMeta(t api.Thread) {
	if a.goneThreads[t.ID] {
		return
	}
	a.sbTouch()
	a.ux34AdoptRow(&t, time.Now())
	if neverListed(t) {
		a.threads = slices.DeleteFunc(a.threads, func(x api.Thread) bool { return x.ID == t.ID })
		return
	}
	for i := range a.threads {
		if a.threads[i].ID == t.ID {
			newer := sbParseTime(t.UpdatedAt).After(sbParseTime(a.threads[i].UpdatedAt))
			a.threads[i] = t
			if newer {
				a.threads = slices.Delete(a.threads, i, i+1)
				j := 0
				for j < len(a.threads) && !threadListedBefore(&t, &a.threads[j]) {
					j++
				}
				a.threads = slices.Insert(a.threads, j, t)
			}
			return
		}
	}
	if !hiddenFromThreadList(t) {
		a.threads = append([]api.Thread{t}, a.threads...)
	}
}

// bumpThreadActivity advances a thread's UpdatedAt monotonically on live
// conversation activity (sending, generating, receiving a reply, finishing) so
// recent-activity lists move it to the top at once without waiting for reload.
func (a *App) bumpThreadActivity(threadID, ts string) {
	if threadID == "" || a.goneThreads[threadID] {
		return
	}
	at := sbParseTime(ts)
	if at.IsZero() {
		at = time.Now().UTC()
	}
	for i := range a.threads {
		if a.threads[i].ID != threadID {
			continue
		}
		prevAt := sbParseTime(a.threads[i].UpdatedAt)
		if !at.After(prevAt) {
			return
		}
		t := a.threads[i]
		t.UpdatedAt = at.UTC().Format("2006-01-02T15:04:05.000Z")
		j := 0
		for k := range a.threads {
			if k == i {
				continue
			}
			if !threadListedBefore(&t, &a.threads[k]) {
				j++
				continue
			}
			break
		}
		if j == i {
			a.threads[i].UpdatedAt = t.UpdatedAt
			if at.UTC().Truncate(time.Minute) != prevAt.UTC().Truncate(time.Minute) {
				a.sbTouch()
			}
			return
		}
		a.threads = slices.Delete(a.threads, i, i+1)
		a.threads = slices.Insert(a.threads, j, t)
		a.sbTouch()
		return
	}
}

// threadListedBefore reports whether GET /api/threads lists x before y:
// favorites first, pinned ones before them in their order, then the
// latest updated (database-sqlite.ts getAllThreads' ORDER BY).
func threadListedBefore(x, y *api.Thread) bool {
	if x.IsFavorited != y.IsFavorited {
		return x.IsFavorited
	}
	if x.IsFavoritePinned != y.IsFavoritePinned {
		return x.IsFavoritePinned
	}
	if xo, yo := x.FavoritePinnedOrder, y.FavoritePinnedOrder; (xo == nil) != (yo == nil) || xo != nil && *xo != *yo {
		return yo == nil || xo != nil && *xo > *yo // NULL sorts last in DESC
	}
	return sbParseTime(x.UpdatedAt).After(sbParseTime(y.UpdatedAt))
}

// hiddenFromThreadList mirrors origin src/lib/threadListVisibility.ts: the
// threads GET /api/threads leaves out of the sidebar (cron/routine runs,
// legacy '⏰ Cron:' titles, team channels, room lanes, prompt-app threads,
// herdr follow-ups; not a run the person wrote in, metadata.cronFollowUp). A
// thread_updated broadcast for one must not bring it into the list.
func hiddenFromThreadList(t api.Thread) bool {
	if t.PromptAppID != nil {
		return true
	}
	run := strings.HasPrefix(t.Title, "⏰ Cron:")
	if len(t.Metadata) == 0 {
		return run
	}
	m := sbThreadMeta(&t)
	run = (run || m.isCronTruthy) && !m.CronFollowUp
	if run || m.hasTeamChannel || m.hasBotLane || m.hasAgentSide {
		return true
	}
	// A herdr follow-up posts its result back to the main conversation, so
	// it stays out of the list (X: @khoilv); older ones are told by title.
	return m.personalRunFollowUp || m.personalRunDispatch && (t.Title == "herdr" || strings.HasPrefix(t.Title, "herdr · "))
}

// neverListed is the threads that must not be in a.threads at all, which
// the sidebar, Recent Threads, Background, Unread and Restore all read: a
// team channel, the hidden thread a bot room's member thinks in
// (metadata.botLane, "Room lane · …"; postmortem 450), and a side chat about
// a coding agent's session (metadata.sideChat, ux34_side_agent.go).
func neverListed(t api.Thread) bool {
	if len(t.Metadata) == 0 {
		return false
	}
	m := sbThreadMeta(&t)
	return m.hasTeamChannel || m.hasBotLane || m.hasAgentSide
}

func isTeamChannel(t api.Thread) bool {
	if len(t.Metadata) == 0 {
		return false
	}
	return sbThreadMeta(&t).hasTeamChannel
}

func (a *App) removeThread(id string) {
	a.goneThreads[id] = true
	for i := range a.threads {
		if a.threads[i].ID == id {
			a.threads = append(a.threads[:i], a.threads[i+1:]...)
			break
		}
	}
	ts := a.states[id]
	delete(a.states, id)
	a.pruneThreadCaches(id, ts)
	delete(a.generating, id)
	a.ux34OnRemoveThread(id)
	if a.current == id {
		a.current = ""
	}
	if id != "" && a.sb.pers.id == id {
		// Her main conversation went: her card stays, as the way to start
		// another (sidebar_personal.go), and the server is asked again
		// (Discord: humorce).
		a.sb.pers.id, a.sb.pers.none, a.sb.pers.stale = "", true, true
		a.sbTouch()
	}
}

func (a *App) threadByID(id string) *api.Thread {
	for i := range a.threads {
		if a.threads[i].ID == id {
			return &a.threads[i]
		}
	}
	return nil
}

// ianaZone is the local IANA time zone (sentAtTimeZone).
func ianaZone() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return tz
	}
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.Index(p, "zoneinfo/"); i >= 0 {
			return p[i+len("zoneinfo/"):]
		}
	}
	if n := time.Local.String(); n != "Local" {
		return n
	}
	return filepath.Base("UTC")
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprint(err)
}
