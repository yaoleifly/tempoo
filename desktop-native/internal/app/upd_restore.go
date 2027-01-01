package app

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// Post-update route/view restore (Discord: Alex): right before an
// automatic or manual update relaunch, snapshot the user's active view
// (Alma chat thread, Team channel, Date, Herdr pane + workspace +
// chat/terminal mode, Remote Desktop screen, Boards/Legion, remote host,
// Lead panel, Artifacts dock, sidebar state) synchronously to local
// storage. On the next launch, consume the marker once (expiring stale
// markers after updRestoreMaxAge), wait asynchronously until threads or
// the target Herdr host snapshot have loaded, cancel immediately if the
// user navigates manually or launched via an explicit deep link/CLI
// target, and fall back cleanly if the saved target no longer exists.

const (
	updRestoreKey    = "alma-update-restore-route"
	updRestoreMaxAge = 10 * time.Minute
)

// Seams for unit tests.
var (
	updRestoreNow         = time.Now
	updRestoreWaitTimeout = 30 * time.Second
	updRestoreAuto        = func() bool { return !testing.Testing() }
	updManualRelaunch     = pkgRelaunch
)

// updRestoreSnapshot is the one-shot state written just before an update
// relaunch and consumed on the next launch.
type updRestoreSnapshot struct {
	SavedAt int64  `json:"savedAt"`
	Route   string `json:"route"`
	Side    string `json:"side,omitempty"`   // "alma", "herdr", or "screen"
	HostID  string `json:"hostId,omitempty"` // "local" or remembered remote host id

	// Alma Chat / Team specifics.
	ThreadID     string `json:"threadId,omitempty"`
	SidebarMode  string `json:"sidebarMode,omitempty"`
	ProjectScope string `json:"projectScope,omitempty"`
	SidebarSpace string `json:"sidebarSpace,omitempty"`
	TeamChannel  string `json:"teamChannel,omitempty"`

	// Herdr / Agents specifics.
	HerdrHostID    string `json:"herdrHostId,omitempty"`
	HerdrWorkspace string `json:"herdrWorkspace,omitempty"`
	HerdrPaneID    string `json:"herdrPaneId,omitempty"`
	HerdrPaneMode  string `json:"herdrPaneMode,omitempty"` // "chat" or "screen"
	MergeStay      bool   `json:"mergeStay,omitempty"`

	// Boards / Legion specifics.
	BoardID string `json:"boardId,omitempty"`
	SquadID string `json:"squadId,omitempty"`

	// Panels & chrome.
	LeadPanelRef string `json:"leadPanelRef,omitempty"`
	DockOpen     bool   `json:"dockOpen,omitempty"`
	DockTab      string `json:"dockTab,omitempty"`
	SidebarShown *bool  `json:"sidebarShown,omitempty"`

	// OS desktop workspace / virtual desktop (upd_workspace*.go).
	OSWorkspace *updOSWorkspace `json:"osWorkspace,omitempty"`
}

// updRestoreState tracks pending post-update restoration on the root App.
type updRestoreState struct {
	mu            sync.Mutex // guards armed, hasSession, sessionHost, sessionAgents, explicitRoute, silentLaunch, launchDone, routeDone, startedAt, osWS, osWSStarted, osWSCancel
	armed         bool
	hasSession    bool
	sessionHost   string
	sessionAgents bool
	explicitRoute bool
	silentLaunch  bool
	launchDone    bool
	routeDone     bool

	osWS        *updOSWorkspace
	osWSStarted bool
	osWSCancel  context.CancelFunc

	pending          *updRestoreSnapshot
	startedAt        time.Time
	applying         bool
	appliedChrome    bool
	teamChannelCheck string
	timer            *time.Timer
}

func (st *updRestoreState) maybeClearSilentLocked() {
	if st.silentLaunch && st.launchDone && st.routeDone && st.osWS == nil && st.osWSCancel == nil {
		st.silentLaunch = false
	}
}

