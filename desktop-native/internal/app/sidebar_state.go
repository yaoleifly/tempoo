package app

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"sync"
	"time"
	"unsafe"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// sbState is the sidebar's own state: the persisted width, the caches the
// three modes build their rows from, the menus and confirms.
type sbState struct {
	shift  ux21Shift                // ux21_shift.go: clicks on rows that just slid in
	pers   sbPersonal               // sidebar_personal.go: Alma's own conversation, pinned on top
	sz     ux28Snooze               // ux28_snooze.go: snoozed threads
	bg     bgRunShelf               // ux_bg_runs.go: tucked metadata.personalRun sessions
	// rowUnder: the chat being drawn stands under a group's header
	// (sidebar_head.go), so its star takes the header's icon column.
	rowUnder bool

	foot   map[sbFootKey]*sbFootFit // sx_sidebar.go: the footers' pills, icons alone when they do not fit
	footIn *sbFootFit
	quota     quotaGlance     // quota_glance.go: what is left on each account, in the foot
	fresh     map[string]bool // sb_fresh.go: chats made by a project's +, untouched so far
	freshGone []string        // sb_fresh.go: untouched chats left mid-list, removed right after the list builds
	inited    bool

	toolGrants map[string]bool // chat_grants.go: chats with "Allow in This Chat" standing
	// chat_grants.go: the permission modes of the chats with their own (nil:
	// this server knows none), that of all others ("": this server has no
	// such setting), which chats' tools ask at all as far as asked, and a
	// count of the changes made here.
	toolModes   map[string]string
	toolDefault string
	toolAsks    map[string]bool
	toolModeGen int

	// The thread lists' sliding selections (mg_glide.go), one a mode: the
	// modes cross-fade, built together. glideIn is the one whose list is
	// building its rows.
	glide, gtdGlide, projGlide, smartGlide navGlide
	glideIn                    *navGlide

	// width is settings.ui.sidebarWidth (200–500); resizing drags it.
	width        float32
	widthSaved   float32
	resizing     bool
	resizeFrom   float32
	resizeMoved  float32
	lastHandleAt time.Time

	// ver bumps on every local change the caches read (favorite, status,
	// labels, pins), with the thread slice's identity.
	ver int

	// Simple: the visible threads, as indices into a.threads.
	visKey sbVisKey
	vis    []int
	bgKey  sbListKey
	bgVis  []*api.Thread
	arKey  sbListKey
	arVis  []*api.Thread

	// External chats: the list is refetched when the toggle changes.
	extSeen bool

	// Projects and labels from the server.
	workspaces []api.Workspace
	wsAsked    bool
	wsLoaded   bool
	lp         uiSPage // the label list and LabelDialog (settings' own)

	// Project mode.
	projCollapsed map[string]bool
	projRevealed  map[string]bool
	projFilter    map[string]uint8 // sb_filter.go: by project id
	projIdleShown bool             // the empty projects' fold is open (ux25_idleproj.go)
	// revealID is a thread to show in the Projects tree on the next build (sb_reveal.go).
	revealID     string
	revealProj   string // the same for a project's header, by id
	pinnedClosed bool
	projKey      sbProjKey
	projItems    []sbProjItem
	projLead     int // leading scrollable top-section rows before projItems
	projList     ui.ListState
	proj         sbProjState
	// Cached Stage-A project grouping & per-group emitted items (independent of
	// a.current) so switching active threads only re-emits the 0–2 affected
	// project groups instead of re-grouping & re-sorting all threads.
	projBaseKey       sbProjKey
	projBaseGroups    []sbProjGroup
	projBaseUpdated   map[int]int64
	projBaseMerged    map[string]bool
	projBaseIdleN     int
	projBaseIdleFrom  int
	projBaseRecentN   int
	projBaseTotal     int
	projBaseProjects  int
	projGroupItems    [][]sbProjItem
	projGroupOfThread map[string]int
	projLastCurrent   string
	projHasBase       bool

	// GTD mode.
	gtdOpen     map[string]bool // gtdSidebarSections: true = open
	gtdMore     map[string]bool
	gtdKey      sbProjKey
	gtdItems    []sbGtdItem
	gtdLead     int     // leading scrollable top-section rows before gtdItems
	gtdLeadH    float32 // measured height of the leading top-section row
	gtdList     ui.ListState
	gtdRev      int
	gtdDragAll       bool                 // a conversation drags: every status shows, empty ones too, to drop it on
	gtdLinger        int                  // frames the empty statuses stay past a drag
	gtdInProgressLive bool                // in_progress has live running/active-lead threads (auto-opens unless explicitly closed)
	gtdLabels        []api.UISThreadLabel // the labels the items were built from
	gtdFlat     []int                // the shown rows' threads, for Shift ranges
	gtdMenu     *sbGtdMenuState
	gtdMenuLast sbGtdMenuState
	gtdMenuPres presence
	settingsVer int

	// Smart classification mode (sidebar_smart.go).
	smart sbSmartState

	// Menus and confirms.
	menu       *sbMenuState
	menuShown  sbMenuState
	menuPres   presence
	subOpen    string // the open submenu: "pin", "status", "labels"
	menuFocus  string // ux20_menukeys.go: the menu item the keyboard focuses next
	revealed   string // the open thread the list last scrolled to (ux20RevealCurrent)
	subFocus   bool   // ux20_menukeys.go: the open submenu's first item takes the focus
	delID      string
	delSkip    bool // the delete confirm's "Don't ask again" (sb_delskip.go)
	delShown   string
	delPres    presence
	batch      bool
	batchPres  presence
	wsDel      *api.Workspace
	wsDelShown api.Workspace
	wsDelCount int
	wsDelPres  presence
	wsMenu     *sbWsMenuState
	wsMenuPres presence
	undo       *sbUndoEntry
	undoSeq    int
	gtdArchive sbGtdArchiveConfirm
	wsMenuLast sbWsMenuState

	// Thread groups (sb_groups.go): collapsed group IDs, Simple mode items,
	// group header context menu, and New/Rename group modal.
	collapsedGroups map[string]bool
	simpleItems     []sbSimpleItem
	simpleLead      int // leading scrollable top-section rows before simpleItems/rows
	// The arrays threadListView builds its rows in, kept from frame to
	// frame (sidebar.go): written over in place by the next build.
	flatBuf  []lgFlatRow
	itemsBuf []sbSimpleItem
	groupMenu       *sbGroupMenuState
	groupMenuShown  sbGroupMenuState
	groupMenuPres   presence
	groupDlg        *sbGroupDialogState
	groupDlgShown   sbGroupDialogState
	groupDlgPres    presence

	fv          sbFrameVals
	teamHosting bool // GET /api/team/status: mode host and running
	renameFocus bool
	// renameFor and renameOrig are the row being renamed and its text when
	// the input opened: leaving that text as it was keeps the title, even
	// one that arrived while the input was open (T3Code #35174).
	renameFor, renameOrig string

	// The rows' motion: ghosts, stagger, fades, the highlight.
	mo sbMotion

	// Selection mode's Shift-click anchor and Cmd-click guard.
	selAnchor          any
	selFromX, selFromY float32
	selFromAt          time.Time
	// The double-click rename guard: the row a first click activated.
	clickID string
	clickAt time.Time
}

