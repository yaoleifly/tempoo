// Package threadbriefs is the Go port of the thread-briefs and
// project-suggestions groups (electron/threadBrief/).
//
// The GETs, (B22) PUT /api/thread-briefs/config, (B50, b50.go) a
// suggestion's dismiss and accept, and (B85, pipeline.go and affinity.go)
// the brief pipeline itself: the turn-end schedule Node hands over, the
// queue, the small-model brief, the 待办 tag, the project suggestions,
// backfill and revise. Node keeps the messages and the tool model, which Go
// asks for over the /__alma_go/crystal bridge.
package threadbriefs

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/settings"
)

// Groups are the kill-switch names.
const (
	Group            = "thread-briefs"
	SuggestionsGroup = "project-suggestions"
)

// Service serves the routes.
type Service struct {
	DB func() *sql.DB
	// Settings writes app_settings (PUT config); nil defers the PUT.
	Settings *settings.Service
	// ThreadSync is Node's broadcastThreadSync; Node is one op on
	// /__alma_go/threads-rt (brief-enabled). The PUT defers without them.
	ThreadSync func(ctx context.Context, typ string, data any) error
	Node       func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)
	// Accept is accept's writes to workspaces and threads (B50); nil defers
	// accept.
	Accept *AcceptHooks
	// Brief is the brief pipeline's hooks and state (B85, pipeline.go);
	// nil leaves backfill and revise to Node.
	Brief *Pipeline
}

// Register adds the routes, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/thread-briefs/config", Group, false, s.config)
	r.Handle(http.MethodPut, "/api/thread-briefs/config", Group, true, s.putConfig)
	r.Handle(http.MethodGet, "/api/thread-briefs/:threadId", Group, false, s.brief)
	r.Handle(http.MethodGet, "/api/project-suggestions", SuggestionsGroup, false, s.suggestions)
	r.Handle(http.MethodGet, "/api/project-suggestions/:id", SuggestionsGroup, false, s.suggestion)
	s.registerB50(r)
	s.registerB85(r)
}

func (s *Service) db() (*sql.DB, error) {
	if s.DB == nil || s.DB() == nil {
		return nil, httpx.ErrDefer
	}
	return s.DB(), nil
}

// loneSurrogate finds a \uD800-\uDFFF escape: JSON.parse keeps a lone
// surrogate that Go strings cannot hold, so such rows defer.
var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// parseJS is JSON.parse of a stored column; ok is false when it throws.
func parseJS(raw string) (any, bool, error) {
	if loneSurrogate.MatchString(raw) {
		return nil, false, httpx.ErrDefer
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil, false, nil
	}
	return v, true, nil
}

// scalar is a column as better-sqlite3 hands it to JS.
func scalar(v any) (any, error) {
	switch x := v.(type) {
	case nil, string, float64:
		return x, nil
	case int64:
		return float64(x), nil
	}
	return nil, httpx.ErrDefer // a BLOB is a Buffer in Node
}

// ---- config ---------------------------------------------------------------

func defaultConfig() *jsonx.Object { return normalizeConfig(nil) }

// toNumber is Number(v) for the values Go reproduces; ok false defers.
func toNumber(v any, present bool) (float64, bool) {
	if !present {
		return math.NaN(), true
	}
	switch x := v.(type) {
	case nil:
		return 0, true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case float64:
		return x, true
	case *jsonx.Object:
		return math.NaN(), true
	}
	return 0, false // strings and arrays: Number()'s string grammar
}

// clampInt is service.ts's clampInt.
func clampInt(v any, present bool, lo, hi, fallback float64) (float64, bool) {
	n, ok := toNumber(v, present)
	if !ok {
		return 0, false
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return fallback, true
	}
	return math.Min(hi, math.Max(lo, jsRound(n))), true
}

// jsRound is Math.round: halves round up, toward +Infinity.
func jsRound(n float64) float64 {
	r := math.Floor(n)
	if n-r >= 0.5 {
		r++
	}
	return r
}