// updCaptureRestore reads the active view/route from the root App (and
// front remote chat when viewing another computer's Alma).
func (a *App) updCaptureRestore() updRestoreSnapshot {
	r := a.rcRoot()
	snap := updRestoreSnapshot{
		SavedAt: updRestoreNow().UnixMilli(),
	}
	if r.hdsOn() {
		route := r.cvRoute()
		snap.Route = route
		host, pane, screen := hdsRouteOf(route)
		if archHost, _, isArch := herdr.ArchivePreviewRoute(route); isArch && archHost != "" {
			host = archHost
		}
		if host == "" && r.hds.reg != nil {
			host = r.hds.reg.State().Selected
		}
		if host == "" {
			host = herdr.LocalHostID
		}
		snap.HostID = host
		snap.HerdrHostID = host
		snap.HerdrPaneID = pane
		snap.MergeStay = r.hdsMergeHeld()
		if screen {
			snap.Side = "screen"
		} else {
			snap.Side = "herdr"
		}
		snap.HerdrWorkspace = r.hdsProject(host)
		if pane != "" {
			key := host + ":" + pane
			if ps := r.hdcSt().panes[key]; ps != nil {
				if ps.mode == "chat" || ps.mode == "screen" {
					snap.HerdrPaneMode = ps.mode
				} else if ps.shown == "chat" || ps.shown == "screen" {
					snap.HerdrPaneMode = ps.shown
				}
			}
		}
		if route == bdRoute {
			if st := r.bdSt(); st != nil {
				snap.BoardID = st.boardID
			}
		}
		if route == lgRoute {
			if st := r.lg(); st != nil {
				snap.SquadID = st.squadID
			}
		}
		if h := r.leadHub(); h.panelRef != "" {
			snap.LeadPanelRef = h.panelRef
		}
		if s := r.artS(); s != nil && s.open {
			snap.DockOpen = true
			snap.DockTab = s.tab
		}
		shown := r.sidebarShown
		snap.SidebarShown = &shown
		return snap
	}

	front := r.rcFront()
	route := front.cvRoute()
	snap.Route = route
	snap.Side = "alma"
	snap.HostID = front.rcHostID()
	if front.current != "" {
		snap.ThreadID = front.current
	}
	snap.SidebarMode = front.sidebarMode
	snap.ProjectScope, snap.SidebarSpace = front.nwScopeGet()
	if route == "/team" {
		if ts := front.cvTeam(); ts != nil {
			if ts.selected != "" {
				snap.TeamChannel = ts.selected
			} else {
				snap.TeamChannel = ts.shown
			}
		}
	}
	if route == bdRoute {
		if st := front.bdSt(); st != nil {
			snap.BoardID = st.boardID
		}
	}
	if route == lgRoute {
		if st := front.lg(); st != nil {
			snap.SquadID = st.squadID
		}
	}
	if h := front.leadHub(); h.panelRef != "" {
		snap.LeadPanelRef = h.panelRef
	}
	if s := front.artS(); s != nil && s.open {
		snap.DockOpen = true
		snap.DockTab = s.tab
	}
	shown := front.sidebarShown
	snap.SidebarShown = &shown
	return snap
}

func (a *App) updMainWindowHandle() uintptr {
	r := a.rcRoot()
	if r.win == nil || r.win.IsDestroyed() {
		return 0
	}
	return r.win.NativeHandle()
}

// updSaveRestore synchronously persists the current view/route (and, where
// supported, the OS workspace/virtual desktop) right before an update relaunch
// so the next launch lands back where the user was.
func (a *App) updSaveRestore() {
	r := a.rcRoot()
	snap := r.updCaptureRestore()
	if ws := updCaptureOSWorkspace(r.updMainWindowHandle()); ws != nil {
		snap.OSWorkspace = ws
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return
	}
	cvLocalSet(updRestoreKey, string(b))
	LocalFlush() // the app is about to quit
}

// updRestartUser is "Restart now" from the Software Update dialog or
// Settings → About: save the current view right before quitting, and
// relaunch.
func (a *App) updRestartUser() {
	r := a.rcRoot()
	r.updRestartNow(func() { // upd_latest.go: into the staged one, at once
		r.updSaveRestore()
		lcNoteQuit("update-install:user-button", nil)
		updManualRelaunch()
	})
}

func updParseRestore(raw string) (*updRestoreSnapshot, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var snap updRestoreSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, false
	}
	if snap.SavedAt <= 0 {
		return nil, false
	}
	age := updRestoreNow().Sub(time.UnixMilli(snap.SavedAt))
	if age < -time.Minute || age > updRestoreMaxAge {
		return nil, false
	}
	return &snap, true
}

// updPeekRestore inspects any stored post-update restore snapshot without
// consuming it. Thread-safe.
func updPeekRestore() (*updRestoreSnapshot, bool) {
	raw, ok := cvLocalGet(updRestoreKey)
	if !ok {
		return nil, false
	}
	return updParseRestore(raw)
}

