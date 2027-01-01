package app

// The herdr side's state: the computers (herdr.Registry), the stores the
// window follows, the desktop alerts and the Dock badge, and which side
// of the window was last shown (hooks.ts, desktop-alerts.ts, App.tsx).

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// hdsPrefs keeps the renderer's localStorage keys (alma.herdr.*) in the
// native prefs file.
type hdsPrefs struct{}

func (hdsPrefs) Get(key string, out any) bool { return artPrefGet(key, out) }
func (hdsPrefs) Set(key string, v any)        { artPrefSet(key, v) }

// hdsPending is the rename or close the sidebar asks about.
type hdsPending struct {
	kind     string // renameTab, renameWorkspace, closeTab, closeWorkspace, closeWorktree, mergePR, deleteChat, newGroup, renameGroup, renameSmartCat, moveAllCore, moveAllTui
	tab      herdr.Tab
	ws       herdr.Workspace
	pr       hdsPR // mergePR: the PR, and the pane whose folder is on it
	pane     herdr.Pane
	group    herdr.ThreadGroup
	smartCat     herdr.SmartCategory
	archivePanes []string // archiveAllDone: pane IDs to archive at once
	host         string   // the computer it is on; empty: the selected one
}

// hdsCtxMenu is a row's or a chip's context menu.
type hdsCtxMenu struct {
	tab       *herdr.Tab
	ws        *herdr.Workspace
	group     *herdr.ThreadGroup
	smartCat  *herdr.SmartCategory
	groupTabs []string
	groupWS   *herdr.Workspace
	host      string // the row's computer; empty: the selected one (All computers shows every one's rows)
	x, y      float32
	muted     bool // tab/workspace muted now
	canMu     bool // the host's Alma can mute it
	pinned    bool // tab or workspace pinned now
	// Mark as Unread / Read (ux36): pane is the tab's agent, finished and
	// not the one open; unread whether it is news now.
	pane   string
	unread bool
	// The PR the tab's folder is on (hds_prs.go), nil when none.
	pr     *hdsPR
	prPane *herdr.Pane
	// archive is the tab's pane when its chat can be archived (hds_archive.go).
	archive string
	// del is the row's pane, which Delete… deletes (hds_delete.go).
	del *herdr.Pane
	// split is the tab's pane when it can open beside the chat on screen
	// (hdc_split.go).
	split string
	// handoff is the tab's agent pane, which Hand off… hands to another
	// agent (lead_handoff.go); remote: on another computer.
	handoff       string
	handoffHost   string
	handoffRemote bool
	// permPane is the row's claude/codex pane when its permission mode can be switched.
	permPane *herdr.Pane
	// snoozedPane is set when the row's pane is currently snoozed/scheduled to resume.
	snoozedPane *herdr.Pane
	// laterTabID is the tab id offered for Later in the context menu; laterUntil > 0
	// when the tab is currently in Later.
	laterTabID string
	laterUntil int64
	// laterOnly: the clock at a row's end opened it, for the times alone.
	laterOnly bool
	// doneTabID is the tab offered Done, or, isDone, its way back to the list.
	doneTabID string
	isDone    bool
	// moveTui is the tab's Herdr Core pane when the herdr TUI runs beside
	// it, so its chat can move back there (hds_move_tui.go).
	moveTui string
	// parentFold toggles manual collapse of a parent row's nested sub-sessions.
	parentFold *hdsRowFold
}

// hdsDrag is a row dragged within its space (SpaceRows).
type hdsDrag struct {
	ws, id  string
	order   []string // the order while it goes
	order0  []string // the order it started from
	out     bool     // dragged out of the sidebar, to split (hdc_split_drag.go)
	dy      float32  // how far the pointer moved since the press
	originY float32  // the row's top when the drag began
	moved   bool
}

