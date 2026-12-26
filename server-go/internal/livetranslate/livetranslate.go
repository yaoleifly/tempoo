// Package livetranslate is live translation of agent output in Go (G192):
// electron/live-translate.ts registerLiveTranslateRoutes, POST
// /api/translate/live and GET /api/translate/live/model, with server.ts's
// deps (Settings → Chat → Live translation, else the tool model).
//
// Clients send the finished markdown blocks of a reply they have not seen;
// each is answered from the live_translations table when it can be, and the
// rest go to the translation model in one batch. Two requests for the same
// block at once share one model call. A failure answers null for the block.
//
// A model toolgen does not build (a plugin provider, ACP), a tool model
// plugin providers decide, settings of a type Node would trip over, and a
// body Go would not read as express.json does are Node's.
package livetranslate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// Group is the route group's kill-switch name.
const Group = "liveTranslate"

const (
	// MaxSegments and MaxChars bound one request (MAX_SEGMENTS, MAX_CHARS;
	// characters are UTF-16 code units).
	MaxSegments = 40
	MaxChars    = 16000
	// keepRows rows are kept; the oldest-used are dropped past it.
	keepRows = 50000
)

// callTimeout is TIMEOUT_MS (a test seam).
var callTimeout = 25 * time.Second

var targets = map[string]string{
	"zh-Hans": "Simplified Chinese (简体中文)",
	"zh-Hant": "Traditional Chinese (繁體中文)",
	"ja":      "Japanese",
	"ko":      "Korean",
	"en":      "English",
	"es":      "Spanish",
	"fr":      "French",
	"de":      "German",
}

