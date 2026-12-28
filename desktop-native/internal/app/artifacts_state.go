package app

// The artifacts / workspace dock (src/components/artifacts/ArtifactSidebar.tsx
// and src/contexts/ArtifactWorkspaceContext.tsx): its state, the workspace
// binding, the badge polls and the local prefs that stand in for the
// renderer's localStorage keys.

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Tab ids, as ArtifactSidebarTab.
const (
	artTabFiles    = "files"
	artTabDiff     = "diff"
	artTabCommit   = "commit"
	artTabTerminal = "terminal"
	artTabPreview  = "preview"
	artTabMentions = "mentions"
	artTabOutputs  = "outputs" // out_panel.go
	artTabAgents   = "agents"  // dock_agents.go
)

// Dock geometry and timing (ArtifactSidebar.tsx, types/artifact.ts,
// dockGeometry.ts, files/explorerGeometry.ts).
const (
	artDefaultWidth     = 420
	artMinWidth         = 300
	artAnimDuration     = 300 * time.Millisecond // ANIMATION_DURATION
	artContentDelay     = 50 * time.Millisecond  // CONTENT_RENDER_DELAY
	artRailPeekLinger   = 350 * time.Millisecond // RAIL_PEEK_LINGER_MS
	artRailUnmountDelay = 340 * time.Millisecond
	artMinChatColumn    = 360 // MIN_CHAT_COLUMN_WIDTH
	artCollapsedReserve = 190 // COLLAPSED_CHROME_RESERVE
	artExplorerDefault  = 216 // EXPLORER_DEFAULT_WIDTH
	artExplorerMin      = 216
	artExplorerMax      = 400
	artPollInterval     = 10 * time.Second // the git-status / file-writes badge SWR refresh
	artMaxPinnedThreads = 500
)