type hdsState struct {
	// convs is herdr.Conversations as last read, per store, snapshot and
	// activity (hds_convmemo.go).
	convs hdsConvMemo
	// lists is the agents list's steps after it (hds_listmemo.go).
	lists hdsListMemo
	// kidsOpen: the leads whose finished children are unfolded (hds_nest.go).
	kidsOpen map[string]bool
	// merge is the herdr agents listed in Alma's sidebar (hds_merge.go).
	merge hdsMergeState
	// inMerge: the rows being drawn are Alma's sidebar's (hds_merge.go);
	// mergeStay: an agent opened from them keeps that sidebar beside it;
	// sideHold: keeps the current sidebar side when general.autoSwitchSidebar
	// is off and a cross-side conversation is opened (Discord: 毛丁).
	// mergeFor is the App whose sidebar draws them, another computer's
	// when the window shows that one's (rc_side.go).
	inMerge, mergeStay bool
	mergeFor           *App
	sideHold           int
	ob             hdsOnboardState
	archiveAllPres presence
	versions       hdsAgentVersions
	accounts           hdsAccounts
	// migrateClosed: the hosts whose note about moving into Herdr Core
	// the user closed (hds_migrate.go), read once from the prefs.
	migrateClosed map[string]bool
	// accW is the width of the rows' trailing column this frame — the
	// widest time, spinner or dot among them, per section where the list
	// has sections — so a title keeps its width while its row is hovered.
	// Only a row whose end holds nothing else takes it: a mark before the
	// column (a loop's next run, a draft's pencil) stood apart from a short
	// time or a spinner by all the width left over.
	accW     float32
	reg      *herdr.Registry
	notifier *herdr.Notifier
	gate     herdr.AlertGate
	watched  map[string]bool

	// The Dock badge (hdsBadgeSync): herdr's count, and what it shows.
	herdrBadge, shownBadge int

	// The side paths (useRememberSidePaths): the route last shown on each.
	// lastScreen is Remote Desktop's, a side of its own (Discord: Alex).
	lastAgents, lastAlma, lastScreen string

	// screenOff is the computer whose screen was disconnected on its page
	// (Disconnect): the page stays, quiet, until Connect or another route.
	screenOff string

	// The toggle's thumb: it slides from the side it showed last.
	thumbSide  int
	thumbFrom  float32
	thumbStart time.Time
	thumbInit  bool
	// The toggle's width and its tabs' boxes as last laid out. Each
	// sidebar builds a toggle of its own, so a switch mounts a new one:
	// measured on the element, its first frame had nothing to go on, and
	// drew the tabs centred in halves with no thumb under them before
	// they snapped to their places a frame later — a flash across the
	// top of the sidebar at every switch (the user).
	togW     float32
	togRects [hdsSides]ui.Rect

	// The sidebar.
	hostMenu, moreMenu, newTabMenu bool
	// newTabAsked is the computer and workspace the open New Tab menu last
	// asked installed agents for.
	newTabAsked string
	// nc is ⌘N's agent picker (hdnc_picker.go).
	nc                             hdncState
	hdm                            hdmState // Add / Manage computers (hdm_dialogs.go)
	hostPres, morePres, newTabPres presence
	permPopID                      string
	permPop                        cmpHover
	permSwitchedAsk                map[string]bool
	hostAt, moreAt, newTabAt       ui.Rect
	projects                       map[string]string // per host; "" = all
	noDisplay                      map[string]bool   // per host: it said it has no desktop (hds_nodisplay.go)
	unreadOnly                     bool
	allHosts, allHostsRead         bool // All computers (hds_allhosts.go)
	folded, foldedRead             bool
	// The attention layout (hds_attention.go): byWorkspace is the old
	// grouping instead; bySmart groups by AI-inferred semantic categories
	// (hds_smart.go); the Working and Settled sections fold; pinTab is
	// the open conversation, kept in pinSec while it stays open.
	byWorkspace    bool
	bySmart        bool
	smartCollapsed map[string]map[string]bool
	smartAutoAsked map[string]bool
	computerOf     string // the open conversation last frame (hds_by_computer.go)
	// tree is the Tree style's folders (hds_tree.go).
	tree hdsTreeState
	// wsStyle is how the workspace filter looks (hds_wsstyle.go): behind the
	// filter icon, or chips, cards, a deck… over the list; wsCardsOpen shows every card; deckDX is a swipe so far.
	wsStyle     string
	wsCardsOpen bool
	wsDropMenu  bool
	wsDropPres  presence
	wsDropQ     string
	wsDropHi    int
	wsDropFocus bool
	// lastIn is the pane last open in each project (host, space), for
	// hdsPickProject.
	lastIn map[string]string
	// lastWs is the workspace last open on each host, for hdsNewTabWs.
	lastWs map[string]string
	// wsDrag is a card being dragged to a new place (hds_wsstyle.go);
	// wsDropped, when the last one was let go: its click is not a pick.
	wsDrag    *hdsWsDrag
	wsDropped time.Time
	// spaceSort orders the spaces (hdsSortSpaces): "" as on the computer,
	// "status" what needs you first, "name".
	spaceSort                                                string
	deckDX                                                   float32
	workingFolded, settledFolded, snoozedFolded, laterFolded bool
	// doneFolded: the Done section (hds_done.go), folded until opened.
	doneFolded     bool
	pinTab, pinSec string
	// Pinned chats and workspaces (hds_pinned.go): per host, the tab/workspace
	// ids in pin order, kept here only for a host whose Alma doesn't keep them;
	// pinMoved / pinWsMoved are the hosts whose old local pins went up to Alma.
	pinned       map[string][]string
	pinMoved     map[string]bool
	pinnedWs     map[string][]string
	pinWsMoved   map[string]bool
	pinnedFolded bool
	// Later chats (hds_later.go): local fallback per host, migration flag, and
	// the map currently active while drawing rows inside hdsLaterSection.
	later       map[string]map[string]int64
	laterMoved  map[string]bool
	laterRowMap map[string]int64
	// doneRows is set while drawing the rows of the Done section.
	doneRows bool
	// Thread groups (hds_groups.go): local fallback map per host and
	// collapsed group IDs per host.
	groups          map[string]map[string]herdr.ThreadGroup
	collapsedGroups map[string]map[string]bool
	// foldedParents: per host, parent RowIDs manually collapsed in hds_nest.go.
	foldedParents map[string]map[string]bool

	// Once the space chips scroll away, the filter icon's menu lists the
	// spaces (hds_filter.go): barBottom is the chips' bottom in the list's content, with
	// the bar this frame (barIn); the bar is gone once the list scrolled past it.
	navScroll ui.ScrollState
	cull      hdsCull // the rows out of sight (hds_cull.go)
	barBottom float32
	barIn     bool
	barGone   bool
	spaceMenu bool
	spacePres presence
	// The filter icon's menu and the name row's (hds_filter.go): which is up,
	// which of its items has its own menu open, and the way there.
	filterSubOf, filterSub string
	filterCoyote           subCoyoteState
	// Search state for the header space switcher.
	spaceQ     string
	spaceHi    int
	spaceFocus bool
	// folding is the Needs you section's height springing this frame: the
	// groups below follow it without their own spring (hdsGroupMotion).
	folding    bool
	starting   bool
	ctxMenu    *hdsCtxMenu
	askHost    string // the computer of the menu being drawn, for the dialog it opens
	ctxShown   hdsCtxMenu
	ctxPres    presence
	ctxSubOpen string

	ctxCoyote subCoyoteState // the way to its open submenu (ux_principles.go)

	drag    *hdsDrag
	dragged time.Time // a drop's click is not an open
	// split is a row pressed, maybe dragged out beside a chat
	// (hdc_split_drag.go); liftRows: the rows built now reorder their space.
	split    *hdsSplitDrag
	liftRows bool
	rowTop   map[string]float32
	rowH     map[string]float32

	// Dialogs.
	pending, pendingShown  *hdsPending
	renamePres, closePres  presence
	closeSkip              bool // the close-tab confirm's "Don't ask again" (hds_closeskip.go)
	deletePres             presence
	deleteRecord           bool // the delete confirm's "Also delete … session" (hds_delete.go)
	mergePres, moveAllPres presence
	moveAllTitle           string
	renameText, renameErr  string
	renameBusy             bool
	renameSelected         bool // the name was selected on open (origin's input.select())
	newWs                  bool
	newWsPres              presence
	newWsFolder, newWsName string
	newWsAgent             herdr.AgentKind
	newWsBusy              bool
	newWsErr               string
	newWsStore             *herdr.Store
	newWsMachine           string      // the ssh computer it is made on; "" for the store's
	ssh                    hdsMachines // hds_machines.go
	newWsDirs              []string    // more folders (hds_folders.go)
	newWsDirIn             string
	newWsDirsOpen          bool
	folders                hdsFolders           // hds_folders.go
	worktree               hdsWorktreeDlg       // hds_worktree.go
	browse                 hdsBrowse            // hds_folder_browse.go
	arch                   hdsArchive           // hds_archive.go
	connSince              map[string]time.Time // per hostID: when connecting placeholder began (graceful degradation)
	deleting               map[string]bool      // paneIDs whose DeletePane RPC is in flight (perceived latency)

	// The page.
	followed string
	held     *herdr.Pane // the pane as last seen (lastPane)
	heldHost string
	// A tab just opened from the sidebar, shown before the snapshot lists
	// it (hdsFresh).
	fresh      herdr.Pane
	freshHost  string
	freshUntil time.Time
	// A tab whose worktree its computer is still making: its page shows
	// at once, under a route of its own (hds_worktree.go).
	creating *hdsCreating
	// Last raw /api/herdr/models answers by host+agent+cwd (and host+agent),
	// so reopening a new chat or a running chat shows model & effort immediately
	// while refreshing in the background (hds_launch.go, hdc_picker.go).
	launchCache map[string]herdr.AgentLaunch
	shownPane   string // the pane the main area shows now
	shownRoute  string // the route it went by (hdsFollowRoute)
	seen        string // pane+status last marked seen
	routeWas    map[string]herdr.Route
	autoOpen    string

	// The PRs agents' folders are on, per host (hds_prs.go).
	prs map[string]*hdsPRHost
	// Whether each chat's work is in origin's default branch, per host (hds_landed.go).
	landed map[string]*hdsLandedHost
	// wsIcons is each computer's workspace logos (hds_wsicons.go).
	wsIcons map[string]*hdsIconHost
	// Each chat's goal and loop, per host (hd_ongoing.go).
	ongoing map[string]*hdOgHost
	// Each chat's recaps, per host and pane, and the hosts whose Alma has
	// none; the chat shown, as hdRecapEffect last saw it (hd_recap.go).
	recaps               map[string]*hdRecapPane
	recapOff             map[string]bool
	recapShown           string
	recapFrame           uint64
	recapFocused         bool
	recapWant, recapRead bool
	// Who works for whom in each host's swarms (hds_swarms.go).
	swarms map[string]*hdsSwarmHost
	// Another computer's own leads, by host (hds_remote_leads.go).
	leadHosts map[string]*hdsLeadHost

	// Finding a chat in a long list (hds_timeline.go, hds_scrub.go):
	// the settled chats' time sections fold each (Today's is settledFolded);
	// Needs you shows its first few until needsYouAll.
	yesterdayFolded, weekFolded, earlierFolded bool
	needsYouAll                                bool
	// Needs you's bottom in the list's content, with it this frame (nyIn);
	// once scrolled past, the queue pill stands in (trayGone).
	nyBottom       float32
	nyIn, trayGone bool
	trayPres       presence
	// What the pill counts: waiting on you, finished unread.
	trayBlocked, trayDone int
	// Where each row was last frame (window DIPs) and the list's content
	// top, for landing on a row (land).
	rowAt  map[string]float32
	navInY float32
	land   *hdsLand
	scrub  hdsScrub
	// The pill's way down when nothing waits on you: the newest finished
	// chat not opened since, and when it moved (hdsTrayPill).
	trayDoneID   string
	trayDoneTime int64
}

