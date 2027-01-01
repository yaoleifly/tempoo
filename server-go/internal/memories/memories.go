// Package memories is the Go port of the memories group's plain reads
// (electron/server.ts "Memory routes", electron/memory-service.ts):
//
//	GET /api/memories              getMemories
//	GET /api/memories/stats        getMemoryStats
//	GET /api/memories/embedding-model getStoredEmbeddingModel
//	GET /api/memories/archive      listMemoryArchive
//	GET /api/memories/sleep/runs   getMemorySleepRuns
//	GET /api/memories/:id          getMemory
//
// of its row writes (writes.go: create, update, delete, clear, archive
// restore), with embeddings.MemoryEmbedder computing each embedding (Go for
// the OpenAI-compatible and Google providers, Node for the local model),
// and of search (search.go: the LLM query rewrite through toolgen, scores
// from sqlitevec.CosineFunc, which match Node's native sqlite-vec bit for
// bit).
//
// and of the embedding rebuild with its status and progress (rebuild.go,
// B70).
//
// The sleep cycle (its four routes and the daily scheduler) runs here too
// (sleep.go, B76); Node's memorySleepService stands down.
//
// What stays in Node, which still writes the same rows elsewhere: the chat
// loop (auto-extraction, the memory tool). SQLite serializes those writers
// with Go's: every Go write is one BEGIN IMMEDIATE transaction with
// foreign_keys on, as Node's connection runs.
//
// memory_embeddings is a sqlite-vec (vec0) virtual table; Go's driver
// loads the same v0.1.7-alpha.2 Node loads (internal/sqlitevec).
//
// The service's readiness (sqlite-vec loaded, no rebuild running) lives in
// Node's memory, so each handler first asks Node through the bridge
// (/__alma_go/memory-status) and defers while it is not ready: Node then
// answers its own 503 / 500 exactly.
package memories

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

// Group is the route group's kill-switch name.
const Group = "memories"

// Service serves the routes.
type Service struct {
	DB func() *sql.DB
	// Ready is memoryService.isReady() in Node (nodebridge.MemoryReady).
	Ready func(ctx context.Context) (bool, error)
	// Embed is nodebridge.MemoryEmbed; without it the writes stay in Node.
	Embed Embedder
	// Warm gets the embedding model ready while a turn's search is still
	// being rewritten; nil: it is loaded when it is needed.
	Warm func(ctx context.Context)
	// Rewrite is QueryRewriter; without it search stays in Node.
	Rewrite Rewriter
	// Rebuild runs the embedding rebuild (rebuild.go); nil leaves it,
	// status and rebuild progress to Node.
	Rebuild *Rebuild
	// Sleep runs the sleep cycle (sleep.go); nil leaves it to Node.
	Sleep *Sleep
	// Gen makes the after-turn extraction's tool-model requests
	// (extract.go); nil leaves that step to Node.
	Gen *toolgen.Service
	// MCP is Go's MCP connections, for Memory source = MCP server
	// (g343_mcpmemory.go); nil, or a nil host, leaves that to Node.
	MCP func() MCPMemoryHost
	// ThreadBot is the bot a thread speaks for ("" = the default Alma
	// agent) and that bot's memory folder. A bot's memories are its own:
	// the extraction tags them metadata.botId and files its people facts in
	// its folder, and a turn's retrieval finds only the memories of the
	// bot it speaks for. nil: one shared memory, as before bots had theirs.
	ThreadBot func(ctx context.Context, threadID string) (botID, memoryDir string)
	// mcpWait is the MCP search's timeout (tests); 0 is 8s.
	mcpWait time.Duration
	// fill is fillVectors' state.
	fill vectorFill

	// Failing tells the clients once that extraction's model fails, and with
	// nil that it works again (extracthealth.go).
	Failing func(failure *jsonx.Object)
	health  extractHealth
}

// memories table (database-schema.ts), Drizzle column order.
var memoriesTable = &dbrow.Table{Name: "memories", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "content", Name: "content", Kind: dbrow.Text, NotNull: true},
	{Key: "metadata", Name: "metadata", Kind: dbrow.JSON, NotNull: true},
	{Key: "threadId", Name: "thread_id", Kind: dbrow.Text},
	{Key: "messageId", Name: "message_id", Kind: dbrow.Text},
	{Key: "userId", Name: "user_id", Kind: dbrow.Text},
	{Key: "createdAt", Name: "created_at", Kind: dbrow.Text, NotNull: true},
	{Key: "updatedAt", Name: "updated_at", Kind: dbrow.Text, NotNull: true},
}}

