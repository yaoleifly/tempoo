package herdr

// Port of origin src/lib/herdr/chatStore.ts: one agent pane's conversation —
// a page of history, older pages on demand, and live items from
// /ws/herdr/chat. Goroutines replace the async loop; OnChange is called
// (from any goroutine) after every state change, and State returns an
// immutable snapshot: a new items slice is built on every change, never
// written in place, so the UI can hold one across frames.

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ChatPhase: loading | ready | unavailable (Code) | failed (Message).
type ChatPhase struct {
	Kind    string
	Code    string
	Message string
	// Miss: with no_agent_session, what the Mac tried (a Codex pane's
	// error.detail), so the empty chat can say why; nil when it didn't say.
	Miss *SessionMiss
}

// SessionMiss is the server's CodexSessionMiss: the pane's folder, the
// session folders looked in, and a session in that folder the pane could
// have started with the other panes that could have started it as well.
type SessionMiss struct {
	Cwd      string
	Searched []string
	Thread   string
	Rivals   []string
}

func sessionMiss(v any) *SessionMiss {
	d := chatJmap(v)
	cwd, ok := d["cwd"].(string)
	if !ok {
		return nil
	}
	strs := func(v any) []string {
		var out []string
		list, _ := v.([]any)
		for _, x := range list {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	thread, _ := d["thread"].(string)
	return &SessionMiss{Cwd: cwd, Searched: strs(d["searched"]), Thread: thread, Rivals: strs(d["rivals"])}
}

// ChatState is the TS ChatState.
type ChatState struct {
	Items        []ChatItem
	Phase        ChatPhase
	LoadingOlder bool
	HasOlder     bool
	// AppendCount is bumped when new items arrive at the bottom.
	AppendCount int
	Queued      []QueuedMessage
	Todos       []TodoItem
	Settings    *AgentSettings
	Home        string
	// Generation is bumped when the history starts over (another session):
	// the view drops its anchors rather than replay.
	Generation int
	// Sending: messages sent from here that neither the transcript nor
	// the queue shows yet, as user items, oldest first. A new chat's
	// first message shows at once, though the agent has written no
	// transcript (chat_sending.go).
	Sending []ChatItem
	// SentAs is, by the id of an item or a queued message, the id in
	// Sending it was shown under until it came: the view goes on with the
	// message it has on screen rather than take it down and put up another
	// (postmortem/629).
	SentAs map[string]string
	// Redo is the id in Sending of a message being sent again in place of
	// itself: what it takes the place of is not in Items (chat_redo.go).
	Redo string
}

var (
	// chatTickSilence is how long follow waits after seeing server ticks
	// before assuming the WebSocket is dead and reconnecting.
	chatTickSilence = 30 * time.Second
	// chatUntickSilence is how long follow waits before any tick arrives.
	chatUntickSilence = 90 * time.Second
	// chatUnavailableIdleWait is how long waitForNudge waits for a nudge on an
	// idle/unsupported pane; chatUnavailableWorkingWait is used while the agent
	// is actively working and its session/transcript can appear any moment.
	chatUnavailableIdleWait    = 15 * time.Second
	chatUnavailableWorkingWait = 2 * time.Second
	// chatRetryBase and chatRetryMax bound backoff when a reload keeps prior
	// items through an error/miss or follow repeatedly demands immediate
	// reloads without settling past chatSettleWindow.
	chatRetryBase    = time.Second
	chatRetryMax     = 5 * time.Second
	chatFastBase     = 250 * time.Millisecond
	chatSettleWindow = 2 * time.Second
)

func chatBackoff(base, maxD time.Duration, attempt int) time.Duration {
	if attempt <= 0 || base >= maxD {
		return min(base, maxD)
	}
	d := base
	for i := 0; i < attempt && d < maxD; i++ {
		d *= 2
	}
	return min(d, maxD)
}

// ChatStore follows one pane's conversation.
type ChatStore struct {
	Backend *ChatBackend
	PaneID  string
	// OnChange is called after every change, from any goroutine.
	OnChange func()
	// OnStepSummary is called when /ws/herdr/chat pushes a generated step-group
	// summary, from the stream goroutine.
	OnStepSummary func(segmentKey string, summaries map[string]any)

	mu             sync.Mutex
	state          ChatState
	index          map[string]int
	startIndex     int
	end            int
	mustReplace    bool
	hasServerTodos bool
	// n4 (4aafa602): the session the items on screen are from, as the
	// computer said.
	sessionID    string
	generation   int
	nudges       int
	working      bool
	cancel       context.CancelFunc
	followCancel context.CancelFunc
	runDone      chan struct{}
	nudgeCh      chan struct{}
	// missSince: when the computer began saying, of a chat with messages
	// on screen, that it has none (chatMissGrace).
	missSince time.Time
	// sentAfter: the last item the chat held when each shown message was
	// sent (by its id): a whole page has the message only after that one.
	sentAfter map[string]string
	// redo is the message being sent again, if one is (chat_redo.go).
	redo *chatRedo
}

// NewChatStore makes a store; Start begins following.
func NewChatStore(b *ChatBackend, paneID string) *ChatStore {
	return &ChatStore{
		Backend:     b,
		PaneID:      paneID,
		state:       ChatState{Phase: ChatPhase{Kind: "loading"}},
		index:       map[string]int{},
		mustReplace: true,
		nudgeCh:     make(chan struct{}, 1),
	}
}

// State is the current state.
func (s *ChatStore) State() ChatState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shownLocked(s.state)
}

// set applies patch under the lock, then notifies.
func (s *ChatStore) set(patch func(st *ChatState)) {
	s.mu.Lock()
	patch(&s.state)
	s.redoSettle()
	s.state.HasOlder = s.startIndex > 0
	s.state.Generation = s.generation
	fn := s.OnChange
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Start begins following; a second Start is a no-op.
func (s *ChatStore) Start() {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	prevDone := s.runDone
	done := make(chan struct{})
	s.runDone = done
	if s.nudgeCh == nil {
		s.nudgeCh = make(chan struct{}, 1)
	}
	s.mu.Unlock()
	go s.run(ctx, prevDone, done)
}

// Stop ends following.
func (s *ChatStore) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	followCancel := s.followCancel
	s.followCancel = nil
	s.mu.Unlock()
	if followCancel != nil {
		followCancel()
	}
	if cancel != nil {
		cancel()
	}
}

// Nudge: something about the pane changed that may mean a transcript now exists.
func (s *ChatStore) Nudge() {
	s.mu.Lock()
	s.nudges++
	ch := s.nudgeCh
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// SetWorking updates whether the pane's agent is currently working so an
// unavailable chat retries promptly while waiting for its session/transcript.
func (s *ChatStore) SetWorking(working bool) {
	s.mu.Lock()
	if s.working == working {
		s.mu.Unlock()
		return
	}
	s.working = working
	var ch chan struct{}
	if working {
		s.nudges++
		ch = s.nudgeCh
	}
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// SyncSession immediately restarts the live stream when the snapshot names a
// different non-empty session for this pane than the store currently shows.
func (s *ChatStore) SyncSession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	if s.sessionID == "" || s.sessionID == sessionID {
		s.mu.Unlock()
		return
	}
	s.mustReplace = true
	s.nudges++
	followCancel := s.followCancel
	s.followCancel = nil
	ch := s.nudgeCh
	s.mu.Unlock()
	if followCancel != nil {
		followCancel()
	}
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func chatSleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (s *ChatStore) nudgeCount() int {
	s.mu.Lock()
	n := s.nudges
	s.mu.Unlock()
	return n
}

func (s *ChatStore) sleepOrNudgeSince(ctx context.Context, seen int, d time.Duration) bool {
	s.mu.Lock()
	ch := s.nudgeCh
	if s.nudges != seen {
		s.mu.Unlock()
		return true
	}
	s.mu.Unlock()
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return false
		case <-ch:
			if s.nudgeCount() != seen {
				return true
			}
		}
	}
}

func (s *ChatStore) run(ctx context.Context, prevDone <-chan struct{}, done chan struct{}) {
	defer close(done)
	if prevDone != nil {
		select {
		case <-prevDone:
		case <-ctx.Done():
			return
		}
	}
	failStreak := 0
	fastStreak := 0
	for ctx.Err() == nil {
		seenNudges := s.nudgeCount()
		loaded := s.loadLatest(ctx)
		if ctx.Err() != nil {
			return
		}
		phase := s.State().Phase.Kind
		if phase == "unavailable" {
			failStreak, fastStreak = 0, 0
			s.waitForNudge(ctx)
			continue
		}
		if phase != "ready" {
			failStreak++
			fastStreak = 0
			if s.sleepOrNudgeSince(ctx, seenNudges, 2*chatRetryBase) && failStreak > 1 {
				chatSleep(ctx, chatFastBase)
			}
			continue
		}
		s.mu.Lock()
		replace := s.mustReplace
		s.mu.Unlock()
		if !loaded && replace {
			// Kept prior items through an error/miss (e.g. pane_not_found,
			// read_failed, HTTP error, or within chatMissGrace) while a full
			// replacement is still pending. Back off instead of entering
			// follow(), which returns followReplace without dialing and would
			// otherwise spin GET /api/herdr/chat without sleeping.
			wait := chatBackoff(chatRetryBase, chatRetryMax, failStreak)
			failStreak++
			fastStreak = 0
			if s.sleepOrNudgeSince(ctx, seenNudges, wait) && failStreak > 1 {
				chatSleep(ctx, chatFastBase)
			}
			continue
		}
		if loaded {
			failStreak = 0
		}
		followStart := time.Now()
		res := s.follow(ctx)
		if ctx.Err() != nil {
			return
		}
		settled := time.Since(followStart) >= chatSettleWindow
		if settled {
			fastStreak, failStreak = 0, 0
		}
		immediate := false
		switch res {
		case followReplace:
			s.mu.Lock()
			s.mustReplace = true
			s.mu.Unlock()
			immediate = true
		case followCatchUp:
			immediate = true
		default:
			s.mu.Lock()
			immediate = s.mustReplace
			s.mu.Unlock()
		}
		if immediate {
			if !loaded {
				wait := chatBackoff(chatRetryBase, chatRetryMax, failStreak)
				failStreak++
				fastStreak = 0
				if s.sleepOrNudgeSince(ctx, s.nudgeCount(), wait) && failStreak > 1 {
					chatSleep(ctx, chatFastBase)
				}
				continue
			}
			// Allow one immediate reload after a settled stream; back off if
			// follow keeps requesting immediate reloads without settling.
			if fastStreak > 0 {
				wait := chatBackoff(chatFastBase, chatRetryMax, fastStreak-1)
				if s.sleepOrNudgeSince(ctx, s.nudgeCount(), wait) && fastStreak > 1 {
					chatSleep(ctx, chatFastBase)
				}
			}
			fastStreak++
			continue
		}
		fastStreak = 0
		wait := chatRetryBase
		if !loaded {
			wait = chatBackoff(chatRetryBase, chatRetryMax, failStreak)
			failStreak++
		}
		if s.sleepOrNudgeSince(ctx, seenNudges, wait) && !settled {
			chatSleep(ctx, chatFastBase)
		}
	}
}

func (s *ChatStore) waitForNudge(ctx context.Context) {
	s.mu.Lock()
	seen := s.nudges
	ch := s.nudgeCh
	wait := chatUnavailableIdleWait
	if s.working && (s.state.Phase.Code == "no_agent_session" || s.state.Phase.Code == "transcript_not_found") {
		wait = chatUnavailableWorkingWait
	}
	s.mu.Unlock()
	changed := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.nudges != seen }
	t := time.NewTimer(wait)
	defer t.Stop()
	for !changed() && ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			return
		case <-ch:
		}
	}
	if changed() {
		chatSleep(ctx, 400*time.Millisecond)
	}
}

