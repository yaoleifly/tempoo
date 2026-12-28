package server

// G51 (PLAN.md): startup recovery while Node is idle. A launch after a
// turn was cut off (the app quit or crashed mid-generation, or a tool call
// left interrupted) started Node at boot ("generations to resume",
// "interrupted tool calls to resume"), since only Node's resume pass
// (server.ts resetStuckGenerations / resumeInterruptedTask) started the
// recovery turns. Go now picks the same threads, 10 s after the boot as
// Node does, and starts each one's recovery turn through StartTurn (source
// "recovery", the user message Node writes, marked isRecoveryInjected),
// which the idle driver runs.
//
// Go's startup steps hand the threads they reset to Node's pass in a file
// (startup.ResetFile). Go takes it over when its timer fires; a Node start
// before that (BeforeStart) leaves the file and every thread to Node. A
// thread with interrupted subagents (resumed from their transcripts first,
// in Node), a model pick or a message Go does not read as Node would, or a
// turn StartTurn could not make, is handed back the same way: written to
// the file, and Node is woken.
//
// Kill switch ALMA_NODE_RECOVERY=1 (a launch with one starts Node).

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/recovery"
	"github.com/yetone/alma/server-go/internal/startup"
)

// Node's windows (startupRecovery.ts) and resumeInterruptedTasks' delay.
const (
	stuckGenerationWindow = 2 * time.Hour
	recoveryDelay         = 10 * time.Second
	// Crash-loop circuit breaker (Discord: radishzz, zvc): stop auto-resuming
	// a thread after this many recovery injections inside recoveryLoopWindow
	// with no real user message in between.
	recoveryLoopWindow  = 10 * time.Minute
	recoveryMaxAttempts = 2
	recoveryLoopScan    = 12
)

// recoveryInGo is whether Go takes the startup recovery of an idle launch.
func (s *Server) recoveryInGo() bool {
	return os.Getenv("ALMA_NODE_RECOVERY") != "1" && startup.InGo() && s.Child != nil && s.Threads != nil && s.Threads.Controls()
}

// recoverThread is one of threadsToResume.
type recoverThread struct {
	id, title string
	model     any // the list row's model (nil: NULL)
	reset     *startup.Reset
}

// recoveryClaimTTL bounds how long a pending startup-recovery claim protects a background run.
const recoveryClaimTTL = 3 * time.Minute

// recoveryState is the boot's recovery: done once Go took the threads or
// handed them all to Node.
type recoveryState struct {
	mu      sync.Mutex
	done    bool
	threads []recoverThread
	pending map[string]time.Time
}

func (r *recoveryState) isPending(threadID string) bool {
	if threadID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	exp, ok := r.pending[threadID]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(r.pending, threadID)
		return false
	}
	return true
}

func (r *recoveryState) seedPending(ids []string) {
	if len(ids) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]time.Time{}
	}
	exp := time.Now().Add(recoveryClaimTTL)
	for _, id := range ids {
		if id != "" {
			r.pending[id] = exp
		}
	}
}

func (r *recoveryState) setPending(ids []string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := make(map[string]time.Time, len(ids))
	exp := time.Now().Add(recoveryClaimTTL)
	for _, id := range ids {
		if id != "" {
			next[id] = exp
		}
	}
	var dropped []string
	for id := range r.pending {
		if _, keep := next[id]; !keep {
			dropped = append(dropped, id)
		}
	}
	r.pending = next
	return dropped
}

func (r *recoveryState) clearPending(threadID string) {
	if threadID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, threadID)
}

// handBack is a Node start: whatever Go has not taken is Node's (the
// file stays as the startup steps wrote it).
func (r *recoveryState) handBack() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
}

// install keeps the boot's threads, unless Node has started meanwhile.
func (r *recoveryState) install(threads []recoverThread) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return false
	}
	r.threads = threads
	if r.pending == nil {
		r.pending = map[string]time.Time{}
	}
	exp := time.Now().Add(recoveryClaimTTL)
	for _, t := range threads {
		r.pending[t.id] = exp
	}
	return true
}

// take gives Go the threads, once, and removes the handoff file so a later
// Node finds none.
func (r *recoveryState) take(path string) []recoverThread {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return nil
	}
	r.done = true
	if err := startup.WriteResets(path, nil); err != nil {
		log.Printf("[StartupRecovery] handoff file: %v", err)
	}
	return r.threads
}

