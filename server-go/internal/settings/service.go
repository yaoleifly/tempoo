// Package settings is the Go port of the settings route group of
// electron/server.ts: GET/PUT /api/settings, POST /api/settings/reset and
// the /ws/settings channel (settings_updated broadcasts, theme_preview
// relay). It reads and writes the app_settings row Node uses; Node keeps no
// copy of the row, but derives in-memory state from it, which the bridge
// (nodebridge.SettingsWritten) brings up to date after every Go write.
//
// test-proxy and test-telegram stay in Node (they need Node's network
// stack: proxy agents, custom CA, user agent), and so does every input
// whose Node behavior this port does not reproduce exactly: those return
// httpx.ErrDefer and are answered by Node.
package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/gitprefs"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/wshub"
)

// Group is the route group's kill-switch name.
const Group = "settings"

// Service serves the settings group.
type Service struct {
	DB      func() *sql.DB // nil until the database is open
	Bridge  *nodebridge.Client
	Channel *wshub.Channel
	// OnWrite runs after every settings write (e.g. to drop a cached name).
	OnWrite func()
	// AfterWrite runs after a PUT's broadcast with what was stored before
	// and the merged settings: restartSettingsDependents for the parts Go
	// holds (G21a: the Feishu/Lark bots).
	AfterWrite func(previous, current *jsonx.Object)

	mu sync.Mutex // Node's acquireSettingsLock, for the Go side
}

// errDefer marks a state the handler leaves to Node.
var errDefer = httpx.ErrDefer

// Timestamp is new Date().toISOString().
func Timestamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

type querier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// readStored returns the stored settings object (nil, no row). A row that
// is not a JSON object defers: Node would answer it, oddly, with a 500 or
// a spread of a primitive.
func readStored(ctx context.Context, q querier) (*jsonx.Object, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil, errDefer
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errDefer
	}
	return o, nil
}

// needsEmbeddingRebuild ports the memory check of getSettings/updateSettings
// for the embedding model `settings` names.
func needsEmbeddingRebuild(ctx context.Context, q querier, settings any) (bool, error) {
	var total int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM memories`).Scan(&total); err != nil {
		return false, errDefer // no memories table: Node's memoryService answers
	}
	if total == 0 {
		return false, nil
	}
	modelID, ok := embeddingModelID(settings)
	if !ok {
		return false, errDefer
	}
	if modelID == "" {
		modelID = defaultEmbeddingModel
	}
	stored := vectorModel(ctx, q)
	return stored != "" && stored != modelID, nil
}

// vectorModel is getStoredEmbeddingModel: the model the memories' vectors
// were made with, "" when that was never written down (or can't be read).
func vectorModel(ctx context.Context, q querier) string {
	var stored sql.NullString
	_ = q.QueryRowContext(ctx, `SELECT value FROM memory_metadata WHERE key = 'embedding_model'`).Scan(&stored)
	return stored.String
}

// noteVectorModel runs as the settings go from previous to next. Only a
// rebuild writes down the vectors' model, so before the first one a switch
// looked like no change: the old vectors stayed, compared with the new
// model's. The model being left is theirs: it is written down now, and the
// answer is whether they need a rebuild.
func noteVectorModel(ctx context.Context, tx *sql.Tx, previous, next any) (bool, error) {
	if vectorModel(ctx, tx) != "" {
		return false, nil // needsEmbeddingRebuild compares it
	}
	from, ok1 := embeddingModelID(previous)
	to, ok2 := embeddingModelID(next)
	if !ok1 || !ok2 || from == to {
		return false, nil
	}
	var one int
	if tx.QueryRowContext(ctx, `SELECT 1 FROM memory_embeddings LIMIT 1`).Scan(&one) != nil {
		return false, nil // no vectors
	}
	if from == "" {
		from = defaultEmbeddingModel
	}
	if from == to {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO memory_metadata (key, value) VALUES ('embedding_model', ?)`, from); err != nil {
		return false, err
	}
	return true, nil
}

// defaultEmbeddingModel is what embeds when the settings name no model, and
// what a rebuild then writes down.
const defaultEmbeddingModel = "text-embedding-3-small"

func (s *Service) db() (*sql.DB, error) {
	if s.DB == nil || s.DB() == nil {
		return nil, errDefer
	}
	return s.DB(), nil
}

// Get is GET /api/settings.
func (s *Service) Get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	stored, err := readStored(ctx, db)
	if err == nil && stored == nil {
		httpx.JSON(w, r, 200, jsonx.NewObject())
		return nil
	}
	var rebuild bool
	if err == nil {
		rebuild, err = needsEmbeddingRebuild(ctx, db, stored)
	}
	if errors.Is(err, errDefer) {
		return err
	}
	if err != nil {
		httpx.Error(w, r, 500, "Failed to get settings: "+err.Error())
		return nil
	}
	stored.Set("needsEmbeddingRebuild", rebuild)
	httpx.JSON(w, r, 200, stored)
	return nil
}