// updTakeRestore reads and immediately clears (consume-once) any stored
// post-update restore snapshot. Expired or invalid markers are discarded.
func updTakeRestore() (*updRestoreSnapshot, bool) {
	raw, ok := cvLocalGet(updRestoreKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	cvLocalDel(updRestoreKey)
	LocalFlush() // once, even when what it opens brings the app down
	return updParseRestore(raw)
}

// updRestoreLaunchSession reports (safe from any goroutine, including
// gd1OpenLaunchTarget) whether this launch is restoring a pre-update view,
// along with its target host and whether it targets an /agents route.
func (a *App) updRestoreLaunchSession() (active bool, hostID string, agents bool) {
	r := a.rcRoot()
	st := &r.updRestore
	st.mu.Lock()
	armed, has, host, ag, explicit := st.armed, st.hasSession, st.sessionHost, st.sessionAgents, st.explicitRoute
	st.mu.Unlock()
	if explicit {
		return false, "", false
	}
	if has {
		return true, host, ag
	}
	if armed || !updRestoreAuto() {
		return false, "", false
	}
	snap, ok := updPeekRestore()
	if !ok {
		return false, "", false
	}
	wd, _ := openPathWorkDir()
	if r.openPathHasPending() || updRestoreHasExplicitLaunchArg(menusArgs(), wd) {
		return false, "", false
	}
	return true, snap.HostID, herdr.IsAgentsPath(snap.Route)
}

// updRestoreHasExplicitLaunchArg reports whether CLI args request a
// specific deep link, path, or route target that should take precedence
// over restoring the pre-update view.
func updRestoreHasExplicitLaunchArg(args []string, wd string) bool {
	if menusDeepLink(args) != "" {
		return true
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--open" || strings.HasPrefix(arg, "--open=") || arg == "--route" || strings.HasPrefix(arg, "--route=") {
			return true
		}
	}
	return len(openPathsFromArgs(args, wd)) > 0
}

// UpdRestoreSilentLaunch reports whether this launch has a valid,
// non-preempted post-update OS workspace restore waiting, so main.go should
// map the window with ShowInactive() instead of stealing focus on the user's
// current workspace.
func (a *App) UpdRestoreSilentLaunch() bool {
	if a.rc.parent != nil || a.nwExtra() {
		return false
	}
	if !updRestoreAuto() || !updOSWorkspaceAuto() {
		return false
	}
	st := &a.updRestore
	st.mu.Lock()
	armed, explicit, silent := st.armed, st.explicitRoute, st.silentLaunch
	st.mu.Unlock()
	if explicit {
		return false
	}
	if armed {
		return silent
	}
	snap, ok := updPeekRestore()
	if !ok || !snap.OSWorkspace.Supported() {
		return false
	}
	wd, _ := openPathWorkDir()
	if a.openPathHasPending() || updRestoreHasExplicitLaunchArg(menusArgs(), wd) {
		return false
	}
	return true
}

func (a *App) updRestoreIsSilentLaunch() bool {
	r := a.rcRoot()
	st := &r.updRestore
	st.mu.Lock()
	silent, explicit := st.silentLaunch, st.explicitRoute
	st.mu.Unlock()
	return silent && !explicit
}

func (a *App) updRestoreClearSilentLaunch() {
	if a.rc.parent != nil || a.nwExtra() {
		return
	}
	st := &a.updRestore
	st.mu.Lock()
	st.silentLaunch = false
	st.mu.Unlock()
}

// updRestoreNoteLaunchDone records that the initial gd1OpenLaunchTarget pass
// has queued its window-show action, allowing silentLaunch to clear once route
// and OS workspace restoration have also finished.
func (a *App) updRestoreNoteLaunchDone() {
	r := a.rcRoot()
	st := &r.updRestore
	st.mu.Lock()
	st.launchDone = true
	st.maybeClearSilentLocked()
	st.mu.Unlock()
}

// updRestoreMarkExplicit records that an explicit deep link or Open-With
// path request arrived, cancelling any pending post-update restore.
func (a *App) updRestoreMarkExplicit() {
	r := a.rcRoot()
	st := &r.updRestore
	st.mu.Lock()
	st.explicitRoute = true
	st.hasSession = false
	st.silentLaunch = false
	cancel := st.osWSCancel
	hadOSWS := st.osWS != nil || cancel != nil
	st.osWS = nil
	st.osWSCancel = nil
	st.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if hadOSWS {
		log.Printf("updater: os workspace restore cancelled (explicit-route)")
	}
	if r.updRestore.pending != nil {
		r.updRestoreCancel("explicit-route")
	}
}