// protoKeys are the names TARGETS[code] finds on Object.prototype.
var protoKeys = map[string]bool{
	"constructor": true, "__proto__": true, "hasOwnProperty": true, "isPrototypeOf": true,
	"propertyIsEnumerable": true, "toLocaleString": true, "toString": true, "valueOf": true,
	"__defineGetter__": true, "__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

// TargetName is liveTargetName.
func TargetName(code string) string {
	if code == "" {
		code = "zh-Hans"
	}
	if n, ok := targets[code]; ok {
		return n
	}
	return targets["zh-Hans"]
}

// CacheKey is cacheKey: sha256 of target NUL trimmed segment, 40 hex digits.
func CacheKey(target, segment string) string {
	sum := sha256.Sum256([]byte(target + "\x00" + jsonx.TrimJS(segment)))
	return hex.EncodeToString(sum[:])[:40]
}

// System is liveTranslateSystem.
func System(target string) string {
	return strings.Join([]string{
		"You translate chunks of an AI coding agent's reply into " + target + " for a reader who follows along while it is written.",
		"Input: a JSON array of strings; each is one markdown block (a paragraph, a heading, a list item or a quote), in order.",
		"Output: ONLY a JSON array of strings with the SAME length and order, each the translation of the input at that index.",
		"Keep the markdown of each block: heading hashes, list markers and numbers, quote markers, **bold**, *italics* and links.",
		"Never translate anything inside `backticks`, file paths, URLs, command lines, flags, code identifiers, version numbers, error messages or log lines: copy them exactly.",
		"Translate naturally, the way a senior engineer writes; keep technical terms that are usually left in English (API, commit, PR, token…).",
		"If a block is already in " + target + " (rare: such blocks are filtered out before you see them), return it unchanged. Never add notes, never merge or split blocks, no code fences around the output.",
	}, " ")
}

var (
	fenceOpen  = jsRe("(?i)^```(?:json)?\\s*")
	fenceClose = jsRe("```\\s*$")
)

// ParseTranslations is parseTranslations: the model's JSON array, strictly
// count long, or nil to give up. A blank or non-string entry is nil.
func ParseTranslations(raw *string, count int) []*string {
	if raw == nil || *raw == "" {
		return nil
	}
	cleaned := fenceOpen.ReplaceAllLiteralString(*raw, "")
	cleaned = jsonx.TrimJS(fenceClose.ReplaceAllLiteralString(cleaned, ""))
	parsed, err := jsonx.Parse([]byte(cleaned))
	if err != nil {
		start, end := strings.Index(cleaned, "["), strings.LastIndex(cleaned, "]")
		if start == -1 || end <= start {
			if count == 1 && cleaned != "" {
				return []*string{&cleaned}
			}
			return nil
		}
		if parsed, err = jsonx.Parse([]byte(cleaned[start : end+1])); err != nil {
			return nil
		}
	}
	arr, ok := parsed.([]any)
	if !ok || len(arr) != count {
		return nil
	}
	out := make([]*string, count)
	for i, v := range arr {
		if s, ok := v.(string); ok && jsonx.TrimJS(s) != "" {
			out[i] = &s
		}
	}
	return out
}

// Settings is the parts of settings.liveTranslation the translator reads.
type Settings struct{ Target, Source, Model string }

// Call asks the model; used is the providerId:modelId asked (Node's
// res.model), nil when none was.
type Call func(ctx context.Context, system, prompt string) (text, used *string, err error)

// Translator is createLiveTranslator.
type Translator struct {
	DB func() *sql.DB
	// Settings reads settings.liveTranslation; an error hands the request
	// to Node.
	Settings func() (Settings, error)
	// Prepare picks the model for a batch (model "" is the tool model)
	// before anything is asked; an error hands the request to Node.
	Prepare func(ctx context.Context, model string) (Call, error)
	Logf    func(format string, args ...any)
	Now     func() time.Time

	mu       sync.Mutex
	inflight map[string]*flight
	ready    *sql.DB
	writes   int
}

type flight struct {
	done chan struct{}
	val  *string
}

// Result is translate's answer.
type Result struct {
	Translations []*string
	Skipped      []bool
	Hits         int
	Model        *string
}

func (t *Translator) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Translator) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// EnsureTable is ensureLiveTranslationsTable.
func EnsureTable(db *sql.DB) error {
	if _, err := db.Exec(`
        CREATE TABLE IF NOT EXISTS live_translations (
            key TEXT PRIMARY KEY,
            target TEXT NOT NULL,
            source TEXT NOT NULL,
            translation TEXT NOT NULL,
            model TEXT,
            created_at INTEGER NOT NULL,
            used_at INTEGER NOT NULL
        )
    `); err != nil {
		return err
	}
	_, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_live_translations_used ON live_translations(used_at)`)
	return err
}

// db is the cache's database, its table made once; nil without one.
func (t *Translator) db() *sql.DB {
	if t.DB == nil {
		return nil
	}
	d := t.DB()
	if d == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if d != t.ready {
		if err := EnsureTable(d); err != nil {
			t.logf("[LiveTranslate] cache table unavailable: %s", err)
			return nil
		}
		t.ready = d
	}
	return d
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func (t *Translator) lookup(keys []string) map[string]string {
	out := map[string]string{}
	d := t.db()
	if d == nil || len(keys) == 0 {
		return out
	}
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	rows, err := d.Query(`SELECT key, translation FROM live_translations WHERE key IN (`+placeholders(len(keys))+`)`, args...)
	if err != nil {
		t.logf("[LiveTranslate] cache read failed: %s", err)
		return out
	}
	var found []any
	for rows.Next() {
		var k, tr string
		if err := rows.Scan(&k, &tr); err != nil {
			rows.Close()
			t.logf("[LiveTranslate] cache read failed: %s", err)
			return out
		}
		if _, dup := out[k]; !dup {
			found = append(found, k)
		}
		out[k] = tr
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.logf("[LiveTranslate] cache read failed: %s", err)
		return out
	}
	if len(found) > 0 {
		if _, err := d.Exec(`UPDATE live_translations SET used_at = ? WHERE key IN (`+placeholders(len(found))+`)`, append([]any{t.now().UnixMilli()}, found...)...); err != nil {
			t.logf("[LiveTranslate] cache read failed: %s", err)
		}
	}
	return out
}

type cacheRow struct {
	key, target, source, translation string
	model                            *string
}

func (t *Translator) store(rows []cacheRow) {
	d := t.db()
	if d == nil || len(rows) == 0 {
		return
	}
	err := func() error {
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		now := t.now().UnixMilli()
		for _, r := range rows {
			var model any
			if r.model != nil {
				model = *r.model
			}
			if _, err := tx.Exec(`INSERT OR REPLACE INTO live_translations (key, target, source, translation, model, created_at, used_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				r.key, r.target, r.source, r.translation, model, now, now); err != nil {
				tx.Rollback() //nolint:errcheck // the insert's error is the one told
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		t.mu.Lock()
		t.writes += len(rows)
		prune := t.writes > 500
		if prune {
			t.writes = 0
		}
		t.mu.Unlock()
		if prune {
			_, err = d.Exec(`DELETE FROM live_translations WHERE key IN (SELECT key FROM live_translations ORDER BY used_at DESC LIMIT -1 OFFSET ?)`, keepRows)
		}
		return err
	}()
	if err != nil {
		t.logf("[LiveTranslate] cache write failed: %s", err)
	}
}

