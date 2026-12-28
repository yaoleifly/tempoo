package herdr

// /ws/herdr/chat (index.ts serveChatStream): one pane's transcript
// followed, the items its agent appends pushed as they come, with the
// queue and the settings whenever they change. When the pane starts
// another session, or the file is replaced (shorter, an agy rewind, an agy
// copy giving way to agy's own transcript), the client is told
// session_changed and reloads. ChatStream is the stream past its socket;
// ServeChatSocket puts it on one.

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// index.ts's stream constants.
const (
	streamPollMS    = 350    // STREAM_POLL_MS
	agentCheckTicks = 6      // AGENT_CHECK_TICKS
	modelCheckTicks = 30     // MODEL_CHECK_TICKS
	agyIndexTicks   = 6      // AGY_INDEX_TICKS
	chatPingMS      = 20_000 // PING_MS
	chatTickMS      = 10_000 // CHAT_TICK_MS
)

// ChatSessionLeft is chatSessionLeft: whether a chat stream following
// followed has to start over: the pane is in another session, or, for pi
// (or a Codex pane that explicitly left its session via /new or /clear),
// in none. A Claude or Codex pane's session can otherwise be unknown for a
// moment, as across /clear; that keeps the stream.
func ChatSessionLeft(format, followed string, current any, paneKnown bool, explicitlyLeft ...bool) bool {
	if jsonx.Truthy(current) {
		return !jsSame(current, followed)
	}
	if !paneKnown {
		return false
	}
	if format == herdrtranscript.Pi {
		return true
	}
	return format == herdrtranscript.Codex && len(explicitlyLeft) > 0 && explicitlyLeft[0]
}

// ChatStream is one /ws/herdr/chat stream. Tick is the stream's 350 ms
// interval; Stop ends it.
type ChatStream struct {
	s         *Service
	r         *Runtime
	pane      string
	sessionID string
	t         *herdrtranscript.Transcript
	send      func(*jsonx.Object)
	release   func()

	mu       sync.Mutex
	stopped  bool
	offset   int64
	startIno uint64
	tools    map[string]*herdrtranscript.Item
	agents   map[string]*herdrtranscript.Item
	order    []string // agents' keys in the order they were first set (a Map's)
	piLive   *herdrtranscript.PiLiveFollow
	lastSent float64

	queued, todos, settings string
	queueChecked            int64
	models           string // JSON of the model config, "" for none
	modelsJS         any
	modelsAsking     bool
	modelsDone       chan struct{} // the look under way, for tests

	agentTicks, modelTicks, pathTicks int

	agy          bool
	branch       string
	agyCount     *float64
	agyTicks     int
	agyCopyTicks int
	agyPending   []herdrtranscript.AgyPendingFull

	// The look at agy's queue on its screen (agy_queue.go): when it was
	// last asked for, whether one is under way, and its end, for tests.
	agyQueueAt     float64
	agyQueueAsking bool
	agyQueueDone   chan struct{}
}

// ChatClose is how a stream ends: the socket's close code and reason.
type ChatClose struct {
	Code   int
	Reason string
}