// updRestoreUserNav cancels a pending async in-app route restore when
// navigation happens before route restore completes. It intentionally leaves
// OS workspace restoration alone because programmatic startup navigations
// (e.g. rcCommit / hdsSync) also flow through navigate(); explicit user
// activation cancels OS workspace restoration via updRestoreMarkExplicit /
// menusShowWindow instead.
func (a *App) updRestoreUserNav() {
	r := a.rcRoot()
	if r.updRestore.applying || r.updRestore.pending == nil {
		return
	}
	r.updRestoreCancel("user-nav")
}

func (a *App) updRestoreCancel(reason string) {
	r := a.rcRoot()
	st := &r.updRestore
	st.mu.Lock()
	st.hasSession = false
	st.routeDone = true
	st.maybeClearSilentLocked()
	st.mu.Unlock()
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	if st.pending != nil {
		log.Printf("updater: post-update restore cancelled (%s)", reason)
		st.pending = nil
	}
}

func (a *App) updRestoreCancelOSWorkspace(reason string) {
	r := a.rcRoot()
	st := &r.updRestore
	st.mu.Lock()
	cancel := st.osWSCancel
	had := st.osWS != nil || cancel != nil
	st.osWS = nil
	st.osWSCancel = nil
	st.silentLaunch = false
	st.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if had {
		log.Printf("updater: os workspace restore cancelled (%s)", reason)
	}
}

// updRestoreClose releases timers and cancels any in-flight OS workspace
// restore when the root App shuts down.
func (a *App) updRestoreClose() {
	if a.rc.parent != nil || a.nwExtra() {
		return
	}
	st := &a.updRestore
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	st.mu.Lock()
	cancel := st.osWSCancel
	st.osWS = nil
	st.osWSCancel = nil
	st.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// updRestoreOnWindowShow starts any armed OS workspace restore once the main
// window transitions to visible.
func (a *App) updRestoreOnWindowShow() {
	r := a.rcRoot()
	if r != a || a.nwExtra() {
		return
	}
	a.updRestoreTryStartOSWorkspace()
}

// updRestoreTryStartOSWorkspace starts the async OS workspace restore once the
// main window is visible (or immediately in headless tests with a.win == nil).
// Must be called on the UI thread so NativeHandle / IsVisible never deadlock.
func (a *App) updRestoreTryStartOSWorkspace() {
	r := a.rcRoot()
	if r != a || a.nwExtra() || !updOSWorkspaceAuto() {
		return
	}
	st := &a.updRestore
	st.mu.Lock()
	if st.explicitRoute || st.osWS == nil || st.osWSStarted {
		st.mu.Unlock()
		return
	}
	if !st.startedAt.IsZero() && updRestoreNow().Sub(st.startedAt) > updRestoreMaxAge {
		st.osWS = nil
		st.silentLaunch = false
		st.mu.Unlock()
		return
	}
	target := *st.osWS
	st.mu.Unlock()

	if !target.Supported() {
		return
	}

	var winHandle uintptr
	if a.win != nil {
		if a.win.IsDestroyed() || !a.win.IsVisible() {
			return
		}
		winHandle = a.win.NativeHandle()
	}

	timeout := updOSWorkspaceRestoreTimeout
	restoreFn := updRestoreOSWorkspaceFn
	if restoreFn == nil {
		return
	}

	st.mu.Lock()
	if st.explicitRoute || st.osWS == nil || st.osWSStarted {
		st.mu.Unlock()
		return
	}
	st.osWSStarted = true
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(baseCtx)
	st.osWSCancel = cancel
	st.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			st.mu.Lock()
			st.osWSCancel = nil
			st.osWS = nil
			st.maybeClearSilentLocked()
			st.mu.Unlock()
		}()
		updRestoreOSWorkspaceWith(ctx, &target, winHandle, timeout, restoreFn)
	}()
}

func (a *App) updRestoreFinish(reason string) {
	r := a.rcRoot()
	st := &r.updRestore
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	st.mu.Lock()
	st.routeDone = true
	st.maybeClearSilentLocked()
	st.mu.Unlock()
	if st.pending != nil {
		log.Printf("updater: post-update restore done (%s)", reason)
		st.pending = nil
	}
}

