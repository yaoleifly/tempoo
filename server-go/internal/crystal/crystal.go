// Package crystal is the Go port of 结晶 (electron/crystal): all of
// api.ts's routes and the turn-end extractor of extractor.ts, with the
// lifecycle of service.ts and checklists.ts (B21). Go is the only writer of
// the crystal_* tables.
//
// Node keeps what needs the chat runtime or a model, and Go asks for it on
// POST /__alma_go/crystal (go-bridge(crystal) in electron/server.ts): a
// thread's unprocessed user turns as uiMessageText, the tool model's
// generateText (the extractor's clerk and prefill), and the already loaded
// local embedding model. Node's turn end tells Go a turn finished on
// /__alma_go/crystal-node when ALMA_GO_CRYSTAL_URL is set.
package crystal

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/settings"
)

// Group is the route group's kill-switch name.
const Group = "crystal"

// NodeBridgePath is where Node reports a finished turn (op 'turn-end').
const NodeBridgePath = "/__alma_go/crystal-node"

// Bridge is what the package asks Node (nodebridge.Client).
type Bridge interface {
	ThreadSync(ctx context.Context, typ string, data any) error
	CrystalTurns(ctx context.Context, threadID string) (*nodebridge.CrystalTurns, error)
	CrystalSmallText(ctx context.Context, system, prompt string) (string, bool, error)
	CrystalEmbedLocal(ctx context.Context, texts []string) ([][]float64, bool, error)
}

// seedSlots is THRESHOLDS.seedSlots.
const seedSlots = 3

// Service serves the routes and runs the extractor.
type Service struct {
	DB       func() *sql.DB
	Settings *settings.Service // PUT config's settings write
	Bridge   Bridge
	Logf     func(format string, args ...any)
	// Debounce is the extractor's per-thread delay (400ms when zero).
	Debounce time.Duration

	mu sync.Mutex // Node runs each lifecycle step whole; so does Go

	emu     sync.Mutex
	pending map[string]bool
	seedVec map[string]seedVector
	wg      sync.WaitGroup
}

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/crystal/overview", Group, false, s.overview)
	r.Handle(http.MethodGet, "/api/crystal/config", Group, false, s.config)
	r.Handle(http.MethodPut, "/api/crystal/config", Group, true, s.putConfig)
	r.Handle(http.MethodGet, "/api/crystal/bundles", Group, false, s.bundles)
	r.Handle(http.MethodPost, "/api/crystal/bundles", Group, true, s.postBundle)
	r.Handle(http.MethodPost, "/api/crystal/seeds", Group, true, s.postSeed)
	r.Handle(http.MethodGet, "/api/crystal/:id", Group, false, s.get)
	r.Handle(http.MethodPost, "/api/crystal/:id/slot", Group, true, s.postSlot)
	r.Handle(http.MethodPost, "/api/crystal/:id/dormant", Group, true, s.postDormant)
	r.Handle(http.MethodPost, "/api/crystal/:id/type", Group, true, s.postType)
	r.Handle(http.MethodPut, "/api/crystal/:id/checklist", Group, true, s.putChecklist)
	r.Handle(http.MethodPost, "/api/crystal/:id/material", Group, true, s.postMaterial)
	r.Handle(http.MethodDelete, "/api/crystal/:id/material/:mid", Group, true, s.deleteMaterial)
	r.Handle(http.MethodPost, "/api/crystal/:id/prefill", Group, false, s.prefill)
	r.Handle(http.MethodGet, "/api/crystal/:id/validate", Group, false, s.validate)
	r.Handle(http.MethodPost, "/api/crystal/:id/confirm", Group, true, s.confirm)
	r.Handle(http.MethodPost, "/api/crystal/:id/cancel", Group, true, s.cancel)
}

func (s *Service) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// broadcast is deps.broadcast: broadcastThreadSync in Node.
func (s *Service) broadcast(ctx context.Context) broadcastFn {
	return func(typ string, data any) {
		if s.Bridge == nil {
			return
		}
		if err := s.Bridge.ThreadSync(context.WithoutCancel(ctx), typ, data); err != nil {
			s.logf("[Crystal] broadcast %s: %v", typ, err)
		}
	}
}

func (s *Service) db() (*sql.DB, error) {
	if s.DB == nil || s.DB() == nil {
		return nil, httpx.ErrDefer
	}
	return s.DB(), nil
}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// field reads input[k] as JS property access on a JSON value.
func field(input any, k string) (any, bool) {
	if o, ok := jsonx.AsObject(input); ok && o.Has(k) {
		return o.Val(k), true
	}
	return nil, false
}