// artState is the dock's whole state. It hangs off the App through
// artStates rather than a field so the shared App struct stays untouched.
type artState struct {
	// dock
	open    bool
	hovered bool // the pointer is over the open panel (last frame)
	// thumbFor is the tab the tab strip's fill was last placed on, and
	// thumbSliding whether it is still sliding there (artTabThumb).
	thumbFor     string
	thumbSliding bool
	// what the Changes and Files tabs showed, by thread and by workspace
	diffMem        map[string]artDiffMem
	filesMem       map[string]map[string]bool
	tab            string
	keepTab        bool    // keep the requested tab across the next workspace bind (open_path.go)
	branchReq      bool    // ⌘⇧G: open the Commit tab's branch picker
	width          float32 // requested width (settings.ui.artifactPanelWidth)
	widthFromSet   bool    // width came from settings (or a drag) already
	contentVisible bool
	contentAt      time.Time // when contentVisible flips next (zero = no flip pending)
	contentFlip    bool      // open changed; artDock times the flip
	resizing       bool
	resizeStartW   float32
	resizeStartX   float32
	resizeMax      float32
	snapping       bool
	snapFrom       float32
	snapAt         time.Time
	dockWas        bool    // open last frame, to replay the width transition
	renderedW      float32 // the container's width this frame
	compact        bool
	tabMenuOpen    bool
	tabMenuPres    presence
	tabMeasureKey  string
	tabFullW       float32
	tabCompactW    []float32
	tabVisBuf      []artTab
	tabFoldBuf     []artTab

	// thread / workspace binding
	lastCurrent string // a.current last frame
	switchClose bool   // the close is a thread switch's, not the person's
	// fillTipHold keeps the fill button's tip down from a toggle until the
	// pointer leaves it; widthSettled: the dock's width is at its target.
	fillTipHold    bool
	widthSettled   bool
	animating      bool
	curW           float32 // animated outer box width last frame (0 when closed & settled)
	targetW        float32 // target outer box width last frame
	threadID       string  // the thread the workspace is bound for
	wsID           string
	wsPath         string
	wsRemoteHostID string
	wsArtifacts    bool
	wsHidden       bool // showHiddenFiles
	bindSeq        int
	binding        bool
	bindTried      time.Time

	// badges
	git        *api.ArtGitStatus
	gitRepos   map[string]string // a workspace's chosen repository (artifacts_git_repos.go)
	fileWrites []json.RawMessage // /api/threads/:id/file-writes rows
	preview    *api.ArtPreviewInfo
	pollAt     time.Time
	polling    bool

	// rail
	railPinned    bool
	badgeSeen     map[string]int // a tab's count when last shown (artBadgeSeen)
	railPeek      bool
	railPeekOff   time.Time // when a pending unpeek lands
	railMounted   bool
	railHiddenAt  time.Time
	railWasHidden bool
	railInit      bool
	railHover     map[string]bool // hover edges of the rail and the handle

	// the title strip's "…" (tb_strip.go)
	stripMenuOpen bool
	stripMenuPres presence
	stripFit      int       // fit+1 last built in tbTools (0 = unset)
	stripAt       time.Time // the frame a herdr chat's header drew the tools (hdc_pane.go)

	// mentions: whether the composer has attachments (mentionPageVisibleAtom).
	mentionsVisible bool
	// agents: whether the chat (or any split pane beside it) started a
	// subagent, and split-screen pane focus / selection (dock_agents.go).
	agentsVisible bool
	agentPanes    map[string]int // split pane id → its subagents, for the pane's own entry (dock_agents.go)
	agents        artAgentsState
	// boardVisible: an Alma chat shows Boards only when its project has a
	// board (bd_dock.go artBoardFrame); boardKey is what it was worked
	// out for.
	boardVisible bool
	// legionVisible: the chat is in an operation in progress
	// (lg_battle.go lgDockFrame).
	legionVisible bool
	// pluginTabs are the open plugin panels' tabs, after the dock's own
	// (plp_panel.go plpDockFrame).
	pluginTabs []artTab
	// featHidden: general.hiddenFeatures, whose tabs are left out
	// (features_shown.go), read with each frame of the dock.
	featHidden any
	// sideChatHidden: hide Side chat tab in Herdr, Quick Chat, or inside a side chat.
	sideChatHidden bool
	side           ux34DockState // ux34_side_chat.go
	boardKey       string
	tabList        []artTab // tabs()' slice, kept

	// files tab (artifacts_files.go / artifacts_preview.go)
	explorerW         float32
	explorerCollapsed bool
	explorerResizing  bool
	explorerStartW    float32
	files             artFilesState

	// the other tabs' own state lives in their files
	gitp    artGitState
	diff    artDiffState
	term    artTermState
	outputs outPanelSt // out_panel.go
	brw     artBrowserState
	ment    artMentionsState

	watch *artWatcher // /ws/workspace/:id

	// herdr (hd_art.go): the herdr page's dock, owned by a pane; client is
	// a remote pane's computer (nil: a.client), hdClients those made.
	hd          bool
	client      *api.Client
	hdClients   map[string]*api.Client
	hdErr       string    // the pane's folder could not be resolved
	hdMach      *hdMachSt // a pane on another of hc's machines: its folder there (hd_machine_files.go)
	hdCwd       string
	hdWritesSig uint64
	// The folder the chat's agent works in now (hd_workdir.go), for
	// hdWantOwner; hdBad the ones that could not be opened, hdTrees the
	// project's worktrees.
	hdWant      string
	hdWantOwner string
	hdWantSig   uint64
	hdBad       map[string]bool
	hdTrees     []string
	hdTerms     map[string]artHdTerm // chats with terminals, by owner (artHdReap)
	hdReapAt    time.Time

	// hd_dock_keep.go. hdTab: tab is the chat's own, picked in it or its
	// project's last when the dock opened. hdPick: picked before the project
	// was known. hdSnap: the dock is another chat's now, and does not slide.
	hdTab, hdPick, hdSnap bool
}

var (
	artStatesMu sync.Mutex
	artStates   = map[*App]*artState{}
)

// artS returns the dock state, creating it on first use.
func (a *App) artS() *artState {
	return a.artSFor(a.artHdMode())
}