// updRestorePendingHerdr reports whether a post-update restore is waiting
// to open a specific Herdr pane, so hdsPage avoids auto-opening a different
// top pane while the snapshot loads.
func (a *App) updRestorePendingHerdr() bool {
	r := a.rcRoot()
	p := r.updRestore.pending
	return p != nil && herdr.IsAgentsPath(p.Route) && p.HerdrPaneID != ""
}

// updRestoreArm consumes the one-shot restore marker (if any) once on the
// root App and arms async restoration.
func (a *App) updRestoreArm() {
	if a.rc.parent != nil || a.nwExtra() {
		return
	}
	st := &a.updRestore
	st.mu.Lock()
	if st.armed {
		st.mu.Unlock()
		return
	}
	st.armed = true
	if !updRestoreAuto() {
		st.mu.Unlock()
		return
	}
	snap, ok := updTakeRestore()
	if !ok {
		st.mu.Unlock()
		return
	}
	wd, _ := openPathWorkDir()
	if st.explicitRoute || a.openPathHasPending() || updRestoreHasExplicitLaunchArg(menusArgs(), wd) {
		st.mu.Unlock()
		log.Printf("updater: skipping post-update restore (explicit launch target)")
		return
	}
	hasOSWS := updOSWorkspaceAuto() && snap.OSWorkspace.Supported()
	st.hasSession = true
	st.sessionHost = snap.HostID
	st.sessionAgents = herdr.IsAgentsPath(snap.Route)
	st.startedAt = updRestoreNow()
	st.routeDone = false
	st.launchDone = false
	if hasOSWS {
		cp := *snap.OSWorkspace
		st.osWS = &cp
		st.silentLaunch = true
	}
	st.mu.Unlock()

	st.pending = snap
	if updRestoreWaitTimeout > 0 {
		st.timer = time.AfterFunc(updRestoreWaitTimeout, func() {
			a.update(func() { a.updRestoreStep() })
		})
	}
	a.updRestoreStep()
	if hasOSWS {
		a.updRestoreTryStartOSWorkspace()
	}
}

// updRestoreFrame runs on each main-window frame on the root App.
func (a *App) updRestoreFrame() {
	if a.rc.parent != nil || a.nwExtra() {
		return
	}
	a.updRestore.mu.Lock()
	armed := a.updRestore.armed
	a.updRestore.mu.Unlock()
	if !armed {
		a.updRestoreArm()
		return
	}
	if a.updRestore.pending != nil {
		a.updRestoreStep()
	}
}

// updRestoreWithApply runs fn while marking navigation mutations as
// originating from post-update restore (so they don't self-cancel).
func (a *App) updRestoreWithApply(fn func()) {
	r := a.rcRoot()
	prev := r.updRestore.applying
	r.updRestore.applying = true
	defer func() { r.updRestore.applying = prev }()
	fn()
}

// updRestoreStep advances a pending post-update restore once the required
// backend / Herdr data has arrived. Safe to call repeatedly on the UI thread.
func (a *App) updRestoreStep() {
	r := a.rcRoot()
	if r != a {
		r.updRestoreStep()
		return
	}
	if a.nwExtra() {
		return
	}
	st := &a.updRestore
	snap := st.pending
	if snap == nil {
		return
	}
	if updRestoreWaitTimeout > 0 && !st.startedAt.IsZero() && updRestoreNow().Sub(st.startedAt) >= updRestoreWaitTimeout {
		a.updRestoreFinish("timeout")
		return
	}
	st.mu.Lock()
	explicit := st.explicitRoute
	st.mu.Unlock()
	if explicit || a.openPathHasPending() || a.draft[""] != "" || (a.rcFront() != a && a.rcFront().draft[""] != "") {
		a.updRestoreCancelOSWorkspace("preempted")
		a.updRestoreCancel("preempted")
		return
	}
	if !st.appliedChrome {
		st.appliedChrome = true
		if snap.SidebarShown != nil {
			a.sidebarShown = *snap.SidebarShown
		}
		if snap.SidebarMode != "" && a.sidebarMode == "" {
			a.sidebarMode = snap.SidebarMode
		}
	}

	if herdr.IsAgentsPath(snap.Route) {
		a.updRestoreAgents(snap)
		return
	}
	a.updRestoreAlma(snap)
}