// recoveryHandBack is the Node child's BeforeStart part.
func (s *Server) recoveryHandBack() { s.recov.handBack() }

// recoveryIdle picks the threads on an idle launch and starts the timer.
func (s *Server) recoveryIdle(ctx context.Context, db *sql.DB) {
	if !s.recoveryInGo() || s.Bridge == nil {
		return
	}
	list, err := recoveryThreads(ctx, db, s.bootResets, time.Now())
	if err != nil {
		log.Printf("[StartupRecovery] threads to resume: %v; Node's pass reads them", err)
		ids := make([]string, 0, len(s.bootResets))
		for _, br := range s.bootResets {
			ids = append(ids, br.ID)
		}
		s.recov.seedPending(ids)
		// G445: a fixed phrase says which read failed
		why := "threads unreadable"
		var re recoveryErr
		if errors.As(err, &re) {
			why = string(re)
		}
		s.need("startup recovery: " + why)
		return
	}
	if len(list) == 0 || !s.recov.install(list) {
		return
	}
	log.Printf("[StartupRecovery] Found %d thread(s) with interrupted tasks to resume (Go, Node idle)", len(list))
	path := filepath.Join(s.cfg.DataDir, startup.ResetFile)
	d := s.recoveryDeps()
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(recoveryDelay):
		}
		recoverAll(context.WithoutCancel(ctx), s.recov.take(path), path, d)
	}()
}

// recoveryDeps is what a recovery turn uses.
type recoveryDeps struct {
	db        func() *sql.DB
	busy      func(threadID string) bool
	model     func(ctx context.Context, db *sql.DB, threadID, preferred string, threadModel any) (model string, standIn bool, why string)
	startTurn func(threadID string, frame []byte) (claim string, sent, busy bool)
	tasks     func() ([]*jsonx.Object, string)
	need      func(reason string)
	onSettled func(ctx context.Context, threadID string, handedToNode bool)
}

func (s *Server) recoveryDeps() recoveryDeps {
	d := s.schedDeps()
	return recoveryDeps{
		db: d.db, busy: d.busy, startTurn: d.startTurn, need: d.need,
		onSettled: func(ctx context.Context, threadID string, handedToNode bool) {
			if handedToNode {
				s.recov.seedPending([]string{threadID})
				return
			}
			s.recov.clearPending(threadID)
			if !d.busy(threadID) && s.Personal != nil {
				if a := s.Personal.Current(); a != nil {
					a.FailUnrecoveredRun(ctx, threadID)
				}
			}
		},
		model: func(ctx context.Context, db *sql.DB, threadID, preferred string, threadModel any) (string, bool, string) {
			return s.automatedTurnPick(ctx, db, threadID, "StartupRecovery", preferred, threadModel)
		},
		tasks: func() ([]*jsonx.Object, string) {
			_, _, recs, why := readTaskFileWhy(true)
			return recs, why
		},
	}
}

