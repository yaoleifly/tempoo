package bots

// Concurrent Bot Rooms, after Cumora's multi-agent rooms
// (server/src/agents/runtime/daemon.ts, triage-core.ts, routing.ts,
// glance-protocol.ts): every member is its own agent with its own turn.
//
//   - Broadcast wake: a room message wakes every enabled member at once (a
//     human message that names teammates is routed first: "me" wakes only
//     them, "each" and @all wake everyone). Wakes are debounced; a wake that
//     lands mid-turn folds into one rerun.
//   - Each bot thinks in a hidden lane thread of its own (metadata
//     teamChannel + botLane), so six bots think at the same time instead of
//     queueing for the room thread's single turn.
//   - Triage is a pure gate: a human in the unread → think; bot-only chatter
//     with no open work → stay quiet; unsure → think.
//   - Commit gate: a reply reaches the room only through one serialized
//     section per room. A reply written against a stale view is HELD and the
//     bot is shown the newer messages; a verbatim repeat of a teammate is
//     HELD; "(no output)" ends silently. Only replies that pass are stored
//     and broadcast, so the room never shows a draft that is taken back.
//   - A global FIFO semaphore (6 thinking, 8 triaging) and an adaptive pacer
//     keep a burst of wakes under the providers' rate limits; a rate-limited
//     bot backs off quietly and keeps its unread for the next try.

import (
	"context"
	"errors"
	"fmt"
	stdlog "log"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/personal"
)

const (
	// roomBigBrainSlots bounds bot turns running at once, across rooms
	// (Cumora bigBrainSem).
	roomBigBrainSlots = 6
	// roomTriageSlots bounds triage calls running at once (Cumora triageSem).
	roomTriageSlots = 8
	// roomHeldEscalateAt is the hold count from which the HELD reply tells
	// the bot to stop re-deciding (Cumora HELD_ESCALATE_AT).
	roomHeldEscalateAt = 3
	// roomHeldCeiling drops a draft that is still held after this many tries
	// in one run, so a bot that keeps racing its teammates cannot loop.
	roomHeldCeiling = 6
	// roomOwnerWaits: a member whose draft was HELD that often in one run,
	// the owner's own newer words among the reasons, answers with what it
	// has: every command the owner adds, and every reply of a faster
	// teammate, would hold it again, and a member that needs a minute never
	// got a word in (@Fghvayxs).
	roomOwnerWaits = 2
	// roomLaneRotateAt is the message count past which a lane is replaced
	// by a fresh one that starts from the room's recent messages.
	roomLaneRotateAt = 80
	// roomLaneFreshLines is how much of the room a fresh lane is shown.
	roomLaneFreshLines = 30
	// roomDeltaMaxLines bounds the new messages one run is shown.
	roomDeltaMaxLines = 40
	// roomHeldShown bounds the newer messages a HELD reply lists.
	roomHeldShown = 8
	// roomLaneRetryMax is how often in a row a wake whose turn never got
	// into its lane is tried again before it waits for the next message.
	roomLaneRetryMax = 8
	// roomLaneReplaceAt: that many of them in a row on a busy lane, and the
	// lane is replaced: whatever holds it will not let go.
	roomLaneReplaceAt = 2
)

// roomResumeNote opens the message a member is woken with when a restart cut
// its turn off. It starts as startup recovery's own message does (package
// recovery), which is how the crash-loop guard counts it.
const roomResumeNote = "[System: The app was restarted while you were in the middle of a task. Your last turn in this room was cut off and nothing of it was posted; what you had done is above. Carry on from there and do not repeat work that is finished. The room as it is now:]"

var (
	// roomWakeDebounce folds a burst of wakes into one run (Cumora 500ms).
	roomWakeDebounce = 500 * time.Millisecond
	// roomLaneIdle ends a lane's turn that has shown no sign of life (no
	// text, no tool step) for that long. A turn at work goes on, as it does
	// in any other chat: a build or a long task needs more than minutes.
	roomLaneIdle = 30 * time.Minute
	// roomFailedRetry is the wait before a turn that failed, with the owner
	// waiting for its answer, is tried once more.
	roomFailedRetry = 5 * time.Second
	// roomFailedNotice spaces the notices of one member's failed turns.
	roomFailedNotice = time.Minute
	// roomLaneBusyWait is how long a run waits for its lane to free up.
	roomLaneBusyWait = 5 * time.Second
	// A lane another turn still holds is waited for by looking every
	// roomLanePoll; from roomLaneStopAfter on, that turn is asked to stop,
	// and asked again every roomLaneStopAgain. It is gone when its end is
	// seen, or when the lane has been idle for roomLaneSettle.
	roomLanePoll      = 100 * time.Millisecond
	roomLaneStopAfter = 400 * time.Millisecond
	roomLaneStopAgain = 1500 * time.Millisecond
	roomLaneSettle    = 300 * time.Millisecond
	// roomLaneRetry is the wait before a wake whose turn never got into its
	// lane is tried again; it doubles up to roomLaneRetryCap.
	roomLaneRetry    = 3 * time.Second
	roomLaneRetryCap = time.Minute
	// roomRateLimitBackoff and roomOperatorFixBackoff are how long a bot
	// sits out after a rate limit, or an error only the owner can fix.
	roomRateLimitBackoff   = 60 * time.Second
	roomOperatorFixBackoff = 15 * time.Minute
	// roomHumanActiveWindow: a human who spoke this recently is watching,
	// so a bot-only run gets the high loop cap (Cumora humanRecentlyActive).
	roomHumanActiveWindow = 10 * time.Minute
	// roomRouteTimeout bounds the routing call for a message naming bots.
	roomRouteTimeout = 8 * time.Second
	// roomRestartWithin: a member the owner speaks to again this soon after
	// it began starts over, reading both messages at once. Later than that
	// its turn is worth more than the wait: it finishes, and what the owner
	// added is read with the draft (HELD) or right after it. Starting over
	// every time, a local model that needs two minutes never answered an
	// owner who writes once a minute (#701).
	roomRestartWithin = 15 * time.Second
	// roomRoutedPoll: a finished draft waits for the owner's newest message
	// to be routed, looking this often.
	roomRoutedPoll = 50 * time.Millisecond
	// roomPacerBase and roomPacerMax are the adaptive pacer's spacing.
	roomPacerBase = 500 * time.Millisecond
	roomPacerMax  = 8 * time.Second
	// roomHeldBackoff spaces a HELD bot's rethinks: it gives its thinking
	// slot up and waits held×this (up to 3×) plus up to this again at
	// random, so held bots do not all think again in lockstep and the
	// ones that come back last read what the first ones posted. Rethinking
	// at once let eight members race the same item over and over
	// (yetone's 8-member relay, 0.4.3017: bbb, ddd and PM HELD six times
	// each, their drafts dropped).
	roomHeldBackoff = 300 * time.Millisecond
	// roomSpokenYield (plus up to roomSpokenYieldJitter) is how much longer
	// a member that already spoke since the owner's newest message waits,
	// on a wake or a HELD, while a teammate that has spoken less is at
	// work: the ones still to speak get a head start without a fixed turn
	// order, and a room where everyone has spoken as often fills in at once.
	// While such a teammate is still at work when that wait is over, the
	// member looks again every roomSpokenYieldStep, for as long as the room
	// keeps moving: until it has gone roomSpokenYieldMax without a post, and
	// roomSpokenYieldLimit at most. A slower member is not beaten by one
	// that thinks faster, and a teammate stuck in a long turn never holds
	// the room.
	roomSpokenYield       = time.Second
	roomSpokenYieldJitter = time.Second
	roomSpokenYieldStep   = 500 * time.Millisecond
	roomSpokenYieldMax    = 4 * time.Second
	roomSpokenYieldLimit  = 15 * time.Second
	// A finished draft of such a member waits too, before it is posted,
	// while a teammate that has spoken less is still at work, looking again
	// every roomSpokenDeferPoll, up to roomSpokenYieldMax: when the teammate
	// posts first, the draft is HELD against it like any stale draft; when
	// it stays silent, the draft goes out as written. Waiting before the
	// think alone was not enough: eight members through one 500ms pacer
	// rethink slowly enough that a fast member, its wait over, still landed
	// first, and the slowest ones never got a word in.
	roomSpokenDeferPoll = 100 * time.Millisecond
)

// roomJitter is a random duration in [0, d).
func roomJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return rand.N(d)
}

func roomYieldDelay() time.Duration {
	return roomSpokenYield + roomJitter(roomSpokenYieldJitter)
}

// Error classes of a failed bot turn (Cumora daemon.ts).
var (
	roomRateLimitRE   = lazyre.New(`(?i)\b(429|503)\b|too many requests|rate.?limit|\bquota\b|resource_exhausted|usage limit|session limit|overloaded|insufficient_quota|service (temporarily )?unavailable`)
	roomOperatorFixRE = lazyre.New(`(?i)not logged in|please run /login|credit balance is too low|insufficient (credit|quota)|invalid api key|unauthorized`)
	roomRouteRE       = lazyre.New(`"responseMode"\s*:\s*"(me|each|one-of-us)"`)
)

// roomErrorClass is "operator" (only the owner can fix it), "rate" (a rate
// limit: back off quietly) or "" (transient).
func roomErrorClass(msg string) string {
	switch {
	case roomOperatorFixRE.MatchString(msg):
		return "operator"
	case roomRateLimitRE.MatchString(msg):
		return "rate"
	}
	return ""
}

// ── Pacer and semaphores ────────────────────────────────────────────────

// adaptivePacer spaces bot turns out: each one reserves the next slot,
// current apart. A rate limit doubles the spacing (up to max); five clean
// turns in a row halve it (down to base). Cumora AdaptivePacer.
type adaptivePacer struct {
	mu      sync.Mutex
	base    time.Duration
	max     time.Duration
	current time.Duration
	next    time.Time
	oks     int
}

func newAdaptivePacer(base, max time.Duration) *adaptivePacer {
	return &adaptivePacer{base: base, max: max, current: base}
}

// gate waits for this caller's slot.
func (p *adaptivePacer) gate(ctx context.Context) error {
	p.mu.Lock()
	now := time.Now()
	slot := p.next
	if slot.Before(now) {
		slot = now
	}
	p.next = slot.Add(p.current)
	p.mu.Unlock()
	wait := time.Until(slot)
	if wait <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p *adaptivePacer) onRateLimited() {
	p.mu.Lock()
	p.current = min(p.max, max(p.base, p.current*2))
	p.oks = 0
	p.mu.Unlock()
}

func (p *adaptivePacer) onOk() {
	p.mu.Lock()
	p.oks++
	if p.oks >= 5 {
		p.current = max(p.base, p.current/2)
		p.oks = 0
	}
	p.mu.Unlock()
}

func (p *adaptivePacer) spacing() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.current
}

// roomSem is a counting semaphore; blocked callers are served in order.
type roomSem chan struct{}

