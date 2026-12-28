package app

// The herdr chat pane's state: one ChatStore for the selected pane (the
// origin's useChat), and per pane what its React components keep in
// useState and useRef. Background work (useEffect + async loops) runs as
// hdcEffect goroutines, restarted when their dependencies change.

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

type hdcState struct {
	key   string
	quote hdcQuoteSel // hdc_quote.go: the selection's Quote pill
	store *herdr.ChatStore
	// ux57: the stores of the panes last left, stopped, newest last. Going
	// back to one shows its chat at once, where it was read, and catches up
	// from there, rather than a spinner and a fresh load at the bottom.
	kept    []*herdr.ChatStore
	paneSeq uint64
	panes   map[string]*hdcPaneSt
	// drafts: the composer's text and attachments, per host:pane.
	drafts map[string]*hdcDraft
	// draftProbe caches disk-checked empty keys so sidebar rows don't re-read prefs every frame.
	draftProbe map[string]bool
	// handedSending names the pending sending item id already risen into view
	// on the lazy worktree page, per host:pane, so handover does not animate it twice.
	handedSending map[string]string
	// handedCard is the steps under that message on the page, which fade
	// out in the chat (hdcHandedCard).
	handedCard map[string]*hdcHandedSteps
	// colW is how wide the chat last was with the pane to itself, and
	// colMain the main area then: what one just opened is laid out for till
	// it is measured (paneHdcColWidths).
	colW, colMain float32
	// rewind: the Rewind dialog (hdc_rewind.go).
	rewind hdcRewindSt
	// msgMenu: the per-message "More" menu (hdc_msgmenu.go).
	msgMenu hdcMsgMenuSt
	// upd_restore.go: one-shot mode ("chat" or "screen") to apply when the
	// restored pane initializes in hdcSync.
	restoreModeKey, restoreMode string
}

var (
	hdcStatesMu sync.Mutex
	hdcStates   = map[*App]*hdcState{}
)

func (a *App) hdcSt() *hdcState {
	hdcStatesMu.Lock()
	defer hdcStatesMu.Unlock()
	s := hdcStates[a]
	if s == nil {
		s = &hdcState{panes: map[string]*hdcPaneSt{}, drafts: map[string]*hdcDraft{}}
		hdcStates[a] = s
	}
	return s
}

// hdcEffect is a useEffect with an async body: run again, after the old
// one is cancelled, whenever dep changes.
type hdcEffect struct {
	dep    string
	cancel context.CancelFunc
}