// hdsConnect starts the herdr side for the local server at base: the
// registry, the notifier (alerts and badge). Safe from any goroutine.
func (a *App) hdsConnect(base string) {
	a.update(func() {
		if a.hds.reg != nil {
			return
		}
		reg := herdr.NewRegistry(base, hdmRemote(), hdsPrefs{})
		hdmRemote().OnStatus(reg.TakeStatus)
		a.hds.reg = reg
		a.hds.watched = map[string]bool{}
		reg.Subscribe(func() { a.update(func() { a.updRestoreStep() }) })
		a.hds.notifier = herdr.StartNotifier(reg,
			func(al herdr.Alert) { a.update(func() { a.hdsAlert(al) }) },
			func(n int) { a.update(func() { a.hdsBadge(n) }) })
		a.ux22WatchAgents(reg.Store(herdr.LocalHostID))
		a.updRestoreArm()
		a.updRestoreStep()
	})
}

// hdsConnectClientOnly starts the registry of a client-only process: the
// remembered computers only, with no local server behind it, so their
// chats can show in the main window (rc_open.go). No notifier: it watches
// this computer's herdr too, which is not running.
func (a *App) hdsConnectClientOnly() {
	a.update(func() {
		if a.hds.reg != nil {
			return
		}
		reg := herdr.NewRegistry("", hdmRemote(), hdsPrefs{})
		hdmRemote().OnStatus(reg.TakeStatus)
		a.hds.reg = reg
		a.hds.watched = map[string]bool{}
		reg.Subscribe(func() { a.update(func() { a.updRestoreStep() }) })
		a.updRestoreArm()
		a.updRestoreStep()
	})
}

