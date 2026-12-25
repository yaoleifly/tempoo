// B85: the brief pipeline in Go (electron/threadBrief/service.ts): the
// turn-end schedule with its per-thread debounce, the deduped, bounded,
// serial queue, the material, the incremental small-model brief, the one
// inbox → todo tag, and (affinity.go) the project line that runs after a
// fresh brief, plus POST /api/thread-briefs/backfill and
// POST /api/project-suggestions/:id/revise.
//
// Node keeps what lives there: the thread's messages are read through
// getThreadWithMessages (op 'brief-material' on /__alma_go/crystal, the
// read that may repair a thread), the tool model's small text is op
// 'small-text', and the turn end is Node's thread_generating choke point,
// which reports here (ALMA_GO_BRIEFS_URL) instead of scheduling its own.
//
// The pipeline is background work: a row Go cannot reproduce is logged and
// skipped, never handed to Node.
package threadbriefs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
)

// NodeBridgePath is where Node reports a finished turn (op 'turn-end').
const NodeBridgePath = "/__alma_go/thread-briefs-node"

// Pipeline is what the pipeline reads and writes outside its own tables.
type Pipeline struct {
	// Material is op 'brief-material'.
	Material func(ctx context.Context, threadID string) ([]nodebridge.BriefRow, bool, error)
	// SmallText is op 'small-text'; ok false is Node's null.
	SmallText func(ctx context.Context, system, prompt string) (string, bool, error)
	// ThreadRow is getThreadById.
	ThreadRow func(ctx context.Context, id string) (*jsonx.Object, error)
	// TagTodo is applyFollowUp's checked write; the row to broadcast.
	TagTodo func(ctx context.Context, id string, record *jsonx.Object) (*jsonx.Object, error)
	// Home is os.UserHomeDir (tests).
	Home func() (string, error)
	// Debounce is the turn-end wait (600ms; tests shorten it).
	Debounce time.Duration

	mu       sync.Mutex
	queue    []job
	queued   map[string]bool
	inFlight map[string]bool
	draining bool
	pending  map[string]bool
	wg       sync.WaitGroup
}

type job struct {
	threadID string
	manual   bool
}

const (
	maxQueue    = 64
	maxBackfill = 50
	maxMaterial = 12000
	maxMessage  = 1200
)

func (s *Service) pipe() *Pipeline {
	p := s.Brief
	if p == nil || p.Material == nil || p.SmallText == nil || p.ThreadRow == nil || p.TagTodo == nil || s.ThreadSync == nil {
		return nil
	}
	return p
}

func (s *Service) registerB85(r *router.Registry) {
	if s.pipe() == nil {
		return
	}
	r.Handle(http.MethodPost, "/api/thread-briefs/backfill", Group, true, s.backfill)
	r.Handle(http.MethodPost, "/api/project-suggestions/:id/revise", SuggestionsGroup, true, s.revise)
}

// Wait blocks until the queue and the debounces have drained (tests).
func (s *Service) Wait() {
	if s.Brief != nil {
		s.Brief.wg.Wait()
	}
}

// ---- enabledAt ------------------------------------------------------------