type sbVisKey struct {
	ptr      unsafe.Pointer
	n        int
	ver      int
	g        int    // the ghosts' version
	arc      bool   // ux38: archived threads left out
	sc       string // ux39: the projects the list keeps to
	cur      string // ux39: the open thread, which a scope keeps
	po       bool   // no card for Alma (persCardOff): her thread is a row
	botsPtr  unsafe.Pointer
	botsN    int
	roomsPtr unsafe.Pointer
	roomsN   int
}

type sbListKey struct {
	ptr unsafe.Pointer
	n   int
	ver int
	g   int
}

type sbProjKey struct {
	vis      sbVisKey
	ws       int
	labels   int
	current  string
	settings int
	rev      int
	leadVer  int
	minute   int64
	filt     uint64 // sb_filter.go
}

// sbInit seeds the maps once.
func (a *App) sbInit() {
	s := &a.sb
	if s.inited {
		return
	}
	s.inited = true
	s.width = 256
	s.projCollapsed = map[string]bool{}
	s.projRevealed = map[string]bool{}
	s.gtdOpen = map[string]bool{}
	s.gtdMore = map[string]bool{}
	s.extSeen = a.showExternal
	// The renderer's lists are virtualized by scrollTop: rows coming or
	// going above leave the offset where it is (a new chat shows at the
	// top), rather than following the row at the top.
	a.threadList.KeepOffset = true
	s.projList.KeepOffset = true
	a.threadList.Key = func(i int) any {
		if lead := a.sb.simpleLead; lead > 0 {
			if i == 0 {
				return "sb-simple-top"
			}
			i -= lead
		}
		if items := a.sb.simpleItems; i >= 0 && i < len(items) {
			return items[i].key
		}
		if rows := a.sb.mo.shown; i >= 0 && i < len(rows) {
			if t := a.sbThread(rows[i]); t != nil {
				return t.ID
			}
		}
		return i
	}
	s.projList.Key = func(i int) any {
		if lead := a.sb.projLead; lead > 0 {
			if i == 0 {
				return "sb-proj-top"
			}
			i -= lead
		}
		if i >= 0 && i < len(a.sb.projItems) {
			return a.sb.projItems[i].key
		}
		return i
	}
	s.gtdList.Key = func(i int) any {
		if lead := a.sb.gtdLead; lead > 0 {
			if i == 0 {
				return "sb-gtd-top"
			}
			i -= lead
		}
		if i >= 0 && i < len(a.sb.gtdItems) {
			return a.sb.gtdItems[i].key
		}
		return i
	}
	s.smart.list.KeepOffset = true
	s.smart.list.Key = func(i int) any {
		if lead := a.sb.smart.lead; lead > 0 {
			if i == 0 {
				return "sb-smart-top"
			}
			i -= lead
		}
		if i >= 0 && i < len(a.sb.smart.items) {
			return a.sb.smart.items[i].key
		}
		return i
	}
}