// hdsAlert shows a desktop alert: one key once in 5s, none for the agent
// the focused window shows; a click focuses the window and opens it.
func (a *App) hdsAlert(al herdr.Alert) {
	focused := ""
	if a.win != nil && a.win.IsFocused() {
		focused = a.cvRoute()
	}
	if !a.hdsHerdrOn() || !a.d1HerdrNotificationsEnabled() { // hds_off.go + d1_herdr_notify.go: Alma-only or Herdr notifications off (Discord: royce)
		return
	}
	if a.leadMutesHerdr(al.HostID, al.PaneID, al.NeedsYou) { // lead_mute.go: a Lead child's
		return
	}
	if !a.hds.gate.Allow(al, focused) {
		return
	}
	path := al.Path
	n := qwNtNotification{Title: al.Title, Subtitle: al.Subtitle, Message: al.Body, CTA: al.CTA, Route: path, OnClick: func() {
		if a.win != nil {
			a.win.Focus()
		}
		a.update(func() {
			if a.hdsAlertGone(path) {
				a.showToast(i18n.T("chat.herdrChat.closed", "herdr chat, closed"))
				return
			}
			a.navigate(path)
			a.ntFollowAgent(path) // nt_follow.go
		})
	}}
	if al.StatusLabel != "" {
		n.Status = &n1NtStatus{Label: al.StatusLabel, Tone: al.Tone}
	}
	if a.hdnSystem(n, hdnAlertSpec(al)) {
		return
	}
	a.qwNtNotify(n)
}