// artSFor returns either the herdr or Alma dock state, creating it on first use.
func (a *App) artSFor(hd bool) *artState {
	if hd && a.rc.dock {
		return a.rc.parent.artSFor(true) // ux34_side_home.go
	}
	artStatesMu.Lock()
	defer artStatesMu.Unlock()
	if hd {
		s := artHdStates[a]
		if s == nil {
			s = artHdNew()
			artHdStates[a] = s
		}
		return s
	}
	s := artStates[a]
	if s == nil {
		s = &artState{tab: artTabFiles, width: artDefaultWidth, explorerW: artExplorerDefault}
		s.railPinned = artPrefBool("alma:artifact-rail-pinned", true)
		artStates[a] = s
	}
	return s
}

// ---- local prefs (the renderer's localStorage keys) ----

var (
	artPrefsMu   sync.Mutex
	artPrefsData map[string]json.RawMessage
	artPrefsFrom string // the path artPrefsData was read from
)

// artPrefsPath is where the native app keeps what Electron keeps in
// localStorage. ALMA_NATIVE_PREFS overrides it (tests).
func artPrefsPath() string {
	if p := os.Getenv("ALMA_NATIVE_PREFS"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "alma-native", "ui-prefs.json")
}

func artPrefsLoad() map[string]json.RawMessage {
	p := artPrefsPath()
	if artPrefsData != nil && p == artPrefsFrom {
		return artPrefsData
	}
	// First use, or ALMA_NATIVE_PREFS now names another file (a test's own
	// temp file): what was cached belonged to the old one.
	artPrefsData, artPrefsFrom = map[string]json.RawMessage{}, p
	if b, ok := webPrefRead("ui-prefs.json"); ok {
		_ = json.Unmarshal(b, &artPrefsData)
		return artPrefsData
	}
	if p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &artPrefsData)
		}
	}
	return artPrefsData
}

// artPrefGet decodes key into out; false when unset or unreadable.
func artPrefGet(key string, out any) bool {
	artPrefsMu.Lock()
	defer artPrefsMu.Unlock()
	raw, ok := artPrefsLoad()[key]
	return ok && json.Unmarshal(raw, out) == nil
}

// artPrefSet stores key; the file follows (local_store.go).
func artPrefSet(key string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	artPrefsMu.Lock()
	artPrefsLoad()[key] = b
	artPrefsMu.Unlock()
	artPrefsChanged()
}

// artPrefDel is localStorage.removeItem.
func artPrefDel(key string) {
	artPrefsMu.Lock()
	m := artPrefsLoad()
	_, ok := m[key]
	delete(m, key)
	artPrefsMu.Unlock()
	if ok {
		artPrefsChanged()
	}
}

// artPrefsChanged has the prefs written after a change.
func artPrefsChanged() {
	if webBuild { // a tab can close any time, and has no file
		artPrefsMu.Lock()
		all, _ := json.Marshal(artPrefsData)
		artPrefsMu.Unlock()
		webPrefWrite("ui-prefs.json", all)
		return
	}
	p := artPrefsPath()
	localFiles.later(p, func() []byte {
		artPrefsMu.Lock()
		if artPrefsData == nil || artPrefsFrom != p {
			artPrefsMu.Unlock()
			return nil // the prefs moved on (a finished test's temp file)
		}
		m := maps.Clone(artPrefsData) // a value is replaced, never changed
		artPrefsMu.Unlock()
		all, err := json.Marshal(m)
		if err != nil {
			return nil
		}
		return all
	})
}

func artPrefBool(key string, def bool) bool {
	var v bool
	if artPrefGet(key, &v) {
		return v
	}
	return def
}

// artPinnedThreads is alma:artifact-sidebar-pinned-threads.
func artPinnedThreads() []string {
	var ids []string
	artPrefGet("alma:artifact-sidebar-pinned-threads", &ids)
	return ids
}

func artThreadPinned(id string) bool {
	if id == "" {
		return false
	}
	for _, x := range artPinnedThreads() {
		if x == id {
			return true
		}
	}
	return false
}