// OpenChatStream is serveChatStream up to its first tick: nil with the
// close for a pane with no transcript (4404). from is the `from` query
// parameter; send gets each message as JSON.
func (s *Service) OpenChatStream(pane, from string, send func(*jsonx.Object)) (*ChatStream, *ChatClose) {
	r := s.Runtime
	r.Transcripts.Prepare(pane)
	found := r.Transcripts.For(pane)
	t := found.Reader(r.Images)
	if t == nil {
		code := found.Code
		if code == "" {
			code = "transcript_not_found"
		}
		return nil, &ChatClose{4404, code}
	}
	s.chatInit()
	c := &ChatStream{
		s: s, r: r, pane: pane, sessionID: found.SessionID, t: t, send: send,
		tools: map[string]*herdrtranscript.Item{}, agents: map[string]*herdrtranscript.Item{},
		queueChecked: -1,
	}
	// Open on a client: not idle, so it stays awake (sleep.ts).
	c.release = r.Use.Viewing(pane)
	s.registerChatStream(c)
	c.mu.Lock()
	defer c.mu.Unlock()
	// An offset past the end is another file's (a client still holding the
	// session it was in before); the client has just loaded the latest
	// page, so follow from the end.
	if n, ok := herdrtranscript.ParseInt(from); ok && n > 0 {
		c.offset = math.MaxInt64
		if n < math.MaxInt64 {
			c.offset = int64(n)
		}
	}
	if size, ino, ok := c.fileStat(); ok {
		c.startIno = ino
		if c.offset > size {
			c.offset = size
		}
	}
	c.piLive = c.piLiveFollow()
	// Seed recent tool calls so results that arrive later find their call,
	// and mark finished pi messages so a stale pi-live file never replays
	// them.
	if c.offset > 0 {
		if page, err := t.ReadBefore(c.offset, 40); err == nil {
			for _, it := range page.Items {
				if it.Tool != nil && !it.Tool.Done() {
					c.tools[it.Tool.ID()] = it
				}
			}
			t.KeepSaid(c.tools, page.Items)
			c.watchAgents(page.Items)
			c.finished(page.Items)
		}
	}
	c.lastSent = r.o.Now()
	c.checkModels()
	// An agy conversation that is rewound keeps its transcript, and its
	// later steps start again from an earlier index: the client reloads to
	// drop the abandoned branch.
	c.agy = t.Format == herdrtranscript.Agy
	if c.agy {
		c.agyAddPending(t.AgyPendingIn(0, c.offset))
		func() {
			index := herdrtranscript.AgyIndexEntry(t.Path)
			if _, err := t.AgyIndexed(index, nil); err != nil {
				return
			}
			if index != nil {
				c.agyCount = &index.Count
			}
			// Rewound between the client's page and this stream: the page is the old branch.
			after, err := t.AgyRewindAfter(c.offset)
			if err != nil {
				return
			}
			if after && c.offset > 0 {
				c.branch = "?"
				return
			}
			if b, err := t.AgyBranch(); err == nil {
				c.branch = b
			}
		}()
	}
	// Say so at once: a client only trusts the silence to mean a dead link
	// once it knows this Mac ticks.
	c.out(obj("type", "tick", "end", c.offset))
	// Any pi reply in flight goes out now, not a poll later.
	if live := c.nextLive(); live != nil {
		c.out(obj("type", "items", "items", herdrtranscript.ItemsJS(live), "end", c.offset))
		c.sendTodosFrom(live)
	}
	return c, nil
}

func (c *ChatStream) out(msg *jsonx.Object) {
	c.send(msg)
	c.lastSent = c.r.o.Now()
}

func (c *ChatStream) fileStat() (int64, uint64, bool) {
	st, err := os.Stat(c.t.Path)
	if err != nil {
		return 0, 0, false
	}
	return st.Size(), fileIno(st), true
}

// piLiveFollow is piLiveFollowFor: a pi or omp session file on this computer
// (its own folder, not a copy of another machine's) has its message being
// written followed.
func (c *ChatStream) piLiveFollow() *herdrtranscript.PiLiveFollow {
	if c.t.Format != herdrtranscript.Pi {
		return nil
	}
	sep := string(filepath.Separator)
	roots := []string{
		filepath.Join(c.r.o.Home, ".pi", "agent", "sessions") + sep,
		filepath.Join(c.r.o.Home, ".omp", "agent", "sessions") + sep,
		filepath.Join(c.r.o.Home, ".omp", "profiles") + sep,
	}
	id, ok := herdrtranscript.PiSessionIDOf(c.t.Path)
	if !ok || id == "" {
		return nil
	}
	for _, root := range roots {
		if strings.HasPrefix(c.t.Path, root) {
			return herdrtranscript.NewPiLiveFollow(c.t.Path, id, c.r.o.Home)
		}
	}
	return nil
}