// field reads input[k] as JS property access on a JSON value.
func field(input any, k string) (any, bool) {
	if o, ok := jsonx.AsObject(input); ok && o.Has(k) {
		return o.Val(k), true
	}
	return nil, false
}

// normalizeConfig is service.ts's normalizeConfig; nil when a value would
// need Number()'s string grammar.
func normalizeConfig(input any) *jsonx.Object {
	notFalse := func(k string) bool { v, _ := field(input, k); return v != false }
	cluster, _ := field(input, "cluster")
	num := func(src any, k string, lo, hi, fb float64) (float64, bool) {
		v, present := field(src, k)
		return clampInt(v, present, lo, hi, fb)
	}
	turns, ok1 := num(input, "minUserTurns", 1, 100, 2)
	chars, ok2 := num(input, "minNewChars", 0, 100000, 400)
	threads, ok3 := num(cluster, "threads", 2, 50, 3)
	spread, ok4 := num(cluster, "spread", 1, 50, 2)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil
	}
	c := jsonx.NewObject()
	c.Set("threads", threads)
	c.Set("spread", spread)
	o := jsonx.NewObject()
	o.Set("enabled", notFalse("enabled"))
	o.Set("autoTodo", notFalse("autoTodo"))
	o.Set("projectSuggestions", notFalse("projectSuggestions"))
	o.Set("minUserTurns", turns)
	o.Set("minNewChars", chars)
	o.Set("cluster", c)
	return o
}

// storedConfig is getThreadBriefConfig.
func storedConfig(ctx context.Context, db *sql.DB) (*jsonx.Object, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultConfig(), nil
	}
	if err != nil {
		return nil, httpx.ErrDefer
	}
	if !raw.Valid {
		return defaultConfig(), nil // JSON.parse(null) is null: null?.threadBrief ?? {}
	}
	v, ok, err := parseJS(raw.String)
	if err != nil {
		return nil, err
	}
	if !ok {
		return defaultConfig(), nil // the catch
	}
	tb, _ := field(v, "threadBrief")
	c := normalizeConfig(tb)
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
	var enabledAt any
	var v any
	err = db.QueryRowContext(r.Context(), `SELECT value FROM thread_brief_meta WHERE key = 'enabledAt'`).Scan(&v)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return httpx.ErrDefer
	default:
		if enabledAt, err = scalar(v); err != nil {
			return err
		}
	}
	out := jsonx.NewObject()
	out.Set("config", cfg)
	out.Set("defaults", defaultConfig())
	out.Set("enabledAt", enabledAt)
	httpx.JSON(w, r, 200, out)
	return nil
}

// EnabledAtEnv keeps PUT config's ensureEnabledAt in Node (threads-rt
// brief-enabled).
const EnabledAtEnv = "ALMA_NODE_BRIEF_ENABLED_AT"

// ensureEnabledAt is the PUT's ensureThreadBriefEnabledAt(): the stamp in
// thread_brief_meta (the same DB in both servers), errors swallowed as
// Node's best effort does. Without a DB, or under the kill switch, Node
// stamps it.
func (s *Service) ensureEnabledAt(ctx context.Context) {
	if os.Getenv(EnabledAtEnv) != "1" && s.DB != nil {
		if db := s.DB(); db != nil {
			if err := ensureEnabledAt(ctx, db); err != nil {
				log.Printf("[thread-briefs] ensureEnabledAt: %v", err)
			}
			return
		}
	}
	o := jsonx.NewObject()
	o.Set("op", "brief-enabled")
	if _, err := s.Node(ctx, o); err != nil {
		log.Printf("[thread-briefs] ensureEnabledAt: %v", err)
	}
}