func (a *App) updRestoreAgents(snap *updRestoreSnapshot) {
	a.rcLoad()
	route := snap.Route

	// Boards & Legion work both with Herdr enabled and with Herdr disabled.
	if route == bdRoute || route == lgRoute {
		hostID := snap.HostID
		if snap.Side == "alma" && hostID != "" && hostID != herdr.LocalHostID {
			target, ready, ok := a.updRestoreSelectRemoteAlma(hostID)
			if !ok {
				a.updRestoreFinish("remote-host-missing")
				return
			}
			if !ready {
				return
			}
			a.updRestoreWithApply(func() {
				target.sidebarShown = a.sidebarShown
				if route == bdRoute && snap.BoardID != "" {
					target.bdSt().boardID = snap.BoardID
				}
				if route == lgRoute && snap.SquadID != "" {
					target.lg().squadID = snap.SquadID
				}
				target.cvEnter(route)
			})
			a.updRestoreFinish("agents-page")
			return
		}
		if hostID != "" && hostID != herdr.LocalHostID {
			if a.hds.reg == nil {
				return
			}
			hosts := a.hds.reg.State()
			if !hosts.Ready {
				return
			}
			if updRestoreHostExists(hosts, hostID) {
				a.updRestoreWithApply(func() {
					a.hds.reg.Select(hostID)
					a.rcFollow(hostID)
				})
			}
		} else if a.client == nil && (a.hds.reg == nil || !a.hds.reg.State().Ready) {
			return
		} else if snap.Side == "alma" && a.rc.sel != "" {
			a.updRestoreWithApply(func() { a.rcSelect("") })
		}
		a.updRestoreWithApply(func() {
			if route == bdRoute && snap.BoardID != "" {
				a.bdSt().boardID = snap.BoardID
			}
			if route == lgRoute && snap.SquadID != "" {
				a.lg().squadID = snap.SquadID
			}
			a.hdsReplace(route)
		})
		a.updRestoreFinish("agents-page")
		return
	}

	// Remote Desktop screen route.
	if host, _, screen := hdsRouteOf(route); screen {
		if a.hds.reg == nil {
			return
		}
		hosts := a.hds.reg.State()
		if !hosts.Ready {
			return
		}
		if host == "" {
			host = snap.HerdrHostID
		}
		if host == "" {
			host = herdr.LocalHostID
		}
		if !updRestoreHostExists(hosts, host) {
			a.updRestoreFinish("screen-host-missing")
			return
		}
		a.updRestoreWithApply(func() {
			a.hds.reg.Select(host)
			a.hdsReplace(herdr.ScreenRoute(host))
		})
		a.updRestoreFinish("screen")
		return
	}

	// Archived Herdr chat preview route.
	if archHost, archID, isArch := herdr.ArchivePreviewRoute(route); isArch && archID != "" {
		if a.settingsTree != nil && !a.hdsHerdrOn() {
			a.updRestoreFinish("herdr-disabled")
			return
		}
		if snap.MergeStay && a.settingsTree == nil && !a.gd1IsClientOnly() && a.backendErr == "" && a.settingsLoadErr == "" {
			return
		}
		if a.hds.reg == nil {
			return
		}
		hosts := a.hds.reg.State()
		if !hosts.Ready {
			return
		}
		if !updRestoreHostExists(hosts, archHost) {
			a.updRestoreFallbackHerdr(herdr.LocalHostID, "")
			return
		}
		a.updRestoreWithApply(func() {
			if snap.HerdrWorkspace != "" {
				a.hdsSetProject(archHost, snap.HerdrWorkspace)
			}
			a.hds.reg.Select(archHost)
			a.rcFollow(archHost)
			if snap.MergeStay && a.hdsMergeOn() {
				a.hds.mergeStay = true
			}
			a.hdsReplace(route)
		})
		a.updRestoreFinish("herdr-archive")
		return
	}

	// Herdr root (/agents) or specific pane (/agents/<host>/<pane>).
	if a.settingsTree != nil && !a.hdsHerdrOn() {
		a.updRestoreFinish("herdr-disabled")
		return
	}
	if snap.MergeStay && a.settingsTree == nil && !a.gd1IsClientOnly() && a.backendErr == "" && a.settingsLoadErr == "" {
		return // wait for settings so hdsMergeOn() is known before entering merged pane
	}
	if a.hds.reg == nil {
		return
	}
	hosts := a.hds.reg.State()
	if !hosts.Ready {
		return
	}
	hostID, paneID, _ := hdsRouteOf(route)
	if hostID == "" {
		hostID = snap.HerdrHostID
	}
	if hostID == "" {
		hostID = herdr.LocalHostID
	}
	if paneID == "" {
		paneID = snap.HerdrPaneID
	}
	if !updRestoreHostExists(hosts, hostID) {
		a.updRestoreFallbackHerdr(herdr.LocalHostID, "")
		return
	}

	if paneID == "" {
		a.updRestoreWithApply(func() {
			if snap.HerdrWorkspace != "" {
				a.hdsSetProject(hostID, snap.HerdrWorkspace)
			} else if a.hdsProject(hostID) != "" {
				a.hdsSetProject(hostID, "")
			}
			a.hds.reg.Select(hostID)
			a.rcFollow(hostID)
			a.hdsReplace("/agents")
		})
		a.updRestoreFinish("herdr-root")
		return
	}

	// Watch the target host's store so we wake up as soon as its snapshot lands.
	store, _ := a.hdsWatch(hostID)
	storeSt := store.State()
	pane := storeSt.Snapshot.FindPane(paneID)
	if pane == nil {
		if storeSt.Available == herdr.AvailNo {
			a.updRestoreFallbackHerdr(hostID, "")
			return
		}
		if !storeSt.Live {
			return // wait for Herdr snapshot on hostID
		}
		if storeSt.Connected && !storeSt.HerdrOnline {
			// Herdr is offline on hostID: fall back cleanly to /agents on hostID.
			a.updRestoreFallbackHerdr(hostID, "")
			return
		}
		// Snapshot is live and the pane is gone (closed/removed during update):
		// land cleanly on Herdr (preserving host & workspace if still valid)
		// instead of showing "Pane closed".
		ws := ""
		if snap.HerdrWorkspace != "" && storeSt.Snapshot.SpaceOf(snap.HerdrWorkspace) != nil {
			ws = snap.HerdrWorkspace
		}
		a.updRestoreFallbackHerdr(hostID, ws)
		return
	}

	a.updRestoreWithApply(func() {
		if snap.HerdrWorkspace == "" {
			if a.hdsProject(hostID) != "" {
				a.hdsSetProject(hostID, "")
			}
		} else if storeSt.Snapshot.SpaceOf(snap.HerdrWorkspace) != nil {
			a.hdsSetProject(hostID, snap.HerdrWorkspace)
		} else if pane.WorkspaceID != "" && storeSt.Snapshot.SpaceOf(pane.WorkspaceID) != nil {
			a.hdsSetProject(hostID, pane.WorkspaceID)
		} else if a.hdsProject(hostID) != "" {
			a.hdsSetProject(hostID, "")
		}
		if snap.HerdrPaneMode == "chat" || snap.HerdrPaneMode == "screen" {
			hs := a.hdcSt()
			hs.restoreModeKey = hostID + ":" + paneID
			hs.restoreMode = snap.HerdrPaneMode
		}
		a.hds.reg.Select(hostID)
		a.rcFollow(hostID)
		if snap.MergeStay && a.hdsMergeOn() {
			a.hds.mergeStay = true
		}
		a.hdsReplace(herdr.PaneRoute(hostID, paneID))
		if snap.LeadPanelRef != "" {
			a.leadHub().panelBack = snap.LeadPanelRef
		}
		if snap.DockOpen && pane.Cwd != "" {
			s := a.artS()
			s.keepTab = true
			a.artOpen(snap.DockTab)
		}
	})
	a.updRestoreFinish("herdr-pane")
}