// artSetThreadPinned is setSidebarPinned.
func artSetThreadPinned(id string, pinned bool) {
	ids := artPinnedThreads()
	out := ids[:0:0]
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	if pinned {
		out = append(out, id)
	}
	if len(out) > artMaxPinnedThreads {
		out = out[len(out)-artMaxPinnedThreads:]
	}
	artPrefSet("alma:artifact-sidebar-pinned-threads", out)
}

// artSavedTab is the workspace's tab in alma:workspace-sidebar-states.
func artSavedTab(wsID string) string {
	var states map[string]struct {
		ActiveTab string `json:"activeTab"`
	}
	if artPrefGet("alma:workspace-sidebar-states", &states) && artKnownTab(states[wsID].ActiveTab) {
		return states[wsID].ActiveTab
	}
	return ""
}

// artKnownTab is a tab the dock still has: one saved before it was removed
// (Tools) would open an empty dock.
func artKnownTab(id string) bool {
	for _, t := range artAllTabs {
		if t.id == id {
			return true
		}
	}
	return false
}

func artSaveTab(wsID, tab string) {
	if _, plug := plpTabPanel(tab); wsID == "" || plug { // a panel's tab is the plugin's to open
		return
	}
	states := map[string]map[string]string{}
	artPrefGet("alma:workspace-sidebar-states", &states)
	states[wsID] = map[string]string{"activeTab": tab}
	artPrefSet("alma:workspace-sidebar-states", states)
}

// ---- actions other areas call ----

// artOpen opens the dock on tab ("" keeps the current one), as
// ArtifactWorkspaceContext's setActiveTab + setIsOpen(true).
func (a *App) artOpen(tab string) {
	a = a.artHost()
	s := a.artS()
	if tab != "" {
		a.artSetTab(tab)
	}
	a.artSetOpen(true)
	_ = s
}

// artSetTab is setActiveTab: it also remembers the tab per workspace.
func (a *App) artSetTab(tab string) {
	a = a.artHost()
	s := a.artS()
	if s.hd {
		a.artHdSetTab(s, tab) // hd_dock_keep.go
		return
	}
	s.tab = tab
	s.tabMenuOpen = false
	artSaveTab(s.wsID, tab)
}

// artSetOpen is setIsOpen.
func (a *App) artSetOpen(open bool) {
	a = a.artHost()
	s := a.artS()
	if s.hd {
		if o := a.artHdAhead(); o != "" {
			d := artHdDocks()[o]
			d.Open = open
			a.artHdDockKeep(o, d)
			if open {
				a.c1ArtOpenChanged(true)
			}
			return
		}
		a.artHdSwitch()
		if s.lastCurrent == "" {
			return // the new-chat page has no dock to open
		}
	}
	if s.open == open {
		return
	}
	s.open = open
	if s.hd {
		a.artHdKeep(s)
	}
	a.c1ArtOpenChanged(open) // c1_art_session.go
	// Content mounts 50ms after opening and unmounts 300ms after closing,
	// timed by artDock on the frame clock.
	s.contentFlip = true
	if open {
		s.pollAt = time.Time{} // the badge SWRs key on isOpen
		if th := a.artThread(); s.wsID == "" || s.threadID != th {
			a.artBind(th)
		}
	}
}

// artToggle opens or closes the dock.
func (a *App) artToggle() {
	s := a.artS()
	if !s.open {
		if s.featTabHidden(s.tab) { // features_shown.go: the button opens a tab that shows
			s.tab = artTabFiles
		}
		a.artUnfoldOnFiles(s, s.tab)
	}
	a.artSetOpen(!s.open)
}

// ---- thread switch and workspace binding ----

// artThreadSwitch runs once a frame: a thread switch closes the dock unless
// the new thread is pinned (and opens it when it is), then binds the new
// thread's workspace.
func (a *App) artThreadSwitch() {
	s := a.artS()
	if s.hd {
		a.artHdSwitch() // hd_dock_keep.go
		return
	}
	if a.current == s.lastCurrent {
		return
	}
	s.lastCurrent = a.current
	if a.current == "" {
		s.open, s.contentVisible, s.contentAt, s.contentFlip = false, false, time.Time{}, false
		return
	}
	if artThreadPinned(a.current) {
		if !s.open {
			a.artSetOpen(true)
		}
	} else if s.open {
		s.switchClose = true
		a.artSetOpen(false)
		s.switchClose = false
	}
	a.artBind(a.current)
}