// putConfig is PUT /api/thread-briefs/config: save, ensureEnabledAt when
// enabled (Node owns thread_brief_meta), then the one broadcast.
func (s *Service) putConfig(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.Settings == nil || s.ThreadSync == nil || s.Node == nil {
		return httpx.ErrDefer
	}
	var in any
	if len(body) > 0 || over {
		if loneSurrogate.Match(body) {
			return httpx.ErrDefer
		}
		o, ok := httpx.JSONBody(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		in = o
	}
	next := normalizeConfig(in)
	if next == nil {
		return httpx.ErrDefer
	}
	if _, err := s.Settings.Mutate(r.Context(), func(st *jsonx.Object) error {
		st.Set("threadBrief", next)
		return nil
	}); err != nil {
		return err
	}
	ctx := context.WithoutCancel(r.Context())
	if next.Val("enabled") == true {
		s.ensureEnabledAt(ctx)
	}
	if err := s.ThreadSync(ctx, "thread_brief_config_changed", next); err != nil {
		log.Printf("[thread-briefs] broadcast thread_brief_config_changed: %v", err)
	}
	out := jsonx.NewObject()
	out.Set("config", next)
	httpx.JSON(w, r, 200, out)
	return nil
}

// ---- briefs ---------------------------------------------------------------

const (
	maxText = 400
	maxList = 8
)

// jsSpace is the WhiteSpace + LineTerminator set of JS \s and trim().
const jsSpace = `\t\n\x{0B}\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`

var (
	fence     = lazyre.New("^```(?:json)?[" + jsSpace + "]*|[" + jsSpace + "]*```$")
	braces    = lazyre.New(`(?s)\{.*\}`)
	trimSpace = lazyre.New("^[" + jsSpace + "]+|[" + jsSpace + "]+$")
)

func jsTrim(s string) string { return trimSpace.ReplaceAllString(s, "") }

// jsSlice is s.slice(0, n) in UTF-16 units; ok false when the cut splits a
// surrogate pair (JS would keep the lone half).
func jsSlice(s string, n int) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xDC00 {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

func cleanText(v any, max int) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", true
	}
	return jsSlice(jsTrim(s), max)
}

func cleanList(v any) ([]any, bool) {
	arr, ok := v.([]any)
	out := []any{}
	if !ok {
		return out, true
	}
	for _, x := range arr {
		s, ok := x.(string)
		if !ok || jsTrim(s) == "" {
			continue
		}
		t, ok := jsSlice(jsTrim(s), maxText)
		if !ok {
			return nil, false
		}
		out = append(out, t)
		if len(out) == maxList {
			break
		}
	}
	return out, true
}

// parseBrief is summarizer.ts's parseBrief: nil for no brief, ErrDefer
// where Go cannot reproduce the result.
func parseBrief(raw string) (any, error) {
	if raw == "" {
		return nil, nil
	}
	cleaned := jsTrim(fence.ReplaceAllString(raw, ""))
	m := braces.FindString(cleaned)
	if m == "" {
		return nil, nil
	}
	v, ok, err := parseJS(m)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	parsed, isObj := jsonx.AsObject(v)
	if !isObj {
		return nil, nil // unreachable: {…} parses to an object
	}
	get := func(src any, k string) any { x, _ := field(src, k); return x }
	fu := parsed.Val("followUp")
	what, ok1 := cleanText(get(fu, "what"), 200)
	quote, ok2 := cleanText(get(fu, "quote"), 300)
	topic, ok3 := cleanText(parsed.Val("topic"), maxText)
	goal, ok4 := cleanText(parsed.Val("goal"), maxText)
	objects, ok5 := cleanList(parsed.Val("objects"))
	conclusions, ok6 := cleanList(parsed.Val("conclusions"))
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		return nil, httpx.ErrDefer
	}
	if topic == "" {
		return nil, nil
	}
	b := jsonx.NewObject()
	b.Set("topic", topic)
	b.Set("goal", goal)
	b.Set("objects", objects)
	b.Set("conclusions", conclusions)
	if what != "" && quote != "" {
		f := jsonx.NewObject()
		f.Set("what", what)
		f.Set("quote", quote)
		b.Set("followUp", f)
	} else {
		b.Set("followUp", nil)
	}
	return b, nil
}