// hdsAlertGone: the agent an alert opens has closed since, as when Alma's
// turn ran `alma herdr close` on the chat it had finished, along with the
// workspace it opened; the click then landed on "Pane closed" beside "No
// workspaces" (Discord: Lifesign). It says so instead, where the user is.
func (a *App) hdsAlertGone(path string) bool {
	host, pane, ok := herdr.AgentsRoute(path)
	if !ok || a.hds.reg == nil {
		return false
	}
	st := a.hds.reg.Store(host).State()
	return n3aChatGone(&st, st.Snapshot.FindPane(pane))
}

// hdsBadge is app.setBadgeCount for herdr's agents that need you.
func (a *App) hdsBadge(n int) {
	a.hds.herdrBadge = n
	a.hdsBadgeSync()
}

// hdsBadgeSync keeps the Dock badge at what needs you: herdr's agents, and
// the Alma threads that wait on an approval or an answer. A thread that is
// only working stays out of it, as it does out of the sidebar's list
// (ux_inbox.go). Run each frame; it sets the badge only on a change.
func (a *App) hdsBadgeSync() {
	n := 0
	if a.hdsAlmaOn() { // hds_off.go: Herdr only leaves Alma's threads out
		n = hdsWaitingThreads(a)
	}
	if a.hdsHerdrOn() {
		n += a.hds.herdrBadge
	}
	if n == a.hds.shownBadge || a.win == nil || !mygo.App.IsReady() {
		return
	}
	a.hds.shownBadge = n
	mygo.App.SetBadgeCount(n)
}