// recoveryThreads is resetStuckGenerations' pick, on the threads Go's
// startup steps reset (with their updatedAt from before the reset) and the
// rest of getThreadListItems.
func recoveryThreads(ctx context.Context, db *sql.DB, resets []startup.Reset, now time.Time) ([]recoverThread, error) {
	handed := map[string]*startup.Reset{}
	for i := range resets {
		handed[resets[i].ID] = &resets[i]
	}
	// A room lane is not resumed on its own: its answer would stay in the
	// hidden thread. resumeRoomLanes wakes the member in its room instead.
	rows, err := db.QueryContext(ctx, `SELECT id, title, model, updated_at FROM chat_threads WHERE prompt_app_id IS NULL AND `+botlane.NotLane("")+`
		ORDER BY is_favorited DESC, is_favorite_pinned DESC, favorite_pinned_order DESC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	type row struct {
		t       recoverThread
		updated *string
	}
	var cands []row
	for rows.Next() {
		var id string
		var title, model, updated sql.NullString
		if err := rows.Scan(&id, &title, &model, &updated); err != nil {
			rows.Close()
			return nil, err
		}
		r := row{t: recoverThread{id: id, title: title.String, reset: handed[id]}}
		if model.Valid {
			r.t.model = model.String
		}
		if updated.Valid {
			r.updated = &updated.String
		}
		if r.t.reset != nil {
			r.updated = r.t.reset.UpdatedAt
		}
		cands = append(cands, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []recoverThread
	for _, c := range cands {
		wasGenerating := c.t.reset != nil
		// thread.updatedAt ? new Date(thread.updatedAt).getTime() : 0
		var age time.Duration
		nan := false
		if c.updated == nil || *c.updated == "" {
			age = now.Sub(time.UnixMilli(0))
		} else if t, ok := jsDate(*c.updated); ok {
			age = now.Sub(t)
		} else {
			nan = true
		}
		window := interruptedToolWindow
		if wasGenerating {
			window = stuckGenerationWindow
		}
		if !nan && age > window {
			continue
		}
		msg, err := lastThreadMessageAs(ctx, db, c.t.id, true)
		if err != nil {
			return nil, err
		}
		if msg == nil {
			continue
		}
		role := msg.Val("role")
		resume := false
		switch {
		case wasGenerating && !nan && age <= stuckGenerationWindow && (role == "assistant" || role == "user"):
			resume = true
		case !nan && age > interruptedToolWindow:
		default:
			resume = role == "assistant" && interruptedParts(msg.Val("parts"))
		}
		if resume {
			if c.t.title == "" {
				c.t.title = "Untitled"
			}
			attempts, err := recentRecoveryAttempts(ctx, db, c.t.id, now)
			if err != nil {
				return nil, err
			}
			if attempts >= recoveryMaxAttempts {
				log.Printf("[StartupRecovery] Not resuming thread %s (%q): crash-loop guard (%d recent recovery attempts in %v)",
					c.t.id, c.t.title, attempts, recoveryLoopWindow)
				continue
			}
			out = append(out, c.t)
		}
	}
	return out, nil
}

// recentRecoveryAttempts counts startup-recovery user messages injected for
// threadID within recoveryLoopWindow, scanning newest to oldest and stopping
// at the first non-recovery user message or once timestamps fall outside the
// window. Mirrors countRecentRecoveryAttempts in electron/startupRecovery.ts.
func recentRecoveryAttempts(ctx context.Context, db *sql.DB, threadID string, now time.Time) (int, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT message, metadata, timestamp FROM chat_messages WHERE thread_id = ? ORDER BY timestamp DESC LIMIT ?`,
		threadID, recoveryLoopScan)
	if err != nil {
		log.Printf("[StartupRecovery] thread %s: recent messages: %v", threadID, err)
		return 0, recoveryErr("recent messages unreadable")
	}
	defer rows.Close()
	attempts := 0
	for rows.Next() {
		var raw string
		var metaRaw, tsRaw sql.NullString
		if err := rows.Scan(&raw, &metaRaw, &tsRaw); err != nil {
			log.Printf("[StartupRecovery] thread %s: recent message scan: %v", threadID, err)
			return 0, recoveryErr("recent messages unreadable")
		}
		if tsRaw.Valid && tsRaw.String != "" {
			if ts, ok := jsDate(tsRaw.String); ok && now.Sub(ts) > recoveryLoopWindow {
				break
			}
		}
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			continue
		}
		if str, ok := v.(string); ok {
			if v, err = jsonx.Parse([]byte(str)); err != nil {
				continue
			}
		}
		msg, ok := jsonx.AsObject(v)
		if !ok || msg.Val("role") != "user" {
			continue
		}
		var meta any
		if metaRaw.Valid && metaRaw.String != "" {
			if mv, merr := jsonx.Parse([]byte(metaRaw.String)); merr == nil {
				meta = mv
			}
		}
		if recovery.Injected(msg, meta) {
			attempts++
			if attempts >= recoveryMaxAttempts {
				return attempts, nil
			}
		} else {
			break
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("[StartupRecovery] thread %s: recent messages iter: %v", threadID, err)
		return 0, recoveryErr("recent messages unreadable")
	}
	return attempts, nil
}

// recoveryErr is a recovery read's failure, a fixed phrase (G445).
type recoveryErr string

func (e recoveryErr) Error() string { return string(e) }

// lastThreadMessage is getLastMessageByThreadId, parsed as Node does (a
// stored string parsed again); nil when the thread has none. A message Go
// cannot read as Node would is an error.
func lastThreadMessage(ctx context.Context, db *sql.DB, threadID string) (*jsonx.Object, error) {
	return lastThreadMessageAs(ctx, db, threadID, false)
}

