package server

// G28b: a background shell's completion while the lazy Node child is idle
// — electron/services/backgroundTaskResume.ts and server.ts
// setupBackgroundTaskResume, handleBackgroundCompletion,
// handleBackgroundConsumed, scheduleBgResume and flushBgResume. A shell Go
// runs for a Node-less turn sends its notices through the turn's bridge
// (turns/localbash.go); while Node is idle they stop here instead of
// waking it:
//
//   - "shell-start" / "shell-end": Go counts its own shells already
//     (turns.RunningBackgroundShells, run-status);
//   - "done": the completion is pending for its thread, deduped by id, and
//     flushed after the same debounce, deferrals while the thread is busy
//     and per-minute backstop as Node's;
//   - "consumed": the id is dropped from what is pending and suppresses a
//     late completion for five minutes.
//
// The flush starts the background-resume turn itself (step 2, resume): the
// automated user message of flushBgResume, sent as a generate_response Go
// started (StartTurn), which the idle driver prepares and runs Node-less.
// A send it gives back goes to Node as it is, and a model pick Go cannot
// make hands the completions to Node ("done"), which resumes the thread as
// it always did. A user's send while completions are pending takes them
// as its ephemeral context (drainBgCompletionsForUserTurn, idleBuild's
// bgFold); one during a Node-less background-resume turn stops that turn
// first (threads/localsteer.go). When Node wakes for anything else, what
// Go kept goes to it once it is up (handover): the running shells'
// "shell-start" and the pending completions' "done". Kill switch
// ALMA_NODE_BG_RESUME=1.

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turns"
)

func bgResumeInGo() bool { return os.Getenv("ALMA_NODE_BG_RESUME") != "1" }

// BG_RESUME_* (electron/server.ts).
const (
	bgDebounce     = 1500 * time.Millisecond
	bgDeferEvery   = 2 * time.Second
	bgMaxDeferrals = 900
	bgMaxPerMin    = 6
	bgConsumedTTL  = 5 * time.Minute
)

// bgCompletion is BackgroundCompletion's fields the resume reads; raw is
// the completion as the shell sent it (what Node gets).
type bgCompletion struct {
	ThreadID   string   `json:"threadId"`
	Kind       string   `json:"kind"`
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	OK         bool     `json:"ok"`
	Summary    string   `json:"summary"`
	DurationMs *float64 `json:"durationMs,omitempty"`
	FullyRead  bool     `json:"fullyRead"`
	Killed     bool     `json:"killed"`
	raw        any
}

func readBgCompletion(v any) (bgCompletion, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return bgCompletion{}, false
	}
	var c bgCompletion
	if json.Unmarshal(b, &c) != nil {
		return bgCompletion{}, false
	}
	c.raw = v
	return c, true
}

// bgPending is one thread's pending completions in insertion order (a Map
// keyed by registry id).
type bgPending struct {
	ids []string
	m   map[string]bgCompletion
}

func (p *bgPending) set(c bgCompletion) {
	if _, ok := p.m[c.ID]; !ok {
		p.ids = append(p.ids, c.ID)
	}
	p.m[c.ID] = c
}

func (p *bgPending) del(id string) bool {
	if _, ok := p.m[id]; !ok {
		return false
	}
	delete(p.m, id)
	for i, x := range p.ids {
		if x == id {
			p.ids = append(p.ids[:i:i], p.ids[i+1:]...)
			break
		}
	}
	return true
}

func (p *bgPending) items() []bgCompletion {
	out := make([]bgCompletion, 0, len(p.ids))
	for _, id := range p.ids {
		out = append(out, p.m[id])
	}
	return out
}

// bgResumes is APIServer's bgResume* state for what Go keeps.
type bgResumes struct {
	// hooks (the server's; tests set their own)
	nodeIdle func() bool
	busy     func(threadID string) bool
	exists   func(threadID string) bool
	toNode   func(c bgCompletion)
	// resume runs the background-resume turn in Go; nil or false: Node's.
	resume func(threadID string, items []bgCompletion) bool
	now    func() time.Time
	after  func(d time.Duration, f func()) func() // returns stop

	mu        sync.Mutex
	pending   map[string]*bgPending
	timers    map[string]func()
	deferrals map[string]int
	recent    map[string][]time.Time
	consumed  map[string]time.Time
}