func (a *App) updRestoreFallbackHerdr(hostID, workspaceID string) {
	a.updRestoreWithApply(func() {
		if a.hds.reg != nil {
			if workspaceID != "" {
				a.hdsSetProject(hostID, workspaceID)
			}
			a.hds.reg.Select(hostID)
			a.rcFollow(hostID)
		}
		a.hdsReplace("/agents")
	})
	a.updRestoreFinish("herdr-fallback")
}

func updRestoreHostExists(hosts herdr.HostsState, id string) bool {
	for i := range hosts.Hosts {
		if hosts.Hosts[i].ID == id {
			return true
		}
	}
	return false
}

// updRestoreSelectRemoteAlma initiates and waits for a remote computer's
// Alma chat App. Returns (child, ready, hostExists).
func (a *App) updRestoreSelectRemoteAlma(hostID string) (*App, bool, bool) {
	if a.hds.reg == nil {
		return nil, false, true
	}
	hosts := a.hds.reg.State()
	if !hosts.Ready {
		return nil, false, true
	}
	if a.rcHost(hostID) == nil {
		return nil, false, false
	}
	k := a.rcKid(hostID)
	if k == nil {
		return nil, false, true
	}
	if a.rc.sel != hostID && a.rc.pending != hostID {
		a.updRestoreWithApply(func() { a.rcSelect(hostID) })
	}
	if !k.rcReady() {
		return k, false, true
	}
	if a.rc.sel != hostID {
		a.updRestoreWithApply(func() {
			a.rc.pending = ""
			a.rcCommit(hostID)
		})
	}
	return k, true, true
}

