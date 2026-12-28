package memories

// B9: the memories group's writes (electron/server.ts "Memory routes",
// electron/memory-service.ts):
//
//	POST   /api/memories                      createMemory → addMemory
//	PUT    /api/memories/:id                  updateMemory → updateMemory
//	DELETE /api/memories/:id                  deleteMemory_ → deleteMemory
//	DELETE /api/memories                      clearMemories
//	POST   /api/memories/archive/:id/restore  restoreMemoryArchiveEntry
//
// The embedding comes from embeddings.MemoryEmbedder: Go resolves
// getEmbeddingProvider and calls the OpenAI-compatible or Google endpoint
// itself; the local transformers.js model (and a vector Go does not vouch
// for) goes to Node through POST /__alma_go/memory-embedding, which hands
// back the exact JSON.stringify text Node's own SQL would insert.
// Go writes the rows: each write is one BEGIN IMMEDIATE transaction on a
// connection with foreign_keys on, as Node's connection runs. Any SQL error
// rolls back and defers to Node (its 500 text is better-sqlite3's); when
// that happens after an embedding, Node embeds once more. These routes
// broadcast nothing in Node, and Node keeps no cache of the rows.
//
// POST /api/memories/search is search.go.

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
)

// Embedder is embeddings.MemoryEmbedder (or nodebridge.Client.MemoryEmbed).
type Embedder func(ctx context.Context, text *string) (*nodebridge.MemoryEmbedding, error)

const noProviderMsg = "No embedding provider configured. Please add a provider with an API key. (Recommended: AiHubMix provider for cost savings)"

// registerWrites adds the write routes (Register calls it).
func (s *Service) registerWrites(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/memories", Group, true, s.create)
	r.Handle(http.MethodPost, "/api/memories/search", Group, true, s.search)
	r.Handle(http.MethodPost, "/api/memories/archive/:id/restore", Group, true, s.restore)
	r.Handle(http.MethodPut, "/api/memories/:id", Group, true, s.update)
	r.Handle(http.MethodDelete, "/api/memories/:id", Group, false, s.deleteOne)
	r.Handle(http.MethodDelete, "/api/memories", Group, false, s.clear)
	r.Handle(http.MethodPost, "/api/memories/clear", Group, true, s.clearFrom)
}

// writeDB is db() plus the embedder; without it every write is Node's.
func (s *Service) writeDB(ctx context.Context) (*sql.DB, error) {
	if s.Embed == nil {
		return nil, httpx.ErrDefer
	}
	return s.db(ctx)
}

// loneSurrogate matches a \uD800-\uDFFF escape: JSON.parse keeps a lone
// surrogate that Go's decoder replaces.
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

func jsonBody(r *http.Request, body []byte, over bool) (*jsonx.Object, bool) {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok || loneSurrogate.Match(body) {
		return nil, false
	}
	return in, true
}

// sqlSafeID: Node splices these ids into SQL text ('${id}'), so a quote or
// a NUL fails there as an SQL error after a partial write. Those are Node's.
func sqlSafeID(id string) bool {
	return utf8.ValidString(id) && !strings.ContainsAny(id, "'\x00")
}

// errDefer inside a write transaction rolls it back and defers.
var errDefer = httpx.ErrDefer