func (s *Service) brief(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	var rawBrief, updated any
	err = db.QueryRowContext(r.Context(), `SELECT brief, updated_at FROM thread_briefs WHERE thread_id = ?`,
		router.Param(r, "threadId")).Scan(&rawBrief, &updated)
	out := jsonx.NewObject()
	switch {
	case errors.Is(err, sql.ErrNoRows):
		out.Set("brief", nil)
		out.Set("updatedAt", nil)
	case err != nil:
		return httpx.ErrDefer
	default:
		str, ok := rawBrief.(string)
		if !ok && rawBrief != nil {
			return httpx.ErrDefer
		}
		b, err := parseBrief(str)
		if err != nil {
			return err
		}
		u, err := scalar(updated)
		if err != nil {
			return err
		}
		out.Set("brief", b)
		out.Set("updatedAt", u)
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

// ---- project suggestions --------------------------------------------------

const suggestionCols = `id, kind, workspace_id, thread_ids, draft, reason, status, created_at, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

// rowToSuggestion is projects.ts's rowToSuggestion.
func rowToSuggestion(sc rowScanner) (*jsonx.Object, error) {
	var c [9]any
	if err := sc.Scan(&c[0], &c[1], &c[2], &c[3], &c[4], &c[5], &c[6], &c[7], &c[8]); err != nil {
		return nil, err
	}
	for i := range c {
		v, err := scalar(c[i])
		if err != nil {
			return nil, err
		}
		c[i] = v
	}
	// JSON.parse of a column that is not a string coerces it first; only
	// strings are reproduced.
	threadsRaw, ok1 := c[3].(string)
	draftRaw, ok2 := c[4].(string)
	if !ok1 || !ok2 {
		return nil, httpx.ErrDefer
	}
	var threadIDs any = []any{}
	if v, ok, err := parseJS(threadsRaw); err != nil {
		return nil, err
	} else if ok {
		threadIDs = v
	}
	var draft any
	if v, ok, err := parseJS(draftRaw); err != nil {
		return nil, err
	} else if ok {
		draft = v
	} else {
		d := jsonx.NewObject()
		d.Set("name", "")
		d.Set("brief", "")
		d.Set("focus", "")
		d.Set("threads", []any{})
		d.Set("conclusions", []any{})
		d.Set("location", "")
		draft = d
	}
	kind := "create"
	if c[1] == "link" {
		kind = "link"
	}
	o := jsonx.NewObject()
	o.Set("id", c[0])
	o.Set("kind", kind)
	o.Set("workspaceId", c[2])
	o.Set("threadIds", threadIDs)
	o.Set("draft", draft)
	o.Set("reason", c[5])
	o.Set("status", c[6])
	o.Set("createdAt", c[7])
	o.Set("updatedAt", c[8])
	return o, nil
}

func (s *Service) suggestions(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(r.Context(),
		`SELECT `+suggestionCols+` FROM project_suggestions WHERE status = ? ORDER BY updated_at DESC LIMIT 100`, "open")
	if err != nil {
		return httpx.ErrDefer
	}
	defer rows.Close()
	list := []any{}
	for rows.Next() {
		o, err := rowToSuggestion(rows)
		if err != nil {
			return httpx.ErrDefer
		}
		list = append(list, o)
	}
	if rows.Err() != nil {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("suggestions", list)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) suggestion(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	row := db.QueryRowContext(r.Context(), `SELECT `+suggestionCols+` FROM project_suggestions WHERE id = ?`, router.Param(r, "id"))
	o, err := rowToSuggestion(row)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, r, 404, "not found")
		return nil
	}
	if err != nil {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, o)
	return nil
}
