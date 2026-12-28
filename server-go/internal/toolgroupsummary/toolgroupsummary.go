// Package toolgroupsummary persists and generates human-readable localized
// summaries for collapsed runs of agent thinking and tool calls, shared by
// both Alma Chat (ActivitySegment) and Herdr Chat (StepsGroup).
//
// Every summary is stored once in SQLite's `tool_group_summaries` table keyed
// by a deterministic SHA-256 segment key over the group's ordered tool-call
// IDs, so reloads and other devices (desktop, iOS, Android) reuse it without
// calling the tool model again.
//
// HTTP endpoints never await LLM generation: cache hits return immediately,
// misses enqueue bounded background jobs (serialized concurrency, newest-first
// per batch, per-key failure cooldown, and a circuit breaker on consecutive
// provider errors) and push completed summaries over WebSocket.
package toolgroupsummary

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/llmsession"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// Group is the route group's kill-switch name.
const Group = "tool-group-summary"

// SystemPrompt instructs the tool model to produce concise, human-readable
// one-line summaries in all five Alma UI languages at once.
const SystemPrompt = `You summarize a sequence of agent thinking and tool calls into one concise, natural, human-readable line describing what this block of work accomplished.
Rules:
- Write like a clear status update for a human reader, naming the concrete topic, file, feature, or goal when visible.
- NEVER use vague filler like "Ran tools", "Other steps", "Tool calls", "Executed commands", or "工具调用".
- Concise single line: 4-10 words in English; 8-22 characters in Chinese/Japanese; 10-30 characters in Korean; 4-10 words in Russian.
- Plain text only: no markdown, no HTML, no surrounding quotes, no trailing period.
- Stay strictly grounded in the provided tool calls, thinking excerpts, and context; never invent unrelated topics.
Return ONLY a JSON object with five localized strings, no prose or code fences:
{"en": "...", "zh": "...", "ja": "...", "ru": "...", "ko": "..."}`

const (
	defaultConcurrency = 2
	maxQueueSize       = 64
	maxPerBatch        = 12
	maxRequestItems    = 100
	maxToolsInPrompt   = 24
	maxThinkingChars   = 600
	maxContextChars    = 300
	maxSummaryRunes    = 80
	generateTimeout    = 25 * time.Second
	failCooldown       = 10 * time.Minute
	breakerThreshold   = 3
	breakerPause       = 5 * time.Minute
)

// SummaryText is the localized one-line title stored in tool_group_summaries.
type SummaryText struct {
	En string `json:"en"`
	Zh string `json:"zh"`
	Ja string `json:"ja"`
	Ru string `json:"ru,omitempty"`
	Ko string `json:"ko,omitempty"`
}

// Object returns the JSON object representation matching Node's shape.
func (s *SummaryText) Object() *jsonx.Object {
	if s == nil {
		return nil
	}
	o := jsonx.NewObject()
	o.Set("en", s.En)
	o.Set("zh", s.Zh)
	o.Set("ja", s.Ja)
	if s.Ru != "" {
		o.Set("ru", s.Ru)
	}
	if s.Ko != "" {
		o.Set("ko", s.Ko)
	}
	return o
}

// ToolCall is one summarized tool invocation inside a step group.
type ToolCall struct {
	ID      string
	Name    string
	Summary string
	Arg     string
	IsError bool
}

// GroupInput is everything needed to generate and persist one summary.
type GroupInput struct {
	Scope      string // "alma" or "herdr"
	SegmentKey string
	ThreadID   string
	MessageID  string
	PaneID     string
	SessionID  string
	Tools      []ToolCall
	Thinking   []string
	Context    string
}

// AlmaSegmentReq is one item of POST /api/tool-group-summary/batch.
type AlmaSegmentReq struct {
	SegmentKey  string
	MessageID   string
	ToolCallIDs []string
}

// HerdrGroupReq is one item of POST /api/herdr/step-summaries.
type HerdrGroupReq struct {
	SegmentKey  string
	FirstItemID string
	Tools       []ToolCall
	Thinking    []string
	Context     string
}

// Service owns SQLite reads/writes, background generation, deduplication,
// and WebSocket broadcast callbacks.
type Service struct {
	DB func() *sql.DB
	// Generate invokes the configured tool model and returns (rawText, modelID, err).
	Generate func(ctx context.Context, system, prompt string) (string, string, error)
	// HasModel reports whether a tool model is currently configured; nil assumes true when Generate != nil.
	HasModel func(ctx context.Context) bool
	// OnAlmaSummary is called after an Alma Chat summary is persisted.
	OnAlmaSummary func(threadID, messageID, segmentKey string, summaries *SummaryText)
	// OnHerdrSummary is called after a Herdr Chat summary is persisted.
	OnHerdrSummary func(paneID, sessionID, segmentKey string, summaries *SummaryText)

	// Concurrency overrides defaultConcurrency (tests).
	Concurrency int
	// Now overrides time.Now (tests).
	Now func() time.Time

	mu           sync.Mutex
	queue        []GroupInput
	queued       map[string]bool
	inFlight     map[string]bool
	running      int
	failedUntil  map[string]time.Time
	consecErrors int
	pausedUntil  time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) concurrency() int {
	if s.Concurrency > 0 {
		return s.Concurrency
	}
	return defaultConcurrency
}