// writeTx runs fn in one BEGIN IMMEDIATE transaction with foreign_keys on.
func writeTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return errDefer
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		return errDefer
	}
	defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`) //nolint:errcheck
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return errDefer
	}
	defer tx.Rollback() //nolint:errcheck
	if err := fn(tx); err != nil {
		if !errors.Is(err, errDefer) {
			log.Printf("[memories] deferring after %v", err)
		}
		return errDefer
	}
	if err := tx.Commit(); err != nil {
		return errDefer
	}
	return nil
}

// generateID is memoryService.generateId: Date.now() in base 36, then the
// digits of Math.random().toString(36).
func generateID() string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	var b strings.Builder
	b.WriteString(strconv.FormatInt(time.Now().UnixMilli(), 36))
	for range 11 {
		n, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			b.WriteByte('0')
			continue
		}
		b.WriteByte(digits[n.Int64()])
	}
	return b.String()
}

// plainMeta is a metadata value whose spread this port reproduces: absent
// or null (spreads nothing; nil is returned) or a JSON object without a
// __proto__ key. ok false for anything else (a string or array spreads its
// indices, a number reads no properties: not ported).
func plainMeta(v any, present bool) (*jsonx.Object, bool) {
	if !present || v == nil {
		return nil, true
	}
	o, ok := jsonx.AsObject(v)
	if !ok || o.Has("__proto__") {
		return nil, false
	}
	return o, true
}

// optString is `x || null` for an id field: "" when falsy, ok false for a
// truthy non-string (Drizzle would bind it to a TEXT column as is).
func optString(v any) (string, bool) {
	if !jsonx.Truthy(v) {
		return "", true
	}
	s, ok := v.(string)
	return s, ok
}

// addOpts is AddMemoryOptions.
type addOpts struct {
	threadID, messageID, userID string // "" = null
	metadata                    *jsonx.Object
	was                         *archivedMemory // of a memory coming back from the archive
}

// archivedMemory is what a memory was before it was archived: it comes back
// under its own id (what refers to it still finds it) and with its own times
// (it is not something learned today).
type archivedMemory struct{ id, createdAt, updatedAt string }

// buildMetadata is addMemory's
// `{source: m?.source || 'manual', tags: m?.tags || [], importance:
// m?.importance || 0.5, accessCount: 0, ...m}`.
func buildMetadata(m *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	or := func(k string, def any) any {
		if m != nil && jsonx.Truthy(m.Val(k)) {
			return m.Val(k)
		}
		return def
	}
	out.Set("source", or("source", "manual"))
	out.Set("tags", or("tags", []any{}))
	out.Set("importance", or("importance", 0.5))
	out.Set("accessCount", float64(0))
	if m != nil {
		for _, k := range m.Keys() {
			out.Set(k, m.Val(k))
		}
	}
	return out
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// insertMemory is memoryService.addMemory inside tx: ensureVectorTableDimensions,
// the row (an FK failure on a threadId retries with null), the vector.
func insertMemory(tx *sql.Tx, content string, emb *nodebridge.MemoryEmbedding, o addOpts) (*jsonx.Object, error) {
	if emb != nil && emb.Dims <= 0 {
		return nil, errDefer // FLOAT[0]: vec0's error text
	}
	id := generateID()
	created := dbrow.Now()
	updated := created
	if o.was != nil {
		if o.was.id != "" {
			var taken int
			switch err := tx.QueryRow(`SELECT 1 FROM "memories" WHERE "id" = ?`, o.was.id).Scan(&taken); {
			case errors.Is(err, sql.ErrNoRows):
				id = o.was.id
			case err != nil:
				return nil, err
			}
		}
		created, updated = cmp.Or(o.was.createdAt, created), cmp.Or(o.was.updatedAt, updated)
	}
	meta := string(jsonx.Marshal(buildMetadata(o.metadata)))
	if emb != nil {
		if err := ensureVectorTableDimensions(tx, emb.Dims); err != nil {
			return nil, err
		}
	}
	insert := func(threadID string) error {
		_, err := tx.Exec(`INSERT INTO "memories" ("id", "content", "metadata", "thread_id", "message_id", "user_id", "created_at", "updated_at") VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, content, meta, nullable(threadID), nullable(o.messageID), nullable(o.userID), created, updated)
		return err
	}
	if err := insert(o.threadID); err != nil {
		if o.threadID == "" || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			return nil, err
		}
		log.Printf("[Memory] FK constraint failed for threadId=%s, retrying with null threadId", o.threadID)
		if err := insert(""); err != nil {
			return nil, err
		}
	}
	row, err := memoriesTable.One(tx, `WHERE "id" = ?`, id)
	if err != nil || row == nil {
		return nil, errDefer
	}
	if emb == nil {
		return row, nil
	}
	if _, err := tx.Exec(`INSERT INTO memory_embeddings (memory_id, embedding) VALUES (?, ?)`, id, emb.JSON); err != nil {
		return nil, err
	}
	invalidateEmbedCache()
	return row, nil
}

// ensureVectorTableDimensions: an empty memory_embeddings is recreated with
// the embedding's dimensions (the same DDL Node runs).
func ensureVectorTableDimensions(tx *sql.Tx, dims int) error {
	var n int64
	if err := tx.QueryRow(`SELECT COUNT(*) as cnt FROM memory_embeddings`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if _, err := tx.Exec(`DROP TABLE IF EXISTS memory_embeddings`); err != nil {
		return err
	}
	invalidateEmbedCache()
	_, err := tx.Exec(`
            CREATE VIRTUAL TABLE memory_embeddings USING vec0(
                memory_id TEXT PRIMARY KEY,
                embedding FLOAT[` + strconv.Itoa(dims) + `]
            )
        `)
	return err
}

// embed computes text's embedding. A failure or an unusual vector defers
// (Node embeds and answers).
func (s *Service) embed(ctx context.Context, text string) (*nodebridge.MemoryEmbedding, error) {
	e, err := s.Embed(ctx, &text)
	if err != nil {
		log.Printf("[memories] memory-embedding: %v", err)
		return nil, errDefer
	}
	if e.Unusual {
		return nil, errDefer
	}
	return e, nil
}

// create ports createMemory. With no embedding model Node refuses; here the
// memory is kept without a vector (words.go).
func (s *Service) create(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	// Express does not stop a handler when the client goes away.
	ctx := context.WithoutCancel(r.Context())
	db, err := s.writeDB(ctx)
	if err != nil {
		return err
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	content, isStr := in.Val("content").(string)
	if !isStr || jsonx.TrimJS(content) == "" {
		httpx.Error(w, r, 400, "Content is required")
		return nil
	}
	threadID, ok1 := optString(in.Val("threadId"))
	messageID, ok2 := optString(in.Val("messageId"))
	mv, present := in.Get("metadata")
	meta, ok3 := plainMeta(mv, present)
	if !ok1 || !ok2 || !ok3 {
		return httpx.ErrDefer
	}
	content = jsonx.TrimJS(content)
	emb, err := s.embed(ctx, content)
	if err != nil {
		return err
	}
	if emb.NoProvider {
		emb = nil
	} else if emb.Failed {
		out := jsonx.NewObject()
		out.Set("error", "Failed to create memory")
		out.Set("details", emb.Details)
		httpx.JSON(w, r, 500, out)
		return nil
	}
	var row *jsonx.Object
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		row, err = insertMemory(tx, content, emb, addOpts{threadID: threadID, messageID: messageID, metadata: meta})
		return err
	}); err != nil {
		return err
	}
	httpx.JSON(w, r, 201, row)
	return nil
}

// update ports updateMemory (the route and the service method). With no
// embedding model a changed text loses its vector, which was the old text's.
func (s *Service) update(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	ctx := context.WithoutCancel(r.Context())
	id := router.Param(r, "id")
	if !sqlSafeID(id) {
		return httpx.ErrDefer
	}
	db, err := s.writeDB(ctx)
	if err != nil {
		return err
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	cv := in.Val("content")
	if cv != nil {
		if _, ok := cv.(string); !ok {
			return httpx.ErrDefer // content?.trim(): a TypeError
		}
	}
	mv, present := in.Get("metadata")
	patch, ok := plainMeta(mv, present)
	if !ok {
		return httpx.ErrDefer
	}
	existing, err := memoriesTable.One(db, `WHERE "id" = ?`, id)
	if err != nil {
		return httpx.ErrDefer
	}
	if existing == nil {
		httpx.Error(w, r, 404, "Memory not found")
		return nil
	}
	oldContent, ok := existing.Val("content").(string)
	if !ok {
		return httpx.ErrDefer
	}
	// newContent = content?.trim() || existing.content. Both of Node's
	// branches then check the provider and embed newContent.
	newContent := oldContent
	if c, _ := cv.(string); jsonx.TrimJS(c) != "" {
		newContent = jsonx.TrimJS(c)
	}
	emb, err := s.embed(ctx, newContent)
	if err != nil {
		return err
	}
	if emb.NoProvider {
		emb = nil
	} else if emb.Failed {
		httpx.Error(w, r, 500, "Failed to update memory: "+emb.Text)
		return nil
	}
	var row *jsonx.Object
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		cur, err := memoriesTable.One(tx, `WHERE "id" = ?`, id)
		if err != nil {
			return err
		}
		if cur == nil {
			return nil // updateMemory returns undefined
		}
		base, ok := plainMeta(cur.Val("metadata"), true)
		if !ok {
			return errDefer
		}
		merged := jsonx.NewObject()
		for _, src := range []*jsonx.Object{base, patch} {
			if src == nil {
				continue
			}
			for _, k := range src.Keys() {
				merged.Set(k, src.Val(k))
			}
		}
		if _, err := tx.Exec(`UPDATE "memories" SET "content" = ?, "metadata" = ?, "updated_at" = ? WHERE "memories"."id" = ?`,
			newContent, string(jsonx.Marshal(merged)), dbrow.Now(), id); err != nil {
			return err
		}
		if row, err = memoriesTable.One(tx, `WHERE "id" = ?`, id); err != nil || row == nil {
			return errDefer
		}
		switch {
		case emb != nil:
			_, err = tx.Exec(`UPDATE memory_embeddings SET embedding = ? WHERE memory_id = ?`, emb.JSON, id)
		case newContent != oldContent:
			_, err = tx.Exec(`DELETE FROM memory_embeddings WHERE memory_id = ?`, id)
		}
		if err == nil {
			invalidateEmbedCache()
		}
		return err
	}); err != nil {
		return err
	}
	if row == nil {
		httpx.Error(w, r, 500, "Failed to update memory")
		return nil
	}
	httpx.JSON(w, r, 200, row)
	return nil
}

// deleteOne ports deleteMemory_.
func (s *Service) deleteOne(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := context.WithoutCancel(r.Context())
	id := router.Param(r, "id")
	if !sqlSafeID(id) {
		return httpx.ErrDefer
	}
	db, err := s.writeDB(ctx)
	if err != nil {
		return err
	}
	var n int64
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM memory_embeddings WHERE memory_id = ?`, id); err != nil {
			return err
		}
		invalidateEmbedCache()
		res, err := tx.Exec(`DELETE FROM "memories" WHERE "memories"."id" = ?`, id)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	}); err != nil {
		return err
	}
	if n == 0 {
		httpx.Error(w, r, 404, "Memory not found")
		return nil
	}
	httpx.NoContent(w)
	return nil
}

// clear ports clearMemories: one thread's memories, or all of them.
func (s *Service) clear(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := context.WithoutCancel(r.Context())
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	threadID, ok := qstr(q, "threadId")
	if !ok {
		return httpx.ErrDefer
	}
	db, err := s.writeDB(ctx)
	if err != nil {
		return err
	}
	out := jsonx.NewObject()
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		if threadID == "" {
			if _, err := tx.Exec(`DELETE FROM memory_embeddings`); err != nil {
				return err
			}
			invalidateEmbedCache()
			if _, err := tx.Exec(`DELETE FROM "memories"`); err != nil {
				return err
			}
			out.Set("message", "All memories cleared")
			return nil
		}
		rows, err := tx.Query(`SELECT "id" FROM "memories" WHERE "memories"."thread_id" = ?`, threadID)
		if err != nil {
			return err
		}
		var ids []any
		var marks []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return errDefer
			}
			if !sqlSafeID(id) {
				rows.Close()
				return errDefer
			}
			ids = append(ids, id)
			marks = append(marks, "?")
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 0 {
			out.Set("deleted", float64(0))
			return nil
		}
		if _, err := tx.Exec(`DELETE FROM memory_embeddings WHERE memory_id IN (`+strings.Join(marks, ",")+`)`, ids...); err != nil {
			return err
		}
		invalidateEmbedCache()
		res, err := tx.Exec(`DELETE FROM "memories" WHERE "memories"."thread_id" = ?`, threadID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		out.Set("deleted", float64(n))
		return err
	}); err != nil {
		return err
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

const restoreNoProviderMsg = "No embedding provider configured. Restore needs to recompute the embedding."

// restore ports restoreMemoryArchiveEntry (and restoreFromArchive). With no
// embedding model an entry that is there comes back without a vector.
func (s *Service) restore(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := context.WithoutCancel(r.Context())
	id := router.Param(r, "id")
	db, err := s.writeDB(ctx)
	if err != nil {
		return err
	}
	probe, err := s.Embed(ctx, nil)
	if err != nil {
		return httpx.ErrDefer
	}
	// memoryService.listArchive({limit: 200_000}).find(e => e.id === id):
	// every row is mapped (an unparsable one throws in Node).
	entries, err := archiveTable.All(db, `ORDER BY "archived_at" DESC LIMIT ? OFFSET ?`, 200000, 0)
	if err != nil {
		return httpx.ErrDefer
	}
	var entry *jsonx.Object
	for _, it := range entries {
		if e := it.(*jsonx.Object); e.Val("id") == id {
			entry = e
			break
		}
	}
	if entry == nil {
		if probe.NoProvider {
			httpx.Error(w, r, 400, restoreNoProviderMsg)
			return nil
		}
		httpx.Error(w, r, 404, "Archive entry not found")
		return nil
	}
	content, ok := entry.Val("content").(string)
	if !ok {
		return httpx.ErrDefer
	}
	emb, err := s.embed(ctx, content)
	if err != nil {
		return err
	}
	if emb.NoProvider {
		emb = nil
	} else if emb.Failed {
		httpx.Error(w, r, 500, "Failed to restore: "+emb.Restore)
		return nil
	}
	var restored *jsonx.Object
	var merged any
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		cur, err := archiveTable.One(tx, `WHERE "id" = ?`, id)
		if err != nil || cur == nil {
			return err
		}
		meta, ok := plainMeta(cur.Val("metadata"), true)
		if !ok {
			return errDefer
		}
		// `entry.threadId ?? undefined`, then addMemory's `|| null`.
		var o addOpts
		var ok1, ok2, ok3 bool
		o.threadID, ok1 = optString(cur.Val("threadId"))
		o.messageID, ok2 = optString(cur.Val("messageId"))
		o.userID, ok3 = optString(cur.Val("userId"))
		if !ok1 || !ok2 || !ok3 {
			return errDefer
		}
		o.was = &archivedMemory{}
		o.was.id, _ = cur.Val("originalId").(string)
		o.was.createdAt, _ = cur.Val("originalCreatedAt").(string)
		o.was.updatedAt, _ = cur.Val("originalUpdatedAt").(string)
		if meta == nil {
			meta = jsonx.NewObject()
		}
		meta.Set("restoredAt", dbrow.Now()) // the nightly run leaves it alone
		o.metadata = meta
		// restoreFromArchive adds the row it re-read; the embedding is of
		// listArchive's copy, as in Node.
		curContent, ok := cur.Val("content").(string)
		if !ok {
			return errDefer
		}
		if restored, err = insertMemory(tx, curContent, emb, o); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM "memory_archive" WHERE "memory_archive"."id" = ?`, id); err != nil {
			return err
		}
		// mergedTarget comes from the entry listArchive returned.
		if entry.Val("archivedReason") == "llm_merge" && jsonx.Truthy(entry.Val("mergedInto")) {
			into, ok := entry.Val("mergedInto").(string)
			if !ok {
				return errDefer
			}
			t, err := memoriesTable.One(tx, `WHERE "id" = ?`, into)
			if err != nil {
				return err
			}
			if t != nil {
				m := jsonx.NewObject()
				m.Set("id", t.Val("id"))
				m.Set("content", t.Val("content"))
				merged = m
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if restored == nil {
		httpx.Error(w, r, 404, "Archive entry not found")
		return nil
	}
	out := jsonx.NewObject()
	out.Set("success", true)
	out.Set("memory", restored)
	out.Set("mergedTarget", merged)
	httpx.JSON(w, r, 200, out)
	return nil
}