// chatMissGrace is how long the computer may say a chat with messages
// on screen has no conversation before they go. The pane's herdr read can
// fail for a moment (the merged snapshot lost a backend's panes for a
// poll), and its agent's session can be unknown for a moment while herdr
// looks again; the chat emptied out each time, put up "This pane's agent
// doesn't share a transcript" and stayed so until the next look, up to
// 15 seconds later. An agent that quit for real still clears it, a little
// later.
const chatMissGrace = 10 * time.Second

// chatKeepsThrough: whether a chat with messages keeps them through the
// error code its latest read got, given when such errors began (since,
// set here at the first). A reading error and a pane the computer can't
// find say nothing about the session, so they never empty it: a pane
// closed for good takes its chat away with it.
func chatKeepsThrough(code string, since *time.Time, now time.Time) bool {
	switch code {
	case "read_failed", "pane_not_found":
		return true
	}
	if since.IsZero() {
		*since = now
	}
	return now.Sub(*since) < chatMissGrace
}

func (s *ChatStore) chatPath(before int) string {
	q := url.Values{"pane": {s.PaneID}, "limit": {"60"}}
	if before >= 0 {
		q.Set("before", strconv.Itoa(before))
	}
	return "/api/herdr/chat?" + q.Encode()
}

func (s *ChatStore) loadLatest(ctx context.Context) bool {
	return s.loadLatestPage(ctx, true)
}