// SegmentKey computes the canonical cross-platform cache key for a group of
// tool calls: `<scope>:<first 16 hex chars of SHA-256(scope + ":" + join(ids, "|"))>`.
// Identical in Go, TypeScript, Swift, and Kotlin.
func SegmentKey(scope string, ids []string) string {
	clean := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(scope + ":" + strings.Join(clean, "|")))
	return scope + ":" + hex.EncodeToString(sum[:8])
}

// Register adds the compatibility single-read route and the batch route.
func Register(r *router.Registry, db func() *sql.DB) {
	(&Service{DB: db}).Register(r)
}

// Register adds POST /api/tool-group-summary and POST /api/tool-group-summary/batch.
func (s *Service) Register(r *router.Registry) {
	// Compatibility endpoint: strictly cache read, exact 2-key response shape.
	r.Handle(http.MethodPost, "/api/tool-group-summary", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		in, ok := httpx.JSONBody(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		_, ok1 := in.Val("messageId").(string)
		key, ok2 := in.Val("segmentKey").(string)
		_, ok3 := in.Val("toolCallIds").([]any)
		if !ok1 || !ok2 || !ok3 {
			httpx.Error(w, r, http.StatusBadRequest, "messageId, toolCallIds[], and segmentKey are required")
			return nil
		}
		if s.DB == nil || s.DB() == nil {
			return httpx.ErrDefer
		}
		summaries, err := readRaw(s.DB(), key)
		if err != nil {
			return httpx.ErrDefer // Node's 500 carries better-sqlite3's or JSON.parse's message
		}
		out := jsonx.NewObject()
		out.Set("segmentKey", key)
		out.Set("summaries", summaries)
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	})

	// Batch read + optional async background generation for Alma Chat segments.
	r.Handle(http.MethodPost, "/api/tool-group-summary/batch", Group, true, s.handleAlmaBatch)
}

func (s *Service) handleAlmaBatch(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	rawSegs, ok := in.Val("segments").([]any)
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, "segments[] is required")
		return nil
	}
	if s.DB == nil || s.DB() == nil {
		return httpx.ErrDefer
	}
	threadID, _ := in.Val("threadId").(string)
	generate := true
	if g, ok := in.Val("generate").(bool); ok {
		generate = g
	}
	segs := make([]AlmaSegmentReq, 0, min(len(rawSegs), maxRequestItems))
	for _, item := range rawSegs {
		if len(segs) >= maxRequestItems {
			break
		}
		o, ok := jsonx.AsObject(item)
		if !ok {
			continue
		}
		msgID, _ := o.Val("messageId").(string)
		rawIDs, _ := o.Val("toolCallIds").([]any)
		ids := make([]string, 0, len(rawIDs))
		for _, id := range rawIDs {
			if str, ok := id.(string); ok && strings.TrimSpace(str) != "" {
				ids = append(ids, strings.TrimSpace(str))
			}
		}
		key, _ := o.Val("segmentKey").(string)
		if key == "" && len(ids) > 0 {
			key = SegmentKey("alma", ids)
		}
		if key == "" {
			continue
		}
		segs = append(segs, AlmaSegmentReq{
			SegmentKey:  key,
			MessageID:   msgID,
			ToolCallIDs: ids,
		})
	}
	found, pending, err := s.ResolveAlmaBatch(r.Context(), threadID, segs, generate)
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, batchResponse(found, pending))
	return nil
}

func batchResponse(found map[string]*SummaryText, pending []string) *jsonx.Object {
	sumObj := jsonx.NewObject()
	for k, v := range found {
		if v != nil {
			sumObj.Set(k, v.Object())
		}
	}
	pendArr := make([]any, len(pending))
	for i, k := range pending {
		pendArr[i] = k
	}
	out := jsonx.NewObject()
	out.Set("summaries", sumObj)
	out.Set("pending", pendArr)
	return out
}