func (s roomSem) acquire(ctx context.Context) error {
	select {
	case s <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s roomSem) release() { <-s }

// ── State ───────────────────────────────────────────────────────────────

// roomRunner is one bot's agent in one room.
type roomRunner struct {
	room  string
	botID string
	slug  string
	lane  string
	// fresh: the lane has not been shown this room's messages since this
	// server started (or it was just made), so its next run is shown the
	// recent history instead of only what is new.
	fresh   bool
	busy    bool
	pending bool
	timer   *time.Timer
	// seen is the newest room message (RoomLine.Seq) this bot's thinking
	// was shown. Triage is only a probe and does not move it.
	seen int64
	// held counts this run's HELD replies.
	held int
	// yieldSince: when this wake was first put back for teammates that
	// have spoken less (zero when it is not); see roomSpokenYieldMax.
	yieldSince time.Time
	thinking   bool
	// inCall: a model call of this bot's is running, or it has claimed
	// the next one (roomAwaitCall).
	inCall     bool
	thinkingAt time.Time
	cancel     context.CancelFunc
	cooldown   time.Time
	retry      *time.Timer
	noticeAt   time.Time
	budgetDay  string
	// unsent counts the wakes in a row whose turn never got into the lane.
	unsent int
	// failed counts the turns in a row that ended in an error.
	failed int
	// resumed: a restart cut this bot's turn off (ResumeMember); its next
	// turn is told so, and needs no triage.
	resumed bool
	// pausedRoom: this active run called pause on its own room, so it may
	// finish and post its closing reply before the room stays paused.
	pausedRoom bool
	// owed is when the owner's word this bot has yet to answer came in,
	// zero when it answers to teammates only. A later word that is not for
	// this bot neither stops it nor holds its draft. owedNext is a newer
	// word for it that its turn at work was not stopped for.
	owed, owedNext time.Time
	// ranAt is when the run at work began; ownerHeld counts its replies
	// HELD against the owner's own newer words, heldRun those HELD for any
	// newer words.
	ranAt     time.Time
	ownerHeld int
	heldRun   int
	// putOff: the run at work left its answer to a later try. The try's
	// timer (retry) can fire before the run has ended, so it is no sign.
	putOff bool
}

// roomLaneState is a room's concurrent floor.
type roomLaneState struct {
	runners map[string]*roomRunner
	// commit serializes the freshness check and the post, so two bots can
	// never both pass the gate on the same view of the room.
	commit sync.Mutex
	// paused mirrors bot_rooms.paused for active lanes so commitLane can check
	// it under o.mu without querying SQLite while holding commit.
	paused bool
	// botTurns counts bot replies since the human's last word.
	botTurns int
	// spoke counts each member's posts since the owner's newest message.
	spoke map[string]int
	// posts counts every post a lane made (it only goes up): a waiting
	// draft that sees it move knows the room has moved on. lastPostAt is
	// when the newest of them went out.
	posts      uint64
	lastPostAt time.Time
	// directed: a human message routed to some members only ("me") → their
	// ids. To everyone else it is context, not a message waiting for them.
	directed map[string][]string
	humanAt  time.Time
	errAt    time.Time

	// routing counts owner messages being routed: the room is at work
	// from the moment one arrives, before any member is woken.
	routing int
	// generating is what clients were last told about the room thread
	// (thread_generating); genLead the bot they were shown thinking, and
	// genPosted whether anything was posted since it turned on. genMu keeps
	// the broadcasts in the order they were decided.
	generating bool
	genLead    string
	genPosted  bool
	genMu      sync.Mutex
}

// activeLocked: a member's wake is waiting out its debounce, a member is
// triaging or thinking, or an owner message is being routed. o.mu is held.
func (st *roomLaneState) activeLocked() bool {
	if st.routing > 0 {
		return true
	}
	for _, r := range st.runners {
		if r.busy || r.timer != nil {
			return true
		}
	}
	return false
}

// yieldLocked: a teammate that goes before r is waking, triaging or
// thinking, so r waits a little longer and lets that one go first (see
// goesBefore). o.mu is held.
func (st *roomLaneState) yieldLocked(r *roomRunner) bool {
	for id, p := range st.runners {
		if id != r.botID && (p.busy || p.timer != nil) && st.goesBefore(p, r) {
			return true
		}
	}
	return false
}

// goesBefore: p has spoken less than r since the owner's newest message
// (most often not at all), or as often but has been HELD at least
// roomHeldEscalateAt times in its turn, and more often than r. Everyone
// else thinks and posts at once, as before; so the member that has
// spoken least never waits, and in a small room on its second lap it is
// the one the faster members kept beating; and a member the room keeps
// outrunning is not HELD up to the ceiling while equals race past it.
// It is a strict order, so no two members wait for each other. o.mu is held.
func (st *roomLaneState) goesBefore(p, r *roomRunner) bool {
	ps, rs := st.spoke[p.botID], st.spoke[r.botID]
	if ps != rs {
		return ps < rs
	}
	return p.held >= roomHeldEscalateAt && p.held > r.held
}

// yieldMoreLocked is how much longer r waits before it runs, 0 when it
// runs now: while a teammate that goes before it is at work (yieldLocked),
// first roomYieldDelay (first is true), then roomSpokenYieldStep at a time,
// for as long as yieldLeft allows. o.mu is held.
func (st *roomLaneState) yieldMoreLocked(r *roomRunner) (d time.Duration, first bool) {
	if !st.yieldLocked(r) {
		return 0, false
	}
	now := time.Now()
	if r.yieldSince.IsZero() {
		r.yieldSince = now
		return min(roomYieldDelay(), roomSpokenYieldMax), true
	}
	if left := st.yieldLeft(r.yieldSince, now); left > 0 {
		return min(roomSpokenYieldStep, left), false
	}
	return 0, false
}

// yieldLeft is how much longer a wait that began at since may go on:
// until the room has gone roomSpokenYieldMax without a post, and
// roomSpokenYieldLimit in all.
func (st *roomLaneState) yieldLeft(since, now time.Time) time.Duration {
	from := since
	if st.lastPostAt.After(from) {
		from = st.lastPostAt
	}
	return min(roomSpokenYieldMax-now.Sub(from), roomSpokenYieldLimit-now.Sub(since))
}

// leadLocked is the member thinking longest, "" when none is. o.mu is held.
func (st *roomLaneState) leadLocked() string {
	var lead *roomRunner
	for _, r := range st.runners {
		if !r.thinking {
			continue
		}
		if lead == nil || r.thinkingAt.Before(lead.thinkingAt) || (r.thinkingAt.Equal(lead.thinkingAt) && r.botID < lead.botID) {
			lead = r
		}
	}
	if lead == nil {
		return ""
	}
	return lead.botID
}

// syncRoomGenerating tells clients whether the room thread is generating:
// true when the room gets to work, again when another member leads the
// thinking (botAuthor, for a client that shows one speaker), and false
// once every member is idle. The members think in their own lanes, so the
// room thread has no turn of its own to say so. A false after a round
// that posted nothing is a reset (postmortem/012): nothing finished, so
// no client may treat it as a reply having come in.
func (o *Orchestrator) syncRoomGenerating(roomID string) {
	o.mu.Lock()
	st := o.rooms[roomID]
	o.mu.Unlock()
	if st == nil {
		return
	}
	st.genMu.Lock()
	defer st.genMu.Unlock()
	o.mu.Lock()
	active := st.activeLocked()
	lead := ""
	if active {
		lead = st.leadLocked()
	}
	if active == st.generating && (!active || lead == "" || lead == st.genLead) {
		o.mu.Unlock()
		return
	}
	posted := st.genPosted
	if active {
		if !st.generating {
			st.genPosted = false
		}
		if lead != "" {
			st.genLead = lead
		}
	} else {
		st.genLead = ""
		st.genPosted = false
	}
	st.generating = active
	o.mu.Unlock()

	host := o.getHost()
	if host == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	data := map[string]any{"id": roomID, "isGenerating": active}
	switch {
	case active && lead != "":
		if b, _ := o.Registry.GetBot(ctx, lead); b != nil {
			a := o.Registry.AuthorOf(b)
			author := map[string]any{"botId": a.BotID, "slug": a.Slug, "name": a.Name}
			if a.Avatar != nil {
				author["avatar"] = *a.Avatar
			}
			if a.Color != "" {
				author["color"] = a.Color
			}
			data["botAuthor"] = author
		}
	case !active && !posted:
		data["reason"] = "reset"
	}
	host.Broadcast(ctx, "thread_generating", data)
}

// GeneratingRooms is the rooms whose members are at work, as the clients
// were last told. It takes only o.mu: the thread hub asks while it holds its
// own lock, and syncRoomGenerating broadcasts through that hub with genMu held.
func (o *Orchestrator) GeneratingRooms() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var ids []string
	for id, st := range o.rooms {
		if st != nil && st.generating {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

type laneDone struct {
	typ  string
	data *jsonx.Object
}

func (o *Orchestrator) laneInitLocked() {
	if o.rooms == nil {
		o.rooms = map[string]*roomLaneState{}
	}
	if o.laneOwners == nil {
		o.laneOwners = map[string]*roomRunner{}
	}
	if o.laneWaits == nil {
		o.laneWaits = map[string]chan laneDone{}
	}
	if o.laneLeft == nil {
		o.laneLeft = map[string]bool{}
	}
	if o.bigSem == nil {
		o.bigSem = make(roomSem, roomBigBrainSlots)
	}
	if o.triageSem == nil {
		o.triageSem = make(roomSem, roomTriageSlots)
	}
	if o.pacer == nil {
		o.pacer = newAdaptivePacer(roomPacerBase, roomPacerMax)
	}
}

func (o *Orchestrator) roomStateLocked(roomID string) *roomLaneState {
	o.laneInitLocked()
	st := o.rooms[roomID]
	if st == nil {
		st = &roomLaneState{runners: map[string]*roomRunner{}}
		o.rooms[roomID] = st
	}
	return st
}

func (o *Orchestrator) runnerLocked(roomID, botID string) *roomRunner {
	st := o.roomStateLocked(roomID)
	r := st.runners[botID]
	if r == nil {
		r = &roomRunner{room: roomID, botID: botID, fresh: true}
		st.runners[botID] = r
	}
	return r
}

// LaneOf is the bot and room of a hidden lane thread ("", "" for any other
// thread), for the turn pipeline to speak as that bot in that room.
func (o *Orchestrator) LaneOf(threadID string) (botID, roomThreadID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if r := o.laneOwners[threadID]; r != nil {
		return r.botID, r.room
	}
	return "", ""
}

// roomRuntime is the room's live state for clients.
func (o *Orchestrator) roomRuntime(roomID string) BotRoomRuntime {
	o.mu.Lock()
	defer o.mu.Unlock()
	rt := BotRoomRuntime{QueuedBotIDs: []string{}, ThinkingBotIDs: []string{}, SpeakingBotIDs: []string{}}
	st := o.rooms[roomID]
	if st == nil {
		return rt
	}
	rt.ConsecutiveBotTurns = st.botTurns
	var thinking []*roomRunner
	for _, r := range st.runners {
		if r.thinking {
			thinking = append(thinking, r)
		}
	}
	sort.Slice(thinking, func(i, j int) bool {
		if !thinking[i].thinkingAt.Equal(thinking[j].thinkingAt) {
			return thinking[i].thinkingAt.Before(thinking[j].thinkingAt)
		}
		return thinking[i].botID < thinking[j].botID
	})
	for _, r := range thinking {
		rt.ThinkingBotIDs = append(rt.ThinkingBotIDs, r.botID)
	}
	rt.SpeakingBotIDs = append([]string{}, rt.ThinkingBotIDs...)
	if len(rt.ThinkingBotIDs) > 0 {
		first := rt.ThinkingBotIDs[0]
		rt.SpeakingBotID = &first
	}
	return rt
}

// ── Wake ────────────────────────────────────────────────────────────────

// wakeRoomBots wakes every enabled member but exceptBotID (only those in
// only, when it is non-nil).
func (o *Orchestrator) wakeRoomBots(ctx context.Context, room *BotRoomSummary, exceptBotID string, only []string) {
	if room == nil || room.Paused {
		return
	}
	for _, b := range o.memberProfiles(ctx, room) {
		if b.ID == exceptBotID || (only != nil && !slices.Contains(only, b.ID)) {
			continue
		}
		o.wakeRunner(room.ThreadID, b.ID)
	}
}

// wakeRunner debounces a wake: the first one starts a short timer and the
// ones that follow ride on it; one that lands mid-run asks for a rerun.
func (o *Orchestrator) wakeRunner(roomID, botID string) {
	o.mu.Lock()
	r := o.runnerLocked(roomID, botID)
	if r.busy {
		r.pending = true
		o.mu.Unlock()
		return
	}
	if r.timer != nil {
		o.mu.Unlock()
		return
	}
	r.timer = time.AfterFunc(roomWakeDebounce, func() { o.runRunner(roomID, botID) })
	o.mu.Unlock()
	o.syncRoomGenerating(roomID)
}

// ResumeMember wakes a member whose turn a restart cut off, to carry on in
// its lane and answer in the room as usual. One already at work in the room
// since the start is left alone: it has read the room.
func (o *Orchestrator) ResumeMember(roomID, botID string) bool {
	o.mu.Lock()
	r := o.runnerLocked(roomID, botID)
	if r.busy || r.timer != nil || !r.fresh {
		o.mu.Unlock()
		return false
	}
	r.resumed = true
	o.mu.Unlock()
	o.wakeRunner(roomID, botID)
	return true
}

// runRunner runs a bot's turns until no wake is left over. It is what a
// wake's timer calls, and r.timer is that wake: Timer.Stop doesn't hold back
// one that has fired and is waiting for the lock, so a wake taken away in the
// meantime (Stop, a new word from the owner) is found missing here.
func (o *Orchestrator) runRunner(roomID, botID string) {
	o.mu.Lock()
	st := o.rooms[roomID]
	r := (*roomRunner)(nil)
	if st != nil {
		r = st.runners[botID]
	}
	if r == nil || r.timer == nil {
		o.mu.Unlock()
		return
	}
	r.timer = nil
	if r.busy {
		r.pending = true
		o.mu.Unlock()
		return
	}
	if d, first := st.yieldMoreLocked(r); d > 0 {
		// Already spoke, and a teammate that has spoken less is at work:
		// let it go first, for a while, then run whatever the room looks like.
		r.timer = time.AfterFunc(d, func() { o.runRunner(roomID, botID) })
		slug := r.slug
		o.mu.Unlock()
		if first {
			stdlog.Printf("[Room] %s in %s: lets the members that have spoken less go first", cmpOr(slug, botID), roomID)
		}
		return
	}
	r.yieldSince = time.Time{}
	r.busy = true
	for {
		// o.mu is held from the decision to run until cancel is in place, or
		// a Stop in between finds nothing to stop.
		r.pending = false
		r.pausedRoom = false
		ctx, cancel := context.WithCancel(context.Background())
		r.cancel = cancel
		r.ranAt = time.Now()
		r.ownerHeld, r.heldRun = 0, 0
		r.putOff = false
		o.mu.Unlock()

		o.runLane(ctx, r)

		o.mu.Lock()
		if ctx.Err() == nil {
			// The turn ran to its end: the owner's word is answered, unless
			// it is only put off (retry) or a newer one came meanwhile.
			switch {
			case !r.owedNext.IsZero():
				r.owed, r.owedNext = r.owedNext, time.Time{}
			case r.retry == nil && !r.putOff:
				r.owed = time.Time{}
			}
		}
		cancel()
		r.cancel = nil
		r.held = 0
		r.inCall = false
		r.pausedRoom = false
		cur := o.rooms[roomID]
		again := r.pending && cur != nil && cur.runners[botID] == r
		if again && cur.yieldLocked(r) {
			// Woken mid-run, but a teammate that goes before it is at
			// work: the rerun waits like a fresh wake would.
			again = false
			r.pending = false
			r.yieldSince = time.Now()
			r.timer = time.AfterFunc(roomWakeDebounce+roomYieldDelay(), func() { o.runRunner(roomID, botID) })
		}
		if !again {
			r.busy = false
			o.mu.Unlock()
			o.syncRoomGenerating(roomID)
			return
		}
	}
}

// retryWake is what a put-off wake's timer calls. Like runRunner, it does
// nothing when the wake was taken away after its timer had fired.
func (o *Orchestrator) retryWake(r *roomRunner) {
	o.mu.Lock()
	gone := r.retry == nil
	r.retry = nil
	o.mu.Unlock()
	if !gone {
		o.wakeRunner(r.room, r.botID)
	}
}

// cancelRoomLanes stops every bot of the room that is triaging, waiting or
// thinking; whatever they were writing is dropped.
func (o *Orchestrator) cancelRoomLanes(roomID string) int {
	return o.cancelRoomLanesExcept(roomID, "", false)
}

// pauseRoomLanes marks roomID paused and stops every bot except keepBotID
// when keepBotID is actively running a turn. Setting st.paused and
// r.pausedRoom under one lock prevents the caller's own commitLane from
// observing paused=true before its exemption is recorded.
func (o *Orchestrator) pauseRoomLanes(roomID, keepBotID string) int {
	return o.cancelRoomLanesExcept(roomID, keepBotID, true)
}

func (o *Orchestrator) cancelRoomLanesExcept(roomID, exceptBotID string, markPaused bool) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	var st *roomLaneState
	if markPaused {
		st = o.roomStateLocked(roomID)
		st.paused = true
	} else {
		st = o.rooms[roomID]
	}
	if st == nil {
		return 0
	}
	n := 0
	for id, r := range st.runners {
		if r.timer != nil {
			r.timer.Stop()
			r.timer = nil
		}
		if r.retry != nil {
			r.retry.Stop()
			r.retry = nil
		}
		r.pending = false
		r.yieldSince = time.Time{}
		r.owed, r.owedNext = time.Time{}, time.Time{}
		if exceptBotID != "" && id == exceptBotID && r.busy {
			r.pausedRoom = true
			continue
		}
		r.held = 0
		r.pausedRoom = false
		if r.cancel != nil {
			r.cancel()
			n++
		}
	}
	return n
}

// ownerSpokeLocked settles the members at work for the owner's new word:
// only is whom it is for (nil: all of members), stop whether it tells them
// to stop. It returns how many were stopped and how many go on.
//
// Stopping them all, as this used to, lost answers: "@a …" then "@b …" and
// a never answered, and a slow model spoken to once a minute began again
// each time (#701). Cumora never stops a turn for a message. So:
//
//   - one it is for begins again when its turn is young or the word is
//     "stop", else it finishes and reads the word next;
//   - one it is not for that still owes the owner an answer goes on;
//   - one that was only talking with teammates stops, unless it has been at
//     it for long: that is work, and its draft is HELD against the word.
//
// The caller wakes those it is for. o.mu is held.
func (o *Orchestrator) ownerSpokeLocked(roomID string, members []BotProfile, only []string, stop bool) (stopped, kept int) {
	st := o.roomStateLocked(roomID)
	now := time.Now()
	mine := func(id string) bool { return only == nil || slices.Contains(only, id) }
	for id, r := range st.runners {
		r.held = 0
		forIt, owes := mine(id), !r.owed.IsZero()
		if !forIt && owes {
			if r.cancel != nil {
				kept++
			}
			continue
		}
		since := r.ranAt
		if owes && r.owed.Before(since) {
			since = r.owed
		}
		if r.cancel != nil && !(forIt && stop) && now.Sub(since) >= roomRestartWithin {
			kept++
			continue
		}
		if r.timer != nil {
			r.timer.Stop()
			r.timer = nil
		}
		if r.retry != nil {
			r.retry.Stop()
			r.retry = nil
		}
		r.pending = false
		r.yieldSince = time.Time{}
		r.pausedRoom = false
		r.owedNext = time.Time{}
		if stop {
			r.owed = time.Time{}
		}
		if r.cancel != nil {
			r.cancel()
			r.cancel = nil
			stopped++
		}
	}
	for _, b := range members {
		if !mine(b.ID) {
			continue
		}
		r := o.runnerLocked(roomID, b.ID)
		if r.owed.IsZero() {
			r.owed = now
		}
		if r.cancel != nil {
			r.owedNext = now
		}
	}
	return stopped, kept
}

// roomAwaitRouted waits until the owner's newest message is routed. Until
// then nobody knows whom it is for, and so whether a draft finished in the
// meantime may go out as it is.
func (o *Orchestrator) roomAwaitRouted(ctx context.Context, roomID string) {
	for deadline := time.Now().Add(roomRouteTimeout + 2*time.Second); time.Now().Before(deadline); {
		o.mu.Lock()
		st := o.rooms[roomID]
		routing := st != nil && st.routing > 0
		o.mu.Unlock()
		if !routing {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(roomRoutedPoll):
		}
	}
}

func (o *Orchestrator) setRoomPaused(roomID string, paused bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if paused {
		st := o.roomStateLocked(roomID)
		st.paused = true
		return
	}
	if st := o.rooms[roomID]; st != nil {
		st.paused = false
		for _, r := range st.runners {
			r.pausedRoom = false
		}
	}
}

// dropRoomLanes cancels a room's bots (botID, or all when "") and deletes
// their lane threads.
func (o *Orchestrator) dropRoomLanes(ctx context.Context, roomID, botID string) {
	host := o.getHost()
	o.mu.Lock()
	st := o.rooms[roomID]
	var lanes []string
	if st != nil {
		for id, r := range st.runners {
			if botID != "" && id != botID {
				continue
			}
			if r.timer != nil {
				r.timer.Stop()
				r.timer = nil
			}
			if r.retry != nil {
				r.retry.Stop()
				r.retry = nil
			}
			if r.cancel != nil {
				r.cancel()
			}
			if r.lane != "" {
				delete(o.laneOwners, r.lane)
			}
			delete(st.runners, id)
		}
		if botID == "" {
			delete(o.rooms, roomID)
		}
	}
	o.mu.Unlock()
	if host == nil {
		return
	}
	for id, lane := range host.RoomLanes(ctx, roomID) {
		if botID == "" || id == botID {
			lanes = append(lanes, lane)
		}
	}
	for _, lane := range lanes {
		o.dropLane(ctx, host, lane)
	}
}

// dropLane deletes a lane's thread. A lane left behind only wastes room
// (it stays hidden, and a new one is made), so a failure is logged.
func (o *Orchestrator) dropLane(ctx context.Context, host RoomHost, lane string) {
	if err := host.DeleteThread(ctx, lane); err != nil {
		stdlog.Printf("[Room] lane %s not deleted: %v", lane, err)
	}
}

// ── One run ─────────────────────────────────────────────────────────────

// runLane is one wake of one bot: read what is new, triage it, think in the
// lane, and pass the reply through the commit gate.
func (o *Orchestrator) runLane(ctx context.Context, r *roomRunner) {
	host := o.getHost()
	if host == nil {
		return
	}
	room, _ := o.GetRoom(ctx, r.room)
	if room == nil || room.Paused {
		return
	}
	if !roomHasMember(room, r.botID) {
		return
	}
	bot, _ := o.Registry.GetBot(ctx, r.botID)
	if bot == nil || !bot.Enabled {
		return
	}
	o.mu.Lock()
	r.slug = bot.Slug
	if wait := time.Until(r.cooldown); wait > 0 {
		// Backing off after a rate limit: try again when it is over.
		r.putOff = true
		if r.retry == nil {
			r.retry = time.AfterFunc(wait, func() { o.retryWake(r) })
		}
		o.mu.Unlock()
		return
	}
	st := o.roomStateLocked(r.room)
	seen, resumed := r.seen, r.resumed
	directed := maps2Clone(st.directed)
	humanAt := st.humanAt
	o.mu.Unlock()

	log := host.RoomLog(ctx, r.room, roomLogWindow)
	unread := roomUnreadSince(log, bot.ID, seen)
	turnModel := o.botTurnModel(ctx, host, bot, r.room)
	wake, note, why := resumed && len(unread) > 0, "", ""
	if !wake {
		wake, note, why = o.roomTriageGate(ctx, host, room, bot, log, unread, directed, humanAt, turnModel)
	}
	if ctx.Err() != nil {
		return
	}
	if !wake {
		o.mu.Lock()
		r.resumed = false // nothing new to answer: nothing to carry on for
		o.mu.Unlock()
		if why != "empty-inbox" {
			stdlog.Printf("[Room] %s in %s: stays quiet (%s)", bot.Slug, r.room, why)
		}
		return
	}
	if o.Registry.IsOverBudget(bot) {
		day := time.Now().Format("2006-01-02")
		o.mu.Lock()
		first := r.budgetDay != day
		r.budgetDay = day
		o.mu.Unlock()
		if first && bot.DailyBudgetUsd != nil {
			host.PostRoomMessage(ctx, r.room,
				fmt.Sprintf("%s skipped (daily budget $%.2f reached).", bot.Name, *bot.DailyBudgetUsd),
				nil, map[string]any{"type": "message", "status": "skipped", "title": bot.Name, "botId": bot.ID}, "room-system",
			)
		}
		return
	}
	if turnModel == "" {
		stdlog.Printf("[Room] %s in %s: no model configured", bot.Slug, r.room)
		o.mu.Lock()
		first := time.Since(st.errAt) > 5*time.Second
		if first {
			st.errAt = time.Now()
		}
		o.mu.Unlock()
		if first {
			o.roomError(context.WithoutCancel(ctx), host, r.room, "No model configured for this room or bot. Select a model or set a default model in Settings.")
		}
		return
	}
	lane, fresh, err := o.ensureLane(ctx, host, r, room, bot, turnModel)
	if err != nil {
		stdlog.Printf("[Room] %s in %s: no lane: %v", bot.Slug, r.room, err)
		return
	}

	// Only the first think after the owner's message is everyone at once:
	// a member that has spoken since thinks after the teammates it ranks
	// with that are in a model call, each reading the last one's post,
	// instead of all writing the same next line and all but one being HELD.
	o.mu.Lock()
	spoke := st.spoke[r.botID] > 0
	o.mu.Unlock()
	if spoke {
		if err := o.roomAwaitCall(ctx, r, 0); err != nil {
			return
		}
	}

	// Think: one of the global slots, then the pacer's next opening.
	slot := &roomSlot{sem: o.bigSem}
	if err := slot.acquire(ctx); err != nil {
		return
	}
	defer slot.release()
	if err := o.pacer.gate(ctx); err != nil {
		return
	}
	// The room may have moved while this bot waited for a slot: show it the
	// newest state.
	log = host.RoomLog(ctx, r.room, roomLogWindow)
	delta, newest, files := roomDelta(room, bot, log, seen, fresh)
	if delta == "" {
		return
	}
	if resumed && host.ThreadMessageCount(ctx, lane) > 0 { // not a lane just made
		delta = roomResumeNote + "\n\n" + delta
	}
	o.mu.Lock()
	prevSeen := r.seen
	r.seen = max(r.seen, newest)
	r.fresh = false
	r.thinking = true
	r.thinkingAt = time.Now()
	o.mu.Unlock()
	o.syncRoomGenerating(r.room)
	o.emitRoomChanged(context.WithoutCancel(ctx), r.room)
	defer func() {
		o.mu.Lock()
		r.thinking = false
		o.mu.Unlock()
		o.syncRoomGenerating(r.room)
		o.emitRoomChanged(context.Background(), r.room)
	}()
	stdlog.Printf("[Room] %s in %s: thinking (%d new, pacer %s)", bot.Slug, r.room, len(unread), o.pacer.spacing())

	eph := o.buildRoomPromptContext(ctx, room, bot, note, log)
	defer o.setInCall(r, false)
	o.setInCall(r, true)
	out := o.laneTurn(ctx, host, StartBotTurnOpts{
		ThreadID: lane, Model: turnModel, BotID: bot.ID, RoomThreadID: r.room,
		Source: "bot-room", EphemeralContext: eph, UserText: delta, FileParts: files,
	})
	o.setInCall(r, false)
	// Every turn is paid for, posted or not (held, dropped, silent, failed),
	// so the budget is checked whenever a lane finishes, not only after a post.
	defer o.roomBudgetSpent(context.WithoutCancel(ctx), host, r.room)
	for first := true; ; first = false {
		o.recordLaneSpend(ctx, host, room, bot, out)
		o.mu.Lock()
		if out.unsent {
			// The lane was never given this message: what it said is still
			// to be read, by the run that comes next (postmortem 494).
			r.seen = prevSeen
			if first {
				r.fresh = fresh
			}
		} else {
			r.unsent = 0
			r.resumed = false
		}
		o.mu.Unlock()
		if out.cancelled || ctx.Err() != nil {
			stdlog.Printf("[Room] %s in %s: stopped", bot.Slug, r.room)
			return
		}
		if out.err != "" {
			o.laneFailed(ctx, host, r, room, bot, out, prevSeen)
			return
		}
		o.pacer.onOk()
		o.mu.Lock()
		r.failed = 0
		o.mu.Unlock()
		if err := o.roomDeferDraft(ctx, r, bot, out.text, slot.release); err != nil {
			stdlog.Printf("[Room] %s in %s: stopped", bot.Slug, r.room)
			return
		}
		hold := o.commitLane(ctx, host, r, room, bot, out.text, out.model(turnModel))
		if hold == nil {
			return
		}
		if _, stop := o.roomBudgetSpent(context.WithoutCancel(ctx), host, r.room); stop {
			return
		}
		// HELD: give the slot up and let the room settle (jittered, so held
		// bots do not think again in lockstep), then think again against
		// the room as it is by then, through the pacer like any turn.
		slot.release()
		if err := o.roomHeldPause(ctx, r, hold.held); err != nil {
			stdlog.Printf("[Room] %s in %s: stopped", bot.Slug, r.room)
			return
		}
		if err := slot.acquire(ctx); err != nil {
			return
		}
		if err := o.pacer.gate(ctx); err != nil {
			return
		}
		log = host.RoomLog(ctx, r.room, roomLogWindow)
		follow, files := o.roomHeldFollow(r, bot, hold, log)
		eph = o.buildRoomPromptContext(ctx, room, bot, note, log)
		out = o.laneTurn(ctx, host, StartBotTurnOpts{
			ThreadID: lane, Model: turnModel, BotID: bot.ID, RoomThreadID: r.room,
			Source: "bot-room", EphemeralContext: eph, UserText: follow, FileParts: files,
		})
		o.setInCall(r, false)
	}
}

// roomSlot is one hold of a roomSem that can be given up and taken again.
type roomSlot struct {
	sem  roomSem
	held bool
}

func (s *roomSlot) acquire(ctx context.Context) error {
	if s.held {
		return nil
	}
	if err := s.sem.acquire(ctx); err != nil {
		return err
	}
	s.held = true
	return nil
}

func (s *roomSlot) release() {
	if s.held {
		s.held = false
		s.sem.release()
	}
}

// roomHeldWait is how long a HELD bot waits before thinking again, at
// first: the backoff, plus the first yield while a teammate that has
// spoken less is at work.
func (o *Orchestrator) roomHeldWait(r *roomRunner, held int) time.Duration {
	d := roomHeldBackoff*time.Duration(min(max(held, 1), 3)) + roomJitter(roomHeldBackoff)
	o.mu.Lock()
	if st := o.rooms[r.room]; st != nil && st.yieldLocked(r) {
		d += roomYieldDelay()
	}
	o.mu.Unlock()
	return d
}

// roomDeferDraft holds a finished draft back while a teammate that has
// spoken less than this bot is at work (see roomSpokenDeferPoll): until
// that is over, someone posts, or roomSpokenYieldMax has passed. A quiet
// reply never waits. release gives the thinking slot up the first time it
// does.
func (o *Orchestrator) roomDeferDraft(ctx context.Context, r *roomRunner, bot *BotProfile, text string, release func()) error {
	text = strings.TrimSpace(text)
	if text == "" || personal.OpensQuiet(text) {
		return nil
	}
	start := time.Now()
	var posts uint64
	for waited := false; ; waited = true {
		o.mu.Lock()
		st := o.rooms[r.room]
		wait := !r.pausedRoom && st != nil && st.yieldLocked(r)
		if st != nil && !waited {
			posts = st.posts
		}
		moved := st != nil && st.posts != posts
		o.mu.Unlock()
		if !wait || moved || time.Since(start) >= roomSpokenYieldMax {
			if waited {
				stdlog.Printf("[Room] %s in %s: draft waited %s for the members that have spoken less", bot.Slug, r.room, time.Since(start).Round(time.Millisecond))
			}
			return nil
		}
		if !waited {
			release()
		}
		t := time.NewTimer(min(roomSpokenDeferPoll, roomSpokenYieldMax-time.Since(start)))
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// roomHeldPause waits out a HOLD: roomHeldWait, then roomAwaitCall.
// Rethinking all at once is what made the HOLDs: of seven bots that lost
// an item, one wins the next and the other six are HELD again; one after
// another, each reads what the last one posted.
func (o *Orchestrator) roomHeldPause(ctx context.Context, r *roomRunner, held int) error {
	return o.roomAwaitCall(ctx, r, o.roomHeldWait(r, held))
}

// roomAwaitCall waits d, then for as long as a teammate that goes before r
// is at work (yieldLocked) or one that r does not go before is in a model
// call (rethinkWaitLocked), as long as yieldLeft allows; then it claims the
// next call (inCall) in the same step, so two bots that waited for the same
// call never both start.
func (o *Orchestrator) roomAwaitCall(ctx context.Context, r *roomRunner, d time.Duration) error {
	start := time.Now()
	for {
		if d > 0 {
			t := time.NewTimer(d)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
		o.mu.Lock()
		st := o.rooms[r.room]
		left := time.Duration(0)
		if st != nil {
			left = st.yieldLeft(start, time.Now())
		}
		wait := left > 0 && (st.yieldLocked(r) || st.rethinkWaitLocked(r))
		if !wait {
			r.inCall = true
		}
		o.mu.Unlock()
		if !wait {
			return ctx.Err()
		}
		d = min(roomSpokenDeferPoll, left)
	}
}

// rethinkWaitLocked: a teammate that r does not go before is in a model
// call (or has claimed one). o.mu is held.
func (st *roomLaneState) rethinkWaitLocked(r *roomRunner) bool {
	for id, p := range st.runners {
		if id != r.botID && p.inCall && !st.goesBefore(r, p) {
			return true
		}
	}
	return false
}

func (o *Orchestrator) setInCall(r *roomRunner, v bool) {
	o.mu.Lock()
	r.inCall = v
	o.mu.Unlock()
}

// roomHeldFollow is the HELD reply a bot thinks again with, built once it
// has waited: what it was held for, anything posted while it waited, and
// the numbered list of everything posted since the owner's newest message.
func (o *Orchestrator) roomHeldFollow(r *roomRunner, bot *BotProfile, h *roomHold, log []RoomLine) (string, []any) {
	o.mu.Lock()
	seen := r.seen
	o.mu.Unlock()
	var later []RoomLine
	newest := seen
	for _, l := range log {
		newest = max(newest, l.Seq)
		if l.Seq > seen && l.Kind != "system" && !(l.Kind == "bot" && l.BotID == bot.ID) {
			later = append(later, l)
		}
	}
	o.mu.Lock()
	r.seen = max(r.seen, newest)
	o.mu.Unlock()
	posted, ok := roomPostedSinceOwner(log, bot.ID, roomHeldPostedWidth, roomSinceOwnerMax)
	if !ok {
		posted = nil
	} else if posted == nil {
		posted = []string{}
	}
	if h.peer != nil {
		return roomHeldRepeat(*h.peer, later, posted, h.held), roomFiles(roomHeldLines(later))
	}
	newer := append(h.newer, later...)
	return roomHeldFresh(newer, posted, h.held), roomFiles(roomHeldLines(newer))
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func maps2Clone(m map[string][]string) map[string][]string {
	if m == nil {
		return nil
	}
	out := make(map[string][]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func roomHasMember(room *BotRoomSummary, botID string) bool {
	for _, m := range room.Members {
		if m.BotID == botID && m.Enabled {
			return true
		}
	}
	return false
}

// ensureLane finds or makes the bot's lane thread, rotating one that grew
// long. fresh: the lane must be shown the recent history.
func (o *Orchestrator) ensureLane(ctx context.Context, host RoomHost, r *roomRunner, room *BotRoomSummary, bot *BotProfile, model string) (string, bool, error) {
	o.mu.Lock()
	lane, fresh := r.lane, r.fresh
	o.mu.Unlock()
	if lane == "" {
		lane = host.RoomLanes(ctx, room.ThreadID)[bot.ID]
	}
	if lane != "" && host.ThreadMessageCount(ctx, lane) > roomLaneRotateAt {
		stdlog.Printf("[Room] %s in %s: lane %s is long, starting a new one", bot.Slug, room.ThreadID, lane)
		o.mu.Lock()
		delete(o.laneOwners, lane)
		o.mu.Unlock()
		o.dropLane(ctx, host, lane)
		lane = ""
	}
	if lane == "" {
		id, err := host.CreateRoomLane(ctx, room.ThreadID, bot.ID, fmt.Sprintf("Room lane · %s · %s", bot.Name, room.Title), model)
		if err != nil {
			return "", false, err
		}
		lane, fresh = id, true
	}
	o.mu.Lock()
	r.lane = lane
	r.fresh = fresh
	o.laneOwners[lane] = r
	o.mu.Unlock()
	return lane, fresh, nil
}

type laneOutcome struct {
	text      string
	msgID     string
	err       string
	cancelled bool
	// unsent: the turn never got into the lane, which so was not shown its
	// message; busy: because another turn held the lane.
	unsent bool
	busy   bool
	data   *jsonx.Object
}

// model is the "provider:model" the turn ended on: a backup model when one
// had to step in, so not always the one it was asked with.
func (out laneOutcome) model(asked string) string {
	if m := turnModelOf(out.data); m != "" {
		return m
	}
	return asked
}

// waitLane registers the wait for the next end of a turn in lane.
func (o *Orchestrator) waitLane(lane string) chan laneDone {
	ch := make(chan laneDone, 1)
	o.mu.Lock()
	o.laneInitLocked()
	o.laneWaits[lane] = ch
	o.mu.Unlock()
	return ch
}

func (o *Orchestrator) unwaitLane(lane string, ch chan laneDone) {
	o.mu.Lock()
	if o.laneWaits[lane] == ch {
		delete(o.laneWaits, lane)
	}
	o.mu.Unlock()
}

// laneTurn runs one turn in a lane and waits for it to end. Only this
// member's runs use its lane, so a turn found in it is a leftover nobody
// waits for (one that did not stop in time, or one a restart resumed): it is
// cleared out first.
func (o *Orchestrator) laneTurn(ctx context.Context, host RoomHost, opts StartBotTurnOpts) laneOutcome {
	lane := opts.ThreadID
	deadline := time.Now().Add(roomLaneBusyWait)
	o.mu.Lock()
	leftover := o.laneLeft[lane]
	o.mu.Unlock()
	for {
		if leftover {
			o.clearLane(ctx, host, lane, deadline)
			if ctx.Err() != nil {
				return laneOutcome{cancelled: true, unsent: true}
			}
		}
		// Each try waits on a channel of its own: a leftover's end must not
		// be read as this turn's, or its old words are posted as the answer.
		shown := host.ThreadMessageCount(ctx, lane)
		ch := o.waitLane(lane)
		err := host.StartBotTurn(ctx, opts)
		if err == nil {
			return o.laneEnd(ctx, host, lane, ch, shown)
		}
		o.unwaitLane(lane, ch)
		busy := strings.Contains(err.Error(), "busy")
		switch {
		case ctx.Err() != nil:
			return laneOutcome{cancelled: true, unsent: true}
		case !busy || !time.Now().Before(deadline):
			return laneOutcome{err: err.Error(), unsent: true, busy: busy}
		}
		leftover = true
	}
}

// laneEnd waits for a started turn to end. shown is how many messages the
// lane had before it.
func (o *Orchestrator) laneEnd(ctx context.Context, host RoomHost, lane string, ch chan laneDone, shown int) laneOutcome {
	began := time.Now()
	idle := time.NewTimer(roomLaneIdle)
	defer idle.Stop()
	for {
		select {
		case d := <-ch:
			return laneResult(ctx, host, d)
		case <-ctx.Done():
			o.stopLane(host, lane, ch)
			// Stopped before its message was stored: the lane never saw it.
			return laneOutcome{cancelled: true, unsent: host.ThreadMessageCount(context.WithoutCancel(ctx), lane) <= shown}
		case <-idle.C:
			o.mu.Lock()
			seen := o.laneSeen[lane]
			o.mu.Unlock()
			if seen.Before(began) {
				seen = began
			}
			if left := roomLaneIdle - time.Since(seen); left > 0 {
				idle.Reset(left)
				continue
			}
			o.stopLane(host, lane, ch)
			return laneOutcome{err: roomLaneSilent}
		}
	}
}

// roomLaneSilent is the error of a turn ended by roomLaneIdle.
const roomLaneSilent = "timed out"

// laneAlive notes that a lane's turn is at work: something of it was
// broadcast just now.
func (o *Orchestrator) laneAlive(frame *jsonx.Object) {
	data, ok := jsonx.AsObject(frame.Val("data"))
	if !ok || data == nil {
		return
	}
	id, _ := data.Val("threadId").(string)
	if id == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.laneWaits[id] == nil {
		return
	}
	if o.laneSeen == nil {
		o.laneSeen = map[string]time.Time{}
	}
	o.laneSeen[id] = time.Now()
}

// stopLane stops the turn whose end ch waits for, and waits until it has
// ended, asking again while it runs on: a stop that comes before the turn is
// registered where it runs finds nothing to stop. One that will not end in
// roomPreemptWait is left behind, for the lane's next turn to clear.
func (o *Orchestrator) stopLane(host RoomHost, lane string, ch chan laneDone) {
	over := time.NewTimer(roomPreemptWait)
	defer over.Stop()
	for {
		host.StopGeneration(lane)
		select {
		case <-ch:
			return
		case <-time.After(roomLaneStopAgain):
		case <-over.C:
			o.mu.Lock()
			if o.laneWaits[lane] == ch { // else it ended just now
				delete(o.laneWaits, lane)
				o.laneLeft[lane] = true
			}
			o.mu.Unlock()
			return
		}
	}
}

// clearLane waits until the turn that holds lane is gone, stopping it, or
// until deadline.
func (o *Orchestrator) clearLane(ctx context.Context, host RoomHost, lane string, deadline time.Time) {
	ch := o.waitLane(lane)
	defer o.unwaitLane(lane, ch)
	tick := time.NewTicker(roomLanePoll)
	defer tick.Stop()
	ask := time.Now().Add(roomLaneStopAfter)
	var idle time.Time
	for {
		select {
		case <-ch:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := time.Now()
		if !host.IsGenerating(lane) {
			if idle.IsZero() {
				idle = now
			}
			if now.Sub(idle) >= roomLaneSettle {
				o.mu.Lock()
				delete(o.laneLeft, lane)
				o.mu.Unlock()
				return
			}
			continue
		}
		idle = time.Time{}
		if !now.Before(deadline) {
			return
		}
		if !now.Before(ask) {
			stdlog.Printf("[Room] lane %s: another turn is still in it, stopping it", lane)
			host.StopGeneration(lane)
			ask = time.Now().Add(roomLaneStopAgain)
		}
	}
}

func laneResult(ctx context.Context, host RoomHost, d laneDone) laneOutcome {
	out := laneOutcome{data: d.data}
	switch d.typ {
	case "generation_stopped":
		out.cancelled = true
	case "generation_error":
		out.err, _ = d.data.Val("error").(string)
		if out.err == "" {
			out.err = "generation failed"
		}
	default:
		out.msgID, _ = d.data.Val("assistantMessageId").(string)
		if out.msgID != "" {
			out.text = host.MessageText(context.WithoutCancel(ctx), out.msgID)
		}
	}
	return out
}

// observeLane hands a lane's end-of-turn frame to the run waiting for it.
func (o *Orchestrator) observeLane(threadID, typ string, data *jsonx.Object) bool {
	o.mu.Lock()
	ch := o.laneWaits[threadID]
	if ch != nil {
		delete(o.laneWaits, threadID)
	}
	delete(o.laneLeft, threadID)
	delete(o.laneSeen, threadID)
	_, isLane := o.laneOwners[threadID]
	o.mu.Unlock()
	if ch != nil {
		select {
		case ch <- laneDone{typ: typ, data: data}:
		default:
		}
		return true
	}
	return isLane
}

func (o *Orchestrator) recordLaneSpend(ctx context.Context, host RoomHost, room *BotRoomSummary, bot *BotProfile, out laneOutcome) {
	if out.data == nil {
		return
	}
	cost := turnCost(context.WithoutCancel(ctx), host, out.data)
	if cost <= 0 {
		return
	}
	o.Registry.RecordSpend(bot.ID, cost)
	o.recordRoomSpend(context.WithoutCancel(ctx), room.ThreadID, cost)
}

// turnModelOf is the model a finished turn's generation_completed data names,
// with its provider when the data has it apart.
func turnModelOf(data *jsonx.Object) string {
	if data == nil {
		return ""
	}
	model, _ := data.Val("model").(string)
	if provID, _ := data.Val("providerId").(string); model != "" && provID != "" && !strings.Contains(model, ":") {
		model = provID + ":" + model
	}
	return model
}

// turnCost is a finished turn's price from its generation_completed data.
func turnCost(ctx context.Context, host RoomHost, data *jsonx.Object) float64 {
	modelStr := turnModelOf(data)
	if modelStr == "" {
		return 0
	}
	usageObj, ok := jsonx.AsObject(data.Val("usage"))
	if !ok || usageObj == nil {
		return 0
	}
	uMap := map[string]any{}
	for _, k := range usageObj.Keys() {
		uMap[k] = usageObj.Val(k)
	}
	return host.CostOf(ctx, modelStr, uMap)
}

// laneFailed handles a failed bot turn. A rate limit backs off quietly and
// keeps the unread for the next try; an error only the owner can fix posts
// one short notice per backoff; a turn that never got into the lane is tried
// again, in a new lane when the old one stays busy. Anything else is logged,
// and when the owner waits for this member's answer the turn is tried once
// more, and the room is told when that fails too: silence would look as if
// it had nothing to say. A turn that went quiet (roomLaneSilent) is not tried
// again, it had its time.
func (o *Orchestrator) laneFailed(ctx context.Context, host RoomHost, r *roomRunner, room *BotRoomSummary, bot *BotProfile, out laneOutcome, prevSeen int64) {
	msg := out.err
	class := roomErrorClass(msg)
	if out.busy || (out.unsent && class == "") {
		class = "unsent"
	}
	o.mu.Lock()
	r.seen = prevSeen
	notice := false
	tries, stuck := 0, ""
	again := false
	switch class {
	case "unsent":
		r.unsent++
		tries = r.unsent
		if out.busy && tries >= roomLaneReplaceAt {
			stuck, r.lane, r.fresh = r.lane, "", true
			delete(o.laneOwners, stuck)
			delete(o.laneLeft, stuck)
		}
	case "rate":
		r.cooldown = time.Now().Add(roomRateLimitBackoff)
		r.pending = false
	case "operator":
		r.cooldown = time.Now().Add(roomOperatorFixBackoff)
		r.pending = false
		if time.Since(r.noticeAt) > roomOperatorFixBackoff {
			r.noticeAt = time.Now()
			notice = true
		}
	default:
		r.failed++
		if !r.owed.IsZero() {
			again = r.failed == 1 && msg != roomLaneSilent
			if notice = !again && time.Since(r.noticeAt) > roomFailedNotice; notice {
				r.noticeAt = time.Now()
			}
		}
	}
	o.mu.Unlock()
	switch class {
	case "unsent":
		if stuck != "" {
			stdlog.Printf("[Room] %s in %s: lane %s stays busy, starting a new one", bot.Slug, room.ThreadID, stuck)
			o.dropLane(context.WithoutCancel(ctx), host, stuck)
		}
		if tries > roomLaneRetryMax {
			stdlog.Printf("[Room] %s in %s: turn not started, waiting for the next message: %s", bot.Slug, room.ThreadID, firstLine(msg))
			return
		}
		wait := min(roomLaneRetry<<(tries-1), roomLaneRetryCap)
		stdlog.Printf("[Room] %s in %s: turn not started, trying again in %s: %s", bot.Slug, room.ThreadID, wait, firstLine(msg))
		o.wakeRunnerAt(r, wait)
	case "rate":
		o.pacer.onRateLimited()
		stdlog.Printf("[Room] %s in %s: rate limited, backing off %s (pacer %s): %s", bot.Slug, room.ThreadID, roomRateLimitBackoff, o.pacer.spacing(), firstLine(msg))
		o.wakeRunnerAt(r, roomRateLimitBackoff)
	case "operator":
		stdlog.Printf("[Room] %s in %s: needs the owner: %s", bot.Slug, room.ThreadID, firstLine(msg))
	default:
		stdlog.Printf("[Room] %s in %s: turn failed: %s", bot.Slug, room.ThreadID, firstLine(msg))
		if again {
			o.wakeRunnerAt(r, roomFailedRetry)
		}
	}
	if notice {
		host.PostRoomMessage(context.WithoutCancel(ctx), room.ThreadID,
			fmt.Sprintf("%s can't reply: %s", bot.Name, firstLine(msg)),
			nil, map[string]any{"type": "message", "status": "error", "title": bot.Name, "botId": bot.ID}, "room-system")
	}
}

func (o *Orchestrator) wakeRunnerAt(r *roomRunner, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r.putOff = true
	if r.retry != nil {
		return
	}
	r.retry = time.AfterFunc(d, func() { o.retryWake(r) })
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// ── Commit gate ─────────────────────────────────────────────────────────

// roomHold is why a draft was HELD: the newer messages it was not written
// against, or (peer) the teammate post it repeats.
type roomHold struct {
	held  int
	newer []RoomLine
	peer  *RoomLine
}

// commitLane passes a draft through the room's commit gate. It returns nil
// when the run is over (posted, silent or dropped), else why it was HELD,
// to think again. model is what the draft was written with.
func (o *Orchestrator) commitLane(ctx context.Context, host RoomHost, r *roomRunner, room *BotRoomSummary, bot *BotProfile, text, model string) *roomHold {
	text = strings.TrimSpace(text)
	if text == "" || personal.OpensQuiet(text) {
		stdlog.Printf("[Room] %s in %s: (no output)", bot.Slug, room.ThreadID)
		return nil
	}
	o.roomAwaitRouted(ctx, room.ThreadID)
	o.mu.Lock()
	st := o.roomStateLocked(room.ThreadID)
	o.mu.Unlock()

	st.commit.Lock()
	if ctx.Err() != nil {
		st.commit.Unlock()
		return nil
	}
	log := host.RoomLog(ctx, room.ThreadID, roomLogWindow)
	o.mu.Lock()
	seen := r.seen
	roomPaused := st.paused
	pausedSelf := r.pausedRoom
	owes, ownerHeld, heldRun := !r.owed.IsZero(), r.ownerHeld, r.heldRun
	// The owner waits for this member and has not heard from it.
	unanswered := owes && st.spoke[bot.ID] == 0
	directed := maps2Clone(st.directed)
	o.mu.Unlock()
	if roomPaused && !pausedSelf {
		st.commit.Unlock()
		stdlog.Printf("[Room] %s in %s: room paused, draft dropped", bot.Slug, room.ThreadID)
		return nil
	}
	allowPausedPost := roomPaused && pausedSelf

	// Freshness: anything a teammate or the owner posted that this draft
	// was not written against. A bot never shown the room (seen 0) passes,
	// and an answer the owner is waiting for is not held for what the owner
	// then put to others (stale counts the lines that do hold it).
	var newer []RoomLine
	stale, fromOwner := 0, 0
	newest := seen
	for _, l := range log {
		newest = max(newest, l.Seq)
		if seen > 0 && l.Seq > seen && l.Kind != "system" && !(l.Kind == "bot" && l.BotID == bot.ID) {
			newer = append(newer, l)
			if owes && directedAway(l, bot.ID, directed) {
				continue
			}
			stale++
			if l.Kind == "human" {
				fromOwner++
			}
		}
	}
	switch {
	case ownerHeld > 0 && (stale == fromOwner || heldRun >= roomOwnerWaits):
		// It has thought again for the owner. An owner who keeps writing
		// would hold a slow bot for good: this goes out, and its next turn,
		// already asked for, reads the rest.
		stale = 0
	case unanswered && heldRun >= roomHeldCeiling:
		// It thought again as often as it may, and the owner asked: its
		// answer goes out rather than nothing.
		stale = 0
	}
	if !allowPausedPost && stale > 0 {
		o.mu.Lock()
		if fromOwner > 0 {
			r.ownerHeld++
		}
		r.held++
		r.heldRun++
		held := r.held
		if held <= roomHeldCeiling {
			// It is shown them next. A dropped draft is not, so its next
			// wake still reads them as new.
			r.seen = max(r.seen, newest)
		}
		o.mu.Unlock()
		st.commit.Unlock()
		if held > roomHeldCeiling {
			stdlog.Printf("[Room] %s in %s: HELD %d times, draft dropped", bot.Slug, room.ThreadID, held-1)
			return nil
		}
		stdlog.Printf("[Room] %s in %s: HELD #%d (fresh: %d newer)", bot.Slug, room.ThreadID, held, len(newer))
		return &roomHold{held: held, newer: newer}
	}
	// A verbatim repeat of a teammate can never pass, however often it is
	// sent; a restatement of a post since the owner's word neither.
	if !allowPausedPost {
		if peer, ok := roomRepeatOf(log, bot.ID, text); ok {
			o.mu.Lock()
			r.held++
			held := r.held
			o.mu.Unlock()
			st.commit.Unlock()
			if held > roomHeldCeiling {
				stdlog.Printf("[Room] %s in %s: HELD %d times, draft dropped", bot.Slug, room.ThreadID, held-1)
				return nil
			}
			stdlog.Printf("[Room] %s in %s: HELD #%d (repeats %s)", bot.Slug, room.ThreadID, held, peer.Slug)
			return &roomHold{held: held, peer: &peer}
		}
		if since, _ := roomLoopState(log); since >= roomHardLoopCap && !unanswered {
			// The hard loop cap holds at the gate too: a bot still thinking when
			// the room reached it does not post past it.
			st.commit.Unlock()
			stdlog.Printf("[Room] %s in %s: loop cap (%d bot messages since the owner), draft dropped", bot.Slug, room.ThreadID, since)
			return nil
		}
	}
	author := o.Registry.AuthorOf(bot)
	author.Model = model
	msgID := host.PostRoomMessage(context.WithoutCancel(ctx), room.ThreadID, text, &author, nil, "bot-room")
	o.mu.Lock()
	r.held = 0
	st.botTurns++
	if msgID != "" {
		st.genPosted = true
		if st.spoke == nil {
			st.spoke = map[string]int{}
		}
		st.spoke[bot.ID]++
		st.posts++
		st.lastPostAt = time.Now()
	}
	o.mu.Unlock()
	st.commit.Unlock()
	stdlog.Printf("[Room] %s in %s: posted %q", bot.Slug, room.ThreadID, firstLine(text))
	if msgID == "" {
		return nil
	}
	bg := context.WithoutCancel(ctx)
	host.NotifyRoomReply(bg, room.ThreadID, msgID)
	o.afterRoomPost(bg, host, room.ThreadID, bot.ID)
	return nil
}

// afterRoomPost is what follows a bot's message in a room: the budget,
// goal tasks it unblocked, and everyone else reading it.
func (o *Orchestrator) afterRoomPost(ctx context.Context, host RoomHost, roomID, botID string) {
	fresh, stop := o.roomBudgetSpent(ctx, host, roomID)
	if fresh == nil || stop {
		o.emitRoomChanged(ctx, roomID)
		return
	}
	o.DispatchReadyGoalTasks(ctx, roomID)
	o.wakeRoomBots(ctx, fresh, botID, nil)
	o.emitRoomChanged(ctx, roomID)
}

// roomBudgetSpent reads the room and pauses it once its spend has reached
// its budget, saying so in the room; stop is true for a paused room. It holds
// the room's commit lock, so two bots finishing at once pause it and post
// the notice once, and no draft passes the gate between the check and the
// pause (pausing cancels every bot of the room).
func (o *Orchestrator) roomBudgetSpent(ctx context.Context, host RoomHost, roomID string) (*BotRoomSummary, bool) {
	o.mu.Lock()
	st := o.rooms[roomID]
	o.mu.Unlock()
	if st != nil {
		st.commit.Lock()
		defer st.commit.Unlock()
	}
	fresh, _ := o.GetRoom(ctx, roomID)
	if fresh == nil {
		return nil, true
	}
	if fresh.Paused {
		return fresh, true
	}
	if fresh.BudgetUsd == nil || fresh.SpentUsd < *fresh.BudgetUsd {
		return fresh, false
	}
	p := true
	reason := fmt.Sprintf("Room budget ($%.2f) reached", *fresh.BudgetUsd)
	_, _ = o.UpdateRoom(ctx, roomID, UpdateRoomInput{Paused: &p, PauseReason: &reason})
	stdlog.Printf("[Room] %s: budget $%.2f reached ($%.4f spent), paused", roomID, *fresh.BudgetUsd, fresh.SpentUsd)
	host.PostRoomMessage(ctx, roomID,
		fmt.Sprintf("Room budget ($%.2f) reached — paused until you raise it or continue.", *fresh.BudgetUsd),
		nil, map[string]any{"type": "report", "status": "skipped", "title": "Room Budget"}, "room-system",
	)
	return fresh, true
}

// roomRepeatOf is the teammate post text repeats: the newest teammate post
// word for word, or a post since the owner's last word it restates.
func roomRepeatOf(log []RoomLine, botID, text string) (RoomLine, bool) {
	for i := len(log) - 1; i >= 0; i-- {
		l := log[i]
		if l.Kind != "bot" || l.BotID == botID {
			continue
		}
		if strings.TrimSpace(l.Text) == text {
			return l, true
		}
		break
	}
	if id := roomRepeats(log, botID, "", text); id != "" {
		for _, l := range log {
			if l.ID == id {
				return l, true
			}
		}
	}
	return RoomLine{}, false
}

func roomHeldLine(l RoomLine, maxLen int) string {
	t := strings.Join(strings.Fields(l.Text), " ")
	if r := []rune(t); len(r) > maxLen {
		t = string(r[:maxLen]) + "…"
	}
	return fmt.Sprintf("  [%s]: %s", roomLineBrief(l, ""), t)
}

// roomHeldPostedWidth is how much of each post the HELD replies and the
// delta's numbered list show.
const roomHeldPostedWidth = 80

// roomHeldPosted is the numbered list of what is posted since the owner's
// newest message, for a HELD reply ("" when the window has no owner
// message, posted nil).
func roomHeldPosted(posted []string) string {
	if posted == nil {
		return ""
	}
	if len(posted) == 0 {
		return "\n\nPosted since the owner's newest message, in order:\n- nothing yet"
	}
	return "\n\nPosted since the owner's newest message, in order:\n" + strings.Join(posted, "\n")
}

func roomHeldLines(lines []RoomLine) []RoomLine {
	return lines[max(0, len(lines)-roomHeldShown):]
}

// roomHeldFresh is Cumora's freshness HELD envelope, with the numbered
// list of what is posted since the owner's newest message.
func roomHeldFresh(newer []RoomLine, posted []string, held int) string {
	shown := roomHeldLines(newer)
	lines := make([]string, 0, len(shown))
	for _, l := range shown {
		lines = append(lines, roomHeldLine(l, 200))
	}
	out := fmt.Sprintf("[Room] HELD — your reply was NOT posted. %d newer message(s) in the room you had not been shown:\n%s", len(newer), strings.Join(lines, "\n"))
	out += roomHeldPosted(posted)
	out += "\n\nYou have now seen these — re-decide against THIS state, then simply reply again: your next reply goes through. Usually your draft is now wrong. For a task that goes one item at a time (counting, a relay/chain), the next item is the one right after the LAST one posted — check the numbered list, never skip one. A teammate posting the item you had drafted does not finish the task: if the list shows the task still has items to come, the one right after the LAST is yours to post now. The work is DONE — reply \"(no output)\" — only when the task's last item is already posted, or, for anything that is not one item at a time, when a teammate above already said what you were about to."
	if held >= roomHeldEscalateAt {
		out += roomHeldEscalation(held, []string{
			"- if the task still has an item after the LAST one posted, post exactly that one (it passes now — you have been shown the state);",
			`- otherwise, or if you are unsure, reply "(no output)" and let a teammate take it. Silence is a valid answer; a late "catching up" post is worse than quiet.`,
		})
	}
	return out
}

// roomHeldRepeat is Cumora's verbatim-duplicate HELD envelope. Its default
// is silence: "pick a different angle" had bots reword a post they lost.
func roomHeldRepeat(peer RoomLine, later []RoomLine, posted []string, held int) string {
	out := fmt.Sprintf("[Room] HELD — your reply repeats a teammate's post:\n%s\n\nThey beat you to it, so it was not posted — and sent again, as is or reworded, it can never pass. Reply \"(no output)\": their post already covers it. Only if the owner's task still has an item nobody has posted (check the numbered list) post the item right after the LAST one instead.",
		roomHeldLine(peer, 400))
	if len(later) > 0 {
		later = roomHeldLines(later)
		lines := make([]string, 0, len(later))
		for _, l := range later {
			lines = append(lines, roomHeldLine(l, 200))
		}
		out += "\n\nPosted since:\n" + strings.Join(lines, "\n")
	}
	out += roomHeldPosted(posted)
	if held >= roomHeldEscalateAt {
		out += roomHeldEscalation(held, []string{
			`- reply "(no output)" — the usual answer: the teammate's post is in the room, and saying it again can never pass;`,
			"- only if the task still has an item after the LAST one posted, post exactly that one.",
		})
	}
	return out
}

func roomHeldEscalation(held int, exits []string) string {
	return fmt.Sprintf("\n\nThis is HELD #%d in this turn: the room keeps moving faster than you. Before you answer, check the numbered list of what is posted, then do ONE of these:\n%s", held, strings.Join(exits, "\n"))
}

// ── What a run is shown ─────────────────────────────────────────────────

// roomUnreadSince is what botID has not been shown: lines after seen that
// are not its own.
func roomUnreadSince(log []RoomLine, botID string, seen int64) []RoomLine {
	var out []RoomLine
	for _, l := range log {
		if l.Seq <= seen || (l.Kind == "bot" && l.BotID == botID) {
			continue
		}
		out = append(out, l)
	}
	return out
}

func roomFiles(lines []RoomLine) []any {
	var files []any
	for _, l := range lines {
		files = append(files, l.FileParts...)
	}
	return files
}

// roomDelta is the lane's new user message: the room's messages since
// seen (its own left out, they are already in the lane), or the recent
// history for a fresh lane. It starts with "[" so the turn does not tag it
// as the owner's. newest is the newest Seq it covers.
func roomDelta(room *BotRoomSummary, bot *BotProfile, log []RoomLine, seen int64, fresh bool) (string, int64, []any) {
	var newest int64
	for _, l := range log {
		newest = max(newest, l.Seq)
	}
	var lines []RoomLine
	header := fmt.Sprintf("[Room %q — new messages, oldest first]", room.Title)
	if fresh {
		lines = log
		if len(lines) > roomLaneFreshLines {
			lines = lines[len(lines)-roomLaneFreshLines:]
		}
		header = fmt.Sprintf("[Room %q — the latest messages, oldest first]", room.Title)
	} else {
		lines = roomUnreadSince(log, bot.ID, seen)
	}
	if len(lines) == 0 {
		return "", newest, nil
	}
	var b strings.Builder
	b.WriteString(header)
	b.WriteByte('\n')
	if len(lines) > roomDeltaMaxLines {
		fmt.Fprintf(&b, "(%d earlier messages not shown — `alma room history %s` has them)\n", len(lines)-roomDeltaMaxLines, room.ThreadID)
		lines = lines[len(lines)-roomDeltaMaxLines:]
	}
	for _, l := range lines {
		b.WriteString(roomLineFull(l, bot.ID, 2000))
		b.WriteByte('\n')
	}
	if !fresh {
		// The owner's message came in an earlier turn, and this shows only
		// part of what followed: the whole run since it, numbered, so the
		// next item is read off the list, not pieced together.
		if h := lastHumanIndex(log); h >= 0 && log[h].Seq <= seen {
			shownBots := 0
			for _, l := range lines {
				if l.Kind == "bot" {
					shownBots++
				}
			}
			if posted, _ := roomPostedSinceOwner(log, bot.ID, roomHeldPostedWidth, roomSinceOwnerMax); len(posted) > shownBots {
				b.WriteString("\nEverything posted since the owner's newest message, in order:\n")
				b.WriteString(strings.Join(posted, "\n"))
			}
		}
	}
	return strings.TrimSpace(b.String()), newest, roomFiles(lines)
}

// ── Routing ─────────────────────────────────────────────────────────────

const roomRouterSystem = `You route ONE message in a team chat where some teammates are AI agents.
The message names one or more agents, or replies to a message of theirs. Decide whether it is aimed at THEM, or at the room.
Answer "me" when the named agents are the ones expected to act or reply — a direct request, an assignment, a question put to them, a reply that is about their message ("what?", "why?", "redo this").
Answer "each" when the whole room is still expected to engage — an open question that merely cites someone, a reply whose words turn to everyone ("you all", "你们", "大家"), a broadcast, a roll call, a request for several independent opinions.
When you are unsure, answer "each". Waking an extra agent costs tokens; failing to wake the right one loses the message.
Respond ONLY with a single JSON object: {"responseMode": "me"|"each"}.`

// roomWideRE is wording that may turn a message to the whole room although
// it opens with a name; roomYouRE is a plural "you", which after several
// names means those. Such a message is left to the router, so a word too
// many here costs a model call, not an answer.
var (
	roomWideRE = lazyre.New(`(?i)\b(?:every(?:one|body)|any(?:one|body) else|who else|whole (?:room|team|group)|(?:the|any) others?|other (?:bots?|agents?|members?|teammates?|people)|rest of (?:you|the (?:room|team|group))|guys|folks)\b` +
		`|大家|大伙|各位|诸位|諸位|所有人|全体|全體|全员|全員|其他人|其它人|其余人|其餘人|其他(?:的)?(?:bot|机器人|機器人|成员|成員|同事)|每个人|每個人|每人|谁来|誰來|谁能|誰能|谁有|誰有|有谁|有誰|谁还|誰還` +
		`|みんな|みなさん|皆さん|他の人|他のメンバー|모두|여러분|다들|전원|다른 사람` +
		`|(?:^|[^\p{L}])(?:всем|всех|остальные|остальных|кто-нибудь|ребята|herkes|hepiniz|arkadaşlar|diğerleri|mọi người|cả nhóm|những người khác)(?:$|[^\p{L}])`)
	roomYouRE = lazyre.New(`(?i)\b(?:you all|y'all|all of you|each of you)\b|你们|你們|妳們|お前たち|あなたたち|너희|(?:^|[^\p{L}])(?:вы все|siz(?:ler)?|các bạn)(?:$|[^\p{L}])`)
	// roomStopRE is a message, its names left out, that tells whoever it is
	// for to stop: the one word that is not left until a turn is over.
	roomStopRE = lazyre.New(`(?i)^[\s\pP]*(?:(?:please|pls|just|ok(?:ay)?|no|hey)[\s\pP]+)*(?:(?:stop|cancel|abort|halt|never ?mind|hold on)\b|wait\s*(?:$|\pP|(?:a (?:sec|second|minute|moment)|no|not|stop)\b))` +
		`|^[\s\pP]*(?:你们|你們|你|都|全部|先|快|赶紧|趕緊|请|請|麻烦|麻煩|给我|給我|立刻|马上|馬上)*(?:停|住手|打住|算了|取消|等等|等一下|等下|等会|慢着|慢著|暂停|暫停|(?:别|別|不用|不要|不必)再?(?:做|弄|搞|写|寫|查|说|說|聊|回|回答|继续|繼續|管|改|跑|想|看)?了)` +
		`|^[\s\pP]*(?:止まって|止めて|やめて|ストップ|待って|キャンセル|그만|멈춰|중지|취소|잠깐|стоп|хватит|отмена|подожди|dur\b|durun|iptal|bekle|dừng|thôi|hủy)`)
)

// roomNoMentions is text without the members' names it calls.
func roomNoMentions(text string, members []BotProfile) string {
	rs := foldMention(text)
	for _, m := range slices.Backward(findMentions(rs, members)) {
		rs = slices.Delete(rs, m.at, m.end)
	}
	return string(rs)
}

// roomOpensWithName: text begins by calling a member ("@dev 看下…"), which
// is how people say whom they are talking to, and has no words that may
// mean the rest of the room too.
func roomOpensWithName(text string, members []BotProfile, wide bool) bool {
	ms := findMentions(foldMention(strings.TrimSpace(text)), members)
	return !wide && len(ms) > 0 && ms[0].at == 0
}

// routeRoomMessage is who a human message wakes: nil for everyone, else
// the bots it names, or with no names those whose messages it replies to
// (Cumora routing.ts: @all, no names, or everyone named → each). A message
// that opens with a name is for whom it names, and nobody is asked; for the
// others the router says whether it is aimed at them, or at the room
// (unsure → the room). With no verdict (no tool model, or it was too slow)
// the named ones are woken unless the words are for the room: a router that
// timed out used to wake everyone, and the fast ones answered what was put
// to a slow one (#701). msg is the message's line in the room, for what it
// replies to.
func (o *Orchestrator) routeRoomMessage(ctx context.Context, host RoomHost, room *BotRoomSummary, members []BotProfile, text string, msg RoomLine) []string {
	if mentionsAll(text, members) {
		return nil
	}
	named := ExtractMentionedBots(text, members, "", len(members), false)
	called := len(named) > 0
	if !called {
		named = roomQuotedBots(msg, members)
	}
	if len(named) == 0 || len(named) >= len(members) {
		return nil
	}
	var names, others []string
	ids := botIDs(named)
	words := roomNoMentions(text, members)
	wide := roomWideRE.MatchString(words) || (len(named) == 1 && roomYouRE.MatchString(words))
	if called && roomOpensWithName(text, members, wide) {
		stdlog.Printf("[Room] route in %s: opens with a name → me", room.ThreadID)
		return ids
	}
	for _, b := range members {
		label := fmt.Sprintf("%s (@%s)", b.Name, b.Slug)
		if slices.Contains(ids, b.ID) {
			names = append(names, label)
		} else {
			others = append(others, label)
		}
	}
	body := text
	if r := []rune(body); len(r) > 2000 {
		body = string(r[:2000])
	}
	replying := ""
	for _, q := range msg.Quotes {
		replying += fmt.Sprintf("\nIt replies to %s: > %s", q.label(""), q.passage())
	}
	if replying != "" {
		replying += "\n"
	}
	prompt := fmt.Sprintf("Named agents: %s\nOther agents in the room: %s\n%s\nMessage:\n%s", strings.Join(names, ", "), strings.Join(others, ", "), replying, body)
	rctx, cancel := context.WithTimeout(llmsession.With(ctx, room.ThreadID), roomRouteTimeout)
	raw := host.SmallText(rctx, roomRouterSystem, prompt, "")
	cancel()
	mode, by := "me", "no verdict"
	if m := roomRouteRE.FindStringSubmatch(raw); m != nil {
		mode, by = m[1], "router"
	} else if wide {
		mode = "each"
	}
	stdlog.Printf("[Room] route in %s: %s → %s (%s)", room.ThreadID, strings.Join(names, ", "), mode, by)
	if mode != "me" {
		return nil
	}
	return ids
}

// ── Triage ──────────────────────────────────────────────────────────────

func roomTriageInstructions(name string) string {
	return fmt.Sprintf(`You are Alma's room triage — a fast gate in front of teammate %q's expensive main brain. Each message shows whether it is NEW (unread), and "▸YOU" for this teammate's own messages.

Your ONE job is to keep NOISE off the big brain — that is ALL you suppress. Decide with a single PRINCIPLE, never a checklist of cases:

- If a HUMAN is involved or waiting → actionable=true, ALWAYS. ANY message from a human — a group message, an @mention, a greeting, an emoji, a directive, a question, a complaint, a "thanks" — deserves engagement, no matter how short, how casual, whether it repeats an earlier message, or whether the thread looks "wound down". A human reaching out to silence is the single worst failure. Also engage: a human-started activity still in motion (some of its items not posted yet), and genuine unfinished work assigned to you — which INCLUDES a peer agent directly asking YOU to decide or do something: any message that needs YOUR answer or action to move forward. That is work you owe, not a loop — actionable=true even though both of you are agents.

- The ONLY thing you suppress (actionable=false): the unread is purely AGENT-to-AGENT with NO authoritative open work behind it. Check "Open work state" in the input — an agent-only thread with NO active claim, where peers are just acking / agreeing / restating / trading open-ended "what do you think?", is exactly the noise you exist to suppress. Suppress it EVEN IF a peer's message is phrased as a question: an open-ended question with no claimed work and no human waiting does NOT obligate a reply — real teammates let such a thread wind down instead of ping-ponging forever. ENGAGE only when a human is involved/waiting, OR an active claim is present and your reply ADVANCES it, OR a peer is genuinely blocked on YOUR specific decision/action to move real work forward.

- A FINISHED TASK IS OVER. A human-started activity is in motion only while some of its items are still unposted. Compare the owner's request with the numbered list of what is posted since it: once its last item is posted (a relay's last character, the final number, every pick asked for), nothing more is owed — to the human either. A wrap-up or summary, a celebration, "done" / "收工", a recount or check of the result, a critique or correction of it, an apology, agreeing with or adding to a wrap-up, or an agent proposing to redo / restart / run another round → actionable=false, even right after the owner spoke. The owner having spoken a few minutes ago does not make agent chatter human-supervised, and nobody is waiting for a summary. Only the owner restarts or extends a finished task.

- When unsure, choose actionable=true. Err toward engaging; never leave a human hanging. You only GATE here — the big brain decides who replies, how, and how briefly by reading the room itself, so you don't need to.

Reply ONLY as strict JSON: {"actionable": boolean, "reason": "short factual reason", "promptNote": "one sentence telling the main brain what's needed (e.g. 'the owner's relay is still going — post the next character')"}.
Output ONLY the JSON object — no markdown fences, no text before or after. Keep "reason" to ONE short sentence.`, name)
}

// roomHumanActive: the owner spoke in the room within the active window.
// It only raises the loop floor, so a room with fewer members than its
// task has items laps to the end; Alma has no read presence, and the
// owner is in every room, so it is not told to triage as "watching".
func roomHumanActive(log []RoomLine, humanAt time.Time) bool {
	last := humanAt
	if h := lastHumanIndex(log); h >= 0 && log[h].At.After(last) {
		last = log[h].At
	}
	return !last.IsZero() && time.Since(last) < roomHumanActiveWindow
}

// directedAway: a human line routed to other members only.
func directedAway(l RoomLine, botID string, directed map[string][]string) bool {
	to, ok := directed[l.ID]
	return ok && l.Kind == "human" && !slices.Contains(to, botID)
}

// roomCaller is the teammate whose unread message calls botID by name
// ("@dev, can you check this?"), "" for none. "@all" calls nobody in
// particular.
func roomCaller(room *BotRoomSummary, botID string, unread []RoomLine) string {
	members := make([]BotProfile, 0, len(room.Members))
	for _, m := range room.Members {
		members = append(members, BotProfile{ID: m.BotID, Name: m.Name, Slug: m.Slug, Enabled: true})
	}
	for _, l := range slices.Backward(unread) {
		if l.Kind != "bot" || l.BotID == botID || mentionsAll(l.Text, members) {
			continue
		}
		if slices.Contains(botIDs(ExtractMentionedBots(l.Text, members, "", len(members), false)), botID) {
			return roomLineLabel(l)
		}
	}
	return ""
}

// roomTriageGate decides whether a woken bot thinks. Deterministic checks
// first (Cumora triage-core.ts), then the small model for bot-only news;
// that one fails closed. A teammate's "@name" is a deterministic one: the
// small model, or none being set, or the owner being away kept a called bot
// silent (Discord: 老李). why says which rule decided.
func (o *Orchestrator) roomTriageGate(ctx context.Context, host RoomHost, room *BotRoomSummary, bot *BotProfile, log, unread []RoomLine, directed map[string][]string, humanAt time.Time, turnModel string) (bool, string, string) {
	if len(unread) == 0 {
		return false, "", "empty-inbox"
	}
	human, news := false, false
	for _, l := range unread {
		switch {
		case l.Kind == "human" && !directedAway(l, bot.ID, directed):
			human, news = true, true
		case l.Kind == "bot":
			news = true
		}
	}
	if human {
		return true, "", "human"
	}
	if !news {
		return false, "", "system-only"
	}
	sinceHuman, distinct := roomLoopState(log)
	if by := roomCaller(room, bot.ID, unread); by != "" && sinceHuman < roomHardLoopCap {
		return true, by + ` called you by name. Do or answer what they ask of you; when it is only a thanks, an agreement or a wrap-up, reply "(no output)".`, "called by " + by
	}
	claimed := o.roomClaimed(ctx, room.ThreadID)
	if claimed || roomHumanActive(log, humanAt) {
		if sinceHuman >= roomHardLoopCap {
			return false, "", "loop-cap"
		}
	} else if sinceHuman > distinct {
		return false, "", "loop-cap (lapped)"
	}

	input := o.roomTriageInput(ctx, room, bot, log, unread, directed, claimed, sinceHuman)
	if err := o.triageSem.acquire(ctx); err != nil {
		return false, "", "cancelled"
	}
	defer o.triageSem.release()
	if err := o.pacer.gate(ctx); err != nil {
		return false, "", "cancelled"
	}
	sctx := llmsession.With(ctx, room.ThreadID)
	system := roomTriageInstructions(bot.Name)
	tctx, cancel := context.WithTimeout(sctx, roomTriageTimeout)
	t := parseRoomTriage(host.SmallText(tctx, system, input, ""))
	cancel()
	via := "tool model"
	if t == nil && turnModel != "" && ctx.Err() == nil {
		// No tool model (or no verdict from it): the bot's own model judges,
		// or every bot-only wake would fail closed and a relay would stop
		// after its first post.
		fctx, fcancel := context.WithTimeout(sctx, 2*roomTriageTimeout)
		t = parseRoomTriage(host.SmallText(fctx, system, input, turnModel))
		fcancel()
		via = turnModel
	}
	if t == nil {
		return false, "", "no verdict (" + via + ") — fails closed"
	}
	stdlog.Printf("[Room] triage %s in %s: actionable=%v (%s) %s", bot.Slug, room.ThreadID, t.Actionable, via, t.Reason)
	return t.Actionable, t.PromptNote, "triage: " + t.Reason
}

func (o *Orchestrator) roomTriageInput(ctx context.Context, room *BotRoomSummary, bot *BotProfile, log, unread []RoomLine, directed map[string][]string, claimed bool, sinceHuman int) string {
	line := func(l RoomLine, tag string) string {
		t := strings.Join(strings.Fields(l.Text), " ")
		if r := []rune(t); len(r) > 600 {
			t = string(r[:600]) + "…"
		}
		label := roomLineBrief(l, bot.ID)
		if to, ok := directed[l.ID]; ok && l.Kind == "human" {
			var slugs []string
			for _, m := range room.Members {
				if slices.Contains(to, m.BotID) {
					slugs = append(slugs, "@"+m.Slug)
				}
			}
			label += ", to " + strings.Join(slugs, " ")
		}
		if tag != "" {
			tag += " "
		}
		return fmt.Sprintf("%s[%s]: %s", tag, label, t)
	}
	unreadIDs := map[string]bool{}
	for _, l := range unread {
		unreadIDs[l.ID] = true
	}
	var context []RoomLine
	for _, l := range log {
		if !unreadIDs[l.ID] {
			context = append(context, l)
		}
	}
	if h := lastHumanIndex(context); h >= 0 && len(context)-h > 12 {
		// Keep the owner's request in view however long the run gets.
		context = append([]RoomLine{context[h]}, context[len(context)-11:]...)
	} else if len(context) > 12 {
		context = context[len(context)-12:]
	}
	var roster []string
	for _, m := range room.Members {
		if m.Enabled {
			roster = append(roster, fmt.Sprintf("%s (@%s)", m.Name, m.Slug))
		}
	}
	out := []string{
		fmt.Sprintf("Agent: %s (@%s)", bot.Name, bot.Slug),
		"Role: " + bot.Description,
		fmt.Sprintf("Group %q — members: %s", room.Title, strings.Join(roster, ", ")),
		"", "Unread inbox:",
	}
	for _, l := range unread {
		out = append(out, line(l, "NEW"))
	}
	out = append(out, "", "Recent visible context:")
	if len(context) == 0 {
		out = append(out, "(none)")
	}
	for _, l := range context {
		tag := ""
		if l.Kind == "bot" && l.BotID == bot.ID {
			tag = "▸YOU"
		}
		out = append(out, line(l, tag))
	}
	if h := lastHumanIndex(log); h >= 0 {
		owner := strings.Join(strings.Fields(log[h].Text), " ")
		if r := []rune(owner); len(r) > 400 {
			owner = string(r[:400]) + "…"
		}
		out = append(out, "", "Task progress — the owner's newest message, then everything posted since it, in order:", "  ["+roomLineBrief(log[h], bot.ID)+"]: "+owner)
		posted, _ := roomPostedSinceOwner(log, bot.ID, 120, roomSinceOwnerMax)
		if len(posted) == 0 {
			out = append(out, "  (nothing posted since)")
		}
		for _, p := range posted {
			out = append(out, "  "+p)
		}
	}
	claim := "no active claim"
	if claimed {
		if g, _ := o.Goals.GetActiveGoal(ctx, room.ThreadID); g != nil {
			claim = fmt.Sprintf("ACTIVE CLAIM: goal %q (%s)", g.Title, g.Status)
		}
	}
	attention := "; no human message is unread"
	if lastHumanIndex(log) < 0 {
		attention = " (no human attention in view)"
	}
	out = append(out, "",
		`Open work state — an ACTIVE CLAIM means a teammate owns real work here (a game/activity/deliverable in progress) — engage if your reply ADVANCES it; the task itself governs when it ends. An agent-only run with NO active claim, that is only acks / agreement / restating / open-ended "what do you think?", is a dead loop → actionable=false, EVEN IF the latest message is phrased as a question. This is overridden only when the latest message needs an answer or action from THIS agent (a direct request / your move), or a human is waiting:`,
		fmt.Sprintf("  %d agent message(s) since a human last spoke%s; %s", sinceHuman, attention, claim),
		"  When the task progress above shows the owner's task complete, it is over: anything more from agents is noise → actionable=false.",
		"",
		`Respond ONLY with a single JSON object: {"actionable": boolean, "reason": string, "promptNote": string}.`,
	)
	return strings.Join(out, "\n")
}

var errRoomNotReady = errors.New("room orchestrator is not ready")

// StopRoom stops every member of a room that is thinking (the owner pressed
// Stop); the room stays open and the next message wakes them again.
func (o *Orchestrator) StopRoom(roomThreadID string) int {
	n := o.cancelRoomLanes(roomThreadID)
	o.mu.Lock()
	if st := o.rooms[roomThreadID]; st != nil {
		for _, r := range st.runners {
			if r.retry != nil { // a wake put off is stopped too
				r.retry.Stop()
				r.retry = nil
			}
		}
	}
	o.mu.Unlock()
	o.syncRoomGenerating(roomThreadID)
	if n > 0 {
		o.emitRoomChanged(context.Background(), roomThreadID)
	}
	return n
}