func (b *bgResumes) init() {
	if b.pending == nil {
		b.pending = map[string]*bgPending{}
		b.timers = map[string]func(){}
		b.deferrals = map[string]int{}
		b.recent = map[string][]time.Time{}
		b.consumed = map[string]time.Time{}
	}
	if b.now == nil {
		b.now = time.Now
	}
	if b.after == nil {
		b.after = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
}

// op is Runner.BgShells: true = Go took the notice.
func (b *bgResumes) op(req nodebridge.TurnBashRequest) bool {
	if req.Op == "consumed" {
		// Whoever holds the completion, Go's copy goes: one handed to Node
		// later must not carry an id the model already read.
		b.markConsumed(req.ID)
	}
	if !b.nodeIdle() {
		return false
	}
	switch req.Op {
	case "consumed", "shell-start", "shell-end":
		return true
	case "done":
		c, ok := readBgCompletion(req.Completion)
		if !ok {
			return false
		}
		b.complete(c)
		return true
	}
	return false
}

// markConsumed is handleBackgroundConsumed.
func (b *bgResumes) markConsumed(id string) {
	if id == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	now := b.now()
	for k, ts := range b.consumed {
		if now.Sub(ts) > bgConsumedTTL {
			delete(b.consumed, k)
		}
	}
	b.consumed[id] = now
	for tid, p := range b.pending {
		if p.del(id) && len(p.ids) == 0 {
			delete(b.pending, tid)
		}
	}
}

// complete is handleBackgroundCompletion.
func (b *bgResumes) complete(c bgCompletion) {
	if c.ThreadID == "" {
		return
	}
	b.mu.Lock()
	b.init()
	if at, ok := b.consumed[c.ID]; ok && b.now().Sub(at) <= bgConsumedTTL {
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	if c.FullyRead && c.Killed && !c.OK {
		log.Printf("[BGResume] suppressing fully-read killed completion %s (%s)", c.ID, c.Label)
		b.markConsumed(c.ID)
		return
	}
	if !b.exists(c.ThreadID) {
		return // thread deleted — nothing to resume
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pending[c.ThreadID]
	if p == nil {
		p = &bgPending{m: map[string]bgCompletion{}}
		b.pending[c.ThreadID] = p
	}
	p.set(c)
	b.scheduleLocked(c.ThreadID, bgDebounce)
}

// scheduleLocked is scheduleBgResume.
func (b *bgResumes) scheduleLocked(threadID string, d time.Duration) {
	if _, ok := b.timers[threadID]; ok {
		return // a flush is already pending
	}
	b.timers[threadID] = b.after(d, func() {
		b.mu.Lock()
		delete(b.timers, threadID)
		b.mu.Unlock()
		b.flush(threadID)
	})
}

// flush is flushBgResume.
func (b *bgResumes) flush(threadID string) {
	b.mu.Lock()
	p := b.pending[threadID]
	if p == nil || len(p.ids) == 0 {
		b.mu.Unlock()
		return
	}
	if !b.nodeIdle() {
		// Node woke since: its own flush takes them from here.
		items := p.items()
		delete(b.pending, threadID)
		delete(b.deferrals, threadID)
		b.mu.Unlock()
		b.hand(items)
		return
	}
	if b.busy(threadID) {
		// The running turn owns these results; resume once it ends.
		n := b.deferrals[threadID] + 1
		if n <= bgMaxDeferrals {
			b.deferrals[threadID] = n
			b.scheduleLocked(threadID, bgDeferEvery)
		} else {
			delete(b.deferrals, threadID)
			delete(b.pending, threadID)
			log.Printf("[BGResume] thread %s stayed busy too long; dropping %d pending completion(s)", threadID, len(p.ids))
		}
		b.mu.Unlock()
		return
	}
	delete(b.deferrals, threadID)
	now := b.now()
	var recent []time.Time
	for _, ts := range b.recent[threadID] {
		if now.Sub(ts) < time.Minute {
			recent = append(recent, ts)
		}
	}
	if len(recent) >= bgMaxPerMin {
		wait := time.Minute - now.Sub(recent[0]) + 250*time.Millisecond
		b.recent[threadID] = recent
		log.Printf("[BGResume] thread %s resume rate-limited; deferring %ds", threadID, int((wait+500*time.Millisecond)/time.Second))
		b.scheduleLocked(threadID, wait)
		b.mu.Unlock()
		return
	}
	items := p.items()
	delete(b.pending, threadID)
	b.recent[threadID] = append(recent, now)
	b.mu.Unlock()
	if b.resume != nil && b.resume(threadID, items) {
		return
	}
	b.hand(items)
}

// hand gives Node the completions (its flush resumes the thread).
func (b *bgResumes) hand(items []bgCompletion) {
	for _, c := range items {
		b.toNode(c)
	}
}

// handover runs once Node is up after a wake: everything still pending
// goes to Node.
func (b *bgResumes) handover() {
	b.mu.Lock()
	b.init()
	var items []bgCompletion
	for tid, p := range b.pending {
		items = append(items, p.items()...)
		delete(b.pending, tid)
	}
	for tid, stop := range b.timers {
		stop()
		delete(b.timers, tid)
	}
	b.deferrals = map[string]int{}
	b.mu.Unlock()
	if len(items) > 0 {
		log.Printf("[BGResume] Node is up: %d pending completion(s) handed to it", len(items))
	}
	b.hand(items)
}

// requeue puts items a flush took back as pending, to flush again after a
// deferral (the thread turned busy between the flush's check and its
// start).
func (b *bgResumes) requeue(threadID string, items []bgCompletion) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	p := b.pending[threadID]
	if p == nil {
		p = &bgPending{m: map[string]bgCompletion{}}
		b.pending[threadID] = p
	}
	for _, c := range items {
		if _, ok := p.m[c.ID]; !ok {
			p.set(c)
		}
	}
	b.scheduleLocked(threadID, bgDeferEvery)
}

// peek is the thread's pending completions, left pending.
func (b *bgResumes) peek(threadID string) []bgCompletion {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.pending[threadID]; p != nil {
		return p.items()
	}
	return nil
}

// drain is drainBgCompletionsForUserTurn's take of what peek read: each id
// consumed (also out of what is pending), the scheduled flush and the
// deferrals gone.
func (b *bgResumes) drain(threadID string, items []bgCompletion) {
	for _, c := range items {
		b.markConsumed(c.ID)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	if p := b.pending[threadID]; p == nil || len(p.ids) == 0 {
		if stop, ok := b.timers[threadID]; ok {
			stop()
			delete(b.timers, threadID)
		}
		delete(b.deferrals, threadID)
	}
}

// bgCompletionLines is formatBgCompletionLines.
func bgCompletionLines(items []bgCompletion) string {
	lines := make([]string, 0, len(items))
	for _, c := range items {
		status := "❌ failed"
		if c.OK {
			status = "✅ succeeded"
		}
		dur := ""
		if c.DurationMs != nil && *c.DurationMs >= 0 {
			dur = " (" + formatSubagentDuration(int64(*c.DurationMs)) + ")"
		}
		tool := "TaskOutput"
		if c.Kind == "shell" {
			tool = "BashOutput"
		}
		sum := ""
		if c.Summary != "" {
			sum = " — last output: " + c.Summary
		}
		lines = append(lines, "  • ["+c.Kind+"] \""+c.Label+"\" (id: "+c.ID+") "+status+dur+"; read full output with "+tool+sum)
	}
	return strings.Join(lines, "\n")
}

// bgResumeText is flushBgResume's automated user message.
func bgResumeText(items []bgCompletion) string {
	return "<system-reminder>A background task you started has finished while you were idle:\n" + bgCompletionLines(items) + "\n\n" +
		"Retrieve its full output (BashOutput for background shells, TaskOutput for background agents) and continue the original task to completion. " +
		"If everything the user asked for is now done, report the final result; otherwise keep working.</system-reminder>"
}

// bgFoldText is drainBgCompletionsForUserTurn's notice.
func bgFoldText(items []bgCompletion) string {
	return "<system-reminder>Background task(s) started earlier in this conversation have finished:\n" + bgCompletionLines(items) + "\n\n" +
		"Handle this together with the user's message below in this single reply — if the output matters, read it now (BashOutput for background shells, TaskOutput for background agents) and fold a brief status report into your answer. Do not defer it to a separate follow-up reply.</system-reminder>"
}

// pendingResumes is run-status's pendingResumes for a thread.
func (b *bgResumes) pendingResumes(threadID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	if p := b.pending[threadID]; p != nil {
		n = len(p.ids)
	}
	if _, ok := b.timers[threadID]; ok {
		n++
	}
	return n
}

// wireBgResume sets the hooks on the server's resume and the runner.
func (s *Server) wireBgResume(tr *turns.Runner) {
	if !bgResumeInGo() || !s.lazy() || s.Bridge == nil {
		return
	}
	b := &s.bgResume
	b.nodeIdle = s.nodeIdle
	b.busy = func(threadID string) bool {
		return s.Threads != nil && s.Threads.Gen() != nil && s.Threads.Gen().Busy(threadID)
	}
	b.exists = func(threadID string) bool {
		db := s.DB()
		if db == nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var one int
		return db.QueryRowContext(ctx, `SELECT 1 FROM chat_threads WHERE id = ?`, threadID).Scan(&one) == nil
	}
	b.toNode = func(c bgCompletion) {
		turns.NotifyBash(s.Bridge, nodebridge.TurnBashRequest{Op: "done", Completion: c.raw})
	}
	if bgResumeTurnInGo() {
		b.resume = s.startBgResume
	}
	tr.BgShells = b.op
	s.bgResumeOn = true
}

// bgResumeTurnInGo: step 2 (Go starts the background-resume turn); kill
// switch ALMA_NODE_BG_RESUME_TURN=1 (the flush hands Node the completions).
func bgResumeTurnInGo() bool { return os.Getenv("ALMA_NODE_BG_RESUME_TURN") != "1" }

// startBgResume is flushBgResume's turn (bgResumes.resume): false = Node
// resumes the thread from the completions handed to it.
func (s *Server) startBgResume(threadID string, items []bgCompletion) bool {
	if s.Threads == nil || s.Threads.Gen() == nil {
		return false
	}
	s.openDB()
	db := s.DB()
	if db == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	thread, ok := readThreadSendRow(ctx, db, threadID)
	if !ok {
		return false
	}
	if thread == nil {
		return true // deleted since: nothing to resume
	}
	model, standIn, why := s.automatedTurnPick(ctx, db, threadID, "BGResume", "", thread.model)
	if why != "" {
		log.Printf("[BGResume] thread %s: model pick goes to Node (%s)", threadID, why)
		return false
	}
	if model == "" {
		log.Printf("[BGResume] no model resolvable for thread %s; cannot resume", threadID)
		return true
	}
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", bgResumeText(items))
	user := jsonx.NewObject()
	user.Set("role", "user")
	user.Set("parts", []any{part})
	meta := jsonx.NewObject()
	meta.Set("source", "background-resume")
	meta.Set("automated", true)
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", model)
	setStandIn(data, standIn)
	data.Set("userMessage", user)
	data.Set("source", "background-resume")
	data.Set("userMessageMetadata", meta)
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	log.Printf("[BGResume] resuming thread %s with %d completed background task(s)", threadID, len(items))
	claim, sent, busy := s.Threads.StartTurn(threadID, jsonx.Marshal(frame))
	switch {
	case sent:
		log.Printf("[BGResume] thread %s: turn started from Go (claim %s, model %s)", threadID, claim, model)
		return true
	case busy:
		// A turn started between the flush's check and this one: it owns
		// the results until it ends.
		s.bgResume.requeue(threadID, items)
		return true
	}
	return false
}

// bgFold is generateChatResponse's fold-in for a user's send while
// completions are pending: the notice, as the send's ephemeral context,
// and commit, which takes them (called once the turn is Go's).
func (s *Server) bgFold(threadID string, e *turnprep.EnteredSend) (commit func()) {
	if !s.bgResumeOn || e.Source() == "background-resume" || e.NoUser || !e.HasText {
		return func() {}
	}
	items := s.bgResume.peek(threadID)
	if len(items) == 0 {
		return func() {}
	}
	notice := bgFoldText(items)
	if e.Ephemeral != "" {
		e.Ephemeral = e.Ephemeral + "\n\n" + notice
	} else {
		e.Ephemeral = notice
	}
	return func() {
		s.bgResume.drain(threadID, items)
		log.Printf("[BGResume] folding %d completed background task(s) into the incoming user turn for thread %s", len(items), threadID)
	}
}

// bgResumeHandover waits for a wake of the lazy child, then hands Node the
// shells and completions Go kept while it was idle.
func (s *Server) bgResumeHandover(ctx context.Context) {
	if !s.bgResumeOn {
		return
	}
	go func() {
		if s.Child.WaitDemanded(ctx) != nil || s.nodeWait(ctx) != nil {
			return
		}
		turns.HandShellsTo(s.Bridge)
		s.bgResume.handover()
	}()
}