func (a *App) updRestoreAlma(snap *updRestoreSnapshot) {
	a.rcLoad()
	if a.settingsTree != nil && !a.hdsAlmaOn() {
		a.updRestoreFinish("alma-disabled")
		return
	}

	target := a
	if snap.HostID != "" && snap.HostID != herdr.LocalHostID {
		k, ready, ok := a.updRestoreSelectRemoteAlma(snap.HostID)
		if !ok {
			a.updRestoreFinish("remote-host-missing")
			return
		}
		if !ready {
			return // wait for remote chat to connect & fetch threads
		}
		target = k
	} else {
		if a.gd1IsClientOnly() {
			a.updRestoreFinish("client-only-local-skip")
			return
		}
		if a.rc.sel != "" {
			a.updRestoreWithApply(func() { a.rcSelect("") })
		}
	}

	// Ensure we aren't stuck on Herdr side if we're restoring an Alma route.
	if a.hdsOn() {
		a.updRestoreWithApply(func() { a.hdsReplace("") })
	}

	route := snap.Route
	switch {
	case route == "/team":
		if !target.connected {
			return
		}
		a.updRestoreWithApply(func() {
			if target != a {
				target.sidebarShown = a.sidebarShown
			}
			target.cvEnter("/team")
			if snap.TeamChannel != "" {
				target.cvTeam().selected = snap.TeamChannel
				target.updRestore.teamChannelCheck = snap.TeamChannel
			}
		})
		a.updRestoreFinish("team")
		return

	case strings.HasPrefix(route, "/date/"):
		if !target.threadsReady {
			return
		}
		a.updRestoreWithApply(func() {
			if target != a {
				target.sidebarShown = a.sidebarShown
			}
			target.cvEnter(route)
		})
		a.updRestoreFinish("date")
		return
	}

	threadID := snap.ThreadID
	if threadID == "" && route != "" && !strings.HasPrefix(route, "/") {
		threadID = route
	}
	if threadID == "" {
		a.updRestoreWithApply(func() {
			if target != a {
				target.sidebarShown = a.sidebarShown
			}
			if snap.ProjectScope != "" || snap.SidebarSpace != "" {
				target.nwScopeSet(snap.ProjectScope, snap.SidebarSpace)
			}
		})
		a.updRestoreFinish("home")
		return
	}

	// Wait until the thread list has loaded before deciding whether threadID exists.
	if !target.threadsReady {
		return
	}
	th := target.threadByID(threadID)
	if th == nil || target.goneThreads[threadID] {
		// Thread was deleted or trashed during restart: fall back cleanly to Home.
		a.updRestoreFinish("thread-missing")
		return
	}

	a.updRestoreWithApply(func() {
		if target != a {
			target.sidebarShown = a.sidebarShown
		}
		if snap.ProjectScope != "" || snap.SidebarSpace != "" {
			target.nwScopeSet(snap.ProjectScope, snap.SidebarSpace)
		}
		target.cvEnter(threadID)
		if th.WorkspaceID != nil && *th.WorkspaceID != "" {
			if rootWS := target.ux39Root(*th.WorkspaceID); target.sb.projCollapsed[rootWS] {
				target.sbProjToggle(rootWS)
			}
		}
		target.sbFocusThread(threadID)
		if snap.LeadPanelRef != "" {
			target.leadHub().panelBack = snap.LeadPanelRef
		}
		if snap.DockOpen {
			s := target.artS()
			s.lastCurrent = threadID
			s.keepTab = true
			target.artOpen(snap.DockTab)
		}
	})
	a.updRestoreFinish("alma-thread")
}

// updRestoreTeamChannelVerify drops a restored Team channel selection if
// that channel no longer exists once the channel list loads.
func (a *App) updRestoreTeamChannelVerify(st *cvTeamState) {
	want := a.updRestore.teamChannelCheck
	if want == "" {
		return
	}
	a.updRestore.teamChannelCheck = ""
	if st.selected != want {
		return
	}
	for i := range st.channels {
		if st.channels[i].ThreadID == want {
			return
		}
	}
	st.selected = ""
}