func (s *ChatStore) loadLatestPage(ctx context.Context, allowSince bool) bool {
	path, resume := s.n2LatestPathFor(allowSince)
	r, err := s.Backend.Get(ctx, path)
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		s.mu.Lock()
		s.missSince = time.Time{}
		s.mu.Unlock()
		s.set(func(st *ChatState) {
			if len(st.Items) == 0 {
				st.Phase = ChatPhase{Kind: "failed", Message: err.Error()}
			}
		})
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	j := chatJmap(r.JSON)
	if code, ok := chatJmap(j["error"])["code"].(string); ok {
		// A chat with messages on screen keeps them through a miss that
		// may be a moment's (chatKeepsThrough): emptied at once, the
		// whole conversation vanished for a herdr read that timed out.
		s.mu.Lock()
		keep := len(s.state.Items) > 0 && chatKeepsThrough(code, &s.missSince, time.Now())
		s.mu.Unlock()
		if keep {
			return false
		}
		// n4 (4aafa602): the pane has no conversation to show now (its
		// agent quit, or a new one hasn't written its first line), so the
		// old session's messages go; a reading error is the same session.
		s.set(func(st *ChatState) {
			st.Phase = ChatPhase{Kind: "unavailable", Code: code, Miss: sessionMiss(chatJmap(j["error"])["detail"])}
			if code == "read_failed" {
				return
			}
			st.Settings = nil
			s.mustReplace, s.sessionID, s.hasServerTodos = true, "", false
			s.generation++
			s.startIndex, s.end = 0, 0
			st.Items, st.Queued, st.Todos = s.indexed(nil), nil, nil
		})
		return false
	}
	page := ParseChatPage(j["page"])
	if page == nil {
		s.set(func(st *ChatState) {
			if len(st.Items) == 0 {
				st.Phase = ChatPhase{Kind: "failed", Message: fmt.Sprintf("The computer answered with HTTP %d.", r.Status)}
			}
		})
		return false
	}
	home, _ := j["home"].(string)
	queued := ParseQueued(j["queued"])
	rawTodos, hasServerTodos := j["todos"]
	var serverTodos []TodoItem
	if hasServerTodos {
		serverTodos = ParseTodos(rawTodos)
	}
	settings := ParseAgentSettings(j["settings"])
	session, _ := j["session_id"].(string)
	if ctx.Err() != nil {
		return false
	}
	refetch := false
	s.mu.Lock()
	sessionChanged := session != "" && s.sessionID != "" && session != s.sessionID
	shrank := s.end > 0 && page.End < s.end
	if resume && (s.mustReplace || sessionChanged || shrank || (s.end > 0 && page.Start > s.end && len(page.Items) == 0)) {
		if sessionChanged {
			s.sessionID = session
		}
		s.mustReplace = true
		refetch = true
	}
	s.mu.Unlock()
	if refetch {
		return s.loadLatestPage(ctx, false)
	}
	s.set(func(st *ChatState) {
		s.missSince = time.Time{}
		// n4 (4aafa602): another session than the one on screen, though no
		// stream said so (the link dropped while the pane moved on): merged,
		// the new session's page sat below the old one's whole talk.
		if session != "" && s.sessionID != "" && session != s.sessionID {
			s.mustReplace = true
		}
		if session != "" {
			s.sessionID = session
		}
		// ux57: a store taken up again after a while away, the latest page
		// past the end it has (or behind it after a file replacement): merged,
		// the chat would skip what came between or keep stale items.
		replaced := s.mustReplace || len(st.Items) == 0 || page.Start > s.end || (s.end > 0 && page.End < s.end)
		if replaced {
			// Another session is another file: following it from the old
			// file's offset replayed its history at the bottom of the chat.
			st.Items = s.indexed(page.Items)
			s.saidLocked(st)
			s.startIndex = page.Start
			s.end = page.End
			s.generation++
			s.mustReplace = false
		} else {
			before := len(st.Items)
			arrived := s.newUserItems(page.Items)
			st.Items = s.upserted(st.Items, page.Items)
			s.arrivedLocked(st, arrived)
			if len(st.Items) != before {
				st.AppendCount++
			}
			s.end = max(s.end, page.End)
		}
		s.arrivedLocked(st, newQueued(st.Queued, queued))
		st.Queued = queued
		s.hasServerTodos = hasServerTodos
		if hasServerTodos {
			st.Todos = serverTodos
		} else if extracted, ok := ExtractTodosFromItems(page.Items); ok {
			st.Todos = extracted
		} else if replaced {
			st.Todos = nil
		}
		st.Settings = settings
		st.Home = home
		st.Phase = ChatPhase{Kind: "ready"}
	})
	return true
}