// ResolveAlmaBatch reads cached summaries for segs and (when generate is true)
// enqueues background generation for uncached segments, newest first.
func (s *Service) ResolveAlmaBatch(ctx context.Context, threadID string, segs []AlmaSegmentReq, generate bool) (map[string]*SummaryText, []string, error) {
	db := s.DB()
	if db == nil {
		return nil, nil, errors.New("database not initialized")
	}
	keys := make([]string, 0, len(segs))
	seen := map[string]bool{}
	for _, seg := range segs {
		if seg.SegmentKey != "" && !seen[seg.SegmentKey] {
			seen[seg.SegmentKey] = true
			keys = append(keys, seg.SegmentKey)
		}
	}
	found, err := ReadBatch(db, keys)
	if err != nil {
		return nil, nil, err
	}
	if !generate || !s.canGenerate(ctx) {
		return found, nil, nil
	}

	// Prioritize newest segments (end of slice) so what the reader sees at the
	// bottom of the thread gets polished first.
	var pending []string
	enqueued := 0
	for i := len(segs) - 1; i >= 0 && enqueued < maxPerBatch; i-- {
		seg := segs[i]
		if seg.SegmentKey == "" || found[seg.SegmentKey] != nil {
			continue
		}
		if s.isActive(seg.SegmentKey) {
			pending = append(pending, seg.SegmentKey)
			continue
		}
		if s.isCooledDown(seg.SegmentKey) {
			continue
		}
		if seg.MessageID == "" || len(seg.ToolCallIDs) == 0 {
			continue
		}
		inp, ok := extractAlmaGroupFromDB(db, threadID, seg.MessageID, seg.SegmentKey, seg.ToolCallIDs)
		if !ok {
			continue
		}
		if s.Enqueue(inp) {
			pending = append(pending, seg.SegmentKey)
			enqueued++
		}
	}
	return found, pending, nil
}

// ResolveHerdrBatch reads cached summaries for Herdr step groups and (when
// generate is true) enqueues background generation for uncached groups,
// newest first.
func (s *Service) ResolveHerdrBatch(ctx context.Context, paneID, sessionID string, groups []HerdrGroupReq, generate bool) (map[string]*SummaryText, []string, error) {
	db := s.DB()
	if db == nil {
		return nil, nil, errors.New("database not initialized")
	}
	keys := make([]string, 0, len(groups))
	seen := map[string]bool{}
	for _, g := range groups {
		if g.SegmentKey != "" && !seen[g.SegmentKey] {
			seen[g.SegmentKey] = true
			keys = append(keys, g.SegmentKey)
		}
	}
	found, err := ReadBatch(db, keys)
	if err != nil {
		return nil, nil, err
	}
	if !generate || !s.canGenerate(ctx) {
		return found, nil, nil
	}

	threadID := "herdr"
	if sessionID != "" {
		threadID = "herdr:" + sessionID
	} else if paneID != "" {
		threadID = "herdr:" + paneID
	}

	var pending []string
	enqueued := 0
	for i := len(groups) - 1; i >= 0 && enqueued < maxPerBatch; i-- {
		g := groups[i]
		if g.SegmentKey == "" || found[g.SegmentKey] != nil {
			continue
		}
		if s.isActive(g.SegmentKey) {
			pending = append(pending, g.SegmentKey)
			continue
		}
		if s.isCooledDown(g.SegmentKey) {
			continue
		}
		if len(g.Tools) == 0 {
			continue
		}
		msgID := g.FirstItemID
		if msgID == "" {
			msgID = g.Tools[0].ID
		}
		inp := GroupInput{
			Scope:      "herdr",
			SegmentKey: g.SegmentKey,
			ThreadID:   threadID,
			MessageID:  msgID,
			PaneID:     paneID,
			SessionID:  sessionID,
			Tools:      g.Tools,
			Thinking:   g.Thinking,
			Context:    g.Context,
		}
		if s.Enqueue(inp) {
			pending = append(pending, g.SegmentKey)
			enqueued++
		}
	}
	return found, pending, nil
}

// EnqueueMessage inspects a completed Alma Chat assistant message and enqueues
// background summaries for all of its non-standalone activity tool segments.
func (s *Service) EnqueueMessage(threadID, messageID string) {
	if s == nil || s.DB == nil || messageID == "" || !s.canGenerate(context.Background()) {
		return
	}
	db := s.DB()
	if db == nil {
		return
	}
	groups := extractAllAlmaGroupsFromDB(db, threadID, messageID)
	if len(groups) == 0 {
		return
	}
	keys := make([]string, len(groups))
	for i, g := range groups {
		keys[i] = g.SegmentKey
	}
	existing, err := ReadBatch(db, keys)
	if err != nil {
		return
	}
	for _, g := range groups {
		if existing[g.SegmentKey] != nil {
			continue
		}
		s.Enqueue(g)
	}
}