func or(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Translate is translate(segments, { target, source }): one entry per
// segment, the translation or nil.
func (t *Translator) Translate(ctx context.Context, segments []string, target, source string) (*Result, error) {
	st, err := t.Settings()
	if err != nil {
		return nil, err
	}
	targetCode := or(target, st.Target, "zh-Hans")
	if protoKeys[targetCode] {
		return nil, httpx.ErrDefer // TARGETS[code] is an Object.prototype member
	}
	sourceCode := or(source, st.Source, "auto")
	name := TargetName(targetCode)
	started := t.now()
	// Blocks not to translate are answered here: no cache, no model.
	skipped := make([]bool, len(segments))
	nSkipped := 0
	keys := make([]string, len(segments))
	var want []string
	seen := map[string]bool{}
	for i, s := range segments {
		skipped[i] = !ShouldTranslate(s, sourceCode, targetCode)
		keys[i] = CacheKey(targetCode, s)
		if skipped[i] {
			nSkipped++
		} else if !seen[keys[i]] {
			seen[keys[i]] = true
			want = append(want, keys[i])
		}
	}
	cached := t.lookup(want)
	out := make([]*string, len(segments))
	hits := 0
	for i, k := range keys {
		if v, ok := cached[k]; ok && !skipped[i] {
			out[i] = &v
			hits++
		}
	}

	// Misses: share a call already running for the same block, ask for the
	// rest.
	type ask struct {
		key, source string
		at          []int
	}
	type wait struct {
		i int
		f *flight
	}
	var asks []*ask
	var waits []wait
	askIdx := map[string]int{}
	t.mu.Lock()
	if t.inflight == nil {
		t.inflight = map[string]*flight{}
	}
	for i, k := range keys {
		if out[i] != nil || skipped[i] {
			continue
		}
		if f := t.inflight[k]; f != nil {
			waits = append(waits, wait{i, f})
			continue
		}
		if j, ok := askIdx[k]; ok {
			asks[j].at = append(asks[j].at, i)
			continue
		}
		askIdx[k] = len(asks)
		asks = append(asks, &ask{key: k, source: jsonx.TrimJS(segments[i]), at: []int{i}})
	}
	var call Call
	flights := make([]*flight, len(asks))
	if len(asks) > 0 {
		if call, err = t.Prepare(ctx, st.Model); err != nil {
			t.mu.Unlock()
			return nil, err
		}
		for n, a := range asks {
			flights[n] = &flight{done: make(chan struct{})}
			t.inflight[a.key] = flights[n]
		}
	}
	t.mu.Unlock()

	var used *string
	if len(asks) > 0 {
		sources := make([]any, len(asks))
		for n, a := range asks {
			sources[n] = a.source
		}
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
		text, model, err := call(cctx, System(name), jsonx.MarshalString(sources))
		cancel()
		got := make([]*string, len(asks))
		var deferred bool
		switch {
		case errors.Is(err, toolgen.ErrNode) || errors.Is(err, httpx.ErrDefer):
			deferred = true // nothing was sent: the batch is Node's
		case err != nil:
			t.logf("[LiveTranslate] model call failed: %s", err)
		default:
			used = model
			if parsed := ParseTranslations(text, len(asks)); parsed != nil {
				got = parsed
			}
		}
		var rows []cacheRow
		for n, a := range asks {
			for _, i := range a.at {
				out[i] = got[n]
			}
			if got[n] != nil {
				rows = append(rows, cacheRow{key: a.key, target: targetCode, source: a.source, translation: *got[n], model: used})
			}
		}
		t.store(rows)
		t.mu.Lock()
		for n, a := range asks {
			flights[n].val = got[n]
			if t.inflight[a.key] == flights[n] {
				delete(t.inflight, a.key)
			}
			close(flights[n].done)
		}
		t.mu.Unlock()
		if deferred {
			return nil, httpx.ErrDefer
		}
	}
	for _, w := range waits {
		<-w.f.done
		out[w.i] = w.f.val
	}

	failed := 0
	for i, v := range out {
		if v == nil && !skipped[i] {
			failed++
		}
	}
	by := ""
	if used != nil && *used != "" {
		by = " by " + *used
	}
	t.logf("[LiveTranslate] %d block(s) %s → %s: %d not to translate, %d cache hit(s), %d translated%s, %d shared, %d failed, %dms",
		len(segments), sourceCode, targetCode, nSkipped, hits, len(asks), by, len(waits), failed, t.now().Sub(started).Milliseconds())
	return &Result{Translations: out, Skipped: skipped, Hits: hits, Model: used}, nil
}

// Service answers the routes with server.ts's deps.
type Service struct {
	DB  func() *sql.DB
	Gen *toolgen.Service
	tr  *Translator
	one sync.Once
}

// Register adds GET /api/translate/live/model and POST /api/translate/live.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/translate/live/model", Group, false, s.model)
	r.Handle(http.MethodPost, "/api/translate/live", Group, true, s.translate)
}