type followResult int

const (
	followClosed followResult = iota
	followCatchUp
	followReplace
)

// follow follows the transcript until the socket closes, times out, or
// detects offset/session drift.
func (s *ChatStore) follow(ctx context.Context) followResult {
	followCtx, followCancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.mustReplace {
		s.mu.Unlock()
		followCancel()
		return followReplace
	}
	s.followCancel = followCancel
	q := url.Values{"pane": {s.PaneID}, "from": {strconv.Itoa(s.end)}}
	s.mu.Unlock()
	defer func() {
		followCancel()
		s.mu.Lock()
		s.followCancel = nil
		s.mu.Unlock()
	}()
	conn, _, err := websocket.Dial(followCtx, s.Backend.WSURL("/ws/herdr/chat?"+q.Encode()), nil)
	if err != nil {
		return followClosed
	}
	conn.SetReadLimit(64 << 20)
	defer conn.CloseNow()
	ticked := false
	for {
		limit := chatUntickSilence
		if ticked {
			limit = chatTickSilence
		}
		readCtx, readCancel := context.WithTimeout(followCtx, limit)
		_, data, err := conn.Read(readCtx)
		readCancel()
		if err != nil {
			return followClosed
		}
		if ctx.Err() != nil {
			return followClosed
		}
		jv, err := ChatDecodeJSON(data)
		j, _ := jv.(map[string]any)
		if err != nil || j == nil {
			continue
		}
		switch j["type"] {
		case "tick":
			ticked = true
			e, hasEnd := chatJnum(j["end"])
			s.mu.Lock()
			s.missSince = time.Time{}
			curEnd := s.end
			s.mu.Unlock()
			if hasEnd && curEnd > 0 && int(e) < curEnd {
				return followReplace
			}
			if hasEnd && int(e) > curEnd {
				return followCatchUp
			}
		case "items":
			list, _ := j["items"].([]any)
			var fresh []ChatItem
			for _, x := range list {
				if it, ok := ParseChatItem(x); ok {
					fresh = append(fresh, it)
				}
			}
			end, hasEnd := chatJnum(j["end"])
			s.set(func(st *ChatState) {
				s.missSince = time.Time{}
				if hasEnd {
					s.end = int(end)
				}
				if len(fresh) > 0 {
					arrived := s.newUserItems(fresh)
					st.Items = s.upserted(st.Items, fresh)
					s.arrivedLocked(st, arrived)
					if extracted, ok := ExtractTodosFromItems(fresh); ok {
						st.Todos = extracted
					}
					st.AppendCount++
				}
			})
		case "todos":
			td := ParseTodos(j["todos"])
			s.set(func(st *ChatState) {
				s.missSince = time.Time{}
				s.hasServerTodos = true
				st.Todos = td
			})
		case "queued":
			q := ParseQueued(j["queued"])
			s.set(func(st *ChatState) {
				s.missSince = time.Time{}
				s.arrivedLocked(st, newQueued(st.Queued, q))
				st.Queued = q
			})
		case "settings":
			st2 := ParseAgentSettings(j["settings"])
			s.set(func(st *ChatState) {
				s.missSince = time.Time{}
				st.Settings = st2
			})
		case "step_summary":
			key, _ := j["segment_key"].(string)
			sums, _ := j["summaries"].(map[string]any)
			if key != "" && len(sums) > 0 && s.OnStepSummary != nil {
				s.OnStepSummary(key, sums)
			}
		case "session_changed":
			return followReplace
		}
	}
}