func (s *Service) canGenerate(ctx context.Context) bool {
	if s == nil || s.Generate == nil {
		return false
	}
	s.mu.Lock()
	paused := !s.pausedUntil.IsZero() && s.now().Before(s.pausedUntil)
	s.mu.Unlock()
	if paused {
		return false
	}
	if s.HasModel != nil && !s.HasModel(ctx) {
		return false
	}
	return true
}

func (s *Service) isActive(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inFlight[key] || s.queued[key]
}

func (s *Service) isCooledDown(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.failedUntil[key]
	if !ok {
		return false
	}
	if s.now().Before(until) {
		return true
	}
	delete(s.failedUntil, key)
	return false
}

// Enqueue schedules a single group summary generation job. Returns true if
// queued or already active.
func (s *Service) Enqueue(job GroupInput) bool {
	if s == nil || s.Generate == nil || job.SegmentKey == "" || len(job.Tools) == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.pausedUntil.IsZero() && s.now().Before(s.pausedUntil) {
		return false
	}
	if s.queued == nil {
		s.queued = map[string]bool{}
		s.inFlight = map[string]bool{}
		s.failedUntil = map[string]time.Time{}
	}
	if s.queued[job.SegmentKey] || s.inFlight[job.SegmentKey] {
		return true
	}
	if until, ok := s.failedUntil[job.SegmentKey]; ok && s.now().Before(until) {
		return false
	}
	s.queued[job.SegmentKey] = true
	s.queue = append(s.queue, job)
	for len(s.queue) > maxQueueSize {
		dropped := s.queue[0]
		s.queue = s.queue[1:]
		delete(s.queued, dropped.SegmentKey)
	}
	s.pumpLocked()
	return true
}

func (s *Service) pumpLocked() {
	limit := s.concurrency()
	for s.running < limit && len(s.queue) > 0 {
		job := s.queue[0]
		s.queue = s.queue[1:]
		delete(s.queued, job.SegmentKey)
		s.inFlight[job.SegmentKey] = true
		s.running++
		go s.runJob(job)
	}
}

func (s *Service) runJob(job GroupInput) {
	defer func() {
		s.mu.Lock()
		delete(s.inFlight, job.SegmentKey)
		s.running--
		s.pumpLocked()
		s.mu.Unlock()
	}()

	db := s.DB()
	if db == nil {
		return
	}
	// Double-check DB before spending a model call.
	if existing, err := ReadOne(db, job.SegmentKey); err == nil && existing != nil {
		s.notify(job, existing)
		return
	}

	// The summary is a call of the chat whose steps it names (Discord: xinmm:
	// Magpie listed it under no session at each turn's end).
	ctx, cancel := context.WithTimeout(llmsession.With(context.Background(), job.ThreadID), toolmodel.CallTimeout(db, generateTimeout))
	defer cancel()
	prompt := BuildPrompt(job)
	raw, model, err := s.Generate(ctx, SystemPrompt, prompt)
	if err != nil {
		log.Printf("[ToolGroupSummary] generate failed for %s: %v", job.SegmentKey, err)
		s.recordFailure(job.SegmentKey, true)
		return
	}
	summaries := CleanSummary(raw)
	if summaries == nil {
		// Unusable output — cool down this key, but don't trip the provider breaker
		// when the provider returned no response (e.g., no model configured).
		s.recordFailure(job.SegmentKey, raw != "")
		return
	}

	s.recordSuccess()
	sig := buildSignature(job.Tools)
	if err := Upsert(db, job.SegmentKey, job.ThreadID, job.MessageID, sig, summaries, model, s.now()); err != nil {
		log.Printf("[ToolGroupSummary] persist failed for %s: %v", job.SegmentKey, err)
		return
	}
	s.notify(job, summaries)
}

func (s *Service) recordFailure(key string, providerError bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.failedUntil == nil {
		s.failedUntil = map[string]time.Time{}
	}
	if len(s.failedUntil) > 1024 {
		for k, v := range s.failedUntil {
			if !now.Before(v) {
				delete(s.failedUntil, k)
			}
		}
	}
	s.failedUntil[key] = now.Add(failCooldown)
	if providerError {
		s.consecErrors++
		if s.consecErrors >= breakerThreshold {
			s.pausedUntil = now.Add(breakerPause)
			s.consecErrors = 0
			log.Printf("[ToolGroupSummary] pausing background summarization for %v after repeated errors", breakerPause)
		}
	}
}

func (s *Service) recordSuccess() {
	s.mu.Lock()
	s.consecErrors = 0
	s.pausedUntil = time.Time{}
	s.mu.Unlock()
}