func enabledAt(ctx context.Context, db *sql.DB) (string, error) {
	var v sql.NullString
	err := db.QueryRowContext(ctx, `SELECT value FROM thread_brief_meta WHERE key = 'enabledAt'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v.String, err
}

// ensureEnabledAt stamps the instant the feature first ran enabled.
func ensureEnabledAt(ctx context.Context, db *sql.DB) error {
	if v, err := enabledAt(ctx, db); err != nil || v != "" {
		return err
	}
	now := nowISO()
	_, err := db.ExecContext(ctx, `INSERT INTO thread_brief_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = ?`, "enabledAt", now, now)
	return err
}

// ---- eligibility ----------------------------------------------------------

func isCronThread(t *jsonx.Object) bool {
	if m, ok := jsonx.AsObject(t.Val("metadata")); ok && jsonx.Truthy(m.Val("isCron")) {
		return true
	}
	title, _ := t.Val("title").(string)
	return strings.HasPrefix(title, "⏰ Cron:")
}

// ineligibleReason is service.ts's; "" when eligible.
func (s *Service) ineligibleReason(ctx context.Context, db *sql.DB, threadID string, manual bool) (string, error) {
	t, err := s.Brief.ThreadRow(ctx, threadID)
	if err != nil {
		return "", err
	}
	if t == nil {
		return "thread not found", nil
	}
	if jsonx.Truthy(t.Val("isIncognito")) {
		return "incognito thread", nil
	}
	if isCronThread(t) {
		return "cron thread", nil
	}
	if manual {
		return "", nil
	}
	at, err := enabledAt(ctx, db)
	if err != nil {
		return "", err
	}
	created, _ := t.Val("createdAt").(string)
	if at != "" && created < at {
		return "thread predates the feature being enabled (backfill it explicitly)", nil
	}
	return "", nil
}

// ---- queue ----------------------------------------------------------------

func (s *Service) enqueue(threadID string, manual bool) {
	p := s.Brief
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.queued == nil {
		p.queued, p.inFlight = map[string]bool{}, map[string]bool{}
	}
	if p.queued[threadID] || p.inFlight[threadID] {
		return
	}
	p.queued[threadID] = true
	p.queue = append(p.queue, job{threadID, manual})
	for len(p.queue) > maxQueue {
		delete(p.queued, p.queue[0].threadID)
		p.queue = p.queue[1:]
	}
	if p.draining {
		return
	}
	p.draining = true
	p.wg.Add(1)
	go s.drain()
}

func (s *Service) drain() {
	p := s.Brief
	defer p.wg.Done()
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.draining = false
			p.mu.Unlock()
			return
		}
		j := p.queue[0]
		p.queue = p.queue[1:]
		delete(p.queued, j.threadID)
		p.inFlight[j.threadID] = true
		p.mu.Unlock()
		if err := s.runBriefJob(context.Background(), j.threadID, j.manual); err != nil {
			log.Printf("[ThreadBrief] job failed: %v", err)
		}
		p.mu.Lock()
		delete(p.inFlight, j.threadID)
		p.mu.Unlock()
	}
}

// Schedule is scheduleThreadBrief: the turn-end entry, debounced per thread.
func (s *Service) Schedule(threadID string) {
	if s.pipe() == nil {
		return
	}
	if err := s.schedule(threadID); err != nil {
		log.Printf("[ThreadBrief] schedule failed: %v", err)
	}
}

func (s *Service) schedule(threadID string) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := context.Background()
	cfg, err := storedConfig(ctx, db)
	if err != nil {
		return err
	}
	if cfg.Val("enabled") != true {
		return nil
	}
	if err := ensureEnabledAt(ctx, db); err != nil {
		return err
	}
	if reason, err := s.ineligibleReason(ctx, db, threadID, false); err != nil || reason != "" {
		return err
	}
	p := s.Brief
	p.mu.Lock()
	if p.pending == nil {
		p.pending = map[string]bool{}
	}
	if p.pending[threadID] {
		p.mu.Unlock()
		return nil
	}
	p.pending[threadID] = true
	p.wg.Add(1)
	p.mu.Unlock()
	d := p.Debounce
	if d == 0 {
		d = 600 * time.Millisecond
	}
	time.AfterFunc(d, func() {
		defer p.wg.Done()
		p.mu.Lock()
		delete(p.pending, threadID)
		p.mu.Unlock()
		s.enqueue(threadID, false)
	})
	return nil
}

// ServeNode answers Node's POST /__alma_go/thread-briefs-node:
// {op:'turn-end', threadId} is scheduleThreadBrief.
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := jsonx.Parse(data)
	o, ok := jsonx.AsObject(v)
	if err != nil || !ok || o.Val("op") != "turn-end" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	threadID, ok := o.Val("threadId").(string)
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.Schedule(threadID)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// ---- POST /api/thread-briefs/backfill -------------------------------------

func (s *Service) backfill(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	in, ok := reqBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	var ids []string
	if arr, isArr := in.Val("threadIds").([]any); isArr {
		for _, x := range arr {
			id, ok := x.(string)
			if !ok {
				return httpx.ErrDefer // .map(String) coerces
			}
			ids = append(ids, id)
			if len(ids) == maxBackfill {
				break
			}
		}
	}
	if len(ids) == 0 {
		httpx.Error(w, r, 400, "threadIds is required")
		return nil
	}
	// Every check before anything is queued, so a defer leaves no trace.
	reasons := make([]string, len(ids))
	for i, id := range ids {
		if reasons[i], err = s.ineligibleReason(r.Context(), db, id, true); err != nil {
			return httpx.ErrDefer
		}
	}
	queued, skipped := []any{}, []any{}
	for i, id := range ids {
		if reasons[i] != "" {
			o := jsonx.NewObject()
			o.Set("threadId", id)
			o.Set("reason", reasons[i])
			skipped = append(skipped, o)
			continue
		}
		s.enqueue(id, true)
		queued = append(queued, id)
	}
	out := jsonx.NewObject()
	out.Set("queued", queued)
	out.Set("skipped", skipped)
	httpx.JSON(w, r, 200, out)
	return nil
}

// ---- material -------------------------------------------------------------

var (
	codeFence = lazyre.New("(?s)```.*?```")
	reminder  = lazyre.New(`(?s)<system-reminder>.*?</system-reminder>`)
	appshot   = lazyre.New(`(?s)<appshot.*?</appshot>`)
	picked    = lazyre.New(`(?s)<picked-element>.*?</picked-element>`)
	blanks    = lazyre.New(`[ \t]+`)
)

// condense strips what is bulk rather than conversation.
func condense(text string) string {
	text = codeFence.ReplaceAllLiteralString(text, " [code] ")
	text = reminder.ReplaceAllLiteralString(text, " ")
	text = appshot.ReplaceAllLiteralString(text, " ")
	text = picked.ReplaceAllLiteralString(text, " ")
	return jsTrim(blanks.ReplaceAllLiteralString(text, " "))
}

type material struct {
	text      string
	length    int // in UTF-16 units, as text.length
	userTurns int
	hash      string
}

// fromUnits is a UTF-16 string as Go holds it: a lone surrogate (a slice
// that cut a pair) is U+FFFD, as Node's UTF-8 encoding hashes it.
func fromUnits(u []uint16) string { return string(utf16.Decode(u)) }

func units(s string) []uint16 { return utf16.Encode([]rune(s)) }

// collectMaterial is service.ts's: nil when the thread is gone or has no
// conversation.
func collectMaterial(rows []nodebridge.BriefRow) *material {
	var all []uint16
	turns, n := 0, 0
	for _, row := range rows {
		if row.Role != "user" && row.Role != "assistant" {
			continue
		}
		text := condense(row.Text)
		if text == "" {
			continue
		}
		u := units(text)
		var chunk []uint16
		if row.Role == "user" {
			turns++
			chunk = append(units("USER: "), u[:min(len(u), maxMessage)]...)
		} else {
			chunk = append(units("ASSISTANT: "), u[:min(len(u), maxMessage/3)]...)
		}
		if n > 0 {
			all = append(all, '\n')
		}
		all = append(all, chunk...)
		n++
	}
	if n == 0 {
		return nil
	}
	if len(all) > maxMaterial {
		all = append(units("[earlier turns omitted]\n"), all[len(all)-maxMaterial:]...)
	}
	text := fromUnits(all)
	sum := sha256.Sum256([]byte(text))
	return &material{text: text, length: len(all), userTurns: turns, hash: hex.EncodeToString(sum[:])[:32]}
}

// ---- the job --------------------------------------------------------------

func num(v any) float64 { f, _ := v.(float64); return f }

func (s *Service) runBriefJob(ctx context.Context, threadID string, manual bool) error {
	// The brief's model call names its chat as x-session-id.
	ctx = llmsession.With(ctx, threadID)
	p := s.Brief
	db, err := s.db()
	if err != nil {
		return err
	}
	cfg, err := storedConfig(ctx, db)
	if err != nil {
		return err
	}
	if cfg.Val("enabled") != true && !manual {
		return nil
	}
	if reason, err := s.ineligibleReason(ctx, db, threadID, manual); err != nil || reason != "" {
		return err
	}
	rows, found, err := p.Material(ctx, threadID)
	if err != nil || !found {
		return err
	}
	m := collectMaterial(rows)
	if m == nil {
		return nil
	}
	if float64(m.userTurns) < num(cfg.Val("minUserTurns")) && !manual {
		return nil
	}

	var rawBrief, hash any
	var matLen any
	err = db.QueryRowContext(ctx, `SELECT brief, content_hash, material_len FROM thread_briefs WHERE thread_id = ?`, threadID).Scan(&rawBrief, &hash, &matLen)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var previous *jsonx.Object
	if exists {
		str, _ := rawBrief.(string)
		b, err := parseBrief(str)
		if err != nil {
			return err
		}
		previous, _ = b.(*jsonx.Object)
	}
	if exists && previous != nil {
		if hash == m.hash {
			return nil
		}
		ml, _ := scalar(matLen)
		grew := float64(m.length) - num(ml)
		if grew < num(cfg.Val("minNewChars")) && !manual {
			return nil
		}
	}

	system, prompt := buildBriefPrompt(m.text, previous)
	raw, ok, err := p.SmallText(ctx, system, prompt)
	if err != nil || !ok {
		return err
	}
	b, err := parseBrief(raw)
	if err != nil || b == nil {
		return err
	}
	brief := b.(*jsonx.Object)
	now := nowISO()
	if _, err := db.ExecContext(ctx, `INSERT INTO thread_briefs (thread_id, brief, content_hash, material_len, user_turns, model, created_at, updated_at)
                 VALUES (?, ?, ?, ?, ?, NULL, ?, ?)
                 ON CONFLICT(thread_id) DO UPDATE SET brief=excluded.brief, content_hash=excluded.content_hash, material_len=excluded.material_len,
                 user_turns=excluded.user_turns, model=excluded.model, updated_at=excluded.updated_at`,
		threadID, jsonx.MarshalString(brief), m.hash, m.length, m.userTurns, now, now); err != nil {
		return err
	}

	if fu, ok := jsonx.AsObject(brief.Val("followUp")); ok && cfg.Val("autoTodo") == true {
		rec := jsonx.NewObject()
		rec.Set("at", nowISO())
		rec.Set("what", fu.Val("what"))
		rec.Set("quote", fu.Val("quote"))
		row, err := p.TagTodo(ctx, threadID, rec)
		if err != nil {
			log.Printf("[ThreadBrief] auto-todo: %v", err)
		} else if row != nil {
			s.sync(ctx, "thread_updated", row)
		}
	}
	ev := jsonx.NewObject()
	ev.Set("threadId", threadID)
	ev.Set("brief", brief)
	s.sync(ctx, "thread_brief_updated", ev)

	// The project line runs off the fresh brief, never inline with the queue.
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		if err := s.evaluateProjectAffinity(context.Background(), threadID); err != nil {
			log.Printf("[ThreadBrief] affinity failed: %v", err)
		}
	}()
	return nil
}

// ---- summarizer.ts prompts ------------------------------------------------

var briefSystem = strings.Join([]string{
	"You summarize one conversation between a user and an AI assistant, for a background index. Be factual and specific; never invent.",
	"",
	"Return ONLY a JSON object, no prose, no code fence:",
	`{"topic": "...", "goal": "...", "objects": ["..."], "conclusions": ["..."], "followUp": {"what": "...", "quote": "..."} | null}`,
	"",
	"Fields:",
	"- topic: what this conversation is about, one line. Write it in the language the user writes in.",
	"- goal: what the USER is trying to achieve. Empty string when the conversation has no discernible goal (idle chat, a one-off lookup).",
	`- objects: concrete named things the conversation is actually about — project names, systems, repos, files, products, people. Never generic nouns ("the code", "the problem", "this feature").`,
	"- conclusions: what was SETTLED, not what was merely discussed. Empty array when nothing was settled.",
	"",
	"followUp is the strict one. Set it ONLY when the user themselves stated they intend to do something LATER, beyond this conversation. It must be the user's own commitment.",
	"It is NOT a follow-up when:",
	"- the assistant suggested, recommended or offered it;",
	`- it is hypothetical, conditional or an option under discussion ("we could...", "if it turns out...", "one option is...");`,
	`- it is an instruction to act NOW, in this conversation ("run the tests", "fix this", "write the file") — that is this turn's work, not a later task;`,
	"- it is a question rather than an intention.",
	"When in doubt, return null. A missed follow-up costs nothing; a wrong one puts a task on the user's list they never asked for.",
	"quote must be a short verbatim span from the user's own message that the commitment rests on.",
}, "\n")