// hdsWaitingThreads is how many threads have an approval or a question
// pending.
func hdsWaitingThreads(a *App) int {
	s := a.msgPend
	if s == nil {
		return 0
	}
	seen := map[string]bool{}
	for _, r := range s.approvals {
		seen[r.ThreadID] = true
	}
	for _, q := range s.questions {
		seen[q.ThreadID] = true
	}
	return len(seen)
}

// hdsWatch follows a host's store and activity, redrawing on each change.
func (a *App) hdsWatch(id string) (*herdr.Store, *herdr.Activity) {
	r := a.hds.reg
	st := r.Store(id)
	act := r.Activity(id)
	if !a.hds.watched[id] {
		a.hds.watched[id] = true
		redraw := func() { a.update(func() { a.updRestoreStep() }) }
		st.Subscribe(redraw)
		act.Subscribe(redraw)
	}
	return st, act
}

// hdsSel is the selected computer and what it shows (useSelectedHost).
// H2 and H3 read it through hdsSelected.
type hdsSel struct {
	Reg      *herdr.Registry
	Hosts    herdr.HostsState
	Host     *herdr.Host
	Store    *herdr.Store
	Activity *herdr.Activity
	State    herdr.State
	// Pane is the pane the main area shows (the route's, or the one held
	// while the link is down), nil when none.
	Pane *herdr.Pane
}

// hdsSelected is the selected host, its store and state, and the pane
// shown. Store is nil until the hosts are read.
func (a *App) hdsSelected() hdsSel {
	var s hdsSel
	if a.hds.reg == nil {
		return s
	}
	s.Reg = a.hds.reg
	s.Hosts = s.Reg.State()
	for i := range s.Hosts.Hosts {
		if s.Hosts.Hosts[i].ID == s.Hosts.Selected {
			h := s.Hosts.Hosts[i]
			s.Host = &h
		}
	}
	if s.Hosts.Ready && s.Host != nil {
		s.Store, s.Activity = a.hdsWatch(s.Host.ID)
		s.State = s.Store.State()
		if a.hds.shownPane != "" {
			if p := s.State.Snapshot.FindPane(a.hds.shownPane); p != nil {
				s.Pane = p
			} else if a.hds.held != nil && a.hds.held.ID == a.hds.shownPane && a.hds.heldHost == s.Host.ID {
				s.Pane = a.hds.held
			} else if f := a.hdsFresh(s.Host.ID, a.hds.shownPane); f != nil {
				s.Pane = f
			}
		}
	}
	return s
}