type hdcPaneSt struct {
	key string
	// superseded is hdcSupersededNotices' last answer, for the items
	// supersededKey names.
	superseded    map[string]bool
	supersededKey string

	sel *hdcSel
	// readOnly is true for an archived chat's read-only history preview
	// (hdc_archive_preview.go): tools stay collapsed by default, mutating
	// actions and composer controls stay hidden, and subagents load via
	// /api/herdr/archive/subagent without polling.
	readOnly  bool
	archiveID string
	// chatH: the chat column's height last frame, which a long question's
	// choices scroll within half of (hdcPromptBanner).
	chatH float32
	// sentFiles: the files `alma send` gave the user (hdc_filecards.go), so a
	// reply naming one again adds no second card.
	sentFiles map[string]bool
	// pendingCalls: the chat's tool calls still waiting (herdr.PendingCalls),
	// set by the chat view while a question is up; the prompt banner's
	// reads, off the UI thread, put the question in their words.
	pendingCalls atomic.Pointer[[]herdr.ToolCall]
	// scrolled is the list readPrompt last read, with the rows of it the
	// terminal scrolled out of sight (herdr.MergeScrolled).
	scrollMu   sync.Mutex
	scrolled   *herdr.PendingPrompt
	pendingKey string
	// subCalls: the running subagents' waiting calls, fetched while the
	// question on screen is in no call's words (hdcPendingCalls).
	subCalls  []herdr.ToolCall
	chatCalls []herdr.ToolCall
	out       outPanelSt // out_panel.go
	outSub    *hdcOutSub // out_panel.go: the subagent the Outputs panel shows
	swarm     hdcSwarmSt // hdc_swarm.go
	board     hdcBoardSt // bd_chatlink.go: the card the chat works on

	mode          string // "" (the default for the pane), "chat" or "screen"
	menuOpen      bool
	menuPres      presence
	permPop       cmpHover
	og            hdOgPaneSt // hd_ongoing.go: the goal and loop's card and editor
	ss            hdcSsSt    // hdc_sched_send.go: the scheduled send just set or taken off here
	seen          string
	modeFade      float32
	shown         string // the mode on screen, which crossfades to the chosen one
	screenFocused string // the pane whose screen took the focus on showing (ScreenView autoFocus)
	fadeOut       bool

	scroll    ui.ScrollState
	following bool
	atBottom  bool
	wheelLeft bool // a wheel up let go of the end (hdc_chatview.go)
	// d2: pin to the end only when the content's size changes or following
	// turns on, as origin's ResizeObserver does: pinning in every frame
	// (the app setting the offset) stopped a mouse wheel's glide up.
	d2PinMaxY float32
	d2Pinned  bool
	// openedAt: when the reader last unfolded or folded something in place
	// (hdcToggle); the view at the end holds where it is while that moves.
	openedAt time.Time
	m2Sig    m2HdcSig // m2: the items' sig when last pinned (m2_hdc_pin.go)
	// hdc_newline.go: the New line, above newID; newSince is the last look
	// before this one, in Unix ms.
	newSince int64
	newID    string
	newPut   bool
	// hdc_turnjump.go: where each message you sent was on screen.
	tl          hdcTlSt // hdc_timeline.go
	turnY       map[string]float32
	turnIDs     []string
	toBottom    presence
	unseenBelow int    // new non-user groups arrived while scrolled away from bottom
	jumpFlashID string // row lit with a quiet monochrome impact frame after turn/timeline jump
	jumpFlashAt time.Time
	stoppingAt  time.Time // when Stop was clicked in hdcWorkingBar (0-frame Stopping… + patience timer)
	errOpen     bool      // hdcFailureRow progressive-disclosure state
	errKey      string
	firstID      string
	gen          int
	anchor       *[2]float32 // MaxY and Y when older history was asked for
	oldHold      int         // groups of an older page measured out of sight this frame (hdc_layout.go)
	oldHoldFrame uint64      // frame on which the held groups are being laid out for measurement
	oldHoldPrev  string      // old firstID while held on oldHoldFrame (survives 2-pass frames)
	oldStandH    float32     // the height of the group standing in for one held (hdcOlderHold's cut)
	// winFirst is the first item the chat builds, winTop that it builds from
	// the first one loaded (hdc_window.go).
	winFirst string
	winTop   bool
	// winLast is the first item below the window, "" when it builds to the
	// end; olderShown, that "Load earlier messages" was in the last frame.
	winLast      string
	olderShown      bool
	olderKeep       bool      // user loaded earlier history: do not evict it while following the end
	olderKeepID     string    // last item id when olderKeep was set
	olderShiftFrame uint64    // frame on which an older page shifted scroll.Y into flow
	olderRetryAt    time.Time // backoff for auto-load after a failed/empty LoadOlder fetch


	// builtFrame is the last frame that built this chat; warm, how many
	// items at the end it builds while it fills in after being shown anew
	// (hdcWarm, hdc_window.go), 0 once it builds the whole window.
	builtFrame uint64
	warm       int
	// cull: which groups far out of sight this frame stands in for
	// (hdc_cull.go).
	cull hdcCull

	known     map[string]bool
	arrivedAt map[string]time.Time
	// streamedAt: when each reply was last seen still being written (a pi reply, pi-live.ts).
	streamedAt map[string]time.Time

	echoes          []herdr.LocalCommandEcho
	echoSeq         int    // counts the composer's sends (hdcEchoIfUnrecorded)
	panelStop       func() // hdc_agypanel.go: ends the watch on agy's panel
	suggestion      string
	replies         []string // hdc_replies.go: what the finished turn suggests sending next
	statusLine      *herdr.StatusLine
	failure         *herdr.ScreenFailure // hdc_failure.go: what agy printed only on its screen
	dismissedHealth string               // hdc_health.go: dismissed usage-limit key
	schedBusy       bool                 // hdc_health.go: schedule/cancel resume request in flight
	elapsedFrom     time.Time
	sent            int
	restartPh       string

	// The queued stack as last shown, and whether the chat has shown one
	// (hdcQueuedStack).
	queuedKept hdcKept[[]herdr.QueuedMessage]
	queuedSeen bool
	// The messages sent from here (hdc_sendmotion.go).
	send hdcSendMotion

	// When its Send now was pressed, and the queued ids it was pressed for
	// (hdcQueuedSendNow).
	queuedSendAt  time.Time
	queuedSendIDs string
	queuedTaking  bool // Edit was pressed on the queue (hdc_queue_edit.go)

	// Global collapsible todo list bar above the composer (hdc_todo.go).
	todoOpen         bool
	todoAll          bool
	todoSeen         bool
	todoDismissedSig string
	todoKept         []herdr.TodoItem

	subShown bool
	subDlg   hdcSubDlg
	// subAct: what each running subagent is doing now, by its tool call's
	// id, from the end of its own transcript (hdcSubagentActivityEffect).
	subAct map[string]string
	open   map[string]bool // what is unfolded, by item id

	bar      string
	barShown string
	barSince time.Time // when the working bar appeared
	pillN    int
	pillAt   time.Time
	barGhost hdcBarGhostSt // the bar handed over, fading out

	prompt hdcPromptSt
	// screenAsk: a question on the pane's screen the agent doesn't report
	// itself blocked on (hdc_screenask.go).
	screenAsk bool
	// boxShows: an agy said blocked shows its input box, so nothing waits
	// on the person (hdc_screenask.go).
	boxShows bool
	// refused: herdr refused a message as the agent waits on the person, so
	// the question shows while it stays blocked, whatever the screen and the
	// chat say (hdcBlockedError).
	refused bool
	// focusComposer: PromptBanner's onChat; the composer takes focus.
	focusComposer bool
	// newUntil, newShown: a pane Alma just made (n3b_screen.go) opens on
	// its terminal until the agent's session shows; landing on the chat
	// before newUntil, the composer takes focus.
	newUntil time.Time
	newShown string

	// imgNow collects the chat's image URLs while a frame builds; imgList is
	// the last frame's, the lightbox's pages.
	imgNow, imgList []string

	effects map[string]*hdcEffect
	// tap: the plain screen the status line and the question watch share
	// (hdc_screentap.go).
	tapMu sync.Mutex
	tap   *hdcScreenTap

	// hdc_cite.go: the chat's items and where each reply was on screen
	// (last frame), where quotes sent from here came from, the cites
	// found for sent messages, and a cite's jump while it plays.
	citeItems []herdr.ChatItem
	citeRects map[string]ui.Rect
	citeRefs  map[string]hdcCiteRef
	citeHits  map[string]*hdcCiteHit
	citeFlash *hdcCiteFlash
	lastUsed  uint64
}