// lastThreadMessageAs: loose reads lone surrogate escapes as U+FFFD, for a
// reader that only compares the role and the parts' type, state and
// errorText with fixed words, which no string holding one equals (G445).
func lastThreadMessageAs(ctx context.Context, db *sql.DB, threadID string, loose bool) (*jsonx.Object, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT message FROM chat_messages WHERE thread_id = ? ORDER BY timestamp DESC LIMIT 1`, threadID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		log.Printf("[StartupRecovery] thread %s: last message: %v", threadID, err)
		return nil, recoveryErr("last message unreadable")
	}
	if !loose && loneSurrogateEsc.MatchString(raw) {
		return nil, recoveryErr("last message lone surrogate")
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil, recoveryErr("last message not JSON")
	}
	if str, ok := v.(string); ok {
		if !loose && loneSurrogateEsc.MatchString(str) {
			return nil, recoveryErr("last message lone surrogate")
		}
		if v, err = jsonx.Parse([]byte(str)); err != nil {
			return nil, recoveryErr("last message not JSON")
		}
	}
	if v == nil {
		return nil, recoveryErr("last message null") // Node throws reading its role
	}
	msg, _ := jsonx.AsObject(v) // another value has no role: not resumed, no context
	return msg, nil
}

// interruptedParts is hasInterruptedToolCall.
func interruptedParts(v any) bool {
	parts, _ := v.([]any)
	for _, pv := range parts {
		p, ok := jsonx.AsObject(pv)
		if !ok {
			continue
		}
		typ, _ := p.Val("type").(string)
		if !strings.HasPrefix(typ, "tool-") && typ != "dynamic-tool" {
			continue
		}
		switch p.Val("state") {
		case "input-available", "input-streaming":
			return true
		case "output-error":
			if p.Val("errorText") == "Interrupted (app restarted)" {
				return true
			}
		}
	}
	return false
}

// recoverAll is resumeInterruptedTasks on the threads Go took; the ones
// Node has to take go back in the handoff file, and Node is woken.
func recoverAll(ctx context.Context, threads []recoverThread, path string, d recoveryDeps) {
	var back []startup.Reset
	var why []string
	for _, t := range threads {
		if r := recoverOne(ctx, t, d); r != "" {
			log.Printf("[StartupRecovery] thread %s goes to Node: %s", t.id, r)
			if d.onSettled != nil {
				d.onSettled(ctx, t.id, true)
			}
			why = append(why, r)
			if t.reset != nil {
				back = append(back, *t.reset)
			}
		} else if d.onSettled != nil {
			d.onSettled(ctx, t.id, false)
		}
	}
	if len(why) == 0 {
		return
	}
	if err := startup.WriteResets(path, back); err != nil {
		log.Printf("[StartupRecovery] handoff file: %v", err)
	}
	d.need("startup recovery: " + why[0])
}

// recoverOne is resumeInterruptedTask with no subagent to resume; a
// reason when the thread is Node's.
func recoverOne(ctx context.Context, t recoverThread, d recoveryDeps) string {
	recs, why := d.tasks()
	if why != "" {
		return why
	}
	if interruptedSubagents(recs, t.id) {
		return "interrupted subagents"
	}
	db := d.db()
	if db == nil {
		return "no database"
	}
	text, err := recoveryText(ctx, db, t.id)
	if err != "" {
		return err
	}
	// startRecoveryTurn
	if d.busy(t.id) {
		log.Printf("[StartupRecovery] Not resuming thread %s (%q): busy", t.id, t.title)
		return ""
	}
	row, rok := readThreadSendRow(ctx, db, t.id)
	if !rok {
		return "thread row"
	}
	var current any
	if row != nil {
		current = row.model
	}
	preferred, _ := t.model.(string)
	model, standIn, why := d.model(ctx, db, t.id, preferred, current)
	if why != "" {
		return "model pick: " + why
	}
	if model == "" {
		log.Printf("[StartupRecovery] Not resuming thread %s (%q): no-model", t.id, t.title)
		return ""
	}
	if d.busy(t.id) {
		log.Printf("[StartupRecovery] Not resuming thread %s (%q): busy", t.id, t.title)
		return ""
	}
	claim, sent, busy := d.startTurn(t.id, recoveryFrame(t.id, model, standIn, text))
	switch {
	case sent:
		log.Printf("[StartupRecovery] Resuming interrupted task in thread: %s (%q) from Go (claim %s)", t.id, t.title, claim)
		return ""
	case busy:
		log.Printf("[StartupRecovery] Not resuming thread %s (%q): busy", t.id, t.title)
		return ""
	}
	return "turn not started"
}

// interruptedSubagents is interruptedSubagentCandidates(threadId).length > 0.
func interruptedSubagents(recs []*jsonx.Object, threadID string) bool {
	continued := map[string]bool{}
	for _, t := range recs {
		if f, ok := t.Val("resumeFrom").(string); ok && f != "" {
			continued[f] = true
		}
	}
	for _, t := range recs {
		if t.Val("parentThreadId") != threadID || !jsonx.Truthy(t.Val("parentToolCallId")) {
			continue
		}
		res, _ := jsonx.AsObject(t.Val("result"))
		if res == nil || res.Val("error") != taskCutOffError {
			continue
		}
		if id, _ := t.Val("id").(string); !continued[id] {
			return true
		}
	}
	return false
}

// recoveryText is the recovery turn's message (no subagent resumed); a
// reason when Go cannot write it as Node would.
func recoveryText(ctx context.Context, db *sql.DB, threadID string) (string, string) {
	msg, err := lastThreadMessage(ctx, db, threadID)
	if err != nil {
		return "", err.Error()
	}
	taskContext := ""
	if msg != nil && msg.Val("role") == "assistant" {
		var parts []any
		switch p := msg.Val("parts").(type) {
		case nil:
		case []any:
			parts = p
		default:
			return "", "parts not an array"
		}
		var texts, tools []string
		for _, pv := range parts {
			p, ok := jsonx.AsObject(pv)
			if !ok {
				return "", "a part not an object"
			}
			typ, _ := p.Val("type").(string)
			if typ == "text" {
				switch x := p.Val("text").(type) {
				case nil:
					texts = append(texts, "")
				case string:
					texts = append(texts, x)
				default:
					return "", "a text part's text not a string"
				}
			}
			if strings.HasPrefix(typ, "tool-") {
				input := ""
				if in := p.Val("input"); jsonx.Truthy(in) {
					s, ok := utf16Cut(string(jsonx.Marshal(in)), 200)
					if !ok {
						return "", "a tool input cut inside a surrogate pair"
					}
					input = s
				}
				tools = append(tools, typ[len("tool-"):]+": "+input)
			}
		}
		if t := strings.Join(texts, "\n"); t != "" {
			s, ok := utf16Cut(t, 300)
			if !ok {
				return "", "the text cut inside a surrogate pair"
			}
			taskContext += "Last message: " + s + "\n"
		}
		if len(tools) > 0 {
			s, ok := utf16Cut(strings.Join(tools, "; "), 300)
			if !ok {
				return "", "the tools cut inside a surrogate pair"
			}
			taskContext += "Last tools: " + s + "\n"
		}
	}
	return "[System: The app was restarted while you were in the middle of a task. Your previous generation was interrupted.\n" + taskContext +
		"\nPlease review what you were doing and continue where you left off. Check the results of any interrupted tool calls — they may have partially completed. If the task is no longer relevant, just acknowledge the interruption.]", ""
}

// utf16Cut is s.substring(0, n); ok is false when the cut would split a
// surrogate pair.
func utf16Cut(s string, n int) (string, bool) {
	units := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if units+w > n {
			if units < n {
				return "", false
			}
			return s[:i], true
		}
		units += w
	}
	return s, true
}

// recoveryFrame is startRecoveryTurn's generateChatResponse.
func recoveryFrame(threadID, model string, standIn bool, text string) []byte {
	part := jsonx.NewRecord(2)
	part.Set("type", "text")
	part.Set("text", text)
	user := jsonx.NewRecord(2)
	user.Set("role", "user")
	user.Set("parts", []any{part})
	meta := jsonx.NewRecord(3)
	meta.Set("source", "recovery")
	meta.Set("automated", true)
	meta.Set("isRecoveryInjected", true)
	data := jsonx.NewRecord(5)
	data.Set("threadId", threadID)
	data.Set("model", model)
	setStandIn(data, standIn)
	data.Set("userMessage", user)
	data.Set("source", "recovery")
	data.Set("userMessageMetadata", meta)
	frame := jsonx.NewRecord(2)
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	return jsonx.Marshal(frame)
}