// artTargetWorkspace is the workspace a thread's dock shows.
func artTargetWorkspace(t *api.Thread) string {
	if t == nil {
		return ""
	}
	if t.EnableArtifacts && t.ArtifactWorkspaceID != nil && *t.ArtifactWorkspaceID != "" {
		return *t.ArtifactWorkspaceID
	}
	if t.WorkspaceID != nil {
		return *t.WorkspaceID
	}
	return ""
}

// artBind is initWorkspace for thread id: it resolves the thread's
// workspace, loads its path and starts watching it.
func (a *App) artBind(id string) {
	a = a.artHost()
	if artIsHd(id) {
		a.artHdBind(id) // hd_art.go
		return
	}
	s := a.artS()
	c := a.client
	if c == nil || id == "" {
		return
	}
	s.bindSeq++
	seq := s.bindSeq
	s.binding = true
	s.bindTried = time.Now()
	go func() {
		// Only the thread's row is read: a window of one message, not
		// the whole conversation over again on every switch.
		th, err := c.ThreadWindow(a.ctx, id, 1, "", 0)
		var wsID string
		var hidden bool
		if err == nil && th != nil {
			wsID = artTargetWorkspace(&th.Thread)
			hidden = artThreadShowsHidden(&th.Thread)
		}
		var ws *api.ArtWorkspace
		if wsID != "" {
			ws, err = c.ArtWorkspace(a.ctx, wsID)
		}
		a.update(func() {
			if s.bindSeq != seq {
				return
			}
			s.binding = false
			if ws == nil || err != nil {
				if ws == nil && err == nil {
					// Switching to a thread without a workspace (e.g. a brand-new chat
					// before lazy session-workspace provisioning) must not keep the
					// previous thread's workspace bound (Discord: dalek).
					if s.wsID != "" && a.artS() == s {
						a.artWorkspaceLeft()
					}
					s.wsID, s.wsPath, s.wsRemoteHostID, s.threadID = "", "", "", id
					s.wsArtifacts, s.wsHidden = false, false
					s.git, s.fileWrites, s.preview = nil, nil, nil
					s.files.tree = nil
				}
				a.artA3BindRetry(id, seq) // artifacts_a3.go: every 1500ms while open and unbound
				return
			}
			same := s.wsID == ws.ID
			s.threadID = id
			if same {
				a.c1ArtResume(id, ws.ID) // c1_art_session.go
				return
			}
			a.artWorkspaceLeft()
			s.wsID, s.wsPath = ws.ID, ws.Path
			if ws.RemoteHostID != nil {
				s.wsRemoteHostID = *ws.RemoteHostID
			} else {
				s.wsRemoteHostID = ""
			}
			s.wsArtifacts = th.Thread.EnableArtifacts
			s.wsHidden = hidden
			s.git, s.fileWrites, s.preview = nil, nil, nil
			s.pollAt = time.Time{}
			keep := s.keepTab || s.files.pending != ""
			s.keepTab = false
			if !keep {
				if t := artSavedTab(ws.ID); t != "" {
					s.tab = t
				}
			}
			a.artWatch(ws.ID)
			a.artWorkspaceBound()
			a.c1ArtResume(id, ws.ID) // c1_art_session.go
		})
	}()
}

// artThreadShowsHidden is thread.metadata.showHiddenFiles.
func artThreadShowsHidden(t *api.Thread) bool {
	return sbThreadMeta(t).ShowHiddenFiles
}

// artThread is the thread the dock belongs to: the routed one, also while
// a split or side-chat pane builds with current swapped to its own thread —
// a file link clicked in a side chat bound the dock to the side chat, and
// once the pane's build restored current the dock waited on "Preparing
// workspace…" for good (Lifesign).
func (a *App) artThread() string {
	if a.routed != "" {
		return a.routed
	}
	return a.artOwner() // the thread, or a herdr pane (hd_art.go)
}