// sbTouch invalidates the caches after a local change to a thread.
func (a *App) sbTouch() { a.sb.ver++ }

func (a *App) sbVisKeyNow() sbVisKey {
	k := sbVisKey{
		n: len(a.threads), ver: a.sb.ver, g: a.sb.mo.gver,
		arc: a.ux38Hides(), sc: a.ux39ScopeKey(), po: a.persCardOff(),
		botsN: len(a.bots.bots), roomsN: len(a.bots.rooms),
	}
	if k.sc != "" {
		k.cur = a.current
	}
	if len(a.threads) > 0 {
		k.ptr = unsafe.Pointer(&a.threads[0])
	}
	if len(a.bots.bots) > 0 {
		k.botsPtr = unsafe.Pointer(&a.bots.bots[0])
	}
	if len(a.bots.rooms) > 0 {
		k.roomsPtr = unsafe.Pointer(&a.bots.rooms[0])
	}
	return k
}

func (a *App) sbListKeyNow(withGhosts bool) sbListKey {
	k := sbListKey{n: len(a.threads), ver: a.sb.ver}
	if withGhosts {
		k.g = a.sb.mo.gver
	}
	if len(a.threads) > 0 {
		k.ptr = unsafe.Pointer(&a.threads[0])
	}
	return k
}

// sbVisible returns the visible threads as indices into a.threads,
// rebuilt only when the slice or a local change says so.
func (a *App) sbVisible() []int {
	k := a.sbVisKeyNow()
	if k == a.sb.visKey && a.sb.vis != nil {
		return a.sb.vis
	}
	a.sb.visKey = k
	out := a.sb.vis[:0]
	now := time.Now()
	a.ux28Scan(now)
	arc, scope := a.ux38Hides(), k.sc
	a.sb.pers.ti = -1
	for i := range a.threads {
		t := &a.threads[i]
		if hiddenFromThreadList(*t) || a.sb.mo.smoked[t.ID] || ux28Snoozed(t, now) || arc && ux38Archived(t) || bgRunTucked(t) || a.ux39Out(t, scope) {
			continue
		}
		if t.ID == a.sb.pers.id && t.ID != "" && !k.po {
			a.sb.pers.ti = i // the card on top shows it (sidebar_personal.go)
			continue
		}
		if a.sbBotCardThread(t.ID) {
			continue // listed under Bots / Rooms above the chat list
		}
		out = append(out, i)
	}
	if out == nil {
		out = []int{}
	}
	a.sb.vis = out
	a.sbMotionDiff(out)
	if k.g != a.sb.mo.gver {
		a.sb.visKey.g = a.sb.mo.gver
	}
	return out
}

// sbFrame runs once a frame before the sidebar builds: the settings it
// follows and the external-chats toggle.
func (a *App) sbFrame() {
	a.sbInit()
	s := &a.sb
	if s.extSeen != a.showExternal {
		s.extSeen = a.showExternal
		a.sbFetchThreads()
	}
	if !s.wsAsked && a.client != nil && a.connected {
		s.wsAsked = true
		a.sbFetchWorkspaces()
		a.uiSFetchLabels(&s.lp.labels)
		a.sbFetchTeam()
		a.sbFetchPluginUpdates()
	}
	a.sbPersonalFetch() // sidebar_personal.go
}