func (c *ChatStream) finished(items []*herdrtranscript.Item) {
	if c.piLive == nil {
		return
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	c.piLive.Finished(ids)
}

func (c *ChatStream) nextLive() []*herdrtranscript.Item {
	if c.piLive == nil {
		return nil
	}
	return herdrtranscript.NextPiLive(c.piLive, c.t.ParsePiLive)
}

// watchAgents keeps the background subagents still running, watched until
// their meta file says they finished.
func (c *ChatStream) watchAgents(items []*herdrtranscript.Item) {
	if c.t.Format != herdrtranscript.Claude {
		return
	}
	for _, it := range items {
		if it.Tool != nil && it.Tool.Background() && !it.Tool.Done() {
			id := it.Tool.ID()
			if _, has := c.agents[id]; !has {
				c.order = append(c.order, id)
			}
			c.agents[id] = it
		}
	}
}

func (c *ChatStream) agentList() []*herdrtranscript.Item {
	out := make([]*herdrtranscript.Item, 0, len(c.agents))
	for _, id := range c.order {
		if it, has := c.agents[id]; has {
			out = append(out, it)
		}
	}
	return out
}

func (c *ChatStream) forgetAgent(id string) {
	delete(c.agents, id)
	for i, k := range c.order {
		if k == id {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

// sendQueue replays Claude Code's queue when the file moved: messages
// typed while the agent works wait there, and the file only changes when
// one is added or taken. agy's stands on its screen instead.
func (c *ChatStream) sendQueue() {
	if c.agy {
		c.sendAgyQueue()
	}
	if c.queueChecked == c.offset {
		return
	}
	c.queueChecked = c.offset
	if !c.agy {
		q, err := c.t.PendingQueue()
		if err != nil {
			return
		}
		markEditable(q, c.r.agyQueue.askedOf(c.pane))
		c.sayQueue(q)
	}
	// A reply or a /model or /effort changes what the picker shows.
	_ = c.sendSettings()
}

// sayQueue sends the queue when it differs from the one last sent.
func (c *ChatStream) sayQueue(q []herdrtranscript.QueuedMessage) {
	queue := herdrtranscript.QueueJS(q)
	if next := jsonx.MarshalString(queue); next != c.queued {
		c.queued = next
		c.out(obj("type", "queued", "queued", queue))
	}
}

// sendTodosFrom pushes the updated todo list when newly streamed items carry
// a todo update that differs from the last one sent on this stream.
func (c *ChatStream) sendTodosFrom(items []*herdrtranscript.Item) {
	todos, ok := herdrtranscript.ExtractTodosFromItems(items)
	if !ok {
		return
	}
	js := herdrtranscript.TodosJS(todos)
	if next := jsonx.MarshalString(js); next != c.todos {
		c.todos = next
		c.out(obj("type", "todos", "todos", js))
	}
}

func (c *ChatStream) sendSettings() error {
	current, err := c.t.AgentSettings()
	if err != nil {
		return err
	}
	js := current.JS(c.modelsJS)
	if now := jsonx.MarshalString(js); now != c.settings {
		c.settings = now
		c.out(obj("type", "settings", "settings", js))
	}
	return nil
}

// checkModels looks at the model config, which changes with no line in
// the transcript (a settings file edited, a Claude restarted with other
// variables), and sends it with the settings when it moves. The look runs
// off the tick, as Node's promise does.
func (c *ChatStream) checkModels() {
	if c.t.Format != herdrtranscript.Claude || c.modelsAsking {
		return
	}
	// Taken before the settings are read, as Node's flag is: settings that
	// throw leave it taken.
	c.modelsAsking = true
	settings, err := c.t.AgentSettings()
	if err != nil {
		return
	}
	done := make(chan struct{})
	c.modelsDone = done
	go func() {
		defer close(done)
		config, err := c.s.chat.models.Get(c.t.Path, c.sessionID, settings.Cwd)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.modelsAsking = false
		if err != nil || c.stopped {
			return
		}
		next, js := "", any(nil)
		if config != nil {
			js = config.JS()
			next = jsonx.MarshalString(js)
		}
		if next == c.models {
			return
		}
		c.models, c.modelsJS = next, js
		// Only once the client has had settings at all: the first ones come with the queue.
		if c.settings != "" {
			_ = c.sendSettings()
		}
	}()
}

// agyRewound is whether agy's conversation moved to another branch; agy's
// index is looked at every few ticks.
func (c *ChatStream) agyRewound() bool {
	c.agyTicks++
	if c.agyTicks%agyIndexTicks == 0 {
		index := herdrtranscript.AgyIndexEntry(c.t.Path)
		if _, err := c.t.AgyIndexed(index, c.agyCount); err != nil {
			return false
		}
		if index != nil {
			c.agyCount = &index.Count
		}
	}
	b, err := c.t.AgyBranch()
	return err == nil && b != c.branch
}

// paneSessionNow is svc.sessionOf (agent_session.value, nil for none) and
// svc.hasPane.
func (c *ChatStream) paneSessionNow() (current any, known bool) {
	p := c.r.PaneSession(c.pane)
	if p == nil {
		return nil, false
	}
	if as := objOf(p.Val("agent_session")); as != nil {
		current = as.Val("value")
	}
	return current, true
}

// Tick is one turn of the stream's interval; a close ends the stream.
func (c *ChatStream) Tick() *ChatClose {
	// An agent on another machine: its copy here is brought up to date for the next tick.
	c.r.Transcripts.Prepare(c.pane)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return nil
	}
	// The snapshot names the session; finding its file means scanning
	// folders, which is left to the client's reload.
	current, known := c.paneSessionNow()
	left := c.t.Format == herdrtranscript.Codex && c.r.CodexLeftSession(c.pane, c.sessionID)
	if ChatSessionLeft(c.t.Format, c.sessionID, current, known, left) {
		c.out(obj("type", "session_changed", "session_id", current))
		return &ChatClose{1000, "session changed"}
	}
	// The file was replaced under us (shorter, inode replaced, or resolved
	// transcript file moved): the client starts over rather than taking the
	// new file's history as new items or tailing a dead file.
	size, ino, sized := c.fileStat()
	replacedIno := sized && c.startIno > 0 && ino > 0 && ino != c.startIno
	c.pathTicks++
	pathMoved := false
	if c.pathTicks%agentCheckTicks == 0 {
		cur := c.r.Transcripts.For(c.pane)
		pathMoved = cur.Code == "" && cur.SessionID == c.sessionID && cur.Path != c.t.Path
	}
	// A copy of an agy conversation's database stands in until agy writes its own transcript.
	ownFile := false
	if c.agy && herdrtranscript.IsAgyHistoryCopy(c.t.Path) {
		c.agyCopyTicks++
		ownFile = c.agyCopyTicks%agyIndexTicks == 0 &&
			herdrtranscript.FindAgyTranscript(c.sessionID, herdrtranscript.AgyDataDirs(c.r.o.Home, c.r.o.Getenv)) != ""
	}
	if (sized && size < c.offset) || replacedIno || pathMoved || (c.agy && c.agyRewound()) || ownFile {
		c.out(obj("type", "session_changed", "session_id", c.sessionID))
		return &ChatClose{1000, "transcript replaced"}
	}
	if c.read() {
		c.out(obj("type", "session_changed", "session_id", c.sessionID))
		return &ChatClose{1000, "transcript replaced"}
	}
	if c.r.o.Now()-c.lastSent >= chatTickMS {
		c.out(obj("type", "tick", "end", c.offset))
	}
	// Forget finished calls so the map stays small on long sessions.
	if len(c.tools) > 200 {
		for k, v := range c.tools {
			if v.Tool != nil && v.Tool.Done() {
				delete(c.tools, k)
			}
		}
	}
	return nil
}

func (c *ChatStream) agyAddPending(list []herdrtranscript.AgyPendingFull) {
	for _, p := range list {
		replaced := false
		for i := range c.agyPending {
			if c.agyPending[i].Offset == p.Offset {
				c.agyPending[i] = p
				replaced = true
				break
			}
		}
		if !replaced {
			c.agyPending = append(c.agyPending, p)
			if len(c.agyPending) > 32 {
				c.agyPending = c.agyPending[len(c.agyPending)-32:]
			}
		}
	}
}

// read is the tick's try: a failure (the file mid-rotation) skips the
// rest until the next tick. Returns true if the file shrank mid-tick.
func (c *ChatStream) read() bool {
	prevOffset := c.offset
	items, next, err := c.t.ReadFrom(c.offset, c.tools)
	if err != nil {
		return false
	}
	if next < c.offset {
		return true
	}
	if len(items) > 0 || next != c.offset {
		c.offset = next
		if c.agy && c.offset > prevOffset {
			c.agyAddPending(c.t.AgyPendingIn(prevOffset, c.offset))
		}
		c.watchAgents(items)
		c.finished(items)
		c.out(obj("type", "items", "items", herdrtranscript.ItemsJS(items), "end", c.offset))
		c.sendTodosFrom(items)
	}
	// Late-arriving transcript_full.jsonl: re-emit any previously truncated
	// agy step with its full copy once transcript_full.jsonl catches up.
	if c.agy && len(c.agyPending) > 0 {
		upgraded, remaining := c.t.AgyUpgradePending(c.agyPending, c.tools)
		c.agyPending = remaining
		if len(upgraded) > 0 {
			c.out(obj("type", "items", "items", herdrtranscript.ItemsJS(upgraded), "end", c.offset))
			c.sendTodosFrom(upgraded)
		}
	}
	// pi's reply while it is written, which its session file has only once it is done.
	if live := c.nextLive(); live != nil {
		c.out(obj("type", "items", "items", herdrtranscript.ItemsJS(live), "end", c.offset))
		c.sendTodosFrom(live)
	}
	c.sendQueue()
	// agy's model, level and mode move with no line in the transcript
	// (/model, /effort, Shift+Tab): its log says, looked at every few ticks.
	if c.agy && c.settings != "" && c.agyTicks%agyIndexTicks == 0 {
		if err := c.sendSettings(); err != nil {
			return false
		}
	}
	c.modelTicks++
	if c.modelTicks%modelCheckTicks == 0 {
		c.checkModels()
	}
	if len(c.agents) > 0 {
		c.agentTicks++
		if c.agentTicks%agentCheckTicks == 0 {
			settled, err := herdrtranscript.SettleBackgroundSubagents(c.t.Path, c.agentList(), time.UnixMilli(int64(c.r.o.Now())))
			if err != nil {
				return false
			}
			for _, it := range settled {
				id := it.Tool.ID()
				c.forgetAgent(id)
				if call := c.tools[id]; call != nil && call.Tool != nil {
					call.Tool.MarkDone()
				}
			}
			if len(settled) > 0 {
				c.out(obj("type", "items", "items", herdrtranscript.ItemsJS(settled), "end", c.offset))
			}
		}
	}
	return false
}

// sendStepSummary pushes an async step-group summary update while the stream is open.
func (c *ChatStream) sendStepSummary(msg *jsonx.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	c.out(msg)
}

// Stop ends the stream: the pane no longer counts as viewed.
func (c *ChatStream) Stop() {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.stopped = true
	c.mu.Unlock()
	if c.s != nil {
		c.s.unregisterChatStream(c)
	}
	if c.release != nil {
		c.release()
	}
}

// waitModels waits for the model look under way (tests).
func (c *ChatStream) waitModels() {
	c.mu.Lock()
	done := c.modelsDone
	c.mu.Unlock()
	if done != nil {
		<-done
	}
}

// ChatConn is the socket a chat stream is served on.
type ChatConn interface {
	Send(msg []byte)
	Close(code int, reason string)
}

// ServeChat is serveChatStream on conn until ctx ends (the socket closed)
// or the stream closes it. The socket's pings are the caller's
// (keepAlive).
func (s *Service) ServeChat(ctx context.Context, pane, from string, conn ChatConn) {
	if s.Runtime == nil {
		conn.Close(1011, "herdr is not available")
		return
	}
	c, closed := s.OpenChatStream(pane, from, func(m *jsonx.Object) { conn.Send(jsonx.Marshal(m)) })
	if closed != nil {
		conn.Close(closed.Code, closed.Reason)
		return
	}
	defer c.Stop()
	t := time.NewTicker(streamPollMS * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if closed := c.Tick(); closed != nil {
			conn.Close(closed.Code, closed.Reason)
			return
		}
	}
}