// toNumber is Number(v) (undefined when absent); ok is always true now
// that jsonx.ToNumber covers strings and arrays.
func toNumber(v any, present bool) (float64, bool) {
	if !present {
		return math.NaN(), true
	}
	return jsonx.ToNumber(v), true
}

// jsRound is Math.round.
func jsRound(n float64) float64 {
	r := math.Floor(n)
	if n-r >= 0.5 {
		r++
	}
	return r
}

type clamper struct{ ok bool }

// clampInt is service.ts's clampInt (lo is never negative, so no -0).
func (c *clamper) clampInt(src any, k string, lo, hi, fallback float64) float64 {
	v, present := field(src, k)
	n, ok := toNumber(v, present)
	if !ok {
		c.ok = false
		return 0
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return fallback
	}
	return math.Min(hi, math.Max(lo, jsRound(n)))
}

type gate struct{ count, turns, spread float64 }

func (g gate) object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("count", g.count)
	o.Set("turns", g.turns)
	o.Set("spread", g.spread)
	return o
}

// normalizeConfig is service.ts's normalizeConfig; nil defers.
func normalizeConfig(input any) *jsonx.Object {
	c := &clamper{ok: true}
	mk := func(k string, d gate) gate {
		src, _ := field(input, k)
		return gate{
			count:  c.clampInt(src, "count", 2, 200, d.count),
			turns:  c.clampInt(src, "turns", 2, 200, d.turns),
			spread: c.clampInt(src, "spread", 1, 50, d.spread),
		}
	}
	contour := mk("contour", gate{4, 3, 2})
	nucleus := mk("nucleus", gate{8, 5, 2})
	nucleus.count = math.Max(nucleus.count, contour.count)
	nucleus.turns = math.Max(nucleus.turns, contour.turns)
	nucleus.spread = math.Max(nucleus.spread, contour.spread)
	dormant := c.clampInt(input, "dormantDays", 1, 3650, 14)
	if !c.ok {
		return nil
	}
	notFalse := func(k string) bool { v, _ := field(input, k); return v != false }
	o := jsonx.NewObject()
	o.Set("passiveEnabled", notFalse("passiveEnabled"))
	o.Set("semanticScanEnabled", notFalse("semanticScanEnabled"))
	o.Set("contour", contour.object())
	o.Set("nucleus", nucleus.object())
	o.Set("dormantDays", dormant)
	return o
}

// defaultConfig is DEFAULT_CONFIG.
func defaultConfig() *jsonx.Object { return normalizeConfig(nil) }

// storedConfig is getCrystalConfig.
func storedConfig(ctx context.Context, db *sql.DB) (*jsonx.Object, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !raw.Valid) {
		return defaultConfig(), nil
	}
	if err != nil {
		return nil, httpx.ErrDefer
	}
	if loneSurrogate.MatchString(raw.String) {
		return nil, httpx.ErrDefer
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return defaultConfig(), nil // the catch
	}
	cr, _ := field(v, "crystal")
	c := normalizeConfig(cr)
	if c == nil {
		return nil, httpx.ErrDefer
	}
	return c, nil
}

func (s *Service) config(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	cfg, err := storedConfig(r.Context(), db)
	if err != nil {
		return err
	}
	out := jsonx.NewObject()
	out.Set("config", cfg)
	out.Set("defaults", defaultConfig())
	out.Set("seedSlots", seedSlots)
	httpx.JSON(w, r, 200, out)
	return nil
}

// bundles is crystalListBundles: the rows as better-sqlite3 returns them
// (SELECT *, so every column in table order).
func (s *Service) bundles(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return httpx.ErrDefer // querystring's lenient decoding
	}
	threadID := ""
	if vs := q["threadId"]; len(vs) == 1 { // repeated: an array, not a string
		threadID = vs[0]
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	var rows *sql.Rows
	if threadID != "" {
		rows, err = db.QueryContext(r.Context(), `SELECT * FROM crystal_bundles WHERE thread_id = ? ORDER BY created_at DESC`, threadID)
	} else {
		rows, err = db.QueryContext(r.Context(), `SELECT * FROM crystal_bundles ORDER BY created_at DESC LIMIT 200`)
	}
	if err != nil {
		return httpx.ErrDefer
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return httpx.ErrDefer
	}
	list := []any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return httpx.ErrDefer
		}
		o := jsonx.NewObject()
		for i, c := range cols {
			switch x := vals[i].(type) {
			case nil, string, float64:
				o.Set(c, x)
			case int64:
				o.Set(c, float64(x))
			default:
				return httpx.ErrDefer // a BLOB is a Buffer in Node
			}
		}
		list = append(list, o)
	}
	if rows.Err() != nil {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, list)
	return nil
}