// artHealBinding rebinds a dock left bound to another thread than the one
// on screen once no bind is in flight; artA3BindRetry covers only the
// never-bound case, so any such mismatch used to be permanent.
func (a *App) artHealBinding() {
	s := a.artS()
	owner := a.artOwner()
	if !s.open || s.binding || owner == "" || (s.wsID != "" && s.threadID == owner) || (s.hd && s.hdErr != "") {
		return
	}
	if time.Since(s.bindTried) < artHealEvery {
		return
	}
	a.artBind(owner)
}

const artHealEvery = 1500 * time.Millisecond

// artReady is workspaceReady: bound, and bound for the thread on screen.
func (a *App) artReady() bool {
	s := a.artS()
	return s.wsID != "" && s.threadID == a.artOwner()
}

// artPoll refreshes the badge data (git status, file writes, preview
// status) every 10s while the dock is open, as the badge SWRs do.
func (a *App) artPoll() {
	s := a.artS()
	c := a.artCl()
	if c == nil || !s.open || !a.artReady() || s.polling || time.Now().Before(s.pollAt) {
		return
	}
	s.polling = true
	s.pollAt = time.Now().Add(artPollInterval)
	ws, th, repo := s.wsID, s.threadID, s.gitRepo(s.wsID)
	// The Commit tab, while it shows, asks for the status twice as often and
	// sets the badge too: the same git status need not run a third time.
	fresh := s.gitp.ws == ws && s.gitp.status != nil && time.Now().Before(s.gitp.statusAt.Add(time.Second))
	go func() {
		var g *api.ArtGitStatus
		var gerr error
		if !fresh {
			g, gerr = c.InRepo(repo).ArtGitStatus(a.ctx, ws, false)
		}
		var fw []json.RawMessage
		var ferr error
		if artIsHd(th) {
			ferr = errors.New("herdr") // the chat's own, artHdFrame
		} else {
			fw, ferr = c.ArtFileWrites(a.ctx, th)
		}
		pv, perr := c.ArtPreviewStatus(a.ctx, ws)
		a.update(func() {
			s.polling = false
			if s.wsID != ws {
				return
			}
			if g != nil && gerr == nil && s.gitRepo(ws) == repo {
				s.git = g
			}
			if ferr == nil {
				s.fileWrites = fw
			}
			if perr == nil && tsPreviewTakes(s.preview, pv) {
				s.preview = pv
			}
		})
	}()
}

// artRefreshBadges refetches the badges now (after a commit, stage, ...).
func (a *App) artRefreshBadges() {
	s := a.artS()
	s.pollAt = time.Time{}
}

func (s *artState) uncommitted() int {
	if s.git == nil {
		return 0
	}
	return len(s.git.Staged) + len(s.git.Unstaged)
}

// artBadge is the "99+"-capped count.
func artBadge(n int) string {
	if n > 99 {
		return "99+"
	}
	return itoa(n)
}

// ---- workspace lifecycle, fanned out to the tabs ----

// artWorkspaceBound runs once the dock is bound to a new workspace.
func (a *App) artWorkspaceBound() {
	s := a.artS()
	s.files.bind(a, s)
	s.gitp.bind(a, s)
	s.diff.bind(a, s)
	s.term.bind(a, s)
	s.brw.bind(a, s)
	s.ment.bind(a, s)
}

// artWorkspaceLeft runs before the dock leaves its workspace.
func (a *App) artWorkspaceLeft() {
	s := a.artS()
	if s.wsID == "" {
		return
	}
	a.artUnwatch()
	s.files.leave(a, s)
	s.gitp.leave(a, s)
	s.diff.leave(a, s)
	s.term.leave(a, s)
	s.brw.leave(a, s)
	s.ment.leave(a, s)
}

// artFileChanged is a /ws/workspace file_change event (already on the UI
// thread): every tab that shows workspace files hears it.
func (a *App) artFileChanged(path, event string) {
	s := a.artS()
	s.files.fileChanged(a, s, path, event)
	s.gitp.fileChanged(a, s, path, event)
	s.diff.fileChanged(a, s, path, event)
}