// sbFetchTeam reads whether this app hosts a running team (the Share
// with team item shows only then).
func (a *App) sbFetchTeam() {
	c := a.client
	if c == nil {
		return
	}
	go func() {
		st, err := c.TeamStatus(a.ctx)
		if err != nil || st == nil {
			return
		}
		on := st.Mode == "host" && st.Host.Running
		a.update(func() { a.sb.teamHosting = on })
	}()
}

// sbApplySettings reads the sidebar's keys from the settings tree (on
// every load and settings broadcast).
func (a *App) sbApplySettings(tree map[string]any) {
	a.sbInit()
	s := &a.sb
	u, _ := tree["ui"].(map[string]any)
	if u == nil {
		return
	}
	if w, ok := u["sidebarWidth"].(float64); ok && !s.resizing {
		s.width = sbClampW(float32(w))
		s.widthSaved = s.width
	}
	if m, ok := u["projectSidebarSections"].(map[string]any); ok {
		s.projCollapsed = map[string]bool{}
		for k, v := range m {
			if b, _ := v.(bool); b {
				s.projCollapsed[k] = true
			}
		}
	}
	if m, ok := u["gtdSidebarSections"].(map[string]any); ok {
		s.gtdOpen = map[string]bool{}
		for k, v := range m {
			switch v := v.(type) {
			case bool:
				s.gtdOpen[k] = v
			case map[string]any:
				for id, lv := range v {
					if b, _ := lv.(bool); b {
						s.gtdOpen["label:"+id] = true
					}
				}
			}
		}
	}
	s.settingsVer++
	if s.proj.pluginAsked {
		a.sbFetchPluginUpdates()
	}
	s.proj.pluginAsked = true
}

func sbClampW(w float32) float32 { return min(max(w, sbMinW()), 500) }

// sbMinW is the narrowest sidebar: 200, or on macOS as wide as the
// traffic lights and the whole cluster after them with its margin, so the
// new-chat pen never lands past the hairline over the chat. macOS 26's
// larger traffic lights pushed it there at 200 (Discord: 奕枢).
func sbMinW() float32 {
	if gwmGOOS != "darwin" || w3On() {
		return 200
	}
	return max(200, float32(math.Ceil(float64(sbClusterRestClosed()+sbClusterW+sbClusterEndPad))))
}

// sbUI is the settings.ui the sidebar reads: this computer's, or on a
// remote chat its host's sidebar keys (rcHostUIKeys; nil until read).
func (a *App) sbUI() map[string]any {
	if a.rcRemote() {
		return a.rc.ui
	}
	u, _ := a.settingsTree["ui"].(map[string]any)
	return u
}

// sbSaveUI writes keys under settings.ui, over the whole ui object as the
// renderer's updateSettings({ui: {...settings.ui, k: v}}) does.
//
// On a remote chat the host's sidebar keys go to the host, and only
// those keys: the server deep-merges, and the whole ui sent there was
// this computer's, laid over the host's own. The window's keys (the
// sidebar's width) stay this computer's.
func (a *App) sbSaveUI(kv map[string]any) {
	if a.rcRemote() {
		a.rcSaveHostUI(kv)
		return
	}
	a.sbSaveLocalUI(kv)
}