var archiveTable = &dbrow.Table{Name: "memory_archive", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "originalId", Name: "original_id", Kind: dbrow.Text, NotNull: true},
	{Key: "content", Name: "content", Kind: dbrow.Text, NotNull: true},
	{Key: "metadata", Name: "metadata", Kind: dbrow.JSON, NotNull: true},
	{Key: "threadId", Name: "thread_id", Kind: dbrow.Text},
	{Key: "messageId", Name: "message_id", Kind: dbrow.Text},
	{Key: "userId", Name: "user_id", Kind: dbrow.Text},
	{Key: "originalCreatedAt", Name: "original_created_at", Kind: dbrow.Text, NotNull: true},
	{Key: "originalUpdatedAt", Name: "original_updated_at", Kind: dbrow.Text, NotNull: true},
	{Key: "archivedAt", Name: "archived_at", Kind: dbrow.Text, NotNull: true},
	{Key: "archivedReason", Name: "archived_reason", Kind: dbrow.Text, NotNull: true},
	{Key: "archivedBy", Name: "archived_by", Kind: dbrow.Text, NotNull: true},
	{Key: "mergedInto", Name: "merged_into", Kind: dbrow.Text},
}}

var sleepRunsTable = &dbrow.Table{Name: "memory_sleep_runs", Cols: []dbrow.Col{
	{Key: "id", Name: "id", Kind: dbrow.Text, NotNull: true},
	{Key: "startedAt", Name: "started_at", Kind: dbrow.Text, NotNull: true},
	{Key: "endedAt", Name: "ended_at", Kind: dbrow.Text},
	{Key: "status", Name: "status", Kind: dbrow.Text, NotNull: true},
	{Key: "trigger", Name: "trigger", Kind: dbrow.Text, NotNull: true},
	{Key: "examined", Name: "examined", Kind: dbrow.Int, NotNull: true},
	{Key: "archivedExact", Name: "archived_exact", Kind: dbrow.Int, NotNull: true},
	{Key: "archivedExpired", Name: "archived_expired", Kind: dbrow.Int, NotNull: true},
	{Key: "archivedOrphan", Name: "archived_orphan", Kind: dbrow.Int, NotNull: true},
	{Key: "archivedSimilarity", Name: "archived_similarity", Kind: dbrow.Int, NotNull: true},
	{Key: "archivedLlm", Name: "archived_llm", Kind: dbrow.Int, NotNull: true},
	{Key: "inputTokens", Name: "input_tokens", Kind: dbrow.Int, NotNull: true},
	{Key: "outputTokens", Name: "output_tokens", Kind: dbrow.Int, NotNull: true},
	{Key: "error", Name: "error", Kind: dbrow.Text},
}}

// Register adds the routes. Express registers status, stats,
// embedding-model, rebuild-progress and archive before /api/memories/:id;
// the ones Go serves are literal routes here (they win over the pattern),
// and getMemory defers the in-memory ones (status, rebuild-progress).
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/memories", Group, false, s.list)
	r.Handle(http.MethodGet, "/api/memories/stats", Group, false, s.stats)
	r.Handle(http.MethodGet, "/api/memories/embedding-model", Group, false, s.embeddingModel)
	r.Handle(http.MethodGet, "/api/memories/archive", Group, false, s.archive)
	r.Handle(http.MethodGet, "/api/memories/:id", Group, false, s.get)
	r.Handle(http.MethodGet, "/api/memories/sleep/runs", Group, false, s.sleepRuns)
	s.registerWrites(r)
	s.registerRebuild(r)
	if s.Sleep != nil {
		s.registerSleep(r)
	}
}

// db returns the shared DB once Node's memory service is ready; otherwise
// ErrDefer, so Node answers (its 503, or its 500 before initialization).
func (s *Service) db(ctx context.Context) (*sql.DB, error) {
	if s.DB == nil || s.DB() == nil || s.Ready == nil {
		return nil, httpx.ErrDefer
	}
	ready, err := s.Ready(ctx)
	if err != nil || !ready {
		return nil, httpx.ErrDefer
	}
	return s.DB(), nil
}