func (s *Service) database() *sql.DB {
	if s.DB == nil {
		return nil
	}
	return s.DB()
}

// setting is settings.liveTranslation[k] as a string, "" when falsy; a
// truthy non-string is Node's.
func setting(db *sql.DB, k string) (string, error) {
	v, err := toolmodel.Setting(db, "liveTranslation", k)
	if err != nil {
		return "", httpx.ErrDefer
	}
	if !jsonx.Truthy(v) {
		return "", nil
	}
	str, ok := v.(string)
	if !ok {
		return "", httpx.ErrDefer
	}
	return str, nil
}

func (s *Service) translator() *Translator {
	s.one.Do(func() {
		s.tr = &Translator{DB: s.database, Settings: s.settings, Prepare: s.prepare}
	})
	return s.tr
}

func (s *Service) settings() (Settings, error) {
	db := s.database()
	if db == nil {
		return Settings{}, httpx.ErrDefer
	}
	var st Settings
	var err error
	if st.Target, err = setting(db, "target"); err != nil {
		return st, err
	}
	if st.Source, err = setting(db, "source"); err != nil {
		return st, err
	}
	st.Model, err = setting(db, "model")
	return st, err
}

// prepare is deps.generate up to the request: the chosen model (Live
// translation's own, else the tool model) built.
func (s *Service) prepare(ctx context.Context, model string) (Call, error) {
	none := func(used *string) Call {
		return func(context.Context, string, string) (*string, *string, error) { return nil, used, nil }
	}
	db := s.database()
	if db == nil || s.Gen == nil {
		return nil, httpx.ErrDefer
	}
	chosen := model
	if chosen == "" {
		res, err := toolmodel.Resolve(db, false)
		if err != nil {
			return nil, httpx.ErrDefer
		}
		m := res.Val("model")
		if !jsonx.Truthy(m) {
			return none(nil), nil
		}
		str, ok := m.(string)
		if !ok {
			return nil, httpx.ErrDefer // parseModelString on a non-string
		}
		chosen = str
	}
	providerID, modelID, ok := embeddings.ParseModelString(chosen)
	if !ok {
		return none(nil), nil
	}
	if m, err := s.Gen.Model(ctx, providerID, modelID, toolgen.Usage{Off: true}); err != nil {
		return nil, httpx.ErrDefer
	} else if m == nil {
		return none(&chosen), nil
	}
	return func(ctx context.Context, system, prompt string) (*string, *string, error) {
		text, ok, err := s.Gen.Text(ctx, providerID, modelID, system, prompt, toolgen.Usage{})
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, &chosen, nil
		}
		if t := jsonx.TrimJS(text); t != "" {
			return &t, &chosen, nil
		}
		return nil, &chosen, nil
	}, nil
}