const maxHdcPanes = 48

func (s *hdcState) pane(sel *hdcSel) *hdcPaneSt {
	key := sel.HostID + ":" + sel.Pane.ID
	ps := s.panes[key]
	if ps == nil {
		ps = &hdcPaneSt{key: key, following: true, atBottom: true, known: map[string]bool{}, arrivedAt: map[string]time.Time{},
			open: map[string]bool{}, effects: map[string]*hdcEffect{}, modeFade: 1}
		s.panes[key] = ps
	}
	ps.sel = sel
	s.paneSeq++
	ps.lastUsed = s.paneSeq
	s.trimPanes(key)
	return ps
}

func (s *hdcState) trimPanes(keep string) {
	if len(s.panes) <= maxHdcPanes {
		return
	}
	keptPanes := map[string]bool{}
	for _, st := range s.kept {
		if st != nil && st.PaneID != "" {
			keptPanes[st.PaneID] = true
		}
	}
	for len(s.panes) > maxHdcPanes {
		var oldest string
		var oldestUsed uint64
		first := true
		for k, ps := range s.panes {
			if k == keep || k == s.key {
				continue
			}
			if ps != nil {
				if len(ps.effects) > 0 {
					continue
				}
				if ps.sel != nil && keptPanes[ps.sel.Pane.ID] {
					continue
				}
			}
			var u uint64
			if ps != nil {
				u = ps.lastUsed
			}
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			break
		}
		delete(s.panes, oldest)
	}
}