// sbSaveLocalUI is sbSaveUI on this computer's settings, whichever chat
// is open.
func (a *App) sbSaveLocalUI(kv map[string]any) {
	u := map[string]any{}
	if cur, ok := a.localTree()["ui"].(map[string]any); ok {
		for k, v := range cur {
			u[k] = v
		}
	}
	for k, v := range kv {
		u[k] = v
	}
	a.localTreeSet("ui", u)
	write := a.settingsWrite(map[string]any{"ui": u})
	if write == nil {
		return
	}
	go func() {
		if err := write(); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// rcSaveHostUI is sbSaveUI on a remote chat.
func (a *App) rcSaveHostUI(kv map[string]any) {
	host, local := map[string]any{}, map[string]any{}
	for k, v := range kv {
		if rcHostUIKey(k) {
			host[k] = v
		} else {
			local[k] = v
		}
	}
	if len(local) > 0 {
		a.rc.parent.sbSaveUI(local)
	}
	if len(host) == 0 {
		return
	}
	if a.rc.ui == nil {
		a.rc.ui = map[string]any{}
	}
	for k, v := range host {
		a.rc.ui[k] = v
	}
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.UpdateSettings(a.ctx, map[string]any{"ui": host}); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// sbFetchThreads refetches the list honoring the external-chats toggle.
func (a *App) sbFetchThreads() {
	c := a.client
	if c == nil {
		return
	}
	ext, asked := a.showExternal, time.Now()
	go func() {
		ts, err := c.Threads(a.ctx, ext)
		a.update(func() {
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
			a.threads = live
			a.threadsReady = true
			a.ux25SettleLoaded() // ux25_autosettle.go
			a.rsApplyReadAt(live) // rs_readsync.go
		})
	}()
}

// sbWorkspaceEvent reports a socket event after which the sidebar's
// projects are read again: a project created by `alma project create`
// showed only after a restart (Discord: Lifesign).
func sbWorkspaceEvent(t string) bool {
	switch t {
	case "workspace_created", "workspace_updated", "workspace_deleted":
		return true
	}
	return false
}

func (a *App) sbFetchWorkspaces() { a.sbFetchWorkspacesThen(nil) }

// sbFetchWorkspacesThen runs then, when given, once the list has come.
func (a *App) sbFetchWorkspacesThen(then func()) {
	c := a.client
	if c == nil {
		return
	}
	go func() {
		ws, err := c.Workspaces(a.ctx, true, true)
		if err != nil {
			a.update(func() {
				a.openPath.mu.Lock()
				a.openPath.wsAsking = false
				a.openPath.mu.Unlock()
			})
			return
		}
		a.update(func() {
			a.sb.workspaces = ws
			a.sb.wsLoaded = true
			a.sbTouch()
			a.openPath.mu.Lock()
			a.openPath.wsAsking = false
			a.openPath.mu.Unlock()
			a.openPathFlush()
			if then != nil {
				then()
			}
		})
	}()
}

// ---- thread metadata ----

// sbMeta is the part of ChatThreadMetadata the sidebar reads.
type sbMeta struct {
	GtdStatus  string   `json:"gtdStatus"`
	LabelIDs   []string `json:"labelIds"`
	TeamShared any      `json:"teamShared"`
	AutoTodo   *struct {
		What string `json:"what"`
	} `json:"autoTodo"`
	ConversationEnd any            `json:"lastConversationTime"`
	AutoSettleOff   bool           `json:"autoSettleOff"`   // ux25_autosettle.go
	ThreadGroup     *sbThreadGroup `json:"threadGroup"`     // sb_groups.go
	IsCron          bool           `json:"isCron"`          // sidebar_menu.go
	ShowHiddenFiles bool           `json:"showHiddenFiles"` // artifacts_state.go

	hasTeamChannel      bool
	hasBotLane          bool // a bot room member's hidden thread
	hasAgentSide        bool // a side chat about a coding agent's session
	isCronTruthy        bool
	hasPersonalRun      bool
	personalRunFollowUp bool
	personalRunDispatch bool
	snoozedUntil        time.Time
	snoozeReason        string
	BotDm               string         // the bot whose chat it is or was (bots_new_chat.go)
	CronFor             string         // the conversation a routine's run belongs to (cron_postback.go)
	CronFollowUp        bool           // a routine's run the person wrote in: listed (X: @bxgz233)
	chatWindows         map[string]any // read only: chatview_gauge_chatwin.go
}

var (
	jsonNullBytes  = []byte("null")
	jsonFalseBytes = []byte("false")
	jsonZeroBytes  = []byte("0")
	jsonEmptyStr   = []byte(`""`)
)

var sbThreadMetaCache = struct {
	sync.RWMutex
	m map[string]sbMeta
}{m: map[string]sbMeta{}}

func sbThreadMeta(t *api.Thread) sbMeta {
	if t == nil || len(t.Metadata) == 0 {
		return sbMeta{GtdStatus: "inbox"}
	}
	sbThreadMetaCache.RLock()
	m, ok := sbThreadMetaCache.m[string(t.Metadata)]
	sbThreadMetaCache.RUnlock()
	if ok {
		return m
	}
	var raw struct {
		GtdStatus  string   `json:"gtdStatus"`
		LabelIDs   []string `json:"labelIds"`
		TeamShared any      `json:"teamShared"`
		AutoTodo   *struct {
			What string `json:"what"`
		} `json:"autoTodo"`
		ConversationEnd any             `json:"lastConversationTime"`
		AutoSettleOff   bool            `json:"autoSettleOff"`
		ThreadGroup     *sbThreadGroup  `json:"threadGroup"`
		IsCron          any             `json:"isCron"`
		CronFor         any             `json:"cronFor"`
		CronFollowUp    any             `json:"cronFollowUp"`
		ShowHiddenFiles bool            `json:"showHiddenFiles"`
		TeamChannel     json.RawMessage `json:"teamChannel"`
		BotLane         json.RawMessage `json:"botLane"`
		SideChat        json.RawMessage `json:"sideChat"`
		PersonalRun     json.RawMessage `json:"personalRun"`
		SnoozedUntil    string          `json:"snoozedUntil"`
		SnoozeReason    string          `json:"snoozeReason"`
		BotDm           json.RawMessage `json:"botDm"`
		ContextWindows  json.RawMessage `json:"contextWindows"`
	}
	err := json.Unmarshal(t.Metadata, &raw)
	m = sbMeta{
		GtdStatus:       raw.GtdStatus,
		LabelIDs:        raw.LabelIDs,
		TeamShared:      raw.TeamShared,
		AutoTodo:        raw.AutoTodo,
		ConversationEnd: raw.ConversationEnd,
		AutoSettleOff:   raw.AutoSettleOff,
		ThreadGroup:     raw.ThreadGroup,
		ShowHiddenFiles: raw.ShowHiddenFiles,
	}
	if b, ok := raw.IsCron.(bool); ok {
		m.IsCron = b
	}
	if id, ok := raw.CronFor.(string); ok && m.IsCron {
		m.CronFor = id
	}
	m.CronFollowUp = m.IsCron && raw.CronFollowUp == true
	if err == nil {
		switch v := raw.IsCron.(type) {
		case nil:
		case bool:
			m.isCronTruthy = v
		case string:
			m.isCronTruthy = v != ""
		case float64:
			m.isCronTruthy = v != 0
		default:
			m.isCronTruthy = true
		}
		if len(raw.BotDm) > 0 {
			var dm struct {
				BotID string `json:"botId"`
			}
			_ = json.Unmarshal(raw.BotDm, &dm)
			m.BotDm = dm.BotID
		}
		if len(raw.ContextWindows) > 0 {
			var windows map[string]any // not &m: a cached read would put m on the heap
			_ = json.Unmarshal(raw.ContextWindows, &windows)
			m.chatWindows = windows
		}
		if tc := bytes.TrimSpace(raw.TeamChannel); len(tc) > 0 && !bytes.Equal(tc, jsonNullBytes) && !bytes.Equal(tc, jsonFalseBytes) {
			m.hasTeamChannel = true
		}
		if bl := bytes.TrimSpace(raw.BotLane); len(bl) > 0 && !bytes.Equal(bl, jsonNullBytes) {
			m.hasBotLane = true
		}
		if sc := bytes.TrimSpace(raw.SideChat); len(sc) > 0 && !bytes.Equal(sc, jsonNullBytes) {
			m.hasAgentSide = true
		}
		if prRaw := bytes.TrimSpace(raw.PersonalRun); len(prRaw) > 0 &&
			!bytes.Equal(prRaw, jsonNullBytes) &&
			!bytes.Equal(prRaw, jsonFalseBytes) &&
			!bytes.Equal(prRaw, jsonZeroBytes) &&
			!bytes.Equal(prRaw, jsonEmptyStr) {
			m.hasPersonalRun = true
			if prRaw[0] == '{' {
				var pr struct {
					Kind          string `json:"kind"`
					HerdrFollowUp bool   `json:"herdrFollowUp"`
				}
				if json.Unmarshal(prRaw, &pr) == nil {
					m.personalRunFollowUp = pr.HerdrFollowUp
					m.personalRunDispatch = pr.Kind == "dispatch"
				}
			}
		}
		if raw.SnoozedUntil != "" {
			if u, parseErr := time.Parse(time.RFC3339, raw.SnoozedUntil); parseErr == nil {
				m.snoozedUntil = u
			}
		}
		m.snoozeReason = raw.SnoozeReason
	}
	if m.GtdStatus == "" {
		m.GtdStatus = "inbox"
	}
	sbThreadMetaCache.Lock()
	if len(sbThreadMetaCache.m) >= 4096 {
		clear(sbThreadMetaCache.m)
	}
	sbThreadMetaCache.m[string(t.Metadata)] = m
	sbThreadMetaCache.Unlock()
	return m
}

// sbPatchMeta merges fields into a thread's metadata, locally and on the
// server. When gtdStatus transitions to/from done or archived on a Lead
// parent, its Lead descendants update optimistically in memory to match the
// server's transactional cascade/restore (X: @CaptainXTop).
func (a *App) sbPatchMeta(id string, fields map[string]any) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	prevStatus := sbThreadMeta(t).GtdStatus
	m := map[string]any{}
	if len(t.Metadata) > 0 {
		_ = json.Unmarshal(t.Metadata, &m)
	}
	if ns, ok := fields["gtdStatus"].(string); ok && ns != "" && ns != prevStatus {
		if _, has := fields["leadStatusCascade"]; !has {
			delete(m, "leadStatusCascade")
		}
	}
	for k, v := range fields {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	b, _ := json.Marshal(m)
	t.Metadata = b
	if ns, ok := fields["gtdStatus"].(string); ok && ns != "" && ns != prevStatus {
		a.sbApplyLocalLeadCascade(id, prevStatus, ns)
	}
	a.sbTouch()
	// Send explicit nil keys on the wire so server metadata merge deletes them
	// (e.g. archivedFrom: null, leadStatusCascade: null).
	wire := map[string]any{}
	for k, v := range m {
		wire[k] = v
	}
	for k, v := range fields {
		if v == nil {
			wire[k] = nil
		}
	}
	a.sbUpdateThread(id, map[string]any{"metadata": wire, "skipUpdatedAt": true})
}

// sbLeadDescendants BFS-collects Alma Lead descendants of parentID from live
// leadHub entries and persisted metadata.leadParentId (cycle-safe, max depth 8).
func (a *App) sbLeadDescendants(parentID string) []string {
	if parentID == "" {
		return nil
	}
	parentOf := a.sbLeadParentMap()
	if len(parentOf) == 0 {
		return nil
	}
	kidsOf := map[string][]string{}
	for cid, pid := range parentOf {
		kidsOf[pid] = append(kidsOf[pid], cid)
	}
	type item struct {
		id    string
		depth int
	}
	seen := map[string]bool{parentID: true}
	var out []string
	queue := []item{{id: parentID, depth: 0}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= 8 {
			continue
		}
		for _, cid := range kidsOf[cur.id] {
			if cid == "" || seen[cid] {
				continue
			}
			seen[cid] = true
			out = append(out, cid)
			queue = append(queue, item{id: cid, depth: cur.depth + 1})
		}
	}
	return out
}

// sbApplyLocalLeadCascade optimistically mirrors the server's parent->child
// done/archived cascade and Undo/Unarchive restore in a.threads without firing
// extra PUTs (the parent's PUT cascades atomically on the server and broadcasts
// thread_updated for every changed child).
func (a *App) sbApplyLocalLeadCascade(parentID, prevStatus, newStatus string) {
	if parentID == "" || prevStatus == newStatus {
		return
	}
	kids := a.sbLeadDescendants(parentID)
	if len(kids) == 0 {
		return
	}
	if newStatus == "done" || newStatus == "archived" {
		for _, cid := range kids {
			ct := a.threadByID(cid)
			if ct == nil {
				continue
			}
			cs := sbThreadMeta(ct).GtdStatus
			if newStatus == "done" {
				if cs == "done" || cs == "archived" {
					continue
				}
			} else {
				if cs == "archived" || ct.IsGenerating || a.generating[cid] {
					continue
				}
			}
			cm := map[string]any{}
			if len(ct.Metadata) > 0 {
				_ = json.Unmarshal(ct.Metadata, &cm)
			}
			cm["gtdStatus"] = newStatus
			cm["leadStatusCascade"] = map[string]any{"by": parentID, "to": newStatus, "from": cs}
			if newStatus == "archived" {
				cm["archivedFrom"] = cs
			}
			if b, err := json.Marshal(cm); err == nil {
				ct.Metadata = b
			}
		}
		return
	}
	restoringDone := prevStatus == "done" && newStatus != "done" && newStatus != "archived"
	restoringArchived := prevStatus == "archived" && newStatus != "archived"
	if !restoringDone && !restoringArchived {
		return
	}
	for _, cid := range kids {
		ct := a.threadByID(cid)
		if ct == nil || sbThreadMeta(ct).GtdStatus != prevStatus {
			continue
		}
		cm := map[string]any{}
		if len(ct.Metadata) > 0 {
			_ = json.Unmarshal(ct.Metadata, &cm)
		}
		cas, _ := cm["leadStatusCascade"].(map[string]any)
		if cas == nil {
			continue
		}
		by, _ := cas["by"].(string)
		to, _ := cas["to"].(string)
		from, _ := cas["from"].(string)
		if by != parentID || to != prevStatus {
			continue
		}
		if from == "" || from == prevStatus {
			from = "inbox"
		}
		cm["gtdStatus"] = from
		delete(cm, "leadStatusCascade")
		if prevStatus == "archived" {
			delete(cm, "archivedFrom")
		}
		if b, err := json.Marshal(cm); err == nil {
			ct.Metadata = b
		}
	}
}

// sbUpdateThread PUTs a patch, refetching the list when it fails.
func (a *App) sbUpdateThread(id string, patch map[string]any) {
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if _, err := c.UpdateThread(a.ctx, id, patch); err != nil {
			a.update(func() {
				a.showError(err.Error())
				a.fetchThreads()
			})
		}
	}()
}

// sbToggleFavorite is handleFavoriteToggle: unfavoriting also unpins.
func (a *App) sbToggleFavorite(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	fav := !t.IsFavorited
	t.IsFavorited = fav
	patch := map[string]any{"isFavorited": fav, "skipUpdatedAt": true}
	if !fav {
		t.IsFavoritePinned, t.FavoritePinnedOrder = false, nil
		patch["isFavoritePinned"] = false
		patch["favoritePinnedOrder"] = nil
	}
	a.sbTouch()
	a.sbUpdateThread(id, patch)
}

// sbToggleFavoritePin is handleFavoritePinToggle.
func (a *App) sbToggleFavoritePin(id string) {
	t := a.threadByID(id)
	if t == nil || !t.IsFavorited {
		return
	}
	pin := !t.IsFavoritePinned
	var order any
	if pin {
		mx := 0.0
		for i := range a.threads {
			if o := a.threads[i].FavoritePinnedOrder; a.threads[i].IsFavoritePinned && o != nil && *o > mx {
				mx = *o
			}
		}
		v := mx + 1
		t.FavoritePinnedOrder = &v
		order = v
	} else {
		t.FavoritePinnedOrder = nil
	}
	t.IsFavoritePinned = pin
	a.sbTouch()
	a.sbUpdateThread(id, map[string]any{"isFavoritePinned": pin, "favoritePinnedOrder": order, "skipUpdatedAt": true})
}

// sbPinned returns the sidebar-pinned threads by slot (1–3).
func (a *App) sbPinned() [3]*api.Thread {
	var out [3]*api.Thread
	for _, i := range a.sbVisible() {
		t := &a.threads[i]
		if t.SidebarPinSlot != nil && *t.SidebarPinSlot >= 1 && *t.SidebarPinSlot <= 3 {
			out[*t.SidebarPinSlot-1] = t
		}
	}
	return out
}

// sbSetPin pins id into slot (0 unpins), moving any thread out of it.
func (a *App) sbSetPin(id string, slot int) {
	for i := range a.threads {
		t := &a.threads[i]
		if t.SidebarPinSlot != nil && (t.ID == id || slot > 0 && *t.SidebarPinSlot == slot) {
			t.SidebarPinSlot = nil
		}
	}
	var sp *int
	if slot > 0 {
		v := slot
		sp = &v
		if t := a.threadByID(id); t != nil {
			t.SidebarPinSlot = &v
		}
	}
	a.sbTouch()
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.SetSidebarPin(a.ctx, id, sp); err != nil {
			a.update(func() { a.showError(err.Error()); a.fetchThreads() })
		}
	}()
}

// sbFreePinSlot returns the first empty slot, 0 when all three are taken.
func (a *App) sbFreePinSlot() int {
	p := a.sbPinned()
	for i, t := range p {
		if t == nil {
			return i + 1
		}
	}
	return 0
}

// sbNavigateRelative is app:nextThread / app:previousThread (Ctrl+Tab):
// through the visible list with wrap-around, agents too.
func (a *App) sbNavigateRelative(dir int) {
	if a.ux3Step(dir) { // ux3_jump.go
		return
	}
	vis := a.sbVisible()
	if len(vis) == 0 {
		return
	}
	cur := -1
	for k, i := range vis {
		if a.threads[i].ID == a.current {
			cur = k
			break
		}
	}
	if cur < 0 {
		a.navigate(a.threads[vis[0]].ID)
		return
	}
	n := (cur + dir + len(vis)) % len(vis)
	a.navigate(a.threads[vis[n]].ID)
}

// sbSortedLabels returns the labels in their sortOrder.
func (a *App) sbSortedLabels() []api.UISThreadLabel {
	l := a.sb.lp.labels.list
	if sort.SliceIsSorted(l, func(i, j int) bool { return l[i].SortOrder < l[j].SortOrder }) {
		return l
	}
	out := append([]api.UISThreadLabel(nil), l...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].SortOrder < out[j].SortOrder })
	return out
}