func (s *Service) model(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.database()
	if db == nil {
		return httpx.ErrDefer
	}
	own, err := toolmodel.Setting(db, "liveTranslation", "model")
	if err != nil {
		return httpx.ErrDefer
	}
	var model, from any
	if jsonx.Truthy(own) {
		model, from = own, "liveTranslation"
	} else {
		res, err := toolmodel.Resolve(db, false)
		if err != nil {
			return httpx.ErrDefer
		}
		model = res.Val("model")
		if jsonx.Truthy(model) {
			from = "toolModel"
			if jsonx.Truthy(res.Val("isAutoDetected")) {
				from = "toolModelAuto"
			}
		}
	}
	var label any
	if jsonx.Truthy(model) {
		str, ok := model.(string)
		if !ok {
			return httpx.ErrDefer // parseModelString on a non-string
		}
		if providerID, modelID, ok := embeddings.ParseModelString(str); ok {
			var name sql.NullString
			err := db.QueryRowContext(r.Context(), `SELECT name FROM providers WHERE id = ?`, providerID).Scan(&name)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return httpx.ErrDefer
			}
			label = or(name.String, providerID) + ":" + modelID
		}
	}
	out := jsonx.NewObject()
	out.Set("model", model)
	out.Set("from", from)
	out.Set("label", label)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// loneSurrogate is a \uD8xx–\uDFxx escape in the raw body: a string Go
// could not carry as JS does.
var loneSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// option is a body field as the route reads it: trimmed, at most 16 UTF-16
// units, "" when absent; ok is false for a cut that splits a pair.
func option(v any) (string, bool) {
	s, isStr := v.(string)
	if !isStr {
		return "", true
	}
	s = jsonx.TrimJS(s)
	u := utf16.Encode([]rune(s))
	if len(u) <= 16 {
		return s, true
	}
	if c := u[15]; c >= 0xD800 && c < 0xDC00 {
		return "", false
	}
	return string(utf16.Decode(u[:16])), true
}

func (s *Service) translate(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	var body *jsonx.Object
	if len(raw) > 0 || over {
		b, ok := httpx.JSONBody(r, raw, over)
		if !ok || loneSurrogate.Match(raw) {
			return httpx.ErrDefer
		}
		body = b
	}
	var arr []any
	if body != nil {
		arr, _ = body.Val("segments").([]any)
	}
	segments := make([]string, 0, len(arr))
	for _, v := range arr {
		str, ok := v.(string)
		if !ok || jsonx.TrimJS(str) == "" {
			segments = nil
			break
		}
		segments = append(segments, str)
	}
	if len(segments) == 0 {
		httpx.Error(w, r, http.StatusBadRequest, "segments must be non-empty strings")
		return nil
	}
	total := 0
	for _, seg := range segments {
		total += utf16Len(seg)
	}
	if len(segments) > MaxSegments || total > MaxChars {
		httpx.Error(w, r, http.StatusRequestEntityTooLarge, "too much text in one request")
		return nil
	}
	var target, source string
	if body != nil {
		var ok1, ok2 bool
		target, ok1 = option(body.Val("target"))
		source, ok2 = option(body.Val("source"))
		if !ok1 || !ok2 {
			return httpx.ErrDefer
		}
	}
	res, err := s.translator().Translate(r.Context(), segments, target, source)
	if err != nil {
		return httpx.ErrDefer
	}
	tr := make([]any, len(res.Translations))
	for i, v := range res.Translations {
		if v != nil {
			tr[i] = *v
		}
	}
	sk := make([]any, len(res.Skipped))
	for i, v := range res.Skipped {
		sk[i] = v
	}
	out := jsonx.NewObject()
	out.Set("translations", tr)
	out.Set("skipped", sk)
	out.Set("hits", res.Hits)
	var model any
	if res.Model != nil {
		model = *res.Model
	}
	out.Set("model", model)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