// Put is PUT /api/settings.
func (s *Service) Put(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	incoming, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	if msg := imageOnlyViolation(incoming); msg != "" {
		httpx.Error(w, r, 400, msg)
		return nil
	}
	if msg := gitprefs.Violation(incoming); msg != "" {
		httpx.Error(w, r, 400, msg)
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	tx, err := db.BeginTx(ctx, nil) // BEGIN IMMEDIATE (store.Open)
	if err != nil {
		httpx.Error(w, r, 500, "Failed to update settings: "+err.Error())
		return nil
	}
	defer tx.Rollback()

	// Node computes this before reading the row, from the INCOMING body.
	rebuild, err := needsEmbeddingRebuild(ctx, tx, incoming)
	if err != nil {
		return err
	}
	existing, err := readStored(ctx, tx)
	if errors.Is(err, errDefer) {
		return err
	}
	if err != nil {
		httpx.Error(w, r, 500, "Failed to update settings: "+err.Error())
		return nil
	}
	if existing == nil {
		existing = jsonx.NewObject()
	}
	previous := jsonx.DeepClone(existing).(*jsonx.Object)
	merged := mergeForUpdate(existing, incoming)
	switched, err := noteVectorModel(ctx, tx, previous, merged)
	if err != nil {
		httpx.Error(w, r, 500, "Failed to update settings: "+err.Error())
		return nil
	}
	rebuild = rebuild || switched
	text := jsonx.Marshal(merged)

	now := Timestamp(time.Now())
	res, err := tx.ExecContext(ctx, `UPDATE app_settings SET settings_data = ?, updated_at = ? WHERE id = 'default'`, string(text), now)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', ?, ?, ?)`, string(text), now, now)
		}
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		httpx.Error(w, r, 500, "Failed to update settings: "+err.Error())
		return nil
	}
	if s.OnWrite != nil {
		s.OnWrite()
	}

	// What Node returns is JSON.parse of what it saved.
	v, _ := jsonx.Parse(text)
	result := v.(*jsonx.Object)

	// Node's caches before anyone hears of the change (a client reacting
	// to settings_updated must already see the new network settings, ...).
	bctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := s.Bridge.SettingsWritten(bctx, previous, merged); err != nil {
		log.Printf("[settings] Node bridge: %v", err)
	}
	cancel()

	s.broadcast("settings_updated", result)
	if s.AfterWrite != nil {
		s.AfterWrite(previous, merged)
	}

	out := result.Clone()
	out.Set("needsEmbeddingRebuild", rebuild)
	httpx.JSON(w, r, 200, out)
	return nil
}

// Reset is POST /api/settings/reset (no broadcast, like Node).
func (s *Service) Reset(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := db.ExecContext(r.Context(), `DELETE FROM app_settings WHERE id = 'default'`)
	var n int64
	if err == nil {
		n, err = res.RowsAffected()
	}
	if err != nil {
		httpx.Error(w, r, 500, "Failed to reset settings: "+err.Error())
		return nil
	}
	if n == 0 {
		httpx.Error(w, r, 404, "No settings found to reset")
		return nil
	}
	if s.OnWrite != nil {
		s.OnWrite()
	}
	bctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := s.Bridge.SettingsReset(bctx); err != nil {
		log.Printf("[settings] Node bridge: %v", err)
	}
	cancel()
	httpx.NoContent(w)
	return nil
}

// broadcast is broadcastSettingsSync.
func (s *Service) broadcast(typ string, data any) {
	if s.Channel == nil {
		return
	}
	m := jsonx.NewObject()
	m.Set("type", typ)
	m.Set("data", data)
	m.Set("timestamp", Timestamp(time.Now()))
	s.Channel.Broadcast(jsonx.Marshal(m), nil)
}

// OnClientMessage is /ws/settings' message handler: theme_preview goes to
// every other client with a fresh timestamp; everything else is ignored.
func (s *Service) OnClientMessage(c *wshub.Client, msg []byte) {
	v, err := jsonx.Parse(msg)
	if err != nil {
		log.Printf("Settings sync message error: %v", err)
		return
	}
	// `message.type` on a primitive is undefined; on null JSON.parse's
	// result throws (logged), so only objects can match.
	o, ok := jsonx.AsObject(v)
	if !ok || o.Val("type") != "theme_preview" {
		return
	}
	out := o.Clone()
	out.Set("timestamp", Timestamp(time.Now()))
	s.Channel.Broadcast(jsonx.Marshal(out), c)
}

// Resync re-sends the stored settings as settings_updated, for clients that
// may have missed a Node broadcast while its upstream was down.
func (s *Service) Resync() {
	db, err := s.db()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stored, err := readStored(ctx, db)
	if err != nil || stored == nil {
		return
	}
	s.broadcast("settings_updated", stored)
}

// String helps logs.
func (s *Service) String() string { return fmt.Sprintf("settings(%p)", s) }