// query is req.query under Express 5's "simple" parser (querystring).
// Inputs where Go's parser and querystring could disagree are left to Node.
func query(r *http.Request) (url.Values, bool) {
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return nil, false
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	for k, vs := range v {
		if !utf8.ValidString(k) {
			return nil, false
		}
		for _, s := range vs {
			if !utf8.ValidString(s) {
				return nil, false
			}
		}
	}
	return v, true
}

// qstr is req.query[k] as a string: "" when absent; ok false when the key
// repeats (an array in Express).
func qstr(q url.Values, k string) (string, bool) {
	vs := q[k]
	if len(vs) > 1 {
		return "", false
	}
	if len(vs) == 0 {
		return "", true
	}
	return vs[0], true
}

// qint is parseInt(req.query[k], 10) for an absent or empty value (set
// false) or plain digits; ok false for anything else (a sign, junk after
// the digits, NaN, a repeated key), which Node answers.
func qint(q url.Values, k string) (n int64, set, ok bool) {
	v, ok := qstr(q, k)
	if !ok {
		return 0, false, false
	}
	if v == "" {
		return 0, false, true
	}
	if len(v) > 15 {
		return 0, false, false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, false, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true, true
}

// list ports getMemories: a flat array (at most 100, getAllMemories'
// default) or, with limit/offset, a page with the total.
func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	threadID, ok1 := qstr(q, "threadId")
	from, ok4 := qstr(q, "from")
	limit, hasLimit, ok2 := qint(q, "limit")
	offset, hasOffset, ok3 := qint(q, "offset")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return httpx.ErrDefer
	}
	db, err := s.db(r.Context())
	if err != nil {
		return err
	}
	f := memFilter{threadID: threadID, from: from}
	if !hasLimit && !hasOffset {
		items, err := allMemories(db, f, 0, 0)
		if err != nil {
			return httpx.ErrDefer
		}
		httpx.JSON(w, r, 200, items)
		return nil
	}
	if limit == 0 {
		limit = 20
	}
	items, err := allMemories(db, f, limit, offset)
	if err != nil {
		return httpx.ErrDefer
	}
	total, err := memoryCount(db, f)
	if err != nil {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("items", items)
	out.Set("total", total)
	out.Set("limit", float64(limit))
	out.Set("offset", float64(offset))
	httpx.JSON(w, r, 200, out)
	return nil
}

// allMemories is memoryService.getAllMemories: newest learned first (not
// updatedAt, which every recall bumps), then id;
// `limit || 100`, OFFSET only when truthy.
func allMemories(db *sql.DB, f memFilter, limit, offset int64) ([]any, error) {
	rest, args := f.where()
	rest += `ORDER BY "created_at" DESC, "id" DESC LIMIT ?`
	if limit == 0 {
		limit = 100
	}
	args = append(args, limit)
	if offset != 0 {
		rest += ` OFFSET ?`
		args = append(args, offset)
	}
	return memoriesTable.All(db, rest, args...)
}

// memoryCount is memoryService.getMemoryCount.
func memoryCount(db *sql.DB, f memFilter) (float64, error) {
	var n int64
	where, args := f.where()
	err := db.QueryRow(`SELECT count(*) FROM "memories" `+where, args...).Scan(&n)
	return float64(n), err
}

// get ports getMemory.
func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	// Express routes these (case-insensitively) to handlers registered
	// before /:id that read Node's in-memory state.
	if strings.EqualFold(id, "status") || strings.EqualFold(id, "rebuild-progress") {
		return httpx.ErrDefer
	}
	db, err := s.db(r.Context())
	if err != nil {
		return err
	}
	m, err := memoriesTable.One(db, `WHERE "id" = ?`, id)
	if err != nil {
		return httpx.ErrDefer
	}
	if m == nil {
		httpx.Error(w, r, 404, "Memory not found")
		return nil
	}
	httpx.JSON(w, r, 200, m)
	return nil
}