// hdsOnHost is sel for the computer id: All computers lists every one's
// chats, and two computers' tabs can have the same id, so what a row's menu
// or dialog does goes to the row's own computer.
func (a *App) hdsOnHost(sel hdsSel, id string) hdsSel {
	if id == "" || sel.Host != nil && sel.Host.ID == id {
		return sel
	}
	for i := range sel.Hosts.Hosts {
		if h := sel.Hosts.Hosts[i]; h.ID == id {
			st, act := a.hdsWatch(id)
			return hdsSel{Reg: sel.Reg, Hosts: sel.Hosts, Host: &h, Store: st, Activity: act, State: st.State()}
		}
	}
	return sel
}

// hdsMarkSeen marks a pane read (activity.markSeen), for the pane view.
func (a *App) hdsMarkSeen(hostID, paneID string) {
	if a.hds.reg == nil {
		return
	}
	a.hds.reg.Activity(hostID).MarkSeen(paneID)
}

// hdsFreshFor is how long a new tab shows without the snapshot listing it
// before it counts as closed.
const hdsFreshFor = 10 * time.Second

// hdsFresh is the tab just opened on host when it is paneID and the
// snapshot has yet to list it, else nil: herdr answered tab.create with the
// pane, which can take the hub's next read (up to its poll) to show up, and
// the page that was open stayed up meanwhile (Discord: smithereens).
func (a *App) hdsFresh(hostID, paneID string) *herdr.Pane {
	s := &a.hds
	if paneID == "" || s.fresh.ID != paneID || s.freshHost != hostID || !time.Now().Before(s.freshUntil) {
		return nil
	}
	return &s.fresh
}

// hdsOpenPane shows a pane of the selected computer.
func (a *App) hdsOpenPane(hostID, paneID string) {
	if hostID == "" || paneID == "" {
		return
	}
	n3bRequestPaneFocus(paneID, time.Now()) // n3b: picked here, so it opens ready to type into
	a.navigate(herdr.PaneRoute(hostID, paneID))
	a.hdsFollowPane(hostID, paneID) // nt_follow.go: the filter moves to its workspace
}

// hdsOpenNewPane opens a pane just made here, its agent still starting:
// once it is a chat, the composer has the typing (n3b_screen.go).
func (a *App) hdsOpenNewPane(hostID, paneID string) {
	if hostID == "" || paneID == "" {
		return
	}
	a.hdsOpenPane(hostID, paneID)
	n3bRequestNewPaneFocus(paneID, time.Now())
}

// hdsReplace shows route in place of the current one (navigate with
// replace: true): no history entry.
func (a *App) hdsReplace(route string) {
	if route == a.cvRoute() {
		return
	}
	a.cvEnter(route)
}

// hdsSidePath is lastSidePath: the route last shown on that side.
func (a *App) hdsSidePath(agents bool) string {
	if agents {
		if a.hds.lastAgents != "" {
			return a.hds.lastAgents
		}
		return "/agents"
	}
	if !a.routeAlive(a.hds.lastAlma) {
		return ""
	}
	return a.hds.lastAlma
}

// hdsScreenPath is Remote Desktop's side: the screen last shown, else the
// selected computer's (this one's before any is chosen).
func (a *App) hdsScreenPath() string {
	if last := a.hds.lastScreen; last != "" {
		if host, _, _ := hdsRouteOf(last); !a.hdsNoDisplay(host) {
			return last
		}
	}
	id := herdr.LocalHostID
	if a.hds.reg != nil {
		st := a.hds.reg.State()
		if st.Selected != "" {
			id = st.Selected
		}
		if a.hdsNoDisplay(id) { // a server: the first computer with a screen
			for _, h := range st.Hosts {
				if h.Remote && !a.hdsNoDisplay(h.ID) {
					id = h.ID
					break
				}
			}
		}
	}
	return herdr.ScreenRoute(id)
}