// effect runs fn in the background when dep is new, cancelling the last run.
func (ps *hdcPaneSt) effect(name, dep string, fn func(ctx context.Context)) {
	e := ps.effects[name]
	if e != nil && e.dep == dep {
		return
	}
	if e != nil && e.cancel != nil {
		e.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ps.effects[name] = &hdcEffect{dep: dep, cancel: cancel}
	go fn(ctx)
}

// stopEffects cancels everything the pane runs, as an unmount does.
func (ps *hdcPaneSt) stopEffects() {
	for k, e := range ps.effects {
		if e.cancel != nil {
			e.cancel()
		}
		delete(ps.effects, k)
	}
}

// hdcSync makes the store follow the selected pane, and stops the last one.
func (a *App) hdcSync(sel *hdcSel) (*hdcState, *hdcPaneSt) {
	s := a.hdcSt()
	key := sel.HostID + ":" + sel.Pane.ID
	if s.key != key || s.store == nil || s.store.Backend != sel.Backend {
		if s.store != nil {
			s.store.Stop()
			s.ux57Keep(s.store)
		}
		if old := s.panes[s.key]; old != nil {
			old.stopEffects()
			old.citeItems, old.citeRects = nil, nil
			old.imgNow, old.imgList = nil, nil
		}
		s.key = key
		s.store = s.ux57Take(sel.Backend, sel.Pane.ID)
		s.store.OnChange = func() { a.update(func() {}) }
		s.store.OnStepSummary = func(key string, sums map[string]any) { a.tgsOnHerdrEvent(key, sums) }
		s.store.Start()
		ps := s.pane(sel)
		ps.mode, ps.shown, ps.menuOpen = "", "", false
		if s.restoreModeKey == key && (s.restoreMode == "chat" || s.restoreMode == "screen") {
			if s.restoreMode != "screen" || hdcPaneHasLiveTerminal(sel, ps) {
				ps.mode, ps.shown = s.restoreMode, s.restoreMode
			}
			s.restoreModeKey, s.restoreMode = "", ""
		}
	}
	return s, s.pane(sel)
}

// hdcLeave is the pane going away (nothing selected).
func (a *App) hdcLeave() {
	s := a.hdcSt()
	if s.store != nil {
		s.store.Stop()
		s.ux57Keep(s.store)
		s.store = nil
	}
	if old := s.panes[s.key]; old != nil {
		old.stopEffects()
		old.citeItems, old.citeRects = nil, nil
		old.imgNow, old.imgList = nil, nil
	}
	s.key = ""
}

// hdcLeaveAway leaves the agent chat opened last once the window shows
// something else: an Alma chat, home, a board. Its stream stayed open there,
// and the server went on reading for it (an agy chat's settings are looked
// for in every log agy ever wrote, each two seconds; Discord: zkydoit).
// Going back shows it at once from ux57Keep and catches up from there.
func (a *App) hdcLeaveAway() {
	if a.hdcSt().store == nil {
		return
	}
	if r := a.cvRoute(); herdr.IsAgentsPath(r) && r != bdRoute && r != lgRoute {
		return
	}
	if a.hdg().over != nil || hdcTestSelect != nil {
		return
	}
	a.hdcLeave()
}

func hdcSleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// hdcPlural is i18next's _one/_other.
func hdcPlural(key, one, other string, n int) string {
	if n == 1 {
		return i18n.T(key+"_one", one, "count", strconv.Itoa(n))
	}
	return i18n.T(key+"_other", other, "count", strconv.Itoa(n))
}

// hdcStopwatch is stopwatch: 0:07, 1:42, 1:02:09.
func hdcStopwatch(d time.Duration) string {
	s := max(0, int(d/time.Second))
	h, m, ss := s/3600, (s%3600)/60, s%60
	pad := func(n int) string {
		if n < 10 {
			return "0" + strconv.Itoa(n)
		}
		return strconv.Itoa(n)
	}
	if h > 0 {
		return strconv.Itoa(h) + ":" + pad(m) + ":" + pad(ss)
	}
	return strconv.Itoa(m) + ":" + pad(ss)
}

// hdcStopwatchNext is how long after d hdcStopwatch takes another place
// ("9:59" to "10:00", "59:59" to "1:00:00"), 0 for never (mgClock).
func hdcStopwatchNext(d time.Duration) time.Duration {
	for _, at := range [...]time.Duration{10 * time.Minute, time.Hour, 10 * time.Hour, 100 * time.Hour, 1000 * time.Hour} {
		if d < at {
			return at - d + 5*time.Millisecond
		}
	}
	return 0
}

// ux57Max is how many left panes keep their chat.
const ux57Max = 8

// ux57Keep keeps a stopped store, dropping the oldest past ux57Max.
func (s *hdcState) ux57Keep(st *herdr.ChatStore) {
	for i, k := range s.kept {
		if k == st {
			s.kept = append(s.kept[:i], s.kept[i+1:]...)
			break
		}
	}
	s.kept = append(s.kept, st)
	if len(s.kept) > ux57Max {
		s.kept = s.kept[len(s.kept)-ux57Max:]
	}
}

// ux57Take is the kept store of the pane on that backend, or a new one.
func (s *hdcState) ux57Take(b *herdr.ChatBackend, pane string) *herdr.ChatStore {
	for i, k := range s.kept {
		if k.Backend == b && k.PaneID == pane {
			s.kept = append(s.kept[:i], s.kept[i+1:]...)
			return k
		}
	}
	return herdr.NewChatStore(b, pane)
}