// stats ports getMemoryStats (memoryService.getStats): every memory counted
// by metadata.source (|| 'unknown') and by threadId when set.
func (s *Service) stats(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db(r.Context())
	if err != nil {
		return err
	}
	out, err := Stats(db)
	if err != nil {
		return httpx.ErrDefer
	}
	if f := s.extractFailure(db); f != nil {
		out.Set("extraction", f)
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// Stats is memoryService.getStats().
func Stats(db *sql.DB) (*jsonx.Object, error) {
	all, err := memoriesTable.All(db, ``)
	if err != nil {
		return nil, err
	}
	bySource := jsonx.NewObject()
	byThread := jsonx.NewObject()
	activity := 0
	inc := func(o *jsonx.Object, k string) {
		n, _ := o.Val(k).(float64)
		o.Set(k, n+1)
	}
	for _, it := range all {
		m := it.(*jsonx.Object)
		meta := m.Val("metadata")
		if meta == nil {
			return nil, httpx.ErrDefer // (null).source throws: Node's 500
		}
		var source any
		if mo, ok := jsonx.AsObject(meta); ok {
			source = mo.Val("source")
		}
		key := "unknown"
		if jsonx.Truthy(source) {
			s, ok := source.(string)
			if !ok {
				return nil, httpx.ErrDefer // String(non-string) as a key: not ported
			}
			key = s
		}
		if key == "__proto__" {
			return nil, httpx.ErrDefer // the prototype setter: not ported
		}
		inc(bySource, key)
		if fromActivity(meta) {
			activity++
		}
		// thread_id has TEXT affinity: a string or null (dbrow defers a blob).
		if tid, _ := m.Val("threadId").(string); tid != "" {
			if tid == "__proto__" {
				return nil, httpx.ErrDefer
			}
			inc(byThread, tid)
		}
	}
	out := jsonx.NewObject()
	out.Set("total", float64(len(all)))
	out.Set("bySource", bySource)
	out.Set("byThread", byThread)
	if activity > 0 {
		out.Set("activity", float64(activity))
	}
	return out, nil
}

// embeddingModel ports getStoredEmbeddingModel: memory_metadata's
// embedding_model value, `|| null`.
func (s *Service) embeddingModel(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db(r.Context())
	if err != nil {
		return err
	}
	var v any
	err = db.QueryRow(`SELECT value FROM memory_metadata WHERE key = ?`, "embedding_model").Scan(&v)
	if err != nil && err != sql.ErrNoRows {
		return httpx.ErrDefer // Node catches it and answers null; let it
	}
	var model any
	switch x := v.(type) {
	case nil:
	case string:
		if x != "" {
			model = x
		}
	default:
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("model", model)
	httpx.JSON(w, r, 200, out)
	return nil
}

// archive ports listMemoryArchive: limit = min(parseInt(limit ?? '50') ||
// 50, 200), offset = parseInt(offset ?? '0') || 0, runId filters by
// archived_by; total counts the whole archive.
func (s *Service) archive(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	limit, _, ok1 := qint(q, "limit")
	offset, _, ok2 := qint(q, "offset")
	runID, ok3 := qstr(q, "runId")
	if !ok1 || !ok2 || !ok3 {
		return httpx.ErrDefer
	}
	if limit == 0 {
		limit = 50
	}
	limit = min(limit, 200)
	db, err := s.db(r.Context())
	if err != nil {
		return err
	}
	rest := ``
	var args []any
	if runID != "" {
		rest = `WHERE "archived_by" = ? `
		args = append(args, runID)
	}
	rest += `ORDER BY "archived_at" DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	items, err := archiveTable.All(db, rest, args...)
	if err != nil {
		return httpx.ErrDefer
	}
	var total int64
	if err := db.QueryRow(`SELECT count(*) FROM "memory_archive"`).Scan(&total); err != nil {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("items", items)
	out.Set("total", float64(total))
	httpx.JSON(w, r, 200, out)
	return nil
}

// sleepRuns ports getMemorySleepRuns: limit = min(parseInt(limit ?? '20')
// || 20, 100), newest first.
func (s *Service) sleepRuns(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	limit, _, ok := qint(q, "limit")
	if !ok {
		return httpx.ErrDefer
	}
	if limit == 0 {
		limit = 20
	}
	limit = min(limit, 100)
	db, err := s.db(r.Context())
	if err != nil {
		return err
	}
	runs, err := sleepRunsTable.All(db, `ORDER BY "started_at" DESC LIMIT ?`, limit)
	if err != nil {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("runs", runs)
	httpx.JSON(w, r, 200, out)
	return nil
}