// hdsShortcuts remembers each side's route and handles ⌘⇧A, which goes to
// the other side.
func (a *App) hdsShortcuts(c *ui.Context) {
	route := a.cvRoute()
	agents := herdr.IsAgentsPath(route)
	if _, _, screen := hdsRouteOf(route); screen {
		a.hds.lastScreen = route
	} else if agents {
		a.hds.lastAgents = route
	} else if a.routeAlive(route) {
		a.hds.lastAlma = route
	}
	if a.hds.mergeStay && !a.hdsMergeHeld() {
		a.hds.mergeStay = false // left the agent opened from Alma's sidebar (hds_merge.go)
	}
	if a.hds.sideHold != hdsHoldNone && a.hdsSideHold() == hdsHoldNone {
		a.hds.sideHold = hdsHoldNone
	}
	if off := a.hds.screenOff; off != "" && route != herdr.ScreenRoute(off) {
		a.hds.screenOff = "" // left the page: the next visit connects
	}
	r := a.rcRoot() // a remote chat's ⌘⇧A goes to this computer's herdr
	if r.hds.reg == nil {
		return
	}
	if !a.hdsShownHerdrOn() { // hds_off.go: no Herdr side to go to
		if agents && !hdsOnScreen(route) && route != bdRoute && route != lgRoute { // boards and legion stay (hdsOn)
			a.navigate(a.hdsSidePath(false))
		}
		return
	}
	// Switch Sidebar in Settings → Keybindings; on the Mac its default
	// also answers to Control-Shift-A, as it did before it could be set.
	cmdShiftA := a.palKey(c, "switchSidebar")
	if v, ok := a.palBinding("switchSidebar"); !cmdShiftA && ok && v == "Cmd+Shift+A" && ui.Cmd != ui.Ctrl {
		cmdShiftA = c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyA)
	}
	if !a.hdsShownAlmaOn() { // hds_off.go: Herdr only
		switch {
		case hdsAlmaRoute(route):
			// In place of the Alma page, not after it: Back does not
			// return to it (routeAlive skips Alma's while it is off).
			r.hdsReplace(r.hdsSidePath(true))
		case !cmdShiftA:
		case hdsOnScreen(route):
			r.navigate(r.hdsSidePath(true))
		case r.hdsHasOtherComputer():
			r.navigate(r.hdsScreenPath())
		}
		return
	}
	if cmdShiftA {
		if a.hdsMergeHeld() {
			a.hds.mergeStay = false // Alma's sidebar beside an agent: Herdr's is the other side (hds_merge.go)
		} else if a.hdsSideHold() != hdsHoldNone {
			a.hds.sideHold = hdsHoldNone // release held sidebar to match the open conversation
		} else if agents {
			a.navigate(a.hdsSidePath(false))
		} else {
			r.navigate(r.hdsSidePath(true))
		}
	}
}

// hdsAlmaUnread is the Alma side's count while herdr shows: unread
// threads that still exist.
func (a *App) hdsAlmaUnread() int {
	n := 0
	for id, on := range a.unread {
		if on && a.threadSets().listed[id] && !a.suppressLeadChildUnread(id) {
			n++
		}
	}
	return n
}

// hdsProject is the project the sidebar shows on host, "" for all.
func (a *App) hdsProject(host string) string {
	if a.hds.projects == nil {
		a.hds.projects = map[string]string{}
	}
	if v, ok := a.hds.projects[host]; ok {
		return v
	}
	var v string
	artPrefGet("alma.herdr.project."+host, &v)
	a.hds.projects[host] = v
	return v
}

func (a *App) hdsSetProject(host, id string) {
	if a.hds.projects == nil {
		a.hds.projects = map[string]string{}
	}
	a.hds.projects[host] = id
	artPrefSet("alma.herdr.project."+host, id)
}

// hdsOn reports whether the window shows the herdr side (an /agents route).
// With Use Herdr off, Boards is a page of Alma's side: Alma's sidebar
// beside it, rather than bounced back the moment it opened (Discord:
// tovelo, "关掉 herdr 后看板完全打不开").
func (a *App) hdsOn() bool {
	r := a.cvRoute()
	return herdr.IsAgentsPath(r) && ((r != bdRoute && r != lgRoute) || a.hdsShownHerdrOn())
}