func (s *Service) notify(job GroupInput, summaries *SummaryText) {
	if job.Scope == "herdr" {
		if s.OnHerdrSummary != nil {
			s.OnHerdrSummary(job.PaneID, job.SessionID, job.SegmentKey, summaries)
		}
		return
	}
	if s.OnAlmaSummary != nil {
		s.OnAlmaSummary(job.ThreadID, job.MessageID, job.SegmentKey, summaries)
	}
}

// WaitIdle blocks until all queued and in-flight jobs finish (for tests).
func (s *Service) WaitIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		s.mu.Lock()
		idle := s.running == 0 && len(s.queue) == 0
		s.mu.Unlock()
		if idle {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ---- SQLite persistence ----

// readRaw is getToolGroupSummary(key)?.summaries ?? null, returning the parsed
// JSON value for the compatibility endpoint.
func readRaw(db *sql.DB, key string) (any, error) {
	var v any
	err := db.QueryRow(`SELECT "summaries" FROM "tool_group_summaries" WHERE "segment_key" = ? LIMIT 1`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		return jsonx.Parse([]byte(x))
	}
	return nil, httpx.ErrDefer
}

// ReadOne loads a single persisted summary by segment key.
func ReadOne(db *sql.DB, key string) (*SummaryText, error) {
	if db == nil || key == "" {
		return nil, nil
	}
	var raw sql.NullString
	err := db.QueryRow(`SELECT "summaries" FROM "tool_group_summaries" WHERE "segment_key" = ? LIMIT 1`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || !raw.Valid || raw.String == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s SummaryText
	if err := json.Unmarshal([]byte(raw.String), &s); err != nil {
		return nil, nil
	}
	if s.En == "" && s.Zh == "" && s.Ja == "" && s.Ru == "" && s.Ko == "" {
		return nil, nil
	}
	return &s, nil
}

// ReadBatch loads persisted summaries for many segment keys in one query per chunk.
func ReadBatch(db *sql.DB, keys []string) (map[string]*SummaryText, error) {
	out := map[string]*SummaryText{}
	if db == nil || len(keys) == 0 {
		return out, nil
	}
	const chunk = 200
	for start := 0; start < len(keys); start += chunk {
		end := min(start+chunk, len(keys))
		sub := keys[start:end]
		placeholders := make([]string, len(sub))
		args := make([]any, len(sub))
		for i, k := range sub {
			placeholders[i] = "?"
			args[i] = k
		}
		rows, err := db.Query(
			`SELECT "segment_key", "summaries" FROM "tool_group_summaries" WHERE "segment_key" IN (`+strings.Join(placeholders, ",")+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k string
			var raw sql.NullString
			if err := rows.Scan(&k, &raw); err != nil {
				continue
			}
			if !raw.Valid || raw.String == "" {
				continue
			}
			var s SummaryText
			if json.Unmarshal([]byte(raw.String), &s) == nil && (s.En != "" || s.Zh != "" || s.Ja != "" || s.Ru != "" || s.Ko != "") {
				out[k] = &s
			}
		}
		_ = rows.Close()
	}
	return out, nil
}

// Upsert persists a generated summary into tool_group_summaries.
func Upsert(db *sql.DB, segmentKey, threadID, messageID, toolSignature string, summaries *SummaryText, model string, now time.Time) error {
	if db == nil || segmentKey == "" || summaries == nil {
		return nil
	}
	raw, err := json.Marshal(summaries)
	if err != nil {
		return err
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	if threadID == "" {
		threadID = "unknown"
	}
	if messageID == "" {
		messageID = segmentKey
	}
	var modelVal any
	if model != "" {
		modelVal = model
	}
	var sigVal any
	if toolSignature != "" {
		sigVal = toolSignature
	}
	_, err = db.Exec(`
		INSERT INTO "tool_group_summaries" ("segment_key", "thread_id", "message_id", "tool_signature", "summaries", "model", "created_at", "updated_at")
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT("segment_key") DO UPDATE SET
			"thread_id" = excluded."thread_id",
			"message_id" = excluded."message_id",
			"tool_signature" = excluded."tool_signature",
			"summaries" = excluded."summaries",
			"model" = excluded."model",
			"updated_at" = excluded."updated_at"
	`, segmentKey, threadID, messageID, sigVal, string(raw), modelVal, ts, ts)
	return err
}

// ---- Prompt construction & cleaning ----

var (
	reToolPrefix = lazyre.New(`^(?:default_api:|functions\.|mcp_tools_)`)
	reMCPName    = lazyre.New(`^mcp__([^_]+(?:_[^_]+)*)__(.+)$`)
	reHTMLTag    = lazyre.New(`(?i)</?[a-z][^>]*>`)
	reLeadLabel  = lazyre.New(`(?i)^(?:summary|title|label|摘要|标题|概要)\s*[:：]\s*`)
	reSpaces     = lazyre.New(`\s+`)
	reURLHost    = lazyre.New(`^[a-zA-Z][a-zA-Z0-9+.-]*://([^/?#]+)`)
	reGeneric    = lazyre.New(`(?i)^(?:\d+\s+)?(?:other\s+steps?|steps?|tool\s+calls?|tools?\s+used|ran\s+tools?|executed\s+tools?|working|thinking|n/?a|null|undefined|工具调用|其他步骤)$`)
)

// NormalizeToolName strips wrapper prefixes (mcp_tools_, default_api:,
// mcp__server__tool) to produce a clean, readable tool name.
func NormalizeToolName(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return "Tool"
	}
	s = reToolPrefix.ReplaceAllString(s, "")
	if m := reMCPName.FindStringSubmatch(s); m != nil {
		s = m[1] + "/" + m[2]
	}
	low := strings.ToLower(s)
	switch low {
	case "bash", "run_command", "shell", "exec_command", "local_shell":
		return "Bash"
	case "read", "read_file", "view_file", "view":
		return "Read"
	case "edit", "edit_file", "replace_file_content":
		return "Edit"
	case "multiedit", "multi_replace_file_content":
		return "MultiEdit"
	case "write", "write_file", "write_to_file":
		return "Write"
	case "grep", "grep_search":
		return "Grep"
	case "glob", "find_by_name", "find":
		return "Glob"
	case "ls", "list_dir":
		return "ListDir"
	case "websearch", "web_search", "search_web":
		return "WebSearch"
	case "webfetch", "read_url_content":
		return "WebFetch"
	case "codemode":
		return "Codemode"
	}
	return s
}

var objectFields = []string{
	"toolSummary",
	"description",
	"command",
	"CommandLine",
	"file_path",
	"filePath",
	"TargetFile",
	"AbsolutePath",
	"path",
	"notebook_path",
	"target_file",
	"pattern",
	"Pattern",
	"query",
	"Query",
	"url",
	"Url",
	"prompt",
	"skill",
	"toolName",
}

// KeyArg extracts a concise human-meaningful argument from a tool input map.
func KeyArg(input map[string]any) string {
	if len(input) == 0 {
		return ""
	}
	for _, field := range objectFields {
		v, ok := input[field]
		if !ok || v == nil {
			continue
		}
		var s string
		switch x := v.(type) {
		case string:
			s = strings.TrimSpace(x)
		default:
			continue
		}
		if s == "" {
			continue
		}
		if m := reURLHost.FindStringSubmatch(s); m != nil {
			s = m[1]
		} else if (strings.Contains(s, "/") || strings.Contains(s, `\`)) && !strings.ContainsAny(s, " \t\n\r") {
			cleaned := strings.TrimRight(s, `/\`)
			if base := filepath.Base(cleaned); base != "" && base != "." {
				s = base
			}
		}
		s = collapseWS(s)
		return clipRunes(s, 90)
	}
	return ""
}

// BuildPrompt renders the user prompt sent to the tool model.
func BuildPrompt(job GroupInput) string {
	var b strings.Builder
	b.WriteString("Tool calls (in order):\n")
	n := min(len(job.Tools), maxToolsInPrompt)
	for i := 0; i < n; i++ {
		t := job.Tools[i]
		name := NormalizeToolName(t.Name)
		detail := strings.TrimSpace(t.Summary)
		if detail == "" {
			detail = strings.TrimSpace(t.Arg)
		} else if t.Arg != "" && !strings.Contains(strings.ToLower(detail), strings.ToLower(t.Arg)) && len([]rune(detail)) < 45 {
			detail = detail + " (" + clipRunes(t.Arg, 50) + ")"
		}
		detail = clipRunes(collapseWS(detail), 120)
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(". ")
		b.WriteString(name)
		if detail != "" {
			b.WriteString(" — ")
			b.WriteString(detail)
		}
		if t.IsError {
			b.WriteString(" [failed]")
		}
		b.WriteByte('\n')
	}
	if len(job.Tools) > n {
		fmt.Fprintf(&b, "(+%d more tool calls)\n", len(job.Tools)-n)
	}
	if len(job.Thinking) > 0 {
		var thoughts []string
		budget := maxThinkingChars
		for _, th := range job.Thinking {
			clean := collapseWS(stripMarkdownNoise(th))
			if clean == "" {
				continue
			}
			if budget <= 40 {
				break
			}
			perItem := min(220, budget)
			part := clipRunes(clean, perItem)
			thoughts = append(thoughts, part)
			budget -= utf8.RuneCountInString(part)
			if len(thoughts) >= 3 {
				break
			}
		}
		if len(thoughts) > 0 {
			b.WriteString("\nAgent thinking excerpts (context):\n")
			for _, th := range thoughts {
				b.WriteString("- ")
				b.WriteString(th)
				b.WriteByte('\n')
			}
		}
	}
	if ctx := clipRunes(collapseWS(job.Context), maxContextChars); ctx != "" {
		b.WriteString("\nSurrounding conversation context:\n")
		b.WriteString(ctx)
		b.WriteByte('\n')
	}
	return b.String()
}

// CleanSummary parses and sanitizes a model response into a SummaryText.
// Returns nil if the output is empty, unparseable, or generic filler.
func CleanSummary(raw string) *SummaryText {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	start := strings.IndexByte(raw, '{')
	end := strings.LastIndexByte(raw, '}')
	if start < 0 || end <= start {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw[start:end+1]), &m); err != nil {
		return nil
	}
	str := func(k string) string {
		v, _ := m[k].(string)
		return cleanLine(v)
	}
	en := str("en")
	zh := str("zh")
	ja := str("ja")
	ru := str("ru")
	ko := str("ko")
	fallback := en
	if fallback == "" {
		for _, cand := range []string{zh, ja, ru, ko} {
			if cand != "" {
				fallback = cand
				break
			}
		}
	}
	if fallback == "" {
		return nil
	}
	if en == "" {
		en = fallback
	}
	if zh == "" {
		zh = en
	}
	if ja == "" {
		ja = en
	}
	if ru == "" {
		ru = en
	}
	if ko == "" {
		ko = en
	}
	return &SummaryText{En: en, Zh: zh, Ja: ja, Ru: ru, Ko: ko}
}

func cleanLine(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	s = reHTMLTag.ReplaceAllString(s, " ")
	s = strings.NewReplacer("**", "", "__", "", "`", "", "*", "").Replace(s)
	s = reLeadLabel.ReplaceAllString(s, "")
	s = collapseWS(s)
	s = unwrapQuotes(s)
	s = strings.TrimRight(s, ".。!！;；")
	s = strings.TrimSpace(s)
	if s == "" || reGeneric.MatchString(s) {
		return ""
	}
	return clipRunes(s, maxSummaryRunes)
}

func unwrapQuotes(s string) string {
	pairs := [][2]string{{`"`, `"`}, {`'`, `'`}, {`“`, `”`}, {`「`, `」`}, {`『`, `』`}}
	for _, p := range pairs {
		if strings.HasPrefix(s, p[0]) && strings.HasSuffix(s, p[1]) && len(s) > len(p[0])+len(p[1]) {
			s = strings.TrimSpace(s[len(p[0]) : len(s)-len(p[1])])
		}
	}
	return s
}

func stripMarkdownNoise(s string) string {
	return strings.NewReplacer("**", "", "__", "", "`", "", "#", "").Replace(s)
}

func collapseWS(s string) string {
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func clipRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

func buildSignature(tools []ToolCall) string {
	names := make([]string, 0, min(len(tools), 16))
	for i := 0; i < len(tools) && i < 16; i++ {
		names = append(names, NormalizeToolName(tools[i].Name))
	}
	return strings.Join(names, ",")
}

// ---- Alma Chat message extraction ----

type storedUIMessage struct {
	Role  string           `json:"role"`
	Parts []map[string]any `json:"parts"`
}

func partToolName(p map[string]any) string {
	typ, _ := p["type"].(string)
	if typ == "dynamic-tool" {
		if n, _ := p["toolName"].(string); n != "" {
			return n
		}
		return "tool"
	}
	if strings.HasPrefix(typ, "tool-") {
		return strings.TrimPrefix(typ, "tool-")
	}
	return ""
}

func isStandaloneAlmaTool(name string) bool {
	if name == "Task" {
		return true
	}
	low := strings.ToLower(name)
	if low == "attemptcompletion" || strings.HasSuffix(low, ":attemptcompletion") || strings.HasSuffix(low, ".attemptcompletion") {
		return true
	}
	if low == "ask_user_question" || low == "askuserquestion" {
		return true
	}
	// Generative UI widget tools draw their own cards.
	if strings.HasPrefix(low, "render_") || low == "widget" || low == "show_widget" {
		return true
	}
	return false
}

func readStoredMessage(db *sql.DB, messageID string) (threadID string, msg *storedUIMessage, ok bool) {
	var raw string
	err := db.QueryRow(`SELECT "thread_id", "message" FROM "chat_messages" WHERE "id" = ? LIMIT 1`, messageID).Scan(&threadID, &raw)
	if err != nil || raw == "" {
		return "", nil, false
	}
	var m storedUIMessage
	if json.Unmarshal([]byte(raw), &m) != nil {
		return "", nil, false
	}
	return threadID, &m, true
}

func partToToolCall(p map[string]any) (ToolCall, bool) {
	name := partToolName(p)
	if name == "" {
		return ToolCall{}, false
	}
	id, _ := p["toolCallId"].(string)
	if id == "" {
		return ToolCall{}, false
	}
	var inMap map[string]any
	if m, ok := p["input"].(map[string]any); ok {
		if args, ok := m["args"].(map[string]any); ok {
			inMap = args
		} else {
			inMap = m
		}
	}
	state, _ := p["state"].(string)
	return ToolCall{
		ID:      id,
		Name:    name,
		Arg:     KeyArg(inMap),
		IsError: state == "output-error" || state == "output-denied",
	}, true
}

func extractAdjacentText(msg *storedUIMessage) string {
	var parts []string
	for _, p := range msg.Parts {
		if typ, _ := p["type"].(string); typ == "text" {
			if t, _ := p["text"].(string); strings.TrimSpace(t) != "" {
				parts = append(parts, strings.TrimSpace(t))
			}
		}
	}
	return clipRunes(strings.Join(parts, " "), maxContextChars)
}

func extractAlmaGroupFromDB(db *sql.DB, threadIDHint, messageID, segmentKey string, toolCallIDs []string) (GroupInput, bool) {
	tid, msg, ok := readStoredMessage(db, messageID)
	if !ok {
		return GroupInput{}, false
	}
	if tid == "" {
		tid = threadIDHint
	}
	byID := map[string]ToolCall{}
	idxByID := map[string]int{}
	for i, p := range msg.Parts {
		if tc, ok := partToToolCall(p); ok {
			byID[tc.ID] = tc
			idxByID[tc.ID] = i
		}
	}
	tools := make([]ToolCall, 0, len(toolCallIDs))
	minIdx, maxIdx := len(msg.Parts), -1
	for _, id := range toolCallIDs {
		tc, ok := byID[id]
		if !ok {
			continue
		}
		tools = append(tools, tc)
		if idx := idxByID[id]; idx < minIdx {
			minIdx = idx
		}
		if idx := idxByID[id]; idx > maxIdx {
			maxIdx = idx
		}
	}
	if len(tools) == 0 {
		return GroupInput{}, false
	}
	// Collect reasoning parts immediately preceding or interleaved with this segment.
	var thinking []string
	lo := max(0, minIdx-2)
	hi := min(len(msg.Parts)-1, maxIdx+1)
	for i := lo; i <= hi; i++ {
		p := msg.Parts[i]
		if typ, _ := p["type"].(string); typ == "reasoning" {
			if t, _ := p["text"].(string); strings.TrimSpace(t) != "" {
				thinking = append(thinking, t)
			}
		}
	}
	return GroupInput{
		Scope:      "alma",
		SegmentKey: segmentKey,
		ThreadID:   tid,
		MessageID:  messageID,
		Tools:      tools,
		Thinking:   thinking,
		Context:    extractAdjacentText(msg),
	}, true
}

func extractAllAlmaGroupsFromDB(db *sql.DB, threadIDHint, messageID string) []GroupInput {
	tid, msg, ok := readStoredMessage(db, messageID)
	if !ok || msg.Role != "assistant" {
		return nil
	}
	if tid == "" {
		tid = threadIDHint
	}
	adj := extractAdjacentText(msg)
	var out []GroupInput
	var curTools []ToolCall
	var curThinking []string
	flush := func() {
		if len(curTools) == 0 {
			curThinking = nil
			return
		}
		ids := make([]string, len(curTools))
		for i, t := range curTools {
			ids[i] = t.ID
		}
		key := SegmentKey("alma", ids)
		if key != "" {
			out = append(out, GroupInput{
				Scope:      "alma",
				SegmentKey: key,
				ThreadID:   tid,
				MessageID:  messageID,
				Tools:      append([]ToolCall(nil), curTools...),
				Thinking:   append([]string(nil), curThinking...),
				Context:    adj,
			})
		}
		curTools = nil
		curThinking = nil
	}
	for _, p := range msg.Parts {
		typ, _ := p["type"].(string)
		switch {
		case typ == "step-start":
			continue
		case typ == "reasoning":
			if t, _ := p["text"].(string); strings.TrimSpace(t) != "" {
				curThinking = append(curThinking, t)
			}
		case typ == "dynamic-tool" || strings.HasPrefix(typ, "tool-"):
			name := partToolName(p)
			if isStandaloneAlmaTool(name) {
				flush()
				continue
			}
			if tc, ok := partToToolCall(p); ok {
				curTools = append(curTools, tc)
			}
		case typ == "text":
			if t, _ := p["text"].(string); strings.TrimSpace(t) == "" {
				continue
			}
			flush()
		default:
			flush()
		}
	}
	flush()
	return out
}