// LoadOlder loads the page before the oldest item, in the background.
func (s *ChatStore) LoadOlder() {
	s.mu.Lock()
	if s.startIndex <= 0 || s.state.LoadingOlder {
		s.mu.Unlock()
		return
	}
	start, gen := s.startIndex, s.generation
	s.mu.Unlock()
	s.set(func(st *ChatState) { st.LoadingOlder = true })
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		r, err := s.Backend.Get(ctx, s.chatPath(start))
		var page *ChatPage
		if err == nil {
			page = ParseChatPage(chatJmap(r.JSON)["page"])
		}
		s.set(func(st *ChatState) {
			st.LoadingOlder = false
			// The pane moved to another session meanwhile: this page is the old one's.
			if page == nil || gen != s.generation {
				return
			}
			fresh := make([]ChatItem, 0, len(page.Items)+len(st.Items))
			for _, it := range page.Items {
				if _, ok := s.index[it.ID]; !ok {
					fresh = append(fresh, it)
				}
			}
			s.startIndex = page.Start
			st.Items = s.indexed(append(fresh, st.Items...))
			if !s.hasServerTodos && len(st.Todos) == 0 {
				if extracted, ok := ExtractTodosFromItems(fresh); ok {
					st.Todos = extracted
				}
			}
		})
	}()
}

func (s *ChatStore) indexed(list []ChatItem) []ChatItem {
	s.index = make(map[string]int, len(list))
	for i, it := range list {
		s.index[it.ID] = i
	}
	return list
}

// upserted is current with fresh put in. States handed out share current,
// so an item already there is replaced in a copy; items that are all new
// are appended in place, past the end any earlier state reads, as copying
// a long session for each live item made every item cost the whole
// session.
func (s *ChatStore) upserted(current, fresh []ChatItem) []ChatItem {
	replaces := false
	for _, it := range fresh {
		if _, ok := s.index[it.ID]; ok {
			replaces = true
			break
		}
	}
	if !replaces {
		for _, it := range fresh {
			if _, ok := s.index[it.ID]; ok { // twice in fresh
				current[s.index[it.ID]] = it
				continue
			}
			s.index[it.ID] = len(current)
			current = append(current, it)
		}
		return current
	}
	items := make([]ChatItem, len(current), len(current)+len(fresh))
	copy(items, current)
	for _, it := range fresh {
		if i, ok := s.index[it.ID]; ok {
			items[i] = it
		} else {
			s.index[it.ID] = len(items)
			items = append(items, it)
		}
	}
	return items
}