var briefUpdateNote = strings.Join([]string{
	"",
	"You are UPDATING an existing brief with newer conversation. Return the merged brief describing the conversation as a whole:",
	"keep what still holds, revise what changed, add what is new, drop what was superseded.",
	"For followUp: if the earlier commitment was since carried out or dropped, return null; if the user voiced a new one, return that.",
}, "\n")

func strs(v any) []string {
	a, _ := v.([]any)
	out := make([]string, 0, len(a))
	for _, x := range a {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func sval(o *jsonx.Object, k string) string { s, _ := o.Val(k).(string); return s }

// renderBriefForUpdate is summarizer.ts's.
func renderBriefForUpdate(b *jsonx.Object) string {
	lines := []string{"topic: " + sval(b, "topic")}
	if g := sval(b, "goal"); g != "" {
		lines = append(lines, "goal: "+g)
	}
	if objs := strs(b.Val("objects")); len(objs) > 0 {
		lines = append(lines, "objects: "+strings.Join(objs, ", "))
	}
	if cs := strs(b.Val("conclusions")); len(cs) > 0 {
		lines = append(lines, "conclusions:\n"+bullets(cs))
	}
	if fu, ok := jsonx.AsObject(b.Val("followUp")); ok {
		lines = append(lines, "followUp: "+sval(fu, "what"))
	}
	return strings.Join(lines, "\n")
}

func bullets(cs []string) string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = "- " + c
	}
	return strings.Join(out, "\n")
}

func buildBriefPrompt(text string, previous *jsonx.Object) (string, string) {
	if previous == nil {
		return briefSystem, "Conversation:\n" + text
	}
	return briefSystem + briefUpdateNote, "Existing brief:\n" + renderBriefForUpdate(previous) + "\n\n---\n\nThe conversation, including what is new:\n" + text
}
